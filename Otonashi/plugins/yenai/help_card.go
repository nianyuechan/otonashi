package yenai

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"log/slog"
	"strconv"
	"strings"
	"sync"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

//go:embed assets/help.html
var helpAssets embed.FS

var helpTemplate = sync.OnceValue(func() *sdk.HTMLTemplate {
	body, err := helpAssets.ReadFile("assets/help.html")
	if err != nil {
		slog.Error("yenai: read help template", "asset", "assets/help.html", "error", err)
		return nil
	}
	tmpl, err := sdk.ParseHTMLTemplate("yenai-help", string(body))
	if err != nil {
		slog.Error("yenai: parse help template", "template", "yenai-help", "error", err)
		return nil
	}
	return tmpl
})

const (
	helpTitle       = "椰奶帮助"
	helpSubtitle    = "椰奶 V1 · 只读与显式动作"
	helpFooter      = "OTONASHI · 音无"
	helpFooterIndex = "YENAI · 椰奶索引"

	// The shared poster chrome is 389 px: 48 px body padding, 40 px container
	// padding, a 74 px header, the 87 px stat strip, the 46 px footer and the
	// 94 px three-line usage strip. Every command row is 52 px and every group
	// heading is 44 px, matching the shared glass poster's measured geometry.
	helpCardFixedHeight = 389
	helpCardRowHeight   = 52
	helpCardGroupHeight = 44
)

type helpCardStat struct {
	Value string
	Label string
}

type helpCardItem struct {
	Command string
	Desc    string
}

type helpCardGroup struct {
	Name  string
	Items []helpCardItem
}

type helpCardData struct {
	Title       string
	Subtitle    string
	Footer      string
	FooterIndex string
	Version     string
	PageLabel   string
	HeroURI     string
	Groups      []helpCardGroup
	Stats       []helpCardStat
	Usage       []string
	Height      int
}

// PosterCSS returns the shared glass-poster stylesheet as trusted CSS. The
// card only adds its own spacing and no-icon row rules in assets/help.html.
func (helpCardData) PosterCSS() template.CSS { return template.CSS(pluginkit.PosterGlassCSS) }

// BackgroundCSS keeps the shared 160° gradient layer and the validated inline
// picture separate. An empty URI yields the same gradient-only backdrop as the
// other help cards, so no card needs its own opaque base colour.
func (data helpCardData) BackgroundCSS() template.CSS {
	if data.HeroURI == "" {
		return "none"
	}
	return template.CSS(`url("` + data.HeroURI + `")`)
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
		Stats: []helpCardStat{
			{Value: strconv.Itoa(len(groups)), Label: "当前分组"},
			{Value: strconv.Itoa(commands), Label: "命令行数"},
			{Value: helpScene(event), Label: "当前场景"},
		},
		Usage: []string{
			"发送 #椰奶 / #椰奶帮助 / #椰奶 help 打开本页。",
			"引用消息发 #撤回 可分级撤回；引用卡片发 #查看原图 取背景原图。",
			"NSFW 默认关闭，需配置与白名单双重门禁；命令见 #椰奶帮助 nsfw。",
		},
		Height: helpCardHeight(groups),
	}
}

func helpScene(event *sdk.Event) string {
	if event != nil && event.GroupID > 0 {
		return "群聊"
	}
	return "私聊"
}

func helpCardHeight(groups []helpCardGroup) int {
	height := helpCardFixedHeight
	for _, group := range groups {
		height += helpCardGroupHeight + helpCardRowHeight*len(group.Items)
	}
	return height
}

func helpCardGroups() []helpCardGroup {
	return []helpCardGroup{
		{
			Name: "主动动作",
			Items: []helpCardItem{
				{Command: "#椰奶发送群 <群号> <文本>", Desc: "向指定群发送一条文本消息"},
				{Command: "#椰奶发送好友 <QQ> <文本>", Desc: "向指定好友发送一条文本消息"},
				{Command: "#椰奶转发 <群|好友> <目标> <文本>", Desc: "以合并转发发送到指定会话"},
				{Command: "#椰奶戳 [群] <目标> [QQ]", Desc: "主动戳一戳；带群号时先群后目标"},
			},
		},
		{
			Name: "只读与成员",
			Items: []helpCardItem{
				{Command: "#椰奶申请 [页码]", Desc: "查看好友申请与群邀请登记"},
				{Command: "#椰奶成员 <群号> [页码]", Desc: "只读群成员快照"},
				{Command: "#椰奶成员信息 <群号> <QQ>", Desc: "只读单个群成员详情"},
			},
		},
		{
			Name: "白名单与状态",
			Items: []helpCardItem{
				{Command: "#椰奶名单", Desc: "查看当前账号的助手白名单"},
				{Command: "#椰奶许可 <用户|群> <ID>", Desc: "把用户或群加入助手白名单"},
				{Command: "#椰奶移除 <用户|群> <ID>", Desc: "从助手白名单移除用户或群"},
				{Command: "#椰奶状态 [pro]", Desc: "查看当前账号与会话的玻璃状态卡；加 pro 展开每核热力、运行时与触发 Top"},
			},
		},
		{
			Name: "实用工具",
			Items: []helpCardItem{
				{Command: "#取直链", Desc: "获取图片或文件的下载链接"},
				{Command: "#取face", Desc: "提取 QQ 表情与对应 ID"},
				{Command: "#看头像 / #取群头像", Desc: "查看图片或获取高清头像链接"},
			},
		},
		{
			Name: "扩展能力",
			Items: []helpCardItem{
				{Command: "#椰奶帮助 nsfw", Desc: "NSFW 命令清单；默认关闭，需配置与白名单双重门禁"},
			},
		},
	}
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

// helpText is the single complete fallback for every render failure. It is
// generated from the same model as the card and never includes the renderer's
// own reason, which may contain a URL, local path or backend diagnostics.
func helpText(data helpCardData) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%s · v%s\n", data.Title, data.Subtitle, data.Version)
	for _, group := range data.Groups {
		fmt.Fprintf(&b, "【%s】\n", group.Name)
		for _, item := range group.Items {
			fmt.Fprintf(&b, "· %s\n  %s\n", item.Command, item.Desc)
		}
	}
	for _, line := range data.Usage {
		fmt.Fprintf(&b, "%s\n", line)
	}
	return strings.TrimRight(b.String(), "\n")
}

func (p *assistantPlugin) renderHelp(ctx context.Context, c *sdk.Context, tmpl *sdk.HTMLTemplate) (sdk.Result, error) {
	data := newHelpCardData(nil)
	if c != nil {
		data = newHelpCardData(c.Event)
	}
	// The hero only affects the backdrop layer; the text fallback is derived
	// from the same model and stays byte-for-byte identical with or without a
	// picture.
	hero := p.helpHero(ctx, c)
	data.HeroURI = hero.URI
	text := helpText(data)
	if c == nil || c.Render == nil || tmpl == nil {
		return replyText(ctx, c, text)
	}
	html, err := tmpl.Render(data)
	if err != nil {
		return replyText(ctx, c, text)
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML:    html,
		Options: helpRenderOptions(data),
	})
	if outcome.Image == nil || len(outcome.Image.Data) == 0 {
		return replyText(ctx, c, text)
	}
	segment := sdk.ImagePNG(outcome.Image.Data)
	if strings.EqualFold(outcome.Image.Format, "jpeg") || strings.EqualFold(outcome.Image.Format, "jpg") {
		segment = sdk.ImageJPEG(outcome.Image.Data)
	}
	result, err := c.Reply(ctx, segment)
	if err == nil && result.MessageID != 0 {
		// The receipt is best-effort: a KV failure only loses #查看原图, never
		// the card that already reached the chat. A card without a picture is
		// recorded as an explicit empty receipt so the command can answer
		// "no backdrop was loaded" instead of "record expired" (ADR 0026 §6).
		pluginkit.StoreCardOrigin(ctx, c, AssistantID, result.MessageID, hero.Original, hero.OriginalMIME, hero.URI != "")
	}
	return sdk.Stop, err
}

// helpOriginEnabled reports whether this slice may answer #查看原图: it must
// have a backdrop provider injected and its own config enabled. A nil provider
// keeps the plugin silent so the shared chain can fall through or close
// cleanly.
func (p *assistantPlugin) helpOriginEnabled(c *sdk.Context) bool {
	if p == nil || p.options.BackgroundImageWithOrigin == nil {
		return false
	}
	return loadAssistantConfig(configOf(c)).Enabled
}

// configOf keeps the enabled checks total on a nil context.
func configOf(c *sdk.Context) sdk.ConfigView {
	if c == nil {
		return nil
	}
	return c.Config
}
