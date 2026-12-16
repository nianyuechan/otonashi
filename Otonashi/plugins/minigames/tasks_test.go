package minigames

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func captureMGSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buffer bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buffer, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buffer
}

func startSCForTest(t *testing.T, h *mgHarness, user, group int64) seecolorGame {
	t.Helper()
	result, err := h.dispatch(h.contextFor(user, group, "#给我点颜色看看", "阿甲", ""))
	mgMustStop(t, result, err)
	if group > 0 {
		return readSCGame(t, h, fmt.Sprintf("g:%d", group))
	}
	return readSCGame(t, h, fmt.Sprintf("p:%d", user))
}

func TestTimerIndexBoundsAndEpochGuard(t *testing.T) {
	store := newMGMemoryStore()
	ctx := context.Background()
	for index := 0; index < maxTimers; index++ {
		item := timerItem{
			Account: 1, Scope: fmt.Sprintf("g:%d", index+1), UserID: 1, Epoch: 1, Deadline: 10,
		}
		if err := upsertTimer(ctx, store, item); err != nil {
			t.Fatalf("upsert %d: %v", index, err)
		}
	}
	_, list, err := loadTimers(ctx, store)
	if err != nil || len(list) != maxTimers {
		t.Fatalf("loadTimers = %d, %v", len(list), err)
	}
	overflow := timerItem{Account: 1, Scope: "g:999999", UserID: 1, Epoch: 1, Deadline: 10}
	if err := upsertTimer(ctx, store, overflow); err == nil || !strings.Contains(err.Error(), "timer index full") {
		t.Fatalf("overflow error = %v", err)
	}
	if err := removeTimerIfEpoch(ctx, store, list[0]); err != nil {
		t.Fatal(err)
	}
	if err := upsertTimer(ctx, store, overflow); err != nil {
		t.Fatalf("upsert after removal: %v", err)
	}
	if err := upsertTimer(ctx, store, timerItem{Account: 1, Scope: "g:5", UserID: 2, Epoch: 2, Deadline: 20}); err != nil {
		t.Fatal(err)
	}
	if err := removeTimerIfEpoch(ctx, store, timerItem{Account: 1, Scope: "g:5", UserID: 2, Epoch: 1, Deadline: 20}); err != nil {
		t.Fatal(err)
	}
	_, list, err = loadTimers(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range list {
		if item.Scope == "g:5" {
			if item.Epoch != 2 {
				t.Fatalf("epoch guard failed: %+v", item)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("older epoch removed newer timer")
	}
	for _, invalid := range []timerItem{
		{Account: 0, Scope: "g:1", UserID: 1, Epoch: 1, Deadline: 1},
		{Account: 1, Scope: "bad", UserID: 1, Epoch: 1, Deadline: 1},
		{Account: 1, Scope: "g:0", UserID: 1, Epoch: 1, Deadline: 1},
		{Account: 1, Scope: "g:1", UserID: 0, Epoch: 1, Deadline: 1},
		{Account: 1, Scope: "g:1", UserID: 1, Epoch: 0, Deadline: 1},
		{Account: 1, Scope: "g:1", UserID: 1, Epoch: 1, Deadline: 0},
	} {
		if err := upsertTimer(ctx, store, invalid); err == nil {
			t.Fatalf("invalid timer accepted: %+v", invalid)
		}
	}
	if err := store.Set(ctx, timerIndexKey, []byte("{definitely-not-json"), time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadTimers(ctx, store); !errors.Is(err, errTimerIndexInvalid) {
		t.Fatalf("corrupt load error = %v", err)
	}

	h := newMGHarness(t)
	if err := h.store.Set(context.Background(), timerIndexKey, []byte("{definitely-not-json"), time.Hour); err != nil {
		t.Fatal(err)
	}
	logs := captureMGSlog(t)
	h.sender.clear()
	if err := h.tick(); err != nil {
		t.Fatalf("tick corrupt index: %v", err)
	}
	if h.sender.snapshot() != nil && len(h.sender.snapshot()) != 0 {
		t.Fatal("corrupt index sent messages")
	}
	if raw, _ := loadRaw(context.Background(), h.store, timerIndexKey); raw != nil {
		t.Fatal("corrupt timer index was not cleaned")
	}
	logText := logs.String()
	for _, want := range []string{"plugin=minigames", "stage=timers-load", "kind=seecolor"} {
		mgMustContain(t, logText, want)
	}
	for _, banned := range []string{"9001", "7001", "3001"} {
		if strings.Contains(logText, banned) {
			t.Fatalf("log leaked sensitive id %q: %s", banned, logText)
		}
	}
}

// newMGMemoryStore is a tiny sdk.KVStore used only by store/timer unit tests.
type mgMemoryStore struct {
	items map[string]mgMemItem
}

type mgMemItem struct {
	data    []byte
	expires time.Time
}

func newMGMemoryStore() *mgMemoryStore { return &mgMemoryStore{items: map[string]mgMemItem{}} }

func (m *mgMemoryStore) Get(_ context.Context, key string) ([]byte, error) {
	entry, ok := m.items[key]
	if !ok || (!entry.expires.IsZero() && time.Now().After(entry.expires)) {
		delete(m.items, key)
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), entry.data...), nil
}

func (m *mgMemoryStore) Set(_ context.Context, key string, data []byte, ttl time.Duration) error {
	entry := mgMemItem{data: append([]byte(nil), data...)}
	if ttl > 0 {
		entry.expires = time.Now().Add(ttl)
	}
	m.items[key] = entry
	return nil
}

func (m *mgMemoryStore) SetNX(ctx context.Context, key string, data []byte, ttl time.Duration) (bool, error) {
	if _, err := m.Get(ctx, key); err == nil {
		return false, nil
	}
	_ = m.Set(ctx, key, data, ttl)
	return true, nil
}

func (m *mgMemoryStore) CompareAndSwap(ctx context.Context, key string, old, newValue []byte, ttl time.Duration) (bool, error) {
	current, err := m.Get(ctx, key)
	if old == nil {
		if err == nil {
			return false, nil
		}
	} else if err != nil || !bytes.Equal(current, old) {
		return false, nil
	}
	_ = m.Set(ctx, key, newValue, ttl)
	return true, nil
}

func (m *mgMemoryStore) Delete(_ context.Context, key string) error {
	delete(m.items, key)
	return nil
}

func TestTickTimersBatchNilAndSwitches(t *testing.T) {
	h := newMGHarness(t)
	if err := h.p.tickTimers(context.Background(), nil); err != nil {
		t.Fatalf("nil task: %v", err)
	}
	if err := h.p.tickTimers(context.Background(), &sdk.TaskContext{}); err != nil {
		t.Fatalf("empty task: %v", err)
	}
	if err := h.tick(); err != nil {
		t.Fatalf("empty tick: %v", err)
	}
	for index := 0; index < timerBatch+1; index++ {
		item := timerItem{
			Account: mgAccount, Scope: fmt.Sprintf("g:%d", 50000+index),
			UserID: 1, Epoch: 1, Deadline: h.now.Unix() - 10,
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
		t.Fatalf("timers after first tick = %d, want 1", got)
	}
	if len(h.sender.snapshot()) != 0 {
		t.Fatal("stale timers sent messages")
	}
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if len(h.timers()) != 0 {
		t.Fatalf("timers after second tick = %d", len(h.timers()))
	}

	// Master switch off leaves timers untouched.
	stale := timerItem{Account: mgAccount, Scope: "g:61001", UserID: 1, Epoch: 1, Deadline: h.now.Unix() - 1}
	if err := upsertTimer(context.Background(), h.store, stale); err != nil {
		t.Fatal(err)
	}
	mgSetBool(h.cfg, "enabled", false)
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if len(h.timers()) != 1 {
		t.Fatal("master-off tick changed timers")
	}
	mgSetBool(h.cfg, "enabled", true)
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if len(h.timers()) != 0 {
		t.Fatal("re-enabled tick did not clear stale timer")
	}

	// seecolor_enabled=false drops the due timer without mutating the game.
	game := newSeeColorGame(h.p, mgAccount, "g:7001", mgGroup, mgUser, "阿甲", h.now.Unix())
	h.putJSON(scGameK("g:7001"), game, scGameTTL)
	if err := upsertTimer(context.Background(), h.store, timerItem{
		Account: mgAccount, Scope: "g:7001", UserID: mgUser, Epoch: game.Epoch, Deadline: h.now.Unix() - 1,
	}); err != nil {
		t.Fatal(err)
	}
	h.p.activeSC.set(mgAccount, "g:7001", h.now.Unix()+45, 4, h.now.Unix())
	mgSetBool(h.cfg, "seecolor_enabled", false)
	h.sender.clear()
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if len(h.timers()) != 0 || len(h.sender.snapshot()) != 0 {
		t.Fatalf("disabled seecolor tick timers=%d messages=%d", len(h.timers()), len(h.sender.snapshot()))
	}
	if _, _, ok := h.p.seeColorHint(mgAccount, "g:7001"); ok {
		t.Fatal("disabled seecolor tick left activeSC hint")
	}
	if after := readSCGame(t, h, "g:7001"); after.State != "playing" || after.Epoch != game.Epoch {
		t.Fatalf("disabled seecolor tick mutated state: %+v", after)
	}
}

func TestSeeColorTimeoutGroupCardLeaderboardAndOrigin(t *testing.T) {
	h := newMGHarness(t)
	original := enableSCBackground(h)
	game := startSCForTest(t, h, mgUser, mgGroup)
	result, err := h.dispatch(h.contextFor(mgUser, mgGroup, fmt.Sprintf("#块 %d", game.Target+1), "阿甲", ""))
	mgMustStop(t, result, err)
	afterAnswer := readSCGame(t, h, "g:7001")
	if afterAnswer.Level != 2 || afterAnswer.Epoch != 2 {
		t.Fatalf("after answer = %+v", afterAnswer)
	}
	h.now = h.now.Add(46 * time.Second)
	h.sender.clear()
	beforeRenders := len(h.renderer.snapshot())
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	finished := readSCGame(t, h, "g:7001")
	if finished.State != "finished" || len(h.timers()) != 0 {
		t.Fatalf("timeout state=%+v timers=%+v", finished, h.timers())
	}
	if _, _, ok := h.p.seeColorHint(mgAccount, "g:7001"); ok {
		t.Fatal("timeout left activeSC hint")
	}
	requests := h.renderer.snapshot()
	if len(requests) != beforeRenders+1 {
		t.Fatalf("result renders = %d, want %d", len(requests), beforeRenders+1)
	}
	req := requests[len(requests)-1]
	if req.Options.Height != scBoardCardHeight(1) || req.Options.Width != 760 || req.Options.CaptureSelector != ".card" {
		t.Fatalf("result card options = %+v", req.Options)
	}
	for _, want := range []string{"ROUND RESULT", "本局结算", "共通过 1 关", "本局最高 4 分", "阿甲", "4 分"} {
		mgMustContain(t, req.HTML, want)
	}
	out := h.sender.last()
	if out.MessageType != "group" || out.GroupID != mgGroup || out.AccountID != mgAccount {
		t.Fatalf("timeout out = %+v", out)
	}
	if len(out.Message) != 1 || out.Message[0].Type != "image" {
		t.Fatalf("timeout result message = %+v", out.Message)
	}
	// Task-sent card stores a group-scoped origin receipt.
	messageID := h.sender.lastMessageID()
	h.sender.clear()
	result, err = h.dispatch(h.quoteContext(messageID, mgUser, mgGroup, "#查看原图"))
	mgMustStop(t, result, err)
	if got := mgOutgoingImage(t, h.sender.last()); string(got) != string(original) {
		t.Fatal("timeout card origin bytes mismatch")
	}
	var board scBoard
	if !h.getJSON(scBoardKey(mgAccount, mgGroup), &board) {
		t.Fatal("board missing after timeout")
	}
	if entry := board[mgUser]; entry.Best != 4 || entry.Total != 4 || entry.Name != "阿甲" {
		t.Fatalf("board entry = %+v", entry)
	}
	var best scBest
	if !h.getJSON(scBestKey(mgAccount, mgUser), &best) || best.Best != 4 || best.Total != 4 {
		t.Fatalf("best = %+v", best)
	}

	// A further tick sends nothing more.
	h.sender.clear()
	beforeRenders = len(h.renderer.snapshot())
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if len(h.sender.snapshot()) != 0 || len(h.renderer.snapshot()) != beforeRenders {
		t.Fatal("completed timeout repeated notifications")
	}
}

func TestSeeColorTimeoutPrivateScopeIsolation(t *testing.T) {
	h := newMGHarness(t)
	original := enableSCBackground(h)
	game := startSCForTest(t, h, mgUser, 0)
	h.doSendPrivate(mgUser, fmt.Sprintf("#块 %d", game.Target+1))
	h.now = h.now.Add(46 * time.Second)
	h.sender.clear()
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	out := h.sender.last()
	if out.MessageType != "private" || out.UserID != mgUser || out.GroupID != 0 {
		t.Fatalf("private timeout out = %+v", out)
	}
	if len(out.Message) != 1 || out.Message[0].Type != "image" {
		t.Fatalf("private timeout message = %+v", out.Message)
	}
	if len(h.timers()) != 0 {
		t.Fatal("private timeout left timer")
	}
	if raw, _ := loadRaw(context.Background(), h.store, scBoardKey(mgAccount, mgGroup)); raw != nil {
		t.Fatalf("private game wrote group board: %s", raw)
	}
	var best scBest
	if !h.getJSON(scBestKey(mgAccount, mgUser), &best) || best.Best != 4 || best.Total != 4 {
		t.Fatalf("private best = %+v", best)
	}
	messageID := h.sender.lastMessageID()
	h.sender.clear()
	result, err := h.dispatch(h.quoteContext(messageID, mgUser, 0, "#查看原图"))
	mgMustStop(t, result, err)
	if got := mgOutgoingImage(t, h.sender.last()); string(got) != string(original) {
		t.Fatal("private timeout origin bytes mismatch")
	}
	h.sender.clear()
	result, err = h.dispatch(h.quoteContext(messageID, mgUser+1, 0, "#查看原图"))
	mgMustStop(t, result, err)
	if img := mgOutgoingImage(t, h.sender.last()); img != nil {
		t.Fatal("private timeout origin leaked to another user")
	}
}

func TestSeeColorStaleTimerCorruptGameAndSendFailureSanitized(t *testing.T) {
	t.Run("stale_epoch", func(t *testing.T) {
		h := newMGHarness(t)
		game := startSCForTest(t, h, mgUser, mgGroup)
		h.doSend(mgUser, fmt.Sprintf("#块 %d", game.Target+1))
		after := readSCGame(t, h, "g:7001")
		if after.Epoch != 2 || after.Level != 2 {
			t.Fatalf("after correct = %+v", after)
		}
		if err := upsertTimer(context.Background(), h.store, timerItem{
			Account: mgAccount, Scope: "g:7001", UserID: mgUser, Epoch: 1, Deadline: h.now.Unix() - 1,
		}); err != nil {
			t.Fatal(err)
		}
		h.sender.clear()
		beforeRenders := len(h.renderer.snapshot())
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		if len(h.timers()) != 0 || len(h.sender.snapshot()) != 0 || len(h.renderer.snapshot()) != beforeRenders {
			t.Fatalf("stale tick timers=%d msgs=%d renders=%d", len(h.timers()), len(h.sender.snapshot()), len(h.renderer.snapshot())-beforeRenders)
		}
		if still := readSCGame(t, h, "g:7001"); still.State != "playing" || still.Epoch != 2 || still.Level != 2 {
			t.Fatalf("stale timer mutated state: %+v", still)
		}
		if _, total, ok := h.p.seeColorHint(mgAccount, "g:7001"); !ok || total != 9 {
			t.Fatalf("stale timer cleared newer active hint: ok=%v total=%d", ok, total)
		}
	})

	t.Run("corrupt_game_index_cleaned", func(t *testing.T) {
		h := newMGHarness(t)
		h.p.activeSC.set(mgAccount, "g:7001", h.now.Unix()+45, 4, h.now.Unix())
		if err := h.store.Set(context.Background(), scGameK("g:7001"), []byte("{bad"), scGameTTL); err != nil {
			t.Fatal(err)
		}
		if err := upsertTimer(context.Background(), h.store, timerItem{
			Account: mgAccount, Scope: "g:7001", UserID: mgUser, Epoch: 1, Deadline: h.now.Unix() - 1,
		}); err != nil {
			t.Fatal(err)
		}
		logs := captureMGSlog(t)
		h.sender.clear()
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		if len(h.timers()) != 0 || len(h.sender.snapshot()) != 0 {
			t.Fatalf("corrupt game tick timers=%+v msgs=%d", h.timers(), len(h.sender.snapshot()))
		}
		if _, _, ok := h.p.seeColorHint(mgAccount, "g:7001"); ok {
			t.Fatal("corrupt game tick left activeSC hint")
		}
		logText := logs.String()
		mgMustContain(t, logText, "plugin=minigames")
		mgMustContain(t, logText, "stage=sc-timeout")
		mgMustContain(t, logText, "kind=seecolor")
		for _, banned := range []string{"9001", "7001", "3001", "bad"} {
			if strings.Contains(logText, banned) {
				t.Fatalf("log leaked %q: %s", banned, logText)
			}
		}
	})

	t.Run("image_send_failure_falls_back_to_text", func(t *testing.T) {
		h := newMGHarness(t)
		game := startSCForTest(t, h, mgUser, mgGroup)
		h.doSend(mgUser, fmt.Sprintf("#块 %d", game.Target+1))
		h.now = h.now.Add(46 * time.Second)
		h.sender.clear()
		h.sender.failQueue = []error{errors.New("SECRET-TOKEN-xyz 9001 3001")}
		logs := captureMGSlog(t)
		if err := h.tick(); err != nil {
			t.Fatalf("tick with image-only failing sender: %v", err)
		}
		finished := readSCGame(t, h, "g:7001")
		if finished.State != "finished" || len(h.timers()) != 0 {
			t.Fatalf("state/timers after image failure fallback: %+v %+v", finished, h.timers())
		}
		if _, _, ok := h.p.seeColorHint(mgAccount, "g:7001"); ok {
			t.Fatal("image failure fallback left activeSC hint")
		}
		var board scBoard
		if !h.getJSON(scBoardKey(mgAccount, mgGroup), &board) || board[mgUser].Best != 4 {
			t.Fatalf("board not written on image failure: %+v", board)
		}
		messages := h.sender.snapshot()
		if len(messages) != 1 || len(messages[0].Message) != 1 || messages[0].Message[0].Type != "text" {
			t.Fatalf("fallback messages = %+v, want one pure text message", messages)
		}
		text := outgoingTextForTest(messages[0])
		for _, want := range []string{"【找色差 · 本局结算】", "本局最高 4 分", "阿甲", "4 分"} {
			mgMustContain(t, text, want)
		}
		logText := logs.String()
		mgMustContain(t, logText, "plugin=minigames")
		mgMustContain(t, logText, "stage=sc-timeout-notify")
		mgMustContain(t, logText, "kind=seecolor")
		if got := strings.Count(logText, "stage=sc-timeout-notify"); got != 1 {
			t.Fatalf("image-only failure warn count = %d, want 1 (%s)", got, logText)
		}
		for _, banned := range []string{"SECRET-TOKEN", "9001", "3001", "7001"} {
			if strings.Contains(logText, banned) {
				t.Fatalf("log leaked %q: %s", banned, logText)
			}
		}
	})

	t.Run("all_send_failure_sanitized", func(t *testing.T) {
		h := newMGHarness(t)
		game := startSCForTest(t, h, mgUser, mgGroup)
		h.doSend(mgUser, fmt.Sprintf("#块 %d", game.Target+1))
		h.now = h.now.Add(46 * time.Second)
		h.sender.fail = errors.New("SECRET-TOKEN-xyz 9001 3001")
		logs := captureMGSlog(t)
		if err := h.tick(); err != nil {
			t.Fatalf("tick with failing sender: %v", err)
		}
		if finished := readSCGame(t, h, "g:7001"); finished.State != "finished" {
			t.Fatalf("state not finished despite send failure: %+v", finished)
		}
		if len(h.timers()) != 0 {
			t.Fatalf("timers remain after send failure: %+v", h.timers())
		}
		var board scBoard
		if !h.getJSON(scBoardKey(mgAccount, mgGroup), &board) || board[mgUser].Best != 4 {
			t.Fatalf("board not written on send failure: %+v", board)
		}
		logText := logs.String()
		mgMustContain(t, logText, "plugin=minigames")
		mgMustContain(t, logText, "stage=sc-timeout-notify")
		mgMustContain(t, logText, "kind=seecolor")
		for _, banned := range []string{"SECRET-TOKEN", "9001", "3001", "7001"} {
			if strings.Contains(logText, banned) {
				t.Fatalf("log leaked %q: %s", banned, logText)
			}
		}
	})
}

func TestSeeColorRenderTimeDoesNotConsumeDeadline(t *testing.T) {
	advancingOutcome := func(h *mgHarness) {
		h.renderer.outcome = func(request sdk.RenderRequest) sdk.RenderOutcome {
			h.now = h.now.Add(2 * time.Second)
			return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: mgPNG(), Width: request.Options.Width, Height: request.Options.Height, Format: "png"}}
		}
	}
	t.Run("start", func(t *testing.T) {
		h := newMGHarness(t)
		advancingOutcome(h)
		h.doSend(mgUser, "#给我点颜色看看")
		renderAfter := h.now
		game := readSCGame(t, h, "g:7001")
		if game.Deadline != renderAfter.Unix()+45 {
			t.Fatalf("start deadline = %d, want renderAfter+45 = %d", game.Deadline, renderAfter.Unix()+45)
		}
		timers := h.timers()
		if len(timers) != 1 || timers[0].Deadline != game.Deadline {
			t.Fatalf("start timer = %+v, deadline=%d", timers, game.Deadline)
		}
		// One second before the new deadline must not expire early.
		h.now = renderAfter.Add(44 * time.Second)
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		if still := readSCGame(t, h, "g:7001"); still.State != "playing" {
			t.Fatalf("expired one second early: %+v", still)
		}
		h.now = renderAfter.Add(45 * time.Second)
		if err := h.tick(); err != nil {
			t.Fatal(err)
		}
		if finished := readSCGame(t, h, "g:7001"); finished.State != "finished" {
			t.Fatalf("did not expire at adjusted deadline: %+v", finished)
		}
	})

	t.Run("guess_advance", func(t *testing.T) {
		h := newMGHarness(t)
		startSCForTest(t, h, mgUser, mgGroup)
		game := readSCGame(t, h, "g:7001")
		h.now = h.now.Add(5 * time.Second)
		advancingOutcome(h)
		h.doSend(mgUser, fmt.Sprintf("#块 %d", game.Target+1))
		renderAfter := h.now
		next := readSCGame(t, h, "g:7001")
		want := renderAfter.Unix() + seeColorIdleSeconds(next.Side)
		if next.Deadline != want || next.Side != 3 {
			t.Fatalf("guess deadline = %d, want %d (next=%+v)", next.Deadline, want, next)
		}
		if timers := h.timers(); len(timers) != 1 || timers[0].Deadline != want {
			t.Fatalf("guess timer = %+v, want deadline %d", timers, want)
		}
	})
}

func TestSeeColorHighSideIdleTimeoutIsSixtySeconds(t *testing.T) {
	h := newMGHarness(t)
	// Level 8 => 9x9 (81 blocks) uses the 60 second idle window.
	game := seecolorGame{
		RoundID: "sc-high60-1", State: "playing", Epoch: 1, Account: mgAccount, Scope: "g:7001",
		GroupID: mgGroup, OwnerID: mgUser, Level: 8, Side: 9,
		Base: [3]uint8{96, 128, 112}, Diff: [3]uint8{110, 142, 119}, Target: 0,
		Deadline: h.now.Unix() + seeColorIdleSeconds(9),
		Scores:   map[int64]int{}, Names: map[int64]string{},
	}
	if game.Deadline != h.now.Unix()+60 {
		t.Fatalf("high-side deadline = %d, want now+60", game.Deadline)
	}
	h.putJSON(scGameK("g:7001"), game, scGameTTL)
	if err := upsertTimer(context.Background(), h.store, timerItem{
		Account: mgAccount, Scope: "g:7001", UserID: mgUser, Epoch: game.Epoch, Deadline: game.Deadline,
	}); err != nil {
		t.Fatal(err)
	}
	h.now = h.now.Add(46 * time.Second)
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if still := readSCGame(t, h, "g:7001"); still.State != "playing" {
		t.Fatalf("9x9 expired before 60s: %+v", still)
	}
	h.now = h.now.Add(14 * time.Second)
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if finished := readSCGame(t, h, "g:7001"); finished.State != "finished" {
		t.Fatalf("9x9 did not expire at 60s: %+v", finished)
	}
}
