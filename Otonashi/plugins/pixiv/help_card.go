package pixiv

// help_card.go renders #pixiv帮助 as the shared 760 px crystal-glass command
// help poster (pluginkit.PosterCommandHelpHTML). The original plain helpText
// stays the single fallback for every missing-renderer or render failure.

import (
	"context"
	"html/template"
	"strconv"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	helpCardTitle         = "Pixiv 解析"
	helpCardSubtitle      = "PIXIV MENU · 插画与漫画作品解析"
	helpCardFooter        = "OTONASHI · 音无"
	helpCardFooterIndex   = "PIXIV MENU"
	helpCardPageLabel     = "1/1"
	helpCardHeight        = 960
	helpCardRenderTimeout = 10 * time.Second
)

var pixivHelpTemplate, pixivHelpTemplateErr = sdk.ParseHTMLTemplate("pixiv.help", pluginkit.PosterCommandHelpHTML)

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
	Stats       []helpStat
	Groups      []helpGroup
	Usage       []string
}

// PosterCSS returns the shared glass-poster stylesheet as trusted CSS.
func (helpCardData) PosterCSS() template.CSS { return template.CSS(pluginkit.PosterGlassCSS) }

// BackgroundCSS keeps the gradient-only backdrop: the help card carries no
// operator-supplied picture.
func (helpCardData) BackgroundCSS() template.CSS { return pluginkit.PosterBackgroundCSS("") }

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

func newHelpCardData() helpCardData {
	groups := helpCardGroups()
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
		Groups:      groups,
		Stats: []helpStat{
			{Value: strconv.Itoa(len(groups)), Label: "当前分组"},
			{Value: strconv.Itoa(commands), Label: "命令行数"},
			{Value: strconv.Itoa(defaultMaxImages), Label: "默认最多图片"},
		},
		Usage: []string{
			"多页插画或漫画最多发送 max_images 张图片（默认 3 张，可在控制面配置 1–10）。",
			"小说正文按 1000 字分段，最多发送 max_novel_segments 段（默认 3 段）；send_novel_content 可关闭正文节选。",
			"R-18 / R-18G 作品（插画与小说）默认拦截，确认合规后可在控制面开启 allow_r18。",
			"访问受限或超时时，请在控制面配置 proxy_url 代理与 cookie（Cookie 不会写入日志或回显）。",
		},
	}
}

// renderHelp renders #pixiv帮助. Any missing renderer, render failure or
// oversized card falls back to the original plain helpText.
func (p *plugin) renderHelp(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	fallback := func() (sdk.Result, error) { return pluginkit.ReplyText(ctx, c, helpText) }
	renderer := c.Render
	if renderer == nil {
		renderer = p.renderer
	}
	if renderer == nil || pixivHelpTemplate == nil || pixivHelpTemplateErr != nil {
		return fallback()
	}
	markup, err := pixivHelpTemplate.Render(newHelpCardData())
	if err != nil {
		return fallback()
	}
	renderCtx, cancel := context.WithTimeout(ctx, helpCardRenderTimeout)
	defer cancel()
	outcome := renderer.RenderWithFallback(renderCtx, sdk.RenderRequest{
		HTML: markup,
		Options: sdk.RenderOptions{
			Width:             pluginkit.PosterGlassWidth,
			Height:            helpCardHeight,
			DeviceScaleFactor: 2,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			CaptureSelector:   "body",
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
