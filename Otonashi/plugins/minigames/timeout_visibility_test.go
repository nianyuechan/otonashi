package minigames

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// mgTTLStore records successful writes (with their TTL) on top of the harness
// KVStore so tests can assert the 25s timeout-finished visibility window
// without changing production constants or behaviour.
type mgTTLStore struct {
	sdk.KVStore
	mu     sync.Mutex
	writes []mgTTLWrite
}

type mgTTLWrite struct {
	op  string
	key string
	ttl time.Duration
}

func (s *mgTTLStore) record(op, key string, ttl time.Duration) {
	s.mu.Lock()
	s.writes = append(s.writes, mgTTLWrite{op: op, key: key, ttl: ttl})
	s.mu.Unlock()
}

func (s *mgTTLStore) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	err := s.KVStore.Set(ctx, key, value, ttl)
	if err == nil {
		s.record("set", key, ttl)
	}
	return err
}

func (s *mgTTLStore) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	ok, err := s.KVStore.SetNX(ctx, key, value, ttl)
	if err == nil && ok {
		s.record("setnx", key, ttl)
	}
	return ok, err
}

func (s *mgTTLStore) CompareAndSwap(ctx context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	ok, err := s.KVStore.CompareAndSwap(ctx, key, expectedOld, newValue, ttl)
	if err == nil && ok {
		s.record("compare_and_swap", key, ttl)
	}
	return ok, err
}

func (s *mgTTLStore) lastWrite(key string) (mgTTLWrite, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := len(s.writes) - 1; index >= 0; index-- {
		if s.writes[index].key == key {
			return s.writes[index], true
		}
	}
	return mgTTLWrite{}, false
}

func (s *mgTTLStore) writeCount(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, write := range s.writes {
		if write.key == key {
			count++
		}
	}
	return count
}

func mgVisibilityLastText(h *mgHarness) string {
	return mgOutgoingText(h.sender.last())
}

// seedVisibilitySettleTable seeds the same two-player playing table used by
// the timeout rollback tests: player one already stood on 19, player two is on
// 18 and due for the timeout auto-stand, dealer has 17. The timeout settlement
// therefore records one win for each player.
func seedVisibilitySettleTable(t *testing.T, h *mgHarness) blackjackTable {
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

// finishTableByTimeout drives the real table timeout settlement and returns
// the harness, the TTL recorder, and the finished table epoch.
func finishTableByTimeout(t *testing.T) (*mgHarness, *mgTTLStore, uint64) {
	t.Helper()
	h := newMGHarness(t)
	recorder := &mgTTLStore{KVStore: h.store}
	h.store = recorder
	seedVisibilitySettleTable(t, h)
	if err := h.tick(); err != nil {
		t.Fatalf("timeout tick: %v", err)
	}
	table, ok := readTableForTest(t, h, mgGroup)
	if !ok || table.State != "finished" {
		t.Fatalf("table after timeout = %+v (present=%v)", table, ok)
	}
	return h, recorder, table.Epoch
}

func TestTimeoutFinishedTTLVisibility(t *testing.T) {
	t.Run("table_timeout_finished_within_window", func(t *testing.T) {
		h, recorder, finishedEpoch := finishTableByTimeout(t)
		key := bjTableKey(mgAccount, mgGroup)
		write, ok := recorder.lastWrite(key)
		if !ok || write.ttl != 25*time.Second {
			t.Fatalf("timeout-finished table record TTL = %v (recorded=%v), want 25s", write.ttl, ok)
		}
		if got := h.timers(); len(got) != 0 {
			t.Fatalf("timers after finished timeout = %+v, want none", got)
		}
		for _, user := range []int64{mgUser, mgUser + 1} {
			stats := readBJStats(t, h, user)
			if stats.Wins != 1 || stats.Losses != 0 || stats.Draws != 0 {
				t.Fatalf("stats for %d after timeout = %+v, want 1 win", user, stats)
			}
		}

		rawBefore, err := loadRaw(context.Background(), h.store, key)
		if err != nil || rawBefore == nil {
			t.Fatalf("finished table raw before reads: raw=%v err=%v", rawBefore, err)
		}
		writesBefore := recorder.writeCount(key)

		// Every table command during the 25s window must treat the finished
		// record as "no active table", never as an operable table.
		h.doSend(mgUser+2, "#加入21点")
		mgMustContain(t, mgVisibilityLastText(h), "当前没有多人21点大厅，发送 #多人21点 开一桌吧。")
		h.doSend(mgUser, "#开始21点")
		mgMustContain(t, mgVisibilityLastText(h), "当前没有多人21点大厅，发送 #多人21点 开一桌吧。")
		h.doSend(mgUser, "#结束多人21点")
		mgMustContain(t, mgVisibilityLastText(h), bjTableNoActive)
		h.doSend(mgUser, "#叫牌")
		mgMustContain(t, mgVisibilityLastText(h), "当前没有进行中的21点对局，发送 #21点 开局。")
		h.doSend(mgUser+1, "#停牌")
		mgMustContain(t, mgVisibilityLastText(h), "当前没有进行中的21点对局，发送 #21点 开局。")
		// #21点战绩 reads the independent stats key, which remains visible
		// within the window exactly as it does after the table record expires.
		h.doSend(mgUser, "#21点战绩")
		mgMustContain(t, mgVisibilityLastText(h), "胜场 1 · 败场 0 · 平局 0")
		h.doSend(mgUser+1, "#21点战绩")
		mgMustContain(t, mgVisibilityLastText(h), "胜场 1 · 败场 0 · 平局 0")
		if recorder.writeCount(key) != writesBefore {
			t.Fatal("table commands during window mutated finished table record")
		}
		rawAfter, err := loadRaw(context.Background(), h.store, key)
		if err != nil || string(rawAfter) != string(rawBefore) {
			t.Fatalf("finished table bytes changed during window: err=%v", err)
		}

		// Re-ticking with no timer and with a stale timer from the old playing
		// epoch must not re-settle or double-count stats.
		h.sender.clear()
		if err := h.tick(); err != nil {
			t.Fatalf("empty re-tick: %v", err)
		}
		if got := len(h.sender.snapshot()); got != 0 {
			t.Fatalf("empty re-tick sent %d messages, want 0", got)
		}
		stale := timerItem{
			Kind: "bj_table", Account: mgAccount, Scope: fmt.Sprintf("g:%d", mgGroup),
			UserID: mgUser + 1, Epoch: 5, Deadline: h.now.Unix() - 1,
		}
		if err := upsertTimer(context.Background(), h.store, stale); err != nil {
			t.Fatalf("re-arm stale timer: %v", err)
		}
		h.sender.clear()
		if err := h.tick(); err != nil {
			t.Fatalf("stale timer tick: %v", err)
		}
		if got := len(h.sender.snapshot()); got != 0 {
			t.Fatalf("stale timer tick sent %d messages, want 0", got)
		}
		if got := h.timers(); len(got) != 0 {
			t.Fatalf("timers after stale tick = %+v, want none", got)
		}
		if recorder.writeCount(key) != writesBefore {
			t.Fatal("duplicate/stale tick mutated finished table record")
		}
		for _, user := range []int64{mgUser, mgUser + 1} {
			if stats := readBJStats(t, h, user); stats.Wins != 1 {
				t.Fatalf("duplicate/stale tick changed stats for %d: %+v", user, stats)
			}
		}

		// Reopening inside the window creates a fresh lobby and overwrites the
		// tombstone with the next epoch.
		h.doSend(mgUser+2, "#多人21点")
		mgMustContain(t, mgVisibilityLastText(h), "已创建多人21点牌桌")
		reopened, ok := readTableForTest(t, h, mgGroup)
		if !ok || reopened.State != "lobby" || reopened.Epoch != finishedEpoch+1 || reopened.Host != mgUser+2 {
			t.Fatalf("reopened table = %+v (present=%v, finishedEpoch=%d)", reopened, ok, finishedEpoch)
		}
	})

	t.Run("table_record_absent_after_window", func(t *testing.T) {
		h, recorder, finishedEpoch := finishTableByTimeout(t)
		key := bjTableKey(mgAccount, mgGroup)
		// Simulate TTL expiry of the 25s tombstone (exact TTL asserted above);
		// the observable state after expiry is an absent table key.
		if err := h.store.Delete(context.Background(), key); err != nil {
			t.Fatal(err)
		}
		if _, ok := readTableForTest(t, h, mgGroup); ok {
			t.Fatal("table record still present after simulated expiry")
		}
		writesBefore := recorder.writeCount(key)
		h.doSend(mgUser+2, "#加入21点")
		mgMustContain(t, mgVisibilityLastText(h), "当前没有多人21点大厅，发送 #多人21点 开一桌吧。")
		h.doSend(mgUser, "#开始21点")
		mgMustContain(t, mgVisibilityLastText(h), "当前没有多人21点大厅，发送 #多人21点 开一桌吧。")
		h.doSend(mgUser, "#结束多人21点")
		mgMustContain(t, mgVisibilityLastText(h), bjTableNoActive)
		h.doSend(mgUser, "#叫牌")
		mgMustContain(t, mgVisibilityLastText(h), "当前没有进行中的21点对局，发送 #21点 开局。")
		h.doSend(mgUser+1, "#停牌")
		mgMustContain(t, mgVisibilityLastText(h), "当前没有进行中的21点对局，发送 #21点 开局。")
		// Stats are stored under their own key (TTL 0) and stay visible after
		// the table tombstone disappears; repeated reads never mutate them.
		for _, user := range []int64{mgUser, mgUser + 1} {
			h.doSend(user, "#21点战绩")
			mgMustContain(t, mgVisibilityLastText(h), "胜场 1 · 败场 0 · 平局 0")
			if stats := readBJStats(t, h, user); stats.Wins != 1 {
				t.Fatalf("stats for %d after expiry = %+v", user, stats)
			}
		}
		if recorder.writeCount(key) != writesBefore {
			t.Fatal("table commands after expiry unexpectedly wrote table record")
		}
		if _, ok := readTableForTest(t, h, mgGroup); ok {
			t.Fatal("table record reappeared after read-only commands")
		}
		// Reopening after expiry starts from epoch 1 because no tombstone remains.
		h.doSend(mgUser+2, "#多人21点")
		mgMustContain(t, mgVisibilityLastText(h), "已创建多人21点牌桌")
		reopened, ok := readTableForTest(t, h, mgGroup)
		if !ok || reopened.State != "lobby" || reopened.Epoch != 1 || reopened.Host != mgUser+2 || reopened.Epoch == finishedEpoch {
			t.Fatalf("reopened table after expiry = %+v (present=%v, finishedEpoch=%d)", reopened, ok, finishedEpoch)
		}
		if !strings.Contains(bjTableKey(mgAccount, mgGroup), "minigames:bj:table:") {
			t.Fatal("unexpected table key format")
		}
	})
}
