package idiom

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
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
		raw, err := json.Marshal(value)
		if err != nil {
			panic(err)
		}
		view[key] = raw
	}
	return view
}

type scriptedRNG struct {
	vals []int
	idx  int
}

func newScripted(values ...int) *scriptedRNG {
	return &scriptedRNG{vals: append([]int(nil), values...)}
}

func (r *scriptedRNG) Intn(n int) int {
	if n <= 1 {
		return 0
	}
	value := 0
	if len(r.vals) > 0 {
		if r.idx < len(r.vals) {
			value = r.vals[r.idx]
			r.idx++
		} else {
			value = r.vals[len(r.vals)-1]
		}
	}
	return ((value % n) + n) % n
}

type memStore struct {
	mu      sync.Mutex
	data    map[string][]byte
	gets    int
	sets    int
	cas     int
	failCAS int
}

func newMemStore() *memStore {
	return &memStore{data: make(map[string][]byte)}
}

func cloneBytes(raw []byte) []byte {
	if raw == nil {
		return nil
	}
	return append([]byte(nil), raw...)
}

func (s *memStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gets++
	value, ok := s.data[key]
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	return cloneBytes(value), nil
}

func (s *memStore) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sets++
	s.data[key] = cloneBytes(value)
	return nil
}

func (s *memStore) SetNX(_ context.Context, key string, value []byte, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data[key]; ok {
		return false, nil
	}
	s.data[key] = cloneBytes(value)
	return true, nil
}

func (s *memStore) CompareAndSwap(_ context.Context, key string, expected, value []byte, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cas++
	if s.failCAS > 0 {
		s.failCAS--
		return false, nil
	}
	current, exists := s.data[key]
	if expected == nil {
		if exists {
			return false, nil
		}
	} else if !exists || !bytes.Equal(current, expected) {
		return false, nil
	}
	s.data[key] = cloneBytes(value)
	return true, nil
}

func (s *memStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
	return nil
}

func (s *memStore) raw(key string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.data[key]
	return cloneBytes(value), ok
}

func (s *memStore) putJSON(t *testing.T, key string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Set(context.Background(), key, data, 0); err != nil {
		t.Fatal(err)
	}
}

func (s *memStore) session(t *testing.T, key string) session {
	t.Helper()
	raw, ok := s.raw(key)
	if !ok {
		t.Fatalf("session key %q missing", key)
	}
	var game session
	if err := json.Unmarshal(raw, &game); err != nil {
		t.Fatalf("decode session %q: %v", key, err)
	}
	return game
}

func (s *memStore) leaderboard(t *testing.T, key string) leaderboard {
	t.Helper()
	raw, ok := s.raw(key)
	if !ok {
		t.Fatalf("leaderboard key %q missing", key)
	}
	var board leaderboard
	if err := json.Unmarshal(raw, &board); err != nil {
		t.Fatalf("decode leaderboard %q: %v", key, err)
	}
	return board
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

func (s *captureSender) texts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]string, 0, len(s.messages))
	for _, message := range s.messages {
		var builder string
		for _, segment := range message.Message {
			if segment.Type == "text" {
				if text, ok := segment.Data["text"].(string); ok {
					builder += text
				}
			}
		}
		result = append(result, builder)
	}
	return result
}

func (s *captureSender) reset() {
	s.mu.Lock()
	s.messages = nil
	s.mu.Unlock()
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

func (r *fakeRenderer) reset() {
	r.mu.Lock()
	r.requests = nil
	r.mu.Unlock()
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

func decodeCard(segment sdk.Segment) ([]byte, string, error) {
	return pluginkit.DecodeCardBytes(segment)
}

type multiRuleRouter struct {
	rules    []sdk.Rule
	handlers map[string]sdk.HandlerFunc
	accept   sdk.AcceptFunc
}

func newMultiRuleRouter() *multiRuleRouter {
	return &multiRuleRouter{handlers: make(map[string]sdk.HandlerFunc)}
}

func (r *multiRuleRouter) Rule(rule sdk.Rule, handler sdk.HandlerFunc) error {
	r.rules = append(r.rules, rule)
	r.handlers[rule.ID] = handler
	return nil
}

func (r *multiRuleRouter) Accept(accept sdk.AcceptFunc) error {
	r.accept = accept
	return nil
}

func (*multiRuleRouter) Task(sdk.Task, sdk.TaskFunc) error { return nil }

type highArbiter struct{}

func (highArbiter) ClaimsText(string) bool           { return true }
func (highArbiter) ClaimsLiteral(string) bool        { return true }
func (highArbiter) ClaimsHigherPriority(string) bool { return true }

const (
	testAccount = int64(9001)
	testGroup   = int64(7001)
)

type testEnv struct {
	t        *testing.T
	now      time.Time
	rng      *scriptedRNG
	store    *memStore
	sender   *captureSender
	renderer *fakeRenderer
	plugin   plugin
	router   *multiRuleRouter
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	env := &testEnv{
		t:        t,
		now:      time.Date(2026, 12, 17, 10, 0, 0, 0, time.FixedZone("CST", 8*3600)),
		rng:      newScripted(0),
		store:    newMemStore(),
		sender:   &captureSender{},
		renderer: &fakeRenderer{},
		router:   newMultiRuleRouter(),
	}
	return env.withRandom(func() Random { return env.rng })
}

func (e *testEnv) withRandom(factory func() Random) *testEnv {
	built := NewWithOptions(Options{
		Now:    func() time.Time { return e.now },
		Random: factory,
	}).(plugin)
	e.plugin = built
	e.router = newMultiRuleRouter()
	if err := built.Register(e.router); err != nil {
		e.t.Fatalf("Register: %v", err)
	}
	return e
}

func (e *testEnv) config(overrides map[string]any) sdk.ConfigView {
	values := map[string]any{
		"enabled":       true,
		"use_picture":   false,
		"round_seconds": 60,
	}
	for key, value := range overrides {
		values[key] = value
	}
	return configWith(values)
}

func (e *testEnv) contextFor(text string, cfg sdk.ConfigView, group, user int64) *sdk.Context {
	messageType := "private"
	if group > 0 {
		messageType = "group"
	}
	event := &sdk.Event{
		SelfID:      testAccount,
		MessageType: messageType,
		GroupID:     group,
		UserID:      user,
		Message:     []sdk.Segment{sdk.Text(text)},
	}
	return &sdk.Context{
		Event:   event,
		Sender:  e.sender,
		Store:   e.store,
		Render:  e.renderer,
		Config:  cfg,
		Runtime: sdk.RuntimeContext{AccountID: testAccount, GroupID: group, UserID: user, MessageType: messageType},
	}
}

func (e *testEnv) call(ruleID string, ctx *sdk.Context) (sdk.Result, error) {
	handler := e.router.handlers[ruleID]
	if handler == nil {
		e.t.Fatalf("missing handler %q", ruleID)
	}
	return handler(context.Background(), ctx)
}

func (e *testEnv) play(text string, cfg sdk.ConfigView, group, user int64) (sdk.Result, error) {
	return e.call("idiom.play", e.contextFor(text, cfg, group, user))
}

func (e *testEnv) direct(text string, cfg sdk.ConfigView, group, user int64) (sdk.Result, error) {
	return e.acceptCall(e.contextFor(text, cfg, group, user))
}

func (e *testEnv) acceptCall(ctx *sdk.Context) (sdk.Result, error) {
	if e.router.accept == nil {
		e.t.Fatal("accept hook not registered")
	}
	decision, err := e.router.accept(context.Background(), ctx)
	if err != nil {
		return sdk.Stop, err
	}
	if decision == sdk.AcceptReturn {
		return sdk.Stop, nil
	}
	return sdk.Next, nil
}

func (e *testEnv) sessionKeyFor(group, user int64) string {
	return sessionKey(testAccount, group, user)
}

func (e *testEnv) boardKeyFor(group, user int64) string {
	return boardKey(testAccount, group, user)
}

func (e *testEnv) loadedSession(group, user int64) session {
	e.t.Helper()
	return e.store.session(e.t, e.sessionKeyFor(group, user))
}

func mustContain(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !bytes.Contains([]byte(text), []byte(want)) {
			t.Fatalf("text missing %q:\n%s", want, text)
		}
	}
}
