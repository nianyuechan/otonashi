package minigames

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// The constants below mirror assets/card.css exactly. Every card block has a
// fixed height so the Go model, the DOM .card box and the 2x PNG agree.
const (
	cardWidth  = 760
	cardScale  = 2
	cardMargin = 24

	glassBorderTotal = 2 // 1 px per side
	glassPadTop      = 22
	glassPadBottom   = 18
	headHeight       = 56
	summaryHeight    = 48 // 16 margin-top + 20 line + 12 margin-bottom
	footerHeight     = 32 // 16 margin-top + 16 line

	rowHeight   = 56
	rowGap      = 6
	emptyHeight = 114

	helpRowCount = 4

	bjCardWidth    = 62
	bjCardHeight   = 88
	bjCardGap      = 8
	bjCardsPerRow  = 9
	bjHandPadV     = 14
	bjHandBorder   = 1
	bjHandLabelH   = 20
	bjHandLabelGap = 8
	bjBlockGap     = 12
	bjStatusHeight = 66
	bjBoardTopN    = 10

	scStageChrome = 26 // 2*12 padding + 2*1 border of .color-stage

	tableBlockGap    = 12
	tableRowPadV     = 10
	tableRowBorder   = 1
	tableRowGap      = 8
	tableCardH       = 46
	tableCardGap     = 4
	tableCardsPerRow = 5
	tableNoteHeight  = 66
)

var scGridHeights = map[int]int{
	2:  248,
	3:  316,
	4:  368,
	5:  402,
	6:  424,
	7:  454,
	8:  456,
	9:  498,
	10: 525,
	11: 545,
	12: 571,
	13: 581,
	14: 598,
	15: 626,
	16: 636,
}

//go:embed assets/card.css assets/blackjack.html assets/bj_table.html assets/seecolor.html assets/sc_board.html
var cardAssets embed.FS

var cardStyle, cardTemplates, cardTemplateErr = loadMinigamesCards()

func loadMinigamesCards() (string, map[string]*sdk.HTMLTemplate, error) {
	style, err := cardAssets.ReadFile("assets/card.css")
	if err != nil {
		return "", nil, fmt.Errorf("minigames: read card style: %w", err)
	}
	templates := map[string]*sdk.HTMLTemplate{}
	for _, kind := range []string{"blackjack", "bj_table", "seecolor", "sc_board"} {
		page, err := cardAssets.ReadFile("assets/" + kind + ".html")
		if err != nil {
			return string(style), nil, fmt.Errorf("minigames: read %s template: %w", kind, err)
		}
		parsed, err := sdk.ParseHTMLTemplate("minigames."+kind, string(page))
		if err != nil {
			return string(style), nil, fmt.Errorf("minigames: parse %s template: %w", kind, err)
		}
		templates[kind] = parsed
	}
	help, parseErr := sdk.ParseHTMLTemplate("minigames.help", pluginkit.GlassHelpHTML)
	if parseErr != nil {
		return string(style), nil, fmt.Errorf("minigames: parse help template: %w", parseErr)
	}
	templates["help"] = help
	return string(style), templates, nil
}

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
	return 2*cardMargin + glassBorderTotal + glassPadTop + glassPadBottom + headHeight + summaryHeight + footerHeight
}

func stackHeight(count, item, gap int) int {
	if count <= 0 {
		return 0
	}
	return count*item + (count-1)*gap
}

// --- Help card -------------------------------------------------------------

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
	return cardFixedHeight() + stackHeight(helpRowCount, rowHeight, rowGap)
}

func buildHelpCardView(cfg Config) *helpCardView {
	_ = cfg
	rows := []helpCardRow{
		{Tag: "拳", Title: "#猜拳", Desc: "20 秒内回复 石头 / 剪刀 / 布，纯文本快回"},
		{Tag: "忆", Title: "#练习记忆力 / #记忆提问", Desc: "记住 10 个数字，10 秒后提问，#我猜 <三位数> 作答"},
		{Tag: "21", Title: "#21点 / #多人21点", Desc: "#加入21点 / #开始21点 群内 2–6 人同桌；单人随时对战庄家，#21点战绩 查看累计"},
		{Tag: "色", Title: "#给我点颜色看看 / #块 N", Desc: "找出唯一异色块，进行中直接发编号或 #块 N，#色榜 查看最高分，45–60 秒闲置结算"},
	}
	return &helpCardView{
		cardChrome: cardChrome{
			Height:      helpCardHeight(),
			Kicker:      "MINIGAMES",
			Title:       "小游戏帮助",
			Badge:       "休闲玩法",
			Summary:     "回复卡片发送 #查看原图 · 控制面可分别开关四种玩法 · 图片卡片可关闭回退文本",
			FooterLeft:  "OTONASHI · 音无",
			FooterRight: "MINIGAMES · 休闲小游戏",
		},
		Rows: rows,
	}
}

// --- Blackjack card --------------------------------------------------------

type bjFace struct {
	Rank   string
	Suit   string
	Red    bool
	Hidden bool
}

type blackjackCardView struct {
	cardChrome
	DealerCards []bjFace
	PlayerCards []bjFace
	DealerTotal string
	PlayerTotal string
	StatusLine  string
	HintLine    string
}

func (v *blackjackCardView) chrome() *cardChrome { return &v.cardChrome }

func bjHandRows(count int) int {
	if count <= 0 {
		return 1
	}
	return (count + bjCardsPerRow - 1) / bjCardsPerRow
}

func bjHandCardsHeight(count int) int {
	rows := bjHandRows(count)
	return rows*bjCardHeight + (rows-1)*bjCardGap
}

func bjHandBlockHeight(count int) int {
	return 2*bjHandPadV + 2*bjHandBorder + bjHandLabelH + bjHandLabelGap + bjHandCardsHeight(count)
}

func blackjackHeight(game blackjackGame) int {
	return cardFixedHeight() + bjHandBlockHeight(len(game.Dealer)) + bjBlockGap +
		bjHandBlockHeight(len(game.Player)) + bjBlockGap + bjStatusHeight
}

func bjFaces(cards []card) []bjFace {
	faces := make([]bjFace, 0, len(cards))
	for _, c := range cards {
		faces = append(faces, bjFace{Rank: c.Rank, Suit: c.Suit, Red: c.IsRed()})
	}
	return faces
}

func buildBlackjackCardView(game blackjackGame) *blackjackCardView {
	dealerFaces := make([]bjFace, 0, len(game.Dealer))
	for index, c := range game.Dealer {
		if index == 1 && !game.Revealed && len(game.Dealer) >= 2 {
			dealerFaces = append(dealerFaces, bjFace{Hidden: true})
			continue
		}
		dealerFaces = append(dealerFaces, bjFace{Rank: c.Rank, Suit: c.Suit, Red: c.IsRed()})
	}
	playerFaces := bjFaces(game.Player)
	playerScore, _ := handValue(game.Player)
	dealerScore, _ := handValue(game.Dealer)
	playerTotal := fmt.Sprintf("%d 点", playerScore)
	dealerTotal := fmt.Sprintf("%d 点", dealerScore)
	if !game.Revealed {
		visible := 0
		if len(game.Dealer) > 0 {
			visible, _ = handValue(game.Dealer[:1])
		}
		dealerTotal = fmt.Sprintf("明牌 %d 点 + 暗牌", visible)
	}
	badge := "进行中"
	statusLine := "轮到你了：发送 #叫牌 要牌，或 #停牌 开牌。"
	hintLine := "五张未爆为五小龙，起手两张 21 点为黑杰克。"
	if game.State == "finished" {
		badge = bjResultLabel(game.Result)
		hintLine = "发送 #21点 再来一局，或 #21点战绩 查看累计。"
		switch game.Result {
		case "blackjack":
			statusLine = "黑杰克！起手 21 点，你直接获胜。"
		case "five_dragon":
			statusLine = "五小龙！五张未爆，你赢了。"
		case "player_win":
			if dealerScore > 21 {
				statusLine = fmt.Sprintf("玩家胜：庄家爆牌（%d 点），你 %d 点。", dealerScore, playerScore)
			} else {
				statusLine = fmt.Sprintf("玩家胜：你 %d 点，庄家 %d 点。", playerScore, dealerScore)
			}
		case "dealer_win":
			if playerScore > 21 {
				statusLine = fmt.Sprintf("庄家胜：你爆牌（%d 点）。", playerScore)
			} else {
				statusLine = fmt.Sprintf("庄家胜：你 %d 点，庄家 %d 点。", playerScore, dealerScore)
			}
		case "push":
			statusLine = fmt.Sprintf("平局：双方都是 %d 点。", playerScore)
		default:
			statusLine = "本局已结束。"
		}
	}
	return &blackjackCardView{
		cardChrome: cardChrome{
			Height:      blackjackHeight(game),
			Kicker:      "BLACKJACK 21",
			Title:       "21点",
			Badge:       badge,
			Summary:     "庄家 17 点停牌 · 五张未爆为五小龙 · 起手 21 点为黑杰克",
			FooterLeft:  "OTONASHI · 音无",
			FooterRight: "21点 · 回复卡片 #查看原图",
		},
		DealerCards: dealerFaces,
		PlayerCards: playerFaces,
		DealerTotal: dealerTotal,
		PlayerTotal: playerTotal,
		StatusLine:  statusLine,
		HintLine:    hintLine,
	}
}

// --- Multiplayer blackjack table card --------------------------------------

type bjTableRowView struct {
	Seat   int
	Name   string
	Cards  []bjFace
	Points string
	Pill   string
	Active bool
	Winner bool
}

type blackjackTableCardView struct {
	cardChrome
	DealerCards []bjFace
	DealerTotal string
	Rows        []bjTableRowView
	NoteLine1   string
	NoteLine2   string
}

func (v *blackjackTableCardView) chrome() *cardChrome { return &v.cardChrome }

func tableCardRows(count int) int {
	if count <= 0 {
		return 1
	}
	return (count + tableCardsPerRow - 1) / tableCardsPerRow
}

func tableCardsHeight(count int) int {
	rows := tableCardRows(count)
	return rows*tableCardH + (rows-1)*tableCardGap
}

func tableRowHeight(count int) int {
	return 2*tableRowPadV + 2*tableRowBorder + tableCardsHeight(count)
}

func tablePlayersHeight(players []bjTablePlayer) int {
	if len(players) == 0 {
		return 0
	}
	total := 0
	for _, player := range players {
		total += tableRowHeight(len(player.Cards))
	}
	total += (len(players) - 1) * tableRowGap
	return total
}

func blackjackTableHeight(table blackjackTable) int {
	return cardFixedHeight() + bjHandBlockHeight(len(table.Dealer)) + tableBlockGap +
		tablePlayersHeight(table.Players) + tableBlockGap + tableNoteHeight
}

func buildBlackjackTableView(table blackjackTable) *blackjackTableCardView {
	dealerFaces := make([]bjFace, 0, len(table.Dealer))
	for index, c := range table.Dealer {
		if index == 1 && !table.Revealed && len(table.Dealer) >= 2 {
			dealerFaces = append(dealerFaces, bjFace{Hidden: true})
			continue
		}
		dealerFaces = append(dealerFaces, bjFace{Rank: c.Rank, Suit: c.Suit, Red: c.IsRed()})
	}
	dealerScore, _ := handValue(table.Dealer)
	dealerTotal := fmt.Sprintf("%d 点", dealerScore)
	if !table.Revealed {
		visible := 0
		if len(table.Dealer) > 0 {
			visible, _ = handValue(table.Dealer[:1])
		}
		dealerTotal = fmt.Sprintf("明牌 %d 点 + 暗牌", visible)
	}
	badge := "多人21点"
	summary := ""
	switch table.State {
	case "lobby":
		badge = "等待加入"
		summary = fmt.Sprintf("等待玩家加入 · %d/%d 人 · 发送 #加入21点", len(table.Players), bjTableMaxPlayers)
	case "playing":
		badge = fmt.Sprintf("第 %d 位回合", table.Turn+1)
		if table.Turn >= 0 && table.Turn < len(table.Players) {
			summary = fmt.Sprintf("轮到 %s 操作 · 45 秒内发送 #叫牌 或 #停牌", tablePlayerName(table.Players[table.Turn], table.Turn))
		} else {
			summary = "等待玩家操作 · 45 秒内发送 #叫牌 或 #停牌"
		}
	case "finished":
		badge = "全桌结算"
		summary = fmt.Sprintf("全桌结算完成 · 共 %d 位玩家", len(table.Players))
	}
	rows := make([]bjTableRowView, 0, len(table.Players))
	for index, player := range table.Players {
		score, _ := handValue(player.Cards)
		rows = append(rows, bjTableRowView{
			Seat:   index + 1,
			Name:   tablePlayerName(player, index),
			Cards:  bjFaces(player.Cards),
			Points: fmt.Sprintf("%d 点", score),
			Pill:   tablePlayerStateLabel(table, index),
			Active: table.State == "playing" && index == table.Turn,
			Winner: tablePlayerWinner(table, index),
		})
	}
	note1 := ""
	note2 := ""
	switch table.State {
	case "playing":
		note1 = "当前玩家发送 #叫牌 继续要牌，或 #停牌 停牌开牌。"
		if table.TimeoutNote != "" {
			note2 = table.TimeoutNote + " · 请下一位继续操作。"
		} else {
			note2 = "45 秒未操作自动停牌；发起者/管理员可发送 #结束多人21点。"
		}
	case "finished":
		if table.Revealed {
			note1 = fmt.Sprintf("全桌结算完成 · 庄家 %d 点", dealerScore)
		} else {
			note1 = "全桌结算完成"
		}
		if table.TimeoutNote != "" {
			note2 = table.TimeoutNote
		} else {
			note2 = "发送 #多人21点 再来一桌，或 #21点战绩 查看累计。"
		}
	default:
		note1 = "等待玩家加入，房主/已入座玩家发送 #开始21点 开局。"
		note2 = fmt.Sprintf("2–6 人同桌 · 当前 %d/%d 人 · 发送 #加入21点", len(table.Players), bjTableMaxPlayers)
	}
	return &blackjackTableCardView{
		cardChrome: cardChrome{
			Height:      blackjackTableHeight(table),
			Kicker:      "BLACKJACK TABLE",
			Title:       "多人21点",
			Badge:       badge,
			Summary:     summary,
			FooterLeft:  "OTONASHI · 音无",
			FooterRight: "21点多人桌 · 回复卡片 #查看原图",
		},
		DealerCards: dealerFaces,
		DealerTotal: dealerTotal,
		Rows:        rows,
		NoteLine1:   note1,
		NoteLine2:   note2,
	}
}

// --- Seecolor grid card ----------------------------------------------------

type scTileView struct {
	Number int
	Diff   bool
}

type seecolorCardView struct {
	cardChrome
	Side  int
	Base  [3]uint8
	Diff  [3]uint8
	Tiles []scTileView
}

func (v *seecolorCardView) chrome() *cardChrome { return &v.cardChrome }

// GridCSS is the only dynamic colour rule injected into the template. Both
// colours come from uint8 integers, so no untrusted text can reach CSS.
func (v seecolorCardView) GridCSS() template.CSS {
	return template.CSS(fmt.Sprintf(
		".tile-base { background-color: rgb(%d, %d, %d); } .tile-diff { background-color: rgb(%d, %d, %d); }",
		v.Base[0], v.Base[1], v.Base[2], v.Diff[0], v.Diff[1], v.Diff[2]))
}

func seeColorCardHeight(side int) int {
	gridHeight, ok := scGridHeights[side]
	if !ok {
		gridHeight = scGridHeights[16]
	}
	return cardFixedHeight() + scStageChrome + gridHeight
}

func buildSeeColorCardView(game seecolorGame) *seecolorCardView {
	count := game.Side * game.Side
	tiles := make([]scTileView, 0, count)
	for index := 0; index < count; index++ {
		tiles = append(tiles, scTileView{Number: index + 1, Diff: index == game.Target})
	}
	return &seecolorCardView{
		cardChrome: cardChrome{
			Height:      seeColorCardHeight(game.Side),
			Kicker:      "SEE COLOR",
			Title:       "给我点颜色看看",
			Badge:       fmt.Sprintf("第 %d 关", game.Level),
			Summary:     fmt.Sprintf("第 %d 关 · %d×%d · 本局累计 %d 分 · 回复编号或 #块 <编号>", game.Level, game.Side, game.Side, seeColorTotalScore(game)),
			FooterLeft:  "OTONASHI · 音无",
			FooterRight: "找色差 · 回复卡片 #查看原图",
		},
		Side:  game.Side,
		Base:  game.Base,
		Diff:  game.Diff,
		Tiles: tiles,
	}
}

// --- Seecolor board / result card -----------------------------------------

type scBoardRowView struct {
	Rank   int
	Name   string
	Detail string
	Value  string
	Top    bool
	Self   bool
}

type scBoardCardView struct {
	cardChrome
	Rows      []scBoardRowView
	Empty     bool
	EmptyText string
}

func (v *scBoardCardView) chrome() *cardChrome { return &v.cardChrome }

func scBoardCardHeight(rowCount int) int {
	if rowCount <= 0 {
		return cardFixedHeight() + emptyHeight
	}
	return cardFixedHeight() + stackHeight(rowCount, rowHeight, rowGap)
}

func buildSeeColorBoardView(b scBoard, user int64) *scBoardCardView {
	ids := sortedScBoardIDs(b)
	if len(ids) == 0 {
		return &scBoardCardView{
			cardChrome: cardChrome{
				Height:      scBoardCardHeight(0),
				Kicker:      "COLOR BOARD",
				Title:       "本群色榜",
				Badge:       "群色榜",
				Summary:     "本群还没有色榜记录",
				FooterLeft:  "OTONASHI · 音无",
				FooterRight: "SEE COLOR · 群色榜",
			},
			Empty:     true,
			EmptyText: "本群还没有色榜记录，发送 #给我点颜色看看 开始挑战吧。",
		}
	}
	limit := scTopN
	if len(ids) < limit {
		limit = len(ids)
	}
	selected := append([]int64(nil), ids[:limit]...)
	selfIncluded := false
	for _, id := range ids[:limit] {
		if id == user {
			selfIncluded = true
			break
		}
	}
	if !selfIncluded {
		for _, id := range ids {
			if id == user {
				selected = append(selected, user)
				break
			}
		}
	}
	rows := make([]scBoardRowView, 0, len(selected))
	for _, id := range selected {
		rank := 1
		for index, candidate := range ids {
			if candidate == id {
				rank = index + 1
				break
			}
		}
		entry := b[id]
		name := sanitizeName(entry.Name)
		if name == "" {
			name = fmt.Sprintf("群友 #%d", rank)
		}
		rows = append(rows, scBoardRowView{
			Rank:   rank,
			Name:   name,
			Detail: fmt.Sprintf("累计 %d 分", entry.Total),
			Value:  fmt.Sprintf("最高 %d 分", entry.Best),
			Top:    rank <= 3,
			Self:   id == user,
		})
	}
	summary := fmt.Sprintf("共 %d 位挑战者 · 展示前 %d 名", len(b), limit)
	if len(rows) > limit {
		summary += " · 含你的名次"
	}
	return &scBoardCardView{
		cardChrome: cardChrome{
			Height:      scBoardCardHeight(len(rows)),
			Kicker:      "COLOR BOARD",
			Title:       "本群色榜",
			Badge:       "群色榜",
			Summary:     summary,
			FooterLeft:  "OTONASHI · 音无",
			FooterRight: "SEE COLOR · 群色榜",
		},
		Rows: rows,
	}
}

type scResultRow struct {
	id    int64
	score int
}

func buildSeeColorResultView(game seecolorGame) *scBoardCardView {
	rows := make([]scResultRow, 0, len(game.Scores))
	for id, score := range game.Scores {
		if score > 0 && id > 0 {
			rows = append(rows, scResultRow{id: id, score: score})
		}
	}
	sortResultRows(rows)
	if len(rows) == 0 {
		return &scBoardCardView{
			cardChrome: cardChrome{
				Height:      scBoardCardHeight(0),
				Kicker:      "ROUND RESULT",
				Title:       "本局结算",
				Badge:       "结算",
				Summary:     "本局还没人答对",
				FooterLeft:  "OTONASHI · 音无",
				FooterRight: "SEE COLOR · 本局结算",
			},
			Empty:     true,
			EmptyText: "本局还没人答对，发送 #给我点颜色看看 再开一局吧。",
		}
	}
	if len(rows) > bjBoardTopN {
		rows = rows[:bjBoardTopN]
	}
	views := make([]scBoardRowView, 0, len(rows))
	for index, row := range rows {
		name := sanitizeName(game.Names[row.id])
		if name == "" {
			name = fmt.Sprintf("群友 #%d", index+1)
		}
		views = append(views, scBoardRowView{
			Rank:  index + 1,
			Name:  name,
			Value: fmt.Sprintf("%d 分", row.score),
			Top:   index < 3,
		})
	}
	return &scBoardCardView{
		cardChrome: cardChrome{
			Height:      scBoardCardHeight(len(views)),
			Kicker:      "ROUND RESULT",
			Title:       "本局结算",
			Badge:       "结算",
			Summary:     fmt.Sprintf("共通过 %d 关 · 本局最高 %d 分", game.Level-1, rows[0].score),
			FooterLeft:  "OTONASHI · 音无",
			FooterRight: "SEE COLOR · 本局结算",
		},
		Rows: views,
	}
}

func sortResultRows(rows []scResultRow) {
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0; j-- {
			if rows[j].score > rows[j-1].score || (rows[j].score == rows[j-1].score && rows[j].id < rows[j-1].id) {
				rows[j], rows[j-1] = rows[j-1], rows[j]
				continue
			}
			break
		}
	}
}

// --- Rendering -------------------------------------------------------------

func (p plugin) buildCardSegment(ctx context.Context, renderer sdk.Renderer, kind string, view any, background BackgroundImage) (sdk.Segment, bool) {
	if renderer == nil || cardTemplates == nil {
		return sdk.Segment{}, false
	}
	pageTemplate := cardTemplates[kind]
	if pageTemplate == nil {
		return sdk.Segment{}, false
	}
	cv, ok := view.(cardView)
	if !ok {
		return sdk.Segment{}, false
	}
	chrome := cv.chrome()
	if chrome == nil || chrome.Height <= 0 {
		return sdk.Segment{}, false
	}
	background = sanitizeBackground(background)
	chrome.Style = template.CSS(cardStyle)
	chrome.BackgroundURI = background.URI
	page, err := pageTemplate.Render(view)
	if err != nil {
		return sdk.Segment{}, false
	}
	outcome := renderer.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: page,
		Options: sdk.RenderOptions{
			Width:             cardWidth,
			Height:            chrome.Height,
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

func (p plugin) deliverCardSegment(ctx context.Context, c *sdk.Context, segment sdk.Segment, background BackgroundImage) (sdk.Result, error) {
	result, err := c.Reply(ctx, segment)
	if err != nil {
		return sdk.Stop, err
	}
	pluginkit.StoreCardOrigin(ctx, c, PluginID, result.MessageID, background.Original, background.OriginalMIME, background.URI != "")
	return sdk.Stop, nil
}

func (p plugin) sendCard(ctx context.Context, c *sdk.Context, cfg Config, kind string, view any, fallback string) (sdk.Result, error) {
	if !cfg.UsePicture || c == nil || c.Render == nil || cardTemplates == nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	background := p.cardBackground(ctx, c)
	segment, ok := p.buildCardSegment(ctx, c.Render, kind, view, background)
	if !ok {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	return p.deliverCardSegment(ctx, c, segment, background)
}

func tableMentionLead(table blackjackTable) string {
	if table.TimeoutNote != "" {
		return " " + table.TimeoutNote + " 请发送 #叫牌 或 #停牌。"
	}
	return " 轮到你了：发送 #叫牌 或 #停牌。"
}

func (p plugin) sendTableCard(ctx context.Context, c *sdk.Context, cfg Config, table blackjackTable, mentionUser int64) (sdk.Result, error) {
	if c == nil {
		return sdk.Stop, nil
	}
	fallback := blackjackTableText(table)
	replyWithFallback := func() (sdk.Result, error) {
		if mentionUser > 0 {
			if _, err := c.Reply(ctx, sdk.At(mentionUser), sdk.Text(" "+fallback)); err != nil {
				return sdk.Stop, err
			}
			return sdk.Stop, nil
		}
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	if !cfg.UsePicture || c.Render == nil || cardTemplates == nil || cardTemplates["bj_table"] == nil {
		return replyWithFallback()
	}
	background := p.cardBackground(ctx, c)
	segment, ok := p.buildCardSegment(ctx, c.Render, "bj_table", buildBlackjackTableView(table), background)
	if !ok {
		return replyWithFallback()
	}
	segments := make([]sdk.Segment, 0, 3)
	if mentionUser > 0 {
		segments = append(segments, sdk.At(mentionUser), sdk.Text(tableMentionLead(table)))
	}
	segments = append(segments, segment)
	result, err := c.Reply(ctx, segments...)
	if err != nil {
		return sdk.Stop, err
	}
	pluginkit.StoreCardOrigin(ctx, c, PluginID, result.MessageID, background.Original, background.OriginalMIME, background.URI != "")
	return sdk.Stop, nil
}

// sendTableTaskCard sends the timeout notice for a multiplayer blackjack
// table and reports whether any notification was delivered. ctx is the
// per-item timeout context: the card attempt and the plain-text fallback each
// derive bounded budgets from it, and the fallback keeps its own reserved
// budget even after a slow card attempt consumes its share.
func (p plugin) sendTableTaskCard(ctx context.Context, t *sdk.TaskContext, cfg Config, item timerItem, groupID int64, table blackjackTable, mentionUser, backgroundUser int64) bool {
	if t == nil || t.Store == nil || t.Sender == nil {
		return false
	}
	fallback := blackjackTableText(table)
	send := func(sendCtx context.Context, segments []sdk.Segment) (int64, error) {
		result, err := t.Sender.SendMessage(sendCtx, sdk.Outgoing{
			AccountID: item.Account, MessageType: "group", GroupID: groupID, Message: segments,
		})
		return result.MessageID, err
	}
	fallbackSegments := func() []sdk.Segment {
		segments := make([]sdk.Segment, 0, 2)
		if mentionUser > 0 {
			segments = append(segments, sdk.At(mentionUser), sdk.Text(" "+fallback))
		} else {
			segments = append(segments, sdk.Text(fallback))
		}
		return segments
	}
	useCard := cfg.UsePicture && t.Render != nil && cardTemplates != nil && cardTemplates["bj_table"] != nil
	if !useCard {
		if ctx.Err() != nil {
			return false
		}
		_, finalLimit := p.notifyLimits(ctx, false)
		textCtx, cancelText := p.contextWithDeadline(ctx, p.tableNotifyBudget(), finalLimit)
		defer cancelText()
		if _, err := send(textCtx, fallbackSegments()); err != nil {
			p.warn("bj-table-timeout-notify", "bj_table", err)
			return false
		}
		return true
	}
	preLimit, finalLimit := p.notifyLimits(ctx, true)
	if backgroundUser <= 0 {
		backgroundUser = item.UserID
	}
	notifyCtx, cancelNotify := p.contextWithDeadline(ctx, p.tableNotifyBudget(), preLimit)
	background := p.backgroundFor(notifyCtx, item.Account, groupID, backgroundUser, t.Store)
	segment, ok := p.buildCardSegment(notifyCtx, t.Render, "bj_table", buildBlackjackTableView(table), background)
	if ok {
		segments := make([]sdk.Segment, 0, 3)
		if mentionUser > 0 {
			segments = append(segments, sdk.At(mentionUser), sdk.Text(tableMentionLead(table)))
		}
		segments = append(segments, segment)
		messageID, sendErr := send(notifyCtx, segments)
		if sendErr == nil {
			originCtx := &sdk.Context{
				Event:   &sdk.Event{SelfID: item.Account, MessageType: "group", GroupID: groupID, UserID: backgroundUser},
				Runtime: sdk.RuntimeContext{AccountID: item.Account, GroupID: groupID, UserID: backgroundUser, MessageType: "group"},
				Store:   t.Store,
			}
			pluginkit.StoreCardOrigin(notifyCtx, originCtx, PluginID, messageID, background.Original, background.OriginalMIME, background.URI != "")
			cancelNotify()
			return true
		}
		p.warn("bj-table-timeout-notify", "bj_table", sendErr)
	}
	cancelNotify()
	if ctx.Err() != nil {
		return false
	}
	textCtx, cancelText := p.contextWithDeadline(ctx, p.tableFallbackBudget(), finalLimit)
	defer cancelText()
	if _, err := send(textCtx, fallbackSegments()); err != nil {
		p.warn("bj-table-timeout-notify", "bj_table", err)
		return false
	}
	return true
}
