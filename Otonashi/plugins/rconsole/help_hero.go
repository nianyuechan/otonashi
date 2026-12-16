package rconsole

// help_hero.go pins the #R帮助 illustration inside a fixed time slot. The
// finished PNG cache is keyed by the hero URI hash, so the hero must stay stable
// for a while; otherwise every menu hit would miss and re-enter Chromium. One
// slot is shared by an (account, group) pair for thirty minutes.

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	rconsoleHelpHeroSlot    = 30 * time.Minute
	rconsoleHelpHeroEntries = 4
)

type rconsoleHelpHeroEntry struct {
	slot  int64
	image BackgroundImage
	ready chan struct{}
}

type rconsoleHelpHeroCache struct {
	mu      sync.Mutex
	entries map[string]*rconsoleHelpHeroEntry
	now     func() time.Time
	slot    time.Duration
	limit   int
}

func newRConsoleHelpHeroCache(now func() time.Time) *rconsoleHelpHeroCache {
	if now == nil {
		now = time.Now
	}
	return &rconsoleHelpHeroCache{
		entries: map[string]*rconsoleHelpHeroEntry{},
		now:     now,
		slot:    rconsoleHelpHeroSlot,
		limit:   rconsoleHelpHeroEntries,
	}
}

func (c *rconsoleHelpHeroCache) get(ctx context.Context, key string, load func(context.Context) (BackgroundImage, bool)) BackgroundImage {
	slot := c.now().UnixNano() / int64(c.slot)
	c.mu.Lock()
	entry, ok := c.entries[key]
	if ok && entry.slot == slot {
		c.mu.Unlock()
		return waitRConsoleHelpHero(ctx, entry)
	}
	entry = &rconsoleHelpHeroEntry{slot: slot, ready: make(chan struct{})}
	c.entries[key] = entry
	c.evictLocked(key)
	c.mu.Unlock()

	image, loaded := load(ctx)
	if !loaded {
		c.mu.Lock()
		if c.entries[key] == entry {
			delete(c.entries, key)
		}
		c.mu.Unlock()
		close(entry.ready)
		return BackgroundImage{}
	}
	c.mu.Lock()
	entry.image = image
	c.mu.Unlock()
	close(entry.ready)
	return image
}

func waitRConsoleHelpHero(ctx context.Context, entry *rconsoleHelpHeroEntry) BackgroundImage {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-entry.ready:
		return entry.image
	case <-ctx.Done():
		return BackgroundImage{}
	}
}

func (c *rconsoleHelpHeroCache) evictLocked(keep string) {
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

func (c *rconsoleHelpHeroCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = map[string]*rconsoleHelpHeroEntry{}
}

func (p *plugin) helpHero(ctx context.Context, c *sdk.Context) BackgroundImage {
	if p.helpHeroes == nil || c == nil || c.Event == nil {
		return BackgroundImage{}
	}
	accountID := c.Runtime.AccountID
	if accountID == 0 {
		accountID = c.Event.SelfID
	}
	groupID := c.Runtime.GroupID
	if groupID == 0 {
		groupID = c.Event.GroupID
	}
	key := fmt.Sprintf("%d|%d", accountID, groupID)
	return p.helpHeroes.get(ctx, key, func(loadCtx context.Context) (BackgroundImage, bool) {
		if loadCtx == nil {
			loadCtx = ctx
		}
		image := p.helpBackground(loadCtx, c)
		if loadCtx.Err() != nil {
			return BackgroundImage{}, false
		}
		return image, true
	})
}
