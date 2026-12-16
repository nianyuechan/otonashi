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

// helpFeatures is the static copy of the Go slices only. Every entry names the
// plugin whose live running/enabled state gates it. Unmigrated legacy entries
// (weather, scheduled images, saving emoji, ...) are deliberately absent.
// GroupOnly marks an entry whose real handler refuses private chat, so the
// catalogue and the handler cannot advertise different scenes.
var helpFeatures = []helpGroup{
	{
		Name: "今日系列",
		Items: []helpItem{
			{Title: "#今日运势 / #运势", Desc: "抽取今日运势；悔签每天限一次", PluginID: FortunePluginID, Icon: 8},
			{Title: "#签到 / #打卡", Desc: "每日签到，累计好感与群内排名", PluginID: SignPluginID, Icon: 7},
			{Title: "marry / 今日老婆", Desc: "在群里抽取今日老婆（仅群聊）", PluginID: MarryPluginID, Icon: 11, GroupOnly: true},
			{Title: "#算一卦 / #算卦", Desc: "带着问题算一卦；悔卦每天限一次", PluginID: SuanGuaPluginID, Icon: 9},
			{Title: "早上好 / 晚安", Desc: "早安、午安、晚安等离线问候；不调用 GPT", PluginID: HelloPluginID, Icon: 21},
			{Title: "今日CP", Desc: "群里随机抽一位今日CP；同一天保持不变（仅群聊）", PluginID: CPMakerPluginID, Icon: 12, GroupOnly: true},
		},
	},
	{
		Name: "表情包",
		Items: []helpItem{
			{Title: "#表情包 / 分类别名", Desc: "随机发送内置分类；默认构建无真实素材，只返回说明", PluginID: EmojiHubPluginID, Icon: 1},
			{Title: "戳一戳", Desc: "戳机器人时回复离线占位表情；未接入真实 GPT 或图源", PluginID: PluginID, Icon: 2},
			// The entry is listed only when the custom command slice is running,
			// enabled in this scene and has at least one usable command; the app's
			// availability provider answers that from the shared parse.
			{Title: "#图片指令", Desc: "列出可用图片指令；素材仅来自本地图库", PluginID: CustomAPIPluginID, Icon: 83},
		},
	},
	{
		Name: "鹿",
		Items: []helpItem{
			{Title: "鹿 / 补鹿N / 戒鹿N / 看鹿", Desc: "记录每日鹿次数，补录、戒除并查看个人月历", PluginID: "deer.core", Icon: 24},
			{Title: "鹿榜 / 戒鹿榜", Desc: "查看当前群的本月鹿榜", PluginID: "deer.core", Icon: 68, GroupOnly: true},
			{Title: "添加鹿友 / 绝交鹿友 / 我的鹿友", Desc: "管理鹿友授权与名单：B 可帮 A", PluginID: "deer.core", Icon: 78},
			{Title: "帮鹿", Desc: "为已授权鹿友当天 +1；群聊会确认目标在本群", PluginID: "deer.core", Icon: 71},
		},
	},
	{
		Name: "塔罗",
		Items: []helpItem{
			{Title: "#塔罗牌 / #塔罗", Desc: "离线抽一张牌，正逆位与完整静态释义", PluginID: TarotPluginID, Icon: 13},
			{Title: "#占卜", Desc: "无放回抽三张不同牌，分页展示完整释义", PluginID: TarotPluginID, Icon: 14},
			{Title: "#彩虹塔罗牌", Desc: "从 0–21 大阿尔卡那抽一张原创彩色卡", PluginID: TarotPluginID, Icon: 15},
		},
	},
	{
		Name: "进退群通知",
		Items: []helpItem{
			{Title: "新成员入群", Desc: "发送内置欢迎语，At 新成员；每账号/群 30 秒一次", PluginID: WelcomePluginID, Icon: 20, GroupOnly: true},
			{Title: "成员退群", Desc: "发送纯文本退群通知；不查询已退成员，不附头像", PluginID: ExitPluginID, Icon: 22, GroupOnly: true},
		},
	},
	{
		Name: "群聊游艺",
		Items: []helpItem{
			{Title: "#五子棋 / #落子 H8 / #棋盘 / #弃子", Desc: "两人在群里轮流落子，3 分钟未落子自动结束", PluginID: "gomoku", Icon: 7, GroupOnly: true},
			{Title: "#猜成语 / #表情猜成语 / #成语答案", Desc: "看表情抢答四字成语，每轮两分钟", PluginID: "idiom", Icon: 2, GroupOnly: true},
			{Title: "#小游戏帮助 / #猜拳 / #21点 / #给我点颜色看看", Desc: "猜拳、记忆训练、单/多人 21 点与色差找不同", PluginID: "minigames", Icon: 2},
			{Title: "#买面包 / #啃面包 / #面包记录 / #面包排行", Desc: "群里面包领取、食用与排行", PluginID: "bakery", Icon: 7, GroupOnly: true},
			{Title: "#pgr今日人品 / /phi jrrp", Desc: "每日节奏练习分数与一宜一忌", PluginID: "rhythmsign", Icon: 7},
			{Title: "#派对帮助 / #大话骰 / #你说我猜 / #一站到底 / #故事接龙", Desc: "群聊派对：大话骰、你说我猜、一站到底与故事接龙", PluginID: "party", Icon: 7, GroupOnly: true},
			{Title: "520卡池 / 咱俩试试？", Desc: "每年 5 月 20 日开放，按真实权重公示概率并抽取", PluginID: "p520", Icon: 7},
		},
	},
	{
		Name: "实用扩展",
		Items: []helpItem{
			{Title: "#N后提醒 正文 / #我的提醒 / #取消提醒", Desc: "在当前会话设置、查看或取消定时提醒", PluginID: "reminder", Icon: 68},
			{Title: "#进制转换 / #URL编码 / #Unicode编码 / #文字工具", Desc: "进制转换与 URL、Unicode、ASCII、HEX 离线编解码", PluginID: "texttools", Icon: 14},
			{Title: "#今日番剧 / #番剧", Desc: "查看今天的放送安排与评分", PluginID: "anime", Icon: 4},
			{Title: "#md <正文>", Desc: "主人专用：离线排版标题、列表和引用", PluginID: "notecard", Icon: 14, MasterOnly: true},
		},
	},
}

type helpCardData struct {
	Title       string
	Subtitle    string
	Notice      string
	Footer      string
	Version     string
	PageLabel   string
	EmptyText   string
	BackHint    string
	HeroURI     string
	FooterIndex string
	Main        bool
	Entries     []helpMainEntry
	Groups      []helpCardGroup
	Stats       []helpCardStat
	Usage       []string
	Empty       bool
	Height      int
}

// helpCardStat is one pink glass tile under the header.
type helpCardStat struct {
	Value string
	Label string
}

type helpCardGroup struct {
	Name  string
	Items []helpCardItem
}

type helpCardItem struct {
	Title    string
	Desc     string
	Icon     int
	IconURI  template.URL
	PluginID string
}

// BackgroundCSS and IconSpriteCSS expose local bytes as complete CSS url(...)
// values without allowing a public network subresource.
func (data helpCardData) BackgroundCSS() template.CSS {
	uri := data.HeroURI
	if uri == "" {
		uri = helpMainDataURI
	}
	return template.CSS(`url("` + uri + `")`)
}
func (helpCardData) IconSpriteCSS() template.CSS {
	return template.CSS(`url("` + helpIconSpriteDataURI + `")`)
}

// PosterCSS is the shared glass-poster stylesheet; the help card only adds its
// backdrop picture layer, usage paragraphs and empty state.
func (helpCardData) PosterCSS() template.CSS { return template.CSS(pluginkit.PosterGlassCSS) }

func (item helpCardItem) HasIcon() bool { return item.Icon > 0 }

// IconX/IconY reproduce the original ten-column sprite with each cell scaled
// to 32 CSS px and the sheet background scaled to 320 px.
func (item helpCardItem) IconX() int { return helpIconX(item.Icon) }

func (item helpCardItem) IconY() int { return helpIconY(item.Icon) }

func helpIconX(icon int) int {
	if icon <= 0 {
		return 0
	}
	return ((icon - 1) % 10) * 32
}

func helpIconY(icon int) int {
	if icon <= 0 {
		return 0
	}
	x := (icon - 1) % 10
	return ((icon - x - 1) / 10) * 32
}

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

// copyHelpGroups returns a deep-enough copy of a catalogue: group and item
// slices are new, but the immutable string fields are shared. The source table
// is never mutated, so one process can build every variant.
func copyHelpGroups(source []HelpGroup) []HelpGroup {
	groups := make([]HelpGroup, len(source))
	for index, group := range source {
		items := make([]helpItem, len(group.Items))
		copy(items, group.Items)
		groups[index] = helpGroup{Name: group.Name, Items: items}
	}
	return groups
}

// helpFeaturesWithLibrary returns a copy of the default catalogue whose emoji
// descriptions describe the loaded library instead of the no-material default.
// The source table is never mutated, so one process can build both variants.
func helpFeaturesWithLibrary() []HelpGroup {
	groups := copyHelpGroups(helpFeatures)
	for groupIndex := range groups {
		for itemIndex := range groups[groupIndex].Items {
			switch groups[groupIndex].Items[itemIndex].PluginID {
			case EmojiHubPluginID:
				groups[groupIndex].Items[itemIndex].Desc = "随机发送本地图库分类；缺素材时明确说明"
			case PluginID:
				groups[groupIndex].Items[itemIndex].Desc = "从本地图库取表情；缺素材时回退文字"
			}
		}
	}
	return groups
}

// helpFeaturesWithoutAccountMaterial returns a copy of the default catalogue for
// an account-mapped deployment whose current account has no material. The emoji
// entries describe that account's text-only behavior: no placeholder image is
// sent and the whole build is not claimed to be material-free.
func helpFeaturesWithoutAccountMaterial() []HelpGroup {
	groups := copyHelpGroups(helpFeatures)
	for groupIndex := range groups {
		for itemIndex := range groups[groupIndex].Items {
			switch groups[groupIndex].Items[itemIndex].PluginID {
			case EmojiHubPluginID:
				groups[groupIndex].Items[itemIndex].Desc = "当前账号没有可用素材；命令只返回文字说明"
			case PluginID:
				groups[groupIndex].Items[itemIndex].Desc = "当前账号没有可用素材；戳一戳只回复文字说明"
			}
		}
	}
	return groups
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

// helpCardPages builds the visible catalog and splits it into bounded card
// pages. A page holds at most six groups, seventeen single-column command rows
// and a card no taller than 1500 CSS px, so every listed item stays inside the
// screenshot instead of overlapping the notice or being clipped. Groups are
// never split.
func helpCardPages(c *sdk.Context, catalog []HelpGroup, active HelpAvailability) []helpCardData {
	groups := filterHelpGroups(catalog, c, active)
	if len(groups) == 0 {
		return []helpCardData{{
			Title: helpTitle, Subtitle: helpSubtitle, Notice: helpNoticeText,
			Footer: helpFooter, Version: HelpVersion, PageLabel: helpVersionLabel(1, 1),
			EmptyText: helpEmptyText, Empty: true, Height: helpEmptyCardHeight,
			FooterIndex: "LOGIER DIRECTORY · 鸢尾花索引",
			Stats: []helpCardStat{
				{Value: "0", Label: "当前分组"},
				{Value: "0", Label: "可用指令"},
				{Value: helpVersionLabel(1, 1), Label: "页码"},
			},
		}}
	}
	split := paginateHelpGroups(groups)
	pages := make([]helpCardData, 0, len(split))
	for index, groupPage := range split {
		cardGroups := make([]helpCardGroup, 0, len(groupPage))
		items := 0
		for _, group := range groupPage {
			cardItems := make([]helpCardItem, 0, len(group.Items))
			for _, item := range group.Items {
				cardItems = append(cardItems, helpCardItem{
					Title:    truncateHelpRunes(item.Title, maxHelpTitleRunes),
					Desc:     truncateHelpRunes(item.Desc, maxHelpDescRunes),
					Icon:     item.Icon,
					PluginID: item.PluginID,
				})
			}
			items += len(cardItems)
			cardGroups = append(cardGroups, helpCardGroup{
				Name:  truncateHelpRunes(group.Name, maxHelpGroupRunes),
				Items: cardItems,
			})
		}
		pageLabel := helpVersionLabel(index+1, len(split))
		pages = append(pages, helpCardData{
			Title: helpTitle, Subtitle: helpSubtitle, Notice: helpNoticeText,
			Footer: helpFooter, Version: HelpVersion,
			PageLabel: pageLabel, FooterIndex: "LOGIER DIRECTORY · 鸢尾花索引",
			EmptyText: helpEmptyText,
			Groups:    cardGroups, Height: helpCardHeight(cardGroups),
			Stats: []helpCardStat{
				{Value: strconv.Itoa(len(cardGroups)), Label: "当前分组"},
				{Value: strconv.Itoa(items), Label: "可用指令"},
				{Value: pageLabel, Label: "页码"},
			},
		})
	}
	return pages
}

// paginateHelpGroups splits groups greedily under the page limits. The
// incremental height estimate is the same function used for the actual card, so
// the bound is enforced rather than guessed after rendering. A single group is
// always smaller than the page limits (ten items occupy ten fixed-height rows).
func paginateHelpGroups(groups []helpGroup) [][]helpGroup {
	pages := make([][]helpGroup, 0, len(groups))
	current := make([]helpGroup, 0, maxHelpPageGroups)
	rows := 0
	pageHeight := 0
	flush := func() {
		if len(current) == 0 {
			return
		}
		pages = append(pages, current)
		current = make([]helpGroup, 0, maxHelpPageGroups)
		rows = 0
		pageHeight = 0
	}
	for _, group := range groups {
		groupRows := len(group.Items)
		groupHeight := helpGroupCardHeight(group)
		added := groupHeight
		if len(current) > 0 {
			added += helpPanelMargin
			if len(current)+1 > maxHelpPageGroups ||
				rows+groupRows > maxHelpPageRows ||
				helpCardRenderFixedHeight+pageHeight+added > maxHelpCardHeight {
				flush()
				added = groupHeight
			}
		}
		pageHeight += added
		current = append(current, group)
		rows += groupRows
	}
	flush()
	return pages
}

// helpCardHeight mirrors the CSS structure: poster chrome, one chapter heading
// and one 52 px row per item, plus gaps only between groups. The footer uses any
// remaining flex space, and small menus shrink to the 375 px content floor.
func helpCardHeight(groups []helpCardGroup) int {
	height := helpCardRenderFixedHeight
	for index, group := range groups {
		if index > 0 {
			height += helpPanelMargin
		}
		height += helpGroupHeight(group)
	}
	if height < minHelpCardHeight {
		height = minHelpCardHeight
	}
	return height
}

// helpGroupCardHeight estimates a raw catalogue group after the same rune
// truncation the card will apply. Pagination therefore uses the rendered copy.
func helpGroupCardHeight(group helpGroup) int {
	items := make([]helpCardItem, 0, len(group.Items))
	for _, item := range group.Items {
		items = append(items, helpCardItem{
			Title: truncateHelpRunes(item.Title, maxHelpTitleRunes),
			Desc:  truncateHelpRunes(item.Desc, maxHelpDescRunes),
			Icon:  item.Icon,
		})
	}
	return helpGroupHeight(helpCardGroup{Items: items})
}

func helpGroupHeight(group helpCardGroup) int {
	return helpGroupHeaderHeight + len(group.Items)*helpCommandRowHeight
}

func helpVersionLabel(page, pages int) string {
	return fmt.Sprintf("%d/%d", page, pages)
}

// helpFullCardData merges every page back into one catalogue for the text
// fallback, which has no layout bounds and must list every visible entry.
func helpFullCardData(pages []helpCardData) helpCardData {
	if len(pages) == 0 {
		return helpCardData{
			Title: helpTitle, Subtitle: helpSubtitle, Notice: helpNoticeText,
			Footer: helpFooter, Version: HelpVersion, PageLabel: helpVersionLabel(1, 1),
			EmptyText: helpEmptyText, Empty: true,
		}
	}
	all := pages[0]
	all.Groups = nil
	for _, page := range pages {
		all.Groups = append(all.Groups, page.Groups...)
	}
	all.Empty = len(all.Groups) == 0
	all.Height = 0
	all.PageLabel = helpVersionLabel(1, 1)
	return all
}

// helpScopeIDs returns the runtime-preferred account/group pair used by both the
// catalogue filter and the main-directory gating.
func helpScopeIDs(c *sdk.Context) (int64, int64) {
	return helpAccountID(c), helpGroupID(c)
}

// helpGroupID is the same precedence the visibility filter uses: the runtime
// group when present, otherwise the raw event GroupID.
func helpGroupID(c *sdk.Context) int64 {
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

// helpAccountID is the same precedence the visibility filter uses: the runtime
// identity when present, otherwise the raw event SelfID.
func helpAccountID(c *sdk.Context) int64 {
	if c == nil {
		return 0
	}
	if c.Runtime.AccountID > 0 {
		return c.Runtime.AccountID
	}
	if c.Event != nil {
		return c.Event.SelfID
	}
	return 0
}

// filterHelpGroups applies master-only visibility, the current scene (a
// group-only entry is hidden in private chat), and the live availability
// provider. It also caps the output so a future catalog cannot produce an
// unbounded card or text reply.
func filterHelpGroups(groups []helpGroup, c *sdk.Context, active HelpAvailability) []helpGroup {
	accountID, groupID := helpScopeIDs(c)
	filtered := make([]helpGroup, 0, len(groups))
	total := 0
	for _, group := range groups {
		if len(filtered) >= maxHelpGroups || total >= maxHelpItems {
			break
		}
		items := make([]helpItem, 0, len(group.Items))
		for _, item := range group.Items {
			if len(items) >= maxHelpItemsPerRoom || total >= maxHelpItems {
				break
			}
			if item.MasterOnly && (c == nil || !c.Permissions.IsMaster) {
				continue
			}
			if item.GroupOnly && groupID <= 0 {
				continue
			}
			if active == nil || !active.Active(item.PluginID, accountID, groupID) {
				continue
			}
			items = append(items, item)
			total++
		}
		if len(items) > 0 {
			filtered = append(filtered, helpGroup{Name: group.Name, Items: items})
		}
	}
	return filtered
}

func truncateHelpRunes(text string, limit int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= limit {
		return string(runes)
	}
	if limit <= 1 {
		return "…"
	}
	return string(runes[:limit-1]) + "…"
}

func helpText(data helpCardData, reason string) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "【%s】\n%s\n", data.Title, data.Subtitle)
	if data.Main {
		for _, entry := range data.Entries {
			fmt.Fprintf(&builder, "· %s %s —— %s（%s）\n", entry.Name, entry.Command, entry.Desc, entry.CountLabel)
		}
	} else if data.Empty {
		builder.WriteString(helpEmptyText)
		builder.WriteString("\n")
	} else {
		for _, group := range data.Groups {
			fmt.Fprintf(&builder, "\n%s\n", group.Name)
			for _, item := range group.Items {
				fmt.Fprintf(&builder, "· %s —— %s\n", item.Title, item.Desc)
			}
		}
	}
	builder.WriteString("\n")
	if data.BackHint != "" {
		builder.WriteString(data.BackHint)
		builder.WriteString("\n\n")
	}
	notice := data.Notice
	if notice == "" && !data.Main {
		notice = helpNoticeText
	}
	if notice != "" {
		builder.WriteString(notice)
	}
	if strings.TrimSpace(reason) != "" {
		fmt.Fprintf(&builder, "\n渲染提示：%s", truncateHelpRunes(reason, maxHelpDescRunes))
	}
	return builder.String()
}

// helpTemplate is the shared glass-poster menu: a full-bleed illustration under
// a 22 px rounded backdrop, a barely tinted container, a milkier header and stat
// strip, one glass row per entry, a frosted usage strip and a footer that hosts
// the #ready anchor. Command icons stay embedded; filtering and pagination
// budgets are unchanged.
const helpTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<style>
{{.PosterCSS}}
.backdrop{background-image:linear-gradient(160deg,rgba(22,28,64,.14) 0%,rgba(255,255,255,.04) 55%,rgba(22,28,64,.10) 100%),{{.BackgroundCSS}},linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%)}
.usage{margin-top:14px}
.usage p{font-size:12px;line-height:22px;color:#DBE1F5;word-break:break-all}
.usage p.back{color:#C9D0EC}
.usage p.notice{color:#C3CBE6}
.empty{margin-top:14px;padding:34px calc(var(--grid-pad) - 1px);border:1px solid var(--glass-edge);border-radius:12px;background:rgba(15,19,40,.15);backdrop-filter:blur(9px);-webkit-backdrop-filter:blur(9px);text-align:center;font-size:15px;line-height:24px;color:#DBE1F5}
.footer .index{display:inline-flex;align-items:center;gap:8px}
.footer .index b{color:#E6EAFB;font-weight:700;font-variant-numeric:tabular-nums}
</style>
</head>
<body>
<div class="backdrop" aria-hidden="true"></div>
<div class="container">
<div class="header">
<div class="title">{{.Title}}</div>
<div class="subtitle">{{.Subtitle}} · v{{.Version}}</div>
</div>
{{if .Stats}}<div class="stats">{{range .Stats}}<div class="stat"><b>{{.Value}}</b><span>{{.Label}}</span></div>{{end}}</div>{{end}}
{{if .Main}}<div class="section-title">插件入口 · 发送命令查看明细</div><div class="rows">{{range .Entries}}<div class="row main-row">{{if .IconURI}}<img class="icon-img" src="{{.IconURI}}" alt="">{{else}}<span class="icon" style="background-image:{{$.IconSpriteCSS}};background-position:-{{.IconX}}px -{{.IconY}}px"></span>{{end}}<span class="copy"><span class="head"><strong class="name">{{.Name}}</strong><span class="pill">{{.Command}}</span><span class="meta">{{.CountLabel}}</span></span><span class="desc">{{.Desc}}</span></span></div>{{end}}</div>{{else}}{{if .Empty}}<div class="empty">{{.EmptyText}}</div>{{else}}{{range .Groups}}<div class="section-title">{{.Name}}</div><div class="rows">{{range .Items}}<div class="row command-row">{{if .IconURI}}<img class="icon-img" src="{{.IconURI}}" alt="">{{else}}<span class="icon" style="background-image:{{$.IconSpriteCSS}};background-position:-{{.IconX}}px -{{.IconY}}px"></span>{{end}}<span class="copy"><span class="name">{{.Title}}</span><span class="desc">{{.Desc}}</span></span></div>{{end}}</div>{{end}}{{end}}{{end}}
<div class="usage">{{range .Usage}}<p>{{.}}</p>{{end}}{{if .BackHint}}<p class="back">{{.BackHint}}</p>{{end}}{{if .Notice}}<p class="notice">{{.Notice}}</p>{{end}}</div>
<div class="footer" id="ready"><span>{{.Footer}}</span><span class="index">{{.FooterIndex}}<b>{{.PageLabel}}</b></span></div>
</div>
</body>
</html>`
