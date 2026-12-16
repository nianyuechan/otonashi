package yenai

// notices_test.go covers the phase-3 notice split and its routing: events about
// the bot itself, new friends and private pokes must reach the owners privately
// instead of the chat that produced them (ADR 0026 §3).

import (
	"context"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func noticeEvent3(selfID, groupID, userID int64, noticeType, subType string) *sdk.Event {
	return &sdk.Event{
		SelfID: selfID, PostType: "notice", NoticeType: noticeType, SubType: subType,
		GroupID: groupID, UserID: userID,
	}
}

func noticeContext3(event *sdk.Event, sender sdk.Sender, values map[string]any) *sdk.Context {
	c := newContext(event, &fakeSender{}, newFakeStore(), newFakeConfig(values))
	c.Sender = sender
	// The dispatcher always reports the same account in the event and the
	// runtime; keeping them in step is what makes "is this about the bot" work.
	c.Runtime.AccountID = event.SelfID
	c.Runtime.GroupID = event.GroupID
	c.Permissions.Masters = []int64{900}
	return c
}

// TestBotSelfNoticesGoToOwners proves a bot that was kicked, muted or promoted
// never reports that into the group that produced the event.
func TestBotSelfNoticesGoToOwners(t *testing.T) {
	plugin := &assistantPlugin{}
	cases := []struct {
		name     string
		event    *sdk.Event
		wantText string
		details  []string
	}{
		{
			name:     "kicked",
			event:    &sdk.Event{SelfID: 10, PostType: "notice", NoticeType: "group_decrease", SubType: "kick_me", GroupID: 200, UserID: 10, OperatorID: 999},
			wantText: "【椰奶】机器人被踢出群\n群：200\n操作者：999",
		},
		{
			name:     "left",
			event:    &sdk.Event{SelfID: 10, PostType: "notice", NoticeType: "group_decrease", SubType: "leave", GroupID: 200, UserID: 10},
			wantText: "【椰奶】机器人已退群\n群：200",
		},
		{
			name:     "muted",
			event:    &sdk.Event{SelfID: 10, PostType: "notice", NoticeType: "group_ban", SubType: "ban", GroupID: 200, UserID: 10, Duration: 600},
			wantText: "【椰奶】机器人被禁言\n群：200\n成员：10\n操作者：0\n时长：10m0s",
		},
		{
			name:     "promoted",
			event:    &sdk.Event{SelfID: 10, PostType: "notice", NoticeType: "group_admin", SubType: "set", GroupID: 200, UserID: 10},
			wantText: "【椰奶】机器人被设为管理员\n群：200",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sender := &fakeSender{}
			c := noticeContext3(tc.event, sender, map[string]any{"enabled": true})
			result, err := plugin.handleNotice(context.Background(), c)
			if err != nil || result != sdk.Stop {
				t.Fatalf("result = %v/%v, want Stop", result, err)
			}
			last := sender.last()
			if last.MessageType != "private" || last.UserID != 900 {
				t.Fatalf("routing = %s/%d, want private/900", last.MessageType, last.UserID)
			}
			if text := textOf(last); text != tc.wantText {
				t.Fatalf("text = %q, want %q", text, tc.wantText)
			}
			for _, out := range sender.outgoing {
				if out.GroupID == 200 {
					t.Fatal("a self notice was sent back into the group")
				}
			}
		})
	}
}

// TestMemberNoticesStayInTheirChat keeps the historical member texts and their
// existing in-group routing.
func TestMemberNoticesStayInTheirChat(t *testing.T) {
	plugin := &assistantPlugin{}
	sender := &fakeSender{}
	increase := &sdk.Event{SelfID: 10, PostType: "notice", NoticeType: "group_increase", GroupID: 200, UserID: 30, OperatorID: 31}
	c := noticeContext3(increase, sender, map[string]any{"enabled": true})
	if _, err := plugin.handleNotice(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if last := sender.last(); last.MessageType != "group" || last.GroupID != 200 {
		t.Fatalf("member increase routing = %s/%d", last.MessageType, last.GroupID)
	}
	if text := textOf(sender.last()); !strings.Contains(text, "成员进群") || !strings.Contains(text, "成员：30") {
		t.Fatalf("member increase text = %q", text)
	}

	sender = &fakeSender{}
	admin := &sdk.Event{SelfID: 10, PostType: "notice", NoticeType: "group_admin", SubType: "set", GroupID: 200, UserID: 30}
	c = noticeContext3(admin, sender, map[string]any{"enabled": true})
	if _, err := plugin.handleNotice(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if text := textOf(sender.last()); !strings.Contains(text, "成员被设为管理员") || !strings.Contains(text, "成员：30") {
		t.Fatalf("member admin text = %q", text)
	}
}

// TestFriendAddAndPrivatePokeGoToOwners covers the two new owner-only events.
func TestFriendAddAndPrivatePokeGoToOwners(t *testing.T) {
	plugin := &assistantPlugin{}
	sender := &fakeSender{}
	friend := &sdk.Event{SelfID: 10, PostType: "notice", NoticeType: "friend_add", UserID: 555, Sender: sdk.SenderInfo{UserID: 555, Nickname: "新朋友"}}
	c := noticeContext3(friend, sender, map[string]any{"enabled": true})
	result, err := plugin.handleNotice(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("friend_add result = %v/%v", result, err)
	}
	last := sender.last()
	if last.MessageType != "private" || last.UserID != 900 {
		t.Fatalf("friend_add routing = %s/%d", last.MessageType, last.UserID)
	}
	if text := textOf(last); !strings.Contains(text, "新增好友") || !strings.Contains(text, "555") || !strings.Contains(text, "新朋友") {
		t.Fatalf("friend_add text = %q", text)
	}
	for _, out := range sender.outgoing {
		if out.UserID == 555 {
			t.Fatal("the new friend received the bot's own bookkeeping")
		}
	}

	pokeSender := &fakeSender{}
	poke := &sdk.Event{SelfID: 10, PostType: "notice", NoticeType: "notify", SubType: "poke", UserID: 100, TargetID: 10}
	c = noticeContext3(poke, pokeSender, map[string]any{"enabled": true})
	result, err = plugin.handleNotice(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("private poke result = %v/%v", result, err)
	}
	if text := textOf(pokeSender.last()); !strings.Contains(text, "好友戳一戳") {
		t.Fatalf("poke text = %q", text)
	}

	groupPoke := &fakeSender{}
	groupEvent := &sdk.Event{SelfID: 10, PostType: "notice", NoticeType: "notify", SubType: "poke", GroupID: 200, UserID: 100, TargetID: 10}
	c = noticeContext3(groupEvent, groupPoke, map[string]any{"enabled": true})
	result, err = plugin.handleNotice(context.Background(), c)
	if err != nil || result != sdk.Next || len(groupPoke.outgoing) != 0 {
		t.Fatalf("group poke result = %v/%v sends=%d, want Next/0", result, err, len(groupPoke.outgoing))
	}
}

// TestOwnerRoutingHonoursNotifyGroup checks both halves of the routing rule: an
// explicit different group wins, the forbidden chat never does.
func TestOwnerRoutingHonoursNotifyGroup(t *testing.T) {
	plugin := &assistantPlugin{}
	kick := func() *sdk.Event {
		return &sdk.Event{SelfID: 10, PostType: "notice", NoticeType: "group_decrease", SubType: "kick_me", GroupID: 200, UserID: 10}
	}
	sender := &fakeSender{}
	c := noticeContext3(kick(), sender, map[string]any{"enabled": true, "notify_group": 500})
	if _, err := plugin.handleNotice(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if last := sender.last(); last.MessageType != "group" || last.GroupID != 500 {
		t.Fatalf("notify_group routing = %s/%d, want group/500", last.MessageType, last.GroupID)
	}

	sender = &fakeSender{}
	c = noticeContext3(kick(), sender, map[string]any{"enabled": true, "notify_group": 200})
	if _, err := plugin.handleNotice(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if last := sender.last(); last.MessageType != "private" || last.UserID != 900 {
		t.Fatalf("forbidden notify_group routing = %s/%d, want private/900", last.MessageType, last.UserID)
	}
}

// TestNoticeTogglesReturnNext pins the three new switches.
func TestNoticeTogglesReturnNext(t *testing.T) {
	plugin := &assistantPlugin{}
	cases := []struct {
		name   string
		event  *sdk.Event
		config map[string]any
	}{
		{"admin off", &sdk.Event{SelfID: 10, PostType: "notice", NoticeType: "group_admin", SubType: "set", GroupID: 200, UserID: 30}, map[string]any{"enabled": true, "on_admin_change": false}},
		{"friend off", &sdk.Event{SelfID: 10, PostType: "notice", NoticeType: "friend_add", UserID: 555}, map[string]any{"enabled": true, "on_friend_change": false}},
		{"poke off", &sdk.Event{SelfID: 10, PostType: "notice", NoticeType: "notify", SubType: "poke", UserID: 100, TargetID: 10}, map[string]any{"enabled": true, "on_private_poke": false}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sender := &fakeSender{}
			c := noticeContext3(tc.event, sender, tc.config)
			result, err := plugin.handleNotice(context.Background(), c)
			if err != nil || result != sdk.Next || len(sender.outgoing) != 0 {
				t.Fatalf("result = %v/%v sends=%d, want Next/0", result, err, len(sender.outgoing))
			}
		})
	}
}

// TestNoticeDeliveryFailureStaysNext keeps the trigger counter honest when no
// owner could be reached.
func TestNoticeDeliveryFailureStaysNext(t *testing.T) {
	plugin := &assistantPlugin{}
	event := &sdk.Event{SelfID: 10, PostType: "notice", NoticeType: "group_decrease", SubType: "kick_me", GroupID: 200, UserID: 10}
	c := newContext(event, &fakeSender{}, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	c.Sender = failingSender{}
	c.Permissions.Masters = []int64{900}
	result, err := plugin.handleNotice(context.Background(), c)
	if err != nil || result != sdk.Next {
		t.Fatalf("result = %v/%v, want Next", result, err)
	}
}
