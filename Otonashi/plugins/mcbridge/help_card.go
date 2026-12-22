package mcbridge

// help_card.go renders #mc帮助 as the shared 760 px crystal-glass command help
// poster (pluginkit.PosterCommandHelpHTML). The original plain helpText stays
// the single fallback for every missing-renderer or render failure.

import (
	"context"
	"html/template"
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
	helpCardHeight        = 960
	helpCardRenderTimeout = 10 * time.Second
)

var mcbridgeHelpTemplate, mcbridgeHelpTemplateErr = sdk.ParseHTMLTemplate("mcbridge.help", pluginkit.PosterCommandHelpHTML)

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

func newHelpCardData() helpCardData {
	groups := helpCardGroups()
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
		Groups:      groups,
		Stats: []helpStat{
			{Value: strconv.Itoa(len(groups)), Label: "当前分组"},
			{Value: strconv.Itoa(commands), Label: "命令行数"},
			{Value: "25565", Label: "默认端口"},
		},
		Usage: []string{
			"SLP 查询与 RCON 命令受 ping_timeout_ms 超时控制，默认仅允许公网地址。",
			"Title / Actionbar 与 RCON 仅主人或各服务器配置的 command_users 可用。",
			"WebSocket 与聊天互通在控制面按服务器分别开启，支持事件筛选与关键词屏蔽。",
		},
	}
}

// renderHelpCard renders #mc帮助. Any missing renderer, render failure or
// oversized card falls back to the original plain helpText.
func (p *plugin) renderHelpCard(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	fallback := func() (sdk.Result, error) { return pluginkit.ReplyText(ctx, c, helpText) }
	renderer := c.Render
	if renderer == nil {
		renderer = p.renderer
	}
	if renderer == nil || mcbridgeHelpTemplate == nil || mcbridgeHelpTemplateErr != nil {
		return fallback()
	}
	markup, err := mcbridgeHelpTemplate.Render(newHelpCardData())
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
