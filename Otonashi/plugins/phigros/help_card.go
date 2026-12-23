package phigros

// help_card.go renders #phi帮助 / #phi help / #phigros帮助 as the shared
// 760 px crystal-glass command help poster (pluginkit.PosterCommandHelpHTML).
// Plain helpText stays the single fallback for missing-renderer or render
// failures.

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
	helpCardTitle         = "Phigros 工具"
	helpCardSubtitle      = "PHIGROS MENU · 算分 / 查曲 / 定数表 / 随机 / 云存档 B30 / 单曲成绩 / 小游戏 / Tips"
	helpCardFooter        = "OTONASHI · 音无"
	helpCardFooterIndex   = "PHIGROS MENU"
	helpCardPageLabel     = "1/1"
	helpCardRenderTimeout = 10 * time.Second

	// Measured on Chromium at 760 px / DPR 2 for the shared poster chrome:
	// 389 px covers body/container padding, header, stat strip, footer and a
	// three-line usage strip. Each group heading is 44 px and each row is 52 px.
	helpCardBaseHeight      = 389
	helpCardGroupHeight     = 44
	helpCardRowHeight       = 52
	helpCardUsageLineHeight = 22
	helpCardWrappedRowLine  = 20
	helpCardBaselineUsage   = 3
	helpCardRowTextWidth    = 600.0
)

var phigrosHelpTemplate, phigrosHelpTemplateErr = sdk.ParseHTMLTemplate("phigros.help", pluginkit.PosterCommandHelpHTML)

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

// BackgroundCSS layers the validated inline picture beneath the shared
// indigo gradient; an empty URI keeps the gradient-only backdrop.
func (data helpCardData) BackgroundCSS() template.CSS {
	return pluginkit.PosterBackgroundCSS(data.HeroURI)
}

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

func wrappedLines(text string, asciiWidth, wideWidth float64) int {
	width := estimateTextWidth(text, asciiWidth, wideWidth)
	if width <= helpCardRowTextWidth {
		return 0
	}
	return int(math.Ceil(width/helpCardRowTextWidth)) - 1
}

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
			Name: "帮助与算分",
			Items: []helpItem{
				{Command: "#phi帮助 / #phi help / #phigros帮助", Desc: "查看本帮助卡片"},
				{Command: "#phi算分 <定数> <ACC> / #phi rks算分 <定数> <ACC>", Desc: "按 Phigros 公式计算单曲 RKS 与参考评级（ACC 可带 %）"},
				{Command: "#phi反推 <定数> <目标RKS>", Desc: "反推达成目标 RKS 所需的 ACC（最低计分阈值 70%）"},
			},
		},
		{
			Name: "曲库与谱面",
			Items: []helpItem{
				{Command: "#phi曲 <曲名/别名/ID> / #phi song <关键词>", Desc: "模糊查询曲目信息与 EZ/HD/IN/AT 谱面卡片"},
				{Command: "#phi定数 <定数或范围> / #phi table <定数或范围>", Desc: "查询定数表（如 15、15.5、14.5-15.5），按定数降序返回"},
				{Command: "#phi随机 [定数或范围] [EZ|HD|IN|AT]", Desc: "按可选定数范围与难度随机抽取一张谱面"},
				{Command: "#phi tips", Desc: "随机发送一条原创音游练习与游玩小贴士"},
			},
		},
		{
			Name: "云存档与 B30 查分",
			Items: []helpItem{
				{Command: "#phi绑定 <sessionToken> / #phi bind <sessionToken>", Desc: "校验并绑定 TapTap sessionToken，拉取云存档快照（建议私聊，切勿在群聊暴露 token）"},
				{Command: "#phi解绑 / #phi unbind", Desc: "解绑并清除本用户的 sessionToken 与存档缓存"},
				{Command: "#phi更新 / #phi update", Desc: "重新拉取云存档并对比总 RKS 变化"},
				{Command: "#phi b30 / #phi b19 / #phi查分 / #phi rks", Desc: "渲染晶透玻璃 B30 查分卡（Phi 3 + Best 27），无渲染器时降级为纯文本"},
				{Command: "#phi单曲 <曲名/别名/ID> / #phi score <关键词>", Desc: "查看该曲 EZ/HD/IN/AT 个人成绩卡（Score / ACC / 单曲 RKS / 评级 / FC）"},
			},
		},
		{
			Name: "小游戏",
			Items: []helpItem{
				{Command: "#phi猜曲绘 / #phi guess", Desc: "开启一局猜曲绘：随机裁剪曲绘局部，猜出曲名（5 分钟有效，互动自动续期）"},
				{Command: "#phi开字母 / #phi letter", Desc: "开启一局开字母：随机 5 首曲名用 * 遮盖，翻开字符并猜出曲目"},
				{Command: "#phi开 字符 / #phi提示 / #phi猜 曲名 / #phi答 关键词", Desc: "小游戏翻字、获取线索与作答（猜中即结算并发送完整原图）"},
				{Command: "#phi放弃 / #phi答案 / #phi结束", Desc: "提前结束当前对局并揭晓全部答案"},
			},
		},
	}
}

func newHelpCardData(heroURI string) helpCardData {
	groups := helpCardGroups()
	usage := []string{
		"所有指令均支持 # 或 / 前缀，且不区分大小写；RKS 算分支持 ACC ∈ [0, 100]、定数 ∈ [1.0, 18.0]。",
		"未配置 data_url 或拉取失败时自动使用内置样例曲库；定数表默认最多返回 20 条（范围 5–50）。",
		"外部曲库仅接受 http:// 或 https:// 地址，默认拒绝私有/回环地址（可在控制面按需开启 allow_private_url）。",
		"sessionToken 仅保存在插件存储中并脱敏展示，请勿在群聊内发送；B30 曲绘缩略图优先使用本地 illLow 低清图。",
		"猜曲绘与开字母对局 5 分钟自动过期（每次提示/翻字/作答自动续期），同一会话同时只能进行一局；#phi放弃 可提前结束并揭晓答案。",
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
			{Value: strconv.Itoa(len(groups)), Label: "功能分组"},
			{Value: strconv.Itoa(commands), Label: "命令行数"},
			{Value: strconv.Itoa(defaultMaxTableResults), Label: "默认定数表上限"},
		},
		Usage:  usage,
		Height: helpCardHeight(groups, usage),
	}
}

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

func (p *plugin) renderHelp(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	fallback := func() (sdk.Result, error) { return pluginkit.ReplyText(ctx, c, helpText) }
	hero := p.helpBackground(ctx, c)
	data := newHelpCardData(hero.URI)
	renderer := c.Render
	if renderer == nil {
		renderer = p.renderer
	}
	if renderer == nil || phigrosHelpTemplate == nil || phigrosHelpTemplateErr != nil {
		return fallback()
	}
	markup, err := phigrosHelpTemplate.Render(data)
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
