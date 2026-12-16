package speech

// commands_test.go drives every command handler with the real data model, so a
// regression in the arguments, the permission gate or the fallback shows up here.

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestRankCardCarriesEveryOption(t *testing.T) {
	store := newMemStore()
	sender := &fakeSender{}
	renderer := &fakeRenderer{data: mustPNG(t)}
	plugin := newTestPlugin(t, Options{})
	week := isoWeekKey(testNow)
	seedGroupRaw(t, store, 10001, 20002, []UserStats{
		{UserID: 30003, Nickname: "甲", Total: 40, TotalWords: 400, ActiveDays: 4, Weekly: map[string]CountWords{week: {Count: 12, Words: 120}}},
		{UserID: 40004, Nickname: "乙", Total: 20, TotalWords: 200, ActiveDays: 2, Weekly: map[string]CountWords{week: {Count: 6, Words: 60}}},
	})
	ctx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群排行")}))
	ctx.Render = renderer
	if result, err := plugin.handleRank(context.Background(), ctx); err != nil || result != sdk.Stop {
		t.Fatalf("handleRank = %v,%v", result, err)
	}
	request, ok := renderer.lastRequest()
	if !ok {
		t.Fatal("no render request")
	}
	options := request.Options
	if options.Width != cardWidth || options.DeviceScaleFactor != 2 || options.WaitUntil != sdk.WaitDocumentStable {
		t.Fatalf("options = %+v", options)
	}
	if options.WaitSelector != "#ready" || options.CaptureSelector != ".card" || !options.OmitBackground {
		t.Fatalf("options = %+v", options)
	}
	if !strings.Contains(request.HTML, "甲") || !strings.Contains(request.HTML, "乙") {
		t.Fatal("board HTML misses a member")
	}
	if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") {
		t.Fatal("board HTML references the public network")
	}
	if strings.Contains(request.HTML, "style=\"") {
		t.Fatal("board HTML uses an inline style attribute")
	}
	if got := sender.lastText(); got != "" {
		t.Fatalf("image reply also sent text %q", got)
	}
}

// seedGroupRaw writes the records and both indexes in one step.
func seedGroupRaw(t *testing.T, store *memStore, account, group int64, members []UserStats) {
	t.Helper()
	ids := make([]int64, 0, len(members))
	for _, stats := range members {
		store.seed(t, userKey(account, group, stats.UserID), stats)
		ids = append(ids, stats.UserID)
	}
	store.seed(t, groupKey(account, group), groupIndex{Users: ids})
	store.seed(t, accountKey(account), accountIndex{Groups: []int64{group}, EarliestUnix: testNow.Unix()})
}

func TestRankFallsBackToText(t *testing.T) {
	store := newMemStore()
	sender := &fakeSender{}
	plugin := newTestPlugin(t, Options{})
	week := isoWeekKey(testNow)
	seedGroupRaw(t, store, 10001, 20002, []UserStats{
		{UserID: 30003, Nickname: "甲", Total: 4, TotalWords: 40, Weekly: map[string]CountWords{week: {Count: 4, Words: 40}}},
	})
	ctx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群排行")}))
	ctx.Render = &fakeRenderer{fail: true}
	if _, err := plugin.handleRank(context.Background(), ctx); err != nil {
		t.Fatalf("handleRank: %v", err)
	}
	text := sender.lastText()
	if !strings.Contains(text, "群发言排行") || !strings.Contains(text, "甲") {
		t.Fatalf("fallback = %q", text)
	}
}

func TestRankUsesTheRequestedPeriod(t *testing.T) {
	store := newMemStore()
	sender := &fakeSender{}
	plugin := newTestPlugin(t, Options{})
	day := testNow.Format("2006-01-02")
	year := testNow.Format("2006")
	store.seed(t, userKey(10001, 20002, 30003), UserStats{UserID: 30003, Nickname: "甲", Total: 9, TotalWords: 90,
		Daily:  map[string]CountWords{day: {Count: 2, Words: 20}},
		Yearly: map[string]CountWords{year: {Count: 9, Words: 90}},
	})
	store.seed(t, groupKey(10001, 20002), groupIndex{Users: []int64{30003}})
	ctx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群排行 日")}))
	ctx.Render = &fakeRenderer{fail: true}
	if _, err := plugin.handleRank(context.Background(), ctx); err != nil {
		t.Fatalf("handleRank: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "今日") {
		t.Fatalf("fallback = %q, want the daily label", text)
	}
}

func TestRankOutsideGroupAnswersText(t *testing.T) {
	plugin := newTestPlugin(t, Options{})
	sender := &fakeSender{}
	event := newEvent(testEvent{Segments: textEvent("#水群排行")})
	event.MessageType = "private"
	event.GroupID = 0
	ctx := newContextWith(sender, newMemStore(), event)
	ctx.Runtime.GroupID = 0
	if _, err := plugin.handleRank(context.Background(), ctx); err != nil {
		t.Fatalf("handleRank: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "群聊") {
		t.Fatalf("reply = %q", text)
	}
}

func TestQueryAggregatesAcrossGroups(t *testing.T) {
	store := newMemStore()
	sender := &fakeSender{}
	plugin := newTestPlugin(t, Options{})
	store.seed(t, userKey(10001, 20002, 30003), UserStats{UserID: 30003, Nickname: "甲", Total: 7, TotalWords: 70, ActiveDays: 2})
	store.seed(t, userKey(10001, 20003, 30003), UserStats{UserID: 30003, Nickname: "甲", Total: 3, TotalWords: 30, ActiveDays: 1})
	store.seed(t, accountKey(10001), accountIndex{Groups: []int64{20002, 20003}})
	ctx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群查询")}))
	if _, err := plugin.handleQuery(context.Background(), ctx); err != nil {
		t.Fatalf("handleQuery: %v", err)
	}
	text := sender.lastText()
	for _, needle := range []string{"覆盖群聊：2 个", "总发言：10 条", "总字数：100 字"} {
		if !strings.Contains(text, needle) {
			t.Fatalf("report %q misses %q", text, needle)
		}
	}
}

func TestQueryWithoutDataAnswersText(t *testing.T) {
	plugin := newTestPlugin(t, Options{})
	sender := &fakeSender{}
	ctx := newContextWith(sender, newMemStore(), newEvent(testEvent{Segments: textEvent("#水群查询 123456")}))
	if _, err := plugin.handleQuery(context.Background(), ctx); err != nil {
		t.Fatalf("handleQuery: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "没有找到") {
		t.Fatalf("reply = %q", text)
	}
}

func TestGroupAndGlobalStatsRender(t *testing.T) {
	store := newMemStore()
	sender := &fakeSender{}
	plugin := newTestPlugin(t, Options{})
	day := testNow.Format("2006-01-02")
	seedGroupRaw(t, store, 10001, 20002, []UserStats{
		{UserID: 30003, Nickname: "甲", Total: 5, TotalWords: 50, Daily: map[string]CountWords{day: {Count: 2, Words: 20}}},
		{UserID: 40004, Nickname: "乙", Total: 3, TotalWords: 30, Daily: map[string]CountWords{day: {Count: 1, Words: 10}}},
	})
	ctx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群群统计")}))
	if _, err := plugin.handleGroupStats(context.Background(), ctx); err != nil {
		t.Fatalf("handleGroupStats: %v", err)
	}
	text := sender.lastText()
	if !strings.Contains(text, "成员数：2 人") || !strings.Contains(text, "今日发言：3 条") {
		t.Fatalf("group stats = %q", text)
	}
	if _, err := plugin.handleGlobalStats(context.Background(), ctx); err != nil {
		t.Fatalf("handleGlobalStats: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "统计群聊：1 个") || !strings.Contains(text, "覆盖成员：2 人") {
		t.Fatalf("global stats = %q", text)
	}
	if _, err := plugin.handleGroupList(context.Background(), ctx); err != nil {
		t.Fatalf("handleGroupList: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "已统计群聊：1 个") {
		t.Fatalf("group list = %q", text)
	}
}

func TestAchievementWallAndDetail(t *testing.T) {
	store := newMemStore()
	sender := &fakeSender{}
	plugin := newTestPlugin(t, Options{})
	store.seed(t, achievementKey(10001, 20002, 30003), AchievementProfile{
		Unlocked: map[string]UnlockedAch{"speech.first_word": {UnlockedAt: testNow.Unix()}},
	})
	ctx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群成就")}))
	if _, err := plugin.handleAchievements(context.Background(), ctx); err != nil {
		t.Fatalf("handleAchievements: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "已解锁 1 / 19 项") || !strings.Contains(text, "初次开口") {
		t.Fatalf("wall = %q", text)
	}
	detail := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群成就详情 水群之神")}))
	if _, err := plugin.handleAchievementDetail(context.Background(), detail); err != nil {
		t.Fatalf("handleAchievementDetail: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "本群累计发言达到 50000 条") {
		t.Fatalf("detail = %q", text)
	}
}

func TestAchievementWallHonoursDisabledSwitch(t *testing.T) {
	plugin := newTestPlugin(t, Options{})
	sender := &fakeSender{}
	ctx := newContextWith(sender, newMemStore(), newEvent(testEvent{Segments: textEvent("#水群成就")}))
	ctx.Config = fakeConfig{"achievements_enabled": json.RawMessage("false")}
	if _, err := plugin.handleAchievements(context.Background(), ctx); err != nil {
		t.Fatalf("handleAchievements: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "已关闭") {
		t.Fatalf("reply = %q", text)
	}
}

func TestCustomAchievementsComeFromTheGroupConfig(t *testing.T) {
	plugin := newTestPlugin(t, Options{})
	sender := &fakeSender{}
	custom := `[{"id":"group.hi","name":"本群问候","desc":"打个招呼","tier":"special","condition":{"type":"text_contains","text":"早安"}}]`
	ctx := newContextWith(sender, newMemStore(), newEvent(testEvent{Segments: textEvent("#水群专属成就")}))
	ctx.Config = fakeConfig{"achievements_enabled": json.RawMessage("true"), "custom_achievements_json": json.RawMessage(strconv.Quote(custom))}
	if _, err := plugin.handleCustomAchievements(context.Background(), ctx); err != nil {
		t.Fatalf("handleCustomAchievements: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "本群专属成就（1 项）") {
		t.Fatalf("custom list = %q", text)
	}
}
