package logier

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type fortuneConcurrentStore struct {
	mu     sync.Mutex
	values map[string][]byte
}

func newFortuneConcurrentStore() *fortuneConcurrentStore {
	return &fortuneConcurrentStore{values: make(map[string][]byte)}
}

func (s *fortuneConcurrentStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.values[key]
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), value...), nil
}

func (s *fortuneConcurrentStore) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[key] = append([]byte(nil), value...)
	return nil
}

func (s *fortuneConcurrentStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, key)
	return nil
}

func (s *fortuneConcurrentStore) SetNX(_ context.Context, key string, value []byte, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.values[key]; ok {
		return false, nil
	}
	s.values[key] = append([]byte(nil), value...)
	return true, nil
}

func (s *fortuneConcurrentStore) CompareAndSwap(_ context.Context, key string, expectedOld, newValue []byte, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.values[key]
	if expectedOld == nil {
		if ok {
			return false, nil
		}
	} else if !ok || !bytes.Equal(current, expectedOld) {
		return false, nil
	}
	s.values[key] = append([]byte(nil), newValue...)
	return true, nil
}

type fortuneReplyCapture struct {
	mu       sync.Mutex
	outgoing []sdk.Outgoing
}

func (s *fortuneReplyCapture) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outgoing = append(s.outgoing, outgoing)
	return sdk.SendResult{MessageID: 1}, nil
}

func (s *fortuneReplyCapture) DeleteMessage(context.Context, int64) error { return nil }

func (s *fortuneReplyCapture) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var builder strings.Builder
	for _, outgoing := range s.outgoing {
		for _, segment := range outgoing.Message {
			if text, ok := segment.Data["text"].(string); ok {
				builder.WriteString(text)
			}
		}
	}
	return builder.String()
}

type fortuneAlwaysTextRenderer struct{}

func (fortuneAlwaysTextRenderer) Render(context.Context, sdk.RenderRequest) (sdk.RenderImage, error) {
	return sdk.RenderImage{}, sdk.ErrRenderUnavailable
}

func (fortuneAlwaysTextRenderer) RenderWithFallback(context.Context, sdk.RenderRequest) sdk.RenderOutcome {
	return sdk.RenderOutcome{Text: "测试文本降级", Err: sdk.ErrRenderUnavailable}
}

type fortuneConcurrentCall struct {
	ctx    *sdk.Context
	sender *fortuneReplyCapture
	redraw bool
}

func newFortuneConcurrentCall(store sdk.KVStore, accountID, userID, groupID int64, redraw bool) fortuneConcurrentCall {
	messageType := "private"
	if groupID > 0 {
		messageType = "group"
	}
	sender := &fortuneReplyCapture{}
	return fortuneConcurrentCall{
		ctx: &sdk.Context{
			Event: &sdk.Event{
				SelfID: accountID, UserID: userID, GroupID: groupID, MessageType: messageType,
				Sender: sdk.SenderInfo{UserID: userID, Nickname: "并发测试员"},
			},
			Runtime: sdk.RuntimeContext{AccountID: accountID, UserID: userID, GroupID: groupID, MessageType: messageType},
			Store:   store,
			Sender:  sender,
			Render:  fortuneAlwaysTextRenderer{},
		},
		sender: sender,
		redraw: redraw,
	}
}

func newConcurrentFortunePlugin() *fortunePlugin {
	return NewFortune(FortuneOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		Rand: func(int) int { return 0 },
	}).(*fortunePlugin)
}

// runFortuneConcurrentCalls uses a start gate, not sleeps or repeated attempts:
// every handler is ready before any handler may enter its state transition.
func runFortuneConcurrentCalls(t *testing.T, p *fortunePlugin, calls []fortuneConcurrentCall) {
	t.Helper()
	start := make(chan struct{})
	var ready sync.WaitGroup
	var done sync.WaitGroup
	ready.Add(len(calls))
	done.Add(len(calls))
	errs := make(chan error, len(calls))
	for _, call := range calls {
		call := call
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			_, err := p.handle(context.Background(), call.ctx, call.redraw)
			errs <- err
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent handle error = %v", err)
		}
	}
}

func assertFortuneStatuses(t *testing.T, calls []fortuneConcurrentCall, want map[string]int) {
	t.Helper()
	got := make(map[string]int)
	for _, call := range calls {
		text := call.sender.text()
		matched := false
		for status := range want {
			if strings.Contains(text, "状态："+status) {
				got[status]++
				matched = true
			}
		}
		if !matched {
			t.Fatalf("reply has no expected status: %q", text)
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("status counts = %v, want %v", got, want)
	}
}

func assertFortuneLocksEmpty(t *testing.T, p *fortunePlugin) {
	t.Helper()
	p.locks.mu.Lock()
	defer p.locks.mu.Unlock()
	if len(p.locks.entries) != 0 {
		t.Fatalf("fortune lock entries retained = %d", len(p.locks.entries))
	}
}

func TestFortuneConcurrentFirstDrawAcrossGroups(t *testing.T) {
	store := newFortuneConcurrentStore()
	p := newConcurrentFortunePlugin()
	calls := []fortuneConcurrentCall{
		newFortuneConcurrentCall(store, 10, 20, 100, false),
		newFortuneConcurrentCall(store, 10, 20, 200, false),
	}
	runFortuneConcurrentCalls(t, p, calls)
	assertFortuneStatuses(t, calls, map[string]int{
		"今日运势已测算":      1,
		"今日已测算，签文保持不变": 1,
	})
	record, _, err := p.loadRecord(context.Background(), store, fortuneKey(10, 20))
	if err != nil || record.Date != "2026-11-16" || record.Redrawn {
		t.Fatalf("stored first-draw record = %+v, err = %v", record, err)
	}
	assertFortuneLocksEmpty(t, p)
}

func TestFortuneConcurrentRedrawAcrossGroups(t *testing.T) {
	store := newFortuneConcurrentStore()
	p := newConcurrentFortunePlugin()
	key := fortuneKey(10, 20)
	seed, err := json.Marshal(fortuneRecord{Date: "2026-11-16", Index: 0})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(context.Background(), key, seed, 0); err != nil {
		t.Fatal(err)
	}
	calls := []fortuneConcurrentCall{
		newFortuneConcurrentCall(store, 10, 20, 100, true),
		newFortuneConcurrentCall(store, 10, 20, 200, true),
	}
	runFortuneConcurrentCalls(t, p, calls)
	assertFortuneStatuses(t, calls, map[string]int{
		fortuneRedrawnStatus:   1,
		fortuneExhaustedStatus: 1,
	})
	record, _, err := p.loadRecord(context.Background(), store, key)
	if err != nil || !record.Redrawn || record.Index != 1 {
		t.Fatalf("stored redraw record = %+v, err = %v", record, err)
	}
	assertFortuneLocksEmpty(t, p)
}

func TestFortuneConcurrentGroupAndPrivate(t *testing.T) {
	store := newFortuneConcurrentStore()
	p := newConcurrentFortunePlugin()
	calls := []fortuneConcurrentCall{
		newFortuneConcurrentCall(store, 10, 20, 100, false),
		newFortuneConcurrentCall(store, 10, 20, 0, false),
	}
	runFortuneConcurrentCalls(t, p, calls)
	assertFortuneStatuses(t, calls, map[string]int{
		"今日运势已测算":      1,
		"今日已测算，签文保持不变": 1,
	})
	assertFortuneLocksEmpty(t, p)
}

func TestFortuneConcurrentAccountsStayIsolated(t *testing.T) {
	store := newFortuneConcurrentStore()
	p := newConcurrentFortunePlugin()
	calls := []fortuneConcurrentCall{
		newFortuneConcurrentCall(store, 10, 20, 100, false),
		newFortuneConcurrentCall(store, 11, 20, 100, false),
	}
	runFortuneConcurrentCalls(t, p, calls)
	assertFortuneStatuses(t, calls, map[string]int{"今日运势已测算": 2})
	for _, accountID := range []int64{10, 11} {
		record, _, err := p.loadRecord(context.Background(), store, fortuneKey(accountID, 20))
		if err != nil || record.Date != "2026-11-16" {
			t.Fatalf("account %d record = %+v, err = %v", accountID, record, err)
		}
	}
	assertFortuneLocksEmpty(t, p)
}

func TestFortuneLockSetReleasesAndRemovesEntries(t *testing.T) {
	var locks fortuneLockSet
	release := locks.lock("account:user")
	locks.mu.Lock()
	entry := locks.entries["account:user"]
	locks.mu.Unlock()
	if entry == nil {
		t.Fatal("missing lock entry")
	}
	if entry.mu.TryLock() {
		entry.mu.Unlock()
		t.Fatal("an acquired state lock allowed a second acquisition")
	}
	release()
	if !entry.mu.TryLock() {
		t.Fatal("state lock remained locked after release")
	}
	entry.mu.Unlock()
	for index := 0; index < 16; index++ {
		release := locks.lock(fmt.Sprintf("temporary:%d", index))
		release()
	}
	locks.mu.Lock()
	defer locks.mu.Unlock()
	if len(locks.entries) != 0 {
		t.Fatalf("lock entries accumulated = %d", len(locks.entries))
	}
}
