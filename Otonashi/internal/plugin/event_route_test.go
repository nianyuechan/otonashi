package plugin

import (
	"context"
	"io"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestJSONSegmentPayloadReachesSDKEvent(t *testing.T) {
	payload := `{"app":"com.tencent.miniapp_01","meta":{"detail_1":{"qqdocurl":"https:\/\/b23.tv\/abc123"}}}`
	evt := &event.Event{
		PostType: "message", MessageType: "group", SelfID: 9000, GroupID: 2001, UserID: 1001,
		Message: []message.Segment{{Type: "json", Data: map[string]any{"data": payload}}},
	}
	sdkEvent := toSDKEvent(evt)
	if len(sdkEvent.Message) != 1 || sdkEvent.Message[0].Type != "json" {
		t.Fatalf("SDK json segment = %#v", sdkEvent.Message)
	}
	data, _ := sdkEvent.Message[0].Data["data"].(string)
	if data != payload {
		t.Fatalf("SDK json payload was altered:\n got %q\nwant %q", data, payload)
	}
}

func TestManagerRoutesNonMessageEventsBySubKind(t *testing.T) {
	var calls []string
	manager := New(&fakeSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "router", Version: "1"},
		rules: func(router sdk.Router) error {
			for _, rule := range []struct {
				event string
				name  string
			}{
				{"", "any"},
				{"notice", "notice.any"},
				{"notice.group_increase", "notice.group_increase"},
				{"notice.notify", "notice.notify"},
				{"request.friend", "request.friend"},
				{"request.group", "request.group"},
				{"meta_event.heartbeat", "meta.heartbeat"},
				{"message", "message.any"},
			} {
				name := rule.name
				if err := router.Rule(sdk.Rule{ID: name, Event: rule.event}, func(context.Context, *sdk.Context) (sdk.Result, error) {
					calls = append(calls, name)
					return sdk.Next, nil
				}); err != nil {
					return err
				}
			}
			return nil
		},
	}
	if err := manager.Register(p); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)

	for _, evt := range []*event.Event{
		{PostType: "notice", NoticeType: "group_increase", SubType: "approve", SelfID: 9000, GroupID: 2001, UserID: 1001, TargetID: 1002, OperatorID: 1003},
		{PostType: "request", RequestType: "friend", SelfID: 9000, UserID: 1001, Flag: "flag-1", Comment: "please"},
		{PostType: "meta_event", MetaEventType: "heartbeat", SelfID: 9000},
		{PostType: "message", MessageType: "group", GroupID: 2001, Message: []message.Segment{message.Text("hello")}},
	} {
		if err := manager.HandleEvent(context.Background(), evt); err != nil {
			t.Fatal(err)
		}
	}

	want := []string{
		"any", "notice.any", "notice.group_increase",
		"any", "request.friend",
		"any", "meta.heartbeat",
		"any", "message.any",
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("routed calls = %v, want %v", calls, want)
	}
}

func TestDescriptorAndAcceptHonorNonMessageEvents(t *testing.T) {
	var calls []string
	manager := New(&fakeSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	noticeOnly := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "notice-only", Version: "1", Events: []string{"notice.group_increase"}},
		rules: func(router sdk.Router) error {
			if err := router.Accept(func(context.Context, *sdk.Context) (sdk.AcceptDecision, error) {
				calls = append(calls, "accept:notice")
				return sdk.AcceptNextPlugin, nil
			}); err != nil {
				return err
			}
			return router.Rule(sdk.Rule{ID: "increase", Event: "notice.group_increase"}, func(context.Context, *sdk.Context) (sdk.Result, error) {
				calls = append(calls, "rule:notice")
				return sdk.Stop, nil
			})
		},
	}
	messageOnly := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "message-only", Version: "1", Events: []string{"message"}},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "message", Event: "message"}, func(context.Context, *sdk.Context) (sdk.Result, error) {
				calls = append(calls, "rule:message")
				return sdk.Stop, nil
			})
		},
	}
	if err := manager.Register(noticeOnly); err != nil {
		t.Fatal(err)
	}
	if err := manager.Register(messageOnly); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)

	if err := manager.HandleEvent(context.Background(), &event.Event{PostType: "notice", NoticeType: "notify", SelfID: 9000}); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 0 {
		t.Fatalf("notice.notify unexpectedly routed: %v", calls)
	}
	if err := manager.HandleEvent(context.Background(), &event.Event{PostType: "notice", NoticeType: "group_increase", SelfID: 9000}); err != nil {
		t.Fatal(err)
	}
	if err := manager.HandleEvent(context.Background(), &event.Event{PostType: "message", MessageType: "group", Message: []message.Segment{message.Text("hi")}}); err != nil {
		t.Fatal(err)
	}
	want := []string{"accept:notice", "rule:notice", "rule:message"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}

func TestPatternRulesDoNotMatchNonMessageEvents(t *testing.T) {
	manager := New(&fakeSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	var generic, exact, patterned int
	var seen *sdk.Event
	p := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "patterns", Version: "1"},
		rules: func(router sdk.Router) error {
			rules := []struct {
				rule sdk.Rule
				run  func(context.Context, *sdk.Context) (sdk.Result, error)
			}{
				{sdk.Rule{ID: "patterned", Event: "notice", Pattern: `.*`}, func(context.Context, *sdk.Context) (sdk.Result, error) { patterned++; return sdk.Next, nil }},
				{sdk.Rule{ID: "generic", Event: "notice"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
					generic++
					seen = c.Event
					return sdk.Next, nil
				}},
				{sdk.Rule{ID: "exact", Event: "notice.group_increase"}, func(context.Context, *sdk.Context) (sdk.Result, error) { exact++; return sdk.Next, nil }},
				{sdk.Rule{ID: "request.pattern", Event: "request", Pattern: `^$`}, func(context.Context, *sdk.Context) (sdk.Result, error) { patterned++; return sdk.Next, nil }},
				{sdk.Rule{ID: "meta.pattern", Event: "meta_event", Pattern: `.*`}, func(context.Context, *sdk.Context) (sdk.Result, error) { patterned++; return sdk.Next, nil }},
			}
			for _, item := range rules {
				if err := router.Rule(item.rule, item.run); err != nil {
					return err
				}
			}
			return nil
		},
	}
	if err := manager.Register(p); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)

	if err := manager.HandleEvent(context.Background(), &event.Event{
		PostType: "notice", NoticeType: "group_increase", SubType: "approve",
		SelfID: 9000, GroupID: 2001, UserID: 1001, TargetID: 1002, OperatorID: 1003,
	}); err != nil {
		t.Fatal(err)
	}
	if patterned != 0 {
		t.Fatalf("patterned rules matched a textless notice %d times", patterned)
	}
	if generic != 1 || exact != 1 {
		t.Fatalf("notice rules = generic:%d exact:%d, want 1/1", generic, exact)
	}
	if seen == nil || seen.NoticeType != "group_increase" || seen.OperatorID != 1003 || seen.TargetID != 1002 || seen.GroupID != 2001 {
		t.Fatalf("notice fields not exposed to plugins: %+v", seen)
	}

	if err := manager.HandleEvent(context.Background(), &event.Event{
		PostType: "request", RequestType: "friend", SelfID: 9000, UserID: 1001, Flag: "flag-1", Comment: "please",
	}); err != nil {
		t.Fatal(err)
	}
	if patterned != 0 {
		t.Fatalf("patterned rules matched a textless request %d times", patterned)
	}
}

func TestSessionIsNotConsumedByNonMessageEvents(t *testing.T) {
	var calls []string
	manager := New(&fakeSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "conversation", Version: "1"},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "begin", Event: "message", Pattern: `^begin$`}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
				calls = append(calls, "begin")
				return sdk.Stop, c.Session.Set(time.Minute, func(context.Context, *sdk.Context) (sdk.Result, error) {
					calls = append(calls, "continuation")
					return sdk.Stop, nil
				})
			})
		},
	}
	if err := manager.Register(p); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)

	base := func(postType string) *event.Event {
		return &event.Event{PostType: postType, SelfID: 11, UserID: 22, GroupID: 33}
	}
	if err := manager.HandleEvent(context.Background(), &event.Event{
		PostType: "message", MessageType: "group", SelfID: 11, UserID: 22, GroupID: 33,
		Message: []message.Segment{message.Text("begin")},
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.HandleEvent(context.Background(), base("notice")); err != nil {
		t.Fatal(err)
	}
	if err := manager.HandleEvent(context.Background(), base("meta_event")); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 {
		t.Fatalf("non-message events consumed the session: %v", calls)
	}
	if err := manager.HandleEvent(context.Background(), &event.Event{
		PostType: "message", MessageType: "group", SelfID: 11, UserID: 22, GroupID: 33,
		Message: []message.Segment{message.Text("answer")},
	}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"begin", "continuation"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("session calls = %v, want %v", calls, want)
	}
}

func TestToSDKEventCopiesNonMessageFields(t *testing.T) {
	original := &event.Event{
		Time: 1, SelfID: 9000, PostType: "notice", NoticeType: "notify", SubType: "poke",
		TargetID: 9010, OperatorID: 1002, GroupID: 2001, UserID: 1001,
		Flag: "flag", Comment: "comment", Interval: 5000,
		Status: map[string]any{"nested": map[string]any{"online": true}, "tags": []any{"a"}},
		Message: []message.Segment{{Type: "text", Data: map[string]any{
			"text": "hello", "extra": map[string]any{"k": "v"},
		}}},
	}
	got := toSDKEvent(original)
	if got.NoticeType != "notify" || got.OperatorID != 1002 || got.TargetID != 9010 || got.Comment != "comment" || got.Flag != "flag" || got.Interval != 5000 {
		t.Fatalf("non-message fields not copied: %+v", got)
	}

	got.Status["nested"].(map[string]any)["online"] = false
	got.Message[0].Data["extra"].(map[string]any)["k"] = "changed"
	if original.Status["nested"].(map[string]any)["online"] != true {
		t.Fatal("plugin event shares nested Status with the internal event")
	}
	if original.Message[0].Data["extra"].(map[string]any)["k"] != "v" {
		t.Fatal("plugin event shares nested segment data with the internal event")
	}
}
