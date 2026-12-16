package profile

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/dmg"
)

const (
	PluginID = "miao.profile"
	Priority = 39
)

type Request struct {
	Name         string
	UID          string
	Mode         string
	DamageIndex  int
	IndexIsInput bool
	Game         string
	AccountID    int64
	UserID       int64
	GroupID      int64
	LiangshiCalc bool
	// Change is set only by the simulated outfit branch. It never enters the
	// normal profile-raw or profile:v1 cache identities.
	Change *ProfileChange
}

type Provider interface {
	Profile(context.Context, Request) (map[string]any, error)
}

type ProfileListProvider interface {
	ProfileList(context.Context, Request) (map[string]any, error)
}

type BackgroundImageRequest struct {
	AccountID int64
	GroupID   int64
	UserID    int64
	Store     sdk.KVStore
}

type BackgroundImage struct {
	URI          string
	Original     []byte
	OriginalMIME string
}

type Options struct {
	Provider     Provider
	ResourceRoot string
	CacheTTL     time.Duration
	// Logger receives render diagnostics; nil falls back to slog.Default().
	Logger *slog.Logger
	// BackgroundImageWithOrigin supplies an optional inline illustration and its
	// unscaled original for the shared #查看原图 receipt.
	BackgroundImageWithOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
	// LiangshiCalc enables the read-only liangshi-calc damage rules for #伤害.
	// It defaults to the OTONASHI_MIAO_LIANGSHI_CALC environment switch.
	LiangshiCalc bool
}

type profileLoad struct {
	key     string
	done    chan struct{}
	encoded []byte
	err     error
}

// profileLoadTimeout bounds the shared upstream load. It outlives the caller
// that started it so one cancelled request cannot fail the other waiters.
const profileLoadTimeout = 60 * time.Second

// profileCacheIdentity is the read-only part of a profile request. Account,
// group and user never enter the key: the same character card for one game UID
// is identical for every group, and the original plugin caches it per uid too.
type profileCacheIdentity struct {
	Game        string `json:"game"`
	UID         string `json:"uid"`
	Name        string `json:"name"`
	Mode        string `json:"mode"`
	DamageIndex int    `json:"damageIndex"`
	Liangshi    bool   `json:"liangshi"`
}

type plugin struct {
	provider         Provider
	resourceRoot     string
	cacheTTL         time.Duration
	logger           *slog.Logger
	liangshiCalc     bool
	nativeAssets     *nativeAssetCache
	started          bool
	mu               sync.Mutex
	loads            map[string]*profileLoad
	rawLoads         map[string]*rawProfileLoad
	characters       *characterResolver
	backgroundOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
	helpHeroes       *profileHelpHeroCache
	helpPNG          *pluginkit.CardPNGCache
	profilePNG       *pluginkit.CardPNGCache
}

func New(options Options) sdk.Plugin {
	if options.CacheTTL == 0 {
		options.CacheTTL = 10 * time.Minute
	}
	if options.Provider == nil {
		options.Provider = bootstrapPublicProviderFromEnv(&options)
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	options.LiangshiCalc = options.LiangshiCalc || liangshiCalcEnv()
	instance := &plugin{
		provider: options.Provider, resourceRoot: options.ResourceRoot, cacheTTL: options.CacheTTL,
		logger: options.Logger, liangshiCalc: options.LiangshiCalc, nativeAssets: newNativeAssetCache(), loads: make(map[string]*profileLoad),
		rawLoads:   make(map[string]*rawProfileLoad),
		characters: newCharacterResolver(options.ResourceRoot), backgroundOrigin: options.BackgroundImageWithOrigin,
		helpHeroes: newProfileHelpHeroCache(nil),
		helpPNG:    pluginkit.NewCardPNGCache(profileHelpPNGEntries, profileHelpPNGBytes, profileHelpPNGTTL),
		profilePNG: pluginkit.NewCardPNGCache(profileCardPNGEntries, profileCardPNGBytes, profileCardCacheTTL),
	}
	return instance
}

func liangshiCalcEnv() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OTONASHI_MIAO_LIANGSHI_CALC"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// bootstrapPublicProviderFromEnv mirrors the memes embedded-server opt-in: the
// app assembles the slice unconditionally, and only the operator's
// OTONASHI_MIAO_RESOURCE_ROOT (a TRSS runtime root containing
// plugins/miao-plugin/resources, used read-only) activates it. An unset or
// blank variable keeps the plugin dormant so ordinary tests and deployments
// without the original assets see no behaviour change.
func bootstrapPublicProviderFromEnv(options *Options) Provider {
	root := strings.TrimSpace(os.Getenv("OTONASHI_MIAO_RESOURCE_ROOT"))
	if root == "" {
		return nil
	}
	options.ResourceRoot = root
	return NewPublicProvider(PublicProviderOptions{ResourceRoot: root})
}

func (p *plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID: PluginID, Version: "0.1.0", Priority: Priority,
		Description: "喵喵角色面板（兼容迁移开发切片）",
		Events:      []string{"message"},
		Capabilities: []sdk.Capability{
			sdk.CapabilityMessages, sdk.CapabilityRender, sdk.CapabilityStorage,
		},
	}
}

func (p *plugin) Register(router sdk.Router) error {
	if err := router.Rule(sdk.Rule{
		ID: "miao.profile.detail", Event: "message", Pattern: profileRulePattern.String(),
		Description: "角色面板、伤害计算（兼容迁移开发切片）",
	}, p.handleProfile); err != nil {
		return err
	}
	if err := router.Rule(sdk.Rule{
		ID: "miao.profile.list", Event: "message", Pattern: profileListRulePattern.String(),
		Description: "面板角色列表（兼容迁移开发切片）",
	}, p.handleProfileList); err != nil {
		return err
	}
	if err := router.Rule(sdk.Rule{
		ID: "miao.profile.refresh", Event: "message", Pattern: profileRefreshRulePattern.String(),
		Description: "更新面板（兼容迁移开发切片）",
	}, p.handleProfileRefresh); err != nil {
		return err
	}
	if err := router.Rule(sdk.Rule{
		ID: "miao.profile.help", Event: "message", Pattern: profileHelpRulePattern.String(),
		Description: "喵喵面板玻璃海报菜单",
	}, p.handleHelp); err != nil {
		return err
	}
	for _, rule := range []struct {
		id          string
		pattern     string
		description string
		handler     sdk.HandlerFunc
	}{
		{"miao.profile.bind", profileBindRulePattern.String(), "绑定原神/星铁UID", p.handleBind},
		{"miao.profile.uid", profileUIDRulePattern.String(), "查看或切换绑定的UID", p.handleUID},
		{"miao.profile.uid_delete", profileUIDDeleteRulePattern.String(), "按序号删除绑定的UID", p.handleUIDDelete},
		{"miao.profile.unbind", profileUnbindRulePattern.String(), "解除当前游戏的UID绑定", p.handleUnbind},
		{"miao.profile.origin", pluginkit.OriginPattern, "查看引用面板卡片使用的背景原图", p.handleOrigin},
	} {
		if err := router.Rule(sdk.Rule{ID: rule.id, Event: "message", Pattern: rule.pattern, Description: rule.description}, rule.handler); err != nil {
			return err
		}
	}
	return nil
}

func (p *plugin) handleOrigin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	// 原图命令由共享实现按事件防重并沿插件链查找回执；这里不能再按
	// 静态高优先级退让，否则喵喵永远跳过自己的回执与尾部启用判定。
	return pluginkit.HandleCardOriginCommand(ctx, c, p.provider != nil)
}

func (p *plugin) Start(context.Context) error {
	if p.provider == nil {
		return nil
	}
	if p.resourceRoot == "" {
		return errors.New("miao profile resource root is required")
	}
	for _, game := range []string{"gs", "sr"} {
		if _, err := p.characters.load(game); err != nil {
			return fmt.Errorf("load miao %s character metadata: %w", game, err)
		}
	}

	p.mu.Lock()
	p.started = true
	p.mu.Unlock()
	return nil
}

func (p *plugin) Stop(context.Context) error {
	p.nativeAssets.Clear()
	if p.helpHeroes != nil {
		p.helpHeroes.clear()
	}
	if p.helpPNG != nil {
		p.helpPNG.Clear()
	}
	if p.profilePNG != nil {
		p.profilePNG.Clear()
	}
	clearProfileResourceCaches()
	dmg.ClearResourceCache()
	p.mu.Lock()
	p.started = false
	p.mu.Unlock()
	return nil
}

// logWarn emits one controlled diagnostic line without player payloads.
func (p *plugin) logWarn(message string, args ...any) {
	if p.logger != nil {
		p.logger.Warn(message, args...)
	}
}

func (p *plugin) logInfo(message string, args ...any) {
	if p.logger != nil {
		p.logger.Info(message, args...)
	}
}

func (p *plugin) handleProfile(ctx context.Context, c *sdk.Context) (result sdk.Result, err error) {
	if p.provider == nil {
		return sdk.Next, nil
	}
	text := profileEventText(c.Event)
	if changeCommand, ok := parseProfileChangeCommand(text); ok {
		if profileYieldsToHigherPriority(c, text) {
			return sdk.Next, nil
		}
		return p.handleProfileChange(ctx, c, changeCommand)
	}
	command, ok := parseProfileCommand(text)
	if !ok || (command.Mode != "profile" && command.Mode != "dmg" && command.Mode != "artis") {
		return sdk.Next, nil
	}
	if profileYieldsToHigherPriority(c, text) {
		return sdk.Next, nil
	}
	if !p.started {
		return sdk.Stop, errors.New("miao profile plugin is not started")
	}
	match, err := p.characters.Resolve(command.Name, command.Game)
	if errors.Is(err, errUnknownCharacter) {
		return sdk.Next, nil
	}
	if err != nil {
		return sdk.Stop, err
	}
	accountID := profileBindingAccountID(c)
	request := Request{
		Name: match.Name, UID: command.UID, Mode: command.Mode,
		DamageIndex: command.DamageIndex, IndexIsInput: command.IndexIsInput, Game: match.Game,
		AccountID: accountID, UserID: c.Event.UserID, GroupID: c.Event.GroupID,
		LiangshiCalc: p.liangshiCalc,
	}
	if request.UID == "" {
		// The original plugin resolves the queried character's game first, then
		// uses the sender's current binding for that game. Without this step a
		// bare "#雷电将军面板" would reach the provider with an empty UID.
		if request.Game != "" {
			bound, bindErr := p.boundUID(ctx, c, request.Game)
			if bindErr != nil {
				return sdk.Stop, bindErr
			}
			if bound == "" {
				return p.replyProfileListNeedUID(ctx, c)
			}
			request.UID = bound
		}
	}
	timing := newProfileTiming()
	timing.game, timing.mode = request.Game, request.Mode
	defer func() {
		timing.finish(p, "detail")
	}()
	generation := p.profileCacheGeneration(ctx, c.Store, request.Game, request.UID)
	timing.generation = generation
	cacheKey := profileDetailCardKey(request, generation)
	if cached, hit := p.profilePNG.Get(cacheKey); hit {
		timing.imgCacheHit = true
		timing.source = "cache"
		timing.cardBytes = len(cached)
		timing.cardFormat = profileImageFormat(cached)
		started := time.Now()
		_, replyErr := c.Reply(ctx, profileImageSegment(cached, timing.cardFormat))
		timing.markSend(started)
		return sdk.Stop, replyErr
	}

	data, err := p.loadProfileWithStats(ctx, c.Store, request, timing)
	if err != nil {
		p.logWarn("miao profile load failed", "game", request.Game, "mode", request.Mode,
			"error", profileErrorDetail(err, request.UID))
		_, replyErr := c.Reply(ctx, sdk.Text("暂时无法获取角色面板，请确认角色已展示在游戏橱窗，或稍后重试"))
		return sdk.Stop, replyErr
	}
	if timing.source == "" {
		timing.source = profileSourceFromData(data)
	}
	if timing.generation != "" {
		generation = timing.generation
		cacheKey = profileDetailCardKey(request, generation)
		if cached, hit := p.profilePNG.Get(cacheKey); hit {
			timing.imgCacheHit = true
			timing.cardBytes = len(cached)
			timing.cardFormat = profileImageFormat(cached)
			started := time.Now()
			_, replyErr := c.Reply(ctx, profileImageSegment(cached, timing.cardFormat))
			timing.markSend(started)
			return sdk.Stop, replyErr
		}
	}
	uid, _ := data["uid"].(string)
	if uid == "" {
		uid = request.UID
		data["uid"] = uid
	}
	if currentGame, _ := data["game"].(string); currentGame == "" && request.Game != "" {
		data["game"] = request.Game
	}
	data["mode"] = request.Mode
	view, err := parseNativeProfileView(data, request.DamageIndex)
	if err != nil {
		return sdk.Stop, err
	}
	fallback := nativeProfileText(view)
	if c.Render == nil {
		_, replyErr := c.Reply(ctx, sdk.Text(fallback))
		return sdk.Stop, replyErr
	}
	document, height, err := p.renderNativeProfileDocument(view)
	if err != nil {
		p.logWarn("miao profile card template failed", "error", err)
		_, replyErr := c.Reply(ctx, sdk.Text(fallback))
		return sdk.Stop, replyErr
	}
	renderStarted := time.Now()
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{HTML: document, Options: nativeCardRenderOptions(height)})
	timing.renderMS += time.Since(renderStarted).Milliseconds()
	if outcome.Image == nil {
		p.logWarn("miao profile card render fell back to text", "mode", request.Mode, "render_bytes", len(document), "error", outcome.Err)
		_, replyErr := c.Reply(ctx, sdk.Text(fallback))
		return sdk.Stop, replyErr
	}
	image, format := prepareProfileCardImage(outcome.Image.Data, request.Mode)
	p.profilePNG.Put(cacheKey, image)
	timing.cardBytes = len(image)
	timing.cardFormat = format
	sendStarted := time.Now()
	_, replyErr := c.Reply(ctx, profileImageSegment(image, format))
	timing.markSend(sendStarted)
	return sdk.Stop, replyErr
}

// profileYieldsToHigherPriority reports whether an earlier plugin already
// claims this text. The rule patterns are intentionally broad (any
// "<name>面板"), so every handler yields instead of swallowing another
// plugin's command.
func profileYieldsToHigherPriority(c *sdk.Context, text string) bool {
	return c != nil && c.Commands != nil && c.Commands.ClaimsHigherPriority(text)
}

func (p *plugin) loadProfile(ctx context.Context, store sdk.KVStore, request Request) (map[string]any, error) {
	return p.loadProfileWithStats(ctx, store, request, nil)
}

func (p *plugin) loadProfileWithStats(ctx context.Context, store sdk.KVStore, request Request, timing *profileTiming) (map[string]any, error) {
	generation := p.profileCacheGeneration(ctx, store, request.Game, request.UID)
	if timing != nil {
		timing.generation = generation
	}
	key := p.profileCacheKeyForGeneration(request, generation)
	if store != nil {
		cached, err := store.Get(ctx, key)
		if err == nil {
			data, decodeErr := decodeProfile(cached)
			if decodeErr == nil && timing != nil {
				timing.source = profileSourceFromData(data)
			}
			return data, decodeErr
		}
		if !errors.Is(err, sdk.ErrKeyNotFound) {
			return nil, err
		}
	}

	p.mu.Lock()
	if active, ok := p.loads[key]; ok {
		p.mu.Unlock()
		data, err := waitProfileLoad(ctx, active)
		if err == nil && timing != nil {
			timing.source = profileSourceFromData(data)
		}
		return data, err
	}
	active := &profileLoad{key: key, done: make(chan struct{})}
	p.loads[key] = active
	p.mu.Unlock()

	// The shared call is detached from this caller's cancellation: when the
	// leader's request is cancelled, the coalesced waiters still get the data
	// and the cache stays warm.
	loadCtx, cancelLoad := context.WithTimeout(context.WithoutCancel(ctx), profileLoadTimeout)
	defer cancelLoad()
	if store != nil {
		if cached, err := store.Get(loadCtx, key); err == nil {
			p.finishProfileLoad(active, cached, nil)
			data, decodeErr := decodeProfile(cached)
			if timing != nil {
				timing.source = profileSourceFromData(data)
			}
			return data, decodeErr
		}
	}

	var provided map[string]any
	var err error
	if rawProvider, ok := p.provider.(rawProfileProvider); ok {
		payload, rawHit, fetchErr := p.fetchRawProfile(loadCtx, store, request, generation, timing)
		if fetchErr != nil {
			err = fetchErr
		} else {
			if timing != nil {
				timing.rawCacheHit = rawHit
				timing.source = payload.Source
			}
			calcStarted := time.Now()
			provided, err = rawProvider.RenderProfileRaw(loadCtx, request, payload)
			if timing != nil {
				timing.calcMS += time.Since(calcStarted).Milliseconds()
			}
		}
	} else {
		started := time.Now()
		provided, err = p.provider.Profile(loadCtx, request)
		if timing != nil {
			timing.fetchMS += time.Since(started).Milliseconds()
		}
	}
	if err == nil && provided == nil {
		err = errors.New("miao profile provider returned no data")
	}
	var encoded []byte
	if err == nil {
		encoded, err = json.Marshal(provided)
		if err != nil {
			err = fmt.Errorf("encode miao profile: %w", err)
		}
	}
	if err == nil && store != nil {
		err = store.Set(loadCtx, key, encoded, p.cacheTTL)
	}
	p.finishProfileLoad(active, encoded, err)
	if err != nil {
		return nil, err
	}
	return decodeProfile(encoded)
}

func (p *plugin) finishProfileLoad(active *profileLoad, encoded []byte, err error) {
	p.mu.Lock()
	delete(p.loads, active.key)
	active.encoded, active.err = encoded, err
	close(active.done)
	p.mu.Unlock()
}

func waitProfileLoad(ctx context.Context, active *profileLoad) (map[string]any, error) {
	select {
	case <-active.done:
		if active.err != nil {
			return nil, active.err
		}
		return decodeProfile(active.encoded)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *plugin) profileCacheKey(ctx context.Context, store sdk.KVStore, request Request) string {
	return p.profileCacheKeyForGeneration(request, p.profileCacheGeneration(ctx, store, request.Game, request.UID))
}

func (p *plugin) profileCacheKeyForGeneration(request Request, generation string) string {
	identity, err := json.Marshal(profileCacheIdentity{
		Game: request.Game, UID: request.UID, Name: request.Name,
		Mode: request.Mode, DamageIndex: request.DamageIndex, Liangshi: request.LiangshiCalc,
	})
	if err != nil {
		identity = []byte(request.Game + ":" + request.UID + ":" + request.Name + ":" + request.Mode)
	}
	return fmt.Sprintf("profile:v1:%s:%x", generation, sha256.Sum256(identity))
}

// profileCacheGeneration reads the per-<game>:<uid> generation counter. A
// failed read degrades to "0"; profile data is re-fetched instead of failing
// the user's query because of an auxiliary cache lookup.
func (p *plugin) profileCacheGeneration(ctx context.Context, store sdk.KVStore, game, uid string) string {
	if store == nil || game == "" || uid == "" {
		return "0"
	}
	raw, err := store.Get(ctx, profileCacheGenerationKey(game, uid))
	if err != nil || len(raw) == 0 {
		return "0"
	}
	return strings.TrimSpace(string(raw))
}

func profileCacheGenerationKey(game, uid string) string {
	return "profile-gen:v1:" + game + ":" + uid
}

// invalidateProfileCache advances the per-<game>:<uid> generation so the
// single-character cards cached under the old generation are recomputed after
// a "#更新面板" refresh instead of serving ten-minute-old data. It returns the
// new generation so the refresh can seed the raw payload under the same value.
func (p *plugin) invalidateProfileCache(ctx context.Context, store sdk.KVStore, game, uid string) (string, error) {
	if store == nil || game == "" || uid == "" {
		return "0", nil
	}
	key := profileCacheGenerationKey(game, uid)
	for attempt := 0; attempt < profileListCASAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		raw, err := store.Get(ctx, key)
		if err != nil && !errors.Is(err, sdk.ErrKeyNotFound) {
			return "", err
		}
		next := []byte("1")
		if err == nil {
			current, convErr := strconv.Atoi(strings.TrimSpace(string(raw)))
			if convErr != nil {
				current = 0
			}
			next = []byte(strconv.Itoa(current + 1))
		}
		var swapped bool
		if raw == nil {
			swapped, err = store.SetNX(ctx, key, next, 0)
		} else {
			swapped, err = store.CompareAndSwap(ctx, key, raw, next, 0)
		}
		if err != nil {
			return "", err
		}
		if swapped {
			return string(next), nil
		}
	}
	return "", errors.New("miao profile cache generation: update conflict")
}

func decodeProfile(encoded []byte) (map[string]any, error) {
	var data map[string]any
	if err := json.Unmarshal(encoded, &data); err != nil {
		return nil, fmt.Errorf("decode miao profile: %w", err)
	}
	if data == nil {
		return nil, errors.New("miao profile is empty")
	}
	return data, nil
}

func profileEventText(event *sdk.Event) string {
	if event == nil {
		return ""
	}
	text := ""
	for _, segment := range event.Message {
		if value, ok := segment.Data["text"].(string); ok {
			text += value
		}
	}
	// Match the dispatcher: "@机器人 #胡桃面板" must not carry the leading space
	// into the character lookup.
	return strings.TrimSpace(text)
}
