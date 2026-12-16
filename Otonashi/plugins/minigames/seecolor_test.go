package minigames

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func scGameK(scope string) string { return scGameKey(mgAccount, scope) }

func readSCGame(t *testing.T, h *mgHarness, scope string) seecolorGame {
	t.Helper()
	var game seecolorGame
	if !h.getJSON(scGameK(scope), &game) {
		t.Fatalf("missing seecolor game at %s", scGameK(scope))
	}
	return game
}

func enableSCBackground(h *mgHarness) []byte {
	original := mgPNG()
	h.bgEnabled = true
	h.bg = BackgroundImage{URI: mgDataURI(original), Original: original, OriginalMIME: "image/png"}
	return original
}

func TestSeeColorColorsAndProgressModel(t *testing.T) {
	wantDelta := map[int]int{
		1: 46, 2: 43, 3: 40, 4: 37, 5: 34, 6: 31, 7: 28, 8: 25, 9: 22, 10: 19,
		11: 18, 12: 17, 13: 16, 14: 15, 15: 14, 16: 13, 17: 12, 18: 12, 20: 12, 30: 12,
	}
	for level, want := range wantDelta {
		if got := seeColorDelta(level); got != want {
			t.Fatalf("seeColorDelta(%d) = %d, want %d", level, got, want)
		}
	}
	wantSide := map[int]int{
		1: 2, 2: 3, 3: 4, 4: 5, 5: 6, 6: 7, 7: 8, 8: 9, 9: 10, 10: 11,
		11: 12, 12: 13, 13: 14, 14: 15, 15: 16, 16: 16, 20: 16,
	}
	for level, want := range wantSide {
		if got := seeColorSide(level); got != want {
			t.Fatalf("seeColorSide(%d) = %d, want %d", level, got, want)
		}
	}
	if seeColorIdleSeconds(2) != 45 || seeColorIdleSeconds(8) != 45 || seeColorIdleSeconds(9) != 60 || seeColorIdleSeconds(16) != 60 {
		t.Fatalf("seeColorIdleSeconds mismatch: %d %d %d %d", seeColorIdleSeconds(2), seeColorIdleSeconds(8), seeColorIdleSeconds(9), seeColorIdleSeconds(16))
	}
	h := newMGHarness(t)
	modesSeen := map[int]bool{}
	for level := 1; level <= 25; level++ {
		side := seeColorSide(level)
		for i := 0; i < 40; i++ {
			base, diff, target := h.p.generateColors(level, side)
			if base == diff {
				t.Fatalf("level %d generated identical base/diff %v", level, base)
			}
			if target < 0 || target >= side*side {
				t.Fatalf("level %d target = %d out of range %d", level, target, side*side)
			}
			for ch := 0; ch < 3; ch++ {
				if base[ch] < 70 || base[ch] > 185 {
					t.Fatalf("base channel %d = %d outside safe range", ch, base[ch])
				}
			}
			delta := seeColorDelta(level)
			maxDiff := 0
			diffChannels := 0
			euclideanSq := 0
			var pattern [3]int
			for ch := 0; ch < 3; ch++ {
				diffValue := int(diff[ch]) - int(base[ch])
				pattern[ch] = diffValue
				if diffValue < 0 {
					diffValue = -diffValue
				}
				if diffValue != 0 {
					diffChannels++
				}
				if diffValue > maxDiff {
					maxDiff = diffValue
				}
				euclideanSq += diffValue * diffValue
			}
			if diffChannels < 2 {
				t.Fatalf("level %d changed %d channels, want >= 2 (base %v diff %v)", level, diffChannels, base, diff)
			}
			greenDiff := int(diff[1]) - int(base[1])
			if greenDiff < 0 {
				greenDiff = -greenDiff
			}
			if greenDiff != delta {
				t.Fatalf("level %d green diff = %d, want full delta %d", level, greenDiff, delta)
			}
			if maxDiff != delta {
				t.Fatalf("level %d max channel diff = %d, want %d", level, maxDiff, delta)
			}
			if euclideanSq < 2*delta*delta {
				t.Fatalf("level %d euclidean^2 = %d, want >= %d", level, euclideanSq, 2*delta*delta)
			}
			absPattern := [3]int{33, 33, 33}
			for ch := 0; ch < 3; ch++ {
				v := pattern[ch]
				if v < 0 {
					v = -v
				}
				absPattern[ch] = v
			}
			// Record relative mode shape to confirm all 5 mode shapes can occur.
			half := delta / 2
			if half < 1 {
				half = 1
			}
			for modeIndex, mode := range [][3]int{
				{delta, delta, half}, {half, delta, delta},
				{delta, delta, 0}, {0, delta, delta}, {delta, delta, delta},
			} {
				if absPattern == mode {
					modesSeen[modeIndex] = true
				}
			}
		}
	}
	if len(modesSeen) != 5 {
		t.Fatalf("multi-channel modes covered = %d, want 5 (%v)", len(modesSeen), modesSeen)
	}
	if seeColorIdleSeconds(9) <= seeColorIdleSeconds(8) {
		t.Fatal("high-side idle timeout should be larger")
	}
}

func TestSeeColorAcceptRawNumberAndActiveHints(t *testing.T) {
	h := newMGHarness(t)
	game := startSCForTest(t, h, mgUser, mgGroup)
	wrong := 1
	for index := 0; index < 4; index++ {
		if index != game.Target {
			wrong = index + 1
			break
		}
	}
	h.sender.clear()
	// Out-of-range raw number on an active 2x2 table: silent, zero KV Get.
	counting := &countingMGStore{KVStore: h.store}
	ctx := h.contextFor(mgUser+1, mgGroup, "58", "", "")
	ctx.Store = counting
	decision, err := h.accept(context.Background(), ctx)
	if err != nil || decision != sdk.AcceptNextPlugin || counting.gets != 0 || len(h.sender.snapshot()) != 0 {
		t.Fatalf("active out-of-range raw = %v,%v gets=%d msgs=%d", decision, err, counting.gets, len(h.sender.snapshot()))
	}
	// Non-numbers, zero, >256, leading zero and empty/at-only are ignored with zero KV Get.
	for _, text := range []string{"hello", "0", "257", "1000", "1a", "05", "", " 58 "} {
		if text == " 58 " {
			continue // CommandText trims whitespace and "58" is intentionally active below.
		}
		counting.gets = 0
		h.sender.clear()
		ctx = h.contextFor(mgUser+1, mgGroup, text, "", "")
		ctx.Store = counting
		decision, err = h.accept(context.Background(), ctx)
		if err != nil || decision != sdk.AcceptNextPlugin || counting.gets != 0 || len(h.sender.snapshot()) != 0 {
			t.Fatalf("raw %q = %v,%v gets=%d msgs=%d", text, decision, err, counting.gets, len(h.sender.snapshot()))
		}
	}
	// A non-message event and a higher-priority claim both yield zero DB reads.
	counting.gets = 0
	ctx = h.contextFor(mgUser+1, mgGroup, fmt.Sprintf("%d", game.Target+1), "", "")
	ctx.Event.PostType = "notice"
	ctx.Store = counting
	if decision, err = h.accept(context.Background(), ctx); err != nil || decision != sdk.AcceptNextPlugin || counting.gets != 0 {
		t.Fatalf("non-message accept = %v,%v gets=%d", decision, err, counting.gets)
	}
	ctx = h.contextFor(mgUser+1, mgGroup, fmt.Sprintf("%d", game.Target+1), "", "")
	ctx.Store = counting
	ctx.Commands = mgHighArbiter{}
	counting.gets = 0
	if decision, err = h.accept(context.Background(), ctx); err != nil || decision != sdk.AcceptNextPlugin || counting.gets != 0 || len(h.sender.snapshot()) != 0 {
		t.Fatalf("higher-priority accept = %v,%v gets=%d msgs=%d", decision, err, counting.gets, len(h.sender.snapshot()))
	}

	// In-range wrong raw number replies and returns AcceptReturn.
	counting.gets = 0
	h.sender.clear()
	ctx = h.contextFor(mgUser+1, mgGroup, fmt.Sprintf("%d", wrong), "", "")
	ctx.Store = counting
	decision, err = h.accept(context.Background(), ctx)
	if err != nil || decision != sdk.AcceptReturn || counting.gets == 0 {
		t.Fatalf("wrong raw accept = %v,%v gets=%d", decision, err, counting.gets)
	}
	text := mgOutgoingText(h.sender.last())
	mgMustContain(t, text, "没猜中")
	mgMustContain(t, text, "直接发编号或 #块")

	// Correct raw number with an at-segment before text advances and refreshes hints/timers.
	h.sender.clear()
	counting.gets = 0
	ctx = h.contextFor(mgUser+1, mgGroup, "", "阿乙", "")
	ctx.Store = counting
	ctx.Event.Message = []sdk.Segment{sdk.At(mgAccount), sdk.Text(" " + fmt.Sprintf("%d", game.Target+1))}
	decision, err = h.accept(context.Background(), ctx)
	if err != nil || decision != sdk.AcceptReturn || counting.gets == 0 {
		t.Fatalf("correct @bot raw accept = %v,%v gets=%d", decision, err, counting.gets)
	}
	if !outgoingHasImageForTest(h.sender.last()) {
		t.Fatalf("correct raw reply is not an image: %+v", h.sender.last())
	}
	next := readSCGame(t, h, "g:7001")
	if next.Level != 2 || next.Side != 3 || next.Epoch != 2 || next.Deadline != h.now.Unix()+seeColorIdleSeconds(3) || next.Scores[mgUser+1] != 4 {
		t.Fatalf("raw progress game = %+v", next)
	}
	if _, total, ok := h.p.seeColorHint(mgAccount, "g:7001"); !ok || total != 9 {
		t.Fatalf("active hint after raw advance total=%d ok=%v", total, ok)
	}
	// Out-of-range on active 3x3 (9 tiles): still silent with zero KV Get.
	counting.gets = 0
	h.sender.clear()
	ctx = h.contextFor(mgUser+2, mgGroup, "58", "", "")
	ctx.Store = counting
	decision, err = h.accept(context.Background(), ctx)
	if err != nil || decision != sdk.AcceptNextPlugin || counting.gets != 0 || len(h.sender.snapshot()) != 0 {
		t.Fatalf("3x3 out-of-range raw = %v,%v gets=%d msgs=%d", decision, err, counting.gets, len(h.sender.snapshot()))
	}

	// Explicit #块 success also refreshes the memory hint total for the next raw check.
	h.doSend(mgUser+2, fmt.Sprintf("#块 %d", next.Target+1))
	afterExplicit := readSCGame(t, h, "g:7001")
	if afterExplicit.Level != 3 || afterExplicit.Side != 4 {
		t.Fatalf("explicit progress = %+v", afterExplicit)
	}
	if _, total, ok := h.p.seeColorHint(mgAccount, "g:7001"); !ok || total != 16 {
		t.Fatalf("active hint after explicit advance total=%d ok=%v", total, ok)
	}
	counting.gets = 0
	h.sender.clear()
	ctx = h.contextFor(mgUser+2, mgGroup, "17", "", "")
	ctx.Store = counting
	if decision, err = h.accept(context.Background(), ctx); err != nil || decision != sdk.AcceptNextPlugin || counting.gets != 0 || len(h.sender.snapshot()) != 0 {
		t.Fatalf("4x4 out-of-range raw = %v,%v gets=%d msgs=%d", decision, err, counting.gets, len(h.sender.snapshot()))
	}

	// Ending clears the hint: raw number then silently returns Next with zero KV Get.
	h.doSend(mgUser, "#结束找色")
	counting.gets = 0
	h.sender.clear()
	ctx = h.contextFor(mgUser+1, mgGroup, "1", "", "")
	ctx.Store = counting
	if decision, err = h.accept(context.Background(), ctx); err != nil || decision != sdk.AcceptNextPlugin || counting.gets != 0 || len(h.sender.snapshot()) != 0 {
		t.Fatalf("ended raw accept = %v,%v gets=%d msgs=%d", decision, err, counting.gets, len(h.sender.snapshot()))
	}

	// Expired memory hint is dropped without touching the store.
	h2 := newMGHarness(t)
	startSCForTest(t, h2, mgUser, mgGroup)
	h2.now = h2.now.Add(time.Duration(seeColorIdleSeconds(2)+1) * time.Second)
	counting2 := &countingMGStore{KVStore: h2.store}
	h2.sender.clear()
	ctx = h2.contextFor(mgUser+1, mgGroup, "1", "", "")
	ctx.Store = counting2
	if decision, err = h2.accept(context.Background(), ctx); err != nil || decision != sdk.AcceptNextPlugin || counting2.gets != 0 || len(h2.sender.snapshot()) != 0 {
		t.Fatalf("expired raw accept = %v,%v gets=%d msgs=%d", decision, err, counting2.gets, len(h2.sender.snapshot()))
	}

	// Corrupt game with an active hint: first raw attempt silently clears the hint,
	// subsequent raw attempts do not read the store.
	h3 := newMGHarness(t)
	startSCForTest(t, h3, mgUser, mgGroup)
	if err := h3.store.Set(context.Background(), scGameK("g:7001"), []byte("{bad"), scGameTTL); err != nil {
		t.Fatal(err)
	}
	counting3 := &countingMGStore{KVStore: h3.store}
	h3.sender.clear()
	ctx = h3.contextFor(mgUser+1, mgGroup, "1", "", "")
	ctx.Store = counting3
	if decision, err = h3.accept(context.Background(), ctx); err != nil || decision != sdk.AcceptNextPlugin || len(h3.sender.snapshot()) != 0 {
		t.Fatalf("corrupt raw accept = %v,%v msgs=%d", decision, err, len(h3.sender.snapshot()))
	}
	counting3.gets = 0
	ctx = h3.contextFor(mgUser+1, mgGroup, "1", "", "")
	ctx.Store = counting3
	if decision, err = h3.accept(context.Background(), ctx); err != nil || decision != sdk.AcceptNextPlugin || counting3.gets != 0 || len(h3.sender.snapshot()) != 0 {
		t.Fatalf("post-corrupt raw accept = %v,%v gets=%d", decision, err, counting3.gets)
	}

	// @bot 58 on a seeded 8x8 game with target 57 advances to 9x9 (60s refresh).
	h58 := newMGHarness(t)
	seeded58 := seecolorGame{
		RoundID: "sc-raw-58-1", State: "playing", Epoch: 1, Account: mgAccount, Scope: "g:7001",
		GroupID: mgGroup, OwnerID: mgUser, Level: 7, Side: 8,
		Base: [3]uint8{96, 128, 112}, Diff: [3]uint8{110, 142, 119}, Target: 57,
		Deadline: h58.now.Unix() + seeColorIdleSeconds(8),
		Scores:   map[int64]int{}, Names: map[int64]string{},
	}
	h58.putJSON(scGameK("g:7001"), seeded58, scGameTTL)
	if err := upsertTimer(context.Background(), h58.store, timerItem{
		Account: mgAccount, Scope: "g:7001", UserID: mgUser, Epoch: seeded58.Epoch, Deadline: seeded58.Deadline,
	}); err != nil {
		t.Fatal(err)
	}
	h58.p.activeSC.set(mgAccount, "g:7001", seeded58.Deadline, 64, h58.now.Unix())
	h58.sender.clear()
	ctx = h58.contextFor(mgUser+1, mgGroup, "", "阿乙", "")
	ctx.Event.Message = []sdk.Segment{sdk.At(mgAccount), sdk.Text(" 58")}
	if decision, err = h58.accept(context.Background(), ctx); err != nil || decision != sdk.AcceptReturn {
		t.Fatalf("@bot 58 accept = %v,%v", decision, err)
	}
	if !outgoingHasImageForTest(h58.sender.last()) {
		t.Fatalf("@bot 58 reply is not image: %+v", h58.sender.last())
	}
	after58 := readSCGame(t, h58, "g:7001")
	if after58.Level != 8 || after58.Side != 9 || after58.Scores[mgUser+1] != 64 || after58.Deadline != h58.now.Unix()+60 {
		t.Fatalf("after @bot 58 = %+v", after58)
	}

	// No active game at all: zero DB read, zero reply.
	h4 := newMGHarness(t)
	counting4 := &countingMGStore{KVStore: h4.store}
	h4.sender.clear()
	ctx = h4.contextFor(mgUser, mgGroup, "1", "", "")
	ctx.Store = counting4
	if decision, err = h4.accept(context.Background(), ctx); err != nil || decision != sdk.AcceptNextPlugin || counting4.gets != 0 || len(h4.sender.snapshot()) != 0 {
		t.Fatalf("no-game raw accept = %v,%v gets=%d", decision, err, counting4.gets)
	}

	// Stop clears hints; nil tracker is safe and never panics.
	h5 := newMGHarness(t)
	startSCForTest(t, h5, mgUser, mgGroup)
	if err := h5.p.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	counting5 := &countingMGStore{KVStore: h5.store}
	ctx = h5.contextFor(mgUser+1, mgGroup, "1", "", "")
	ctx.Store = counting5
	if decision, err = h5.accept(context.Background(), ctx); err != nil || decision != sdk.AcceptNextPlugin || counting5.gets != 0 {
		t.Fatalf("after Stop raw accept = %v,%v gets=%d", decision, err, counting5.gets)
	}
	var nilTracker *activeSC
	nilTracker.set(1, "g:1", 10, 4, 1)
	if _, _, ok := nilTracker.lookup(1, "g:1", 1); ok {
		t.Fatal("nil activeSC lookup unexpectedly ok")
	}
	nilTracker.remove(1, "g:1")
	nilTracker.clear()
}

func TestSeeColorActiveSCBoundedEviction(t *testing.T) {
	a := newActiveSC()
	now := int64(1000)
	for i := 0; i < activeSCMaxEntries+10; i++ {
		a.set(1, fmt.Sprintf("g:%d", i), now+100+int64(i), 4, now)
	}
	a.mu.RLock()
	size := len(a.entries)
	_, oldestExists := a.entries[activeSCHintKey(1, "g:0")]
	a.mu.RUnlock()
	if size != activeSCMaxEntries {
		t.Fatalf("activeSC size = %d, want %d", size, activeSCMaxEntries)
	}
	if oldestExists {
		t.Fatal("oldest entry was not evicted at capacity")
	}
	// Expired entries are cleaned on write when capacity is full.
	b := newActiveSC()
	for i := 0; i < activeSCMaxEntries; i++ {
		b.set(1, fmt.Sprintf("g:%d", i), now-1, 4, now)
	}
	b.set(2, "g:new", now+50, 4, now)
	b.mu.RLock()
	count := len(b.entries)
	_, newExists := b.entries[activeSCHintKey(2, "g:new")]
	b.mu.RUnlock()
	if count != 1 || !newExists {
		t.Fatalf("expired prune count=%d newExists=%v", count, newExists)
	}
}

type countingMGStore struct {
	sdk.KVStore
	gets int
}

func (s *countingMGStore) Get(ctx context.Context, key string) ([]byte, error) {
	s.gets++
	return s.KVStore.Get(ctx, key)
}

func seedHealGame(t *testing.T, h *mgHarness, scope string, target int) seecolorGame {
	t.Helper()
	game := seecolorGame{
		RoundID: "sc-heal-1", State: "playing", Epoch: 1, Account: mgAccount, Scope: scope,
		GroupID: mgGroup, OwnerID: mgUser, Level: 1, Side: 2,
		Base: [3]uint8{96, 128, 112}, Diff: [3]uint8{110, 142, 119}, Target: target,
		Deadline: h.now.Unix() + seeColorIdleSeconds(2),
		Scores:   map[int64]int{}, Names: map[int64]string{},
	}
	h.putJSON(scGameK(scope), game, scGameTTL)
	if err := upsertTimer(context.Background(), h.store, timerItem{
		Account: mgAccount, Scope: scope, UserID: mgUser, Epoch: game.Epoch, Deadline: game.Deadline,
	}); err != nil {
		t.Fatal(err)
	}
	return game
}

func TestSeeColorRawHintSelfHealsFromTimerIndex(t *testing.T) {
	h := newMGHarness(t)
	game := seedHealGame(t, h, "g:7001", 2)
	if _, _, ok := h.p.seeColorHint(mgAccount, "g:7001"); ok {
		t.Fatal("precondition: hint should be empty before tick")
	}
	// Non-seecolor and expired seecolor index entries must not create hints.
	if err := upsertTimer(context.Background(), h.store, timerItem{
		Kind: "bj_table", Account: mgAccount, Scope: "g:7002", UserID: mgUser, Epoch: 1, Deadline: h.now.Unix() + 45,
	}); err != nil {
		t.Fatal(err)
	}
	if err := upsertTimer(context.Background(), h.store, timerItem{
		Account: mgAccount, Scope: "g:7003", UserID: mgUser, Epoch: 1, Deadline: h.now.Unix() - 5,
	}); err != nil {
		t.Fatal(err)
	}
	h.sender.clear()
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	deadline, total, ok := h.p.seeColorHint(mgAccount, "g:7001")
	if !ok || total != 0 || deadline != game.Deadline {
		t.Fatalf("rebuilt hint = (%d,%d,%v), want deadline %d total 0", deadline, total, ok, game.Deadline)
	}
	if _, _, ok := h.p.seeColorHint(mgAccount, "g:7002"); ok {
		t.Fatal("bj_table timer rebuilt a seecolor hint")
	}
	if _, _, ok := h.p.seeColorHint(mgAccount, "g:7003"); ok {
		t.Fatal("expired seecolor timer rebuilt a hint")
	}
	if len(h.sender.snapshot()) != 0 {
		t.Fatalf("self-heal tick sent messages: %d", len(h.sender.snapshot()))
	}

	counting := &countingMGStore{KVStore: h.store}
	// Non-number and out-of-domain raw inputs still perform zero KV reads.
	for _, text := range []string{"abc", "0", "257", "1000", "05"} {
		counting.gets = 0
		h.sender.clear()
		ctx := h.contextFor(mgUser+1, mgGroup, text, "", "")
		ctx.Store = counting
		decision, err := h.accept(context.Background(), ctx)
		if err != nil || decision != sdk.AcceptNextPlugin || counting.gets != 0 || len(h.sender.snapshot()) != 0 {
			t.Fatalf("raw %q = %v,%v gets=%d msgs=%d", text, decision, err, counting.gets, len(h.sender.snapshot()))
		}
	}
	// With total unknown the accept precheck is skipped; an in-range wrong
	// number is adjudicated by guessSeeColor and replies inside the game.
	counting.gets = 0
	h.sender.clear()
	ctx := h.contextFor(mgUser+1, mgGroup, "1", "", "")
	ctx.Store = counting
	decision, err := h.accept(context.Background(), ctx)
	if err != nil || decision != sdk.AcceptReturn || counting.gets == 0 {
		t.Fatalf("rebuilt wrong raw = %v,%v gets=%d", decision, err, counting.gets)
	}
	mgMustContain(t, mgOutgoingText(h.sender.last()), "没猜中")
	if _, total, ok := h.p.seeColorHint(mgAccount, "g:7001"); !ok || total != 0 {
		t.Fatalf("wrong raw changed hint: ok=%v total=%d", ok, total)
	}
	// Out of range for the actual 2x2 game (58 <= 256) is silent, returns
	// AcceptNextPlugin and clears the rebuilt hint.
	counting.gets = 0
	h.sender.clear()
	ctx = h.contextFor(mgUser+1, mgGroup, "58", "", "")
	ctx.Store = counting
	decision, err = h.accept(context.Background(), ctx)
	if err != nil || decision != sdk.AcceptNextPlugin || len(h.sender.snapshot()) != 0 {
		t.Fatalf("rebuilt out-of-range raw = %v,%v msgs=%d", decision, err, len(h.sender.snapshot()))
	}
	if _, _, ok := h.p.seeColorHint(mgAccount, "g:7001"); ok {
		t.Fatal("silent out-of-range raw number left the rebuilt hint")
	}
	// The next tick rebuilds the hint again from the still-future index entry.
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if deadline, total, ok := h.p.seeColorHint(mgAccount, "g:7001"); !ok || total != 0 || deadline != game.Deadline {
		t.Fatalf("second rebuild = (%d,%d,%v)", deadline, total, ok)
	}
	// A correct raw number advances and refreshes the hint to the real total.
	h.sender.clear()
	counting.gets = 0
	ctx = h.contextFor(mgUser+1, mgGroup, fmt.Sprintf("%d", game.Target+1), "", "")
	ctx.Store = counting
	decision, err = h.accept(context.Background(), ctx)
	if err != nil || decision != sdk.AcceptReturn || !outgoingHasImageForTest(h.sender.last()) {
		t.Fatalf("rebuilt correct raw = %v,%v last=%+v", decision, err, h.sender.last())
	}
	after := readSCGame(t, h, "g:7001")
	if after.Level != 2 || after.Side != 3 || after.Epoch != 2 {
		t.Fatalf("rebuilt correct raw game = %+v", after)
	}
	if _, total, ok := h.p.seeColorHint(mgAccount, "g:7001"); !ok || total != 9 {
		t.Fatalf("hint after correct raw total=%d ok=%v, want 9", total, ok)
	}

	// Rebuilt hint without any game record: raw number stays silent and clears
	// the hint.
	t.Run("no_game_after_rebuild", func(t *testing.T) {
		hNo := newMGHarness(t)
		seedHealGame(t, hNo, "g:7001", 0)
		if err := hNo.store.Delete(context.Background(), scGameK("g:7001")); err != nil {
			t.Fatal(err)
		}
		if err := hNo.tick(); err != nil {
			t.Fatal(err)
		}
		if _, total, ok := hNo.p.seeColorHint(mgAccount, "g:7001"); !ok || total != 0 {
			t.Fatalf("no-game rebuild hint ok=%v total=%d", ok, total)
		}
		hNo.sender.clear()
		ctxNo := hNo.contextFor(mgUser+1, mgGroup, "1", "", "")
		decisionNo, errNo := hNo.accept(context.Background(), ctxNo)
		if errNo != nil || decisionNo != sdk.AcceptNextPlugin || len(hNo.sender.snapshot()) != 0 {
			t.Fatalf("no-game raw accept = %v,%v msgs=%d", decisionNo, errNo, len(hNo.sender.snapshot()))
		}
		if _, _, ok := hNo.p.seeColorHint(mgAccount, "g:7001"); ok {
			t.Fatal("no-game raw accept left the rebuilt hint")
		}
	})

	// Disabled seecolor never rebuilds a hint.
	t.Run("disabled_no_rebuild", func(t *testing.T) {
		hOff := newMGHarness(t)
		seedHealGame(t, hOff, "g:7001", 0)
		mgSetBool(hOff.cfg, "seecolor_enabled", false)
		if err := hOff.tick(); err != nil {
			t.Fatal(err)
		}
		if _, _, ok := hOff.p.seeColorHint(mgAccount, "g:7001"); ok {
			t.Fatal("disabled seecolor rebuilt a hint")
		}
	})

	// Stop still clears every hint, including rebuilt ones.
	t.Run("stop_clears", func(t *testing.T) {
		hStop := newMGHarness(t)
		seedHealGame(t, hStop, "g:7001", 0)
		if err := hStop.tick(); err != nil {
			t.Fatal(err)
		}
		if _, _, ok := hStop.p.seeColorHint(mgAccount, "g:7001"); !ok {
			t.Fatal("tick did not rebuild hint before Stop")
		}
		if err := hStop.p.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, _, ok := hStop.p.seeColorHint(mgAccount, "g:7001"); ok {
			t.Fatal("Stop left a rebuilt hint")
		}
	})
}

func TestSeeColorStartRejectsWithoutPicture(t *testing.T) {
	t.Run("use_picture_false", func(t *testing.T) {
		h := newMGHarness(t)
		mgSetBool(h.cfg, "use_picture", false)
		h.doSend(mgUser, "#给我点颜色看看")
		mgMustContain(t, mgOutgoingText(h.sender.last()), "#给我点颜色看看 需要开启图片卡片且渲染服务可用")
		if raw, _ := loadRaw(context.Background(), h.store, scGameK("g:7001")); raw != nil {
			t.Fatal("rejected start wrote a game")
		}
		if len(h.timers()) != 0 || len(h.renderer.snapshot()) != 0 {
			t.Fatalf("rejected start timers=%d renders=%d", len(h.timers()), len(h.renderer.snapshot()))
		}
	})

	t.Run("nil_renderer", func(t *testing.T) {
		h := newMGHarness(t)
		ctx := h.context(mgUser, mgGroup, "#找色差")
		ctx.Render = nil
		result, err := h.dispatch(ctx)
		mgMustStop(t, result, err)
		mgMustContain(t, mgOutgoingText(h.sender.last()), "需要开启图片卡片且渲染服务可用")
		if raw, _ := loadRaw(context.Background(), h.store, scGameK("g:7001")); raw != nil {
			t.Fatal("nil renderer wrote a game")
		}
	})

	t.Run("render_failure", func(t *testing.T) {
		h := newMGHarness(t)
		h.renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
			return sdk.RenderOutcome{Text: "offline"}
		}
		h.doSend(mgUser, "#给我点颜色")
		mgMustContain(t, mgOutgoingText(h.sender.last()), "需要开启图片卡片且渲染服务可用")
		if raw, _ := loadRaw(context.Background(), h.store, scGameK("g:7001")); raw != nil {
			t.Fatal("render failure wrote a game")
		}
		if len(h.timers()) != 0 {
			t.Fatal("render failure wrote a timer")
		}
	})

	t.Run("compress_failure", func(t *testing.T) {
		h := newMGHarness(t)
		garbage := append([]byte("not-png"), make([]byte, 256<<10+32)...)
		h.renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
			return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: garbage}}
		}
		h.doSend(mgUser, "#给我点颜色看看")
		mgMustContain(t, mgOutgoingText(h.sender.last()), "需要开启图片卡片且渲染服务可用")
		if raw, _ := loadRaw(context.Background(), h.store, scGameK("g:7001")); raw != nil {
			t.Fatal("compress failure wrote a game")
		}
	})
}

func TestSeeColorStartSuccessProgressRelayAndEnd(t *testing.T) {
	h := newMGHarness(t)
	original := enableSCBackground(h)
	h.doSend(mgUser, "#给我点颜色看看")
	requests := h.renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("start render requests = %d, want 1", len(requests))
	}
	req := requests[0]
	if req.Options.Width != 760 || req.Options.Height != seeColorCardHeight(2) || req.Options.DeviceScaleFactor != 2 ||
		req.Options.WaitUntil != "document_stable" || req.Options.WaitSelector != "#ready" ||
		!req.Options.OmitBackground || req.Options.CaptureSelector != ".card" {
		t.Fatalf("start render options = %+v", req.Options)
	}
	if seeColorCardHeight(2) != 500 {
		t.Fatalf("seeColorCardHeight(2) = %d, want 500", seeColorCardHeight(2))
	}
	for _, want := range []string{
		"SEE COLOR", "给我点颜色看看", "第 1 关", `class="color-stage"`, "grid-2", "tile-base", "tile-diff",
		".tile-base { background-color: rgb(", ".tile-diff { background-color: rgb(",
		`class="card has-hero"`, `id="ready"`, "本局累计 0 分", "回复编号或 #块",
	} {
		if !strings.Contains(req.HTML, want) {
			t.Fatalf("start HTML missing %q", want)
		}
	}
	if strings.Contains(req.HTML, `style="`) || strings.Contains(req.HTML, "http://") || strings.Contains(req.HTML, "https://") {
		t.Fatal("seecolor card has inline style or external URL")
	}
	if got := strings.Count(req.HTML, `class="tile `); got != 4 {
		t.Fatalf("2x2 tiles = %d, want 4", got)
	}
	if got := strings.Count(req.HTML, "tile-diff"); got != 1 {
		// the CSS rule also contains tile-diff, so one rule + one tile is expected
		if got != 2 {
			t.Fatalf("tile-diff occurrences = %d, want 2", got)
		}
	}
	out := h.sender.last()
	if len(out.Message) != 1 || out.Message[0].Type != "image" {
		t.Fatalf("start reply = %+v", out.Message)
	}
	if bgReq := h.bgReq[0]; bgReq.AccountID != mgAccount || bgReq.GroupID != mgGroup || bgReq.UserID != mgUser {
		t.Fatalf("background request = %+v", bgReq)
	}
	game := readSCGame(t, h, "g:7001")
	if game.State != "playing" || game.Level != 1 || game.Side != 2 || game.Epoch != 1 || game.Target < 0 || game.Target >= 4 ||
		game.Deadline != h.now.Unix()+45 || game.OwnerID != mgUser || len(game.Scores) != 0 {
		t.Fatalf("started game = %+v", game)
	}
	timers := h.timers()
	if len(timers) != 1 || timers[0].Account != mgAccount || timers[0].Scope != "g:7001" || timers[0].UserID != mgUser ||
		timers[0].Epoch != game.Epoch || timers[0].Deadline != game.Deadline {
		t.Fatalf("timers = %+v", timers)
	}

	// A second start is refused without re-rendering or overwriting.
	beforeRenders := len(h.renderer.snapshot())
	h.doSend(mgUser, "#找色差")
	mgMustContain(t, mgOutgoingText(h.sender.last()), "本会话已有进行中的找色差对局（第 1 关 · 2×2）")
	if len(h.renderer.snapshot()) != beforeRenders {
		t.Fatal("refused start rendered a card")
	}
	if after := readSCGame(t, h, "g:7001"); after.RoundID != game.RoundID {
		t.Fatal("refused start changed the game")
	}

	// Wrong and out-of-range answers do not advance or refresh the deadline.
	beforeRenders = len(h.renderer.snapshot())
	wrong := 1
	for index := 0; index < 4; index++ {
		if index != game.Target {
			wrong = index + 1
			break
		}
	}
	h.now = h.now.Add(5 * time.Second)
	h.doSend(mgUser, fmt.Sprintf("#块 %d", wrong))
	mgMustContain(t, mgOutgoingText(h.sender.last()), "没猜中")
	h.doSend(mgUser, "#块 9")
	mgMustContain(t, mgOutgoingText(h.sender.last()), "编号需在 1 到 4 之间。")
	h.doSend(mgUser, "#块 0")
	mgMustContain(t, mgOutgoingText(h.sender.last()), "编号需在 1 到 4 之间。")
	if len(h.renderer.snapshot()) != beforeRenders {
		t.Fatal("wrong guesses rendered cards")
	}
	if after := readSCGame(t, h, "g:7001"); after.Level != 1 || after.Epoch != game.Epoch || after.Deadline != game.Deadline || after.RoundID != game.RoundID {
		t.Fatalf("wrong guesses mutated state: %+v", after)
	}

	// Correct answers advance levels, alternate players, accrue side^2 scores,
	// refresh deadlines and shrink the grid to 8x8 while preserving epoch order.
	users := []int64{mgUser, mgUser + 1}
	names := []string{"阿甲", "阿乙"}
	expectedTotal := 0
	for level := 1; level <= 15; level++ {
		current := readSCGame(t, h, "g:7001")
		side := seeColorSide(level)
		if current.Level != level || current.Side != side {
			t.Fatalf("level %d state = level %d side %d", level, current.Level, current.Side)
		}
		user := users[(level-1)%2]
		name := names[(level-1)%2]
		h.now = h.now.Add(3 * time.Second)
		prevEpoch := current.Epoch
		ctx := h.contextFor(user, mgGroup, fmt.Sprintf("#块 %d", current.Target+1), name, "")
		result, err := h.dispatch(ctx)
		mgMustStop(t, result, err)
		next := readSCGame(t, h, "g:7001")
		if next.Level != level+1 || next.Side != seeColorSide(level+1) || next.Epoch != prevEpoch+1 || next.RoundID == current.RoundID {
			t.Fatalf("after level %d correct = %+v", level, next)
		}
		expectedTotal += side * side
		if got := seeColorTotalScore(next); got != expectedTotal {
			t.Fatalf("after level %d total score = %d, want %d", level, got, expectedTotal)
		}
		if wantDeadline := h.now.Unix() + seeColorIdleSeconds(next.Side); next.Deadline != wantDeadline {
			t.Fatalf("deadline = %d, want %d", next.Deadline, wantDeadline)
		}
		if next.Names[user] != name {
			t.Fatalf("name snapshot = %q, want %q", next.Names[user], name)
		}
		lastReq := h.renderer.snapshot()[len(h.renderer.snapshot())-1]
		if lastReq.Options.Height != seeColorCardHeight(seeColorSide(level+1)) {
			t.Fatalf("level %d card height = %d, want %d", level+1, lastReq.Options.Height, seeColorCardHeight(seeColorSide(level+1)))
		}
		wantGrid := fmt.Sprintf("grid-%d", seeColorSide(level+1))
		mgMustContain(t, lastReq.HTML, wantGrid)
		mgMustContain(t, lastReq.HTML, `class="color-stage"`)
		mgMustContain(t, lastReq.HTML, fmt.Sprintf("第 %d 关", level+1))
		if got := strings.Count(lastReq.HTML, `class="tile `); got != seeColorSide(level+1)*seeColorSide(level+1) {
			t.Fatalf("level %d tiles = %d", level+1, got)
		}
		updatedTimers := h.timers()
		if len(updatedTimers) != 1 || updatedTimers[0].Epoch != next.Epoch || updatedTimers[0].Deadline != next.Deadline {
			t.Fatalf("timer after level %d = %+v", level, updatedTimers)
		}
	}
	finalGame := readSCGame(t, h, "g:7001")
	if finalGame.Side != 16 || finalGame.Level != 16 || finalGame.Side != seeColorSide(finalGame.Level) || seeColorDelta(16) >= seeColorDelta(8) {
		t.Fatalf("final progression = %+v", finalGame)
	}
	if lastReq := h.renderer.snapshot()[len(h.renderer.snapshot())-1]; lastReq.Options.Height != seeColorCardHeight(16) || seeColorCardHeight(16) != 888 {
		t.Fatalf("16x16 card height = %d, want 888", lastReq.Options.Height)
	}
	if finalGame.Scores[mgUser] == 0 || finalGame.Scores[mgUser+1] == 0 {
		t.Fatalf("both relay players should have scores: %+v", finalGame.Scores)
	}

	// Mid-game picture disable keeps the current round untouched.
	mgSetBool(h.cfg, "use_picture", false)
	h.doSend(mgUser, fmt.Sprintf("#块 %d", finalGame.Target+1))
	mgMustContain(t, mgOutgoingText(h.sender.last()), "图片卡片暂时不可用，本关已保留")
	if after := readSCGame(t, h, "g:7001"); after.Epoch != finalGame.Epoch || after.Level != finalGame.Level || after.Target != finalGame.Target {
		t.Fatalf("render-unavailable guess mutated state: %+v", after)
	}
	mgSetBool(h.cfg, "use_picture", true)

	// #结束找色 settles, writes leaderboards, removes the timer and sends a result card.
	h.doSend(mgUser, "#结束找色")
	finished := readSCGame(t, h, "g:7001")
	if finished.State != "finished" {
		t.Fatalf("end state = %+v", finished)
	}
	if len(h.timers()) != 0 {
		t.Fatalf("end left timers: %+v", h.timers())
	}
	lastReq := h.renderer.snapshot()[len(h.renderer.snapshot())-1]
	if lastReq.Options.Height != scBoardCardHeight(2) {
		t.Fatalf("result card height = %d, want %d", lastReq.Options.Height, scBoardCardHeight(2))
	}
	for _, want := range []string{"ROUND RESULT", "本局结算", "共通过 15 关", "阿甲", "阿乙", "分"} {
		mgMustContain(t, lastReq.HTML, want)
	}
	if lastOut := h.sender.last(); len(lastOut.Message) != 1 || lastOut.Message[0].Type != "image" {
		t.Fatalf("end reply = %+v", lastOut)
	}
	// Origin receipt for the result card returns the background bytes.
	resultCardID := h.sender.lastMessageID()
	envOrigin := h.quoteContext(resultCardID, mgUser, mgGroup, "#查看原图")
	result, err := h.dispatch(envOrigin)
	mgMustStop(t, result, err)
	if got := mgOutgoingImage(t, h.sender.last()); len(got) == 0 || string(got) != string(original) {
		t.Fatal("result card origin image mismatch")
	}

	var board scBoard
	if !h.getJSON(scBoardKey(mgAccount, mgGroup), &board) {
		t.Fatal("group board missing after end")
	}
	scoreA := finished.Scores[mgUser]
	scoreB := finished.Scores[mgUser+1]
	if board[mgUser].Best != scoreA || board[mgUser].Total != scoreA || board[mgUser+1].Best != scoreB || board[mgUser+1].Total != scoreB {
		t.Fatalf("board = %+v, scores = %+v", board, finished.Scores)
	}
	var bestA, bestB scBest
	if !h.getJSON(scBestKey(mgAccount, mgUser), &bestA) || bestA.Best != scoreA || bestA.Total != scoreA {
		t.Fatalf("bestA = %+v", bestA)
	}
	if !h.getJSON(scBestKey(mgAccount, mgUser+1), &bestB) || bestB.Best != scoreB || bestB.Total != scoreB {
		t.Fatalf("bestB = %+v", bestB)
	}

	// Ending again reports no active game; zero-score games settle as empty.
	h.doSend(mgUser, "#结束找色")
	mgMustContain(t, mgOutgoingText(h.sender.last()), "当前没有进行中的找色差对局。")
	h.doSend(mgUser, "#给我点颜色看看")
	h.doSend(mgUser, "#结束找色")
	emptyReq := h.renderer.snapshot()[len(h.renderer.snapshot())-1]
	if emptyReq.Options.Height != scBoardCardHeight(0) {
		t.Fatalf("empty result height = %d, want %d", emptyReq.Options.Height, scBoardCardHeight(0))
	}
	mgMustContain(t, emptyReq.HTML, "本局还没人答对")
	if after := readSCGame(t, h, "g:7001"); len(after.Scores) != 0 {
		t.Fatalf("zero-score game = %+v", after)
	}

	// A later positive game accumulates Total while keeping the personal Best.
	h.doSend(mgUser, "#给我点颜色看看")
	cur := readSCGame(t, h, "g:7001")
	h.doSend(mgUser, fmt.Sprintf("#块 %d", cur.Target+1))
	h.doSend(mgUser, "#结束找色")
	var bestAfter scBest
	h.getJSON(scBestKey(mgAccount, mgUser), &bestAfter)
	if bestAfter.Best != scoreA || bestAfter.Total != scoreA+4 {
		t.Fatalf("accumulated best = %+v, want best %d total %d", bestAfter, scoreA, scoreA+4)
	}
}

func TestSeeColorPrivateIsolationAndBoardTexts(t *testing.T) {
	h := newMGHarness(t)
	mgSetBool(h.cfg, "use_picture", false)
	// With picture disabled the private start refuses just like group.
	h.doSendPrivate(mgUser, "#给我点颜色看看")
	mgMustContain(t, mgOutgoingText(h.sender.last()), "需要开启图片卡片且渲染服务可用")
	mgSetBool(h.cfg, "use_picture", true)
	enableSCBackground(h)
	h.doSendPrivate(mgUser, "#给我点颜色看看")
	game := readSCGame(t, h, fmt.Sprintf("p:%d", mgUser))
	if game.Scope != fmt.Sprintf("p:%d", mgUser) || game.GroupID != 0 {
		t.Fatalf("private game = %+v", game)
	}
	if _, err := loadRaw(context.Background(), h.store, fmt.Sprintf("minigames:sc:game:%d:p:%d", mgAccount, mgUser)); err != nil {
		t.Fatal(err)
	}
	if h.sender.last().MessageType != "private" || h.sender.last().UserID != mgUser {
		t.Fatalf("private reply target = %+v", h.sender.last())
	}
	// A group game in the same account is independent.
	h.doSend(mgUser, "#给我点颜色看看")
	groupGame := readSCGame(t, h, "g:7001")
	if groupGame.RoundID == game.RoundID || len(h.timers()) != 2 {
		t.Fatalf("group/private isolation broken: %+v timers=%d", groupGame, len(h.timers()))
	}
	// Private correct answer and end update only the personal best, never the group board.
	pGame := readSCGame(t, h, fmt.Sprintf("p:%d", mgUser))
	h.doSendPrivate(mgUser, fmt.Sprintf("#块 %d", pGame.Target+1))
	h.doSendPrivate(mgUser, "#结束找色")
	var best scBest
	if !h.getJSON(scBestKey(mgAccount, mgUser), &best) || best.Best != 4 || best.Total != 4 {
		t.Fatalf("private best = %+v", best)
	}
	if raw, _ := loadRaw(context.Background(), h.store, scBoardKey(mgAccount, mgGroup)); raw != nil {
		t.Fatalf("private game wrote group board: %s", raw)
	}
	h.doSendPrivate(mgUser, "#色榜")
	mgMustContain(t, mgOutgoingText(h.sender.last()), "【我的色榜】最高分 4 分，累计 4 分。")
	h.doSendPrivate(mgUser+1, "#色榜")
	mgMustContain(t, mgOutgoingText(h.sender.last()), "你还没有找色差记录")

	// Group #色榜 renders history card; fallback text when picture off.
	h.doSend(mgUser, "#结束找色")
	board := scBoard{
		910001: {Best: 30, Total: 44, Name: "阿甲"},
		910002: {Best: 30, Total: 50, Name: "阿乙"},
		910003: {Best: 22, Total: 22},
		910004: {Best: 18, Total: 18, Name: "小丁"},
		910005: {Best: 12, Total: 30, Name: "小戊"},
		910006: {Best: 10, Total: 10, Name: "小己"},
		910007: {Best: 8, Total: 16, Name: "小庚"},
		910008: {Best: 7, Total: 7, Name: "小辛"},
		910009: {Best: 6, Total: 12, Name: "小壬"},
		910010: {Best: 5, Total: 5, Name: "小癸"},
		910011: {Best: 4, Total: 4, Name: "隐藏十一"},
		910012: {Best: 3, Total: 9, Name: "阿尾"},
	}
	h.putJSON(scBoardKey(mgAccount, mgGroup), board, scBoardTTL)
	before := len(h.renderer.snapshot())
	h.doSend(910012, "#色榜")
	if len(h.renderer.snapshot()) != before+1 {
		t.Fatal("group #色榜 did not render a card")
	}
	req := h.renderer.snapshot()[len(h.renderer.snapshot())-1]
	if req.Options.Height != scBoardCardHeight(11) || req.Options.Width != 760 {
		t.Fatalf("board card options = %+v", req.Options)
	}
	if got := strings.Count(req.HTML, `<div class="row`); got != 12 {
		// 11 rows plus the .rows container prefix; check exact row markers below.
		rows := strings.Count(req.HTML, `<div class="row">`) + strings.Count(req.HTML, `<div class="row self">`)
		if rows != 11 {
			t.Fatalf("board rows = %d, want 11 (html count %d)", rows, got)
		}
	}
	if got := strings.Count(req.HTML, `<div class="row self">`); got != 1 {
		t.Fatalf("board self rows = %d, want 1", got)
	}
	// Tie order: same Best 30, higher Total (阿乙 50) ranks before 阿甲 44.
	if strings.Index(req.HTML, "阿乙") > strings.Index(req.HTML, "阿甲") {
		t.Fatal("tie ordering should use Total desc before userID")
	}
	for _, want := range []string{"COLOR BOARD", "本群色榜", "群友 #3", "阿尾", "累计 9 分", "最高 3 分", "共 12 位挑战者 · 展示前 10 名 · 含你的名次"} {
		mgMustContain(t, req.HTML, want)
	}
	if strings.Contains(req.HTML, "隐藏十一") {
		t.Fatal("board leaked undisplayed rank 11")
	}
	for _, id := range []string{"910011", "910012"} {
		if strings.Contains(req.HTML, id) {
			t.Fatalf("board leaked full user id %s", id)
		}
	}

	// Fallback text matches seeColorBoardText exactly; empty board renders 340 px.
	mgSetBool(h.cfg, "use_picture", false)
	h.doSend(910012, "#色榜")
	if got := mgOutgoingText(h.sender.last()); got != seeColorBoardText(board, 910012) {
		t.Fatalf("board fallback = %q", got)
	}
	if !strings.Contains(seeColorBoardText(board, 910012), "你排第 12 名") {
		t.Fatal("board fallback missing self line")
	}
	empty := newMGHarness(t)
	empty.doSend(mgUser, "#色榜")
	emptyReq := empty.renderer.snapshot()[0]
	if emptyReq.Options.Height != 340 {
		t.Fatalf("empty board height = %d, want 340", emptyReq.Options.Height)
	}
	mgMustContain(t, emptyReq.HTML, "本群还没有色榜记录")
	mgSetBool(empty.cfg, "use_picture", false)
	empty.doSend(mgUser, "#色榜")
	if got := mgOutgoingText(empty.sender.last()); got != "本群还没有色榜记录，发送 #给我点颜色看看 开始挑战吧。" {
		t.Fatalf("empty board text = %q", got)
	}
	// Corrupt board is reported cleanly.
	if err := empty.store.Set(context.Background(), scBoardKey(mgAccount, mgGroup), []byte("{bad"), scBoardTTL); err != nil {
		t.Fatal(err)
	}
	empty.doSend(mgUser, "#色榜")
	mgMustContain(t, mgOutgoingText(empty.sender.last()), "色榜暂时读不到，请稍后再试。")
	// Corrupt personal best is reported cleanly in private.
	if err := empty.store.Set(context.Background(), scBestKey(mgAccount, mgUser), []byte("{bad"), scBestTTL); err != nil {
		t.Fatal(err)
	}
	empty.doSendPrivate(mgUser, "#色榜")
	mgMustContain(t, mgOutgoingText(empty.sender.last()), "色榜暂时读不到，请稍后再试。")
}

func TestSeeColorBoardCapAndNameFallback(t *testing.T) {
	h := newMGHarness(t)
	board := scBoard{}
	for i := int64(1); i <= scBoardLimit; i++ {
		board[i] = scBoardEntry{Best: 10, Total: 20, Name: fmt.Sprintf("玩家%d", i)}
	}
	h.putJSON(scBoardKey(mgAccount, mgGroup), board, scBoardTTL)
	game := seecolorGame{
		Account: mgAccount, Scope: "g:7001", OwnerID: mgUser,
		Scores: map[int64]int{999999: 50, 1: 15},
		Names:  map[int64]string{999999: "新玩家", 1: "玩家一号"},
	}
	h.p.updateSeeColorRecords(context.Background(), h.store, game)
	var updated scBoard
	if !h.getJSON(scBoardKey(mgAccount, mgGroup), &updated) {
		t.Fatal("board missing")
	}
	if len(updated) != scBoardLimit {
		t.Fatalf("board cap = %d, want %d", len(updated), scBoardLimit)
	}
	if _, exists := updated[999999]; exists {
		t.Fatal("new player was added past the 512 cap")
	}
	if updated[1].Best != 15 || updated[1].Total != 35 || updated[1].Name != "玩家一号" {
		t.Fatalf("existing entry update = %+v", updated[1])
	}
	if _, ok := game.Names[999999]; !ok {
		t.Fatal("fixture name missing")
	}
}

func TestSeeColorScopeHelpers(t *testing.T) {
	h := newMGHarness(t)
	groupCtx := h.context(mgUser, mgGroup, "#色榜")
	if scope, ok := scopeForEvent(groupCtx); !ok || scope != "g:7001" {
		t.Fatalf("group scope = %q %v", scope, ok)
	}
	privateCtx := h.context(mgUser, 0, "#色榜")
	if scope, ok := scopeForEvent(privateCtx); !ok || scope != "p:3001" {
		t.Fatalf("private scope = %q %v", scope, ok)
	}
	if isGroup, id, ok := parseScope("g:7001"); !ok || !isGroup || id != 7001 {
		t.Fatalf("parseScope group = %v %d %v", isGroup, id, ok)
	}
	if isGroup, id, ok := parseScope("p:3001"); !ok || isGroup || id != 3001 {
		t.Fatalf("parseScope private = %v %d %v", isGroup, id, ok)
	}
	for _, bad := range []string{"", "g:", "p:0", "x:5", "g:-1", "g:abc", "g"} {
		if _, _, ok := parseScope(bad); ok {
			t.Fatalf("parseScope(%q) unexpectedly ok", bad)
		}
	}
	if scGameKey(mgAccount, "g:7001") != "minigames:sc:game:9001:g:7001" ||
		scBoardKey(mgAccount, mgGroup) != "minigames:sc:board:9001:7001" ||
		scBestKey(mgAccount, mgUser) != "minigames:sc:best:9001:3001" {
		t.Fatal("unexpected key formats")
	}
	// Base/diff decode corrupt guard.
	raw, _ := json.Marshal(seecolorGame{
		RoundID: "sc-round-01", State: "playing", Epoch: 1, Account: 1, Scope: "g:2", OwnerID: 3,
		Level: 1, Side: 2, Target: 0, Deadline: 100, Base: [3]uint8{1, 1, 1}, Diff: [3]uint8{1, 1, 1},
	})
	if _, ok := decodeSeeColorGame(raw); ok {
		t.Fatal("decode accepted identical base/diff")
	}
}
