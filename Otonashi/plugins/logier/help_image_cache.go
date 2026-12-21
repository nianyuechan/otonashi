package logier

// help_image_cache.go keeps only the rendered PNG of a help page, keyed by the
// exact HTML and render options that produced it. It never caches the reply,
// the At target, the account id or the menu model: those are rebuilt on every
// event and the visible menu is always computed live before a lookup. A theme,
// asset, permission or catalogue change therefore changes the HTML and misses
// the old entry instead of serving a stale menu.
//
// The bounded TTL/LRU storage lives in pluginkit.TTLLRUCache, which keeps data,
// recency order and byte accounting in one structure. This wrapper only adds
// the PNG-specific guards (empty/oversize images) and the historical mutable
// budget fields kept for package tests.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	helpImageCacheEntries = 4
	helpImageCacheBytes   = 16 << 20
	helpImageCacheTTL     = 15 * time.Minute
)

type helpImageCache struct {
	mu             sync.Mutex
	core           *pluginkit.TTLLRUCache[string, []byte]
	maxEntries     int
	maxBytes       int64
	ttl            time.Duration
	appliedEntries int
	appliedBytes   int64
}

func newHelpImageCache(now func() time.Time) *helpImageCache {
	if now == nil {
		now = time.Now
	}
	cache := &helpImageCache{
		maxEntries:     helpImageCacheEntries,
		maxBytes:       helpImageCacheBytes,
		ttl:            helpImageCacheTTL,
		appliedEntries: helpImageCacheEntries,
		appliedBytes:   helpImageCacheBytes,
	}
	cache.core = pluginkit.NewTTLLRUCache[string, []byte](pluginkit.TTLLRUCacheConfig[[]byte]{
		MaxEntries: helpImageCacheEntries,
		MaxBytes:   helpImageCacheBytes,
		SizeFn:     func(image []byte) int64 { return int64(len(image)) },
		Now:        now,
	})
	return cache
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
	return c.core.Get(key)
}

// add stores one PNG. Oversize images are not cached; they would evict every
// other page for a single menu.
func (c *helpImageCache) add(key string, image []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.applyLimitsLocked()
	if len(image) == 0 || int64(len(image)) > c.maxBytes {
		return
	}
	c.core.Set(key, image, c.ttl)
}

// applyLimitsLocked mirrors direct writes to maxEntries/maxBytes from package
// tests onto the shared cache, which otherwise keeps fixed budgets.
func (c *helpImageCache) applyLimitsLocked() {
	if c.maxEntries == c.appliedEntries && c.maxBytes == c.appliedBytes {
		return
	}
	c.core.SetLimits(c.maxEntries, c.maxBytes)
	c.appliedEntries = c.maxEntries
	c.appliedBytes = c.maxBytes
}

func (c *helpImageCache) size() (entries int, bytes int64) {
	stats := c.core.Stats()
	return stats.Entries, stats.Bytes
}

// metadata reports the data, byte and index sizes so tests can assert that the
// three stay in step instead of only counting live images. TTLLRUCache keeps
// data and recency order in the same structure, so the index count is always
// the live entry count.
func (c *helpImageCache) metadata() (entries int, bytes int64, index int) {
	stats := c.core.Stats()
	return stats.Entries, stats.Bytes, stats.Entries
}
