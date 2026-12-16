package profile

// help_hero.go pins the #面板帮助 illustration inside a fixed time slot. The
// finished PNG cache is keyed by the hero URI, so re-downloading or re-picking a
// different picture on every menu hit would defeat it. A slot is shared by one
// (account, group) pair for thirty minutes; the browser still renders only once
// per slot and only once per distinct hero picture.

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	profileHelpHeroSlot    = 30 * time.Minute
	profileHelpHeroEntries = 4
)

type profileHelpHeroEntry struct {
	slot  int64
	image BackgroundImage
	ready chan struct{}
}

type profileHelpHeroCache struct {
	mu      sync.Mutex
	entries map[string]*profileHelpHeroEntry
	now     func() time.Time
	slot    time.Duration
	limit   int
}

func newProfileHelpHeroCache(now func() time.Time) *profileHelpHeroCache {
	if now == nil {
		now = time.Now
	}
	return &profileHelpHeroCache{
		entries: map[string]*profileHelpHeroEntry{},
		now:     now,
		slot:    profileHelpHeroSlot,
		limit:   profileHelpHeroEntries,
	}
}

// get returns the hero pinned for this key in the current slot. load runs at
// most once per slot and key; concurrent callers wait for it under the request
// context. A failed load (nil image and ok=false) is not pinned, so a cancelled
// request cannot leave an empty hero for the rest of the slot.
func (c *profileHelpHeroCache) get(ctx context.Context, key string, load func(context.Context) (BackgroundImage, bool)) BackgroundImage {
	slot := c.now().UnixNano() / int64(c.slot)
	c.mu.Lock()
	entry, ok := c.entries[key]
	if ok && entry.slot == slot {
		c.mu.Unlock()
		return waitProfileHelpHero(ctx, entry)
	}
	entry = &profileHelpHeroEntry{slot: slot, ready: make(chan struct{})}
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

func waitProfileHelpHero(ctx context.Context, entry *profileHelpHeroEntry) BackgroundImage {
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

// evictLocked keeps the map bounded. keep (the newly inserted key) is never the
// victim, so the in-flight load always owns its entry.
func (c *profileHelpHeroCache) evictLocked(keep string) {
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

func (c *profileHelpHeroCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = map[string]*profileHelpHeroEntry{}
}

func (p *plugin) helpHero(ctx context.Context, c *sdk.Context) BackgroundImage {
	if p.helpHeroes == nil || c == nil || c.Event == nil {
		return BackgroundImage{}
	}
	accountID := profileBindingAccountID(c)
	key := fmt.Sprintf("%d|%d", accountID, c.Event.GroupID)
	return p.helpHeroes.get(ctx, key, func(loadCtx context.Context) (BackgroundImage, bool) {
		if loadCtx == nil {
			loadCtx = ctx
		}
		image := p.cardBackground(loadCtx, c)
		if loadCtx.Err() != nil {
			return BackgroundImage{}, false
		}
		return image, true
	})
}
