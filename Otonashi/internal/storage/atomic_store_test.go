package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestSQLiteSetNXAndCompareAndSwapSemantics(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "atomic.sqlite"))
	now := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	store.setClock(func() time.Time { return now })
	ctx := context.Background()
	scope := store.Scope("atomic")
	other := store.Scope("other")

	// SetNX wins once, then observes the existing live key.
	if won, err := scope.SetNX(ctx, "nx", []byte("first"), 0); err != nil || !won {
		t.Fatalf("first SetNX = %v, %v", won, err)
	}
	if won, err := scope.SetNX(ctx, "nx", []byte("second"), 0); err != nil || won {
		t.Fatalf("second SetNX = %v, %v (want false)", won, err)
	}
	if got, err := scope.Get(ctx, "nx"); err != nil || string(got) != "first" {
		t.Fatalf("SetNX overwrote value: %q, %v", got, err)
	}

	// CompareAndSwap requires an absent key for a nil expectation.
	if swapped, err := scope.CompareAndSwap(ctx, "nx", nil, []byte("ignored"), 0); err != nil || swapped {
		t.Fatalf("nil-expectation CAS on live key = %v, %v (want false)", swapped, err)
	}
	if swapped, err := scope.CompareAndSwap(ctx, "created", nil, []byte("cas"), 0); err != nil || !swapped {
		t.Fatalf("nil-expectation CAS on absent key = %v, %v (want true)", swapped, err)
	}
	if swapped, err := scope.CompareAndSwap(ctx, "created", nil, []byte("again"), 0); err != nil || swapped {
		t.Fatalf("nil-expectation CAS on created key = %v, %v (want false)", swapped, err)
	}

	// Byte equality, including the non-nil empty slice (distinct from absent).
	if swapped, err := scope.CompareAndSwap(ctx, "nx", []byte("first"), []byte("second"), 0); err != nil || !swapped {
		t.Fatalf("matching CAS = %v, %v (want true)", swapped, err)
	}
	if swapped, err := scope.CompareAndSwap(ctx, "nx", []byte("first"), []byte("stale"), 0); err != nil || swapped {
		t.Fatalf("stale CAS = %v, %v (want false)", swapped, err)
	}
	if err := scope.Set(ctx, "empty", []byte{}, 0); err != nil {
		t.Fatal(err)
	}
	if swapped, err := scope.CompareAndSwap(ctx, "empty", []byte{}, []byte("filled"), 0); err != nil || !swapped {
		t.Fatalf("empty-slice CAS = %v, %v (want true)", swapped, err)
	}

	// An expired row counts as absent for both primitives.
	if err := scope.Set(ctx, "expiring", []byte("old"), 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := scope.Set(ctx, "forever", []byte("keep"), 0); err != nil {
		t.Fatal(err)
	}
	now = now.Add(3 * time.Second)
	store.setClock(func() time.Time { return now })
	if won, err := scope.SetNX(ctx, "expiring", []byte("new"), 0); err != nil || !won {
		t.Fatalf("SetNX over expired row = %v, %v (want true)", won, err)
	}
	if swapped, err := scope.CompareAndSwap(ctx, "expiring", []byte("old"), []byte("stale"), 0); err != nil || swapped {
		t.Fatalf("CAS with expired old value = %v, %v (want false)", swapped, err)
	}
	if got, err := scope.Get(ctx, "expiring"); err != nil || string(got) != "new" {
		t.Fatalf("expired replacement = %q, %v", got, err)
	}
	if got, err := scope.Get(ctx, "forever"); err != nil || string(got) != "keep" {
		t.Fatalf("zero-TTL row changed = %q, %v", got, err)
	}

	// Namespaces stay isolated even with identical keys.
	if won, err := other.SetNX(ctx, "nx", []byte("other"), 0); err != nil || !won {
		t.Fatalf("other namespace SetNX = %v, %v (want true)", won, err)
	}
	if got, err := other.Get(ctx, "nx"); err != nil || string(got) != "other" {
		t.Fatalf("other namespace value = %q, %v", got, err)
	}
	if got, err := scope.Get(ctx, "nx"); err != nil || string(got) != "second" {
		t.Fatalf("scope value leaked across namespaces: %q, %v", got, err)
	}
}

func TestSQLiteConcurrentAtomicPrimitives(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "atomic-concurrent.sqlite"))
	ctx := context.Background()
	scope := store.Scope("race")

	const workers = 32
	var setNXWins atomic.Int64
	start := make(chan struct{})
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			won, err := scope.SetNX(ctx, "single-winner", []byte("winner"), 0)
			if err != nil {
				t.Error(err)
				return
			}
			if won {
				setNXWins.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if got := setNXWins.Load(); got != 1 {
		t.Fatalf("concurrent SetNX winners = %d, want 1", got)
	}

	// CAS from absent must also have exactly one winner.
	var casWins atomic.Int64
	var winnerValue atomic.Value
	start = make(chan struct{})
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			<-start
			value := []byte(fmt.Sprintf("worker-%d", worker))
			swapped, err := scope.CompareAndSwap(ctx, "cas-winner", nil, value, 0)
			if err != nil {
				t.Error(err)
				return
			}
			if swapped {
				casWins.Add(1)
				winnerValue.Store(string(value))
			}
		}(worker)
	}
	close(start)
	wg.Wait()
	if got := casWins.Load(); got != 1 {
		t.Fatalf("concurrent CAS winners = %d, want 1", got)
	}

	// A read-modify-CAS counter must not lose an increment.
	if err := scope.Set(ctx, "counter", []byte("0"), 0); err != nil {
		t.Fatal(err)
	}
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for attempt := 0; ; attempt++ {
				current, err := scope.Get(ctx, "counter")
				if err != nil {
					t.Error(err)
					return
				}
				n, err := strconv.Atoi(string(current))
				if err != nil {
					t.Error(err)
					return
				}
				next := []byte(strconv.Itoa(n + 1))
				swapped, err := scope.CompareAndSwap(ctx, "counter", current, next, 0)
				if err != nil {
					t.Error(err)
					return
				}
				if swapped {
					return
				}
				if attempt > 500 {
					t.Error("CAS retry budget exhausted")
					return
				}
			}
		}()
	}
	wg.Wait()
	if got, err := scope.Get(ctx, "counter"); err != nil || string(got) != strconv.Itoa(workers) {
		t.Fatalf("counter = %q, %v, want %d increments", got, err, workers)
	}
}

func TestSQLiteBackgroundCleanupPurgesExpiredKeysAndStopsOnClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cleanup.sqlite")
	store, err := openSQLite(context.Background(), path, 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()

	now := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	store.setClock(func() time.Time { return now })
	scope := store.Scope("cleanup")
	if err := scope.Set(context.Background(), "gone", []byte("value"), 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := scope.Set(context.Background(), "keep", []byte("value"), 0); err != nil {
		t.Fatal(err)
	}

	// Advance the clock and never read "gone": only the background sweeper can
	// remove it, which proves cleanup is not merely read-triggered.
	now = now.Add(3 * time.Second)
	store.setClock(func() time.Time { return now })
	deadline := time.Now().Add(2 * time.Second)
	for {
		var expired int
		if err := store.db.QueryRow("SELECT COUNT(*) FROM yzgo_plugin_kv WHERE key='gone'").Scan(&expired); err != nil {
			t.Fatalf("count expired rows: %v", err)
		}
		if expired == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expired key still present after background cleanup; count=%d", expired)
		}
		time.Sleep(10 * time.Millisecond)
	}
	var kept int
	if err := store.db.QueryRow("SELECT COUNT(*) FROM yzgo_plugin_kv WHERE key='keep'").Scan(&kept); err != nil {
		t.Fatalf("count kept rows: %v", err)
	}
	if kept != 1 {
		t.Fatalf("zero-TTL key was purged: count=%d", kept)
	}

	// Close must wait for the sweeper to exit, not leak it.
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-store.cleanupDone:
	default:
		t.Fatal("cleanup goroutine still running after Close")
	}
}

func TestRedisSetNXAndCompareAndSwapSemantics(t *testing.T) {
	backend, server := openTestRedis(t)
	ctx := context.Background()
	scope := backend.Scope("atomic")
	other := backend.Scope("other")

	if won, err := scope.SetNX(ctx, "nx", []byte("first"), 0); err != nil || !won {
		t.Fatalf("first SetNX = %v, %v", won, err)
	}
	if won, err := scope.SetNX(ctx, "nx", []byte("second"), 0); err != nil || won {
		t.Fatalf("second SetNX = %v, %v (want false)", won, err)
	}
	if got, err := scope.Get(ctx, "nx"); err != nil || string(got) != "first" {
		t.Fatalf("SetNX overwrote value: %q, %v", got, err)
	}
	// A nil value is stored as the empty byte slice, matching SQLite/memory.
	if won, err := scope.SetNX(ctx, "nil-value", nil, 0); err != nil || !won {
		t.Fatalf("SetNX nil value = %v, %v", won, err)
	}
	if got, err := scope.Get(ctx, "nil-value"); err != nil || len(got) != 0 {
		t.Fatalf("nil value = %q, %v (want empty)", got, err)
	}

	if swapped, err := scope.CompareAndSwap(ctx, "nx", nil, []byte("ignored"), 0); err != nil || swapped {
		t.Fatalf("nil-expectation CAS on live key = %v, %v (want false)", swapped, err)
	}
	if swapped, err := scope.CompareAndSwap(ctx, "created", nil, []byte("cas"), 0); err != nil || !swapped {
		t.Fatalf("nil-expectation CAS on absent key = %v, %v (want true)", swapped, err)
	}
	if swapped, err := scope.CompareAndSwap(ctx, "nx", []byte("first"), []byte("second"), 0); err != nil || !swapped {
		t.Fatalf("matching CAS = %v, %v (want true)", swapped, err)
	}
	if swapped, err := scope.CompareAndSwap(ctx, "nx", []byte("first"), []byte("stale"), 0); err != nil || swapped {
		t.Fatalf("stale CAS = %v, %v (want false)", swapped, err)
	}
	if err := scope.Set(ctx, "empty", []byte{}, 0); err != nil {
		t.Fatal(err)
	}
	if swapped, err := scope.CompareAndSwap(ctx, "empty", []byte{}, []byte("filled"), 0); err != nil || !swapped {
		t.Fatalf("empty-slice CAS = %v, %v (want true)", swapped, err)
	}

	if err := scope.Set(ctx, "expiring", []byte("old"), 2*time.Second); err != nil {
		t.Fatal(err)
	}
	server.FastForward(3 * time.Second)
	if won, err := scope.SetNX(ctx, "expiring", []byte("new"), 0); err != nil || !won {
		t.Fatalf("SetNX over expired key = %v, %v (want true)", won, err)
	}
	if swapped, err := scope.CompareAndSwap(ctx, "expiring", []byte("old"), []byte("stale"), 0); err != nil || swapped {
		t.Fatalf("CAS with expired old value = %v, %v (want false)", swapped, err)
	}

	if won, err := other.SetNX(ctx, "nx", []byte("other"), 0); err != nil || !won {
		t.Fatalf("other namespace SetNX = %v, %v (want true)", won, err)
	}
	if got, err := scope.Get(ctx, "nx"); err != nil || string(got) != "second" {
		t.Fatalf("scope value = %q, %v", got, err)
	}
}

func TestRedisConcurrentCompareAndSwapSingleWinner(t *testing.T) {
	backend, _ := openTestRedis(t)
	ctx := context.Background()
	scope := backend.Scope("race")

	const workers = 32
	var wins atomic.Int64
	start := make(chan struct{})
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			<-start
			swapped, err := scope.CompareAndSwap(ctx, "winner", nil, []byte(fmt.Sprintf("worker-%d", worker)), 0)
			if err != nil {
				t.Error(err)
				return
			}
			if swapped {
				wins.Add(1)
			}
		}(worker)
	}
	close(start)
	wg.Wait()
	if got := wins.Load(); got != 1 {
		t.Fatalf("concurrent Redis CAS winners = %d, want 1", got)
	}

	// Retrying read-modify-CAS must not lose increments.
	if err := scope.Set(ctx, "counter", []byte("0"), 0); err != nil {
		t.Fatal(err)
	}
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for attempt := 0; ; attempt++ {
				current, err := scope.Get(ctx, "counter")
				if errors.Is(err, sdk.ErrKeyNotFound) {
					current = []byte("0")
				} else if err != nil {
					t.Error(err)
					return
				}
				n, err := strconv.Atoi(string(current))
				if err != nil {
					t.Error(err)
					return
				}
				swapped, err := scope.CompareAndSwap(ctx, "counter", current, []byte(strconv.Itoa(n+1)), 0)
				if err != nil {
					t.Error(err)
					return
				}
				if swapped {
					return
				}
				if attempt > 500 {
					t.Error("CAS retry budget exhausted")
					return
				}
			}
		}()
	}
	wg.Wait()
	if got, err := scope.Get(ctx, "counter"); err != nil || !bytes.Equal(got, []byte(strconv.Itoa(workers))) {
		t.Fatalf("counter = %q, %v, want %d increments", got, err, workers)
	}
}
