package pluginkit

import (
	"context"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSlotCacheDefaultsAndNilSafety(t *testing.T) {
	cache := NewSlotCache[int](0, 0, nil)
	if cache.slot != 30*time.Minute || cache.limit != 4 || cache.now == nil {
		t.Fatalf("defaults = slot %v limit %d nowNil %v", cache.slot, cache.limit, cache.now == nil)
	}
	if got := cache.Get(context.Background(), "k", nil); got != 0 {
		t.Fatalf("nil load got %d, want 0", got)
	}

	var nilCache *SlotCache[int]
	if got := nilCache.Get(context.Background(), "k", func(context.Context) (int, bool) {
		t.Fatal("nil cache invoked load")
		return 1, true
	}); got != 0 {
		t.Fatalf("nil cache got %d, want 0", got)
	}
	nilCache.Clear() // must be a no-op, not a panic

	if got := cache.Get(nil, "k", func(context.Context) (int, bool) { return 7, true }); got != 7 {
		t.Fatalf("nil context got %d, want 7", got)
	}
}

func TestSlotCacheCoalescesConcurrentLoadsInSameSlot(t *testing.T) {
	cache := NewSlotCache[int](time.Minute, 4, func() time.Time {
		return time.Unix(1_700_000_000, 0)
	})
	var loads atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	const waiters = 8
	results := make(chan int, waiters+1)
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		results <- cache.Get(context.Background(), "k", func(context.Context) (int, bool) {
			if loads.Add(1) == 1 {
				close(started)
			}
			<-release
			return 42, true
		})
	}()
	<-started

	for i := 0; i < waiters; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- cache.Get(context.Background(), "k", func(context.Context) (int, bool) {
				loads.Add(1)
				return 99, true
			})
		}()
	}
	time.Sleep(30 * time.Millisecond)
	if got := loads.Load(); got != 1 {
		t.Fatalf("loads while leader blocked = %d, want 1", got)
	}
	close(release)
	wg.Wait()
	close(results)
	for got := range results {
		if got != 42 {
			t.Fatalf("result = %d, want 42", got)
		}
	}
	if got := loads.Load(); got != 1 {
		t.Fatalf("total loads = %d, want 1", got)
	}
}

func TestSlotCacheReloadsAcrossSlots(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cache := NewSlotCache[int](time.Minute, 4, func() time.Time { return now })
	calls := 0
	load := func(context.Context) (int, bool) {
		calls++
		return calls, true
	}
	if got := cache.Get(context.Background(), "k", load); got != 1 {
		t.Fatalf("first = %d, want 1", got)
	}
	if got := cache.Get(context.Background(), "k", load); got != 1 || calls != 1 {
		t.Fatalf("same slot = %d calls %d, want 1/1", got, calls)
	}
	now = now.Add(time.Minute)
	if got := cache.Get(context.Background(), "k", load); got != 2 || calls != 2 {
		t.Fatalf("next slot = %d calls %d, want 2/2", got, calls)
	}
}

func TestSlotCacheFailedLoadIsNotPinnedAndCanRetry(t *testing.T) {
	cache := NewSlotCache[int](time.Minute, 4, func() time.Time {
		return time.Unix(1_700_000_000, 0)
	})
	calls := 0
	got := cache.Get(context.Background(), "k", func(context.Context) (int, bool) {
		calls++
		return 123, false
	})
	if got != 0 || calls != 1 {
		t.Fatalf("failed load = %d calls %d, want 0/1", got, calls)
	}
	got = cache.Get(context.Background(), "k", func(context.Context) (int, bool) {
		calls++
		return 55, true
	})
	if got != 55 || calls != 2 {
		t.Fatalf("retry = %d calls %d, want 55/2", got, calls)
	}
}

func TestSlotCacheWaiterContextCancellationReturnsZero(t *testing.T) {
	cache := NewSlotCache[int](time.Minute, 4, func() time.Time {
		return time.Unix(1_700_000_000, 0)
	})
	started := make(chan struct{})
	release := make(chan struct{})
	leaderDone := make(chan int, 1)
	go func() {
		leaderDone <- cache.Get(context.Background(), "k", func(context.Context) (int, bool) {
			close(started)
			<-release
			return 7, true
		})
	}()
	<-started

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var waiterLoads atomic.Int32
	begin := time.Now()
	got := cache.Get(ctx, "k", func(context.Context) (int, bool) {
		waiterLoads.Add(1)
		return 99, true
	})
	if got != 0 || waiterLoads.Load() != 0 {
		t.Fatalf("cancelled waiter = %d loads %d, want 0/0", got, waiterLoads.Load())
	}
	if elapsed := time.Since(begin); elapsed > time.Second {
		t.Fatalf("cancelled waiter took %v", elapsed)
	}
	close(release)
	if leader := <-leaderDone; leader != 7 {
		t.Fatalf("leader = %d, want 7", leader)
	}
}

func TestSlotCacheEvictsOldestSlotButKeepsNewEntry(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cache := NewSlotCache[int](time.Minute, 2, func() time.Time { return now })
	get := func(key string) {
		cache.Get(context.Background(), key, func(context.Context) (int, bool) { return len(key), true })
	}
	get("a")
	now = now.Add(time.Minute)
	get("b")
	now = now.Add(time.Minute)
	get("c")

	cache.mu.Lock()
	keys := make([]string, 0, len(cache.entries))
	for key := range cache.entries {
		keys = append(keys, key)
	}
	cache.mu.Unlock()
	sort.Strings(keys)
	if len(keys) != 2 || keys[0] != "b" || keys[1] != "c" {
		t.Fatalf("keys after eviction = %v, want [b c]", keys)
	}

	one := NewSlotCache[int](time.Minute, 1, func() time.Time { return now })
	one.Get(context.Background(), "old", func(context.Context) (int, bool) { return 1, true })
	now = now.Add(time.Minute)
	loads := 0
	got := one.Get(context.Background(), "new", func(context.Context) (int, bool) {
		loads++
		return 2, true
	})
	if got != 2 || loads != 1 {
		t.Fatalf("new entry = %d loads %d, want 2/1", got, loads)
	}
	again := one.Get(context.Background(), "new", func(context.Context) (int, bool) {
		loads++
		return 3, true
	})
	if again != 2 || loads != 1 {
		t.Fatalf("kept new entry = %d loads %d, want 2/1", again, loads)
	}
}

func TestSlotCacheClearForcesReload(t *testing.T) {
	cache := NewSlotCache[int](time.Minute, 4, func() time.Time {
		return time.Unix(1_700_000_000, 0)
	})
	calls := 0
	load := func(context.Context) (int, bool) {
		calls++
		return calls, true
	}
	if got := cache.Get(context.Background(), "k", load); got != 1 {
		t.Fatalf("first = %d, want 1", got)
	}
	cache.Clear()
	if got := cache.Get(context.Background(), "k", load); got != 2 || calls != 2 {
		t.Fatalf("after clear = %d calls %d, want 2/2", got, calls)
	}
}

func TestSlotCachePanicReleasesWaitersAndAllowsRetry(t *testing.T) {
	cache := NewSlotCache[int](time.Minute, 4, func() time.Time {
		return time.Unix(1_700_000_000, 0)
	})
	started := make(chan struct{})
	release := make(chan struct{})
	panicValue := make(chan any, 1)
	go func() {
		defer func() { panicValue <- recover() }()
		cache.Get(context.Background(), "k", func(context.Context) (int, bool) {
			close(started)
			<-release
			panic("boom")
		})
	}()
	<-started

	var waiterLoads atomic.Int32
	waiterStarted := make(chan struct{})
	waiterDone := make(chan int, 1)
	go func() {
		close(waiterStarted)
		waiterDone <- cache.Get(context.Background(), "k", func(context.Context) (int, bool) {
			waiterLoads.Add(1)
			return 99, true
		})
	}()
	<-waiterStarted
	time.Sleep(30 * time.Millisecond)
	close(release)

	select {
	case got := <-panicValue:
		if got != "boom" {
			t.Fatalf("recovered panic = %v, want boom", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("leader did not finish after panic")
	}
	select {
	case got := <-waiterDone:
		if got != 0 {
			t.Fatalf("waiter = %d, want 0", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiter deadlocked after load panic")
	}
	if got := waiterLoads.Load(); got != 0 {
		t.Fatalf("waiter load calls = %d, want 0", got)
	}
	if got := cache.Get(context.Background(), "k", func(context.Context) (int, bool) {
		return 42, true
	}); got != 42 {
		t.Fatalf("retry after panic = %d, want 42", got)
	}
}
