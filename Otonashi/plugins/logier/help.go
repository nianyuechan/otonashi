// The help plugin renders a snapshot-driven command menu. Command icons and
// the fallback illustration are embedded as data URIs; optional provider images
// are validated and inlined through the same offline rendering path.
package logier

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"log/slog"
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
	helpFooter         = "Otonashi · 音无"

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
	maxHelpTitleRunes   = 24
	maxHelpDescRunes    = 34
	maxHelpGroupRunes   = 20

	// A2 uses one 52 px command row per item. Each group adds a 20 px chapter
	// title and its 10 px gap; later groups are separated by another 12 px.
	helpCommandRowHeight  = 52
	helpGroupHeaderHeight = 30
	helpPanelMargin       = 12
	// helpCardFixedHeight remains the pagination budget so the visual height
	// reduction cannot move commands between pages. The render fixed height is
	// the real poster chrome; shorter menus shrink instead of reserving a banner.
	helpCardFixedHeight       = 415
	helpCardRenderFixedHeight = 274
	minHelpCardHeight         = 375

	// A page never exceeds six groups, seventeen command rows or 1500 CSS px.
	// The shipped default menu (five groups and seventeen items) is exactly
	// 1497 px; the eighteenth item moves the notice group to a second page.
	maxHelpCardHeight = 1500
	maxHelpPageGroups = 6
	maxHelpPageRows   = 17

	// The main card has no notice or command-group heading. Its fixed chrome is
	// 225 px: outer frame, card padding, header, one section title and footer.
	helpMainRowHeight   = 50
	helpMainFixedHeight = 225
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
)

type helpMainEntry struct {
	Name       string
	Command    string
	Desc       string
	CountLabel string
	IconURI    template.URL
}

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
	Main        bool
	Entries     []helpMainEntry
	Groups      []helpCardGroup
	Empty       bool
	Height      int
	BrandCSS    template.CSS
	BrandFooter template.HTML
}

type helpCardGroup struct {
	Name  string
	Items []helpCardItem
}

type helpCardItem struct {
	Title string
	Desc  string
	Icon  int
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

func (item helpCardItem) HasIcon() bool { return item.Icon > 0 }

// IconX/IconY reproduce the original ten-column sprite with each cell scaled
// to 32 CSS px and the sheet background scaled to 320 px.
func (item helpCardItem) IconX() int {
	if item.Icon <= 0 {
		return 0
	}
	x := (item.Icon - 1) % 10
	return x * 32
}

func (item helpCardItem) IconY() int {
	if item.Icon <= 0 {
		return 0
	}
	x := (item.Icon - 1) % 10
	return ((item.Icon - x - 1) / 10) * 32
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
	catalog, _ := p.catalogForEvent(c)
	entries := p.mainEntries(c, catalog)
	data := helpCardData{
		Title: helpTitle, Subtitle: helpMainSubtitle, Version: HelpVersion,
		HeroURI:   p.hero.dataURI(ctx, helpAccountID(c), helpGroupID(c)),
		PageLabel: helpVersionLabel(1, 1), Height: helpMainCardHeight(len(entries)),
		Main: true, Entries: entries,
		BrandCSS: template.CSS(pluginkit.BrandWatermarkCSS), BrandFooter: template.HTML(pluginkit.BrandWatermarkHTML()),
	}
	fallback := func(reason string) (sdk.Result, error) {
		return p.replyText(ctx, c, helpText(data, reason))
	}
	return p.renderPages(ctx, c, []helpCardData{data}, fallback)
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
	title, subtitle := "", ""
	switch scope {
	case helpScopeDeer:
		title, subtitle = "鹿管帮助", "鹿与互助目录"
	case helpScopeNotice:
		title, subtitle = "群管帮助", "群事件目录"
	default:
		title, subtitle = "鸢尾花帮助", "日常玩法目录"
	}
	heroURI := p.hero.dataURI(ctx, helpAccountID(c), helpGroupID(c))
	for index := range pages {
		pages[index].HeroURI = heroURI
		pages[index].Title = title
		pages[index].Subtitle = subtitle
		pages[index].BackHint = helpMainReturnText
		pages[index].Notice = notice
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
	if scope == helpScopeDeer {
		order = []string{"鹿"}
	} else if scope == helpScopeNotice {
		order = []string{"进退群通知"}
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

func (p *helpPlugin) mainEntries(c *sdk.Context, catalog []HelpGroup) []helpMainEntry {
	definitions := []struct {
		scope         helpScope
		name, command string
		desc          string
		iconURI       string
	}{
		{helpScopeLogier, "鸢尾花", "#鸢尾花帮助", "运势、签到、算卦、塔罗、表情包、早安晚安、老婆与CP", helpLogierIconDataURI},
		{helpScopeDeer, "鹿管", "#鹿管帮助", "鹿、鹿榜、鹿友与帮鹿", helpDeerIconDataURI},
		{helpScopeNotice, "群管", "#群管帮助", "迎新与退群通知", helpNoticeIconDataURI},
	}
	entries := make([]helpMainEntry, 0, len(definitions))
	for _, definition := range definitions {
		visible := filterHelpGroups(p.scopedCatalog(catalog, definition.scope), c, p.active)
		entries = append(entries, helpMainEntry{
			Name: definition.name, Command: definition.command, Desc: definition.desc,
			CountLabel: fmt.Sprintf("%d 条", helpVisibleItemCount(visible)),
			IconURI:    template.URL(definition.iconURI),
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
		options := sdk.RenderOptions{
			Width:             700,
			Height:            data.Height,
			DeviceScaleFactor: 2,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
		}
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
		if result.MessageID > 0 {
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
			EmptyText: helpEmptyText, Empty: true, Height: 620,
			BrandCSS: template.CSS(pluginkit.BrandWatermarkCSS), BrandFooter: template.HTML(pluginkit.BrandWatermarkHTML()),
		}}
	}
	split := paginateHelpGroups(groups)
	pages := make([]helpCardData, 0, len(split))
	for index, groupPage := range split {
		cardGroups := make([]helpCardGroup, 0, len(groupPage))
		for _, group := range groupPage {
			items := make([]helpCardItem, 0, len(group.Items))
			for _, item := range group.Items {
				items = append(items, helpCardItem{
					Title: truncateHelpRunes(item.Title, maxHelpTitleRunes),
					Desc:  truncateHelpRunes(item.Desc, maxHelpDescRunes),
					Icon:  item.Icon,
				})
			}
			cardGroups = append(cardGroups, helpCardGroup{
				Name:  truncateHelpRunes(group.Name, maxHelpGroupRunes),
				Items: items,
			})
		}
		pages = append(pages, helpCardData{
			Title: helpTitle, Subtitle: helpSubtitle, Notice: helpNoticeText,
			Footer: helpFooter, Version: HelpVersion,
			PageLabel: helpVersionLabel(index+1, len(split)),
			EmptyText: helpEmptyText,
			Groups:    cardGroups, Height: helpCardHeight(cardGroups),
			BrandCSS: template.CSS(pluginkit.BrandWatermarkCSS), BrandFooter: template.HTML(pluginkit.BrandWatermarkHTML()),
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
				helpCardFixedHeight+pageHeight+added > maxHelpCardHeight {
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
	accountID, groupID := int64(0), int64(0)
	if c != nil && c.Event != nil {
		accountID, groupID = c.Event.SelfID, c.Event.GroupID
	}
	if c != nil {
		if c.Runtime.AccountID > 0 {
			accountID = c.Runtime.AccountID
		}
		if c.Runtime.GroupID > 0 {
			groupID = c.Runtime.GroupID
		}
	}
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

// helpTemplate combines the daily-wife card's midnight frame and left-aligned
// hierarchy with a full-card illustration and an 8px white outer frame. Command
// icons stay embedded; filtering and pagination budgets are unchanged.
const helpTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<style>
{{.BrandCSS}}
*{margin:0;padding:0;box-sizing:border-box}
html{background:#1B1F3B}
body{position:relative;width:700px;min-height:100vh;padding:24px;font-family:"Microsoft YaHei","PingFang SC","Noto Sans CJK SC",sans-serif;background-color:#1B1F3B;background-image:linear-gradient(160deg,rgba(27,31,59,.74) 0%,rgba(38,43,82,.70) 55%,rgba(47,52,100,.68) 100%),{{.BackgroundCSS}};background-size:auto,cover;background-position:center,center;background-repeat:no-repeat;color:#EEF1FF}
body::after{content:"";position:absolute;inset:0;z-index:20;pointer-events:none;box-shadow:inset 0 0 0 8px #FFFFFF}
.container{position:relative;width:100%;min-height:calc(100vh - 48px);display:flex;flex-direction:column;border:1px solid rgba(184,179,251,.42);border-radius:22px;padding:24px;background:radial-gradient(circle at 82% 8%,rgba(235,185,219,.16),transparent 55%);box-shadow:0 18px 40px rgba(0,0,0,.35);overflow:hidden;
--brand-title:#E4E7FF;--brand-sub:rgba(228,231,255,.72);--brand-star-filter:brightness(1.12)}
.container::after{content:"";position:absolute;right:-42px;top:-42px;width:150px;height:150px;border-radius:50%;border:1px solid rgba(235,185,219,.22);pointer-events:none}
.panel{position:relative;z-index:1;flex:1;display:flex;flex-direction:column}
.head-box{height:54px;min-height:54px;margin-bottom:14px;border-bottom:1px solid rgba(184,179,251,.18)}
.head-box .title{font-size:26px;line-height:32px;font-weight:750;letter-spacing:.03em;color:#F6F7FF}
.head-box .label{margin-top:3px;font-size:12px;line-height:17px;color:#B3B8DC;letter-spacing:.04em}
.cont-box{margin-top:12px;flex:0 0 auto}
.head-box + .cont-box{margin-top:0}
.help-group{height:20px;margin-bottom:10px;overflow:hidden;color:#B9AFE0;font-size:13px;line-height:20px;font-weight:700;letter-spacing:.16em;white-space:nowrap;text-overflow:ellipsis}
.help-table{display:grid;grid-template-columns:2px minmax(0,1fr);column-gap:14px}
.group-rule{display:block;width:2px;height:100%;border-radius:2px;background:linear-gradient(180deg,rgba(235,185,219,.65),rgba(235,185,219,.05))}
.group-items{min-width:0}
.help-table .td{display:grid;grid-template-columns:32px minmax(0,1fr);column-gap:12px;align-items:center;width:100%;height:52px;border-bottom:1px solid rgba(184,179,251,.14)}
.help-table .td:last-child{border-bottom:0}
.help-icon{width:32px;height:32px;display:block;border-radius:7px;background:{{.IconSpriteCSS}} 0 0 no-repeat;background-size:320px auto;box-shadow:0 1px 2px rgba(0,0,0,.24)}
.plugin-icon{background:rgba(255,255,255,.92);object-fit:contain}
.help-title{display:block;overflow:hidden;color:#F3E9FF;font-size:14px;line-height:18px;font-weight:700;white-space:nowrap;text-overflow:ellipsis}
.help-desc{display:block;overflow:hidden;margin-top:1px;color:#B3B8DC;font-size:12px;line-height:16px;font-weight:400;white-space:nowrap;text-overflow:ellipsis}
.main-section-title{height:20px;margin-bottom:10px;color:#B9AFE0;font-size:13px;line-height:20px;font-weight:700;letter-spacing:.16em}
.main-entries{display:flex;flex-direction:column}
.container.main .head-box{height:50px;min-height:50px;margin-bottom:10px}
.container.main .brand-footer{height:37px;min-height:37px}
.plugin-entry{display:grid;grid-template-columns:32px minmax(0,1fr);column-gap:12px;align-items:center;width:100%;height:50px;border-bottom:1px solid rgba(184,179,251,.14)}
.plugin-entry:last-child{border-bottom:0}
.plugin-copy{display:block;min-width:0}
.plugin-heading{display:flex;align-items:center;justify-content:space-between;gap:12px;min-width:0}
.plugin-bottom{display:flex;align-items:baseline;justify-content:space-between;gap:12px;min-width:0;margin-top:2px}
.plugin-name{color:#F3E9FF;font-size:14px;line-height:18px;font-weight:700;white-space:nowrap}
.plugin-command{display:inline-flex;align-items:center;justify-content:center;flex:0 0 auto;padding:2px 8px;border-radius:999px;background:rgba(235,185,219,.14);border:1px solid rgba(235,185,219,.32);color:#FFE3F3;font-size:11px;line-height:16px;font-weight:700;white-space:nowrap}
.plugin-desc{display:block;overflow:hidden;min-width:0;color:#B3B8DC;font-size:12px;line-height:16px;white-space:nowrap;text-overflow:ellipsis}
.plugin-count{flex:0 0 auto;color:#9AA1C6;font-size:11px;line-height:16px;font-weight:600;white-space:nowrap;text-align:right}
.back-hint{margin-left:auto;margin-right:14px;padding-bottom:3px;color:#9AA1C6;font-size:11px;line-height:16px;white-space:nowrap}
.empty-box{height:205px;min-height:205px;display:flex;align-items:center;justify-content:center;padding:20px;text-align:center}
.empty-box .empty{font-size:16px;line-height:1.8;color:#B3B8DC}
.notice{margin:14px 0 0;padding-top:13px;border-top:1px solid rgba(184,179,251,.18);color:#9AA1C6;font-size:11px;line-height:17px;text-align:left;word-break:break-all}
.brand-footer{margin-top:auto;padding-top:8px;height:46px;min-height:46px;display:flex;align-items:flex-end;justify-content:space-between;position:relative;text-align:left}
.brand-footer .brand-star{width:28px;height:28px;flex-basis:28px}
.page-label{padding-bottom:3px;color:#9AA1C6;font-size:12px;line-height:18px;font-weight:700;font-variant-numeric:tabular-nums;letter-spacing:.08em}
</style>
</head>
<body>
<div class="container{{if .Main}} main{{end}}{{if .Empty}} empty{{end}}" id="ready">
<div class="panel">
<div class="head-box">
<div class="title">{{.Title}}</div>
<div class="label">{{.Subtitle}} · v{{.Version}}</div>
</div>
{{if .Main}}<div class="main-section-title">插件入口</div><div class="main-entries">{{range .Entries}}<div class="plugin-entry"><img class="help-icon plugin-icon" src="{{.IconURI}}" alt=""><span class="plugin-copy"><span class="plugin-heading"><strong class="plugin-name">{{.Name}}</strong><span class="plugin-command">{{.Command}}</span></span><span class="plugin-bottom"><span class="plugin-desc">{{.Desc}}</span><span class="plugin-count">{{.CountLabel}}</span></span></span></div>{{end}}</div>{{else}}{{if .Empty}}<div class="empty-box"><div class="empty">{{.EmptyText}}</div></div>{{else}}{{range .Groups}}<div class="cont-box">
<div class="help-group">{{.Name}}</div>
<div class="help-table"><span class="group-rule"></span><div class="group-items">{{range .Items}}<div class="td"><span class="help-icon" style="background-position:-{{.IconX}}px -{{.IconY}}px"></span><span class="command-copy"><strong class="help-title">{{.Title}}</strong><span class="help-desc">{{.Desc}}</span></span></div>{{end}}</div></div>
</div>{{end}}{{end}}{{end}}
{{if .Notice}}<div class="notice">{{.Notice}}</div>{{end}}
<div class="brand-footer">{{.BrandFooter}}{{if .BackHint}}<span class="back-hint">{{.BackHint}}</span>{{end}}<span class="page-label">{{.PageLabel}}</span></div>
</div>
</div>
</body>
</html>`
