package minigames

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func bjCard(suit, rank string) card { return card{Suit: suit, Rank: rank} }

func seedBJGame(t *testing.T, h *mgHarness, scope string, user int64, game blackjackGame) {
	t.Helper()
	if game.RoundID == "" {
		game.RoundID = "bj-round-0001"
	}
	game.Account = mgAccount
	game.Scope = scope
	game.UserID = user
	if game.State == "" {
		game.State = "playing"
	}
	if game.Epoch == 0 {
		game.Epoch = 1
	}
	if len(game.Deck) == 0 {
		game.Deck = []card{bjCard("♠", "2")}
	}
	if game.DeckPos < 0 || game.DeckPos > len(game.Deck) {
		game.DeckPos = 0
	}
	h.putJSON(bjGameKey(mgAccount, scope, user), game, bjGameTTL)
}

func readBJGame(t *testing.T, h *mgHarness, scope string, user int64) blackjackGame {
	t.Helper()
	var game blackjackGame
	if !h.getJSON(bjGameKey(mgAccount, scope, user), &game) {
		t.Fatalf("missing blackjack game at %s", bjGameKey(mgAccount, scope, user))
	}
	return game
}

func readBJStats(t *testing.T, h *mgHarness, user int64) blackjackStats {
	t.Helper()
	var stats blackjackStats
	h.getJSON(bjStatsKey(mgAccount, user), &stats)
	return stats
}

type mgHighArbiter struct{}

func (mgHighArbiter) ClaimsText(string) bool           { return true }
func (mgHighArbiter) ClaimsLiteral(string) bool        { return true }
func (mgHighArbiter) ClaimsHigherPriority(string) bool { return true }

func TestMinigamesDescriptorConfigAndOptions(t *testing.T) {
	p := New()
	descriptor := p.Descriptor()
	if descriptor.ID != "minigames" || descriptor.Priority != 44 {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	caps := map[sdk.Capability]bool{}
	for _, capability := range descriptor.Capabilities {
		caps[capability] = true
	}
	if len(descriptor.Capabilities) != 3 || !caps[sdk.CapabilityMessages] || !caps[sdk.CapabilityRender] || !caps[sdk.CapabilityStorage] {
		t.Fatalf("capabilities = %v, want messages/render/storage", descriptor.Capabilities)
	}
	schema := p.(sdk.ConfigSchemaProvider).ConfigSchema()
	if err := schema.Validate(); err != nil {
		t.Fatalf("schema.Validate: %v", err)
	}
	want := []struct{ key, title string }{
		{"enabled", "启用"}, {"use_picture", "图片卡片"}, {"rps_enabled", "猜拳开关"},
		{"memory_enabled", "记忆练习开关"}, {"blackjack_enabled", "21点开关"}, {"seecolor_enabled", "找色差开关"},
	}
	if len(schema.Fields) != len(want) {
		t.Fatalf("schema fields = %d, want %d", len(schema.Fields), len(want))
	}
	for index, field := range schema.Fields {
		if field.Key != want[index].key || field.Title != want[index].title || field.Kind != sdk.ConfigFieldBool || field.Default != true || field.Description == "" {
			t.Fatalf("schema field %d = %+v, want %+v bool default true", index, field, want[index])
		}
	}
	pl := NewWithOptions(Options{}).(plugin)
	if pl.now == nil || pl.loc == nil || pl.backgroundOrigin != nil || pl.randFn != nil {
		t.Fatalf("zero options plugin = %+v", pl)
	}
}

func TestRegisterRulesTimerAndOriginArbitration(t *testing.T) {
	h := newMGHarness(t)
	wantRules := map[string]bool{
		"minigames.play": true, "minigames.blackjack": true,
		"minigames.seecolor": true, "minigames.origin": true,
	}
	handlers := map[string]sdk.HandlerFunc{}
	ids := []string{}
	for _, item := range h.router.rules {
		if !wantRules[item.rule.ID] {
			t.Fatalf("unexpected rule %q", item.rule.ID)
		}
		ids = append(ids, item.rule.ID)
		handlers[item.rule.ID] = item.handler
		if item.rule.Event != "message" || item.rule.Permission != sdk.PermissionAll || item.rule.Description == "" {
			t.Fatalf("rule %s = %+v", item.rule.ID, item.rule)
		}
	}
	if len(handlers) != len(wantRules) {
		t.Fatalf("rules = %v", ids)
	}
	task, ok := h.router.tasks["minigames.timers"]
	if !ok || task.task.Every != 5*time.Second || len(h.router.tasks) != 1 {
		t.Fatalf("task = %+v, tasks=%d", task.task, len(h.router.tasks))
	}
	for _, sample := range []struct {
		text string
		rule string
	}{
		{"#小游戏帮助", "minigames.play"},
		{"#猜拳", "minigames.play"},
		{"#练习记忆力", "minigames.play"},
		{"#记忆提问", "minigames.play"},
		{"#我猜 123", "minigames.play"},
		{"#结束小游戏", "minigames.play"},
		{"#21点", "minigames.blackjack"},
		{"#发起21点", "minigames.blackjack"},
		{"#多人21点", "minigames.blackjack"},
		{"#开桌21点", "minigames.blackjack"},
		{"#加入21点", "minigames.blackjack"},
		{"#开始21点", "minigames.blackjack"},
		{"#结束多人21点", "minigames.blackjack"},
		{"#叫牌", "minigames.blackjack"},
		{"#停牌", "minigames.blackjack"},
		{"#结束21点", "minigames.blackjack"},
		{"#21点战绩", "minigames.blackjack"},
		{"#给我点颜色看看", "minigames.seecolor"},
		{"#给我点颜色", "minigames.seecolor"},
		{"#找色差", "minigames.seecolor"},
		{"#块 12", "minigames.seecolor"},
		{"#结束找色", "minigames.seecolor"},
		{"#色榜", "minigames.seecolor"},
		{"#查看原图", "minigames.origin"},
	} {
		matched := ""
		for _, item := range h.router.rules {
			if item.pattern.MatchString(sample.text) {
				matched = item.rule.ID
				break
			}
		}
		if matched != sample.rule {
			t.Fatalf("%q matched %q, want %q", sample.text, matched, sample.rule)
		}
	}

	// Origin skips ClaimsHigherPriority and answers guidance when enabled + provider.
	h.bgEnabled = true
	originCtx := h.context(mgUser, mgGroup, "#查看原图")
	originCtx.Commands = mgHighArbiter{}
	h.sender.clear()
	result, err := handlers["minigames.origin"](context.Background(), originCtx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("origin = %v, %v", result, err)
	}
	if got := mgOutgoingText(h.sender.last()); !strings.Contains(got, pluginkit.OriginNoReplyText) {
		t.Fatalf("origin guidance = %q", got)
	}
	// Daily-style handlers yield to higher priority claims.
	for _, cmd := range []string{"#21点", "#给我点颜色看看", "#猜拳"} {
		ctx := h.context(mgUser, mgGroup, cmd)
		ctx.Commands = mgHighArbiter{}
		h.sender.clear()
		r, err := h.dispatch(ctx)
		if err != nil || r != sdk.Next || len(h.sender.snapshot()) != 0 {
			t.Fatalf("%s with high priority = %v, %v msgs=%d", cmd, r, err, len(h.sender.snapshot()))
		}
	}

	// Plain New() has no background provider; origin yields silently.
	plain := New().(plugin)
	plainRouter := newMGRouter()
	if err := plain.Register(plainRouter); err != nil {
		t.Fatal(err)
	}
	plainSender := &mgSender{}
	plainCtx := &sdk.Context{
		Event:   &sdk.Event{SelfID: mgAccount, GroupID: mgGroup, UserID: mgUser, Message: []sdk.Segment{sdk.Text("#查看原图")}},
		Sender:  plainSender,
		Runtime: sdk.RuntimeContext{AccountID: mgAccount, GroupID: mgGroup},
		Config:  mgConfigView(mgFullConfig()),
	}
	var originHandler sdk.HandlerFunc
	for _, item := range plainRouter.rules {
		if item.rule.ID == "minigames.origin" {
			originHandler = item.handler
		}
	}
	r, err := originHandler(context.Background(), plainCtx)
	if err != nil || r != sdk.Next || len(plainSender.snapshot()) != 0 {
		t.Fatalf("plain origin = %v, %v", r, err)
	}

	// Nil Session is safe for the legacy Session games.
	legacy := plugin{now: func() time.Time { return time.Unix(1, 0) }}
	sessionless := &sdk.Context{
		Event:  &sdk.Event{UserID: 1, Message: []sdk.Segment{sdk.Text("#猜拳")}},
		Sender: &mgSender{},
	}
	if r, err := legacy.start(context.Background(), sessionless); err != nil || r != sdk.Next {
		t.Fatalf("sessionless start = %v, %v", r, err)
	}
	if r, err := legacy.continueGame(game{})(context.Background(), sessionless); err != nil || r != sdk.Next {
		t.Fatalf("sessionless continue = %v, %v", r, err)
	}
	// Per-game switches silence only their own game; total switch silences all.
	h2 := newMGHarness(t)
	mgSetBool(h2.cfg, "rps_enabled", false)
	if r, err := h2.send(mgUser, "#猜拳"); err != nil || r != sdk.Next || len(h2.sender.snapshot()) != 0 {
		t.Fatalf("rps disabled = %v, %v", r, err)
	}
	mgSetBool(h2.cfg, "memory_enabled", false)
	if r, err := h2.send(mgUser, "#练习记忆力"); err != nil || r != sdk.Next || len(h2.sender.snapshot()) != 0 {
		t.Fatalf("memory disabled = %v, %v", r, err)
	}
	mgSetBool(h2.cfg, "enabled", false)
	if r, err := h2.send(mgUser, "#小游戏帮助"); err != nil || r != sdk.Next || len(h2.sender.snapshot()) != 0 {
		t.Fatalf("master disabled = %v, %v", r, err)
	}
}

func TestBlackjackDeckAndScoring(t *testing.T) {
	seed := 0
	deck := newDeck(func(n int) int {
		seed++
		return (seed*7 + 3) % n
	})
	if len(deck) != 52 {
		t.Fatalf("deck = %d cards, want 52", len(deck))
	}
	suits := map[string]int{}
	seen := map[string]bool{}
	for _, c := range deck {
		suits[c.Suit]++
		key := c.Suit + c.Rank
		if seen[key] {
			t.Fatalf("duplicate card %s", key)
		}
		seen[key] = true
	}
	for _, suit := range []string{"♠", "♥", "♣", "♦"} {
		if suits[suit] != 13 {
			t.Fatalf("suit %s count = %d, want 13", suit, suits[suit])
		}
	}
	if len(suits) != 4 {
		t.Fatalf("suits = %v", suits)
	}

	values := []struct {
		name  string
		cards []card
		score int
		soft  bool
	}{
		{"ace_ten_natural", []card{bjCard("♠", "A"), bjCard("♥", "10")}, 21, true},
		{"two_aces_nine", []card{bjCard("♠", "A"), bjCard("♥", "A"), bjCard("♦", "9")}, 21, true},
		{"two_aces_nine_nine", []card{bjCard("♠", "A"), bjCard("♥", "A"), bjCard("♦", "9"), bjCard("♣", "9")}, 20, false},
		{"faces", []card{bjCard("♠", "J"), bjCard("♥", "Q"), bjCard("♦", "K")}, 30, false},
		{"ace_five", []card{bjCard("♠", "A"), bjCard("♥", "5")}, 16, true},
		{"ace_five_ten", []card{bjCard("♠", "A"), bjCard("♥", "5"), bjCard("♦", "10")}, 16, false},
		{"bust", []card{bjCard("♠", "10"), bjCard("♥", "9"), bjCard("♦", "5")}, 24, false},
	}
	for _, tc := range values {
		score, soft := handValue(tc.cards)
		if score != tc.score || soft != tc.soft {
			t.Fatalf("%s: handValue = %d soft=%v, want %d/%v", tc.name, score, soft, tc.score, tc.soft)
		}
	}
	if !isNatural([]card{bjCard("♠", "A"), bjCard("♥", "K")}) {
		t.Fatal("ace+king should be natural")
	}
	if isNatural([]card{bjCard("♠", "7"), bjCard("♥", "7"), bjCard("♦", "7")}) {
		t.Fatal("three-card 21 must not be natural")
	}

	res := dealBlackjack(plugin{now: time.Now}, 1, "g:2", 3, []card{
		bjCard("♠", "A"), bjCard("♥", "10"), bjCard("♣", "9"), bjCard("♦", "8"),
	}, 2)
	if res.State != "finished" || res.Result != "blackjack" || !res.Revealed || res.Epoch != 3 {
		t.Fatalf("natural deal = %+v", res)
	}
	push := dealBlackjack(plugin{now: time.Now}, 1, "g:2", 3, []card{
		bjCard("♠", "A"), bjCard("♥", "10"), bjCard("♣", "A"), bjCard("♦", "Q"),
	}, 1)
	if push.State != "finished" || push.Result != "push" || !push.Revealed {
		t.Fatalf("both natural = %+v", push)
	}
	playing := dealBlackjack(plugin{now: time.Now}, 1, "g:2", 3, []card{
		bjCard("♠", "10"), bjCard("♥", "7"), bjCard("♣", "10"), bjCard("♦", "7"),
	}, 1)
	if playing.State != "playing" || playing.Result != "" || playing.Revealed || len(playing.Player) != 2 || len(playing.Dealer) != 2 {
		t.Fatalf("playing deal = %+v", playing)
	}

	dealer := blackjackGame{
		Player: []card{bjCard("♠", "10"), bjCard("♥", "7")},
		Dealer: []card{bjCard("♣", "10"), bjCard("♥", "6")},
		Deck:   []card{bjCard("♠", "2"), bjCard("♦", "9")},
	}
	dealerPlay(&dealer)
	if !dealer.Revealed || len(dealer.Dealer) != 3 || dealer.DeckPos != 1 {
		t.Fatalf("dealerPlay draw = %+v", dealer)
	}
	if score, _ := handValue(dealer.Dealer); score != 18 {
		t.Fatalf("dealer score = %d, want 18", score)
	}
	stand17 := blackjackGame{
		Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
		Deck:   []card{bjCard("♠", "2")},
	}
	dealerPlay(&stand17)
	if len(stand17.Dealer) != 2 || stand17.DeckPos != 0 {
		t.Fatalf("dealer 17 stood unexpectedly: %+v", stand17)
	}
	soft17 := blackjackGame{
		Dealer: []card{bjCard("♣", "A"), bjCard("♥", "6")},
		Deck:   []card{bjCard("♠", "2")},
	}
	dealerPlay(&soft17)
	if len(soft17.Dealer) != 2 {
		t.Fatalf("dealer soft 17 should stand per >=17 rule: %+v", soft17)
	}

	stats := blackjackStats{}
	applyBlackjackResult(&stats, blackjackGame{Result: "blackjack", Player: []card{bjCard("♠", "A"), bjCard("♥", "K")}})
	applyBlackjackResult(&stats, blackjackGame{Result: "five_dragon", Player: make([]card, 5)})
	applyBlackjackResult(&stats, blackjackGame{Result: "push", Player: []card{bjCard("♠", "A"), bjCard("♥", "K")}})
	applyBlackjackResult(&stats, blackjackGame{Result: "dealer_win", Player: []card{bjCard("♠", "10"), bjCard("♥", "9")}})
	applyBlackjackResult(&stats, blackjackGame{Result: "player_win", Player: []card{bjCard("♠", "10"), bjCard("♥", "9")}})
	if stats.Wins != 3 || stats.Losses != 1 || stats.Draws != 1 || stats.Blackjacks != 2 || stats.FiveDragons != 1 || stats.CurrentStreak != 1 || stats.BestStreak != 2 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestBlackjackStartActiveAbortStatsAndScopes(t *testing.T) {
	h := newMGHarness(t)
	mgSetBool(h.cfg, "use_picture", false)
	h.doSend(mgUser, "#21点")
	first := mgOutgoingText(h.sender.last())
	for _, want := range []string{"【21点 · 进行中】", "庄家：", "[暗牌]", "你：", "点", "#叫牌", "#停牌"} {
		mgMustContain(t, first, want)
	}
	game := readBJGame(t, h, "g:7001", mgUser)
	if game.State != "playing" || len(game.Player) != 2 || len(game.Dealer) != 2 || len(game.Deck) != 52 || game.DeckPos != 4 {
		t.Fatalf("started game = %+v", game)
	}
	rawBefore, err := loadRaw(context.Background(), h.store, bjGameKey(mgAccount, "g:7001", mgUser))
	if err != nil || rawBefore == nil {
		t.Fatalf("game key missing: %v", err)
	}

	// A second start points at the current table instead of overwriting.
	h.doSend(mgUser, "#21点")
	second := mgOutgoingText(h.sender.last())
	mgMustContain(t, second, "已有未结束的21点对局")
	mgMustContain(t, second, "[暗牌]")
	rawAfter, _ := loadRaw(context.Background(), h.store, bjGameKey(mgAccount, "g:7001", mgUser))
	if string(rawBefore) != string(rawAfter) {
		t.Fatal("active game was overwritten by a second start")
	}

	// Another user in the same group has an independent game; private scope is independent too.
	h.doSend(mgUser+1, "#21点")
	other := readBJGame(t, h, "g:7001", mgUser+1)
	if other.UserID != mgUser+1 || other.RoundID == game.RoundID {
		t.Fatalf("other user game = %+v", other)
	}
	h.doSendPrivate(mgUser, "#21点")
	privateGame := readBJGame(t, h, fmt.Sprintf("p:%d", mgUser), mgUser)
	if privateGame.Scope != fmt.Sprintf("p:%d", mgUser) || privateGame.UserID != mgUser {
		t.Fatalf("private game = %+v", privateGame)
	}
	if _, err := loadRaw(context.Background(), h.store, fmt.Sprintf("minigames:bj:game:%d:p:%d:%d", mgAccount, mgUser, mgUser)); err != nil {
		t.Fatalf("private key shape: %v", err)
	}

	// Abandoning does not touch stats.
	h.doSend(mgUser, "#结束21点")
	mgMustContain(t, mgOutgoingText(h.sender.last()), "已结束本局21点（放弃不计入战绩）。")
	if readBJGame(t, h, "g:7001", mgUser).State != "finished" {
		t.Fatal("abort did not finish the game")
	}
	if _, err := loadRaw(context.Background(), h.store, bjStatsKey(mgAccount, mgUser)); err == nil {
		// loadRaw returns nil,nil for missing; ensure the stats key truly does not exist.
		if raw, _ := loadRaw(context.Background(), h.store, bjStatsKey(mgAccount, mgUser)); raw != nil {
			t.Fatalf("abort polluted stats: %s", raw)
		}
	}
	h.doSend(mgUser, "#结束21点")
	mgMustContain(t, mgOutgoingText(h.sender.last()), "当前没有进行中的21点对局。")
	h.doSend(mgUser, "#叫牌")
	mgMustContain(t, mgOutgoingText(h.sender.last()), "当前没有进行中的21点对局")
	h.doSend(mgUser, "#停牌")
	mgMustContain(t, mgOutgoingText(h.sender.last()), "当前没有进行中的21点对局")
	h.doSend(mgUser, "#21点战绩")
	statText := mgOutgoingText(h.sender.last())
	for _, want := range []string{"【21点战绩】", "胜场 0 · 败场 0 · 平局 0", "黑杰克 0 次 · 五小龙 0 次", "当前连胜 0 · 最高连胜 0"} {
		mgMustContain(t, statText, want)
	}

	// Corrupt stats are reported as unreadable.
	if err := h.store.Set(context.Background(), bjStatsKey(mgAccount, mgUser), []byte("{bad"), 0); err != nil {
		t.Fatal(err)
	}
	h.doSend(mgUser, "#21点战绩")
	mgMustContain(t, mgOutgoingText(h.sender.last()), "21点战绩记录暂时无法读取，请稍后再试。")
}

func TestBlackjackHitStandBranches(t *testing.T) {
	run := func(t *testing.T, game blackjackGame, cmd string) (blackjackGame, blackjackStats, string) {
		t.Helper()
		h := newMGHarness(t)
		mgSetBool(h.cfg, "use_picture", false)
		seedBJGame(t, h, "g:7001", mgUser, game)
		h.doSend(mgUser, cmd)
		return readBJGame(t, h, "g:7001", mgUser), readBJStats(t, h, mgUser), mgOutgoingText(h.sender.last())
	}

	t.Run("hit_to_21_auto_dealer_plays", func(t *testing.T) {
		after, stats, text := run(t, blackjackGame{
			Player: []card{bjCard("♥", "10"), bjCard("♦", "5")},
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "6")},
			Deck:   []card{bjCard("♠", "6"), bjCard("♠", "2")},
		}, "#叫牌")
		if after.State != "finished" || after.Result != "player_win" || !after.Revealed || len(after.Player) != 3 || len(after.Dealer) != 3 {
			t.Fatalf("after hit 21 = %+v", after)
		}
		mgMustContain(t, text, "【21点 · 玩家胜】")
		mgMustContain(t, text, "21点")
		mgMustContain(t, text, "18点")
		if stats.Wins != 1 || stats.CurrentStreak != 1 || stats.BestStreak != 1 || stats.Blackjacks != 0 {
			t.Fatalf("stats = %+v", stats)
		}
	})

	t.Run("bust_immediate_dealer_win", func(t *testing.T) {
		after, stats, text := run(t, blackjackGame{
			Player: []card{bjCard("♥", "10"), bjCard("♦", "9")},
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "6")},
			Deck:   []card{bjCard("♠", "5")},
		}, "#叫牌")
		if after.State != "finished" || after.Result != "dealer_win" || !after.Revealed || after.DeckPos != 1 || len(after.Dealer) != 2 {
			t.Fatalf("after bust = %+v", after)
		}
		mgMustContain(t, text, "【21点 · 庄家胜】")
		mgMustContain(t, text, "24点")
		if stats.Losses != 1 || stats.CurrentStreak != 0 {
			t.Fatalf("stats = %+v", stats)
		}
	})

	t.Run("five_dragon", func(t *testing.T) {
		after, stats, text := run(t, blackjackGame{
			Player: []card{bjCard("♥", "2"), bjCard("♦", "2"), bjCard("♣", "3"), bjCard("♠", "4")},
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "6")},
			Deck:   []card{bjCard("♦", "2")},
		}, "#叫牌")
		if after.State != "finished" || after.Result != "five_dragon" || !after.Revealed || len(after.Player) != 5 {
			t.Fatalf("after five dragon = %+v", after)
		}
		mgMustContain(t, text, "五小龙")
		if stats.Wins != 1 || stats.FiveDragons != 1 || stats.CurrentStreak != 1 {
			t.Fatalf("stats = %+v", stats)
		}
	})

	t.Run("stand_dealer_draws", func(t *testing.T) {
		after, stats, text := run(t, blackjackGame{
			Player: []card{bjCard("♥", "10"), bjCard("♦", "7")},
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "6")},
			Deck:   []card{bjCard("♠", "2")},
		}, "#停牌")
		if after.State != "finished" || after.Result != "dealer_win" || len(after.Dealer) != 3 {
			t.Fatalf("after stand = %+v", after)
		}
		mgMustContain(t, text, "【21点 · 庄家胜】")
		mgMustContain(t, text, "17点")
		mgMustContain(t, text, "18点")
		if stats.Losses != 1 {
			t.Fatalf("stats = %+v", stats)
		}
	})

	t.Run("stand_dealer_busts", func(t *testing.T) {
		after, stats, text := run(t, blackjackGame{
			Player: []card{bjCard("♥", "10"), bjCard("♦", "7")},
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "6")},
			Deck:   []card{bjCard("♠", "9")},
		}, "#停牌")
		if after.State != "finished" || after.Result != "player_win" || len(after.Dealer) != 3 {
			t.Fatalf("after dealer bust = %+v", after)
		}
		mgMustContain(t, text, "【21点 · 玩家胜】")
		mgMustContain(t, text, "25点")
		if stats.Wins != 1 {
			t.Fatalf("stats = %+v", stats)
		}
	})

	t.Run("stand_push", func(t *testing.T) {
		after, stats, text := run(t, blackjackGame{
			Player: []card{bjCard("♥", "10"), bjCard("♦", "8")},
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "8")},
			Deck:   []card{bjCard("♠", "2")},
		}, "#停牌")
		if after.State != "finished" || after.Result != "push" {
			t.Fatalf("after push = %+v", after)
		}
		mgMustContain(t, text, "【21点 · 平局】")
		if stats.Draws != 1 || stats.CurrentStreak != 0 || stats.BestStreak != 0 {
			t.Fatalf("stats = %+v", stats)
		}
	})

	t.Run("stats_corrupt_still_settles_game", func(t *testing.T) {
		h := newMGHarness(t)
		mgSetBool(h.cfg, "use_picture", false)
		seedBJGame(t, h, "g:7001", mgUser, blackjackGame{
			Player: []card{bjCard("♥", "10"), bjCard("♦", "9")},
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "6")},
			Deck:   []card{bjCard("♠", "5")},
		})
		if err := h.store.Set(context.Background(), bjStatsKey(mgAccount, mgUser), []byte("{bad"), 0); err != nil {
			t.Fatal(err)
		}
		h.doSend(mgUser, "#叫牌")
		mgMustContain(t, mgOutgoingText(h.sender.last()), "庄家胜")
	})
}

func findBlackjackSeed(t *testing.T, bothNatural bool) (uint64, []card) {
	t.Helper()
	const mul = 6364136223846793005
	const inc = 1442695040888963407
	for seed := uint64(1); seed < 80000; seed++ {
		state := seed
		deck := newDeck(func(n int) int {
			state = state*mul + inc
			return int((state >> 33) % uint64(n))
		})
		playerNatural := isNatural(deck[0:2])
		dealerNatural := isNatural(deck[2:4])
		if bothNatural {
			if playerNatural && dealerNatural {
				return seed, deck
			}
			continue
		}
		if playerNatural && !dealerNatural {
			return seed, deck
		}
	}
	t.Fatal("no deterministic seed found")
	return 0, nil
}

func TestBlackjackNaturalStartAndStats(t *testing.T) {
	const mul = 6364136223846793005
	const inc = 1442695040888963407
	setSeed := func(h *mgHarness, seed uint64) {
		state := seed
		p := h.p
		p.randFn = func(n int) int {
			state = state*mul + inc
			return int((state >> 33) % uint64(n))
		}
		h.router = newMGRouter()
		if err := p.Register(h.router); err != nil {
			t.Fatalf("Register: %v", err)
		}
		h.p = p
	}

	t.Run("player_natural_win", func(t *testing.T) {
		seed, deck := findBlackjackSeed(t, false)
		if score, _ := handValue(deck[0:2]); score != 21 {
			t.Fatalf("seed deck player score = %d", score)
		}
		h := newMGHarness(t)
		mgSetBool(h.cfg, "use_picture", false)
		setSeed(h, seed)
		h.doSend(mgUser, "#21点")
		game := readBJGame(t, h, "g:7001", mgUser)
		if game.State != "finished" || game.Result != "blackjack" || !game.Revealed {
			t.Fatalf("natural start game = %+v", game)
		}
		mgMustContain(t, mgOutgoingText(h.sender.last()), "【21点 · 黑杰克】")
		mgMustContain(t, mgOutgoingText(h.sender.last()), "黑杰克")
		stats := readBJStats(t, h, mgUser)
		if stats.Wins != 1 || stats.Blackjacks != 1 || stats.CurrentStreak != 1 || stats.BestStreak != 1 {
			t.Fatalf("natural win stats = %+v", stats)
		}
	})

	t.Run("both_natural_push", func(t *testing.T) {
		seed, _ := findBlackjackSeed(t, true)
		h := newMGHarness(t)
		mgSetBool(h.cfg, "use_picture", false)
		setSeed(h, seed)
		h.doSend(mgUser, "#21点")
		game := readBJGame(t, h, "g:7001", mgUser)
		if game.State != "finished" || game.Result != "push" || !game.Revealed {
			t.Fatalf("both natural game = %+v", game)
		}
		mgMustContain(t, mgOutgoingText(h.sender.last()), "【21点 · 平局】")
		stats := readBJStats(t, h, mgUser)
		if stats.Draws != 1 || stats.Blackjacks != 1 || stats.Wins != 0 || stats.CurrentStreak != 0 {
			t.Fatalf("both natural stats = %+v", stats)
		}
	})

	t.Run("stats_accumulate_and_reset_streak", func(t *testing.T) {
		h := newMGHarness(t)
		mgSetBool(h.cfg, "use_picture", false)
		// Win twice, then lose once: best streak 2, current streak 0.
		for i := 0; i < 2; i++ {
			seedBJGame(t, h, "g:7001", mgUser, blackjackGame{
				Player: []card{bjCard("♥", "10"), bjCard("♦", "9")},
				Dealer: []card{bjCard("♣", "10"), bjCard("♥", "6")},
				Deck:   []card{bjCard("♠", "2")},
			})
			h.doSend(mgUser, "#停牌")
		}
		stats := readBJStats(t, h, mgUser)
		if stats.Wins != 2 || stats.CurrentStreak != 2 || stats.BestStreak != 2 {
			t.Fatalf("two wins stats = %+v", stats)
		}
		seedBJGame(t, h, "g:7001", mgUser, blackjackGame{
			Player: []card{bjCard("♥", "10"), bjCard("♦", "9")},
			Dealer: []card{bjCard("♣", "10"), bjCard("♥", "6")},
			Deck:   []card{bjCard("♠", "5")},
		})
		h.doSend(mgUser, "#叫牌")
		stats = readBJStats(t, h, mgUser)
		if stats.Wins != 2 || stats.Losses != 1 || stats.CurrentStreak != 0 || stats.BestStreak != 2 {
			t.Fatalf("after loss stats = %+v", stats)
		}
	})
}
