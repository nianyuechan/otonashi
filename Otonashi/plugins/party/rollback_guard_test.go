package party

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// TestPartyTimeoutRollbackGuardDetectsPlayerOnlyChange pins the rollback guard
// to the full game state: a write that changes only player data during the
// notification window must make the rollback skip instead of overwriting it.
func TestPartyTimeoutRollbackGuardDetectsPlayerOnlyChange(t *testing.T) {
	t.Run("guess_finished", func(t *testing.T) {
		h := newHarness(t)
		h.names[10001] = "阿甲"
		h.names[10002] = "阿乙"
		seedGuessFinishedTimeout(t, h)
		h.now = h.now.Add(91 * time.Second)
		h.sender.failAll = true
		var once sync.Once
		var hookErr error
		key := gameKey("guess", testAccount, testGroup)
		h.sender.sendHook = func(sdk.Outgoing) error {
			once.Do(func() {
				raw, err := h.store.Get(context.Background(), key)
				if err != nil {
					hookErr = err
					return
				}
				game, ok := decodeGuessGame(raw)
				if !ok {
					hookErr = errors.New("decode guess game failed")
					return
				}
				game.Players[0].Score = 7
				data, err := json.Marshal(game)
				if err != nil {
					hookErr = err
					return
				}
				swapped, err := h.store.CompareAndSwap(context.Background(), key, raw, data, activeGameTTL)
				if err != nil || !swapped {
					hookErr = errors.New("concurrent player write failed")
				}
			})
			return nil
		}
		logs := captureSlog(t)
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		if hookErr != nil {
			t.Fatalf("concurrent write: %v", hookErr)
		}
		after := h.decodeGuess()
		if after.State != "finished" {
			t.Fatalf("rollback overwrote the concurrent state: %+v", after)
		}
		if after.Players[0].Score != 7 {
			t.Fatalf("rollback lost concurrent player data: score=%d want 7", after.Players[0].Score)
		}
		if len(h.timers()) != 0 {
			t.Fatalf("guard-skipped rollback restored a stale timer: %+v", h.timers())
		}
		logText := logs.String()
		for _, want := range []string{"plugin=party", "stage=guess-timeout-rollback", "kind=guess"} {
			mustContain(t, logText, want)
		}
		for _, banned := range []string{"900001", "800001", "10001", "10002", "Apple", "fake send failure"} {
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
		h.now = h.now.Add(21 * time.Second)
		h.sender.failAll = true
		var once sync.Once
		var hookErr error
		key := gameKey("trivia", testAccount, testGroup)
		h.sender.sendHook = func(sdk.Outgoing) error {
			once.Do(func() {
				raw, err := h.store.Get(context.Background(), key)
				if err != nil {
					hookErr = err
					return
				}
				game, ok := decodeTriviaGame(raw)
				if !ok {
					hookErr = errors.New("decode trivia game failed")
					return
				}
				game.Players[0].Correct = 5
				game.Players[0].Name = "改名"
				data, err := json.Marshal(game)
				if err != nil {
					hookErr = err
					return
				}
				swapped, err := h.store.CompareAndSwap(context.Background(), key, raw, data, activeGameTTL)
				if err != nil || !swapped {
					hookErr = errors.New("concurrent player write failed")
				}
			})
			return nil
		}
		logs := captureSlog(t)
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		if hookErr != nil {
			t.Fatalf("concurrent write: %v", hookErr)
		}
		after := h.decodeTrivia()
		if after.State != "finished" {
			t.Fatalf("rollback overwrote the concurrent state: %+v", after)
		}
		if after.Players[0].Correct != 5 || after.Players[0].Name != "改名" {
			t.Fatalf("rollback lost concurrent player data: %+v", after.Players[0])
		}
		if len(h.timers()) != 0 {
			t.Fatalf("guard-skipped rollback restored a stale timer: %+v", h.timers())
		}
		logText := logs.String()
		for _, want := range []string{"plugin=party", "stage=trivia-timeout-rollback", "kind=trivia"} {
			mustContain(t, logText, want)
		}
		for _, banned := range []string{"900001", "800001", "10001", "10002", "改名", "fake send failure"} {
			mustNotContain(t, logText, banned)
		}
	})
}
