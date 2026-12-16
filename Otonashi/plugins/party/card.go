package party

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// The constants below mirror assets/card.css exactly. Every list row has a
// fixed height, and the story card height is derived from wrapCount so the
// Go height passed to go-render always matches the captured .card box.
const (
	cardWidth  = 760
	cardScale  = 2
	cardMargin = 24

	cardGlassPadTop    = 22
	cardGlassPadBottom = 18
	cardGlassBorder    = 2
	cardHeadH          = 56
	cardSummaryH       = 48 // 16 margin-top + 20 line + 12 margin-bottom
	cardFooterH        = 32 // 16 margin-top + 16 line
	cardRowHeight      = 56
	diceRowHeight      = 64
	cardRowGap         = 6
	helpRowCount       = 8

	storyGap         = 8
	storyBlockPadV   = 12
	storyBlockBorder = 1
	storyHeadH       = 16
	storyHeadGap     = 4
	storyTextFont    = 15.0
	storyTextLineH   = 24
	storyTextWidth   = 632 // 662 - 2*14 padding - 2*1 border

	storyMetaPadV  = 10
	storyMetaFont  = 12.5
	storyMetaLineH = 20
	storyMetaGap   = 4
)

//go:embed assets/card.css assets/dice.html assets/score.html assets/story.html
var cardAssets embed.FS

type cardSet struct {
	style     string
	templates map[string]*sdk.HTMLTemplate
}

func parsePartyCards() (*cardSet, error) {
	style, err := cardAssets.ReadFile("assets/card.css")
	if err != nil {
		return nil, fmt.Errorf("party: read card style: %w", err)
	}
	set := &cardSet{style: string(style), templates: map[string]*sdk.HTMLTemplate{}}
	for _, kind := range []string{"dice", "score", "story"} {
		page, err := cardAssets.ReadFile("assets/" + kind + ".html")
		if err != nil {
			return nil, fmt.Errorf("party: read %s template: %w", kind, err)
		}
		parsed, err := sdk.ParseHTMLTemplate("party."+kind, string(page))
		if err != nil {
			return nil, fmt.Errorf("party: parse %s template: %w", kind, err)
		}
		set.templates[kind] = parsed
	}
	help, parseErr := sdk.ParseHTMLTemplate("party.help", pluginkit.GlassHelpHTML)
	if parseErr != nil {
		return nil, fmt.Errorf("party: parse help template: %w", parseErr)
	}
	set.templates["help"] = help
	return set, nil
}

// cardChrome carries the shared frame data. HasHero and HeroCSS mirror the
// anime plugin's whitelist so the injected CSS can never contain untrusted
// characters.
type cardChrome struct {
	Style         template.CSS
	BackgroundURI string
	Height        int
	Kicker        string
	Title         string
	Badge         string
	Summary       string
	FooterLeft    string
	FooterRight   string
}

func (v cardChrome) HasHero() bool {
	return validDataURI(strings.TrimSpace(v.BackgroundURI))
}

func (v cardChrome) HeroCSS() template.CSS {
	uri := strings.TrimSpace(v.BackgroundURI)
	if !validDataURI(uri) {
		return template.CSS(".hero-bg { background-image: none; }")
	}
	return template.CSS(".hero-bg { background-image: url(\"" + uri + "\"); }")
}

type cardView interface {
	chrome() *cardChrome
}

func validDataURI(uri string) bool {
	if len(uri) == 0 || len(uri) > 12<<20 {
		return false
	}
	const marker = ";base64,"
	index := strings.Index(uri, marker)
	if index < 0 {
		return false
	}
	switch uri[:index] {
	case "data:image/png", "data:image/jpeg", "data:image/gif", "data:image/webp":
	default:
		return false
	}
	payload := uri[index+len(marker):]
	if payload == "" {
		return false
	}
	for _, r := range payload {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case r == '+', r == '/', r == '=':
		default:
			return false
		}
	}
	return true
}

func cardFixedHeight() int {
	return 2*cardMargin + cardGlassBorder + cardGlassPadTop + cardGlassPadBottom + cardHeadH + cardSummaryH + cardFooterH
}

func stackHeight(count, item, gap int) int {
	if count <= 0 {
		return 0
	}
	return count*item + (count-1)*gap
}

// cardRow is the shared row model for the score and trivia result cards.
type cardRow struct {
	Rank      int
	Name      string
	Detail    string
	Value     string
	Top       bool
	Highlight bool
}

// --- Help card -----------------------------------------------------------------

type helpCardRow struct {
	Tag   string
	Title string
	Desc  string
}

type helpCardView struct {
	cardChrome
	Rows []helpCardRow
}

func (v *helpCardView) chrome() *cardChrome { return &v.cardChrome }

func helpCardHeight() int {
	return cardFixedHeight() + stackHeight(helpRowCount, cardRowHeight, cardRowGap)
}

func enabledGameNames(cfg Config) []string {
	var names []string
	if cfg.DiceEnabled {
		names = append(names, "大话骰")
	}
	if cfg.GuessEnabled {
		names = append(names, "你说我猜")
	}
	if cfg.TriviaEnabled {
		names = append(names, "一站到底")
	}
	if cfg.StoryEnabled {
		names = append(names, "故事接龙")
	}
	return names
}

func helpSummary(cfg Config) string {
	picture := "开启"
	if !cfg.UsePicture {
		picture = "关闭（纯文本）"
	}
	names := enabledGameNames(cfg)
	if len(names) == 0 {
		return "分玩法已全部关闭 · 图片卡片：" + picture
	}
	return "已开启：" + strings.Join(names, " / ") + " · 图片卡片：" + picture
}

func buildHelpCardView(cfg Config) *helpCardView {
	rows := []helpCardRow{
		{Tag: "骰", Title: "大话骰", Desc: "#发起/#加入/#开始；#叫 3个4斋，#开蛊结算，私聊 #看骰子"},
		{Tag: "猜", Title: "你说我猜", Desc: "#发起/#加入/#开始；私聊 #看题目，#猜 答案，#换词，#跳过本词"},
		{Tag: "答", Title: "一站到底", Desc: "#发起/#加入/#开始；20 秒内 #答 A/B/C/D，答错淘汰，站神战绩卡"},
		{Tag: "写", Title: "故事接龙", Desc: "#发起/#加入/#开始；轮到者 #续写 4–160 字，完结出故事合集卡"},
		{Tag: "厅", Title: "大厅流程", Desc: "发起 → 加入 → 开始；你说我猜/故事接龙 2–8 人，一站到底 2–10 人"},
		{Tag: "私", Title: "私聊兜底", Desc: "大话骰 #看骰子、你说我猜 #看题目 请私聊我查看，避免群内泄密"},
		{Tag: "图", Title: "图片与原图", Desc: "回复卡片发 #查看原图；控制面 use_picture 可关闭图片并回退纯文本"},
		{Tag: "控", Title: "分玩法开关", Desc: "控制面可分别开关四种玩法，或按群禁用整个派对插件"},
	}
	return &helpCardView{
		cardChrome: cardChrome{
			Height:      helpCardHeight(),
			Kicker:      "PARTY GUIDE",
			Title:       "派对帮助",
			Badge:       "群聊游艺",
			Summary:     helpSummary(cfg),
			FooterLeft:  "OTONASHI · 音无",
			FooterRight: "群聊派对 · 回复卡片 #查看原图",
		},
		Rows: rows,
	}
}

func helpText(cfg Config) string {
	names := enabledGameNames(cfg)
	state := strings.Join(names, " / ")
	if state == "" {
		state = "无（请在控制面开启）"
	}
	picture := "开启"
	if !cfg.UsePicture {
		picture = "关闭（纯文本模式）"
	}
	return strings.Join([]string{
		"【派对帮助】群聊游艺指南",
		"· 大话骰：#发起大话骰 / #加入大话骰 / #开始大话骰；#叫 3个4斋（或 #叫骰 3 个 4 飞）；#开蛊结算；私聊 #看骰子；#大话骰规则 查看规则",
		"· 你说我猜：#发起你说我猜 / #加入你说我猜 / #开始你说我猜；出题人私聊 #看题目、#换词；群内 #猜 <答案>；#跳过本词",
		"· 一站到底：#发起一站到底 / #加入一站到底 / #开始一站到底；仅在当前顺位发送 #答 A/B/C/D（20 秒/题），答错淘汰",
		"· 故事接龙：#发起故事接龙 / #加入故事接龙 / #开始故事接龙；轮到者发送 #续写 <4–160 字>；每人 2 轮或满 12 段完结出合集卡",
		"· 结束：各玩法发送 #结束大话骰 / #结束你说我猜 / #结束一站到底 / #结束故事接龙（发起者或管理员）",
		"· 原图：回复派对卡片发送 #查看原图 获取未压缩背景原图",
		fmt.Sprintf("· 当前开启：%s · 图片卡片：%s", state, picture),
	}, "\n")
}

// --- Dice result card ----------------------------------------------------------

type diceCardRow struct {
	Rank   int
	Name   string
	Detail string
	Dice   [dicePerPlayer]int
	Value  string
	Win    bool
	Top    bool
}

type diceCardView struct {
	cardChrome
	Rows []diceCardRow
}

func (v *diceCardView) chrome() *cardChrome { return &v.cardChrome }

func diceCardHeight(rowCount int) int {
	return cardFixedHeight() + stackHeight(rowCount, diceRowHeight, cardRowGap)
}

func buildDiceResultView(game diceGame, bid diceBid, hits int, bidderWon bool, winnerID int64, winnerName string, openerID int64) *diceCardView {
	rows := make([]diceCardRow, 0, len(game.Players))
	for index, player := range game.Players {
		role := "玩家"
		if player.UserID == bid.Player {
			role = "叫骰方"
		}
		if player.UserID == openerID {
			role = "开蛊方"
		}
		win := player.UserID == winnerID
		value := "负"
		if win {
			value = "胜"
		}
		rows = append(rows, diceCardRow{
			Rank:   index + 1,
			Name:   player.Name,
			Detail: role,
			Dice:   player.Dice,
			Value:  value,
			Win:    win,
			Top:    win,
		})
	}
	verdict := "开蛊方胜"
	if bidderWon {
		verdict = "叫骰方胜"
	}
	return &diceCardView{
		cardChrome: cardChrome{
			Height:      diceCardHeight(len(rows)),
			Kicker:      "LIAR'S DICE",
			Title:       "大话骰 · 结算",
			Badge:       verdict,
			Summary:     fmt.Sprintf("最后叫骰 %s · 命中 %d 颗（需 ≥ %d）· 胜者：%s", describeDiceBid(bid), hits, bid.Count, winnerName),
			FooterLeft:  "OTONASHI · 音无",
			FooterRight: "大话骰 · 私聊 #看骰子 兜底",
		},
		Rows: rows,
	}
}

func diceResultText(game diceGame, bid diceBid, hits int, bidderWon bool, verdict, winnerName string) string {
	var builder strings.Builder
	builder.WriteString("【大话骰 · 结算】\n")
	fmt.Fprintf(&builder, "最后叫骰：%s\n", describeDiceBid(bid))
	fmt.Fprintf(&builder, "开蛊结果：命中 %d 颗（需 ≥ %d 颗）· %s\n", hits, bid.Count, verdict)
	fmt.Fprintf(&builder, "胜者：%s\n", winnerName)
	for index, player := range game.Players {
		role := ""
		if player.UserID == bid.Player {
			role = "（叫骰方）"
		}
		result := "负"
		if bidderWon {
			if player.UserID == bid.Player {
				result = "胜"
			}
		} else if player.UserID != bid.Player {
			// Winner could be any non-bidder; display based on name as a hint.
			if player.Name == winnerName && player.UserID != bid.Player {
				result = "胜"
			}
		}
		fmt.Fprintf(&builder, "%d. %s%s：骰面 %s · %s\n", index+1, player.Name, role, diceString(player.Dice), result)
	}
	return strings.TrimRight(builder.String(), "\n")
}

// --- Generic score / trivia card -----------------------------------------------

type scoreCardView struct {
	cardChrome
	Rows []cardRow
}

func (v *scoreCardView) chrome() *cardChrome { return &v.cardChrome }

func scoreCardHeight(rowCount int) int {
	return cardFixedHeight() + stackHeight(rowCount, cardRowHeight, cardRowGap)
}

func buildScoreCardView(title, kicker, badge, summary string, rows []cardRow) *scoreCardView {
	return &scoreCardView{
		cardChrome: cardChrome{
			Height:      scoreCardHeight(len(rows)),
			Kicker:      kicker,
			Title:       title,
			Badge:       badge,
			Summary:     summary,
			FooterLeft:  "OTONASHI · 音无",
			FooterRight: "派对战报 · 回复卡片 #查看原图",
		},
		Rows: rows,
	}
}

// --- Story collection card ------------------------------------------------------

type storyCardSegmentView struct {
	Head  string
	Text  string
	Lines int
}

type storyCardView struct {
	cardChrome
	Opening          string
	Segments         []storyCardSegmentView
	ParticipantsLine string
	KeywordsLine     string
}

func (v *storyCardView) chrome() *cardChrome { return &v.cardChrome }

// wrapCount estimates how many CSS lines a break-all paragraph occupies. CJK
// and full-width runes occupy one em; ASCII occupies roughly 0.56 em, matching
// the measured mixed Chinese/English wrapping in Chromium (see notecard).
func wrapCount(text string, fontSize, letterSpacing, available float64) int {
	width := 0.0
	lines := 1
	for _, r := range text {
		glyph := fontSize * 0.56
		if r >= 0x2e80 {
			glyph = fontSize
		}
		glyph += letterSpacing
		if width > 0 && width+glyph > available {
			lines++
			width = 0
		}
		width += glyph
	}
	return lines
}

func storyBlockHeight(lines int) int {
	return 2*storyBlockPadV + 2*storyBlockBorder + storyHeadH + storyHeadGap + lines*storyTextLineH
}

func storyMetaHeight(lines int) int {
	return 2*storyMetaPadV + 2*storyBlockBorder + lines*storyMetaLineH + storyMetaGap
}

func storyCardHeight(openingLines, segmentCount, segmentLinesTotal, metaLines int) int {
	openingH := storyBlockHeight(openingLines)
	segmentH := 0
	if segmentCount > 0 {
		// Each segment is a block of fixed chrome plus its own wrapped lines.
		segmentH = segmentCount*(2*storyBlockPadV+2*storyBlockBorder+storyHeadH+storyHeadGap) + segmentLinesTotal*storyTextLineH
	}
	metaH := storyMetaHeight(metaLines)
	bodyH := openingH + segmentH + metaH + storyGap*(segmentCount+1)
	return cardFixedHeight() + bodyH
}

func buildStoryCardView(game storyGame) *storyCardView {
	openingLines := wrapCount(game.Opening, storyTextFont, 0, storyTextWidth)
	segments := make([]storyCardSegmentView, 0, len(game.Segments))
	segmentLinesTotal := 0
	var keywords []string
	for index, segment := range game.Segments {
		lines := wrapCount(segment.Text, storyTextFont, 0, storyTextWidth)
		segmentLinesTotal += lines
		head := fmt.Sprintf("#%d · %s · 「%s」", index+1, segment.Name, segment.Keyword)
		segments = append(segments, storyCardSegmentView{Head: head, Text: segment.Text, Lines: lines})
		keywords = append(keywords, "「"+segment.Keyword+"」")
	}
	var names []string
	for _, player := range game.Players {
		names = append(names, player.Name)
	}
	participantsLine := "参演｜" + strings.Join(names, "、")
	if len(keywords) == 0 {
		keywords = append(keywords, "（无）")
	}
	keywordsLine := "关键词｜" + strings.Join(keywords, " · ")
	metaLines := wrapCount(participantsLine, storyMetaFont, 0, storyTextWidth) + wrapCount(keywordsLine, storyMetaFont, 0, storyTextWidth)
	height := storyCardHeight(openingLines, len(segments), segmentLinesTotal, metaLines)
	return &storyCardView{
		cardChrome: cardChrome{
			Height:      height,
			Kicker:      "STORY CHAIN",
			Title:       "故事接龙 · 合集",
			Badge:       "完整故事",
			Summary:     fmt.Sprintf("共 %d 段 · %d 位参演者 · 关键词接力合集", len(game.Segments), len(game.Players)),
			FooterLeft:  "OTONASHI · 音无",
			FooterRight: "故事接龙 · 本局合集",
		},
		Opening:          game.Opening,
		Segments:         segments,
		ParticipantsLine: participantsLine,
		KeywordsLine:     keywordsLine,
	}
}

func storyText(game storyGame) string {
	var builder strings.Builder
	builder.WriteString("【故事接龙 · 合集】\n")
	builder.WriteString("开篇：" + game.Opening + "\n\n")
	for index, segment := range game.Segments {
		fmt.Fprintf(&builder, "#%d %s「%s」\n%s\n\n", index+1, segment.Name, segment.Keyword, segment.Text)
	}
	var names []string
	for _, player := range game.Players {
		names = append(names, player.Name)
	}
	var keywords []string
	for _, segment := range game.Segments {
		keywords = append(keywords, "「"+segment.Keyword+"」")
	}
	fmt.Fprintf(&builder, "参演者：%s\n", strings.Join(names, "、"))
	if len(keywords) > 0 {
		fmt.Fprintf(&builder, "关键词：%s", strings.Join(keywords, " · "))
	}
	return strings.TrimRight(builder.String(), "\n")
}

// --- Rendering and fallback -----------------------------------------------------

func sanitizeBackground(background BackgroundImage) BackgroundImage {
	if !validDataURI(strings.TrimSpace(background.URI)) {
		return BackgroundImage{}
	}
	return background
}

func (p *plugin) renderCardPage(kind string, view any, background BackgroundImage) (string, int, bool) {
	if p == nil || p.cards == nil {
		return "", 0, false
	}
	pageTemplate := p.cards.templates[kind]
	if pageTemplate == nil {
		return "", 0, false
	}
	cv, ok := view.(cardView)
	if !ok {
		return "", 0, false
	}
	chrome := cv.chrome()
	if chrome == nil || chrome.Height <= 0 {
		return "", 0, false
	}
	background = sanitizeBackground(background)
	chrome.Style = template.CSS(p.cards.style)
	chrome.BackgroundURI = background.URI
	page, err := pageTemplate.Render(view)
	if err != nil {
		return "", 0, false
	}
	return page, chrome.Height, true
}

func (p *plugin) renderCardImage(ctx context.Context, renderer sdk.Renderer, kind string, view any, background BackgroundImage) (sdk.Segment, bool) {
	if renderer == nil {
		return sdk.Segment{}, false
	}
	page, height, ok := p.renderCardPage(kind, view, background)
	if !ok {
		return sdk.Segment{}, false
	}
	outcome := renderer.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: page,
		Options: sdk.RenderOptions{
			Width:             cardWidth,
			Height:            height,
			DeviceScaleFactor: cardScale,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			OmitBackground:    true,
			CaptureSelector:   ".card",
		},
	})
	if outcome.Image == nil || len(outcome.Image.Data) == 0 {
		return sdk.Segment{}, false
	}
	segment, err := pluginkit.CompressCardTo(outcome.Image.Data, pluginkit.MaxCardBytes)
	if err != nil {
		return sdk.Segment{}, false
	}
	return segment, true
}

// sendCard renders and replies with the requested card, falling back to the
// equivalent plain text on every disabled or failed stage. After a successful
// send it stores the original background receipt for #查看原图.
func (p *plugin) sendCard(ctx context.Context, c *sdk.Context, cfg Config, kind string, view any, fallback string) (sdk.Result, error) {
	if !cfg.UsePicture || c == nil || c.Render == nil || p.cards == nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	background := sanitizeBackground(p.cardBackground(ctx, c))
	segment, ok := p.renderCardImage(ctx, c.Render, kind, view, background)
	if !ok {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	result, err := c.Reply(ctx, segment)
	if err != nil {
		return sdk.Stop, err
	}
	pluginkit.StoreCardOrigin(ctx, c, PluginID, result.MessageID, background.Original, background.OriginalMIME, background.URI != "")
	return sdk.Stop, nil
}

// sendTaskCard sends a card from the timer task. TaskContext has no Reply or
// user event, so the origin receipt records the group scope only (a synthetic
// context with the bot's own id as UserID is enough for group-scoped lookup).
// ctx is the per-item timeout context: the card attempt and the plain-text
// fallback each derive bounded budgets from it, and the fallback keeps its own
// reserved budget even after the card attempt consumes its share.
func (p *plugin) sendTaskCard(ctx context.Context, t *sdk.TaskContext, cfg Config, account, group int64, gameKind, kind string, view any, fallback string) error {
	if t == nil || t.Sender == nil {
		return errors.New("party: task sender unavailable")
	}
	preLimit, finalLimit := p.notifyLimits(ctx, true)
	sendText := func(budget time.Duration, limit time.Time) error {
		textCtx, cancel := p.contextWithDeadline(ctx, budget, limit)
		defer cancel()
		return p.sendGroupSegments(textCtx, t.Sender, account, group, sdk.Text(fallback))
	}
	if !cfg.UsePicture || t.Render == nil || p.cards == nil {
		return sendText(p.notifyBudget(), finalLimit)
	}
	cardCtx, cancelCard := p.contextWithDeadline(ctx, p.notifyBudget(), preLimit)
	background := sanitizeBackground(p.backgroundFor(cardCtx, account, group, 0, t.Store))
	segment, ok := p.renderCardImage(cardCtx, t.Render, kind, view, background)
	if !ok {
		cancelCard()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return sendText(p.fallbackBudget(), finalLimit)
	}
	result, err := t.Sender.SendMessage(cardCtx, sdk.Outgoing{
		AccountID: account, MessageType: "group", GroupID: group,
		Message: []sdk.Segment{segment},
	})
	if err == nil {
		originCtx := &sdk.Context{
			Event:   &sdk.Event{SelfID: account, MessageType: "group", GroupID: group, UserID: account},
			Runtime: sdk.RuntimeContext{AccountID: account, GroupID: group},
			Store:   t.Store,
		}
		pluginkit.StoreCardOrigin(cardCtx, originCtx, PluginID, result.MessageID, background.Original, background.OriginalMIME, background.URI != "")
		cancelCard()
		return nil
	}
	cancelCard()
	if ctx.Err() != nil {
		return err
	}
	textErr := sendText(p.fallbackBudget(), finalLimit)
	if textErr != nil {
		return errors.Join(err, textErr)
	}
	p.warn(gameKind+"-timeout-card", gameKind, err)
	return nil
}

func (p *plugin) sendTaskText(ctx context.Context, t *sdk.TaskContext, account, group int64, text string) error {
	if t == nil || t.Sender == nil {
		return errors.New("party: task sender unavailable")
	}
	return p.sendGroupSegments(ctx, t.Sender, account, group, sdk.Text(text))
}
