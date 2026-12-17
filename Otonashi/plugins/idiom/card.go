package idiom

import (
	"context"
	_ "embed"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// Geometry constants mirrored by assets/card.html. Every block has a fixed
// height so the viewport handed to go-render equals the laid-out card.
const (
	cardWidth  = 760
	cardScale  = 2
	cardMargin = 24

	glassBorderTotal = 2
	glassPadTop      = 24
	glassPadBottom   = 20
	headHeight       = 90
	sectionGap       = 14
	noticeHeight     = 22
	clueHeight       = 170
	metaHeight       = 32
	hintGap          = 10
	hintHeight       = 20
	footerGap        = 14
	footerHeight     = 16
	cardSafety       = 8

	rankRowHeight   = 44
	rankRowGap      = 8
	rankEmptyHeight = 56
)

const (
	cardFooterLeft  = "OTONASHI · 音无"
	cardFooterRight = "IDIOM STREAK · 猜成语"
	cardKicker      = "IDIOM STREAK"
)

//go:embed assets/card.html
var cardHTML string

var cardTemplate, cardTemplateErr = sdk.ParseHTMLTemplate("idiom.card", cardHTML)

type rankRowView struct {
	Rank  int
	Name  string
	Score string
	Bar   int
}

type cardView struct {
	Mode           string // "round", "settle" or "board"
	ModeLabel      string
	Height         int
	Title          string
	Subtitle       string
	Notice         string
	Clue           string
	RoundLabel     string
	RemainingLabel string
	ScoreLabel     string
	Hint           string
	Rows           []rankRowView
	EmptyText      string
	FooterLeft     string
	FooterRight    string
}

func cardBaseHeight() int {
	return 2*cardMargin + glassBorderTotal + glassPadTop + glassPadBottom
}

func noticeBlockHeight() int {
	return sectionGap + noticeHeight
}

func roundCardHeight() int {
	return cardBaseHeight() + headHeight + noticeBlockHeight() +
		sectionGap + clueHeight + sectionGap + metaHeight + hintGap + hintHeight +
		footerGap + footerHeight + cardSafety
}

func rankListHeight(count int) int {
	if count <= 0 {
		return rankEmptyHeight
	}
	return count*rankRowHeight + (count-1)*rankRowGap
}

func listCardHeight(count int) int {
	return cardBaseHeight() + headHeight + noticeBlockHeight() + sectionGap + rankListHeight(count) +
		footerGap + footerHeight + cardSafety
}

func buildRoundView(cfg Config, game session, userID int64, notice string, now time.Time) cardView {
	q := puzzles[game.Puzzle]
	if strings.TrimSpace(notice) == "" {
		notice = defaultStartNote
	}
	score := 0
	if game.Scores != nil {
		score = game.Scores[strconv.FormatInt(userID, 10)]
	}
	return cardView{
		Mode: "round", ModeLabel: "连答", Height: roundCardHeight(),
		Title: "表情猜成语", Subtitle: fmt.Sprintf("%d 秒连答 · 答对自动进入下一轮", cfg.RoundSeconds),
		Notice: notice, Clue: q.clue,
		RoundLabel:     fmt.Sprintf("第 %d 轮", game.Round),
		RemainingLabel: fmt.Sprintf("剩余 %d 秒", remainingSeconds(now, game.Deadline)),
		ScoreLabel:     fmt.Sprintf("你的得分 %d · 本局答对 %d 题", score, game.CorrectTotal),
		Hint:           "提示：" + q.hint,
		FooterLeft:     cardFooterLeft, FooterRight: cardFooterRight,
	}
}

func buildSettlementView(game session, now time.Time) cardView {
	entries := sortedScores(game.Scores, maxSettleRows, rankBarMaxWidth)
	rows := make([]rankRowView, 0, len(entries))
	for index, entry := range entries {
		rows = append(rows, rankRowView{Rank: index + 1, Name: entry.Name, Score: fmt.Sprintf("%d 次", entry.Score), Bar: entry.Bar})
	}
	elapsedMS := now.UnixMilli() - game.StartedAt
	if elapsedMS < 0 {
		elapsedMS = 0
	}
	notice := fmt.Sprintf("答对 %d 题 · 跳过 %d 题 · 参与 %d 人 · 用时 %d 秒",
		game.CorrectTotal, game.Skipped, len(game.Scores), elapsedMS/1000)
	return cardView{
		Mode: "settle", ModeLabel: "结算", Height: listCardHeight(len(rows)),
		Title: "本局战绩结算", Subtitle: "表情猜成语 · 连答结算", Notice: notice,
		Rows: rows, EmptyText: "本局还没有人答对，发送 #猜成语 再来一局吧",
		FooterLeft: cardFooterLeft, FooterRight: cardFooterRight,
	}
}

func buildBoardView(entries []scoreEntry, scopeText string) cardView {
	rows := make([]rankRowView, 0, len(entries))
	for index, entry := range entries {
		rows = append(rows, rankRowView{Rank: index + 1, Name: entry.Name, Score: fmt.Sprintf("%d 次", entry.Score), Bar: entry.Bar})
	}
	return cardView{
		Mode: "board", ModeLabel: "排行榜", Height: listCardHeight(len(rows)),
		Title: "成语排行榜", Subtitle: "表情猜成语 · 累计答对榜",
		Notice: scopeText + "累计答对次数 Top 10",
		Rows:   rows, EmptyText: "暂无记录，发送 #猜成语 开启第一局吧",
		FooterLeft: cardFooterLeft, FooterRight: cardFooterRight,
	}
}

func roundFallback(view cardView) string {
	var builder strings.Builder
	builder.WriteString("【表情猜成语】\n")
	if view.Notice != "" {
		builder.WriteString(view.Notice)
		builder.WriteByte('\n')
	}
	builder.WriteString(view.Clue)
	builder.WriteString("\n\n")
	fmt.Fprintf(&builder, "%s · %s · %s\n", view.RoundLabel, view.RemainingLabel, view.ScoreLabel)
	builder.WriteString(view.Hint)
	builder.WriteString("\n发送四字成语抢答（或 #猜成语 四字），答对自动进入下一轮；#成语答案 看答案，#跳过成语 跳过，#结束猜成语 结算，#成语排行榜 看榜。")
	return builder.String()
}

func settlementFallback(view cardView) string {
	var builder strings.Builder
	builder.WriteString("【本局战绩结算】\n")
	builder.WriteString(view.Notice)
	builder.WriteByte('\n')
	if len(view.Rows) == 0 {
		builder.WriteString(view.EmptyText)
		return builder.String()
	}
	for _, row := range view.Rows {
		fmt.Fprintf(&builder, "%d. %s · %s\n", row.Rank, row.Name, row.Score)
	}
	return strings.TrimRight(builder.String(), "\n")
}

func boardFallback(view cardView) string {
	var builder strings.Builder
	builder.WriteString("【成语排行榜】\n")
	builder.WriteString(view.Notice)
	builder.WriteByte('\n')
	if len(view.Rows) == 0 {
		builder.WriteString(view.EmptyText)
		return builder.String()
	}
	for _, row := range view.Rows {
		fmt.Fprintf(&builder, "%d. %s · %s\n", row.Rank, row.Name, row.Score)
	}
	return strings.TrimRight(builder.String(), "\n")
}

func (p plugin) sendCard(ctx context.Context, c *sdk.Context, view cardView, fallback string) (sdk.Result, error) {
	if cardTemplateErr != nil || cardTemplate == nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	page, err := cardTemplate.Render(view)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: page,
		Options: sdk.RenderOptions{
			Width:             cardWidth,
			Height:            view.Height,
			DeviceScaleFactor: cardScale,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			OmitBackground:    true,
			CaptureSelector:   ".card",
		},
	})
	if outcome.Image == nil || len(outcome.Image.Data) == 0 {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	segment, err := pluginkit.CompressCardTo(outcome.Image.Data, pluginkit.MaxCardBytes)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	if _, err := c.Reply(ctx, segment); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}
