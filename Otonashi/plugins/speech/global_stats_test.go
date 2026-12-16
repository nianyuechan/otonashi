package speech

// global_stats_test.go pins the bounded cross-group aggregation behind
// #水群全局统计: exact totals and ordering, cache invalidation on record and
// clear, and the honest truncation limits (scan cap and shared read budget).

import (
	"context"
	"strings"
	"testing"
	"time"
)

// seedGlobalGroup writes one group's member records and g: index without
// touching the account index, so a test can seed several groups first.
func seedGlobalGroup(t *testing.T, store *memStore, account, group int64, members []UserStats) {
	t.Helper()
	ids := make([]int64, 0, len(members))
	for _, stats := range members {
		store.seed(t, userKey(account, group, stats.UserID), stats)
		ids = append(ids, stats.UserID)
	}
	store.seed(t, groupKey(account, group), groupIndex{Users: ids})
}

func TestGlobalStatsAggregatesMessagesWordsAndSorts(t *testing.T) {
	store := newMemStore()
	seedGlobalGroup(t, store, 10001, 20002, []UserStats{
		{UserID: 30003, Total: 100, TotalWords: 1000},
	})
	seedGlobalGroup(t, store, 10001, 30003, []UserStats{
		{UserID: 40004, Total: 2, TotalWords: 20},
		{UserID: 50005, Total: 1, TotalWords: 10},
	})
	seedGlobalGroup(t, store, 10001, 40004, []UserStats{
		{UserID: 60006, Total: 3, TotalWords: 50},
	})
	seedGlobalGroup(t, store, 10001, 50005, []UserStats{
		{UserID: 70007, Total: 1, TotalWords: 16},
		{UserID: 70008, Total: 1, TotalWords: 17},
		{UserID: 70009, Total: 1, TotalWords: 17},
	})
	seedGlobalGroup(t, store, 10001, 60006, []UserStats{
		{UserID: 80010, Total: 3, TotalWords: 50},
	})
	store.seed(t, accountKey(10001), accountIndex{
		Groups: []int64{20002, 30003, 40004, 50005, 60006}, EarliestUnix: testNow.Unix(),
	})

	plugin := newTestPlugin(t, Options{})
	ctx := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))
	summary := plugin.store.globalSummary(context.Background(), ctx, 10001)
	if summary.Truncated {
		t.Fatal("complete account was marked truncated")
	}
	if summary.MemberTotal != 8 || summary.TotalMsgs != 112 || summary.TotalWords != 1180 {
		t.Fatalf("summary totals = members %d msgs %d words %d, want 8/112/1180",
			summary.MemberTotal, summary.TotalMsgs, summary.TotalWords)
	}
	if summary.EarliestUnix != testNow.Unix() {
		t.Fatalf("earliest = %d, want %d", summary.EarliestUnix, testNow.Unix())
	}
	// Order: messages desc, words desc, members desc, group id asc. The
	// one-member group with 100 messages must outrank the busier-member groups;
	// 50005/40004/60006 tie on messages and words and break on members then id.
	wantOrder := []int64{20002, 50005, 40004, 60006, 30003}
	if len(summary.Groups) != len(wantOrder) {
		t.Fatalf("groups = %+v", summary.Groups)
	}
	for index, want := range wantOrder {
		group := summary.Groups[index]
		if group.GroupID != want || group.Partial {
			t.Fatalf("groups[%d] = %+v, want group %d complete", index, group, want)
		}
	}
	if first := summary.Groups[0]; first.Messages != 100 || first.Words != 1000 || first.Members != 1 {
		t.Fatalf("groups[0] = %+v, want 100/1000/1", first)
	}
	// A small account's scan warms the ranking LRU (member total 8 <= 4096).
	if _, ok := plugin.store.cache.user(userKey(10001, 20002, 30003)); !ok {
		t.Fatal("small-account scan did not warm the user LRU")
	}

	// Card rendering: four cells, new subtitle, new row format, still offline.
	renderer := &fakeRenderer{data: mustPNG(t)}
	cardCtx := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))
	cardCtx.Render = renderer
	if _, err := plugin.handleGlobalStats(context.Background(), cardCtx); err != nil {
		t.Fatalf("handleGlobalStats card: %v", err)
	}
	request, ok := renderer.lastRequest()
	if !ok {
		t.Fatal("no render request")
	}
	html := request.HTML
	assertCardInvariants(t, "global-4cells", html)
	if got := strings.Count(html, `class="cell"`); got != 4 {
		t.Fatalf("global cells = %d, want 4", got)
	}
	for _, needle := range []string{
		"统计群聊", "覆盖成员", "累计发言", "累计字数",
		"跨群全量聚合", "100 条 · 1 人", "3 条 · 3 人",
	} {
		if !strings.Contains(html, needle) {
			t.Fatalf("global HTML misses %q", needle)
		}
	}
	for _, forbidden := range []string{`class="head-avatar"`, `class="g-avatar"`, "仅索引键聚合"} {
		if strings.Contains(html, forbidden) {
			t.Fatalf("global HTML unexpectedly contains %q", forbidden)
		}
	}

	// Plain-text fallback keeps the established wording and adds the new totals.
	sender := &fakeSender{}
	textCtx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))
	if _, err := plugin.handleGlobalStats(context.Background(), textCtx); err != nil {
		t.Fatalf("handleGlobalStats text: %v", err)
	}
	text := sender.lastText()
	for _, needle := range []string{
		"统计群聊：5 个", "覆盖成员：8 人", "累计发言：112 条", "累计字数：1,180 字",
		"发言最多的群：", "· 群 20*02：100 条 · 1,000 字 · 1 位成员",
	} {
		if !strings.Contains(text, needle) {
			t.Fatalf("global text misses %q: %s", needle, text)
		}
	}
	first := strings.Index(text, "群 20*02")
	second := strings.Index(text, "群 50*05")
	if first < 0 || second < 0 || first > second {
		t.Fatalf("text list is not sorted by messages: %s", text)
	}
}

func TestGlobalStatsCacheInvalidatesOnRecordAndClear(t *testing.T) {
	store := newMemStore()
	seedGlobalGroup(t, store, 10001, 20002, []UserStats{
		{UserID: 30003, Nickname: "甲", Total: 1, TotalWords: 10},
	})
	store.seed(t, accountKey(10001), accountIndex{Groups: []int64{20002}, EarliestUnix: testNow.Unix()})
	plugin := newTestPlugin(t, Options{})
	ctx := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))

	first := plugin.store.globalSummary(context.Background(), ctx, 10001)
	if first.TotalMsgs != 1 || first.TotalWords != 10 || first.MemberTotal != 1 {
		t.Fatalf("first summary = %+v, want 1/10/1", first)
	}
	getsAfterFirst := store.gets
	second := plugin.store.globalSummary(context.Background(), ctx, 10001)
	if store.gets != getsAfterFirst {
		t.Fatalf("cached summary performed %d extra gets", store.gets-getsAfterFirst)
	}
	if second.TotalMsgs != 1 || len(second.Groups) != 1 {
		t.Fatalf("second summary = %+v", second)
	}

	// A recorded message invalidates the cached summary immediately.
	recordCtx := newContextWith(&fakeSender{}, store, newEvent(testEvent{UserID: 30003, Segments: textEvent("hi")}))
	if _, err := plugin.store.record(context.Background(), recordCtx, testNow, "甲", 3); err != nil {
		t.Fatalf("record: %v", err)
	}
	afterRecord := plugin.store.globalSummary(context.Background(), ctx, 10001)
	if afterRecord.TotalMsgs != 2 || afterRecord.TotalWords != 13 || afterRecord.Groups[0].Messages != 2 {
		t.Fatalf("summary after record = %+v, want 2 messages / 13 words", afterRecord)
	}

	// Clearing the group invalidates the summary and drops the group entirely.
	if _, err := plugin.store.clearGroup(context.Background(), ctx, 10001, 20002); err != nil {
		t.Fatalf("clearGroup: %v", err)
	}
	afterClear := plugin.store.globalSummary(context.Background(), ctx, 10001)
	if len(afterClear.Groups) != 0 || afterClear.MemberTotal != 0 || afterClear.TotalMsgs != 0 || afterClear.TotalWords != 0 {
		t.Fatalf("summary after clear = %+v, want empty", afterClear)
	}
}

func TestGlobalStatsTruncationByScanCap(t *testing.T) {
	store := newMemStore()
	seedGlobalGroup(t, store, 10001, 20002, []UserStats{
		{UserID: 30003, Total: 5, TotalWords: 50},
	})
	seedGlobalGroup(t, store, 10001, 30003, []UserStats{
		{UserID: 40004, Total: 3, TotalWords: 30},
		{UserID: 50005, Total: 4, TotalWords: 40},
	})
	seedGlobalGroup(t, store, 10001, 40004, []UserStats{
		{UserID: 60006, Total: 9, TotalWords: 90},
	})
	store.seed(t, accountKey(10001), accountIndex{
		Groups: []int64{20002, 30003, 40004}, EarliestUnix: testNow.Unix(),
	})
	plugin := newTestPlugin(t, Options{})
	plugin.store.globalScanMax = 2
	ctx := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))

	summary := plugin.store.globalSummary(context.Background(), ctx, 10001)
	if !summary.Truncated {
		t.Fatal("scan-cap summary was not marked truncated")
	}
	if summary.MemberTotal != 4 {
		t.Fatalf("member total = %d, want the exact index count 4", summary.MemberTotal)
	}
	if summary.TotalMsgs != 8 || summary.TotalWords != 80 {
		t.Fatalf("truncated totals = %d/%d, want 8/80 (complete group + scanned part)", summary.TotalMsgs, summary.TotalWords)
	}
	if len(summary.Groups) != 3 {
		t.Fatalf("groups = %+v", summary.Groups)
	}
	if g := summary.Groups[0]; g.GroupID != 20002 || g.Partial || g.Messages != 5 || g.Words != 50 {
		t.Fatalf("groups[0] = %+v, want complete 20002 with 5/50", g)
	}
	if g := summary.Groups[1]; g.GroupID != 30003 || !g.Partial || g.Messages != 3 || g.Words != 30 || g.Members != 2 {
		t.Fatalf("groups[1] = %+v, want partial 30003 with scanned 3/30 and exact members 2", g)
	}
	if g := summary.Groups[2]; g.GroupID != 40004 || !g.Partial || g.Messages != 0 || g.Members != 1 {
		t.Fatalf("groups[2] = %+v, want partial 40004 with 0 and exact members 1", g)
	}
	plugin.store.sumMu.Lock()
	cached := len(plugin.store.summaries)
	plugin.store.sumMu.Unlock()
	if cached != 0 {
		t.Fatalf("truncated summary was cached (%d entries)", cached)
	}

	// Card/text degradation uses a fresh store (the LRU warmed by the first scan
	// would legitimately let a retry read more members within the same cap).
	freshStore := newMemStore()
	seedGlobalGroup(t, freshStore, 10001, 20002, []UserStats{{UserID: 30003, Total: 5, TotalWords: 50}})
	seedGlobalGroup(t, freshStore, 10001, 30003, []UserStats{
		{UserID: 40004, Total: 3, TotalWords: 30},
		{UserID: 50005, Total: 4, TotalWords: 40},
	})
	seedGlobalGroup(t, freshStore, 10001, 40004, []UserStats{{UserID: 60006, Total: 9, TotalWords: 90}})
	freshStore.seed(t, accountKey(10001), accountIndex{
		Groups: []int64{20002, 30003, 40004}, EarliestUnix: testNow.Unix(),
	})
	freshPlugin := newTestPlugin(t, Options{})
	freshPlugin.store.globalScanMax = 2
	renderer := &fakeRenderer{data: mustPNG(t)}
	cardCtx := newContextWith(&fakeSender{}, freshStore, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))
	cardCtx.Render = renderer
	if _, err := freshPlugin.handleGlobalStats(context.Background(), cardCtx); err != nil {
		t.Fatalf("handleGlobalStats truncated card: %v", err)
	}
	request, _ := renderer.lastRequest()
	html := request.HTML
	for _, needle := range []string{
		"成员超限，部分群仅按索引计数", "5 条 · 1 人", "2 位成员（未扫全）", "1 位成员（未扫全）",
	} {
		if !strings.Contains(html, needle) {
			t.Fatalf("truncated global HTML misses %q", needle)
		}
	}
	if strings.Contains(html, "跨群全量聚合") {
		t.Fatal("truncated card still claims a full aggregation")
	}

	// The card call warmed the LRU with the members it scanned (a small
	// account), which would let the next call read the rest within the same
	// cap; drop the memory cache to exercise the truncated text fallback.
	freshPlugin.store.cache.clear()
	sender := &fakeSender{}
	textCtx := newContextWith(sender, freshStore, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))
	if _, err := freshPlugin.handleGlobalStats(context.Background(), textCtx); err != nil {
		t.Fatalf("handleGlobalStats truncated text: %v", err)
	}
	text := sender.lastText()
	for _, needle := range []string{"统计群聊：3 个", "覆盖成员：4 人", "累计发言：8 条", "（未扫全）"} {
		if !strings.Contains(text, needle) {
			t.Fatalf("truncated global text misses %q: %s", needle, text)
		}
	}
}

// blockingUserStore blocks every member-record read until the shared scan
// budget cancels the context, proving the budget bounds the whole scan.
type blockingUserStore struct {
	*memStore
}

func (b *blockingUserStore) Get(ctx context.Context, key string) ([]byte, error) {
	if strings.HasPrefix(key, "u:") {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return b.memStore.Get(ctx, key)
}

func TestGlobalStatsBudgetExhaustionMarksPartial(t *testing.T) {
	base := newMemStore()
	seedGlobalGroup(t, base, 10001, 20002, []UserStats{{UserID: 30003, Total: 5, TotalWords: 50}})
	seedGlobalGroup(t, base, 10001, 30003, []UserStats{
		{UserID: 40004, Total: 3, TotalWords: 30},
		{UserID: 50005, Total: 4, TotalWords: 40},
	})
	base.seed(t, accountKey(10001), accountIndex{Groups: []int64{20002, 30003}, EarliestUnix: testNow.Unix()})
	plugin := newTestPlugin(t, Options{})
	plugin.store.globalScanTimeout = 25 * time.Millisecond
	ctx := newContextWith(&fakeSender{}, &blockingUserStore{memStore: base},
		newEvent(testEvent{Segments: textEvent("#水群全局统计")}))

	started := time.Now()
	summary := plugin.store.globalSummary(context.Background(), ctx, 10001)
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("budget-bounded scan took %v", elapsed)
	}
	if !summary.Truncated {
		t.Fatal("budget-exhausted summary was not marked truncated")
	}
	if summary.MemberTotal != 3 {
		t.Fatalf("member total = %d, want exact index count 3", summary.MemberTotal)
	}
	if summary.TotalMsgs != 0 || summary.TotalWords != 0 {
		t.Fatalf("totals = %d/%d, want zero when no member record could be read", summary.TotalMsgs, summary.TotalWords)
	}
	if len(summary.Groups) != 2 {
		t.Fatalf("groups = %+v, want both indexed groups listed", summary.Groups)
	}
	for _, group := range summary.Groups {
		if !group.Partial || group.Messages != 0 || group.Words != 0 {
			t.Fatalf("group %+v, want partial with zero aggregated counts", group)
		}
	}
}
