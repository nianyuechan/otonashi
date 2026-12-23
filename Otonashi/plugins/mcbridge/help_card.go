package mcbridge

// help_card.go renders #mc帮助 as the shared 760 px crystal-glass command help
// poster (pluginkit.PosterCommandHelpHTML). The original plain helpText stays
// the single fallback for every missing-renderer or render failure.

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
	helpCardTitle         = "Minecraft 桥接"
	helpCardSubtitle      = "MCBRIDGE MENU · 状态查询与双向互通"
	helpCardVersion       = "1.0.0"
	helpCardFooter        = "OTONASHI · 音无"
	helpCardFooterIndex   = "MCBRIDGE MENU"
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

var mcbridgeHelpTemplate, mcbridgeHelpTemplateErr = sdk.ParseHTMLTemplate("mcbridge.help", pluginkit.PosterCommandHelpHTML)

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
			Name: "查询与帮助",
			Items: []helpItem{
				{Command: "#mcping <地址>", Desc: "查询 Java 版服务器状态（默认端口 25565）"},
				{Command: "#mc状态", Desc: "查看当前群绑定服务器的实时状态与 WebSocket 连接"},
				{Command: "#mc帮助 / #mchelp", Desc: "显示本帮助卡片"},
			},
		},
		{
			Name: "标题与动作栏",
			Items: []helpItem{
				{Command: "#mcst <主标题>", Desc: "发送 Title；换行后为副标题（仅主人或 command_users）"},
				{Command: "#mcsa <文本>", Desc: "发送 Actionbar（仅主人或 command_users）"},
			},
		},
		{
			Name: "远程命令与互通",
			Items: []helpItem{
				{Command: "/mc <命令>", Desc: "执行已绑定服务器的 RCON 命令（以服务器配置的前缀为准）"},
				{Command: "双向聊天互通", Desc: "开启 chat_sync_enabled 后，QQ 群消息同步到游戏，游戏聊天、进退服、死亡事件转发到绑定群"},
			},
		},
	}
}

func newHelpCardData(heroURI string) helpCardData {
	groups := helpCardGroups()
	usage := []string{
		"SLP 查询与 RCON 命令受 ping_timeout_ms 超时控制，默认仅允许公网地址。",
		"Title / Actionbar 与 RCON 仅主人或各服务器配置的 command_users 可用。",
		"WebSocket 与聊天互通在控制面按服务器分别开启，支持事件筛选与关键词屏蔽。",
	}
	commands := 0
	for _, group := range groups {
		commands += len(group.Items)
	}
	return helpCardData{
		Title:       helpCardTitle,
		Subtitle:    helpCardSubtitle,
		Version:     helpCardVersion,
		Footer:      helpCardFooter,
		FooterIndex: helpCardFooterIndex,
		PageLabel:   helpCardPageLabel,
		HeroURI:     heroURI,
		Groups:      groups,
		Stats: []helpStat{
			{Value: strconv.Itoa(len(groups)), Label: "当前分组"},
			{Value: strconv.Itoa(commands), Label: "命令行数"},
			{Value: "25565", Label: "默认端口"},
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

// renderHelpCard renders #mc帮助. Any missing renderer, render failure or
// oversized card falls back to the original plain helpText.
func (p *plugin) renderHelpCard(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	fallback := func() (sdk.Result, error) { return pluginkit.ReplyText(ctx, c, helpText) }
	hero := p.helpBackground(ctx, c)
	data := newHelpCardData(hero.URI)
	renderer := c.Render
	if renderer == nil {
		renderer = p.renderer
	}
	if renderer == nil || mcbridgeHelpTemplate == nil || mcbridgeHelpTemplateErr != nil {
		return fallback()
	}
	markup, err := mcbridgeHelpTemplate.Render(data)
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
