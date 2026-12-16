package minigames

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func identityDeckRand() []int {
	seq := make([]int, 0, 51)
	for index := 51; index >= 1; index-- {
		seq = append(seq, index)
	}
	return seq
}

func deckShuffleSequence(desired []card) []int {
	current := make([]card, 0, len(bjSuits)*len(bjRanks))
	for _, suit := range bjSuits {
		for _, rank := range bjRanks {
			current = append(current, card{Suit: suit, Rank: rank})
		}
	}
	sequence := make([]int, 0, 51)
	for index := len(current) - 1; index > 0; index-- {
		position := -1
		for candidate := 0; candidate <= index; candidate++ {
			if current[candidate] == desired[index] {
				position = candidate
				break
			}
		}
		if position < 0 {
			panic("desired deck card missing")
		}
		sequence = append(sequence, position)
		current[index], current[position] = current[position], current[index]
	}
	return sequence
}

func seedTableForTest(t *testing.T, h *mgHarness, table blackjackTable) blackjackTable {
	t.Helper()
	if table.RoundID == "" {
		table.RoundID = "mj-round-0001"
	}
	if table.Epoch == 0 {
		table.Epoch = 5
	}
	if table.Account == 0 {
		table.Account = mgAccount
	}
	if table.GroupID == 0 {
		table.GroupID = mgGroup
	}
	if table.Host == 0 && len(table.Players) > 0 {
		table.Host = table.Players[0].UserID
	}
	if table.State == "" {
		table.State = "playing"
	}
	if table.State == "playing" {
		if table.Deadline == 0 {
			table.Deadline = h.now.Unix() + bjTurnSeconds
		}
		if table.Turn < 0 || table.Turn >= len(table.Players) {
			t.Fatalf("seed table turn = %d, players = %d", table.Turn, len(table.Players))
		}
		if err := upsertTimer(context.Background(), h.store, timerItem{
			Kind: "bj_table", Account: table.Account, Scope: fmt.Sprintf("g:%d", table.GroupID),
			UserID: table.Players[table.Turn].UserID, Epoch: table.Epoch, Deadline: table.Deadline,
		}); err != nil {
			t.Fatalf("seed table timer: %v", err)
		}
	}
	h.putJSON(bjTableKey(table.Account, table.GroupID), table, blackjackTableTTL(table))
	return table
}

func readTableForTest(t *testing.T, h *mgHarness, group int64) (blackjackTable, bool) {
	t.Helper()
	var table blackjackTable
	ok := h.getJSON(bjTableKey(mgAccount, group), &table)
	return table, ok
}

func outgoingHasAtForTest(out sdk.Outgoing, user int64) bool {
	want := strconv.FormatInt(user, 10)
	for _, segment := range out.Message {
		if segment.Type != "at" {
			continue
		}
		if qq, ok := segment.Data["qq"].(string); ok && qq == want {
			return true
		}
	}
	return false
}

func outgoingHasImageForTest(out sdk.Outgoing) bool {
	for _, segment := range out.Message {
		if segment.Type == "image" {
			return true
		}
	}
	return false
}

func TestTimerKindNormalizationValidationAndCoexist(t *testing.T) {
	if timerKind("") != "seecolor" || timerKind("seecolor") != "seecolor" || timerKind("bj_table") != "bj_table" || timerKind("other") != "seecolor" {
		t.Fatalf("timerKind normalization mismatch")
	}
	if validTimerKind("other") {
		t.Fatal("invalid timer kind accepted")
	}
	store := newMGMemoryStore()
	ctx := context.Background()
	legacy := timerItem{Account: 1, Scope: "g:5", UserID: 1, Epoch: 1, Deadline: 10}
	bj := timerItem{Kind: "bj_table", Account: 1, Scope: "g:5", UserID: 2, Epoch: 5, Deadline: 20}
	if err := upsertTimer(ctx, store, legacy); err != nil {
		t.Fatal(err)
	}
	if err := upsertTimer(ctx, store, bj); err != nil {
		t.Fatal(err)
	}
	_, list, err := loadTimers(ctx, store)
	if err != nil || len(list) != 2 {
		t.Fatalf("coexist load = %d, %v", len(list), err)
	}
	// Upserting one kind never replaces the same-account/same-scope other kind.
	bjNext := timerItem{Kind: "bj_table", Account: 1, Scope: "g:5", UserID: 2, Epoch: 6, Deadline: 30}
	if err := upsertTimer(ctx, store, bjNext); err != nil {
		t.Fatal(err)
	}
	_, list, err = loadTimers(ctx, store)
	if err != nil || len(list) != 2 {
		t.Fatalf("after bj update = %d, %v", len(list), err)
	}
	seenSeecolor, seenBJ := false, false
	for _, item := range list {
		if timerKind(item.Kind) == "seecolor" {
			seenSeecolor = item.Kind == "" && item.Epoch == 1 && item.Deadline == 10
		}
		if timerKind(item.Kind) == "bj_table" {
			seenBJ = item.Kind == "bj_table" && item.Epoch == 6 && item.Deadline == 30
		}
	}
	if !seenSeecolor || !seenBJ {
		t.Fatalf("mixed timers after update = %+v", list)
	}
	// Explicit "seecolor" matches legacy empty kind as the same timer namespace.
	explicit := timerItem{Kind: "seecolor", Account: 1, Scope: "g:5", UserID: 1, Epoch: 2, Deadline: 11}
	if err := upsertTimer(ctx, store, explicit); err != nil {
		t.Fatal(err)
	}
	_, list, err = loadTimers(ctx, store)
	if err != nil || len(list) != 2 {
		t.Fatalf("explicit seecolor should replace legacy: %d, %v", len(list), err)
	}
	if err := removeTimerIfEpoch(ctx, store, timerItem{Kind: "seecolor", Account: 1, Scope: "g:5", UserID: 1, Epoch: 1, Deadline: 11}); err != nil {
		t.Fatal(err)
	}
	_, list, err = loadTimers(ctx, store)
	if err != nil || len(list) != 2 {
		t.Fatalf("wrong epoch removed seecolor: %d, %v", len(list), err)
	}
	if err := removeTimerIfEpoch(ctx, store, timerItem{Kind: "seecolor", Account: 1, Scope: "g:5", UserID: 1, Epoch: 2, Deadline: 11}); err != nil {
		t.Fatal(err)
	}
	_, list, err = loadTimers(ctx, store)
	if err != nil || len(list) != 1 || timerKind(list[0].Kind) != "bj_table" {
		t.Fatalf("after removing seecolor = %+v, %v", list, err)
	}
	if err := upsertTimer(ctx, store, timerItem{Kind: "other", Account: 1, Scope: "g:5", UserID: 1, Epoch: 1, Deadline: 10}); err == nil {
		t.Fatal("invalid kind accepted by upsertTimer")
	}
	// Raw legacy JSON without a kind field decodes as seecolor.
	rawLegacy := []byte(`[{"account":9001,"scope":"g:7001","user_id":3001,"epoch":1,"deadline":10}]`)
	if err := store.Set(ctx, timerIndexKey, rawLegacy, time.Hour); err != nil {
		t.Fatal(err)
	}
	_, list, err = loadTimers(ctx, store)
	if err != nil || len(list) != 1 || list[0].Kind != "" || timerKind(list[0].Kind) != "seecolor" {
		t.Fatalf("legacy JSON timer = %+v, %v", list, err)
	}
	rawInvalidKind := []byte(`[{"kind":"bogus","account":9001,"scope":"g:7001","user_id":3001,"epoch":1,"deadline":10}]`)
	if err := store.Set(ctx, timerIndexKey, rawInvalidKind, time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadTimers(ctx, store); !errors.Is(err, errTimerIndexInvalid) {
		t.Fatalf("invalid kind load error = %v", err)
	}
}

func TestBlackjackTableLobbyLifecycleAndConcurrentJoin(t *testing.T) {
	h := newMGHarness(t)
	for _, cmd := range []string{"#多人21点", "#开桌21点", "#加入21点", "#开始21点", "#结束多人21点"} {
		h.sender.clear()
		h.doSendPrivate(mgUser, cmd)
		if got := mgOutgoingText(h.sender.last()); got != bjTableNeedGroup {
			t.Fatalf("private %s reply = %q", cmd, got)
		}
	}
	if len(h.timers()) != 0 {
		t.Fatalf("private table commands created timers: %+v", h.timers())
	}

	result, err := h.dispatch(h.contextFor(mgUser, mgGroup, "#多人21点", "阿甲", ""))
	mgMustStop(t, result, err)
	mgMustContain(t, mgOutgoingText(h.sender.last()), "已创建多人21点牌桌")
	table, ok := readTableForTest(t, h, mgGroup)
	if !ok || table.State != "lobby" || table.Host != mgUser || len(table.Players) != 1 || table.Players[0].Name != "阿甲" || table.Epoch != 1 {
		t.Fatalf("lobby after create = %+v (exists=%v)", table, ok)
	}
	if len(h.timers()) != 0 {
		t.Fatal("lobby should not register a turn timer")
	}
	// Duplicate open and start-with-one-player are rejected without mutation.
	result, err = h.dispatch(h.contextFor(mgUser+1, mgGroup, "#开桌21点", "阿乙", ""))
	mgMustStop(t, result, err)
	mgMustContain(t, mgOutgoingText(h.sender.last()), "本群已有21点牌桌大厅")
	result, err = h.dispatch(h.contextFor(mgUser, mgGroup, "#开始21点", "阿甲", ""))
	mgMustStop(t, result, err)
	mgMustContain(t, mgOutgoingText(h.sender.last()), "至少需要 2 位玩家")

	result, err = h.dispatch(h.contextFor(mgUser+1, mgGroup, "#加入21点", "阿乙", ""))
	mgMustStop(t, result, err)
	mgMustContain(t, mgOutgoingText(h.sender.last()), "2 号位")
	result, err = h.dispatch(h.contextFor(mgUser+1, mgGroup, "#加入21点", "阿乙", ""))
	mgMustStop(t, result, err)
	mgMustContain(t, mgOutgoingText(h.sender.last()), "已经在这桌")
	result, err = h.dispatch(h.contextFor(mgUser+9, mgGroup, "#开始21点", "路人", ""))
	mgMustStop(t, result, err)
	mgMustContain(t, mgOutgoingText(h.sender.last()), "只有已入座的玩家可以开始")
	for index := int64(2); index <= 5; index++ {
		result, err = h.dispatch(h.contextFor(mgUser+index, mgGroup, "#加入21点", fmt.Sprintf("玩家%d", index+1), ""))
		mgMustStop(t, result, err)
	}
	table, _ = readTableForTest(t, h, mgGroup)
	if len(table.Players) != 6 {
		t.Fatalf("full lobby players = %d, want 6", len(table.Players))
	}
	result, err = h.dispatch(h.contextFor(mgUser+6, mgGroup, "#加入21点", "第七人", ""))
	mgMustStop(t, result, err)
	mgMustContain(t, mgOutgoingText(h.sender.last()), "最多 6 位玩家")
	table, _ = readTableForTest(t, h, mgGroup)
	if len(table.Players) != 6 {
		t.Fatalf("7th player mutated lobby: %d", len(table.Players))
	}

	t.Run("concurrent_join_cas", func(t *testing.T) {
		ch := newMGHarness(t)
		ch.doSend(mgUser, "#多人21点")
		var wg sync.WaitGroup
		errCh := make(chan error, 5)
		for index := int64(1); index <= 5; index++ {
			user := mgUser + index
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := ch.send(user, "#加入21点")
				errCh <- err
			}()
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			if err != nil {
				t.Fatalf("concurrent join error: %v", err)
			}
		}
		joined, ok := readTableForTest(t, ch, mgGroup)
		if !ok || len(joined.Players) != 6 {
			t.Fatalf("concurrent join players = %d, want 6", len(joined.Players))
		}
		seen := map[int64]bool{}
		for _, player := range joined.Players {
			if seen[player.UserID] {
				t.Fatalf("duplicate player after concurrent join: %+v", joined.Players)
			}
			seen[player.UserID] = true
		}
		if ch.timers() != nil && len(ch.timers()) != 0 {
			t.Fatalf("lobby timers = %+v", ch.timers())
		}
	})
}

func TestBlackjackTableSingleIsolationStartAndTimeout(t *testing.T) {
	h := newMGHarness(t)

	// A group single-player game blocks opening or joining the multiplayer table.
	h.doSend(mgUser, "#21点")
	if game := readBJGame(t, h, fmt.Sprintf("g:%d", mgGroup), mgUser); game.State != "playing" {
		t.Fatalf("single game = %+v", game)
	}
	result, err := h.dispatch(h.contextFor(mgUser, mgGroup, "#多人21点", "阿甲", ""))
	mgMustStop(t, result, err)
	if got := mgOutgoingText(h.sender.last()); got != bjTableSingleActive {
		t.Fatalf("start while single active = %q", got)
	}
	if _, exists := readTableForTest(t, h, mgGroup); exists {
		t.Fatal("blocked start created table")
	}
	h.doSend(mgUser+1, "#多人21点")
	result, err = h.dispatch(h.contextFor(mgUser, mgGroup, "#加入21点", "阿甲", ""))
	mgMustStop(t, result, err)
	if got := mgOutgoingText(h.sender.last()); got != bjTableSingleActive {
		t.Fatalf("join while single active = %q", got)
	}
	// Lobby members cannot open a single game; unrelated group members still can.
	h.doSend(mgUser+2, "#加入21点")
	result, err = h.dispatch(h.contextFor(mgUser+1, mgGroup, "#21点", "阿乙", ""))
	mgMustStop(t, result, err)
	if got := mgOutgoingText(h.sender.last()); got != bjTableAlreadyOnTable {
		t.Fatalf("seated lobby #21点 = %q", got)
	}
	h.doSend(mgUser+8, "#21点")
	if game := readBJGame(t, h, fmt.Sprintf("g:%d", mgGroup), mgUser+8); game.State != "playing" {
		t.Fatalf("unseated group single game = %+v", game)
	}
	// Any seated player can start; identity deck keeps the turn deterministic.
	h.setRandSequence(identityDeckRand()...)
	result, err = h.dispatch(h.contextFor(mgUser+2, mgGroup, "#开始21点", "阿丙", ""))
	mgMustStop(t, result, err)
	table, ok := readTableForTest(t, h, mgGroup)
	if !ok || table.State != "playing" || table.Turn != 0 || table.Players[0].UserID != mgUser+1 {
		t.Fatalf("started table = %+v", table)
	}
	if len(table.Dealer) != 2 || table.Revealed || table.Deadline != h.now.Unix()+bjTurnSeconds {
		t.Fatalf("started dealer/deadline = %+v", table)
	}
	if !outgoingHasAtForTest(h.sender.last(), mgUser+1) || !outgoingHasImageForTest(h.sender.last()) {
		t.Fatalf("start card message = %+v", h.sender.last())
	}
	timers := h.timers()
	if len(timers) != 1 || timers[0].Kind != "bj_table" || timers[0].UserID != mgUser+1 || timers[0].Epoch != table.Epoch || timers[0].Deadline != table.Deadline {
		t.Fatalf("start timers = %+v", timers)
	}
	// Seated member's #停牌 routes to the table; non-member's #停牌 routes to
	// their own single game; private #停牌 always routes to the single game.
	result, err = h.dispatch(h.contextFor(mgUser+1, mgGroup, "#停牌", "阿乙", ""))
	mgMustStop(t, result, err)
	advanced, _ := readTableForTest(t, h, mgGroup)
	if advanced.Turn != 1 || advanced.Epoch != table.Epoch+1 || !outgoingHasAtForTest(h.sender.last(), mgUser+2) {
		t.Fatalf("seated stand advance = %+v msg=%+v", advanced, h.sender.last())
	}
	beforeUnseated, _ := readTableForTest(t, h, mgGroup)
	h.doSend(mgUser+8, "#停牌")
	if single := readBJGame(t, h, fmt.Sprintf("g:%d", mgGroup), mgUser+8); single.State != "finished" {
		t.Fatalf("unseated single stand = %+v", single)
	}
	afterUnseated, _ := readTableForTest(t, h, mgGroup)
	if afterUnseated.Turn != beforeUnseated.Turn || afterUnseated.Epoch != beforeUnseated.Epoch {
		t.Fatal("unseated member's single action touched multiplayer table")
	}
	h.sender.clear()
	h.doSendPrivate(mgUser+1, "#停牌")
	mgMustContain(t, mgOutgoingText(h.sender.last()), "当前没有进行中的21点对局")
	afterPrivate, _ := readTableForTest(t, h, mgGroup)
	if afterPrivate.Turn != beforeUnseated.Turn || afterPrivate.Epoch != beforeUnseated.Epoch {
		t.Fatal("private single action touched multiplayer table")
	}
	result, err = h.dispatch(h.contextFor(mgUser+2, mgGroup, "#停牌", "阿丙", ""))
	mgMustStop(t, result, err)
	settled, _ := readTableForTest(t, h, mgGroup)
	if settled.State != "finished" || !settled.Revealed || len(h.timers()) != 0 {
		t.Fatalf("settled table = %+v timers=%+v", settled, h.timers())
	}
	// A member may go back to a group single game after the table finishes.
	result, err = h.dispatch(h.contextFor(mgUser+1, mgGroup, "#21点", "阿乙", ""))
	mgMustStop(t, result, err)
	if game := readBJGame(t, h, fmt.Sprintf("g:%d", mgGroup), mgUser+1); game.State != "playing" {
		t.Fatalf("post-table single game = %+v", game)
	}
}

func TestBlackjackTableDealScenarios(t *testing.T) {
	nowUnix := int64(1_800_000_000)
	basePlayers := func(count int) []bjTablePlayer {
		players := make([]bjTablePlayer, 0, count)
		for index := 0; index < count; index++ {
			players = append(players, bjTablePlayer{
				UserID: mgUser + int64(index), Name: fmt.Sprintf("玩家%d", index+1), Status: "playing",
			})
		}
		return players
	}
	baseTable := func(count int) blackjackTable {
		return blackjackTable{
			RoundID: "mj-deal-test", State: "lobby", Epoch: 2, Account: mgAccount, GroupID: mgGroup,
			Host: mgUser, Players: basePlayers(count),
		}
	}

	t.Run("normal_four_players_order_and_skip", func(t *testing.T) {
		table := baseTable(4)
		deck := []card{
			bjCard("♠", "2"), bjCard("♠", "3"),
			bjCard("♠", "4"), bjCard("♠", "5"),
			bjCard("♠", "6"), bjCard("♠", "7"),
			bjCard("♠", "8"), bjCard("♠", "9"),
			bjCard("♠", "10"), bjCard("♠", "J"),
			bjCard("♠", "Q"),
		}
		next := startTableDeal(table, deck, nowUnix)
		if next.State != "playing" || next.Revealed || next.Turn != 0 || next.DeckPos != 10 || next.Epoch != 3 {
			t.Fatalf("started = %+v", next)
		}
		if next.Deadline != nowUnix+bjTurnSeconds || len(next.Dealer) != 2 || next.Dealer[0] != bjCard("♠", "10") || next.Dealer[1] != bjCard("♠", "J") {
			t.Fatalf("dealer/deadline = %+v", next)
		}
		for index, player := range next.Players {
			if len(player.Cards) != 2 || player.Status != "playing" || player.Result != "" {
				t.Fatalf("player %d = %+v", index, player)
			}
			wantFirst := deck[index*2]
			if player.Cards[0] != wantFirst {
				t.Fatalf("player %d first card = %+v, want %+v", index, player.Cards[0], wantFirst)
			}
		}
	})

	t.Run("natural_player_skipped", func(t *testing.T) {
		table := baseTable(2)
		deck := []card{
			bjCard("♠", "A"), bjCard("♥", "K"),
			bjCard("♠", "9"), bjCard("♠", "8"),
			bjCard("♣", "10"), bjCard("♦", "7"),
		}
		next := startTableDeal(table, deck, nowUnix)
		if next.State != "playing" || next.Turn != 1 || next.Revealed || next.Deadline != nowUnix+bjTurnSeconds {
			t.Fatalf("started = %+v", next)
		}
		if next.Players[0].Status != "blackjack" || next.Players[0].Result != "" || next.Players[1].Status != "playing" {
			t.Fatalf("players = %+v", next.Players)
		}
	})

	t.Run("dealer_natural_settles_everyone", func(t *testing.T) {
		table := baseTable(2)
		deck := []card{
			bjCard("♠", "A"), bjCard("♥", "K"),
			bjCard("♠", "10"), bjCard("♠", "9"),
			bjCard("♣", "A"), bjCard("♦", "Q"),
		}
		next := startTableDeal(table, deck, nowUnix)
		if next.State != "finished" || !next.Revealed || next.Deadline != 0 || next.Epoch != 3 {
			t.Fatalf("dealer natural = %+v", next)
		}
		if next.Players[0].Status != "blackjack" || next.Players[0].Result != "push" {
			t.Fatalf("natural player vs dealer natural = %+v", next.Players[0])
		}
		if next.Players[1].Result != "dealer_win" {
			t.Fatalf("non-natural player vs dealer natural = %+v", next.Players[1])
		}
	})

	t.Run("all_players_natural_beats_non_natural_dealer", func(t *testing.T) {
		table := baseTable(2)
		deck := []card{
			bjCard("♠", "A"), bjCard("♠", "10"),
			bjCard("♥", "A"), bjCard("♥", "Q"),
			bjCard("♣", "9"), bjCard("♦", "7"),
		}
		next := startTableDeal(table, deck, nowUnix)
		if next.State != "finished" || !next.Revealed || next.Epoch != 3 {
			t.Fatalf("all natural = %+v", next)
		}
		for index, player := range next.Players {
			if player.Status != "blackjack" || player.Result != "blackjack" {
				t.Fatalf("player %d all-natural = %+v", index, player)
			}
		}
	})

	t.Run("handler_start_wiring_and_playing_start_guard", func(t *testing.T) {
		h := newMGHarness(t)
		h.setRandSequence(identityDeckRand()...)
		result, err := h.dispatch(h.contextFor(mgUser, mgGroup, "#多人21点", "阿甲", ""))
		mgMustStop(t, result, err)
		result, err = h.dispatch(h.contextFor(mgUser+1, mgGroup, "#加入21点", "阿乙", ""))
		mgMustStop(t, result, err)
		h.sender.clear()
		h.doSend(mgUser, "#开始21点")
		table, ok := readTableForTest(t, h, mgGroup)
		if !ok || table.State != "playing" || table.Turn != 0 || len(table.Dealer) != 2 {
			t.Fatalf("handler start table = %+v", table)
		}
		if got, want := len(h.timers()), 1; got != want {
			t.Fatalf("timers = %d, want %d", got, want)
		}
		if !outgoingHasAtForTest(h.sender.last(), mgUser) || !outgoingHasImageForTest(h.sender.last()) {
			t.Fatalf("start message = %+v", h.sender.last())
		}
		req := h.renderer.snapshot()[len(h.renderer.snapshot())-1]
		if req.Options.Height != blackjackTableHeight(table) || req.Options.Width != 760 || req.Options.CaptureSelector != ".card" {
			t.Fatalf("table render options = %+v, height model=%d", req.Options, blackjackTableHeight(table))
		}
		for _, want := range []string{"BLACKJACK TABLE", "多人21点", "第 1 位回合", "阿甲", "阿乙"} {
			mgMustContain(t, req.HTML, want)
		}
		h.doSend(mgUser, "#开始21点")
		mgMustContain(t, mgOutgoingText(h.sender.last()), "牌桌正在对局中")
	})

	t.Run("handler_dealer_natural_immediate_settlement", func(t *testing.T) {
		base := newDeck(func(int) int { return 0 })
		desired := make([]card, 0, len(base))
		used := map[card]bool{}
		prefix := []card{
			bjCard("♠", "A"), bjCard("♥", "K"),
			bjCard("♠", "10"), bjCard("♦", "9"),
			bjCard("♣", "A"), bjCard("♦", "Q"),
		}
		for _, c := range prefix {
			desired = append(desired, c)
			used[c] = true
		}
		for _, c := range base {
			if !used[c] && (c != bjCard("♠", "A") || len(desired) > 0) {
				// Skip duplicates from the prefix only; base cards are unique.
				already := false
				for _, chosen := range desired {
					if chosen == c {
						already = true
						break
					}
				}
				if !already {
					desired = append(desired, c)
				}
			}
		}
		if len(desired) != len(base) {
			t.Fatalf("desired deck size = %d, want %d", len(desired), len(base))
		}
		h := newMGHarness(t)
		h.setRandSequence(deckShuffleSequence(desired)...)
		result, err := h.dispatch(h.contextFor(mgUser, mgGroup, "#多人21点", "阿甲", ""))
		mgMustStop(t, result, err)
		result, err = h.dispatch(h.contextFor(mgUser+1, mgGroup, "#加入21点", "阿乙", ""))
		mgMustStop(t, result, err)
		h.sender.clear()
		result, err = h.dispatch(h.contextFor(mgUser, mgGroup, "#开始21点", "阿甲", ""))
		mgMustStop(t, result, err)
		table, ok := readTableForTest(t, h, mgGroup)
		if !ok || table.State != "finished" || !table.Revealed || len(h.timers()) != 0 {
			t.Fatalf("dealer natural handler table = %+v timers=%+v", table, h.timers())
		}
		if table.Players[0].Result != "push" || table.Players[1].Result != "dealer_win" {
			t.Fatalf("dealer natural handler results = %+v", table.Players)
		}
		if stats := readBJStats(t, h, mgUser); stats.Draws != 1 || stats.Blackjacks != 1 {
			t.Fatalf("dealer natural natural-player stats = %+v", stats)
		}
		if stats := readBJStats(t, h, mgUser+1); stats.Losses != 1 {
			t.Fatalf("dealer natural loser stats = %+v", stats)
		}
		if !outgoingHasImageForTest(h.sender.last()) {
			t.Fatalf("dealer natural settlement message = %+v", h.sender.last())
		}
		req := h.renderer.snapshot()[len(h.renderer.snapshot())-1]
		if req.Options.Height != blackjackTableHeight(table) {
			t.Fatalf("dealer natural card height = %d, want %d", req.Options.Height, blackjackTableHeight(table))
		}
		mgMustContain(t, req.HTML, "全桌结算")
	})
}

func TestBlackjackTableActionsAndSettlement(t *testing.T) {
	t.Run("turn_enforcement_and_hit_stays_on_same_player", func(t *testing.T) {
		h := newMGHarness(t)
		table := seedTableForTest(t, h, blackjackTable{
			State: "playing", Epoch: 5, Turn: 0,
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "6")},
			Players: []bjTablePlayer{
				{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♦", "5")}, Status: "playing"},
				{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "8")}, Status: "playing"},
			},
			Deck: []card{bjCard("♠", "2"), bjCard("♠", "9")}, DeckPos: 0,
		})
		h.doSend(mgUser+1, "#叫牌")
		mgMustContain(t, mgOutgoingText(h.sender.last()), "现在轮到 阿甲 操作")
		h.doSend(mgUser+1, "#停牌")
		mgMustContain(t, mgOutgoingText(h.sender.last()), "现在轮到 阿甲 操作")
		unchanged, _ := readTableForTest(t, h, mgGroup)
		if unchanged.Epoch != table.Epoch || unchanged.DeckPos != 0 {
			t.Fatalf("non-current action mutated table: %+v", unchanged)
		}
		h.now = h.now.Add(7 * time.Second)
		h.sender.clear()
		h.doSend(mgUser, "#叫牌")
		after, _ := readTableForTest(t, h, mgGroup)
		if after.State != "playing" || after.Turn != 0 || after.Epoch != table.Epoch+1 || after.DeckPos != 1 {
			t.Fatalf("hit same turn = %+v", after)
		}
		if after.Deadline != h.now.Unix()+bjTurnSeconds || len(after.Players[0].Cards) != 3 || after.Players[0].Status != "playing" {
			t.Fatalf("hit player/deadline = %+v", after)
		}
		if !outgoingHasAtForTest(h.sender.last(), mgUser) || !outgoingHasImageForTest(h.sender.last()) {
			t.Fatalf("hit card message = %+v", h.sender.last())
		}
		timers := h.timers()
		if len(timers) != 1 || timers[0].Kind != "bj_table" || timers[0].Epoch != after.Epoch || timers[0].Deadline != after.Deadline {
			t.Fatalf("hit timers = %+v", timers)
		}
		req := h.renderer.snapshot()[len(h.renderer.snapshot())-1]
		if req.Options.Height != blackjackTableHeight(after) {
			t.Fatalf("hit card height = %d, want %d", req.Options.Height, blackjackTableHeight(after))
		}
		for _, want := range []string{"BLACKJACK TABLE", "多人21点", "第 1 位回合", "17 点", "操作中"} {
			mgMustContain(t, req.HTML, want)
		}
	})

	t.Run("three_players_stand_win_loss_push_and_stats", func(t *testing.T) {
		h := newMGHarness(t)
		seedTableForTest(t, h, blackjackTable{
			State: "playing", Epoch: 5, Turn: 0,
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
			Players: []bjTablePlayer{
				{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♦", "9")}, Status: "playing"},
				{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "6")}, Status: "playing"},
				{UserID: mgUser + 2, Name: "阿丙", Cards: []card{bjCard("♠", "10"), bjCard("♦", "7")}, Status: "playing"},
			},
			Deck: []card{bjCard("♠", "2")}, DeckPos: 0,
		})
		h.doSend(mgUser, "#停牌")
		one, _ := readTableForTest(t, h, mgGroup)
		if one.Turn != 1 || one.Epoch != 6 || one.Players[0].Status != "stood" || !outgoingHasAtForTest(h.sender.last(), mgUser+1) {
			t.Fatalf("after p1 stand = %+v msg=%+v", one, h.sender.last())
		}
		h.doSend(mgUser+1, "#停牌")
		two, _ := readTableForTest(t, h, mgGroup)
		if two.Turn != 2 || two.Epoch != 7 || !outgoingHasAtForTest(h.sender.last(), mgUser+2) {
			t.Fatalf("after p2 stand = %+v msg=%+v", two, h.sender.last())
		}
		h.sender.clear()
		h.doSend(mgUser+2, "#停牌")
		final, _ := readTableForTest(t, h, mgGroup)
		if final.State != "finished" || !final.Revealed || final.Epoch != 8 {
			t.Fatalf("final table = %+v", final)
		}
		if len(final.Dealer) != 2 || final.DeckPos != 0 {
			t.Fatalf("dealer 17 must stand without drawing: dealer=%+v pos=%d", final.Dealer, final.DeckPos)
		}
		wantResults := []string{"player_win", "dealer_win", "push"}
		for index, want := range wantResults {
			if final.Players[index].Result != want {
				t.Fatalf("player %d result = %q, want %q", index, final.Players[index].Result, want)
			}
		}
		if len(h.timers()) != 0 {
			t.Fatalf("settled timers = %+v", h.timers())
		}
		if stats := readBJStats(t, h, mgUser); stats.Wins != 1 || stats.CurrentStreak != 1 || stats.BestStreak != 1 {
			t.Fatalf("p1 stats = %+v", stats)
		}
		if stats := readBJStats(t, h, mgUser+1); stats.Losses != 1 || stats.CurrentStreak != 0 {
			t.Fatalf("p2 stats = %+v", stats)
		}
		if stats := readBJStats(t, h, mgUser+2); stats.Draws != 1 || stats.CurrentStreak != 0 {
			t.Fatalf("p3 stats = %+v", stats)
		}
		out := h.sender.last()
		if len(out.Message) != 1 || out.Message[0].Type != "image" {
			t.Fatalf("settlement message = %+v", out.Message)
		}
		req := h.renderer.snapshot()[len(h.renderer.snapshot())-1]
		if req.Options.Height != blackjackTableHeight(final) {
			t.Fatalf("settlement height = %d, want %d", req.Options.Height, blackjackTableHeight(final))
		}
		for _, want := range []string{"全桌结算", "阿甲", "阿乙", "阿丙", "玩家胜", "庄家胜", "平局", "trow winner"} {
			mgMustContain(t, req.HTML, want)
		}
		if got := strings.Count(req.HTML, "trow winner"); got != 1 {
			t.Fatalf("winner row count = %d, want 1", got)
		}
	})

	t.Run("bust_advances_and_settles", func(t *testing.T) {
		h := newMGHarness(t)
		seedTableForTest(t, h, blackjackTable{
			State: "playing", Epoch: 5, Turn: 0,
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
			Players: []bjTablePlayer{
				{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♦", "8")}, Status: "playing"},
				{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "9")}, Status: "playing"},
			},
			Deck: []card{bjCard("♣", "5")}, DeckPos: 0,
		})
		h.doSend(mgUser, "#叫牌")
		after, _ := readTableForTest(t, h, mgGroup)
		if after.State != "playing" || after.Turn != 1 || after.Epoch != 6 {
			t.Fatalf("after bust = %+v", after)
		}
		if after.Players[0].Status != "bust" || after.Players[0].Result != "dealer_win" {
			t.Fatalf("busted player = %+v", after.Players[0])
		}
		if !outgoingHasAtForTest(h.sender.last(), mgUser+1) {
			t.Fatalf("bust next mention = %+v", h.sender.last())
		}
		h.doSend(mgUser+1, "#停牌")
		final, _ := readTableForTest(t, h, mgGroup)
		if final.State != "finished" || final.Players[0].Result != "dealer_win" || final.Players[1].Result != "player_win" {
			t.Fatalf("bust settlement = %+v", final.Players)
		}
		if stats := readBJStats(t, h, mgUser); stats.Losses != 1 {
			t.Fatalf("busted stats = %+v", stats)
		}
		if stats := readBJStats(t, h, mgUser+1); stats.Wins != 1 {
			t.Fatalf("winner stats = %+v", stats)
		}
	})

	t.Run("five_dragon", func(t *testing.T) {
		h := newMGHarness(t)
		seedTableForTest(t, h, blackjackTable{
			State: "playing", Epoch: 5, Turn: 0,
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
			Players: []bjTablePlayer{
				{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♠", "2"), bjCard("♥", "2"), bjCard("♣", "2"), bjCard("♦", "3")}, Status: "playing"},
				{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "9")}, Status: "playing"},
			},
			Deck: []card{bjCard("♦", "2")}, DeckPos: 0,
		})
		h.doSend(mgUser, "#叫牌")
		after, _ := readTableForTest(t, h, mgGroup)
		if after.State != "playing" || after.Turn != 1 || after.Players[0].Status != "five_dragon" || after.Players[0].Result != "five_dragon" {
			t.Fatalf("after five dragon = %+v", after)
		}
		h.doSend(mgUser+1, "#停牌")
		final, _ := readTableForTest(t, h, mgGroup)
		if final.State != "finished" || final.Players[0].Result != "five_dragon" || final.Players[1].Result != "player_win" {
			t.Fatalf("five dragon settlement = %+v", final.Players)
		}
		stats := readBJStats(t, h, mgUser)
		if stats.Wins != 1 || stats.FiveDragons != 1 {
			t.Fatalf("five dragon stats = %+v", stats)
		}
	})

	t.Run("twenty_one_auto_stand", func(t *testing.T) {
		h := newMGHarness(t)
		seedTableForTest(t, h, blackjackTable{
			State: "playing", Epoch: 5, Turn: 0,
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "6")},
			Players: []bjTablePlayer{
				{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♦", "5")}, Status: "playing"},
				{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "7")}, Status: "playing"},
			},
			Deck: []card{bjCard("♠", "6"), bjCard("♠", "2")}, DeckPos: 0,
		})
		h.doSend(mgUser, "#叫牌")
		after, _ := readTableForTest(t, h, mgGroup)
		if after.State != "playing" || after.Turn != 1 || after.Players[0].Status != "stood" || after.Players[0].Result != "" {
			t.Fatalf("21 auto stand = %+v", after)
		}
		h.doSend(mgUser+1, "#停牌")
		final, _ := readTableForTest(t, h, mgGroup)
		if final.State != "finished" || len(final.Dealer) != 3 || final.Players[0].Result != "player_win" || final.Players[1].Result != "dealer_win" {
			t.Fatalf("21 settlement = %+v dealer=%+v", final.Players, final.Dealer)
		}
		if stats := readBJStats(t, h, mgUser); stats.Wins != 1 || stats.Blackjacks != 0 {
			t.Fatalf("21 non-natural stats = %+v", stats)
		}
	})

	t.Run("all_bust_dealer_does_not_draw", func(t *testing.T) {
		h := newMGHarness(t)
		seedTableForTest(t, h, blackjackTable{
			State: "playing", Epoch: 5, Turn: 0,
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "6")},
			Players: []bjTablePlayer{
				{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♦", "10")}, Status: "playing"},
				{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "10")}, Status: "playing"},
			},
			Deck: []card{bjCard("♣", "5"), bjCard("♦", "6"), bjCard("♥", "2")}, DeckPos: 0,
		})
		h.doSend(mgUser, "#叫牌")
		after1, _ := readTableForTest(t, h, mgGroup)
		if after1.State != "playing" || after1.Turn != 1 || after1.Players[0].Status != "bust" {
			t.Fatalf("first bust = %+v", after1)
		}
		h.doSend(mgUser+1, "#叫牌")
		final, _ := readTableForTest(t, h, mgGroup)
		if final.State != "finished" || !final.Revealed {
			t.Fatalf("all bust final = %+v", final)
		}
		if len(final.Dealer) != 2 || final.DeckPos != 2 {
			t.Fatalf("dealer drew after all bust: dealer=%+v pos=%d", final.Dealer, final.DeckPos)
		}
		for index, player := range final.Players {
			if player.Result != "dealer_win" {
				t.Fatalf("player %d result = %+v", index, player)
			}
		}
		if stats := readBJStats(t, h, mgUser); stats.Losses != 1 {
			t.Fatalf("p1 stats = %+v", stats)
		}
		if stats := readBJStats(t, h, mgUser+1); stats.Losses != 1 {
			t.Fatalf("p2 stats = %+v", stats)
		}
	})

	t.Run("natural_player_wins_at_settlement", func(t *testing.T) {
		h := newMGHarness(t)
		seedTableForTest(t, h, blackjackTable{
			State: "playing", Epoch: 5, Turn: 1,
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "6")},
			Players: []bjTablePlayer{
				{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♠", "A"), bjCard("♥", "K")}, Status: "blackjack"},
				{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "9")}, Status: "playing"},
			},
			Deck: []card{bjCard("♠", "2")}, DeckPos: 0,
		})
		h.doSend(mgUser+1, "#停牌")
		final, _ := readTableForTest(t, h, mgGroup)
		if final.State != "finished" || len(final.Dealer) != 3 {
			t.Fatalf("natural settlement = %+v", final)
		}
		if final.Players[0].Result != "blackjack" || final.Players[1].Result != "player_win" {
			t.Fatalf("natural results = %+v", final.Players)
		}
		stats := readBJStats(t, h, mgUser)
		if stats.Wins != 1 || stats.Blackjacks != 1 || stats.CurrentStreak != 1 {
			t.Fatalf("natural stats = %+v", stats)
		}
		if stats := readBJStats(t, h, mgUser+1); stats.Wins != 1 || stats.Blackjacks != 0 {
			t.Fatalf("normal winner stats = %+v", stats)
		}
	})

	t.Run("deck_exhausted_safe_stand", func(t *testing.T) {
		h := newMGHarness(t)
		seedTableForTest(t, h, blackjackTable{
			State: "playing", Epoch: 5, Turn: 0,
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
			Players: []bjTablePlayer{
				{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♦", "7")}, Status: "playing"},
				{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "8")}, Status: "playing"},
			},
			Deck: []card{bjCard("♠", "2")}, DeckPos: 1,
		})
		h.doSend(mgUser, "#叫牌")
		after, _ := readTableForTest(t, h, mgGroup)
		if after.State != "playing" || after.Turn != 1 || after.Players[0].Status != "stood" || after.DeckPos != 1 || len(after.Players[0].Cards) != 2 {
			t.Fatalf("deck exhausted safety = %+v", after)
		}
		h.doSend(mgUser+1, "#停牌")
		final, _ := readTableForTest(t, h, mgGroup)
		if final.State != "finished" || final.Players[0].Result != "push" || final.Players[1].Result != "player_win" {
			t.Fatalf("deck exhausted settlement = %+v", final.Players)
		}
	})
}

func TestBlackjackTableAbortPermissionsAndStatsIsolation(t *testing.T) {
	seed := func(t *testing.T, h *mgHarness) blackjackTable {
		return seedTableForTest(t, h, blackjackTable{
			State: "playing", Epoch: 5, Turn: 0,
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
			Players: []bjTablePlayer{
				{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♦", "9")}, Status: "playing"},
				{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "8")}, Status: "playing"},
			},
			Deck: []card{bjCard("♠", "2")}, DeckPos: 0,
		})
	}
	dispatchPerm := func(h *mgHarness, user int64, perm sdk.Permissions) (sdk.Result, error) {
		ctx := h.contextFor(user, mgGroup, "#结束多人21点", "操作者", "")
		ctx.Permissions = perm
		return h.dispatch(ctx)
	}

	t.Run("ordinary_member_denied", func(t *testing.T) {
		h := newMGHarness(t)
		seed(t, h)
		result, err := dispatchPerm(h, mgUser+1, sdk.Permissions{})
		mgMustStop(t, result, err)
		if got := mgOutgoingText(h.sender.last()); got != bjTableEndDenied {
			t.Fatalf("denied reply = %q", got)
		}
		after, _ := readTableForTest(t, h, mgGroup)
		if after.State != "playing" || len(h.timers()) != 1 {
			t.Fatalf("denied abort mutated table/timers: %+v %+v", after, h.timers())
		}
		if stats := readBJStats(t, h, mgUser); stats != (blackjackStats{}) {
			t.Fatalf("denied abort recorded stats: %+v", stats)
		}
	})

	t.Run("host_can_abort_single_seat_lobby", func(t *testing.T) {
		h := newMGHarness(t)
		h.doSend(mgUser, "#多人21点")
		result, err := dispatchPerm(h, mgUser, sdk.Permissions{})
		mgMustStop(t, result, err)
		mgMustContain(t, mgOutgoingText(h.sender.last()), "已结束本局多人21点（不计入战绩）")
		after, ok := readTableForTest(t, h, mgGroup)
		if !ok || after.State != "finished" || len(after.Players) != 1 || len(h.timers()) != 0 {
			t.Fatalf("aborted lobby = %+v (ok=%v) timers=%+v", after, ok, h.timers())
		}
	})

	allowed := []struct {
		name string
		user int64
		perm sdk.Permissions
	}{
		{"host", mgUser, sdk.Permissions{}},
		{"admin", mgUser + 1, sdk.Permissions{IsAdmin: true}},
		{"group_owner", mgUser + 1, sdk.Permissions{IsOwner: true}},
		{"master", mgUser + 1, sdk.Permissions{IsMaster: true}},
	}
	for _, tc := range allowed {
		t.Run("allowed_"+tc.name, func(t *testing.T) {
			h := newMGHarness(t)
			seed(t, h)
			result, err := dispatchPerm(h, tc.user, tc.perm)
			mgMustStop(t, result, err)
			mgMustContain(t, mgOutgoingText(h.sender.last()), "已结束本局多人21点（不计入战绩）")
			after, _ := readTableForTest(t, h, mgGroup)
			if after.State != "finished" || len(h.timers()) != 0 {
				t.Fatalf("aborted table = %+v timers=%+v", after, h.timers())
			}
			for _, player := range after.Players {
				if player.Result != "" {
					t.Fatalf("aborted player has result: %+v", player)
				}
				if stats := readBJStats(t, h, player.UserID); stats != (blackjackStats{}) {
					t.Fatalf("aborted player stats polluted: %+v", stats)
				}
			}
			// Ending again reports no active table.
			result, err = dispatchPerm(h, tc.user, tc.perm)
			mgMustStop(t, result, err)
			mgMustContain(t, mgOutgoingText(h.sender.last()), bjTableNoActive)
		})
	}
}

func TestSeeColorEndPermissionTightened(t *testing.T) {
	start := func(t *testing.T) (*mgHarness, seecolorGame) {
		h := newMGHarness(t)
		game := startSCForTest(t, h, mgUser, mgGroup)
		return h, game
	}
	endWith := func(h *mgHarness, user int64, perm sdk.Permissions) (sdk.Result, error) {
		ctx := h.contextFor(user, mgGroup, "#结束找色", "操作者", "")
		ctx.Permissions = perm
		return h.dispatch(ctx)
	}

	t.Run("bystander_rejected", func(t *testing.T) {
		h, game := start(t)
		result, err := endWith(h, mgUser+1, sdk.Permissions{})
		mgMustStop(t, result, err)
		if got := mgOutgoingText(h.sender.last()); got != "只有发起者或管理员可以结束找色差。" {
			t.Fatalf("bystander reply = %q", got)
		}
		after := readSCGame(t, h, fmt.Sprintf("g:%d", mgGroup))
		if after.State != "playing" || after.Epoch != game.Epoch || len(h.timers()) != 1 {
			t.Fatalf("rejected end mutated game/timers: %+v %+v", after, h.timers())
		}
	})

	allowed := []struct {
		name string
		user int64
		perm sdk.Permissions
	}{
		{"starter", mgUser, sdk.Permissions{}},
		{"admin", mgUser + 1, sdk.Permissions{IsAdmin: true}},
		{"group_owner", mgUser + 1, sdk.Permissions{IsOwner: true}},
		{"master", mgUser + 1, sdk.Permissions{IsMaster: true}},
	}
	for _, tc := range allowed {
		t.Run("allowed_"+tc.name, func(t *testing.T) {
			h, _ := start(t)
			result, err := endWith(h, tc.user, tc.perm)
			mgMustStop(t, result, err)
			finished := readSCGame(t, h, fmt.Sprintf("g:%d", mgGroup))
			if finished.State != "finished" || len(h.timers()) != 0 {
				t.Fatalf("ended seecolor = %+v timers=%+v", finished, h.timers())
			}
			if !outgoingHasImageForTest(h.sender.last()) {
				t.Fatalf("seecolor result message = %+v", h.sender.last())
			}
		})
	}

	t.Run("private_scope_unchanged", func(t *testing.T) {
		h := newMGHarness(t)
		startSCForTest(t, h, mgUser, 0)
		h.sender.clear()
		h.doSendPrivate(mgUser, "#结束找色")
		finished := readSCGame(t, h, fmt.Sprintf("p:%d", mgUser))
		if finished.State != "finished" || len(h.timers()) != 0 {
			t.Fatalf("private end = %+v timers=%+v", finished, h.timers())
		}
	})
}

func TestBlackjackTableTimeoutTasksAndMixedTimers(t *testing.T) {
	t.Run("seecolor_and_table_timers_coexist_and_progress_to_settlement", func(t *testing.T) {
		h := newMGHarness(t)
		sc := newSeeColorGame(h.p, mgAccount, fmt.Sprintf("g:%d", mgGroup), mgGroup, mgUser, "阿甲", h.now.Unix())
		h.putJSON(scGameK(fmt.Sprintf("g:%d", mgGroup)), sc, scGameTTL)
		// Legacy seecolor timer marshals without kind and must normalize to seecolor.
		if err := upsertTimer(context.Background(), h.store, timerItem{
			Account: mgAccount, Scope: fmt.Sprintf("g:%d", mgGroup), UserID: mgUser, Epoch: sc.Epoch, Deadline: h.now.Unix() - 1,
		}); err != nil {
			t.Fatal(err)
		}
		table := seedTableForTest(t, h, blackjackTable{
			State: "playing", Epoch: 5, Turn: 0,
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
			Players: []bjTablePlayer{
				{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♦", "9")}, Status: "playing"},
				{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "8")}, Status: "playing"},
			},
			Deck: []card{bjCard("♠", "2")}, DeckPos: 0, Deadline: h.now.Unix() - 1,
		})
		// seedTableForTest upserts the bj_table timer with the seeded deadline.
		if len(h.timers()) != 2 {
			t.Fatalf("coexist seeded timers = %+v", h.timers())
		}
		h.sender.clear()
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		if finished := readSCGame(t, h, fmt.Sprintf("g:%d", mgGroup)); finished.State != "finished" {
			t.Fatalf("seecolor timer did not expire: %+v", finished)
		}
		after, _ := readTableForTest(t, h, mgGroup)
		if after.State != "playing" || after.Turn != 1 || after.Epoch != table.Epoch+1 || after.Deadline != h.now.Unix()+bjTurnSeconds {
			t.Fatalf("table timeout advance = %+v", after)
		}
		if after.Players[0].Status != "stood" || !strings.Contains(after.TimeoutNote, "阿甲 操作超时已自动停牌") {
			t.Fatalf("timeout player/note = %+v", after)
		}
		timers := h.timers()
		if len(timers) != 1 || timers[0].Kind != "bj_table" || timers[0].UserID != mgUser+1 || timers[0].Epoch != after.Epoch || timers[0].Deadline != after.Deadline {
			t.Fatalf("remaining timers = %+v", timers)
		}
		messages := h.sender.snapshot()
		if len(messages) < 2 {
			t.Fatalf("mixed timeout messages = %d", len(messages))
		}
		foundMention := false
		foundTimeout := false
		for _, out := range messages {
			if outgoingHasAtForTest(out, mgUser+1) {
				foundMention = true
			}
			if strings.Contains(outgoingTextForTest(out), "操作超时") {
				foundTimeout = true
			}
		}
		if !foundMention || !foundTimeout || !outgoingHasImageForTest(messages[len(messages)-1]) {
			t.Fatalf("timeout notification missing mention=%v note=%v image=%v", foundMention, foundTimeout, outgoingHasImageForTest(h.sender.last()))
		}
		requests := h.renderer.snapshot()
		tableReq := requests[len(requests)-1]
		if tableReq.Options.Height != blackjackTableHeight(after) {
			t.Fatalf("timeout card height = %d, want %d", tableReq.Options.Height, blackjackTableHeight(after))
		}
		mgMustContain(t, tableReq.HTML, "操作超时已自动停牌")

		// Last player times out: dealer opens and settles with stats.
		h.now = h.now.Add(time.Duration(bjTurnSeconds+1) * time.Second)
		h.sender.clear()
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		final, _ := readTableForTest(t, h, mgGroup)
		if final.State != "finished" || !final.Revealed || len(h.timers()) != 0 {
			t.Fatalf("final timeout table = %+v timers=%+v", final, h.timers())
		}
		if final.Players[0].Result != "player_win" || final.Players[1].Result != "player_win" {
			t.Fatalf("timeout settlement results = %+v", final.Players)
		}
		mgMustContain(t, final.TimeoutNote, "阿乙 操作超时已自动停牌")
		if stats := readBJStats(t, h, mgUser); stats.Wins != 1 {
			t.Fatalf("timeout p1 stats = %+v", stats)
		}
		if stats := readBJStats(t, h, mgUser+1); stats.Wins != 1 {
			t.Fatalf("timeout p2 stats = %+v", stats)
		}
		if !outgoingHasImageForTest(h.sender.last()) {
			t.Fatalf("final timeout message = %+v", h.sender.last())
		}
		finalReq := h.renderer.snapshot()[len(h.renderer.snapshot())-1]
		if finalReq.Options.Height != blackjackTableHeight(final) {
			t.Fatalf("final timeout card height = %d, want %d", finalReq.Options.Height, blackjackTableHeight(final))
		}
		mgMustContain(t, finalReq.HTML, "阿乙 操作超时已自动停牌")
	})

	t.Run("stale_epoch_and_disabled_switches", func(t *testing.T) {
		h := newMGHarness(t)
		table := seedTableForTest(t, h, blackjackTable{
			State: "playing", Epoch: 5, Turn: 0,
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
			Players: []bjTablePlayer{
				{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♦", "9")}, Status: "playing"},
				{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "8")}, Status: "playing"},
			},
			Deck: []card{bjCard("♠", "2")}, DeckPos: 0,
		})
		// Replace the timer with an older epoch: tick must drop it and not mutate.
		ctx := context.Background()
		if err := removeTimerIfEpoch(ctx, h.store, timerItem{Kind: "bj_table", Account: mgAccount, Scope: fmt.Sprintf("g:%d", mgGroup), UserID: mgUser, Epoch: table.Epoch, Deadline: table.Deadline}); err != nil {
			t.Fatal(err)
		}
		if err := upsertTimer(ctx, h.store, timerItem{Kind: "bj_table", Account: mgAccount, Scope: fmt.Sprintf("g:%d", mgGroup), UserID: mgUser, Epoch: table.Epoch - 1, Deadline: h.now.Unix() - 1}); err != nil {
			t.Fatal(err)
		}
		h.sender.clear()
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		after, _ := readTableForTest(t, h, mgGroup)
		if after.Epoch != table.Epoch || after.Players[0].Status != "playing" || len(h.timers()) != 0 || len(h.sender.snapshot()) != 0 {
			t.Fatalf("stale timer mutated table: %+v timers=%+v messages=%d", after, h.timers(), len(h.sender.snapshot()))
		}

		// blackjack_enabled=false removes only the bj_table timer and keeps seecolor.
		h2 := newMGHarness(t)
		sc := newSeeColorGame(h2.p, mgAccount, fmt.Sprintf("g:%d", mgGroup), mgGroup, mgUser, "阿甲", h2.now.Unix())
		h2.putJSON(scGameK(fmt.Sprintf("g:%d", mgGroup)), sc, scGameTTL)
		if err := upsertTimer(ctx, h2.store, timerItem{Account: mgAccount, Scope: fmt.Sprintf("g:%d", mgGroup), UserID: mgUser, Epoch: sc.Epoch, Deadline: h2.now.Unix() - 1}); err != nil {
			t.Fatal(err)
		}
		tbl2 := seedTableForTest(t, h2, blackjackTable{
			State: "playing", Epoch: 5, Turn: 0,
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
			Players: []bjTablePlayer{
				{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♦", "9")}, Status: "playing"},
				{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "8")}, Status: "playing"},
			},
			Deck: []card{bjCard("♠", "2")}, DeckPos: 0, Deadline: h2.now.Unix() - 1,
		})
		h2.sender.clear()
		mgSetBool(h2.cfg, "blackjack_enabled", false)
		if err := h2.tick(); err != nil {
			t.Fatal(err)
		}
		if finished := readSCGame(t, h2, fmt.Sprintf("g:%d", mgGroup)); finished.State != "finished" {
			t.Fatalf("seecolor should still expire when only blackjack off: %+v", finished)
		}
		keptTable, _ := readTableForTest(t, h2, mgGroup)
		if keptTable.Epoch != tbl2.Epoch || len(h2.timers()) != 0 {
			t.Fatalf("disabled blackjack timer = %+v timers=%+v", keptTable, h2.timers())
		}
		// seecolor_enabled=false removes only the seecolor timer and keeps bj_table.
		h3 := newMGHarness(t)
		sc3 := newSeeColorGame(h3.p, mgAccount, fmt.Sprintf("g:%d", mgGroup), mgGroup, mgUser, "阿甲", h3.now.Unix())
		h3.putJSON(scGameK(fmt.Sprintf("g:%d", mgGroup)), sc3, scGameTTL)
		if err := upsertTimer(ctx, h3.store, timerItem{Account: mgAccount, Scope: fmt.Sprintf("g:%d", mgGroup), UserID: mgUser, Epoch: sc3.Epoch, Deadline: h3.now.Unix() - 1}); err != nil {
			t.Fatal(err)
		}
		tbl3 := seedTableForTest(t, h3, blackjackTable{
			State: "playing", Epoch: 5, Turn: 0,
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
			Players: []bjTablePlayer{
				{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♦", "9")}, Status: "playing"},
				{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "8")}, Status: "playing"},
			},
			Deck: []card{bjCard("♠", "2")}, DeckPos: 0, Deadline: h3.now.Unix() - 1,
		})
		mgSetBool(h3.cfg, "seecolor_enabled", false)
		if err := h3.tick(); err != nil {
			t.Fatal(err)
		}
		if keptSC := readSCGame(t, h3, fmt.Sprintf("g:%d", mgGroup)); keptSC.State != "playing" {
			t.Fatalf("disabled seecolor mutated: %+v", keptSC)
		}
		advancedTable, _ := readTableForTest(t, h3, mgGroup)
		if advancedTable.Epoch != tbl3.Epoch+1 || advancedTable.Turn != 1 || len(h3.timers()) != 1 || h3.timers()[0].Kind != "bj_table" {
			t.Fatalf("blackjack should still time out when only seecolor off: %+v timers=%+v", advancedTable, h3.timers())
		}
	})

	t.Run("corrupt_table_and_send_failure_sanitized", func(t *testing.T) {
		h := newMGHarness(t)
		ctx := context.Background()
		if err := h.store.Set(ctx, bjTableKey(mgAccount, mgGroup), []byte("{bad-json"), time.Hour); err != nil {
			t.Fatal(err)
		}
		if err := upsertTimer(ctx, h.store, timerItem{Kind: "bj_table", Account: mgAccount, Scope: fmt.Sprintf("g:%d", mgGroup), UserID: mgUser, Epoch: 1, Deadline: h.now.Unix() - 1}); err != nil {
			t.Fatal(err)
		}
		logs := captureMGSlog(t)
		h.sender.clear()
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		if len(h.timers()) != 0 || len(h.sender.snapshot()) != 0 {
			t.Fatalf("corrupt table cleanup timers=%+v messages=%d", h.timers(), len(h.sender.snapshot()))
		}
		logText := logs.String()
		for _, want := range []string{"plugin=minigames", "stage=bj-table-timeout", "kind=bj_table"} {
			mgMustContain(t, logText, want)
		}
		for _, banned := range []string{"9001", "7001", "3001", "bad-json"} {
			if strings.Contains(logText, banned) {
				t.Fatalf("corrupt log leaked %q: %s", banned, logText)
			}
		}

		h2 := newMGHarness(t)
		seedTableForTest(t, h2, blackjackTable{
			State: "playing", Epoch: 5, Turn: 1,
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
			Players: []bjTablePlayer{
				{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♦", "9")}, Status: "stood"},
				{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "8")}, Status: "playing"},
			},
			Deck: []card{bjCard("♠", "2")}, DeckPos: 0, Deadline: h2.now.Unix() - 1,
		})
		h2.sender.fail = errFake
		logs2 := captureMGSlog(t)
		if err := h2.tick(); err != nil {
			t.Fatal(err)
		}
		// All notifications failed once: the table rolls back to the same
		// Epoch, restores the original timer entry with failures=1, and no
		// statistics are committed for the rolled-back settlement.
		final, _ := readTableForTest(t, h2, mgGroup)
		if final.State != "playing" || final.Epoch != 5 || final.Turn != 1 {
			t.Fatalf("rolled back table = %+v", final)
		}
		timers := h2.timers()
		if len(timers) != 1 || timers[0].Kind != "bj_table" || timers[0].Epoch != 5 || timers[0].Failures != 1 {
			t.Fatalf("timers after rollback = %+v", timers)
		}
		if stats := readBJStats(t, h2, mgUser); stats.Wins != 0 {
			t.Fatalf("rolled back stats polluted p1 = %+v", stats)
		}
		if stats := readBJStats(t, h2, mgUser+1); stats.Wins != 0 {
			t.Fatalf("rolled back stats polluted p2 = %+v", stats)
		}
		logText2 := logs2.String()
		for _, want := range []string{"plugin=minigames", "stage=bj-table-timeout-notify", "kind=bj_table"} {
			mgMustContain(t, logText2, want)
		}
		for _, banned := range []string{"9001", "7001", "3001", "fake failure"} {
			if strings.Contains(logText2, banned) {
				t.Fatalf("send failure log leaked %q: %s", banned, logText2)
			}
		}
	})
}

func outgoingTextForTest(out sdk.Outgoing) string {
	var builder strings.Builder
	for _, segment := range out.Message {
		switch segment.Type {
		case "text":
			if text, ok := segment.Data["text"].(string); ok {
				builder.WriteString(text)
			}
		case "at":
			if qq, ok := segment.Data["qq"].(string); ok {
				builder.WriteString("@" + qq)
			}
		}
	}
	return builder.String()
}

func TestBlackjackTableCardHeightEscapingOriginAndFallbacks(t *testing.T) {
	t.Run("height_models", func(t *testing.T) {
		twoPlayer := bjTablePlayer{Cards: []card{bjCard("♠", "2"), bjCard("♠", "3")}}
		if tableRowHeight(2) != 68 || tableRowHeight(5) != 68 || tableRowHeight(6) != 118 {
			t.Fatalf("tableRowHeight mismatch: %d %d %d", tableRowHeight(2), tableRowHeight(5), tableRowHeight(6))
		}
		if tablePlayersHeight([]bjTablePlayer{twoPlayer, twoPlayer}) != 144 {
			t.Fatalf("two row players height = %d, want 144", tablePlayersHeight([]bjTablePlayer{twoPlayer, twoPlayer}))
		}
		playing := blackjackTable{
			State: "playing", Turn: 0,
			Dealer: []card{bjCard("♠", "10"), bjCard("♥", "7")},
			Players: []bjTablePlayer{
				{UserID: 1, Name: "甲", Cards: []card{bjCard("♠", "10"), bjCard("♦", "8")}, Status: "playing"},
				{UserID: 2, Name: "乙", Cards: []card{bjCard("♥", "9"), bjCard("♣", "8")}, Status: "playing"},
				{UserID: 3, Name: "丙", Cards: []card{bjCard("♦", "9"), bjCard("♣", "6")}, Status: "playing"},
				{UserID: 4, Name: "丁", Cards: []card{bjCard("♣", "A"), bjCard("♥", "10")}, Status: "blackjack"},
			},
		}
		if got := blackjackTableHeight(playing); got != 758 {
			t.Fatalf("4-player table height = %d, want 758", got)
		}
		settle := playing
		settle.State = "finished"
		settle.Revealed = true
		settle.Players = append(settle.Players,
			bjTablePlayer{UserID: 5, Name: "戊", Cards: []card{bjCard("♦", "9"), bjCard("♠", "7")}, Status: "stood", Result: "dealer_win"},
			bjTablePlayer{UserID: 6, Name: "己", Cards: []card{bjCard("♣", "K"), bjCard("♥", "Q"), bjCard("♦", "5")}, Status: "bust", Result: "dealer_win"},
		)
		if got := blackjackTableHeight(settle); got != 910 {
			t.Fatalf("6-player table height = %d, want 910", got)
		}
		view := buildBlackjackTableView(playing)
		if view.Height != 758 || view.Badge != "第 1 位回合" || view.FooterRight != "21点多人桌 · 回复卡片 #查看原图" || len(view.Rows) != 4 {
			t.Fatalf("playing view = %+v", view)
		}
		if !view.Rows[0].Active || view.Rows[1].Active || view.Rows[3].Pill != "黑杰克" {
			t.Fatalf("playing rows = %+v", view.Rows)
		}
	})

	t.Run("html_escaping_and_invalid_background", func(t *testing.T) {
		if cardTemplateErr != nil || cardTemplates["bj_table"] == nil {
			t.Fatalf("bj_table template: %v", cardTemplateErr)
		}
		table := blackjackTable{
			State: "playing", Turn: 0, TimeoutNote: `<script>alert(2)</script>`,
			Dealer: []card{bjCard("♠", "10"), bjCard("♥", "7")},
			Players: []bjTablePlayer{
				{UserID: 1, Name: `<script>alert(1)</script>`, Cards: []card{bjCard("♠", "10"), bjCard("♦", "8")}, Status: "playing"},
				{UserID: 2, Name: `"><img src=x onerror=alert(1)>`, Cards: []card{bjCard("♥", "9"), bjCard("♣", "8")}, Status: "playing"},
			},
		}
		view := buildBlackjackTableView(table)
		chrome := view.chrome()
		chrome.Style = template.CSS(cardStyle)
		chrome.BackgroundURI = `data:image/png;base64,AAAA");}body{background:url(http://evil)`
		page, err := cardTemplates["bj_table"].Render(view)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(page, "<script>") || strings.Contains(page, "<img") {
			t.Fatal("unescaped HTML leaked into table card")
		}
		if !strings.Contains(page, "&lt;script&gt;") || !strings.Contains(page, "&lt;img src=x") {
			t.Fatal("escaped table names missing")
		}
		if strings.Contains(page, `style="`) {
			t.Fatal("inline style attribute present in table card")
		}
		for _, banned := range []string{"http://", "https://", "evil", "background-image: url(", `class="card has-hero"`} {
			if strings.Contains(page, banned) {
				t.Fatalf("malicious background leaked %q", banned)
			}
		}
		valid := buildBlackjackTableView(table)
		validChrome := valid.chrome()
		validChrome.Style = template.CSS(cardStyle)
		validChrome.BackgroundURI = "data:image/png;base64,AAAA"
		page, err = cardTemplates["bj_table"].Render(valid)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(page, `class="card has-hero"`) || !strings.Contains(page, `background-image: url("data:image/png;base64,AAAA")`) {
			t.Fatal("valid hero data URI missing from table card")
		}
	})

	t.Run("origin_receipt_and_compress", func(t *testing.T) {
		h := newMGHarness(t)
		h.setRandSequence(identityDeckRand()...)
		original := enableSCBackground(h)
		h.doSend(mgUser, "#多人21点")
		h.doSend(mgUser+1, "#加入21点")
		h.sender.clear()
		h.doSend(mgUser, "#开始21点")
		messageID := h.sender.lastMessageID()
		h.sender.clear()
		result, err := h.dispatch(h.quoteContext(messageID, mgUser+2, mgGroup, "#查看原图"))
		mgMustStop(t, result, err)
		if got := mgOutgoingImage(t, h.sender.last()); !bytes.Equal(got, original) {
			t.Fatal("multiplayer table origin bytes mismatch")
		}

		h2 := newMGHarness(t)
		h2.setRandSequence(identityDeckRand()...)
		large := mgNoisyPNG(320, 320)
		if len(large) <= pluginkit.MaxCardBytes {
			t.Fatalf("fixture png = %d", len(large))
		}
		h2.renderer.data = large
		h2.doSend(mgUser, "#多人21点")
		h2.doSend(mgUser+1, "#加入21点")
		h2.doSend(mgUser, "#开始21点")
		decoded, format := mgOutgoingImageFormat(t, h2.sender.last())
		if format != "jpeg" || len(decoded) > pluginkit.MaxCardBytes {
			t.Fatalf("multiplayer compressed format=%s size=%d", format, len(decoded))
		}
	})

	t.Run("text_fallbacks", func(t *testing.T) {
		cases := []struct {
			name string
			set  func(h *mgHarness, ctx *sdk.Context)
		}{
			{"use_picture_false", func(h *mgHarness, _ *sdk.Context) { mgSetBool(h.cfg, "use_picture", false) }},
			{"nil_renderer", func(_ *mgHarness, ctx *sdk.Context) { ctx.Render = nil }},
			{"render_error", func(h *mgHarness, _ *sdk.Context) {
				h.renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome { return sdk.RenderOutcome{Text: "offline"} }
			}},
			{"compress_failure", func(h *mgHarness, _ *sdk.Context) {
				garbage := append([]byte("not-png"), bytes.Repeat([]byte{0xAB}, pluginkit.MaxCardBytes+16)...)
				h.renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
					return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: garbage}}
				}
			}},
			{"template_missing", func(h *mgHarness, _ *sdk.Context) {
				saved := cardTemplates["bj_table"]
				cardTemplates["bj_table"] = nil
				h.t.Cleanup(func() { cardTemplates["bj_table"] = saved })
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				h := newMGHarness(t)
				seedTableForTest(t, h, blackjackTable{
					State: "playing", Epoch: 5, Turn: 0,
					Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
					Players: []bjTablePlayer{
						{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♦", "9")}, Status: "playing"},
						{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "8")}, Status: "playing"},
					},
					Deck: []card{bjCard("♠", "2")}, DeckPos: 0,
				})
				ctx := h.contextFor(mgUser, mgGroup, "#停牌", "阿甲", "")
				tc.set(h, ctx)
				h.sender.clear()
				result, err := h.dispatch(ctx)
				mgMustStop(t, result, err)
				out := h.sender.last()
				if outgoingHasImageForTest(out) {
					t.Fatalf("%s: fallback still sent image: %+v", tc.name, out.Message)
				}
				if !outgoingHasAtForTest(out, mgUser+1) {
					t.Fatalf("%s: fallback missing next-player mention: %+v", tc.name, out.Message)
				}
				text := outgoingTextForTest(out)
				table, _ := readTableForTest(t, h, mgGroup)
				mgMustContain(t, text, blackjackTableText(table))
				for _, want := range []string{"【多人21点 · 第 2 位回合】", "庄家：♣10 + [暗牌]", "1. 阿甲：♥10 + ♦9 = 19点 · 已停牌", "2. 阿乙：♠10 + ♣8 = 18点 · 操作中（当前操作）", "#叫牌", "#停牌"} {
					mgMustContain(t, text, want)
				}
				if strings.Contains(text, "[image]") {
					t.Fatalf("%s: text fallback contains image placeholder: %q", tc.name, text)
				}
			})
		}

		// Settlement fallback lists every player's final label and timeout note.
		h := newMGHarness(t)
		mgSetBool(h.cfg, "use_picture", false)
		table := blackjackTable{
			State: "finished", Revealed: true, TimeoutNote: "阿乙 操作超时已自动停牌",
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
			Players: []bjTablePlayer{
				{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♦", "9")}, Status: "stood", Result: "player_win"},
				{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "6")}, Status: "stood", Result: "dealer_win"},
				{UserID: mgUser + 2, Name: "阿丙", Cards: []card{bjCard("♠", "A"), bjCard("♥", "10")}, Status: "blackjack", Result: "blackjack"},
			},
		}
		text := blackjackTableText(table)
		for _, want := range []string{
			"【多人21点 · 全桌结算】", "庄家：♣10 + ♥7 = 17点",
			"1. 阿甲：♥10 + ♦9 = 19点 · 玩家胜",
			"2. 阿乙：♠10 + ♣6 = 16点 · 庄家胜",
			"3. 阿丙：♠A + ♥10 = 21点 · 黑杰克",
			"阿乙 操作超时已自动停牌", "#多人21点", "#21点战绩",
		} {
			mgMustContain(t, text, want)
		}
	})
}

func TestBlackjackTableTimeoutNotificationUsesIndependentBudget(t *testing.T) {
	h := newMGHarness(t)
	seedTableForTest(t, h, blackjackTable{
		State: "playing", Epoch: 5, Turn: 1,
		Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
		Players: []bjTablePlayer{
			{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♦", "9")}, Status: "stood"},
			{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "8")}, Status: "playing"},
		},
		Deck: []card{bjCard("♠", "2")}, DeckPos: 0, Deadline: h.now.Unix() - 1,
	})
	h.sender.failQueue = []error{errFake}
	injected := h.now
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	attempts := h.sender.attemptsSnapshot()
	if len(attempts) != 2 {
		t.Fatalf("send attempts = %d, want card + plain-text fallback", len(attempts))
	}
	if !attempts[0].hasImage || !attempts[0].hasDeadline {
		t.Fatalf("card attempt = %+v", attempts[0])
	}
	// Deadlines are derived from the injected clock, so the budget assertion is
	// deterministic and keeps its upper-body precision (10s -> 60s fails).
	if got := attempts[0].deadline.Sub(injected); got < scNotifyTimeout-time.Millisecond || got > scNotifyTimeout+time.Millisecond {
		t.Fatalf("card notify budget = %v, want %v +/-1ms", got, scNotifyTimeout)
	}
	if attempts[1].hasImage || !attempts[1].hasDeadline {
		t.Fatalf("fallback attempt = %+v", attempts[1])
	}
	if got := attempts[1].deadline.Sub(injected); got < tableFallbackTimeout-time.Millisecond || got > tableFallbackTimeout+time.Millisecond {
		t.Fatalf("fallback budget = %v, want %v +/-1ms", got, tableFallbackTimeout)
	}
	messages := h.sender.snapshot()
	if len(messages) != 1 || len(messages[0].Message) != 1 || messages[0].Message[0].Type != "text" {
		t.Fatalf("fallback messages = %+v, want one pure text message", messages)
	}
	mgMustContain(t, outgoingTextForTest(messages[0]), "【多人21点 · 全桌结算】")
	final, _ := readTableForTest(t, h, mgGroup)
	if final.State != "finished" || len(h.timers()) != 0 {
		t.Fatalf("state after fallback delivery = %+v timers=%+v", final, h.timers())
	}
	if stats := readBJStats(t, h, mgUser); stats.Wins != 1 {
		t.Fatalf("stats after fallback delivery p1 = %+v", stats)
	}
}

func TestBlackjackTableTaskCardImageFailureFallsBackToText(t *testing.T) {
	h := newMGHarness(t)
	seedTableForTest(t, h, blackjackTable{
		State: "playing", Epoch: 5, Turn: 1,
		Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
		Players: []bjTablePlayer{
			{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♦", "9")}, Status: "stood"},
			{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "8")}, Status: "playing"},
		},
		Deck: []card{bjCard("♠", "2")}, DeckPos: 0, Deadline: h.now.Unix() - 1,
	})
	h.sender.failQueue = []error{errFake}
	logs := captureMGSlog(t)
	h.sender.clear()
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	final, _ := readTableForTest(t, h, mgGroup)
	if final.State != "finished" || len(h.timers()) != 0 {
		t.Fatalf("table after image failure = %+v timers=%+v", final, h.timers())
	}
	messages := h.sender.snapshot()
	if len(messages) != 1 || len(messages[0].Message) != 1 || messages[0].Message[0].Type != "text" {
		t.Fatalf("table fallback messages = %+v, want one pure text message", messages)
	}
	text := outgoingTextForTest(messages[0])
	for _, want := range []string{"【多人21点 · 全桌结算】", "阿甲", "阿乙", "庄家", "阿乙 操作超时已自动停牌"} {
		mgMustContain(t, text, want)
	}
	logText := logs.String()
	mgMustContain(t, logText, "plugin=minigames")
	mgMustContain(t, logText, "stage=bj-table-timeout-notify")
	mgMustContain(t, logText, "kind=bj_table")
	if got := strings.Count(logText, "stage=bj-table-timeout-notify"); got != 1 {
		t.Fatalf("bj-table image-only failure warn count = %d, want 1 (%s)", got, logText)
	}
	for _, banned := range []string{"9001", "7001", "3001", "fake failure"} {
		if strings.Contains(logText, banned) {
			t.Fatalf("log leaked %q: %s", banned, logText)
		}
	}
}
