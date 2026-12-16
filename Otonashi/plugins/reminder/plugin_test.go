package reminder

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestParse(t *testing.T) {
	d, s, ok := parse("1小时30分后提醒 开会")
	if !ok || s != "开会" || d != 90*time.Minute {
		t.Fatal(d, s, ok)
	}
	for _, v := range []string{"3秒后提醒 a", "1时1时后提醒 a", "2分后提醒 ", "25小时后提醒 a", "5分3小时后提醒 a", "1秒坏后提醒 a"} {
		if _, _, ok := parse(v); ok {
			t.Fatal(v)
		}
	}
}

type sink struct {
	sdk.Sender
	mu       sync.Mutex
	messages []sdk.Outgoing
	attempts int
	fail     func(m sdk.Outgoing, attempt int) bool
}

func (s *sink) SendMessage(_ context.Context, m sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attempts++
	if s.fail != nil && s.fail(m, s.attempts) {
		return sdk.SendResult{}, errors.New("send failed")
	}
	s.messages = append(s.messages, m)
	return sdk.SendResult{}, nil
}

func (s *sink) delivered() []sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdk.Outgoing(nil), s.messages...)
}

func (s *sink) attemptCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attempts
}

func (s *sink) setFail(fn func(m sdk.Outgoing, attempt int) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail = fn
}

func messageText(m sdk.Outgoing) string {
	if len(m.Message) == 0 {
		return ""
	}
	last := m.Message[len(m.Message)-1]
	text, _ := last.Data["text"].(string)
	return text
}

type testView struct{ raw json.RawMessage }

func (testView) Revision() uint64 { return 1 }
func (v testView) Get(key string) (json.RawMessage, bool) {
	if key == "enabled" {
		return v.raw, true
	}
	return nil, false
}

func indexEntries(t *testing.T, store sdk.KVStore) []entry {
	t.Helper()
	raw, err := store.Get(t.Context(), indexKey)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var list []entry
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	return list
}

func newReminder(t *testing.T, p plugin, store sdk.KVStore, account, group, user int64, text string) {
	t.Helper()
	event := &sdk.Event{GroupID: group, UserID: user, Message: []sdk.Segment{sdk.Text(text)}}
	if group > 0 {
		event.MessageType = "group"
	} else {
		event.MessageType = "private"
	}
	c := &sdk.Context{Runtime: sdk.RuntimeContext{AccountID: account}, Event: event, Store: store, Sender: &sink{}}
	result, err := p.handle(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	if result != sdk.Stop {
		t.Fatalf("handle(%q) result = %v, want Stop", text, result)
	}
}

func TestIsolationCancellationAndConcurrentDelivery(t *testing.T) {
	now := time.Unix(100, 0)
	p := plugin{now: func() time.Time { return now }}
	store := storage.NewMemory().Scope(PluginID)
	out := &sink{}
	task := &sdk.TaskContext{Store: store, Sender: out}
	run := func(a, g, u int64, text string) {
		t.Helper()
		event := &sdk.Event{GroupID: g, UserID: u, Message: []sdk.Segment{sdk.Text(text)}}
		c := &sdk.Context{Runtime: sdk.RuntimeContext{AccountID: a}, Event: event, Store: store, Sender: &sink{}}
		if _, err := p.handle(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
	run(1, 2, 3, "#5秒后提醒 读书")
	run(1, 2, 3, "#5秒后提醒 重复")
	run(1, 4, 3, "#5秒后提醒 不发送")
	run(1, 4, 5, "#取消提醒")
	run(2, 0, 3, "#5秒后提醒 喝水")
	run(1, 4, 3, "#取消提醒")
	if err := p.deliver(t.Context(), task); err != nil || len(out.delivered()) != 0 {
		t.Fatal(err)
	}
	if entries := indexEntries(t, store); len(entries) != 2 {
		t.Fatalf("index entries = %+v, want 2", entries)
	}
	now = now.Add(5 * time.Second)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if err := p.deliver(t.Context(), task); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	delivered := out.delivered()
	if len(delivered) != 2 {
		t.Fatal(len(delivered))
	}
	if out.attemptCount() != 2 {
		t.Fatalf("send attempts = %d, want 2 (no duplicate delivery)", out.attemptCount())
	}
	var group, private bool
	for _, m := range delivered {
		if m.AccountID == 1 {
			group = m.GroupID == 2 && m.UserID == 0 && m.Message[0].Type == "at" && m.Message[1].Data["text"] == "【提醒】读书"
		} else {
			private = m.AccountID == 2 && m.UserID == 3 && m.GroupID == 0 && len(m.Message) == 1
		}
	}
	if !group || !private {
		t.Fatal("incorrect route")
	}
	if entries := indexEntries(t, store); len(entries) != 0 {
		t.Fatalf("index not cleaned after delivery: %+v", entries)
	}
	run(1, 0, 3, "#5秒后提醒 过期")
	now = now.Add(time.Hour)
	if err := p.deliver(t.Context(), task); err != nil || len(out.delivered()) != 2 {
		t.Fatal("stale reminder")
	}
}

func TestTransientSendFailureRetriesOnceWithoutLoss(t *testing.T) {
	now := time.Unix(1000, 0)
	p := plugin{now: func() time.Time { return now }}
	store := storage.NewMemory().Scope(PluginID)
	out := &sink{fail: func(sdk.Outgoing, int) bool { return true }}
	task := &sdk.TaskContext{Store: store, Sender: out}
	newReminder(t, p, store, 1, 2, 3, "#5秒后提醒 读书")
	now = now.Add(5 * time.Second)
	if err := p.deliver(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	if len(out.delivered()) != 0 || out.attemptCount() != 1 {
		t.Fatalf("first failure delivered=%d attempts=%d", len(out.delivered()), out.attemptCount())
	}
	entries := indexEntries(t, store)
	if len(entries) != 1 || entries[0].Attempts != 1 || entries[0].NextRetry != now.Unix()+retryDelaySeconds || entries[0].LockedUntil != 0 {
		t.Fatalf("retry schedule = %+v", entries)
	}
	if _, err := store.Get(t.Context(), itemKey(owner{1, 2, 3})); err != nil {
		t.Fatalf("body removed before delivery: %v", err)
	}

	// Before NextRetry the retry must not fire again.
	out.setFail(nil)
	if err := p.deliver(t.Context(), task); err != nil || out.attemptCount() != 1 {
		t.Fatalf("delivered before retry window: attempts=%d err=%v", out.attemptCount(), err)
	}
	now = now.Add(retryDelaySeconds * time.Second)
	if err := p.deliver(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	delivered := out.delivered()
	if len(delivered) != 1 || messageText(delivered[0]) != "【提醒】读书" {
		t.Fatalf("retried delivery = %+v", delivered)
	}
	if out.attemptCount() != 2 {
		t.Fatalf("attempts = %d, want 2", out.attemptCount())
	}
	if entries := indexEntries(t, store); len(entries) != 0 {
		t.Fatalf("index after success = %+v", entries)
	}
	if _, err := store.Get(t.Context(), itemKey(owner{1, 2, 3})); !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("body after success err = %v, want ErrKeyNotFound", err)
	}
	now = now.Add(time.Hour)
	if err := p.deliver(t.Context(), task); err != nil || out.attemptCount() != 2 {
		t.Fatalf("delivered more than once: attempts=%d err=%v", out.attemptCount(), err)
	}
}

func TestSingleFailureDoesNotBlockOtherRecipients(t *testing.T) {
	now := time.Unix(2000, 0)
	p := plugin{now: func() time.Time { return now }}
	store := storage.NewMemory().Scope(PluginID)
	out := &sink{fail: func(m sdk.Outgoing, _ int) bool { return strings.Contains(messageText(m), "A") }}
	task := &sdk.TaskContext{Store: store, Sender: out}
	newReminder(t, p, store, 1, 2, 10, "#5秒后提醒 开会A")
	newReminder(t, p, store, 1, 2, 11, "#5秒后提醒 开会B")
	now = now.Add(5 * time.Second)
	if err := p.deliver(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	delivered := out.delivered()
	if len(delivered) != 1 || messageText(delivered[0]) != "【提醒】开会B" {
		t.Fatalf("isolated delivery = %+v", delivered)
	}
	entries := indexEntries(t, store)
	if len(entries) != 1 || entries[0].Owner.User != 10 || entries[0].Attempts != 1 {
		t.Fatalf("failed entry schedule = %+v", entries)
	}

	out.setFail(nil)
	now = now.Add(retryDelaySeconds * time.Second)
	if err := p.deliver(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	delivered = out.delivered()
	if len(delivered) != 2 {
		t.Fatalf("delivered = %d, want 2", len(delivered))
	}
	seen := map[string]int{}
	for _, m := range delivered {
		seen[messageText(m)]++
	}
	if seen["【提醒】开会A"] != 1 || seen["【提醒】开会B"] != 1 {
		t.Fatalf("delivery counts = %v", seen)
	}
}

func TestRetryExhaustionAndOfflineExpiryCleanup(t *testing.T) {
	now := time.Unix(3000, 0)
	p := plugin{now: func() time.Time { return now }}
	store := storage.NewMemory().Scope(PluginID)
	out := &sink{fail: func(sdk.Outgoing, int) bool { return true }}
	task := &sdk.TaskContext{Store: store, Sender: out}
	newReminder(t, p, store, 1, 2, 3, "#5秒后提醒 一直失败")
	now = now.Add(5 * time.Second)
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := p.deliver(t.Context(), task); err != nil {
			t.Fatal(err)
		}
		entries := indexEntries(t, store)
		if len(entries) != 1 || entries[0].Attempts != attempt {
			t.Fatalf("after failure %d entries = %+v", attempt, entries)
		}
		now = now.Add(retryDelaySeconds * time.Second)
	}
	if err := p.deliver(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	if out.attemptCount() != maxAttempts+1 {
		t.Fatalf("attempts = %d, want %d", out.attemptCount(), maxAttempts+1)
	}
	if entries := indexEntries(t, store); len(entries) != 0 {
		t.Fatalf("exhausted entry not removed: %+v", entries)
	}
	if _, err := store.Get(t.Context(), itemKey(owner{1, 2, 3})); !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("exhausted body err = %v, want ErrKeyNotFound", err)
	}

	// A reminder that is already more than five minutes late is discarded
	// without even trying to send.
	out2 := &sink{}
	task2 := &sdk.TaskContext{Store: store, Sender: out2}
	now = time.Unix(4000, 0)
	newReminder(t, p, store, 1, 2, 4, "#5秒后提醒 过期离线")
	now = now.Add(5*time.Second + staleAfterSeconds*time.Second + time.Second)
	if err := p.deliver(t.Context(), task2); err != nil {
		t.Fatal(err)
	}
	if out2.attemptCount() != 0 || len(out2.delivered()) != 0 {
		t.Fatalf("stale reminder attempted %d sends", out2.attemptCount())
	}
	if entries := indexEntries(t, store); len(entries) != 0 {
		t.Fatalf("stale entry not cleaned: %+v", entries)
	}
	if _, err := store.Get(t.Context(), itemKey(owner{1, 2, 4})); !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("stale body err = %v, want ErrKeyNotFound", err)
	}
}

func TestAccountCancelIsolationAndDisabledSwitch(t *testing.T) {
	now := time.Unix(5000, 0)
	p := plugin{now: func() time.Time { return now }}
	store := storage.NewMemory().Scope(PluginID)
	out := &sink{}
	task := &sdk.TaskContext{Store: store, Sender: out}
	newReminder(t, p, store, 1, 2, 3, "#5秒后提醒 一号")
	newReminder(t, p, store, 2, 0, 3, "#5秒后提醒 二号")
	cancel := &sdk.Context{
		Runtime: sdk.RuntimeContext{AccountID: 1}, Store: store, Sender: &sink{},
		Event: &sdk.Event{GroupID: 2, UserID: 3, Message: []sdk.Segment{sdk.Text("#取消提醒")}},
	}
	if _, err := p.handle(t.Context(), cancel); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(t.Context(), itemKey(owner{1, 2, 3})); !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("cancelled item still present: %v", err)
	}
	now = now.Add(5 * time.Second)
	if err := p.deliver(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	delivered := out.delivered()
	if len(delivered) != 1 || delivered[0].AccountID != 2 || delivered[0].UserID != 3 {
		t.Fatalf("account isolation delivered = %+v", delivered)
	}

	// A disabled plugin answers nothing and its task skips the whole round.
	disabled := &sdk.Context{
		Runtime: sdk.RuntimeContext{AccountID: 1}, Store: store, Sender: &sink{},
		Config: testView{raw: json.RawMessage("false")},
		Event:  &sdk.Event{GroupID: 2, UserID: 9, Message: []sdk.Segment{sdk.Text("#5秒后提醒 不应写入")}},
	}
	result, err := p.handle(t.Context(), disabled)
	if err != nil || result != sdk.Next {
		t.Fatalf("disabled handle = %v, %v; want Next, nil", result, err)
	}
	if _, err := store.Get(t.Context(), itemKey(owner{1, 2, 9})); !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("disabled handle wrote item: %v", err)
	}
	newReminder(t, p, store, 1, 2, 10, "#5秒后提醒 任务停用")
	now = now.Add(5 * time.Second)
	quiet := &sink{}
	disabledTask := &sdk.TaskContext{Store: store, Sender: quiet, Config: testView{raw: json.RawMessage("false")}}
	if err := p.deliver(t.Context(), disabledTask); err != nil {
		t.Fatal(err)
	}
	if quiet.attemptCount() != 0 || len(quiet.delivered()) != 0 {
		t.Fatalf("disabled task delivered %d", quiet.attemptCount())
	}
}
