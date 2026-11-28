package webpage

import (
	"sync"
	"time"
)

// rateEntry is one keyed sliding window. A non-positive window is ignored, so
// callers may pass an optional deduplication window without branching.
type rateEntry struct {
	key    string
	window time.Duration
}

// rateLimiter owns all short-lived command and deduplication windows in one
// mutex. allow checks every entry first and only records them when none is
// active, so a blocked request cannot consume an unrelated budget.
type rateLimiter struct {
	mu      sync.Mutex
	windows map[string]time.Time
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{windows: make(map[string]time.Time)}
}

func (r *rateLimiter) allow(now time.Time, entries ...rateEntry) bool {
	if r == nil {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(now)
	if !r.checkLocked(now, entries) {
		return false
	}
	r.recordLocked(now, entries)
	return true
}

// check reports whether all active windows are clear without consuming any
// budget. Callers that need failure-aware deduplication use check first, then
// record only the entries that should start now.
func (r *rateLimiter) check(now time.Time, entries ...rateEntry) bool {
	if r == nil {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(now)
	return r.checkLocked(now, entries)
}

func (r *rateLimiter) record(now time.Time, entries ...rateEntry) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(now)
	r.recordLocked(now, entries)
}

func (r *rateLimiter) pruneLocked(now time.Time) {
	if len(r.windows) <= 256 {
		return
	}
	for key, expires := range r.windows {
		if !now.Before(expires) {
			delete(r.windows, key)
		}
	}
}

func (r *rateLimiter) checkLocked(now time.Time, entries []rateEntry) bool {
	for _, entry := range entries {
		if entry.key == "" || entry.window <= 0 {
			continue
		}
		if expires, ok := r.windows[entry.key]; ok && now.Before(expires) {
			return false
		}
	}
	return true
}

func (r *rateLimiter) recordLocked(now time.Time, entries []rateEntry) {
	if r.windows == nil {
		r.windows = make(map[string]time.Time)
	}
	for _, entry := range entries {
		if entry.key == "" || entry.window <= 0 {
			continue
		}
		r.windows[entry.key] = now.Add(entry.window)
	}
}
