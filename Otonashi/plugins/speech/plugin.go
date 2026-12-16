package speech

// plugin.go owns the lifecycle: descriptor, registration, the single Accept
// counting hook, and the small seams (clock, shared illustration, avatar) that
// keep the package offline and deterministic under test.

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// BackgroundImageRequest identifies the event asking for a card backdrop.
// Store is the plugin-scoped KVStore so the shared provider can reuse its own
// cache without this package importing another plugin.
type BackgroundImageRequest struct {
	AccountID int64
	GroupID   int64
	UserID    int64
	Store     sdk.KVStore
}

// BackgroundImage carries the inline card URI plus the unscaled bytes kept for
// #查看原图.
type BackgroundImage struct {
	URI          string
	Original     []byte
	OriginalMIME string
}

// AvatarRequest identifies the member whose avatar a card wants.
type AvatarRequest struct {
	AccountID int64
	GroupID   int64
	UserID    int64
	Store     sdk.KVStore
}

// GroupAvatarRequest identifies the group whose picture a card wants. Store is
// the plugin-scoped KVStore so the shared fetcher can reuse its own cache.
type GroupAvatarRequest struct {
	AccountID int64
	GroupID   int64
	Store     sdk.KVStore
}

// AvatarImage is one embedded avatar. An empty Data value falls back to the
// nickname initial, so a card still renders without any network access.
type AvatarImage struct {
	Data []byte
	MIME string
}

// Options injects the clock and the optional shared illustration and avatar
// sources. The zero value is a fully offline plugin: gradient cards, initial
// placeholders and no network access at all.
type Options struct {
	Now func() time.Time
	// Location is the zone used for the day/week/month/year buckets, the active
	// day counter and the night/morning achievements. Nil keeps time.Local, so a
	// zero-value Options follows the host zone while a test can pin +08:00.
	Location                  *time.Location
	BackgroundImageWithOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
	Avatar                    func(context.Context, AvatarRequest) AvatarImage
	GroupAvatar               func(context.Context, GroupAvatarRequest) AvatarImage
	Logger                    *slog.Logger
}

// New creates the speech statistics plugin.
func New(opts Options) sdk.Plugin {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	location := opts.Location
	if location == nil {
		location = time.Local
	}
	return &speechPlugin{
		now:               now,
		location:          location,
		logger:            logger,
		backgroundOrigin:  opts.BackgroundImageWithOrigin,
		avatarOrigin:      opts.Avatar,
		groupAvatarOrigin: opts.GroupAvatar,
		store:             newStatsStore(),
		customCache:       newCustomCache(),
	}
}

type speechPlugin struct {
	now               func() time.Time
	location          *time.Location
	logger            *slog.Logger
	backgroundOrigin  func(context.Context, BackgroundImageRequest) BackgroundImage
	avatarOrigin      func(context.Context, AvatarRequest) AvatarImage
	groupAvatarOrigin func(context.Context, GroupAvatarRequest) AvatarImage
	store             *statsStore
	cards             *cardSet
	achievements      []achievement
	customCache       *customCache
}

func (p *speechPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      Version,
		Priority:     Priority,
		Description:  "水群统计：群聊发言排行、个人统计与分级成就系统",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage, sdk.CapabilityRender},
	}
}

// ConfigSchema exposes the settings snapshot to the control plane. It is the
// same field list loadConfig reads, so a value written there is always honoured.
func (p *speechPlugin) ConfigSchema() sdk.ConfigSchema { return configSchema() }

func (p *speechPlugin) Register(router sdk.Router) error {
	if router == nil {
		return errors.New("speech: router is required")
	}
	cards, err := parseCards()
	if err != nil {
		return err
	}
	definitions, err := loadBuiltinAchievements()
	if err != nil {
		return err
	}
	p.cards = cards
	p.achievements = definitions
	if err := router.Accept(p.accept); err != nil {
		return err
	}
	return p.registerRules(router)
}

func (p *speechPlugin) Start(context.Context) error { return nil }

// Stop only drops the in-process caches: every counter was already written
// synchronously inside Accept, so shutdown needs no flush (ADR 0030 §7).
func (p *speechPlugin) Stop(context.Context) error {
	if p.store != nil {
		p.store.clear()
	}
	return nil
}

// accept is the only counting entry. It always returns AcceptNextPlugin so a
// successful record never swallows memes/logier/yenai handling, and so the core
// trigger statistics (which only count AcceptReturn) never inflate.
func (p *speechPlugin) accept(ctx context.Context, c *sdk.Context) (sdk.AcceptDecision, error) {
	if c == nil || c.Event == nil || c.Store == nil {
		return sdk.AcceptNextPlugin, nil
	}
	account := accountID(c)
	if account <= 0 {
		return sdk.AcceptNextPlugin, nil
	}
	cfg := p.configFor(ctx, c, account)
	if !cfg.Enabled || !cfg.RecordMessage {
		return sdk.AcceptNextPlugin, nil
	}
	words, ok := countableMessage(c.Event, cfg, account)
	if !ok {
		return sdk.AcceptNextPlugin, nil
	}
	now := p.localNow()
	stats, err := p.store.record(ctx, c, now, displayName(c.Event), words)
	if err != nil {
		p.warn("record", account, err)
		return sdk.AcceptNextPlugin, nil
	}
	if err := p.store.ensureIndexes(ctx, c, now); err != nil {
		p.warn("index", account, err)
	}
	if cfg.AchievementsEnabled {
		p.evaluateAchievements(ctx, c, cfg, now, stats)
	}
	return sdk.AcceptNextPlugin, nil
}

// configFor layers the QQ-group override over the control-plane snapshot and
// the defaults.
func (p *speechPlugin) configFor(ctx context.Context, c *sdk.Context, account int64) speechConfig {
	var view sdk.ConfigView
	var reader overrideReader
	if c != nil {
		view = c.Config
		if c.Store != nil && account > 0 {
			reader = storeOverride{ctx: ctx, store: p.store, c: c, account: account}
		}
	}
	return loadConfig(reader, view)
}

// storeOverride adapts one account's override record to overrideReader.
type storeOverride struct {
	ctx     context.Context
	store   *statsStore
	c       *sdk.Context
	account int64
}

func (o storeOverride) overrideJSON() ([]byte, error) {
	return o.store.overrideJSON(o.ctx, o.c, o.account)
}

// originEnabled gates the shared #查看原图 receipt: it only answers when the
// plugin is enabled and a real illustration source is wired.
func (p *speechPlugin) originEnabled(ctx context.Context, c *sdk.Context) bool {
	if p.backgroundOrigin == nil || c == nil {
		return false
	}
	return p.configFor(ctx, c, accountID(c)).Enabled
}

// handleOrigin deliberately skips the command arbiter: pluginkit walks the
// plugin priority chain itself, so a higher-priority slice still gets its turn.
func (p *speechPlugin) handleOrigin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	return pluginkit.HandleCardOriginCommand(ctx, c, p.originEnabled(ctx, c))
}

// ready reports whether this event should be answered at all.
func (p *speechPlugin) ready(ctx context.Context, c *sdk.Context) bool {
	if c == nil || c.Event == nil {
		return false
	}
	return p.configFor(ctx, c, accountID(c)).Enabled
}

// zone is the effective zone, never nil even for a hand-built plugin value.
func (p *speechPlugin) zone() *time.Location {
	if p == nil || p.location == nil {
		return time.Local
	}
	return p.location
}

// localNow is the only clock the statistics use: buckets, active days and the
// night/morning achievements are all local-time decisions.
func (p *speechPlugin) localNow() time.Time {
	return p.now().In(p.zone())
}

// localTime projects any stored or received instant into the effective zone.
func (p *speechPlugin) localTime(at time.Time) time.Time {
	return at.In(p.zone())
}

func (p *speechPlugin) warn(stage string, account int64, err error) {
	if p.logger == nil || err == nil {
		return
	}
	// Only the classification is logged: never a key, a group id, a nickname or
	// any message body.
	p.logger.Warn("speech statistics write failed",
		"plugin", PluginID,
		"stage", stage,
		"account", account,
		"error", errorKind(err),
	)
}

func errorKind(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errCorruptRecord):
		return "corrupt_record"
	case errors.Is(err, errStatsStore):
		return "store_unavailable"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	default:
		return "unexpected"
	}
}

// accountID resolves the OneBot account carrying the event.
func accountID(c *sdk.Context) int64 {
	if c == nil {
		return 0
	}
	if c.Runtime.AccountID > 0 {
		return c.Runtime.AccountID
	}
	if c.Event != nil && c.Event.SelfID > 0 {
		return c.Event.SelfID
	}
	return 0
}

func groupIDOf(c *sdk.Context) int64 {
	if c == nil {
		return 0
	}
	if c.Runtime.GroupID > 0 {
		return c.Runtime.GroupID
	}
	if c.Event != nil {
		return c.Event.GroupID
	}
	return 0
}

// displayName prefers the group card, then the nickname, then the QQ number.
func displayName(event *sdk.Event) string {
	if event == nil {
		return ""
	}
	if name := sanitizeNickname(event.Sender.Card); name != "" {
		return name
	}
	if name := sanitizeNickname(event.Sender.Nickname); name != "" {
		return name
	}
	return ""
}

// eventText joins every text segment of one event. The result is used for the
// text_contains achievements only and is never persisted or logged.
func eventText(event *sdk.Event) string {
	if event == nil {
		return ""
	}
	var builder strings.Builder
	for _, segment := range event.Message {
		if segment.Type != "text" {
			continue
		}
		if value, ok := segment.Data["text"].(string); ok {
			builder.WriteString(value)
		}
	}
	return builder.String()
}

// cardBackground resolves the optional shared illustration. A missing provider
// or an empty result keeps the gradient-only card.
func (p *speechPlugin) cardBackground(ctx context.Context, c *sdk.Context) BackgroundImage {
	if p.backgroundOrigin == nil || c == nil || c.Event == nil {
		return BackgroundImage{}
	}
	return p.backgroundOrigin(ctx, BackgroundImageRequest{
		AccountID: accountID(c),
		GroupID:   groupIDOf(c),
		UserID:    c.Event.UserID,
		Store:     c.Store,
	})
}

// groupAvatar resolves one group picture through the injected provider. A nil
// provider, a nil context or a non-positive group id returns nothing, which keeps
// the zero-value plugin fully offline.
func (p *speechPlugin) groupAvatar(ctx context.Context, c *sdk.Context, groupID int64) AvatarImage {
	if p.groupAvatarOrigin == nil || c == nil || groupID <= 0 {
		return AvatarImage{}
	}
	return p.groupAvatarOrigin(ctx, GroupAvatarRequest{
		AccountID: accountID(c),
		GroupID:   groupID,
		Store:     c.Store,
	})
}

// memberAvatar resolves one member avatar through the injected provider.
func (p *speechPlugin) memberAvatar(ctx context.Context, c *sdk.Context, userID int64) AvatarImage {
	if p.avatarOrigin == nil || c == nil || userID <= 0 {
		return AvatarImage{}
	}
	return p.avatarOrigin(ctx, AvatarRequest{
		AccountID: accountID(c),
		GroupID:   groupIDOf(c),
		UserID:    userID,
		Store:     c.Store,
	})
}
