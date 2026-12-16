package party

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	diceMinPlayers = 2
	diceMaxPlayers = 6
	dicePerPlayer  = 5
)

var diceBidPattern = regexp.MustCompile(`^[#/](?:叫骰|叫)\s*(\d+)\s*个\s*([1-6])(?:\s*(斋|飞))?$`)

type dicePlayer struct {
	UserID int64              `json:"user_id"`
	Name   string             `json:"name"`
	Dice   [dicePerPlayer]int `json:"dice"`
}

type diceBid struct {
	Player int64  `json:"player"`
	Name   string `json:"name"`
	Count  int    `json:"count"`
	Face   int    `json:"face"`
	Pure   bool   `json:"pure"`
}

type diceGame struct {
	RoundID  string       `json:"round_id"`
	State    string       `json:"state"`
	Epoch    uint64       `json:"epoch"`
	Host     int64        `json:"host"`
	Players  []dicePlayer `json:"players"`
	Turn     int          `json:"turn"`
	LastBid  *diceBid     `json:"last_bid,omitempty"`
	PureOnes bool         `json:"pure_ones"`
}

type diceUserIndex struct {
	Account int64              `json:"account"`
	Group   int64              `json:"group"`
	RoundID string             `json:"round_id"`
	Dice    [dicePerPlayer]int `json:"dice"`
}

func decodeDiceGame(raw []byte) (diceGame, bool) {
	var game diceGame
	if json.Unmarshal(raw, &game) != nil || !validRoundID(game.RoundID) {
		return diceGame{}, false
	}
	if game.State != "lobby" && game.State != "playing" && game.State != "finished" {
		return diceGame{}, false
	}
	if len(game.Players) > diceMaxPlayers || game.Turn < 0 {
		return diceGame{}, false
	}
	if game.State == "playing" && (len(game.Players) < diceMinPlayers || game.Turn >= len(game.Players)) {
		return diceGame{}, false
	}
	return game, true
}

func diceTTL(game diceGame) time.Duration {
	switch game.State {
	case "finished":
		return finishedTTL
	case "lobby":
		return lobbyTTL
	default:
		return diceGameTTL
	}
}

func diceIndexPlayer(game diceGame, user int64) int {
	for index, player := range game.Players {
		if player.UserID == user {
			return index
		}
	}
	return -1
}

func dicePlayerName(game diceGame, user int64) string {
	if index := diceIndexPlayer(game, user); index >= 0 {
		return game.Players[index].Name
	}
	return "玩家"
}

func diceString(dice [dicePerPlayer]int) string {
	parts := make([]string, 0, dicePerPlayer)
	for _, value := range dice {
		parts = append(parts, strconv.Itoa(value))
	}
	return strings.Join(parts, " · ")
}

func diceStateLabel(state string) string {
	switch state {
	case "lobby":
		return "等待加入"
	case "playing":
		return "对局中"
	default:
		return "已结束"
	}
}

// faceOrder gives a strict order within equal counts. 飞 mode uses the
// ordinary order 2<3<4<5<6<1; once 斋 is locked the order is 1<2<3<4<5<6.
func faceOrder(face int, pure bool) int {
	if pure {
		return face
	}
	if face == 1 {
		return 6
	}
	return face - 1
}

func diceHits(game diceGame, bid diceBid) (int, int) {
	total, wild := 0, 0
	for _, player := range game.Players {
		for _, value := range player.Dice {
			if bid.Pure {
				if value == bid.Face {
					total++
				}
				continue
			}
			if value == bid.Face || value == 1 {
				total++
			}
			if value == 1 && bid.Face != 1 {
				wild++
			}
		}
	}
	return total, wild
}

func describeDiceBid(bid diceBid) string {
	mode := "飞"
	if bid.Pure {
		mode = "斋"
	}
	return fmt.Sprintf("%d 个 %d（%s）", bid.Count, bid.Face, mode)
}

func (p *plugin) writeDiceIndexes(ctx context.Context, store sdk.KVStore, account, group int64, game diceGame) []int64 {
	var failed []int64
	for _, player := range game.Players {
		raw, err := json.Marshal(diceUserIndex{Account: account, Group: group, RoundID: game.RoundID, Dice: player.Dice})
		if err != nil {
			failed = append(failed, player.UserID)
			continue
		}
		if err := store.Set(ctx, userKey("dice", account, player.UserID), raw, diceUserIndexTTL); err != nil {
			failed = append(failed, player.UserID)
		}
	}
	return failed
}

func (p *plugin) clearDiceIndexes(ctx context.Context, store sdk.KVStore, account int64, game diceGame) {
	for _, player := range game.Players {
		_ = store.Delete(ctx, userKey("dice", account, player.UserID))
	}
}

func (p *plugin) handleDiceLobby(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "dice")
	if !ok || c.Store == nil || !eventIsGroup(c) {
		if ok && !eventIsGroup(c) {
			return p.rejectGroupOnly(ctx, c)
		}
		return sdk.Next, nil
	}
	account, group, user := accountIDOf(c), groupIDOf(c), c.Event.UserID
	if account <= 0 || group <= 0 || user <= 0 {
		return sdk.Next, nil
	}
	key := gameKey("dice", account, group)
	reply, err := updateGame(ctx, c.Store, key, decodeDiceGame, diceTTL, func(raw []byte, game diceGame, exists bool) (*diceGame, string, error) {
		if exists && game.State != "finished" {
			return nil, fmt.Sprintf("%s 正在主持大话骰（%s，%d 人）。发送 #加入大话骰 加入，或等待开始。",
				dicePlayerName(game, game.Host), diceStateLabel(game.State), len(game.Players)), nil
		}
		host := dicePlayer{UserID: user, Name: playerDisplayName(c.Event, 0)}
		next := diceGame{RoundID: p.newRoundID(), State: "lobby", Epoch: 1, Host: host.UserID, Players: []dicePlayer{host}}
		return &next, "已创建大话骰大厅，你是 1 号玩家。其他群友发送 #加入大话骰 加入（2–6 人），人齐后发送 #开始大话骰。", nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

func (p *plugin) handleDiceJoin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "dice")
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
	key := gameKey("dice", account, group)
	reply, err := updateGame(ctx, c.Store, key, decodeDiceGame, diceTTL, func(raw []byte, game diceGame, exists bool) (*diceGame, string, error) {
		if !exists || game.State == "finished" {
			return nil, "当前没有大话骰大厅，发送 #发起大话骰 开一桌。", nil
		}
		if game.State != "lobby" {
			return nil, "大话骰已经开始了，无法中途加入，下一局再来吧。", nil
		}
		if diceIndexPlayer(game, user) >= 0 {
			return nil, "你已经在大话骰大厅里啦。", nil
		}
		if len(game.Players) >= diceMaxPlayers {
			return nil, fmt.Sprintf("大话骰最多 %d 位玩家，本局已满。", diceMaxPlayers), nil
		}
		slot := len(game.Players)
		next := game
		next.Players = append(append([]dicePlayer(nil), game.Players...), dicePlayer{UserID: user, Name: playerDisplayName(c.Event, slot)})
		next.Epoch++
		return &next, fmt.Sprintf("你已加入大话骰大厅，是 %d 号玩家。当前 %d 人，发送 #开始大话骰 开始。", slot+1, len(next.Players)), nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

func (p *plugin) handleDiceBegin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "dice")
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
	key := gameKey("dice", account, group)
	var started diceGame
	startedOK := false
	reply, err := updateGame(ctx, c.Store, key, decodeDiceGame, diceTTL, func(raw []byte, game diceGame, exists bool) (*diceGame, string, error) {
		if !exists || game.State == "finished" {
			return nil, "当前没有大话骰大厅，发送 #发起大话骰 开一桌。", nil
		}
		if game.State == "playing" {
			return nil, "大话骰已经开始了，发送 #叫骰 叫骰吧。", nil
		}
		if diceIndexPlayer(game, user) < 0 {
			return nil, "只有已加入大厅的玩家可以开始，请先发送 #加入大话骰。", nil
		}
		if len(game.Players) < diceMinPlayers {
			return nil, fmt.Sprintf("至少需要 %d 位玩家才能开始，当前 %d 人。", diceMinPlayers, len(game.Players)), nil
		}
		next := game
		next.Players = append([]dicePlayer(nil), game.Players...)
		for index := range next.Players {
			var dice [dicePerPlayer]int
			for roll := range dice {
				dice[roll] = p.randInt(6) + 1
			}
			next.Players[index].Dice = dice
		}
		next.State = "playing"
		next.Turn = 0
		next.LastBid = nil
		next.PureOnes = false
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
	if !startedOK {
		return sdk.Next, nil
	}
	indexFailed := p.writeDiceIndexes(ctx, c.Store, account, group, started)
	failedIDs := make([]int64, 0)
	seenFailed := map[int64]bool{}
	recordFailed := func(userID int64) {
		if !seenFailed[userID] {
			seenFailed[userID] = true
			failedIDs = append(failedIDs, userID)
		}
	}
	for _, player := range started.Players {
		text := fmt.Sprintf("【大话骰】你的 5 颗骰子：%s\n1 点默认可当万能（飞）；喊斋或叫 1 后本局锁定为斋。\n轮到你时发送 #叫 2个3 或 #叫 3个4斋，也可私聊发送 #看骰子 查看。", diceString(player.Dice))
		if err := p.sendPrivate(ctx, c.Sender, account, player.UserID, text); err != nil {
			recordFailed(player.UserID)
		}
	}
	for _, userID := range indexFailed {
		recordFailed(userID)
	}
	var roster strings.Builder
	fmt.Fprintf(&roster, "【大话骰】开局！共 %d 位玩家，按顺序轮流叫骰：", len(started.Players))
	for index, player := range started.Players {
		fmt.Fprintf(&roster, "\n%d. %s", index+1, player.Name)
	}
	roster.WriteString("\n1 点默认飞（可当万能）；喊斋或叫 1 后本局锁定为斋，不可再退回飞。")
	roster.WriteString("\n请 1 号玩家先叫骰，例如 #叫 2个3；其他玩家可随时 #开蛊。")
	segments := []sdk.Segment{sdk.Text(roster.String())}
	if len(failedIDs) > 0 {
		failedNames := make([]string, 0, len(failedIDs))
		segments = append(segments, sdk.Text("\n"))
		for _, userID := range failedIDs {
			failedNames = append(failedNames, dicePlayerName(started, userID))
			segments = append(segments, sdk.At(userID))
		}
		segments = append(segments, sdk.Text(fmt.Sprintf(" 私聊投递失败的玩家（%s）请私聊我发送 #看骰子 查看本局点数。", strings.Join(failedNames, "、"))))
	}
	_, err = c.Reply(ctx, segments...)
	return sdk.Stop, err
}

func (p *plugin) handleDiceLook(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "dice")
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
	raw, err := loadRaw(ctx, c.Store, userKey("dice", account, user))
	if err != nil {
		return sdk.Stop, err
	}
	reply := "你当前没有参与进行中的大话骰对局。"
	if raw != nil {
		var index diceUserIndex
		if json.Unmarshal(raw, &index) != nil || index.Account != account || index.Group <= 0 || !validRoundID(index.RoundID) {
			_ = c.Store.Delete(ctx, userKey("dice", account, user))
			return pluginkit.ReplyText(ctx, c, "这条手骰记录已失效，请重新参与一局。")
		}
		gameRaw, err := loadRaw(ctx, c.Store, gameKey("dice", account, index.Group))
		if err != nil {
			return sdk.Stop, err
		}
		active := false
		if gameRaw != nil {
			if game, ok := decodeDiceGame(gameRaw); ok && game.State == "playing" && game.RoundID == index.RoundID {
				if slot := diceIndexPlayer(game, user); slot >= 0 {
					reply = fmt.Sprintf("【大话骰】你的 5 颗骰子：%s\n当前为第 %d 号玩家，请保密哦。", diceString(game.Players[slot].Dice), slot+1)
					active = true
				}
			}
		}
		if !active {
			_ = c.Store.Delete(ctx, userKey("dice", account, user))
		}
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

func (p *plugin) handleDiceBid(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "dice")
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
	match := diceBidPattern.FindStringSubmatch(pluginkit.CommandText(c.Event))
	if match == nil {
		return pluginkit.ReplyText(ctx, c, "叫骰格式：#叫 3个4 或 #叫 4个2斋 / #叫 5个6飞。")
	}
	count, _ := strconv.Atoi(match[1])
	face, _ := strconv.Atoi(match[2])
	mode := match[3]
	key := gameKey("dice", account, group)
	var accepted diceGame
	acceptedOK := false
	reply, err := updateGame(ctx, c.Store, key, decodeDiceGame, diceTTL, func(raw []byte, game diceGame, exists bool) (*diceGame, string, error) {
		if !exists || game.State != "playing" {
			return nil, "当前没有进行中的大话骰对局，发送 #发起大话骰 开一局吧。", nil
		}
		slot := diceIndexPlayer(game, user)
		if slot < 0 {
			return nil, "你不在本局大话骰中，无法叫骰。", nil
		}
		if game.Turn < 0 || game.Turn >= len(game.Players) || game.Players[game.Turn].UserID != user {
			current := "其他玩家"
			if game.Turn >= 0 && game.Turn < len(game.Players) {
				current = game.Players[game.Turn].Name
			}
			return nil, fmt.Sprintf("还没轮到你，当前轮到 %s 叫骰。", current), nil
		}
		if count < 2 || count > len(game.Players)*dicePerPlayer {
			return nil, fmt.Sprintf("叫骰数量需在 2 到 %d 个之间。", len(game.Players)*dicePerPlayer), nil
		}
		if mode == "飞" && (game.PureOnes || face == 1) {
			return nil, "本局已锁定斋模式（或叫了 1 点），不能再喊飞。", nil
		}
		newPure := game.PureOnes || mode == "斋" || face == 1
		if game.LastBid != nil {
			last := *game.LastBid
			lastScore := last.Count*6 + faceOrder(last.Face, last.Pure)
			newScore := count*6 + faceOrder(face, newPure)
			if newScore <= lastScore {
				return nil, fmt.Sprintf("叫骰必须比上一手更大：当前最高是 %d 个 %d（%s），请叫更大数量或更高点数。",
					last.Count, last.Face, map[bool]string{true: "斋", false: "飞"}[last.Pure]), nil
			}
		}
		next := game
		next.Players = append([]dicePlayer(nil), game.Players...)
		next.PureOnes = newPure
		next.LastBid = &diceBid{Player: user, Name: game.Players[slot].Name, Count: count, Face: face, Pure: newPure}
		next.Turn = (slot + 1) % len(game.Players)
		next.Epoch++
		accepted = next
		acceptedOK = true
		return &next, "", nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	if reply != "" {
		return pluginkit.ReplyText(ctx, c, reply)
	}
	if !acceptedOK || len(accepted.Players) == 0 {
		return sdk.Next, nil
	}
	nextPlayer := accepted.Players[accepted.Turn]
	modeText := "飞（1 点可当万能）"
	if accepted.PureOnes {
		modeText = "斋（1 点只算 1 点，已锁定不可退回飞）"
	}
	builder := fmt.Sprintf("已叫骰：%s，当前模式：%s。\n", describeDiceBid(*accepted.LastBid), modeText)
	_, err = c.Reply(ctx, sdk.At(nextPlayer.UserID), sdk.Text(" "+builder+fmt.Sprintf("轮到 %s 叫骰或发送 #开蛊。", nextPlayer.Name)))
	return sdk.Stop, err
}

func (p *plugin) handleDiceOpen(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.ready(c, "dice")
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
	key := gameKey("dice", account, group)
	var finished diceGame
	var lastBid diceBid
	var openerSlot int
	finishedOK := false
	reply, err := updateGame(ctx, c.Store, key, decodeDiceGame, diceTTL, func(raw []byte, game diceGame, exists bool) (*diceGame, string, error) {
		if !exists || game.State != "playing" {
			return nil, "当前没有进行中的大话骰对局。", nil
		}
		if game.LastBid == nil {
			return nil, "还没有人叫骰，先叫一手再开蛊吧。", nil
		}
		slot := diceIndexPlayer(game, user)
		if slot < 0 {
			return nil, "只有本局玩家可以开蛊。", nil
		}
		if game.LastBid.Player == user {
			return nil, "刚刚叫骰的人不能自己开蛊哦。", nil
		}
		next := game
		next.State = "finished"
		next.Epoch++
		finished = next
		lastBid = *game.LastBid
		openerSlot = slot
		finishedOK = true
		return &next, "", nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	if reply != "" {
		return pluginkit.ReplyText(ctx, c, reply)
	}
	if !finishedOK {
		return sdk.Next, nil
	}
	p.clearDiceIndexes(ctx, c.Store, account, finished)
	hits, _ := diceHits(finished, lastBid)
	bidderWon := hits >= lastBid.Count
	winnerID := finished.Players[openerSlot].UserID
	winnerName := finished.Players[openerSlot].Name
	verdict := "开蛊方胜"
	if bidderWon {
		verdict = "叫骰方胜"
		if slot := diceIndexPlayer(finished, lastBid.Player); slot >= 0 {
			winnerID = finished.Players[slot].UserID
			winnerName = finished.Players[slot].Name
		}
	}
	view := buildDiceResultView(finished, lastBid, hits, bidderWon, winnerID, winnerName, finished.Players[openerSlot].UserID)
	fallback := diceResultText(finished, lastBid, hits, bidderWon, verdict, winnerName)
	if _, err := p.sendCard(ctx, c, cfg, "dice", view, fallback); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}

func (p *plugin) handleDiceAbort(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, ok := p.ready(c, "dice")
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
	key := gameKey("dice", account, group)
	var ended diceGame
	endedOK := false
	reply, err := updateGame(ctx, c.Store, key, decodeDiceGame, diceTTL, func(raw []byte, game diceGame, exists bool) (*diceGame, string, error) {
		if !exists || game.State == "finished" {
			return nil, "当前没有进行中的大话骰对局。", nil
		}
		privileged := c.Permissions.IsMaster || c.Permissions.IsOwner || c.Permissions.IsAdmin
		if user != game.Host && !privileged {
			return nil, "只有发起者或管理员可以结束大话骰。", nil
		}
		next := game
		next.State = "finished"
		next.Epoch++
		ended = next
		endedOK = true
		return &next, "已结束本局大话骰。", nil
	})
	if err != nil {
		return p.replyGameError(ctx, c, err)
	}
	if endedOK {
		p.clearDiceIndexes(ctx, c.Store, account, ended)
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

func (p *plugin) handleDiceRules(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if _, ok := p.ready(c, "dice"); !ok {
		return sdk.Next, nil
	}
	return pluginkit.ReplyText(ctx, c, `【大话骰规则】
1. #发起大话骰 开大厅，#加入大话骰 加入（2–6 人），#开始大话骰 开局，每人 5 颗骰子由私聊发送。
2. 开局默认“飞”：1 点可当作任意点数计数，普通点序 2<3<4<5<6<1。
3. 轮到你时发送 #叫 3个4 / #叫 4个2斋 / #叫 5个6飞；数量需为 2 到 总骰数，且必须比上一手更大（数量更大，或同数量点序更高）。
4. 一旦喊“斋”或叫 1 点，本局锁定斋模式：1 点只算 1 点（点序 1<2<3<4<5<6），不能再退回“飞”。
5. 其他任意局内玩家可发送 #开蛊：实际命中数 ≥ 叫骰数则叫骰方胜，否则开蛊方胜；结算展示所有人手骰点数。
6. 私聊发送 #看骰子 可随时查看自己的手骰；#结束大话骰 可由发起者或管理员提前结束。`)
}
