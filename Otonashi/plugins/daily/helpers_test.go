package daily

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) set(value time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = value
}

func (c *testClock) advance(delta time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(delta)
}

type testConfigView struct {
	values map[string]any
}

func (testConfigView) Revision() uint64 { return 1 }

func (v testConfigView) Get(key string) (json.RawMessage, bool) {
	value, ok := v.values[key]
	if !ok {
		return nil, false
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, false
	}
	return raw, true
}

type captureSender struct {
	mu       sync.Mutex
	messages []sdk.Outgoing
	fail     error
	nextID   int64
}

func (s *captureSender) SendMessage(_ context.Context, out sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return sdk.SendResult{}, s.fail
	}
	s.nextID++
	s.messages = append(s.messages, out)
	return sdk.SendResult{MessageID: s.nextID}, nil
}

func (*captureSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *captureSender) sent() []sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdk.Outgoing(nil), s.messages...)
}

func (s *captureSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

// testStore is a concurrency-safe in-memory KVStore with injected-clock TTLs.
type testStore struct {
	mu       sync.Mutex
	now      func() time.Time
	values   map[string][]byte
	expires  map[string]time.Time
	ttls     map[string]time.Duration
	setnxHit map[string]int
}

func newTestStore(now func() time.Time) *testStore {
	return &testStore{
		now:      now,
		values:   make(map[string][]byte),
		expires:  make(map[string]time.Time),
		ttls:     make(map[string]time.Duration),
		setnxHit: make(map[string]int),
	}
}

func (s *testStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.values[key]
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	if expiry, exists := s.expires[key]; exists && !s.now().Before(expiry) {
		delete(s.values, key)
		delete(s.expires, key)
		delete(s.ttls, key)
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), value...), nil
}

func (s *testStore) Set(_ context.Context, key string, value []byte, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[key] = append([]byte(nil), value...)
	s.ttls[key] = ttl
	if ttl > 0 {
		s.expires[key] = s.now().Add(ttl)
	} else {
		delete(s.expires, key)
	}
	return nil
}

func (s *testStore) SetNX(_ context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setnxHit[key]++
	if _, ok := s.values[key]; ok {
		if expiry, exists := s.expires[key]; !exists || s.now().Before(expiry) {
			return false, nil
		}
		delete(s.values, key)
		delete(s.expires, key)
	}
	s.values[key] = append([]byte(nil), value...)
	s.ttls[key] = ttl
	if ttl > 0 {
		s.expires[key] = s.now().Add(ttl)
	}
	return true, nil
}

func (s *testStore) CompareAndSwap(_ context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.values[key]
	if expectedOld == nil {
		if ok {
			if expiry, exists := s.expires[key]; !exists || s.now().Before(expiry) {
				return false, nil
			}
		}
	} else if !ok || string(current) != string(expectedOld) {
		return false, nil
	}
	s.values[key] = append([]byte(nil), newValue...)
	s.ttls[key] = ttl
	if ttl > 0 {
		s.expires[key] = s.now().Add(ttl)
	} else {
		delete(s.expires, key)
	}
	return true, nil
}

func (s *testStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, key)
	delete(s.expires, key)
	delete(s.ttls, key)
	return nil
}

func (s *testStore) count(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setnxHit[key]
}

func (s *testStore) has(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.values[key]
	return ok
}

func (s *testStore) ttl(key string) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ttls[key]
}

func pngFixture() []byte {
	return append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, []byte("fake-png-body")...)
}

func jpegFixture() []byte {
	return append([]byte{0xff, 0xd8, 0xff, 0xe0}, []byte("fake-jpeg-body")...)
}

func gifFixture() []byte {
	return append([]byte("GIF89a"), []byte("fake-gif-body")...)
}

func webpFixture() []byte {
	return append([]byte("RIFF\x0c\x00\x00\x00WEBP"), []byte("fake-webp-body")...)
}

// newDailyTLSServer starts an httptest TLS server and returns a transport that
// dials that server for any allowlisted hostname while verifying the server's
// test certificate normally (no InsecureSkipVerify).
func newDailyTLSServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *http.Transport) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	base, ok := server.Client().Transport.(*http.Transport)
	if !ok {
		t.Fatal("httptest TLS transport is not *http.Transport")
	}
	addr := server.Listener.Addr().String()
	transport := &http.Transport{
		TLSClientConfig: base.TLSClientConfig.Clone(),
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}
	t.Cleanup(transport.CloseIdleConnections)
	return server, transport
}

func newDailyPlugin(t *testing.T, transport http.RoundTripper, clock *testClock, configure func(*Options)) *plugin {
	t.Helper()
	options := Options{
		Now:          clock.Now,
		Transport:    transport,
		MoyuSources:  []string{"https://daily.example.com/moyu"},
		NewsSources:  []string{"https://daily.example.com/news"},
		BangumiURL:   "https://daily.example.com/calendar",
		FetchTimeout: 2 * time.Second,
	}
	if configure != nil {
		configure(&options)
	}
	instance, ok := NewWithOptions(options).(*plugin)
	if !ok {
		t.Fatal("NewWithOptions did not return *plugin")
	}
	return instance
}

func messageContext(sender sdk.Sender, store sdk.KVStore, text string, values map[string]any) *sdk.Context {
	return &sdk.Context{
		Event: &sdk.Event{
			PostType: "message", MessageType: "group", GroupID: 20001, UserID: 10001, SelfID: 30001,
			Message: []sdk.Segment{sdk.Text(text)},
		},
		Sender: sender,
		Store:  store,
		Config: testConfigView{values: values},
		Runtime: sdk.RuntimeContext{
			AccountID: 30001, UserID: 10001, GroupID: 20001, MessageType: "group",
		},
	}
}

func taskContext(sender sdk.Sender, store sdk.KVStore, values map[string]any) *sdk.TaskContext {
	return &sdk.TaskContext{
		PluginID: PluginID,
		Sender:   sender,
		Store:    store,
		Config:   testConfigView{values: values},
	}
}

func outgoingText(out sdk.Outgoing) string {
	for _, segment := range out.Message {
		if segment.Type == "text" {
			if text, ok := segment.Data["text"].(string); ok {
				return text
			}
		}
	}
	return ""
}

func decodeImageSegment(t *testing.T, out sdk.Outgoing) []byte {
	t.Helper()
	if len(out.Message) != 1 || out.Message[0].Type != "image" {
		t.Fatalf("outgoing is not one image segment: %#v", out.Message)
	}
	file, _ := out.Message[0].Data["file"].(string)
	const prefix = "base64://"
	if !strings.HasPrefix(file, prefix) {
		t.Fatalf("image file = %q, want base64://", file)
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(file, prefix))
	if err != nil || len(data) == 0 {
		t.Fatalf("decode image base64: %v", err)
	}
	return data
}

type captureRouter struct {
	rules []sdk.Rule
	tasks []sdk.Task
	funcs map[string]sdk.TaskFunc
}

func newCaptureRouter() *captureRouter {
	return &captureRouter{funcs: make(map[string]sdk.TaskFunc)}
}

func (r *captureRouter) Rule(rule sdk.Rule, _ sdk.HandlerFunc) error {
	r.rules = append(r.rules, rule)
	return nil
}

func (*captureRouter) Accept(sdk.AcceptFunc) error { return nil }

func (r *captureRouter) Task(task sdk.Task, fn sdk.TaskFunc) error {
	r.tasks = append(r.tasks, task)
	r.funcs[task.ID] = fn
	return nil
}

func calendarFixture(now time.Time) []byte {
	days := make([]map[string]any, 0, 7)
	for id := 1; id <= 7; id++ {
		days = append(days, map[string]any{
			"weekday": map[string]any{"id": id},
			"items": []any{
				map[string]any{"name": fmt.Sprintf("Original %d", id), "name_cn": fmt.Sprintf("测试番剧%d", id), "rating": map[string]any{"score": 8.2}},
				map[string]any{"name": "无评分番剧", "name_cn": "", "rating": map[string]any{"score": 0}},
			},
		})
	}
	payload, _ := json.Marshal(days)
	return payload
}

func todayWeekdayID(now time.Time) int {
	id := int(now.Weekday())
	if id == 0 {
		id = 7
	}
	return id
}

var errSendFailed = errors.New("send failed")
