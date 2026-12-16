package yenai

// Phase-1 regression tests: SnowLuma signed message ids, friend recalls without
// a group query, delivery observability, the IsOwner privilege fix, group
// notices built from user_id + duration, and alphanumeric Bika ids.

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// failingSender rejects every message, modelling a recipient that the protocol
// side refuses (for example a stranger who never added the bot).
type failingSender struct{}

func (failingSender) SendMessage(context.Context, sdk.Outgoing) (sdk.SendResult, error) {
	return sdk.SendResult{}, errors.New("send rejected")
}

func (failingSender) DeleteMessage(context.Context, int64) error {
	return errors.New("delete rejected")
}

// failTargetSender fails only for one recipient so partial delivery can be
// asserted.
type failTargetSender struct {
	inner    *fakeSender
	failUser int64
}

func (s failTargetSender) SendMessage(ctx context.Context, out sdk.Outgoing) (sdk.SendResult, error) {
	if out.UserID == s.failUser {
		return sdk.SendResult{}, errors.New("send rejected")
	}
	return s.inner.SendMessage(ctx, out)
}

func (s failTargetSender) DeleteMessage(ctx context.Context, id int64) error {
	return s.inner.DeleteMessage(ctx, id)
}

// newStatePluginForTest builds the zero-dependency state slice.
func newStatePluginForTest() *statePlugin { return &statePlugin{} }

// TestRecallStashAcceptsNegativeMessageID covers SnowLuma's signed hashes: the
// negative id is a valid KV key component even though it can never be deleted.
func TestRecallStashAcceptsNegativeMessageID(t *testing.T) {
	for _, messageType := range []string{"group", "private"} {
		t.Run(messageType, func(t *testing.T) {
			store := newFakeStore()
			event := textEvent("hello")
			event.MessageType = messageType
			event.MessageID = -1048576
			if messageType == "private" {
				event.GroupID = 0
			}
			config := map[string]any{"enabled": true, "recall_forward_group": true, "recall_forward_private": true, "recall_forward_masters": []int64{900}}
			c := newContext(event, &fakeSender{}, store, newFakeConfig(config))
			if result, err := (&assistantPlugin{}).handleRecallStash(context.Background(), c); err != nil || result != sdk.Next {
				t.Fatalf("stash = %v, %v; want Next, nil", result, err)
			}
			if _, err := store.Get(context.Background(), recallKey(1, -1048576)); err != nil {
				t.Fatalf("negative id was not stashed: %v", err)
			}
		})
	}
	// A missing id (0) is still rejected.
	store := newFakeStore()
	event := textEvent("hello")
	event.MessageID = 0
	c := newContext(event, &fakeSender{}, store, newFakeConfig(map[string]any{"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900}}))
	if _, err := (&assistantPlugin{}).handleRecallStash(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if len(store.data) != 0 {
		t.Fatalf("message id 0 wrote %d keys", len(store.data))
	}
}

// TestGroupRecallNegativeIDForwards proves the whole notice path works for a
// negative id: the stash is read and the recipient gets the notification.
func TestGroupRecallNegativeIDForwards(t *testing.T) {
	store := newFakeStore()
	seedRecall(t, store, 1, -1048576, []sdk.Segment{sdk.Text("secret")})
	sender := &fakeSender{}
	event := &sdk.Event{
		PostType: "notice", NoticeType: "group_recall", GroupID: 100, UserID: 30,
		OperatorID: 30, MessageID: -1048576, Time: 1765000000,
	}
	c := newContext(event, sender, store, newFakeConfig(map[string]any{
		"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900},
	}))
	result, err := (&assistantPlugin{}).handleNotice(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("negative id notice = %v, %v; want Stop, nil", result, err)
	}
	if countOutgoing(sender.outgoing, 900, "text") != 1 {
		t.Fatalf("negative id notice did not reach the master: %+v", sender.outgoing)
	}
}

// TestFriendRecallSkipsGroupMemberQuery proves a friend recall never calls
// get_group_member_info with groupID 0.
func TestFriendRecallSkipsGroupMemberQuery(t *testing.T) {
	store := newFakeStore()
	seedRecall(t, store, 1, 9, []sdk.Segment{sdk.Text("secret")})
	sender := &fakeSender{}
	querier := &fakeQuerier{}
	event := &sdk.Event{PostType: "notice", NoticeType: "friend_recall", UserID: 100, MessageID: 9, Time: 1765000000}
	c := newContext(event, sender, store, newFakeConfig(map[string]any{
		"enabled": true, "recall_forward_private": true, "recall_forward_masters": []int64{900},
	}))
	c.Query = querier
	if _, err := (&assistantPlugin{}).handleNotice(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if len(querier.memberCalls) != 0 {
		t.Fatalf("friend recall queried group members: %v", querier.memberCalls)
	}
}

// TestRecallDeliveryFailureIsObservable covers "no recipient received it": the
// rule must not report Stop, the error must be sanitized, and the log must not
// contain the excerpt.
func TestRecallDeliveryFailureIsObservable(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	store := newFakeStore()
	seedRecall(t, store, 1, 9, []sdk.Segment{sdk.Text("topsecret")})
	sender := &fakeSender{}
	event := &sdk.Event{PostType: "notice", NoticeType: "group_recall", GroupID: 100, UserID: 30, OperatorID: 30, MessageID: 9, Time: 1765000000}
	c := newContext(event, sender, store, newFakeConfig(map[string]any{
		"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900},
	}))
	c.Sender = failingSender{}
	result, err := (&assistantPlugin{}).handleNotice(context.Background(), c)
	if result != sdk.Next || err == nil {
		t.Fatalf("all-failed delivery = %v, %v; want Next with an error", result, err)
	}
	if errors.Is(err, sdk.ErrQueryUnavailable) || strings.Contains(err.Error(), "topsecret") {
		t.Fatalf("error leaked content: %v", err)
	}
	if strings.Contains(logs.String(), "topsecret") {
		t.Fatalf("log leaked the excerpt: %q", logs.String())
	}
}

// TestRecallDeliveryPartialSuccessContinues proves one failing recipient does
// not stop the remaining ones, and a single delivery still counts as a trigger.
func TestRecallDeliveryPartialSuccessContinues(t *testing.T) {
	store := newFakeStore()
	seedRecall(t, store, 1, 9, []sdk.Segment{sdk.Text("secret")})
	sender := &fakeSender{}
	event := &sdk.Event{PostType: "notice", NoticeType: "group_recall", GroupID: 100, UserID: 30, OperatorID: 30, MessageID: 9, Time: 1765000000}
	c := newContext(event, sender, store, newFakeConfig(map[string]any{
		"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{901, 900},
	}))
	c.Sender = failTargetSender{inner: sender, failUser: 901}
	result, err := (&assistantPlugin{}).handleNotice(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("partial delivery = %v, %v; want Stop, nil", result, err)
	}
	if err := collectDelivered(sender.outgoing, 900); err != nil {
		t.Fatalf("second recipient missed the notice: %v", err)
	}
}

func collectDelivered(outgoing []sdk.Outgoing, userID int64) error {
	for _, out := range outgoing {
		if out.UserID == userID {
			return nil
		}
	}
	return errors.New("no message for recipient")
}

// TestGroupOwnerIsNotMaster is the privilege regression: a QQ group owner (only
// IsOwner) must be refused by every master-gated entry point, with no side
// effects.
func TestGroupOwnerIsNotMaster(t *testing.T) {
	plugin := &assistantPlugin{}
	masterOnly := []struct {
		name string
		call func(context.Context, *sdk.Context) (sdk.Result, error)
		text string
	}{
		{"allow list", plugin.handleAllowList, "#椰奶名单"},
		{"allow add", plugin.handleAllowAdd, "#椰奶许可 群 200"},
		{"allow remove", plugin.handleAllowRemove, "#椰奶移除 群 200"},
		{"send group", plugin.handleSendGroup, "#椰奶发送群 200 文本"},
		{"send private", plugin.handleSendPrivate, "#椰奶发送好友 200 文本"},
		{"forward", plugin.handleForward, "#椰奶转发 群 200 文本"},
		{"poke", plugin.handlePoke, "#椰奶戳 200"},
		{"members", plugin.handleMembers, "#椰奶成员 200"},
		{"member info", plugin.handleMember, "#椰奶成员信息 200 300"},
	}
	for _, tc := range masterOnly {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeStore()
			sender := &fakeSender{}
			event := textEvent(tc.text)
			event.UserID = 30
			c := newContext(event, sender, store, newFakeConfig(map[string]any{"enabled": true}))
			c.Permissions = sdk.Permissions{IsOwner: true, IsAdmin: true}
			if _, err := tc.call(context.Background(), c); err != nil {
				t.Fatalf("call error = %v", err)
			}
			// Refusal is exactly one reply to the current chat: no second
			// message carrying the payload, no cross-chat send, no poke.
			if len(sender.outgoing) != 1 {
				t.Fatalf("refusal produced %d outgoing: %+v", len(sender.outgoing), sender.outgoing)
			}
			reply := textOf(sender.outgoing[0])
			if !strings.Contains(reply, "没有") && !strings.Contains(reply, "仅主人") {
				t.Fatalf("reply = %q, want a refusal", reply)
			}
			if out := sender.outgoing[0]; out.MessageType == "private" && out.UserID != 30 && out.UserID != 1 {
				t.Fatalf("group owner reached another user: %+v", out)
			}
			if len(store.data) != 0 {
				t.Fatalf("refusal wrote KV keys: %v", store.data)
			}
			if len(sender.pokes) != 0 || len(sender.deleted) != 0 {
				t.Fatalf("refusal acted: pokes=%v deleted=%v", sender.pokes, sender.deleted)
			}
		})
	}
}

// TestGroupOwnerCannotReadProState covers the state card gate as well.
func TestGroupOwnerCannotReadProState(t *testing.T) {
	sender := &fakeSender{}
	c := newContext(textEvent("#椰奶状态pro"), sender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	c.Permissions = sdk.Permissions{IsOwner: true}
	if _, err := newStatePluginForTest().handleState(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(textOf(sender.last()), "没有") {
		t.Fatalf("pro state reply = %q, want refusal", textOf(sender.last()))
	}
}

// TestGroupNoticeUsesUserIDAndDuration replaces the old target_id/status
// reading that produced 成员：0 and always reported a lift.
func TestGroupNoticeUsesUserIDAndDuration(t *testing.T) {
	for _, tc := range []struct {
		name  string
		event *sdk.Event
		want  []string
		avoid string
	}{
		{
			name:  "increase",
			event: &sdk.Event{PostType: "notice", NoticeType: "group_increase", GroupID: 100, UserID: 300, OperatorID: 100},
			want:  []string{"成员进群", "成员：300"},
		},
		{
			name:  "decrease kick",
			event: &sdk.Event{PostType: "notice", NoticeType: "group_decrease", SubType: "kick", GroupID: 100, UserID: 300, OperatorID: 100},
			want:  []string{"成员被移出", "成员：300"},
		},
		{
			name:  "ban with duration",
			event: &sdk.Event{PostType: "notice", NoticeType: "group_ban", SubType: "ban", GroupID: 100, UserID: 300, OperatorID: 100, Duration: 600},
			want:  []string{"成员被禁言", "成员：300", "时长：10m0s"},
		},
		{
			name:  "ban zero duration is not a lift",
			event: &sdk.Event{PostType: "notice", NoticeType: "group_ban", SubType: "ban", GroupID: 100, UserID: 300, OperatorID: 100},
			want:  []string{"成员被禁言"},
			avoid: "解除禁言",
		},
		{
			name:  "explicit lift",
			event: &sdk.Event{PostType: "notice", NoticeType: "group_ban", SubType: "lift_ban", GroupID: 100, UserID: 300, OperatorID: 100},
			want:  []string{"成员解除禁言"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sender := &fakeSender{}
			c := newContext(tc.event, sender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true, "notify_enabled": true}))
			if _, err := (&assistantPlugin{}).handleNotice(context.Background(), c); err != nil {
				t.Fatal(err)
			}
			reply := textOf(sender.last())
			for _, want := range tc.want {
				if !strings.Contains(reply, want) {
					t.Fatalf("notice = %q, want %q", reply, want)
				}
			}
			if tc.avoid != "" && strings.Contains(reply, tc.avoid) {
				t.Fatalf("notice = %q, must not contain %q", reply, tc.avoid)
			}
		})
	}
}

// TestBikaViewAcceptsAlphanumericID proves the rule accepts real Bika ids.
func TestBikaViewAcceptsAlphanumericID(t *testing.T) {
	for _, id := range []string{"65f0a1b2c3d4e5f6a7b8c9d0", "abc-DEF_9", "123"} {
		if !nsfwBikaView.MatchString("#椰奶bika看 " + id) {
			t.Fatalf("pattern rejected %q", id)
		}
		if !nsfwBikaView.MatchString("#椰奶bika看 " + id + " 2") {
			t.Fatalf("pattern rejected %q with page", id)
		}
	}
	if nsfwBikaView.MatchString("#椰奶bika看 0") == false {
		t.Fatal("pattern must still match 0 so the handler can reject it")
	}

	requests := 0
	plugin := newNSFWPlugin()
	plugin.HTTPClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		requests++
		return jsonResponse(`{"code":500,"msg":"boom"}`, 500), nil
	})}
	c := newContext(textEvent("#椰奶bika看 65f0a1b2c3d4e5f6a7b8c9d0"), &fakeSender{}, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	c.Permissions.IsMaster = true
	result, err := plugin.handleBikaView(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("bika view = %v, %v", result, err)
	}
	if requests == 0 {
		t.Fatal("alphanumeric id was rejected before the request")
	}
}
