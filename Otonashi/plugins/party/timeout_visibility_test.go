package party

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// partyTTLStore records successful writes (with their TTL) on top of the
// in-memory harness store. It is test-local so the production behaviour and
// constants stay untouched.
type partyTTLStore struct {
	sdk.KVStore
	mu     sync.Mutex
	writes []partyTTLWrite
}

type partyTTLWrite struct {
	op  string
	key string
	ttl time.Duration
}

func (s *partyTTLStore) record(op, key string, ttl time.Duration) {
	s.mu.Lock()
	s.writes = append(s.writes, partyTTLWrite{op: op, key: key, ttl: ttl})
	s.mu.Unlock()
}

func (s *partyTTLStore) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	err := s.KVStore.Set(ctx, key, value, ttl)
	if err == nil {
		s.record("set", key, ttl)
	}
	return err
}

func (s *partyTTLStore) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	ok, err := s.KVStore.SetNX(ctx, key, value, ttl)
	if err == nil && ok {
		s.record("setnx", key, ttl)
	}
	return ok, err
}

func (s *partyTTLStore) CompareAndSwap(ctx context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	ok, err := s.KVStore.CompareAndSwap(ctx, key, expectedOld, newValue, ttl)
	if err == nil && ok {
		s.record("compare_and_swap", key, ttl)
	}
	return ok, err
}

func (s *partyTTLStore) lastWrite(key string) (partyTTLWrite, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := len(s.writes) - 1; index >= 0; index-- {
		if s.writes[index].key == key {
			return s.writes[index], true
		}
	}
	return partyTTLWrite{}, false
}

func (s *partyTTLStore) writeCount(key string) int {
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

func newVisibilityHarness(t *testing.T) (*harness, *partyTTLStore) {
	t.Helper()
	h := newHarness(t)
	h.installRenderer()
	h.names[10001] = "阿甲"
	h.names[10002] = "阿乙"
	h.names[10003] = "阿丙"
	return h, &partyTTLStore{KVStore: h.store}
}

func visibilityDispatch(t *testing.T, h *harness, store *partyTTLStore, user, group int64, text string) string {
	t.Helper()
	ctx := h.context(user, group, text)
	ctx.Store = store
	result, err := h.run(ctx)
	mustStop(t, result, err)
	return lastText(h.sender)
}

func visibilityTick(h *harness, store *partyTTLStore) error {
	task, ok := h.router.tasks["party.timers"]
	if !ok {
		h.t.Fatal("party.timers task is not registered")
	}
	taskCtx := h.taskContext()
	taskCtx.Store = store
	return task.fn(context.Background(), taskCtx)
}

// finishGuessByTimeout runs the real two-round timeout flow for a two-player
// guess game so the final timeout path writes a finished record and clears the
// player indexes. It returns the finished game plus the epoch/deadline of the
// last playing round for stale-timer checks.
func finishGuessByTimeout(t *testing.T, h *harness, store *partyTTLStore) (guessGame, timerItem) {
	t.Helper()
	h.p.guessBank = []string{"Apple", "Banana"}
	setupGuess(h, 10001, 10002)
	h.doSend(10001, "#开始你说我猜")
	playing := h.decodeGuess()
	if playing.State != "playing" || playing.Round != 1 || playing.MaxRounds != 2 {
		t.Fatalf("started guess game = %+v", playing)
	}
	h.now = h.now.Add(91 * time.Second)
	if err := visibilityTick(h, store); err != nil {
		t.Fatalf("first timeout tick: %v", err)
	}
	advanced := h.decodeGuess()
	if advanced.State != "playing" || advanced.Round != 2 {
		t.Fatalf("advanced guess game = %+v", advanced)
	}
	stale := timerItem{
		Kind: "guess", Key: gameKey("guess", testAccount, testGroup),
		Account: testAccount, Group: testGroup, Epoch: advanced.Epoch, Deadline: advanced.Deadline,
	}
	h.now = h.now.Add(91 * time.Second)
	if err := visibilityTick(h, store); err != nil {
		t.Fatalf("second timeout tick: %v", err)
	}
	finished := h.decodeGuess()
	if finished.State != "finished" {
		t.Fatalf("guess game after final timeout = %+v", finished)
	}
	return finished, stale
}

// finishTriviaByTimeout starts a two-player trivia game with a single-question
// deck and drives the real 20s timeout so one player is eliminated and the
// remaining player wins (finished_winner timeout path).
func finishTriviaByTimeout(t *testing.T, h *harness, store *partyTTLStore) (triviaGame, timerItem) {
	t.Helper()
	h.p.triviaBank = smallTriviaBank()[:1]
	setupTrivia(h, 10001, 10002)
	h.doSend(10001, "#开始一站到底")
	playing := h.decodeTrivia()
	if playing.State != "playing" || playing.Turn != 0 || playing.QuestionPos != 0 {
		t.Fatalf("started trivia game = %+v", playing)
	}
	stale := timerItem{
		Kind: "trivia", Key: gameKey("trivia", testAccount, testGroup),
		Account: testAccount, Group: testGroup, Epoch: playing.Epoch, Deadline: playing.Deadline,
	}
	h.now = h.now.Add(21 * time.Second)
	if err := visibilityTick(h, store); err != nil {
		t.Fatalf("trivia timeout tick: %v", err)
	}
	finished := h.decodeTrivia()
	if finished.State != "finished" {
		t.Fatalf("trivia game after timeout = %+v", finished)
	}
	return finished, stale
}

func TestTimeoutFinishedTTLVisibility(t *testing.T) {
	t.Run("guess_timeout_finished_within_window", func(t *testing.T) {
		h, store := newVisibilityHarness(t)
		finished, stale := finishGuessByTimeout(t, h, store)
		key := gameKey("guess", testAccount, testGroup)
		write, ok := store.lastWrite(key)
		if !ok || write.ttl != 25*time.Second {
			t.Fatalf("timeout-finished guess record TTL = %v (recorded=%v), want 25s", write.ttl, ok)
		}
		if len(h.timers()) != 0 {
			t.Fatalf("timers after finished timeout = %+v, want none", h.timers())
		}
		for _, user := range []int64{10001, 10002} {
			raw, err := h.store.Get(context.Background(), userKey("guess", testAccount, user))
			if !errors.Is(err, sdk.ErrKeyNotFound) || raw != nil {
				t.Fatalf("guess index for %d after timeout finish: raw=%q err=%v, want not found", user, raw, err)
			}
		}

		rawFinished := h.gameRaw("guess")
		writesBefore := store.writeCount(key)
		// Read-only and action commands during the 25s window must treat the
		// finished record as "no active game", never as an operable game.
		if got := visibilityDispatch(t, h, store, 10001, 0, "#看题目"); !strings.Contains(got, "你当前没有参与进行中的你说我猜对局。") {
			t.Fatalf("host #看题目 during window = %q", got)
		}
		if got := visibilityDispatch(t, h, store, 10002, 0, "#看题目"); !strings.Contains(got, "你当前没有参与进行中的你说我猜对局。") {
			t.Fatalf("player #看题目 during window = %q", got)
		}
		if got := visibilityDispatch(t, h, store, 10003, testGroup, "#加入你说我猜"); !strings.Contains(got, "当前没有你说我猜大厅，发送 #发起你说我猜 开一局吧。") {
			t.Fatalf("#加入 during window = %q", got)
		}
		if got := visibilityDispatch(t, h, store, 10001, testGroup, "#开始你说我猜"); !strings.Contains(got, "当前没有你说我猜大厅，发送 #发起你说我猜 开一局吧。") {
			t.Fatalf("#开始 during window = %q", got)
		}
		if got := visibilityDispatch(t, h, store, 10002, testGroup, "#猜 Apple"); !strings.Contains(got, "当前没有进行中的你说我猜对局，发送 #发起你说我猜 开一局吧。") {
			t.Fatalf("#猜 during window = %q", got)
		}
		if got := visibilityDispatch(t, h, store, 10001, testGroup, "#换词"); !strings.Contains(got, "当前没有进行中的你说我猜对局。") {
			t.Fatalf("#换词 during window = %q", got)
		}
		if got := visibilityDispatch(t, h, store, 10001, testGroup, "#跳过本词"); !strings.Contains(got, "当前没有进行中的你说我猜对局。") {
			t.Fatalf("#跳过本词 during window = %q", got)
		}
		if got := visibilityDispatch(t, h, store, 10001, testGroup, "#结束你说我猜"); !strings.Contains(got, "当前没有进行中的你说我猜对局。") {
			t.Fatalf("#结束你说我猜 during window = %q", got)
		}
		if store.writeCount(key) != writesBefore {
			t.Fatalf("read-only/action commands mutated finished game record during window")
		}
		if string(h.gameRaw("guess")) != string(rawFinished) {
			t.Fatalf("finished game bytes changed during window")
		}
		if finished.RoundID == "" {
			t.Fatal("finished game lost RoundID")
		}

		// Re-ticking with no timer and with a stale timer from the old playing
		// epoch must not re-settle or emit duplicate notifications.
		h.sender.clear()
		if err := visibilityTick(h, store); err != nil {
			t.Fatalf("empty re-tick: %v", err)
		}
		if h.sender.count() != 0 {
			t.Fatalf("empty re-tick sent %d messages, want 0", h.sender.count())
		}
		if err := upsertTimer(context.Background(), h.store, stale); err != nil {
			t.Fatalf("re-arm stale timer: %v", err)
		}
		if err := visibilityTick(h, store); err != nil {
			t.Fatalf("stale timer tick: %v", err)
		}
		if h.sender.count() != 0 {
			t.Fatalf("stale timer tick sent %d messages, want 0", h.sender.count())
		}
		if len(h.timers()) != 0 {
			t.Fatalf("timers after stale tick = %+v, want none", h.timers())
		}
		if store.writeCount(key) != writesBefore {
			t.Fatalf("duplicate/stale tick mutated finished game record")
		}
		if string(h.gameRaw("guess")) != string(rawFinished) {
			t.Fatalf("finished game bytes changed after duplicate/stale ticks")
		}

		// Reopening inside the window is allowed and overwrites the tombstone
		// with a fresh lobby (never revives the finished state).
		if got := visibilityDispatch(t, h, store, 10003, testGroup, "#发起你说我猜"); !strings.Contains(got, "已创建你说我猜大厅") {
			t.Fatalf("reopen inside window = %q", got)
		}
		reopened := h.decodeGuess()
		if reopened.State != "lobby" || reopened.Epoch != 1 || reopened.Host != 10003 || reopened.RoundID == finished.RoundID {
			t.Fatalf("reopened game = %+v (finished=%+v)", reopened, finished)
		}
	})

	t.Run("guess_record_absent_after_window", func(t *testing.T) {
		h, store := newVisibilityHarness(t)
		finished, _ := finishGuessByTimeout(t, h, store)
		key := gameKey("guess", testAccount, testGroup)
		// Simulate TTL expiry of the 25s tombstone (the exact TTL is asserted
		// above); the observable state after expiry is an absent key.
		if err := h.store.Delete(context.Background(), key); err != nil {
			t.Fatal(err)
		}
		if h.gameRaw("guess") != nil {
			t.Fatal("game record still present after simulated expiry")
		}
		rawBefore := h.gameRaw("guess")
		writesBefore := store.writeCount(key)
		for _, probe := range []struct {
			user, group int64
			text, want  string
		}{
			{10001, 0, "#看题目", "你当前没有参与进行中的你说我猜对局。"},
			{10002, 0, "#看题目", "你当前没有参与进行中的你说我猜对局。"},
			{10003, testGroup, "#加入你说我猜", "当前没有你说我猜大厅，发送 #发起你说我猜 开一局吧。"},
			{10001, testGroup, "#开始你说我猜", "当前没有你说我猜大厅，发送 #发起你说我猜 开一局吧。"},
			{10002, testGroup, "#猜 Apple", "当前没有进行中的你说我猜对局，发送 #发起你说我猜 开一局吧。"},
			{10001, testGroup, "#换词", "当前没有进行中的你说我猜对局。"},
			{10001, testGroup, "#跳过本词", "当前没有进行中的你说我猜对局。"},
			{10001, testGroup, "#结束你说我猜", "当前没有进行中的你说我猜对局。"},
		} {
			if got := visibilityDispatch(t, h, store, probe.user, probe.group, probe.text); !strings.Contains(got, probe.want) {
				t.Fatalf("after expiry %s = %q, want %q", probe.text, got, probe.want)
			}
		}
		if store.writeCount(key) != writesBefore || h.gameRaw("guess") != nil || string(rawBefore) != "" {
			t.Fatal("read-only commands after expiry unexpectedly wrote game record")
		}
		if got := visibilityDispatch(t, h, store, 10003, testGroup, "#发起你说我猜"); !strings.Contains(got, "已创建你说我猜大厅") {
			t.Fatalf("reopen after expiry = %q", got)
		}
		reopened := h.decodeGuess()
		if reopened.State != "lobby" || reopened.Host != 10003 || reopened.RoundID == finished.RoundID {
			t.Fatalf("reopened game after expiry = %+v", reopened)
		}
	})

	t.Run("guess_regular_abort_keeps_one_second_tombstone", func(t *testing.T) {
		h, store := newVisibilityHarness(t)
		h.p.guessBank = []string{"Apple", "Banana"}
		setupGuess(h, 10001, 10002)
		h.doSend(10001, "#开始你说我猜")
		if got := visibilityDispatch(t, h, store, 10001, testGroup, "#结束你说我猜"); !strings.Contains(got, "已结束本局你说我猜。") {
			t.Fatalf("abort reply = %q", got)
		}
		key := gameKey("guess", testAccount, testGroup)
		write, ok := store.lastWrite(key)
		if !ok || write.ttl != time.Second {
			t.Fatalf("regular abort finished record TTL = %v (recorded=%v), want 1s", write.ttl, ok)
		}
	})

	t.Run("trivia_timeout_finished_within_window", func(t *testing.T) {
		h, store := newVisibilityHarness(t)
		finished, stale := finishTriviaByTimeout(t, h, store)
		key := gameKey("trivia", testAccount, testGroup)
		write, ok := store.lastWrite(key)
		if !ok || write.ttl != 25*time.Second {
			t.Fatalf("timeout-finished trivia record TTL = %v (recorded=%v), want 25s", write.ttl, ok)
		}
		if len(h.timers()) != 0 {
			t.Fatalf("timers after finished timeout = %+v, want none", h.timers())
		}
		rawFinished := h.gameRaw("trivia")
		writesBefore := store.writeCount(key)
		if got := visibilityDispatch(t, h, store, 10003, testGroup, "#加入一站到底"); !strings.Contains(got, "当前没有一站到底大厅，发送 #发起一站到底 开一局吧。") {
			t.Fatalf("#加入一站到底 during window = %q", got)
		}
		if got := visibilityDispatch(t, h, store, 10001, testGroup, "#开始一站到底"); !strings.Contains(got, "当前没有一站到底大厅，发送 #发起一站到底 开一局吧。") {
			t.Fatalf("#开始一站到底 during window = %q", got)
		}
		if got := visibilityDispatch(t, h, store, 10002, testGroup, "#答 A"); !strings.Contains(got, "当前没有进行中的一站到底对局，发送 #发起一站到底 开一局吧。") {
			t.Fatalf("#答 during window = %q", got)
		}
		if got := visibilityDispatch(t, h, store, 10001, testGroup, "#结束一站到底"); !strings.Contains(got, "当前没有进行中的一站到底对局。") {
			t.Fatalf("#结束一站到底 during window = %q", got)
		}
		if store.writeCount(key) != writesBefore || string(h.gameRaw("trivia")) != string(rawFinished) {
			t.Fatal("read-only/action commands mutated finished trivia record during window")
		}

		h.sender.clear()
		if err := visibilityTick(h, store); err != nil {
			t.Fatalf("empty re-tick: %v", err)
		}
		if h.sender.count() != 0 {
			t.Fatalf("empty re-tick sent %d messages, want 0", h.sender.count())
		}
		if err := upsertTimer(context.Background(), h.store, stale); err != nil {
			t.Fatalf("re-arm stale timer: %v", err)
		}
		if err := visibilityTick(h, store); err != nil {
			t.Fatalf("stale timer tick: %v", err)
		}
		if h.sender.count() != 0 {
			t.Fatalf("stale timer tick sent %d messages, want 0", h.sender.count())
		}
		if len(h.timers()) != 0 || store.writeCount(key) != writesBefore || string(h.gameRaw("trivia")) != string(rawFinished) {
			t.Fatal("duplicate/stale tick mutated finished trivia record")
		}

		if got := visibilityDispatch(t, h, store, 10003, testGroup, "#发起一站到底"); !strings.Contains(got, "已创建一站到底大厅") {
			t.Fatalf("reopen inside window = %q", got)
		}
		reopened := h.decodeTrivia()
		if reopened.State != "lobby" || reopened.Epoch != 1 || reopened.Host != 10003 || reopened.RoundID == finished.RoundID {
			t.Fatalf("reopened trivia game = %+v (finished=%+v)", reopened, finished)
		}
	})

	t.Run("trivia_record_absent_after_window", func(t *testing.T) {
		h, store := newVisibilityHarness(t)
		finished, _ := finishTriviaByTimeout(t, h, store)
		key := gameKey("trivia", testAccount, testGroup)
		if err := h.store.Delete(context.Background(), key); err != nil {
			t.Fatal(err)
		}
		if h.gameRaw("trivia") != nil {
			t.Fatal("trivia record still present after simulated expiry")
		}
		writesBefore := store.writeCount(key)
		for _, probe := range []struct {
			user, group int64
			text, want  string
		}{
			{10003, testGroup, "#加入一站到底", "当前没有一站到底大厅，发送 #发起一站到底 开一局吧。"},
			{10001, testGroup, "#开始一站到底", "当前没有一站到底大厅，发送 #发起一站到底 开一局吧。"},
			{10002, testGroup, "#答 A", "当前没有进行中的一站到底对局，发送 #发起一站到底 开一局吧。"},
			{10001, testGroup, "#结束一站到底", "当前没有进行中的一站到底对局。"},
		} {
			if got := visibilityDispatch(t, h, store, probe.user, probe.group, probe.text); !strings.Contains(got, probe.want) {
				t.Fatalf("after expiry %s = %q, want %q", probe.text, got, probe.want)
			}
		}
		if store.writeCount(key) != writesBefore || h.gameRaw("trivia") != nil {
			t.Fatal("read-only commands after expiry unexpectedly wrote trivia record")
		}
		if got := visibilityDispatch(t, h, store, 10003, testGroup, "#发起一站到底"); !strings.Contains(got, "已创建一站到底大厅") {
			t.Fatalf("reopen after expiry = %q", got)
		}
		reopened := h.decodeTrivia()
		if reopened.State != "lobby" || reopened.Host != 10003 || reopened.RoundID == finished.RoundID {
			t.Fatalf("reopened trivia game after expiry = %+v", reopened)
		}
	})
}
