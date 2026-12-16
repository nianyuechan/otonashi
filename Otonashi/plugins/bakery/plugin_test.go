package bakery

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type sink struct {
	sdk.Sender
	mu    sync.Mutex
	texts []string
}

func (s *sink) SendMessage(_ context.Context, m sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(m.Message) > 0 {
		if t, ok := m.Message[0].Data["text"].(string); ok {
			s.texts = append(s.texts, t)
		}
	}
	return sdk.SendResult{}, nil
}

type testView struct{ raw json.RawMessage }

func (testView) Revision() uint64 { return 1 }
func (v testView) Get(key string) (json.RawMessage, bool) {
	if key == "enabled" {
		return v.raw, true
	}
	return nil, false
}

func TestShop(t *testing.T) {
	s := storage.NewMemory().Scope(PluginID)
	p := plugin{now: func() time.Time { return time.Unix(200, 0) }}
	run := func(cmd string) {
		_, err := p.shop(t.Context(), &sdk.Context{Runtime: sdk.RuntimeContext{AccountID: 1}, Sender: &sink{}, Store: s, Event: &sdk.Event{GroupID: 3, UserID: 2, Message: []sdk.Segment{sdk.Text(cmd)}}})
		if err != nil {
			t.Error(err)
		}
	}
	read := func() inventory {
		var x inventory
		raw, err := s.Get(t.Context(), "bag:1:3:2")
		if err != nil || json.Unmarshal(raw, &x) != nil {
			t.Fatal("missing state")
		}
		return x
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { run("#买面包") })
	}
	wg.Wait()
	v := read()
	if v.Next != 230 || v.Owned < 1 || v.Owned > 10 {
		t.Fatal(v)
	}
	rawBoard, err := s.Get(t.Context(), "board:1:3")
	var b board
	if err != nil || json.Unmarshal(rawBoard, &b) != nil || b[2] != v.Owned {
		t.Fatalf("board = %v err = %v", b, err)
	}
	run("#买面包")
	run("#吃面包")
	next := read()
	if next.Owned < 0 || next.Eaten < 1 || next.Owned+next.Eaten != v.Owned {
		t.Fatal(next)
	}
	rawBoard, err = s.Get(t.Context(), "board:1:3")
	if err != nil || json.Unmarshal(rawBoard, &b) != nil || b[2] != next.Owned {
		t.Fatalf("board after eat = %v err = %v", b, err)
	}
}
func TestRanking(t *testing.T) {
	s := board{1: 3, 2: 8, 3: 8}
	if !strings.Contains(s.ranking(3), "第 2 名 · 8 个（你）") {
		t.Fatal("tie order")
	}
}
func TestConcurrentUsersIsolatedBags(t *testing.T) {
	store := storage.NewMemory().Scope(PluginID)
	p := plugin{now: func() time.Time { return time.Unix(300, 0) }}
	var wg sync.WaitGroup
	for i := 1; i <= 12; i++ {
		wg.Go(func() {
			_, err := p.shop(t.Context(), &sdk.Context{Runtime: sdk.RuntimeContext{AccountID: 1}, Sender: &sink{}, Store: store, Event: &sdk.Event{GroupID: 5, UserID: int64(100 + i), Message: []sdk.Segment{sdk.Text("#买面包")}}})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	rawBoard, err := store.Get(t.Context(), "board:1:5")
	var b board
	if err != nil || json.Unmarshal(rawBoard, &b) != nil || len(b) != 12 {
		t.Fatalf("board members = %d err = %v", len(b), err)
	}
	for i := 1; i <= 12; i++ {
		raw, err := store.Get(t.Context(), bagKey(1, 5, int64(100+i)))
		var x inventory
		if err != nil || json.Unmarshal(raw, &x) != nil || x.Owned < 1 || x.Owned > 10 {
			t.Fatalf("bag %d = %+v err = %v", i, x, err)
		}
	}
}

type conflictBoardStore struct {
	sdk.KVStore
	mu        sync.Mutex
	remaining int
	calls     int
}

func (s *conflictBoardStore) CompareAndSwap(ctx context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	s.calls++
	if s.remaining > 0 {
		s.remaining--
		s.mu.Unlock()
		return false, nil
	}
	s.mu.Unlock()
	return s.KVStore.CompareAndSwap(ctx, key, expectedOld, newValue, ttl)
}

func TestSyncBoardRetriesCASConflicts(t *testing.T) {
	base := storage.NewMemory().Scope(PluginID)
	wrapped := &conflictBoardStore{KVStore: base, remaining: 16}
	if err := syncBoard(t.Context(), wrapped, "board:1:9", 42, 7); err != nil {
		t.Fatalf("syncBoard after conflicts: %v", err)
	}
	raw, err := base.Get(t.Context(), "board:1:9")
	var b board
	if err != nil || json.Unmarshal(raw, &b) != nil {
		t.Fatalf("read board: err=%v raw=%q", err, raw)
	}
	if b[42] != 7 {
		t.Fatalf("board[42] = %d, want 7 (board=%v)", b[42], b)
	}
	if wrapped.calls != 17 {
		t.Fatalf("CAS calls = %d, want 17", wrapped.calls)
	}
}

func TestSyncBoardSurfacesPersistentCASConflicts(t *testing.T) {
	base := storage.NewMemory().Scope(PluginID)
	wrapped := &conflictBoardStore{KVStore: base, remaining: 1 << 30}
	err := syncBoard(t.Context(), wrapped, "board:1:10", 43, 9)
	if err == nil {
		t.Fatal("syncBoard returned nil after exhausting CAS retries")
	}
	wrapped.mu.Lock()
	calls := wrapped.calls
	wrapped.mu.Unlock()
	if calls != boardAttempts {
		t.Fatalf("CAS calls = %d, want %d", calls, boardAttempts)
	}
	if raw, getErr := base.Get(t.Context(), "board:1:10"); getErr == nil && len(raw) != 0 {
		t.Fatalf("board persisted despite all CAS conflicts: %q", raw)
	}
}

func TestConcurrentBoardSyncKeepsEveryMember(t *testing.T) {
	store := storage.NewMemory().Scope(PluginID)
	const users = 32
	var wg sync.WaitGroup
	for i := 1; i <= users; i++ {
		wg.Go(func() {
			user := int64(500 + i)
			if err := syncBoard(t.Context(), store, "board:1:7", user, i); err != nil {
				t.Errorf("syncBoard user %d: %v", user, err)
			}
		})
	}
	wg.Wait()
	raw, err := store.Get(t.Context(), "board:1:7")
	if err != nil {
		t.Fatalf("read board: %v", err)
	}
	var b board
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatalf("decode board: %v", err)
	}
	if len(b) != users {
		t.Fatalf("board members = %d, want %d", len(b), users)
	}
	for i := 1; i <= users; i++ {
		if got := b[int64(500+i)]; got != i {
			t.Fatalf("board[%d] = %d, want %d", 500+i, got, i)
		}
	}
}

func TestDisabledSwitch(t *testing.T) {
	store := storage.NewMemory().Scope(PluginID)
	p := plugin{now: func() time.Time { return time.Unix(400, 0) }}
	disabled := &sdk.Context{
		Runtime: sdk.RuntimeContext{AccountID: 1}, Sender: &sink{}, Store: store,
		Config: testView{raw: json.RawMessage("false")},
		Event:  &sdk.Event{GroupID: 5, UserID: 2, Message: []sdk.Segment{sdk.Text("#买面包")}},
	}
	result, err := p.shop(t.Context(), disabled)
	if err != nil || result != sdk.Next {
		t.Fatalf("disabled result = %v, %v; want Next, nil", result, err)
	}
	if _, err := store.Get(t.Context(), bagKey(1, 5, 2)); err == nil {
		t.Fatal("disabled plugin still wrote a bag")
	}
	malformed := &sdk.Context{
		Runtime: sdk.RuntimeContext{AccountID: 1}, Sender: &sink{}, Store: store,
		Config: testView{raw: json.RawMessage("not-json")},
		Event:  &sdk.Event{GroupID: 5, UserID: 2, Message: []sdk.Segment{sdk.Text("#面包帮助")}},
	}
	result, err = p.shop(t.Context(), malformed)
	if err != nil || result != sdk.Stop {
		t.Fatalf("malformed enabled result = %v, %v; want Stop, nil", result, err)
	}
}
