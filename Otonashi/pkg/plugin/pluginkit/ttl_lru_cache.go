package pluginkit

// ttl_lru_cache.go provides a bounded, concurrency-safe generic cache with
// per-entry TTL and LRU eviction. It replaces hand-rolled map+order caches that
// must keep data, recency order and byte accounting in lockstep.

import (
	"container/list"
	"sync"
	"time"
)

const defaultTTLLRUCacheEntries = 64

// CacheStats is a snapshot of a TTLLRUCache. Entries and Bytes describe the
// live entries after pruning expired ones; the remaining fields are lifetime
// counters since the cache was created (Clear does not reset them).
type CacheStats struct {
	Entries     int
	Bytes       int64
	Hits        uint64
	Misses      uint64
	Evictions   uint64
	Expirations uint64
}

// TTLLRUCacheConfig configures a TTLLRUCache. Non-positive MaxEntries falls
// back to a small default. MaxBytes is optional: it is enforced only when both
// MaxBytes and SizeFn are positive/non-nil. A nil Now falls back to time.Now.
type TTLLRUCacheConfig[V any] struct {
	MaxEntries int
	MaxBytes   int64
	SizeFn     func(V) int64
	Now        func() time.Time
}

// TTLLRUCache is a bounded LRU cache with per-entry TTL. It is safe for
// concurrent use; a nil *TTLLRUCache behaves as an always-empty cache. Entries
// with a non-positive TTL never expire.
type TTLLRUCache[K comparable, V any] struct {
	mu          sync.Mutex
	entries     map[K]*list.Element
	order       *list.List // front = most recently used, back = least recently used
	sizeFn      func(V) int64
	now         func() time.Time
	maxEntries  int
	maxBytes    int64
	bytes       int64
	hits        uint64
	misses      uint64
	evictions   uint64
	expirations uint64
}

type ttlLRUCacheEntry[K comparable, V any] struct {
	key     K
	value   V
	expires time.Time // zero means never expires
	bytes   int64
}

// NewTTLLRUCache creates a bounded cache. Non-positive MaxEntries uses the
// package default; a negative MaxBytes is treated as disabled.
func NewTTLLRUCache[K comparable, V any](cfg TTLLRUCacheConfig[V]) *TTLLRUCache[K, V] {
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = defaultTTLLRUCacheEntries
	}
	if cfg.MaxBytes < 0 {
		cfg.MaxBytes = 0
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &TTLLRUCache[K, V]{
		entries:    make(map[K]*list.Element),
		order:      list.New(),
		sizeFn:     cfg.SizeFn,
		now:        cfg.Now,
		maxEntries: cfg.MaxEntries,
		maxBytes:   cfg.MaxBytes,
	}
}

// initLocked makes the zero value usable and repairs a nil clock/budget after
// direct struct construction.
func (c *TTLLRUCache[K, V]) initLocked() {
	if c.entries == nil {
		c.entries = make(map[K]*list.Element)
	}
	if c.order == nil {
		c.order = list.New()
	}
	if c.now == nil {
		c.now = time.Now
	}
	if c.maxEntries <= 0 {
		c.maxEntries = defaultTTLLRUCacheEntries
	}
	if c.maxBytes < 0 {
		c.maxBytes = 0
	}
}

func (c *TTLLRUCache[K, V]) sizeOf(value V) int64 {
	if c.sizeFn == nil {
		return 0
	}
	size := c.sizeFn(value)
	if size < 0 {
		return 0
	}
	return size
}

func (c *TTLLRUCache[K, V]) removeElementLocked(elem *list.Element) *ttlLRUCacheEntry[K, V] {
	entry := elem.Value.(*ttlLRUCacheEntry[K, V])
	c.order.Remove(elem)
	delete(c.entries, entry.key)
	return entry
}

func isExpired[K comparable, V any](entry *ttlLRUCacheEntry[K, V], now time.Time) bool {
	return !entry.expires.IsZero() && !now.Before(entry.expires)
}

// pruneExpiredLocked drops every expired entry and counts each one. It is
// called before eviction so an expired entry is reported as an expiration
// instead of stealing an eviction budget from a live entry.
func (c *TTLLRUCache[K, V]) pruneExpiredLocked(now time.Time) {
	for _, elem := range c.entries {
		entry := elem.Value.(*ttlLRUCacheEntry[K, V])
		if !isExpired(entry, now) {
			continue
		}
		c.removeElementLocked(elem)
		c.bytes -= entry.bytes
		c.expirations++
	}
}

func (c *TTLLRUCache[K, V]) overLimitsLocked() bool {
	return len(c.entries) > c.maxEntries || (c.maxBytes > 0 && c.bytes > c.maxBytes)
}

func (c *TTLLRUCache[K, V]) enforceLimitsLocked(now time.Time) {
	if !c.overLimitsLocked() {
		return
	}
	c.pruneExpiredLocked(now)
	for c.overLimitsLocked() {
		back := c.order.Back()
		if back == nil {
			return
		}
		entry := c.removeElementLocked(back)
		c.bytes -= entry.bytes
		c.evictions++
	}
}

// Get returns the value for key and marks the entry as recently used. An
// expired entry is removed, counted as an expiration and reported as a miss.
func (c *TTLLRUCache[K, V]) Get(key K) (V, bool) {
	var zero V
	if c == nil {
		return zero, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()
	elem, ok := c.entries[key]
	if !ok {
		c.misses++
		return zero, false
	}
	entry := elem.Value.(*ttlLRUCacheEntry[K, V])
	if isExpired(entry, c.now()) {
		c.removeElementLocked(elem)
		c.bytes -= entry.bytes
		c.expirations++
		c.misses++
		return zero, false
	}
	c.order.MoveToFront(elem)
	c.hits++
	return entry.value, true
}

// Set stores value under key with a per-entry ttl and marks it as recently
// used. A non-positive ttl never expires. Set returns false when a byte budget
// is enabled and value alone exceeds it; the existing entry is left untouched
// in that case. Otherwise it reports true.
func (c *TTLLRUCache[K, V]) Set(key K, value V, ttl time.Duration) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()
	now := c.now()
	size := c.sizeOf(value)
	if c.maxBytes > 0 && size > c.maxBytes {
		return false
	}
	if elem, ok := c.entries[key]; ok {
		old := c.removeElementLocked(elem)
		c.bytes -= old.bytes
		if isExpired(old, now) {
			c.expirations++
		}
	}
	expires := time.Time{}
	if ttl > 0 {
		expires = now.Add(ttl)
	}
	entry := &ttlLRUCacheEntry[K, V]{key: key, value: value, expires: expires, bytes: size}
	c.entries[key] = c.order.PushFront(entry)
	c.bytes += size
	c.enforceLimitsLocked(now)
	return true
}

// Delete removes key and reports whether an entry was present. Removing an
// already-expired entry is counted as an expiration.
func (c *TTLLRUCache[K, V]) Delete(key K) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()
	elem, ok := c.entries[key]
	if !ok {
		return false
	}
	entry := c.removeElementLocked(elem)
	c.bytes -= entry.bytes
	if isExpired(entry, c.now()) {
		c.expirations++
	}
	return true
}

// Contains reports whether key has a live entry without changing recency order
// or hit/miss counters. An expired entry is removed and counted as an
// expiration.
func (c *TTLLRUCache[K, V]) Contains(key K) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()
	elem, ok := c.entries[key]
	if !ok {
		return false
	}
	entry := elem.Value.(*ttlLRUCacheEntry[K, V])
	if isExpired(entry, c.now()) {
		c.removeElementLocked(elem)
		c.bytes -= entry.bytes
		c.expirations++
		return false
	}
	return true
}

// Clear drops every entry and its byte accounting. Lifetime counters are kept.
func (c *TTLLRUCache[K, V]) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = make(map[K]*list.Element)
	c.order = list.New()
	c.bytes = 0
}

// Len reports the number of live entries after pruning expired ones.
func (c *TTLLRUCache[K, V]) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()
	c.pruneExpiredLocked(c.now())
	return len(c.entries)
}

// OldestKey returns the least recently used live key without changing recency
// order or hit/miss counters. Expired entries met from the tail are removed,
// deducted from the byte accounting and counted as expirations.
func (c *TTLLRUCache[K, V]) OldestKey() (K, bool) {
	var zero K
	if c == nil {
		return zero, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()
	now := c.now()
	for elem := c.order.Back(); elem != nil; {
		prev := elem.Prev()
		entry := elem.Value.(*ttlLRUCacheEntry[K, V])
		if isExpired(entry, now) {
			c.removeElementLocked(elem)
			c.bytes -= entry.bytes
			c.expirations++
			elem = prev
			continue
		}
		return entry.key, true
	}
	return zero, false
}

// Keys returns the live keys ordered from least recently used to most recently
// used. The result is a copy and never aliases the cache.
func (c *TTLLRUCache[K, V]) Keys() []K {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()
	c.pruneExpiredLocked(c.now())
	keys := make([]K, 0, c.order.Len())
	for elem := c.order.Back(); elem != nil; elem = elem.Prev() {
		keys = append(keys, elem.Value.(*ttlLRUCacheEntry[K, V]).key)
	}
	return keys
}

// Stats returns a snapshot of the cache after pruning expired entries.
func (c *TTLLRUCache[K, V]) Stats() CacheStats {
	if c == nil {
		return CacheStats{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()
	c.pruneExpiredLocked(c.now())
	return CacheStats{
		Entries:     len(c.entries),
		Bytes:       c.bytes,
		Hits:        c.hits,
		Misses:      c.misses,
		Evictions:   c.evictions,
		Expirations: c.expirations,
	}
}

// SetLimits updates the entry and byte budgets and immediately trims the cache
// to fit, counting trimmed entries as evictions. Non-positive maxEntries falls
// back to the default entry budget; non-positive maxBytes disables the byte
// budget.
func (c *TTLLRUCache[K, V]) SetLimits(maxEntries int, maxBytes int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()
	if maxEntries <= 0 {
		maxEntries = defaultTTLLRUCacheEntries
	}
	if maxBytes < 0 {
		maxBytes = 0
	}
	c.maxEntries = maxEntries
	c.maxBytes = maxBytes
	c.enforceLimitsLocked(c.now())
}
