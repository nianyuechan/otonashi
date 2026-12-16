package pluginkit

// card_png_cache.go keeps a small number of finished help/menu PNGs. A menu
// whose hero picture is pinned for a fixed time window is byte-identical on
// every hit, so re-entering Chromium only burns render slots. The key covers
// the card type, a caller-owned template revision and the hero URI hash: a
// template edit or a rotated hero misses instead of serving stale pixels.
//
// The cache is process-local and memory-only. It never persists a nickname,
// group id or message content, and Stop() clears it with the owning plugin.

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

const (
	cardPNGDefaultEntries = 4
	cardPNGDefaultBytes   = 16 << 20
	cardPNGDefaultTTL     = 15 * time.Minute
)

// CardPNGCache is a bounded LRU of finished card PNG bytes. It is safe for
// concurrent use. Get and Put copy the payload so a caller cannot mutate a
// shared entry.
type CardPNGCache struct {
	mu         sync.Mutex
	entries    map[string]*cardPNGEntry
	order      []string
	bytes      int64
	maxEntries int
	maxBytes   int64
	ttl        time.Duration
	now        func() time.Time
}

type cardPNGEntry struct {
	image   []byte
	expires time.Time
}

// NewCardPNGCache builds a cache. Non-positive budgets fall back to four
// entries / 16 MiB / 15 minutes, matching the help-card footprint.
func NewCardPNGCache(maxEntries int, maxBytes int64, ttl time.Duration) *CardPNGCache {
	if maxEntries <= 0 {
		maxEntries = cardPNGDefaultEntries
	}
	if maxBytes <= 0 {
		maxBytes = cardPNGDefaultBytes
	}
	if ttl <= 0 {
		ttl = cardPNGDefaultTTL
	}
	return &CardPNGCache{
		entries:    map[string]*cardPNGEntry{},
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		ttl:        ttl,
		now:        time.Now,
	}
}

// CardPNGKey hashes the exact inputs that shape a card: its type, the template
// revision owned by the plugin, and the pinned hero URI (empty for a
// gradient-only card). The URI may be a megabyte-scale data URI, so only its
// digest enters the key.
func CardPNGKey(cardType, version, heroURI string) string {
	hash := sha256.New()
	_, _ = hash.Write([]byte("otonashi.card.png.v1\x00"))
	_, _ = hash.Write([]byte(cardType))
	_, _ = hash.Write([]byte{0})
	_, _ = hash.Write([]byte(version))
	_, _ = hash.Write([]byte{0})
	_, _ = hash.Write([]byte(heroURI))
	return hex.EncodeToString(hash.Sum(nil))
}

// Get returns a copy of the finished PNG. Expired entries are removed on the
// way through.
func (c *CardPNGCache) Get(key string) ([]byte, bool) {
	if key == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.pruneLocked(now)
	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	c.touchLocked(key)
	return append([]byte(nil), entry.image...), true
}

// Put stores one finished PNG, replacing an older entry with the same key and
// evicting the least recently used entries until both budgets hold.
func (c *CardPNGCache) Put(key string, image []byte) {
	if key == "" || len(image) == 0 || int64(len(image)) > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.pruneLocked(now)
	stored := append([]byte(nil), image...)
	if existing, ok := c.entries[key]; ok {
		c.bytes -= int64(len(existing.image))
		existing.image = stored
		existing.expires = now.Add(c.ttl)
		c.bytes += int64(len(stored))
		c.touchLocked(key)
		c.evictLocked()
		return
	}
	c.entries[key] = &cardPNGEntry{image: stored, expires: now.Add(c.ttl)}
	c.order = append(c.order, key)
	c.bytes += int64(len(stored))
	c.evictLocked()
}

// Clear drops every entry. Plugins call it from Stop so a long-lived process
// does not retain card bytes across a restart of the plugin lifecycle.
func (c *CardPNGCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = map[string]*cardPNGEntry{}
	c.order = nil
	c.bytes = 0
}

// Size reports the live entry and byte counts for tests and diagnostics.
func (c *CardPNGCache) Size() (entries int, bytes int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked(c.now())
	return len(c.entries), c.bytes
}

func (c *CardPNGCache) pruneLocked(now time.Time) {
	for key, entry := range c.entries {
		if !now.Before(entry.expires) {
			c.removeLocked(key)
		}
	}
}

func (c *CardPNGCache) touchLocked(key string) {
	for index, existing := range c.order {
		if existing == key {
			copy(c.order[index:], c.order[index+1:])
			c.order[len(c.order)-1] = key
			return
		}
	}
}

func (c *CardPNGCache) evictLocked() {
	for len(c.entries) > c.maxEntries || c.bytes > c.maxBytes {
		if len(c.order) == 0 {
			return
		}
		c.removeLocked(c.order[0])
	}
}

func (c *CardPNGCache) removeLocked(key string) {
	entry, ok := c.entries[key]
	if !ok {
		return
	}
	delete(c.entries, key)
	c.bytes -= int64(len(entry.image))
	for index, existing := range c.order {
		if existing == key {
			c.order = append(c.order[:index], c.order[index+1:]...)
			break
		}
	}
}
