package genshinhistory

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type mapConfigView map[string]json.RawMessage

func (mapConfigView) Revision() uint64 { return 1 }

func (v mapConfigView) Get(key string) (json.RawMessage, bool) {
	raw, ok := v[key]
	if !ok {
		return nil, false
	}
	return append(json.RawMessage(nil), raw...), true
}

func configWith(values map[string]any) sdk.ConfigView {
	view := mapConfigView{}
	for key, value := range values {
		raw, _ := json.Marshal(value)
		view[key] = raw
	}
	return view
}

type captureSender struct {
	mu       sync.Mutex
	messages []sdk.Outgoing
	nextID   int64
	fail     error
}

func (s *captureSender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return sdk.SendResult{}, s.fail
	}
	s.nextID++
	s.messages = append(s.messages, outgoing)
	return sdk.SendResult{MessageID: s.nextID}, nil
}

func (*captureSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *captureSender) snapshot() []sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdk.Outgoing(nil), s.messages...)
}

func (s *captureSender) last() sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.messages) == 0 {
		return sdk.Outgoing{}
	}
	return s.messages[len(s.messages)-1]
}

func (s *captureSender) reset() {
	s.mu.Lock()
	s.messages = nil
	s.mu.Unlock()
}

func (s *captureSender) lastText() string {
	last := s.last()
	for _, segment := range last.Message {
		if segment.Type == "text" {
			if text, ok := segment.Data["text"].(string); ok {
				return text
			}
		}
	}
	return ""
}

type fakeRenderer struct {
	mu       sync.Mutex
	requests []sdk.RenderRequest
	outcome  func(sdk.RenderRequest) sdk.RenderOutcome
	data     []byte
}

func (r *fakeRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	r.RenderWithFallback(context.Background(), request)
	return sdk.RenderImage{Data: testPNG(nil), Width: request.Options.Width, Height: request.Options.Height, Format: "png"}, nil
}

func (r *fakeRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	r.mu.Lock()
	r.requests = append(r.requests, request)
	outcome := r.outcome
	data := r.data
	r.mu.Unlock()
	if outcome != nil {
		return outcome(request)
	}
	if len(data) == 0 {
		data = testPNG(nil)
	}
	return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: append([]byte(nil), data...), Width: request.Options.Width, Height: request.Options.Height, Format: "png"}}
}

func (r *fakeRenderer) snapshot() []sdk.RenderRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]sdk.RenderRequest(nil), r.requests...)
}

func testPNG(t *testing.T) []byte {
	if t != nil {
		t.Helper()
	}
	picture := image.NewRGBA(image.Rect(0, 0, 4, 4))
	picture.Set(0, 0, color.RGBA{R: 12, G: 34, B: 56, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		if t != nil {
			t.Fatal(err)
		}
		panic(err)
	}
	return buffer.Bytes()
}

func iconPNG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewNRGBA(image.Rect(0, 0, 12, 12))
	for y := 0; y < 12; y++ {
		for x := 0; x < 12; x++ {
			picture.SetNRGBA(x, y, color.NRGBA{R: uint8(20 * x), G: uint8(15 * y), B: 180, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

type multiRuleRouter struct {
	rules    []sdk.Rule
	handlers map[string]sdk.HandlerFunc
}

func newMultiRuleRouter() *multiRuleRouter {
	return &multiRuleRouter{handlers: map[string]sdk.HandlerFunc{}}
}

func (r *multiRuleRouter) Rule(rule sdk.Rule, handler sdk.HandlerFunc) error {
	r.rules = append(r.rules, rule)
	r.handlers[rule.ID] = handler
	return nil
}

func (*multiRuleRouter) Accept(sdk.AcceptFunc) error       { return nil }
func (*multiRuleRouter) Task(sdk.Task, sdk.TaskFunc) error { return nil }

type highArbiter struct{}

func (highArbiter) ClaimsText(string) bool           { return true }
func (highArbiter) ClaimsLiteral(string) bool        { return true }
func (highArbiter) ClaimsHigherPriority(string) bool { return true }

type fakeUpstream struct {
	t      *testing.T
	mux    *http.ServeMux
	server *httptest.Server
	mu     sync.Mutex
	search []string
	info   []string
	icons  []string
	// searchBody/infoBody/iconBody allow per-test responses; when nil the
	// defaults below are used.
	searchHandler http.HandlerFunc
	infoHandler   http.HandlerFunc
	iconHandler   http.HandlerFunc
}

func newFakeUpstream(t *testing.T) *fakeUpstream {
	t.Helper()
	upstream := &fakeUpstream{t: t, mux: http.NewServeMux()}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, searchPath):
			upstream.mu.Lock()
			upstream.search = append(upstream.search, r.URL.RequestURI())
			handler := upstream.searchHandler
			upstream.mu.Unlock()
			if handler != nil {
				handler(w, r)
				return
			}
			writeJSON(w, defaultSearchBody("2410", "钟离", "character", upstream.server.URL+"/icon.png"))
		case strings.HasPrefix(r.URL.Path, infoPath):
			upstream.mu.Lock()
			upstream.info = append(upstream.info, r.URL.RequestURI())
			handler := upstream.infoHandler
			upstream.mu.Unlock()
			if handler != nil {
				handler(w, r)
				return
			}
			writeJSON(w, defaultInfoBody("2410", "钟离", "character", upstream.server.URL+"/icon.png", defaultContentHTML()))
		case r.URL.Path == "/icon.png":
			upstream.mu.Lock()
			upstream.icons = append(upstream.icons, r.URL.RequestURI())
			handler := upstream.iconHandler
			upstream.mu.Unlock()
			if handler != nil {
				handler(w, r)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(iconPNG(t))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

func (u *fakeUpstream) setSearch(handler http.HandlerFunc) {
	u.mu.Lock()
	u.searchHandler = handler
	u.mu.Unlock()
}

func (u *fakeUpstream) setInfo(handler http.HandlerFunc) {
	u.mu.Lock()
	u.infoHandler = handler
	u.mu.Unlock()
}

func (u *fakeUpstream) setIcon(handler http.HandlerFunc) {
	u.mu.Lock()
	u.iconHandler = handler
	u.mu.Unlock()
}

func (u *fakeUpstream) counts() (search, info, icons int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.search), len(u.info), len(u.icons)
}

func writeJSON(w http.ResponseWriter, payload any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(payload)
}

func defaultContentHTML() string {
	return `<h2>人物介绍</h2><p>钟离，往生堂的客卿，通晓<strong>提瓦特</strong>的诸多往事。</p>` +
		`<p>他见证了璃月的千年变迁，也守护着契约与秩序。</p>`
}

func defaultSearchBody(contentID, title, template, icon string) map[string]any {
	return map[string]any{
		"retcode": 0,
		"message": "OK",
		"data": map[string]any{
			"list": []map[string]any{
				{
					"content_id": contentID,
					"title":      title,
					"template":   template,
					"icon":       icon,
				},
			},
		},
	}
}

func defaultInfoBody(contentID, title, template, icon, html string) map[string]any {
	return map[string]any{
		"retcode": 0,
		"message": "OK",
		"data": map[string]any{
			"content": map[string]any{
				"content_id": contentID,
				"title":      title,
				"template":   template,
				"icon":       icon,
				"content":    html,
			},
		},
	}
}

type testEnv struct {
	t        *testing.T
	upstream *fakeUpstream
	now      *time.Time
	plugin   *plugin
	router   *multiRuleRouter
	sender   *captureSender
	renderer *fakeRenderer
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	upstream := newFakeUpstream(t)
	parsed, err := url.Parse(upstream.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatal(err)
	}
	fixed := time.Date(2026, 12, 17, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
	now := &fixed
	env := &testEnv{
		t:        t,
		upstream: upstream,
		now:      now,
		router:   newMultiRuleRouter(),
		sender:   &captureSender{},
		renderer: &fakeRenderer{},
	}
	opts := Options{
		Now:               func() time.Time { return *now },
		SearchBaseURL:     upstream.server.URL,
		InfoBaseURL:       upstream.server.URL,
		HTTPClient:        &http.Client{Timeout: 5 * time.Second},
		ExtraAllowedHosts: []string{parsed.Hostname()},
		AllowedPorts:      []int{port},
	}
	built := NewWithOptions(opts).(*plugin)
	env.plugin = built
	if err := env.plugin.Register(env.router); err != nil {
		t.Fatalf("Register: %v", err)
	}
	return env
}

func (e *testEnv) contextFor(user, group int64, text string, cfg sdk.ConfigView) *sdk.Context {
	messageType := "private"
	if group > 0 {
		messageType = "group"
	}
	event := &sdk.Event{
		SelfID:      9001,
		MessageType: messageType,
		GroupID:     group,
		UserID:      user,
		Message:     []sdk.Segment{sdk.Text(text)},
	}
	return &sdk.Context{
		Event:   event,
		Sender:  e.sender,
		Render:  e.renderer,
		Config:  cfg,
		Runtime: sdk.RuntimeContext{AccountID: 9001, GroupID: group, UserID: user, MessageType: messageType},
	}
}

func (e *testEnv) call(ctx *sdk.Context) (sdk.Result, error) {
	handler := e.router.handlers["genshinhistory.lookup"]
	if handler == nil {
		e.t.Fatal("lookup handler not registered")
	}
	return handler(context.Background(), ctx)
}

func (e *testEnv) simpleConfig(overrides map[string]any) sdk.ConfigView {
	values := map[string]any{
		"enabled":           true,
		"use_picture":       true,
		"group_enabled":     true,
		"cooldown_seconds":  0,
		"cache_ttl_minutes": 30,
	}
	for key, value := range overrides {
		values[key] = value
	}
	return configWith(values)
}

func decodeInlineCard(segment sdk.Segment) ([]byte, string, error) {
	return pluginkit.DecodeCardBytes(segment)
}
