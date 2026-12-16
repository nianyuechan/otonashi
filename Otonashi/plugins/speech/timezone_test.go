package speech

// timezone_test.go pins the local-time decisions: buckets, the board subtitle,
// the streak walk and the night/morning achievements all follow Options.Location
// instead of UTC (ADR 0030 §1).

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// cst is a fixed +08:00 zone: the deployment zone, but never the host zone.
func cst() *time.Location { return time.FixedZone("CST", 8*3600) }

func atCST(hour, minute int) time.Time {
	return time.Date(2026, 12, 14, hour, minute, 0, 0, cst())
}

// pluginAt builds a plugin whose clock and zone are both pinned.
func pluginAt(t *testing.T, now time.Time, opts Options) *speechPlugin {
	t.Helper()
	opts.Now = fixedNow(now)
	opts.Location = now.Location()
	return newTestPlugin(t, opts)
}

// TestCrossMidnightBucketsFollowLocalZone is the regression for the UTC bucket
// bug: 00:30+08:00 is the previous UTC day, yet it must open the new local day.
func TestCrossMidnightBucketsFollowLocalZone(t *testing.T) {
	now := atCST(0, 30)
	if utcDay := now.UTC().Format("2006-01-02"); utcDay == now.Format("2006-01-02") {
		t.Fatalf("fixture is not cross-midnight: utc=%s local=%s", utcDay, now.Format("2006-01-02"))
	}
	store := newMemStore()
	plugin := pluginAt(t, now, Options{})
	ctx := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("午夜航班"), Nickname: "甲"}))
	if decision, err := plugin.accept(context.Background(), ctx); err != nil || decision != sdk.AcceptNextPlugin {
		t.Fatalf("accept = %v,%v", decision, err)
	}
	var stats UserStats
	if err := json.Unmarshal(store.raw(t, userKey(10001, 20002, 30003)), &stats); err != nil {
		t.Fatalf("read stats: %v", err)
	}
	if _, ok := stats.Daily[now.Format("2006-01-02")]; !ok {
		t.Fatalf("no local day bucket: %+v", stats.Daily)
	}
	if _, ok := stats.Daily[now.UTC().Format("2006-01-02")]; ok {
		t.Fatalf("a UTC day bucket was created: %+v", stats.Daily)
	}

	// The board queries the same local day it prints.
	renderer := &fakeRenderer{data: mustPNG(t)}
	board := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("#水群排行 日")}))
	board.Render = renderer
	if _, err := plugin.handleRank(context.Background(), board); err != nil {
		t.Fatalf("handleRank: %v", err)
	}
	request, ok := renderer.lastRequest()
	if !ok {
		t.Fatal("no render request")
	}
	if !strings.Contains(request.HTML, "数据截至 00:30") {
		t.Fatalf("board subtitle is not the local clock: %s", firstLine(request.HTML))
	}
	if !strings.Contains(request.HTML, "920") && !strings.Contains(request.HTML, "1 条") {
		t.Fatalf("board HTML misses the counted row")
	}

	// The overview text agrees with the same local day.
	textSender := &fakeSender{}
	stats2 := newContextWith(textSender, store, newEvent(testEvent{Segments: textEvent("#水群群统计")}))
	if _, err := plugin.handleGroupStats(context.Background(), stats2); err != nil {
		t.Fatalf("handleGroupStats: %v", err)
	}
	if text := textSender.lastText(); !strings.Contains(text, "今日发言：1 条") {
		t.Fatalf("overview text = %q", text)
	}
	withCard := &fakeRenderer{data: mustPNG(t)}
	stats3 := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("#水群群统计")}))
	stats3.Render = withCard
	if _, err := plugin.handleGroupStats(context.Background(), stats3); err != nil {
		t.Fatalf("handleGroupStats: %v", err)
	}
	cardRequest, ok := withCard.lastRequest()
	if !ok {
		t.Fatal("no overview render request")
	}
	if !strings.Contains(cardRequest.HTML, "2026-12-14 00:30") {
		t.Fatalf("overview subtitle is not the local date: %s", firstLine(cardRequest.HTML))
	}
}

// TestTimeOfDayAchievementsUseLocalHour covers the eight hour skew: the UTC hour
// used to make 10:00 look like night and 14:00 look like morning.
func TestTimeOfDayAchievementsUseLocalHour(t *testing.T) {
	cases := []struct {
		hour    int
		minute  int
		night   bool
		morning bool
		why     string
	}{
		{1, 30, true, false, "01:30 is still night"},
		{23, 30, true, false, "23:30 is night"},
		{0, 30, true, false, "00:30 is night"},
		{6, 30, false, true, "06:30 is morning"},
		{10, 0, false, false, "10:00 (UTC 02:00) is neither"},
		{14, 0, false, false, "14:00 (UTC 06:00) is neither"},
		{12, 0, false, false, "noon is neither"},
	}
	for _, testCase := range cases {
		now := atCST(testCase.hour, testCase.minute)
		store := newMemStore()
		plugin := pluginAt(t, now, Options{})
		ctx := newContextWith(&fakeSender{}, store, newEvent(testEvent{UserID: 70001, Segments: textEvent("时段测试")}))
		if _, err := plugin.accept(context.Background(), ctx); err != nil {
			t.Fatalf("%02d:%02d accept: %v", testCase.hour, testCase.minute, err)
		}
		profile := profileOf(context.Background(), ctx, 10001, 20002, 70001)
		_, night := profile.Unlocked["speech.night_owl"]
		_, morning := profile.Unlocked["speech.morning_call"]
		if night != testCase.night || morning != testCase.morning {
			t.Fatalf("%02d:%02d night=%v morning=%v, want night=%v morning=%v (%s)",
				testCase.hour, testCase.minute, night, morning, testCase.night, testCase.morning, testCase.why)
		}
	}
}

// TestDailyStreakWalksLocalMidnight proves two messages straddling local
// midnight count as two consecutive days instead of one UTC day.
func TestDailyStreakWalksLocalMidnight(t *testing.T) {
	first := atCST(23, 30)
	second := atCST(0, 30).AddDate(0, 0, 1)
	store := newMemStore()
	firstPlugin := pluginAt(t, first, Options{})
	firstCtx := newContextWith(&fakeSender{}, store, newEvent(testEvent{UserID: 80001, Segments: textEvent("睡前")}))
	if _, err := firstPlugin.accept(context.Background(), firstCtx); err != nil {
		t.Fatalf("first accept: %v", err)
	}
	secondPlugin := pluginAt(t, second, Options{})
	secondCtx := newContextWith(&fakeSender{}, store, newEvent(testEvent{UserID: 80001, Segments: textEvent("起床")}))
	if _, err := secondPlugin.accept(context.Background(), secondCtx); err != nil {
		t.Fatalf("second accept: %v", err)
	}
	var stats UserStats
	if err := json.Unmarshal(store.raw(t, userKey(10001, 20002, 80001)), &stats); err != nil {
		t.Fatalf("read stats: %v", err)
	}
	if got := dailyStreak(stats, second); got != 2 {
		t.Fatalf("streak = %d, want 2 (buckets %v)", got, stats.Daily)
	}
	// A UTC walk would collapse both into one day and report 1.
	if got := dailyStreak(stats, second.UTC()); got == 2 {
		t.Fatalf("UTC walk also reported 2, so the fixture does not prove the fix")
	}
}
