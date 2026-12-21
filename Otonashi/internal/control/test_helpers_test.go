package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/observability"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const testControlToken = "control-test-token"

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(delta time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(delta)
}

type fakeCatalog struct {
	mu       sync.Mutex
	infos    []PluginInfo
	schemas  map[string]sdk.ConfigSchema
	enabled  []string
	disabled []string
	err      error
}

func newFakeCatalog() *fakeCatalog {
	return &fakeCatalog{schemas: make(map[string]sdk.ConfigSchema)}
}

func (c *fakeCatalog) List() []PluginInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]PluginInfo(nil), c.infos...)
}

func (c *fakeCatalog) Schema(pluginID string) (sdk.ConfigSchema, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	schema, ok := c.schemas[pluginID]
	return schema, ok
}

func (c *fakeCatalog) Enable(_ context.Context, pluginID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	c.enabled = append(c.enabled, pluginID)
	return nil
}

func (c *fakeCatalog) Disable(_ context.Context, pluginID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	c.disabled = append(c.disabled, pluginID)
	return nil
}

func (c *fakeCatalog) calls() (enabled, disabled []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.enabled...), append([]string(nil), c.disabled...)
}

type fakeSettings struct {
	mu       sync.Mutex
	revision uint64
	layers   map[string]pluginconfig.Layers
	saved    map[string]pluginconfig.Layers
	saveErr  error
}

func newFakeSettings() *fakeSettings {
	return &fakeSettings{revision: 1, layers: make(map[string]pluginconfig.Layers), saved: make(map[string]pluginconfig.Layers)}
}

func (s *fakeSettings) Revision() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.revision
}

func (s *fakeSettings) Layers(pluginID string) (pluginconfig.Layers, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	layers, ok := s.layers[pluginID]
	return cloneLayersForTest(layers), ok
}

func (s *fakeSettings) LayersWithRevision(pluginID string) (pluginconfig.Layers, uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	layers, ok := s.layers[pluginID]
	return cloneLayersForTest(layers), s.revision, ok
}

// cloneLayersForTest keeps the fake close to the real Registry: readers get a
// deep copy so later mutations by the server cannot leak into stored state.
func cloneLayersForTest(layers pluginconfig.Layers) pluginconfig.Layers {
	clone := pluginconfig.Layers{Defaults: cloneMapForTest(layers.Defaults), User: cloneMapForTest(layers.User)}
	if layers.Groups != nil {
		clone.Groups = make(map[string]map[string]any, len(layers.Groups))
		for selector, fields := range layers.Groups {
			clone.Groups[selector] = cloneMapForTest(fields)
		}
	}
	return clone
}

func cloneMapForTest(fields map[string]any) map[string]any {
	if fields == nil {
		return nil
	}
	clone := make(map[string]any, len(fields))
	for key, value := range fields {
		clone[key] = cloneValue(value)
	}
	return clone
}

func (s *fakeSettings) Save(_ context.Context, pluginID string, layers pluginconfig.Layers) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saveErr != nil {
		return 0, s.saveErr
	}
	s.layers[pluginID] = layers
	s.saved[pluginID] = layers
	s.revision++
	return s.revision, nil
}

// UpdateLayers mirrors the production service: the merge callback runs while
// the same lock serializes concurrent saves, so it always sees the latest
// published layers.
func (s *fakeSettings) UpdateLayers(_ context.Context, pluginID string, merge func(current pluginconfig.Layers, revision uint64) (pluginconfig.Layers, error)) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if merge == nil {
		return 0, errors.New("settings merge callback is required")
	}
	next, err := merge(cloneLayersForTest(s.layers[pluginID]), s.revision)
	if err != nil {
		return 0, err
	}
	if s.saveErr != nil {
		return 0, s.saveErr
	}
	s.layers[pluginID] = next
	s.saved[pluginID] = next
	s.revision++
	return s.revision, nil
}

func (s *fakeSettings) savedLayers(pluginID string) (pluginconfig.Layers, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	layers, ok := s.saved[pluginID]
	return layers, ok
}

func boolSchema() sdk.ConfigSchema {
	min := float64(0)
	max := float64(10)
	return sdk.ConfigSchema{Fields: []sdk.ConfigField{
		{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用"},
		{Key: "token", Kind: sdk.ConfigFieldString, Default: "schema-default-secret", Secret: true, Title: "Token"},
		{Key: "level", Kind: sdk.ConfigFieldInt, Default: 1, Min: &min, Max: &max},
		{Key: "mode", Kind: sdk.ConfigFieldEnum, Default: "a", Enum: []string{"a", "b"}},
		{Key: "names", Kind: sdk.ConfigFieldList, Default: []string{}},
	}}
}

func startTestServer(t *testing.T, opts Options) *Server {
	t.Helper()
	if opts.Listen == "" {
		opts.Listen = "127.0.0.1:0"
	}
	if opts.Token == "" {
		opts.Token = testControlToken
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Plugins == nil {
		opts.Plugins = newFakeCatalog()
	}
	if opts.Settings == nil {
		opts.Settings = newFakeSettings()
	}
	server, err := Start(opts)
	if err != nil {
		t.Fatalf("start control server: %v", err)
	}
	t.Cleanup(func() { _ = server.Close() })
	return server
}

func sessionClient(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar, Timeout: 5 * time.Second}
}

type httpResult struct {
	status  int
	body    []byte
	headers http.Header
	decoded map[string]any
}

func doRequest(t *testing.T, client *http.Client, method, target string, body any, headers map[string]string) httpResult {
	t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, target, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	result := httpResult{status: response.StatusCode, body: data, headers: response.Header}
	_ = json.Unmarshal(data, &result.decoded)
	return result
}

func baseURL(server *Server) string { return "http://" + server.Addr() }

func bearer() map[string]string {
	return map[string]string{"Authorization": "Bearer " + testControlToken}
}

func sessionPort(t *testing.T, server *Server) string {
	t.Helper()
	parsed, err := url.Parse("http://" + server.Addr())
	if err != nil {
		t.Fatal(err)
	}
	return parsed.Port()
}

func statusWithCounters() observability.StatusSnapshot {
	return observability.StatusSnapshot{
		GeneratedAt:   "2026-12-06T10:00:00Z",
		UptimeSeconds: 12.5,
		Plugins: observability.PluginStatus{
			Running:           2,
			IDs:               []string{"a", "b"},
			CooldownEntries:   3,
			CooldownEvictions: 7,
		},
	}
}
