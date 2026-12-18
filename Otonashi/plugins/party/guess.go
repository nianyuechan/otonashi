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
	guessMinPlayers = 2
	guessMaxPlayers = 8
	guessRoundSecs  = 90
)

var guessAnswerPattern = regexp.MustCompile(`^[#/](?:猜测\s*|猜\s+)(.+)$`)

type guessPlayer struct {
	UserID  int64  `json:"user_id"`
	Name    string `json:"name"`
	Score   int    `json:"score"`
	Correct int    `json:"correct"`
	Assist  int    `json:"assist"`
}

type guessGame struct {
	RoundID   string        `json:"round_id"`
	State     string        `json:"state"`
	Epoch     uint64        `json:"epoch"`
	Host      int64         `json:"host"`
	Players   []guessPlayer `json:"players"`
	Turn      int           `json:"turn"`
	Round     int           `json:"round"`
	MaxRounds int           `json:"max_rounds"`
	Deck      []string      `json:"deck"`
	DeckPos   int           `json:"deck_pos"`
	Word      string        `json:"word"`
	Swapped   bool          `json:"swapped"`
	Deadline  int64         `json:"deadline"`
}

type guessUserIndex struct {
	Account int64  `json:"account"`
	Group   int64  `json:"group"`
	RoundID string `json:"round_id"`
}

func decodeGuessGame(raw []byte) (guessGame, bool) {
	var game guessGame
	if json.Unmarshal(raw, &game) != nil || !validRoundID(game.RoundID) {
		return guessGame{}, false
	}
	if game.State != "lobby" && game.State != "playing" && game.State != "finished" {
		return guessGame{}, false
	}
	if len(game.Players) > guessMaxPlayers || game.Turn < 0 {
		return guessGame{}, false
	}
	if game.State == "playing" {
		if len(game.Players) < guessMinPlayers || game.Turn >= len(game.Players) || game.Word == "" ||
			game.MaxRounds < 1 || game.Round < 1 || game.Round > game.MaxRounds || len(game.Deck) == 0 {
			return guessGame{}, false
		}
	}
	return game, true
}

func guessTTL(game guessGame) time.Duration {
	switch game.State {
	case "finished":
		return finishedTTL
	case "lobby":
		return lobbyTTL
	default:
		return activeGameTTL
	}
}

func guessIndexPlayer(game guessGame, user int64) int {
	for index, player := range game.Players {
		if player.UserID == user {
			return index
		}
	}
	return -1
}

func (p *plugin) writeGuessIndexes(ctx context.Context, store sdk.KVStore, account, group int64, players []guessPlayer, roundID string) {
	for _, player := range players {
		raw, err := json.Marshal(guessUserIndex{Account: account, Group: group, RoundID: roundID})
		if err != nil {
			continue
		}
		_ = store.Set(ctx, userKey("guess", account, player.UserID), raw, userIndexTTL)
	}
}

func (p *plugin) clearGuessIndexes(ctx context.Context, store sdk.KVStore, account int64, players []guessPlayer) {
	for _, player := range players {
		_ = store.Delete(ctx, userKey("guess", account, player.UserID))
	}
}

func guessPrivateWordText(word string, round, maxRounds int) string {
	return fmt.Sprintf("【你说我猜】轮到你出题（第 %d/%d 轮）：你的题目是「%s」。\n请在群里用文字描述或发图片/表情提示大家，不要直接说出词面；%d 秒内无人猜中会自动揭晓。发送 #换词 可更换一次，私聊发送 #看题目 可随时查看。", round, maxRounds, word, guessRoundSecs)
}

func guessAdvance(game guessGame, now int64) (guessGame, bool) {
	if len(game.Players) == 0 || len(game.Deck) == 0 {
		return game, false
	}
	next := game
	next.Players = append([]guessPlayer(nil), game.Players...)
	next.Turn = (game.Turn + 1) % len(game.Players)
	next.Round = game.Round + 1
	next.DeckPos = game.DeckPos + 1
	if next.DeckPos >= len(game.Deck) {
		next.DeckPos = 0
	}
	next.Word = next.Deck[next.DeckPos]
	next.Swapped = false
	next.Deadline = now + guessRoundSecs
	next.Epoch++
	return next, true
}

func (p *plugin) handleGuessLobby(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "guess")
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
	key := gameKey("guess", account, group)
	reply, err := updateGame(ctx, c.Store, key, decodeGuessGame, guessTTL, func(raw []byte, game guessGame, exists bool) (*guessGame, string, error) {
		if exists && game.State != "finished" {
			host := "玩家"
			for _, player := range game.Players {
				if player.UserID == game.Host {
					host = player.Name
				}
			}
			return nil, fmt.Sprintf("%s 正在主持你说我猜（%s，%d 人）。发送 #加入你说我猜 加入。", host, diceStateLabel(game.State), len(game.Players)), nil
		}
		host := guessPlayer{UserID: user, Name: playerDisplayName(c.Event, 0)}
		next := guessGame{RoundID: p.newRoundID(), State: "lobby", Epoch: 1, Host: host.UserID, Players: []guessPlayer{host}}
		return &next, "已创建你说我猜大厅，你是 1 号玩家。其他群友发送 #加入你说我猜 加入（2–8 人），人齐后发送 #开始你说我猜。", nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

func (p *plugin) handleGuessJoin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "guess")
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
	key := gameKey("guess", account, group)
	reply, err := updateGame(ctx, c.Store, key, decodeGuessGame, guessTTL, func(raw []byte, game guessGame, exists bool) (*guessGame, string, error) {
		if !exists || game.State == "finished" {
			return nil, "当前没有你说我猜大厅，发送 #发起你说我猜 开一局吧。", nil
		}
		if game.State != "lobby" {
			return nil, "你说我猜已经开始了，无法中途加入，下一局再来吧。", nil
		}
		if guessIndexPlayer(game, user) >= 0 {
			return nil, "你已经在你说我猜大厅里啦。", nil
		}
		if len(game.Players) >= guessMaxPlayers {
			return nil, fmt.Sprintf("你说我猜最多 %d 位玩家，本局已满。", guessMaxPlayers), nil
		}
		slot := len(game.Players)
		next := game
		next.Players = append(append([]guessPlayer(nil), game.Players...), guessPlayer{UserID: user, Name: playerDisplayName(c.Event, slot)})
		next.Epoch++
		return &next, fmt.Sprintf("你已加入你说我猜大厅，是 %d 号玩家。当前 %d 人，发送 #开始你说我猜 开始。", slot+1, len(next.Players)), nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

func (p *plugin) handleGuessBegin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "guess")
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
	if len(p.guessBank) == 0 {
		return pluginkit.ReplyText(ctx, c, "词库暂时为空，无法开始你说我猜。")
	}
	now := p.localNow().Unix()
	key := gameKey("guess", account, group)
	var started guessGame
	startedOK := false
	reply, err := updateGame(ctx, c.Store, key, decodeGuessGame, guessTTL, func(raw []byte, game guessGame, exists bool) (*guessGame, string, error) {
		if !exists || game.State == "finished" {
			return nil, "当前没有你说我猜大厅，发送 #发起你说我猜 开一局吧。", nil
		}
		if game.State == "playing" {
			return nil, "你说我猜已经开始了，发送 #猜 答案 抢答吧。", nil
		}
		if guessIndexPlayer(game, user) < 0 {
			return nil, "只有已加入大厅的玩家可以开始，请先发送 #加入你说我猜。", nil
		}
		if len(game.Players) < guessMinPlayers {
			return nil, fmt.Sprintf("至少需要 %d 位玩家才能开始，当前 %d 人。", guessMinPlayers, len(game.Players)), nil
		}
		deck := shuffleStrings(p.guessBank, p.randInt)
		if len(deck) == 0 {
			return nil, "词库暂时为空，无法开始。", nil
		}
		next := game
		next.Players = append([]guessPlayer(nil), game.Players...)
		next.Deck = deck
		next.DeckPos = 0
		next.Word = deck[0]
		next.State = "playing"
		next.Turn = 0
		next.Round = 1
		next.MaxRounds = len(next.Players)
		next.Swapped = false
		next.Deadline = now + guessRoundSecs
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
	p.writeGuessIndexes(ctx, c.Store, account, group, started.Players, started.RoundID)
	if err := upsertTimer(ctx, c.Store, timerItem{Kind: "guess", Key: key, Account: account, Group: group, Epoch: started.Epoch, Deadline: started.Deadline}); err != nil {
		p.warn("timer-upsert", "guess", err)
	}
	describer := started.Players[started.Turn]
	privateFailed := p.sendPrivate(ctx, c.Sender, account, describer.UserID, guessPrivateWordText(started.Word, started.Round, started.MaxRounds)) != nil
	var builder strings.Builder
	fmt.Fprintf(&builder, "【你说我猜】开始！共 %d 位玩家，每人轮流当一轮出题人，共 %d 题。", len(started.Players), started.MaxRounds)
	if privateFailed {
		builder.WriteString("\n私聊发题失败，请出题人私聊发送 #看题目 查看题目。")
	} else {
		builder.WriteString("\n题目已私聊发给出题人，可随时私聊发送 #看题目 或发送 #换词 更换一次。")
	}
	builder.WriteString("\n其他人发送 #猜 答案 抢答，每题 90 秒。")
	_, err = c.Reply(ctx, sdk.At(describer.UserID), sdk.Text(" "+builder.String()))
	return sdk.Stop, err
}

func (p *plugin) handleGuessPeek(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "guess")
	if !ok || c.Store == nil {
		return sdk.Next, nil
	}
	if eventIsGroup(c) {
		return p.rejectPrivateOnly(ctx, c)
	}
	account, user := accountIDOf(c), c.Event.UserID
	if account <= 0 || user <= 0 {
		return sdk.Next, nil
	}
	raw, err := loadRaw(ctx, c.Store, userKey("guess", account, user))
	if err != nil {
		return sdk.Stop, err
	}
	if raw == nil {
		return pluginkit.ReplyText(ctx, c, "你当前没有参与进行中的你说我猜对局。")
	}
	var index guessUserIndex
	if json.Unmarshal(raw, &index) != nil || index.Account != account || index.Group <= 0 || !validRoundID(index.RoundID) {
		_ = c.Store.Delete(ctx, userKey("guess", account, user))
		return pluginkit.ReplyText(ctx, c, "这条出题记录已失效，请重新参与一局。")
	}
	gameRaw, err := loadRaw(ctx, c.Store, gameKey("guess", account, index.Group))
	if err != nil {
		return sdk.Stop, err
	}
	if gameRaw != nil {
		if game, ok := decodeGuessGame(gameRaw); ok && game.State == "playing" && game.RoundID == index.RoundID {
			if game.Turn >= 0 && game.Turn < len(game.Players) && game.Players[game.Turn].UserID == user {
				return pluginkit.ReplyText(ctx, c, fmt.Sprintf("【你说我猜】你的题目是「%s」（第 %d/%d 轮）。\n请用文字或图片描述提示，不要直接说出词面；发送 #换词 可更换一次。", game.Word, game.Round, game.MaxRounds))
			}
			if guessIndexPlayer(game, user) >= 0 {
				return pluginkit.ReplyText(ctx, c, "当前轮不是你出题哦。")
			}
		}
	}
	_ = c.Store.Delete(ctx, userKey("guess", account, user))
	return pluginkit.ReplyText(ctx, c, "当前没有进行中的题目，请等待下一题吧。")
}

func (p *plugin) guessLookupGroup(ctx context.Context, c *sdk.Context, account, user int64) (int64, string) {
	if eventIsGroup(c) {
		return groupIDOf(c), ""
	}
	raw, err := loadRaw(ctx, c.Store, userKey("guess", account, user))
	if err != nil || raw == nil {
		return 0, "你当前没有参与进行中的你说我猜对局。"
	}
	var index guessUserIndex
	if json.Unmarshal(raw, &index) != nil || index.Account != account || index.Group <= 0 || !validRoundID(index.RoundID) {
		_ = c.Store.Delete(ctx, userKey("guess", account, user))
		return 0, "这条出题记录已失效，请重新参与一局。"
	}
	return index.Group, ""
}

func (p *plugin) handleGuessSwap(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "guess")
	if !ok || c.Store == nil {
		return sdk.Next, nil
	}
	account, user := accountIDOf(c), c.Event.UserID
	if account <= 0 || user <= 0 {
		return sdk.Next, nil
	}
	group, lookupErr := p.guessLookupGroup(ctx, c, account, user)
	if lookupErr != "" {
		return pluginkit.ReplyText(ctx, c, lookupErr)
	}
	if group <= 0 {
		return p.rejectGroupOnly(ctx, c)
	}
	inGroup := eventIsGroup(c)
	now := p.localNow().Unix()
	key := gameKey("guess", account, group)
	var nextWord, describerName string
	var nextEpoch uint64
	var nextDeadline int64
	swappedOK := false
	reply, err := updateGame(ctx, c.Store, key, decodeGuessGame, guessTTL, func(raw []byte, game guessGame, exists bool) (*guessGame, string, error) {
		if !exists || game.State != "playing" || len(game.Players) == 0 {
			return nil, "当前没有进行中的你说我猜对局。", nil
		}
		if game.Turn < 0 || game.Turn >= len(game.Players) || game.Players[game.Turn].UserID != user {
			return nil, "只有当前出题人可以换词。", nil
		}
		if game.Swapped {
			return nil, "本轮已经换过词啦，继续描述吧。", nil
		}
		if len(game.Deck) < 2 {
			return nil, "词库不足，无法换词。", nil
		}
		candidate := ""
		nextPos := game.DeckPos
		for step := 1; step <= len(game.Deck); step++ {
			tryPos := (game.DeckPos + step) % len(game.Deck)
			if game.Deck[tryPos] != game.Word {
				nextPos = tryPos
				candidate = game.Deck[tryPos]
				break
			}
		}
		if candidate == "" {
			return nil, "词库不足，无法换词。", nil
		}
		next := game
		next.Players = append([]guessPlayer(nil), game.Players...)
		next.DeckPos = nextPos
		next.Word = candidate
		next.Swapped = true
		next.Deadline = now + guessRoundSecs
		next.Epoch++
		nextWord = candidate
		nextEpoch = next.Epoch
		nextDeadline = next.Deadline
		describerName = game.Players[game.Turn].Name
		swappedOK = true
		return &next, "", nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	if reply != "" {
		return pluginkit.ReplyText(ctx, c, reply)
	}
	if !swappedOK {
		return sdk.Next, nil
	}
	if err := upsertTimer(ctx, c.Store, timerItem{Kind: "guess", Key: key, Account: account, Group: group, Epoch: nextEpoch, Deadline: nextDeadline}); err != nil {
		p.warn("timer-upsert", "guess", err)
	}
	sendErr := p.sendPrivate(ctx, c.Sender, account, user, fmt.Sprintf("【你说我猜】换词成功：你的新题目是「%s」。\n请继续用文字或图片描述提示，不要直接说出词面。", nextWord))
	if inGroup {
		msg := fmt.Sprintf("已为 %s 更换本轮题目。", describerName)
		if sendErr != nil {
			msg += "私聊投递失败，请私聊发送 #看题目 查看新题目。"
		}
		_, err = c.Reply(ctx, sdk.Text(msg))
		return sdk.Stop, err
	}
	if sendErr != nil {
		return pluginkit.ReplyText(ctx, c, "已更换题目，但私聊投递失败，请发送 #看题目 查看。")
	}
	return pluginkit.ReplyText(ctx, c, "已更换题目，请查看私聊消息或发送 #看题目。")
}

type guessAdvanceOutcome struct {
	kind          string // finished, advanced
	previousWord  string
	oldEpoch      uint64
	guesserName   string
	guesserID     int64
	describerName string
	finished      guessGame
	next          guessGame
}

func (p *plugin) handleGuessAnswer(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.ready(c, "guess")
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
	match := guessAnswerPattern.FindStringSubmatch(pluginkit.CommandText(c.Event))
	if match == nil {
		return pluginkit.ReplyText(ctx, c, "发送 #猜 答案 抢答。")
	}
	answer := strings.TrimSpace(match[1])
	if answer == "" || len([]rune(answer)) > 60 {
		return pluginkit.ReplyText(ctx, c, "回答请控制在 1–60 字以内。")
	}
	now := p.localNow().Unix()
	key := gameKey("guess", account, group)
	var result guessAdvanceOutcome
	reply, err := updateGame(ctx, c.Store, key, decodeGuessGame, guessTTL, func(raw []byte, game guessGame, exists bool) (*guessGame, string, error) {
		if !exists || game.State != "playing" {
			return nil, "当前没有进行中的你说我猜对局，发送 #发起你说我猜 开一局吧。", nil
		}
		guesser := guessIndexPlayer(game, user)
		if guesser < 0 {
			return nil, "你不在本局你说我猜中，等待下一局吧。", nil
		}
		if game.Turn >= 0 && game.Turn < len(game.Players) && game.Players[game.Turn].UserID == user {
			return nil, "出题人不能作答哦，请等待其他玩家猜测。", nil
		}
		if !strings.EqualFold(strings.TrimSpace(answer), strings.TrimSpace(game.Word)) {
			return nil, "不对哦，再想想～", nil
		}
		next := game
		next.Players = append([]guessPlayer(nil), game.Players...)
		next.Players[guesser].Score++
		next.Players[guesser].Correct++
		describer := next.Turn
		if describer < 0 || describer >= len(next.Players) {
			return nil, "对局记录异常，请重新开始一局。", nil
		}
		next.Players[describer].Score++
		next.Players[describer].Assist++
		result = guessAdvanceOutcome{
			previousWord:  game.Word,
			oldEpoch:      game.Epoch,
			guesserName:   game.Players[guesser].Name,
			guesserID:     game.Players[guesser].UserID,
			describerName: game.Players[describer].Name,
		}
		if game.Round >= game.MaxRounds {
			next.State = "finished"
			next.Epoch++
			result.kind = "finished"
			result.finished = next
			return &next, "", nil
		}
		advanced, ok := guessAdvance(next, now)
		if !ok {
			return nil, "词库暂时为空，无法继续出题。", nil
		}
		result.kind = "advanced"
		result.next = advanced
		return &advanced, "", nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	if reply != "" {
		return pluginkit.ReplyText(ctx, c, reply)
	}
	switch result.kind {
	case "finished":
		p.clearGuessIndexes(ctx, c.Store, account, result.finished.Players)
		_ = removeTimerIfEpoch(ctx, c.Store, "guess", key, result.oldEpoch)
		if _, err := c.Reply(ctx, sdk.Text(fmt.Sprintf("答对啦！答案「%s」+1 分，出题人 %s +1 助攻分。", result.previousWord, result.describerName))); err != nil {
			p.warn("guess-reply", "guess", err)
		}
		view := buildScoreCardView("你说我猜 · 积分榜", "GUESS PARTY", "完场", "全部题目已完成，看看大家的默契分数。", guessScoreRows(result.finished))
		if _, err := p.sendCard(ctx, c, cfg, "score", view, guessScoreText(result.finished)); err != nil {
			return sdk.Stop, err
		}
		return sdk.Stop, nil
	case "advanced":
		if err := upsertTimer(ctx, c.Store, timerItem{Kind: "guess", Key: key, Account: account, Group: group, Epoch: result.next.Epoch, Deadline: result.next.Deadline}); err != nil {
			p.warn("timer-upsert", "guess", err)
		}
		nextDescriber := result.next.Players[result.next.Turn]
		privateFailed := p.sendPrivate(ctx, c.Sender, account, nextDescriber.UserID, guessPrivateWordText(result.next.Word, result.next.Round, result.next.MaxRounds)) != nil
		text := fmt.Sprintf(" 答对啦！答案「%s」+1 分，出题人 %s +1 助攻分。", result.previousWord, result.describerName)
		if privateFailed {
			text += fmt.Sprintf("\n%s 请开始第 %d/%d 轮描述（私聊发题失败，请私聊发送 #看题目 查看题目，90 秒）。", nextDescriber.Name, result.next.Round, result.next.MaxRounds)
		} else {
			text += fmt.Sprintf("\n%s 请开始第 %d/%d 轮描述（90 秒）。", nextDescriber.Name, result.next.Round, result.next.MaxRounds)
		}
		_, err = c.Reply(ctx, sdk.At(nextDescriber.UserID), sdk.Text(" "+text))
		return sdk.Stop, err
	default:
		return sdk.Next, nil
	}
}

func (p *plugin) handleGuessSkip(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.ready(c, "guess")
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
	now := p.localNow().Unix()
	key := gameKey("guess", account, group)
	var result guessAdvanceOutcome
	reply, err := updateGame(ctx, c.Store, key, decodeGuessGame, guessTTL, func(raw []byte, game guessGame, exists bool) (*guessGame, string, error) {
		if !exists || game.State != "playing" {
			return nil, "当前没有进行中的你说我猜对局。", nil
		}
		describer := guessIndexPlayer(game, user)
		if user != game.Host && describer != game.Turn {
			return nil, "只有当前出题人或发起者可以跳过本词。", nil
		}
		next := game
		next.Players = append([]guessPlayer(nil), game.Players...)
		result = guessAdvanceOutcome{previousWord: game.Word, oldEpoch: game.Epoch}
		if game.Round >= game.MaxRounds {
			next.State = "finished"
			next.Epoch++
			result.kind = "finished"
			result.finished = next
			return &next, "", nil
		}
		advanced, ok := guessAdvance(next, now)
		if !ok {
			return nil, "词库暂时为空，无法继续出题。", nil
		}
		result.kind = "advanced"
		result.next = advanced
		return &advanced, "", nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	if reply != "" {
		return pluginkit.ReplyText(ctx, c, reply)
	}
	switch result.kind {
	case "finished":
		p.clearGuessIndexes(ctx, c.Store, account, result.finished.Players)
		_ = removeTimerIfEpoch(ctx, c.Store, "guess", key, result.oldEpoch)
		if _, err := c.Reply(ctx, sdk.Text(fmt.Sprintf("已跳过本题，答案「%s」。", result.previousWord))); err != nil {
			return sdk.Stop, err
		}
		view := buildScoreCardView("你说我猜 · 积分榜", "GUESS PARTY", "完场", "全部题目已完成，看看大家的默契分数。", guessScoreRows(result.finished))
		if _, err := p.sendCard(ctx, c, cfg, "score", view, guessScoreText(result.finished)); err != nil {
			return sdk.Stop, err
		}
		return sdk.Stop, nil
	case "advanced":
		if err := upsertTimer(ctx, c.Store, timerItem{Kind: "guess", Key: key, Account: account, Group: group, Epoch: result.next.Epoch, Deadline: result.next.Deadline}); err != nil {
			p.warn("timer-upsert", "guess", err)
		}
		nextDescriber := result.next.Players[result.next.Turn]
		privateFailed := p.sendPrivate(ctx, c.Sender, account, nextDescriber.UserID, guessPrivateWordText(result.next.Word, result.next.Round, result.next.MaxRounds)) != nil
		text := fmt.Sprintf(" 已跳过本题，答案「%s」。请开始第 %d/%d 轮描述（90 秒）。", result.previousWord, result.next.Round, result.next.MaxRounds)
		if privateFailed {
			text += "私聊发题失败，请私聊发送 #看题目 查看题目。"
		}
		_, err = c.Reply(ctx, sdk.At(nextDescriber.UserID), sdk.Text(text))
		return sdk.Stop, err
	default:
		return sdk.Next, nil
	}
}

func (p *plugin) handleGuessAbort(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "guess")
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
	key := gameKey("guess", account, group)
	var players []guessPlayer
	var oldEpoch uint64
	ended := false
	reply, err := updateGame(ctx, c.Store, key, decodeGuessGame, guessTTL, func(raw []byte, game guessGame, exists bool) (*guessGame, string, error) {
		if !exists || game.State == "finished" {
			return nil, "当前没有进行中的你说我猜对局。", nil
		}
		privileged := c.Permissions.IsMaster || c.Permissions.IsOwner || c.Permissions.IsAdmin
		if user != game.Host && !privileged {
			return nil, "只有发起者或管理员可以结束你说我猜。", nil
		}
		next := game
		next.Players = append([]guessPlayer(nil), game.Players...)
		next.State = "finished"
		next.Epoch++
		players = game.Players
		oldEpoch = game.Epoch
		ended = true
		return &next, "已结束本局你说我猜。", nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	if ended {
		p.clearGuessIndexes(ctx, c.Store, account, players)
		_ = removeTimerIfEpoch(ctx, c.Store, "guess", key, oldEpoch)
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

func guessScoreRows(game guessGame) []cardRow {
	players := append([]guessPlayer(nil), game.Players...)
	sort.SliceStable(players, func(i, j int) bool {
		if players[i].Score != players[j].Score {
			return players[i].Score > players[j].Score
		}
		if players[i].Correct != players[j].Correct {
			return players[i].Correct > players[j].Correct
		}
		return players[i].UserID < players[j].UserID
	})
	rows := make([]cardRow, 0, len(players))
	for index, player := range players {
		rows = append(rows, cardRow{
			Rank:   index + 1,
			Name:   player.Name,
			Detail: fmt.Sprintf("答对 %d 次 · 助攻 %d 次", player.Correct, player.Assist),
			Value:  fmt.Sprintf("%d 分", player.Score),
			Top:    index < 3,
		})
	}
	return rows
}

func guessScoreText(game guessGame) string {
	rows := guessScoreRows(game)
	var builder strings.Builder
	builder.WriteString("【你说我猜 · 积分榜】\n")
	for _, row := range rows {
		fmt.Fprintf(&builder, "· 第 %d 名 %s：%s（%s）\n", row.Rank, row.Name, row.Value, row.Detail)
	}
	return strings.TrimRight(builder.String(), "\n")
}

// expireGuess handles the 90-second question timeout from the party.timers task.
// ctx is the per-item context (20s total from the parent plugin context): the
// state phase derives its own short timerBudget and the notification phase
// derives bounded sub-budgets with a reserved text fallback and rollback time.
func (p *plugin) expireGuess(ctx context.Context, t *sdk.TaskContext, item timerItem, cfg Config) {
	if t == nil || t.Store == nil || t.Sender == nil {
		return
	}
	now := p.localNow().Unix()
	key := item.Key
	var result guessAdvanceOutcome
	var previous guessGame
	stateCtx, cancelState := context.WithTimeout(ctx, timerBudget)
	defer cancelState()
	reply, err := updateGame(stateCtx, t.Store, key, decodeGuessGame, timeoutGuessTTL, func(raw []byte, game guessGame, exists bool) (*guessGame, string, error) {
		if !exists || game.State != "playing" || game.Epoch != item.Epoch {
			return nil, "stale", nil
		}
		previous = game
		result = guessAdvanceOutcome{previousWord: game.Word, oldEpoch: game.Epoch}
		next := game
		next.Players = append([]guessPlayer(nil), game.Players...)
		if game.Round >= game.MaxRounds {
			next.State = "finished"
			next.Epoch++
			result.kind = "finished"
			result.finished = next
			return &next, "", nil
		}
		advanced, ok := guessAdvance(next, now)
		if !ok {
			return nil, "stale", nil
		}
		result.kind = "advanced"
		result.next = advanced
		return &advanced, "", nil
	})
	if err != nil {
		cancelState()
		p.warn("guess-timeout", "guess", err)
		return
	}
	if reply == "stale" || result.kind == "" {
		_ = removeTimerIfEpoch(stateCtx, t.Store, "guess", key, item.Epoch)
		cancelState()
		return
	}
	switch result.kind {
	case "finished":
		p.clearGuessIndexes(stateCtx, t.Store, item.Account, result.finished.Players)
		_ = removeTimerIfEpoch(stateCtx, t.Store, "guess", key, result.oldEpoch)
		cancelState()
		preLimit, _ := p.notifyLimits(ctx, true)
		notified := false
		notifyCtx, cancelNotify := p.contextWithDeadline(ctx, p.notifyBudget(), preLimit)
		if err := p.sendGroupSegments(notifyCtx, t.Sender, item.Account, item.Group, sdk.Text(fmt.Sprintf("⏰ 时间到！本题答案「%s」，本轮无人猜中。", result.previousWord))); err != nil {
			p.warn("guess-timeout-notify", "guess", err)
		} else {
			notified = true
		}
		cancelNotify()
		view := buildScoreCardView("你说我猜 · 积分榜", "GUESS PARTY", "完场", "全部题目已完成，看看大家的默契分数。", guessScoreRows(result.finished))
		if err := p.sendTaskCard(ctx, t, cfg, item.Account, item.Group, "guess", "score", view, guessScoreText(result.finished)); err != nil {
			p.warn("guess-timeout-card", "guess", err)
		} else {
			notified = true
		}
		if !notified {
			p.handleGuessNotifyFailure(ctx, t, item, key, previous, result.finished)
		}
	case "advanced":
		if err := upsertTimer(stateCtx, t.Store, timerItem{Kind: "guess", Key: key, Account: item.Account, Group: item.Group, Epoch: result.next.Epoch, Deadline: result.next.Deadline}); err != nil {
			p.warn("timer-upsert", "guess", err)
		}
		cancelState()
		preLimit, finalLimit := p.notifyLimits(ctx, true)
		nextDescriber := result.next.Players[result.next.Turn]
		notified := false
		privateCtx, cancelPrivate := p.contextWithDeadline(ctx, p.notifyBudget(), preLimit)
		privateErr := p.sendPrivate(privateCtx, t.Sender, item.Account, nextDescriber.UserID, guessPrivateWordText(result.next.Word, result.next.Round, result.next.MaxRounds))
		cancelPrivate()
		if privateErr != nil {
			p.warn("guess-timeout-notify", "guess", privateErr)
		} else {
			notified = true
		}
		text := fmt.Sprintf("⏰ 时间到！本题答案「%s」。%s 请开始第 %d/%d 轮描述（90 秒）。", result.previousWord, nextDescriber.Name, result.next.Round, result.next.MaxRounds)
		if privateErr != nil {
			text += "私聊发题失败，请私聊发送 #看题目 查看题目。"
		}
		groupCtx, cancelGroup := p.contextWithDeadline(ctx, p.notifyBudget(), finalLimit)
		if err := p.sendGroupSegments(groupCtx, t.Sender, item.Account, item.Group, sdk.At(nextDescriber.UserID), sdk.Text(" "+text)); err != nil {
			p.warn("guess-timeout-notify", "guess", err)
		} else {
			notified = true
		}
		cancelGroup()
		if !notified {
			p.handleGuessNotifyFailure(ctx, t, item, key, previous, result.next)
		}
	}
}

func (p *plugin) handleGuessNotifyFailure(ctx context.Context, t *sdk.TaskContext, item timerItem, key string, previous, expected guessGame) {
	failures := item.Failures + 1
	if failures >= maxRollbackFailures {
		p.warn("guess-timeout-rollback-exhausted", "guess", errTimeoutRollbackExhausted)
		return
	}
	rollbackItem := item
	rollbackItem.Failures = failures
	p.rollbackGuessTimeout(ctx, t, rollbackItem, key, previous, expected)
}

func timeoutGuessTTL(game guessGame) time.Duration {
	if game.State == "finished" {
		return timeoutFinishedTTL
	}
	return guessTTL(game)
}

func sameGuessState(a, b guessGame) bool {
	if a.RoundID != b.RoundID || a.State != b.State || a.Epoch != b.Epoch || a.Host != b.Host ||
		a.Turn != b.Turn || a.Round != b.Round || a.MaxRounds != b.MaxRounds || a.DeckPos != b.DeckPos ||
		a.Word != b.Word || a.Swapped != b.Swapped || a.Deadline != b.Deadline ||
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

// rollbackGuessTimeout restores the pre-timeout game state and the original
// timer entry (carrying the consecutive failure count) when every notification
// attempt failed, so the next tick retries the same Epoch.
func (p *plugin) rollbackGuessTimeout(ctx context.Context, t *sdk.TaskContext, item timerItem, key string, previous, expected guessGame) {
	stateCtx, cancel := context.WithTimeout(ctx, timerBudget)
	defer cancel()
	rolledBack := false
	_, err := updateGame(stateCtx, t.Store, key, decodeGuessGame, guessTTL, func(raw []byte, game guessGame, exists bool) (*guessGame, string, error) {
		if !exists || !sameGuessState(game, expected) {
			return nil, "", nil
		}
		rollback := previous
		rollback.Players = append([]guessPlayer(nil), previous.Players...)
		rolledBack = true
		return &rollback, "", nil
	})
	if err != nil {
		p.warn("guess-timeout-rollback", "guess", err)
		return
	}
	if !rolledBack {
		p.warn("guess-timeout-rollback", "guess", errTimeoutRollbackStateChanged)
		return
	}
	if previous.State == "playing" {
		p.writeGuessIndexes(stateCtx, t.Store, item.Account, item.Group, previous.Players, previous.RoundID)
	}
	if err := upsertTimer(stateCtx, t.Store, item); err != nil {
		p.warn("timer-upsert", "guess", err)
	}
}
