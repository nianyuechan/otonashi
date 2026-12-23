package phigros

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const helpText = `【Phigros 音游工具（阶段 3）】
#phi帮助 / #phi help / #phigros帮助：查看本说明
#phi算分 <定数> <ACC> / #phi rks算分 <定数> <ACC>：计算单曲 RKS 与参考评级
#phi反推 <定数> <目标RKS>：反推达成目标 RKS 所需的 ACC
#phi曲 <曲名/别名/ID> / #phi song <关键词>：查询曲目信息与各难度谱面
#phi定数 <定数或范围> / #phi table <定数或范围>：按定数降序查看谱面表（如 15、15.5、14.5-15.5）
#phi随机 [定数或范围] [EZ|HD|IN|AT]：随机抽取一张谱面
#phi绑定 <sessionToken> / #phi bind <sessionToken>：绑定 TapTap 云存档（建议私聊操作，切勿在群聊中暴露 token）
#phi解绑 / #phi unbind：解绑并清除本用户的 token 与存档缓存
#phi更新 / #phi update：重新拉取云存档并对比 RKS 变化
#phi b30 / #phi b19 / #phi查分 / #phi rks：渲染晶透玻璃 B30 查分卡
#phi单曲 <曲名/别名/ID> / #phi score <关键词>：查看该曲 EZ/HD/IN/AT 个人成绩卡
#phi猜曲绘 / #phi guess：开启一局猜曲绘（局部曲绘猜曲名，5 分钟有效，互动自动续期）
#phi开字母 / #phi letter：开启一局开字母（5 首曲名用 * 遮盖，5 分钟有效）
#phi开 字符：开字母翻字；#phi提示 获取线索；#phi猜 曲名 / #phi答 关键词 作答；#phi放弃 / #phi答案 / #phi结束 揭晓答案
#phi tips：随机查看一条原创音游练习小贴士
说明：未配置 data_url 或拉取失败时自动使用内置样例曲库（可在控制面配置 data_url）；sessionToken 仅保存在插件存储中，不会被回显或写入日志。`

const (
	cardRenderTimeout         = 10 * time.Second
	defaultCardViewportHeight = 1600
	tableCardBaseHeight       = 520
	tableCardRowHeight        = 64
	maxExtraSongMatches       = 5
)

//go:embed song_card.html
var songCardHTMLRaw string

//go:embed table_card.html
var tableCardHTMLRaw string

//go:embed rand_card.html
var randCardHTMLRaw string

//go:embed calc_card.html
var calcCardHTMLRaw string

//go:embed b30_card.html
var b30CardHTMLRaw string

//go:embed score_card.html
var scoreCardHTMLRaw string

//go:embed guess_card.html
var guessCardHTMLRaw string

var (
	songCardTemplate, songCardTemplateErr   = sdk.ParseHTMLTemplate("phigros.song_card", songCardHTMLRaw)
	tableCardTemplate, tableCardTemplateErr = sdk.ParseHTMLTemplate("phigros.table_card", tableCardHTMLRaw)
	randCardTemplate, randCardTemplateErr   = sdk.ParseHTMLTemplate("phigros.rand_card", randCardHTMLRaw)
	calcCardTemplate, calcCardTemplateErr   = sdk.ParseHTMLTemplate("phigros.calc_card", calcCardHTMLRaw)
	b30CardTemplate, b30CardTemplateErr     = sdk.ParseHTMLTemplate("phigros.b30_card", b30CardHTMLRaw)
	scoreCardTemplate, scoreCardTemplateErr = sdk.ParseHTMLTemplate("phigros.score_card", scoreCardHTMLRaw)
	guessCardTemplate, guessCardTemplateErr = sdk.ParseHTMLTemplate("phigros.guess_card", guessCardHTMLRaw)
)

// All registered rule patterns are strictly anchored and narrow with zero ".*"
// wildcards so Phigros never shadows another plugin's commands or ordinary chat.
var (
	helpPattern    = `(?i)^[#/]?(?:phi|phigros)\s*(?:帮助|help)\s*$`
	calcPattern    = `(?i)^[#/]?phi(?:\s*算分|\s+rks算分)\s+(\S+)\s+(\S+)\s*$`
	reversePattern = `(?i)^[#/]?phi\s*反推\s+(\S+)\s+(\S+)\s*$`
	songPattern    = `(?i)^[#/]?phi(?:\s*曲\s*|\s+song\s+)(\S+(?:\s+\S+)*)\s*$`
	tablePattern   = `(?i)^[#/]?phi(?:\s*定数|\s+table)\s+(\S+)\s*$`
	randPattern    = `(?i)^[#/]?phi(?:\s*随机|\s+rand)(?:\s+(\S+))?(?:\s+(\S+))?\s*$`
	tipsPattern    = `(?i)^[#/]?phi\s*tips\s*$`
	bindPattern    = `(?i)^[#/]?phi(?:\s*绑定|\s+bind)\s+(\S+)\s*$`
	unbindPattern  = `(?i)^[#/]?phi(?:\s*解绑|\s+unbind)\s*$`
	updatePattern  = `(?i)^[#/]?phi(?:\s*更新|\s+update)\s*$`
	b30Pattern     = `(?i)^[#/]?phi(?:\s+b30|\s+b19|\s*查分|\s+rks)\s*$`
	scorePattern   = `(?i)^[#/]?phi(?:\s*单曲\s*|\s+score\s+)(\S+(?:\s+\S+)*)\s*$`
	guessPattern   = `(?i)^[#/]?phi(?:\s*猜曲绘|\s+guess)\s*$`
	letterPattern  = `(?i)^[#/]?phi(?:\s*开字母|\s+letter)\s*$`
	hintPattern    = `(?i)^[#/]?phi(?:\s*提示|\s+hint)\s*$`
	// letterOpenPattern allows zero whitespace after 开 (群友常打「#phi开a」)；
	// p.handle checks letterRE before letterOpenRE so #phi开字母 always starts a
	// game, and a mistyped multi-character argument still reaches the handler
	// for a friendly single-character hint.
	letterOpenPattern = `(?i)^[#/]?phi\s*开\s*(\S+(?:\s+\S+)*)\s*$`
	// guessAnswerPattern allows zero whitespace after 猜/答; p.handle checks
	// guessRE before guessAnswerRE so #phi猜曲绘 always starts a game and is
	// never swallowed as an answer guess for "曲绘".
	guessAnswerPattern = `(?i)^[#/]?phi(?:\s*猜|\s*答)\s*(\S+(?:\s+\S+)*)\s*$`
	giveUpPattern      = `(?i)^[#/]?phi(?:\s*放弃|\s*答案|\s*结束)\s*$`

	helpRE        = regexp.MustCompile(helpPattern)
	calcRE        = regexp.MustCompile(calcPattern)
	reverseRE     = regexp.MustCompile(reversePattern)
	songRE        = regexp.MustCompile(songPattern)
	tableRE       = regexp.MustCompile(tablePattern)
	randRE        = regexp.MustCompile(randPattern)
	tipsRE        = regexp.MustCompile(tipsPattern)
	bindRE        = regexp.MustCompile(bindPattern)
	unbindRE      = regexp.MustCompile(unbindPattern)
	updateRE      = regexp.MustCompile(updatePattern)
	b30RE         = regexp.MustCompile(b30Pattern)
	scoreRE       = regexp.MustCompile(scorePattern)
	guessRE       = regexp.MustCompile(guessPattern)
	letterRE      = regexp.MustCompile(letterPattern)
	hintRE        = regexp.MustCompile(hintPattern)
	letterOpenRE  = regexp.MustCompile(letterOpenPattern)
	guessAnswerRE = regexp.MustCompile(guessAnswerPattern)
	giveUpRE      = regexp.MustCompile(giveUpPattern)
	diffRE        = regexp.MustCompile(`(?i)^(EZ|HD|IN|AT)$`)
)

type plugin struct {
	catalog           *catalogClient
	saveClient        *tapTapSaveClient
	renderer          sdk.Renderer
	nowFn             func() time.Time
	helpBackgroundFor func(context.Context, BackgroundImageRequest) BackgroundImage
	guess             *guessManager
	randomIntn        func(int) int
}

// New builds the production plugin.
func New() sdk.Plugin { return NewWithOptions(Options{}) }

// NewWithOptions builds the plugin with optional test seams.
func NewWithOptions(options Options) sdk.Plugin {
	now := options.Now
	if now == nil {
		now = time.Now
	}
	return &plugin{
		catalog:           newCatalogClient(options),
		saveClient:        newTapTapSaveClient(options),
		renderer:          options.Renderer,
		nowFn:             now,
		helpBackgroundFor: options.BackgroundImageWithOrigin,
		guess:             newGuessManager(now),
		randomIntn:        options.RandIntn,
	}
}

func (*plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      Version,
		Priority:     Priority,
		Description:  "Phigros 音游工具（阶段 3）：#phi帮助、RKS 算分/反推、查曲卡片、定数表、随机抽曲、TapTap 云存档绑定、晶透玻璃 B30 查分卡、单曲成绩卡与小游戏（猜曲绘 / 开字母）",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender, sdk.CapabilityStorage},
	}
}

func (*plugin) Start(context.Context) error { return nil }

func (p *plugin) Stop(context.Context) error {
	if p == nil {
		return nil
	}
	if p.catalog != nil {
		p.catalog.close()
	}
	if p.saveClient != nil {
		p.saveClient.close()
	}
	return nil
}

func (p *plugin) Register(router sdk.Router) error {
	if router == nil {
		return errors.New("phigros: router is required")
	}
	if phigrosHelpTemplateErr != nil {
		return phigrosHelpTemplateErr
	}
	if songCardTemplateErr != nil {
		return songCardTemplateErr
	}
	if tableCardTemplateErr != nil {
		return tableCardTemplateErr
	}
	if randCardTemplateErr != nil {
		return randCardTemplateErr
	}
	if calcCardTemplateErr != nil {
		return calcCardTemplateErr
	}
	if b30CardTemplateErr != nil {
		return b30CardTemplateErr
	}
	if scoreCardTemplateErr != nil {
		return scoreCardTemplateErr
	}
	if guessCardTemplateErr != nil {
		return guessCardTemplateErr
	}
	rules := []sdk.Rule{
		{ID: "phigros.help", Event: "message", Pattern: helpPattern, Description: "查看 Phigros 工具帮助", Permission: sdk.PermissionAll},
		{ID: "phigros.calc", Event: "message", Pattern: calcPattern, Description: "计算单曲 RKS 与参考评级", Permission: sdk.PermissionAll},
		{ID: "phigros.reverse", Event: "message", Pattern: reversePattern, Description: "反推达成目标 RKS 所需 ACC", Permission: sdk.PermissionAll},
		{ID: "phigros.song", Event: "message", Pattern: songPattern, Description: "查询 Phigros 曲目与谱面", Permission: sdk.PermissionAll},
		{ID: "phigros.table", Event: "message", Pattern: tablePattern, Description: "查询定数或定数区间谱面表", Permission: sdk.PermissionAll},
		{ID: "phigros.rand", Event: "message", Pattern: randPattern, Description: "随机抽取 Phigros 谱面", Permission: sdk.PermissionAll},
		{ID: "phigros.tips", Event: "message", Pattern: tipsPattern, Description: "随机发送音游练习小贴士", Permission: sdk.PermissionAll},
		{ID: "phigros.bind", Event: "message", Pattern: bindPattern, Description: "绑定 TapTap sessionToken 并拉取云存档", Permission: sdk.PermissionAll},
		{ID: "phigros.unbind", Event: "message", Pattern: unbindPattern, Description: "解绑 TapTap sessionToken 并清除存档缓存", Permission: sdk.PermissionAll},
		{ID: "phigros.update", Event: "message", Pattern: updatePattern, Description: "重新拉取云存档并对比 RKS 变化", Permission: sdk.PermissionAll},
		{ID: "phigros.b30", Event: "message", Pattern: b30Pattern, Description: "渲染晶透玻璃 B30 查分卡", Permission: sdk.PermissionAll},
		{ID: "phigros.score", Event: "message", Pattern: scorePattern, Description: "查询单曲个人成绩卡（EZ/HD/IN/AT）", Permission: sdk.PermissionAll},
		{ID: "phigros.guess", Event: "message", Pattern: guessPattern, Description: "开始一局猜曲绘小游戏", Permission: sdk.PermissionAll},
		{ID: "phigros.letter", Event: "message", Pattern: letterPattern, Description: "开始一局开字母猜曲小游戏", Permission: sdk.PermissionAll},
		{ID: "phigros.guess_hint", Event: "message", Pattern: hintPattern, Description: "获取当前小游戏的提示线索", Permission: sdk.PermissionAll},
		{ID: "phigros.letter_open", Event: "message", Pattern: letterOpenPattern, Description: "在开字母小游戏中翻开一个字符", Permission: sdk.PermissionAll},
		{ID: "phigros.guess_answer", Event: "message", Pattern: guessAnswerPattern, Description: "猜曲绘/开字母小游戏作答", Permission: sdk.PermissionAll},
		{ID: "phigros.guess_giveup", Event: "message", Pattern: giveUpPattern, Description: "放弃并揭晓当前小游戏答案", Permission: sdk.PermissionAll},
	}
	for _, rule := range rules {
		if err := router.Rule(rule, p.handle); err != nil {
			return err
		}
	}
	return nil
}

func (p *plugin) handle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if p == nil || p.catalog == nil || c == nil || c.Event == nil || c.Sender == nil || c.Event.PostType != "message" {
		return sdk.Next, nil
	}
	cfg := parseConfig(c.Config)
	if !cfg.Enabled {
		return sdk.Next, nil
	}
	text := strings.TrimSpace(pluginkit.CommandText(c.Event))
	if text == "" {
		return sdk.Next, nil
	}
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.Next, nil
	}
	if helpRE.MatchString(text) {
		return p.renderHelp(ctx, c)
	}
	if match := bindRE.FindStringSubmatch(text); match != nil {
		return p.handleBind(ctx, c, cfg, match[1])
	}
	if unbindRE.MatchString(text) {
		return p.handleUnbind(ctx, c)
	}
	if updateRE.MatchString(text) {
		return p.handleUpdate(ctx, c, cfg)
	}
	if b30RE.MatchString(text) {
		return p.handleB30(ctx, c, cfg)
	}
	if match := scoreRE.FindStringSubmatch(text); match != nil {
		return p.handleScore(ctx, c, cfg, match[1])
	}
	if guessRE.MatchString(text) {
		return p.handleGuessStart(ctx, c, cfg)
	}
	if letterRE.MatchString(text) {
		return p.handleLetterStart(ctx, c, cfg)
	}
	if hintRE.MatchString(text) {
		return p.handleGuessHint(ctx, c)
	}
	if match := letterOpenRE.FindStringSubmatch(text); match != nil {
		return p.handleLetterOpen(ctx, c, match[1])
	}
	// giveUp (#phi答案/#phi放弃/#phi结束) must be checked before the zero-space
	// answer pattern, which would otherwise treat #phi答案 as a guess for "案".
	if giveUpRE.MatchString(text) {
		return p.handleGuessGiveUp(ctx, c, cfg)
	}
	if match := guessAnswerRE.FindStringSubmatch(text); match != nil {
		return p.handleGuessAnswer(ctx, c, cfg, match[1])
	}
	if match := calcRE.FindStringSubmatch(text); match != nil {
		return p.handleCalc(ctx, c, match[1], match[2])
	}
	if match := reverseRE.FindStringSubmatch(text); match != nil {
		return p.handleReverse(ctx, c, match[1], match[2])
	}
	if match := songRE.FindStringSubmatch(text); match != nil {
		return p.handleSong(ctx, c, cfg, match[1])
	}
	if match := tableRE.FindStringSubmatch(text); match != nil {
		return p.handleTable(ctx, c, cfg, match[1])
	}
	if match := randRE.FindStringSubmatch(text); match != nil {
		return p.handleRand(ctx, c, cfg, match[1], match[2])
	}
	if tipsRE.MatchString(text) {
		return pluginkit.ReplyText(ctx, c, "Phigros 小贴士："+pickRandomTip(nil))
	}
	return sdk.Next, nil
}

type songCardChart struct {
	Difficulty   string
	ConstantText string
	Notes        int
	Charter      string
}

type songCardData struct {
	ID             string
	Title          string
	Composer       string
	Illustrator    string
	Chapter        string
	BPM            string
	Aliases        []string
	Charts         []songCardChart
	FallbackNotice string
	CoverURI       template.URL
}

// PosterCSS returns the shared glass-poster stylesheet as trusted CSS.
func (songCardData) PosterCSS() template.CSS { return template.CSS(pluginkit.PosterGlassCSS) }

// BackgroundCSS returns a strictly validated CSS url(...) value for the card
// backdrop, falling back to none when empty or invalid.
func (d songCardData) BackgroundCSS() template.CSS {
	return pluginkit.PosterBackgroundCSS(string(d.CoverURI))
}

func buildSongCardData(song Song, fromFallback bool, coverURI string) songCardData {
	charts := make([]songCardChart, 0, len(difficultyOrder))
	for _, diff := range difficultyOrder {
		chart, ok := song.Charts[diff]
		if !ok {
			continue
		}
		charter := strings.TrimSpace(chart.Charter)
		if charter == "" {
			charter = "未知"
		}
		charts = append(charts, songCardChart{
			Difficulty:   diff,
			ConstantText: fmt.Sprintf("%.1f", chart.Constant),
			Notes:        chart.Notes,
			Charter:      charter,
		})
	}
	composer := strings.TrimSpace(song.Composer)
	if composer == "" {
		composer = "未知"
	}
	illustrator := strings.TrimSpace(song.Illustrator)
	if illustrator == "" {
		illustrator = "未知"
	}
	bpm := strings.TrimSpace(song.BPM)
	if bpm == "" {
		bpm = "—"
	}
	notice := ""
	if fromFallback {
		notice = fallbackCatalogNotice
	}
	return songCardData{
		ID:             song.ID,
		Title:          song.Title,
		Composer:       composer,
		Illustrator:    illustrator,
		Chapter:        strings.TrimSpace(song.Chapter),
		BPM:            bpm,
		Aliases:        append([]string(nil), song.Aliases...),
		Charts:         charts,
		FallbackNotice: notice,
		CoverURI:       template.URL(coverURI),
	}
}

func formatSongText(song Song, extraMatches []Song, fromFallback bool) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "Phigros 曲目：%s", song.Title)
	if song.ID != "" {
		fmt.Fprintf(&builder, "（ID：%s）", song.ID)
	}
	if song.Composer != "" {
		fmt.Fprintf(&builder, "\n曲师：%s", song.Composer)
	}
	if song.Illustrator != "" {
		fmt.Fprintf(&builder, " · 画师：%s", song.Illustrator)
	}
	if song.Chapter != "" || song.BPM != "" {
		fmt.Fprintf(&builder, "\n章节：%s · BPM：%s", fallbackDash(song.Chapter), fallbackDash(song.BPM))
	}
	if len(song.Aliases) > 0 {
		fmt.Fprintf(&builder, "\n别名：%s", strings.Join(song.Aliases, " / "))
	}
	for _, diff := range difficultyOrder {
		chart, ok := song.Charts[diff]
		if !ok {
			continue
		}
		if chart.Notes > 0 {
			fmt.Fprintf(&builder, "\n%s %.1f · %d notes · 谱师：%s", diff, chart.Constant, chart.Notes, fallbackUnknown(chart.Charter))
		} else {
			fmt.Fprintf(&builder, "\n%s %.1f · 谱师：%s", diff, chart.Constant, fallbackUnknown(chart.Charter))
		}
	}
	if len(extraMatches) > 0 {
		titles := make([]string, 0, maxExtraSongMatches)
		for i, item := range extraMatches {
			if i >= maxExtraSongMatches {
				break
			}
			titles = append(titles, item.Title)
		}
		fmt.Fprintf(&builder, "\n其他匹配：%s", strings.Join(titles, " / "))
	}
	if fromFallback {
		fmt.Fprintf(&builder, "\n%s", fallbackCatalogNotice)
	}
	return builder.String()
}

func fallbackDash(value string) string {
	if trimmed := strings.TrimSpace(value); trimmed != "" {
		return trimmed
	}
	return "—"
}

func fallbackUnknown(value string) string {
	if trimmed := strings.TrimSpace(value); trimmed != "" {
		return trimmed
	}
	return "未知"
}

func (p *plugin) handleSong(ctx context.Context, c *sdk.Context, cfg Config, query string) (sdk.Result, error) {
	query = stripGuessWrappers(query)
	catalog := p.catalog.load(ctx, cfg)
	matches := findSongs(catalog.Songs, query)
	if len(matches) == 0 {
		msg := fmt.Sprintf("未找到匹配「%s」的曲目，请尝试曲名、别名或曲目 ID。", strings.TrimSpace(query))
		if catalog.FromFallback {
			msg += "\n" + fallbackCatalogNotice
		}
		return pluginkit.ReplyText(ctx, c, msg)
	}
	top := matches[0]
	var extras []Song
	if len(matches) > 1 {
		extras = matches[1:]
	}
	coverURI := p.catalog.LoadCoverDataURI(ctx, cfg, top)
	sentCard, err := p.renderGlassCard(ctx, c, songCardTemplate, buildSongCardData(top, catalog.FromFallback, coverURI), formatSongText(top, extras, catalog.FromFallback), defaultCardViewportHeight)
	if err != nil {
		return sdk.Stop, err
	}
	if sentCard && len(extras) > 0 {
		titles := make([]string, 0, maxExtraSongMatches)
		for i, item := range extras {
			if i >= maxExtraSongMatches {
				break
			}
			titles = append(titles, item.Title)
		}
		if _, err := c.Reply(ctx, sdk.Text("其他匹配："+strings.Join(titles, " / "))); err != nil {
			return sdk.Stop, err
		}
	}
	return sdk.Stop, nil
}

// renderGlassCard renders any .poster-frame template with shared PosterGlassCSS
// options and falls back to fallbackText on missing renderer, render error,
// empty/oversized output or compression failure.
func (p *plugin) renderGlassCard(ctx context.Context, c *sdk.Context, tmpl *sdk.HTMLTemplate, data any, fallbackText string, viewportHeight int) (bool, error) {
	if viewportHeight <= 0 {
		viewportHeight = defaultCardViewportHeight
	}
	renderer := c.Render
	if renderer == nil {
		renderer = p.renderer
	}
	if renderer == nil || tmpl == nil {
		_, err := pluginkit.ReplyText(ctx, c, fallbackText)
		return false, err
	}
	markup, err := tmpl.Render(data)
	if err != nil {
		_, err = pluginkit.ReplyText(ctx, c, fallbackText)
		return false, err
	}
	renderCtx, cancel := context.WithTimeout(ctx, cardRenderTimeout)
	defer cancel()
	outcome := renderer.RenderWithFallback(renderCtx, sdk.RenderRequest{
		HTML: markup,
		Options: sdk.RenderOptions{
			Width:             pluginkit.PosterGlassWidth,
			Height:            viewportHeight,
			DeviceScaleFactor: 2,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			CaptureSelector:   ".poster-frame",
			OmitBackground:    true,
		},
	})
	if outcome.Err != nil || outcome.Image == nil || len(outcome.Image.Data) == 0 || len(outcome.Image.Data) > sdk.MaxRenderImageBytes {
		_, err = pluginkit.ReplyText(ctx, c, fallbackText)
		return false, err
	}
	segment, err := pluginkit.CompressCardTo(outcome.Image.Data, pluginkit.MaxCardBytes)
	if err != nil {
		_, err = pluginkit.ReplyText(ctx, c, fallbackText)
		return false, err
	}
	if _, err := c.Reply(ctx, segment); err != nil {
		return false, err
	}
	return true, nil
}

type tableCardRow struct {
	Index        int
	Difficulty   string
	ConstantText string
	Title        string
	Composer     string
}

type tableCardData struct {
	Title          string
	CountBadge     string
	Rows           []tableCardRow
	RemainingHint  string
	FallbackNotice string
	CoverURI       template.URL
}

// PosterCSS returns the shared glass-poster stylesheet as trusted CSS.
func (tableCardData) PosterCSS() template.CSS { return template.CSS(pluginkit.PosterGlassCSS) }

// BackgroundCSS returns a strictly validated CSS url(...) value for the card
// backdrop, falling back to none when empty or invalid.
func (d tableCardData) BackgroundCSS() template.CSS {
	return pluginkit.PosterBackgroundCSS(string(d.CoverURI))
}

func tableCardViewportHeight(rows int) int {
	height := tableCardBaseHeight + rows*tableCardRowHeight
	if height < defaultCardViewportHeight {
		return defaultCardViewportHeight
	}
	return height
}

type randCardData struct {
	FilterBadge    string
	Title          string
	Difficulty     string
	ConstantText   string
	Notes          int
	Composer       string
	Charter        string
	Chapter        string
	BPM            string
	FallbackNotice string
	CoverURI       template.URL
}

// PosterCSS returns the shared glass-poster stylesheet as trusted CSS.
func (randCardData) PosterCSS() template.CSS { return template.CSS(pluginkit.PosterGlassCSS) }

// BackgroundCSS returns a strictly validated CSS url(...) value for the card
// backdrop, falling back to none when empty or invalid.
func (d randCardData) BackgroundCSS() template.CSS {
	return pluginkit.PosterBackgroundCSS(string(d.CoverURI))
}

type calcCardData struct {
	ModeBadge    string
	ResultLabel  string
	ResultValue  string
	GradeBadge   string
	GradeTone    string
	ConstantText string
	ParamLabel   string
	ParamValue   string
	Note         string
	CoverURI     template.URL
}

// PosterCSS returns the shared glass-poster stylesheet as trusted CSS.
func (calcCardData) PosterCSS() template.CSS { return template.CSS(pluginkit.PosterGlassCSS) }

// BackgroundCSS returns a strictly validated CSS url(...) value for the card
// backdrop, falling back to none when empty or invalid.
func (d calcCardData) BackgroundCSS() template.CSS {
	return pluginkit.PosterBackgroundCSS(string(d.CoverURI))
}

func gradeTone(grade string) string {
	switch grade {
	case "φ":
		return "phi"
	case "V":
		return "v"
	case "S":
		return "s"
	case "A":
		return "a"
	case "B":
		return "b"
	case "C":
		return "c"
	case "F":
		return "f"
	default:
		return "over"
	}
}

func (p *plugin) handleCalc(ctx context.Context, c *sdk.Context, rawDiff, rawACC string) (sdk.Result, error) {
	fallback := formatCalcRKS(rawDiff, rawACC)
	diff, err := parseCalcNumber(rawDiff, false)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	acc, err := parseCalcNumber(rawACC, true)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	rks, grade, err := calcRKS(diff, acc)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	note := ""
	if acc < minScoreACC-calcEpsilon {
		note = "提示：ACC 低于 70% 时单曲 RKS 计为 0。"
	}
	data := calcCardData{
		ModeBadge:    "单曲算分",
		ResultLabel:  "单曲 RKS",
		ResultValue:  fmt.Sprintf("%.4f", rks),
		GradeBadge:   grade,
		GradeTone:    gradeTone(grade),
		ConstantText: fmt.Sprintf("%.1f", diff),
		ParamLabel:   "ACC",
		ParamValue:   fmt.Sprintf("%.2f%%", acc),
		Note:         note,
		CoverURI:     template.URL(p.helpBackground(ctx, c).URI),
	}
	if _, err := p.renderGlassCard(ctx, c, calcCardTemplate, data, fallback, defaultCardViewportHeight); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}

func (p *plugin) handleReverse(ctx context.Context, c *sdk.Context, rawDiff, rawTarget string) (sdk.Result, error) {
	fallback := formatReverseRKS(rawDiff, rawTarget)
	diff, err := parseCalcNumber(rawDiff, false)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	target, err := parseCalcNumber(rawTarget, false)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	acc, possible, belowThreshold, err := reverseRKS(diff, target)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	data := calcCardData{
		ModeBadge:    "RKS 反推",
		ConstantText: fmt.Sprintf("%.1f", diff),
		ParamLabel:   "目标 RKS TARGET",
		ParamValue:   fmt.Sprintf("%.4f", target),
		CoverURI:     template.URL(p.helpBackground(ctx, c).URI),
	}
	switch {
	case !possible:
		data.ResultLabel = "达成状态"
		data.ResultValue = "无法达成"
		data.GradeBadge = "超出上限"
		data.GradeTone = "over"
		data.Note = fmt.Sprintf("目标 RKS（%.4f）高于谱面定数（%.1f），满分（100.00%%）最高可得 %.4f。", target, diff, diff)
	case belowThreshold:
		grade := calcGrade(acc)
		data.ResultLabel = "公式结果"
		data.ResultValue = fmt.Sprintf("%.2f%%", acc)
		data.GradeBadge = grade
		data.GradeTone = gradeTone(grade)
		data.Note = "提示：单曲需 ACC ≥ 70.00% 才会开始计分（低于 70% 时实际 RKS 为 0）。"
	default:
		grade := calcGrade(acc)
		data.ResultLabel = "所需 ACC"
		data.ResultValue = fmt.Sprintf("%.2f%%", acc)
		data.GradeBadge = grade
		data.GradeTone = gradeTone(grade)
	}
	if _, err := p.renderGlassCard(ctx, c, calcCardTemplate, data, fallback, defaultCardViewportHeight); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}

func (p *plugin) handleTable(ctx context.Context, c *sdk.Context, cfg Config, rawRange string) (sdk.Result, error) {
	rng, err := parseConstantRange(rawRange)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, "定数格式无效，请输入 1.0–18.0 的定数或区间，例如：#phi定数 15、#phi定数 15.5、#phi定数 14.5-15.5")
	}
	catalog := p.catalog.load(ctx, cfg)
	matches, remaining := filterChartsByConstant(catalog.Songs, rng, cfg.MaxTableResults)
	var builder strings.Builder
	var title string
	if rng.Exact {
		fmt.Fprintf(&builder, "Phigros 定数表（%.1f）", rng.Min)
		title = fmt.Sprintf("定数表 %.1f", rng.Min)
	} else {
		fmt.Fprintf(&builder, "Phigros 定数表（%.1f–%.1f）", rng.Min, rng.Max)
		title = fmt.Sprintf("定数表 %.1f – %.1f", rng.Min, rng.Max)
	}
	if len(matches) == 0 {
		builder.WriteString("\n未找到符合条件的谱面。")
		if catalog.FromFallback {
			fmt.Fprintf(&builder, "\n%s", fallbackCatalogNotice)
		}
		return pluginkit.ReplyText(ctx, c, builder.String())
	}
	rows := make([]tableCardRow, 0, len(matches))
	for index, item := range matches {
		composer := fallbackUnknown(item.Song.Composer)
		fmt.Fprintf(&builder, "\n%d. [%s %.1f] %s — %s", index+1, item.Difficulty, item.Chart.Constant, item.Song.Title, composer)
		rows = append(rows, tableCardRow{
			Index:        index + 1,
			Difficulty:   item.Difficulty,
			ConstantText: fmt.Sprintf("%.1f", item.Chart.Constant),
			Title:        item.Song.Title,
			Composer:     composer,
		})
	}
	remainingHint := ""
	if remaining > 0 {
		remainingHint = fmt.Sprintf("还有 %d 条谱面未显示（可在控制面调整 max_table_results）。", remaining)
		fmt.Fprintf(&builder, "\n%s", remainingHint)
	}
	fallbackNotice := ""
	if catalog.FromFallback {
		fallbackNotice = fallbackCatalogNotice
		fmt.Fprintf(&builder, "\n%s", fallbackCatalogNotice)
	}
	data := tableCardData{
		Title:          title,
		CountBadge:     fmt.Sprintf("展示 %d 条", len(matches)),
		Rows:           rows,
		RemainingHint:  remainingHint,
		FallbackNotice: fallbackNotice,
		CoverURI:       template.URL(p.helpBackground(ctx, c).URI),
	}
	if _, err := p.renderGlassCard(ctx, c, tableCardTemplate, data, builder.String(), tableCardViewportHeight(len(matches))); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}

func formatRandFilterBadge(rng *constantRange, difficulty string) string {
	parts := make([]string, 0, 2)
	if rng != nil {
		if rng.Exact {
			parts = append(parts, fmt.Sprintf("%.1f", rng.Min))
		} else {
			parts = append(parts, fmt.Sprintf("%.1f–%.1f", rng.Min, rng.Max))
		}
	}
	if difficulty != "" {
		parts = append(parts, difficulty)
	}
	if len(parts) == 0 {
		return "全曲库"
	}
	return strings.Join(parts, " · ")
}

func (p *plugin) handleRand(ctx context.Context, c *sdk.Context, cfg Config, arg1, arg2 string) (sdk.Result, error) {
	arg1 = strings.TrimSpace(arg1)
	arg2 = strings.TrimSpace(arg2)
	var rngPtr *constantRange
	difficulty := ""
	switch {
	case arg1 != "" && arg2 != "":
		parsed, err := parseConstantRange(arg1)
		if err != nil {
			return pluginkit.ReplyText(ctx, c, "定数范围无效，示例：#phi随机 14.5-15.5 IN")
		}
		rngPtr = &parsed
		if !diffRE.MatchString(arg2) {
			return pluginkit.ReplyText(ctx, c, "难度仅支持 EZ / HD / IN / AT，示例：#phi随机 14.5-15.5 IN")
		}
		difficulty = strings.ToUpper(arg2)
	case arg1 != "":
		if diffRE.MatchString(arg1) {
			difficulty = strings.ToUpper(arg1)
		} else {
			parsed, err := parseConstantRange(arg1)
			if err != nil {
				return pluginkit.ReplyText(ctx, c, "参数无效，示例：#phi随机、#phi随机 IN、#phi随机 14.5-15.5、#phi随机 14.5-15.5 IN")
			}
			rngPtr = &parsed
		}
	}
	catalog := p.catalog.load(ctx, cfg)
	picked, ok := pickRandomChart(catalog.Songs, rngPtr, difficulty, nil)
	if !ok {
		msg := "当前曲库中没有符合条件的谱面。"
		if catalog.FromFallback {
			msg += "\n" + fallbackCatalogNotice
		}
		return pluginkit.ReplyText(ctx, c, msg)
	}
	composer := fallbackUnknown(picked.Song.Composer)
	charter := fallbackUnknown(picked.Chart.Charter)
	var builder strings.Builder
	if picked.Chart.Notes > 0 {
		fmt.Fprintf(&builder, "Phigros 随机抽曲\n曲目：%s\n谱面：%s %.1f · %d notes\n曲师：%s · 谱师：%s",
			picked.Song.Title,
			picked.Difficulty,
			picked.Chart.Constant,
			picked.Chart.Notes,
			composer,
			charter,
		)
	} else {
		fmt.Fprintf(&builder, "Phigros 随机抽曲\n曲目：%s\n谱面：%s %.1f\n曲师：%s · 谱师：%s",
			picked.Song.Title,
			picked.Difficulty,
			picked.Chart.Constant,
			composer,
			charter,
		)
	}
	fallbackNotice := ""
	if catalog.FromFallback {
		fallbackNotice = fallbackCatalogNotice
		fmt.Fprintf(&builder, "\n%s", fallbackCatalogNotice)
	}
	coverURI := p.catalog.LoadCoverDataURI(ctx, cfg, picked.Song)
	data := randCardData{
		FilterBadge:    formatRandFilterBadge(rngPtr, difficulty),
		Title:          picked.Song.Title,
		Difficulty:     picked.Difficulty,
		ConstantText:   fmt.Sprintf("%.1f", picked.Chart.Constant),
		Notes:          picked.Chart.Notes,
		Composer:       composer,
		Charter:        charter,
		Chapter:        fallbackDash(picked.Song.Chapter),
		BPM:            fallbackDash(picked.Song.BPM),
		FallbackNotice: fallbackNotice,
		CoverURI:       template.URL(coverURI),
	}
	if _, err := p.renderGlassCard(ctx, c, randCardTemplate, data, builder.String(), defaultCardViewportHeight); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}

// saveStoreUserID resolves the per-user binding scope: the event's sender
// UserID, falling back to the runtime user. Private and group calls from the
// same account share one binding.
func saveStoreUserID(c *sdk.Context) int64 {
	if c == nil {
		return 0
	}
	if c.Event != nil && c.Event.UserID != 0 {
		return c.Event.UserID
	}
	return c.Runtime.UserID
}

// handleBind validates a TapTap session token, pulls the cloud save once and
// stores the token plus the first snapshot under the caller's UserID. The raw
// token is never echoed; replies only contain a masked hint, and group-chat
// callers get an extra warning.
func (p *plugin) handleBind(ctx context.Context, c *sdk.Context, cfg Config, rawToken string) (sdk.Result, error) {
	token := strings.TrimSpace(rawToken)
	if !validSessionToken(token) {
		return pluginkit.ReplyText(ctx, c, "sessionToken 格式无效：应为 16–128 位字母数字，请重新获取后再试。")
	}
	if c.Store == nil {
		return pluginkit.ReplyText(ctx, c, "插件存储未就绪，暂时无法保存绑定。")
	}
	if p.saveClient == nil || p.catalog == nil {
		return pluginkit.ReplyText(ctx, c, "云存档客户端未就绪，请稍后重试。")
	}
	userID := saveStoreUserID(c)
	if userID <= 0 {
		return pluginkit.ReplyText(ctx, c, "无法识别当前用户，暂时无法绑定。")
	}
	data, err := p.saveClient.fetchCloudSave(ctx, cfg, token)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, "绑定失败："+describeSaveError(err))
	}
	catalog := p.catalog.load(ctx, cfg)
	result := computeB30(data.Records, catalog.Songs)
	if err := storeSessionToken(ctx, c.Store, userID, token); err != nil {
		return pluginkit.ReplyText(ctx, c, "绑定失败：写入插件存储出错，请稍后重试。")
	}
	if err := storeSaveSnapshot(ctx, c.Store, userID, buildSaveSnapshot(data, result, p.nowFn())); err != nil {
		_ = clearSaveBinding(ctx, c.Store, userID)
		return pluginkit.ReplyText(ctx, c, "绑定失败：存档快照写入插件存储出错，请稍后重试。")
	}
	var builder strings.Builder
	builder.WriteString("Phigros 云存档绑定成功\n")
	fmt.Fprintf(&builder, "sessionToken：%s（已脱敏保存至插件存储）\n", maskSessionToken(token))
	fmt.Fprintf(&builder, "玩家：%s\n", displayNickname(data))
	fmt.Fprintf(&builder, "总 RKS：%.4f（P3 均值 %.4f · B27 均值 %.4f）\n", result.TotalRKS, result.P3Mean, result.B27Mean)
	fmt.Fprintf(&builder, "挑战模式：%s · Data：%s · 存档时间：%s", formatChallengeModeRank(playerChallengeRank(data)), formatSaveMoney(data.Progress.Money), data.UpdatedAtText)
	if c.Event != nil && c.Event.MessageType == "group" {
		builder.WriteString("\n⚠️ 当前为群聊环境：请勿在群内暴露 sessionToken，建议尽快撤回含 token 的消息并改用私聊重新绑定。")
	}
	return pluginkit.ReplyText(ctx, c, builder.String())
}

// handleUnbind deletes the caller's stored token and snapshot cache.
func (p *plugin) handleUnbind(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c.Store == nil {
		return pluginkit.ReplyText(ctx, c, "插件存储未就绪，暂时无法操作绑定。")
	}
	userID := saveStoreUserID(c)
	if userID <= 0 {
		return pluginkit.ReplyText(ctx, c, "无法识别当前用户。")
	}
	if err := clearSaveBinding(ctx, c.Store, userID); err != nil {
		return pluginkit.ReplyText(ctx, c, "解绑失败：清理插件存储出错，请稍后重试。")
	}
	return pluginkit.ReplyText(ctx, c, "已解除 TapTap 云存档绑定，并清除本用户的 sessionToken 与存档快照缓存。")
}

// handleUpdate re-fetches the cloud save and reports the RKS delta against the
// cached snapshot.
func (p *plugin) handleUpdate(ctx context.Context, c *sdk.Context, cfg Config) (sdk.Result, error) {
	if c.Store == nil {
		return pluginkit.ReplyText(ctx, c, "插件存储未就绪，暂时无法更新云存档。")
	}
	userID := saveStoreUserID(c)
	if userID <= 0 {
		return pluginkit.ReplyText(ctx, c, "无法识别当前用户。")
	}
	token, ok, err := loadStoredSessionToken(ctx, c.Store, userID)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, "读取绑定信息失败，请稍后重试。")
	}
	if !ok {
		return pluginkit.ReplyText(ctx, c, "尚未绑定 TapTap sessionToken，请先私聊发送：#phi绑定 <sessionToken>")
	}
	if p.saveClient == nil || p.catalog == nil {
		return pluginkit.ReplyText(ctx, c, "云存档客户端未就绪，请稍后重试。")
	}
	data, err := p.saveClient.fetchCloudSave(ctx, cfg, token)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, "更新失败："+describeSaveError(err))
	}
	catalog := p.catalog.load(ctx, cfg)
	result := computeB30(data.Records, catalog.Songs)
	previous, hasPrevious := loadSaveSnapshot(ctx, c.Store, userID)
	_ = storeSaveSnapshot(ctx, c.Store, userID, buildSaveSnapshot(data, result, p.nowFn()))
	var builder strings.Builder
	builder.WriteString("Phigros 云存档更新\n")
	fmt.Fprintf(&builder, "玩家：%s · 存档时间：%s\n", displayNickname(data), data.UpdatedAtText)
	if !hasPrevious {
		fmt.Fprintf(&builder, "首次同步：总 RKS %.4f（P3 均值 %.4f · B27 均值 %.4f）", result.TotalRKS, result.P3Mean, result.B27Mean)
		return pluginkit.ReplyText(ctx, c, builder.String())
	}
	delta := result.TotalRKS - previous.RKS
	if math.Abs(delta) < 0.00005 {
		fmt.Fprintf(&builder, "RKS 无变化：%.4f（P3 均值 %.4f · B27 均值 %.4f）", result.TotalRKS, result.P3Mean, result.B27Mean)
		return pluginkit.ReplyText(ctx, c, builder.String())
	}
	fmt.Fprintf(&builder, "RKS 变化：%.4f → %.4f（%+.4f）\n", previous.RKS, result.TotalRKS, delta)
	fmt.Fprintf(&builder, "P3 均值：%.4f → %.4f · B27 均值：%.4f → %.4f", previous.P3Mean, result.P3Mean, previous.B27Mean, result.B27Mean)
	return pluginkit.ReplyText(ctx, c, builder.String())
}

// handleB30 renders the crystal-glass B30 card from the bound cloud save and
// falls back to a plain-text summary when rendering is unavailable.
func (p *plugin) handleB30(ctx context.Context, c *sdk.Context, cfg Config) (sdk.Result, error) {
	if c.Store == nil {
		return pluginkit.ReplyText(ctx, c, "插件存储未就绪，暂时无法查分。")
	}
	userID := saveStoreUserID(c)
	if userID <= 0 {
		return pluginkit.ReplyText(ctx, c, "无法识别当前用户。")
	}
	token, ok, err := loadStoredSessionToken(ctx, c.Store, userID)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, "读取绑定信息失败，请稍后重试。")
	}
	if !ok {
		return pluginkit.ReplyText(ctx, c, "尚未绑定 TapTap sessionToken，请先私聊发送：#phi绑定 <sessionToken>")
	}
	if p.saveClient == nil || p.catalog == nil {
		return pluginkit.ReplyText(ctx, c, "云存档客户端未就绪，请稍后重试。")
	}
	data, err := p.saveClient.fetchCloudSave(ctx, cfg, token)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, "查分失败："+describeSaveError(err))
	}
	catalog := p.catalog.load(ctx, cfg)
	result := computeB30(data.Records, catalog.Songs)
	_ = storeSaveSnapshot(ctx, c.Store, userID, buildSaveSnapshot(data, result, p.nowFn()))
	backdrop := template.URL(p.helpBackground(ctx, c).URI)
	card := buildB30CardData(data, result, p.b30CoverResolver(cfg), backdrop)
	return p.renderB30Card(ctx, c, card, formatB30Text(data, result))
}
