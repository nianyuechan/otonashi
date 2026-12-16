package profile

// help_hero.go pins the #面板帮助 illustration inside a fixed time slot. The
// finished PNG cache is keyed by the hero URI, so re-downloading or re-picking a
// different picture on every menu hit would defeat it. A slot is shared by one
// (account, group) pair for thirty minutes; the browser still renders only once
// per slot and only once per distinct hero picture.

import (
	"context"
	"fmt"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	profileHelpHeroSlot    = 30 * time.Minute
	profileHelpHeroEntries = 4
)

type profileHelpHeroCache struct {
	*pluginkit.SlotCache[BackgroundImage]
}

func newProfileHelpHeroCache(now func() time.Time) *profileHelpHeroCache {
	return &profileHelpHeroCache{
		SlotCache: pluginkit.NewSlotCache[BackgroundImage](profileHelpHeroSlot, profileHelpHeroEntries, now),
	}
}

// get returns the hero pinned for this key in the current slot. load runs at
// most once per slot and key; concurrent callers wait for it under the request
// context. A failed load (nil image and ok=false) is not pinned, so a cancelled
// request cannot leave an empty hero for the rest of the slot.
func (c *profileHelpHeroCache) get(ctx context.Context, key string, load func(context.Context) (BackgroundImage, bool)) BackgroundImage {
	if c == nil {
		return BackgroundImage{}
	}
	return c.SlotCache.Get(ctx, key, load)
}

func (c *profileHelpHeroCache) clear() {
	if c == nil {
		return
	}
	c.SlotCache.Clear()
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
