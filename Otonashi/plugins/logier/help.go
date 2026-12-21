// The help plugin renders a snapshot-driven command menu. Command icons and
// the fallback illustration are embedded as data URIs; optional provider images
// are validated and inlined through the same offline rendering path.
package logier

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// HelpPluginID is the stable identifier of the help menu plugin.
	HelpPluginID = "logier.help"
	// HelpVersion is the plugin version reported by Descriptor.
	HelpVersion = "0.1.0"
	// HelpPriority runs after the other logier slices and before deer (36).
	HelpPriority = 37

	helpTitle          = "音无帮助"
	helpSubtitle       = "离线功能菜单"
	helpMainSubtitle   = "选择插件查看目录"
	helpMainReturnText = "返回 #音无帮助"
	helpFooter         = "OTONASHI · 音无"

	helpEmptyText  = "当前没有已运行且启用的功能。"
	helpNoticeText = "仅显示当前账号/群中已运行且已启用的功能；默认构建不含真实表情素材、GPT 或外部图源，进退群通知仅纯文本。"
	// helpNoticeLibraryText is used only when the app loaded an operator library.
	// It must not keep claiming that the build has no real material.
	helpNoticeLibraryText = "仅显示当前账号/群中已运行且已启用的功能；表情素材仅来自本地图库只读快照，不访问在线图源、GPT 或外部服务；进退群通知仅纯文本。"
	// helpNoticeAccountNoMaterialText is the third state: an account table exists
	// but the current bot account has no material. It must describe that account
	// only. The three handlers answer with text and never send a placeholder
	// image, and another account may still own a real library, so the zero-config
	// whole-build claim would be false here.
	helpNoticeAccountNoMaterialText = "仅显示当前账号/群中已运行且已启用的功能；当前账号没有可用表情素材，相关表情命令只返回文字说明；进退群通知仅纯文本。"

	maxHelpGroups       = 6
	maxHelpItemsPerRoom = 10
	maxHelpItems        = 24
	maxHelpTitleRunes   = 36
	maxHelpDescRunes    = 34
	maxHelpGroupRunes   = 20

	// Each command item is one 52 px glass row. Each group adds a 44 px
	// section heading (18 px line, 14 px top margin and 10 px bottom margin);
	// groups are otherwise flush so consecutive headings own the gap.
	helpCommandRowHeight  = 52
	helpGroupHeaderHeight = 44
	helpPanelMargin       = 0
	// helpCardRenderFixedHeight is the poster chrome that is always present:
	// 48 body padding, 40 container padding, a 74 px header, the 87 px stat
	// strip, a 46 px footer and the 94 px three-line usage strip.
	helpCardRenderFixedHeight = 389
	minHelpCardHeight         = helpCardRenderFixedHeight

	// A page never exceeds six groups, seventeen command rows or 1500 CSS px:
	// the shipped default menu (five groups, seventeen items) measures 1493 px,
	// and the eighteenth item moves the notice group to a second page.
	maxHelpCardHeight = 1500
	maxHelpPageGroups = 6
	maxHelpPageRows   = 17

	// The main card adds one section heading and a four-line usage strip to the
	// same chrome: 48 + 40 + 74 + 87 + 46 + 116 + 44 = 455 px.
	helpMainRowHeight   = 52
	helpMainFixedHeight = 455
	// helpEmptyCardHeight keeps the empty state's 108 px notice strip (94 px
	// box plus its 14 px top margin) inside the same poster chrome.
	helpEmptyCardHeight = 497
)

// HelpAvailability is the app-supplied, read-only availability snapshot. App
// implements it without exposing internal packages to the plugin. Active must
// return true only when the plugin is currently running and enabled for this
// account/group; the help plugin never guesses availability on its own.
type HelpAvailability interface {
	Active(pluginID string, accountID, groupID int64) bool
}

// HelpOptions injects the availability provider and an optional catalog.
// A nil provider renders an empty menu: advertising features that are not
// running would be worse than an explicit empty state. A nil catalog uses the
// built-in Go feature table; tests may inject a stress catalog. EmojiLibrary is
// a read-only startup fact for the legacy single-root deployment: it switches
// the emoji copy from "no material" to "local library" and never exposes the
// library path. EmojiMaterialForAccount is the optional per-account replacement
// used when the app has an account mapping; nil keeps EmojiLibrary for every
// event, so an unmigrated caller is unchanged.
type HelpOptions struct {
	Active       HelpAvailability
	Catalog      []HelpGroup
	EmojiLibrary bool
	// EmojiMaterialForAccount reports whether this bot account has local emoji
	// material. It is a narrow read-only function, not a registry, and it is
	// consulted per event so two accounts never share one frozen answer.
	EmojiMaterialForAccount func(accountID int64) bool
	// Illustration resolves the shared, already validated remote/local picture.
	// Nil keeps the embedded help-main.png without any network access.
	Illustration IllustrationProvider
	// Now supplies the 30-minute illustration slot clock; tests may inject a fixed clock.
	Now func() time.Time
	// Logger receives fixed lifecycle diagnostics, notably a recovered render
	// panic. A nil logger discards them, so tests and callers that do not care
	// keep the previous silent behavior.
	Logger *slog.Logger
}

// HelpCardResult is the render-only result consumed by the control plane. Image
// is the finished PNG when the renderer succeeded; Text is always the same
// plain-text menu that a chat fallback would send, so the caller can degrade
// without rebuilding the menu. Cached reports whether Image came from the
// existing help image cache instead of a fresh render.
type HelpCardResult struct {
	Image   []byte
	Text    string
	Reason  string
	Cached  bool
	Elapsed time.Duration
}

// HelpCardRenderer is the narrow, side-effect-free view of the help plugin used
// by the control plane. It must render only: no Reply, no message origin, no
// command arbitration and no mutation of the chat path.
type HelpCardRenderer interface {
	RenderCard(context.Context, *sdk.Context) (HelpCardResult, error)
}

type helpItem struct {
	Title      string
	Desc       string
	PluginID   string
	Icon       int
	MasterOnly bool
	GroupOnly  bool
}

type helpGroup struct {
	Name  string
	Items []helpItem
}

type helpScope int

const (
	helpScopeLogier helpScope = iota
	helpScopeDeer
	helpScopeNotice
	helpScopeGames
	helpScopeTools
)

// helpMainEntry is one glass row on the main directory. Scope entries reuse the
// three directory cards and their own illustration; direct entries name a single
// plugin whose live availability gates the row and carry a sprite icon instead.
type helpMainEntry struct {
	Name       string
	Command    string
	Desc       string
	CountLabel string
	IconURI    template.URL
	Icon       int
	Scope      helpScope
	Direct     bool
	PluginID   string
}

func (entry helpMainEntry) IconX() int { return helpIconX(entry.Icon) }

func (entry helpMainEntry) IconY() int { return helpIconY(entry.Icon) }

// HelpGroup and HelpItem expose the catalog shape to embedding tests without
// adding a generic plugin registry to the SDK.
type HelpGroup = helpGroup
type HelpItem = helpItem

type helpPlugin struct {
	active HelpAvailability
	// catalog is the legacy zero-config base copy; an injected catalog keeps its
	// own descriptions. libraryCatalog is the library variant of the built-in
	// table, and noMaterialCatalog is the account-scoped no-material variant.
	// Both extra variants are nil for an injected catalog. All three are
	// immutable: the per-event choice returns one of them instead of editing it.
	catalog           []HelpGroup
	libraryCatalog    []HelpGroup
	noMaterialCatalog []HelpGroup
	defaultMaterial   bool
	materialFor       func(accountID int64) bool
	customCatalog     bool
	hero              *helpHeroCache
	card              *sdk.HTMLTemplate
	// covers resolves one optional 32 px plugin cover. Nil only in zero-value
	// test fixtures; production always goes through NewHelp.
	covers *helpCoverResolver
	// images caches only the rendered PNG keyed by the finished HTML and options.
	// The visible menu is still computed on every event, so a permission, account
	// material or catalogue change produces different HTML and misses the old
	// entry. Sending still goes through c.Reply, which keeps the generation
	// gate even when a cached image short-circuits the render call.
	images *helpImageCache
	// flows merges concurrent renders of the same page inside this plugin
	// generation. It shares PNG bytes only; the reply target, At and text
	// fallback remain per event.
	flows *helpRenderFlows
}

func NewHelp(opts HelpOptions) sdk.Plugin {
	catalog := opts.Catalog
	var libraryCatalog, noMaterialCatalog []HelpGroup
	if catalog == nil {
		catalog = helpFeatures
		libraryCatalog = helpFeaturesWithLibrary()
		noMaterialCatalog = helpFeaturesWithoutAccountMaterial()
	}
	return &helpPlugin{
		active:            opts.Active,
		catalog:           catalog,
		libraryCatalog:    libraryCatalog,
		noMaterialCatalog: noMaterialCatalog,
		defaultMaterial:   opts.EmojiLibrary,
		materialFor:       opts.EmojiMaterialForAccount,
		customCatalog:     opts.Catalog != nil,
		hero:              newHelpHeroCache(opts.Illustration, opts.Now, opts.Logger),
		card:              helpCardHTML(),
		covers:            newHelpCoverResolver(opts.Logger),
		images:            newHelpImageCache(nil),
		flows:             newHelpRenderFlows(opts.Logger),
	}
}

func (p *helpPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           HelpPluginID,
		Version:      HelpVersion,
		Priority:     HelpPriority,
		Description:  "音无分组帮助菜单",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage, sdk.CapabilityRender},
	}
}

// Register puts the main directory and every plugin scope into the shared rule
// registry. The system text fallback arbitrates bare #帮助 as before; unique
// commands also yield if a higher-priority owner claims them at dispatch time.
func (p *helpPlugin) Register(router sdk.Router) error {
	rules := []struct {
		id, pattern, description string
		handler                  sdk.HandlerFunc
	}{
		{"logier.help.bare", `^#?(音无帮助|帮助|菜单|help)$`, "查看音无插件入口", p.handleMain},
		{"logier.help.menu", `^#?(logier|鸢尾花|yuanweihua|iris|鸢尾|yuanwei)(帮助|help|指令|菜单|命令)$`, "查看鸢尾花插件目录（兼容旧指令）", p.handleLogier},
		{"logier.help.deer", `^#?鹿管帮助$`, "查看鹿管插件目录", p.handleDeer},
		{"logier.help.notice", `^#?群管帮助$`, "查看群管插件目录", p.handleNotice},
		{"logier.help.games", `^#?(?:游艺|娱乐|游戏)帮助$`, "查看群聊游艺扩展目录", p.handleGames},
		{"logier.help.tools", `^#?(?:工具|扩展)帮助$`, "查看实用扩展目录", p.handleTools},
		{"logier.help.origin", originPattern, "查看引用帮助卡片使用的背景原图", p.handleOrigin},
	}
	for _, rule := range rules {
		if err := router.Rule(sdk.Rule{
			ID: rule.id, Event: "message", Pattern: rule.pattern, Description: rule.description,
		}, rule.handler); err != nil {
			return err
		}
	}
	return nil
}

func (p *helpPlugin) handleOrigin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return handleCardOriginCommand(ctx, c, c != nil && helpEnabled(c.Config))
}

func (p *helpPlugin) Start(ctx context.Context) error {
	p.flows.bind(ctx)
	return nil
}

func (p *helpPlugin) Stop(context.Context) error {
	p.flows.close()
	return nil
}

func (p *helpPlugin) handleMain(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !helpEnabled(c.Config) {
		return sdk.Next, nil
	}
	text := helpEventText(c.Event)
	// The bare #帮助/#菜单/#help aliases deliberately keep the existing
	// single-direction system fallback. Only the new unique main command needs
	// a higher-priority guard here; checking the aliases too would make both
	// owners yield to each other.
	if (text == "#音无帮助" || text == "音无帮助") && c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.Next, nil
	}
	data := p.mainCardData(ctx, c)
	fallback := func(reason string) (sdk.Result, error) {
		return p.replyText(ctx, c, helpText(data, reason))
	}
	return p.renderPages(ctx, c, []helpCardData{data}, fallback)
}

// mainCardData builds the live main-menu model without touching the chat path.
// Both handleMain and the control-plane RenderCard call it; only handleMain
// checks command arbitration and replies.
func (p *helpPlugin) mainCardData(ctx context.Context, c *sdk.Context) helpCardData {
	catalog, _ := p.catalogForEvent(c)
	entries := p.mainEntries(ctx, c, catalog)
	sections := 0
	for _, scope := range []helpScope{helpScopeLogier, helpScopeDeer, helpScopeNotice, helpScopeGames, helpScopeTools} {
		sections += helpVisibleItemCount(filterHelpGroups(p.scopedCatalog(catalog, scope), c, p.active))
	}
	direct := 0
	for _, entry := range entries {
		if entry.Direct {
			direct++
		}
	}
	scene := "私聊"
	if helpGroupID(c) > 0 {
		scene = "群聊"
	}
	return helpCardData{
		Title: helpTitle, Subtitle: helpMainSubtitle, Version: HelpVersion,
		HeroURI:   p.hero.dataURI(ctx, helpAccountID(c), helpGroupID(c)),
		PageLabel: helpVersionLabel(1, 1), Height: helpMainCardHeight(len(entries)),
		Main: true, Entries: entries, Footer: helpFooter, FooterIndex: "MAIN MENU · 音无功能索引",
		Stats: []helpCardStat{
			{Value: strconv.Itoa(len(entries)), Label: "已启用模块"},
			{Value: strconv.Itoa(sections + direct), Label: "可用指令"},
			{Value: scene, Label: "当前场景"},
		},
		Usage: []string{
			"发送 #鸢尾花帮助 / #鹿管帮助 / #群管帮助 查看分组明细",
			"游艺与工具扩展见 #游艺帮助 / #工具帮助",
			"引用帮助卡片发送 #查看原图 获取背景原图",
			"默认离线运行：不访问在线图源、GPT 或外部服务",
		},
	}
}

// RenderCard renders the main help card for the control plane without sending
// anything. It reuses the exact main-menu model, the per-account image cache
// and the shared render flights; only an actual cache miss reaches the renderer.
func (p *helpPlugin) RenderCard(ctx context.Context, c *sdk.Context) (HelpCardResult, error) {
	started := time.Now()
	if c == nil || c.Event == nil {
		return HelpCardResult{Text: helpEmptyText, Reason: "缺少渲染上下文"}, errors.New("help card context is missing")
	}
	data := p.mainCardData(ctx, c)
	if c.Render == nil {
		reason := "渲染服务未配置"
		return HelpCardResult{Text: helpText(data, reason), Reason: reason, Elapsed: time.Since(started)}, nil
	}
	html, err := p.card.Render(data)
	if err != nil {
		reason := "帮助卡片模板生成失败"
		return HelpCardResult{Text: helpText(data, reason), Reason: reason, Elapsed: time.Since(started)}, nil
	}
	options := helpRenderOptions(data)
	key := helpImageKey(html, options)
	if cached, ok := p.images.get(key); ok {
		return HelpCardResult{Image: cached, Text: helpText(data, ""), Cached: true, Elapsed: time.Since(started)}, nil
	}
	image, reason, err := p.renderPage(ctx, c, key, html, options)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			reason = "帮助卡片渲染超时"
			return HelpCardResult{Text: helpText(data, reason), Reason: reason, Elapsed: time.Since(started)}, nil
		}
		return HelpCardResult{Text: helpText(data, ""), Elapsed: time.Since(started)}, err
	}
	if len(image) == 0 {
		if reason == "" {
			reason = "帮助卡片渲染服务未返回图片"
		}
		return HelpCardResult{Text: helpText(data, reason), Reason: reason, Elapsed: time.Since(started)}, nil
	}
	return HelpCardResult{Image: image, Text: helpText(data, ""), Elapsed: time.Since(started)}, nil
}

func (p *helpPlugin) handle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return p.handleLogier(ctx, c)
}

func (p *helpPlugin) handleLogier(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return p.handleScope(ctx, c, helpScopeLogier)
}

func (p *helpPlugin) handleDeer(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return p.handleScope(ctx, c, helpScopeDeer)
}

func (p *helpPlugin) handleNotice(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return p.handleScope(ctx, c, helpScopeNotice)
}

func (p *helpPlugin) handleGames(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return p.handleScope(ctx, c, helpScopeGames)
}

func (p *helpPlugin) handleTools(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return p.handleScope(ctx, c, helpScopeTools)
}

func (p *helpPlugin) handleScope(ctx context.Context, c *sdk.Context, scope helpScope) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !helpEnabled(c.Config) {
		return sdk.Next, nil
	}
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(helpEventText(c.Event)) {
		return sdk.Next, nil
	}
	catalog, notice := p.catalogForEvent(c)
	pages := helpCardPages(c, p.scopedCatalog(catalog, scope), p.active)
	p.applyCoverURIs(ctx, c.Config, pages)
	title, subtitle, footerIndex := "", "", ""
	switch scope {
	case helpScopeDeer:
		title, subtitle, footerIndex = "鹿管帮助", "鹿与互助目录", "DEER DIRECTORY · 鹿管索引"
	case helpScopeNotice:
		title, subtitle, footerIndex = "群管帮助", "群事件目录", "NOTICE DIRECTORY · 群管索引"
	case helpScopeGames:
		title, subtitle, footerIndex = "游艺帮助", "群聊游艺目录", "GAMES DIRECTORY · 游艺索引"
	case helpScopeTools:
		title, subtitle, footerIndex = "工具帮助", "实用扩展目录", "TOOLS DIRECTORY · 工具索引"
	default:
		title, subtitle, footerIndex = "鸢尾花帮助", "日常玩法目录", "LOGIER DIRECTORY · 鸢尾花索引"
	}
	heroURI := p.hero.dataURI(ctx, helpAccountID(c), helpGroupID(c))
	for index := range pages {
		pages[index].HeroURI = heroURI
		pages[index].Title = title
		pages[index].Subtitle = subtitle
		pages[index].BackHint = helpMainReturnText
		pages[index].Notice = notice
		pages[index].FooterIndex = footerIndex
	}
	fallback := func(reason string) (sdk.Result, error) {
		return p.replyText(ctx, c, helpText(helpFullCardData(pages), reason))
	}
	return p.renderPages(ctx, c, pages, fallback)
}

// catalogForEvent chooses the account-scoped copy without mutating shared
// catalog state. The main and subordinate directories therefore see identical
// material facts while each applies its own scope filter.
func (p *helpPlugin) catalogForEvent(c *sdk.Context) ([]HelpGroup, string) {
	hasMaterial := p.defaultMaterial
	accountScoped := false
	if p.materialFor != nil {
		hasMaterial = p.materialFor(helpAccountID(c))
		accountScoped = true
	}
	catalog := p.catalog
	notice := helpNoticeText
	switch {
	case hasMaterial:
		notice = helpNoticeLibraryText
		if p.libraryCatalog != nil {
			catalog = p.libraryCatalog
		}
	case accountScoped:
		notice = helpNoticeAccountNoMaterialText
		if p.noMaterialCatalog != nil {
			catalog = p.noMaterialCatalog
		}
	}
	return catalog, notice
}

// scopedCatalog partitions the built-in table without changing plugin IDs or
// availability. An injected catalog remains the logier stress/performance
// fixture, so existing pagination and in-flight tests keep their meaning.
func (p *helpPlugin) scopedCatalog(catalog []HelpGroup, scope helpScope) []HelpGroup {
	if p.customCatalog {
		if scope == helpScopeLogier {
			return catalog
		}
		return nil
	}
	order := []string{"今日系列", "塔罗", "表情包"}
	switch scope {
	case helpScopeDeer:
		order = []string{"鹿"}
	case helpScopeNotice:
		order = []string{"进退群通知"}
	case helpScopeGames:
		order = []string{"群聊游艺"}
	case helpScopeTools:
		order = []string{"实用扩展"}
	}
	byName := make(map[string]helpGroup, len(catalog))
	for _, group := range catalog {
		byName[group.Name] = group
	}
	groups := make([]helpGroup, 0, len(order))
	for _, name := range order {
		if group, ok := byName[name]; ok {
			groups = append(groups, group)
		}
	}
	return groups
}

func helpVisibleItemCount(groups []helpGroup) int {
	count := 0
	for _, group := range groups {
		count += len(group.Items)
	}
	return count
}

// helpDirectEntries lists the shipped plugins that are not part of the three
// grouped directories. The plugin ID is a plain string: this slice must not
// import another plugin package, and every row is gated by the same live
// availability provider as the catalogue, so a dormant plugin disappears.
var helpDirectEntries = []struct {
	PluginID   string
	Name       string
	Command    string
	Desc       string
	CountLabel string
	Icon       int
}{
	{"rconsole", "R插件", "#R帮助", "B站、抖音、小红书、小黑盒、米游社解析与网易云点歌", "解析与点歌", 4},
	{"memes.core", "土块表情", "#土块表情列表", "表情模板索引、分组与触发词查询", "表情索引", 2},
	{"miao.profile", "喵喵面板", "#面板帮助", "角色面板、伤害、圣遗物评分、#更新面板与 UID 管理", "面板查询", 7},
	{"stats", "指令排行", "#指令排行", "群内触发排行与主人全局指令统计", "触发统计", 68},
	{"webpage", "网页预览", "发送网页链接", "网页与 GitHub 链接预览", "链接预览", 14},
	{"speech", "水群统计", "#水群帮助", "群聊发言排行、个人跨群报告、全局统计与分级成就", "排行成就", 68},
}

func (p *helpPlugin) mainEntries(ctx context.Context, c *sdk.Context, catalog []HelpGroup) []helpMainEntry {
	definitions := []struct {
		scope         helpScope
		name, command string
		desc          string
		iconURI       string
		icon          int
	}{
		{helpScopeLogier, "鸢尾花", "#鸢尾花帮助", "运势、签到、算卦、塔罗、表情包、早安晚安、老婆与CP", helpLogierIconDataURI, 0},
		{helpScopeDeer, "鹿管", "#鹿管帮助", "鹿、鹿榜、鹿友与帮鹿", helpDeerIconDataURI, 0},
		{helpScopeNotice, "群管", "#群管帮助", "迎新与退群通知", helpNoticeIconDataURI, 0},
	}
	entries := make([]helpMainEntry, 0, len(definitions)+len(helpDirectEntries)+2)
	for _, definition := range definitions {
		visible := filterHelpGroups(p.scopedCatalog(catalog, definition.scope), c, p.active)
		entries = append(entries, helpMainEntry{
			Name: definition.name, Command: definition.command, Desc: definition.desc,
			CountLabel: fmt.Sprintf("%d 条", helpVisibleItemCount(visible)),
			IconURI:    template.URL(definition.iconURI),
			Icon:       definition.icon,
			Scope:      definition.scope,
		})
	}
	// Extension directories only appear while at least one extension in the
	// group is running and enabled for this account/group. A build with only
	// the built-in set keeps the original nine-row 923 px main menu.
	for _, definition := range []struct {
		scope         helpScope
		name, command string
		desc          string
		iconURI       string
		icon          int
	}{
		{helpScopeGames, "游艺", "#游艺帮助", "五子棋、猜成语、小游戏、面包、节奏签与派对", helpGamesIconDataURI, 7},
		{helpScopeTools, "工具", "#工具帮助", "个人提醒、文字工具、番剧日历与主人手账", helpToolsIconDataURI, 14},
	} {
		visible := filterHelpGroups(p.scopedCatalog(catalog, definition.scope), c, p.active)
		if len(visible) == 0 {
			continue
		}
		entries = append(entries, helpMainEntry{
			Name: definition.name, Command: definition.command, Desc: definition.desc,
			CountLabel: fmt.Sprintf("%d 条", helpVisibleItemCount(visible)),
			IconURI:    template.URL(definition.iconURI),
			Icon:       definition.icon,
			Scope:      definition.scope,
		})
	}
	accountID, groupID := helpScopeIDs(c)
	overrides := map[string]string(nil)
	if c != nil {
		overrides = helpCoverOverrides(c.Config)
	}
	for _, direct := range helpDirectEntries {
		if p.active == nil || !p.active.Active(direct.PluginID, accountID, groupID) {
			continue
		}
		entries = append(entries, helpMainEntry{
			Name: direct.Name, Command: direct.Command, Desc: direct.Desc,
			CountLabel: direct.CountLabel, Icon: direct.Icon, Direct: true,
			PluginID: direct.PluginID, IconURI: p.coverURI(ctx, direct.PluginID, overrides),
		})
	}
	return entries
}

func helpMainCardHeight(entries int) int {
	return helpMainFixedHeight + entries*helpMainRowHeight
}

func helpEventText(evt *sdk.Event) string {
	if evt == nil {
		return ""
	}
	var text strings.Builder
	for _, segment := range evt.Message {
		if segment.Type == "text" {
			if value, ok := segment.Data["text"].(string); ok {
				text.WriteString(value)
			}
		}
	}
	return text.String()
}

func helpRenderOptions(data helpCardData) sdk.RenderOptions {
	return sdk.RenderOptions{
		Width:             pluginkit.PosterGlassWidth,
		Height:            data.Height,
		DeviceScaleFactor: 2,
		WaitUntil:         sdk.WaitDocumentStable,
		WaitSelector:      "#ready",
		OmitBackground:    true,
	}
}

func (p *helpPlugin) renderPages(ctx context.Context, c *sdk.Context, pages []helpCardData, fallback func(string) (sdk.Result, error)) (sdk.Result, error) {
	if c.Render == nil {
		return fallback("")
	}
	// Render every page before sending the first one: a failure on page two
	// must fall back to a complete text menu instead of leaving a partial menu
	// already delivered.
	images := make([][]byte, 0, len(pages))
	for _, data := range pages {
		html, err := p.card.Render(data)
		if err != nil {
			return fallback(err.Error())
		}
		options := helpRenderOptions(data)
		key := helpImageKey(html, options)
		if cached, ok := p.images.get(key); ok {
			images = append(images, cached)
			continue
		}
		image, reason, err := p.renderPage(ctx, c, key, html, options)
		if err != nil {
			return sdk.Stop, err
		}
		if image == nil {
			return fallback(reason)
		}
		images = append(images, image)
	}
	for index, image := range images {
		segments := []sdk.Segment{sdk.ImagePNG(image)}
		if index == 0 {
			segments = helpReplySegments(c.Event, sdk.ImagePNG(image))
		}
		result, err := c.Reply(ctx, segments...)
		if err != nil {
			return sdk.Stop, err
		}
		if result.MessageID != 0 {
			original, originalMIME := p.hero.original(pages[index].HeroURI)
			storeCardOrigin(ctx, c, "help", result.MessageID, CardPoster{
				URL: template.URL(pages[index].HeroURI), Original: original, OriginalMIME: originalMIME,
			})
		}
	}
	return sdk.Stop, nil
}

func (p *helpPlugin) replyText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	_, err := c.Reply(ctx, helpReplySegments(c.Event, sdk.Text(text))...)
	return sdk.Stop, err
}

// renderPage joins the in-flight render for one finished page, or becomes its
// leader. The surrounding event context only controls how long this waiter
// stays interested; the render itself runs on the plugin-scoped context so
// another request canceling cannot invalidate an active waiter's result.
// Return conventions: (nil, text, nil) is a render failure with a readable
// reason for the per-event full text fallback, while a non-nil error means
// cancellation or a stopped generation and no reply should be sent.
func (p *helpPlugin) renderPage(ctx context.Context, c *sdk.Context, key, html string, options sdk.RenderOptions) ([]byte, string, error) {
	flightKey := helpRenderFlightKey(helpAccountID(c), key)
	flight, leader, admitted := p.flows.join(flightKey)
	if !admitted {
		return nil, "", errHelpRenderFlowsClosed
	}
	defer p.flows.leave(flight)
	if leader {
		// The page may have landed in the cache between the caller's first
		// lookup and join; reuse it instead of starting a redundant render.
		if cached, ok := p.images.get(key); ok {
			p.flows.finish(flightKey, flight, cached, "", nil, nil)
		} else {
			renderer := c.Render
			if !p.flows.start(flight, func(renderCtx context.Context) {
				outcome := renderer.RenderWithFallback(renderCtx, sdk.RenderRequest{HTML: html, Options: options})
				if outcome.Image == nil {
					p.flows.finish(flightKey, flight, nil, outcome.Text, nil, nil)
					return
				}
				p.flows.finish(flightKey, flight, outcome.Image.Data, "", nil, func(data []byte) {
					p.images.add(key, data)
				})
			}) {
				p.flows.finish(flightKey, flight, nil, "", errHelpRenderFlowsClosed, nil)
			}
		}
	}
	select {
	case <-flight.done:
		if !p.flows.usable(flight) {
			return nil, "", errHelpRenderFlowsClosed
		}
		return flight.image, flight.text, flight.err
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
}

func helpReplySegments(evt *sdk.Event, content sdk.Segment) []sdk.Segment {
	if evt != nil && evt.GroupID > 0 && evt.UserID > 0 {
		return []sdk.Segment{sdk.At(evt.UserID), content}
	}
	return []sdk.Segment{content}
}

func helpEnabled(view sdk.ConfigView) bool {
	if view == nil {
		return true
	}
	raw, ok := view.Get("enabled")
	if !ok {
		return true
	}
	var enabled bool
	if err := json.Unmarshal(raw, &enabled); err != nil {
		return true
	}
	return enabled
}
