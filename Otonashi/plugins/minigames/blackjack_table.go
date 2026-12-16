package minigames

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	bjTableMinPlayers = 2
	bjTableMaxPlayers = 6
	bjTurnSeconds     = 45

	bjTableNeedGroup      = "请在群里发起或加入多人 21 点，个人对战请直接发送 #21点。"
	bjTableSingleActive   = "你已有进行中的单人21点对局，请先发送 #结束21点 结束个人局。"
	bjTableEndDenied      = "只有发起者或管理员可以结束多人21点。"
	bjTableNoActive       = "当前没有进行中的多人21点牌桌。"
	bjTableNotInTable     = "你不在当前多人21点牌桌中，可以发送 #21点 开始个人对战。"
	bjTableAlreadyOnTable = "你已在多人21点牌桌中，请优先完成当前牌桌后再开单人局。"
)

type bjTablePlayer struct {
	UserID int64  `json:"user_id"`
	Name   string `json:"name"`
	Cards  []card `json:"cards,omitempty"`
	Status string `json:"status"` // playing / stood / bust / five_dragon / blackjack
	Result string `json:"result,omitempty"`
}

type blackjackTable struct {
	RoundID     string          `json:"round_id"`
	State       string          `json:"state"` // lobby / playing / finished
	Epoch       uint64          `json:"epoch"`
	Account     int64           `json:"account"`
	GroupID     int64           `json:"group_id"`
	Host        int64           `json:"host"`
	Deck        []card          `json:"deck,omitempty"`
	DeckPos     int             `json:"deck_pos"`
	Dealer      []card          `json:"dealer,omitempty"`
	Revealed    bool            `json:"revealed"`
	Players     []bjTablePlayer `json:"players"`
	Turn        int             `json:"turn"`
	Deadline    int64           `json:"deadline"`
	TimeoutNote string          `json:"timeout_note,omitempty"`
}

func bjTableKey(account, group int64) string {
	return fmt.Sprintf("minigames:bj:table:%d:%d", account, group)
}

func isBlackjackTableCommand(cmd string) bool {
	switch cmd {
	case "多人21点", "开桌21点", "加入21点", "开始21点", "结束多人21点":
		return true
	default:
		return false
	}
}

func decodeBlackjackTable(raw []byte) (blackjackTable, bool) {
	var table blackjackTable
	if json.Unmarshal(raw, &table) != nil || !validRoundID(table.RoundID) {
		return blackjackTable{}, false
	}
	if table.State != "lobby" && table.State != "playing" && table.State != "finished" {
		return blackjackTable{}, false
	}
	if table.Account <= 0 || table.GroupID <= 0 || table.Host <= 0 || table.Epoch == 0 {
		return blackjackTable{}, false
	}
	if len(table.Players) < 1 || len(table.Players) > bjTableMaxPlayers {
		return blackjackTable{}, false
	}
	if table.Turn < 0 || table.Turn >= len(table.Players) {
		return blackjackTable{}, false
	}
	if table.DeckPos < 0 || table.DeckPos > len(table.Deck) {
		return blackjackTable{}, false
	}
	seen := make(map[int64]bool, len(table.Players))
	for _, player := range table.Players {
		if player.UserID <= 0 || seen[player.UserID] {
			return blackjackTable{}, false
		}
		seen[player.UserID] = true
		switch player.Status {
		case "playing", "stood", "bust", "five_dragon", "blackjack":
		default:
			return blackjackTable{}, false
		}
		switch player.Result {
		case "", "blackjack", "five_dragon", "player_win", "dealer_win", "push":
		default:
			return blackjackTable{}, false
		}
	}
	if table.State == "playing" {
		if len(table.Players) < bjTableMinPlayers || len(table.Dealer) < 2 || len(table.Deck) == 0 || table.Deadline <= 0 {
			return blackjackTable{}, false
		}
	}
	return table, true
}

func blackjackTableTTL(table blackjackTable) time.Duration {
	if table.State == "finished" {
		return bjFinishedTTL
	}
	return bjGameTTL
}

func cloneBlackjackTable(table blackjackTable) blackjackTable {
	next := table
	next.Deck = append([]card(nil), table.Deck...)
	next.Dealer = append([]card(nil), table.Dealer...)
	next.Players = make([]bjTablePlayer, len(table.Players))
	for index, player := range table.Players {
		player.Cards = append([]card(nil), player.Cards...)
		next.Players[index] = player
	}
	return next
}

func tablePlayerIndex(table blackjackTable, user int64) int {
	for index, player := range table.Players {
		if player.UserID == user {
			return index
		}
	}
	return -1
}

func tablePlayerName(player bjTablePlayer, index int) string {
	if name := sanitizeName(player.Name); name != "" {
		return name
	}
	return fmt.Sprintf("玩家%d", index+1)
}

// tableNextPlaying searches circularly after from for the next active player.
func tableNextPlaying(table blackjackTable, from int) int {
	for step := 1; step <= len(table.Players); step++ {
		index := (from + step) % len(table.Players)
		if table.Players[index].Status == "playing" {
			return index
		}
	}
	return -1
}

// startTableDeal deals two visible cards to each player in seat order, then two
// dealer cards (one hidden until reveal), and applies the natural-21 shortcuts.
func startTableDeal(table blackjackTable, deck []card, nowUnix int64) blackjackTable {
	next := cloneBlackjackTable(table)
	next.Deck = append([]card(nil), deck...)
	next.DeckPos = 0
	next.Dealer = nil
	next.Revealed = false
	next.TimeoutNote = ""
	next.Turn = 0
	next.Deadline = 0
	for index := range next.Players {
		next.Players[index].Cards = nil
		next.Players[index].Status = "playing"
		next.Players[index].Result = ""
	}
	pos := 0
	for index := range next.Players {
		if pos+1 >= len(next.Deck) {
			break
		}
		cards := []card{next.Deck[pos], next.Deck[pos+1]}
		pos += 2
		next.Players[index].Cards = cards
		if isNatural(cards) {
			next.Players[index].Status = "blackjack"
		}
	}
	if pos+1 < len(next.Deck) {
		next.Dealer = []card{next.Deck[pos], next.Deck[pos+1]}
		pos += 2
	}
	next.DeckPos = pos
	next.State = "playing"
	if isNatural(next.Dealer) {
		next.Revealed = true
		for index := range next.Players {
			if next.Players[index].Status == "blackjack" {
				next.Players[index].Result = "push"
			} else {
				next.Players[index].Result = "dealer_win"
			}
		}
		next.State = "finished"
		next.Epoch++
		return next
	}
	allBlackjack := len(next.Players) > 0
	for _, player := range next.Players {
		if player.Status != "blackjack" {
			allBlackjack = false
			break
		}
	}
	if allBlackjack {
		next.Revealed = true
		for index := range next.Players {
			next.Players[index].Result = "blackjack"
		}
		next.State = "finished"
		next.Epoch++
		return next
	}
	for index, player := range next.Players {
		if player.Status == "playing" {
			next.Turn = index
			break
		}
	}
	next.Deadline = nowUnix + bjTurnSeconds
	next.Epoch++
	return next
}

// settleBlackjackTable reveals the dealer, draws only when someone stood, and
// assigns every player's final result against the shared dealer hand.
func settleBlackjackTable(table *blackjackTable) {
	if table == nil {
		return
	}
	anyStood := false
	for _, player := range table.Players {
		if player.Status == "stood" {
			anyStood = true
			break
		}
	}
	table.Revealed = true
	if anyStood {
		for {
			score, _ := handValue(table.Dealer)
			if score >= 17 || table.DeckPos >= len(table.Deck) {
				break
			}
			table.Dealer = append(table.Dealer, table.Deck[table.DeckPos])
			table.DeckPos++
		}
	}
	dealerScore, _ := handValue(table.Dealer)
	dealerNatural := isNatural(table.Dealer)
	for index := range table.Players {
		player := &table.Players[index]
		switch player.Status {
		case "blackjack":
			if player.Result == "" {
				if dealerNatural {
					player.Result = "push"
				} else {
					player.Result = "blackjack"
				}
			}
		case "five_dragon":
			if player.Result == "" {
				player.Result = "five_dragon"
			}
		case "bust":
			if player.Result == "" {
				player.Result = "dealer_win"
			}
		case "stood", "playing":
			if player.Status == "playing" {
				player.Status = "stood"
			}
			playerScore, _ := handValue(player.Cards)
			switch {
			case playerScore > 21:
				player.Result = "dealer_win"
			case dealerScore > 21:
				player.Result = "player_win"
			case playerScore > dealerScore:
				player.Result = "player_win"
			case playerScore < dealerScore:
				player.Result = "dealer_win"
			default:
				player.Result = "push"
			}
		}
	}
	table.State = "finished"
	table.Deadline = 0
	table.Epoch++
}

// advanceBlackjackTable moves to the next active player or settles the table
// when nobody remains to act. It bumps Epoch and refreshes the 45s deadline.
func advanceBlackjackTable(table *blackjackTable, nowUnix int64) {
	next := tableNextPlaying(*table, table.Turn)
	if next >= 0 {
		table.Turn = next
		table.State = "playing"
		table.Deadline = nowUnix + bjTurnSeconds
		table.Epoch++
		return
	}
	settleBlackjackTable(table)
}

func (p plugin) recordTableStats(ctx context.Context, store sdk.KVStore, table blackjackTable) {
	if store == nil {
		return
	}
	for _, player := range table.Players {
		if player.Result == "" {
			continue
		}
		p.recordBlackjackStats(ctx, store, bjStatsKey(table.Account, player.UserID), blackjackGame{
			State: "finished", Account: table.Account, UserID: player.UserID,
			Player: player.Cards, Result: player.Result, Revealed: true,
		})
	}
}

func (p plugin) singleBlackjackPlaying(ctx context.Context, c *sdk.Context, account int64, scope string, user int64) (bool, error) {
	raw, err := loadRaw(ctx, c.Store, bjGameKey(account, scope, user))
	if err != nil {
		return false, err
	}
	if raw == nil {
		return false, nil
	}
	game, ok := decodeBlackjackGame(raw)
	if !ok {
		return false, errKVCorrupt
	}
	return game.State == "playing", nil
}

func (p plugin) startBlackjackTableLobby(ctx context.Context, c *sdk.Context, cfg Config, account, user, group int64) (sdk.Result, error) {
	_ = cfg
	scope := fmt.Sprintf("g:%d", group)
	active, err := p.singleBlackjackPlaying(ctx, c, account, scope, user)
	if err != nil {
		return p.replyKVError(ctx, c, err)
	}
	if active {
		return pluginkit.ReplyText(ctx, c, bjTableSingleActive)
	}
	name := senderName(c.Event)
	if name == "" {
		name = "玩家1"
	}
	reply, err := updateKV(ctx, c.Store, bjTableKey(account, group), decodeBlackjackTable, blackjackTableTTL,
		func(raw []byte, table blackjackTable, exists bool) (*blackjackTable, string, error) {
			if exists && table.State != "finished" {
				if table.State == "lobby" {
					return nil, fmt.Sprintf("本群已有21点牌桌大厅（%d/%d 人），发送 #加入21点 加入，房主发送 #开始21点 开局。", len(table.Players), bjTableMaxPlayers), nil
				}
				return nil, "本群已有进行中的多人21点牌桌，请等待本轮结算后再开新桌。", nil
			}
			epoch := uint64(1)
			if exists {
				epoch = table.Epoch + 1
			}
			next := blackjackTable{
				RoundID: p.newRoundID(), State: "lobby", Epoch: epoch,
				Account: account, GroupID: group, Host: user, Turn: 0,
				Players: []bjTablePlayer{{UserID: user, Name: name, Status: "playing"}},
			}
			return &next, fmt.Sprintf("已创建多人21点牌桌，你是 1 号位。其他群友发送 #加入21点 加入（%d–%d 人），人齐后发送 #开始21点。", bjTableMinPlayers, bjTableMaxPlayers), nil
		})
	if err != nil {
		return p.replyKVError(ctx, c, err)
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

func (p plugin) joinBlackjackTableLobby(ctx context.Context, c *sdk.Context, cfg Config, account, user, group int64) (sdk.Result, error) {
	_ = cfg
	scope := fmt.Sprintf("g:%d", group)
	active, err := p.singleBlackjackPlaying(ctx, c, account, scope, user)
	if err != nil {
		return p.replyKVError(ctx, c, err)
	}
	if active {
		return pluginkit.ReplyText(ctx, c, bjTableSingleActive)
	}
	reply, err := updateKV(ctx, c.Store, bjTableKey(account, group), decodeBlackjackTable, blackjackTableTTL,
		func(raw []byte, table blackjackTable, exists bool) (*blackjackTable, string, error) {
			if !exists || table.State == "finished" {
				return nil, "当前没有多人21点大厅，发送 #多人21点 开一桌吧。", nil
			}
			if table.State != "lobby" {
				return nil, "牌桌已经开局，无法中途加入，请等下一轮再开。", nil
			}
			if tablePlayerIndex(table, user) >= 0 {
				return nil, "你已经在这桌多人21点里了，等待房主发送 #开始21点 吧。", nil
			}
			if len(table.Players) >= bjTableMaxPlayers {
				return nil, fmt.Sprintf("多人21点最多 %d 位玩家，本桌已经满员。", bjTableMaxPlayers), nil
			}
			next := cloneBlackjackTable(table)
			name := senderName(c.Event)
			if name == "" {
				name = fmt.Sprintf("玩家%d", len(next.Players)+1)
			}
			next.Players = append(next.Players, bjTablePlayer{UserID: user, Name: name, Status: "playing"})
			next.Epoch++
			return &next, fmt.Sprintf("你已加入多人21点牌桌，是 %d 号位。当前 %d/%d 人，准备好后发送 #开始21点 开局。", len(next.Players), len(next.Players), bjTableMaxPlayers), nil
		})
	if err != nil {
		return p.replyKVError(ctx, c, err)
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

func (p plugin) startBlackjackTableRound(ctx context.Context, c *sdk.Context, cfg Config, account, user, group int64) (sdk.Result, error) {
	scope := fmt.Sprintf("g:%d", group)
	var started blackjackTable
	var finished *blackjackTable
	var oldEpoch uint64
	var oldTimerUser int64
	startedOK := false
	reply, err := updateKV(ctx, c.Store, bjTableKey(account, group), decodeBlackjackTable, blackjackTableTTL,
		func(raw []byte, table blackjackTable, exists bool) (*blackjackTable, string, error) {
			if !exists || table.State == "finished" {
				return nil, "当前没有多人21点大厅，发送 #多人21点 开一桌吧。", nil
			}
			if table.State == "playing" {
				return nil, "牌桌正在对局中，请直接发送 #叫牌 或 #停牌。", nil
			}
			if tablePlayerIndex(table, user) < 0 && user != table.Host {
				return nil, "只有已入座的玩家可以开始，请先发送 #加入21点。", nil
			}
			if len(table.Players) < bjTableMinPlayers {
				return nil, fmt.Sprintf("至少需要 %d 位玩家才能开始多人21点，当前 %d 人。", bjTableMinPlayers, len(table.Players)), nil
			}
			oldEpoch = table.Epoch
			oldTimerUser = table.Host
			deck := newDeck(p.randInt)
			next := startTableDeal(cloneBlackjackTable(table), deck, p.currentNow().Unix())
			started = next
			startedOK = true
			if next.State == "finished" {
				copyTable := next
				finished = &copyTable
			}
			return &next, "", nil
		})
	if err != nil {
		return p.replyKVError(ctx, c, err)
	}
	if reply != "" {
		return pluginkit.ReplyText(ctx, c, reply)
	}
	if !startedOK {
		return sdk.Stop, nil
	}
	if finished != nil {
		_ = removeTimerIfEpoch(ctx, c.Store, timerItem{Kind: "bj_table", Account: account, Scope: scope, UserID: oldTimerUser, Epoch: oldEpoch})
		p.recordTableStats(ctx, c.Store, *finished)
		return p.sendTableCard(ctx, c, cfg, *finished, 0)
	}
	if err := upsertTimer(ctx, c.Store, timerItem{
		Kind: "bj_table", Account: account, Scope: scope,
		UserID: started.Players[started.Turn].UserID, Epoch: started.Epoch, Deadline: started.Deadline,
	}); err != nil {
		p.warn("timer-upsert", "bj_table", err)
	}
	return p.sendTableCard(ctx, c, cfg, started, started.Players[started.Turn].UserID)
}

func (p plugin) handleBlackjackTableAction(ctx context.Context, c *sdk.Context, cfg Config, account, user, group int64, cmd string) (sdk.Result, error) {
	scope := fmt.Sprintf("g:%d", group)
	var resultTable blackjackTable
	var oldEpoch uint64
	var oldTimerUser int64
	changed := false
	reply, err := updateKV(ctx, c.Store, bjTableKey(account, group), decodeBlackjackTable, blackjackTableTTL,
		func(raw []byte, table blackjackTable, exists bool) (*blackjackTable, string, error) {
			if !exists || table.State != "playing" {
				return nil, bjTableNoActive, nil
			}
			index := tablePlayerIndex(table, user)
			if index < 0 {
				return nil, bjTableNotInTable, nil
			}
			if table.Turn < 0 || table.Turn >= len(table.Players) {
				return nil, "", errKVCorrupt
			}
			current := table.Players[table.Turn]
			if current.UserID != user {
				return nil, fmt.Sprintf("现在轮到 %s 操作，请稍等。", tablePlayerName(current, table.Turn)), nil
			}
			if current.Status != "playing" {
				return nil, "当前回合玩家已结束操作，请稍后再试。", nil
			}
			oldEpoch = table.Epoch
			oldTimerUser = current.UserID
			next := cloneBlackjackTable(table)
			next.TimeoutNote = ""
			nowUnix := p.currentNow().Unix()
			playerIndex := tablePlayerIndex(next, user)
			switch cmd {
			case "叫牌":
				if next.DeckPos >= len(next.Deck) {
					next.Players[playerIndex].Status = "stood"
					advanceBlackjackTable(&next, nowUnix)
				} else {
					drawn := next.Deck[next.DeckPos]
					next.DeckPos++
					next.Players[playerIndex].Cards = append(next.Players[playerIndex].Cards, drawn)
					score, _ := handValue(next.Players[playerIndex].Cards)
					switch {
					case score > 21:
						next.Players[playerIndex].Status = "bust"
						next.Players[playerIndex].Result = "dealer_win"
						advanceBlackjackTable(&next, nowUnix)
					case len(next.Players[playerIndex].Cards) >= 5:
						next.Players[playerIndex].Status = "five_dragon"
						next.Players[playerIndex].Result = "five_dragon"
						advanceBlackjackTable(&next, nowUnix)
					case score == 21:
						next.Players[playerIndex].Status = "stood"
						advanceBlackjackTable(&next, nowUnix)
					default:
						next.Epoch++
						next.Deadline = nowUnix + bjTurnSeconds
					}
				}
			case "停牌":
				next.Players[playerIndex].Status = "stood"
				advanceBlackjackTable(&next, nowUnix)
			default:
				return nil, "", nil
			}
			resultTable = next
			changed = true
			return &next, "", nil
		})
	if err != nil {
		return p.replyKVError(ctx, c, err)
	}
	if reply != "" {
		return pluginkit.ReplyText(ctx, c, reply)
	}
	if !changed {
		return sdk.Stop, nil
	}
	if resultTable.State == "finished" {
		_ = removeTimerIfEpoch(ctx, c.Store, timerItem{Kind: "bj_table", Account: account, Scope: scope, UserID: oldTimerUser, Epoch: oldEpoch})
		p.recordTableStats(ctx, c.Store, resultTable)
		return p.sendTableCard(ctx, c, cfg, resultTable, 0)
	}
	if err := upsertTimer(ctx, c.Store, timerItem{
		Kind: "bj_table", Account: account, Scope: scope,
		UserID: resultTable.Players[resultTable.Turn].UserID, Epoch: resultTable.Epoch, Deadline: resultTable.Deadline,
	}); err != nil {
		p.warn("timer-upsert", "bj_table", err)
	}
	return p.sendTableCard(ctx, c, cfg, resultTable, resultTable.Players[resultTable.Turn].UserID)
}

func (p plugin) endBlackjackTable(ctx context.Context, c *sdk.Context, cfg Config, account, user, group int64) (sdk.Result, error) {
	_ = cfg
	scope := fmt.Sprintf("g:%d", group)
	var oldEpoch uint64
	ended := false
	reply, err := updateKV(ctx, c.Store, bjTableKey(account, group), decodeBlackjackTable, blackjackTableTTL,
		func(raw []byte, table blackjackTable, exists bool) (*blackjackTable, string, error) {
			if !exists || table.State == "finished" {
				return nil, bjTableNoActive, nil
			}
			privileged := c.Permissions.IsMaster || c.Permissions.IsOwner || c.Permissions.IsAdmin
			if user != table.Host && !privileged {
				return nil, bjTableEndDenied, nil
			}
			oldEpoch = table.Epoch
			next := cloneBlackjackTable(table)
			next.State = "finished"
			next.Epoch++
			next.Deadline = 0
			for index := range next.Players {
				next.Players[index].Result = ""
			}
			ended = true
			return &next, "已结束本局多人21点（不计入战绩）。", nil
		})
	if err != nil {
		return p.replyKVError(ctx, c, err)
	}
	if ended {
		_ = removeTimerIfEpoch(ctx, c.Store, timerItem{Kind: "bj_table", Account: account, Scope: scope, UserID: user, Epoch: oldEpoch})
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

func (p plugin) expireBlackjackTable(ctx context.Context, t *sdk.TaskContext, item timerItem, cfg Config) {
	if t == nil || t.Store == nil || t.Sender == nil {
		return
	}
	isGroup, groupID, ok := parseScope(item.Scope)
	if !ok || !isGroup || groupID <= 0 {
		removeCtx, cancelRemove := context.WithTimeout(ctx, timerBudget)
		_ = removeTimerIfEpoch(removeCtx, t.Store, item)
		cancelRemove()
		return
	}
	key := bjTableKey(item.Account, groupID)
	var previous blackjackTable
	var nextTable blackjackTable
	var oldEpoch uint64
	var oldTimerUser int64
	processed := false
	stateCtx, cancelState := context.WithTimeout(ctx, timerBudget)
	defer cancelState()
	reply, err := updateKV(stateCtx, t.Store, key, decodeBlackjackTable, timeoutTableTTL,
		func(raw []byte, table blackjackTable, exists bool) (*blackjackTable, string, error) {
			if !exists || table.State != "playing" || table.Epoch != item.Epoch {
				return nil, "stale", nil
			}
			if table.Turn < 0 || table.Turn >= len(table.Players) {
				return nil, "", errKVCorrupt
			}
			previous = table
			next := cloneBlackjackTable(table)
			oldEpoch = table.Epoch
			index := next.Turn
			oldTimerUser = next.Players[index].UserID
			if next.Players[index].Status == "playing" {
				next.Players[index].Status = "stood"
				next.Players[index].Result = ""
				next.TimeoutNote = fmt.Sprintf("%s 操作超时已自动停牌", tablePlayerName(next.Players[index], index))
			}
			nowUnix := p.currentNow().Unix()
			advanceBlackjackTable(&next, nowUnix)
			nextTable = next
			processed = true
			return &next, "", nil
		})
	if err != nil {
		if errors.Is(err, errKVCorrupt) {
			_ = removeTimerIfEpoch(stateCtx, t.Store, item)
		}
		cancelState()
		p.warn("bj-table-timeout", "bj_table", err)
		return
	}
	if reply == "stale" || !processed {
		_ = removeTimerIfEpoch(stateCtx, t.Store, item)
		cancelState()
		return
	}
	if nextTable.State == "finished" {
		_ = removeTimerIfEpoch(stateCtx, t.Store, timerItem{Kind: "bj_table", Account: item.Account, Scope: item.Scope, UserID: oldTimerUser, Epoch: oldEpoch})
		cancelState()
		delivered := p.sendTableTaskCard(ctx, t, cfg, item, groupID, nextTable, 0, oldTimerUser)
		if delivered {
			// Option (a): statistics are committed only after the notification
			// succeeded, so a rolled-back attempt never pollutes player stats.
			p.recordTableStatsAfterNotify(ctx, t, nextTable)
			return
		}
		p.handleBlackjackTableNotifyFailure(ctx, t, item, key, previous, nextTable, true)
		return
	}
	if err := upsertTimer(stateCtx, t.Store, timerItem{
		Kind: "bj_table", Account: item.Account, Scope: item.Scope,
		UserID: nextTable.Players[nextTable.Turn].UserID, Epoch: nextTable.Epoch, Deadline: nextTable.Deadline,
	}); err != nil {
		p.warn("timer-upsert", "bj_table", err)
	}
	cancelState()
	delivered := p.sendTableTaskCard(ctx, t, cfg, item, groupID, nextTable, nextTable.Players[nextTable.Turn].UserID, oldTimerUser)
	if !delivered {
		p.handleBlackjackTableNotifyFailure(ctx, t, item, key, previous, nextTable, false)
	}
}

func (p plugin) recordTableStatsAfterNotify(ctx context.Context, t *sdk.TaskContext, table blackjackTable) {
	statsCtx, cancel := context.WithTimeout(ctx, timerBudget)
	defer cancel()
	p.recordTableStats(statsCtx, t.Store, table)
}

func (p plugin) handleBlackjackTableNotifyFailure(ctx context.Context, t *sdk.TaskContext, item timerItem, key string, previous, expected blackjackTable, finished bool) {
	failures := item.Failures + 1
	if failures >= maxRollbackFailures {
		p.warn("bj-table-timeout-rollback-exhausted", "bj_table", errRollbackExhausted)
		if finished {
			p.recordTableStatsAfterNotify(ctx, t, expected)
		}
		return
	}
	rollbackItem := item
	rollbackItem.Failures = failures
	p.rollbackBlackjackTableTimeout(ctx, t, rollbackItem, key, previous, expected)
}

func timeoutTableTTL(table blackjackTable) time.Duration {
	if table.State == "finished" {
		return timeoutFinishedTTL
	}
	return blackjackTableTTL(table)
}

func sameCards(a, b []card) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sameBlackjackTableState(a, b blackjackTable) bool {
	if a.RoundID != b.RoundID || a.State != b.State || a.Epoch != b.Epoch ||
		a.Account != b.Account || a.GroupID != b.GroupID || a.Host != b.Host ||
		a.DeckPos != b.DeckPos || a.Revealed != b.Revealed || a.Turn != b.Turn ||
		a.Deadline != b.Deadline || a.TimeoutNote != b.TimeoutNote ||
		len(a.Players) != len(b.Players) {
		return false
	}
	if !sameCards(a.Deck, b.Deck) || !sameCards(a.Dealer, b.Dealer) {
		return false
	}
	for i := range a.Players {
		pa, pb := a.Players[i], b.Players[i]
		if pa.UserID != pb.UserID || pa.Name != pb.Name || pa.Status != pb.Status ||
			pa.Result != pb.Result || !sameCards(pa.Cards, pb.Cards) {
			return false
		}
	}
	return true
}

// rollbackBlackjackTableTimeout restores the pre-timeout table state and the
// original timer entry (carrying the consecutive failure count) when every
// notification attempt failed, so the next tick retries the same Epoch.
func (p plugin) rollbackBlackjackTableTimeout(ctx context.Context, t *sdk.TaskContext, item timerItem, key string, previous, expected blackjackTable) {
	stateCtx, cancel := context.WithTimeout(ctx, timerBudget)
	defer cancel()
	rolledBack := false
	_, err := updateKV(stateCtx, t.Store, key, decodeBlackjackTable, blackjackTableTTL,
		func(raw []byte, table blackjackTable, exists bool) (*blackjackTable, string, error) {
			if !exists || !sameBlackjackTableState(table, expected) {
				return nil, "", nil
			}
			rollback := cloneBlackjackTable(previous)
			rolledBack = true
			return &rollback, "", nil
		})
	if err != nil {
		p.warn("bj-table-timeout-rollback", "bj_table", err)
		return
	}
	if !rolledBack {
		p.warn("bj-table-timeout-rollback", "bj_table", errRollbackStateChanged)
		return
	}
	if err := upsertTimer(stateCtx, t.Store, item); err != nil {
		p.warn("timer-upsert", "bj_table", err)
	}
}

// tablePlayerStateLabel returns the capsule label shown for a player row.
func tablePlayerStateLabel(table blackjackTable, index int) string {
	if index < 0 || index >= len(table.Players) {
		return ""
	}
	player := table.Players[index]
	if table.State == "finished" && player.Result != "" {
		switch player.Result {
		case "dealer_win":
			if player.Status == "bust" {
				return "爆牌"
			}
			return "庄家胜"
		default:
			return bjResultLabel(player.Result)
		}
	}
	switch player.Status {
	case "playing":
		if table.State == "playing" && index == table.Turn {
			return "操作中"
		}
		return "待操作"
	case "stood":
		return "已停牌"
	case "bust":
		return "爆牌"
	case "five_dragon":
		return "五小龙"
	case "blackjack":
		return "黑杰克"
	default:
		return "等待"
	}
}

func tablePlayerWinner(table blackjackTable, index int) bool {
	if table.State != "finished" || index < 0 || index >= len(table.Players) {
		return false
	}
	switch table.Players[index].Result {
	case "player_win", "blackjack", "five_dragon":
		return true
	default:
		return false
	}
}

func cardLabels(cards []card) string {
	if len(cards) == 0 {
		return "未发牌"
	}
	labels := make([]string, 0, len(cards))
	for _, c := range cards {
		labels = append(labels, c.Label())
	}
	return strings.Join(labels, " + ")
}

func blackjackTableText(table blackjackTable) string {
	stage := "等待加入"
	if table.State == "playing" {
		stage = fmt.Sprintf("第 %d 位回合", table.Turn+1)
	}
	if table.State == "finished" {
		stage = "全桌结算"
	}
	dealerScore, _ := handValue(table.Dealer)
	dealerLine := "庄家：等待发牌"
	if table.Revealed && len(table.Dealer) > 0 {
		dealerLine = fmt.Sprintf("庄家：%s = %d点", cardLabels(table.Dealer), dealerScore)
	} else if len(table.Dealer) > 0 {
		dealerLine = fmt.Sprintf("庄家：%s + [暗牌]", table.Dealer[0].Label())
	}
	lines := []string{fmt.Sprintf("【多人21点 · %s】", stage), dealerLine}
	for index, player := range table.Players {
		score, _ := handValue(player.Cards)
		line := fmt.Sprintf("%d. %s：%s = %d点 · %s", index+1, tablePlayerName(player, index), cardLabels(player.Cards), score, tablePlayerStateLabel(table, index))
		if table.State == "playing" && index == table.Turn {
			line += "（当前操作）"
		}
		lines = append(lines, line)
	}
	if table.TimeoutNote != "" {
		lines = append(lines, table.TimeoutNote)
	}
	switch table.State {
	case "playing":
		if table.Turn >= 0 && table.Turn < len(table.Players) {
			lines = append(lines, fmt.Sprintf("轮到 %s 操作：发送 #叫牌 或 #停牌；45 秒未操作将自动停牌。", tablePlayerName(table.Players[table.Turn], table.Turn)))
		}
	case "finished":
		lines = append(lines, "发送 #多人21点 再来一桌，或 #21点战绩 查看累计。")
	default:
		lines = append(lines, "发送 #加入21点 加入，房主发送 #开始21点 开局。")
	}
	return strings.Join(lines, "\n")
}
