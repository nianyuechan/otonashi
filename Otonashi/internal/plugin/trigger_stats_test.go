package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// acceptPlugin adds the optional Accept stage to the shared fake plugin.
type acceptPlugin struct {
	fakePlugin
	accept sdk.AcceptFunc
}

func (p *acceptPlugin) Register(router sdk.Router) error {
	if err := p.fakePlugin.Register(router); err != nil {
		return err
	}
	if p.accept == nil {
		return nil
	}
	return router.Accept(p.accept)
}

func statsTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func textEvent(text string, selfID, groupID, userID int64) *event.Event {
	evt := &event.Event{
		SelfID: selfID, PostType: "message", MessageType: "private", UserID: userID,
		Message: []message.Segment{{Type: "text", Data: map[string]any{"text": text}}},
	}
	if groupID > 0 {
		evt.MessageType = "group"
		evt.GroupID = groupID
	}
	return evt
}

func stopHandler(text string) sdk.HandlerFunc {
	return func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
		if _, err := c.Reply(ctx, sdk.Text(text)); err != nil {
			return sdk.Stop, err
		}
		return sdk.Stop, nil
	}
}

// TestTriggerStatsCountsOnlySuccessfulStops pins the reporting rule: sdk.Next,
// skip and cooldown are not triggers, and an error is diagnosed as a failure.
func TestTriggerStatsCountsOnlySuccessfulStops(t *testing.T) {
	stats := NewTriggerStats(TriggerStatsOptions{Logger: statsTestLogger()})
	manager := NewWithOptions(&fakeSender{}, statsTestLogger(), Options{TriggerStats: stats})
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "alpha", Version: "1", Events: []string{"message"}},
		rules: func(router sdk.Router) error {
			if err := router.Rule(sdk.Rule{ID: "alpha.hit", Event: "message", Pattern: `^hit$`}, stopHandler("hit")); err != nil {
				return err
			}
			if err := router.Rule(sdk.Rule{ID: "alpha.soft", Event: "message", Pattern: `^soft$`}, func(context.Context, *sdk.Context) (sdk.Result, error) {
				return sdk.Next, nil
			}); err != nil {
				return err
			}
			return router.Rule(sdk.Rule{ID: "alpha.bad", Event: "message", Pattern: `^boom$`}, func(context.Context, *sdk.Context) (sdk.Result, error) {
				return sdk.Next, errors.New("handler exploded")
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)

	for _, text := range []string{"hit", "soft", "boom"} {
		if err := manager.HandleEvent(context.Background(), textEvent(text, 10001, 0, 20002)); err != nil && text != "boom" {
			t.Fatalf("HandleEvent(%q): %v", text, err)
		}
	}

	summary := stats.Status()
	if summary.Triggered != 1 || summary.Failed != 1 || summary.Denied != 0 || summary.Cooldown != 0 {
		t.Fatalf("summary = %+v, want 1 triggered / 1 failed", summary)
	}
	if summary.Plugins["alpha"] != 1 {
		t.Fatalf("per-plugin = %v, want alpha=1", summary.Plugins)
	}
	counts, err := stats.Bucket(context.Background(), TriggerWindowTotal, 10001, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) != 1 || counts[0].RuleID != "alpha.hit" || counts[0].Count != 1 || counts[0].Stage != "rule" {
		t.Fatalf("bucket = %+v, want only alpha.hit=1", counts)
	}
}

// TestTriggerStatsCountsAcceptAndSessionStages covers the two hook stages.
func TestTriggerStatsCountsAcceptAndSessionStages(t *testing.T) {
	stats := NewTriggerStats(TriggerStatsOptions{Logger: statsTestLogger()})
	manager := NewWithOptions(&fakeSender{}, statsTestLogger(), Options{TriggerStats: stats})

	claims := 0
	claimer := &acceptPlugin{
		fakePlugin: fakePlugin{descriptor: sdk.Descriptor{ID: "beta", Version: "1", Events: []string{"message"}}},
		accept: func(context.Context, *sdk.Context) (sdk.AcceptDecision, error) {
			claims++
			if claims == 1 {
				return sdk.AcceptReturn, nil
			}
			return sdk.AcceptNextPlugin, nil
		},
	}
	if err := manager.Register(claimer); err != nil {
		t.Fatal(err)
	}
	sessioner := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "gamma", Version: "1", Events: []string{"message"}},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "gamma.begin", Event: "message", Pattern: `^begin$`}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
				if err := c.Session.Set(time.Minute, func(context.Context, *sdk.Context) (sdk.Result, error) {
					return sdk.Stop, nil
				}); err != nil {
					return sdk.Stop, err
				}
				return sdk.Stop, nil
			})
		},
	}
	if err := manager.Register(sessioner); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)

	for _, text := range []string{"card", "other", "begin", "continuation"} {
		if err := manager.HandleEvent(context.Background(), textEvent(text, 10001, 0, 20002)); err != nil {
			t.Fatalf("HandleEvent(%q): %v", text, err)
		}
	}

	counts, err := stats.Bucket(context.Background(), TriggerWindowTotal, 10001, 0)
	if err != nil {
		t.Fatal(err)
	}
	byEntry := map[string]TriggerCount{}
	for _, count := range counts {
		byEntry[count.PluginID+"|"+count.RuleID] = count
	}
	if got := byEntry["beta|beta.accept"]; got.Count != 1 || got.Stage != "accept" {
		t.Fatalf("accept entry = %+v, want 1 accept trigger", got)
	}
	if got := byEntry["gamma|gamma.session"]; got.Count != 1 || got.Stage != "session" {
		t.Fatalf("session entry = %+v, want 1 session trigger", got)
	}
	if got := byEntry["gamma|gamma.begin"]; got.Count != 1 || got.Stage != "rule" {
		t.Fatalf("rule entry = %+v, want 1 rule trigger", got)
	}
	if summary := stats.Status(); summary.Triggered != 3 {
		t.Fatalf("triggered = %d, want 3", summary.Triggered)
	}
}

// TestTriggerStatsDeniedAndCooldown verifies the two diagnostic outcomes.
func TestTriggerStatsDeniedAndCooldown(t *testing.T) {
	stats := NewTriggerStats(TriggerStatsOptions{Logger: statsTestLogger()})
	manager := NewWithOptions(&fakeSender{}, statsTestLogger(), Options{
		TriggerStats: stats,
		Policy:       sdk.Policy{Masters: map[int64][]int64{10001: {20002}}, Cooldown: time.Hour},
	})
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "guard", Version: "1", Events: []string{"message"}},
		rules: func(router sdk.Router) error {
			if err := router.Rule(sdk.Rule{
				ID: "guard.master", Event: "message", Pattern: `^admin$`, Permission: sdk.PermissionMaster,
			}, stopHandler("ok")); err != nil {
				return err
			}
			return router.Rule(sdk.Rule{ID: "guard.cool", Event: "message", Pattern: `^cool$`}, stopHandler("cool"))
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)

	// A non-master asks for a master-only rule: denied, and never counted as a
	// trigger.
	if err := manager.HandleEvent(context.Background(), textEvent("admin", 10001, 0, 20003)); err != nil {
		t.Fatal(err)
	}
	// The same cooling rule twice: the second hit is a cooldown skip.
	for i := 0; i < 2; i++ {
		if err := manager.HandleEvent(context.Background(), textEvent("cool", 10001, 0, 20002)); err != nil {
			t.Fatal(err)
		}
	}

	summary := stats.Status()
	if summary.Denied != 1 {
		t.Fatalf("denied = %d, want 1", summary.Denied)
	}
	if summary.Cooldown != 1 {
		t.Fatalf("cooldown = %d, want 1", summary.Cooldown)
	}
	if summary.Triggered != 1 {
		t.Fatalf("triggered = %d, want 1 (only the first cool hit)", summary.Triggered)
	}
}

// TestTriggerStatsGroupBucketsStayIsolated guards the account/group boundary:
// a group event increments its own bucket plus the global one, a private event
// only the global one, and no cross-group leakage occurs.
func TestTriggerStatsGroupBucketsStayIsolated(t *testing.T) {
	stats := NewTriggerStats(TriggerStatsOptions{Logger: statsTestLogger()})
	manager := NewWithOptions(&fakeSender{}, statsTestLogger(), Options{TriggerStats: stats})
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "pinger", Version: "1", Events: []string{"message"}},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "pinger.ping", Event: "message", Pattern: `^ping$`}, stopHandler("pong"))
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)

	for _, evt := range []*event.Event{
		textEvent("ping", 10001, 555, 20002),
		textEvent("ping", 10001, 555, 20003),
		textEvent("ping", 10001, 666, 20002),
		textEvent("ping", 10001, 0, 20002),
	} {
		if err := manager.HandleEvent(context.Background(), evt); err != nil {
			t.Fatal(err)
		}
	}

	ctx := context.Background()
	groupTotals := func(accountID, groupID int64) uint64 {
		counts, err := stats.Bucket(ctx, TriggerWindowTotal, accountID, groupID)
		if err != nil {
			t.Fatal(err)
		}
		var total uint64
		for _, count := range counts {
			total += count.Count
		}
		return total
	}
	if got := groupTotals(10001, 555); got != 2 {
		t.Fatalf("group 555 total = %d, want 2", got)
	}
	if got := groupTotals(10001, 666); got != 1 {
		t.Fatalf("group 666 total = %d, want 1", got)
	}
	if got := groupTotals(10002, 555); got != 0 {
		t.Fatalf("other account group total = %d, want 0", got)
	}
	if got := groupTotals(10001, 0); got != 4 {
		t.Fatalf("global total = %d, want 4", got)
	}
}

// TestTriggerStatsFlushMergesWithExistingBucket ensures a flush adds to the
// stored value instead of replacing it.
func TestTriggerStatsFlushMergesWithExistingBucket(t *testing.T) {
	backend := storage.NewMemory()
	defer backend.Close()
	store := backend.Scope(TriggerStatsNamespace)
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.Local)
	existing, err := encodeTriggerBucket(map[string]uint64{"alpha|alpha.hit": 5})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(context.Background(), "global:total", existing, 0); err != nil {
		t.Fatal(err)
	}
	stats := NewTriggerStats(TriggerStatsOptions{Store: backend, Logger: statsTestLogger(), Now: func() time.Time { return now }})
	for i := 0; i < 3; i++ {
		stats.Record(10001, 0, "alpha", "alpha.hit", TriggerOutcomeTriggered)
	}
	if err := stats.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if buckets, _, _, _ := stats.Pending(); buckets != 0 {
		t.Fatalf("pending buckets = %d, want 0", buckets)
	}
	raw, err := store.Get(context.Background(), "global:total")
	if err != nil {
		t.Fatal(err)
	}
	counts, err := decodeTriggerBucket(raw)
	if err != nil {
		t.Fatal(err)
	}
	if counts["alpha|alpha.hit"] != 8 {
		t.Fatalf("merged count = %d, want 8", counts["alpha|alpha.hit"])
	}
}

// flakyKV reports one CAS conflict so the retry loop is exercised.
type flakyKV struct {
	sdk.KVStore
	conflicts int
}

func (f *flakyKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte, ttl time.Duration) (bool, error) {
	if f.conflicts > 0 {
		f.conflicts--
		return false, nil
	}
	return f.KVStore.CompareAndSwap(ctx, key, expected, next, ttl)
}

type flakyProvider struct{ store *flakyKV }

func (p flakyProvider) Scope(string) sdk.KVStore { return p.store }

// TestTriggerStatsFlushRetriesAfterCASConflict proves a lost CAS race is
// re-read and retried instead of dropping the delta.
func TestTriggerStatsFlushRetriesAfterCASConflict(t *testing.T) {
	backend := storage.NewMemory()
	defer backend.Close()
	flaky := &flakyKV{KVStore: backend.Scope(TriggerStatsNamespace), conflicts: 2}
	// Seed the bucket so the flush takes the CAS path instead of SetNX.
	existing, err := encodeTriggerBucket(map[string]uint64{"seed|seed.rule": 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := flaky.Set(context.Background(), "global:total", existing, 0); err != nil {
		t.Fatal(err)
	}
	stats := NewTriggerStats(TriggerStatsOptions{Store: flakyProvider{store: flaky}, Logger: statsTestLogger()})
	stats.Record(10001, 0, "alpha", "alpha.hit", TriggerOutcomeTriggered)
	if err := stats.Flush(context.Background()); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}
	if flaky.conflicts != 0 {
		t.Fatalf("remaining conflicts = %d, want 0", flaky.conflicts)
	}
	counts, err := stats.Bucket(context.Background(), TriggerWindowTotal, 10001, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) != 2 {
		t.Fatalf("bucket = %+v, want the seed entry plus one count", counts)
	}
	for _, count := range counts {
		if count.PluginID == "alpha" && count.Count != 1 {
			t.Fatalf("alpha count = %d, want 1", count.Count)
		}
	}
}

// TestTriggerStatsBucketKeysAndTTL pins the storage layout from ADR 0014 §4.
func TestTriggerStatsBucketKeysAndTTL(t *testing.T) {
	now := time.Date(2026, 11, 29, 8, 30, 0, 0, time.Local)
	cases := []struct {
		window  TriggerWindow
		account int64
		group   int64
		want    string
		wantTTL time.Duration
	}{
		{TriggerWindowTotal, 10001, 0, "global:total", 0},
		{TriggerWindowMonth, 10001, 0, "global:month:2026-11", 0},
		{TriggerWindowDay, 10001, 0, "global:day:2026-11-29", 90 * 24 * time.Hour},
		{TriggerWindowTotal, 10001, 555, "group:10001:555:total", 0},
		{TriggerWindowMonth, 10001, 555, "group:10001:555:month:2026-11", 0},
		{TriggerWindowDay, 10001, 555, "group:10001:555:day:2026-11-29", 90 * 24 * time.Hour},
	}
	for _, tc := range cases {
		key := bucketKey(tc.window, tc.account, tc.group, now)
		if key != tc.want {
			t.Fatalf("bucketKey(%v,%d,%d) = %q, want %q", tc.window, tc.account, tc.group, key, tc.want)
		}
		if got := triggerBucketTTL(key); got != tc.wantTTL {
			t.Fatalf("ttl(%q) = %v, want %v", key, got, tc.wantTTL)
		}
	}
}

// TestTriggerStatsBucketEntryCap keeps one abnormal key space from growing a
// bucket without bound.
func TestTriggerStatsBucketEntryCap(t *testing.T) {
	stats := NewTriggerStats(TriggerStatsOptions{Logger: statsTestLogger(), MaxEntriesPerBucket: 3})
	for index := 0; index < 6; index++ {
		stats.Record(10001, 0, "cap", "cap.r"+string(rune('a'+index)), TriggerOutcomeTriggered)
	}
	if _, overflow, _, _ := stats.Pending(); overflow == 0 {
		t.Fatal("overflow = 0, want the cap to reject new entries")
	}
	counts, err := stats.Bucket(context.Background(), TriggerWindowTotal, 10001, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) != 3 {
		t.Fatalf("entries = %d, want 3", len(counts))
	}
}

// TestTriggerStatsCorruptBucketIsNotOverwritten proves a decode failure never
// erases the stored value.
func TestTriggerStatsCorruptBucketIsNotOverwritten(t *testing.T) {
	backend := storage.NewMemory()
	defer backend.Close()
	store := backend.Scope(TriggerStatsNamespace)
	const broken = `{"version":1,"entries":` // truncated on purpose
	if err := store.Set(context.Background(), "global:total", []byte(broken), 0); err != nil {
		t.Fatal(err)
	}
	stats := NewTriggerStats(TriggerStatsOptions{Store: backend, Logger: statsTestLogger()})
	stats.Record(10001, 0, "alpha", "alpha.hit", TriggerOutcomeTriggered)
	if err := stats.Flush(context.Background()); err == nil {
		t.Fatal("Flush() error = nil, want a decode failure")
	}
	raw, err := store.Get(context.Background(), "global:total")
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != broken {
		t.Fatalf("stored bucket = %q, want the original bytes", raw)
	}
	if buckets, _, _, corrupt := stats.Pending(); buckets == 0 || corrupt == 0 {
		t.Fatalf("pending=%d corrupt=%d, want the delta retained and counted", buckets, corrupt)
	}
}

// TestTriggerStatsNilEngineIsInert documents the bench path: a nil engine is
// safe to call and keeps no state.
func TestTriggerStatsNilEngineIsInert(t *testing.T) {
	var stats *TriggerStats
	stats.Record(10001, 555, "alpha", "alpha.hit", TriggerOutcomeTriggered)
	if err := stats.Flush(context.Background()); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}
	if summary := stats.Status(); summary.Triggered != 0 || summary.Plugins == nil {
		t.Fatalf("summary = %+v, want an empty but usable summary", summary)
	}
	if counts, err := stats.Bucket(context.Background(), TriggerWindowTotal, 0, 0); err != nil || len(counts) != 0 {
		t.Fatalf("bucket = %v, %v", counts, err)
	}
}

// TestTriggerStatsSeedReadsPersistedBaseline makes /status and the cards agree
// on the cross-restart cumulative total.
func TestTriggerStatsSeedReadsPersistedBaseline(t *testing.T) {
	backend := storage.NewMemory()
	defer backend.Close()
	store := backend.Scope(TriggerStatsNamespace)
	existing, err := json.Marshal(map[string]any{
		"version": 1,
		"entries": map[string]uint64{"alpha|alpha.hit": 4, "beta|beta.accept": 6},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(context.Background(), "global:total", existing, 0); err != nil {
		t.Fatal(err)
	}
	stats := NewTriggerStats(TriggerStatsOptions{Store: backend, Logger: statsTestLogger()})
	if err := stats.Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	summary := stats.Status()
	if summary.Triggered != 10 || summary.Plugins["alpha"] != 4 || summary.Plugins["beta"] != 6 {
		t.Fatalf("seeded summary = %+v, want 10 split 4/6", summary)
	}
	// Seeding twice must not double count.
	if err := stats.Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := stats.Status().Triggered; got != 10 {
		t.Fatalf("triggered after second seed = %d, want 10", got)
	}
	stats.Record(10001, 0, "alpha", "alpha.hit", TriggerOutcomeTriggered)
	if got := stats.Status().Triggered; got != 11 {
		t.Fatalf("triggered after record = %d, want 11", got)
	}
}

// TestTriggerStatsDayAndMonthRollover keeps one total but separate windows.
func TestTriggerStatsDayAndMonthRollover(t *testing.T) {
	now := time.Date(2026, 11, 29, 23, 0, 0, 0, time.Local)
	stats := NewTriggerStats(TriggerStatsOptions{Logger: statsTestLogger(), Now: func() time.Time { return now }})
	stats.Record(10001, 0, "alpha", "alpha.hit", TriggerOutcomeTriggered)
	now = time.Date(2026, 12, 1, 1, 0, 0, 0, time.Local)
	stats.Record(10001, 0, "alpha", "alpha.hit", TriggerOutcomeTriggered)

	ctx := context.Background()
	total, err := stats.Bucket(ctx, TriggerWindowTotal, 10001, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(total) != 1 || total[0].Count != 2 {
		t.Fatalf("total = %+v, want 2", total)
	}
	day, err := stats.Bucket(ctx, TriggerWindowDay, 10001, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(day) != 1 || day[0].Count != 1 {
		t.Fatalf("day bucket = %+v, want only the current day", day)
	}
	month, err := stats.Bucket(ctx, TriggerWindowMonth, 10001, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(month) != 1 || month[0].Count != 1 {
		t.Fatalf("month bucket = %+v, want only the current month", month)
	}
}
