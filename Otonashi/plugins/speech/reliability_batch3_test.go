package speech

// reliability_batch3_test.go covers the 2026-12-15 reliability fixes for
// plugins/speech: explicit global-summary errors (P2-03), scan coverage and
// clear wording aligned at 5000 (P2-04), stripe-epoch cache guards (P2-05) and
// achievement CAS recomputation (P2-06). Every fixture is offline and synthetic.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// faultGetStore fails Get only for the configured keys and delegates the rest
// to the in-memory store.
type faultGetStore struct {
	*memStore
	failKeys map[string]error
}

func (s *faultGetStore) Get(ctx context.Context, key string) ([]byte, error) {
	if err := s.failKeys[key]; err != nil {
		return nil, err
	}
	return s.memStore.Get(ctx, key)
}

func seedRawValue(t *testing.T, store *memStore, key, raw string) {
	t.Helper()
	store.mu.Lock()
	store.values[key] = []byte(raw)
	store.mu.Unlock()
}

func seedGroupIndexOnly(t *testing.T, store *memStore, account, group int64, ids []int64) {
	t.Helper()
	store.seed(t, groupKey(account, group), groupIndex{Users: ids})
}

func TestGlobalStatsIndexFailureIsExplicitAndNotCached(t *testing.T) {
	base := newMemStore()
	seedGlobalGroup(t, base, 10001, 20002, []UserStats{{UserID: 30003, Total: 5, TotalWords: 50}})
	base.seed(t, accountKey(10001), accountIndex{Groups: []int64{20002}, EarliestUnix: testNow.Unix()})

	cases := []struct {
		name   string
		store  sdk.KVStore
		damage func()
	}{
		{
			name: "read-error",
			store: &faultGetStore{memStore: base, failKeys: map[string]error{
				accountKey(10001): errors.New("storage down"),
			}},
		},
		{
			name: "corrupt-json",
			damage: func() {
				seedRawValue(t, base, accountKey(10001), "{broken")
			},
			store: base,
		},
	}
	for index, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if index == 1 {
				seedRawValue(t, base, accountKey(10001), "{broken")
				tc.store = base
			} else {
				tc.store = &faultGetStore{memStore: base, failKeys: map[string]error{
					accountKey(10001): errors.New("storage down"),
				}}
			}
			plugin := newTestPlugin(t, Options{})
			ctx := newContextWith(&fakeSender{}, tc.store, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))
			summary := plugin.store.globalSummary(context.Background(), ctx, 10001)
			if !summary.HasError || !summary.Truncated {
				t.Fatalf("summary = %+v, want HasError && Truncated", summary)
			}
			if len(summary.Groups) != 0 {
				t.Fatalf("summary groups = %+v, want empty on index failure", summary.Groups)
			}
			plugin.store.sumMu.Lock()
			cached := len(plugin.store.summaries)
			plugin.store.sumMu.Unlock()
			if cached != 0 {
				t.Fatalf("failed summary was cached (%d entries)", cached)
			}

			renderer := &fakeRenderer{data: mustPNG(t)}
			cardCtx := newContextWith(&fakeSender{}, tc.store, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))
			cardCtx.Render = renderer
			if _, err := plugin.handleGlobalStats(context.Background(), cardCtx); err != nil {
				t.Fatalf("handleGlobalStats card: %v", err)
			}
			request, ok := renderer.lastRequest()
			if !ok {
				t.Fatal("no render request")
			}
			html := request.HTML
			for _, needle := range []string{"部分统计读取失败，结果可能不完整", "统计读取失败", "请稍后再试"} {
				if !strings.Contains(html, needle) {
					t.Fatalf("error card misses %q", needle)
				}
			}
			for _, forbidden := range []string{"跨群全量聚合", "暂无统计群聊"} {
				if strings.Contains(html, forbidden) {
					t.Fatalf("error card unexpectedly contains %q", forbidden)
				}
			}

			sender := &fakeSender{}
			textCtx := newContextWith(sender, tc.store, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))
			if _, err := plugin.handleGlobalStats(context.Background(), textCtx); err != nil {
				t.Fatalf("handleGlobalStats text: %v", err)
			}
			text := sender.lastText()
			for _, needle := range []string{
				"说明：部分存储读取失败，以下统计结果可能不完整。",
				"统计读取失败", "请稍后再试",
			} {
				if !strings.Contains(text, needle) {
					t.Fatalf("error text misses %q: %s", needle, text)
				}
			}
			if strings.Contains(text, "暂无统计群聊") {
				t.Fatalf("error text shows the empty placeholder: %s", text)
			}
		})
	}
}

func TestGlobalStatsGroupAndMemberErrorsAreExplicit(t *testing.T) {
	t.Run("group-index-read-error", func(t *testing.T) {
		base := newMemStore()
		seedGlobalGroup(t, base, 10001, 20002, []UserStats{{UserID: 30003, Total: 5, TotalWords: 50}})
		base.seed(t, accountKey(10001), accountIndex{Groups: []int64{20002}, EarliestUnix: testNow.Unix()})
		faulty := &faultGetStore{memStore: base, failKeys: map[string]error{
			groupKey(10001, 20002): errors.New("storage down"),
		}}
		plugin := newTestPlugin(t, Options{})
		ctx := newContextWith(&fakeSender{}, faulty, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))
		summary := plugin.store.globalSummary(context.Background(), ctx, 10001)
		if !summary.HasError || !summary.Truncated {
			t.Fatalf("summary = %+v, want HasError && Truncated", summary)
		}
		if len(summary.Groups) != 1 || !summary.Groups[0].Partial || summary.Groups[0].GroupID != 20002 {
			t.Fatalf("groups = %+v, want one Partial row for 20002", summary.Groups)
		}
		plugin.store.sumMu.Lock()
		cached := len(plugin.store.summaries)
		plugin.store.sumMu.Unlock()
		if cached != 0 {
			t.Fatalf("group-error summary was cached (%d)", cached)
		}
		sender := &fakeSender{}
		textCtx := newContextWith(sender, faulty, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))
		if _, err := plugin.handleGlobalStats(context.Background(), textCtx); err != nil {
			t.Fatal(err)
		}
		if text := sender.lastText(); !strings.Contains(text, "说明：部分存储读取失败，以下统计结果可能不完整。") || !strings.Contains(text, "（未扫全）") {
			t.Fatalf("group-error text = %q", text)
		}
	})

	t.Run("group-index-corrupt", func(t *testing.T) {
		store := newMemStore()
		store.seed(t, accountKey(10001), accountIndex{Groups: []int64{20002}})
		seedRawValue(t, store, groupKey(10001, 20002), "{bad")
		plugin := newTestPlugin(t, Options{})
		ctx := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))
		summary := plugin.store.globalSummary(context.Background(), ctx, 10001)
		if !summary.HasError || !summary.Truncated || len(summary.Groups) != 1 || !summary.Groups[0].Partial {
			t.Fatalf("corrupt group summary = %+v", summary)
		}
	})

	t.Run("member-read-error-corrupt-vs-missing", func(t *testing.T) {
		base := newMemStore()
		base.seed(t, accountKey(10001), accountIndex{Groups: []int64{20002}})
		seedGroupIndexOnly(t, base, 10001, 20002, []int64{30003, 40004, 50005, 60006})
		base.seed(t, userKey(10001, 20002, 30003), UserStats{UserID: 30003, Total: 5, TotalWords: 50})
		seedRawValue(t, base, userKey(10001, 20002, 50005), "{corrupt")
		// 60006 is intentionally absent (ErrKeyNotFound): missing is not an error.
		faulty := &faultGetStore{memStore: base, failKeys: map[string]error{
			userKey(10001, 20002, 40004): errors.New("disk error"),
		}}
		plugin := newTestPlugin(t, Options{})
		ctx := newContextWith(&fakeSender{}, faulty, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))
		summary := plugin.store.globalSummary(context.Background(), ctx, 10001)
		if !summary.HasError || !summary.Truncated {
			t.Fatalf("member-error summary = %+v, want HasError && Truncated", summary)
		}
		if len(summary.Groups) != 1 || !summary.Groups[0].Partial || summary.Groups[0].Members != 4 {
			t.Fatalf("groups = %+v, want Partial row with exact 4 indexed members", summary.Groups)
		}
		if summary.TotalMsgs != 5 || summary.TotalWords != 50 {
			t.Fatalf("totals = %d/%d, want only the readable member 5/50", summary.TotalMsgs, summary.TotalWords)
		}
		plugin.store.sumMu.Lock()
		cached := len(plugin.store.summaries)
		plugin.store.sumMu.Unlock()
		if cached != 0 {
			t.Fatalf("member-error summary was cached (%d)", cached)
		}
		sender := &fakeSender{}
		textCtx := newContextWith(sender, faulty, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))
		if _, err := plugin.handleGlobalStats(context.Background(), textCtx); err != nil {
			t.Fatal(err)
		}
		if text := sender.lastText(); !strings.Contains(text, "说明：部分存储读取失败，以下统计结果可能不完整。") {
			t.Fatalf("member-error text = %q", text)
		}

		renderer := &fakeRenderer{data: mustPNG(t)}
		cardCtx := newContextWith(&fakeSender{}, faulty, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))
		cardCtx.Render = renderer
		if _, err := plugin.handleGlobalStats(context.Background(), cardCtx); err != nil {
			t.Fatal(err)
		}
		request, ok := renderer.lastRequest()
		if !ok {
			t.Fatal("no render request for member-error card")
		}
		if !strings.Contains(request.HTML, "部分统计读取失败，结果可能不完整") {
			t.Fatal("member-error card misses the error subtitle")
		}
		if strings.Contains(request.HTML, "跨群全量聚合") {
			t.Fatal("member-error card still claims a full aggregation")
		}

		// Only missing stale member records must NOT be treated as storage errors.
		clean := newMemStore()
		clean.seed(t, accountKey(10001), accountIndex{Groups: []int64{20002}})
		seedGroupIndexOnly(t, clean, 10001, 20002, []int64{30003, 60006})
		clean.seed(t, userKey(10001, 20002, 30003), UserStats{UserID: 30003, Total: 5, TotalWords: 50})
		cleanPlugin := newTestPlugin(t, Options{})
		cleanCtx := newContextWith(&fakeSender{}, clean, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))
		cleanSummary := cleanPlugin.store.globalSummary(context.Background(), cleanCtx, 10001)
		if cleanSummary.HasError || cleanSummary.Truncated {
			t.Fatalf("missing member treated as error: %+v", cleanSummary)
		}
		if cleanSummary.TotalMsgs != 5 || len(cleanSummary.Groups) != 1 || cleanSummary.Groups[0].Partial {
			t.Fatalf("missing-member summary = %+v, want complete", cleanSummary)
		}
	})
}

func TestGlobalStatsSixGroupsPureTextKeepsIncompleteNotice(t *testing.T) {
	store := newMemStore()
	groups := make([]int64, 0, 6)
	for index, total := range []uint64{500, 400, 300, 200, 100} {
		group := int64(20002 + index)
		groups = append(groups, group)
		seedGroupIndexOnly(t, store, 10001, group, []int64{int64(30003 + index)})
		store.seed(t, userKey(10001, group, int64(30003+index)), UserStats{UserID: int64(30003 + index), Total: total, TotalWords: total * 10})
	}
	// Sixth group is low-ranked and Partial because one member record is corrupt.
	groups = append(groups, 20099)
	seedGroupIndexOnly(t, store, 10001, 20099, []int64{39999})
	seedRawValue(t, store, userKey(10001, 20099, 39999), "{corrupt")
	store.seed(t, accountKey(10001), accountIndex{Groups: groups, EarliestUnix: testNow.Unix()})

	plugin := newTestPlugin(t, Options{})
	sender := &fakeSender{}
	ctx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))
	if _, err := plugin.handleGlobalStats(context.Background(), ctx); err != nil {
		t.Fatalf("handleGlobalStats text: %v", err)
	}
	text := sender.lastText()
	if !strings.Contains(text, "说明：部分存储读取失败，以下统计结果可能不完整。") {
		t.Fatalf("6-group pure text hides the incomplete notice: %s", text)
	}
	if strings.Contains(text, "20099") || strings.Contains(text, "（未扫全）") {
		t.Fatalf("text unexpectedly printed the 6th partial group: %s", text)
	}
	if got := strings.Count(text, "\n· "); got != 5 {
		t.Fatalf("text listed %d groups, want the first 5 only: %s", got, text)
	}

	// The other two incomplete classifications get distinct header notes.
	capText := globalStatsText(accountGlobalSummary{Truncated: true, CapReached: true}, "2026-12-14", nil)
	if !strings.Contains(capText, "说明：已达扫描上限，部分群仅按索引计数（未扫全）。") {
		t.Fatalf("cap note missing: %s", capText)
	}
	budgetText := globalStatsText(accountGlobalSummary{Truncated: true, BudgetExpired: true}, "2026-12-14", nil)
	if !strings.Contains(budgetText, "说明：读取超时，以下仅统计已扫描部分群聊。") {
		t.Fatalf("budget note missing: %s", budgetText)
	}
}

func TestGlobalStatsBudgetExpiredCardSubtitle(t *testing.T) {
	base := newMemStore()
	seedGlobalGroup(t, base, 10001, 20002, []UserStats{{UserID: 30003, Total: 5, TotalWords: 50}})
	base.seed(t, accountKey(10001), accountIndex{Groups: []int64{20002}, EarliestUnix: testNow.Unix()})
	plugin := newTestPlugin(t, Options{})
	plugin.store.globalScanTimeout = 20 * time.Millisecond
	renderer := &fakeRenderer{data: mustPNG(t)}
	ctx := newContextWith(&fakeSender{}, &blockingUserStore{memStore: base}, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))
	ctx.Render = renderer
	if _, err := plugin.handleGlobalStats(context.Background(), ctx); err != nil {
		t.Fatalf("handleGlobalStats budget card: %v", err)
	}
	request, ok := renderer.lastRequest()
	if !ok {
		t.Fatal("no render request")
	}
	if !strings.Contains(request.HTML, "读取超时，仅统计已扫描部分") {
		t.Fatal("budget-expired card misses the timeout subtitle")
	}
	if strings.Contains(request.HTML, "跨群全量聚合") {
		t.Fatal("budget-expired card still claims a full aggregation")
	}
}

// ---- P2-04 ----

func TestSingleGroupScanCovers4001Members(t *testing.T) {
	store := newMemStore()
	const totalMembers = 4001
	members := make([]UserStats, 0, totalMembers)
	for index := 0; index < totalMembers; index++ {
		user := int64(40001 + index)
		members = append(members, UserStats{UserID: user, Nickname: fmt.Sprintf("成员%04d", index), Total: 1})
	}
	// The 4001st member has the largest QQ id and by far the highest total; the
	// old 4000-member cap silently dropped it from the board.
	members[totalMembers-1].Total = 9999
	members[totalMembers-1].Nickname = "顶流成员"
	seedGroupRaw(t, store, 10001, 20002, members)

	plugin := newTestPlugin(t, Options{})
	ctx := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("#水群排行 总")}))
	scan := plugin.store.loadGroupUsers(context.Background(), ctx, 10001, 20002, 0)
	if len(scan.Users) != totalMembers || scan.IndexedTotal != totalMembers || scan.Scanned != totalMembers || scan.Truncated || scan.AtIndexCap || scan.ReadError {
		t.Fatalf("scan = users:%d indexed:%d scanned:%d truncated:%v atCap:%v readErr:%v",
			len(scan.Users), scan.IndexedTotal, scan.Scanned, scan.Truncated, scan.AtIndexCap, scan.ReadError)
	}

	sender := &fakeSender{}
	ctx = newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群排行 总")}))
	if _, err := plugin.handleRank(context.Background(), ctx); err != nil {
		t.Fatalf("handleRank: %v", err)
	}
	board := sender.lastText()
	if !strings.Contains(board, "共 4001 位成员上榜") {
		t.Fatalf("board does not count 4001 members: %s", board)
	}
	if !strings.Contains(board, "1. 顶流成员") {
		t.Fatalf("4001st member is not ranked first: %s", board)
	}

	sender = &fakeSender{}
	ctx = newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群群统计")}))
	if _, err := plugin.handleGroupStats(context.Background(), ctx); err != nil {
		t.Fatalf("handleGroupStats: %v", err)
	}
	groupText := sender.lastText()
	if !strings.Contains(groupText, "成员数：4001 人") || !strings.Contains(groupText, "累计发言：13,999 条") {
		t.Fatalf("group stats totals = %q, want 4001 members and 13,999 messages", groupText)
	}
}

func TestLargeGroupScanDoesNotWashUserLRU(t *testing.T) {
	store := newMemStore()
	const memberCount = userCacheLimit + 1 // 4097
	members := make([]UserStats, 0, memberCount)
	for index := 0; index < memberCount; index++ {
		user := int64(50001 + index)
		members = append(members, UserStats{UserID: user, Total: 1})
	}
	seedGroupRaw(t, store, 10001, 20002, members)

	plugin := newTestPlugin(t, Options{})
	hotKeys := make([]string, 0, 8)
	for index := 0; index < 8; index++ {
		key := userKey(10001, 30003, int64(90001+index))
		plugin.store.cache.putUserCommitted(key, []byte("{}"), UserStats{UserID: int64(90001 + index), Total: 77})
		hotKeys = append(hotKeys, key)
	}
	ctx := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("#水群排行 总")}))
	scan := plugin.store.loadGroupUsers(context.Background(), ctx, 10001, 20002, 0)
	if len(scan.Users) != memberCount || scan.Truncated || scan.ReadError {
		t.Fatalf("large scan = users:%d truncated:%v readErr:%v", len(scan.Users), scan.Truncated, scan.ReadError)
	}
	for _, key := range hotKeys {
		if _, ok := plugin.store.cache.user(key); !ok {
			t.Fatalf("hot cached entry %s was evicted by a %d-member scan", key, memberCount)
		}
	}
	if _, ok := plugin.store.cache.user(userKey(10001, 20002, 50001)); ok {
		t.Fatal("a >4096-member scan wrote its members back into the LRU")
	}
}

func TestSingleGroupAtIndexCapAndInjectedScanLimit(t *testing.T) {
	t.Run("at-5000-index-cap", func(t *testing.T) {
		store := newMemStore()
		members := make([]UserStats, 0, groupMemberLimit)
		for index := 0; index < groupMemberLimit; index++ {
			members = append(members, UserStats{UserID: int64(60001 + index), Total: 1})
		}
		seedGroupRaw(t, store, 10001, 20002, members)
		plugin := newTestPlugin(t, Options{})

		sender := &fakeSender{}
		ctx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群总榜")}))
		if _, err := plugin.handleRankTotal(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
		if text := sender.lastText(); !strings.Contains(text, "已达 5,000 人索引上限（超出成员不入榜）") {
			t.Fatalf("rank text misses the 5000-cap notice: %s", text)
		}

		sender = &fakeSender{}
		ctx = newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群群统计")}))
		if _, err := plugin.handleGroupStats(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
		if text := sender.lastText(); !strings.Contains(text, "已达 5,000 人索引上限（超出成员不入榜）") {
			t.Fatalf("group stats text misses the 5000-cap notice: %s", text)
		}

		// The 5001st member is still counted personally by accept, but cannot
		// enter the full g: index and is not marked known in the cache.
		acceptCtx := newContextWith(&fakeSender{}, store, newEvent(testEvent{UserID: 99999, Segments: textEvent("第五千零一位")}))
		acceptCtx.Config = fakeConfig{"achievements_enabled": json.RawMessage("false")}
		if _, err := plugin.accept(context.Background(), acceptCtx); err != nil {
			t.Fatalf("accept 5001st: %v", err)
		}
		if raw := store.raw(t, userKey(10001, 20002, 99999)); len(raw) == 0 {
			t.Fatal("5001st member's personal record was not written")
		}
		membersAfter, err := loadGroupMembers(context.Background(), acceptCtx, 10001, 20002)
		if err != nil || len(membersAfter) != groupMemberLimit || containsID(membersAfter, 99999) {
			t.Fatalf("member index after 5001st accept = len %d contains=%v err=%v", len(membersAfter), containsID(membersAfter, 99999), err)
		}
		if plugin.store.cache.memberKnown(groupKey(10001, 20002), 99999) {
			t.Fatal("5001st member entered the known-members cache without being persisted")
		}
	})

	t.Run("injected-board-scan-limit", func(t *testing.T) {
		store := newMemStore()
		members := make([]UserStats, 0, 5)
		for index := 0; index < 5; index++ {
			members = append(members, UserStats{UserID: int64(70001 + index), Nickname: fmt.Sprintf("成员%d", index), Total: uint64(index + 1)})
		}
		seedGroupRaw(t, store, 10001, 20002, members)
		plugin := newTestPlugin(t, Options{})
		plugin.store.boardScanMax = 3

		sender := &fakeSender{}
		ctx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群总榜")}))
		if _, err := plugin.handleRankTotal(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
		if text := sender.lastText(); !strings.Contains(text, "仅统计前 3/5 位已索引成员") {
			t.Fatalf("rank text misses injected range notice: %s", text)
		}

		sender = &fakeSender{}
		ctx = newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群群统计")}))
		if _, err := plugin.handleGroupStats(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
		if text := sender.lastText(); !strings.Contains(text, "仅统计前 3/5 位已索引成员") {
			t.Fatalf("group stats text misses injected range notice: %s", text)
		}

		renderer := &fakeRenderer{data: mustPNG(t)}
		cardCtx := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("#水群群统计")}))
		cardCtx.Render = renderer
		if _, err := plugin.handleGroupStats(context.Background(), cardCtx); err != nil {
			t.Fatal(err)
		}
		request, _ := renderer.lastRequest()
		if !strings.Contains(request.HTML, "仅统计前 3/5 位已索引成员") {
			t.Fatal("group stats card subtitle misses the injected range notice")
		}
	})

	t.Run("single-group-read-error", func(t *testing.T) {
		base := newMemStore()
		seedGroupRaw(t, base, 10001, 20002, []UserStats{
			{UserID: 30003, Nickname: "甲", Total: 5},
			{UserID: 40004, Nickname: "乙", Total: 3},
		})
		faulty := &faultGetStore{memStore: base, failKeys: map[string]error{
			userKey(10001, 20002, 40004): errors.New("disk down"),
		}}
		plugin := newTestPlugin(t, Options{})
		sender := &fakeSender{}
		ctx := newContextWith(sender, faulty, newEvent(testEvent{Segments: textEvent("#水群排行 总")}))
		if _, err := plugin.handleRank(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
		if text := sender.lastText(); !strings.Contains(text, "部分数据读取失败，结果可能不完整") {
			t.Fatalf("rank read-error notice missing: %s", text)
		}
		sender = &fakeSender{}
		ctx = newContextWith(sender, faulty, newEvent(testEvent{Segments: textEvent("#水群群统计")}))
		if _, err := plugin.handleGroupStats(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
		if text := sender.lastText(); !strings.Contains(text, "部分数据读取失败，结果可能不完整") {
			t.Fatalf("group stats read-error notice missing: %s", text)
		}
	})
}

func TestQueryCrossGroupScanCoverageAndErrors(t *testing.T) {
	t.Run("truncated-by-injected-report-max", func(t *testing.T) {
		store := newMemStore()
		store.seed(t, accountKey(10001), accountIndex{Groups: []int64{20002, 20003, 20004}})
		for index, group := range []int64{20002, 20003, 20004} {
			store.seed(t, userKey(10001, group, 30003), UserStats{UserID: 30003, Nickname: "甲", Total: uint64(index + 1)})
		}
		plugin := newTestPlugin(t, Options{})
		plugin.store.reportGroupMax = 2
		sender := &fakeSender{}
		ctx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群查询")}))
		if _, err := plugin.handleQuery(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
		if text := sender.lastText(); !strings.Contains(text, "说明：仅扫描前 2/3 个已索引群聊。") {
			t.Fatalf("truncated query text misses the range notice: %s", text)
		}

		renderer := &fakeRenderer{data: mustPNG(t)}
		cardCtx := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("#水群查询")}))
		cardCtx.Render = renderer
		if _, err := plugin.handleQuery(context.Background(), cardCtx); err != nil {
			t.Fatal(err)
		}
		request, _ := renderer.lastRequest()
		if !strings.Contains(request.HTML, "仅扫描前 2/3 个已索引群聊") {
			t.Fatal("query card subtitle misses the range notice")
		}
	})

	t.Run("read-error-with-partial-coverage", func(t *testing.T) {
		base := newMemStore()
		base.seed(t, accountKey(10001), accountIndex{Groups: []int64{20002, 20003}})
		base.seed(t, userKey(10001, 20002, 30003), UserStats{UserID: 30003, Nickname: "甲", Total: 2})
		faulty := &faultGetStore{memStore: base, failKeys: map[string]error{
			userKey(10001, 20003, 30003): errors.New("disk down"),
		}}
		plugin := newTestPlugin(t, Options{})
		sender := &fakeSender{}
		ctx := newContextWith(sender, faulty, newEvent(testEvent{Segments: textEvent("#水群查询")}))
		if _, err := plugin.handleQuery(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
		if text := sender.lastText(); !strings.Contains(text, "部分群读取失败，汇总可能不完整") || !strings.Contains(text, "总发言：2 条") {
			t.Fatalf("query read-error text = %q", text)
		}
	})

	t.Run("read-error-covered-zero", func(t *testing.T) {
		base := newMemStore()
		base.seed(t, accountKey(10001), accountIndex{Groups: []int64{20002}})
		faulty := &faultGetStore{memStore: base, failKeys: map[string]error{
			userKey(10001, 20002, 30003): errors.New("disk down"),
		}}
		plugin := newTestPlugin(t, Options{})
		sender := &fakeSender{}
		ctx := newContextWith(sender, faulty, newEvent(testEvent{Segments: textEvent("#水群查询")}))
		if _, err := plugin.handleQuery(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
		text := sender.lastText()
		if !strings.Contains(text, "读取失败") || strings.Contains(text, "还没有") {
			t.Fatalf("covered=0 read-error reply = %q, want read failure text", text)
		}
	})

	t.Run("account-index-cap", func(t *testing.T) {
		store := newMemStore()
		groups := make([]int64, 0, accountGroupLimit)
		for index := 0; index < accountGroupLimit; index++ {
			groups = append(groups, int64(20001+index))
		}
		store.seed(t, accountKey(10001), accountIndex{Groups: groups})
		store.seed(t, userKey(10001, 20001, 30003), UserStats{UserID: 30003, Nickname: "甲", Total: 1})
		plugin := newTestPlugin(t, Options{})
		sender := &fakeSender{}
		ctx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群查询")}))
		if _, err := plugin.handleQuery(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
		plugin.store.reportGroupMax = accountGroupLimit
		sender = &fakeSender{}
		ctx = newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群查询")}))
		if _, err := plugin.handleQuery(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
		if text := sender.lastText(); !strings.Contains(text, "已达 1,000 群索引上限") {
			t.Fatalf("account-cap query text misses notice: %s", text)
		}
	})
}

func TestClearWordingReflects5000IndexCap(t *testing.T) {
	plugin := newTestPlugin(t, Options{})
	sender := &fakeSender{}
	store := newMemStore()
	seedGlobalGroup(t, store, 10001, 20002, []UserStats{{UserID: 30003, Total: 1}})
	session := &fakeSession{}
	ctx := masterContext(sender, store, "#水群清除统计")
	ctx.Session = session
	if _, err := plugin.handleClear(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	small := sender.lastText()
	if !strings.Contains(small, "即将删除本群已索引成员（上限 5,000 位）的水群统计、成就记录与群索引，30 秒内发送 #确认清除统计 生效。") {
		t.Fatalf("small clear prompt = %q", small)
	}
	if strings.Contains(small, "未索引个体记录不在本次清除范围内") {
		t.Fatalf("small clear prompt should not add the cap note: %q", small)
	}

	// A full 5000-member index adds the explicit out-of-scope note.
	large := newMemStore()
	members := make([]UserStats, 0, groupMemberLimit)
	for index := 0; index < groupMemberLimit; index++ {
		members = append(members, UserStats{UserID: int64(60001 + index), Total: 1})
	}
	seedGroupRaw(t, large, 10001, 20002, members)
	sender = &fakeSender{}
	largeCtx := masterContext(sender, large, "#水群清除统计")
	largeCtx.Session = &fakeSession{}
	if _, err := plugin.handleClear(context.Background(), largeCtx); err != nil {
		t.Fatal(err)
	}
	largeText := sender.lastText()
	if !strings.Contains(largeText, "5,000") || !strings.Contains(largeText, "超出上限的未索引个体记录不在本次清除范围内") {
		t.Fatalf("large clear prompt misses the 5000 cap note: %q", largeText)
	}

	// Confirming a full-index clear keeps the established wording and appends
	// the out-of-scope note.
	sender = &fakeSender{}
	confirm := masterContext(sender, large, "#确认清除统计")
	if _, err := plugin.confirmClear(context.Background(), confirm); err != nil {
		t.Fatal(err)
	}
	confirmText := sender.lastText()
	if !strings.Contains(confirmText, "已清除本群 5000 位成员的水群统计与成就记录。") {
		t.Fatalf("confirm reply = %q", confirmText)
	}
	if !strings.Contains(confirmText, "\n注：当前群已达 5,000 人索引上限，未入索引成员的个体记录未被清除。") {
		t.Fatalf("confirm reply misses the appended cap note: %q", confirmText)
	}
}

// ---- P2-05 ----

// gateStore wraps a KVStore and pauses one chosen Get or Delete after the
// underlying call has completed, so a test can deterministically interleave a
// concurrent write between the KV read/delete and the cache update.
type gateStore struct {
	base sdk.KVStore
	mu   sync.Mutex

	getKey     string
	getStarted chan struct{}
	getRelease chan struct{}

	delKey     string
	delStarted chan struct{}
	delRelease chan struct{}
}

func newGateStore(base sdk.KVStore) *gateStore { return &gateStore{base: base} }

func (s *gateStore) armGet(key string) (started, release chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getKey = key
	s.getStarted = make(chan struct{})
	s.getRelease = make(chan struct{})
	return s.getStarted, s.getRelease
}

func (s *gateStore) armDelete(key string) (started, release chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delKey = key
	s.delStarted = make(chan struct{})
	s.delRelease = make(chan struct{})
	return s.delStarted, s.delRelease
}

func (s *gateStore) Get(ctx context.Context, key string) ([]byte, error) {
	value, err := s.base.Get(ctx, key)
	s.mu.Lock()
	if s.getKey == key {
		started, release := s.getStarted, s.getRelease
		s.getKey, s.getStarted, s.getRelease = "", nil, nil
		s.mu.Unlock()
		close(started)
		<-release
		return value, err
	}
	s.mu.Unlock()
	return value, err
}

func (s *gateStore) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	return s.base.Set(ctx, key, value, ttl)
}

func (s *gateStore) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	return s.base.SetNX(ctx, key, value, ttl)
}

func (s *gateStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte, ttl time.Duration) (bool, error) {
	return s.base.CompareAndSwap(ctx, key, expected, next, ttl)
}

func (s *gateStore) Delete(ctx context.Context, key string) error {
	err := s.base.Delete(ctx, key)
	s.mu.Lock()
	if s.delKey == key {
		started, release := s.delStarted, s.delRelease
		s.delKey, s.delStarted, s.delRelease = "", nil, nil
		s.mu.Unlock()
		close(started)
		<-release
		return err
	}
	s.mu.Unlock()
	return err
}

func readStatsRecord(t *testing.T, store sdk.KVStore, key string) (UserStats, error) {
	t.Helper()
	raw, err := store.Get(context.Background(), key)
	if err != nil {
		return UserStats{}, err
	}
	var stats UserStats
	if unmarshalErr := json.Unmarshal(raw, &stats); unmarshalErr != nil {
		return UserStats{}, unmarshalErr
	}
	return stats, nil
}

func TestColdReadsDoNotOverwriteOrResurrectCache(t *testing.T) {
	t.Run("user-read-vs-record", func(t *testing.T) {
		base := newMemStore()
		seedGroupRaw(t, base, 10001, 20002, []UserStats{{UserID: 30003, Nickname: "甲", Total: 1}})
		gated := newGateStore(base)
		plugin := newTestPlugin(t, Options{})
		ctx := newContextWith(&fakeSender{}, gated, newEvent(testEvent{Segments: textEvent("#水群排行")}))
		key := userKey(10001, 20002, 30003)
		started, release := gated.armGet(key)
		done := make(chan groupUsersScan, 1)
		go func() {
			done <- plugin.store.loadGroupUsers(context.Background(), ctx, 10001, 20002, 0)
		}()
		<-started
		if _, err := plugin.store.record(context.Background(), ctx, testNow, "甲", 1); err != nil {
			t.Fatalf("record during slow read: %v", err)
		}
		close(release)
		scan := <-done
		if len(scan.Users) != 1 || scan.ReadError {
			t.Fatalf("scan = %+v", scan)
		}
		entry, ok := plugin.store.cache.user(key)
		if !ok || entry.stats.Total != 2 {
			t.Fatalf("LRU after slow read = %+v (ok=%v), want committed Total=2", entry, ok)
		}
		persisted, err := readStatsRecord(t, base, key)
		if err != nil || persisted.Total != 2 {
			t.Fatalf("persisted stats = %+v (%v), want Total=2", persisted, err)
		}
	})

	t.Run("user-read-vs-clear-group", func(t *testing.T) {
		base := newMemStore()
		seedGroupRaw(t, base, 10001, 20002, []UserStats{{UserID: 30003, Nickname: "甲", Total: 1}})
		gated := newGateStore(base)
		plugin := newTestPlugin(t, Options{})
		ctx := newContextWith(&fakeSender{}, gated, newEvent(testEvent{Segments: textEvent("#水群排行")}))
		key := userKey(10001, 20002, 30003)
		started, release := gated.armGet(key)
		done := make(chan groupUsersScan, 1)
		go func() {
			done <- plugin.store.loadGroupUsers(context.Background(), ctx, 10001, 20002, 0)
		}()
		<-started
		removed, err := plugin.store.clearGroup(context.Background(), ctx, 10001, 20002)
		if err != nil || removed != 1 {
			t.Fatalf("clearGroup = %d,%v", removed, err)
		}
		close(release)
		<-done
		if _, ok := plugin.store.cache.user(key); ok {
			t.Fatal("slow read resurrected a cleared user record into the LRU")
		}
		if raw := base.raw(t, key); len(raw) != 0 {
			t.Fatalf("cleared user key survived: %s", raw)
		}
	})

	t.Run("profile-snapshot-vs-clear-group", func(t *testing.T) {
		base := newMemStore()
		seedGroupRaw(t, base, 10001, 20002, []UserStats{{UserID: 30003, Nickname: "甲", Total: 1}})
		key := achievementKey(10001, 20002, 30003)
		base.seed(t, key, AchievementProfile{Unlocked: map[string]UnlockedAch{"legacy": {UnlockedAt: 1}}})
		gated := newGateStore(base)
		plugin := newTestPlugin(t, Options{})
		ctx := newContextWith(&fakeSender{}, gated, newEvent(testEvent{Segments: textEvent("hi")}))
		started, release := gated.armGet(key)
		done := make(chan bool, 1)
		go func() {
			_, _, ok := plugin.store.profileSnapshot(context.Background(), ctx, key)
			done <- ok
		}()
		<-started
		if _, err := plugin.store.clearGroup(context.Background(), ctx, 10001, 20002); err != nil {
			t.Fatalf("clearGroup: %v", err)
		}
		close(release)
		if ok := <-done; !ok {
			t.Fatal("profileSnapshot did not return the pre-clear bytes")
		}
		if _, ok := plugin.store.cache.profile(key); ok {
			t.Fatal("slow profile read resurrected a cleared profile into the cache")
		}
	})

	t.Run("ensure-group-member-vs-clear-group", func(t *testing.T) {
		base := newMemStore()
		seedGroupRaw(t, base, 10001, 20002, []UserStats{{UserID: 30003, Nickname: "甲", Total: 1}})
		gated := newGateStore(base)
		plugin := newTestPlugin(t, Options{})
		ctx := newContextWith(&fakeSender{}, gated, newEvent(testEvent{Segments: textEvent("hi")}))
		groupKeyValue := groupKey(10001, 20002)
		started, release := gated.armGet(groupKeyValue)
		done := make(chan error, 1)
		go func() {
			done <- ensureGroupMember(context.Background(), ctx, plugin.store.cache, 10001, 20002, 30003)
		}()
		<-started
		if _, err := plugin.store.clearGroup(context.Background(), ctx, 10001, 20002); err != nil {
			t.Fatalf("clearGroup: %v", err)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatalf("ensureGroupMember: %v", err)
		}
		if plugin.store.cache.memberKnown(groupKeyValue, 30003) {
			t.Fatal("slow g: read resurrected cleared members in the known-members cache")
		}
	})

	t.Run("ensure-account-group-vs-clear-group", func(t *testing.T) {
		base := newMemStore()
		base.seed(t, accountKey(10001), accountIndex{Groups: []int64{20002}, EarliestUnix: testNow.Unix()})
		gated := newGateStore(base)
		plugin := newTestPlugin(t, Options{})
		ctx := newContextWith(&fakeSender{}, gated, newEvent(testEvent{Segments: textEvent("hi")}))
		started, release := gated.armGet(accountKey(10001))
		done := make(chan error, 1)
		go func() {
			done <- ensureAccountGroup(context.Background(), ctx, plugin.store.cache, 10001, 20002, testNow)
		}()
		<-started
		if _, err := plugin.store.clearGroup(context.Background(), ctx, 10001, 20002); err != nil {
			t.Fatalf("clearGroup: %v", err)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatalf("ensureAccountGroup: %v", err)
		}
		if plugin.store.cache.groupKnown(10001, 20002) {
			t.Fatal("slow idx: read resurrected a cleared group in the known-groups cache")
		}
	})
}

func TestClearGroupDropsResidualGlobalSummaryCachedMidWipe(t *testing.T) {
	base := newMemStore()
	seedGroupRaw(t, base, 10001, 20002, []UserStats{
		{UserID: 30003, Nickname: "甲", Total: 1},
		{UserID: 40004, Nickname: "乙", Total: 3},
	})
	base.seed(t, accountKey(10001), accountIndex{Groups: []int64{20002}, EarliestUnix: testNow.Unix()})
	gated := newGateStore(base)
	plugin := newTestPlugin(t, Options{})
	ctx := newContextWith(&fakeSender{}, gated, newEvent(testEvent{Segments: textEvent("#水群全局统计")}))

	// Warm the 30s summary cache first; clearGroup must invalidate it at start.
	initial := plugin.store.globalSummary(context.Background(), ctx, 10001)
	if len(initial.Groups) != 1 || initial.TotalMsgs != 4 {
		t.Fatalf("initial summary = %+v, want one group with 4 messages", initial)
	}

	delStarted, delRelease := gated.armDelete(userKey(10001, 20002, 30003))
	clearDone := make(chan error, 1)
	go func() {
		_, err := plugin.store.clearGroup(context.Background(), ctx, 10001, 20002)
		clearDone <- err
	}()
	<-delStarted

	// While clearGroup is between deleting the first member and finishing,
	// another call computes and caches a residual summary.
	residual := make(chan accountGlobalSummary, 1)
	go func() {
		residual <- plugin.store.globalSummary(context.Background(), ctx, 10001)
	}()
	mid := <-residual
	if len(mid.Groups) != 1 || mid.TotalMsgs == 0 {
		t.Fatalf("mid-wipe summary = %+v, want cached residual group", mid)
	}
	plugin.store.sumMu.Lock()
	midCached := len(plugin.store.summaries)
	plugin.store.sumMu.Unlock()
	if midCached != 1 {
		t.Fatalf("mid-wipe summary was not cached (%d entries)", midCached)
	}

	close(delRelease)
	if err := <-clearDone; err != nil {
		t.Fatalf("clearGroup: %v", err)
	}
	plugin.store.sumMu.Lock()
	remaining := len(plugin.store.summaries)
	plugin.store.sumMu.Unlock()
	if remaining != 0 {
		t.Fatalf("summary cache still has %d entries immediately after clearGroup", remaining)
	}
	after := plugin.store.globalSummary(context.Background(), ctx, 10001)
	if len(after.Groups) != 0 || after.TotalMsgs != 0 || after.MemberTotal != 0 {
		t.Fatalf("after clearGroup summary = %+v, want empty (residual cache leaked)", after)
	}
}

// ---- P2-06 ----

func textTimesAchievement(t *testing.T, times int) achievement {
	t.Helper()
	def, err := compileAchievement(achievement{
		ID:        "test.chat",
		Name:      "话痨测试",
		Desc:      "累计说出指定口头禅",
		Tier:      tierEpic,
		Icon:      "💬",
		Condition: achievementCondition{Type: "text_contains_times", Times: times, Text: json.RawMessage(`"哈哈"`)},
	}, false)
	if err != nil {
		t.Fatalf("compile achievement: %v", err)
	}
	return def
}

func TestAchievementCASRetryRecomputesFromFreshestProfile(t *testing.T) {
	t.Run("throttled-retry-keeps-newer-progress", func(t *testing.T) {
		store := newMemStore()
		plugin := newTestPlugin(t, Options{})
		plugin.achievements = []achievement{textTimesAchievement(t, 5)}
		key := achievementKey(10001, 20002, 30003)
		store.seed(t, key, AchievementProfile{
			Unlocked:   map[string]UnlockedAch{},
			Progress:   map[string]int{"test.chat": 2},
			ProgressAt: map[string]int64{"test.chat": testNow.Unix() - 600},
		})
		fresh, err := json.Marshal(AchievementProfile{
			Unlocked:   map[string]UnlockedAch{},
			Progress:   map[string]int{"test.chat": 4},
			ProgressAt: map[string]int64{"test.chat": testNow.Unix() - 10}, // still throttled
		})
		if err != nil {
			t.Fatal(err)
		}
		store.injectAt = 1
		store.injectLocked = func(s *memStore) {
			s.values[key] = append([]byte(nil), fresh...)
		}
		sender := &fakeSender{}
		ctx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("哈哈")}))
		plugin.evaluateAchievements(context.Background(), ctx, speechConfig{UnlockNotify: true}, testNow, UserStats{UserID: 30003, Total: 1})

		var persisted AchievementProfile
		if err := json.Unmarshal(store.raw(t, key), &persisted); err != nil {
			t.Fatalf("read profile: %v", err)
		}
		if got := persisted.Progress["test.chat"]; got != 4 {
			t.Fatalf("progress after CAS retry = %d, want 4 (old precomputed 3 must not overwrite)", got)
		}
		if _, unlocked := persisted.Unlocked["test.chat"]; unlocked {
			t.Fatalf("throttled retry unlocked early: %+v", persisted)
		}
		if got := len(sender.messages()); got != 0 {
			t.Fatalf("throttled retry sent %d notifications", got)
		}
	})

	t.Run("retry-unlocks-and-notifies-once", func(t *testing.T) {
		store := newMemStore()
		plugin := newTestPlugin(t, Options{})
		def := textTimesAchievement(t, 5)
		plugin.achievements = []achievement{def}
		key := achievementKey(10001, 20002, 30003)
		store.seed(t, key, AchievementProfile{
			Unlocked:   map[string]UnlockedAch{},
			Progress:   map[string]int{"test.chat": 2},
			ProgressAt: map[string]int64{"test.chat": testNow.Unix() - 600},
		})
		fresh, err := json.Marshal(AchievementProfile{
			Unlocked:   map[string]UnlockedAch{},
			Progress:   map[string]int{"test.chat": 4},
			ProgressAt: map[string]int64{"test.chat": testNow.Unix() - 600},
		})
		if err != nil {
			t.Fatal(err)
		}
		store.injectAt = 1
		store.injectLocked = func(s *memStore) {
			s.values[key] = append([]byte(nil), fresh...)
		}
		sender := &fakeSender{}
		ctx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("哈哈")}))
		plugin.evaluateAchievements(context.Background(), ctx, speechConfig{UnlockNotify: true}, testNow, UserStats{UserID: 30003, Total: 1})

		var persisted AchievementProfile
		if err := json.Unmarshal(store.raw(t, key), &persisted); err != nil {
			t.Fatalf("read profile: %v", err)
		}
		if _, unlocked := persisted.Unlocked["test.chat"]; !unlocked {
			t.Fatalf("retry did not unlock: %+v", persisted)
		}
		if _, tracked := persisted.Progress["test.chat"]; tracked {
			t.Fatalf("unlocked progress was not cleared: %+v", persisted)
		}
		messages := sender.messages()
		if len(messages) != 1 || !strings.Contains(textOfSegments(messages[0].Message), "话痨测试") {
			t.Fatalf("notifications = %+v, want exactly one unlock notice", messages)
		}
	})
}

// barrierCASStore holds the first two CompareAndSwap calls for one key until
// both arrive, forcing the exact dual-writer interleaving.
type barrierCASStore struct {
	*memStore
	mu      sync.Mutex
	key     string
	arrived int
	both    chan struct{}
}

func (s *barrierCASStore) arm(key string) {
	s.mu.Lock()
	s.key = key
	s.arrived = 0
	s.both = make(chan struct{})
	s.mu.Unlock()
}

func (s *barrierCASStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	if key == s.key {
		s.arrived++
		if s.arrived == 2 {
			close(s.both)
		}
		both := s.both
		s.mu.Unlock()
		select {
		case <-both:
		case <-time.After(5 * time.Second):
			return false, errors.New("CAS barrier timed out")
		}
		return s.memStore.CompareAndSwap(ctx, key, expected, next, ttl)
	}
	s.mu.Unlock()
	return s.memStore.CompareAndSwap(ctx, key, expected, next, ttl)
}

func TestAchievementConcurrentUnlockNotifiesExactlyOnce(t *testing.T) {
	store := &barrierCASStore{memStore: newMemStore()}
	plugin := newTestPlugin(t, Options{})
	def, err := compileAchievement(achievement{
		ID:        "test.race",
		Name:      "竞速测试",
		Tier:      tierEpic,
		Icon:      "🏁",
		Condition: achievementCondition{Type: "total_count", Value: 1},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	plugin.achievements = []achievement{def}
	key := achievementKey(10001, 20002, 30003)
	store.arm(key)
	sender := &fakeSender{}
	cfg := speechConfig{UnlockNotify: true}
	stats := UserStats{UserID: 30003, Total: 1}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for index := 0; index < 2; index++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("第一条")}))
			<-start
			plugin.evaluateAchievements(context.Background(), ctx, cfg, testNow, stats)
		}()
	}
	close(start)
	wg.Wait()

	messages := sender.messages()
	if len(messages) != 1 {
		t.Fatalf("concurrent unlock sent %d notifications, want exactly 1", len(messages))
	}
	if text := textOfSegments(messages[0].Message); !strings.Contains(text, "竞速测试") {
		t.Fatalf("notification = %q", text)
	}
	var persisted AchievementProfile
	if err := json.Unmarshal(store.raw(t, key), &persisted); err != nil {
		t.Fatalf("read profile: %v", err)
	}
	if _, unlocked := persisted.Unlocked["test.race"]; !unlocked {
		t.Fatalf("profile = %+v, want test.race unlocked", persisted)
	}
	if store.writes != 1 {
		t.Fatalf("profile writes = %d, want exactly 1 successful CAS", store.writes)
	}
}

// ---- Real SQLite backend concurrency ----

func seedSQLiteSpeechStore(t *testing.T, store sdk.KVStore, key string, value any) {
	t.Helper()
	text, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("seed %s: %v", key, err)
	}
	if err := store.Set(context.Background(), key, text, 0); err != nil {
		t.Fatalf("seed %s: %v", key, err)
	}
}

func TestSQLiteSpeechCacheFreshnessClearAndAchievementRace(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	backend, err := storage.Open(ctx, filepath.Join(t.TempDir(), "speech-batch3.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = backend.Close() }()
	kv := backend.Scope("speech")

	// Phase 1: a slow SQLite cold read must not overwrite a concurrent record.
	userKeyValue := userKey(10001, 20002, 30003)
	seedSQLiteSpeechStore(t, kv, accountKey(10001), accountIndex{Groups: []int64{20002}, EarliestUnix: testNow.Unix()})
	seedSQLiteSpeechStore(t, kv, groupKey(10001, 20002), groupIndex{Users: []int64{30003, 40004}})
	seedSQLiteSpeechStore(t, kv, userKeyValue, UserStats{UserID: 30003, Nickname: "甲", Total: 1})
	seedSQLiteSpeechStore(t, kv, userKey(10001, 20002, 40004), UserStats{UserID: 40004, Nickname: "乙", Total: 3})

	gated := newGateStore(kv)
	plugin := newTestPlugin(t, Options{})
	eventCtx := newContextWith(&fakeSender{}, gated, newEvent(testEvent{Segments: textEvent("#水群排行")}))
	started, release := gated.armGet(userKeyValue)
	scanDone := make(chan groupUsersScan, 1)
	go func() {
		scanDone <- plugin.store.loadGroupUsers(context.Background(), eventCtx, 10001, 20002, 0)
	}()
	<-started
	if _, err := plugin.store.record(context.Background(), eventCtx, testNow, "甲", 1); err != nil {
		t.Fatalf("sqlite record during slow read: %v", err)
	}
	close(release)
	scan := <-scanDone
	if len(scan.Users) != 2 || scan.ReadError {
		t.Fatalf("sqlite scan = %+v", scan)
	}
	entry, ok := plugin.store.cache.user(userKeyValue)
	if !ok || entry.stats.Total != 2 {
		t.Fatalf("sqlite cache user = %+v (ok=%v), want Total=2", entry, ok)
	}
	persisted, err := readStatsRecord(t, kv, userKeyValue)
	if err != nil || persisted.Total != 2 {
		t.Fatalf("sqlite persisted user = %+v (%v), want Total=2", persisted, err)
	}

	// Phase 2: clearGroup on real SQLite invalidates a residual summary that a
	// concurrent globalSummary cached after the wipe started.
	initSummary := plugin.store.globalSummary(context.Background(), eventCtx, 10001)
	if len(initSummary.Groups) != 1 || initSummary.TotalMsgs != 5 {
		t.Fatalf("initial sqlite summary = %+v, want 1 group and 5 messages", initSummary)
	}
	delStarted, delRelease := gated.armDelete(userKeyValue)
	clearDone := make(chan error, 1)
	go func() {
		_, err := plugin.store.clearGroup(context.Background(), eventCtx, 10001, 20002)
		clearDone <- err
	}()
	<-delStarted
	midDone := make(chan accountGlobalSummary, 1)
	go func() {
		midDone <- plugin.store.globalSummary(context.Background(), eventCtx, 10001)
	}()
	mid := <-midDone
	if len(mid.Groups) != 1 || mid.TotalMsgs == 0 {
		t.Fatalf("mid-wipe sqlite summary = %+v, want residual row", mid)
	}
	close(delRelease)
	if err := <-clearDone; err != nil {
		t.Fatalf("sqlite clearGroup: %v", err)
	}
	after := plugin.store.globalSummary(context.Background(), eventCtx, 10001)
	if len(after.Groups) != 0 || after.TotalMsgs != 0 {
		t.Fatalf("post-clear sqlite summary = %+v, want empty", after)
	}
	if _, err := kv.Get(context.Background(), userKeyValue); !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("cleared sqlite user key still readable: %v", err)
	}

	// Phase 3: concurrent achievement evaluation on real SQLite still yields
	// exactly one unlock and one notification.
	achPlugin := newTestPlugin(t, Options{})
	def, err := compileAchievement(achievement{
		ID:        "test.sqlite.race",
		Name:      "数据库竞速",
		Tier:      tierEpic,
		Icon:      "🗄️",
		Condition: achievementCondition{Type: "total_count", Value: 1},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	achPlugin.achievements = []achievement{def}
	sender := &fakeSender{}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for index := 0; index < 4; index++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			achCtx := newContextWith(sender, kv, newEvent(testEvent{UserID: 30003, Segments: textEvent("第一条")}))
			<-start
			achPlugin.evaluateAchievements(context.Background(), achCtx, speechConfig{UnlockNotify: true}, testNow, UserStats{UserID: 30003, Total: 1})
		}()
	}
	close(start)
	wg.Wait()
	if got := len(sender.messages()); got != 1 {
		t.Fatalf("sqlite concurrent unlock sent %d notifications, want 1", got)
	}
	var profile AchievementProfile
	rawProfile, err := kv.Get(context.Background(), achievementKey(10001, 20002, 30003))
	if err != nil {
		t.Fatalf("read sqlite profile: %v", err)
	}
	if err := json.Unmarshal(rawProfile, &profile); err != nil {
		t.Fatalf("decode sqlite profile: %v", err)
	}
	if _, unlocked := profile.Unlocked["test.sqlite.race"]; !unlocked {
		t.Fatalf("sqlite profile = %+v, want test.sqlite.race unlocked", profile)
	}
}
