package minigames

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

var (
	bjSuits = []string{"♠", "♥", "♣", "♦"}
	bjRanks = []string{"A", "2", "3", "4", "5", "6", "7", "8", "9", "10", "J", "Q", "K"}
)

type card struct {
	Suit string `json:"suit"`
	Rank string `json:"rank"`
}

func (c card) IsRed() bool { return c.Suit == "♥" || c.Suit == "♦" }

func (c card) Label() string { return c.Suit + c.Rank }

type blackjackGame struct {
	RoundID  string `json:"round_id"`
	State    string `json:"state"` // playing / finished
	Epoch    uint64 `json:"epoch"`
	Account  int64  `json:"account"`
	Scope    string `json:"scope"`
	UserID   int64  `json:"user_id"`
	Deck     []card `json:"deck"`
	DeckPos  int    `json:"deck_pos"`
	Player   []card `json:"player"`
	Dealer   []card `json:"dealer"`
	Revealed bool   `json:"revealed"`
	Result   string `json:"result,omitempty"`
}

type blackjackStats struct {
	Wins          int `json:"wins"`
	Losses        int `json:"losses"`
	Draws         int `json:"draws"`
	Blackjacks    int `json:"blackjacks"`
	FiveDragons   int `json:"five_dragons"`
	CurrentStreak int `json:"current_streak"`
	BestStreak    int `json:"best_streak"`
}

func decodeBlackjackGame(raw []byte) (blackjackGame, bool) {
	var game blackjackGame
	if json.Unmarshal(raw, &game) != nil || !validRoundID(game.RoundID) {
		return blackjackGame{}, false
	}
	if game.State != "playing" && game.State != "finished" {
		return blackjackGame{}, false
	}
	if game.Account <= 0 || game.UserID <= 0 {
		return blackjackGame{}, false
	}
	if _, _, ok := parseScope(game.Scope); !ok {
		return blackjackGame{}, false
	}
	if game.DeckPos < 0 || game.DeckPos > len(game.Deck) {
		return blackjackGame{}, false
	}
	if game.State == "playing" && (len(game.Player) < 2 || len(game.Dealer) < 2 || len(game.Deck) == 0) {
		return blackjackGame{}, false
	}
	return game, true
}

func decodeBlackjackStats(raw []byte) (blackjackStats, bool) {
	var stats blackjackStats
	if json.Unmarshal(raw, &stats) != nil {
		return blackjackStats{}, false
	}
	if stats.Wins < 0 || stats.Losses < 0 || stats.Draws < 0 || stats.Blackjacks < 0 ||
		stats.FiveDragons < 0 || stats.CurrentStreak < 0 || stats.BestStreak < 0 {
		return blackjackStats{}, false
	}
	return stats, true
}

func blackjackTTL(game blackjackGame) time.Duration {
	if game.State == "finished" {
		return bjFinishedTTL
	}
	return bjGameTTL
}

func newDeck(randInt func(int) int) []card {
	deck := make([]card, 0, len(bjSuits)*len(bjRanks))
	for _, suit := range bjSuits {
		for _, rank := range bjRanks {
			deck = append(deck, card{Suit: suit, Rank: rank})
		}
	}
	for index := len(deck) - 1; index > 0; index-- {
		other := randInt(index + 1)
		deck[index], deck[other] = deck[other], deck[index]
	}
	return deck
}

// handValue counts every Ace as 11 first and downgrades Aces to 1 while the
// total is above 21. soft reports whether at least one Ace still counts as 11.
func handValue(cards []card) (score int, soft bool) {
	aces := 0
	for _, c := range cards {
		switch c.Rank {
		case "A":
			score += 11
			aces++
		case "J", "Q", "K":
			score += 10
		default:
			value, err := strconv.Atoi(c.Rank)
			if err != nil {
				value = 10
			}
			score += value
		}
	}
	for score > 21 && aces > 0 {
		score -= 10
		aces--
	}
	return score, aces > 0
}

func isNatural(cards []card) bool {
	if len(cards) != 2 {
		return false
	}
	score, _ := handValue(cards)
	return score == 21
}

func dealerPlay(game *blackjackGame) {
	game.Revealed = true
	for {
		score, _ := handValue(game.Dealer)
		if score >= 17 || game.DeckPos >= len(game.Deck) {
			break
		}
		game.Dealer = append(game.Dealer, game.Deck[game.DeckPos])
		game.DeckPos++
	}
}

func compareHands(game blackjackGame) string {
	player, _ := handValue(game.Player)
	dealer, _ := handValue(game.Dealer)
	switch {
	case player > 21:
		return "dealer_win"
	case dealer > 21:
		return "player_win"
	case player > dealer:
		return "player_win"
	case player < dealer:
		return "dealer_win"
	default:
		return "push"
	}
}

func bjResultLabel(result string) string {
	switch result {
	case "blackjack":
		return "黑杰克"
	case "five_dragon":
		return "五小龙"
	case "player_win":
		return "玩家胜"
	case "dealer_win":
		return "庄家胜"
	case "push":
		return "平局"
	default:
		return "进行中"
	}
}

func cloneBlackjackGame(game blackjackGame) blackjackGame {
	next := game
	next.Deck = append([]card(nil), game.Deck...)
	next.Player = append([]card(nil), game.Player...)
	next.Dealer = append([]card(nil), game.Dealer...)
	return next
}

func applyBlackjackResult(stats *blackjackStats, game blackjackGame) {
	natural := isNatural(game.Player)
	switch game.Result {
	case "blackjack", "five_dragon", "player_win":
		stats.Wins++
		stats.CurrentStreak++
		if stats.CurrentStreak > stats.BestStreak {
			stats.BestStreak = stats.CurrentStreak
		}
	case "dealer_win":
		stats.Losses++
		stats.CurrentStreak = 0
	case "push":
		stats.Draws++
		stats.CurrentStreak = 0
	}
	if natural {
		stats.Blackjacks++
	}
	if game.Result == "five_dragon" {
		stats.FiveDragons++
	}
}

func blackjackText(game blackjackGame) string {
	playerScore, _ := handValue(game.Player)
	dealerScore, _ := handValue(game.Dealer)
	playerLabel := make([]string, 0, len(game.Player))
	for _, c := range game.Player {
		playerLabel = append(playerLabel, c.Label())
	}
	playerLine := "你：" + strings.Join(playerLabel, " + ") + fmt.Sprintf(" = %d点", playerScore)
	var dealerLine string
	if game.Revealed {
		dealerLabel := make([]string, 0, len(game.Dealer))
		for _, c := range game.Dealer {
			dealerLabel = append(dealerLabel, c.Label())
		}
		dealerLine = "庄家：" + strings.Join(dealerLabel, " + ") + fmt.Sprintf(" = %d点", dealerScore)
	} else {
		visible := "♠A"
		if len(game.Dealer) > 0 {
			visible = game.Dealer[0].Label()
		}
		dealerLine = "庄家：" + visible + " + [暗牌]"
	}
	state := "进行中"
	hint := "发送 #叫牌 继续要牌，或 #停牌 让庄家开牌。"
	if game.State == "finished" {
		state = bjResultLabel(game.Result)
		hint = "发送 #21点 再来一局，或 #21点战绩 查看累计。"
	}
	return fmt.Sprintf("【21点 · %s】\n%s | %s\n%s", state, dealerLine, playerLine, hint)
}

func blackjackStatsText(stats blackjackStats) string {
	return fmt.Sprintf("【21点战绩】\n胜场 %d · 败场 %d · 平局 %d\n黑杰克 %d 次 · 五小龙 %d 次\n当前连胜 %d · 最高连胜 %d",
		stats.Wins, stats.Losses, stats.Draws, stats.Blackjacks, stats.FiveDragons, stats.CurrentStreak, stats.BestStreak)
}

func dealBlackjack(p plugin, account int64, scope string, user int64, deck []card, epoch uint64) blackjackGame {
	game := blackjackGame{
		RoundID: p.newRoundID(), State: "playing", Epoch: epoch,
		Account: account, Scope: scope, UserID: user, Deck: deck, DeckPos: 4,
		Player: []card{deck[0], deck[1]},
		Dealer: []card{deck[2], deck[3]},
	}
	if isNatural(game.Player) {
		game.Revealed = true
		if isNatural(game.Dealer) {
			game.Result = "push"
		} else {
			game.Result = "blackjack"
		}
		game.State = "finished"
		game.Epoch++
	}
	return game
}

func (p plugin) recordBlackjackStats(ctx context.Context, store sdk.KVStore, key string, game blackjackGame) {
	if store == nil {
		return
	}
	_, err := updateKV(ctx, store, key, decodeBlackjackStats,
		func(blackjackStats) time.Duration { return bjStatsTTL },
		func(raw []byte, stats blackjackStats, exists bool) (*blackjackStats, string, error) {
			applyBlackjackResult(&stats, game)
			return &stats, "", nil
		})
	if err != nil {
		p.warn("blackjack-stats", "blackjack", err)
	}
}

func (p plugin) handleBlackjack(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.ready(c, "blackjack")
	if !ok || c.Store == nil {
		return sdk.Next, nil
	}
	account, user := accountIDOf(c), c.Event.UserID
	scope, scopeOK := scopeForEvent(c)
	if account <= 0 || user <= 0 || !scopeOK {
		return sdk.Next, nil
	}
	cmd := strings.TrimLeft(pluginkit.CommandText(c.Event), "#/")
	if isBlackjackTableCommand(cmd) {
		if !eventIsGroup(c) || groupIDOf(c) <= 0 {
			return pluginkit.ReplyText(ctx, c, bjTableNeedGroup)
		}
		group := groupIDOf(c)
		switch cmd {
		case "多人21点", "开桌21点":
			return p.startBlackjackTableLobby(ctx, c, cfg, account, user, group)
		case "加入21点":
			return p.joinBlackjackTableLobby(ctx, c, cfg, account, user, group)
		case "开始21点":
			return p.startBlackjackTableRound(ctx, c, cfg, account, user, group)
		case "结束多人21点":
			return p.endBlackjackTable(ctx, c, cfg, account, user, group)
		}
	}
	if eventIsGroup(c) && groupIDOf(c) > 0 {
		group := groupIDOf(c)
		if cmd == "叫牌" || cmd == "停牌" {
			raw, err := loadRaw(ctx, c.Store, bjTableKey(account, group))
			if err != nil {
				return sdk.Stop, err
			}
			if raw != nil {
				table, ok := decodeBlackjackTable(raw)
				if !ok {
					return p.replyKVError(ctx, c, errKVCorrupt)
				}
				if table.State == "playing" && tablePlayerIndex(table, user) >= 0 {
					return p.handleBlackjackTableAction(ctx, c, cfg, account, user, group, cmd)
				}
			}
		}
		if cmd == "21点" || cmd == "发起21点" {
			raw, err := loadRaw(ctx, c.Store, bjTableKey(account, group))
			if err != nil {
				return sdk.Stop, err
			}
			if raw != nil {
				table, ok := decodeBlackjackTable(raw)
				if !ok {
					return p.replyKVError(ctx, c, errKVCorrupt)
				}
				if (table.State == "lobby" || table.State == "playing") && tablePlayerIndex(table, user) >= 0 {
					return pluginkit.ReplyText(ctx, c, bjTableAlreadyOnTable)
				}
			}
		}
	}
	key := bjGameKey(account, scope, user)
	statsKey := bjStatsKey(account, user)

	renderResult := func(game blackjackGame) (sdk.Result, error) {
		if game.State == "finished" && game.Result != "" {
			p.recordBlackjackStats(ctx, c.Store, statsKey, game)
		}
		view := buildBlackjackCardView(game)
		return p.sendCard(ctx, c, cfg, "blackjack", view, blackjackText(game))
	}

	switch cmd {
	case "21点", "发起21点":
		var finished *blackjackGame
		var started blackjackGame
		startedOK := false
		reply, err := updateKV(ctx, c.Store, key, decodeBlackjackGame, blackjackTTL,
			func(raw []byte, game blackjackGame, exists bool) (*blackjackGame, string, error) {
				if exists && game.State == "playing" {
					return nil, "已有未结束的21点对局：\n" + blackjackText(game), nil
				}
				deck := newDeck(p.randInt)
				epoch := uint64(1)
				if exists {
					epoch = game.Epoch + 1
				}
				next := dealBlackjack(p, account, scope, user, deck, epoch)
				started = next
				startedOK = true
				if next.State == "finished" {
					copyGame := next
					finished = &copyGame
				}
				return &next, "", nil
			})
		if err != nil {
			return p.replyKVError(ctx, c, err)
		}
		if reply != "" {
			return pluginkit.ReplyText(ctx, c, reply)
		}
		if finished != nil {
			return renderResult(*finished)
		}
		if !startedOK {
			return sdk.Next, nil
		}
		return renderResult(started)

	case "叫牌":
		var finished *blackjackGame
		var started blackjackGame
		startedOK := false
		reply, err := updateKV(ctx, c.Store, key, decodeBlackjackGame, blackjackTTL,
			func(raw []byte, game blackjackGame, exists bool) (*blackjackGame, string, error) {
				if !exists || game.State != "playing" {
					return nil, "当前没有进行中的21点对局，发送 #21点 开局。", nil
				}
				if game.DeckPos >= len(game.Deck) {
					return nil, "牌堆已经抽完，请发送 #停牌 结算。", nil
				}
				next := cloneBlackjackGame(game)
				next.Player = append(next.Player, next.Deck[next.DeckPos])
				next.DeckPos++
				score, _ := handValue(next.Player)
				next.Epoch++
				started = next
				startedOK = true
				switch {
				case score > 21:
					next.Revealed = true
					next.Result = "dealer_win"
					next.State = "finished"
					copyGame := next
					finished = &copyGame
				case len(next.Player) >= 5:
					next.Revealed = true
					next.Result = "five_dragon"
					next.State = "finished"
					copyGame := next
					finished = &copyGame
				case score == 21:
					dealerPlay(&next)
					next.Result = compareHands(next)
					next.State = "finished"
					copyGame := next
					finished = &copyGame
				}
				return &next, "", nil
			})
		if err != nil {
			return p.replyKVError(ctx, c, err)
		}
		if reply != "" {
			return pluginkit.ReplyText(ctx, c, reply)
		}
		if finished != nil {
			return renderResult(*finished)
		}
		if !startedOK {
			return sdk.Next, nil
		}
		return renderResult(started)

	case "停牌":
		var finished *blackjackGame
		reply, err := updateKV(ctx, c.Store, key, decodeBlackjackGame, blackjackTTL,
			func(raw []byte, game blackjackGame, exists bool) (*blackjackGame, string, error) {
				if !exists || game.State != "playing" {
					return nil, "当前没有进行中的21点对局，发送 #21点 开局。", nil
				}
				next := cloneBlackjackGame(game)
				dealerPlay(&next)
				next.Result = compareHands(next)
				next.State = "finished"
				next.Epoch++
				copyGame := next
				finished = &copyGame
				return &next, "", nil
			})
		if err != nil {
			return p.replyKVError(ctx, c, err)
		}
		if reply != "" {
			return pluginkit.ReplyText(ctx, c, reply)
		}
		if finished == nil {
			return sdk.Stop, nil
		}
		return renderResult(*finished)

	case "结束21点":
		reply, err := updateKV(ctx, c.Store, key, decodeBlackjackGame, blackjackTTL,
			func(raw []byte, game blackjackGame, exists bool) (*blackjackGame, string, error) {
				if !exists || game.State != "playing" {
					return nil, "当前没有进行中的21点对局。", nil
				}
				next := cloneBlackjackGame(game)
				next.State = "finished"
				next.Result = ""
				next.Revealed = true
				next.Epoch++
				return &next, "已结束本局21点（放弃不计入战绩）。", nil
			})
		if err != nil {
			return p.replyKVError(ctx, c, err)
		}
		return pluginkit.ReplyText(ctx, c, reply)

	case "21点战绩":
		raw, err := loadRaw(ctx, c.Store, statsKey)
		if err != nil {
			return sdk.Stop, err
		}
		var stats blackjackStats
		if raw != nil {
			decoded, ok := decodeBlackjackStats(raw)
			if !ok {
				return pluginkit.ReplyText(ctx, c, "21点战绩记录暂时无法读取，请稍后再试。")
			}
			stats = decoded
		}
		return pluginkit.ReplyText(ctx, c, blackjackStatsText(stats))
	}
	return pluginkit.ReplyText(ctx, c, "发送 #21点 开始一局，或 #21点战绩 查看记录。")
}
