package logier

// help_image_cache.go keeps only the rendered PNG of a help page, keyed by the
// exact HTML and render options that produced it. It never caches the reply,
// the At target, the account id or the menu model: those are rebuilt on every
// event and the visible menu is always computed live before a lookup. A theme,
// asset, permission or catalogue change therefore changes the HTML and misses
// the old entry instead of serving a stale menu.
//
// Data, index and byte accounting are dropped together: the 2026-11-18 review
// proved that deleting a map entry while leaving its key in `order` kept a dead
// key for every eviction, so the index now lives in lruIndex and every removal
// goes through removeKey.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	helpImageCacheEntries = 4
	helpImageCacheBytes   = 16 << 20
	helpImageCacheTTL     = 15 * time.Minute
)

type helpImageCache struct {
	mu         sync.Mutex
	entries    map[string]*helpImageEntry
	index      *lruIndex
	bytes      int64
	maxEntries int
	maxBytes   int64
	ttl        time.Duration
	now        func() time.Time
}

type helpImageEntry struct {
	image   []byte
	expires time.Time
	bytes   int64
}

func newHelpImageCache(now func() time.Time) *helpImageCache {
	if now == nil {
		now = time.Now
	}
	return &helpImageCache{
		entries:    map[string]*helpImageEntry{},
		index:      newLRUIndex(helpImageCacheEntries),
		maxEntries: helpImageCacheEntries,
		maxBytes:   helpImageCacheBytes,
		ttl:        helpImageCacheTTL,
		now:        now,
	}
}

// helpImageKey hashes the finished HTML plus every option that changes the
// pixels. The wait mode and selector are included even though they are
// constants today, so a future card option change cannot silently reuse an
// image captured under different conditions.
func helpImageKey(html string, options sdk.RenderOptions) string {
	hash := sha256.New()
	_, _ = hash.Write([]byte(html))
	_, _ = fmt.Fprintf(hash, "\x00%d\x00%d\x00%g\x00%s\x00%s",
		options.Width, options.Height, options.DeviceScaleFactor, options.WaitUntil, options.WaitSelector)
	return hex.EncodeToString(hash.Sum(nil))
}

// get returns one cached PNG and marks it as recently used.
func (c *helpImageCache) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prune()
	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	c.index.touch(key)
	return entry.image, true
}

// add stores one PNG. Oversize images are not cached; they would evict every
// other page for a single menu.
func (c *helpImageCache) add(key string, image []byte) {
	if len(image) == 0 || int64(len(image)) > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prune()
	if existing, ok := c.entries[key]; ok {
		c.bytes -= existing.bytes
		existing.image = image
		existing.bytes = int64(len(image))
		existing.expires = c.now().Add(c.ttl)
		c.bytes += existing.bytes
		c.index.add(key)
		c.evict()
		return
	}
	entry := &helpImageEntry{image: image, expires: c.now().Add(c.ttl), bytes: int64(len(image))}
	c.entries[key] = entry
	c.index.add(key)
	c.bytes += entry.bytes
	c.evict()
}

func (c *helpImageCache) prune() {
	now := c.now()
	for key, entry := range c.entries {
		if !now.Before(entry.expires) {
			c.removeKey(key, entry)
		}
	}
}

func (c *helpImageCache) evict() {
	for len(c.entries) > c.maxEntries || c.bytes > c.maxBytes {
		victim, ok := c.index.front()
		if !ok {
			return
		}
		entry, ok := c.entries[victim]
		if !ok {
			// A key without data must not survive in the index; drop it and
			// retry so a stale index can never pin an eviction loop.
			c.index.remove(victim)
			continue
		}
		c.removeKey(victim, entry)
	}
}

// removeKey drops one entry's data, byte accounting and index slot together.
func (c *helpImageCache) removeKey(key string, entry *helpImageEntry) {
	delete(c.entries, key)
	c.index.remove(key)
	c.bytes -= entry.bytes
}

func (c *helpImageCache) size() (entries int, bytes int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.bytes
}

// metadata reports the data, byte and index sizes so tests can assert that the
// three stay in step instead of only counting live images.
func (c *helpImageCache) metadata() (entries int, bytes int64, index int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.bytes, c.index.len()
}
