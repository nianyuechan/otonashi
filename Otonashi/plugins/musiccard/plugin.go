// Package musiccard automatically parses NetEase Cloud Music and QQ Music
// links and share cards, resolves public metadata with a strict allowlisted
// client, and replies with a crystal-light glass card or a clean text fallback.
package musiccard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	PluginID = "musiccard"
	Version  = "0.1.0"
	Priority = 46
)

const musicLinkPattern = `(?i)(?:https?://)?(?:music\.163\.com|y\.music\.163\.com|163cn\.tv|y\.qq\.com|c6\.y\.qq\.com)/\S+`

// Options injects test seams (clock, HTTP client, logger, timeout). Production
// callers use New().
type Options struct {
	Now        func() time.Time
	HTTPClient *http.Client
	Logger     *slog.Logger
	Timeout    time.Duration
}

type plugin struct {
	nowFn     func() time.Time
	client    *musicClient
	logger    *slog.Logger
	cache     *metaCache
	flights   *flightGroup
	cooldowns *cooldownTracker
}

// New builds the production plugin with the strict public-IP HTTPS transport.
func New() sdk.Plugin { return NewWithOptions(Options{}) }

// NewWithOptions builds the plugin with optional test seams.
func NewWithOptions(options Options) sdk.Plugin {
	now := options.Now
	if now == nil {
		now = time.Now
	}
	logger := options.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &plugin{
		nowFn:     now,
		client:    newMusicClient(options, logger),
		logger:    logger,
		cache:     newMetaCache(),
		flights:   newFlightGroup(),
		cooldowns: newCooldownTracker(),
	}
}

func (p *plugin) now() time.Time {
	if p != nil && p.nowFn != nil {
		return p.nowFn()
	}
	return time.Now()
}

func (p *plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      Version,
		Priority:     Priority,
		Description:  "音乐卡片自动解析：网易云音乐与 QQ 音乐",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender},
	}
}

func (p *plugin) ConfigSchema() sdk.ConfigSchema { return configSchema() }

func (p *plugin) Start(context.Context) error { return nil }

func (p *plugin) Stop(context.Context) error {
	if p == nil {
		return nil
	}
	if p.cache != nil {
		p.cache.Clear()
	}
	if p.cooldowns != nil {
		p.cooldowns.Clear()
	}
	if p.client != nil {
		if closer, ok := p.client.transport.(interface{ CloseIdleConnections() }); ok {
			closer.CloseIdleConnections()
		}
	}
	return nil
}

func (p *plugin) Register(router sdk.Router) error {
	if router == nil {
		return errors.New("musiccard: router is required")
	}
	if cardTemplateErr != nil {
		return cardTemplateErr
	}
	if err := router.Rule(sdk.Rule{
		ID: "musiccard.link", Event: "message", Pattern: musicLinkPattern,
		Permission:  sdk.PermissionAll,
		Description: "自动解析网易云音乐 / QQ 音乐链接与分享卡片",
	}, p.handleMessage); err != nil {
		return err
	}
	return router.Accept(p.acceptJSONCard)
}

func messageEligible(c *sdk.Context) bool {
	if c == nil || c.Event == nil || c.Sender == nil {
		return false
	}
	event := c.Event
	if event.PostType != "" && event.PostType != "message" {
		return false
	}
	if event.MessageType != "" && event.MessageType != "group" && event.MessageType != "private" {
		return false
	}
	if event.SelfID != 0 && event.UserID == event.SelfID {
		return false
	}
	if event.MessageType == "group" && event.GroupID <= 0 {
		return false
	}
	if event.MessageType == "private" && event.UserID <= 0 {
		return false
	}
	return true
}

func (p *plugin) handleMessage(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !messageEligible(c) {
		return sdk.Next, nil
	}
	cfg := configFor(c.Config)
	if !cfg.Enabled {
		return sdk.Next, nil
	}
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(pluginkit.CommandText(c.Event)) {
		return sdk.Next, nil
	}
	refs := parseMusicRefsFromSegments(c.Event.Message)
	if len(refs) == 0 {
		return sdk.Next, nil
	}
	return p.handleRef(ctx, c, cfg, refs[0])
}

func (p *plugin) acceptJSONCard(ctx context.Context, c *sdk.Context) (sdk.AcceptDecision, error) {
	if !messageEligible(c) {
		return sdk.AcceptNextPlugin, nil
	}
	hasJSON := false
	for _, segment := range c.Event.Message {
		if strings.EqualFold(strings.TrimSpace(segment.Type), "json") {
			hasJSON = true
			break
		}
	}
	if !hasJSON {
		return sdk.AcceptNextPlugin, nil
	}
	cfg := configFor(c.Config)
	if !cfg.Enabled {
		return sdk.AcceptNextPlugin, nil
	}
	if text := strings.TrimSpace(pluginkit.CommandText(c.Event)); text != "" && c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.AcceptNextPlugin, nil
	}
	refs := parseMusicRefsFromJSONSegments(c.Event.Message)
	if len(refs) == 0 {
		return sdk.AcceptNextPlugin, nil
	}
	result, err := p.handleRef(ctx, c, cfg, refs[0])
	if err != nil {
		return sdk.AcceptNextPlugin, err
	}
	if result == sdk.Stop {
		return sdk.AcceptReturn, nil
	}
	return sdk.AcceptNextPlugin, nil
}

func cooldownKeyFor(c *sdk.Context, ref songRef) string {
	if c == nil || c.Event == nil {
		return "0:x:0:" + ref.key()
	}
	scope := "x:0"
	if c.Event.GroupID > 0 {
		scope = fmt.Sprintf("g:%d", c.Event.GroupID)
	} else if c.Event.UserID > 0 {
		scope = fmt.Sprintf("p:%d", c.Event.UserID)
	}
	account := c.Event.SelfID
	if account <= 0 {
		account = c.Runtime.AccountID
	}
	return fmt.Sprintf("%d:%s:%s", account, scope, ref.key())
}

func (p *plugin) handleRef(ctx context.Context, c *sdk.Context, cfg Config, ref songRef) (sdk.Result, error) {
	if ctx.Err() != nil {
		return sdk.Next, ctx.Err()
	}
	cooldown := time.Duration(cfg.CooldownSeconds) * time.Second
	if !p.cooldowns.allow(cooldownKeyFor(c, ref), p.now(), cooldown) {
		return sdk.Next, nil
	}
	meta, err := p.resolve(ctx, ref, cfg)
	if err != nil {
		if ctx.Err() != nil {
			return sdk.Next, ctx.Err()
		}
		return sdk.Next, nil
	}
	if meta == nil || strings.TrimSpace(meta.Title) == "" {
		return sdk.Next, nil
	}
	view := buildCardView(meta, cfg)
	fallback := fallbackText(meta, cfg)
	return p.sendCard(ctx, c, view, fallback)
}

func (p *plugin) resolve(ctx context.Context, ref songRef, cfg Config) (*trackMeta, error) {
	cacheKey := fmt.Sprintf("%s:lyric=%t", ref.key(), cfg.ShowLyric)
	if cfg.CacheMinutes > 0 {
		if cached, ok := p.cache.Get(cacheKey, p.now()); ok {
			return cached, nil
		}
	}
	return p.flights.Do(ctx, cacheKey, func(flightCtx context.Context) (*trackMeta, error) {
		if cfg.CacheMinutes > 0 {
			if cached, ok := p.cache.Get(cacheKey, p.now()); ok {
				return cached, nil
			}
		}
		meta, err := p.resolveMetadata(flightCtx, ref, cfg.ShowLyric)
		if err != nil {
			return nil, err
		}
		if cfg.CacheMinutes > 0 {
			p.cache.Put(cacheKey, meta, time.Duration(cfg.CacheMinutes)*time.Minute, p.now())
		}
		return meta, nil
	})
}

func mergeResolvedRef(meta *trackMeta, ref songRef) {
	if meta == nil {
		return
	}
	if ref.ID != "" {
		meta.ID = ref.ID
	}
	if ref.Mid != "" {
		meta.Mid = ref.Mid
	}
	if ref.URL != "" {
		meta.URL = ref.URL
	}
	if meta.Title == "" {
		meta.Title = ref.CardTitle
	}
	if meta.Artist == "" {
		meta.Artist = ref.CardArtist
	}
	if meta.Album == "" {
		meta.Album = ref.CardAlbum
	}
	if meta.CoverURL == "" {
		meta.CoverURL = ref.CardCover
	}
}

func (p *plugin) resolveMetadata(ctx context.Context, ref songRef, showLyric bool) (*trackMeta, error) {
	meta := &trackMeta{
		Platform:     ref.Platform,
		ID:           ref.ID,
		Mid:          ref.Mid,
		URL:          ref.URL,
		SourceDomain: platformSourceDomain(ref.Platform),
		Title:        ref.CardTitle,
		Artist:       ref.CardArtist,
		Album:        ref.CardAlbum,
		CoverURL:     ref.CardCover,
	}
	current := ref
	switch ref.Platform {
	case PlatformNetEase:
		if current.ID == "" {
			resolved, err := p.client.expandShortLink(ctx, current)
			if err != nil {
				p.client.warn(PlatformNetEase, "short_link", err)
				if strings.TrimSpace(meta.Title) == "" {
					return nil, err
				}
			} else {
				current = resolved
				mergeResolvedRef(meta, current)
			}
		}
		if current.ID != "" {
			detail, err := p.client.fetchNeteaseDetail(ctx, current.ID)
			if err != nil {
				p.client.warn(PlatformNetEase, "detail", err)
			} else {
				meta.ID = current.ID
				if detail.Title != "" {
					meta.Title = detail.Title
				}
				if detail.Artist != "" {
					meta.Artist = detail.Artist
				}
				if detail.Album != "" {
					meta.Album = detail.Album
				}
				if detail.DurationMS > 0 {
					meta.DurationMS = detail.DurationMS
				}
				if detail.CoverURL != "" {
					meta.CoverURL = detail.CoverURL
				}
				if showLyric {
					lines, lyricErr := p.client.fetchNeteaseLyric(ctx, current.ID)
					if lyricErr != nil {
						p.client.warn(PlatformNetEase, "lyric", lyricErr)
					} else if len(lines) > 0 {
						meta.Lyrics = lines
					}
				}
			}
		}
	case PlatformQQ:
		if current.Short {
			resolved, err := p.client.expandShortLink(ctx, current)
			if err != nil {
				p.client.warn(PlatformQQ, "short_link", err)
			} else {
				current = resolved
				mergeResolvedRef(meta, current)
			}
		}
	default:
		return nil, errNoMetadata
	}
	if strings.TrimSpace(meta.Title) == "" {
		return nil, errNoMetadata
	}
	if meta.URL == "" {
		meta.URL = current.URL
	}
	if meta.CoverURL != "" {
		cover, err := p.client.fetchCover(ctx, meta.CoverURL)
		if err != nil {
			p.client.warn(meta.Platform, "cover", err)
		} else {
			meta.CoverData = cover.Data
			meta.CoverMIME = cover.ContentType
		}
	}
	return meta, nil
}

type metaCacheEntry struct {
	meta    *trackMeta
	expires time.Time
	size    int64
}

type metaCache struct {
	mu         sync.Mutex
	entries    map[string]metaCacheEntry
	bytes      int64
	maxEntries int
	maxBytes   int64
}

func newMetaCache() *metaCache {
	return &metaCache{
		entries:    make(map[string]metaCacheEntry),
		maxEntries: 128,
		maxBytes:   32 << 20,
	}
}

func metaCacheSize(meta *trackMeta) int64 {
	if meta == nil {
		return 0
	}
	size := int64(len(meta.CoverData) + len(meta.Title) + len(meta.Artist) + len(meta.Album) + len(meta.URL) + len(meta.CoverURL) + 128)
	for _, line := range meta.Lyrics {
		size += int64(len(line))
	}
	return size
}

func (c *metaCache) Get(key string, now time.Time) (*trackMeta, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if !now.Before(entry.expires) {
		delete(c.entries, key)
		c.bytes -= entry.size
		if c.bytes < 0 {
			c.bytes = 0
		}
		return nil, false
	}
	return entry.meta, true
}

func (c *metaCache) Put(key string, meta *trackMeta, ttl time.Duration, now time.Time) {
	if c == nil || key == "" || meta == nil || ttl <= 0 {
		return
	}
	size := metaCacheSize(meta)
	if size <= 0 || size > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if existing, ok := c.entries[key]; ok {
		c.bytes -= existing.size
		delete(c.entries, key)
	}
	for entryKey, entry := range c.entries {
		if !now.Before(entry.expires) {
			c.bytes -= entry.size
			delete(c.entries, entryKey)
		}
	}
	if c.bytes < 0 {
		c.bytes = 0
	}
	for len(c.entries) >= c.maxEntries || c.bytes+size > c.maxBytes {
		if !c.evictEarliestLocked() {
			break
		}
	}
	c.entries[key] = metaCacheEntry{meta: meta, expires: now.Add(ttl), size: size}
	c.bytes += size
}

func (c *metaCache) evictEarliestLocked() bool {
	var victim string
	var expires time.Time
	found := false
	for key, entry := range c.entries {
		if !found || entry.expires.Before(expires) {
			victim = key
			expires = entry.expires
			found = true
		}
	}
	if !found {
		return false
	}
	entry := c.entries[victim]
	c.bytes -= entry.size
	delete(c.entries, victim)
	return true
}

func (c *metaCache) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.entries = make(map[string]metaCacheEntry)
	c.bytes = 0
	c.mu.Unlock()
}

type flightCall struct {
	done  chan struct{}
	value *trackMeta
	err   error
}

type flightGroup struct {
	mu    sync.Mutex
	calls map[string]*flightCall
}

func newFlightGroup() *flightGroup {
	return &flightGroup{calls: make(map[string]*flightCall)}
}

func (g *flightGroup) Do(ctx context.Context, key string, fn func(context.Context) (*trackMeta, error)) (*trackMeta, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	g.mu.Lock()
	if call, ok := g.calls[key]; ok {
		g.mu.Unlock()
		select {
		case <-call.done:
			return call.value, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &flightCall{done: make(chan struct{})}
	g.calls[key] = call
	g.mu.Unlock()

	var value *trackMeta
	var err error
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				value = nil
				err = errors.New("musiccard: metadata resolve panicked")
			}
			call.value = value
			call.err = err
			close(call.done)
			g.mu.Lock()
			delete(g.calls, key)
			g.mu.Unlock()
		}()
		value, err = fn(ctx)
	}()
	return value, err
}

type cooldownTracker struct {
	mu      sync.Mutex
	entries map[string]time.Time
}

func newCooldownTracker() *cooldownTracker {
	return &cooldownTracker{entries: make(map[string]time.Time)}
}

func (t *cooldownTracker) allow(key string, now time.Time, window time.Duration) bool {
	if t == nil || window <= 0 {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for entryKey, expires := range t.entries {
		if !now.Before(expires) {
			delete(t.entries, entryKey)
		}
	}
	if expires, ok := t.entries[key]; ok && now.Before(expires) {
		return false
	}
	if len(t.entries) >= 1024 {
		var victim string
		var expires time.Time
		found := false
		for entryKey, entryExpires := range t.entries {
			if !found || entryExpires.Before(expires) {
				victim = entryKey
				expires = entryExpires
				found = true
			}
		}
		if found {
			delete(t.entries, victim)
		}
	}
	t.entries[key] = now.Add(window)
	return true
}

func (t *cooldownTracker) Clear() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.entries = make(map[string]time.Time)
	t.mu.Unlock()
}
