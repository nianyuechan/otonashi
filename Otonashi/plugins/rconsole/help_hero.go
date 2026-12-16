package rconsole

// help_hero.go pins the #R帮助 illustration inside a fixed time slot. The
// finished PNG cache is keyed by the hero URI hash, so the hero must stay stable
// for a while; otherwise every menu hit would miss and re-enter Chromium. One
// slot is shared by an (account, group) pair for thirty minutes.

import (
	"context"
	"fmt"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	rconsoleHelpHeroSlot    = 30 * time.Minute
	rconsoleHelpHeroEntries = 4
)

type rconsoleHelpHeroCache struct {
	*pluginkit.SlotCache[BackgroundImage]
}

func newRConsoleHelpHeroCache(now func() time.Time) *rconsoleHelpHeroCache {
	return &rconsoleHelpHeroCache{
		SlotCache: pluginkit.NewSlotCache[BackgroundImage](rconsoleHelpHeroSlot, rconsoleHelpHeroEntries, now),
	}
}

func (c *rconsoleHelpHeroCache) get(ctx context.Context, key string, load func(context.Context) (BackgroundImage, bool)) BackgroundImage {
	if c == nil {
		return BackgroundImage{}
	}
	return c.SlotCache.Get(ctx, key, load)
}

func (c *rconsoleHelpHeroCache) clear() {
	if c == nil {
		return
	}
	c.SlotCache.Clear()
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
