package party

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	storyMinPlayers  = 2
	storyMaxPlayers  = 8
	storyMaxRounds   = 2
	storyMaxSegments = 12
)

var storyWritePattern = regexp.MustCompile(`^[#/](?:续写|讲述)\s*(.+)$`)

type storyPlayer struct {
	UserID int64  `json:"user_id"`
	Name   string `json:"name"`
}

type storySegment struct {
	Round   int    `json:"round"`
	Author  int64  `json:"author"`
	Name    string `json:"name"`
	Keyword string `json:"keyword"`
	Text    string `json:"text"`
}

type storyGame struct {
	RoundID   string         `json:"round_id"`
	State     string         `json:"state"`
	Epoch     uint64         `json:"epoch"`
	Host      int64          `json:"host"`
	Players   []storyPlayer  `json:"players"`
	Turn      int            `json:"turn"`
	Round     int            `json:"round"`
	MaxRounds int            `json:"max_rounds"`
	Opening   string         `json:"opening"`
	Keywords  []string       `json:"keywords"`
	Segments  []storySegment `json:"segments"`
}

func decodeStoryGame(raw []byte) (storyGame, bool) {
	var game storyGame
	if json.Unmarshal(raw, &game) != nil || !validRoundID(game.RoundID) {
		return storyGame{}, false
	}
	if game.State != "lobby" && game.State != "playing" && game.State != "finished" {
		return storyGame{}, false
	}
	if len(game.Players) > storyMaxPlayers || game.Turn < 0 || len(game.Segments) > storyMaxSegments {
		return storyGame{}, false
	}
	if game.MaxRounds < 0 || game.MaxRounds > storyMaxRounds || game.Round < 0 {
		return storyGame{}, false
	}
	if game.State == "playing" {
		if len(game.Players) < storyMinPlayers || game.Turn >= len(game.Players) {
			return storyGame{}, false
		}
		if game.Round < 1 || game.Round > storyMaxRounds || game.MaxRounds < 1 || game.MaxRounds > storyMaxRounds {
			return storyGame{}, false
		}
		if len(game.Keywords) < 1 || len(game.Keywords) > storyMaxSegments || len(game.Segments) >= len(game.Keywords) {
			return storyGame{}, false
		}
	}
	return game, true
}

func storyTTL(game storyGame) time.Duration {
	switch game.State {
	case "finished":
		return finishedTTL
	case "lobby":
		return lobbyTTL
	default:
		return activeGameTTL
	}
}

func storyIndexPlayer(game storyGame, user int64) int {
	for index, player := range game.Players {
		if player.UserID == user {
			return index
		}
	}
	return -1
}

func storyKeywordsFor(bank []string, count int, randInt func(int) int) []string {
	if count <= 0 || len(bank) == 0 {
		return nil
	}
	deck := shuffleStrings(bank, randInt)
	chosen := make([]string, 0, count)
	for len(chosen) < count {
		for _, keyword := range deck {
			if len(chosen) >= count {
				break
			}
			if keyword != "" {
				chosen = append(chosen, keyword)
			}
		}
		if len(deck) == 0 {
			break
		}
		// Avoid an infinite loop when every entry is empty.
		if len(chosen) == 0 {
			break
		}
	}
	return chosen
}

func (p *plugin) handleStoryLobby(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "story")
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
	key := gameKey("story", account, group)
	reply, err := updateGame(ctx, c.Store, key, decodeStoryGame, storyTTL, func(raw []byte, game storyGame, exists bool) (*storyGame, string, error) {
		if exists && game.State != "finished" {
			host := "玩家"
			for _, player := range game.Players {
				if player.UserID == game.Host {
					host = player.Name
				}
			}
			return nil, fmt.Sprintf("%s 正在主持故事接龙（%s，%d 人）。发送 #加入故事接龙 加入。", host, diceStateLabel(game.State), len(game.Players)), nil
		}
		host := storyPlayer{UserID: user, Name: playerDisplayName(c.Event, 0)}
		next := storyGame{RoundID: p.newRoundID(), State: "lobby", Epoch: 1, Host: host.UserID, Players: []storyPlayer{host}}
		return &next, "已创建故事接龙大厅，你是 1 号玩家。其他群友发送 #加入故事接龙 加入（2–8 人），人齐后发送 #开始故事接龙。", nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

func (p *plugin) handleStoryJoin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "story")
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
	key := gameKey("story", account, group)
	reply, err := updateGame(ctx, c.Store, key, decodeStoryGame, storyTTL, func(raw []byte, game storyGame, exists bool) (*storyGame, string, error) {
		if !exists || game.State == "finished" {
			return nil, "当前没有故事接龙大厅，发送 #发起故事接龙 开一个吧。", nil
		}
		if game.State != "lobby" {
			return nil, "故事接龙已经开始了，无法中途加入，下一局再来吧。", nil
		}
		if storyIndexPlayer(game, user) >= 0 {
			return nil, "你已经在故事接龙大厅里啦。", nil
		}
		if len(game.Players) >= storyMaxPlayers {
			return nil, fmt.Sprintf("故事接龙最多 %d 位玩家，本局已满。", storyMaxPlayers), nil
		}
		slot := len(game.Players)
		next := game
		next.Players = append(append([]storyPlayer(nil), game.Players...), storyPlayer{UserID: user, Name: playerDisplayName(c.Event, slot)})
		next.Epoch++
		return &next, fmt.Sprintf("你已加入故事接龙大厅，是 %d 号玩家。当前 %d 人，发送 #开始故事接龙 开始。", slot+1, len(next.Players)), nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

func (p *plugin) handleStoryBegin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "story")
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
	if len(p.storyKeywords) == 0 {
		return pluginkit.ReplyText(ctx, c, "关键词库暂时为空，无法开始故事接龙。")
	}
	opening := "夜风轻轻吹过小镇，一段新的故事正要开始。"
	if len(p.storyOpenings) > 0 {
		opening = p.storyOpenings[p.randInt(len(p.storyOpenings))]
	}
	key := gameKey("story", account, group)
	var started storyGame
	startedOK := false
	reply, err := updateGame(ctx, c.Store, key, decodeStoryGame, storyTTL, func(raw []byte, game storyGame, exists bool) (*storyGame, string, error) {
		if !exists || game.State == "finished" {
			return nil, "当前没有故事接龙大厅，发送 #发起故事接龙 开一个吧。", nil
		}
		if game.State == "playing" {
			return nil, "故事接龙已经开始了，等待当前玩家续写吧。", nil
		}
		if storyIndexPlayer(game, user) < 0 {
			return nil, "只有已加入大厅的玩家可以开始，请先发送 #加入故事接龙。", nil
		}
		if len(game.Players) < storyMinPlayers {
			return nil, fmt.Sprintf("至少需要 %d 位玩家才能开始，当前 %d 人。", storyMinPlayers, len(game.Players)), nil
		}
		maxSegments := len(game.Players) * storyMaxRounds
		if maxSegments > storyMaxSegments {
			maxSegments = storyMaxSegments
		}
		keywords := storyKeywordsFor(p.storyKeywords, maxSegments, p.randInt)
		if len(keywords) == 0 {
			return nil, "关键词库暂时为空，无法开始故事接龙。", nil
		}
		next := game
		next.Players = append([]storyPlayer(nil), game.Players...)
		next.State = "playing"
		next.Turn = 0
		next.Round = 1
		next.MaxRounds = storyMaxRounds
		next.Opening = opening
		next.Keywords = keywords
		next.Segments = nil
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
	if !startedOK || len(started.Players) == 0 || len(started.Keywords) == 0 {
		return sdk.Next, nil
	}
	first := started.Players[started.Turn]
	head := fmt.Sprintf("📖 故事接龙开始！\n开篇：%s\n第 1 段关键词：「%s」\n", started.Opening, started.Keywords[0])
	_, err = c.Reply(ctx, sdk.At(first.UserID), sdk.Text(" "+head+"请发送 #续写 <4–160 字正文> 接龙。"))
	return sdk.Stop, err
}

type storyOutcome struct {
	finished bool
	oldEpoch uint64
	segment  storySegment
	next     storyGame
	nextName string
}

func (p *plugin) handleStoryWrite(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.ready(c, "story")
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
	match := storyWritePattern.FindStringSubmatch(pluginkit.CommandText(c.Event))
	if match == nil {
		return pluginkit.ReplyText(ctx, c, "请发送 #续写 <4–160 字正文>。")
	}
	text, valid := sanitizeStoryText(match[1])
	if !valid {
		return pluginkit.ReplyText(ctx, c, "续写正文需为 4–160 个字符，且不能包含控制字符或双向控制符。")
	}
	key := gameKey("story", account, group)
	var outcome storyOutcome
	reply, err := updateGame(ctx, c.Store, key, decodeStoryGame, storyTTL, func(raw []byte, game storyGame, exists bool) (*storyGame, string, error) {
		if !exists || game.State != "playing" {
			return nil, "当前没有进行中的故事接龙，发送 #发起故事接龙 开一局吧。", nil
		}
		if game.Turn < 0 || game.Turn >= len(game.Players) {
			return nil, "对局记录异常，请重新开始。", nil
		}
		current := game.Players[game.Turn]
		if current.UserID != user {
			return nil, fmt.Sprintf("现在轮到 %s 续写，请稍等一下。", current.Name), nil
		}
		keywordIndex := len(game.Segments)
		if keywordIndex >= len(game.Keywords) {
			return nil, "关键词索引异常，请重新开始故事接龙。", nil
		}
		segment := storySegment{Round: game.Round, Author: user, Name: current.Name, Keyword: game.Keywords[keywordIndex], Text: text}
		next := game
		next.Players = append([]storyPlayer(nil), game.Players...)
		next.Segments = append(append([]storySegment(nil), game.Segments...), segment)
		next.Keywords = append([]string(nil), game.Keywords...)
		outcome = storyOutcome{oldEpoch: game.Epoch, segment: segment}
		nextTurn := (game.Turn + 1) % len(game.Players)
		nextRound := game.Round
		if nextTurn == 0 {
			nextRound++
		}
		next.Turn = nextTurn
		next.Round = nextRound
		if len(next.Segments) >= len(next.Keywords) || nextRound > game.MaxRounds {
			next.State = "finished"
			next.Epoch++
			outcome.finished = true
			outcome.next = next
			return &next, "", nil
		}
		next.Epoch++
		outcome.next = next
		outcome.nextName = next.Players[nextTurn].Name
		return &next, "", nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	if reply != "" {
		return pluginkit.ReplyText(ctx, c, reply)
	}
	if outcome.finished {
		view := buildStoryCardView(outcome.next)
		return p.sendCard(ctx, c, cfg, "story", view, storyText(outcome.next))
	}
	if !outcome.finished && outcome.next.State == "playing" {
		keywordIndex := len(outcome.next.Segments)
		if keywordIndex >= len(outcome.next.Keywords) || outcome.next.Turn >= len(outcome.next.Players) {
			return pluginkit.ReplyText(ctx, c, "关键词索引异常，请重新开始故事接龙。")
		}
		nextKeyword := outcome.next.Keywords[keywordIndex]
		nextPlayer := outcome.next.Players[outcome.next.Turn]
		head := fmt.Sprintf("✅ 第 %d 段已收录（关键词「%s」· 作者 %s）。\n下一段关键词：「%s」· 第 %d 轮\n", len(outcome.next.Segments), outcome.segment.Keyword, outcome.segment.Name, nextKeyword, outcome.next.Round)
		_, err := c.Reply(ctx, sdk.At(nextPlayer.UserID), sdk.Text(" "+head+"请发送 #续写 <4–160 字正文>。"))
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}

func (p *plugin) handleStoryAbort(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.ready(c, "story")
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
	key := gameKey("story", account, group)
	settle := false
	var finished storyGame
	reply, err := updateGame(ctx, c.Store, key, decodeStoryGame, storyTTL, func(raw []byte, game storyGame, exists bool) (*storyGame, string, error) {
		if !exists || game.State == "finished" {
			return nil, "当前没有进行中的故事接龙。", nil
		}
		privileged := c.Permissions.IsMaster || c.Permissions.IsOwner || c.Permissions.IsAdmin
		if user != game.Host && !privileged {
			return nil, "只有发起者或管理员可以结束故事接龙。", nil
		}
		next := game
		next.Players = append([]storyPlayer(nil), game.Players...)
		next.Segments = append([]storySegment(nil), game.Segments...)
		next.Keywords = append([]string(nil), game.Keywords...)
		next.State = "finished"
		next.Epoch++
		if game.State == "playing" && len(game.Segments) > 0 {
			settle = true
			finished = next
			return &next, "", nil
		}
		if game.State == "playing" {
			return &next, "还没有人续写，已取消本局故事接龙。", nil
		}
		return &next, "已取消故事接龙大厅。", nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	if reply != "" {
		return pluginkit.ReplyText(ctx, c, reply)
	}
	if settle {
		view := buildStoryCardView(finished)
		return p.sendCard(ctx, c, cfg, "story", view, storyText(finished))
	}
	return sdk.Stop, nil
}
