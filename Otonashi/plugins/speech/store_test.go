package speech

// store_test.go proves the counting rules, the configuration layering and the
// compare-and-swap retry path.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestCountableMessageRules(t *testing.T) {
	cfg := defaultConfig()
	group := &sdk.Event{PostType: "message", MessageType: "group", GroupID: 2, UserID: 3, Message: []sdk.Segment{sdk.Text("你好 world")}}
	if words, ok := countableMessage(group, cfg, 1); !ok || words != 8 {
		t.Fatalf("countable = %d,%v want 8,true", words, ok)
	}
	// The bot's own messages are excluded unless the option is on.
	bot := &sdk.Event{PostType: "message", MessageType: "group", GroupID: 2, UserID: 1, Message: []sdk.Segment{sdk.Text("hi")}}
	if _, ok := countableMessage(bot, cfg, 1); ok {
		t.Fatal("bot message was counted")
	}
	cfg.CountBotMessages = true
	if _, ok := countableMessage(bot, cfg, 1); !ok {
		t.Fatal("bot message was skipped despite count_bot_messages")
	}
	// Private messages and non-message events never count.
	private := &sdk.Event{PostType: "message", MessageType: "private", UserID: 3, Message: []sdk.Segment{sdk.Text("hi")}}
	if _, ok := countableMessage(private, cfg, 1); ok {
		t.Fatal("private message was counted")
	}
	notice := &sdk.Event{PostType: "notice", MessageType: "group", GroupID: 2, UserID: 3}
	if _, ok := countableMessage(notice, cfg, 1); ok {
		t.Fatal("notice was counted")
	}
	// A non-text segment still carries one unit.
	mixed := &sdk.Event{PostType: "message", MessageType: "group", GroupID: 2, UserID: 3, Message: []sdk.Segment{sdk.Text("ab"), {Type: "image", Data: map[string]any{}}}}
	if words, ok := countableMessage(mixed, cfg, 1); !ok || words != 3 {
		t.Fatalf("mixed words = %d, want 3", words)
	}
	// only_text_messages rejects any message carrying another segment.
	cfg.OnlyTextMessages = true
	if _, ok := countableMessage(mixed, cfg, 1); ok {
		t.Fatal("only_text_messages accepted a non-text segment")
	}
	if _, ok := countableMessage(group, cfg, 1); !ok {
		t.Fatal("only_text_messages rejected a pure text message")
	}
	// enable_word_count off keeps the message count but drops the words.
	cfg.OnlyTextMessages = false
	cfg.EnableWordCount = false
	if words, ok := countableMessage(group, cfg, 1); !ok || words != 0 {
		t.Fatalf("words = %d, want 0 with enable_word_count off", words)
	}
	// Missing identifiers can never be counted.
	if _, ok := countableMessage(&sdk.Event{PostType: "message", MessageType: "group", UserID: 3}, cfg, 1); ok {
		t.Fatal("event without a group id was counted")
	}
	if _, ok := countableMessage(group, cfg, 0); ok {
		t.Fatal("event without an account was counted")
	}
}

type rawOverride []byte

func (r rawOverride) overrideJSON() ([]byte, error) { return []byte(r), nil }

func TestLoadConfigThreeLayers(t *testing.T) {
	view := fakeConfig{
		"display_count":    json.RawMessage("12"),
		"only_notify_rare": json.RawMessage("false"),
		"use_picture":      json.RawMessage("false"),
	}
	cfg := loadConfig(nil, view)
	if cfg.DisplayCount != 12 || cfg.OnlyNotifyRare || cfg.UsePicture {
		t.Fatalf("view layer not applied: %+v", cfg)
	}
	if cfg.GlobalStatsDisplayCount != defaultGlobalDisplayCount || !cfg.RecordMessage {
		t.Fatalf("defaults lost: %+v", cfg)
	}
	override := rawOverride(`{"display_count":7,"use_picture":true,"enable_word_count":false}`)
	cfg = loadConfig(override, view)
	if cfg.DisplayCount != 7 || !cfg.UsePicture || cfg.EnableWordCount {
		t.Fatalf("override layer not applied: %+v", cfg)
	}
	if cfg.OnlyNotifyRare {
		t.Fatal("override dropped the view value it did not set")
	}
	// Broken override JSON is ignored instead of resetting the settings.
	cfg = loadConfig(rawOverride("{"), view)
	if cfg.DisplayCount != 12 {
		t.Fatalf("broken override changed settings: %+v", cfg)
	}
	// Clamping protects the render path.
	cfg = loadConfig(rawOverride(`{"display_count":999,"global_stats_display_count":1}`), nil)
	if cfg.DisplayCount != maxDisplayCount || cfg.GlobalStatsDisplayCount != 3 {
		t.Fatalf("clamp failed: %+v", cfg)
	}
}

func TestConfigSchemaCoversEveryKey(t *testing.T) {
	schema := configSchema()
	seen := map[string]bool{}
	for _, field := range schema.Fields {
		if seen[field.Key] {
			t.Fatalf("duplicate key %q", field.Key)
		}
		seen[field.Key] = true
	}
	for _, key := range []string{"enabled", "record_message", "enable_word_count", "only_text_messages", "count_bot_messages", "display_count", "global_stats_display_count", "use_picture", "use_forward", "achievements_enabled", "unlock_notify", "only_notify_rare", "custom_achievements_json"} {
		if !seen[key] {
			t.Fatalf("schema misses %q", key)
		}
	}
}

func TestMaskAndSanitize(t *testing.T) {
	if got := maskGroupID(123456789); got != "12*****89" {
		t.Fatalf("mask = %q", got)
	}
	if got := maskGroupID(12); got != "**" {
		t.Fatalf("short mask = %q", got)
	}
	if got := sanitizeNickname("  bad\nname\x00 "); got != "bad name" {
		t.Fatalf("sanitize = %q", got)
	}
	long := ""
	for index := 0; index < 64; index++ {
		long += "字"
	}
	if got := sanitizeNickname(long); len([]rune(got)) != 32 {
		t.Fatalf("nickname length = %d", len([]rune(got)))
	}
}

func TestFormatCountAndLevels(t *testing.T) {
	cases := map[uint64]string{0: "0", 7: "7", 999: "999", 1000: "1,000", 1234567: "1,234,567"}
	for value, want := range cases {
		if got := formatCount(value); got != want {
			t.Fatalf("formatCount(%d) = %q want %q", value, got, want)
		}
	}
	if levelOf(0, 10) != 0 || levelOf(10, 10) != 5 || levelOf(5, 10) != 2 {
		t.Fatal("levelOf buckets are off")
	}
	if initialOf("  阿") != "阿" || initialOf("") != "·" {
		t.Fatal("initialOf produced the wrong placeholder")
	}
}

func TestSplitTextKeepsRunesAndBounds(t *testing.T) {
	parts := splitText("一二三四五六七八九十", 4, 5)
	if len(parts) != 3 {
		t.Fatalf("parts = %d, want 3", len(parts))
	}
	for _, part := range parts {
		if len([]rune(part)) > 4 {
			t.Fatalf("part %q exceeds the limit", part)
		}
	}
	if parts := splitText("短", 4, 5); len(parts) != 1 {
		t.Fatalf("short text split into %d parts", len(parts))
	}
}

func TestRecordRetriesWithoutLosingIncrement(t *testing.T) {
	store := newMemStore()
	sender := &fakeSender{}
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	event := newEvent(testEvent{Segments: textEvent("你好")})
	ctx := newContextWith(sender, store, event)
	stats := newStatsStore()

	first, err := stats.record(context.Background(), ctx, now, "测试员", 2)
	if err != nil {
		t.Fatalf("first record: %v", err)
	}
	if first.Total != 1 || first.TotalWords != 2 || first.ActiveDays != 1 {
		t.Fatalf("first record = %+v", first)
	}
	key := userKey(10001, 20002, 30003)
	// The next CAS loses the race to another process that added ten messages.
	store.injectAt = store.casCall + 1
	store.injectLocked = func(target *memStore) {
		var current UserStats
		if err := json.Unmarshal(target.values[key], &current); err != nil {
			t.Fatalf("inject unmarshal: %v", err)
		}
		current.Total += 10
		current.TotalWords += 100
		encoded, err := json.Marshal(current)
		if err != nil {
			t.Fatalf("inject marshal: %v", err)
		}
		target.values[key] = encoded
	}
	second, err := stats.record(context.Background(), ctx, now, "测试员", 3)
	if err != nil {
		t.Fatalf("second record: %v", err)
	}
	if second.Total != 12 {
		t.Fatalf("total = %d, want 12 (10 concurrent + 1 ours + 1 previous)", second.Total)
	}
	if second.TotalWords != 105 {
		t.Fatalf("words = %d, want 105", second.TotalWords)
	}
	if _, ok := second.Daily[now.Format("2006-01-02")]; !ok {
		t.Fatal("daily bucket missing")
	}
	if second.Weekly[isoWeekKey(now)].Count != 2 {
		t.Fatalf("weekly count = %d", second.Weekly[isoWeekKey(now)].Count)
	}
}

func TestRecordNeverOverwritesCorruptRecord(t *testing.T) {
	store := newMemStore()
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	event := newEvent(testEvent{Segments: textEvent("你好")})
	ctx := newContextWith(&fakeSender{}, store, event)
	key := userKey(10001, 20002, 30003)
	store.mu.Lock()
	store.values[key] = []byte("{not json")
	store.mu.Unlock()
	stats := newStatsStore()
	if _, err := stats.record(context.Background(), ctx, now, "测试员", 1); !errors.Is(err, errCorruptRecord) {
		t.Fatalf("err = %v, want errCorruptRecord", err)
	}
	if raw := string(store.raw(t, key)); raw != "{not json" {
		t.Fatalf("corrupt record was overwritten: %q", raw)
	}
	if store.writes != 0 {
		t.Fatalf("writes = %d, want 0", store.writes)
	}
}

func TestEnsureIndexesIsIdempotent(t *testing.T) {
	store := newMemStore()
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	ctx := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("hi")}))
	stats := newStatsStore()
	for index := 0; index < 3; index++ {
		if err := stats.ensureIndexes(context.Background(), ctx, now); err != nil {
			t.Fatalf("ensureIndexes: %v", err)
		}
	}
	members := groupMembers(context.Background(), ctx, 10001, 20002)
	if len(members) != 1 || members[0] != 30003 {
		t.Fatalf("members = %v", members)
	}
	index := accountGroups(context.Background(), ctx, 10001)
	if len(index.Groups) != 1 || index.EarliestUnix != now.Unix() {
		t.Fatalf("account index = %+v", index)
	}
}

func TestProfileSnapshotSeedsCacheAndMutateIsCached(t *testing.T) {
	store := newMemStore()
	ctx := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("hi")}))
	stats := newStatsStore()
	key := achievementKey(10001, 20002, 30003)
	profile, raw, ok := stats.profileSnapshot(context.Background(), ctx, key)
	if !ok || raw != nil || len(profile.Unlocked) != 0 {
		t.Fatalf("empty snapshot = %+v,%v,%v", profile, raw, ok)
	}
	getsAfterSeed := store.gets
	if _, _, err := stats.mutateProfileFrom(context.Background(), ctx, key, profile, raw, func(target *AchievementProfile) bool {
		target.Unlocked["x"] = UnlockedAch{UnlockedAt: 1}
		return true
	}); err != nil {
		t.Fatalf("mutate: %v", err)
	}
	again, _, ok := stats.profileSnapshot(context.Background(), ctx, key)
	if !ok {
		t.Fatal("snapshot after mutate failed")
	}
	if _, done := again.Unlocked["x"]; !done {
		t.Fatalf("cache did not carry the mutation: %+v", again)
	}
	if store.gets != getsAfterSeed {
		t.Fatalf("second snapshot performed %d extra reads", store.gets-getsAfterSeed)
	}
}

func TestClearGroupRemovesMembersAndAchievements(t *testing.T) {
	store := newMemStore()
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	ctx := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("hi")}))
	stats := newStatsStore()
	if err := stats.ensureIndexes(context.Background(), ctx, now); err != nil {
		t.Fatalf("ensureIndexes: %v", err)
	}
	if _, err := stats.record(context.Background(), ctx, now, "测试员", 1); err != nil {
		t.Fatalf("record: %v", err)
	}
	store.seed(t, achievementKey(10001, 20002, 30003), AchievementProfile{Unlocked: map[string]UnlockedAch{"a": {UnlockedAt: 1}}})
	removed, err := stats.clearGroup(context.Background(), ctx, 10001, 20002)
	if err != nil || removed != 1 {
		t.Fatalf("clearGroup = %d,%v", removed, err)
	}
	for _, key := range store.keys() {
		if key == userKey(10001, 20002, 30003) || key == achievementKey(10001, 20002, 30003) || key == groupKey(10001, 20002) {
			t.Fatalf("key %q survived clearGroup", key)
		}
	}
}
