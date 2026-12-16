package rconsole

// help_card.go renders #R帮助 as the shared glass poster used by every menu.
// The backdrop picture is optional and injected by the app; the plain helpText
// stays the complete fallback whenever no renderer or no picture path is usable.

import (
	"context"
	"html/template"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	rconsoleOriginRuleID = "rconsole.origin"

	rconsoleHelpWidth  = pluginkit.PosterGlassWidth
	rconsoleHelpHeight = 893

	// rconsoleHelpCardVersion must be bumped whenever the help template or
	// layout changes shape, so a cached PNG from the old template cannot be
	// served.
	rconsoleHelpCardVersion = "1"
	rconsoleHelpPNGEntries  = 4
	rconsoleHelpPNGBytes    = 16 << 20
	rconsoleHelpPNGTTL      = 30 * time.Minute
)

// BackgroundImageRequest identifies the event asking for the help backdrop.
// Store is the plugin-scoped KVStore so the provider can reuse its cache.
type BackgroundImageRequest struct {
	AccountID int64
	GroupID   int64
	UserID    int64
	Store     sdk.KVStore
}

// BackgroundImage carries the inline card URI and the unscaled bytes kept for
// #查看原图, mirroring memes.BackgroundImage without importing that package.
type BackgroundImage struct {
	URI          string
	Original     []byte
	OriginalMIME string
}

type helpCardRow struct {
	Name string
	Pill string
	Desc string
}

type helpCardSection struct {
	Name string
	Rows []helpCardRow
}

type helpCardStat struct {
	Value string
	Label string
}

type helpCardData struct {
	Title       string
	Subtitle    string
	Footer      string
	FooterIndex string
	PageLabel   string
	HeroURI     string
	Stats       []helpCardStat
	Sections    []helpCardSection
	Usage       []string
}

// PosterCSS and BackgroundCSS keep the shared stylesheet and the validated
// inline picture separate: an empty URI leaves the gradient-only backdrop.
func (helpCardData) PosterCSS() template.CSS { return template.CSS(pluginkit.PosterGlassCSS) }

func (data helpCardData) BackgroundCSS() template.CSS {
	if data.HeroURI == "" {
		return "none"
	}
	return template.CSS(`url("` + data.HeroURI + `")`)
}

// helpCard builds the #R帮助 poster model. The copy mirrors helpText so the text
// fallback and the rendered card never advertise different abilities.
func helpCard(heroURI string) helpCardData {
	return helpCardData{
		Title:       "R插件",
		Subtitle:    "RCONSOLE MENU · 媒体解析与点歌索引",
		Footer:      "OTONASHI · 音无",
		FooterIndex: "RCONSOLE MENU",
		PageLabel:   "1/1",
		HeroURI:     heroURI,
		Stats: []helpCardStat{
			{Value: "5", Label: "解析平台"},
			{Value: "3", Label: "网易云指令"},
			{Value: "1/1", Label: "页码"},
		},
		Sections: []helpCardSection{
			{
				Name: "内容链接与分享解析",
				Rows: []helpCardRow{
					{Name: "B站", Pill: "链接 / BV号", Desc: "视频解析与简介卡；b23.tv、bili2233.cn 短链同样支持"},
					{Name: "抖音", Pill: "链接 / 分享卡", Desc: "作品解析；图文补发前 9 张，视频不超过 50 MiB 时补发"},
					{Name: "小红书", Pill: "链接 / 分享卡", Desc: "手账简介卡；图文补发前 9 张，视频超限只补原链接"},
					{Name: "小黑盒", Pill: "链接 / 分享卡", Desc: "提取 link_id 与正文摘要；多图帖子补发前 9 张"},
					{Name: "米游社", Pill: "链接 / 分享卡", Desc: "按游戏/论坛展示作者与互动数据；图文视频同样支持"},
				},
			},
			{
				Name: "网易云音乐",
				Rows: []helpCardRow{
					{Name: "网易云点歌", Pill: "#点歌", Desc: "搜索公开音乐并生成候选卡片"},
					{Name: "试听候选", Pill: "#听N", Desc: "按候选编号试听当前会话的歌曲"},
					{Name: "直接播放", Pill: "#播放", Desc: "搜索并播放第一首可用曲目；VIP/无直链会给出提示"},
				},
			},
		},
		Usage: []string{
			"发送对应链接即可自动解析，手机 App 生成的 QQ 分享卡片同样支持",
			"网易云：#点歌 <关键词> 查看候选，再发送 #听N 试听",
			"引用本卡片发送 #查看原图 获取背景原图",
		},
	}
}

// helpTemplate is parsed once per plugin instance; it only adds the backdrop
// picture layer and usage paragraphs to the shared poster stylesheet.
var helpTemplateText = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<style>
{{.PosterCSS}}
.backdrop{background-image:linear-gradient(160deg,rgba(22,28,64,.14) 0%,rgba(255,255,255,.04) 55%,rgba(22,28,64,.10) 100%),{{.BackgroundCSS}},linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%)}
.usage{margin-top:14px}
.usage p{font-size:12px;line-height:22px;color:#DBE1F5;word-break:break-all}
.footer .index{display:inline-flex;align-items:center;gap:8px}
.footer .index b{color:#E6EAFB;font-weight:700;font-variant-numeric:tabular-nums}
</style>
</head>
<body>
<div class="backdrop" aria-hidden="true"></div>
<div class="container">
<div class="header">
<div class="title">{{.Title}}</div>
<div class="subtitle">{{.Subtitle}}</div>
</div>
<div class="stats">{{range .Stats}}<div class="stat"><b>{{.Value}}</b><span>{{.Label}}</span></div>{{end}}</div>
{{range .Sections}}<div class="section-title">{{.Name}}</div><div class="rows">{{range .Rows}}<div class="row command-row"><span class="copy"><span class="head"><strong class="name">{{.Name}}</strong>{{if .Pill}}<span class="pill">{{.Pill}}</span>{{end}}</span><span class="desc">{{.Desc}}</span></span></div>{{end}}</div>{{end}}
<div class="usage">{{range .Usage}}<p>{{.}}</p>{{end}}</div>
<div class="footer" id="ready"><span>{{.Footer}}</span><span class="index">{{.FooterIndex}}<b>{{.PageLabel}}</b></span></div>
</div>
</body>
</html>`

// helpBackground resolves the injected illustration provider. A nil provider or
// an empty picture keeps the gradient-only card; the text still renders.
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
