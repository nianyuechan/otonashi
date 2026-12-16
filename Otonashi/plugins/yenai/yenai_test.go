package yenai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type fakeConfig struct {
	values map[string]json.RawMessage
}

func newFakeConfig(values map[string]any) *fakeConfig {
	cfg := &fakeConfig{values: map[string]json.RawMessage{}}
	for key, value := range values {
		raw, _ := json.Marshal(value)
		cfg.values[key] = raw
	}
	return cfg
}

func (f *fakeConfig) Revision() uint64 { return 1 }
func (f *fakeConfig) Get(key string) (json.RawMessage, bool) {
	value, ok := f.values[key]
	return value, ok
}

type fakeStore struct {
	mu   sync.Mutex
	data map[string][]byte
	ttl  map[string]time.Duration
	cas  int
}

// The fake must satisfy the same interface the production store does; two
// adjacent []byte parameters cannot be told apart by the compiler, so the real
// storage end-to-end test in internal/app covers the semantics.
var _ sdk.KVStore = (*fakeStore)(nil)

func newFakeStore() *fakeStore {
	return &fakeStore{data: map[string][]byte{}, ttl: map[string]time.Duration{}}
}

func (s *fakeStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.data[key]
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), value...), nil
}

func (s *fakeStore) Set(_ context.Context, key string, value []byte, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[key] = append([]byte(nil), value...)
	s.ttl[key] = ttl
	return nil
}

func (s *fakeStore) SetNX(_ context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.data[key]; exists {
		return false, nil
	}
	s.data[key] = append([]byte(nil), value...)
	s.ttl[key] = ttl
	return true, nil
}

// CompareAndSwap mirrors the SDK contract exactly: expectedOld decides the
// condition (nil means "must be absent") and newValue is what gets stored. The
// parameters are named after the interface so a swapped call site cannot hide
// behind a swapped fake again (ADR 0026 §3).
func (s *fakeStore) CompareAndSwap(_ context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cas++
	current, exists := s.data[key]
	if expectedOld == nil {
		if exists {
			return false, nil
		}
	} else if !exists || !bytes.Equal(current, expectedOld) {
		return false, nil
	}
	s.data[key] = append([]byte(nil), newValue...)
	s.ttl[key] = ttl
	return true, nil
}

func (s *fakeStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
	delete(s.ttl, key)
	return nil
}

func (s *fakeStore) ttlOf(key string) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ttl[key]
}

type fakeSender struct {
	mu         sync.Mutex
	outgoing   []sdk.Outgoing
	pokes      []sdk.Poke
	deleted    []int64
	forwardErr error
	deleteFail map[int64]error
}

func (s *fakeSender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outgoing = append(s.outgoing, outgoing)
	return sdk.SendResult{MessageID: int64(len(s.outgoing))}, nil
}

// nonTextFailingSender rejects any direct send that carries a non-text segment,
// which models an expired image URL without breaking the plain text header.
type nonTextFailingSender struct{ sender *fakeSender }

func (s nonTextFailingSender) SendMessage(ctx context.Context, out sdk.Outgoing) (sdk.SendResult, error) {
	for _, segment := range out.Message {
		if segment.Type != "text" {
			return sdk.SendResult{}, errors.New("direct send failed")
		}
	}
	return s.sender.SendMessage(ctx, out)
}

func (s nonTextFailingSender) DeleteMessage(ctx context.Context, messageID int64) error {
	return s.sender.DeleteMessage(ctx, messageID)
}

func (s *fakeSender) DeleteMessage(_ context.Context, messageID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err, ok := s.deleteFail[messageID]; ok {
		return err
	}
	s.deleted = append(s.deleted, messageID)
	return nil
}

func (s *fakeSender) SendForwardMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.forwardErr != nil {
		return sdk.SendResult{}, s.forwardErr
	}
	s.outgoing = append(s.outgoing, outgoing)
	return sdk.SendResult{MessageID: int64(len(s.outgoing))}, nil
}

func (s *fakeSender) SendPoke(_ context.Context, poke sdk.Poke) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pokes = append(s.pokes, poke)
	return nil
}

func (s *fakeSender) last() sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.outgoing) == 0 {
		return sdk.Outgoing{}
	}
	return s.outgoing[len(s.outgoing)-1]
}

type fakeQuerier struct {
	login       sdk.LoginInfo
	members     []sdk.GroupMemberInfo
	member      sdk.GroupMemberInfo
	byUser      map[int64]sdk.GroupMemberInfo
	messages    map[int64]sdk.MessageRecord
	messageErr  error
	memberCalls []int64
	err         error
	listErr     error
}

func (q *fakeQuerier) GetLoginInfo(context.Context) (sdk.LoginInfo, error) {
	if q.err != nil {
		return sdk.LoginInfo{}, q.err
	}
	return q.login, nil
}

func (q *fakeQuerier) GetMessage(_ context.Context, messageID int64) (sdk.MessageRecord, error) {
	if q.messageErr != nil {
		return sdk.MessageRecord{}, q.messageErr
	}
	if record, ok := q.messages[messageID]; ok {
		return record, nil
	}
	return sdk.MessageRecord{}, q.err
}

func (q *fakeQuerier) GetGroupMemberInfo(_ context.Context, groupID, userID int64) (sdk.GroupMemberInfo, error) {
	q.memberCalls = append(q.memberCalls, groupID)
	if q.err != nil {
		return sdk.GroupMemberInfo{}, q.err
	}
	// byUser lets one test distinguish the recall victim from the operator;
	// member stays the catch-all for the legacy single-answer fakes.
	if info, ok := q.byUser[userID]; ok {
		return info, nil
	}
	return q.member, nil
}

func (q *fakeQuerier) GetGroupMemberList(context.Context, int64) ([]sdk.GroupMemberInfo, error) {
	if q.listErr != nil {
		return nil, q.listErr
	}
	return append([]sdk.GroupMemberInfo(nil), q.members...), nil
}

type fakeRenderer struct {
	mu       sync.Mutex
	requests []sdk.RenderRequest
	image    *sdk.RenderImage
}

func (r *fakeRenderer) Render(context.Context, sdk.RenderRequest) (sdk.RenderImage, error) {
	return sdk.RenderImage{}, errors.New("not used")
}

func (r *fakeRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, request)
	if r.image != nil {
		return sdk.RenderOutcome{Image: r.image}
	}
	return sdk.RenderOutcome{Text: "render fallback"}
}

type fakeArbiter struct{ claimed bool }

func (a *fakeArbiter) ClaimsText(string) bool           { return a.claimed }
func (a *fakeArbiter) ClaimsLiteral(string) bool        { return a.claimed }
func (a *fakeArbiter) ClaimsHigherPriority(string) bool { return a.claimed }

type fakeRouter struct{ rules []sdk.Rule }

func (r *fakeRouter) Rule(rule sdk.Rule, _ sdk.HandlerFunc) error {
	r.rules = append(r.rules, rule)
	return nil
}
func (r *fakeRouter) Accept(sdk.AcceptFunc) error       { return nil }
func (r *fakeRouter) Task(sdk.Task, sdk.TaskFunc) error { return nil }

func newContext(event *sdk.Event, sender *fakeSender, store *fakeStore, config sdk.ConfigView) *sdk.Context {
	if event == nil {
		event = &sdk.Event{PostType: "message", MessageType: "group", GroupID: 200, UserID: 100, SelfID: 1}
	}
	if event.Message == nil {
		event.Message = []sdk.Segment{}
	}
	return &sdk.Context{
		Event:   event,
		Sender:  sender,
		Query:   &fakeQuerier{},
		Render:  &fakeRenderer{},
		Store:   store,
		Config:  config,
		Runtime: sdk.RuntimeContext{AccountID: 1, GroupID: event.GroupID, UserID: event.UserID},
	}
}

func textEvent(text string) *sdk.Event {
	return &sdk.Event{
		PostType: "message", MessageType: "group", GroupID: 200, UserID: 100, SelfID: 1,
		Message: []sdk.Segment{sdk.Text(text)},
	}
}

func textOf(out sdk.Outgoing) string {
	var b strings.Builder
	for _, segment := range out.Message {
		if segment.Type == "text" {
			if value, ok := segment.Data["text"].(string); ok {
				b.WriteString(value)
			}
		}
	}
	return b.String()
}

func seedRecall(t *testing.T, store *fakeStore, account, messageID int64, segments []sdk.Segment) {
	t.Helper()
	payload, err := json.Marshal(segments)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(context.Background(), recallKey(account, messageID), payload, time.Minute); err != nil {
		t.Fatal(err)
	}
}

func countOutgoing(outgoing []sdk.Outgoing, target int64, kind string) int {
	count := 0
	for _, out := range outgoing {
		if out.UserID != target {
			continue
		}
		if kind == "text" && len(out.Message) == 1 && out.Message[0].Type == "text" {
			count++
		}
		if kind == "forward" && len(out.Message) == 1 && out.Message[0].Type == "forward" {
			count++
		}
	}
	return count
}

type messageOnlySender struct{ sender *fakeSender }

func (s messageOnlySender) SendMessage(ctx context.Context, out sdk.Outgoing) (sdk.SendResult, error) {
	return s.sender.SendMessage(ctx, out)
}

func (s messageOnlySender) DeleteMessage(ctx context.Context, messageID int64) error {
	return s.sender.DeleteMessage(ctx, messageID)
}

func TestDescriptorsAndSchemas(t *testing.T) {
	cases := []struct {
		plugin sdk.Plugin
		id     string
	}{
		{NewAssistant(), AssistantID},
		{NewState(), StateID},
		{NewNSFW(), NSFWID},
	}
	for _, tc := range cases {
		if got := tc.plugin.Descriptor().ID; got != tc.id {
			t.Fatalf("descriptor id = %q, want %q", got, tc.id)
		}
	}
	nsfwSchema := NewNSFW().(sdk.ConfigSchemaProvider).ConfigSchema()
	secrets := map[string]bool{}
	for _, field := range nsfwSchema.Fields {
		if field.Secret {
			secrets[field.Key] = true
		}
		if field.Key == "enabled" && field.Default != false {
			t.Fatalf("NSFW must default off, got %#v", field.Default)
		}
	}
	for _, key := range []string{"api_token", "pixiv_token", "bika_username", "bika_password"} {
		if !secrets[key] {
			t.Fatalf("NSFW secret field %q is not marked Secret", key)
		}
	}
}

func TestRequestLedgerUsesCompareAndSwapAndDeduplicates(t *testing.T) {
	store := newFakeStore()
	cfg := newFakeConfig(map[string]any{"enabled": true, "on_request": true, "notify_enabled": false})
	sender := &fakeSender{}
	plugin := &assistantPlugin{}
	event := &sdk.Event{PostType: "request", RequestType: "friend", UserID: 300, Flag: "flag-1", Comment: "hi", Time: 100}
	c := newContext(event, sender, store, cfg)
	// notify_enabled is false here: the ledger must still be written, but the
	// rule sends nothing and therefore must not report a trigger.
	for _, want := range []sdk.Result{sdk.Next, sdk.Next} {
		result, err := plugin.handleRequest(context.Background(), c)
		if err != nil {
			t.Fatal(err)
		}
		if result != want {
			t.Fatalf("result = %v, want %v", result, want)
		}
	}
	if len(sender.outgoing) != 0 {
		t.Fatalf("disabled request notification sent %d messages", len(sender.outgoing))
	}
	raw, err := store.Get(context.Background(), "requests:1")
	if err != nil {
		t.Fatal(err)
	}
	var items []requestRecord
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("request ledger length = %d, want 1", len(items))
	}
	if store.cas == 0 {
		t.Fatal("request ledger must use CompareAndSwap")
	}
}

func TestRequestLedgerGroupInviteAndNoFlagEcho(t *testing.T) {
	store := newFakeStore()
	sender := &fakeSender{}
	cfg := newFakeConfig(map[string]any{"enabled": true, "notify_enabled": true, "on_request": true})
	event := &sdk.Event{PostType: "request", RequestType: "group", SubType: "invite", GroupID: 200, UserID: 300, Flag: "invite-flag", Comment: "please"}
	c := newContext(event, sender, store, cfg)
	plugin := &assistantPlugin{}
	result, err := plugin.handleRequest(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if result != sdk.Stop || len(sender.outgoing) != 1 {
		t.Fatalf("result = %v, outgoing = %d; want Stop with exactly one announcement", result, len(sender.outgoing))
	}
	if !strings.Contains(textOf(sender.last()), "群邀请") {
		t.Fatalf("invite announcement = %q", textOf(sender.last()))
	}
	raw, err := store.Get(context.Background(), "requests:1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "invite-flag") {
		t.Fatalf("ledger should retain the flag for dedupe: %s", raw)
	}
	if strings.Contains(textOf(sender.last()), "invite-flag") {
		t.Fatalf("flag leaked into announcement: %q", textOf(sender.last()))
	}
}

func TestRequestLedgerSkipsAnnouncementWhenDisabled(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config map[string]any
	}{
		{"on_request off", map[string]any{"enabled": true, "notify_enabled": true, "on_request": false}},
		{"notify disabled", map[string]any{"enabled": true, "notify_enabled": false, "on_request": true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeStore()
			sender := &fakeSender{}
			event := &sdk.Event{PostType: "request", RequestType: "friend", UserID: 300, Flag: "flag-3", Comment: "hi", Time: 100}
			c := newContext(event, sender, store, newFakeConfig(tc.config))
			result, err := (&assistantPlugin{}).handleRequest(context.Background(), c)
			if err != nil {
				t.Fatal(err)
			}
			if result != sdk.Next {
				t.Fatalf("result = %v, want Next", result)
			}
			if len(sender.outgoing) != 0 {
				t.Fatalf("announcement sent while disabled: %+v", sender.outgoing)
			}
			raw, err := store.Get(context.Background(), "requests:1")
			if err != nil {
				t.Fatalf("ledger was not written: %v", err)
			}
			var items []requestRecord
			if err := json.Unmarshal(raw, &items); err != nil {
				t.Fatal(err)
			}
			if len(items) != 1 || items[0].UserID != 300 {
				t.Fatalf("ledger = %+v", items)
			}
		})
	}
}

func TestNSFWInvalidIDsDoNotRequest(t *testing.T) {
	requests := 0
	p := newNSFWPlugin()
	p.HTTPClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		requests++
		return jsonResponse(`{}`, 200), nil
	})}
	cfg := newFakeConfig(map[string]any{"enabled": true})
	cases := []struct {
		text string
		call func(context.Context, *sdk.Context) (sdk.Result, error)
	}{
		{"#椰奶p站 0", p.handlePixiv},
		{"#椰奶p站uid 0", p.handlePixivUID},
		{"#椰奶p站相关 0", p.handlePixivRelated},
		{"#椰奶bika看 0", p.handleBikaView},
	}
	for _, tc := range cases {
		sender := &fakeSender{}
		c := newContext(textEvent(tc.text), sender, newFakeStore(), cfg)
		c.Permissions.IsMaster = true
		if _, err := tc.call(context.Background(), c); err != nil {
			t.Fatalf("%s: %v", tc.text, err)
		}
		if !strings.Contains(textOf(sender.last()), "正整数") {
			t.Fatalf("%s reply = %q", tc.text, textOf(sender.last()))
		}
	}
	if requests != 0 {
		t.Fatalf("invalid NSFW IDs made %d requests", requests)
	}
}

func TestNotificationEvents(t *testing.T) {
	cases := []struct {
		name  string
		event *sdk.Event
		want  string
	}{
		{"increase", &sdk.Event{PostType: "notice", NoticeType: "group_increase", GroupID: 200, TargetID: 300, OperatorID: 100}, "进群"},
		{"decrease", &sdk.Event{PostType: "notice", NoticeType: "group_decrease", GroupID: 200, TargetID: 300, OperatorID: 100, SubType: "leave"}, "退群"},
		{"ban", &sdk.Event{PostType: "notice", NoticeType: "group_ban", GroupID: 200, TargetID: 300, OperatorID: 100, Status: map[string]any{"duration": float64(60)}}, "禁言"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sender := &fakeSender{}
			cfg := newFakeConfig(map[string]any{"enabled": true, "notify_enabled": true})
			c := newContext(tc.event, sender, newFakeStore(), cfg)
			plugin := &assistantPlugin{}
			result, err := plugin.handleNotice(context.Background(), c)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(textOf(sender.last()), tc.want) {
				t.Fatalf("notice text = %q, want %q", textOf(sender.last()), tc.want)
			}
			// A real announcement is the only case that may count as triggered.
			if result != sdk.Stop || len(sender.outgoing) != 1 {
				t.Fatalf("result = %v, outgoing = %d; want Stop with exactly one message", result, len(sender.outgoing))
			}
		})
	}
}

// TestNotificationSkipsReturnNext pins the other half of the trigger rule: a
// notice path that sends nothing must not report sdk.Stop (dispatch.go counts
// every Stop as a trigger).
func TestNotificationSkipsReturnNext(t *testing.T) {
	increase := func() *sdk.Event {
		return &sdk.Event{PostType: "notice", NoticeType: "group_increase", GroupID: 200, TargetID: 300, OperatorID: 100}
	}
	for _, tc := range []struct {
		name   string
		config map[string]any
		event  func() *sdk.Event
	}{
		{"notify disabled increase", map[string]any{"enabled": true, "notify_enabled": false}, increase},
		{"notify disabled decrease", map[string]any{"enabled": true, "notify_enabled": false}, func() *sdk.Event {
			return &sdk.Event{PostType: "notice", NoticeType: "group_decrease", GroupID: 200, TargetID: 300, OperatorID: 100}
		}},
		{"notify disabled ban", map[string]any{"enabled": true, "notify_enabled": false}, func() *sdk.Event {
			return &sdk.Event{PostType: "notice", NoticeType: "group_ban", GroupID: 200, TargetID: 300, OperatorID: 100}
		}},
		{"member change off", map[string]any{"enabled": true, "notify_enabled": true, "on_member_change": false}, increase},
		{"ban off", map[string]any{"enabled": true, "notify_enabled": true, "on_ban": false}, func() *sdk.Event {
			return &sdk.Event{PostType: "notice", NoticeType: "group_ban", GroupID: 200, TargetID: 300, OperatorID: 100}
		}},
		{"no valid target", map[string]any{"enabled": true, "notify_enabled": true}, func() *sdk.Event {
			// No notify_group and no event group/user: notifyTarget finds nothing.
			return &sdk.Event{PostType: "notice", NoticeType: "group_increase", TargetID: 300, OperatorID: 100}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sender := &fakeSender{}
			c := newContext(tc.event(), sender, newFakeStore(), newFakeConfig(tc.config))
			result, err := (&assistantPlugin{}).handleNotice(context.Background(), c)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if result != sdk.Next {
				t.Fatalf("result = %v, want Next", result)
			}
			if len(sender.outgoing) != 0 {
				t.Fatalf("skipped notice sent %d messages: %+v", len(sender.outgoing), sender.outgoing)
			}
		})
	}
}

func TestAssistantRecallConfigAndSchema(t *testing.T) {
	cfg := loadAssistantConfig(newFakeConfig(nil))
	if cfg.RecallForwardGroup || cfg.RecallForwardPrivate {
		t.Fatalf("recall forwarding must default off: %+v", cfg)
	}
	if cfg.RecallStoreSeconds != 600 {
		t.Fatalf("recall store seconds = %d, want 600", cfg.RecallStoreSeconds)
	}
	if len(cfg.RecallForwardMasters) != 0 {
		t.Fatalf("recall masters default = %#v, want empty", cfg.RecallForwardMasters)
	}
	if !cfg.RecallAvatar {
		t.Fatal("recall_avatar must default to true")
	}
	fields := map[string]sdk.ConfigField{}
	for _, field := range assistantSchema().Fields {
		fields[field.Key] = field
	}
	if _, exists := fields["on_recall"]; exists {
		t.Fatal("on_recall schema field must be removed")
	}
	for _, key := range []string{"recall_forward_group", "recall_forward_private", "recall_store_seconds", "recall_forward_masters", "recall_avatar"} {
		if _, exists := fields[key]; !exists {
			t.Fatalf("missing schema field %q", key)
		}
	}
	if fields["recall_avatar"].Kind != sdk.ConfigFieldBool || fields["recall_avatar"].Default != true {
		t.Fatalf("recall_avatar schema = %+v, want bool default true", fields["recall_avatar"])
	}
	if fields["recall_forward_masters"].Kind != sdk.ConfigFieldList {
		t.Fatalf("recall_forward_masters kind = %v", fields["recall_forward_masters"].Kind)
	}
	if _, ok := fields["recall_forward_masters"].Default.([]string); !ok {
		t.Fatalf("recall_forward_masters default = %T, want []string", fields["recall_forward_masters"].Default)
	}
}

func TestRecallStashHonorsSwitchesAndLimits(t *testing.T) {
	cases := []struct {
		name      string
		event     *sdk.Event
		config    map[string]any
		master    bool
		masters   []int64
		wantWrite bool
		wantTTL   time.Duration
	}{
		{
			name:      "group enabled",
			event:     func() *sdk.Event { event := textEvent("hello"); event.MessageID = 11; return event }(),
			config:    map[string]any{"enabled": true, "recall_forward_group": true, "recall_store_seconds": 120, "recall_forward_masters": []int64{900}},
			wantWrite: true,
			wantTTL:   120 * time.Second,
		},
		{
			name: "private enabled",
			event: func() *sdk.Event {
				event := textEvent("hello")
				event.MessageID = 12
				event.MessageType = "private"
				event.GroupID = 0
				return event
			}(),
			config:    map[string]any{"enabled": true, "recall_forward_private": true, "recall_forward_masters": []int64{900}},
			wantWrite: true,
			wantTTL:   600 * time.Second,
		},
		{
			name:   "group switch off",
			event:  func() *sdk.Event { event := textEvent("hello"); event.MessageID = 13; return event }(),
			config: map[string]any{"enabled": true, "recall_forward_masters": []int64{900}},
		},
		{
			name: "private switch off",
			event: func() *sdk.Event {
				event := textEvent("hello")
				event.MessageID = 14
				event.MessageType = "private"
				event.GroupID = 0
				return event
			}(),
			config: map[string]any{"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900}},
		},
		{
			name:   "bot self",
			event:  func() *sdk.Event { event := textEvent("hello"); event.MessageID = 15; event.UserID = 1; return event }(),
			config: map[string]any{"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900}},
		},
		{
			name:   "master",
			event:  func() *sdk.Event { event := textEvent("hello"); event.MessageID = 16; return event }(),
			config: map[string]any{"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900}},
			master: true,
		},
		{
			name: "oversize",
			event: func() *sdk.Event {
				event := textEvent(strings.Repeat("a", maxRecallBytes))
				event.MessageID = 17
				return event
			}(),
			config: map[string]any{"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900}},
		},
		{
			// No recipient means nothing could ever be delivered, so the stash
			// must stay empty instead of accumulating undeliverable payloads.
			name:   "no recipients",
			event:  func() *sdk.Event { event := textEvent("hello"); event.MessageID = 18; return event }(),
			config: map[string]any{"enabled": true, "recall_forward_group": true},
		},
		{
			// ADR 0029: an empty override falls back to the core master list, so
			// configuring plugins.masters alone still stashes.
			name:      "core master fallback",
			event:     func() *sdk.Event { event := textEvent("hello"); event.MessageID = 19; return event }(),
			config:    map[string]any{"enabled": true, "recall_forward_group": true},
			masters:   []int64{1, 700},
			wantWrite: true,
			wantTTL:   600 * time.Second,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeStore()
			sender := &fakeSender{}
			c := newContext(tc.event, sender, store, newFakeConfig(tc.config))
			c.Permissions.IsMaster = tc.master
			c.Permissions.Masters = tc.masters
			result, err := (&assistantPlugin{}).handleRecallStash(context.Background(), c)
			if err != nil {
				t.Fatal(err)
			}
			if result != sdk.Next {
				t.Fatalf("result = %v, want Next", result)
			}
			key := recallKey(1, tc.event.MessageID)
			raw, getErr := store.Get(context.Background(), key)
			if !tc.wantWrite {
				if getErr == nil || len(raw) != 0 {
					t.Fatalf("unexpected stash write for %s: %s", key, raw)
				}
				return
			}
			if getErr != nil {
				t.Fatal(getErr)
			}
			var record recallStashRecord
			if err := json.Unmarshal(raw, &record); err != nil {
				t.Fatal(err)
			}
			segments := record.Segments
			if len(segments) != 1 || segments[0].Type != "text" {
				t.Fatalf("stashed segments = %#v", segments)
			}
			if got := store.ttlOf(key); got != tc.wantTTL {
				t.Fatalf("ttl = %s, want %s", got, tc.wantTTL)
			}
		})
	}
}

func TestRecallStashWrapperReturnsNextOutsideMessages(t *testing.T) {
	store := newFakeStore()
	c := &sdk.Context{Event: &sdk.Event{PostType: "notice", MessageID: 1}, Store: store}
	c.Config = newFakeConfig(map[string]any{"enabled": true, "recall_forward_group": true})
	result, err := (&assistantPlugin{}).stashMessage((&assistantPlugin{}).handleRecallStash)(context.Background(), c)
	if err != nil || result != sdk.Next {
		t.Fatalf("notice wrapper = %v, %v; want Next, nil", result, err)
	}
	if len(store.data) != 0 {
		t.Fatalf("notice event wrote stash: %d keys", len(store.data))
	}
	result, err = (&assistantPlugin{}).stashMessage((&assistantPlugin{}).handleRecallStash)(context.Background(), nil)
	if err != nil || result != sdk.Next {
		t.Fatalf("nil wrapper = %v, %v; want Next, nil", result, err)
	}
}

func TestGroupRecallForwardsToMasters(t *testing.T) {
	store := newFakeStore()
	seedRecall(t, store, 1, 9, []sdk.Segment{sdk.Text("secret"), {Type: "image"}})
	sender := &fakeSender{}
	event := &sdk.Event{
		PostType: "notice", NoticeType: "group_recall", GroupID: 200, UserID: 100,
		OperatorID: 100, MessageID: 9, TargetID: 0, Time: 1765000000,
	}
	c := newContext(event, sender, store, newFakeConfig(map[string]any{
		"enabled": true, "notify_enabled": true, "notify_group": int64(777),
		"recall_forward_group": true, "recall_forward_masters": []int64{900, 901},
	}))
	c.Query = &fakeQuerier{member: sdk.GroupMemberInfo{UserID: 100, Card: "甲", Nickname: "昵称"}}
	result, err := (&assistantPlugin{}).handleNotice(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("group recall = %v, %v; want Stop, nil", result, err)
	}
	if len(sender.outgoing) != 4 {
		t.Fatalf("outgoing = %d, want 4", len(sender.outgoing))
	}
	for _, master := range []int64{900, 901} {
		if got := countOutgoing(sender.outgoing, master, "text"); got != 1 {
			t.Fatalf("master %d text = %d, want 1", master, got)
		}
		if got := countOutgoing(sender.outgoing, master, "forward"); got != 1 {
			t.Fatalf("master %d forward = %d, want 1", master, got)
		}
	}
	if countOutgoing(sender.outgoing, 100, "text") != 0 || countOutgoing(sender.outgoing, 100, "forward") != 0 {
		t.Fatal("recall was sent back to the original conversation")
	}
	for _, out := range sender.outgoing {
		if out.MessageType != "private" || out.GroupID != 0 {
			t.Fatalf("recall outgoing must be private: %+v", out)
		}
		if out.Message[0].Type == "text" && !strings.Contains(textOf(out), "群聊：200") {
			t.Fatalf("group text = %q", textOf(out))
		}
	}
	text := ""
	for _, out := range sender.outgoing {
		if out.UserID == 900 && out.Message[0].Type == "text" {
			text = textOf(out)
		}
	}
	if !strings.Contains(text, "撤回人：甲（100）") || !strings.Contains(text, "【椰奶】群聊撤回") {
		t.Fatalf("group notification = %q", text)
	}
	for _, forbidden := range []string{"操作者：", "撤回管理：", "被撤回人：", "群消息撤回", "群号："} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("normal recall must not contain %q: %q", forbidden, text)
		}
	}
}

func TestGroupRecallSkipsAndRequiresStash(t *testing.T) {
	baseConfig := map[string]any{
		"enabled": true, "recall_forward_group": true,
		"recall_forward_masters": []int64{900},
	}
	cases := []struct {
		name   string
		config map[string]any
		event  *sdk.Event
		master bool
		seed   bool
	}{
		{"switch off", map[string]any{"enabled": true, "recall_forward_masters": []int64{900}}, &sdk.Event{NoticeType: "group_recall", GroupID: 200, UserID: 100, OperatorID: 100, MessageID: 9}, false, true},
		{"no stash", baseConfig, &sdk.Event{NoticeType: "group_recall", GroupID: 200, UserID: 100, OperatorID: 100, MessageID: 9}, false, false},
		{"bot recalled", baseConfig, &sdk.Event{NoticeType: "group_recall", GroupID: 200, UserID: 1, OperatorID: 300, MessageID: 9}, false, true},
		{"bot operator", baseConfig, &sdk.Event{NoticeType: "group_recall", GroupID: 200, UserID: 100, OperatorID: 1, MessageID: 9}, false, true},
		{"master recalled", baseConfig, &sdk.Event{NoticeType: "group_recall", GroupID: 200, UserID: 100, OperatorID: 100, MessageID: 9}, true, true},
		{"no masters", map[string]any{"enabled": true, "recall_forward_group": true}, &sdk.Event{NoticeType: "group_recall", GroupID: 200, UserID: 100, OperatorID: 100, MessageID: 9}, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeStore()
			if tc.seed {
				seedRecall(t, store, 1, 9, []sdk.Segment{sdk.Text("secret")})
			}
			sender := &fakeSender{}
			event := tc.event
			event.PostType = "notice"
			c := newContext(event, sender, store, newFakeConfig(tc.config))
			c.Permissions.IsMaster = tc.master
			result, err := (&assistantPlugin{}).handleNotice(context.Background(), c)
			if err != nil || result != sdk.Next {
				// The dispatcher counts every sdk.Stop as a trigger, so a recall
				// that sends nothing must stay Next and leave yenai.notice alone.
				t.Fatalf("result = %v, %v; want Next, nil", result, err)
			}
			if len(sender.outgoing) != 0 {
				t.Fatalf("outgoing = %d, want 0: %+v", len(sender.outgoing), sender.outgoing)
			}
		})
	}
}

// TestRecallRecipientsResolveOverrideThenCoreMasters pins the single resolver
// shared by the stash precheck and the notice path (ADR 0029).
func TestRecallRecipientsResolveOverrideThenCoreMasters(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config []int64
		core   []int64
		want   []int64
	}{
		{name: "override wins", config: []int64{900}, core: []int64{700}, want: []int64{900}},
		{name: "core fallback", core: []int64{700, 701}, want: []int64{700, 701}},
		{name: "both empty", want: []int64{}},
		{name: "override keeps order and drops duplicates", config: []int64{0, 901, -1, 900, 901}, want: []int64{901, 900}},
		{name: "override filters the current account", config: []int64{1, 900}, core: []int64{700}, want: []int64{900}},
		{name: "core fallback filters the current account", core: []int64{1, 700}, want: []int64{700}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &sdk.Context{Event: &sdk.Event{SelfID: 1, UserID: 100}, Runtime: sdk.RuntimeContext{AccountID: 1}}
			c.Permissions.Masters = tc.core
			cfg := defaultAssistantConfig()
			cfg.RecallForwardMasters = tc.config
			got := recallRecipients(c, cfg)
			if len(got) != len(tc.want) {
				t.Fatalf("recipients = %v, want %v", got, tc.want)
			}
			for index := range got {
				if got[index] != tc.want[index] {
					t.Fatalf("recipients = %v, want %v", got, tc.want)
				}
			}
		})
	}
	if got := recallRecipients(nil, defaultAssistantConfig()); len(got) != 0 {
		t.Fatalf("nil context recipients = %v, want empty", got)
	}
}

// TestGroupRecallFallsBackToCoreMasters is the trap ADR 0029 removes: only
// plugins.masters is configured, yet the notice is still delivered.
func TestGroupRecallFallsBackToCoreMasters(t *testing.T) {
	store := newFakeStore()
	seedRecall(t, store, 1, 9, []sdk.Segment{sdk.Text("secret")})
	sender := &fakeSender{}
	event := &sdk.Event{
		PostType: "notice", NoticeType: "group_recall", GroupID: 200, UserID: 100,
		OperatorID: 100, MessageID: 9, Time: 1765000000,
	}
	c := newContext(event, sender, store, newFakeConfig(map[string]any{
		"enabled": true, "recall_forward_group": true,
	}))
	c.Permissions.Masters = []int64{1, 700, 701}
	c.Query = &fakeQuerier{member: sdk.GroupMemberInfo{UserID: 100, Card: "甲"}}
	result, err := (&assistantPlugin{}).handleNotice(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("group recall = %v, %v; want Stop, nil", result, err)
	}
	if len(sender.outgoing) != 4 {
		t.Fatalf("outgoing = %d, want 4: %+v", len(sender.outgoing), sender.outgoing)
	}
	for _, master := range []int64{700, 701} {
		if countOutgoing(sender.outgoing, master, "text") != 1 || countOutgoing(sender.outgoing, master, "forward") != 1 {
			t.Fatalf("core master %d did not receive text+forward: %+v", master, sender.outgoing)
		}
	}
	if countOutgoing(sender.outgoing, 1, "text") != 0 || countOutgoing(sender.outgoing, 1, "forward") != 0 {
		t.Fatal("the bot account received its own recall notification")
	}
}

// TestGroupRecallOverrideIgnoresCoreMasters keeps the explicit override: when
// recall_forward_masters is filled, the core list is not a second delivery set.
func TestGroupRecallOverrideIgnoresCoreMasters(t *testing.T) {
	store := newFakeStore()
	seedRecall(t, store, 1, 9, []sdk.Segment{sdk.Text("secret")})
	sender := &fakeSender{}
	event := &sdk.Event{
		PostType: "notice", NoticeType: "group_recall", GroupID: 200, UserID: 100,
		OperatorID: 100, MessageID: 9, Time: 1765000000,
	}
	c := newContext(event, sender, store, newFakeConfig(map[string]any{
		"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900},
	}))
	c.Permissions.Masters = []int64{700}
	c.Query = &fakeQuerier{member: sdk.GroupMemberInfo{UserID: 100, Card: "甲"}}
	if _, err := (&assistantPlugin{}).handleNotice(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if countOutgoing(sender.outgoing, 900, "text") != 1 || countOutgoing(sender.outgoing, 900, "forward") != 1 {
		t.Fatalf("override master missed the notice: %+v", sender.outgoing)
	}
	if countOutgoing(sender.outgoing, 700, "text") != 0 || countOutgoing(sender.outgoing, 700, "forward") != 0 {
		t.Fatal("core master received a notice despite the explicit override")
	}
}

func TestGroupRecallAdminTextIncludesOperator(t *testing.T) {
	store := newFakeStore()
	seedRecall(t, store, 1, 9, []sdk.Segment{sdk.Text("secret")})
	sender := &fakeSender{}
	event := &sdk.Event{
		PostType: "notice", NoticeType: "group_recall", GroupID: 200, UserID: 100,
		OperatorID: 300, MessageID: 9, Time: 1765000000,
	}
	c := newContext(event, sender, store, newFakeConfig(map[string]any{
		"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900},
	}))
	c.Query = &fakeQuerier{byUser: map[int64]sdk.GroupMemberInfo{
		100: {UserID: 100, Nickname: "昵称"},
		300: {UserID: 300, Card: "群管名片", Nickname: "群管昵称"},
	}}
	if _, err := (&assistantPlugin{}).handleNotice(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if len(sender.outgoing) != 2 || sender.outgoing[0].Message[0].Type != "text" {
		t.Fatalf("outgoing = %+v", sender.outgoing)
	}
	text := textOf(sender.outgoing[0])
	if !strings.Contains(text, "【椰奶】群聊管理撤回") || !strings.Contains(text, "撤回管理：群管名片（300）") ||
		!strings.Contains(text, "被撤回人：昵称（100）") || !strings.Contains(text, "群聊：200") {
		t.Fatalf("admin notification = %q", text)
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "撤回人：") {
			t.Fatalf("admin notification must not contain the self-recall line: %q", text)
		}
	}
}

func TestFriendRecallDeliversContentDirectly(t *testing.T) {
	store := newFakeStore()
	seedRecall(t, store, 1, 9, []sdk.Segment{sdk.Text("secret")})
	sender := &fakeSender{}
	event := &sdk.Event{
		PostType: "notice", NoticeType: "friend_recall", UserID: 100, MessageID: 9, Time: 1765000000,
	}
	c := newContext(event, sender, store, newFakeConfig(map[string]any{
		"enabled": true, "notify_group": int64(777),
		"recall_forward_private": true, "recall_forward_masters": []int64{900},
	}))
	result, err := (&assistantPlugin{}).handleNotice(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("friend recall = %v, %v; want Stop, nil", result, err)
	}
	if len(sender.outgoing) != 2 {
		t.Fatalf("outgoing = %d, want 2", len(sender.outgoing))
	}
	// Regular display segments are re-sent directly, not wrapped in a forward.
	if countOutgoing(sender.outgoing, 900, "text") != 2 || countOutgoing(sender.outgoing, 900, "forward") != 0 {
		t.Fatalf("friend outgoing = %+v", sender.outgoing)
	}
	if textOf(sender.outgoing[1]) != "secret" {
		t.Fatalf("direct content = %q, want the original text", textOf(sender.outgoing[1]))
	}
	if countOutgoing(sender.outgoing, 100, "text") != 0 || countOutgoing(sender.outgoing, 100, "forward") != 0 {
		t.Fatal("friend recall fell back to the original user")
	}
	text := textOf(sender.outgoing[0])
	if !strings.Contains(text, "好友消息撤回") || !strings.Contains(text, "好友：100") || strings.Contains(text, "群聊") {
		t.Fatalf("friend notification = %q", text)
	}
	if strings.Contains(text, "撤回人：") {
		t.Fatalf("friend notification kept the duplicate 撤回人 line: %q", text)
	}
}

// TestFriendRecallDirectSendIsSanitized proves a reply segment is replaced by a
// text marker: the original id does not exist in the recipient's private chat.
func TestFriendRecallDirectSendIsSanitized(t *testing.T) {
	store := newFakeStore()
	seedRecall(t, store, 1, 9, []sdk.Segment{
		{Type: "reply", Data: map[string]any{"id": "555"}},
		sdk.Text("正文"),
		{Type: "image", Data: map[string]any{"file": "base64://AA=="}},
	})
	sender := &fakeSender{}
	event := &sdk.Event{PostType: "notice", NoticeType: "friend_recall", UserID: 100, MessageID: 9, Time: 1765000000}
	c := newContext(event, sender, store, newFakeConfig(map[string]any{
		"enabled": true, "recall_forward_private": true, "recall_forward_masters": []int64{900},
	}))
	if _, err := (&assistantPlugin{}).handleNotice(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if len(sender.outgoing) != 2 {
		t.Fatalf("outgoing = %d, want 2", len(sender.outgoing))
	}
	direct := sender.outgoing[1]
	if len(direct.Message) != 3 {
		t.Fatalf("direct segments = %+v", direct.Message)
	}
	if direct.Message[0].Type != "text" || textOf(direct) != "[引用消息] 正文" {
		t.Fatalf("reply was not replaced by the marker: %+v", direct.Message)
	}
	for _, segment := range direct.Message {
		if segment.Type == "reply" {
			t.Fatal("direct content kept a reply segment")
		}
	}
}

// TestFriendRecallSpecialSegmentsUseForward keeps record/video/... on the merged
// forward path, which is the only way to replay them faithfully.
func TestFriendRecallSpecialSegmentsUseForward(t *testing.T) {
	store := newFakeStore()
	seedRecall(t, store, 1, 9, []sdk.Segment{sdk.Text("secret"), {Type: "record"}})
	sender := &fakeSender{}
	event := &sdk.Event{PostType: "notice", NoticeType: "friend_recall", UserID: 100, MessageID: 9, Time: 1765000000}
	c := newContext(event, sender, store, newFakeConfig(map[string]any{
		"enabled": true, "recall_forward_private": true, "recall_forward_masters": []int64{900},
	}))
	if _, err := (&assistantPlugin{}).handleNotice(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if countOutgoing(sender.outgoing, 900, "forward") != 1 {
		t.Fatalf("special segments did not use a forward: %+v", sender.outgoing)
	}
}

// TestFriendRecallFallsBackWhenDirectSendFails degrades to the bounded excerpt
// when the direct re-send errors (for example an expired image URL).
func TestFriendRecallFallsBackWhenDirectSendFails(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	store := newFakeStore()
	seedRecall(t, store, 1, 9, []sdk.Segment{sdk.Text("secret"), {Type: "image"}})
	sender := &fakeSender{}
	event := &sdk.Event{PostType: "notice", NoticeType: "friend_recall", UserID: 100, MessageID: 9, Time: 1765000000}
	c := newContext(event, sender, store, newFakeConfig(map[string]any{
		"enabled": true, "recall_forward_private": true, "recall_forward_masters": []int64{900},
	}))
	c.Sender = nonTextFailingSender{sender: sender}
	if _, err := (&assistantPlugin{}).handleNotice(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	fallback := ""
	for _, out := range sender.outgoing {
		if strings.Contains(textOf(out), "撤回内容降级") {
			fallback = textOf(out)
		}
	}
	if fallback == "" || !strings.Contains(fallback, "文本：secret[图片]") {
		t.Fatalf("direct failure did not degrade with the excerpt: %+v", sender.outgoing)
	}
	if logs.Len() != 0 {
		t.Fatalf("excerpt reached the logger: %q", logs.String())
	}
}

func TestRecallForwardDegradesWithoutForwardSender(t *testing.T) {
	// The excerpt is a privacy-sensitive value: it may only reach the master's
	// private chat. Capture the default logger so a stray log line fails here.
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	longText := strings.Repeat("长", 400)
	for _, tc := range []struct {
		name        string
		sender      func(*fakeSender) sdk.Sender
		forward     error
		segments    []sdk.Segment
		wantSummary string
	}{
		{
			name:     "unavailable",
			sender:   func(s *fakeSender) sdk.Sender { return messageOnlySender{sender: s} },
			segments: []sdk.Segment{sdk.Text("secret"), {Type: "image"}},
			// Non-text segments become inline placeholders in order.
			wantSummary: "secret[图片]",
		},
		{
			name:        "error",
			sender:      func(s *fakeSender) sdk.Sender { return s },
			forward:     errors.New("forward failed"),
			segments:    []sdk.Segment{sdk.Text("secret"), {Type: "image"}},
			wantSummary: "secret[图片]",
		},
		{
			name:        "truncated",
			sender:      func(s *fakeSender) sdk.Sender { return messageOnlySender{sender: s} },
			segments:    []sdk.Segment{sdk.Text(longText)},
			wantSummary: strings.Repeat("长", 300) + "…",
		},
		{
			name:        "mentions and text mixed",
			sender:      func(s *fakeSender) sdk.Sender { return messageOnlySender{sender: s} },
			segments:    []sdk.Segment{sdk.Text("通知 "), {Type: "at", Data: map[string]any{"qq": "all"}}, sdk.Text(" 集合")},
			wantSummary: "通知 @全体成员 集合",
		},
		{
			name:        "no text segments",
			sender:      func(s *fakeSender) sdk.Sender { return messageOnlySender{sender: s} },
			segments:    []sdk.Segment{{Type: "image"}, {Type: "record"}},
			wantSummary: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeStore()
			seedRecall(t, store, 1, 9, tc.segments)
			sender := &fakeSender{forwardErr: tc.forward}
			event := &sdk.Event{
				PostType: "notice", NoticeType: "group_recall", GroupID: 200, UserID: 100,
				OperatorID: 100, MessageID: 9, Time: 1765000000,
			}
			c := newContext(event, sender, store, newFakeConfig(map[string]any{
				"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900},
			}))
			c.Sender = tc.sender(sender)
			c.Query = &fakeQuerier{member: sdk.GroupMemberInfo{UserID: 100, Card: "甲"}}
			result, err := (&assistantPlugin{}).handleNotice(context.Background(), c)
			if err != nil || result != sdk.Stop {
				t.Fatalf("result = %v, %v; want Stop, nil", result, err)
			}
			if countOutgoing(sender.outgoing, 900, "forward") != 0 {
				t.Fatal("unexpected successful forward")
			}
			if countOutgoing(sender.outgoing, 900, "text") != 2 {
				t.Fatalf("degraded texts = %+v", sender.outgoing)
			}
			for _, out := range sender.outgoing {
				if out.MessageType != "private" || out.GroupID != 0 || out.UserID != 900 {
					t.Fatalf("excerpt leaked outside the master private chat: %+v", out)
				}
			}
			fallback := textOf(sender.outgoing[len(sender.outgoing)-1])
			if !strings.Contains(fallback, "消息段：") {
				t.Fatalf("fallback lost the segment types: %q", fallback)
			}
			summary, hasSummary := degradedExcerpt(fallback)
			if tc.wantSummary == "" {
				if hasSummary {
					t.Fatalf("fallback invented an excerpt for type-only content: %q", fallback)
				}
			} else if summary != tc.wantSummary {
				t.Fatalf("excerpt = %q, want %q", summary, tc.wantSummary)
			}
			if logs.Len() != 0 {
				t.Fatalf("recall excerpt or metadata reached the logger: %q", logs.String())
			}
		})
	}
}

// degradedExcerpt returns the "文本：" line of a degraded recall notice.
func degradedExcerpt(text string) (string, bool) {
	const marker = "文本："
	index := strings.Index(text, marker)
	if index < 0 {
		return "", false
	}
	rest := text[index+len(marker):]
	if end := strings.IndexByte(rest, '\n'); end >= 0 {
		return rest[:end], true
	}
	return rest, true
}

func TestRecallStashRuleRegisteredWithoutClaim(t *testing.T) {
	router := &fakeRouter{}
	if err := NewAssistant().Register(router); err != nil {
		t.Fatal(err)
	}
	if len(router.rules) == 0 || router.rules[0].ID != "yenai.recall.stash" {
		t.Fatalf("first rule = %+v", router.rules)
	}
	if router.rules[0].Event != "message" || router.rules[0].Pattern != "" {
		t.Fatalf("stash rule = %+v", router.rules[0])
	}
	foundHelp := false
	for _, rule := range router.rules {
		if rule.ID == "yenai.recall" {
			t.Fatalf("#椰奶撤回 must be retired, registered rule = %+v", rule)
		}
		if strings.Contains(rule.Pattern, "椰奶撤回") || strings.Contains(rule.Description, "撤回指定消息") {
			t.Fatalf("retired recall command still registered: %+v", rule)
		}
		if rule.ID == "yenai.help" {
			foundHelp = true
		}
	}
	if !foundHelp {
		t.Fatal("yenai command rule disappeared")
	}
	// The help card is generated from one model, so the row must be gone from
	// both the image data and the text fallback.
	help := helpText(newHelpCardData(nil))
	if strings.Contains(help, "椰奶撤回") {
		t.Fatalf("help card still lists the retired command: %q", help)
	}
	for _, group := range helpCardGroups() {
		for _, item := range group.Items {
			if strings.Contains(item.Command, "椰奶撤回") {
				t.Fatalf("help row still lists the retired command: %+v", item)
			}
		}
	}
}

func TestAssistantSendAndAllowlist(t *testing.T) {
	store := newFakeStore()
	cfg := newFakeConfig(map[string]any{"enabled": true})
	sender := &fakeSender{}
	plugin := &assistantPlugin{}
	event := textEvent("#椰奶发送群 900 你好")
	event.UserID = 42
	c := newContext(event, sender, store, cfg)
	if _, err := plugin.handleSendGroup(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(textOf(sender.last()), "没有使用") {
		t.Fatalf("unauthorized reply = %q", textOf(sender.last()))
	}
	if _, err := updateAllow(context.Background(), c, "用户", 42, true); err != nil {
		t.Fatal(err)
	}
	if _, err := plugin.handleSendGroup(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, out := range sender.outgoing {
		if out.MessageType == "group" && out.GroupID == 900 && textOf(out) == "你好" {
			found = true
		}
	}
	if !found {
		t.Fatalf("send target missing: %+v", sender.outgoing)
	}
}

func TestMembersReadOnly(t *testing.T) {
	sender := &fakeSender{}
	q := &fakeQuerier{members: []sdk.GroupMemberInfo{{UserID: 2, Nickname: "b"}, {UserID: 1, Nickname: "a"}}}
	c := newContext(textEvent("#椰奶成员 200"), sender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	c.Query = q
	c.Permissions.IsMaster = true
	plugin := &assistantPlugin{}
	if _, err := plugin.handleMembers(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	reply := textOf(sender.last())
	if !strings.Contains(reply, "1 · a") || !strings.Contains(reply, "只读") {
		t.Fatalf("member reply = %q", reply)
	}
}

func TestStateRendersOrFallsBack(t *testing.T) {
	sender := &fakeSender{}
	renderer := &fakeRenderer{}
	c := newContext(textEvent("#椰奶状态"), sender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	c.Permissions.IsMaster = true
	c.Query = &fakeQuerier{login: sdk.LoginInfo{UserID: 1, Nickname: "bot"}, members: []sdk.GroupMemberInfo{{UserID: 2, Nickname: "member"}}}
	c.Render = renderer
	plugin := &statePlugin{}
	if _, err := plugin.handleState(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(textOf(sender.last()), "音无 · 状态") || !strings.Contains(textOf(sender.last()), "member") {
		t.Fatalf("fallback text = %q", textOf(sender.last()))
	}
	if len(renderer.requests) != 1 {
		t.Fatalf("render requests = %d", len(renderer.requests))
	}
	opts := renderer.requests[0].Options
	if opts.WaitUntil != sdk.WaitDocumentStable || opts.WaitSelector != "#ready" {
		t.Fatalf("render options = %+v", opts)
	}
	if opts.Width != 760 || opts.Height != 476 {
		t.Fatalf("render size = %dx%d, want 760x476", opts.Width, opts.Height)
	}
	if !opts.OmitBackground || opts.DeviceScaleFactor != 2 {
		t.Fatalf("render flags = %+v", opts)
	}
	renderer.image = &sdk.RenderImage{Data: []byte("png"), Format: "png"}
	if _, err := plugin.handleState(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if sender.last().Message[0].Type != "image" {
		t.Fatalf("successful render did not send an image: %+v", sender.last())
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func jsonResponse(body string, status int) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

type nopCloser struct{ *strings.Reader }

func (nopCloser) Close() error                     { return nil }
func ioNopCloser(reader *strings.Reader) nopCloser { return nopCloser{Reader: reader} }

func TestNSFWDefaultOffAndGate(t *testing.T) {
	requests := 0
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		requests++
		return jsonResponse(`{"data":[]}`, 200), nil
	})}
	p := newNSFWPlugin()
	p.HTTPClient = client
	handler := p.guard(func(context.Context, *sdk.Context) (sdk.Result, error) {
		t.Fatal("disabled NSFW must not reach the handler")
		return sdk.Stop, nil
	})

	// Default-off: no reply, no request.
	sender := &fakeSender{}
	c := newContext(textEvent("#椰奶setu"), sender, newFakeStore(), newFakeConfig(map[string]any{"enabled": false}))
	result, err := handler(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("disabled gate = %v, %v", result, err)
	}
	if requests != 0 || len(sender.outgoing) != 0 {
		t.Fatalf("disabled NSFW produced side effects: requests=%d outgoing=%d", requests, len(sender.outgoing))
	}

	// Enabled but no allowlist and not owner: no request.
	cfg := newFakeConfig(map[string]any{"enabled": true, "allow_users": []int64{}, "allow_groups": []int64{}})
	c = newContext(textEvent("#椰奶setu"), sender, newFakeStore(), cfg)
	if _, err := handler(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if requests != 0 {
		t.Fatalf("unauthorized NSFW made %d requests", requests)
	}
	if !strings.Contains(textOf(sender.last()), "未对") {
		t.Fatalf("unauthorized reply = %q", textOf(sender.last()))
	}
}

func TestNSFWSetuAndImageValidation(t *testing.T) {
	pngData := onePixelPNG(t)
	requests := 0
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests++
		switch {
		case strings.Contains(req.URL.Path, "/setu"):
			return jsonResponse(`{"data":[{"pid":1,"title":"t","author":"a","urls":{"original":"https://example.test/1.png"}}]}`, 200), nil
		case strings.HasSuffix(req.URL.Path, "/1.png"):
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"image/png"}}, Body: io.NopCloser(bytes.NewReader(pngData))}, nil
		default:
			return jsonResponse(`{}`, 404), nil
		}
	})}
	p := newNSFWPlugin()
	p.HTTPClient = client
	cfg := newFakeConfig(map[string]any{
		"enabled": true, "allow_users": []int64{100}, "max_images": 1,
		"api_base": "https://example.test", "setu_api_base": "https://example.test/setu",
	})
	sender := &fakeSender{}
	c := newContext(textEvent("#椰奶setu"), sender, newFakeStore(), cfg)
	if _, err := p.handleSetu(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if requests < 2 {
		t.Fatalf("expected JSON and image requests, got %d", requests)
	}
	if len(sender.last().Message) < 2 || sender.last().Message[1].Type != "image" {
		t.Fatalf("setu did not send an image: %+v", sender.last())
	}

	// HTML at an image URL must be rejected by content type.
	bad := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/html"}}, Body: io.NopCloser(strings.NewReader("<html>"))}, nil
	})}
	if _, err := fetchImage(context.Background(), bad, "https://example.test/x", ""); err == nil {
		t.Fatal("HTML was accepted as an image")
	}
}

func TestPublicIPPolicy(t *testing.T) {
	cases := map[string]bool{
		"8.8.8.8":      true,
		"127.0.0.1":    false,
		"10.0.0.1":     false,
		"192.168.1.1":  false,
		"100.64.0.1":   false,
		"169.254.1.1":  false,
		"192.0.2.1":    false,
		"198.51.100.1": false,
		"203.0.113.1":  false,
		"::1":          false,
		"2001:db8::1":  false,
		"64:ff9b::1":   false,
		"2606:4700::1": true,
	}
	for raw, want := range cases {
		ip := parseIP(raw)
		if got := publicIP(ip); got != want {
			t.Fatalf("publicIP(%s) = %v, want %v", raw, got, want)
		}
	}
}

func onePixelPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func parseIP(raw string) net.IP {
	return net.ParseIP(raw)
}

func TestSchemasAndRulesRegister(t *testing.T) {
	assistant := NewAssistant()
	router := &fakeRouter{}
	if err := assistant.Register(router); err != nil {
		t.Fatalf("assistant register: %v", err)
	}
	state := NewState()
	if err := state.Register(&fakeRouter{}); err != nil {
		t.Fatalf("state register: %v", err)
	}
	nsfw := NewNSFW()
	nsfwRouter := &fakeRouter{}
	if err := nsfw.Register(nsfwRouter); err != nil {
		t.Fatalf("nsfw register: %v", err)
	}
	if len(router.rules) < 12 {
		t.Fatalf("assistant rules = %d, want at least 12", len(router.rules))
	}
	if len(nsfwRouter.rules) < 8 {
		t.Fatalf("nsfw rules = %d, want at least 8", len(nsfwRouter.rules))
	}
	ids := map[string]bool{}
	for _, rule := range append(append([]sdk.Rule{}, router.rules...), nsfwRouter.rules...) {
		if ids[rule.ID] {
			t.Fatalf("duplicate rule id %q", rule.ID)
		}
		ids[rule.ID] = true
	}
	for _, plugin := range []sdk.Plugin{assistant, state, nsfw} {
		if got := plugin.Descriptor().ID; got == "" {
			t.Fatal("empty plugin id")
		}
	}
}

func TestCommandAllowedYieldsToAnyArbiterClaim(t *testing.T) {
	c := &sdk.Context{Commands: &fakeArbiter{claimed: false}}
	if !commandAllowed(c, "#椰奶状态") {
		t.Fatal("unclaimed command should be allowed")
	}
	c.Commands = &fakeArbiter{claimed: true}
	if commandAllowed(c, "#椰奶状态") {
		t.Fatal("claimed command should be yielded")
	}
	if !commandAllowed(&sdk.Context{}, "#椰奶状态") {
		t.Fatal("missing arbiter should not block")
	}
}

func TestAllowListParsesStringsAndNumbers(t *testing.T) {
	view := newFakeConfig(map[string]any{
		"allow_users":  []any{"123", float64(456), 0, -1, "bad"},
		"allow_groups": []string{"789"},
	})
	cfg := loadNSFWConfig(view)
	if len(cfg.AllowUsers) != 2 || cfg.AllowUsers[0] != 123 || cfg.AllowUsers[1] != 456 {
		t.Fatalf("allow_users = %#v", cfg.AllowUsers)
	}
	if len(cfg.AllowGroups) != 1 || cfg.AllowGroups[0] != 789 {
		t.Fatalf("allow_groups = %#v", cfg.AllowGroups)
	}
}

func TestSchemaListsUseStringDefaults(t *testing.T) {
	for _, field := range nsfwSchema().Fields {
		if field.Kind == sdk.ConfigFieldList {
			if _, ok := field.Default.([]string); !ok {
				t.Fatalf("list field %s default is %T, want []string", field.Key, field.Default)
			}
		}
	}
}
