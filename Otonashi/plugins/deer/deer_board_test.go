package deer_test

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type deerFakeQuerier struct {
	mu           sync.Mutex
	members      []sdk.GroupMemberInfo
	groups       map[int64][]sdk.GroupMemberInfo
	listErr      error
	infoErr      error
	messages     map[int64]sdk.MessageRecord
	messageErr   error
	listCalls    int
	infoCalls    int
	messageCalls int
}

func (q *deerFakeQuerier) GetLoginInfo(context.Context) (sdk.LoginInfo, error) {
	return sdk.LoginInfo{UserID: 10, Nickname: "bot"}, nil
}

func (q *deerFakeQuerier) GetMessage(_ context.Context, messageID int64) (sdk.MessageRecord, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.messageCalls++
	if q.messageErr != nil {
		return sdk.MessageRecord{}, q.messageErr
	}
	record, ok := q.messages[messageID]
	if !ok {
		return sdk.MessageRecord{}, fmt.Errorf("message %d not found", messageID)
	}
	return record, nil
}

func (q *deerFakeQuerier) GetGroupMemberInfo(_ context.Context, groupID, userID int64) (sdk.GroupMemberInfo, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.infoCalls++
	if q.infoErr != nil {
		return sdk.GroupMemberInfo{}, q.infoErr
	}
	members := q.members
	if q.groups != nil {
		members = q.groups[groupID]
	}
	for _, member := range members {
		if member.UserID == userID {
			member.GroupID = groupID
			return member, nil
		}
	}
	return sdk.GroupMemberInfo{}, fmt.Errorf("member %d not found", userID)
}

func (q *deerFakeQuerier) GetGroupMemberList(_ context.Context, groupID int64) ([]sdk.GroupMemberInfo, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.listCalls++
	if q.listErr != nil {
		return nil, q.listErr
	}
	members := q.members
	if q.groups != nil {
		members = q.groups[groupID]
	}
	out := make([]sdk.GroupMemberInfo, 0, len(members))
	for _, member := range members {
		member.GroupID = groupID
		out = append(out, member)
	}
	return out, nil
}

func (q *deerFakeQuerier) calls() (int, int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.listCalls, q.infoCalls
}

func (q *deerFakeQuerier) messageCallCount() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.messageCalls
}

// deerQuerierOnly implements the three stable Querier methods but not the
// optional GroupMemberLister extension.
type deerQuerierOnly struct{ inner *deerFakeQuerier }

func (q deerQuerierOnly) GetLoginInfo(ctx context.Context) (sdk.LoginInfo, error) {
	return q.inner.GetLoginInfo(ctx)
}

func (q deerQuerierOnly) GetMessage(ctx context.Context, messageID int64) (sdk.MessageRecord, error) {
	return q.inner.GetMessage(ctx, messageID)
}

func (q deerQuerierOnly) GetGroupMemberInfo(ctx context.Context, groupID, userID int64) (sdk.GroupMemberInfo, error) {
	return q.inner.GetGroupMemberInfo(ctx, groupID, userID)
}

type deerBoardRowView struct {
	Rank  string
	Name  string
	Total string
}

var deerBoardRowPattern = regexp.MustCompile(`<div class="row"><div class="rank[^"]*">(\d+)</div><div class="name[^"]*">([^<]*)</div><div class="total">(\d+) 次</div></div>`)

func deerBoardRows(html string) []deerBoardRowView {
	matches := deerBoardRowPattern.FindAllStringSubmatch(html, -1)
	rows := make([]deerBoardRowView, 0, len(matches))
	for _, match := range matches {
		rows = append(rows, deerBoardRowView{Rank: match[1], Name: match[2], Total: match[3]})
	}
	return rows
}

func TestDeerViewAtMember(t *testing.T) {
	querier := &deerFakeQuerier{members: []sdk.GroupMemberInfo{
		{UserID: 20, Card: "名片20"},
		{UserID: 21, Card: "名片21"},
		{UserID: 22, Nickname: "昵称22"},
	}}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)
	harness.seedMonth(10, "2026-11", `{"version":1,"month":"2026-11","users":{"20":{"days":{"16":1}},"21":{"days":{"1":2}}}}`)

	harness.send(deerGroupEvent(10, 100, 20, "看鹿", 21))
	if got := deerMatch(deerNamePattern, harness.renderer.last().HTML); got != "名片21" {
		t.Fatalf("target name = %q", got)
	}
	if got := deerMatch(deerSummaryPattern, harness.renderer.last().HTML); got != "本月合计 2 次 · 有记录 1 天" {
		t.Fatalf("target summary = %q", got)
	}

	harness.send(deerGroupEvent(10, 100, 20, "看🦌", 22))
	out, _ := harness.sender.last()
	if text := deerOutgoingText(out); !strings.Contains(text, "该成员本月还没有鹿记录") {
		t.Fatalf("missing target reply = %q", text)
	}

	harness.send(deerGroupEvent(10, 100, 20, "看鹿", 20))
	if got := deerMatch(deerSummaryPattern, harness.renderer.last().HTML); got != "本月合计 1 次 · 有记录 1 天" {
		t.Fatalf("self-at summary = %q", got)
	}
}

func TestDeerViewTargetRefusals(t *testing.T) {
	querier := &deerFakeQuerier{members: []sdk.GroupMemberInfo{{UserID: 21, Card: "名片21"}}}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)

	privateAt := deerPrivateEvent(10, 20, "看鹿")
	privateAt.Message = append(privateAt.Message, message.At(21))
	harness.send(privateAt)
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "私聊中只能查看自己") {
		t.Fatalf("private at reply = %q", text)
	}
	if list, info := querier.calls(); list != 0 || info != 0 {
		t.Fatalf("private at queried: list=%d info=%d", list, info)
	}

	harness.send(deerGroupEvent(10, 100, 20, "看鹿", 21, 22))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "一次只能查看一位成员") {
		t.Fatalf("multiple targets reply = %q", text)
	}

	allAt := deerGroupEvent(10, 100, 20, "看鹿")
	allAt.Message = append(allAt.Message, message.AtAll())
	harness.send(allAt)
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "不能查看全体成员") {
		t.Fatalf("at-all reply = %q", text)
	}

	badAt := deerGroupEvent(10, 100, 20, "看鹿")
	badAt.Message = append(badAt.Message, message.Segment{Type: "at", Data: map[string]any{"qq": "abc"}})
	harness.send(badAt)
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "无法识别被 @ 的成员") {
		t.Fatalf("invalid at reply = %q", text)
	}
}

func TestDeerViewTargetQueryBoundaries(t *testing.T) {
	base := &deerFakeQuerier{members: []sdk.GroupMemberInfo{{UserID: 21, Card: "名片21"}}}
	harness := newDeerHarness(t, nil, nil, base, nil, nil)
	harness.seedMonth(10, "2026-11", `{"version":1,"month":"2026-11","users":{}}`)

	base.mu.Lock()
	base.infoErr = errors.New("info backend failed")
	base.mu.Unlock()
	harness.send(deerGroupEvent(10, 100, 20, "看鹿", 21))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "成员信息查询失败") {
		t.Fatalf("existing member with info failure reply = %q", text)
	}

	base.mu.Lock()
	base.members = nil
	base.mu.Unlock()
	harness.send(deerGroupEvent(10, 100, 20, "看鹿", 21))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "该成员不在本群") {
		t.Fatalf("absent member reply = %q", text)
	}

	base.mu.Lock()
	base.infoErr = nil
	base.listErr = sdk.ErrQueryUnavailable
	base.mu.Unlock()
	harness.send(deerGroupEvent(10, 100, 20, "看鹿", 21))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "群成员查询暂时不可用") {
		t.Fatalf("unavailable query reply = %q", text)
	}

	harness.send(deerGroupEvent(10, 100, 20, "看鹿", 21))
	// The fake now returns an unavailable list but the member list is what
	// resolves the target, so this still reports unavailability.
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "群成员查询暂时不可用") {
		t.Fatalf("repeat unavailable reply = %q", text)
	}

	only := &deerFakeQuerier{members: []sdk.GroupMemberInfo{{UserID: 21}}, infoErr: errors.New("boom")}
	harnessOnly := newDeerHarness(t, nil, nil, deerQuerierOnly{inner: only}, nil, nil)
	harnessOnly.seedMonth(10, "2026-11", `{"version":1,"month":"2026-11","users":{}}`)
	harnessOnly.send(deerGroupEvent(10, 100, 20, "看鹿", 21))
	if text := deerOutgoingText(mustLast(t, harnessOnly)); !strings.Contains(text, "群成员查询暂时不可用") {
		t.Fatalf("lister-less reply = %q", text)
	}

	nilQuery := newDeerHarness(t, nil, nil, nil, nil, nil)
	nilQuery.send(deerGroupEvent(10, 100, 20, "看鹿", 21))
	if text := deerOutgoingText(mustLast(t, nilQuery)); !strings.Contains(text, "群成员查询暂时不可用") {
		t.Fatalf("nil query reply = %q", text)
	}
}

func mustLast(t *testing.T, harness *deerHarness) message.Outgoing {
	t.Helper()
	out, ok := harness.sender.last()
	if !ok {
		t.Fatal("no reply was sent")
	}
	return out
}

func TestDeerLeaderboardOrdering(t *testing.T) {
	querier := &deerFakeQuerier{members: []sdk.GroupMemberInfo{
		{UserID: 3, Card: "名片3"},
		{UserID: 2, Nickname: "昵称2"},
		{UserID: 1, Nickname: "昵称1"},
		{UserID: 1, Nickname: "昵称1", Card: "名片1"},
		{UserID: 4, Card: "名片4"},
		{UserID: 6, Card: "名片6"},
		{UserID: 0, Card: "无效"},
		{UserID: -5, Card: "无效"},
	}}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)
	harness.seedMonth(10, "2026-11", `{"version":1,"month":"2026-11","users":{
		"1":{"days":{"1":5}},
		"2":{"days":{"1":5}},
		"3":{"days":{}},
		"4":{"days":{"1":2}},
		"5":{"days":{"1":7}}
	}}`)

	harness.send(deerGroupEvent(10, 100, 20, "鹿榜"))
	rows := deerBoardRows(harness.renderer.last().HTML)
	if len(rows) != 4 {
		t.Fatalf("participants = %d, want 4 (member without a record and non-members must be excluded)", len(rows))
	}
	if rows[0].Rank != "1" || rows[0].Name != "名片1" || rows[0].Total != "5" {
		t.Fatalf("row 1 = %+v", rows[0])
	}
	if rows[1].Name != "昵称2" || rows[1].Total != "5" {
		t.Fatalf("tie did not fall back to user id order: %+v", rows[1])
	}
	if rows[2].Name != "名片4" || rows[2].Total != "2" {
		t.Fatalf("row 3 = %+v", rows[2])
	}
	if rows[3].Name != "名片3" || rows[3].Total != "0" {
		t.Fatalf("zero-total member row = %+v", rows[3])
	}
	if got := deerMatch(deerSummaryPattern, harness.renderer.last().HTML); got != "" {
		// The board uses .range, not .summary; this only documents that the
		// calendar summary pattern must not match a board card.
		t.Fatalf("board unexpectedly matched the calendar summary: %q", got)
	}
	if !strings.Contains(harness.renderer.last().HTML, "共 4 人参与") {
		t.Fatal("board did not state the full participant count")
	}

	harness.send(deerGroupEvent(10, 100, 20, "戒鹿榜"))
	rows = deerBoardRows(harness.renderer.last().HTML)
	if len(rows) != 4 || rows[0].Name != "名片3" || rows[0].Total != "0" || rows[3].Total != "5" {
		t.Fatalf("ascending board = %+v", rows)
	}
	if !strings.Contains(harness.renderer.last().HTML, "戒 鹿 榜") {
		t.Fatal("ascending board label missing")
	}
}

func TestDeerLeaderboardPagination(t *testing.T) {
	users := strings.Builder{}
	for index := 1; index <= 25; index++ {
		if index > 1 {
			users.WriteString(",")
		}
		fmt.Fprintf(&users, `"%d":{"days":{"1":%d}}`, index, index)
	}
	members := make([]sdk.GroupMemberInfo, 0, 25)
	for index := 1; index <= 25; index++ {
		members = append(members, sdk.GroupMemberInfo{UserID: int64(index), Card: fmt.Sprintf("名片%d", index)})
	}
	querier := &deerFakeQuerier{members: members}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)
	harness.seedMonth(10, "2026-11", `{"version":1,"month":"2026-11","users":{`+users.String()+`}}`)

	harness.send(deerGroupEvent(10, 100, 20, "鹿榜"))
	html := harness.renderer.last().HTML
	rows := deerBoardRows(html)
	if len(rows) != 20 {
		t.Fatalf("displayed rows = %d, want 20", len(rows))
	}
	if rows[0].Name != "名片25" || rows[0].Total != "25" {
		t.Fatalf("first row = %+v", rows[0])
	}
	if rows[19].Name != "名片6" || rows[19].Total != "6" {
		t.Fatalf("last displayed row = %+v", rows[19])
	}
	if !strings.Contains(html, "显示第 1–20 名 · 共 25 人参与") {
		t.Fatal("pagination note missing from the card")
	}

	renderer := &deerFakeRenderer{text: "渲染不可用，已改为文字结果。", err: errors.New("render failed")}
	harnessText := newDeerHarness(t, nil, renderer, querier, nil, nil)
	harnessText.seedMonth(10, "2026-11", `{"version":1,"month":"2026-11","users":{`+users.String()+`}}`)
	harnessText.send(deerGroupEvent(10, 100, 20, "鹿榜"))
	text := deerOutgoingText(mustLast(t, harnessText))
	for _, want := range []string{"【鹿榜】2026-11", "显示第 1–20 名 · 共 25 人参与（不是完整榜）", "1. 名片25 25 次", "20. 名片6 6 次", "渲染不可用"} {
		if !strings.Contains(text, want) {
			t.Fatalf("text board missing %q:\n%s", want, text)
		}
	}
}

func TestDeerLeaderboardBoundaries(t *testing.T) {
	querier := &deerFakeQuerier{members: []sdk.GroupMemberInfo{{UserID: 20, Card: "名片20"}}}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)
	harness.seedMonth(10, "2026-11", `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":1}}}}`)

	harness.send(deerPrivateEvent(10, 20, "鹿榜"))
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "鹿榜需要在群聊中使用") {
		t.Fatalf("private board reply = %q", text)
	}
	if list, info := querier.calls(); list != 0 || info != 0 {
		t.Fatalf("private board queried: list=%d info=%d", list, info)
	}

	noQuery := newDeerHarness(t, nil, nil, nil, nil, nil)
	noQuery.seedMonth(10, "2026-11", `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":1}}}}`)
	noQuery.send(deerGroupEvent(10, 100, 20, "鹿榜"))
	if text := deerOutgoingText(mustLast(t, noQuery)); !strings.Contains(text, "群成员列表暂时不可用") {
		t.Fatalf("nil query board reply = %q", text)
	}

	only := &deerFakeQuerier{members: []sdk.GroupMemberInfo{{UserID: 20}}}
	onlyHarness := newDeerHarness(t, nil, nil, deerQuerierOnly{inner: only}, nil, nil)
	onlyHarness.seedMonth(10, "2026-11", `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":1}}}}`)
	onlyHarness.send(deerGroupEvent(10, 100, 20, "鹿榜"))
	// The manager's query facade always implements GroupMemberLister; a
	// Querier-only backend therefore answers with ErrQueryUnavailable, which is
	// distinct from an empty member list.
	if text := deerOutgoingText(mustLast(t, onlyHarness)); !strings.Contains(text, "群成员列表暂时不可用") {
		t.Fatalf("lister-less board reply = %q", text)
	}

	fail := &deerFakeQuerier{members: []sdk.GroupMemberInfo{{UserID: 20}}, listErr: errors.New("backend failed")}
	failHarness := newDeerHarness(t, nil, nil, fail, nil, nil)
	failHarness.seedMonth(10, "2026-11", `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":1}}}}`)
	failHarness.send(deerGroupEvent(10, 100, 20, "鹿榜"))
	if text := deerOutgoingText(mustLast(t, failHarness)); !strings.Contains(text, "群成员列表查询失败") {
		t.Fatalf("failed list reply = %q", text)
	}

	unavailable := &deerFakeQuerier{listErr: sdk.ErrQueryUnavailable}
	unavailableHarness := newDeerHarness(t, nil, nil, unavailable, nil, nil)
	unavailableHarness.seedMonth(10, "2026-11", `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":1}}}}`)
	unavailableHarness.send(deerGroupEvent(10, 100, 20, "鹿榜"))
	if text := deerOutgoingText(mustLast(t, unavailableHarness)); !strings.Contains(text, "群成员列表暂时不可用") {
		t.Fatalf("unavailable list reply = %q", text)
	}

	empty := &deerFakeQuerier{}
	emptyHarness := newDeerHarness(t, nil, nil, empty, nil, nil)
	emptyHarness.seedMonth(10, "2026-11", `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":1}}}}`)
	emptyHarness.send(deerGroupEvent(10, 100, 20, "鹿榜"))
	if text := deerOutgoingText(mustLast(t, emptyHarness)); !strings.Contains(text, "本群没有可统计的成员") {
		t.Fatalf("empty member list reply = %q", text)
	}

	noRecords := &deerFakeQuerier{members: []sdk.GroupMemberInfo{{UserID: 20}}}
	noRecordsHarness := newDeerHarness(t, nil, nil, noRecords, nil, nil)
	noRecordsHarness.send(deerGroupEvent(10, 100, 20, "鹿榜"))
	if text := deerOutgoingText(mustLast(t, noRecordsHarness)); !strings.Contains(text, "本群本月还没有鹿记录") {
		t.Fatalf("empty board reply = %q", text)
	}
	if _, found := noRecordsHarness.month(10, "2026-11"); found {
		t.Fatal("empty board created a month record")
	}
}

func TestDeerBoardUsesTheSharedMonthRecord(t *testing.T) {
	querier := &deerFakeQuerier{members: []sdk.GroupMemberInfo{{UserID: 20, Card: "名片20"}}}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)
	// The member accumulates in another group and in private; the current
	// group's board must still read that same account-wide month record instead
	// of requiring a 鹿 command in this group.
	harness.send(deerPrivateEvent(10, 20, "鹿"))
	harness.send(deerPrivateEvent(10, 20, "鹿"))
	harness.send(deerGroupEvent(10, 101, 20, "鹿"))
	harness.send(deerGroupEvent(10, 100, 20, "鹿榜"))
	rows := deerBoardRows(harness.renderer.last().HTML)
	if len(rows) != 1 || rows[0].Name != "名片20" || rows[0].Total != "3" {
		t.Fatalf("shared-record board rows = %+v", rows)
	}
}

func TestDeerBoardDoesNotMutateState(t *testing.T) {
	querier := &deerFakeQuerier{members: []sdk.GroupMemberInfo{{UserID: 20, Card: "名片20"}}}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)
	const raw = `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":3}}}}`
	harness.seedMonth(10, "2026-11", raw)
	harness.send(deerGroupEvent(10, 100, 20, "鹿榜"))
	after, found := harness.rawMonth(10, "2026-11")
	if !found || string(after) != raw {
		t.Fatalf("board mutated storage: found=%v raw=%s", found, after)
	}

	harness.send(deerGroupEvent(10, 100, 20, "看鹿"))
	after, found = harness.rawMonth(10, "2026-11")
	if !found || string(after) != raw {
		t.Fatalf("view mutated storage: found=%v raw=%s", found, after)
	}
}

func TestDeerViewAtTargetDoesNotMutateState(t *testing.T) {
	querier := &deerFakeQuerier{members: []sdk.GroupMemberInfo{{UserID: 21, Card: "名片21"}}}
	harness := newDeerHarness(t, nil, nil, querier, nil, nil)
	const raw = `{"version":1,"month":"2026-11","users":{"21":{"days":{"1":2}}}}`
	harness.seedMonth(10, "2026-11", raw)
	harness.send(deerGroupEvent(10, 100, 20, "看鹿", 21))
	after, found := harness.rawMonth(10, "2026-11")
	if !found || string(after) != raw {
		t.Fatalf("target view mutated storage: found=%v raw=%s", found, after)
	}
}
