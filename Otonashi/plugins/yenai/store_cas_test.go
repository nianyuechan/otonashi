package yenai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// conflictStore fails the first N CompareAndSwap calls to simulate a lost race
// before delegating to the real fake semantics.
type conflictStore struct {
	*fakeStore
	mu       sync.Mutex
	failures int
	calls    int
}

func (s *conflictStore) CompareAndSwap(ctx context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	s.calls++
	fail := s.failures > 0
	if fail {
		s.failures--
	}
	s.mu.Unlock()
	if fail {
		return false, nil
	}
	return s.fakeStore.CompareAndSwap(ctx, key, expectedOld, newValue, ttl)
}

func (s *conflictStore) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// failingCASStore always fails the conditional write with a detail that must
// never reach the log.
type failingCASStore struct {
	*fakeStore
	detail error
}

func (s *failingCASStore) CompareAndSwap(context.Context, string, []byte, []byte, time.Duration) (bool, error) {
	return false, s.detail
}

// TestCompareAndSwapRejectsInvertedArguments pins the SDK parameter order on the
// fake itself: the third argument is the expected value and the fourth is the
// new one. A swapped call must lose, never write.
func TestCompareAndSwapRejectsInvertedArguments(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	key := "allow:1"
	if err := store.Set(ctx, key, []byte("A"), 0); err != nil {
		t.Fatal(err)
	}
	if swapped, err := store.CompareAndSwap(ctx, key, []byte("B"), []byte("A"), 0); err != nil || swapped {
		t.Fatalf("inverted swap = %t/%v, want false/nil", swapped, err)
	}
	if got, err := store.Get(ctx, key); err != nil || string(got) != "A" {
		t.Fatalf("value after inverted swap = %q/%v", got, err)
	}
	if swapped, err := store.CompareAndSwap(ctx, key, []byte("A"), []byte("B"), 0); err != nil || !swapped {
		t.Fatalf("correct swap = %t/%v, want true/nil", swapped, err)
	}
	if swapped, err := store.CompareAndSwap(ctx, key, nil, []byte("C"), 0); err != nil || swapped {
		t.Fatalf("nil expectedOld on an existing key = %t/%v, want false/nil", swapped, err)
	}
}

// TestAllowListRoundTrip covers the four steps a real账号 goes through: first
// write on an empty key, append a second id, remove one, append again.
func TestAllowListRoundTrip(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	c := newContext(textEvent("#椰奶许可 用户 100001"), &fakeSender{}, store, newFakeConfig(map[string]any{"enabled": true}))

	if changed, err := updateAllow(ctx, c, "用户", 100001, true); err != nil || !changed {
		t.Fatalf("first add = %t/%v, want true/nil", changed, err)
	}
	if changed, err := updateAllow(ctx, c, "群", 200001, true); err != nil || !changed {
		t.Fatalf("second add = %t/%v, want true/nil", changed, err)
	}
	state := readAllow(ctx, c)
	if len(state.Users) != 1 || state.Users[0] != 100001 || len(state.Groups) != 1 || state.Groups[0] != 200001 {
		t.Fatalf("allow state after two adds = %+v", state)
	}
	if changed, err := updateAllow(ctx, c, "用户", 100001, false); err != nil || !changed {
		t.Fatalf("remove = %t/%v, want true/nil", changed, err)
	}
	state = readAllow(ctx, c)
	if len(state.Users) != 0 || len(state.Groups) != 1 {
		t.Fatalf("allow state after remove = %+v", state)
	}
	if changed, err := updateAllow(ctx, c, "用户", 777888, true); err != nil || !changed {
		t.Fatalf("third add = %t/%v, want true/nil", changed, err)
	}
	state = readAllow(ctx, c)
	if len(state.Users) != 1 || state.Users[0] != 777888 {
		t.Fatalf("allow state after re-add = %+v", state)
	}
	if store.cas != 4 {
		t.Fatalf("cas calls = %d, want 4 (one per successful write)", store.cas)
	}
	// Re-adding an existing id is a no-op, not a write.
	if changed, err := updateAllow(ctx, c, "用户", 777888, true); err != nil || changed {
		t.Fatalf("duplicate add = %t/%v, want false/nil", changed, err)
	}
}

// TestUpdateAllowRetriesConflicts proves the bounded retry re-reads and lands the
// write after a lost race instead of giving up.
func TestUpdateAllowRetriesConflicts(t *testing.T) {
	ctx := context.Background()
	store := &conflictStore{fakeStore: newFakeStore(), failures: 2}
	c := newContext(textEvent("#椰奶许可 用户 123"), &fakeSender{}, store.fakeStore, newFakeConfig(map[string]any{"enabled": true}))
	// updateAllow reads through c.Store, so the conflict wrapper must be the
	// store the context sees.
	c.Store = store
	changed, err := updateAllow(ctx, c, "用户", 123, true)
	if err != nil || !changed {
		t.Fatalf("add under conflict = %t/%v, want true/nil", changed, err)
	}
	if calls := store.callCount(); calls != 3 {
		t.Fatalf("cas attempts = %d, want 3 (two conflicts then success)", calls)
	}
	state := readAllow(ctx, c)
	if len(state.Users) != 1 || state.Users[0] != 123 {
		t.Fatalf("allow state after retry = %+v", state)
	}
}

// TestAppendRequestKeepsEveryEntryUnderConcurrency is the regression for the
// "lost ledger" symptom. The inner loop is bounded, so this test also models a
// caller that retries a reported conflict: every entry must land exactly once
// and the cap must hold.
func TestAppendRequestKeepsEveryEntryUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	c := newContext(textEvent("#椰奶申请"), &fakeSender{}, store, newFakeConfig(map[string]any{"enabled": true}))

	const workers, perWorker = 8, 3
	var wg sync.WaitGroup
	var mu sync.Mutex
	succeeded := map[string]bool{}
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for index := 0; index < perWorker; index++ {
				flag := fmt.Sprintf("flag-%d-%d", worker, index)
				record := requestRecord{Kind: "friend", Flag: flag, UserID: int64(1000 + worker), At: int64(index)}
				// A bounded inner loop can legitimately report "too many
				// conflicts" under a burst; retrying the whole append is the
				// documented caller behaviour and must still lose nothing.
				for attempt := 0; attempt < 8; attempt++ {
					err := appendRequest(ctx, c, record, 30)
					if err == nil {
						mu.Lock()
						succeeded[flag] = true
						mu.Unlock()
						break
					}
					if !strings.Contains(err.Error(), "冲突") {
						t.Errorf("appendRequest(%s) error = %v", flag, err)
						return
					}
				}
			}
		}(worker)
	}
	wg.Wait()

	items := readRequests(ctx, c)
	if len(succeeded) != workers*perWorker {
		t.Fatalf("successful appends = %d, want %d", len(succeeded), workers*perWorker)
	}
	if len(items) != len(succeeded) {
		t.Fatalf("ledger entries = %d, want %d", len(items), len(succeeded))
	}
	if len(items) > maxRequestItems {
		t.Fatalf("ledger entries = %d, exceeds cap %d", len(items), maxRequestItems)
	}
	for _, item := range items {
		if !succeeded[item.Flag] {
			t.Fatalf("unexpected flag %q in the ledger", item.Flag)
		}
		delete(succeeded, item.Flag)
	}
	if len(succeeded) != 0 {
		t.Fatalf("ledger lost %d entries: %v", len(succeeded), succeeded)
	}
}

// TestAppendRequestTrimsToCapAndDefaultsTTL covers the two boundary guards: the
// oldest entries fall off, and a non-positive retention never produces a negative
// TTL.
func TestAppendRequestTrimsToCapAndDefaultsTTL(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	c := newContext(textEvent("#椰奶申请"), &fakeSender{}, store, newFakeConfig(map[string]any{"enabled": true}))
	for index := 0; index < maxRequestItems+5; index++ {
		record := requestRecord{Kind: "friend", Flag: fmt.Sprintf("flag-%03d", index), UserID: 4242, At: int64(index)}
		if err := appendRequest(ctx, c, record, 30); err != nil {
			t.Fatalf("appendRequest #%d error = %v", index, err)
		}
	}
	items := readRequests(ctx, c)
	if len(items) != maxRequestItems {
		t.Fatalf("ledger entries = %d, want %d", len(items), maxRequestItems)
	}
	if items[0].Flag != "flag-005" || items[len(items)-1].Flag != fmt.Sprintf("flag-%03d", maxRequestItems+4) {
		t.Fatalf("ledger window = %q..%q", items[0].Flag, items[len(items)-1].Flag)
	}
	if ttl := store.ttlOf(requestKey(c)); ttl != time.Duration(defaultRequestRetention)*24*time.Hour {
		t.Fatalf("ttl = %v, want the default retention", ttl)
	}
	if err := appendRequest(ctx, c, requestRecord{Kind: "friend", Flag: "flag-negative", UserID: 4242}, 0); err != nil {
		t.Fatalf("appendRequest with zero retention error = %v", err)
	}
	if ttl := store.ttlOf(requestKey(c)); ttl != time.Duration(defaultRequestRetention)*24*time.Hour {
		t.Fatalf("ttl with zero retention = %v, want the default retention", ttl)
	}
}

// TestRequestLedgerFailureIsObservableWithoutLeaking covers the swallowed error:
// a failing ledger must log one sanitized warning and still return Next when the
// notification switch is off.
func TestRequestLedgerFailureIsObservableWithoutLeaking(t *testing.T) {
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previous)

	store := &failingCASStore{
		fakeStore: newFakeStore(),
		detail:    errors.New("disk says user 888888 group 999999 comment secret-comment flag flag-secret"),
	}
	sender := &fakeSender{}
	c := newContext(textEvent(""), sender, store.fakeStore, newFakeConfig(map[string]any{"enabled": true, "notify_enabled": false}))
	c.Store = store
	c.Event.PostType = "request"
	c.Event.RequestType = "friend"
	c.Event.UserID = 888888
	c.Event.GroupID = 999999
	c.Event.Flag = "flag-secret"
	c.Event.Comment = "secret-comment"

	result, err := (&assistantPlugin{}).handleRequest(context.Background(), c)
	if err != nil {
		t.Fatalf("handleRequest error = %v", err)
	}
	if result != sdk.Next {
		t.Fatalf("handleRequest result = %v, want Next when nothing was announced", result)
	}
	logged := buf.String()
	if !strings.Contains(logged, "yenai request ledger write failed") || !strings.Contains(logged, "stage=request.ledger") {
		t.Fatalf("missing sanitized warning:\n%s", logged)
	}
	for _, secret := range []string{"888888", "999999", "secret-comment", "flag-secret", "disk says"} {
		if strings.Contains(logged, secret) {
			t.Fatalf("log leaked %q:\n%s", secret, logged)
		}
	}
}

// TestSanitizedLedgerErrTaxonomy keeps the classification stable and closed.
func TestSanitizedLedgerErrTaxonomy(t *testing.T) {
	cases := []struct {
		in   error
		want error
	}{
		{nil, nil},
		{context.Canceled, context.Canceled},
		{context.DeadlineExceeded, context.DeadlineExceeded},
		{sdk.ErrStoreUnavailable, sdk.ErrStoreUnavailable},
		{sdk.ErrStoreClosed, sdk.ErrStoreClosed},
		{sdk.ErrStoreCommand, sdk.ErrStoreCommand},
		{sdk.ErrInvalidTTL, sdk.ErrInvalidTTL},
		{fmt.Errorf("wrapped: %w", sdk.ErrStoreUnavailable), sdk.ErrStoreUnavailable},
		{errors.New("申请队列更新冲突次数过多"), errLedgerWriteFailed},
	}
	for _, tc := range cases {
		if got := sanitizedLedgerErr(tc.in); got != tc.want {
			t.Fatalf("sanitizedLedgerErr(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// TestAllowListPersistsThroughJSONShape pins the stored JSON so the console and
// the read path keep agreeing on the key layout.
func TestAllowListPersistsThroughJSONShape(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	c := newContext(textEvent("#椰奶许可 群 2468"), &fakeSender{}, store, newFakeConfig(map[string]any{"enabled": true}))
	if changed, err := updateAllow(ctx, c, "群", 2468, true); err != nil || !changed {
		t.Fatalf("add = %t/%v", changed, err)
	}
	raw, err := store.Get(ctx, allowKey(c))
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Users  []int64 `json:"users"`
		Groups []int64 `json:"groups"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("stored allow state is not JSON: %v", err)
	}
	if len(decoded.Groups) != 1 || decoded.Groups[0] != 2468 || len(decoded.Users) != 0 {
		t.Fatalf("stored allow state = %s", raw)
	}
}
