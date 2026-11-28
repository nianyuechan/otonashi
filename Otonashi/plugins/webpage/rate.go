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
	if r.windows == nil {
		r.windows = make(map[string]time.Time)
	}
	if len(r.windows) > 256 {
		for key, expires := range r.windows {
			if !now.Before(expires) {
				delete(r.windows, key)
			}
		}
	}
	for _, entry := range entries {
		if entry.key == "" || entry.window <= 0 {
			continue
		}
		if expires, ok := r.windows[entry.key]; ok && now.Before(expires) {
			return false
		}
	}
	for _, entry := range entries {
		if entry.key == "" || entry.window <= 0 {
			continue
		}
		r.windows[entry.key] = now.Add(entry.window)
	}
	return true
}
