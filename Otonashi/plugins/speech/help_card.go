package speech

// help_card.go renders #水群帮助 as the same 760 px glass poster the other
// plugins use. The template has no .card root: .backdrop paints the whole page,
// so the render request must not pass CaptureSelector.

import (
	"context"
	"fmt"
	"html/template"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	helpTitle       = "水群帮助"
	helpSubtitle    = "水群统计 · 发言排行与分级成就"
	helpFooter      = "OTONASHI · 音无"
	helpFooterIndex = "SPEECH · 水群索引"

	// Measured on real Chromium at 760 px / DPR 2: the static chrome (body and
	// container padding, header, stat strip, the three-line usage strip and the
	// footer) is 389 px, every command row is 52 px and every group heading is
	// 44 px. The .backdrop layer is inset 24 px, so a capture of the page is
	// 48 px taller than its visible card: 1345 px total for this card.
	helpCardFixedHeight = 389
	helpCardRowHeight   = 52
	helpCardGroupHeight = 44
)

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

type helpCardData struct {
	Title       string
	Subtitle    string
	Footer      string
	FooterIndex string
	Version     string
	PageLabel   string
	HeroURI     string
	Groups      []helpGroup
	Stats       []helpStat
	Usage       []string
	Height      int
}

// PosterCSS is the shared glass-poster stylesheet; this card only adds its own
// row spacing in assets/help.html.
func (helpCardData) PosterCSS() template.CSS { return template.CSS(pluginkit.PosterGlassCSS) }

// BackgroundCSS reuses the strict inline-image whitelist, so a provider bug can
// never inject a rule. An empty value keeps the gradient-only backdrop.
func (h helpCardData) BackgroundCSS() template.CSS {
	uri := strings.TrimSpace(h.HeroURI)
	if !validDataURI(uri) {
		return "none"
	}
	return template.CSS("url(\"" + uri + "\")")
}

func helpScene(event *sdk.Event) string {
	if event != nil && event.GroupID > 0 {
		return "群聊"
	}
	return "私聊"
}

func helpCardGroups() []helpGroup {
	return []helpGroup{
		{
			Name: "排行与统计",
			Items: []helpItem{
				{Command: "#水群排行 [日|周|月|年|总]", Desc: "本群发言排行，默认本周"},
				{Command: "#水群总榜", Desc: "本群累计发言排行"},
				{Command: "#水群查询 [@成员|QQ号]", Desc: "个人跨群统计与分群明细"},
				{Command: "#水群查询群列表", Desc: "本账号已统计的群与成员数"},
				{Command: "#水群群统计 / #水群全局统计", Desc: "本群概览与全部群总览"},
			},
		},
		{
			Name: "成就系统",
			Items: []helpItem{
				{Command: "#水群成就", Desc: "自己的成就墙与解锁进度"},
				{Command: "#水群成就详情 <名称>", Desc: "内置成就的解锁条件"},
				{Command: "#水群专属成就", Desc: "本群配置的专属成就"},
				{Command: "#水群专属成就详情 <名称>", Desc: "群专属成就的条件与状态"},
			},
		},
		{
			Name: "信息与设置",
			Items: []helpItem{
				{Command: "#水群信息", Desc: "插件版本与统计口径"},
				{Command: "#水群设置", Desc: "当前账号生效的运行参数"},
				{Command: "#查看原图", Desc: "引用卡片后取回背景原图"},
			},
		},
		{
			Name: "主人管理",
			Items: []helpItem{
				{Command: "#水群设置 <项> <值>", Desc: "仅主人；改当前账号运行时配置"},
				{Command: "#水群设置重置", Desc: "仅主人；清除运行时覆盖"},
				{Command: "#水群清除统计", Desc: "仅主人；30 秒内发 #确认清除统计"},
			},
		},
	}
}

func helpCardHeight(groups []helpGroup) int {
	height := helpCardFixedHeight
	for _, group := range groups {
		height += helpCardGroupHeight + helpCardRowHeight*len(group.Items)
	}
	return height
}

func newHelpCardData(event *sdk.Event) helpCardData {
	groups := helpCardGroups()
	commands := 0
	for _, group := range groups {
		commands += len(group.Items)
	}
	return helpCardData{
		Title:       helpTitle,
		Subtitle:    helpSubtitle,
		Footer:      helpFooter,
		FooterIndex: helpFooterIndex,
		Version:     Version,
		PageLabel:   "1/1",
		Groups:      groups,
		Stats: []helpStat{
			{Value: strconv.Itoa(len(groups)), Label: "当前分组"},
			{Value: strconv.Itoa(commands), Label: "命令行数"},
			{Value: helpScene(event), Label: "当前场景"},
		},
		Usage: []string{
			"只统计群聊聚合计数与昵称快照，绝不保存聊天正文。",
			"排行、查询、成就与本帮助卡都支持引用后发 #查看原图 取原图。",
			"成就与清群限群聊；主人群内设置作用于当前账号全部群。",
		},
		Height: helpCardHeight(groups),
	}
}

// helpText is the single fallback for every render failure, generated from the
// same model as the card so the two never drift.
func helpText(data helpCardData) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "%s\n%s · v%s\n", data.Title, data.Subtitle, data.Version)
	for _, group := range data.Groups {
		fmt.Fprintf(&builder, "【%s】\n", group.Name)
		for _, item := range group.Items {
			fmt.Fprintf(&builder, "· %s\n  %s\n", item.Command, item.Desc)
		}
	}
	for _, line := range data.Usage {
		fmt.Fprintf(&builder, "%s\n", line)
	}
	return strings.TrimRight(builder.String(), "\n")
}

// renderHelpCard renders #水群帮助. The whole body is one fallback path: any
// failure replies with the same text the card was built from.
func (p *speechPlugin) renderHelpCard(ctx context.Context, c *sdk.Context, cfg speechConfig) (sdk.Result, error) {
	var event *sdk.Event
	if c != nil {
		event = c.Event
	}
	data := newHelpCardData(event)
	background := p.cardBackground(ctx, c)
	data.HeroURI = background.URI
	text := helpText(data)
	if !cfg.UsePicture || c == nil || c.Render == nil || p.cards == nil || p.cards.help == nil {
		return p.replyText(ctx, c, cfg, text)
	}
	html, err := p.cards.help.Render(data)
	if err != nil {
		return p.replyText(ctx, c, cfg, text)
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: html,
		Options: sdk.RenderOptions{
			Width:             pluginkit.PosterGlassWidth,
			Height:            data.Height,
			DeviceScaleFactor: 2,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			OmitBackground:    true,
		},
	})
	if outcome.Image == nil || len(outcome.Image.Data) == 0 {
		return p.replyText(ctx, c, cfg, text)
	}
	segment, err := pluginkit.CompressCardTo(outcome.Image.Data, pluginkit.MaxCardBytes)
	if err != nil {
		return p.replyText(ctx, c, cfg, text)
	}
	result, err := c.Reply(ctx, segment)
	if err != nil {
		return sdk.Stop, err
	}
	pluginkit.StoreCardOrigin(ctx, c, "speech.help", result.MessageID, background.Original, background.OriginalMIME, background.URI != "")
	return sdk.Stop, nil
}
