package party

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	testAccount int64 = 900001
	testGroup   int64 = 800001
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

type memEntry struct {
	data    []byte
	expires time.Time
}

type memStore struct {
	mu    sync.Mutex
	items map[string]memEntry
}

func newMemStore() *memStore {
	return &memStore{items: map[string]memEntry{}}
}

func (m *memStore) load(key string) ([]byte, bool) {
	entry, ok := m.items[key]
	if !ok {
		return nil, false
	}
	if !entry.expires.IsZero() && !time.Now().Before(entry.expires) {
		delete(m.items, key)
		return nil, false
	}
	return append([]byte(nil), entry.data...), true
}

func (m *memStore) put(key string, data []byte, ttl time.Duration) {
	entry := memEntry{data: append([]byte(nil), data...)}
	if ttl > 0 {
		entry.expires = time.Now().Add(ttl)
	}
	m.items[key] = entry
}

func (m *memStore) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, ok := m.load(key)
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	return data, nil
}

func (m *memStore) Set(_ context.Context, key string, data []byte, ttl time.Duration) error {
	if ttl < 0 {
		return sdk.ErrInvalidTTL
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.put(key, data, ttl)
	return nil
}

func (m *memStore) SetNX(_ context.Context, key string, data []byte, ttl time.Duration) (bool, error) {
	if ttl < 0 {
		return false, sdk.ErrInvalidTTL
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.load(key); ok {
		return false, nil
	}
	m.put(key, data, ttl)
	return true, nil
}

func (m *memStore) CompareAndSwap(_ context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	if ttl < 0 {
		return false, sdk.ErrInvalidTTL
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.load(key)
	if expectedOld == nil {
		if ok {
			return false, nil
		}
	} else {
		if !ok || !bytes.Equal(current, expectedOld) {
			return false, nil
		}
	}
	m.put(key, newValue, ttl)
	return true, nil
}

func (m *memStore) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.items, key)
	return nil
}

func (m *memStore) raw(key string) []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, ok := m.load(key)
	if !ok {
		return nil
	}
	return data
}

func (m *memStore) keys() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	keys := make([]string, 0, len(m.items))
	for key, entry := range m.items {
		if !entry.expires.IsZero() && !now.Before(entry.expires) {
			continue
		}
		keys = append(keys, key)
	}
	return keys
}

type sendAttempt struct {
	hasImage    bool
	messageType string
	deadline    time.Time
	hasDeadline bool
}

func outgoingHasImage(outgoing sdk.Outgoing) bool {
	for _, segment := range outgoing.Message {
		if segment.Type == "image" {
			return true
		}
	}
	return false
}

type fakeSender struct {
	mu          sync.Mutex
	messages    []sdk.Outgoing
	attempts    int
	attemptLog  []sendAttempt
	nextID      int64
	failPrivate bool
	failGroup   bool
	failAll     bool
	failImage   bool
	failErr     error
	failQueue   []error
	// sendHook runs before each send attempt; a non-nil return fails the send.
	sendHook func(sdk.Outgoing) error
	// blockImage makes image sends wait for the send context to expire before
	// failing, simulating a hung media upload that exhausts its budget.
	blockImage bool
	// shouldBlock selects any outgoing message that waits for ctx.Done() and
	// then fails with ctx.Err(); afterBlock runs right after the wait.
	shouldBlock func(sdk.Outgoing) bool
	afterBlock  func()
}

func (s *fakeSender) SendMessage(ctx context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	if s.sendHook != nil {
		if err := s.sendHook(outgoing); err != nil {
			return sdk.SendResult{}, err
		}
	}
	hasImage := outgoingHasImage(outgoing)
	var deadline time.Time
	hasDeadline := false
	if ctx != nil {
		deadline, hasDeadline = ctx.Deadline()
	}
	s.mu.Lock()
	s.attempts++
	s.attemptLog = append(s.attemptLog, sendAttempt{hasImage: hasImage, messageType: outgoing.MessageType, deadline: deadline, hasDeadline: hasDeadline})
	var queuedErr error
	if len(s.failQueue) > 0 {
		queuedErr = s.failQueue[0]
		s.failQueue = s.failQueue[1:]
	}
	fail := queuedErr != nil || s.failAll || (s.failImage && hasImage) || (outgoing.MessageType == "private" && s.failPrivate) || (outgoing.MessageType == "group" && s.failGroup)
	failErr := queuedErr
	if failErr == nil {
		failErr = s.failErr
	}
	if failErr == nil {
		failErr = errors.New("fake send failure")
	}
	blockImage := s.blockImage
	blockFunc := s.shouldBlock
	afterBlock := s.afterBlock
	s.mu.Unlock()
	if fail {
		return sdk.SendResult{}, failErr
	}
	if ctx != nil && ((blockImage && hasImage) || (blockFunc != nil && blockFunc(outgoing))) {
		<-ctx.Done()
		if afterBlock != nil {
			afterBlock()
		}
		return sdk.SendResult{}, ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	outgoing.Message = append([]sdk.Segment(nil), outgoing.Message...)
	s.messages = append(s.messages, outgoing)
	return sdk.SendResult{MessageID: s.nextID}, nil
}

func (s *fakeSender) attemptsSnapshot() []sendAttempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sendAttempt(nil), s.attemptLog...)
}

func (*fakeSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *fakeSender) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = nil
}

func (s *fakeSender) snapshot() []sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdk.Outgoing(nil), s.messages...)
}

func (s *fakeSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

func (s *fakeSender) last() sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.messages) == 0 {
		return sdk.Outgoing{}
	}
	return s.messages[len(s.messages)-1]
}

func (s *fakeSender) lastMessageID() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nextID
}

func messageText(outgoing sdk.Outgoing) string {
	var builder strings.Builder
	for _, segment := range outgoing.Message {
		switch segment.Type {
		case "text":
			text, _ := segment.Data["text"].(string)
			builder.WriteString(text)
		case "at":
			qq, _ := segment.Data["qq"].(string)
			builder.WriteString("@" + qq)
		case "image":
			builder.WriteString("[image]")
		}
	}
	return builder.String()
}

func lastText(sender *fakeSender) string {
	return messageText(sender.last())
}

func allTexts(sender *fakeSender) []string {
	outgoings := sender.snapshot()
	texts := make([]string, 0, len(outgoings))
	for _, outgoing := range outgoings {
		texts = append(texts, messageText(outgoing))
	}
	return texts
}

type fakeRenderer struct {
	mu             sync.Mutex
	requests       []sdk.RenderRequest
	outcome        func(sdk.RenderRequest) sdk.RenderOutcome
	data           []byte
	blockUntilDone bool
	onBlockEnd     func()
}

func (f *fakeRenderer) Render(ctx context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	f.RenderWithFallback(ctx, request)
	return sdk.RenderImage{Data: testCardPNG(), Width: request.Options.Width, Height: request.Options.Height, Format: "png"}, nil
}

func (f *fakeRenderer) RenderWithFallback(ctx context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	f.mu.Lock()
	f.requests = append(f.requests, request)
	outcome := f.outcome
	data := f.data
	block := f.blockUntilDone
	onEnd := f.onBlockEnd
	f.mu.Unlock()
	if block && ctx != nil {
		<-ctx.Done()
		if onEnd != nil {
			onEnd()
		}
		return sdk.RenderOutcome{Text: "offline"}
	}
	if outcome != nil {
		return outcome(request)
	}
	if len(data) == 0 {
		data = testCardPNG()
	}
	return sdk.RenderOutcome{Image: &sdk.RenderImage{
		Data: append([]byte(nil), data...), Width: request.Options.Width, Height: request.Options.Height, Format: "png",
	}}
}

func (f *fakeRenderer) snapshot() []sdk.RenderRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sdk.RenderRequest(nil), f.requests...)
}

func testCardPNG() []byte {
	picture := image.NewRGBA(image.Rect(0, 0, 4, 4))
	picture.Set(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		return []byte{0x89, 'P', 'N', 'G'}
	}
	return buffer.Bytes()
}

type fakeArbiter struct {
	higher bool
}

func (a *fakeArbiter) ClaimsText(string) bool           { return a.higher }
func (a *fakeArbiter) ClaimsLiteral(string) bool        { return a.higher }
func (a *fakeArbiter) ClaimsHigherPriority(string) bool { return a.higher }

type fakeRule struct {
	rule    sdk.Rule
	pattern *regexp.Regexp
	handler sdk.HandlerFunc
}

type fakeTask struct {
	task sdk.Task
	fn   sdk.TaskFunc
}

type fakeRouter struct {
	rules []fakeRule
	tasks map[string]fakeTask
	seen  map[string]bool
}

func newFakeRouter() *fakeRouter {
	return &fakeRouter{tasks: map[string]fakeTask{}, seen: map[string]bool{}}
}

func (r *fakeRouter) Rule(rule sdk.Rule, handler sdk.HandlerFunc) error {
	if r.seen[rule.ID] {
		return fmt.Errorf("duplicate rule id %q", rule.ID)
	}
	compiled, err := regexp.Compile(rule.Pattern)
	if err != nil {
		return fmt.Errorf("rule %s: %w", rule.ID, err)
	}
	r.seen[rule.ID] = true
	r.rules = append(r.rules, fakeRule{rule: rule, pattern: compiled, handler: handler})
	return nil
}

func (r *fakeRouter) Accept(sdk.AcceptFunc) error { return nil }

func (r *fakeRouter) Task(task sdk.Task, fn sdk.TaskFunc) error {
	if _, ok := r.tasks[task.ID]; ok {
		return fmt.Errorf("duplicate task id %q", task.ID)
	}
	r.tasks[task.ID] = fakeTask{task: task, fn: fn}
	return nil
}

func (r *fakeRouter) rule(id string) (fakeRule, bool) {
	for _, item := range r.rules {
		if item.rule.ID == id {
			return item, true
		}
	}
	return fakeRule{}, false
}

type harness struct {
	t            *testing.T
	p            *plugin
	store        *memStore
	router       *fakeRouter
	sender       *fakeSender
	arbiter      *fakeArbiter
	render       *fakeRenderer
	useRender    bool
	now          time.Time
	cfg          map[string]json.RawMessage
	names        map[int64]string
	perms        sdk.Permissions
	backgroundFn func(context.Context, BackgroundImageRequest) BackgroundImage

	randMu      sync.Mutex
	randSeq     []int
	randCounter int
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	loc := time.FixedZone("CST", 8*3600)
	h := &harness{
		t:       t,
		store:   newMemStore(),
		sender:  &fakeSender{},
		arbiter: &fakeArbiter{},
		now:     time.Date(2026, 12, 15, 10, 0, 0, 0, loc),
		cfg:     map[string]json.RawMessage{},
		names:   map[int64]string{},
	}
	h.p = NewWithOptions(Options{
		Now:      func() time.Time { return h.now },
		Location: loc,
		Rand:     h.randInt,
		BackgroundImageWithOrigin: func(ctx context.Context, request BackgroundImageRequest) BackgroundImage {
			if h.backgroundFn != nil {
				return h.backgroundFn(ctx, request)
			}
			return BackgroundImage{}
		},
	}).(*plugin)
	h.router = newFakeRouter()
	if err := h.p.Register(h.router); err != nil {
		t.Fatalf("Register: %v", err)
	}
	return h
}

func (h *harness) randInt(n int) int {
	if n <= 0 {
		return 0
	}
	h.randMu.Lock()
	defer h.randMu.Unlock()
	if len(h.randSeq) > 0 {
		value := h.randSeq[0]
		h.randSeq = h.randSeq[1:]
		value %= n
		if value < 0 {
			value += n
		}
		return value
	}
	h.randCounter++
	return (h.randCounter*7 + 3) % n
}

func (h *harness) setRandSequence(values ...int) {
	h.randMu.Lock()
	defer h.randMu.Unlock()
	h.randSeq = append([]int(nil), values...)
}

func (h *harness) installRenderer() *fakeRenderer {
	if h.render == nil {
		h.render = &fakeRenderer{}
	}
	h.useRender = true
	return h.render
}

func (h *harness) setConfigBool(key string, value bool) {
	raw, _ := json.Marshal(value)
	h.cfg[key] = raw
}

func (h *harness) setConfigRaw(key, raw string) {
	h.cfg[key] = json.RawMessage(raw)
}

func (h *harness) configView() sdk.ConfigView {
	if len(h.cfg) == 0 {
		return nil
	}
	return mapConfigView(h.cfg)
}

func (h *harness) nameOf(user int64) string {
	if name, ok := h.names[user]; ok {
		return name
	}
	return fmt.Sprintf("玩家%d", user)
}

func (h *harness) contextWithSegments(user, group int64, segments ...sdk.Segment) *sdk.Context {
	messageType := "group"
	if group <= 0 {
		messageType = "private"
	}
	event := &sdk.Event{
		SelfID: testAccount, MessageType: messageType, UserID: user, GroupID: group,
		Message: segments,
		Sender:  sdk.SenderInfo{UserID: user, Card: h.nameOf(user), Nickname: h.nameOf(user)},
	}
	var renderer sdk.Renderer
	if h.useRender && h.render != nil {
		renderer = h.render
	}
	return &sdk.Context{
		Event:       event,
		Sender:      h.sender,
		Store:       h.store,
		Config:      h.configView(),
		Render:      renderer,
		Commands:    h.arbiter,
		Runtime:     sdk.RuntimeContext{AccountID: testAccount, GroupID: group, UserID: user, MessageType: messageType},
		Permissions: h.perms,
	}
}

func (h *harness) context(user, group int64, text string) *sdk.Context {
	return h.contextWithSegments(user, group, sdk.Text(text))
}

func (h *harness) run(ctx *sdk.Context) (sdk.Result, error) {
	text := pluginkit.CommandText(ctx.Event)
	for _, item := range h.router.rules {
		if item.rule.Event != "" && item.rule.Event != "message" {
			continue
		}
		if item.pattern.MatchString(text) {
			return item.handler(context.Background(), ctx)
		}
	}
	return sdk.Next, nil
}

func (h *harness) send(user, group int64, text string) (sdk.Result, error) {
	return h.run(h.context(user, group, text))
}

func (h *harness) taskContext() *sdk.TaskContext {
	var renderer sdk.Renderer
	if h.useRender && h.render != nil {
		renderer = h.render
	}
	return &sdk.TaskContext{
		PluginID: PluginID,
		Sender:   h.sender,
		Store:    h.store,
		Config:   h.configView(),
		Render:   renderer,
		Commands: h.arbiter,
	}
}

func (h *harness) tick() error {
	h.t.Helper()
	task, ok := h.router.tasks["party.timers"]
	if !ok {
		h.t.Fatal("party.timers task is not registered")
	}
	return task.fn(context.Background(), h.taskContext())
}

func (h *harness) gameRaw(kind string) []byte {
	return h.store.raw(gameKey(kind, testAccount, testGroup))
}

func (h *harness) decodeDice() diceGame {
	h.t.Helper()
	raw := h.gameRaw("dice")
	if raw == nil {
		h.t.Fatal("no dice game state")
	}
	game, ok := decodeDiceGame(raw)
	if !ok {
		h.t.Fatal("dice game state does not decode")
	}
	return game
}

func (h *harness) decodeGuess() guessGame {
	h.t.Helper()
	raw := h.gameRaw("guess")
	if raw == nil {
		h.t.Fatal("no guess game state")
	}
	game, ok := decodeGuessGame(raw)
	if !ok {
		h.t.Fatal("guess game state does not decode")
	}
	return game
}

func (h *harness) decodeTrivia() triviaGame {
	h.t.Helper()
	raw := h.gameRaw("trivia")
	if raw == nil {
		h.t.Fatal("no trivia game state")
	}
	game, ok := decodeTriviaGame(raw)
	if !ok {
		h.t.Fatal("trivia game state does not decode")
	}
	return game
}

func (h *harness) decodeStory() storyGame {
	h.t.Helper()
	raw := h.gameRaw("story")
	if raw == nil {
		h.t.Fatal("no story game state")
	}
	game, ok := decodeStoryGame(raw)
	if !ok {
		h.t.Fatal("story game state does not decode")
	}
	return game
}

func (h *harness) timers() []timerItem {
	h.t.Helper()
	_, list, err := loadTimers(context.Background(), h.store)
	if err != nil {
		h.t.Fatalf("loadTimers: %v", err)
	}
	return list
}

func mustStop(t *testing.T, result sdk.Result, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if result != sdk.Stop {
		t.Fatalf("result = %v, want sdk.Stop", result)
	}
}

func mustSilent(t *testing.T, result sdk.Result, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if result != sdk.Next {
		t.Fatalf("result = %v, want sdk.Next", result)
	}
}

func mustContain(t *testing.T, text, want string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Fatalf("text %q does not contain %q", text, want)
	}
}

func mustNotContain(t *testing.T, text, banned string) {
	t.Helper()
	if strings.Contains(text, banned) {
		t.Fatalf("text %q unexpectedly contains %q", text, banned)
	}
}

// seedGame writes a raw game value through the store for focused branch tests.
func seedGame[T any](t *testing.T, h *harness, kind string, game T, ttl time.Duration) {
	t.Helper()
	raw, err := json.Marshal(game)
	if err != nil {
		t.Fatalf("marshal seed: %v", err)
	}
	if err := h.store.Set(context.Background(), gameKey(kind, testAccount, testGroup), raw, ttl); err != nil {
		t.Fatalf("seed store: %v", err)
	}
}
