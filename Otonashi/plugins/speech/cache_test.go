package speech

// cache_test.go pins the two cache invariants the hotfix restored: clearing a
// group must drop the achievement profile, and a confirmed index write must make
// the next message skip both index reads.

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// TestClearGroupInvalidatesProfileAndReUnlocks proves a wiped group really
// re-unlocks its first achievement instead of hitting a stale profile cache.
func TestClearGroupInvalidatesProfileAndReUnlocks(t *testing.T) {
	store := newMemStore()
	sender := &fakeSender{}
	plugin := pluginAt(t, testNow, Options{})
	accept := func() {
		t.Helper()
		ctx := newContextWith(sender, store, newEvent(testEvent{UserID: 60001, Segments: textEvent("清群测试")}))
		if _, err := plugin.accept(context.Background(), ctx); err != nil {
			t.Fatalf("accept: %v", err)
		}
	}
	accept()
	profileKey := achievementKey(10001, 20002, 60001)
	var first AchievementProfile
	if err := json.Unmarshal(store.raw(t, profileKey), &first); err != nil {
		t.Fatalf("read profile: %v", err)
	}
	if _, done := first.Unlocked["speech.first_word"]; !done {
		t.Fatalf("first message did not unlock: %+v", first)
	}
	// The profile is now cached, which is exactly the state that used to leak.
	if _, ok := plugin.store.cache.profile(profileKey); !ok {
		t.Fatal("profile cache was not populated")
	}

	ctx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#确认清除统计")}))
	ctx.Permissions = sdk.Permissions{IsMaster: true}
	if _, err := plugin.store.clearGroup(context.Background(), ctx, 10001, 20002); err != nil {
		t.Fatalf("clearGroup: %v", err)
	}
	if _, ok := plugin.store.cache.profile(profileKey); ok {
		t.Fatal("profile cache survived clearGroup")
	}
	if raw := store.raw(t, profileKey); len(raw) != 0 {
		t.Fatalf("achievement key survived clearGroup: %s", raw)
	}
	// The wiped group also leaves the account index.
	var index accountIndex
	if raw := store.raw(t, accountKey(10001)); len(raw) > 0 {
		if err := json.Unmarshal(raw, &index); err != nil {
			t.Fatalf("read account index: %v", err)
		}
	}
	if containsID(index.Groups, 20002) {
		t.Fatalf("account index still lists the cleared group: %+v", index)
	}

	// One new message must recreate both indexes and unlock again.
	accept()
	var again AchievementProfile
	if err := json.Unmarshal(store.raw(t, profileKey), &again); err != nil {
		t.Fatalf("read profile after clear: %v", err)
	}
	if _, done := again.Unlocked["speech.first_word"]; !done {
		t.Fatalf("achievement was not unlocked again after the wipe: %+v", again)
	}
	if members := groupMembers(context.Background(), ctx, 10001, 20002); !containsID(members, 60001) {
		t.Fatalf("member index was not rebuilt: %v", members)
	}
	if !containsID(accountGroups(context.Background(), ctx, 10001).Groups, 20002) {
		t.Fatalf("account index was not rebuilt: %+v", accountGroups(context.Background(), ctx, 10001))
	}
}

// TestIndexCacheSkipsReadsAfterFirstWrite measures the reads directly: after the
// first message, four more messages must not touch g: or idx: at all.
func TestIndexCacheSkipsReadsAfterFirstWrite(t *testing.T) {
	store := newMemStore()
	plugin := pluginAt(t, testNow, Options{})
	sender := &fakeSender{}
	run := func() {
		t.Helper()
		ctx := newContextWith(sender, store, newEvent(testEvent{UserID: 60002, Segments: textEvent("索引缓存")}))
		if _, err := plugin.accept(context.Background(), ctx); err != nil {
			t.Fatalf("accept: %v", err)
		}
	}
	run()
	afterFirst := store.gets
	for index := 0; index < 4; index++ {
		run()
	}
	if delta := store.gets - afterFirst; delta != 0 {
		t.Fatalf("index reads after the first message = %d, want 0", delta)
	}
	if !plugin.store.cache.groupKnown(10001, 20002) {
		t.Fatal("group set was not populated after the confirmed write")
	}
	if !plugin.store.cache.memberKnown(groupKey(10001, 20002), 60002) {
		t.Fatal("member set was not populated after the confirmed write")
	}

	// A wipe must clear both sets so the next message rebuilds them.
	ctx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#确认清除统计")}))
	if _, err := plugin.store.clearGroup(context.Background(), ctx, 10001, 20002); err != nil {
		t.Fatalf("clearGroup: %v", err)
	}
	if plugin.store.cache.groupKnown(10001, 20002) {
		t.Fatal("group set survived clearGroup")
	}
	if plugin.store.cache.memberKnown(groupKey(10001, 20002), 60002) {
		t.Fatal("member set survived clearGroup")
	}
	before := store.gets
	run()
	if store.gets == before {
		t.Fatal("index reads were skipped after clearGroup, so the rebuild never happened")
	}
	if members := groupMembers(context.Background(), ctx, 10001, 20002); !containsID(members, 60002) {
		t.Fatalf("member index was not rebuilt: %v", members)
	}
}

// TestIndexCacheIgnoresFailedReads proves the cache is only filled from a real
// read or a successful swap, never from a failed attempt.
func TestIndexCacheIgnoresFailedReads(t *testing.T) {
	cache := newStatsCache()
	store := &failingStore{err: errStatsStore}
	ctx := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("hi")}))
	if err := ensureGroupMember(context.Background(), ctx, cache, 10001, 20002, 60003); err == nil {
		t.Fatal("ensureGroupMember ignored a storage error")
	}
	if cache.memberKnown(groupKey(10001, 20002), 60003) {
		t.Fatal("a failed read populated the member set")
	}
	if err := ensureAccountGroup(context.Background(), ctx, cache, 10001, 20002, testNow); err == nil {
		t.Fatal("ensureAccountGroup ignored a storage error")
	}
	if cache.groupKnown(10001, 20002) {
		t.Fatal("a failed read populated the group set")
	}
}

// TestQueryTargetSkipsBotAndAll is the regression for a phone client that
// pre-fills "@bot " before the command.
func TestQueryTargetSkipsBotAndAll(t *testing.T) {
	bot := int64(10001)
	build := func(segments ...sdk.Segment) *sdk.Context {
		return newContextWith(&fakeSender{}, newMemStore(), newEvent(testEvent{Segments: segments}))
	}
	at := func(qq any) sdk.Segment { return sdk.Segment{Type: "at", Data: map[string]any{"qq": qq}} }
	cases := []struct {
		name     string
		segments []sdk.Segment
		want     int64
	}{
		{"bot only", []sdk.Segment{at(bot), sdk.Text(" #水群查询")}, 0},
		{"bot then member", []sdk.Segment{at(bot), sdk.Text(" #水群查询 "), at(70007)}, 70007},
		{"member first", []sdk.Segment{at(70008), sdk.Text(" #水群查询")}, 70008},
		{"trailing number", []sdk.Segment{sdk.Text("#水群查询 70009")}, 70009},
		{"bot and trailing number", []sdk.Segment{at(bot), sdk.Text(" #水群查询 70010")}, 70010},
		{"at all", []sdk.Segment{at("all"), sdk.Text(" #水群查询")}, 0},
		{"numeric string", []sdk.Segment{at("70011"), sdk.Text(" #水群查询")}, 70011},
		{"nothing", []sdk.Segment{sdk.Text("#水群查询")}, 0},
	}
	for _, testCase := range cases {
		if got := queryTarget(build(testCase.segments...)); got != testCase.want {
			t.Fatalf("%s: queryTarget = %d, want %d", testCase.name, got, testCase.want)
		}
	}
	// A non-numeric trailing argument is not a target.
	if got := queryTarget(build(sdk.Text("#水群查询 abc"))); got != 0 {
		t.Fatalf("non-numeric argument produced %d", got)
	}
}

// TestAchievementCommandsRequireGroup keeps a private chat from rendering an
// empty wall labelled with a placeholder group id.
func TestAchievementCommandsRequireGroup(t *testing.T) {
	plugin := pluginAt(t, testNow, Options{})
	private := func(text string) *sdk.Context {
		event := newEvent(testEvent{Segments: textEvent(text)})
		event.MessageType = "private"
		event.GroupID = 0
		ctx := newContextWith(&fakeSender{}, newMemStore(), event)
		ctx.Runtime.GroupID = 0
		return ctx
	}
	cases := []struct {
		text string
		want string
	}{
		{"#水群成就", "水群成就请在群聊中查看。"},
		{"#水群成就详情 初次开口", "水群成就请在群聊中查看。"},
		{"#水群专属成就", "群专属成就请在群聊中查看。"},
		{"#水群专属成就详情 本群问候", "群专属成就请在群聊中查看。"},
	}
	for _, testCase := range cases {
		ctx := private(testCase.text)
		sender := ctx.Sender.(*fakeSender)
		switch testCase.text {
		case "#水群成就":
			_, _ = plugin.handleAchievements(context.Background(), ctx)
		case "#水群成就详情 初次开口":
			_, _ = plugin.handleAchievementDetail(context.Background(), ctx)
		case "#水群专属成就":
			_, _ = plugin.handleCustomAchievements(context.Background(), ctx)
		default:
			_, _ = plugin.handleCustomDetail(context.Background(), ctx)
		}
		if got := sender.lastText(); got != testCase.want {
			t.Fatalf("%s reply = %q, want %q", testCase.text, got, testCase.want)
		}
	}
}
