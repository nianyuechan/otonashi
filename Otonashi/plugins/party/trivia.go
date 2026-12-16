package party

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	triviaMinPlayers  = 2
	triviaMaxPlayers  = 10
	triviaQuestionSec = 20
)

var triviaAnswerPattern = regexp.MustCompile(`^[#/]答\s*([a-dA-D]|[^\s]+)$`)

type triviaPlayer struct {
	UserID     int64  `json:"user_id"`
	Name       string `json:"name"`
	Correct    int    `json:"correct"`
	Eliminated bool   `json:"eliminated"`
}

type triviaGame struct {
	RoundID     string         `json:"round_id"`
	State       string         `json:"state"`
	Epoch       uint64         `json:"epoch"`
	Host        int64          `json:"host"`
	Players     []triviaPlayer `json:"players"`
	Turn        int            `json:"turn"`
	Deck        []int          `json:"deck"`
	QuestionPos int            `json:"question_pos"`
	Deadline    int64          `json:"deadline"`
}

func decodeTriviaGame(raw []byte) (triviaGame, bool) {
	var game triviaGame
	if json.Unmarshal(raw, &game) != nil || !validRoundID(game.RoundID) {
		return triviaGame{}, false
	}
	if game.State != "lobby" && game.State != "playing" && game.State != "finished" {
		return triviaGame{}, false
	}
	if len(game.Players) > triviaMaxPlayers || game.Turn < 0 || game.QuestionPos < 0 {
		return triviaGame{}, false
	}
	if game.State == "playing" {
		if len(game.Players) < 2 || game.Turn >= len(game.Players) || len(game.Deck) == 0 || game.QuestionPos >= len(game.Deck) {
			return triviaGame{}, false
		}
	}
	return game, true
}

func triviaTTL(game triviaGame) time.Duration {
	switch game.State {
	case "finished":
		return finishedTTL
	case "lobby":
		return lobbyTTL
	default:
		return activeGameTTL
	}
}

func triviaIndexPlayer(game triviaGame, user int64) int {
	for index, player := range game.Players {
		if player.UserID == user {
			return index
		}
	}
	return -1
}

func triviaAliveCount(players []triviaPlayer) int {
	count := 0
	for _, player := range players {
		if !player.Eliminated {
			count++
		}
	}
	return count
}

func triviaNextAlive(players []triviaPlayer, from int) int {
	if len(players) == 0 {
		return -1
	}
	for step := 1; step <= len(players); step++ {
		index := (from + step) % len(players)
		if !players[index].Eliminated {
			return index
		}
	}
	return -1
}

func triviaLetters(index int) string {
	if index >= 0 && index < 4 {
		return string(rune('A' + index))
	}
	return "?"
}

func triviaOptionText(q triviaQuestion) string {
	return triviaLetters(q.Answer) + ". " + q.Options[q.Answer]
}

func triviaQuestionBlock(q triviaQuestion, number int) string {
	return fmt.Sprintf("第 %d 题：%s\nA. %s\nB. %s\nC. %s\nD. %s", number,
		q.Prompt, q.Options[0], q.Options[1], q.Options[2], q.Options[3])
}

func (p *plugin) triviaQuestionAt(game triviaGame) (triviaQuestion, bool) {
	if game.QuestionPos < 0 || game.QuestionPos >= len(game.Deck) {
		return triviaQuestion{}, false
	}
	index := game.Deck[game.QuestionPos]
	if index < 0 || index >= len(p.triviaBank) {
		return triviaQuestion{}, false
	}
	return p.triviaBank[index], true
}

func (p *plugin) handleTriviaLobby(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "trivia")
	if !ok || c.Store == nil {
		return sdk.Next, nil
	}
	if !eventIsGroup(c) {
		return p.rejectGroupOnly(ctx, c)
	}
	account, group, user := accountIDOf(c), groupIDOf(c), c.Event.UserID
	if account <= 0 || group <= 0 || user <= 0 {
		return sdk.Next, nil
	}
	key := gameKey("trivia", account, group)
	reply, err := updateGame(ctx, c.Store, key, decodeTriviaGame, triviaTTL, func(raw []byte, game triviaGame, exists bool) (*triviaGame, string, error) {
		if exists && game.State != "finished" {
			host := "玩家"
			for _, player := range game.Players {
				if player.UserID == game.Host {
					host = player.Name
				}
			}
			return nil, fmt.Sprintf("%s 正在主持一站到底（%s，%d 人）。发送 #加入一站到底 加入。", host, diceStateLabel(game.State), len(game.Players)), nil
		}
		host := triviaPlayer{UserID: user, Name: playerDisplayName(c.Event, 0)}
		next := triviaGame{RoundID: p.newRoundID(), State: "lobby", Epoch: 1, Host: host.UserID, Players: []triviaPlayer{host}}
		return &next, "已创建一站到底大厅，你是 1 号玩家。其他群友发送 #加入一站到底 加入（2–10 人），人齐后发送 #开始一站到底。", nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

func (p *plugin) handleTriviaJoin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "trivia")
	if !ok || c.Store == nil {
		return sdk.Next, nil
	}
	if !eventIsGroup(c) {
		return p.rejectGroupOnly(ctx, c)
	}
	account, group, user := accountIDOf(c), groupIDOf(c), c.Event.UserID
	if account <= 0 || group <= 0 || user <= 0 {
		return sdk.Next, nil
	}
	key := gameKey("trivia", account, group)
	reply, err := updateGame(ctx, c.Store, key, decodeTriviaGame, triviaTTL, func(raw []byte, game triviaGame, exists bool) (*triviaGame, string, error) {
		if !exists || game.State == "finished" {
			return nil, "当前没有一站到底大厅，发送 #发起一站到底 开一局吧。", nil
		}
		if game.State != "lobby" {
			return nil, "一站到底已经开始了，无法中途加入，下一局再来吧。", nil
		}
		if triviaIndexPlayer(game, user) >= 0 {
			return nil, "你已经在一站到底大厅里啦。", nil
		}
		if len(game.Players) >= triviaMaxPlayers {
			return nil, fmt.Sprintf("一站到底最多 %d 位玩家，本局已满。", triviaMaxPlayers), nil
		}
		slot := len(game.Players)
		next := game
		next.Players = append(append([]triviaPlayer(nil), game.Players...), triviaPlayer{UserID: user, Name: playerDisplayName(c.Event, slot)})
		next.Epoch++
		return &next, fmt.Sprintf("你已加入一站到底大厅，是 %d 号玩家。当前 %d 人，发送 #开始一站到底 开始。", slot+1, len(next.Players)), nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

func (p *plugin) handleTriviaBegin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "trivia")
	if !ok || c.Store == nil {
		return sdk.Next, nil
	}
	if !eventIsGroup(c) {
		return p.rejectGroupOnly(ctx, c)
	}
	account, group, user := accountIDOf(c), groupIDOf(c), c.Event.UserID
	if account <= 0 || group <= 0 || user <= 0 {
		return sdk.Next, nil
	}
	if len(p.triviaBank) == 0 {
		return pluginkit.ReplyText(ctx, c, "题库暂时为空，无法开始一站到底。")
	}
	now := p.localNow().Unix()
	key := gameKey("trivia", account, group)
	var started triviaGame
	startedOK := false
	reply, err := updateGame(ctx, c.Store, key, decodeTriviaGame, triviaTTL, func(raw []byte, game triviaGame, exists bool) (*triviaGame, string, error) {
		if !exists || game.State == "finished" {
			return nil, "当前没有一站到底大厅，发送 #发起一站到底 开一局吧。", nil
		}
		if game.State == "playing" {
			return nil, "一站到底已经开始了，发送 #答 A 作答吧。", nil
		}
		if triviaIndexPlayer(game, user) < 0 {
			return nil, "只有已加入大厅的玩家可以开始，请先发送 #加入一站到底。", nil
		}
		if len(game.Players) < triviaMinPlayers {
			return nil, fmt.Sprintf("至少需要 %d 位玩家才能开始，当前 %d 人。", triviaMinPlayers, len(game.Players)), nil
		}
		deck := shuffleInts(len(p.triviaBank), p.randInt)
		next := game
		next.Players = append([]triviaPlayer(nil), game.Players...)
		next.Deck = deck
		next.QuestionPos = 0
		next.State = "playing"
		next.Turn = 0
		next.Deadline = now + triviaQuestionSec
		next.Epoch++
		started = next
		startedOK = true
		return &next, "", nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	if reply != "" {
		return pluginkit.ReplyText(ctx, c, reply)
	}
	if !startedOK || len(started.Players) == 0 {
		return sdk.Next, nil
	}
	if err := upsertTimer(ctx, c.Store, timerItem{Kind: "trivia", Key: key, Account: account, Group: group, Epoch: started.Epoch, Deadline: started.Deadline}); err != nil {
		p.warn("timer-upsert", "trivia", err)
	}
	q, ok := p.triviaQuestionAt(started)
	if !ok {
		return pluginkit.ReplyText(ctx, c, "题库索引异常，请重新开始一站到底。")
	}
	player := started.Players[started.Turn]
	text := fmt.Sprintf(" 请作答（20 秒内发送 #答 A/B/C/D）：\n%s", triviaQuestionBlock(q, started.QuestionPos+1))
	_, err = c.Reply(ctx, sdk.At(player.UserID), sdk.Text(" "+text))
	return sdk.Stop, err
}

type triviaOutcome struct {
	kind            string // advanced_correct, advanced_wrong, finished_winner, finished_exhausted
	oldEpoch        uint64
	question        triviaQuestion
	questionNumber  int
	answeredCorrect bool
	guesserID       int64
	guesserName     string
	eliminatedID    int64
	eliminatedName  string
	winnerID        int64
	winnerName      string
	finished        triviaGame
	next            triviaGame
}

func (p *plugin) handleTriviaAnswer(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.ready(c, "trivia")
	if !ok || c.Store == nil {
		return sdk.Next, nil
	}
	if !eventIsGroup(c) {
		return p.rejectGroupOnly(ctx, c)
	}
	account, group, user := accountIDOf(c), groupIDOf(c), c.Event.UserID
	if account <= 0 || group <= 0 || user <= 0 {
		return sdk.Next, nil
	}
	match := triviaAnswerPattern.FindStringSubmatch(pluginkit.CommandText(c.Event))
	if match == nil {
		return pluginkit.ReplyText(ctx, c, "请回复 #答 A/B/C/D 选择答案。")
	}
	token := strings.ToUpper(strings.TrimSpace(match[1]))
	if len(token) != 1 || token[0] < 'A' || token[0] > 'D' {
		return pluginkit.ReplyText(ctx, c, "请回复 #答 A/B/C/D 选择答案。")
	}
	choice := int(token[0] - 'A')
	now := p.localNow().Unix()
	key := gameKey("trivia", account, group)
	var result triviaOutcome
	reply, err := updateGame(ctx, c.Store, key, decodeTriviaGame, triviaTTL, func(raw []byte, game triviaGame, exists bool) (*triviaGame, string, error) {
		if !exists || game.State != "playing" {
			return nil, "当前没有进行中的一站到底对局，发送 #发起一站到底 开一局吧。", nil
		}
		if game.Turn < 0 || game.Turn >= len(game.Players) {
			return nil, "对局记录异常，请重新开始。", nil
		}
		current := game.Players[game.Turn]
		if current.UserID != user {
			return nil, fmt.Sprintf("现在轮到 %s 作答，请稍等一下。", current.Name), nil
		}
		q, ok := p.triviaQuestionAt(game)
		if !ok {
			return nil, "题库索引异常，请重新开始一站到底。", nil
		}
		next := game
		next.Players = append([]triviaPlayer(nil), game.Players...)
		result = triviaOutcome{oldEpoch: game.Epoch, question: q, questionNumber: game.QuestionPos + 1, guesserID: current.UserID, guesserName: current.Name}
		if choice == q.Answer {
			next.Players[game.Turn].Correct++
			result.answeredCorrect = true
			nextPos := game.QuestionPos + 1
			if nextPos >= len(game.Deck) {
				next.State = "finished"
				next.Epoch++
				result.kind = "finished_exhausted"
				result.finished = next
				return &next, "", nil
			}
			nextTurn := triviaNextAlive(next.Players, game.Turn)
			if nextTurn < 0 {
				next.State = "finished"
				next.Epoch++
				result.kind = "finished_exhausted"
				result.finished = next
				return &next, "", nil
			}
			next.QuestionPos = nextPos
			next.Turn = nextTurn
			next.Deadline = now + triviaQuestionSec
			next.Epoch++
			result.kind = "advanced_correct"
			result.next = next
			return &next, "", nil
		}
		next.Players[game.Turn].Eliminated = true
		result.eliminatedID = current.UserID
		result.eliminatedName = current.Name
		if alive := triviaAliveCount(next.Players); alive == 1 {
			winner := -1
			for index, player := range next.Players {
				if !player.Eliminated {
					winner = index
					break
				}
			}
			if winner >= 0 {
				result.winnerID = next.Players[winner].UserID
				result.winnerName = next.Players[winner].Name
			}
			next.State = "finished"
			next.Epoch++
			result.kind = "finished_winner"
			result.finished = next
			return &next, "", nil
		}
		nextPos := game.QuestionPos + 1
		if nextPos >= len(game.Deck) {
			next.State = "finished"
			next.Epoch++
			result.kind = "finished_exhausted"
			result.finished = next
			return &next, "", nil
		}
		nextTurn := triviaNextAlive(next.Players, game.Turn)
		if nextTurn < 0 {
			next.State = "finished"
			next.Epoch++
			result.kind = "finished_exhausted"
			result.finished = next
			return &next, "", nil
		}
		next.QuestionPos = nextPos
		next.Turn = nextTurn
		next.Deadline = now + triviaQuestionSec
		next.Epoch++
		result.kind = "advanced_wrong"
		result.next = next
		return &next, "", nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	if reply != "" {
		return pluginkit.ReplyText(ctx, c, reply)
	}
	answerText := fmt.Sprintf("正确答案是 %s", triviaOptionText(result.question))
	switch result.kind {
	case "finished_winner":
		_ = removeTimerIfEpoch(ctx, c.Store, "trivia", key, result.oldEpoch)
		if result.answeredCorrect {
			if _, err := c.Reply(ctx, sdk.At(result.guesserID), sdk.Text(fmt.Sprintf(" 答对了！%s。题库已答完，共同存活者并列站神。", answerText))); err != nil {
				p.warn("trivia-reply", "trivia", err)
			}
		} else {
			if _, err := c.Reply(ctx, sdk.At(result.guesserID), sdk.Text(fmt.Sprintf(" 答错了，%s。%s 淘汰出局，站神：%s！", answerText, result.eliminatedName, result.winnerName))); err != nil {
				p.warn("trivia-reply", "trivia", err)
			}
		}
		winners := triviaWinners(result.finished)
		view := buildScoreCardView("一站到底 · 站神战绩", "TRIVIA KING", "站神诞生", fmt.Sprintf("站神：%s", result.winnerName), triviaResultRows(result.finished, winners))
		return p.sendCard(ctx, c, cfg, "score", view, triviaResultText(result.finished))
	case "finished_exhausted":
		_ = removeTimerIfEpoch(ctx, c.Store, "trivia", key, result.oldEpoch)
		winners := triviaWinners(result.finished)
		var names []string
		for _, player := range result.finished.Players {
			if winners[player.UserID] {
				names = append(names, player.Name)
			}
		}
		head := "答错了"
		if result.answeredCorrect {
			head = "答对了"
		}
		if _, err := c.Reply(ctx, sdk.At(result.guesserID), sdk.Text(fmt.Sprintf(" %s，%s。题库已答完，共同存活者并列站神：%s！", head, answerText, strings.Join(names, "、")))); err != nil {
			p.warn("trivia-reply", "trivia", err)
		}
		view := buildScoreCardView("一站到底 · 站神战绩", "TRIVIA KING", "并列站神", "题库已答完，共同存活者并列站神。", triviaResultRows(result.finished, winners))
		return p.sendCard(ctx, c, cfg, "score", view, triviaResultText(result.finished))
	case "advanced_correct", "advanced_wrong":
		if err := upsertTimer(ctx, c.Store, timerItem{Kind: "trivia", Key: key, Account: account, Group: group, Epoch: result.next.Epoch, Deadline: result.next.Deadline}); err != nil {
			p.warn("timer-upsert", "trivia", err)
		}
		nextQ, ok := p.triviaQuestionAt(result.next)
		if !ok {
			return pluginkit.ReplyText(ctx, c, "题库索引异常，请重新开始一站到底。")
		}
		nextPlayer := result.next.Players[result.next.Turn]
		var head string
		if result.kind == "advanced_correct" {
			head = fmt.Sprintf(" 答对了！%s。\n", answerText)
		} else {
			head = fmt.Sprintf(" 答错了，%s。%s 淘汰出局。\n", answerText, result.eliminatedName)
		}
		body := fmt.Sprintf(" 请作答（20 秒内发送 #答 A/B/C/D）：\n%s", triviaQuestionBlock(nextQ, result.next.QuestionPos+1))
		_, err := c.Reply(ctx, sdk.At(result.guesserID), sdk.Text(head), sdk.At(nextPlayer.UserID), sdk.Text(body))
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}

func triviaResultRows(game triviaGame, winners map[int64]bool) []cardRow {
	players := append([]triviaPlayer(nil), game.Players...)
	sort.SliceStable(players, func(i, j int) bool {
		wi, wj := winners[players[i].UserID], winners[players[j].UserID]
		if wi != wj {
			return wi
		}
		if players[i].Correct != players[j].Correct {
			return players[i].Correct > players[j].Correct
		}
		if players[i].Eliminated != players[j].Eliminated {
			return !players[i].Eliminated
		}
		return players[i].UserID < players[j].UserID
	})
	rows := make([]cardRow, 0, len(players))
	for index, player := range players {
		status := "存活"
		if player.Eliminated {
			status = "已淘汰"
		}
		if winners[player.UserID] {
			status = "站神"
		}
		rows = append(rows, cardRow{
			Rank:      index + 1,
			Name:      player.Name,
			Detail:    status,
			Value:     fmt.Sprintf("答对 %d 题", player.Correct),
			Top:       index < 3,
			Highlight: winners[player.UserID],
		})
	}
	return rows
}

func triviaWinners(game triviaGame) map[int64]bool {
	winners := map[int64]bool{}
	if triviaAliveCount(game.Players) == 1 {
		for _, player := range game.Players {
			if !player.Eliminated {
				winners[player.UserID] = true
			}
		}
	} else {
		for _, player := range game.Players {
			if !player.Eliminated {
				winners[player.UserID] = true
			}
		}
	}
	return winners
}

func triviaResultText(game triviaGame) string {
	winners := triviaWinners(game)
	rows := triviaResultRows(game, winners)
	var names []string
	for _, row := range rows {
		if row.Highlight {
			names = append(names, row.Name)
		}
	}
	var builder strings.Builder
	builder.WriteString("【一站到底 · 站神战绩】\n")
	if len(names) > 0 {
		fmt.Fprintf(&builder, "站神：%s\n", strings.Join(names, "、"))
	}
	for _, row := range rows {
		fmt.Fprintf(&builder, "· %s：%s（%s）\n", row.Name, row.Value, row.Detail)
	}
	return strings.TrimRight(builder.String(), "\n")
}

func (p *plugin) handleTriviaAbort(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "trivia")
	if !ok || c.Store == nil {
		return sdk.Next, nil
	}
	if !eventIsGroup(c) {
		return p.rejectGroupOnly(ctx, c)
	}
	account, group, user := accountIDOf(c), groupIDOf(c), c.Event.UserID
	if account <= 0 || group <= 0 || user <= 0 {
		return sdk.Next, nil
	}
	key := gameKey("trivia", account, group)
	var oldEpoch uint64
	ended := false
	reply, err := updateGame(ctx, c.Store, key, decodeTriviaGame, triviaTTL, func(raw []byte, game triviaGame, exists bool) (*triviaGame, string, error) {
		if !exists || game.State == "finished" {
			return nil, "当前没有进行中的一站到底对局。", nil
		}
		privileged := c.Permissions.IsMaster || c.Permissions.IsOwner || c.Permissions.IsAdmin
		if user != game.Host && !privileged {
			return nil, "只有发起者或管理员可以结束一站到底。", nil
		}
		next := game
		next.Players = append([]triviaPlayer(nil), game.Players...)
		next.State = "finished"
		next.Epoch++
		oldEpoch = game.Epoch
		ended = true
		return &next, "已结束本局一站到底。", nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	if ended {
		_ = removeTimerIfEpoch(ctx, c.Store, "trivia", key, oldEpoch)
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

// expireTrivia handles the 20-second question timeout from the party.timers
// task. ctx is the per-item context (20s total from the parent plugin
// context): the state phase derives its own short timerBudget and the
// notification phase derives bounded sub-budgets with reserved fallback and
// rollback time.
func (p *plugin) expireTrivia(ctx context.Context, t *sdk.TaskContext, item timerItem, cfg Config) {
	if t == nil || t.Store == nil || t.Sender == nil {
		return
	}
	now := p.localNow().Unix()
	key := item.Key
	var result triviaOutcome
	var previous triviaGame
	stateCtx, cancelState := context.WithTimeout(ctx, timerBudget)
	defer cancelState()
	reply, err := updateGame(stateCtx, t.Store, key, decodeTriviaGame, timeoutTriviaTTL, func(raw []byte, game triviaGame, exists bool) (*triviaGame, string, error) {
		if !exists || game.State != "playing" || game.Epoch != item.Epoch {
			return nil, "stale", nil
		}
		if game.Turn < 0 || game.Turn >= len(game.Players) {
			return nil, "stale", nil
		}
		q, ok := p.triviaQuestionAt(game)
		if !ok {
			return nil, "stale", nil
		}
		previous = game
		current := game.Players[game.Turn]
		next := game
		next.Players = append([]triviaPlayer(nil), game.Players...)
		next.Players[game.Turn].Eliminated = true
		result = triviaOutcome{
			oldEpoch: game.Epoch, question: q, questionNumber: game.QuestionPos + 1,
			eliminatedID: current.UserID, eliminatedName: current.Name,
		}
		if alive := triviaAliveCount(next.Players); alive == 1 {
			for _, player := range next.Players {
				if !player.Eliminated {
					result.winnerID, result.winnerName = player.UserID, player.Name
					break
				}
			}
			next.State = "finished"
			next.Epoch++
			result.kind = "finished_winner"
			result.finished = next
			return &next, "", nil
		}
		nextPos := game.QuestionPos + 1
		if nextPos >= len(game.Deck) {
			next.State = "finished"
			next.Epoch++
			result.kind = "finished_exhausted"
			result.finished = next
			return &next, "", nil
		}
		nextTurn := triviaNextAlive(next.Players, game.Turn)
		if nextTurn < 0 {
			next.State = "finished"
			next.Epoch++
			result.kind = "finished_exhausted"
			result.finished = next
			return &next, "", nil
		}
		next.QuestionPos = nextPos
		next.Turn = nextTurn
		next.Deadline = now + triviaQuestionSec
		next.Epoch++
		result.kind = "advanced_wrong"
		result.next = next
		return &next, "", nil
	})
	if err != nil {
		cancelState()
		p.warn("trivia-timeout", "trivia", err)
		return
	}
	if reply == "stale" || result.kind == "" {
		_ = removeTimerIfEpoch(stateCtx, t.Store, "trivia", key, item.Epoch)
		cancelState()
		return
	}
	account, group := item.Account, item.Group
	answerText := fmt.Sprintf("正确答案是 %s", triviaOptionText(result.question))
	switch result.kind {
	case "finished_winner":
		_ = removeTimerIfEpoch(stateCtx, t.Store, "trivia", key, result.oldEpoch)
		cancelState()
		text := fmt.Sprintf("⏰ 时间到！%s 未作答，%s。%s 淘汰出局。站神：%s！", result.eliminatedName, answerText, result.eliminatedName, result.winnerName)
		preLimit, _ := p.notifyLimits(ctx, true)
		notified := false
		notifyCtx, cancelNotify := p.contextWithDeadline(ctx, p.notifyBudget(), preLimit)
		if err := p.sendGroupSegments(notifyCtx, t.Sender, account, group, sdk.Text(text)); err != nil {
			p.warn("trivia-timeout-notify", "trivia", err)
		} else {
			notified = true
		}
		cancelNotify()
		winners := triviaWinners(result.finished)
		view := buildScoreCardView("一站到底 · 站神战绩", "TRIVIA KING", "站神诞生", fmt.Sprintf("站神：%s", result.winnerName), triviaResultRows(result.finished, winners))
		if err := p.sendTaskCard(ctx, t, cfg, account, group, "trivia", "score", view, triviaResultText(result.finished)); err != nil {
			p.warn("trivia-timeout-card", "trivia", err)
		} else {
			notified = true
		}
		if !notified {
			p.handleTriviaNotifyFailure(ctx, t, item, key, previous, result.finished)
		}
	case "finished_exhausted":
		_ = removeTimerIfEpoch(stateCtx, t.Store, "trivia", key, result.oldEpoch)
		cancelState()
		winners := triviaWinners(result.finished)
		var names []string
		for _, player := range result.finished.Players {
			if winners[player.UserID] {
				names = append(names, player.Name)
			}
		}
		text := fmt.Sprintf("⏰ 时间到！%s 未作答，%s。题库已答完，共同存活者并列站神：%s！", result.eliminatedName, answerText, strings.Join(names, "、"))
		preLimit, _ := p.notifyLimits(ctx, true)
		notified := false
		notifyCtx, cancelNotify := p.contextWithDeadline(ctx, p.notifyBudget(), preLimit)
		if err := p.sendGroupSegments(notifyCtx, t.Sender, account, group, sdk.Text(text)); err != nil {
			p.warn("trivia-timeout-notify", "trivia", err)
		} else {
			notified = true
		}
		cancelNotify()
		view := buildScoreCardView("一站到底 · 站神战绩", "TRIVIA KING", "并列站神", "题库已答完，共同存活者并列站神。", triviaResultRows(result.finished, winners))
		if err := p.sendTaskCard(ctx, t, cfg, account, group, "trivia", "score", view, triviaResultText(result.finished)); err != nil {
			p.warn("trivia-timeout-card", "trivia", err)
		} else {
			notified = true
		}
		if !notified {
			p.handleTriviaNotifyFailure(ctx, t, item, key, previous, result.finished)
		}
	case "advanced_wrong":
		if err := upsertTimer(stateCtx, t.Store, timerItem{Kind: "trivia", Key: key, Account: account, Group: group, Epoch: result.next.Epoch, Deadline: result.next.Deadline}); err != nil {
			p.warn("timer-upsert", "trivia", err)
		}
		cancelState()
		nextQ, ok := p.triviaQuestionAt(result.next)
		if !ok {
			p.warn("trivia-timeout", "trivia", errStaleQuestion)
			return
		}
		nextPlayer := result.next.Players[result.next.Turn]
		text := fmt.Sprintf(" 请作答（20 秒内发送 #答 A/B/C/D）：\n%s", triviaQuestionBlock(nextQ, result.next.QuestionPos+1))
		head := fmt.Sprintf("⏰ 时间到！%s 未作答，%s。%s 淘汰出局。", result.eliminatedName, answerText, result.eliminatedName)
		_, finalLimit := p.notifyLimits(ctx, false)
		groupCtx, cancelGroup := p.contextWithDeadline(ctx, p.notifyBudget(), finalLimit)
		groupErr := p.sendGroupSegments(groupCtx, t.Sender, account, group, sdk.Text(head+"\n"), sdk.At(nextPlayer.UserID), sdk.Text(" "+text))
		cancelGroup()
		if groupErr != nil {
			p.warn("trivia-timeout-notify", "trivia", groupErr)
			p.handleTriviaNotifyFailure(ctx, t, item, key, previous, result.next)
		}
	}
}

func (p *plugin) handleTriviaNotifyFailure(ctx context.Context, t *sdk.TaskContext, item timerItem, key string, previous, expected triviaGame) {
	failures := item.Failures + 1
	if failures >= maxRollbackFailures {
		p.warn("trivia-timeout-rollback-exhausted", "trivia", errTimeoutRollbackExhausted)
		return
	}
	rollbackItem := item
	rollbackItem.Failures = failures
	p.rollbackTriviaTimeout(ctx, t, rollbackItem, key, previous, expected)
}

func timeoutTriviaTTL(game triviaGame) time.Duration {
	if game.State == "finished" {
		return timeoutFinishedTTL
	}
	return triviaTTL(game)
}

func sameTriviaState(a, b triviaGame) bool {
	if a.RoundID != b.RoundID || a.State != b.State || a.Epoch != b.Epoch || a.Host != b.Host ||
		a.Turn != b.Turn || a.QuestionPos != b.QuestionPos || a.Deadline != b.Deadline ||
		len(a.Players) != len(b.Players) || len(a.Deck) != len(b.Deck) {
		return false
	}
	for i := range a.Players {
		if a.Players[i] != b.Players[i] {
			return false
		}
	}
	for i := range a.Deck {
		if a.Deck[i] != b.Deck[i] {
			return false
		}
	}
	return true
}

// rollbackTriviaTimeout restores the pre-timeout game state and the original
// timer entry (carrying the consecutive failure count) when the notification
// failed, so the next tick retries the same Epoch.
func (p *plugin) rollbackTriviaTimeout(ctx context.Context, t *sdk.TaskContext, item timerItem, key string, previous, expected triviaGame) {
	stateCtx, cancel := context.WithTimeout(ctx, timerBudget)
	defer cancel()
	rolledBack := false
	_, err := updateGame(stateCtx, t.Store, key, decodeTriviaGame, triviaTTL, func(raw []byte, game triviaGame, exists bool) (*triviaGame, string, error) {
		if !exists || !sameTriviaState(game, expected) {
			return nil, "", nil
		}
		rollback := previous
		rollback.Players = append([]triviaPlayer(nil), previous.Players...)
		rolledBack = true
		return &rollback, "", nil
	})
	if err != nil {
		p.warn("trivia-timeout-rollback", "trivia", err)
		return
	}
	if !rolledBack {
		p.warn("trivia-timeout-rollback", "trivia", errTimeoutRollbackStateChanged)
		return
	}
	if err := upsertTimer(stateCtx, t.Store, item); err != nil {
		p.warn("timer-upsert", "trivia", err)
	}
}

var errStaleQuestion = fmt.Errorf("trivia question index stale")
