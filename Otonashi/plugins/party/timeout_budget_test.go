package party

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func assertAttemptBudget(t *testing.T, attempt sendAttempt, injected time.Time, want time.Duration) {
	t.Helper()
	if !attempt.hasDeadline {
		t.Fatalf("attempt has no deadline: %+v", attempt)
	}
	got := attempt.deadline.Sub(injected)
	if got < want-time.Millisecond || got > want+time.Millisecond {
		t.Fatalf("attempt budget = %v (deadline-injectedNow), want %v +/-1ms (attempt=%+v)", got, want, attempt)
	}
}

func seedGuessPlayingDue(t *testing.T, h *harness, game guessGame) {
	t.Helper()
	game.Deadline = h.now.Unix() - 1
	seedGame(t, h, "guess", game, activeGameTTL)
	if err := upsertTimer(context.Background(), h.store, timerItem{
		Kind: "guess", Key: gameKey("guess", testAccount, testGroup),
		Account: testAccount, Group: testGroup, Epoch: game.Epoch, Deadline: game.Deadline,
	}); err != nil {
		t.Fatal(err)
	}
}

// TestPartyTimeoutNotifyBudgetsMatchInjectedClock restores upper-body budget
// precision without wall-clock offsets: every notification deadline is derived
// from the injected clock and must equal the documented budget (+/-1ms).
func TestPartyTimeoutNotifyBudgetsMatchInjectedClock(t *testing.T) {
	t.Run("guess_finished", func(t *testing.T) {
		h := newHarness(t)
		h.installRenderer()
		h.names[10001] = "阿甲"
		h.names[10002] = "阿乙"
		seedGuessFinishedTimeout(t, h)
		h.now = h.now.Add(91 * time.Second)
		h.sender.failImage = true
		h.sender.failErr = errors.New("SECRET-TOKEN-xyz 10001")
		injected := h.now
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		attempts := h.sender.attemptsSnapshot()
		if len(attempts) != 3 {
			t.Fatalf("attempts = %d, want group notice, card, fallback text", len(attempts))
		}
		assertAttemptBudget(t, attempts[0], injected, defaultNotifyTimeout)
		if attempts[1].hasImage == false {
			t.Fatalf("second attempt is not the card: %+v", attempts[1])
		}
		assertAttemptBudget(t, attempts[1], injected, defaultNotifyTimeout)
		if attempts[2].hasImage || attempts[2].messageType != "group" {
			t.Fatalf("third attempt is not plain text: %+v", attempts[2])
		}
		assertAttemptBudget(t, attempts[2], injected, defaultFallbackTimeout)
		if after := h.decodeGuess(); after.State != "finished" {
			t.Fatalf("state = %+v", after)
		}
	})

	t.Run("guess_advanced", func(t *testing.T) {
		h := newHarness(t)
		h.names[10001] = "阿甲"
		h.names[10002] = "阿乙"
		h.p.guessBank = []string{"Apple", "Banana"}
		setupGuess(h, 10001, 10002)
		h.doSend(10001, "#开始你说我猜")
		base := len(h.sender.attemptsSnapshot())
		h.now = h.now.Add(91 * time.Second)
		injected := h.now
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		attempts := h.sender.attemptsSnapshot()[base:]
		if len(attempts) != 2 {
			t.Fatalf("attempts = %d, want private word + group notice", len(attempts))
		}
		if attempts[0].messageType != "private" || attempts[1].messageType != "group" {
			t.Fatalf("attempt types = %+v", attempts)
		}
		assertAttemptBudget(t, attempts[0], injected, defaultNotifyTimeout)
		assertAttemptBudget(t, attempts[1], injected, defaultNotifyTimeout)
	})

	t.Run("trivia_finished", func(t *testing.T) {
		h := newHarness(t)
		h.names[10001] = "阿甲"
		h.names[10002] = "阿乙"
		h.p.triviaBank = smallTriviaBank()[:1]
		setupTrivia(h, 10001, 10002)
		h.doSend(10001, "#开始一站到底")
		h.installRenderer()
		base := len(h.sender.attemptsSnapshot())
		h.now = h.now.Add(21 * time.Second)
		h.sender.failImage = true
		h.sender.failErr = errors.New("SECRET-TOKEN-xyz")
		injected := h.now
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		attempts := h.sender.attemptsSnapshot()[base:]
		if len(attempts) != 3 {
			t.Fatalf("attempts = %d, want group notice, card, fallback text", len(attempts))
		}
		assertAttemptBudget(t, attempts[0], injected, defaultNotifyTimeout)
		assertAttemptBudget(t, attempts[1], injected, defaultNotifyTimeout)
		assertAttemptBudget(t, attempts[2], injected, defaultFallbackTimeout)
	})

	t.Run("trivia_advanced_wrong", func(t *testing.T) {
		h := newHarness(t)
		h.names[10001] = "阿甲"
		h.names[10002] = "阿乙"
		h.names[10003] = "阿丙"
		h.p.triviaBank = smallTriviaBank()
		setupTrivia(h, 10001, 10002, 10003)
		h.doSend(10001, "#开始一站到底")
		base := len(h.sender.attemptsSnapshot())
		h.now = h.now.Add(21 * time.Second)
		injected := h.now
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		attempts := h.sender.attemptsSnapshot()[base:]
		if len(attempts) != 1 || attempts[0].messageType != "group" {
			t.Fatalf("attempts = %+v, want one group notice", attempts)
		}
		assertAttemptBudget(t, attempts[0], injected, defaultNotifyTimeout)
	})
}

// TestPartyTimeoutTotalBudgetReservesTextFallback scales the per-item budgets
// and injects slow renderer/sender calls that block until their context
// expires, proving the whole turn stays within the item budget while the
// plain-text fallback still receives its reserved independent budget.
func TestPartyTimeoutTotalBudgetReservesTextFallback(t *testing.T) {
	configure := func(h *harness) {
		h.p.itemBudget = 2 * time.Second
		h.p.notifyTimeout = time.Second
		h.p.fallbackTimeout = 500 * time.Millisecond
		h.p.rollbackReserve = 500 * time.Millisecond
	}

	t.Run("slow_renderer", func(t *testing.T) {
		h := newHarness(t)
		configure(h)
		h.installRenderer()
		h.names[10001] = "阿甲"
		h.names[10002] = "阿乙"
		h.now = time.Now()
		seedGuessPlayingDue(t, h, guessGame{
			RoundID: "guess-slow-render", State: "playing", Epoch: 4,
			Host: 10001, Turn: 0, Round: 1, MaxRounds: 1,
			Players: []guessPlayer{{UserID: 10001, Name: "阿甲"}, {UserID: 10002, Name: "阿乙"}},
			Deck:    []string{"Apple"}, DeckPos: 0, Word: "Apple",
		})
		h.render.blockUntilDone = true
		h.render.onBlockEnd = func() { h.now = time.Now() }
		logs := captureSlog(t)
		started := time.Now()
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		elapsed := time.Since(started)
		if elapsed > h.p.itemBudget {
			t.Fatalf("single timeout took %v, exceeds item budget %v", elapsed, h.p.itemBudget)
		}
		if renders := h.render.snapshot(); len(renders) != 1 {
			t.Fatalf("render attempts = %d, want 1", len(renders))
		}
		messages := h.sender.snapshot()
		if len(messages) != 2 {
			t.Fatalf("messages = %d, want group notice + fallback text: %+v", len(messages), messages)
		}
		if outgoingHasImage(messages[1]) {
			t.Fatal("fallback unexpectedly contains an image")
		}
		mustContain(t, messageText(messages[1]), "【你说我猜 · 积分榜】")
		attempts := h.sender.attemptsSnapshot()
		if len(attempts) != 2 {
			t.Fatalf("attempts = %d, want group text + fallback text", len(attempts))
		}
		fallback := attempts[1]
		if !fallback.hasDeadline || !fallback.deadline.After(h.now) {
			t.Fatalf("fallback context was already expired after card timeout: h.now=%v attempt=%+v", h.now, fallback)
		}
		if remaining := fallback.deadline.Sub(h.now); remaining > h.p.fallbackTimeout+time.Millisecond {
			t.Fatalf("fallback remaining budget = %v, want <= reserve %v", remaining, h.p.fallbackTimeout)
		}
		logText := logs.String()
		for _, banned := range []string{"10001", "10002", "900001", "800001", "Apple"} {
			mustNotContain(t, logText, banned)
		}
	})

	t.Run("slow_private_sender", func(t *testing.T) {
		h := newHarness(t)
		configure(h)
		h.names[10001] = "阿甲"
		h.names[10002] = "阿乙"
		h.now = time.Now()
		seedGuessPlayingDue(t, h, guessGame{
			RoundID: "guess-slow-sender", State: "playing", Epoch: 4,
			Host: 10001, Turn: 0, Round: 1, MaxRounds: 2,
			Players: []guessPlayer{{UserID: 10001, Name: "阿甲"}, {UserID: 10002, Name: "阿乙"}},
			Deck:    []string{"Apple", "Banana"}, DeckPos: 0, Word: "Apple",
		})
		h.sender.shouldBlock = func(outgoing sdk.Outgoing) bool {
			return outgoing.MessageType == "private"
		}
		h.sender.afterBlock = func() { h.now = time.Now() }
		started := time.Now()
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		elapsed := time.Since(started)
		if elapsed > h.p.itemBudget {
			t.Fatalf("single timeout took %v, exceeds item budget %v", elapsed, h.p.itemBudget)
		}
		after := h.decodeGuess()
		if after.State != "playing" || after.Round != 2 || after.Turn != 1 {
			t.Fatalf("state after slow private send = %+v", after)
		}
		messages := h.sender.snapshot()
		if len(messages) != 1 {
			t.Fatalf("messages = %d, want one group notice after private timeout", len(messages))
		}
		text := messageText(messages[0])
		mustContain(t, text, "@10002")
		mustContain(t, text, "私聊发题失败")
		attempts := h.sender.attemptsSnapshot()
		if len(attempts) != 2 || attempts[0].messageType != "private" || attempts[1].messageType != "group" {
			t.Fatalf("attempts = %+v", attempts)
		}
		if !attempts[1].hasDeadline || !attempts[1].deadline.After(h.now) {
			t.Fatalf("group notice context expired after slow private send: now=%v attempt=%+v", h.now, attempts[1])
		}
		timers := h.timers()
		if len(timers) != 1 || timers[0].Epoch != after.Epoch || timers[0].Failures != 0 {
			t.Fatalf("timer after advance = %+v", timers)
		}
	})
}

func TestPartyTimeoutRollbackRetriesBounded(t *testing.T) {
	countStage := func(logText, stage string) int {
		return strings.Count(logText, "stage="+stage)
	}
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
		for attempt := 1; attempt <= 2; attempt++ {
			if err := h.tick(); err != nil {
				t.Fatal(err)
			}
			after := h.decodeGuess()
			if after.Epoch != before.Epoch || after.Round != before.Round {
				t.Fatalf("attempt %d advanced despite rollback budget: %+v", attempt, after)
			}
			timers := h.timers()
			if len(timers) != 1 || timers[0].Epoch != before.Epoch || timers[0].Failures != attempt {
				t.Fatalf("attempt %d timers = %+v, want epoch %d failures %d", attempt, timers, before.Epoch, attempt)
			}
		}
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		after := h.decodeGuess()
		if after.Epoch != before.Epoch+1 || after.Round != before.Round+1 {
			t.Fatalf("exhausted attempt did not advance: before=%+v after=%+v", before, after)
		}
		timers := h.timers()
		if len(timers) != 1 || timers[0].Epoch != after.Epoch || timers[0].Failures != 0 {
			t.Fatalf("timer after exhausted commit = %+v", timers)
		}
		logText := logs.String()
		for _, want := range []string{"plugin=party", "stage=guess-timeout-rollback-exhausted", "kind=guess"} {
			mustContain(t, logText, want)
		}
		if got := countStage(logText, "guess-timeout-rollback-exhausted"); got != 1 {
			t.Fatalf("exhausted warn count = %d, want 1 (%s)", got, logText)
		}
		for _, banned := range []string{"fake send failure", "10001", "10002", "900001", "800001", "Apple", "Banana"} {
			mustNotContain(t, logText, banned)
		}
		// A further tick has nothing due for the new turn and stays quiet.
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		if got := countStage(logs.String(), "guess-timeout-rollback-exhausted"); got != 1 {
			t.Fatalf("repeated exhausted warn count = %d, want 1", got)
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
		for attempt := 1; attempt <= 2; attempt++ {
			if err := h.tick(); err != nil {
				t.Fatal(err)
			}
			after := h.decodeGuess()
			if after.State != "playing" || after.Epoch != game.Epoch {
				t.Fatalf("attempt %d did not roll back: %+v", attempt, after)
			}
			timers := h.timers()
			if len(timers) != 1 || timers[0].Epoch != game.Epoch || timers[0].Failures != attempt {
				t.Fatalf("attempt %d timers = %+v", attempt, timers)
			}
		}
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		if after := h.decodeGuess(); after.State != "finished" || len(h.timers()) != 0 {
			t.Fatalf("exhausted finished commit state=%+v timers=%+v", after, h.timers())
		}
		logText := logs.String()
		for _, want := range []string{"plugin=party", "stage=guess-timeout-rollback-exhausted", "kind=guess"} {
			mustContain(t, logText, want)
		}
		if got := countStage(logText, "guess-timeout-rollback-exhausted"); got != 1 {
			t.Fatalf("exhausted warn count = %d, want 1", got)
		}
		for _, banned := range []string{"fake send failure", "10001", "900001", "800001", "Apple"} {
			mustNotContain(t, logText, banned)
		}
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
		for attempt := 1; attempt <= 2; attempt++ {
			if err := h.tick(); err != nil {
				t.Fatal(err)
			}
			after := h.decodeTrivia()
			if after.Epoch != before.Epoch || after.QuestionPos != before.QuestionPos || after.Players[before.Turn].Eliminated {
				t.Fatalf("attempt %d advanced despite rollback budget: %+v", attempt, after)
			}
			timers := h.timers()
			if len(timers) != 1 || timers[0].Kind != "trivia" || timers[0].Epoch != before.Epoch || timers[0].Failures != attempt {
				t.Fatalf("attempt %d timers = %+v", attempt, timers)
			}
		}
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		after := h.decodeTrivia()
		if after.Epoch != before.Epoch+1 || after.QuestionPos != before.QuestionPos+1 || !after.Players[before.Turn].Eliminated {
			t.Fatalf("exhausted trivia advance = %+v", after)
		}
		timers := h.timers()
		if len(timers) != 1 || timers[0].Epoch != after.Epoch || timers[0].Failures != 0 {
			t.Fatalf("timer after exhausted trivia = %+v", timers)
		}
		logText := logs.String()
		for _, want := range []string{"plugin=party", "stage=trivia-timeout-rollback-exhausted", "kind=trivia"} {
			mustContain(t, logText, want)
		}
		if got := countStage(logText, "trivia-timeout-rollback-exhausted"); got != 1 {
			t.Fatalf("exhausted warn count = %d, want 1", got)
		}
		for _, banned := range []string{"fake send failure", "10001", "900001", "800001"} {
			mustNotContain(t, logText, banned)
		}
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
		for attempt := 1; attempt <= 2; attempt++ {
			if err := h.tick(); err != nil {
				t.Fatal(err)
			}
			after := h.decodeTrivia()
			if after.State != "playing" || after.Epoch != before.Epoch {
				t.Fatalf("attempt %d did not roll back: %+v", attempt, after)
			}
			timers := h.timers()
			if len(timers) != 1 || timers[0].Epoch != before.Epoch || timers[0].Failures != attempt {
				t.Fatalf("attempt %d timers = %+v", attempt, timers)
			}
		}
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		if after := h.decodeTrivia(); after.State != "finished" || len(h.timers()) != 0 {
			t.Fatalf("exhausted trivia finish state=%+v timers=%+v", after, h.timers())
		}
		logText := logs.String()
		for _, want := range []string{"plugin=party", "stage=trivia-timeout-rollback-exhausted", "kind=trivia"} {
			mustContain(t, logText, want)
		}
		if got := countStage(logText, "trivia-timeout-rollback-exhausted"); got != 1 {
			t.Fatalf("exhausted warn count = %d, want 1", got)
		}
		for _, banned := range []string{"fake send failure", "10001", "900001", "800001"} {
			mustNotContain(t, logText, banned)
		}
	})
}
