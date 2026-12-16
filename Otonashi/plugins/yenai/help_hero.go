package yenai

// help_hero.go resolves the optional #椰奶帮助 backdrop from the shared
// illustration provider injected by the composition root. The card never
// fetches or decodes a picture itself: an empty URI means "no picture" and the
// template falls back to the shared 160° gradient, exactly like the other help
// cards. One bounded, goroutine-free time slot keeps the hero stable for an
// (account, group) pair so repeated #椰奶帮助 hits do not re-run the provider.

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	helpHeroSlot    = 30 * time.Minute
	helpHeroEntries = 4
)

// BackgroundImageRequest identifies the event asking for the help backdrop.
// Store is the plugin-scoped KVStore so the provider can reuse its own cache.
type BackgroundImageRequest struct {
	AccountID int64
	GroupID   int64
	UserID    int64
	Store     sdk.KVStore
}

// BackgroundImage carries the inline card URI plus the unscaled bytes kept for
// the shared #查看原图 receipt. Original is already normalized by the
// composition root (JPEG/PNG/GIF, within sdk.MaxRenderImageBytes); an empty
// Original with a non-empty URI means "picture shown, no original retained"
// and is deliberately not reported as an empty card.
type BackgroundImage struct {
	URI          string
	Original     []byte
	OriginalMIME string
}

// RecallAvatarRequest identifies the avatar to attach to a recall notice.
// GroupID > 0 selects the group picture; otherwise UserID selects the friend
// avatar. Store is yenai.assistant's scoped KVStore for 24h cache reuse.
type RecallAvatarRequest struct {
	AccountID int64
	GroupID   int64
	UserID    int64
	Store     sdk.KVStore
}

// RecallAvatarImage carries validated inline JPEG or PNG bytes attached ahead
// of a recall notification. An empty Data slice means no image is attached.
type RecallAvatarImage struct {
	Data []byte
	MIME string
}

// AssistantOptions injects optional seams into the assistant slice. Zero
// values keep the offline, gradient-only help card.
type AssistantOptions struct {
	// BackgroundImageWithOrigin supplies the help-card backdrop from the shared
	// illustration source. Nil or an empty URI keeps the shared gradient.
	BackgroundImageWithOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
	// RecallAvatar resolves the optional group or user avatar prepended to recall
	// notifications. Nil disables avatar lookup and keeps NewAssistant() strictly
	// offline for unit tests and contract replay.
	RecallAvatar func(context.Context, RecallAvatarRequest) RecallAvatarImage
	// Now overrides the clock used by the per-(account, group) hero cache and by
	// recall timestamps. Nil keeps time.Now.
	Now func() time.Time
	// Location overrides the time zone used when formatting timestamps in recall
	// notifications and request records. Nil keeps time.Local.
	Location *time.Location
	// HTTPClient overrides the avatar download client used by #看头像 and
	// #看群头像. Nil uses pluginkit.HTTPClient() (bounded redirects, shared
	// pool). Tests inject a local-server client; production never needs it.
	HTTPClient *http.Client
}

type helpHeroEntry struct {
	slot  int64
	image BackgroundImage
	ready chan struct{}
}

type helpHeroCache struct {
	mu      sync.Mutex
	entries map[string]*helpHeroEntry
	now     func() time.Time
	slot    time.Duration
	limit   int
}

func newHelpHeroCache(now func() time.Time) *helpHeroCache {
	if now == nil {
		now = time.Now
	}
	return &helpHeroCache{
		entries: map[string]*helpHeroEntry{},
		now:     now,
		slot:    helpHeroSlot,
		limit:   helpHeroEntries,
	}
}

func (c *helpHeroCache) get(ctx context.Context, key string, load func(context.Context) (BackgroundImage, bool)) BackgroundImage {
	slot := c.now().UnixNano() / int64(c.slot)
	c.mu.Lock()
	entry, ok := c.entries[key]
	if ok && entry.slot == slot {
		c.mu.Unlock()
		return waitHelpHero(ctx, entry)
	}
	entry = &helpHeroEntry{slot: slot, ready: make(chan struct{})}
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

func waitHelpHero(ctx context.Context, entry *helpHeroEntry) BackgroundImage {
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

func (c *helpHeroCache) evictLocked(keep string) {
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

func (c *helpHeroCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = map[string]*helpHeroEntry{}
}

// httpClient returns the injected avatar client or the shared pooled client.
// The shared client already bounds redirects and strips credentials across
// hosts; the caller adds its own per-request timeout.
func (p *assistantPlugin) httpClient() *http.Client {
	if p != nil && p.options.HTTPClient != nil {
		return p.options.HTTPClient
	}
	return pluginkit.HTTPClient()
}

// helpHero returns the injected backdrop for the current event. A nil provider
// or an empty picture is the normal "no picture" case, not an error.
func (p *assistantPlugin) helpHero(ctx context.Context, c *sdk.Context) BackgroundImage {
	if p.options.BackgroundImageWithOrigin == nil || c == nil || c.Event == nil {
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
	request := BackgroundImageRequest{
		AccountID: accountID, GroupID: groupID, UserID: c.Event.UserID, Store: c.Store,
	}
	load := func(loadCtx context.Context) (BackgroundImage, bool) {
		if loadCtx == nil {
			loadCtx = context.Background()
		}
		image := p.options.BackgroundImageWithOrigin(loadCtx, request)
		if loadCtx.Err() != nil {
			return BackgroundImage{}, false
		}
		return image, true
	}
	if p.heroes == nil {
		image, _ := load(ctx)
		return image
	}
	return p.heroes.get(ctx, fmt.Sprintf("%d|%d", accountID, groupID), load)
}
