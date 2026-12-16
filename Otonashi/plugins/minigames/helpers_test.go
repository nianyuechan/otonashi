package minigames

import (
	"bytes"
	"context"
	"encoding/base64"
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

	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	mgAccount int64 = 9001
	mgGroup   int64 = 7001
	mgUser    int64 = 3001
)

type mgConfigView map[string]json.RawMessage

func (mgConfigView) Revision() uint64 { return 1 }
func (v mgConfigView) Get(key string) (json.RawMessage, bool) {
	raw, ok := v[key]
	if !ok {
		return nil, false
	}
	return append(json.RawMessage(nil), raw...), true
}

func mgFullConfig() map[string]json.RawMessage {
	return map[string]json.RawMessage{
		"enabled":           json.RawMessage("true"),
		"use_picture":       json.RawMessage("true"),
		"rps_enabled":       json.RawMessage("true"),
		"memory_enabled":    json.RawMessage("true"),
		"blackjack_enabled": json.RawMessage("true"),
		"seecolor_enabled":  json.RawMessage("true"),
	}
}

func mgSetBool(cfg map[string]json.RawMessage, key string, value bool) {
	raw, _ := json.Marshal(value)
	cfg[key] = raw
}

type mgSendAttempt struct {
	hasImage    bool
	deadline    time.Time
	hasDeadline bool
}

type mgSender struct {
	mu         sync.Mutex
	messages   []sdk.Outgoing
	attemptLog []mgSendAttempt
	nextID     int64
	fail       error
	failQueue  []error
	sendHook   func(sdk.Outgoing) error
}

func (s *mgSender) SendMessage(ctx context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	if s.sendHook != nil {
		if err := s.sendHook(outgoing); err != nil {
			return sdk.SendResult{}, err
		}
	}
	hasImage := outgoingHasImageForTest(outgoing)
	var deadline time.Time
	hasDeadline := false
	if ctx != nil {
		deadline, hasDeadline = ctx.Deadline()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attemptLog = append(s.attemptLog, mgSendAttempt{hasImage: hasImage, deadline: deadline, hasDeadline: hasDeadline})
	if len(s.failQueue) > 0 {
		err := s.failQueue[0]
		s.failQueue = s.failQueue[1:]
		if err != nil {
			return sdk.SendResult{}, err
		}
	} else if s.fail != nil {
		return sdk.SendResult{}, s.fail
	}
	s.nextID++
	outgoing.Message = append([]sdk.Segment(nil), outgoing.Message...)
	s.messages = append(s.messages, outgoing)
	return sdk.SendResult{MessageID: s.nextID}, nil
}

func (s *mgSender) attemptsSnapshot() []mgSendAttempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]mgSendAttempt(nil), s.attemptLog...)
}

func (*mgSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *mgSender) snapshot() []sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdk.Outgoing(nil), s.messages...)
}

func (s *mgSender) last() sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.messages) == 0 {
		return sdk.Outgoing{}
	}
	return s.messages[len(s.messages)-1]
}

func (s *mgSender) lastMessageID() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nextID
}

func (s *mgSender) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = nil
}

func mgOutgoingText(out sdk.Outgoing) string {
	var builder strings.Builder
	for _, segment := range out.Message {
		if segment.Type == "text" {
			if text, ok := segment.Data["text"].(string); ok {
				builder.WriteString(text)
			}
		} else if segment.Type == "at" {
			if qq, ok := segment.Data["qq"].(string); ok {
				builder.WriteString("@" + qq)
			}
		} else if segment.Type == "image" {
			builder.WriteString("[image]")
		}
	}
	return builder.String()
}

func mgOutgoingImage(t *testing.T, out sdk.Outgoing) []byte {
	t.Helper()
	for _, segment := range out.Message {
		if segment.Type == "image" {
			decoded, _, err := pluginkit.DecodeCardBytes(segment)
			if err != nil {
				t.Fatalf("DecodeCardBytes: %v", err)
			}
			return decoded
		}
	}
	return nil
}

func mgOutgoingImageFormat(t *testing.T, out sdk.Outgoing) ([]byte, string) {
	t.Helper()
	for _, segment := range out.Message {
		if segment.Type == "image" {
			decoded, format, err := pluginkit.DecodeCardBytes(segment)
			if err != nil {
				t.Fatalf("DecodeCardBytes: %v", err)
			}
			return decoded, format
		}
	}
	t.Fatalf("no image segment in %+v", out.Message)
	return nil, ""
}

type mgRenderer struct {
	mu             sync.Mutex
	requests       []sdk.RenderRequest
	outcome        func(sdk.RenderRequest) sdk.RenderOutcome
	data           []byte
	blockUntilDone bool
	onBlockEnd     func()
}

func (r *mgRenderer) Render(ctx context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	r.RenderWithFallback(ctx, request)
	return sdk.RenderImage{Data: mgPNG(), Width: request.Options.Width, Height: request.Options.Height, Format: "png"}, nil
}

func (r *mgRenderer) RenderWithFallback(ctx context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	r.mu.Lock()
	r.requests = append(r.requests, request)
	outcome := r.outcome
	data := r.data
	block := r.blockUntilDone
	onEnd := r.onBlockEnd
	r.mu.Unlock()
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
		data = mgPNG()
	}
	return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: append([]byte(nil), data...), Width: request.Options.Width, Height: request.Options.Height, Format: "png"}}
}

func (r *mgRenderer) snapshot() []sdk.RenderRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]sdk.RenderRequest(nil), r.requests...)
}

func mgPNG() []byte {
	picture := image.NewRGBA(image.Rect(0, 0, 4, 4))
	picture.Set(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var buffer bytes.Buffer
	_ = png.Encode(&buffer, picture)
	return buffer.Bytes()
}

func mgNoisyPNG(width, height int) []byte {
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	state := uint32(2463534242)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			state ^= state << 13
			state ^= state >> 17
			state ^= state << 5
			picture.SetRGBA(x, y, color.RGBA{R: uint8(state), G: uint8(state >> 8), B: uint8(state >> 16), A: 255})
		}
	}
	var buffer bytes.Buffer
	_ = png.Encode(&buffer, picture)
	return buffer.Bytes()
}

type mgRule struct {
	rule    sdk.Rule
	handler sdk.HandlerFunc
	pattern *regexp.Regexp
}

type mgTask struct {
	task sdk.Task
	fn   sdk.TaskFunc
}

type mgRouter struct {
	rules   []mgRule
	tasks   map[string]mgTask
	accepts []sdk.AcceptFunc
}

func newMGRouter() *mgRouter {
	return &mgRouter{tasks: map[string]mgTask{}}
}

func (r *mgRouter) Rule(rule sdk.Rule, handler sdk.HandlerFunc) error {
	compiled, err := regexp.Compile(rule.Pattern)
	if err != nil {
		return err
	}
	r.rules = append(r.rules, mgRule{rule: rule, handler: handler, pattern: compiled})
	return nil
}

func (r *mgRouter) Accept(fn sdk.AcceptFunc) error {
	r.accepts = append(r.accepts, fn)
	return nil
}

func (r *mgRouter) Task(task sdk.Task, fn sdk.TaskFunc) error {
	r.tasks[task.ID] = mgTask{task: task, fn: fn}
	return nil
}

type mgHarness struct {
	t         *testing.T
	p         plugin
	store     sdk.KVStore
	sender    *mgSender
	renderer  *mgRenderer
	router    *mgRouter
	now       time.Time
	cfg       map[string]json.RawMessage
	bg        BackgroundImage
	bgEnabled bool
	bgReq     []BackgroundImageRequest
	randMu    sync.Mutex
	randSeq   []int
	randCount int
}

func newMGHarness(t *testing.T) *mgHarness {
	t.Helper()
	return newMGHarnessWith(t, nil)
}

// newMGHarnessWith lets a test adjust unexported plugin budget overrides
// before Register captures the plugin value in the task handler.
func newMGHarnessWith(t *testing.T, configure func(*plugin)) *mgHarness {
	t.Helper()
	loc := time.FixedZone("CST", 8*3600)
	h := &mgHarness{
		t:        t,
		store:    storage.NewMemory().Scope(PluginID),
		sender:   &mgSender{},
		renderer: &mgRenderer{},
		router:   newMGRouter(),
		now:      time.Date(2026, 12, 15, 10, 0, 0, 0, loc),
		cfg:      mgFullConfig(),
	}
	h.p = NewWithOptions(Options{
		Now:      func() time.Time { return h.now },
		Location: loc,
		Rand:     h.randInt,
		BackgroundImageWithOrigin: func(_ context.Context, request BackgroundImageRequest) BackgroundImage {
			h.bgReq = append(h.bgReq, request)
			if h.bgEnabled {
				return h.bg
			}
			return BackgroundImage{}
		},
	}).(plugin)
	if configure != nil {
		configure(&h.p)
	}
	if err := h.p.Register(h.router); err != nil {
		t.Fatalf("Register: %v", err)
	}
	return h
}

func (h *mgHarness) randInt(n int) int {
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
	h.randCount++
	return (h.randCount*7 + 3) % n
}

func (h *mgHarness) setRandSequence(values ...int) {
	h.randMu.Lock()
	defer h.randMu.Unlock()
	h.randSeq = append([]int(nil), values...)
}

func (h *mgHarness) contextFor(user, group int64, text string, card, nickname string) *sdk.Context {
	messageType := "group"
	if group <= 0 {
		messageType = "private"
	}
	event := &sdk.Event{
		SelfID: mgAccount, PostType: "message", MessageType: messageType, GroupID: group, UserID: user,
		Message: []sdk.Segment{sdk.Text(text)},
		Sender:  sdk.SenderInfo{UserID: user, Card: card, Nickname: nickname},
	}
	return &sdk.Context{
		Event:   event,
		Sender:  h.sender,
		Store:   h.store,
		Render:  h.renderer,
		Config:  mgConfigView(h.cfg),
		Runtime: sdk.RuntimeContext{AccountID: mgAccount, GroupID: group, UserID: user, MessageType: messageType},
	}
}

func (h *mgHarness) context(user, group int64, text string) *sdk.Context {
	return h.contextFor(user, group, text, "", "")
}

func (h *mgHarness) accept(ctx context.Context, c *sdk.Context) (sdk.AcceptDecision, error) {
	for _, fn := range h.router.accepts {
		decision, err := fn(ctx, c)
		if err != nil || decision != sdk.AcceptNextPlugin {
			return decision, err
		}
	}
	return sdk.AcceptNextPlugin, nil
}

func (h *mgHarness) dispatch(ctx *sdk.Context) (sdk.Result, error) {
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

func (h *mgHarness) send(user int64, text string) (sdk.Result, error) {
	return h.dispatch(h.context(user, mgGroup, text))
}

func (h *mgHarness) sendPrivate(user int64, text string) (sdk.Result, error) {
	return h.dispatch(h.context(user, 0, text))
}

func (h *mgHarness) doSend(user int64, text string) {
	h.t.Helper()
	result, err := h.send(user, text)
	mgMustStop(h.t, result, err)
}

func (h *mgHarness) doSendPrivate(user int64, text string) {
	h.t.Helper()
	result, err := h.sendPrivate(user, text)
	mgMustStop(h.t, result, err)
}

func (h *mgHarness) taskContext() *sdk.TaskContext {
	return &sdk.TaskContext{
		PluginID: PluginID,
		Sender:   h.sender,
		Store:    h.store,
		Config:   mgConfigView(h.cfg),
		Render:   h.renderer,
	}
}

func (h *mgHarness) tick() error {
	h.t.Helper()
	task, ok := h.router.tasks["minigames.timers"]
	if !ok {
		h.t.Fatal("minigames.timers not registered")
	}
	return task.fn(context.Background(), h.taskContext())
}

func (h *mgHarness) timers() []timerItem {
	h.t.Helper()
	_, list, err := loadTimers(context.Background(), h.store)
	if err != nil {
		h.t.Fatalf("loadTimers: %v", err)
	}
	return list
}

func (h *mgHarness) quoteContext(messageID, user, group int64, text string) *sdk.Context {
	messageType := "group"
	if group <= 0 {
		messageType = "private"
	}
	event := &sdk.Event{
		SelfID: mgAccount, PostType: "message", MessageType: messageType, GroupID: group, UserID: user,
		Message: []sdk.Segment{sdk.Reply(messageID), sdk.Text(text)},
	}
	return &sdk.Context{
		Event:   event,
		Sender:  h.sender,
		Store:   h.store,
		Render:  h.renderer,
		Config:  mgConfigView(h.cfg),
		Runtime: sdk.RuntimeContext{AccountID: mgAccount, GroupID: group, UserID: user, MessageType: messageType},
	}
}

func (h *mgHarness) putJSON(key string, value any, ttl time.Duration) {
	h.t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		h.t.Fatalf("marshal %s: %v", key, err)
	}
	if err := h.store.Set(context.Background(), key, raw, ttl); err != nil {
		h.t.Fatalf("set %s: %v", key, err)
	}
}

func (h *mgHarness) getJSON(key string, dst any) bool {
	h.t.Helper()
	raw, err := loadRaw(context.Background(), h.store, key)
	if err != nil {
		h.t.Fatalf("loadRaw %s: %v", key, err)
	}
	if raw == nil {
		return false
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		h.t.Fatalf("unmarshal %s: %v (%s)", key, err, raw)
	}
	return true
}

func mgMustContain(t *testing.T, text, want string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Fatalf("text %q does not contain %q", text, want)
	}
}

func mgMustStop(t *testing.T, result sdk.Result, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if result != sdk.Stop {
		t.Fatalf("result = %v, want Stop", result)
	}
}

func mgMustSilent(t *testing.T, result sdk.Result, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if result != sdk.Next {
		t.Fatalf("result = %v, want Next", result)
	}
}

func mgDataURI(data []byte) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
}

func mgDecodeBase64Image(t *testing.T, file string) []byte {
	t.Helper()
	if !strings.HasPrefix(file, "base64://") {
		t.Fatalf("not an inline image: %q", file)
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(file, "base64://"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

var errFake = errors.New("fake failure")

func mgFmt(format string, args ...any) string { return fmt.Sprintf(format, args...) }
