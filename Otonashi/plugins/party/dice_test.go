package party

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func setupDice(h *harness, users ...int64) {
	h.t.Helper()
	h.doSend(users[0], "#发起大话骰")
	for _, user := range users[1:] {
		h.doSend(user, "#加入大话骰")
	}
}

func (h *harness) doSend(user int64, text string) {
	h.t.Helper()
	result, err := h.send(user, testGroup, text)
	mustStop(h.t, result, err)
}

func (h *harness) doPrivate(user int64, text string) {
	h.t.Helper()
	result, err := h.send(user, 0, text)
	mustStop(h.t, result, err)
}

func TestDiceLobbyJoinLimitsAndBeginDelivery(t *testing.T) {
	h := newHarness(t)
	users := []int64{10001, 10002, 10003, 10004, 10005, 10006}
	names := []string{"阿甲", "阿乙", "阿丙", "阿丁", "阿戊", "阿己"}
	for index, user := range users {
		h.names[user] = names[index]
	}
	h.names[10007] = "阿庚"
	h.names[10008] = "阿辛"

	h.doSend(users[0], "#发起大话骰")
	mustContain(t, lastText(h.sender), "已创建大话骰大厅，你是 1 号玩家")

	// Begin with only one player is rejected.
	h.doSend(users[0], "#开始大话骰")
	mustContain(t, lastText(h.sender), "至少需要 2 位玩家才能开始，当前 1 人")

	// A non-member cannot begin.
	h.doSend(10008, "#开始大话骰")
	mustContain(t, lastText(h.sender), "只有已加入大厅的玩家可以开始")

	// Duplicate join is rejected without changing the roster.
	h.doSend(users[0], "#加入大话骰")
	mustContain(t, lastText(h.sender), "你已经在大话骰大厅里啦")

	for _, user := range users[1:] {
		h.doSend(user, "#加入大话骰")
		mustContain(t, lastText(h.sender), "你已加入大话骰大厅")
	}
	// Seventh player exceeds the 6-player cap.
	h.doSend(10007, "#加入大话骰")
	mustContain(t, lastText(h.sender), "大话骰最多 6 位玩家，本局已满")

	game := h.decodeDice()
	if game.State != "lobby" || len(game.Players) != 6 || game.Host != users[0] {
		t.Fatalf("lobby state = %+v", game)
	}
	for index, player := range game.Players {
		if player.UserID != users[index] || player.Name != names[index] {
			t.Fatalf("player %d = %+v", index, player)
		}
	}

	// Starting the game distributes five dice per player privately and writes
	// the private lookup indexes.
	h.sender.clear()
	h.doSend(users[2], "#开始大话骰")
	game = h.decodeDice()
	if game.State != "playing" || game.Turn != 0 || game.LastBid != nil || game.PureOnes {
		t.Fatalf("started game = %+v", game)
	}
	for index, player := range game.Players {
		for _, face := range player.Dice {
			if face < 1 || face > 6 {
				t.Fatalf("player %d rolled invalid face %d", index, face)
			}
		}
		raw := h.store.raw(userKey("dice", testAccount, player.UserID))
		if raw == nil {
			t.Fatalf("missing private dice index for player %d", index)
		}
		var idx diceUserIndex
		if err := json.Unmarshal(raw, &idx); err != nil || idx.Group != testGroup || idx.RoundID != game.RoundID || idx.Dice != player.Dice {
			t.Fatalf("dice index for player %d = %+v, err=%v", index, idx, err)
		}
	}
	outgoing := h.sender.snapshot()
	privateCount := 0
	groupCount := 0
	seenPrivate := map[int64]bool{}
	for _, item := range outgoing {
		text := messageText(item)
		switch item.MessageType {
		case "private":
			privateCount++
			seenPrivate[item.UserID] = true
			mustContain(t, text, "你的 5 颗骰子")
			mustContain(t, text, "#看骰子")
		case "group":
			groupCount++
			mustContain(t, text, "【大话骰】开局！共 6 位玩家")
			for _, name := range names {
				mustContain(t, text, name)
			}
			mustNotContain(t, text, "私聊投递失败")
		default:
			t.Fatalf("unexpected message type %q", item.MessageType)
		}
	}
	if privateCount != 6 || groupCount != 1 {
		t.Fatalf("begin messages: private=%d group=%d, want 6/1", privateCount, groupCount)
	}
	for _, user := range users {
		if !seenPrivate[user] {
			t.Fatalf("player %d did not receive a private hand", user)
		}
	}
	if len(h.timers()) != 0 {
		t.Fatalf("dice game registered timers: %+v", h.timers())
	}

	// Creating a lobby while a game is active reports the current host/status.
	h.doSend(10008, "#发起大话骰")
	mustContain(t, lastText(h.sender), "阿甲 正在主持大话骰（对局中，6 人）")

	// Starting again while playing is rejected.
	h.doSend(users[0], "#开始大话骰")
	mustContain(t, lastText(h.sender), "大话骰已经开始了")

	// Rule card text mentions both flight and pure ordering.
	h.doSend(users[0], "#大话骰规则")
	rules := lastText(h.sender)
	for _, want := range []string{"2<3<4<5<6<1", "1<2<3<4<5<6", "#叫 3个4", "不能再退回“飞”", "#看骰子"} {
		mustContain(t, rules, want)
	}
}

func TestDicePrivateLookAndDeliveryFailure(t *testing.T) {
	h := newHarness(t)
	h.names[10001] = "阿甲"
	h.names[10002] = "阿乙"
	h.sender.failPrivate = true
	setupDice(h, 10001, 10002)
	h.sender.clear()
	h.doSend(10001, "#开始大话骰")
	roster := lastText(h.sender)
	mustContain(t, roster, "私聊投递失败的玩家（阿甲、阿乙）请私聊我发送 #看骰子 查看本局点数")
	// Only the group roster succeeded.
	if count := h.sender.count(); count != 1 {
		t.Fatalf("messages with failing private = %d, want 1", count)
	}
	game := h.decodeDice()

	// Private lookup still works even though push delivery failed.
	h.sender.failPrivate = false
	h.doPrivate(10001, "#看骰子")
	text := lastText(h.sender)
	mustContain(t, text, "【大话骰】你的 5 颗骰子：")
	mustContain(t, text, diceString(game.Players[0].Dice))
	mustContain(t, text, "当前为第 1 号玩家")
	last := h.sender.last()
	if last.MessageType != "private" || last.UserID != 10001 {
		t.Fatalf("look reply target = %+v", last)
	}

	// The command is rejected in group chats.
	h.doSend(10001, "#看骰子")
	mustContain(t, lastText(h.sender), "为防泄密，请私聊我发送该指令查看。")

	// A player outside the game has no hand to show.
	h.doPrivate(10003, "#看骰子")
	mustContain(t, lastText(h.sender), "你当前没有参与进行中的大话骰对局。")

	// A stale index pointing at a different round is cleaned up.
	staleRaw, _ := json.Marshal(diceUserIndex{Account: testAccount, Group: testGroup, RoundID: "stale-round-id", Dice: [5]int{1, 2, 3, 4, 5}})
	if err := h.store.Set(context.Background(), userKey("dice", testAccount, 10002), staleRaw, diceUserIndexTTL); err != nil {
		t.Fatal(err)
	}
	h.doPrivate(10002, "#看骰子")
	mustContain(t, lastText(h.sender), "你当前没有参与进行中的大话骰对局。")
	if h.store.raw(userKey("dice", testAccount, 10002)) != nil {
		t.Fatal("stale dice index was not deleted")
	}
	// A corrupt index produces the explicit stale-record message.
	if err := h.store.Set(context.Background(), userKey("dice", testAccount, 10002), []byte("{bad"), diceUserIndexTTL); err != nil {
		t.Fatal(err)
	}
	h.doPrivate(10002, "#看骰子")
	mustContain(t, lastText(h.sender), "这条手骰记录已失效，请重新参与一局。")

	// Aborting clears every private index; later lookups report no active game.
	h.doSend(10001, "#结束大话骰")
	for _, user := range []int64{10001, 10002} {
		if h.store.raw(userKey("dice", testAccount, user)) != nil {
			t.Fatalf("player %d index survived abort", user)
		}
	}
	h.doPrivate(10001, "#看骰子")
	mustContain(t, lastText(h.sender), "你当前没有参与进行中的大话骰对局。")
}

func TestDiceBidRulesBoundaries(t *testing.T) {
	h := newHarness(t)
	h.names[10001] = "阿甲"
	h.names[10002] = "阿乙"
	setupDice(h, 10001, 10002)
	h.doSend(10001, "#开始大话骰")
	initialEpoch := h.decodeDice().Epoch

	// Non-turn bid is rejected.
	h.doSend(10002, "#叫 2个3")
	mustContain(t, lastText(h.sender), "还没轮到你，当前轮到 阿甲 叫骰。")

	// Out-of-range counts are rejected.
	h.doSend(10001, "#叫 1个3")
	mustContain(t, lastText(h.sender), "叫骰数量需在 2 到 10 个之间。")
	h.doSend(10001, "#叫 11个3")
	mustContain(t, lastText(h.sender), "叫骰数量需在 2 到 10 个之间。")
	if h.decodeDice().LastBid != nil {
		t.Fatal("invalid bids changed state")
	}

	// First bid: 2个3 flight.
	h.sender.clear()
	h.doSend(10001, "#叫 2个3")
	mustContain(t, lastText(h.sender), "已叫骰：2 个 3（飞）")
	mustContain(t, lastText(h.sender), "飞（1 点可当万能）")
	mustContain(t, lastText(h.sender), "@10002")
	game := h.decodeDice()
	if game.LastBid == nil || game.LastBid.Count != 2 || game.LastBid.Face != 3 || game.LastBid.Pure || game.PureOnes || game.Turn != 1 || game.Epoch != initialEpoch+1 {
		t.Fatalf("after first bid = %+v last=%+v", game, game.LastBid)
	}

	// Calling player cannot bid twice in a row.
	h.doSend(10001, "#叫 3个4")
	mustContain(t, lastText(h.sender), "还没轮到你")

	// Equal or lower score is rejected: 2个3飞 = 14.
	for _, text := range []string{"#叫 2个3飞", "#叫 2个2飞", "#叫 2个3"} {
		h.doSend(10002, text)
		mustContain(t, lastText(h.sender), "叫骰必须比上一手更大")
	}
	// 1 may not be called with explicit 飞.
	h.doSend(10002, "#叫 2个1飞")
	mustContain(t, lastText(h.sender), "不能再喊飞")

	// Higher same-count face in flight order: 2个4飞 = 15 > 14.
	h.doSend(10002, "#叫 2个4飞")
	game = h.decodeDice()
	if game.LastBid == nil || game.LastBid.Face != 4 || game.LastBid.Pure || game.Turn != 0 {
		t.Fatalf("after 2个4飞 = %+v", game.LastBid)
	}

	// Larger count is always greater: 3个2飞 = 19 > 15.
	h.doSend(10001, "#叫 3个2飞")
	game = h.decodeDice()
	if game.LastBid == nil || game.LastBid.Count != 3 || game.LastBid.Face != 2 || game.LastBid.Pure {
		t.Fatalf("after 3个2飞 = %+v", game.LastBid)
	}

	// Switching to 斋 locks pure mode: 3个4斋 = 22 > 19.
	h.doSend(10002, "#叫 3个4斋")
	game = h.decodeDice()
	if game.LastBid == nil || !game.LastBid.Pure || !game.PureOnes || game.LastBid.Face != 4 || game.Turn != 0 {
		t.Fatalf("after 3个4斋 = %+v pureOnes=%v", game.LastBid, game.PureOnes)
	}
	mustContain(t, lastText(h.sender), "斋（1 点只算 1 点，已锁定不可退回飞）")

	// Once locked, 飞 is forbidden even with a larger count.
	h.doSend(10001, "#叫 4个5飞")
	mustContain(t, lastText(h.sender), "本局已锁定斋模式（或叫了 1 点），不能再喊飞。")
	h.doSend(10001, "#叫 4个5")
	// No mode in pure mode still stays pure (newPure = PureOnes), 4个5 = 29 > 22.
	game = h.decodeDice()
	if game.LastBid == nil || game.LastBid.Count != 4 || game.LastBid.Face != 5 || !game.LastBid.Pure || game.LastBid.Player != 10001 {
		t.Fatalf("after 4个5 = %+v", game.LastBid)
	}
	// Undo that state transition by sending another valid pure bid from B:
	// 4个6斋 = 30 > 29.
	h.doSend(10002, "#叫 4个6斋")
	game = h.decodeDice()
	if game.LastBid == nil || game.LastBid.Count != 4 || game.LastBid.Face != 6 || !game.LastBid.Pure || game.Turn != 0 {
		t.Fatalf("after 4个6斋 = %+v", game.LastBid)
	}

	// Pure order is 1<2<3<4<5<6: from 4个6斋(30) only more dice fit the cap of 10.
	h.doSend(10001, "#叫 5个1斋")
	game = h.decodeDice()
	if game.LastBid == nil || game.LastBid.Count != 5 || game.LastBid.Face != 1 || !game.LastBid.Pure || !game.PureOnes || game.Turn != 1 {
		t.Fatalf("after 5个1斋 = %+v", game.LastBid)
	}
	h.doSend(10002, "#叫 5个2斋")
	h.doSend(10001, "#叫 5个1斋")
	mustContain(t, lastText(h.sender), "叫骰必须比上一手更大")
	h.doSend(10001, "#叫 5个3斋")
	h.doSend(10002, "#叫 5个3飞")
	mustContain(t, lastText(h.sender), "不能再喊飞")

	// faceOrder unit checks for both modes.
	if faceOrder(1, false) != 6 || faceOrder(6, false) != 5 || faceOrder(2, false) != 1 {
		t.Fatalf("flight faceOrder mismatch: 1=%d 2=%d 6=%d", faceOrder(1, false), faceOrder(2, false), faceOrder(6, false))
	}
	if faceOrder(1, true) != 1 || faceOrder(6, true) != 6 || faceOrder(2, true) != 2 {
		t.Fatal("pure faceOrder must be 1..6")
	}
}

func TestDiceCallingOneLocksPureWithoutMode(t *testing.T) {
	h := newHarness(t)
	h.names[10001] = "阿甲"
	h.names[10002] = "阿乙"
	setupDice(h, 10001, 10002)
	h.doSend(10001, "#开始大话骰")
	// Calling 1 without an explicit mode still locks pure.
	h.doSend(10001, "#叫 3个1")
	game := h.decodeDice()
	if game.LastBid == nil || game.LastBid.Face != 1 || !game.LastBid.Pure || !game.PureOnes {
		t.Fatalf("calling 1 must lock pure: %+v pureOnes=%v", game.LastBid, game.PureOnes)
	}
	h.doSend(10002, "#叫 3个2飞")
	mustContain(t, lastText(h.sender), "不能再喊飞")
}

func TestDiceHitsFlightAndPure(t *testing.T) {
	game := diceGame{Players: []dicePlayer{
		{UserID: 1, Dice: [5]int{1, 2, 3, 4, 5}},
		{UserID: 2, Dice: [5]int{1, 1, 6, 6, 6}},
	}}
	if hits, wild := diceHits(game, diceBid{Count: 3, Face: 6, Pure: false}); hits != 6 || wild != 3 {
		t.Fatalf("flight hits for 6 = %d wild=%d, want 6/3", hits, wild)
	}
	if hits, _ := diceHits(game, diceBid{Count: 3, Face: 6, Pure: true}); hits != 3 {
		t.Fatalf("pure hits for 6 = %d, want 3", hits)
	}
	if hits, _ := diceHits(game, diceBid{Count: 3, Face: 1, Pure: true}); hits != 3 {
		t.Fatalf("pure hits for 1 = %d, want 3", hits)
	}
	if hits, _ := diceHits(game, diceBid{Count: 3, Face: 3, Pure: true}); hits != 1 {
		t.Fatalf("pure hits for 3 = %d, want 1", hits)
	}
}

func TestDiceOpenOutcomesAndCards(t *testing.T) {
	t.Run("bidder_wins_with_text_fallback", func(t *testing.T) {
		h := newHarness(t)
		h.names[10001] = "阿甲"
		h.names[10002] = "阿乙"
		setupDice(h, 10001, 10002)
		// A: 2,2,3,4,5 ; B: 2,1,6,6,6
		h.setRandSequence(1, 1, 2, 3, 4, 1, 0, 5, 5, 5)
		h.doSend(10001, "#开始大话骰")
		h.doSend(10001, "#叫 2个2")
		h.doSend(10001, "#开蛊")
		mustContain(t, lastText(h.sender), "刚刚叫骰的人不能自己开蛊哦")

		h.sender.clear()
		h.doSend(10002, "#开蛊")
		text := lastText(h.sender)
		mustContain(t, text, "【大话骰 · 结算】")
		mustContain(t, text, "最后叫骰：2 个 2（飞）")
		mustContain(t, text, "命中 4 颗（需 ≥ 2 颗）· 叫骰方胜")
		mustContain(t, text, "胜者：阿甲")
		mustContain(t, text, "阿甲（叫骰方）：骰面 2 · 2 · 3 · 4 · 5 · 胜")
		mustContain(t, text, "阿乙：骰面 2 · 1 · 6 · 6 · 6 · 负")
		game := h.decodeDice()
		if game.State != "finished" {
			t.Fatalf("state = %q, want finished", game.State)
		}
		if h.store.raw(userKey("dice", testAccount, 10001)) != nil || h.store.raw(userKey("dice", testAccount, 10002)) != nil {
			t.Fatal("finished game left private indexes behind")
		}
	})

	t.Run("opener_wins_with_card", func(t *testing.T) {
		h := newHarness(t)
		h.names[10001] = "阿甲"
		h.names[10002] = "阿乙"
		renderer := h.installRenderer()
		setupDice(h, 10001, 10002)
		h.setRandSequence(1, 1, 2, 3, 4, 1, 0, 5, 5, 5)
		h.doSend(10001, "#开始大话骰")
		h.doSend(10001, "#叫 5个6")
		h.sender.clear()
		h.doSend(10002, "#开蛊")

		requests := renderer.snapshot()
		if len(requests) != 1 {
			t.Fatalf("render requests = %d, want 1", len(requests))
		}
		request := requests[0]
		if request.Options.Width != 760 || request.Options.Height != 360 || request.Options.DeviceScaleFactor != 2 ||
			request.Options.CaptureSelector != ".card" || !request.Options.OmitBackground {
			t.Fatalf("dice card options = %+v", request.Options)
		}
		mustContain(t, request.HTML, "大话骰 · 结算")
		mustContain(t, request.HTML, "开蛊方胜")
		mustContain(t, request.HTML, "胜者：阿乙")
		mustContain(t, request.HTML, "命中 4 颗（需 ≥ 5）")
		mustContain(t, request.HTML, "阿甲")
		mustContain(t, request.HTML, "阿乙")
		mustContain(t, request.HTML, `class="die one"`)
		if strings.Contains(request.HTML, `style="`) || strings.Contains(request.HTML, "http://") {
			t.Fatal("dice card has inline style or external URL")
		}
		out := h.sender.last()
		if len(out.Message) != 1 || out.Message[0].Type != "image" {
			t.Fatalf("dice result reply = %+v", out.Message)
		}
		mustNotContain(t, lastText(h.sender), "【大话骰 · 结算】")

		// Direct fallback formatting for an opener win marks the non-bidder as winner.
		game := h.decodeDice()
		fallback := diceResultText(game, diceBid{Player: 10001, Count: 5, Face: 6, Pure: false}, 4, false, "开蛊方胜", "阿乙")
		mustContain(t, fallback, "开蛊方胜")
		mustContain(t, fallback, "阿乙：骰面 2 · 1 · 6 · 6 · 6 · 胜")
	})

	t.Run("pure_mode_counts_exact_face", func(t *testing.T) {
		h := newHarness(t)
		h.names[10001] = "阿甲"
		h.names[10002] = "阿乙"
		setupDice(h, 10001, 10002)
		h.setRandSequence(1, 1, 2, 3, 4, 1, 0, 5, 5, 5)
		h.doSend(10001, "#开始大话骰")
		h.doSend(10001, "#叫 4个1斋")
		h.sender.clear()
		h.doSend(10002, "#开蛊")
		text := lastText(h.sender)
		mustContain(t, text, "最后叫骰：4 个 1（斋）")
		mustContain(t, text, "命中 1 颗（需 ≥ 4 颗）· 开蛊方胜")
		mustContain(t, text, "胜者：阿乙")
	})
}

func TestDiceAbortPermissionsAndNewLobby(t *testing.T) {
	h := newHarness(t)
	h.names[10001] = "阿甲"
	h.names[10002] = "阿乙"
	h.names[10003] = "阿丙"
	setupDice(h, 10001, 10002)
	oldRound := h.decodeDice().RoundID

	// Ordinary members cannot abort.
	h.doSend(10002, "#结束大话骰")
	mustContain(t, lastText(h.sender), "只有发起者或管理员可以结束大话骰")
	if h.decodeDice().State != "lobby" {
		t.Fatal("unauthorised abort changed state")
	}

	// Admin privilege (not host) can abort.
	h.perms = sdk.Permissions{IsAdmin: true}
	h.doSend(10003, "#结束大话骰")
	h.perms = sdk.Permissions{}
	mustContain(t, lastText(h.sender), "已结束本局大话骰")
	if h.decodeDice().State != "finished" {
		t.Fatal("admin abort did not finish the game")
	}
	h.doSend(10001, "#结束大话骰")
	mustContain(t, lastText(h.sender), "当前没有进行中的大话骰对局。")

	// A finished game does not block a brand new lobby with a new round id.
	h.doSend(10001, "#发起大话骰")
	game := h.decodeDice()
	if game.State != "lobby" || game.RoundID == oldRound || len(game.Players) != 1 {
		t.Fatalf("new lobby = %+v (old round %s)", game, oldRound)
	}
	// Group-only guard for all dice commands.
	h.doPrivate(10001, "#发起大话骰")
	mustContain(t, lastText(h.sender), "请到群里发送对应命令和大家一起游玩。")
}

func TestDiceConcurrentJoinCAS(t *testing.T) {
	h := newHarness(t)
	h.names[10001] = "阿甲"
	h.doSend(10001, "#发起大话骰")
	joiners := []int64{10002, 10003, 10004, 10005, 10006}
	for index, user := range joiners {
		h.names[user] = "玩家" + string(rune('乙'+index))
	}
	var wg sync.WaitGroup
	errs := make([]error, len(joiners))
	for index, user := range joiners {
		wg.Add(1)
		go func(index int, user int64) {
			defer wg.Done()
			ctx := h.context(user, testGroup, "#加入大话骰")
			_, err := h.run(ctx)
			errs[index] = err
		}(index, user)
	}
	wg.Wait()
	for index, err := range errs {
		if err != nil {
			t.Fatalf("joiner %d error: %v", index, err)
		}
	}
	game := h.decodeDice()
	if game.State != "lobby" || len(game.Players) != 6 {
		t.Fatalf("concurrent joins produced %d players: %+v", len(game.Players), game)
	}
	seen := map[int64]bool{}
	for _, player := range game.Players {
		if seen[player.UserID] {
			t.Fatalf("duplicate player %d after concurrent join", player.UserID)
		}
		seen[player.UserID] = true
	}
	for _, user := range joiners {
		if !seen[user] {
			t.Fatalf("concurrent joiner %d missing", user)
		}
	}
	joined := 0
	for _, text := range allTexts(h.sender) {
		if strings.Contains(text, "你已加入大话骰大厅") {
			joined++
		}
	}
	if joined != len(joiners) {
		t.Fatalf("join confirmations = %d, want %d", joined, len(joiners))
	}
}
