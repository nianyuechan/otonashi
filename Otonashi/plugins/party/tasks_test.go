package party

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buffer bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buffer, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buffer
}

func TestTimerIndexBoundsAndEpochGuard(t *testing.T) {
	store := newMemStore()
	ctx := context.Background()
	for index := 0; index < maxTimers; index++ {
		item := timerItem{
			Kind: "guess", Key: "party:guess:1:" + string(rune(index+100)),
			Account: 1, Group: int64(index + 1), Epoch: 1, Deadline: 10,
		}
		if err := upsertTimer(ctx, store, item); err != nil {
			t.Fatalf("upsert %d: %v", index, err)
		}
	}
	_, list, err := loadTimers(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != maxTimers {
		t.Fatalf("timers = %d, want %d", len(list), maxTimers)
	}
	overflow := timerItem{Kind: "trivia", Key: "party:trivia:1:overflow", Account: 1, Group: 999, Epoch: 1, Deadline: 10}
	if err := upsertTimer(ctx, store, overflow); err == nil || !strings.Contains(err.Error(), "timer index full") {
		t.Fatalf("overflow upsert error = %v, want timer index full", err)
	}
	// Removing one entry frees a slot.
	if err := removeTimerIfEpoch(ctx, store, "guess", list[0].Key, list[0].Epoch); err != nil {
		t.Fatal(err)
	}
	if err := upsertTimer(ctx, store, overflow); err != nil {
		t.Fatalf("upsert after removal: %v", err)
	}

	// Epoch guard: a newer registration is not removed by an older epoch.
	if err := removeTimerIfEpoch(ctx, store, "guess", list[1].Key, list[1].Epoch); err != nil {
		t.Fatal(err)
	}
	if err := upsertTimer(ctx, store, timerItem{Kind: "guess", Key: "party:guess:1:epoch", Account: 1, Group: 5, Epoch: 2, Deadline: 20}); err != nil {
		t.Fatal(err)
	}
	if err := removeTimerIfEpoch(ctx, store, "guess", "party:guess:1:epoch", 1); err != nil {
		t.Fatal(err)
	}
	_, list, err = loadTimers(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range list {
		if item.Key == "party:guess:1:epoch" {
			if item.Epoch != 2 {
				t.Fatalf("epoch entry = %+v", item)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("older epoch removal deleted newer timer")
	}

	// Invalid items are rejected.
	if err := upsertTimer(ctx, store, timerItem{Kind: "unknown", Key: "k", Account: 1, Group: 1, Epoch: 1, Deadline: 1}); err == nil {
		t.Fatal("invalid kind accepted")
	}
	if err := upsertTimer(ctx, store, timerItem{Kind: "guess", Key: "", Account: 1, Group: 1, Epoch: 1, Deadline: 1}); err == nil {
		t.Fatal("empty key accepted")
	}
	if err := upsertTimer(ctx, store, timerItem{Kind: "guess", Key: "k", Account: 0, Group: 1, Epoch: 1, Deadline: 1}); err == nil {
		t.Fatal("zero account accepted")
	}
	if err := upsertTimer(ctx, store, timerItem{Kind: "guess", Key: "k", Account: 1, Group: 1, Epoch: 0, Deadline: 1}); err == nil {
		t.Fatal("zero epoch accepted")
	}
	if err := upsertTimer(ctx, store, timerItem{Kind: "guess", Key: "k", Account: 1, Group: 1, Epoch: 1, Deadline: 0}); err == nil {
		t.Fatal("zero deadline accepted")
	}

	// Corrupt index returns an error and a tick logs only sanitized fields.
	if err := store.Set(ctx, timerIndexKey, []byte("{definitely-not-json"), time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadTimers(ctx, store); !errors.Is(err, errTimerIndexInvalid) || err.Error() != "party: invalid timer index" {
		t.Fatalf("corrupt load error = %v", err)
	}
	h := newHarness(t)
	if err := h.store.Set(ctx, timerIndexKey, []byte("{definitely-not-json"), time.Hour); err != nil {
		t.Fatal(err)
	}
	logs := captureSlog(t)
	h.sender.clear()
	if err := h.tick(); err != nil {
		t.Fatalf("tick on corrupt index: %v", err)
	}
	if h.sender.count() != 0 {
		t.Fatal("corrupt index sent messages")
	}
	if h.store.raw(timerIndexKey) != nil {
		t.Fatal("corrupt timer index was not cleaned up")
	}
	logText := logs.String()
	mustContain(t, logText, "plugin=party")
	mustContain(t, logText, "stage=timers-load")
	mustContain(t, logText, "kind=timers")
	mustNotContain(t, logText, "900001")
	mustNotContain(t, logText, "800001")
}

func TestTickTimersBatchBudgetAndNilSafety(t *testing.T) {
	h := newHarness(t)
	// Nil task context and nil store are safe no-ops.
	if err := h.p.tickTimers(context.Background(), nil); err != nil {
		t.Fatalf("nil task: %v", err)
	}
	if err := h.p.tickTimers(context.Background(), &sdk.TaskContext{}); err != nil {
		t.Fatalf("empty task store: %v", err)
	}
	if err := h.tick(); err != nil {
		t.Fatalf("empty index tick: %v", err)
	}

	// Seed 17 due stale timers: one tick processes exactly timerBatch (16).
	for index := 0; index < timerBatch+1; index++ {
		item := timerItem{
			Kind: "guess", Key: gameKey("guess", testAccount, int64(50000+index)),
			Account: testAccount, Group: int64(50000 + index), Epoch: 1, Deadline: h.now.Unix() - 10,
		}
		if err := upsertTimer(context.Background(), h.store, item); err != nil {
			t.Fatalf("seed timer %d: %v", index, err)
		}
	}
	if len(h.timers()) != timerBatch+1 {
		t.Fatalf("seeded timers = %d", len(h.timers()))
	}
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if got := len(h.timers()); got != 1 {
		t.Fatalf("timers after first batch tick = %d, want 1", got)
	}
	h.sender.clear()
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if got := len(h.timers()); got != 0 {
		t.Fatalf("timers after second tick = %d, want 0", got)
	}
	if h.sender.count() != 0 {
		t.Fatal("stale timers sent messages")
	}

	// Disabled master switch leaves due timers untouched.
	if err := upsertTimer(context.Background(), h.store, timerItem{
		Kind: "trivia", Key: gameKey("trivia", testAccount, 60001), Account: testAccount, Group: 60001, Epoch: 1, Deadline: h.now.Unix() - 1,
	}); err != nil {
		t.Fatal(err)
	}
	h.setConfigBool("enabled", false)
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if len(h.timers()) != 1 {
		t.Fatalf("master-off tick changed timers: %+v", h.timers())
	}
	// Re-enabled tick clears the stale entry.
	h.setConfigBool("enabled", true)
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if len(h.timers()) != 0 {
		t.Fatalf("re-enabled tick left timers: %+v", h.timers())
	}
}

func TestTickTimersSanitizedWarnOnSendFailure(t *testing.T) {
	h := newHarness(t)
	h.names[10001] = "阿甲"
	h.names[10002] = "阿乙"
	h.p.guessBank = []string{"Apple", "Banana"}
	setupGuess(h, 10001, 10002)
	h.doSend(10001, "#开始你说我猜")

	secretErr := errors.New("SECRET-TOKEN-xyz 10001 900001 800001")
	h.sender.failGroup = true
	h.sender.failErr = secretErr
	logs := captureSlog(t)

	// Advance + timeout: private word to B succeeds, group notification fails.
	h.now = h.now.Add(91 * time.Second)
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	// Second timeout finishes; both the group notice and the fallback card fail,
	// so the game rolls back to the same Epoch and its timer stays registered
	// for the next tick instead of being swallowed.
	h.now = h.now.Add(91 * time.Second)
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	after := h.decodeGuess()
	if after.State != "playing" || after.Round != 2 || after.Epoch != 4 {
		t.Fatalf("state = %+v, want rolled-back playing round 2 epoch 4", after)
	}
	timers := h.timers()
	if len(timers) != 1 || timers[0].Epoch != after.Epoch || timers[0].Kind != "guess" {
		t.Fatalf("timers = %+v, want one timer pointing at epoch %d", timers, after.Epoch)
	}
	logText := logs.String()
	for _, want := range []string{"plugin=party", "stage=guess-timeout-notify", "stage=guess-timeout-card", "kind=guess"} {
		mustContain(t, logText, want)
	}
	for _, banned := range []string{"SECRET-TOKEN", "10001", "900001", "800001", "Apple", "Banana"} {
		mustNotContain(t, logText, banned)
	}
}

func seedGuessFinishedTimeout(t *testing.T, h *harness) guessGame {
	t.Helper()
	game := guessGame{
		RoundID: "guess-seed-1", State: "playing", Epoch: 4,
		Host: 10001, Turn: 0, Round: 1, MaxRounds: 1,
		Players: []guessPlayer{{UserID: 10001, Name: "阿甲"}, {UserID: 10002, Name: "阿乙"}},
		Deck:    []string{"Apple"}, DeckPos: 0, Word: "Apple",
		Deadline: h.now.Unix() + 90,
	}
	seedGame(t, h, "guess", game, activeGameTTL)
	if err := upsertTimer(context.Background(), h.store, timerItem{
		Kind: "guess", Key: gameKey("guess", testAccount, testGroup),
		Account: testAccount, Group: testGroup, Epoch: game.Epoch, Deadline: game.Deadline,
	}); err != nil {
		t.Fatal(err)
	}
	return game
}

func TestGuessTimeoutCardSendErrorFallsBackToText(t *testing.T) {
	h := newHarness(t)
	h.installRenderer()
	h.names[10001] = "阿甲"
	h.names[10002] = "阿乙"
	seedGuessFinishedTimeout(t, h)
	h.sender.failImage = true
	h.sender.failErr = errors.New("SECRET-TOKEN-xyz 10001 900001")
	h.now = h.now.Add(91 * time.Second)
	logs := captureSlog(t)
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	finished := h.decodeGuess()
	if finished.State != "finished" || len(h.timers()) != 0 {
		t.Fatalf("state=%+v timers=%+v", finished, h.timers())
	}
	messages := h.sender.snapshot()
	if len(messages) != 2 {
		t.Fatalf("messages = %d, want group notice + fallback text: %+v", len(messages), messages)
	}
	if outgoingHasImage(messages[1]) {
		t.Fatal("fallback message unexpectedly contains an image")
	}
	fallback := messageText(messages[1])
	mustContain(t, fallback, "【你说我猜 · 积分榜】")
	mustContain(t, fallback, "阿甲")
	logText := logs.String()
	for _, want := range []string{"plugin=party", "stage=guess-timeout-card", "kind=guess"} {
		mustContain(t, logText, want)
	}
	for _, banned := range []string{"SECRET-TOKEN", "10001", "900001", "800001", "Apple"} {
		mustNotContain(t, logText, banned)
	}
}

func TestPartyTimeoutNotificationsAllFailedRollBack(t *testing.T) {
	t.Run("guess_advanced", func(t *testing.T) {
		h := newHarness(t)
		h.names[10001] = "阿甲"
		h.names[10002] = "阿乙"
		h.p.guessBank = []string{"Apple", "Banana"}
		setupGuess(h, 10001, 10002)
		h.doSend(10001, "#开始你说我猜")
		before := h.decodeGuess()
		h.now = h.now.Add(91 * time.Second)
		h.sender.failAll = true
		logs := captureSlog(t)
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		after := h.decodeGuess()
		if after.State != "playing" || after.Epoch != before.Epoch || after.Round != before.Round ||
			after.Turn != before.Turn || after.Word != before.Word || after.Deadline != before.Deadline {
			t.Fatalf("failed notifications advanced the game: before=%+v after=%+v", before, after)
		}
		timers := h.timers()
		if len(timers) != 1 || timers[0].Epoch != before.Epoch || timers[0].Deadline != before.Deadline || timers[0].Failures != 1 {
			t.Fatalf("timers after rollback = %+v, want original epoch %d deadline %d failures 1", timers, before.Epoch, before.Deadline)
		}
		logText := logs.String()
		for _, want := range []string{"plugin=party", "stage=guess-timeout-notify", "kind=guess"} {
			mustContain(t, logText, want)
		}
		for _, banned := range []string{"fake send failure", "10001", "10002", "900001", "800001", "Apple", "Banana"} {
			mustNotContain(t, logText, banned)
		}
		// Once the sender recovers the next tick retries the same epoch and succeeds.
		h.sender.failAll = false
		h.sender.clear()
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		retried := h.decodeGuess()
		if retried.Epoch != before.Epoch+1 || retried.Round != before.Round+1 || retried.Turn != (before.Turn+1)%len(before.Players) {
			t.Fatalf("retry did not advance from the same epoch: before=%+v retried=%+v", before, retried)
		}
		if len(h.timers()) != 1 || h.timers()[0].Epoch != retried.Epoch || h.timers()[0].Failures != 0 {
			t.Fatalf("timer after retry = %+v, want failures reset to 0", h.timers())
		}
		if h.sender.count() != 2 {
			t.Fatalf("retry messages = %d, want private word + group notice", h.sender.count())
		}
	})

	t.Run("guess_finished", func(t *testing.T) {
		h := newHarness(t)
		h.names[10001] = "阿甲"
		h.names[10002] = "阿乙"
		game := seedGuessFinishedTimeout(t, h)
		h.now = h.now.Add(91 * time.Second)
		h.sender.failAll = true
		logs := captureSlog(t)
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		after := h.decodeGuess()
		if after.State != "playing" || after.Epoch != game.Epoch || after.Deadline != game.Deadline {
			t.Fatalf("failed notifications finished the game: after=%+v", after)
		}
		timers := h.timers()
		if len(timers) != 1 || timers[0].Epoch != game.Epoch || timers[0].Deadline != game.Deadline {
			t.Fatalf("timers after rollback = %+v, want original epoch %d deadline %d", timers, game.Epoch, game.Deadline)
		}
		logText := logs.String()
		for _, want := range []string{"plugin=party", "stage=guess-timeout-notify", "stage=guess-timeout-card", "kind=guess"} {
			mustContain(t, logText, want)
		}
		for _, banned := range []string{"fake send failure", "10001", "900001", "800001", "Apple"} {
			mustNotContain(t, logText, banned)
		}
		h.sender.failAll = false
		h.sender.clear()
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		if fin := h.decodeGuess(); fin.State != "finished" || len(h.timers()) != 0 {
			t.Fatalf("finished retry state=%+v timers=%+v", fin, h.timers())
		}
		messages := h.sender.snapshot()
		if len(messages) != 2 {
			t.Fatalf("finished retry messages = %d, want 2", len(messages))
		}
		mustContain(t, messageText(messages[0]), "⏰ 时间到！本题答案「Apple」")
		mustContain(t, messageText(messages[1]), "【你说我猜 · 积分榜】")
	})

	t.Run("trivia_advanced", func(t *testing.T) {
		h := newHarness(t)
		h.names[10001] = "阿甲"
		h.names[10002] = "阿乙"
		h.names[10003] = "阿丙"
		h.p.triviaBank = smallTriviaBank()
		setupTrivia(h, 10001, 10002, 10003)
		h.doSend(10001, "#开始一站到底")
		before := h.decodeTrivia()
		h.now = h.now.Add(21 * time.Second)
		h.sender.failAll = true
		logs := captureSlog(t)
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		after := h.decodeTrivia()
		if after.State != "playing" || after.Epoch != before.Epoch || after.Turn != before.Turn ||
			after.QuestionPos != before.QuestionPos || after.Deadline != before.Deadline || after.Players[before.Turn].Eliminated {
			t.Fatalf("failed notifications advanced trivia: before=%+v after=%+v", before, after)
		}
		timers := h.timers()
		if len(timers) != 1 || timers[0].Kind != "trivia" || timers[0].Epoch != before.Epoch || timers[0].Deadline != before.Deadline {
			t.Fatalf("timers after rollback = %+v", timers)
		}
		logText := logs.String()
		for _, want := range []string{"plugin=party", "stage=trivia-timeout-notify", "kind=trivia"} {
			mustContain(t, logText, want)
		}
		for _, banned := range []string{"fake send failure", "10001", "900001", "800001"} {
			mustNotContain(t, logText, banned)
		}
		h.sender.failAll = false
		h.sender.clear()
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		retried := h.decodeTrivia()
		if retried.State != "playing" || retried.Epoch != before.Epoch+1 || retried.QuestionPos != before.QuestionPos+1 || !retried.Players[before.Turn].Eliminated {
			t.Fatalf("retry after rollback = %+v", retried)
		}
		if len(h.timers()) != 1 || h.timers()[0].Epoch != retried.Epoch {
			t.Fatalf("timer after retry = %+v", h.timers())
		}
		if h.sender.count() != 1 {
			t.Fatalf("retry messages = %d, want 1", h.sender.count())
		}
		mustContain(t, lastText(h.sender), "请作答")
	})

	t.Run("trivia_finished", func(t *testing.T) {
		h := newHarness(t)
		h.names[10001] = "阿甲"
		h.names[10002] = "阿乙"
		h.p.triviaBank = smallTriviaBank()[:1]
		setupTrivia(h, 10001, 10002)
		h.doSend(10001, "#开始一站到底")
		before := h.decodeTrivia()
		h.now = h.now.Add(21 * time.Second)
		h.sender.failAll = true
		logs := captureSlog(t)
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		after := h.decodeTrivia()
		if after.State != "playing" || after.Epoch != before.Epoch || after.Deadline != before.Deadline || after.Players[before.Turn].Eliminated {
			t.Fatalf("failed notifications finished trivia: before=%+v after=%+v", before, after)
		}
		timers := h.timers()
		if len(timers) != 1 || timers[0].Kind != "trivia" || timers[0].Epoch != before.Epoch || timers[0].Deadline != before.Deadline {
			t.Fatalf("timers after rollback = %+v", timers)
		}
		logText := logs.String()
		for _, want := range []string{"plugin=party", "stage=trivia-timeout-notify", "stage=trivia-timeout-card", "kind=trivia"} {
			mustContain(t, logText, want)
		}
		for _, banned := range []string{"fake send failure", "10001", "900001", "800001"} {
			mustNotContain(t, logText, banned)
		}
		h.sender.failAll = false
		h.sender.clear()
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		if fin := h.decodeTrivia(); fin.State != "finished" || len(h.timers()) != 0 {
			t.Fatalf("finished retry state=%+v timers=%+v", fin, h.timers())
		}
		messages := h.sender.snapshot()
		if len(messages) != 2 {
			t.Fatalf("finished retry messages = %d, want 2", len(messages))
		}
		mustContain(t, messageText(messages[0]), "站神：")
		mustContain(t, messageText(messages[1]), "【一站到底 · 站神战绩】")
	})
}
