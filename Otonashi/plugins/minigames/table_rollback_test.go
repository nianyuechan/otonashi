package minigames

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func seedSettleTable(t *testing.T, h *mgHarness) blackjackTable {
	t.Helper()
	return seedTableForTest(t, h, blackjackTable{
		State: "playing", Epoch: 5, Turn: 1,
		Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
		Players: []bjTablePlayer{
			{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♦", "9")}, Status: "stood"},
			{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "8")}, Status: "playing"},
		},
		Deck: []card{bjCard("♠", "2")}, DeckPos: 0, Deadline: h.now.Unix() - 1,
	})
}

func seedContinueTable(t *testing.T, h *mgHarness) blackjackTable {
	t.Helper()
	return seedTableForTest(t, h, blackjackTable{
		State: "playing", Epoch: 5, Turn: 0,
		Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
		Players: []bjTablePlayer{
			{UserID: mgUser, Name: "阿甲", Cards: []card{bjCard("♥", "10"), bjCard("♦", "9")}, Status: "playing"},
			{UserID: mgUser + 1, Name: "阿乙", Cards: []card{bjCard("♠", "10"), bjCard("♣", "8")}, Status: "playing"},
		},
		Deck: []card{bjCard("♠", "2"), bjCard("♣", "3")}, DeckPos: 0, Deadline: h.now.Unix() - 1,
	})
}

func mgMustNotContain(t *testing.T, text, banned string) {
	t.Helper()
	if strings.Contains(text, banned) {
		t.Fatalf("text unexpectedly contains %q: %s", banned, text)
	}
}

func countLogStage(logText, stage string) int {
	return strings.Count(logText, "stage="+stage)
}

func TestBlackjackTableTimeoutRollbackStatsAndBoundedRetries(t *testing.T) {
	t.Run("finished_rolls_back_without_stats_and_recovers", func(t *testing.T) {
		h := newMGHarness(t)
		seedSettleTable(t, h)
		h.sender.fail = errFake
		logs := captureMGSlog(t)
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		table, _ := readTableForTest(t, h, mgGroup)
		if table.State != "playing" || table.Epoch != 5 || table.Turn != 1 || table.TimeoutNote != "" {
			t.Fatalf("rolled back table = %+v", table)
		}
		if table.Players[1].Status != "playing" {
			t.Fatalf("rolled back player = %+v", table.Players[1])
		}
		timers := h.timers()
		if len(timers) != 1 || timers[0].Kind != "bj_table" || timers[0].Epoch != 5 || timers[0].Deadline != h.now.Unix()-1 || timers[0].Failures != 1 {
			t.Fatalf("timers after rollback = %+v", timers)
		}
		for _, user := range []int64{mgUser, mgUser + 1} {
			if raw, _ := loadRaw(context.Background(), h.store, bjStatsKey(mgAccount, user)); raw != nil {
				t.Fatalf("rolled back settlement wrote stats for %d: %s", user, raw)
			}
		}
		logText := logs.String()
		for _, want := range []string{"plugin=minigames", "stage=bj-table-timeout-notify", "kind=bj_table"} {
			mgMustContain(t, logText, want)
		}
		for _, banned := range []string{"9001", "7001", "3001", "fake failure"} {
			mgMustNotContain(t, logText, banned)
		}
		// Sender recovers: the next tick settles, sends the card and records stats.
		h.sender.fail = nil
		h.sender.clear()
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		final, _ := readTableForTest(t, h, mgGroup)
		if final.State != "finished" || len(h.timers()) != 0 {
			t.Fatalf("final table = %+v timers = %+v", final, h.timers())
		}
		if stats := readBJStats(t, h, mgUser); stats.Wins != 1 {
			t.Fatalf("stats p1 = %+v", stats)
		}
		if stats := readBJStats(t, h, mgUser+1); stats.Wins != 1 {
			t.Fatalf("stats p2 = %+v", stats)
		}
		messages := h.sender.snapshot()
		if len(messages) != 1 || !outgoingHasImageForTest(messages[0]) {
			t.Fatalf("recovered timeout message = %+v", messages)
		}
	})

	t.Run("continue_rolls_back_and_retries", func(t *testing.T) {
		h := newMGHarness(t)
		seedContinueTable(t, h)
		h.sender.fail = errFake
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		table, _ := readTableForTest(t, h, mgGroup)
		if table.State != "playing" || table.Epoch != 5 || table.Turn != 0 || table.Players[0].Status != "playing" || table.TimeoutNote != "" {
			t.Fatalf("rolled back continue table = %+v", table)
		}
		timers := h.timers()
		if len(timers) != 1 || timers[0].Epoch != 5 || timers[0].Failures != 1 {
			t.Fatalf("timers after continue rollback = %+v", timers)
		}
		h.sender.fail = nil
		h.sender.clear()
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		advanced, _ := readTableForTest(t, h, mgGroup)
		if advanced.State != "playing" || advanced.Epoch != 6 || advanced.Turn != 1 {
			t.Fatalf("advanced table = %+v", advanced)
		}
		timers = h.timers()
		if len(timers) != 1 || timers[0].Epoch != 6 || timers[0].Failures != 0 {
			t.Fatalf("timers after advance = %+v", timers)
		}
		messages := h.sender.snapshot()
		if len(messages) != 1 || !outgoingHasAtForTest(messages[0], mgUser+1) {
			t.Fatalf("advance message = %+v", messages)
		}
	})

	t.Run("bounded_exhausted_continue_commits", func(t *testing.T) {
		h := newMGHarness(t)
		seedContinueTable(t, h)
		h.sender.fail = errFake
		logs := captureMGSlog(t)
		for attempt := 1; attempt <= 2; attempt++ {
			if err := h.tick(); err != nil {
				t.Fatal(err)
			}
			table, _ := readTableForTest(t, h, mgGroup)
			if table.Epoch != 5 || table.Turn != 0 {
				t.Fatalf("attempt %d advanced despite rollback budget: %+v", attempt, table)
			}
			timers := h.timers()
			if len(timers) != 1 || timers[0].Epoch != 5 || timers[0].Failures != attempt {
				t.Fatalf("attempt %d timers = %+v", attempt, timers)
			}
		}
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		advanced, _ := readTableForTest(t, h, mgGroup)
		if advanced.State != "playing" || advanced.Epoch != 6 || advanced.Turn != 1 {
			t.Fatalf("exhausted continue state = %+v", advanced)
		}
		timers := h.timers()
		if len(timers) != 1 || timers[0].Epoch != 6 || timers[0].Failures != 0 {
			t.Fatalf("timer after exhausted continue = %+v", timers)
		}
		logText := logs.String()
		for _, want := range []string{"plugin=minigames", "stage=bj-table-timeout-rollback-exhausted", "kind=bj_table"} {
			mgMustContain(t, logText, want)
		}
		if got := countLogStage(logText, "bj-table-timeout-rollback-exhausted"); got != 1 {
			t.Fatalf("exhausted warn count = %d, want 1 (%s)", got, logText)
		}
		for _, banned := range []string{"fake failure", "9001", "7001", "3001"} {
			mgMustNotContain(t, logText, banned)
		}
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		if got := countLogStage(logs.String(), "bj-table-timeout-rollback-exhausted"); got != 1 {
			t.Fatalf("repeated exhausted warn count = %d, want 1", got)
		}
	})

	t.Run("bounded_exhausted_finished_commits_stats", func(t *testing.T) {
		h := newMGHarness(t)
		seedSettleTable(t, h)
		h.sender.fail = errFake
		logs := captureMGSlog(t)
		for attempt := 1; attempt <= 2; attempt++ {
			if err := h.tick(); err != nil {
				t.Fatal(err)
			}
			table, _ := readTableForTest(t, h, mgGroup)
			if table.State != "playing" || table.Epoch != 5 {
				t.Fatalf("attempt %d did not roll back: %+v", attempt, table)
			}
			for _, user := range []int64{mgUser, mgUser + 1} {
				if raw, _ := loadRaw(context.Background(), h.store, bjStatsKey(mgAccount, user)); raw != nil {
					t.Fatalf("attempt %d wrote rolled-back stats for %d", attempt, user)
				}
			}
		}
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		final, _ := readTableForTest(t, h, mgGroup)
		if final.State != "finished" || len(h.timers()) != 0 {
			t.Fatalf("exhausted finish state = %+v timers = %+v", final, h.timers())
		}
		if stats := readBJStats(t, h, mgUser); stats.Wins != 1 {
			t.Fatalf("exhausted committed stats p1 = %+v", stats)
		}
		if stats := readBJStats(t, h, mgUser+1); stats.Wins != 1 {
			t.Fatalf("exhausted committed stats p2 = %+v", stats)
		}
		logText := logs.String()
		for _, want := range []string{"plugin=minigames", "stage=bj-table-timeout-rollback-exhausted", "kind=bj_table"} {
			mgMustContain(t, logText, want)
		}
		if got := countLogStage(logText, "bj-table-timeout-rollback-exhausted"); got != 1 {
			t.Fatalf("exhausted warn count = %d, want 1", got)
		}
		for _, banned := range []string{"fake failure", "9001", "7001", "3001"} {
			mgMustNotContain(t, logText, banned)
		}
	})

	t.Run("guard_skips_rollback_on_player_only_change", func(t *testing.T) {
		h := newMGHarness(t)
		seedSettleTable(t, h)
		h.sender.fail = errFake
		var once sync.Once
		var hookErr error
		key := bjTableKey(mgAccount, mgGroup)
		h.sender.sendHook = func(sdk.Outgoing) error {
			once.Do(func() {
				raw, err := h.store.Get(context.Background(), key)
				if err != nil {
					hookErr = err
					return
				}
				table, ok := decodeBlackjackTable(raw)
				if !ok {
					hookErr = errors.New("decode table failed")
					return
				}
				table.Players[0].Name = "改名"
				encoded, err := json.Marshal(table)
				if err != nil {
					hookErr = err
					return
				}
				swapped, err := h.store.CompareAndSwap(context.Background(), key, raw, encoded, bjGameTTL)
				if err != nil || !swapped {
					hookErr = errors.New("concurrent table write failed")
				}
			})
			return nil
		}
		logs := captureMGSlog(t)
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		if hookErr != nil {
			t.Fatalf("concurrent write: %v", hookErr)
		}
		table, _ := readTableForTest(t, h, mgGroup)
		if table.State != "finished" || table.Players[0].Name != "改名" {
			t.Fatalf("rollback overwrote concurrent player change: %+v", table)
		}
		if len(h.timers()) != 0 {
			t.Fatalf("guard-skipped rollback restored timer: %+v", h.timers())
		}
		for _, user := range []int64{mgUser, mgUser + 1} {
			if raw, _ := loadRaw(context.Background(), h.store, bjStatsKey(mgAccount, user)); raw != nil {
				t.Fatalf("guard-skipped rollback wrote stats for %d", user)
			}
		}
		logText := logs.String()
		for _, want := range []string{"plugin=minigames", "stage=bj-table-timeout-rollback", "kind=bj_table"} {
			mgMustContain(t, logText, want)
		}
		for _, banned := range []string{"9001", "7001", "3001", "改名", "fake failure"} {
			mgMustNotContain(t, logText, banned)
		}
	})
}

func TestBlackjackTableTimeoutTotalBudgetReservesTextFallback(t *testing.T) {
	h := newMGHarnessWith(t, func(p *plugin) {
		p.itemBudget = 4 * time.Second
		p.notifyOverride = 2 * time.Second
		p.fallbackOverride = time.Second
		p.rollbackReserveOverride = time.Second
	})
	h.now = time.Now()
	seedSettleTable(t, h)
	h.renderer.blockUntilDone = true
	h.renderer.onBlockEnd = func() { h.now = time.Now() }
	started := time.Now()
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(started)
	itemBudget := 4 * time.Second
	fallbackBudget := time.Second
	if elapsed > itemBudget {
		t.Fatalf("single table timeout took %v, exceeds item budget %v", elapsed, itemBudget)
	}
	if renders := h.renderer.snapshot(); len(renders) != 1 {
		t.Fatalf("render attempts = %d, want 1", len(renders))
	}
	messages := h.sender.snapshot()
	if len(messages) != 1 || len(messages[0].Message) != 1 || messages[0].Message[0].Type != "text" {
		t.Fatalf("fallback messages = %+v, want one pure text message", messages)
	}
	mgMustContain(t, outgoingTextForTest(messages[0]), "【多人21点 · 全桌结算】")
	attempts := h.sender.attemptsSnapshot()
	if len(attempts) != 1 || !attempts[0].hasDeadline {
		t.Fatalf("attempts = %+v, want one fallback text attempt", attempts)
	}
	if !attempts[0].deadline.After(h.now) {
		t.Fatalf("fallback context expired after slow card render: now=%v attempt=%+v", h.now, attempts[0])
	}
	if remaining := attempts[0].deadline.Sub(h.now); remaining > fallbackBudget+time.Millisecond {
		t.Fatalf("fallback remaining budget = %v, want <= reserve %v", remaining, fallbackBudget)
	}
	if len(h.timers()) != 0 {
		t.Fatalf("timers after fallback delivery = %+v", h.timers())
	}
	if stats := readBJStats(t, h, mgUser); stats.Wins != 1 {
		t.Fatalf("stats after fallback delivery p1 = %+v", stats)
	}
}
