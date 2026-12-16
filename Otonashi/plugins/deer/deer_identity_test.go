package deer

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// deerIdentityQuerier is a minimal custom Querier whose responses can be wrong
// on purpose. It proves the plugin validates identity itself instead of
// trusting any nil error from the adapter.
type deerIdentityQuerier struct {
	record    sdk.MessageRecord
	recordErr error
	member    sdk.GroupMemberInfo
	memberErr error
}

func (q deerIdentityQuerier) GetLoginInfo(context.Context) (sdk.LoginInfo, error) {
	return sdk.LoginInfo{UserID: 10}, nil
}

func (q deerIdentityQuerier) GetMessage(context.Context, int64) (sdk.MessageRecord, error) {
	return q.record, q.recordErr
}

func (q deerIdentityQuerier) GetGroupMemberInfo(context.Context, int64, int64) (sdk.GroupMemberInfo, error) {
	return q.member, q.memberErr
}

func deerReplyContext(evt *sdk.Event, querier sdk.Querier) *sdk.Context {
	ctx, _, _ := deerUnitContext(deerTestStore{}, evt)
	ctx.Query = querier
	return ctx
}

func TestDeerReplyTargetAcceptsNegativeMessageID(t *testing.T) {
	p := New(Options{}).(*deerPlugin)
	evt := &sdk.Event{
		MessageType: "group", GroupID: 100, UserID: 20,
		Message: []sdk.Segment{sdk.Text("添加鹿友"), sdk.Reply(-501)},
	}
	ctx := deerReplyContext(evt, deerIdentityQuerier{record: sdk.MessageRecord{
		MessageID: -501, MessageType: "group", UserID: 30, GroupID: 100,
		Sender: sdk.SenderInfo{UserID: 30, Nickname: "synthetic"},
	}})
	target, refusal := p.resolveCommandTarget(context.Background(), ctx, "")
	if refusal != "" || target.UserID != 30 || target.Source != "reply" {
		t.Fatalf("negative reply target = %+v, %q", target, refusal)
	}
}

func TestDeerReplyTargetUnknownGroupScope(t *testing.T) {
	p := New(Options{}).(*deerPlugin)
	evt := &sdk.Event{
		MessageType: "group", GroupID: 100, UserID: 20,
		Message: []sdk.Segment{sdk.Text("添加鹿友"), sdk.Reply(501)},
	}
	// OneBot v11 standard get_msg need not include group_id. An unknown
	// original scope must not be reported as a different group.
	ctx := deerReplyContext(evt, deerIdentityQuerier{record: sdk.MessageRecord{
		MessageID: 501, MessageType: "group", UserID: 30,
		Sender: sdk.SenderInfo{UserID: 30, Nickname: "synthetic"},
	}})
	target, refusal := p.resolveCommandTarget(context.Background(), ctx, "")
	if refusal != "" || target.UserID != 30 || target.Source != "reply" {
		t.Fatalf("unknown group scope = %+v, %q", target, refusal)
	}

	// A known different group is still a hard refusal.
	ctx.Query = deerIdentityQuerier{record: sdk.MessageRecord{
		MessageID: 501, MessageType: "group", UserID: 30, GroupID: 200,
		Sender: sdk.SenderInfo{UserID: 30},
	}}
	if _, refusal := p.resolveCommandTarget(context.Background(), ctx, ""); refusal == "" {
		t.Fatalf("explicit other group accepted")
	}
}

func TestDeerReplyTargetRejectsScopeContradictions(t *testing.T) {
	p := New(Options{}).(*deerPlugin)
	groupEvent := &sdk.Event{
		MessageType: "group", GroupID: 100, UserID: 20,
		Message: []sdk.Segment{sdk.Text("添加鹿友"), sdk.Reply(501)},
	}
	privateEvent := &sdk.Event{
		MessageType: "private", UserID: 20,
		Message: []sdk.Segment{sdk.Text("添加鹿友"), sdk.Reply(501)},
	}
	cases := []struct {
		name       string
		evt        *sdk.Event
		record     sdk.MessageRecord
		wantDetail string
	}{
		{
			name:       "group scope but private type",
			evt:        groupEvent,
			record:     sdk.MessageRecord{MessageID: 501, MessageType: "private", UserID: 30},
			wantDetail: "不属于本群",
		},
		{
			name:       "private scope but group type",
			evt:        privateEvent,
			record:     sdk.MessageRecord{MessageID: 501, MessageType: "group", UserID: 30},
			wantDetail: "不是私聊消息",
		},
		{
			name:       "private scope with group id",
			evt:        privateEvent,
			record:     sdk.MessageRecord{MessageID: 501, MessageType: "private", UserID: 30, GroupID: 100},
			wantDetail: "属于群聊",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			ctx := deerReplyContext(test.evt, deerIdentityQuerier{record: test.record})
			if _, refusal := p.resolveCommandTarget(context.Background(), ctx, ""); refusal == "" || !strings.Contains(refusal, test.wantDetail) {
				t.Fatalf("refusal = %q, want %q", refusal, test.wantDetail)
			}
		})
	}
}

func TestDeerReplyTargetRejectsWrongRecordIdentity(t *testing.T) {
	p := New(Options{}).(*deerPlugin)
	evt := &sdk.Event{
		MessageType: "group", GroupID: 100, UserID: 20,
		Message: []sdk.Segment{sdk.Text("添加鹿友"), sdk.Reply(501)},
	}
	cases := []struct {
		name    string
		record  sdk.MessageRecord
		wantSub string
	}{
		{"mismatched message id", sdk.MessageRecord{MessageID: 502, UserID: 30}, "不一致"},
		{"conflicting senders", sdk.MessageRecord{MessageID: 501, UserID: 30, Sender: sdk.SenderInfo{UserID: 31}}, "身份信息不一致"},
		{"missing sender", sdk.MessageRecord{MessageID: 501}, "缺少有效的发送者"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			ctx := deerReplyContext(evt, deerIdentityQuerier{record: test.record})
			if _, refusal := p.resolveCommandTarget(context.Background(), ctx, ""); refusal == "" || !strings.Contains(refusal, test.wantSub) {
				t.Fatalf("refusal = %q, want substring %q", refusal, test.wantSub)
			}
		})
	}
}

func TestDeerHelpUsesSenderOnlyReplyAndConfirmsMembership(t *testing.T) {
	p := New(Options{}).(*deerPlugin)
	evt := &sdk.Event{
		MessageType: "group", GroupID: 100, UserID: 20,
		Message: []sdk.Segment{sdk.Text("帮鹿"), sdk.Reply(502)},
	}
	ctx := deerReplyContext(evt, deerIdentityQuerier{
		record: sdk.MessageRecord{
			MessageID: 502, MessageType: "group", UserID: 30,
			Sender: sdk.SenderInfo{UserID: 30, Nickname: "synthetic"},
		},
		member: sdk.GroupMemberInfo{GroupID: 100, UserID: 30, Card: "名片30"},
	})
	target, refusal := p.resolveHelpTarget(context.Background(), ctx, "")
	if refusal != "" || target.UserID != 30 || target.Name != "名片30" {
		t.Fatalf("help target = %+v, %q", target, refusal)
	}
}

func TestDeerMemberConfirmationRejectsInvalidIdentity(t *testing.T) {
	cases := []struct {
		name   string
		member sdk.GroupMemberInfo
		err    error
	}{
		{"empty", sdk.GroupMemberInfo{}, nil},
		{"wrong user", sdk.GroupMemberInfo{GroupID: 100, UserID: 99}, nil},
		{"wrong group", sdk.GroupMemberInfo{GroupID: 101, UserID: 30}, nil},
		{"query failure", sdk.GroupMemberInfo{}, errors.New("backend down")},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			p := New(Options{}).(*deerPlugin)
			evt := &sdk.Event{MessageType: "group", GroupID: 100, UserID: 20}
			ctx, _, _ := deerUnitContext(deerTestStore{}, evt)
			ctx.Query = deerIdentityQuerier{member: test.member, memberErr: test.err}
			if target, refusal := p.resolveHelpTarget(context.Background(), ctx, "30"); refusal == "" {
				t.Fatalf("unconfirmed membership accepted: %+v", target)
			}
		})
	}

	p := New(Options{}).(*deerPlugin)
	evt := &sdk.Event{MessageType: "group", GroupID: 100, UserID: 20}
	ctx, _, _ := deerUnitContext(deerTestStore{}, evt)
	ctx.Query = deerIdentityQuerier{member: sdk.GroupMemberInfo{GroupID: 100, UserID: 30, Card: "名片30"}}
	target, refusal := p.resolveHelpTarget(context.Background(), ctx, "30")
	if refusal != "" || target.UserID != 30 || target.Name != "名片30" {
		t.Fatalf("valid membership = %+v, %q", target, refusal)
	}
}

func TestDeerDisplayNameRejectsWrongMemberIdentity(t *testing.T) {
	p := New(Options{}).(*deerPlugin)
	evt := &sdk.Event{MessageType: "group", GroupID: 100, UserID: 20}
	ctx, _, _ := deerUnitContext(deerTestStore{}, evt)
	ctx.Query = deerIdentityQuerier{member: sdk.GroupMemberInfo{GroupID: 100, UserID: 99, Card: "别人的名片"}}
	if name := p.deerTargetDisplayName(context.Background(), ctx, deerTarget{UserID: 30}); name != "30" {
		t.Fatalf("wrong member name used for display: %q", name)
	}
	ctx.Query = deerIdentityQuerier{member: sdk.GroupMemberInfo{GroupID: 100, UserID: 30, Card: "名片30"}}
	if name := p.deerTargetDisplayName(context.Background(), ctx, deerTarget{UserID: 30}); name != "名片30" {
		t.Fatalf("valid member name = %q", name)
	}
}

func TestDeerExactJSONNumberUsesLiteral(t *testing.T) {
	for _, raw := range []string{"23.0000000000000001", "22.9999999999999999", "2.30000000000000001e1"} {
		if id, ok := deerExactUserID(json.Number(raw)); ok {
			t.Fatalf("fractional json.Number %s rounded to user %d", raw, id)
		}
	}
	for _, test := range []struct {
		raw  string
		want int64
	}{
		{"23", 23},
		{"23.0", 23},
		{"1e2", 100},
		{"9223372036854775807", 9223372036854775807},
	} {
		if id, ok := deerExactUserID(json.Number(test.raw)); !ok || id != test.want {
			t.Fatalf("json.Number(%s) = %d,%v, want %d,true", test.raw, id, ok, test.want)
		}
	}
	for _, raw := range []string{"23.5", "9223372036854775808", "1e19", "0", "-1",
		"1e--2", "1e+-2", "1.", "01", "+1", "1e", ".5"} {
		if id, ok := deerExactUserID(json.Number(raw)); ok {
			t.Fatalf("invalid json.Number %s accepted as %d", raw, id)
		}
	}
}
