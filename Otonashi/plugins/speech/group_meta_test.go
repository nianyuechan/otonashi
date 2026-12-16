package speech

// group_meta_test.go covers the optional group name/avatar path: sanitizing,
// the two-layer cache, the query fallback chain, the concurrent batch budget and
// the guarantee that the zero-value plugin never touches the network.

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// fakeGroupInfoQuerier serves group names and counts calls.
type fakeGroupInfoQuerier struct {
	names map[int64]string
	err   error
	calls int64
	delay time.Duration
}

func (q *fakeGroupInfoQuerier) GetLoginInfo(context.Context) (sdk.LoginInfo, error) {
	return sdk.LoginInfo{}, sdk.ErrQueryUnavailable
}

func (q *fakeGroupInfoQuerier) GetMessage(context.Context, int64) (sdk.MessageRecord, error) {
	return sdk.MessageRecord{}, sdk.ErrQueryUnavailable
}

func (q *fakeGroupInfoQuerier) GetGroupMemberInfo(context.Context, int64, int64) (sdk.GroupMemberInfo, error) {
	return sdk.GroupMemberInfo{}, sdk.ErrQueryUnavailable
}

func (q *fakeGroupInfoQuerier) GetGroupInfo(ctx context.Context, groupID int64) (sdk.GroupInfo, error) {
	atomic.AddInt64(&q.calls, 1)
	if q.delay > 0 {
		select {
		case <-time.After(q.delay):
		case <-ctx.Done():
			return sdk.GroupInfo{}, ctx.Err()
		}
	}
	if q.err != nil {
		return sdk.GroupInfo{}, q.err
	}
	name, ok := q.names[groupID]
	if !ok {
		return sdk.GroupInfo{}, errors.New("unknown group")
	}
	return sdk.GroupInfo{GroupID: groupID, GroupName: name, MemberCount: 3, MaxMemberCount: 200}, nil
}

// plainQuerier implements only the three original methods.
type plainQuerier struct{}

func (plainQuerier) GetLoginInfo(context.Context) (sdk.LoginInfo, error) { return sdk.LoginInfo{}, nil }
func (plainQuerier) GetMessage(context.Context, int64) (sdk.MessageRecord, error) {
	return sdk.MessageRecord{}, nil
}
func (plainQuerier) GetGroupMemberInfo(context.Context, int64, int64) (sdk.GroupMemberInfo, error) {
	return sdk.GroupMemberInfo{}, nil
}

func (q *fakeGroupInfoQuerier) count() int64 { return atomic.LoadInt64(&q.calls) }

func groupNameContext(store sdk.KVStore, query sdk.Querier) *sdk.Context {
	ctx := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("x")}))
	ctx.Query = query
	return ctx
}

func TestSanitizeGroupName(t *testing.T) {
	cases := map[string]string{
		"  水群  观测站  ": "水群 观测站",
		"a\r\nb\tc":   "a b c",
		"bad\x00name": "badname",
		"":            "",
		"   ":         "",
	}
	for input, want := range cases {
		if got := sanitizeGroupName(input); got != want {
			t.Fatalf("sanitizeGroupName(%q) = %q, want %q", input, got, want)
		}
	}
	long := strings.Repeat("群", 40)
	if got := sanitizeGroupName(long); len([]rune(got)) != groupNameMaxRunes {
		t.Fatalf("long name runes = %d, want %d", len([]rune(got)), groupNameMaxRunes)
	}
}

func TestResolveGroupNameUsesCachesAndQuerier(t *testing.T) {
	store := newMemStore()
	querier := &fakeGroupInfoQuerier{names: map[int64]string{20002: "观测站"}}
	plugin := pluginAt(t, testNow, Options{})
	ctx := groupNameContext(store, querier)

	if got := plugin.resolveGroupName(context.Background(), ctx, 10001, 20002); got != "观测站" {
		t.Fatalf("first resolve = %q", got)
	}
	if querier.count() != 1 {
		t.Fatalf("querier calls = %d, want 1", querier.count())
	}
	// Memory cache answers the second call.
	if got := plugin.resolveGroupName(context.Background(), ctx, 10001, 20002); got != "观测站" {
		t.Fatalf("cached resolve = %q", got)
	}
	if querier.count() != 1 {
		t.Fatalf("memory cache missed: calls = %d", querier.count())
	}
	// The KV record survives a fresh plugin (restart / another worker).
	fresh := pluginAt(t, testNow, Options{})
	freshQuerier := &fakeGroupInfoQuerier{names: map[int64]string{}}
	freshCtx := groupNameContext(store, freshQuerier)
	if got := fresh.resolveGroupName(context.Background(), freshCtx, 10001, 20002); got != "观测站" {
		t.Fatalf("kv resolve = %q", got)
	}
	if freshQuerier.count() != 0 {
		t.Fatalf("kv cache missed: calls = %d", freshQuerier.count())
	}
	// clearGroup removes the persisted name so a rename is picked up.
	if _, err := fresh.store.clearGroup(context.Background(), freshCtx, 10001, 20002); err != nil {
		t.Fatalf("clearGroup: %v", err)
	}
	if raw := store.raw(t, groupMetaKey(10001, 20002)); len(raw) != 0 {
		t.Fatalf("gmeta survived clearGroup: %s", raw)
	}
}

func TestResolveGroupNameFallsBackPerBranch(t *testing.T) {
	plugin := pluginAt(t, testNow, Options{})

	// No Querier at all.
	ctx := groupNameContext(newMemStore(), nil)
	if got := plugin.resolveGroupName(context.Background(), ctx, 10001, 20002); got != "" {
		t.Fatalf("nil querier returned %q", got)
	}
	// A backend with only the three original methods.
	ctx = groupNameContext(newMemStore(), plainQuerier{})
	if got := plugin.resolveGroupName(context.Background(), ctx, 10001, 20002); got != "" {
		t.Fatalf("plain querier returned %q", got)
	}
	// A failing query.
	failing := &fakeGroupInfoQuerier{err: errors.New("boom")}
	ctx = groupNameContext(newMemStore(), failing)
	if got := plugin.resolveGroupName(context.Background(), ctx, 10001, 20002); got != "" {
		t.Fatalf("failing querier returned %q", got)
	}
	// An empty name is a miss, not a valid label.
	empty := &fakeGroupInfoQuerier{names: map[int64]string{20002: "   "}}
	ctx = groupNameContext(newMemStore(), empty)
	if got := plugin.resolveGroupName(context.Background(), ctx, 10001, 20002); got != "" {
		t.Fatalf("blank name returned %q", got)
	}
	// A non-positive group never queries.
	before := failing.count()
	if got := plugin.resolveGroupName(context.Background(), ctx, 10001, 0); got != "" {
		t.Fatalf("zero group returned %q", got)
	}
	if failing.count() != before {
		t.Fatal("a non-positive group reached the querier")
	}
}

func TestGroupDisplaysResolveOnlyTheShownGroups(t *testing.T) {
	store := newMemStore()
	names := map[int64]string{}
	groups := make([]int64, 0, 30)
	for index := 0; index < 30; index++ {
		group := int64(50000 + index)
		groups = append(groups, group)
		names[group] = "群" + strings.Repeat("号", index%3)
	}
	querier := &fakeGroupInfoQuerier{names: names}
	plugin := pluginAt(t, testNow, Options{})
	ctx := groupNameContext(store, querier)
	visible := groups[:10]
	displays := plugin.resolveGroupDisplays(context.Background(), ctx, 10001, visible, false)
	if len(displays) != len(visible) {
		t.Fatalf("displays = %d, want %d", len(displays), len(visible))
	}
	if querier.count() != int64(len(visible)) {
		t.Fatalf("querier calls = %d, want %d (only the shown groups)", querier.count(), len(visible))
	}
	for _, group := range visible {
		if displays[group].Name == "" || displays[group].Masked == "" {
			t.Fatalf("display for %d = %+v", group, displays[group])
		}
	}
}

func TestGroupDisplaysSurvivePartialFailureAndTimeout(t *testing.T) {
	store := newMemStore()
	querier := &fakeGroupInfoQuerier{names: map[int64]string{}, err: errors.New("timeout"), delay: 10 * time.Millisecond}
	plugin := pluginAt(t, testNow, Options{})
	ctx := groupNameContext(store, querier)
	start := time.Now()
	displays := plugin.resolveGroupDisplays(context.Background(), ctx, 10001, []int64{20002, 20003, 20004}, true)
	if elapsed := time.Since(start); elapsed > groupDisplayBudget+500*time.Millisecond {
		t.Fatalf("batch took %v, over the budget", elapsed)
	}
	if len(displays) != 3 {
		t.Fatalf("displays = %d, want a fallback for each group", len(displays))
	}
	for group, display := range displays {
		if display.Name != "" {
			t.Fatalf("group %d kept a name despite the failure", group)
		}
		if display.Masked != maskGroupID(group) {
			t.Fatalf("group %d masked = %q", group, display.Masked)
		}
		if display.Initial != "群" {
			t.Fatalf("group %d initial = %q, want the placeholder", group, display.Initial)
		}
		if display.label() != "群 "+maskGroupID(group) {
			t.Fatalf("group %d label = %q", group, display.label())
		}
	}
}

func TestGroupDisplaysAreRaceFree(t *testing.T) {
	store := newMemStore()
	names := map[int64]string{}
	groups := make([]int64, 0, 12)
	for index := 0; index < 12; index++ {
		group := int64(60000 + index)
		groups = append(groups, group)
		names[group] = "并发群"
	}
	querier := &fakeGroupInfoQuerier{names: names, delay: time.Millisecond}
	plugin := pluginAt(t, testNow, Options{})
	ctx := groupNameContext(store, querier)

	var wg sync.WaitGroup
	for round := 0; round < 4; round++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			displays := plugin.resolveGroupDisplays(context.Background(), ctx, 10001, groups, true)
			if len(displays) != len(groups) {
				t.Errorf("displays = %d, want %d", len(displays), len(groups))
			}
		}()
	}
	wg.Wait()
}

// TestZeroValuePluginNeverQueriesGroups is the offline contract: no provider and
// no GroupInfoQuerier means zero network, zero failure, full card.
func TestZeroValuePluginNeverQueriesGroups(t *testing.T) {
	store := newMemStore()
	plugin := pluginAt(t, testNow, Options{})
	ctx := groupNameContext(store, plainQuerier{})
	ctx.Render = &fakeRenderer{data: mustPNG(t)}
	sender := ctx.Sender.(*fakeSender)
	seedGroupRaw(t, store, 10001, 20002, []UserStats{
		{UserID: 30003, Nickname: "甲", Total: 4, TotalWords: 40},
	})
	store.seed(t, accountKey(10001), accountIndex{Groups: []int64{20002}, EarliestUnix: testNow.Unix()})
	if _, err := plugin.handleGlobalStats(context.Background(), ctx); err != nil {
		t.Fatalf("handleGlobalStats: %v", err)
	}
	request, ok := ctx.Render.(*fakeRenderer).lastRequest()
	if !ok {
		t.Fatal("no render request")
	}
	// The stylesheet always carries the selector, so only element markup counts.
	if strings.Contains(request.HTML, `class="g-avatar"`) || strings.Contains(request.HTML, `class="head-avatar"`) {
		t.Fatal("an offline plugin injected an avatar image")
	}
	if strings.Contains(request.HTML, "data:image/png;base64,") {
		t.Fatal("an offline plugin embedded an avatar payload")
	}
	if got := len(sender.messages()); got != 1 {
		t.Fatalf("messages = %d, want 1", got)
	}
}

func TestGroupStatsMetricRowsCarryNoAvatarFrame(t *testing.T) {
	store := newMemStore()
	querier := &fakeGroupInfoQuerier{names: map[int64]string{20002: "观测站"}}
	plugin := pluginAt(t, testNow, Options{GroupAvatar: func(context.Context, GroupAvatarRequest) AvatarImage {
		return AvatarImage{Data: tinyPNG(), MIME: "image/png"}
	}})
	ctx := groupNameContext(store, querier)
	ctx.Render = &fakeRenderer{data: mustPNG(t)}
	seedGroupRaw(t, store, 10001, 20002, []UserStats{{UserID: 30003, Nickname: "甲", Total: 4, TotalWords: 40}})
	if _, err := plugin.handleGroupStats(context.Background(), ctx); err != nil {
		t.Fatalf("handleGroupStats: %v", err)
	}
	request, _ := ctx.Render.(*fakeRenderer).lastRequest()
	if !strings.Contains(request.HTML, `class="head-avatar"`) {
		t.Fatal("the group head lost its avatar")
	}
	if strings.Count(request.HTML, `class="g-avatar"`) != 0 || strings.Count(request.HTML, `class="g-initial"`) != 0 {
		t.Fatalf("metric rows grew an avatar frame: %s", firstLine(request.HTML))
	}
	if !strings.Contains(request.HTML, "观测站") {
		t.Fatal("the resolved group name is missing")
	}
}
