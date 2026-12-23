package pixiv

// help_card.go renders #pixiv帮助 as the shared 760 px crystal-glass command
// help poster (pluginkit.PosterCommandHelpHTML). The original plain helpText
// stays the single fallback for every missing-renderer or render failure.

import (
	"context"
	"html/template"
	"math"
	"strconv"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	helpCardTitle         = "Pixiv 解析"
	helpCardSubtitle      = "PIXIV MENU · 插画 / 小说 / 排行榜"
	helpCardFooter        = "OTONASHI · 音无"
	helpCardFooterIndex   = "PIXIV MENU"
	helpCardPageLabel     = "1/1"
	helpCardRenderTimeout = 10 * time.Second

	// Measured on real Chromium at 760 px / DPR 2 for the shared poster chrome:
	// 389 px covers the body and container padding, header, stat strip, footer
	// and a three-line usage strip. Every group heading is 44 px and every
	// command row is 52 px, matching pluginkit.PosterCommandHelpHTML.
	helpCardBaseHeight      = 389
	helpCardGroupHeight     = 44
	helpCardRowHeight       = 52
	helpCardUsageLineHeight = 22
	helpCardWrappedRowLine  = 20
	helpCardBaselineUsage   = 3
	// Approximate text width of the command-row copy area on the 760 px canvas,
	// kept conservatively low so borderline rows get the wrap allowance.
	helpCardRowTextWidth = 600.0
)

var pixivHelpTemplate, pixivHelpTemplateErr = sdk.ParseHTMLTemplate("pixiv.help", pluginkit.PosterCommandHelpHTML)

// BackgroundImageRequest identifies the event asking for the help backdrop.
// Store is the plugin-scoped KVStore so the provider can reuse its cache.
type BackgroundImageRequest struct {
	AccountID int64
	GroupID   int64
	UserID    int64
	Store     sdk.KVStore
}

// BackgroundImage carries the inline card URI and the unscaled bytes kept for
// origin support, mirroring the shared card-background bridge without
// importing internal packages.
type BackgroundImage struct {
	URI          string
	Original     []byte
	OriginalMIME string
}

type helpStat struct {
	Value string
	Label string
}

type helpItem struct {
	Command string
	Desc    string
}

type helpGroup struct {
	Name  string
	Items []helpItem
}

// helpCardData feeds pluginkit.PosterCommandHelpHTML.
type helpCardData struct {
	Title       string
	Subtitle    string
	Version     string
	Footer      string
	FooterIndex string
	PageLabel   string
	HeroURI     string
	Stats       []helpStat
	Groups      []helpGroup
	Usage       []string
	Height      int
}

// PosterCSS returns the shared glass-poster stylesheet as trusted CSS.
func (helpCardData) PosterCSS() template.CSS { return template.CSS(pluginkit.PosterGlassCSS) }

// BackgroundCSS keeps the shared 160° gradient layer and the validated inline
// picture separate; an empty URI keeps the gradient-only backdrop.
func (data helpCardData) BackgroundCSS() template.CSS {
	return pluginkit.PosterBackgroundCSS(data.HeroURI)
}

// estimateTextWidth approximates the rendered width of one line: ASCII uses
// asciiWidth pixels, wide (CJK / full-width) runes use wideWidth pixels.
func estimateTextWidth(text string, asciiWidth, wideWidth float64) float64 {
	width := 0.0
	for _, r := range text {
		if r >= 0x2E80 {
			width += wideWidth
		} else {
			width += asciiWidth
		}
	}
	return width
}

// wrappedLines returns how many extra visual lines one text wraps to at the
// poster's command-row width.
func wrappedLines(text string, asciiWidth, wideWidth float64) int {
	width := estimateTextWidth(text, asciiWidth, wideWidth)
	if width <= helpCardRowTextWidth {
		return 0
	}
	return int(math.Ceil(width/helpCardRowTextWidth)) - 1
}

// helpCardHeight computes the exact full-page viewport height for the shared
// poster: fixed chrome, one heading per group, one row per command, extra
// lines when a usage paragraph exceeds the three-line allowance or a long
// command/desc row wraps on the 760 px canvas.
func helpCardHeight(groups []helpGroup, usage []string) int {
	height := helpCardBaseHeight
	for _, group := range groups {
		height += helpCardGroupHeight
		for _, item := range group.Items {
			height += helpCardRowHeight
			extra := wrappedLines(item.Command, 7.8, 13.0) + wrappedLines(item.Desc, 7.2, 12.0)
			height += extra * helpCardWrappedRowLine
		}
	}
	if extra := len(usage) - helpCardBaselineUsage; extra > 0 {
		height += extra * helpCardUsageLineHeight
	}
	for _, line := range usage {
		height += wrappedLines(line, 7.2, 12.0) * helpCardWrappedRowLine
	}
	return height
}

func helpCardGroups() []helpGroup {
	return []helpGroup{
		{
			Name: "帮助与查询",
			Items: []helpItem{
				{Command: "#pixiv帮助 / #p站帮助", Desc: "查看本帮助卡片"},
				{Command: "#pid <作品ID> / #pixiv <作品ID>", Desc: "按作品 ID 解析 Pixiv 插画或漫画"},
				{Command: "#pnid <小说ID> / #pixiv小说 <小说ID>", Desc: "解析 Pixiv 小说，并在卡片后发送正文节选"},
				{Command: "#pns <系列ID> / #pixiv小说系列 <系列ID>", Desc: "查看小说系列信息与前 10 篇目录"},
			},
		},
		{
			Name: "链接自动解析",
			Items: []helpItem{
				{Command: "pixiv.net/artworks/<作品ID>", Desc: "消息中出现作品链接时自动解析（可用 auto_parse_links 关闭）"},
				{Command: "pixiv.net/novel/show.php?id=<ID> / pixiv.net/novel/series/<ID>", Desc: "小说与小说系列链接自动解析（同样可用 auto_parse_links 关闭）"},
			},
		},
		{
			Name: "排行榜",
			Items: []helpItem{
				{Command: "#pixiv日榜 / #p站日榜", Desc: "查看 Pixiv 插画日榜前 10 名"},
				{Command: "#pixiv周榜 / #p站周榜", Desc: "查看 Pixiv 插画周榜前 10 名"},
				{Command: "#pixiv月榜 / #p站月榜", Desc: "查看 Pixiv 插画月榜前 10 名"},
			},
		},
		{
			Name: "发送与拦截",
			Items: []helpItem{
				{Command: "信息卡片 + 作品图片", Desc: "先发送晶透卡片，再按 max_images 上限逐张发送作品图"},
				{Command: "小说正文节选", Desc: "按 1000 字分段并最多发送 max_novel_segments 段，可用 send_novel_content 关闭"},
				{Command: "R-18 / R-18G 拦截", Desc: "默认拦截限制级作品（插画与小说），可在配置中开启 allow_r18 放行"},
			},
		},
	}
}

func newHelpCardData(heroURI string) helpCardData {
	groups := helpCardGroups()
	usage := []string{
		"多页插画或漫画最多发送 max_images 张图片（默认 3 张，可在控制面配置 1–10）。",
		"小说正文按 1000 字分段，最多发送 max_novel_segments 段（默认 3 段）；send_novel_content 可关闭正文节选。",
		"R-18 / R-18G 作品（插画与小说）默认拦截，确认合规后可在控制面开启 allow_r18。",
		"访问受限或超时时，请在控制面配置 proxy_url 代理与 cookie（Cookie 不会写入日志或回显）。",
	}
	commands := 0
	for _, group := range groups {
		commands += len(group.Items)
	}
	return helpCardData{
		Title:       helpCardTitle,
		Subtitle:    helpCardSubtitle,
		Version:     Version,
		Footer:      helpCardFooter,
		FooterIndex: helpCardFooterIndex,
		PageLabel:   helpCardPageLabel,
		HeroURI:     heroURI,
		Groups:      groups,
		Stats: []helpStat{
			{Value: strconv.Itoa(len(groups)), Label: "当前分组"},
			{Value: strconv.Itoa(commands), Label: "命令行数"},
			{Value: strconv.Itoa(defaultMaxImages), Label: "默认最多图片"},
		},
		Usage:  usage,
		Height: helpCardHeight(groups, usage),
	}
}

// helpBackground resolves the injected illustration provider. A nil provider
// or an empty picture keeps the gradient-only card; the text still renders.
func (p *plugin) helpBackground(ctx context.Context, c *sdk.Context) BackgroundImage {
	if p.helpBackgroundFor == nil || c == nil || c.Event == nil {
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
	image := p.helpBackgroundFor(ctx, BackgroundImageRequest{
		AccountID: accountID, GroupID: groupID, UserID: c.Event.UserID, Store: c.Store,
	})
	if image.URI == "" && len(image.Original) == 0 {
		return BackgroundImage{}
	}
	return image
}

// renderHelp renders #pixiv帮助. Any missing renderer, render failure or
// oversized card falls back to the original plain helpText.
func (p *plugin) renderHelp(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	fallback := func() (sdk.Result, error) { return pluginkit.ReplyText(ctx, c, helpText) }
	hero := p.helpBackground(ctx, c)
	data := newHelpCardData(hero.URI)
	renderer := c.Render
	if renderer == nil {
		renderer = p.renderer
	}
	if renderer == nil || pixivHelpTemplate == nil || pixivHelpTemplateErr != nil {
		return fallback()
	}
	markup, err := pixivHelpTemplate.Render(data)
	if err != nil {
		return fallback()
	}
	renderCtx, cancel := context.WithTimeout(ctx, helpCardRenderTimeout)
	defer cancel()
	outcome := renderer.RenderWithFallback(renderCtx, sdk.RenderRequest{
		HTML: markup,
		Options: sdk.RenderOptions{
			Width:             pluginkit.PosterGlassWidth,
			Height:            data.Height,
			DeviceScaleFactor: 2,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			OmitBackground:    true,
		},
	})
	if outcome.Err != nil || outcome.Image == nil || len(outcome.Image.Data) == 0 || len(outcome.Image.Data) > sdk.MaxRenderImageBytes {
		return fallback()
	}
	segment, err := pluginkit.CompressCardTo(outcome.Image.Data, pluginkit.MaxCardBytes)
	if err != nil {
		return fallback()
	}
	if _, err := c.Reply(ctx, segment); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}
