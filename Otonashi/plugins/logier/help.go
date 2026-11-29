// The help plugin renders an offline, snapshot-driven command menu. It embeds
// the original logier-plugin theme images as data URIs and renders with inline
// CSS through the shared SDK renderer; it never reads the theme from disk or
// requests the public network.
package logier

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"log/slog"
	"math"
	"strings"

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

	helpTitle    = "音无帮助"
	helpSubtitle = "Otonashi · 离线功能菜单"
	helpFooter   = "Otonashi · 音无"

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

	// The help card follows the original logier-plugin three-column layout. A
	// grid row is 24 px of cell padding plus a two-line title (24 px/line) and
	// a two-line description (18 px/line); the estimate below is deliberately
	// rounded up so a deterministic page bound can never be smaller than the
	// rendered card.
	helpPageColumns       = 3
	helpRowPadding        = 24
	helpTitleLineHeight   = 24
	helpDescLineHeight    = 18
	helpRowSlack          = 4
	helpGroupHeaderHeight = 52
	helpPanelMargin       = 20
	// Card chrome: 20 px container top, the 60 px head offset, title/label,
	// the last panel margin, the notice and the brand watermark footer.
	helpCardFixedHeight = 296

	// A page never exceeds six groups, twelve three-column rows or 1500 CSS px.
	// The shipped default menu (five groups, seventeen items, seven rows) stays
	// on one bounded page; the stress catalogue splits before it overflows.
	maxHelpCardHeight = 1500
	maxHelpPageGroups = 6
	maxHelpPageRows   = 12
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

// IllustrationCSS, BackgroundCSS and IconSpriteCSS expose the embedded local
// theme assets as complete CSS url(...) values. A plain data URI is rewritten to
// #ZgotmplZ inside a CSS url() context; html/template.CSS keeps the declaration
// safe while still injecting the local bytes, never a public URL.
func (helpCardData) IllustrationCSS() template.CSS {
	return template.CSS(`url("` + helpMainDataURI + `")`)
}
func (helpCardData) BackgroundCSS() template.CSS {
	return template.CSS(`url("` + helpBackgroundDataURI + `")`)
}
func (helpCardData) IconSpriteCSS() template.CSS {
	return template.CSS(`url("` + helpIconSpriteDataURI + `")`)
}

// Rows lays the items out three per table row, padding the final row with empty
// cells. The original template did the same by counting colCount and filling
// empty <td> cells; doing it in Go keeps the height estimate and the rendered
// table on one layout description.
func (group helpCardGroup) Rows() [][]helpCardItem {
	return helpCardRows(group.Items)
}

func helpCardRows(items []helpCardItem) [][]helpCardItem {
	rows := make([][]helpCardItem, 0, (len(items)+helpPageColumns-1)/helpPageColumns)
	for start := 0; start < len(items); start += helpPageColumns {
		row := make([]helpCardItem, helpPageColumns)
		end := start + helpPageColumns
		if end > len(items) {
			end = len(items)
		}
		copy(row, items[start:end])
		rows = append(rows, row)
	}
	return rows
}

func (item helpCardItem) HasIcon() bool { return item.Icon > 0 }

// IconX/IconY reproduce the original icon.png sprite math: a ten-column sheet,
// 50 CSS px per cell after background-size:500px auto.
func (item helpCardItem) IconX() int {
	if item.Icon <= 0 {
		return 0
	}
	x := (item.Icon - 1) % 10
	return x * 50
}

func (item helpCardItem) IconY() int {
	if item.Icon <= 0 {
		return 0
	}
	x := (item.Icon - 1) % 10
	return ((item.Icon - x - 1) / 10) * 50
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
		Description:  "鸢尾花兼容帮助菜单",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender},
	}
}

// Register installs the legacy command aliases verbatim. The original JS
// regular expression had no case-insensitive flag and exactly one optional #.
func (p *helpPlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{
		ID:          "logier.help.menu",
		Event:       "message",
		Pattern:     `^#?(logier|鸢尾花|yuanweihua|iris|鸢尾|yuanwei)(帮助|help|指令|菜单|命令)$`,
		Description: "查看鸢尾花插件分组帮助（兼容旧指令）",
	}, p.handle)
}

func (p *helpPlugin) Start(ctx context.Context) error {
	p.flows.bind(ctx)
	return nil
}

func (p *helpPlugin) Stop(context.Context) error {
	p.flows.close()
	return nil
}

func (p *helpPlugin) handle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !helpEnabled(c.Config) {
		return sdk.Next, nil
	}
	// The material state, catalogue variant and notice are chosen per event from
	// the event's bot account. Nothing shared is rewritten, so two accounts
	// handled at the same time cannot leak one another's copy. Three states are
	// distinct: the legacy zero-config default, an account table whose current
	// account has no material, and a current account with a library. A non-nil
	// materialFor is authoritative even when the legacy EmojiLibrary flag is
	// true, so an account-mapped deployment never silently falls back to the
	// process-wide answer.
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
	pages := helpCardPages(c, catalog, p.active)
	for index := range pages {
		pages[index].Notice = notice
	}
	fallback := func(reason string) (sdk.Result, error) {
		return p.replyText(ctx, c, helpText(helpFullCardData(pages), reason))
	}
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
			Width:             825,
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
		if _, err := c.Reply(ctx, segments...); err != nil {
			return sdk.Stop, err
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
// pages. A page holds at most six groups, twelve three-column grid rows and a
// card no taller than 1500 CSS px, so every listed item stays inside the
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
// always smaller than the page limits (ten items become four three-column rows).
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
		groupRows := (len(group.Items) + helpPageColumns - 1) / helpPageColumns
		groupHeight := helpGroupCardHeight(group)
		if len(current) > 0 {
			added := helpPanelMargin + groupHeight
			if len(current)+1 > maxHelpPageGroups ||
				rows+groupRows > maxHelpPageRows ||
				helpCardFixedHeight+pageHeight+added > maxHelpCardHeight {
				flush()
			}
		}
		pageHeight += helpPanelMargin + groupHeight
		current = append(current, group)
		rows += groupRows
	}
	flush()
	return pages
}

// helpCardHeight is the deterministic upper bound for a rendered page: fixed
// card chrome, one panel margin and one group estimate per group. Row estimates
// round up to two title and two description lines, so a page can leave spare
// background but the notice and footer never start before the last row ends.
func helpCardHeight(groups []helpCardGroup) int {
	height := helpCardFixedHeight
	for _, group := range groups {
		height += helpPanelMargin + helpGroupHeight(group)
	}
	if height < 620 {
		height = 620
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
	height := helpGroupHeaderHeight
	for _, row := range group.Rows() {
		height += helpRowHeight(row)
	}
	return height
}

// helpRowHeight mirrors the CSS: 12 px top/bottom padding, a two-line-clamped
// 16 px/24 px title and a two-line-clamped 13 px/18 px description. A line
// estimate uses conservative CJK widths (12 title / 15 description characters)
// so a browser fallback font cannot make the real row taller than the bound.
func helpRowHeight(row []helpCardItem) int {
	titleLines, descLines := 0, 0
	for _, item := range row {
		if strings.TrimSpace(item.Title) == "" {
			continue
		}
		if lines := helpTextLines(item.Title, 12, 2); lines > titleLines {
			titleLines = lines
		}
		if lines := helpTextLines(item.Desc, 15, 2); lines > descLines {
			descLines = lines
		}
	}
	if titleLines == 0 {
		return 0
	}
	if descLines == 0 {
		descLines = 1
	}
	return helpRowPadding + helpTitleLineHeight*titleLines + helpDescLineHeight*descLines + helpRowSlack
}

func helpTextLines(text string, perLine, maxLines int) int {
	width := 0.0
	for _, r := range strings.TrimSpace(text) {
		if r <= 0x7f {
			width += 0.55
		} else {
			width += 1
		}
	}
	lines := int(math.Ceil(width / float64(perLine)))
	if lines < 1 {
		lines = 1
	}
	if lines > maxLines {
		lines = maxLines
	}
	return lines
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
	if data.Empty {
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
	notice := data.Notice
	if notice == "" {
		notice = helpNoticeText
	}
	builder.WriteString(notice)
	if strings.TrimSpace(reason) != "" {
		fmt.Fprintf(&builder, "\n渲染提示：%s", truncateHelpRunes(reason, maxHelpDescRunes))
	}
	return builder.String()
}

// helpTemplate follows the original logier-plugin help theme: the local
// character illustration and ice background, a 50 px title with the original
// white shadow, translucent dark group panels, the gold group/command labels,
// the icon.png sprite and a three-column table. The original HTML/CSS came from
// resources/help/index.html + index.css + Helptheme.js; only the data source and
// the embedded local assets differ, so go-render still needs no network access.
const helpTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<style>
{{.BrandCSS}}
*{margin:0;padding:0;box-sizing:border-box}
html{background:#DDE5F8}
body{width:825px;min-height:100vh;font-family:"Microsoft YaHei","PingFang SC","Noto Sans CJK SC",sans-serif;color:#282E4A;
background:#DDE5F8 {{.BackgroundCSS}} center top no-repeat;background-size:cover}
.container{width:825px;height:100vh;min-height:100vh;padding:20px 15px 10px 15px;position:relative;display:flex;flex-direction:column;background:{{.IllustrationCSS}} top left no-repeat;background-size:100% auto;
--brand-title:#616a99;--brand-sub:#7c85b0;--brand-star-filter:none}
.container::after{content:"";position:absolute;left:0;right:0;bottom:0;height:120px;pointer-events:none;z-index:0;
background:linear-gradient(to bottom,rgba(221,229,248,0) 0%,rgba(221,229,248,.9) 62%,#DDE5F8 100%)}
.head-box{margin:60px 0 0 0;padding:10px 20px;border-radius:15px;position:relative;color:#fff}
.head-box .title{font-size:50px;font-weight:800;line-height:1.2;letter-spacing:.02em;
text-shadow:0 0 1px #000,1px 1px 3px rgba(0,0,0,.9)}
.head-box .label{margin-top:4px;font-size:16px;line-height:1.2;
text-shadow:0 0 1px #000,1px 1px 3px rgba(0,0,0,.9)}
.cont-box{margin:20px 0;border-radius:15px;background:rgba(22,28,58,.50);
-webkit-backdrop-filter:blur(3px);backdrop-filter:blur(3px);
box-shadow:0 5px 10px 0 rgba(0,0,0,.15);overflow:hidden;position:relative}
.help-group{background:rgba(22,28,58,.42);color:#CDD6FF;font-size:18px;font-weight:700;
line-height:1.5;padding:15px 15px 10px 20px;word-break:break-all}
.help-table{display:table;width:100%;table-layout:fixed;border-collapse:collapse;color:#EEF1FF;text-align:left}
.help-table .tr{display:table-row}
.help-table .td{display:table-cell;width:33.333%;padding:12px 0 12px 50px;vertical-align:top;
position:relative;box-shadow:inset 0 0 1px 0 rgba(198,206,255,.35)}
.help-table .tr:nth-child(odd){background:rgba(22,28,58,.24)}
.help-table .tr:nth-child(even){background:rgba(22,28,58,.38)}
.help-icon{width:40px;height:40px;display:block;position:absolute;left:6px;top:12px;border-radius:5px;
background:{{.IconSpriteCSS}} 0 0 no-repeat;background-size:500px auto;transform:scale(.85)}
.help-title{display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden;
color:#DCE3FF;font-size:16px;line-height:24px;font-weight:700;word-break:break-all;overflow-wrap:anywhere}
.help-desc{display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden;
margin-top:2px;color:#E4E8FA;font-size:13px;line-height:18px;word-break:break-all;overflow-wrap:anywhere}
.empty-box{padding:60px 20px;text-align:center}
.empty-box .empty{font-size:16px;line-height:1.8;color:#E4E8FA}
.notice{margin:8px 15px 0;font-size:11px;line-height:16px;text-align:center;color:#fff;position:relative;z-index:1;
text-shadow:0 1px 3px #000,0 0 3px #000,0 0 7px rgba(0,0,0,.9);-webkit-text-stroke:.4px rgba(0,0,0,.6);word-break:break-all}
.brand-footer{margin:10px 0 0;margin-top:auto;padding-left:10px;position:relative;z-index:1;text-align:left}
</style>
</head>
<body>
<div class="container{{if .Empty}} empty{{end}}" id="ready">
<div class="head-box">
<div class="title">{{.Title}}</div>
<div class="label">{{.Subtitle}} · v{{.Version}} · {{.PageLabel}}</div>
</div>
{{if .Empty}}<div class="cont-box empty-box"><div class="empty">{{.EmptyText}}</div></div>{{else}}{{range .Groups}}<div class="cont-box">
<div class="help-group">{{.Name}}</div>
<div class="help-table">{{range .Rows}}<div class="tr">{{range .}}{{if .Title}}<div class="td"><span class="help-icon" style="background-position:-{{.IconX}}px -{{.IconY}}px"></span><strong class="help-title">{{.Title}}</strong><span class="help-desc">{{.Desc}}</span></div>{{else}}<div class="td"></div>{{end}}{{end}}</div>{{end}}</div>
</div>{{end}}{{end}}
<div class="notice">{{.Notice}}</div>
<div class="brand-footer">{{.BrandFooter}}</div>
</div>
</body>
</html>`
