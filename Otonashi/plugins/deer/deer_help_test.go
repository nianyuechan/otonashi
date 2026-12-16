package deer_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func (h *deerHarness) monthCount(accountID int64, month string, userID int64, day int) (int64, bool) {
	h.t.Helper()
	record, found := h.month(accountID, month)
	if !found {
		return 0, false
	}
	user, ok := record.Users[fmt.Sprint(userID)]
	if !ok {
		return 0, false
	}
	return user.Days[fmt.Sprint(day)], true
}

func TestDeerHelpAuthorizationDirectionAndExactMembership(t *testing.T) {
	querier := &deerFakeQuerier{members: []sdk.GroupMemberInfo{
		{UserID: 20, Card: "名片20"},
		{UserID: 21, Card: "名片21"},
		{UserID: 23, Card: "名片23"},
		{UserID: 1234, Card: "名片1234"},
	}}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)

	// 20 authorizes 21. 21 may help 20; 20 may not help 21, and 23 is not
	// authorized merely because 1234 appears in the same list.
	harness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[21,1234]}`)
	harness.send(deerGroupEvent(10, 100, 23, "帮鹿20"))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "还没有授权你帮鹿") {
		t.Fatalf("unauthorized helper reply = %q", text)
	}
	if _, found := harness.rawMonth(10, "2026-11"); found {
		t.Fatal("unauthorized help created a month record")
	}
	if harness.renderer.count() != 0 {
		t.Fatal("unauthorized help rendered")
	}

	harness.send(deerGroupEvent(10, 100, 20, "帮鹿21"))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "还没有授权你帮鹿") {
		t.Fatalf("reverse authorization reply = %q", text)
	}

	harness.send(deerGroupEvent(10, 100, 21, "帮鹿20"))
	if got := deerMatch(deerStatusPattern, harness.renderer.last().HTML); !strings.Contains(got, "帮助成功") {
		t.Fatalf("authorized help status = %q", got)
	}
	if count, found := harness.monthCount(10, "2026-11", 20, 16); !found || count != 1 {
		t.Fatalf("authorized help count = %d found=%v", count, found)
	}
	if got := deerMatch(deerNamePattern, harness.renderer.last().HTML); got != "名片20" {
		t.Fatalf("help card name = %q", got)
	}
	if !strings.Contains(harness.renderer.last().HTML, "帮助成功") {
		t.Fatal("help card status does not say the help succeeded")
	}

	// A trusted suffix that is a substring of another id must not authorize it.
	harness.send(deerGroupEvent(10, 100, 1234, "帮鹿20"))
	if count, _ := harness.monthCount(10, "2026-11", 20, 16); count != 2 {
		t.Fatalf("trusted exact id help count = %d, want 2", count)
	}
	harness.send(deerGroupEvent(10, 100, 24, "帮鹿20"))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "还没有授权你帮鹿") {
		t.Fatalf("substring authorization reply = %q", text)
	}
	if count, _ := harness.monthCount(10, "2026-11", 20, 16); count != 2 {
		t.Fatalf("substring helper changed the count to %d", count)
	}
}

func TestDeerHelpSelfAndMissingAuthorization(t *testing.T) {
	harness := newDeerHarness(t, nil, nil, nil, nil, nil)
	harness.send(deerPrivateEvent(10, 20, "帮鹿20"))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "还没有授权你帮鹿") {
		t.Fatalf("missing authorization reply = %q", text)
	}
	if _, found := harness.rawMonth(10, "2026-11"); found {
		t.Fatal("missing authorization created a month record")
	}

	harness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[20]}`)
	harness.send(deerPrivateEvent(10, 20, "帮鹿20"))
	if count, found := harness.monthCount(10, "2026-11", 20, 16); !found || count != 1 {
		t.Fatalf("self-help count = %d found=%v", count, found)
	}
	if got := deerMatch(deerStatusPattern, harness.renderer.last().HTML); !strings.Contains(got, "帮助成功") {
		t.Fatalf("self-help status = %q", got)
	}
}

func TestDeerHelpGroupMembershipAndPrivateTarget(t *testing.T) {
	querier := &deerFakeQuerier{groups: map[int64][]sdk.GroupMemberInfo{
		100: {{UserID: 20, Card: "名片20"}, {UserID: 21, Card: "名片21"}},
		101: {{UserID: 21, Card: "名片21"}, {UserID: 99, Card: "名片99"}},
	}}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)
	harness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[21]}`)

	harness.send(deerGroupEvent(10, 100, 21, "帮鹿20"))
	if count, _ := harness.monthCount(10, "2026-11", 20, 16); count != 1 {
		t.Fatalf("same-group help count = %d, want 1", count)
	}

	harness.send(deerGroupEvent(10, 101, 21, "帮鹿20"))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "不在本群") {
		t.Fatalf("cross-group help reply = %q", text)
	}
	if count, _ := harness.monthCount(10, "2026-11", 20, 16); count != 1 {
		t.Fatalf("cross-group help changed the count to %d", count)
	}

	querier.mu.Lock()
	querier.infoErr = sdk.ErrQueryUnavailable
	querier.mu.Unlock()
	harness.send(deerGroupEvent(10, 100, 21, "帮鹿20"))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "群成员查询暂时不可用") {
		t.Fatalf("query failure help reply = %q", text)
	}
	if count, _ := harness.monthCount(10, "2026-11", 20, 16); count != 1 {
		t.Fatalf("query failure changed the count to %d", count)
	}

	privateQuerier := &deerFakeQuerier{}
	private := newDeerHarness(t, nil, nil, privateQuerier, nil, nil)
	private.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[21]}`)
	private.send(deerPrivateEvent(10, 21, "帮鹿20"))
	if count, _ := private.monthCount(10, "2026-11", 20, 16); count != 1 {
		t.Fatalf("private help count = %d, want 1", count)
	}
	if list, info := privateQuerier.calls(); list != 0 || info != 0 {
		t.Fatalf("private help queried group members: list=%d info=%d", list, info)
	}
}

func TestDeerHelpFailureBranchesDoNotWriteOrRender(t *testing.T) {
	renderer := &deerFakeRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	harness := newDeerHarness(t, nil, renderer, nil, nil, nil)
	harness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[21]}`)

	corrupt := `{"version":1,"month":"2026-11","users":{"20":{"days":{"16":1}}}} trailing`
	harness.seedMonth(10, "2026-11", corrupt)
	harness.send(deerPrivateEvent(10, 21, "帮鹿20"))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "目标本月记录损坏") {
		t.Fatalf("corrupt month reply = %q", text)
	}
	if raw, _ := harness.rawMonth(10, "2026-11"); string(raw) != corrupt {
		t.Fatalf("corrupt month was overwritten: %s", raw)
	}
	if renderer.count() != 0 {
		t.Fatal("corrupt month still rendered")
	}

	harness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[21,21]}`)
	beforeCorruptFriends, _ := harness.rawFriends(10, 20)
	harness.send(deerPrivateEvent(10, 21, "帮鹿20"))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "鹿友记录损坏") {
		t.Fatalf("corrupt friends reply = %q", text)
	}
	afterCorruptFriends, _ := harness.rawFriends(10, 20)
	if string(beforeCorruptFriends) != string(afterCorruptFriends) {
		t.Fatal("corrupt friends record was overwritten by help")
	}
	if renderer.count() != 0 {
		t.Fatal("corrupt friends still rendered")
	}

	overflowHarness := newDeerHarness(t, nil, renderer, nil, nil, nil)
	overflowHarness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[21]}`)
	overflowRaw := `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":1,"16":9223372036854775806}}}}`
	overflowHarness.seedMonth(10, "2026-11", overflowRaw)
	overflowHarness.send(deerPrivateEvent(10, 21, "帮鹿20"))
	if text := deerOutgoingText(mustLast(t, overflowHarness)); !strings.Contains(text, "本月合计将超出可表示范围") {
		t.Fatalf("month overflow help reply = %q", text)
	}
	if raw, _ := overflowHarness.rawMonth(10, "2026-11"); string(raw) != overflowRaw {
		t.Fatalf("month overflow wrote: %s", raw)
	}
	if renderer.count() != 0 {
		t.Fatal("month overflow still rendered")
	}

	dayRaw := `{"version":1,"month":"2026-11","users":{"20":{"days":{"16":9223372036854775807}}}}`
	dayHarness := newDeerHarness(t, nil, renderer, nil, nil, nil)
	dayHarness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[21]}`)
	dayHarness.seedMonth(10, "2026-11", dayRaw)
	dayHarness.send(deerPrivateEvent(10, 21, "帮鹿20"))
	if text := deerOutgoingText(mustLast(t, dayHarness)); !strings.Contains(text, "这一天的次数已达上限") {
		t.Fatalf("day overflow help reply = %q", text)
	}
	if raw, _ := dayHarness.rawMonth(10, "2026-11"); string(raw) != dayRaw {
		t.Fatalf("day overflow wrote: %s", raw)
	}
}

type deerFailMonthProvider struct {
	inner *storage.Memory
	mu    sync.Mutex
	fail  bool
}

func (p *deerFailMonthProvider) Scope(pluginID string) sdk.KVStore {
	return &deerFailMonthStore{inner: p.inner.Scope(pluginID), provider: p}
}

type deerFailMonthStore struct {
	inner    sdk.KVStore
	provider *deerFailMonthProvider
}

func (s *deerFailMonthStore) Get(ctx context.Context, key string) ([]byte, error) {
	return s.inner.Get(ctx, key)
}

func (s *deerFailMonthStore) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	s.provider.mu.Lock()
	fail := s.provider.fail
	s.provider.mu.Unlock()
	if fail && strings.HasPrefix(key, "deer:month:") {
		return errors.New("month write failed")
	}
	return s.inner.Set(ctx, key, value, ttl)
}

func (s *deerFailMonthStore) Delete(ctx context.Context, key string) error {
	return s.inner.Delete(ctx, key)
}

func (s *deerFailMonthStore) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	s.provider.mu.Lock()
	fail := s.provider.fail
	s.provider.mu.Unlock()
	if fail && strings.HasPrefix(key, "deer:month:") {
		return false, errors.New("month write failed")
	}
	return s.inner.SetNX(ctx, key, value, ttl)
}

func (s *deerFailMonthStore) CompareAndSwap(ctx context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	s.provider.mu.Lock()
	fail := s.provider.fail
	s.provider.mu.Unlock()
	if fail && strings.HasPrefix(key, "deer:month:") {
		return false, errors.New("month write failed")
	}
	return s.inner.CompareAndSwap(ctx, key, expectedOld, newValue, ttl)
}

func TestDeerHelpMonthStoreFailureDoesNotLoseSuccessOrFriend(t *testing.T) {
	memory := storage.NewMemory()
	provider := &deerFailMonthProvider{inner: memory}
	harness := newDeerHarnessWithMemory(t, nil, nil, nil, provider, nil, memory)
	harness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[21]}`)
	before, _ := harness.rawFriends(10, 20)
	provider.mu.Lock()
	provider.fail = true
	provider.mu.Unlock()

	harness.send(deerPrivateEvent(10, 21, "帮鹿20"))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "目标本月记录暂时不可用") {
		t.Fatalf("month store failure reply = %q", text)
	}
	if _, found := harness.rawMonth(10, "2026-11"); found {
		t.Fatal("failed month write left a record")
	}
	after, _ := harness.rawFriends(10, 20)
	if string(before) != string(after) {
		t.Fatal("failed help changed the authorization record")
	}

	provider.mu.Lock()
	provider.fail = false
	provider.mu.Unlock()
	harness.send(deerPrivateEvent(10, 21, "帮鹿20"))
	if count, found := harness.monthCount(10, "2026-11", 20, 16); !found || count != 1 {
		t.Fatalf("retry help count = %d found=%v", count, found)
	}
	if got := deerMatch(deerStatusPattern, harness.renderer.last().HTML); !strings.Contains(got, "帮助成功") {
		t.Fatalf("retry help status = %q", got)
	}
}

func TestDeerHelpRenderFailurePreservesSavedHelp(t *testing.T) {
	querier := &deerFakeQuerier{members: []sdk.GroupMemberInfo{
		{UserID: 20, Card: "名片20"},
		{UserID: 21, Card: "名片21"},
	}}
	renderer := &deerFakeRenderer{text: "渲染不可用，已改为文字结果。", err: errors.New("render failed")}
	harness := newDeerHarness(t, nil, renderer, querier, nil, nil)
	harness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[21]}`)

	harness.send(deerGroupEvent(10, 100, 21, "帮鹿20"))
	text := deerOutgoingText(mustLast(t, harness))
	for _, want := range []string{"【鹿月历】2026-11 · 名片20", "状态：帮助成功", "本月合计：1 次（有记录 1 天）", "渲染不可用"} {
		if !strings.Contains(text, want) {
			t.Fatalf("render failure help text missing %q:\n%s", want, text)
		}
	}
	if count, found := harness.monthCount(10, "2026-11", 20, 16); !found || count != 1 {
		t.Fatalf("render failure count = %d found=%v", count, found)
	}
	if renderer.count() != 1 {
		t.Fatalf("render calls = %d, want 1", renderer.count())
	}
}

type deerBlockingProvider struct {
	inner   *storage.Memory
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *deerBlockingProvider) Scope(pluginID string) sdk.KVStore {
	return &deerBlockingStore{inner: p.inner.Scope(pluginID), provider: p}
}

type deerBlockingStore struct {
	inner    sdk.KVStore
	provider *deerBlockingProvider
}

func (s *deerBlockingStore) Get(ctx context.Context, key string) ([]byte, error) {
	return s.inner.Get(ctx, key)
}

func (s *deerBlockingStore) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if strings.HasPrefix(key, "deer:month:") {
		s.provider.once.Do(func() {
			close(s.provider.entered)
			<-s.provider.release
		})
	}
	return s.inner.Set(ctx, key, value, ttl)
}

func (s *deerBlockingStore) Delete(ctx context.Context, key string) error {
	return s.inner.Delete(ctx, key)
}

func (s *deerBlockingStore) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	if strings.HasPrefix(key, "deer:month:") {
		s.provider.once.Do(func() {
			close(s.provider.entered)
			<-s.provider.release
		})
	}
	return s.inner.SetNX(ctx, key, value, ttl)
}

// CompareAndSwap is the primitive the month record uses now, so the ordering
// hook must live here as well as on Set.
func (s *deerBlockingStore) CompareAndSwap(ctx context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	if strings.HasPrefix(key, "deer:month:") {
		s.provider.once.Do(func() {
			close(s.provider.entered)
			<-s.provider.release
		})
	}
	return s.inner.CompareAndSwap(ctx, key, expectedOld, newValue, ttl)
}

func TestDeerHelpHoldsAuthorizationLockAcrossMonthWrite(t *testing.T) {
	memory := storage.NewMemory()
	provider := &deerBlockingProvider{
		inner:   memory,
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	harness := newDeerHarnessWithMemory(t, nil, nil, nil, provider, nil, memory)
	harness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[21]}`)

	helpDone := make(chan error, 1)
	go func() {
		helpDone <- harness.manager.HandleEvent(context.Background(), deerPrivateEvent(10, 21, "帮鹿20"))
	}()
	select {
	case <-provider.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("help never reached the month write")
	}

	removeDone := make(chan error, 1)
	go func() {
		removeDone <- harness.manager.HandleEvent(context.Background(), deerGroupEvent(10, 100, 20, "绝交鹿友21"))
	}()
	select {
	case err := <-removeDone:
		t.Fatalf("remove completed before the help released the authorization lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	close(provider.release)
	for _, done := range []chan error{helpDone, removeDone} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("concurrent command error = %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("concurrent command did not finish")
		}
	}

	if count, found := harness.monthCount(10, "2026-11", 20, 16); !found || count != 1 {
		t.Fatalf("ordering help count = %d found=%v", count, found)
	}
	if record, _ := harness.friends(10, 20); len(record.Trusted) != 0 {
		t.Fatalf("ordering remove record = %+v", record)
	}

	harness.send(deerPrivateEvent(10, 21, "帮鹿20"))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "还没有授权你帮鹿") {
		t.Fatalf("post-remove help reply = %q", text)
	}
	if count, _ := harness.monthCount(10, "2026-11", 20, 16); count != 1 {
		t.Fatalf("post-remove help changed count to %d", count)
	}
}

func TestDeerHelpConcurrentHelpersShareOneMonthRecord(t *testing.T) {
	querier := &deerFakeQuerier{}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)
	trusted := make([]string, 0, 20)
	for index := 0; index < 20; index++ {
		trusted = append(trusted, fmt.Sprint(1000+index))
	}
	harness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[`+strings.Join(trusted, ",")+`]}`)

	var wait sync.WaitGroup
	for index := 0; index < 20; index++ {
		sender := int64(1000 + index)
		wait.Add(1)
		go func() {
			defer wait.Done()
			if err := harness.manager.HandleEvent(context.Background(), deerPrivateEvent(10, sender, "帮鹿20")); err != nil {
				t.Errorf("concurrent help error = %v", err)
			}
		}()
	}
	wait.Wait()
	if count, found := harness.monthCount(10, "2026-11", 20, 16); !found || count != 20 {
		t.Fatalf("concurrent help count = %d found=%v", count, found)
	}

	// Personal commands use the same month key as the helpers; both kinds of
	// writer must serialize without losing each other's increments.
	for index := 0; index < 10; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if err := harness.manager.HandleEvent(context.Background(), deerPrivateEvent(10, 20, "鹿")); err != nil {
				t.Errorf("concurrent personal error = %v", err)
			}
		}()
	}
	wait.Wait()
	if count, _ := harness.monthCount(10, "2026-11", 20, 16); count != 30 {
		t.Fatalf("mixed help/personal count = %d, want 30", count)
	}

	// Two different targets share the same month value; one target's helpers
	// must not overwrite the other target's counts.
	harness.seedFriends(10, 21, `{"version":1,"owner":21,"trusted":[`+strings.Join(trusted, ",")+`]}`)
	var targets sync.WaitGroup
	for index := 0; index < 20; index++ {
		sender := int64(1000 + index)
		targets.Add(2)
		go func() {
			defer targets.Done()
			if err := harness.manager.HandleEvent(context.Background(), deerPrivateEvent(10, sender, "帮鹿20")); err != nil {
				t.Errorf("target20 help error = %v", err)
			}
		}()
		go func() {
			defer targets.Done()
			if err := harness.manager.HandleEvent(context.Background(), deerPrivateEvent(10, sender, "帮鹿21")); err != nil {
				t.Errorf("target21 help error = %v", err)
			}
		}()
	}
	targets.Wait()
	if count, _ := harness.monthCount(10, "2026-11", 20, 16); count != 50 {
		t.Fatalf("target20 count = %d, want 50", count)
	}
	if count, _ := harness.monthCount(10, "2026-11", 21, 16); count != 20 {
		t.Fatalf("target21 count = %d, want 20", count)
	}
}

func TestDeerHelpConcurrentRemoveEitherRefusesOrKeepsGrant(t *testing.T) {
	// A deterministic sequence, not a sleep race: remove the grant first, then
	// help must refuse; the blocked-write test above covers the other interleaving.
	querier := &deerFakeQuerier{}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)
	harness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[21]}`)
	harness.send(deerGroupEvent(10, 100, 20, "绝交鹿友21"))
	harness.send(deerPrivateEvent(10, 21, "帮鹿20"))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "还没有授权你帮鹿") {
		t.Fatalf("help after completed remove reply = %q", text)
	}
	if _, found := harness.rawMonth(10, "2026-11"); found {
		t.Fatal("help after completed remove wrote a month record")
	}
}

func TestDeerHelpBoardAndViewSeeSameRecord(t *testing.T) {
	querier := &deerFakeQuerier{members: []sdk.GroupMemberInfo{
		{UserID: 20, Card: "名片20"},
		{UserID: 21, Card: "名片21"},
	}}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)
	harness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[21]}`)
	harness.send(deerGroupEvent(10, 100, 21, "帮鹿20"))
	harness.send(deerGroupEvent(10, 100, 21, "帮鹿20"))
	harness.send(deerGroupEvent(10, 100, 20, "看鹿"))
	if got := deerMatch(deerSummaryPattern, harness.renderer.last().HTML); got != "本月合计 2 次 · 有记录 1 天" {
		t.Fatalf("target view summary = %q", got)
	}
	harness.send(deerGroupEvent(10, 100, 20, "鹿榜"))
	rows := deerBoardRows(harness.renderer.last().HTML)
	if len(rows) != 1 || rows[0].Name != "名片20" || rows[0].Total != "2" {
		t.Fatalf("target board rows = %+v", rows)
	}
}

func TestDeerHelpNoExtraDailyQuota(t *testing.T) {
	harness := newDeerHarness(t, nil, nil, nil, nil, nil)
	harness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[21]}`)
	for index := 0; index < 5; index++ {
		harness.send(deerPrivateEvent(10, 21, "帮鹿20"))
		if got := deerMatch(deerStatusPattern, harness.renderer.last().HTML); !strings.Contains(got, "帮助成功") {
			t.Fatalf("help %d status = %q", index, got)
		}
	}
	if count, _ := harness.monthCount(10, "2026-11", 20, 16); count != 5 {
		t.Fatalf("daily quota changed count = %d, want 5", count)
	}
}
