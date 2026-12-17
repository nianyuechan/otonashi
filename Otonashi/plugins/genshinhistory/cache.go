package genshinhistory

import (
	"container/list"
	"sync"
	"time"
)

const (
	defaultCacheEntries = 128
	defaultCacheBytes   = 8 << 20
)

// entry is one resolved wiki entry. Once stored in the cache it is treated as
// immutable: handlers only read it, so a cached value can be shared safely.
type entry struct {
	Keyword    string
	ContentID  string
	Title      string
	Category   string
	IconURI    string
	Sections   []section
	Truncated  bool
	Link       string
	SearchIcon string
}

type section struct {
	Heading    string
	Paragraphs []string
}

func (e *entry) summary(limit int) string {
	if e == nil {
		return ""
	}
	for _, part := range e.Sections {
		for _, paragraph := range part.Paragraphs {
			runes := []rune(paragraph)
			if len(runes) == 0 {
				continue
			}
			if limit > 0 && len(runes) > limit {
				return string(runes[:limit]) + "…"
			}
			return paragraph
		}
	}
	return ""
}

func (e *entry) estimateBytes() int {
	if e == nil {
		return 0
	}
	size := 128 + len(e.Keyword) + len(e.ContentID) + len(e.Title) + len(e.Category) + len(e.IconURI) + len(e.Link) + len(e.SearchIcon)
	for _, part := range e.Sections {
		size += len(part.Heading)
		for _, paragraph := range part.Paragraphs {
			size += len(paragraph)
		}
	}
	return size
}

// resultCache is a bounded in-memory LRU + TTL cache. Entries and byte budget
// are enforced together; expired or evicted entries drop their metadata in the
// same path so no unbounded bookkeeping remains.
type resultCache struct {
	mu         sync.Mutex
	order      *list.List
	entries    map[string]*list.Element
	bytes      int
	maxEntries int
	maxBytes   int
	now        func() time.Time
}

type cacheItem struct {
	key       string
	value     *entry
	size      int
	expiresAt time.Time
}

func newResultCache(now func() time.Time, maxEntries, maxBytes int) *resultCache {
	if now == nil {
		now = time.Now
	}
	if maxEntries <= 0 {
		maxEntries = defaultCacheEntries
	}
	if maxBytes <= 0 {
		maxBytes = defaultCacheBytes
	}
	return &resultCache{
		order:      list.New(),
		entries:    make(map[string]*list.Element),
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		now:        now,
	}
}

func (c *resultCache) Get(key string) (*entry, bool) {
	if c == nil || key == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	element, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	item := element.Value.(*cacheItem)
	if !item.expiresAt.IsZero() && !c.now().Before(item.expiresAt) {
		c.removeLocked(element)
		return nil, false
	}
	c.order.MoveToFront(element)
	return item.value, true
}

func (c *resultCache) Put(key string, value *entry, ttl time.Duration) {
	if c == nil || key == "" || value == nil || ttl <= 0 {
		return
	}
	size := value.estimateBytes()
	if size > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if existing, ok := c.entries[key]; ok {
		c.removeLocked(existing)
	}
	item := &cacheItem{
		key:       key,
		value:     value,
		size:      size,
		expiresAt: c.now().Add(ttl),
	}
	element := c.order.PushFront(item)
	c.entries[key] = element
	c.bytes += size
	c.pruneLocked()
}

func (c *resultCache) removeLocked(element *list.Element) {
	item := element.Value.(*cacheItem)
	delete(c.entries, item.key)
	c.order.Remove(element)
	c.bytes -= item.size
	if c.bytes < 0 {
		c.bytes = 0
	}
}

func (c *resultCache) pruneLocked() {
	now := c.now()
	for element := c.order.Back(); element != nil; {
		previous := element.Prev()
		item := element.Value.(*cacheItem)
		if !item.expiresAt.IsZero() && !now.Before(item.expiresAt) {
			c.removeLocked(element)
		}
		element = previous
	}
	for len(c.entries) > c.maxEntries || c.bytes > c.maxBytes {
		oldest := c.order.Back()
		if oldest == nil {
			break
		}
		c.removeLocked(oldest)
	}
}

func (c *resultCache) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked()
	return len(c.entries)
}

func (c *resultCache) Bytes() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked()
	return c.bytes
}

// cooldownTracker bounds how often one account/user pair can trigger an
// upstream lookup. Entries are pruned opportunistically so the map cannot grow
// without bound.
type cooldownTracker struct {
	mu      sync.Mutex
	entries map[string]time.Time
}

func newCooldownTracker() *cooldownTracker {
	return &cooldownTracker{entries: make(map[string]time.Time)}
}

// allow reports whether a request is allowed now and records the new timestamp
// when the cooldown is zero or has elapsed. A non-positive cooldown disables the
// limit and leaves the map untouched.
func (t *cooldownTracker) allow(key string, now time.Time, cooldown time.Duration) bool {
	if t == nil {
		return true
	}
	if cooldown <= 0 {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.entries == nil {
		t.entries = make(map[string]time.Time)
	}
	if last, ok := t.entries[key]; ok && now.Sub(last) < cooldown {
		return false
	}
	if len(t.entries) > 1024 {
		cutoff := now.Add(-time.Hour)
		for entryKey, last := range t.entries {
			if last.Before(cutoff) {
				delete(t.entries, entryKey)
			}
		}
	}
	t.entries[key] = now
	return true
}

// purgeBefore is a small test/diagnostic helper for the cooldown map.
func (t *cooldownTracker) reset() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.entries = make(map[string]time.Time)
	t.mu.Unlock()
}
