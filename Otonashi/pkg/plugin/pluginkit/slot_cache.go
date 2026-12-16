package pluginkit

// slot_cache.go provides a small process-local time-slot cache with in-process
// single-flight loading. Callers that ask for the same key during the same slot
// share one load; a failed or panicking load is never pinned for the rest of
// the slot.

import (
	"context"
	"sync"
	"time"
)

const (
	defaultSlotCacheSlot  = 30 * time.Minute
	defaultSlotCacheLimit = 4
)

// SlotCache is a bounded, concurrency-safe cache pinned to fixed time slots.
// Entries live for the slot in which they were loaded; concurrent misses for
// the same (key, slot) coalesce into one load. A SlotCache is safe for
// concurrent use, and a nil *SlotCache behaves as an always-empty cache.
type SlotCache[T any] struct {
	mu      sync.Mutex
	entries map[string]*slotCacheEntry[T]
	slot    time.Duration
	limit   int
	now     func() time.Time
}

type slotCacheEntry[T any] struct {
	slot  int64
	value T
	ready chan struct{}
}

// NewSlotCache creates a time-slot cache. Non-positive slot and limit fall
// back to 30 minutes and 4 entries; a nil now falls back to time.Now.
func NewSlotCache[T any](slot time.Duration, limit int, now func() time.Time) *SlotCache[T] {
	if slot <= 0 {
		slot = defaultSlotCacheSlot
	}
	if limit <= 0 {
		limit = defaultSlotCacheLimit
	}
	if now == nil {
		now = time.Now
	}
	return &SlotCache[T]{
		entries: make(map[string]*slotCacheEntry[T]),
		slot:    slot,
		limit:   limit,
		now:     now,
	}
}

// Get returns the value cached for key in the current time slot, loading it
// with load on a miss. Concurrent callers for the same (key, slot) wait for
// the first load instead of starting another; a waiting caller honors its own
// ctx and returns the zero value if ctx is done first. load runs at most once
// per slot: a false ok or a panic drops the in-flight entry, wakes waiters and
// leaves the key free for a later attempt.
func (c *SlotCache[T]) Get(ctx context.Context, key string, load func(context.Context) (T, bool)) T {
	var zero T
	if c == nil || load == nil {
		return zero
	}
	if ctx == nil {
		ctx = context.Background()
	}
	slot := c.now().UnixNano() / int64(c.slot)
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[string]*slotCacheEntry[T])
	}
	if entry, ok := c.entries[key]; ok && entry.slot == slot {
		c.mu.Unlock()
		return waitSlotCacheEntry(ctx, entry)
	}
	entry := &slotCacheEntry[T]{slot: slot, ready: make(chan struct{})}
	c.entries[key] = entry
	c.evictLocked(key)
	c.mu.Unlock()

	finished := false
	defer func() {
		if finished {
			return
		}
		c.mu.Lock()
		if c.entries[key] == entry {
			delete(c.entries, key)
		}
		c.mu.Unlock()
		close(entry.ready)
	}()

	value, loaded := load(ctx)
	if !loaded {
		return zero
	}
	c.mu.Lock()
	entry.value = value
	c.mu.Unlock()
	close(entry.ready)
	finished = true
	return value
}

// Clear drops every cached entry. It is safe to call on a nil cache and while
// other callers are loading; in-flight loads still finish for their current
// waiters but are not reinserted.
func (c *SlotCache[T]) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = make(map[string]*slotCacheEntry[T])
}

func waitSlotCacheEntry[T any](ctx context.Context, entry *slotCacheEntry[T]) T {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-entry.ready:
		return entry.value
	case <-ctx.Done():
		var zero T
		return zero
	}
}

// evictLocked keeps the map bounded. keep (the newly inserted key) is never the
// victim, so the in-flight load always owns its entry.
func (c *SlotCache[T]) evictLocked(keep string) {
	for len(c.entries) > c.limit {
		victim := ""
		var oldest int64
		for key, entry := range c.entries {
			if key == keep {
				continue
			}
			if victim == "" || entry.slot < oldest {
				victim, oldest = key, entry.slot
			}
		}
		if victim == "" {
			return
		}
		delete(c.entries, victim)
	}
}
