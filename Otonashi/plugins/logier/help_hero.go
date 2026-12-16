package logier

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"
)

const (
	helpHeroSlotDuration = 30 * time.Minute
	helpHeroCacheEntries = 4
)

type helpHeroEntry struct {
	slot         int64
	uri          string
	original     []byte
	originalMIME string
	ready        chan struct{}
}

// helpHeroCache pins one final cover per time slot and policy scope so main and
// subordinate cards share bytes without cross-account reuse or repeated downloads.
type helpHeroCache struct {
	provider IllustrationProvider
	now      func() time.Time
	logger   *slog.Logger
	mu       sync.Mutex
	entries  map[string]*helpHeroEntry
}

func newHelpHeroCache(provider IllustrationProvider, now func() time.Time, logger *slog.Logger) *helpHeroCache {
	if now == nil {
		now = time.Now
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &helpHeroCache{
		provider: provider,
		now:      now,
		logger:   logger,
		entries:  make(map[string]*helpHeroEntry),
	}
}

func (c *helpHeroCache) dataURI(ctx context.Context, accountID, groupID int64) string {
	if c == nil || c.provider == nil {
		return helpMainDataURI
	}
	if ctx == nil {
		ctx = context.Background()
	}
	slot := c.now().Unix() / int64(helpHeroSlotDuration/time.Second)
	key := fmt.Sprintf("%d|%d|%d", slot, accountID, groupID)
	c.mu.Lock()
	if entry, ok := c.entries[key]; ok {
		c.mu.Unlock()
		select {
		case <-entry.ready:
			return entry.uri
		case <-ctx.Done():
			return helpMainDataURI
		}
	}
	entry := &helpHeroEntry{slot: slot, ready: make(chan struct{})}
	if len(c.entries) >= helpHeroCacheEntries {
		oldestKey, oldestSlot := "", int64(1<<63-1)
		for candidateKey, candidate := range c.entries {
			if candidate.slot < oldestSlot {
				oldestKey, oldestSlot = candidateKey, candidate.slot
			}
		}
		if oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = entry
	c.mu.Unlock()

	uri, original, originalMIME := c.load(ctx, accountID, groupID)
	c.mu.Lock()
	entry.uri = uri
	entry.original = original
	entry.originalMIME = originalMIME
	close(entry.ready)
	c.mu.Unlock()
	return uri
}

func (c *helpHeroCache) load(ctx context.Context, accountID, groupID int64) (string, []byte, string) {
	picture, err := c.provider.Illustration(ctx, IllustrationRequest{Kind: "help", AccountID: accountID, GroupID: groupID})
	if err != nil {
		c.logger.Warn("help hero illustration fallback", "reason", "network error")
		return helpMainDataURI, nil, ""
	}
	if len(picture.Data) == 0 {
		return helpMainDataURI, nil, ""
	}
	// The hero is the full-bleed poster backdrop now, so it must keep the source
	// aspect instead of the retired 700x200 banner crop: cover already scales the
	// picture to the card, and a pre-cropped strip would be stretched and blurred.
	uri := picture.DataURI()
	if uri == "" {
		return helpMainDataURI, nil, ""
	}
	original, originalMIME := picture.OriginalImage()
	return uri, original, originalMIME
}

// original 找回同一缓存条目中的未缩放字节，缓存图片命中时也能登记原图。
func (c *helpHeroCache) original(uri string) ([]byte, string) {
	if c == nil || uri == "" {
		return nil, ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, entry := range c.entries {
		if entry.uri == uri {
			return entry.original, entry.originalMIME
		}
	}
	return nil, ""
}
