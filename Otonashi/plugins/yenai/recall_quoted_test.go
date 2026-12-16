package yenai

// Tests for the graded quoted 撤回 rule and the injectable recall time zone.
// Every case is offline: the sender and querier are fakes, and no timer or
// goroutine is involved.

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// quotedRecallEvent builds a "#撤回" message quoting the given target.
func quotedRecallEvent(messageType string, groupID, userID, messageID, targetID int64) *sdk.Event {
	return &sdk.Event{
		PostType:    "message",
		MessageType: messageType,
		GroupID:     groupID,
		UserID:      userID,
		SelfID:      1,
		MessageID:   messageID,
		Time:        1765000000,
		Message: []sdk.Segment{
			{Type: "reply", Data: map[string]any{"id": strconv.FormatInt(targetID, 10)}},
			sdk.Text("#撤回"),
		},
		Sender: sdk.SenderInfo{UserID: userID},
	}
}

func TestRecallTimeUsesInjectedLocation(t *testing.T) {
	stamp := int64(1765000000)
	plugin := &assistantPlugin{options: AssistantOptions{Location: time.UTC}}
	if got, want := plugin.recallTime(stamp), time.Unix(stamp, 0).UTC().Format("01-02 15:04:05"); got != want {
		t.Fatalf("recallTime = %q, want %q", got, want)
	}
	// A zero-value plugin must stay safe and keep the historical local zone.
	local := (&assistantPlugin{}).recallTime(stamp)
	if want := time.Unix(stamp, 0).In(time.Local).Format("01-02 15:04:05"); local != want {
		t.Fatalf("zero-value recallTime = %q, want %q", local, want)
	}
}

func TestQuotedRecallRuleRegistered(t *testing.T) {
	router := &fakeRouter{}
	if err := NewAssistant().Register(router); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, rule := range router.rules {
		if rule.ID != quotedRecallRuleID {
			continue
		}
		found = true
		if rule.Event != "message" || rule.Pattern != `^#?撤回$` {
			t.Fatalf("quoted recall rule = %+v", rule)
		}
	}
	if !found {
		t.Fatalf("%s rule is missing", quotedRecallRuleID)
	}
}

func TestQuotedRecallConfigDefaultsAndSchema(t *testing.T) {
	cfg := loadAssistantConfig(newFakeConfig(nil))
	if !cfg.QuotedRecall || !cfg.QuotedRecallMemberBot {
		t.Fatalf("quoted recall switches must default on: %+v", cfg)
	}
	fields := map[string]sdk.ConfigField{}
	for _, field := range assistantSchema().Fields {
		fields[field.Key] = field
	}
	for _, key := range []string{"quoted_recall", "quoted_recall_member_bot"} {
		field, ok := fields[key]
		if !ok {
			t.Fatalf("missing schema field %q", key)
		}
		if field.Kind != sdk.ConfigFieldBool || field.Default != true {
			t.Fatalf("%s = %+v", key, field)
		}
	}
}

// TestQuotedRecallMasterYields proves the master path belongs to
// builtin.system.recall: even with a valid target and query backend, yenai
// deletes nothing and replies nothing.
func TestQuotedRecallMasterYields(t *testing.T) {
	sender := &fakeSender{}
	store := newFakeStore()
	event := quotedRecallEvent("group", 100, 20, 900, 223)
	c := newContext(event, sender, store, newFakeConfig(map[string]any{"enabled": true}))
	c.Permissions.IsMaster = true
	c.Query = &fakeQuerier{messages: map[int64]sdk.MessageRecord{
		223: {MessageID: 223, MessageType: "group", UserID: 1, GroupID: 100},
	}}
	result, err := (&assistantPlugin{}).handleQuotedRecall(context.Background(), c)
	if err != nil || result != sdk.Next {
		t.Fatalf("master path = %v, %v; want Next, nil", result, err)
	}
	if len(sender.deleted) != 0 || len(sender.outgoing) != 0 {
		t.Fatalf("master path acted: deleted=%v outgoing=%v", sender.deleted, sender.outgoing)
	}
}

// TestQuotedRecallSilentPaths covers every guard that must not act or reply.
func TestQuotedRecallSilentPaths(t *testing.T) {
	botRecord := sdk.MessageRecord{MessageID: 223, MessageType: "group", UserID: 1, GroupID: 100}
	cases := []struct {
		name   string
		config map[string]any
		build  func(sender *fakeSender, store *fakeStore) *sdk.Context
	}{
		{
			name:   "feature off",
			config: map[string]any{"enabled": true, "quoted_recall": false},
			build: func(sender *fakeSender, store *fakeStore) *sdk.Context {
				c := newContext(quotedRecallEvent("group", 100, 30, 900, 223), sender, store, nil)
				c.Config = newFakeConfig(map[string]any{"enabled": true, "quoted_recall": false})
				c.Query = &fakeQuerier{messages: map[int64]sdk.MessageRecord{223: botRecord}}
				return c
			},
		},
		{
			name: "no reply segment",
			build: func(sender *fakeSender, store *fakeStore) *sdk.Context {
				event := quotedRecallEvent("group", 100, 30, 901, 223)
				event.Message = []sdk.Segment{sdk.Text("#撤回")}
				c := newContext(event, sender, store, newFakeConfig(map[string]any{"enabled": true}))
				c.Query = &fakeQuerier{messages: map[int64]sdk.MessageRecord{223: botRecord}}
				return c
			},
		},
		{
			name: "query unavailable",
			build: func(sender *fakeSender, store *fakeStore) *sdk.Context {
				c := newContext(quotedRecallEvent("group", 100, 30, 902, 223), sender, store, newFakeConfig(map[string]any{"enabled": true}))
				c.Query = &fakeQuerier{messageErr: sdk.ErrQueryUnavailable}
				return c
			},
		},
		{
			name: "query error",
			build: func(sender *fakeSender, store *fakeStore) *sdk.Context {
				c := newContext(quotedRecallEvent("group", 100, 30, 903, 223), sender, store, newFakeConfig(map[string]any{"enabled": true}))
				c.Query = &fakeQuerier{messageErr: errors.New("get_msg failed")}
				return c
			},
		},
		{
			name: "cross group id",
			build: func(sender *fakeSender, store *fakeStore) *sdk.Context {
				c := newContext(quotedRecallEvent("group", 100, 30, 904, 225), sender, store, newFakeConfig(map[string]any{"enabled": true}))
				c.Query = &fakeQuerier{messages: map[int64]sdk.MessageRecord{
					225: {MessageID: 225, MessageType: "group", UserID: 1, GroupID: 200},
				}}
				return c
			},
		},
		{
			name: "private quoting a group message",
			build: func(sender *fakeSender, store *fakeStore) *sdk.Context {
				c := newContext(quotedRecallEvent("private", 0, 30, 905, 223), sender, store, newFakeConfig(map[string]any{"enabled": true}))
				c.Query = &fakeQuerier{messages: map[int64]sdk.MessageRecord{223: botRecord}}
				return c
			},
		},
		{
			name: "ordinary member quoting another member",
			build: func(sender *fakeSender, store *fakeStore) *sdk.Context {
				c := newContext(quotedRecallEvent("group", 100, 30, 906, 224), sender, store, newFakeConfig(map[string]any{"enabled": true}))
				c.Query = &fakeQuerier{messages: map[int64]sdk.MessageRecord{
					224: {MessageID: 224, MessageType: "group", UserID: 31, GroupID: 100},
				}}
				return c
			},
		},
		{
			name: "private quoting another member",
			build: func(sender *fakeSender, store *fakeStore) *sdk.Context {
				c := newContext(quotedRecallEvent("private", 0, 30, 907, 226), sender, store, newFakeConfig(map[string]any{"enabled": true}))
				c.Query = &fakeQuerier{messages: map[int64]sdk.MessageRecord{
					226: {MessageID: 226, MessageType: "private", UserID: 31},
				}}
				return c
			},
		},
		{
			name:   "member bot switch off",
			config: map[string]any{"enabled": true, "quoted_recall_member_bot": false},
			build: func(sender *fakeSender, store *fakeStore) *sdk.Context {
				c := newContext(quotedRecallEvent("group", 100, 30, 908, 223), sender, store, nil)
				c.Config = newFakeConfig(map[string]any{"enabled": true, "quoted_recall_member_bot": false})
				c.Query = &fakeQuerier{messages: map[int64]sdk.MessageRecord{223: botRecord}}
				return c
			},
		},
		{
			name: "unknown message type",
			build: func(sender *fakeSender, store *fakeStore) *sdk.Context {
				event := quotedRecallEvent("message_sent", 100, 30, 909, 223)
				c := newContext(event, sender, store, newFakeConfig(map[string]any{"enabled": true}))
				c.Query = &fakeQuerier{messages: map[int64]sdk.MessageRecord{223: botRecord}}
				return c
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sender := &fakeSender{}
			c := tc.build(sender, newFakeStore())
			result, err := (&assistantPlugin{}).handleQuotedRecall(context.Background(), c)
			if err != nil || result != sdk.Next {
				t.Fatalf("result = %v, %v; want Next, nil", result, err)
			}
			if len(sender.deleted) != 0 || len(sender.outgoing) != 0 {
				t.Fatalf("silent path acted: deleted=%v outgoing=%v", sender.deleted, sender.outgoing)
			}
		})
	}
}

func TestQuotedRecallMemberRecallsBotMessage(t *testing.T) {
	sender := &fakeSender{}
	event := quotedRecallEvent("group", 100, 30, 900, 223)
	c := newContext(event, sender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	c.Query = &fakeQuerier{messages: map[int64]sdk.MessageRecord{
		223: {MessageID: 223, MessageType: "group", UserID: 1, GroupID: 100},
	}}
	result, err := (&assistantPlugin{}).handleQuotedRecall(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result = %v, %v; want Stop, nil", result, err)
	}
	if len(sender.deleted) != 2 || sender.deleted[0] != 223 || sender.deleted[1] != 900 {
		t.Fatalf("deleted = %v, want target then command", sender.deleted)
	}
	if len(sender.outgoing) != 0 {
		t.Fatalf("successful recall replied: %+v", sender.outgoing)
	}
}

func TestQuotedRecallAdminRecallsOtherMessage(t *testing.T) {
	sender := &fakeSender{}
	event := quotedRecallEvent("group", 100, 40, 901, 224)
	c := newContext(event, sender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	c.Permissions.IsAdmin = true
	c.Query = &fakeQuerier{messages: map[int64]sdk.MessageRecord{
		224: {MessageID: 224, MessageType: "group", UserID: 31, GroupID: 100},
	}}
	result, err := (&assistantPlugin{}).handleQuotedRecall(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result = %v, %v; want Stop, nil", result, err)
	}
	if len(sender.deleted) != 2 || sender.deleted[0] != 224 || sender.deleted[1] != 901 {
		t.Fatalf("deleted = %v, want target then command", sender.deleted)
	}
}

func TestQuotedRecallPrivateBotMessage(t *testing.T) {
	sender := &fakeSender{}
	event := quotedRecallEvent("private", 0, 30, 902, 227)
	c := newContext(event, sender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	c.Query = &fakeQuerier{messages: map[int64]sdk.MessageRecord{
		227: {MessageID: 227, MessageType: "private", UserID: 1},
	}}
	result, err := (&assistantPlugin{}).handleQuotedRecall(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result = %v, %v; want Stop, nil", result, err)
	}
	if len(sender.deleted) != 1 || sender.deleted[0] != 227 {
		t.Fatalf("deleted = %v; a private chat must not delete the peer's command", sender.deleted)
	}
}

func TestQuotedRecallFailureRepliesFixedText(t *testing.T) {
	for _, tc := range []struct {
		name        string
		messageType string
		want        string
	}{
		{"group", "group", quotedRecallFailedGroup},
		{"private", "private", quotedRecallFailedPrivate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sender := &fakeSender{deleteFail: map[int64]error{223: errors.New("cannot delete")}}
			event := quotedRecallEvent(tc.messageType, 100, 30, 903, 223)
			if tc.messageType == "private" {
				event.GroupID = 0
			}
			c := newContext(event, sender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
			record := sdk.MessageRecord{MessageID: 223, MessageType: tc.messageType, UserID: 1}
			if tc.messageType == "group" {
				record.GroupID = 100
			}
			c.Query = &fakeQuerier{messages: map[int64]sdk.MessageRecord{223: record}}
			result, err := (&assistantPlugin{}).handleQuotedRecall(context.Background(), c)
			if err != nil || result != sdk.Stop {
				t.Fatalf("result = %v, %v; want Stop, nil", result, err)
			}
			if len(sender.outgoing) != 1 || textOf(sender.outgoing[0]) != tc.want {
				t.Fatalf("reply = %+v, want %q", sender.outgoing, tc.want)
			}
			if strings.Contains(textOf(sender.outgoing[0]), "223") {
				t.Fatal("failure reply echoed the message id")
			}
			if len(sender.deleted) != 0 {
				t.Fatalf("failed recall deleted something: %v", sender.deleted)
			}
		})
	}
}

func TestQuotedRecallCommandDeleteFailureIsTolerated(t *testing.T) {
	sender := &fakeSender{deleteFail: map[int64]error{900: errors.New("not admin")}}
	event := quotedRecallEvent("group", 100, 30, 900, 223)
	c := newContext(event, sender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	c.Query = &fakeQuerier{messages: map[int64]sdk.MessageRecord{
		223: {MessageID: 223, MessageType: "group", UserID: 1, GroupID: 100},
	}}
	result, err := (&assistantPlugin{}).handleQuotedRecall(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result = %v, %v; want Stop, nil", result, err)
	}
	if len(sender.deleted) != 1 || sender.deleted[0] != 223 {
		t.Fatalf("deleted = %v, want the target only", sender.deleted)
	}
}

// TestQuotedRecallWrapperGatesOnlyEvents proves the wrapper does not run the
// command arbiter (builtin.system.recall owns the same text) but still gates
// non-message events and zero accounts.
func TestQuotedRecallWrapperGatesOnlyEvents(t *testing.T) {
	plugin := &assistantPlugin{}
	called := 0
	handler := plugin.quotedRecallWrapper(func(context.Context, *sdk.Context) (sdk.Result, error) {
		called++
		return sdk.Stop, nil
	})
	for _, c := range []*sdk.Context{
		nil,
		{Event: &sdk.Event{PostType: "notice"}},
		{Event: &sdk.Event{PostType: "message", SelfID: 0}, Runtime: sdk.RuntimeContext{AccountID: 0}},
	} {
		result, err := handler(context.Background(), c)
		if err != nil || result != sdk.Next {
			t.Fatalf("gate = %v, %v; want Next, nil", result, err)
		}
	}
	if called != 0 {
		t.Fatalf("handler ran %d times behind the gate", called)
	}
	ok := &sdk.Context{Event: &sdk.Event{PostType: "message", SelfID: 1}, Runtime: sdk.RuntimeContext{AccountID: 1}}
	if _, err := handler(context.Background(), ok); err != nil || called != 1 {
		t.Fatalf("wrapper blocked a valid message event: called=%d err=%v", called, err)
	}
}
