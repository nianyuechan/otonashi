package deer_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/deer"
)

type deerStoredFriends struct {
	Version int     `json:"version"`
	Owner   int64   `json:"owner"`
	Trusted []int64 `json:"trusted"`
}

func deerFriendsStorageKey(accountID, ownerID int64) string {
	return fmt.Sprintf("deer:friends:%d:%d", accountID, ownerID)
}

func (h *deerHarness) friends(accountID, ownerID int64) (deerStoredFriends, bool) {
	h.t.Helper()
	raw, err := h.store.Scope(deer.PluginID).Get(context.Background(), deerFriendsStorageKey(accountID, ownerID))
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return deerStoredFriends{}, false
	}
	if err != nil {
		h.t.Fatalf("read stored friends: %v", err)
	}
	var record deerStoredFriends
	if err := json.Unmarshal(raw, &record); err != nil {
		h.t.Fatalf("decode stored friends: %v", err)
	}
	return record, true
}

func (h *deerHarness) rawFriends(accountID, ownerID int64) ([]byte, bool) {
	h.t.Helper()
	raw, err := h.store.Scope(deer.PluginID).Get(context.Background(), deerFriendsStorageKey(accountID, ownerID))
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return nil, false
	}
	if err != nil {
		h.t.Fatalf("read raw friends: %v", err)
	}
	return raw, true
}

func (h *deerHarness) seedFriends(accountID, ownerID int64, raw string) {
	h.t.Helper()
	if err := h.store.Scope(deer.PluginID).Set(context.Background(), deerFriendsStorageKey(accountID, ownerID), []byte(raw), 0); err != nil {
		h.t.Fatalf("seed friends: %v", err)
	}
}

type deerCountingProvider struct {
	inner pluginmanager.StoreProvider
	mu    sync.Mutex
	sets  int
}

func (p *deerCountingProvider) Scope(pluginID string) sdk.KVStore {
	return &deerCountingStore{inner: p.inner.Scope(pluginID), provider: p}
}

type deerCountingStore struct {
	inner    sdk.KVStore
	provider *deerCountingProvider
}

func (s *deerCountingStore) Get(ctx context.Context, key string) ([]byte, error) {
	return s.inner.Get(ctx, key)
}

func (s *deerCountingStore) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	s.provider.mu.Lock()
	s.provider.sets++
	s.provider.mu.Unlock()
	return s.inner.Set(ctx, key, value, ttl)
}

func (s *deerCountingStore) Delete(ctx context.Context, key string) error {
	return s.inner.Delete(ctx, key)
}

func (s *deerCountingStore) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	stored, err := s.inner.SetNX(ctx, key, value, ttl)
	if stored && err == nil {
		s.provider.mu.Lock()
		s.provider.sets++
		s.provider.mu.Unlock()
	}
	return stored, err
}

func (s *deerCountingStore) CompareAndSwap(ctx context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	swapped, err := s.inner.CompareAndSwap(ctx, key, expectedOld, newValue, ttl)
	if swapped && err == nil {
		s.provider.mu.Lock()
		s.provider.sets++
		s.provider.mu.Unlock()
	}
	return swapped, err
}

func (p *deerCountingProvider) setCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sets
}

func newDeerCountingHarness(t *testing.T, clock *deerClock, renderer sdk.Renderer, query sdk.Querier) (*deerHarness, *deerCountingProvider) {
	t.Helper()
	memory := storage.NewMemory()
	provider := &deerCountingProvider{inner: memory}
	return newDeerHarnessWithMemory(t, clock, renderer, query, provider, nil, memory), provider
}

var deerFriendRowPattern = regexp.MustCompile(`<div class="row"><div class="name[^"]*">([^<]*)</div><div class="id">(\d+)</div></div>`)

type deerFriendRowValue struct {
	Name string
	ID   string
}

func deerFriendRows(html string) []deerFriendRowValue {
	matches := deerFriendRowPattern.FindAllStringSubmatch(html, -1)
	rows := make([]deerFriendRowValue, 0, len(matches))
	for _, match := range matches {
		rows = append(rows, deerFriendRowValue{Name: match[1], ID: match[2]})
	}
	return rows
}

func TestDeerFriendsAuthorizationDirectionAccountAndMonth(t *testing.T) {
	querier := &deerFakeQuerier{members: []sdk.GroupMemberInfo{
		{UserID: 20, Card: "名片20"},
		{UserID: 21, Card: "名片21"},
	}}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)

	harness.send(deerGroupEvent(10, 100, 20, "添加鹿友21"))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "已添加鹿友：名片21（ID 21）") || !strings.Contains(text, "该鹿友可以帮你鹿") {
		t.Fatalf("add friend reply = %q", text)
	}
	record, found := harness.friends(10, 20)
	if !found || len(record.Trusted) != 1 || record.Trusted[0] != 21 {
		t.Fatalf("owner record = %+v found=%v", record, found)
	}
	if _, found := harness.friends(10, 21); found {
		t.Fatal("A adding B also created B's authorization list")
	}

	harness.send(deerGroupEvent(10, 100, 20, "我的鹿友"))
	html := harness.renderer.last().HTML
	rows := deerFriendRows(html)
	if len(rows) != 1 || rows[0].Name != "名片21" || rows[0].ID != "21" {
		t.Fatalf("friend list rows = %+v", rows)
	}
	if !strings.Contains(html, "可以帮你鹿（不是你可以帮对方）") {
		t.Fatal("friend list did not state the authorization direction")
	}

	harness.send(deerGroupEvent(10, 101, 21, "我的鹿友"))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "你还没有鹿友") {
		t.Fatalf("B list reply = %q", text)
	}

	harness.send(deerGroupEvent(11, 100, 20, "添加鹿友21"))
	otherAccount, found := harness.friends(11, 20)
	if !found || len(otherAccount.Trusted) != 1 || otherAccount.Trusted[0] != 21 {
		t.Fatalf("second account record = %+v found=%v", otherAccount, found)
	}
	firstAccount, _ := harness.friends(10, 20)
	if len(firstAccount.Trusted) != 1 {
		t.Fatalf("first account changed by the second: %+v", firstAccount)
	}

	harness.clock.Set(time.Date(2026, 12, 16, 10, 0, 0, 0, time.Local))
	harness.send(deerGroupEvent(10, 100, 20, "我的鹿友"))
	rows = deerFriendRows(harness.renderer.last().HTML)
	if len(rows) != 1 || rows[0].ID != "21" {
		t.Fatalf("cross-month friend list rows = %+v", rows)
	}
}

func TestDeerFriendsSkillDirectionIsNotReversed(t *testing.T) {
	querier := &deerFakeQuerier{members: []sdk.GroupMemberInfo{
		{UserID: 20, Card: "名片20"},
		{UserID: 21, Card: "名片21"},
	}}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)

	// 20 authorizes 21. 21 must not gain a reciprocal grant.
	harness.send(deerGroupEvent(10, 100, 20, "添加鹿友21"))
	harness.send(deerGroupEvent(10, 100, 21, "我的鹿友"))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "你还没有鹿友") {
		t.Fatalf("reverse authorization appeared: %q", text)
	}
	if _, found := harness.friends(10, 21); found {
		t.Fatal("reverse friend record exists")
	}
}

func TestDeerFriendsIdempotentAddRemoveAndSelf(t *testing.T) {
	querier := &deerFakeQuerier{members: []sdk.GroupMemberInfo{
		{UserID: 20, Card: "名片20"},
		{UserID: 21, Card: "名片21"},
	}}
	harness, counter := newDeerCountingHarness(t, nil, nil, querier)

	harness.send(deerGroupEvent(10, 100, 20, "添加鹿友21"))
	if counter.setCount() != 1 {
		t.Fatalf("first add Set calls = %d, want 1", counter.setCount())
	}
	before, _ := harness.rawFriends(10, 20)

	harness.send(deerGroupEvent(10, 100, 20, "添加鹿友21"))
	if counter.setCount() != 1 {
		t.Fatalf("repeat add re-wrote the record: Set calls = %d", counter.setCount())
	}
	after, _ := harness.rawFriends(10, 20)
	if string(before) != string(after) {
		t.Fatalf("repeat add changed bytes: before=%s after=%s", before, after)
	}
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "鹿友已存在") {
		t.Fatalf("repeat add reply = %q", text)
	}

	harness.send(deerGroupEvent(10, 100, 20, "绝交鹿友21"))
	if counter.setCount() != 2 {
		t.Fatalf("remove Set calls = %d, want 2", counter.setCount())
	}
	record, found := harness.friends(10, 20)
	if !found || len(record.Trusted) != 0 {
		t.Fatalf("after remove record = %+v found=%v", record, found)
	}
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "已绝交鹿友") {
		t.Fatalf("remove reply = %q", text)
	}

	harness.send(deerGroupEvent(10, 100, 20, "绝交鹿友21"))
	if counter.setCount() != 2 {
		t.Fatalf("repeat remove re-wrote the record: Set calls = %d", counter.setCount())
	}
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "你还没有鹿友") && !strings.Contains(text, "不在你的鹿友列表") {
		t.Fatalf("repeat remove reply = %q", text)
	}

	// The Node original allows adding oneself; the exact authorization model
	// keeps that possible (self-help is authorized, not forbidden by a new rule).
	harness.send(deerGroupEvent(10, 100, 20, "添加鹿友20"))
	record, _ = harness.friends(10, 20)
	if len(record.Trusted) != 1 || record.Trusted[0] != 20 {
		t.Fatalf("self add record = %+v", record)
	}
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "已添加鹿友") {
		t.Fatalf("self add reply = %q", text)
	}
	harness.send(deerGroupEvent(10, 100, 20, "绝交鹿友20"))
	if counter.setCount() != 4 {
		t.Fatalf("self add/remove Set calls = %d, want 4", counter.setCount())
	}
}

func TestDeerFriendsTargetPriority(t *testing.T) {
	querier := &deerFakeQuerier{
		members: []sdk.GroupMemberInfo{
			{UserID: 20, Card: "名片20"},
			{UserID: 21, Card: "名片21"},
			{UserID: 22, Card: "名片22"},
			{UserID: 23, Card: "名片23"},
			{UserID: 30, Card: "引用30"},
			{UserID: 31, Card: "引用31"},
			{UserID: 40, Card: "名片40"},
		},
		messages: map[int64]sdk.MessageRecord{
			501: {MessageID: 501, MessageType: "group", UserID: 30, GroupID: 100, Sender: sdk.SenderInfo{UserID: 30, Card: "引用30"}},
			502: {MessageID: 502, MessageType: "group", UserID: 31, GroupID: 100, Sender: sdk.SenderInfo{UserID: 31, Card: "引用31"}},
		},
	}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)

	atEvent := deerGroupEvent(10, 100, 20, "添加鹿友999", 21)
	atEvent.Message = append(atEvent.Message, message.Reply(501))
	harness.send(atEvent)
	record, _ := harness.friends(10, 20)
	if len(record.Trusted) != 1 || record.Trusted[0] != 21 {
		t.Fatalf("at priority record = %+v", record)
	}
	if querier.messageCallCount() != 0 {
		t.Fatalf("at priority queried get_msg %d times", querier.messageCallCount())
	}

	replyEvent := deerGroupEvent(10, 100, 20, "添加鹿友999")
	replyEvent.Message = append(replyEvent.Message, message.Reply(501))
	harness.send(replyEvent)
	record, _ = harness.friends(10, 20)
	if len(record.Trusted) != 2 || record.Trusted[1] != 30 {
		t.Fatalf("reply priority record = %+v", record)
	}
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "引用30") {
		t.Fatalf("reply target name = %q", text)
	}

	harness.send(deerGroupEvent(10, 100, 20, "添加鹿友32"))
	record, _ = harness.friends(10, 20)
	if len(record.Trusted) != 3 || record.Trusted[2] != 32 {
		t.Fatalf("tail target record = %+v", record)
	}
}

func TestDeerFriendsTargetRefusalsDoNotFallBack(t *testing.T) {
	querier := &deerFakeQuerier{
		members: []sdk.GroupMemberInfo{{UserID: 20, Card: "名片20"}, {UserID: 21, Card: "名片21"}},
		messages: map[int64]sdk.MessageRecord{
			501: {MessageID: 501, MessageType: "group", UserID: 30, GroupID: 100, Sender: sdk.SenderInfo{UserID: 30, Card: "引用30"}},
			502: {MessageID: 502, MessageType: "group", UserID: 31, GroupID: 101, Sender: sdk.SenderInfo{UserID: 31, Card: "引用31"}},
			503: {MessageID: 503, MessageType: "private", UserID: 32, GroupID: 0, Sender: sdk.SenderInfo{UserID: 32}},
			504: {MessageID: 504, MessageType: "group", UserID: 33, GroupID: 100, Sender: sdk.SenderInfo{UserID: 34}},
		},
	}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)

	cases := []struct {
		name  string
		event *event.Event
		want  string
	}{
		{"invalid_at", deerGroupEvent(10, 100, 20, "添加鹿友999", 21), "无法识别被 @ 的成员"},
		{"multiple_at", deerGroupEvent(10, 100, 20, "添加鹿友999", 21, 22), "一次只能指定一位成员"},
	}
	for _, test := range cases {
		if test.name == "invalid_at" {
			test.event.Message = append(test.event.Message, message.Segment{Type: "at", Data: map[string]any{"qq": "abc"}})
		}
		harness.send(test.event)
		if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, test.want) {
			t.Fatalf("%s reply = %q", test.name, text)
		}
		if _, found := harness.friends(10, 20); found {
			t.Fatalf("%s wrote a friend record", test.name)
		}
	}

	allEvent := deerGroupEvent(10, 100, 20, "添加鹿友999")
	allEvent.Message = append(allEvent.Message, message.AtAll())
	harness.send(allEvent)
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "不能对全体成员使用") {
		t.Fatalf("at-all reply = %q", text)
	}

	invalidReply := deerGroupEvent(10, 100, 20, "添加鹿友999")
	invalidReply.Message = append(invalidReply.Message, message.Segment{Type: "reply", Data: map[string]any{"id": "abc"}})
	harness.send(invalidReply)
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "引用消息无效") {
		t.Fatalf("invalid reply reply = %q", text)
	}

	queryFail := deerGroupEvent(10, 100, 20, "添加鹿友999")
	queryFail.Message = append(queryFail.Message, message.Reply(501))
	querier.mu.Lock()
	querier.messageErr = errors.New("get_msg failed")
	querier.mu.Unlock()
	harness.send(queryFail)
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "引用消息查询失败") {
		t.Fatalf("query failure reply = %q", text)
	}
	querier.mu.Lock()
	querier.messageErr = nil
	querier.mu.Unlock()

	crossGroup := deerGroupEvent(10, 100, 20, "添加鹿友999")
	crossGroup.Message = append(crossGroup.Message, message.Reply(502))
	harness.send(crossGroup)
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "不属于本群") {
		t.Fatalf("cross-group reply = %q", text)
	}

	privateRecordInGroup := deerGroupEvent(10, 100, 20, "添加鹿友999")
	privateRecordInGroup.Message = append(privateRecordInGroup.Message, message.Reply(503))
	harness.send(privateRecordInGroup)
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "不属于本群") {
		t.Fatalf("private record reply = %q", text)
	}

	mismatch := deerGroupEvent(10, 100, 20, "添加鹿友999")
	mismatch.Message = append(mismatch.Message, message.Reply(504))
	harness.send(mismatch)
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "身份信息不一致") {
		t.Fatalf("sender mismatch reply = %q", text)
	}

	privateGroup := deerPrivateEvent(10, 20, "添加鹿友999")
	privateGroup.Message = append(privateGroup.Message, message.Reply(501))
	harness.send(privateGroup)
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "属于群聊") {
		t.Fatalf("private cross-session reply = %q", text)
	}

	if record, found := harness.friends(10, 20); found {
		t.Fatalf("refusals wrote a friend record: %+v", record)
	}

	// A private chat has no group member context: an explicit id is enough.
	harness.send(deerPrivateEvent(10, 20, "添加鹿友40"))
	record, _ := harness.friends(10, 20)
	if len(record.Trusted) != 1 || record.Trusted[0] != 40 {
		t.Fatalf("private tail record = %+v", record)
	}

	privateAt := deerPrivateEvent(10, 20, "添加鹿友999")
	privateAt.Message = append(privateAt.Message, message.At(22))
	harness.send(privateAt)
	record, _ = harness.friends(10, 20)
	if len(record.Trusted) != 2 || record.Trusted[0] != 22 || record.Trusted[1] != 40 {
		t.Fatalf("private at record = %+v", record)
	}
	if list, info := querier.calls(); list != 0 || info != 0 {
		t.Fatalf("private target queried group members: list=%d info=%d", list, info)
	}
}

func TestDeerFriendsListFilteringReadOnlyAndLong(t *testing.T) {
	querier := &deerFakeQuerier{members: []sdk.GroupMemberInfo{
		{UserID: 21, Card: "同名"},
		{UserID: 22, Card: "同名"},
		{UserID: 23, Card: "名片23"},
	}}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)
	const raw = `{"version":1,"owner":20,"trusted":[21,22,24]}`
	harness.seedFriends(10, 20, raw)

	harness.send(deerGroupEvent(10, 100, 20, "我的鹿友"))
	html := harness.renderer.last().HTML
	rows := deerFriendRows(html)
	if len(rows) != 2 || rows[0].ID != "21" || rows[1].ID != "22" {
		t.Fatalf("group friend rows = %+v", rows)
	}
	if rows[0].Name != "同名" || rows[1].Name != "同名" {
		t.Fatalf("same-name rows lost their names: %+v", rows)
	}
	if !strings.Contains(html, "本群显示 2 位 · 总授权 3 位") {
		t.Fatal("group friend list did not state group and total counts")
	}
	after, found := harness.rawFriends(10, 20)
	if !found || string(after) != raw {
		t.Fatalf("friend list mutated storage: found=%v raw=%s", found, after)
	}

	querier.mu.Lock()
	querier.listErr = errors.New("member backend failed")
	querier.mu.Unlock()
	harness.send(deerGroupEvent(10, 100, 20, "我的鹿友"))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "群成员列表查询失败") || !strings.Contains(text, "授权共 3 位") {
		t.Fatalf("group query failure reply = %q", text)
	}
	if strings.Contains(deerOutgoingText(mustLast(t, harness)), "你还没有鹿友") {
		t.Fatal("group query failure was reported as no friends")
	}

	querier.mu.Lock()
	querier.listErr = sdk.ErrQueryUnavailable
	querier.mu.Unlock()
	harness.send(deerGroupEvent(10, 100, 20, "我的鹿友"))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "群成员列表暂时不可用") || !strings.Contains(text, "授权共 3 位") {
		t.Fatalf("group query unavailable reply = %q", text)
	}

	noQuery := newDeerHarness(t, nil, nil, nil, nil, nil)
	noQuery.seedFriends(10, 20, raw)
	noQuery.send(deerGroupEvent(10, 100, 20, "我的鹿友"))
	if text := deerOutgoingText(mustLast(t, noQuery)); !strings.Contains(text, "群成员列表暂时不可用") || !strings.Contains(text, "授权共 3 位") {
		t.Fatalf("nil query friend list reply = %q", text)
	}

	emptyMembers := &deerFakeQuerier{}
	emptyHarness := newDeerHarness(t, nil, nil, emptyMembers, nil, nil)
	emptyHarness.seedFriends(10, 20, raw)
	emptyHarness.send(deerGroupEvent(10, 100, 20, "我的鹿友"))
	if text := deerOutgoingText(mustLast(t, emptyHarness)); !strings.Contains(text, "本群没有可用的成员信息") || !strings.Contains(text, "授权共 3 位") {
		t.Fatalf("empty member list reply = %q", text)
	}

	privateQuerier := &deerFakeQuerier{members: []sdk.GroupMemberInfo{
		{UserID: 21, Card: "同名"},
		{UserID: 22, Card: "同名"},
		{UserID: 23, Card: "名片23"},
	}}
	private := newDeerHarness(t, nil, nil, privateQuerier, nil, nil)
	private.seedFriends(10, 20, raw)
	private.send(deerPrivateEvent(10, 20, "我的鹿友"))
	html = private.renderer.last().HTML
	rows = deerFriendRows(html)
	if len(rows) != 3 || rows[0].ID != "21" || rows[2].ID != "24" {
		t.Fatalf("private friend rows = %+v", rows)
	}
	if list, info := privateQuerier.calls(); list != 0 || info != 0 {
		t.Fatalf("private friend list queried group members: list=%d info=%d", list, info)
	}
	if !strings.Contains(html, "共 3 位授权鹿友") || !strings.Contains(html, "私聊展示全部授权 ID") {
		t.Fatal("private friend list counts missing")
	}

	members := make([]sdk.GroupMemberInfo, 0, 25)
	users := make([]int64, 0, 25)
	parts := make([]string, 0, 25)
	for index := 1; index <= 25; index++ {
		userID := int64(200 + index)
		name := fmt.Sprintf("名片%d", index)
		if index == 1 || index == 25 {
			name = strings.Repeat("超长鹿友名", 20)
		}
		members = append(members, sdk.GroupMemberInfo{UserID: userID, Card: name})
		users = append(users, userID)
		parts = append(parts, fmt.Sprint(userID))
	}
	longQuerier := &deerFakeQuerier{members: members}
	longHarness := newDeerHarness(t, nil, nil, longQuerier, nil, nil)
	longHarness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[`+strings.Join(parts, ",")+`]}`)
	longHarness.send(deerGroupEvent(10, 100, 20, "我的鹿友"))
	html = longHarness.renderer.last().HTML
	rows = deerFriendRows(html)
	if len(rows) != 20 {
		t.Fatalf("long friend list rows = %d, want 20", len(rows))
	}
	if !strings.Contains(html, "显示第 1–20 位 · 本群 25 位 · 总授权 25 位") {
		t.Fatal("long friend list did not state its range and totals")
	}
	if !strings.Contains(html, "完整授权仍然保留") {
		t.Fatal("long friend list did not say the full grant is retained")
	}
	if !strings.HasSuffix(rows[0].Name, "…") {
		t.Fatalf("long friend name was not truncated: %q", rows[0].Name)
	}
	if rows[0].Name == rows[1].Name {
		t.Fatal("long friend name was not distinguished from ordinary names")
	}
	after, _ = longHarness.rawFriends(10, 20)
	if string(after) == "" {
		t.Fatal("long friend list erased storage")
	}

	privateLongQuerier := &deerFakeQuerier{members: members}
	privateLong := newDeerHarness(t, nil, nil, privateLongQuerier, nil, nil)
	privateLong.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[`+strings.Join(parts, ",")+`]}`)
	privateLong.send(deerPrivateEvent(10, 20, "我的鹿友"))
	rows = deerFriendRows(privateLong.renderer.last().HTML)
	if len(rows) != 25 {
		t.Fatalf("private long rows = %d, want all 25", len(rows))
	}
}

func TestDeerFriendsCorruptAndStoreFailures(t *testing.T) {
	corrupt := []string{
		`{"version":1,"owner":20,"trusted":[21,21]}`,
		`{"version":1,"owner":21,"trusted":[21]}`,
		`{"version":1,"owner":20,"trusted":null}`,
		`{"version":1,"owner":20,"trusted":"21"}`,
		`{"version":1,"owner":20,"trusted":[021]}`,
		`{"version":1,"owner":20,"trusted":[21.0]}`,
		`{"version":2,"owner":20,"trusted":[]}`,
		`{"version":1,"owner":20}`,
		`{"version":1,"owner":20,"trusted":[21],"trusted":[22]}`,
	}
	for index, raw := range corrupt {
		harness := newDeerHarness(t, nil, nil, nil, nil, nil)
		harness.seedFriends(10, 20, raw)
		harness.send(deerPrivateEvent(10, 20, "添加鹿友21"))
		if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "鹿友记录损坏") {
			t.Fatalf("case %d add reply = %q", index, text)
		}
		harness.send(deerPrivateEvent(10, 20, "我的鹿友"))
		if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "鹿友记录损坏") {
			t.Fatalf("case %d list reply = %q", index, text)
		}
		after, _ := harness.rawFriends(10, 20)
		if string(after) != raw {
			t.Fatalf("case %d corrupt record was overwritten: %s", index, after)
		}
	}

	getFail := newDeerHarness(t, nil, nil, nil, deerFailingProvider{mode: "get"}, nil)
	getFail.send(deerPrivateEvent(10, 20, "我的鹿友"))
	if text := deerOutgoingText(mustLast(t, getFail)); !strings.Contains(text, "鹿友记录暂时不可用") || strings.Contains(text, "你还没有鹿友") {
		t.Fatalf("get failure list reply = %q", text)
	}

	setFail := newDeerHarness(t, nil, nil, nil, deerFailingProvider{mode: "set"}, nil)
	setFail.send(deerPrivateEvent(10, 20, "添加鹿友21"))
	text := deerOutgoingText(mustLast(t, setFail))
	if !strings.Contains(text, "鹿友记录暂时不可用") || strings.Contains(text, "已添加") {
		t.Fatalf("set failure add reply = %q", text)
	}
	if _, found := setFail.rawFriends(10, 20); found {
		t.Fatal("set failure wrote a friend record")
	}
}

func TestDeerFriendDisplayNameFailureKeepsSuccess(t *testing.T) {
	querier := &deerFakeQuerier{
		members: []sdk.GroupMemberInfo{{UserID: 20, Card: "名片20"}, {UserID: 21, Card: "名片21"}},
		infoErr: errors.New("member info failed"),
	}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)
	harness.send(deerGroupEvent(10, 100, 20, "添加鹿友21"))
	text := deerOutgoingText(mustLast(t, harness))
	if !strings.Contains(text, "已添加鹿友") || !strings.Contains(text, "ID 21") {
		t.Fatalf("add success with failed name lookup = %q", text)
	}
	record, _ := harness.friends(10, 20)
	if len(record.Trusted) != 1 || record.Trusted[0] != 21 {
		t.Fatalf("failed name lookup changed the grant: %+v", record)
	}

	renderer := &deerFakeRenderer{text: "渲染不可用，已改为文字结果。", err: errors.New("render failed")}
	failHarness := newDeerHarness(t, nil, renderer, querier, nil, nil)
	failHarness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[21]}`)
	failHarness.send(deerGroupEvent(10, 100, 20, "我的鹿友"))
	text = deerOutgoingText(mustLast(t, failHarness))
	for _, want := range []string{"【我的鹿友】", "名片21（ID 21）", "可以帮你鹿", "渲染不可用"} {
		if !strings.Contains(text, want) {
			t.Fatalf("friend list text fallback missing %q:\n%s", want, text)
		}
	}
}

func TestDeerFriendsConcurrentAddRemove(t *testing.T) {
	querier := &deerFakeQuerier{}
	renderer := &deerFakeRenderer{text: "渲染不可用", err: errors.New("render unavailable")}
	harness := newDeerHarness(t, nil, renderer, querier, nil, nil)

	var wait sync.WaitGroup
	for worker := 0; worker < 10; worker++ {
		userID := int64(100 + worker)
		wait.Add(1)
		go func() {
			defer wait.Done()
			if err := harness.manager.HandleEvent(context.Background(), deerGroupEvent(10, 100, 20, fmt.Sprintf("添加鹿友%d", userID))); err != nil {
				t.Errorf("concurrent add error = %v", err)
			}
		}()
	}
	wait.Wait()
	record, found := harness.friends(10, 20)
	if !found || len(record.Trusted) != 10 {
		t.Fatalf("concurrent add record = %+v found=%v", record, found)
	}
	for index := 0; index < 10; index++ {
		if record.Trusted[index] != int64(100+index) {
			t.Fatalf("concurrent add order/content = %+v", record.Trusted)
		}
	}

	for worker := 0; worker < 10; worker++ {
		userID := int64(100 + worker)
		wait.Add(1)
		go func() {
			defer wait.Done()
			if err := harness.manager.HandleEvent(context.Background(), deerGroupEvent(10, 100, 20, fmt.Sprintf("绝交鹿友%d", userID))); err != nil {
				t.Errorf("concurrent remove error = %v", err)
			}
		}()
	}
	wait.Wait()
	record, found = harness.friends(10, 20)
	if !found || len(record.Trusted) != 0 {
		t.Fatalf("concurrent remove record = %+v found=%v", record, found)
	}

	// Cross-owner parallelism must not let one owner's write erase another's.
	var owners sync.WaitGroup
	for owner := int64(200); owner < 210; owner++ {
		ownerID := owner
		owners.Add(1)
		go func() {
			defer owners.Done()
			if err := harness.manager.HandleEvent(context.Background(), deerGroupEvent(10, 100, ownerID, "添加鹿友21")); err != nil {
				t.Errorf("owner add error = %v", err)
			}
		}()
	}
	owners.Wait()
	for owner := int64(200); owner < 210; owner++ {
		record, found := harness.friends(10, owner)
		if !found || len(record.Trusted) != 1 || record.Trusted[0] != 21 {
			t.Fatalf("owner %d record = %+v found=%v", owner, record, found)
		}
	}
}
