package logier

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// signWriteStore is a deterministic KV facade for checking whether the
// check-in handler actually issued a durable board write. It counts Set
// attempts by key and can inject failures without changing plugin code.
type signWriteStore struct {
	mu          sync.Mutex
	values      map[string][]byte
	setAttempts map[string]int
	setFailures map[string]error
}

func newSignWriteStore() *signWriteStore {
	return &signWriteStore{
		values:      make(map[string][]byte),
		setAttempts: make(map[string]int),
		setFailures: make(map[string]error),
	}
}

func (s *signWriteStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.values[key]
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), value...), nil
}

func (s *signWriteStore) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setAttempts[key]++
	if err := s.setFailures[key]; err != nil {
		return err
	}
	s.values[key] = append([]byte(nil), value...)
	return nil
}

func (s *signWriteStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, key)
	return nil
}

func (s *signWriteStore) SetNX(_ context.Context, key string, value []byte, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setAttempts[key]++
	if err := s.setFailures[key]; err != nil {
		return false, err
	}
	if _, ok := s.values[key]; ok {
		return false, nil
	}
	s.values[key] = append([]byte(nil), value...)
	return true, nil
}

func (s *signWriteStore) CompareAndSwap(_ context.Context, key string, expectedOld, newValue []byte, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setAttempts[key]++
	if err := s.setFailures[key]; err != nil {
		return false, err
	}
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

func (s *signWriteStore) attemptCount(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setAttempts[key]
}

func (s *signWriteStore) failSet(key string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setFailures[key] = err
}

func (s *signWriteStore) recoverSet(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.setFailures, key)
}

func (s *signWriteStore) put(t *testing.T, key string, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.values[key] = raw
	s.mu.Unlock()
}

func (s *signWriteStore) get(t *testing.T, key string, target any) bool {
	t.Helper()
	s.mu.Lock()
	raw, ok := s.values[key]
	s.mu.Unlock()
	if !ok {
		return false
	}
	if err := json.Unmarshal(raw, target); err != nil {
		t.Fatal(err)
	}
	return true
}

func newSignWritePlugin(t *testing.T, store *signWriteStore, groupID int64) (*signPlugin, *sdk.Context, *int) {
	t.Helper()
	randomCalls := 0
	p := NewSign(SignOptions{
		Now: func() time.Time { return time.Date(2026, 11, 20, 10, 0, 0, 0, time.Local) },
		RandIntn: func(int) int {
			randomCalls++
			return 3
		},
	}).(*signPlugin)
	c := &sdk.Context{
		Event: &sdk.Event{
			SelfID: 10, UserID: 20, GroupID: groupID, MessageType: "group",
		},
		Runtime: sdk.RuntimeContext{AccountID: 10, UserID: 20, GroupID: groupID, MessageType: "group"},
		Store:   store,
	}
	return p, c, &randomCalls
}

func TestSignBoardWriteOnlyWhenExactEntryIsMissingOrStale(t *testing.T) {
	cases := []struct {
		name       string
		record     signRecord
		board      map[string]int
		wantWrites int
		wantRank   int
	}{
		{
			name:       "consistent",
			record:     signRecord{Favor: 4, Days: 1, LastDate: "2026-11-20", LastGain: 4},
			board:      map[string]int{"20": 4},
			wantWrites: 0,
			wantRank:   1,
		},
		{
			name:       "missing-key",
			record:     signRecord{Favor: 4, Days: 1, LastDate: "2026-11-20", LastGain: 4},
			board:      map[string]int{"30": 8},
			wantWrites: 1,
			wantRank:   2,
		},
		{
			name:       "stale-value",
			record:     signRecord{Favor: 4, Days: 1, LastDate: "2026-11-20", LastGain: 4},
			board:      map[string]int{"20": 3},
			wantWrites: 1,
			wantRank:   1,
		},
		{
			name:       "zero-is-present",
			record:     signRecord{Favor: 0, Days: 1, LastDate: "2026-11-20"},
			board:      map[string]int{"20": 0},
			wantWrites: 0,
			wantRank:   1,
		},
		{
			name:       "zero-is-not-missing",
			record:     signRecord{Favor: 0, Days: 1, LastDate: "2026-11-20"},
			board:      map[string]int{"30": 0},
			wantWrites: 1,
			wantRank:   1,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			store := newSignWriteStore()
			p, c, randomCalls := newSignWritePlugin(t, store, 100)
			store.put(t, signUserKey(10, 20), test.record)
			store.put(t, signGroupKey(10, 100), signBoard{Favor: test.board})

			state, err := p.apply(context.Background(), c, "2026-11-20", true)
			if err != nil {
				t.Fatalf("apply() error = %v", err)
			}
			if got := store.attemptCount(signGroupKey(10, 100)); got != test.wantWrites {
				t.Fatalf("board Set attempts = %d, want %d", got, test.wantWrites)
			}
			if state.status != signRepeatStatus || state.favor != test.record.Favor || state.rank != test.wantRank {
				t.Fatalf("state = %+v", state)
			}
			if *randomCalls != 0 {
				t.Fatalf("repeat called the gain source %d times", *randomCalls)
			}

			var board signBoard
			if !store.get(t, signGroupKey(10, 100), &board) {
				t.Fatal("board is absent after apply")
			}
			favor, present := board.Favor["20"]
			if !present || favor != test.record.Favor {
				t.Fatalf("board entry = %d/%v, want present with %d", favor, present, test.record.Favor)
			}
		})
	}
}

func TestSignNeedsWriteFailureHidesRankAndNextRepeatRepairs(t *testing.T) {
	store := newSignWriteStore()
	p, c, randomCalls := newSignWritePlugin(t, store, 100)
	store.put(t, signUserKey(10, 20), signRecord{Favor: 4, Days: 1, LastDate: "2026-11-20", LastGain: 4})
	store.put(t, signGroupKey(10, 100), signBoard{Favor: map[string]int{"20": 3}})
	boardKey := signGroupKey(10, 100)
	store.failSet(boardKey, errors.New("injected board write failure"))

	state, err := p.apply(context.Background(), c, "2026-11-20", true)
	if err != nil {
		t.Fatalf("failed board write must not fail the check-in: %v", err)
	}
	if state.status != signRepeatStatus || state.favor != 4 || state.days != 1 || state.rankText != "群排名暂不可用" {
		t.Fatalf("degraded repeat state = %+v", state)
	}
	var board signBoard
	if !store.get(t, boardKey, &board) || board.Favor["20"] != 3 {
		t.Fatalf("failed write unexpectedly changed board: %+v", board)
	}

	store.recoverSet(boardKey)
	state, err = p.apply(context.Background(), c, "2026-11-20", true)
	if err != nil || state.status != signRepeatStatus || state.favor != 4 || state.days != 1 || state.rank != 1 {
		t.Fatalf("repaired repeat state = %+v, err = %v", state, err)
	}
	if !store.get(t, boardKey, &board) || board.Favor["20"] != 4 {
		t.Fatalf("repaired board = %+v", board)
	}
	if *randomCalls != 0 {
		t.Fatalf("repeat repair called the gain source %d times", *randomCalls)
	}
}

func TestSignCrossGroupSharesPersonalRecordButNotBoardEntry(t *testing.T) {
	store := newSignWriteStore()
	p, c, randomCalls := newSignWritePlugin(t, store, 100)

	if _, err := p.apply(context.Background(), c, "2026-11-20", true); err != nil {
		t.Fatalf("first group check-in: %v", err)
	}
	c.Event.GroupID = 200
	c.Runtime.GroupID = 200
	if _, err := p.apply(context.Background(), c, "2026-11-20", true); err != nil {
		t.Fatalf("second group check-in: %v", err)
	}

	var group100, group200 signBoard
	if !store.get(t, signGroupKey(10, 100), &group100) || group100.Favor["20"] != 4 {
		t.Fatalf("group 100 board = %+v", group100)
	}
	if !store.get(t, signGroupKey(10, 200), &group200) || group200.Favor["20"] != 4 {
		t.Fatalf("group 200 board = %+v", group200)
	}
	var record signRecord
	if !store.get(t, signUserKey(10, 20), &record) || record.Favor != 4 || record.Days != 1 {
		t.Fatalf("shared personal record = %+v", record)
	}
	if *randomCalls != 1 {
		t.Fatalf("gain source calls = %d, want one daily gain", *randomCalls)
	}

	// Mutating the second board must not alter the first: they are independent
	// JSON values under separate account+group keys.
	group200.Favor["20"] = 7
	store.put(t, signGroupKey(10, 200), group200)
	if !store.get(t, signGroupKey(10, 100), &group100) || group100.Favor["20"] != 4 {
		t.Fatalf("group 100 board was contaminated: %+v", group100)
	}
}

func TestSignMissingGroupBoardIsRepairedForAlreadySignedUser(t *testing.T) {
	store := newSignWriteStore()
	p, c, randomCalls := newSignWritePlugin(t, store, 100)

	// A private check-in already records today's gain. The first group check-in
	// shares that personal record but still has to create the missing group board.
	c.Event.GroupID = 0
	c.Event.MessageType = "private"
	c.Runtime.GroupID = 0
	c.Runtime.MessageType = "private"
	if _, err := p.apply(context.Background(), c, "2026-11-20", false); err != nil {
		t.Fatalf("private check-in: %v", err)
	}
	c.Event.GroupID = 100
	c.Event.MessageType = "group"
	c.Runtime.GroupID = 100
	c.Runtime.MessageType = "group"
	state, err := p.apply(context.Background(), c, "2026-11-20", true)
	if err != nil || state.status != signRepeatStatus || state.rank != 1 || state.favor != 4 {
		t.Fatalf("first group check-in state = %+v, err = %v", state, err)
	}
	if got := store.attemptCount(signGroupKey(10, 100)); got != 1 {
		t.Fatalf("missing board Set attempts = %d, want 1", got)
	}
	if *randomCalls != 1 {
		t.Fatalf("gain source calls = %d, want one", *randomCalls)
	}
}
