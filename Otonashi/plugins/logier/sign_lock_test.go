package logier

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func newSignLockPlugin(t *testing.T, store sdk.KVStore) (*signPlugin, *atomic.Int64) {
	t.Helper()
	var randomCalls atomic.Int64
	plugin := NewSign(SignOptions{
		Now: func() time.Time { return time.Date(2026, 11, 20, 10, 0, 0, 0, time.Local) },
		RandIntn: func(int) int {
			randomCalls.Add(1)
			return 3
		},
	}).(*signPlugin)
	return plugin, &randomCalls
}

func signLockContext(accountID, groupID, userID int64, store sdk.KVStore) *sdk.Context {
	messageType := "group"
	if groupID <= 0 {
		messageType = "private"
	}
	return &sdk.Context{
		Event: &sdk.Event{
			SelfID: accountID, UserID: userID, GroupID: groupID, MessageType: messageType,
			MessageID: 700, Sender: sdk.SenderInfo{UserID: userID, Nickname: "并发签到员"},
		},
		Runtime: sdk.RuntimeContext{AccountID: accountID, UserID: userID, GroupID: groupID, MessageType: messageType},
		Store:   store,
	}
}

// TestSignSameUserAcrossPrivateAndGroupsAddsOnce covers one user entering a
// private chat and two groups at the same instant. Only one compare-and-swap on
// the personal record may win; the losers re-read and report a repeat, and every
// board entry must carry the winner's newest favor rather than an older snapshot.
func TestSignSameUserAcrossPrivateAndGroupsAddsOnce(t *testing.T) {
	store := newSignWriteStore()
	plugin, randomCalls := newSignLockPlugin(t, store)
	userID := int64(20)
	store.put(t, signUserKey(10, userID), signRecord{Favor: 7, Days: 5, LastDate: "2026-11-19", LastGain: 3})

	contexts := []*sdk.Context{
		signLockContext(10, 0, userID, store),
		signLockContext(10, 100, userID, store),
		signLockContext(10, 200, userID, store),
	}
	states := make([]signState, len(contexts))
	errs := make([]error, len(contexts))
	start := make(chan struct{})
	var wait sync.WaitGroup
	for index, ctx := range contexts {
		wait.Add(1)
		go func(index int, ctx *sdk.Context) {
			defer wait.Done()
			<-start
			states[index], errs[index] = plugin.apply(context.Background(), ctx, "2026-11-20", ctx.Event.GroupID > 0)
		}(index, ctx)
	}
	close(start)
	wait.Wait()

	for index, err := range errs {
		if err != nil {
			t.Fatalf("apply %d error = %v", index, err)
		}
	}
	if got := randomCalls.Load(); got < 1 || got > int64(len(contexts)) {
		t.Fatalf("gain source called %d times, want between 1 and %d (only one gain may persist)", got, len(contexts))
	}
	firstCount := 0
	for index, state := range states {
		if state.favor != 11 || state.days != 6 {
			t.Fatalf("state %d = %+v, want favor=11 days=6", index, state)
		}
		switch state.status {
		case "签到成功":
			firstCount++
		case signRepeatStatus:
		default:
			t.Fatalf("state %d status = %q", index, state.status)
		}
	}
	if firstCount != 1 {
		t.Fatalf("first-sign states = %d, want exactly 1", firstCount)
	}

	var record signRecord
	if !store.get(t, signUserKey(10, userID), &record) {
		t.Fatal("personal record is absent")
	}
	if record.Favor != 11 || record.Days != 6 || record.LastDate != "2026-11-20" || record.LastGain != 4 {
		t.Fatalf("record = %+v", record)
	}
	for _, groupID := range []int64{100, 200} {
		var board signBoard
		if !store.get(t, signGroupKey(10, groupID), &board) {
			t.Fatalf("board %d is absent", groupID)
		}
		if len(board.Favor) != 1 {
			t.Fatalf("board %d has %d members, want 1", groupID, len(board.Favor))
		}
		if got := board.Favor["20"]; got != 11 {
			t.Fatalf("board %d favor = %d, want 11 (an older snapshot must not win)", groupID, got)
		}
	}
}

// TestSignSameGroupConcurrentUsersKeepEveryMember forces different users of one
// group through the board compare-and-swap together. Every member must survive:
// a losing writer re-reads the whole board before retrying, so no user overwrites
// another user's entry with an older snapshot.
func TestSignSameGroupConcurrentUsersKeepEveryMember(t *testing.T) {
	store := newSignWriteStore()
	plugin, randomCalls := newSignLockPlugin(t, store)
	const users = 24
	contexts := make([]*sdk.Context, users)
	for index := range contexts {
		contexts[index] = signLockContext(10, 100, int64(20+index), store)
	}
	errs := make([]error, users)
	start := make(chan struct{})
	var wait sync.WaitGroup
	for index, ctx := range contexts {
		wait.Add(1)
		go func(index int, ctx *sdk.Context) {
			defer wait.Done()
			<-start
			_, errs[index] = plugin.apply(context.Background(), ctx, "2026-11-20", true)
		}(index, ctx)
	}
	close(start)
	wait.Wait()
	for index, err := range errs {
		if err != nil {
			t.Fatalf("apply %d error = %v", index, err)
		}
	}
	if got := randomCalls.Load(); got != users {
		t.Fatalf("gain source called %d times, want %d", got, users)
	}
	var board signBoard
	if !store.get(t, signGroupKey(10, 100), &board) {
		t.Fatal("board is absent")
	}
	if len(board.Favor) != users {
		t.Fatalf("board has %d members, want %d", len(board.Favor), users)
	}
	for index := 0; index < users; index++ {
		member := fmt.Sprintf("%d", 20+index)
		favor, present := board.Favor[member]
		if !present || favor != 4 {
			t.Fatalf("board member %s = %d/%v, want 4", member, favor, present)
		}
	}
}

// TestSignConcurrentAccountsAreIsolated keeps identical user and group ids in
// two accounts apart: neither the record nor the board may leak across accounts.
func TestSignConcurrentAccountsAreIsolated(t *testing.T) {
	store := newSignWriteStore()
	plugin, randomCalls := newSignLockPlugin(t, store)
	store.put(t, signUserKey(10, 20), signRecord{Favor: 7, Days: 1, LastDate: "2026-11-19", LastGain: 3})
	store.put(t, signUserKey(11, 20), signRecord{Favor: 20, Days: 1, LastDate: "2026-11-19", LastGain: 3})

	contexts := []*sdk.Context{
		signLockContext(10, 100, 20, store),
		signLockContext(11, 100, 20, store),
	}
	start := make(chan struct{})
	var wait sync.WaitGroup
	errs := make([]error, len(contexts))
	for index, ctx := range contexts {
		wait.Add(1)
		go func(index int, ctx *sdk.Context) {
			defer wait.Done()
			<-start
			_, errs[index] = plugin.apply(context.Background(), ctx, "2026-11-20", true)
		}(index, ctx)
	}
	close(start)
	wait.Wait()
	for index, err := range errs {
		if err != nil {
			t.Fatalf("apply %d error = %v", index, err)
		}
	}
	if got := randomCalls.Load(); got != 2 {
		t.Fatalf("gain source called %d times, want 2 (one per account)", got)
	}
	var board10, board11 signBoard
	if !store.get(t, signGroupKey(10, 100), &board10) {
		t.Fatal("account 10 board is absent")
	}
	if !store.get(t, signGroupKey(11, 100), &board11) {
		t.Fatal("account 11 board is absent")
	}
	if len(board10.Favor) != 1 || board10.Favor["20"] != 11 {
		t.Fatalf("account 10 board = %v, want member 20 favor 11", board10.Favor)
	}
	if len(board11.Favor) != 1 || board11.Favor["20"] != 24 {
		t.Fatalf("account 11 board = %v, want member 20 favor 24", board11.Favor)
	}
}

type signPanicStore struct {
	*signWriteStore
	panicKey string
	armed    atomic.Bool
}

func (s *signPanicStore) CompareAndSwap(ctx context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	if key == s.panicKey && s.armed.CompareAndSwap(true, false) {
		panic("injected board write panic")
	}
	return s.signWriteStore.CompareAndSwap(ctx, key, expectedOld, newValue, ttl)
}

// TestSignPanicAfterRecordRepairsBoard covers an abnormal exit during the board
// swap: the personal check-in is already durable, the board stays untouched, and
// a later repeat repairs the ranking without adding favor again. No lock state
// can be leaked because there is no process-local lock.
func TestSignPanicAfterRecordRepairsBoard(t *testing.T) {
	base := newSignWriteStore()
	store := &signPanicStore{signWriteStore: base, panicKey: signGroupKey(10, 100)}
	store.armed.Store(true)
	plugin, randomCalls := newSignLockPlugin(t, store)
	ctx := signLockContext(10, 100, 20, store)

	func() {
		defer func() {
			if recovered := recover(); recovered == nil {
				t.Fatal("apply did not panic at the injected board Set")
			}
		}()
		_, _ = plugin.apply(context.Background(), ctx, "2026-11-20", true)
	}()

	var record signRecord
	if !store.get(t, signUserKey(10, 20), &record) {
		t.Fatal("personal record must be durable after the board panic")
	}
	if record.Favor != 4 || record.Days != 1 || record.LastDate != "2026-11-20" {
		t.Fatalf("record after panic = %+v", record)
	}
	var boardBefore signBoard
	if store.get(t, signGroupKey(10, 100), &boardBefore) {
		t.Fatal("board should still be missing after the injected panic")
	}

	state, err := plugin.apply(context.Background(), ctx, "2026-11-20", true)
	if err != nil {
		t.Fatalf("repeat after panic error = %v", err)
	}
	if state.status != signRepeatStatus || state.favor != 4 || state.rank != 1 {
		t.Fatalf("repeat state = %+v", state)
	}
	if got := randomCalls.Load(); got != 1 {
		t.Fatalf("gain source called %d times, want 1", got)
	}
	var board signBoard
	if !store.get(t, signGroupKey(10, 100), &board) {
		t.Fatal("board was not repaired")
	}
	if got := board.Favor["20"]; got != 4 {
		t.Fatalf("board favor after repair = %d, want 4", got)
	}
}

// TestSignConcurrentStressNoLostUpdate mixes the same users across three
// groups. Every user must gain exactly once even though many goroutines race on
// the same personal record, and every group board must keep all members. A
// bounded retry loop also proves the handler cannot deadlock under this load.
func TestSignConcurrentStressNoLostUpdate(t *testing.T) {
	store := newSignWriteStore()
	plugin, randomCalls := newSignLockPlugin(t, store)
	const users = 8
	const groups = 3
	const repeats = 4
	errCh := make(chan error, users*groups*repeats)
	start := make(chan struct{})
	var wait sync.WaitGroup
	for userIndex := 0; userIndex < users; userIndex++ {
		for groupIndex := 0; groupIndex < groups; groupIndex++ {
			ctx := signLockContext(10, int64(300+groupIndex), int64(20+userIndex), store)
			for repeat := 0; repeat < repeats; repeat++ {
				wait.Add(1)
				go func(ctx *sdk.Context) {
					defer wait.Done()
					<-start
					if _, err := plugin.apply(context.Background(), ctx, "2026-11-20", true); err != nil {
						errCh <- err
					}
				}(ctx)
			}
		}
	}
	close(start)
	done := make(chan struct{})
	go func() {
		wait.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("compare-and-swap stress deadlocked")
	}
	close(errCh)
	for err := range errCh {
		t.Fatalf("apply error = %v", err)
	}
	if got := randomCalls.Load(); got < users {
		t.Fatalf("gain source called %d times, want at least %d (one per user)", got, users)
	}
	for userIndex := 0; userIndex < users; userIndex++ {
		var record signRecord
		if !store.get(t, signUserKey(10, int64(20+userIndex)), &record) {
			t.Fatalf("user %d record is absent", 20+userIndex)
		}
		if record.Favor != 4 || record.Days != 1 || record.LastDate != "2026-11-20" {
			t.Fatalf("user %d record = %+v, want exactly one gain", 20+userIndex, record)
		}
	}
	for groupIndex := 0; groupIndex < groups; groupIndex++ {
		var board signBoard
		if !store.get(t, signGroupKey(10, int64(300+groupIndex)), &board) {
			t.Fatalf("board %d is absent", groupIndex)
		}
		if len(board.Favor) != users {
			t.Fatalf("board %d has %d members, want %d", groupIndex, len(board.Favor), users)
		}
		for userIndex := 0; userIndex < users; userIndex++ {
			member := fmt.Sprintf("%d", 20+userIndex)
			if got := board.Favor[member]; got != 4 {
				t.Fatalf("board %d member %s = %d, want 4", groupIndex, member, got)
			}
		}
	}
}
