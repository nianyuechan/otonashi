package idiom

import (
	"context"
	"encoding/json"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unicode/utf8"
)

type sink struct {
	sdk.Sender
	winners atomic.Int32
}

func (s *sink) SendMessage(_ context.Context, m sdk.Outgoing) (sdk.SendResult, error) {
	if m.Message[0].Type == "at" {
		s.winners.Add(1)
	}
	return sdk.SendResult{}, nil
}
func TestOneWinner(t *testing.T) {
	if len(puzzles) != 32 {
		t.Fatalf("puzzle count = %d, want 32", len(puzzles))
	}
	seen := map[string]bool{}
	clues := map[string]bool{}
	for _, q := range puzzles {
		if seen[q.answer] || clues[q.clue] || strings.TrimSpace(q.clue) == "" || utf8.RuneCountInString(q.answer) != 4 {
			t.Fatal(q)
		}
		seen[q.answer] = true
		clues[q.clue] = true
	}
	store := storage.NewMemory().Scope(PluginID)
	s := &sink{}
	run := func(u int64, cmd string) {
		_, err := play(t.Context(), &sdk.Context{Runtime: sdk.RuntimeContext{AccountID: 1}, Sender: s, Store: store, Event: &sdk.Event{UserID: u, GroupID: 2, Message: []sdk.Segment{sdk.Text(cmd)}}})
		if err != nil {
			t.Error(err)
		}
	}
	run(1, "#猜成语")
	run(2, "#成语答案")
	run(2, "#猜成语 一二三四")
	raw, err := store.Get(t.Context(), "round:1:2")
	var game round
	if err != nil || json.Unmarshal(raw, &game) != nil || game.Host != 1 || game.Closed {
		t.Fatal("round disappeared")
	}
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() { run(int64(i+2), "#猜成语 "+puzzles[game.Puzzle].answer) })
	}
	wg.Wait()
	if s.winners.Load() != 1 {
		t.Fatal("wrong winner count")
	}
}
