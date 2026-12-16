package onebotv11

import (
	"encoding/json"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestDecodeEventCategories(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{name: "message", input: `{"time":1,"self_id":9000,"post_type":"message","message_type":"group","sub_type":"normal","message_id":12,"user_id":1001,"group_id":2001,"message":[{"type":"text","data":{"text":"hello"}},{"type":"future_segment","data":{"new_field":42}}],"sender":{"user_id":1001,"nickname":"tester"},"unknown_field":"ignored"}`},
		{name: "notice", input: `{"post_type":"notice","notice_type":"notify","sub_type":"poke","self_id":9000,"user_id":1001,"target_id":9010,"operator_id":1002,"group_id":2001}`},
		{name: "request", input: `{"post_type":"request","request_type":"friend","user_id":1001,"flag":"friend-flag","comment":"synthetic request"}`},
		{name: "heartbeat", input: `{"post_type":"meta_event","meta_event_type":"heartbeat","self_id":9000,"interval":5000,"status":{"online":true,"good":true}}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			evt, err := DecodeEvent([]byte(tt.input))
			if err != nil {
				t.Fatalf("DecodeEvent() error = %v", err)
			}
			switch tt.name {
			case "message":
				if evt.MessageType != "group" || evt.GroupID != 2001 || evt.Sender.Nickname != "tester" {
					t.Fatalf("unexpected message event: %+v", evt)
				}
				if len(evt.Message) != 2 || evt.Message[1].Type != "future_segment" || evt.Message[1].Data["new_field"] != json.Number("42") {
					t.Fatalf("array segments were not preserved: %+v", evt.Message)
				}
			case "notice":
				if evt.NoticeType != "notify" || evt.SubType != "poke" || evt.TargetID != 9010 || evt.OperatorID != 1002 {
					t.Fatalf("unexpected notice event: %+v", evt)
				}
			case "request":
				if evt.RequestType != "friend" || evt.Flag != "friend-flag" || evt.Comment != "synthetic request" {
					t.Fatalf("unexpected request event: %+v", evt)
				}
			case "heartbeat":
				if evt.MetaEventType != "heartbeat" || evt.Interval != 5000 || evt.Status["online"] != true {
					t.Fatalf("unexpected heartbeat event: %+v", evt)
				}
			}
		})
	}
}

func TestDecodeEventAcceptsStringMessageAsText(t *testing.T) {
	evt, err := DecodeEvent([]byte(`{"post_type":"message","message_type":"private","user_id":1001,"message":"string-form"}`))
	if err != nil {
		t.Fatalf("DecodeEvent() rejected string message: %v", err)
	}
	if len(evt.Message) != 1 || evt.Message[0].Type != "text" {
		t.Fatalf("string message segments = %#v", evt.Message)
	}
	if text, _ := evt.Message[0].Data["text"].(string); text != "string-form" {
		t.Fatalf("string message text = %q", text)
	}
}

func TestDecodeEventDecodesCQJSONCard(t *testing.T) {
	payload := `{"app":"com.tencent.structmsg","meta":{"news":{"jumpUrl":"https:\/\/www.bilibili.com\/video\/BV1xx411c7mD","tags":["游戏"]}}}`
	frame := map[string]any{
		"post_type": "message", "message_type": "group", "group_id": 2001,
		"user_id": 1001, "self_id": 9000,
		"message": "看这个 [CQ:json,data=" + payload + "]",
	}
	raw, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	evt, err := DecodeEvent(raw)
	if err != nil {
		t.Fatalf("DecodeEvent() rejected CQ json message: %v", err)
	}
	if len(evt.Message) != 2 {
		t.Fatalf("CQ segments = %#v", evt.Message)
	}
	if evt.Message[0].Type != "text" {
		t.Fatalf("CQ text segment = %#v", evt.Message[0])
	}
	if evt.Message[1].Type != "json" {
		t.Fatalf("CQ json segment = %#v", evt.Message[1])
	}
	data, _ := evt.Message[1].Data["data"].(string)
	if data != payload {
		t.Fatalf("CQ json payload was altered:\n got %q\nwant %q", data, payload)
	}
}

func TestDecodeEventPreservesArrayJSONSegmentPayload(t *testing.T) {
	payload := `{"app":"com.tencent.miniapp_01","meta":{"detail_1":{"qqdocurl":"https:\/\/b23.tv\/abc123"}}}`
	frame := map[string]any{
		"post_type": "message", "message_type": "group", "group_id": 2001,
		"user_id": 1001, "self_id": 9000,
		"message": []any{map[string]any{"type": "json", "data": map[string]any{"data": payload}}},
	}
	raw, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	evt, err := DecodeEvent(raw)
	if err != nil {
		t.Fatalf("DecodeEvent() error = %v", err)
	}
	if len(evt.Message) != 1 || evt.Message[0].Type != "json" {
		t.Fatalf("array json segments = %#v", evt.Message)
	}
	data, _ := evt.Message[0].Data["data"].(string)
	if data != payload {
		t.Fatalf("array json payload was altered:\n got %q\nwant %q", data, payload)
	}
}

func TestDecodeEventRejectsEmptyArrayMessage(t *testing.T) {
	for _, raw := range []string{
		`{"post_type":"message","message_type":"private","user_id":1001,"message":null}`,
		`{"post_type":"message","message_type":"private","user_id":1001,"message":[]}`,
	} {
		if _, err := DecodeEvent([]byte(raw)); err == nil {
			t.Fatalf("DecodeEvent() accepted empty message payload %q", raw)
		}
	}
}

func TestDecodeEventRequiresPostType(t *testing.T) {
	if _, err := DecodeEvent([]byte(`{"self_id":9000}`)); err == nil {
		t.Fatal("DecodeEvent() accepted event without post_type")
	}
}

// TestDecodeEventPreservesExactSegmentNumbers checks the inbound boundary:
// a numeric segment field keeps its decimal literal as json.Number so a
// near-integer cannot be rounded to a valid member id before validation.
func TestDecodeEventPreservesExactSegmentNumbers(t *testing.T) {
	raw := `{"post_type":"message","message_type":"group","group_id":20001,"user_id":10001,` +
		`"message":[{"type":"at","data":{"qq":23.0000000000000001}},{"type":"reply","data":{"id":1e2}}],` +
		`"sender":{"user_id":10001}}`
	evt, err := DecodeEvent([]byte(raw))
	if err != nil {
		t.Fatalf("DecodeEvent() error = %v", err)
	}
	value, ok := evt.Message[0].Data["qq"].(json.Number)
	if !ok || string(value) != "23.0000000000000001" {
		t.Fatalf("at qq = %#v, want exact json.Number", evt.Message[0].Data["qq"])
	}
	if id, ok := sdk.ReplyTargetID(&sdk.Event{Message: sdkSegments(evt)}); !ok || id != 100 {
		t.Fatalf("reply id = %d,%v, want 100,true", id, ok)
	}
}

func TestDecodeEventSnowLumaSignedReplyID(t *testing.T) {
	// 脱敏自 SnowLuma 实机证据：事件与回执均可出现有符号负数 ID；账号字段改为合成值。
	raw := `{"post_type":"message","message_type":"group","self_id":9000,"message_id":-1955666391,"user_id":10001,"group_id":20001,"message":[{"type":"reply","data":{"id":"-1086832118"}},{"type":"text","data":{"text":" #查看原图"}}]}`
	evt, err := DecodeEvent([]byte(raw))
	if err != nil {
		t.Fatalf("DecodeEvent() error = %v", err)
	}
	publicEvent := &sdk.Event{Message: sdkSegments(evt)}
	if id, ok := sdk.ReplyTargetMessageID(publicEvent); !ok || id != -1086832118 {
		t.Fatalf("signed reply id = %d,%v, want -1086832118,true", id, ok)
	}
	if _, ok := sdk.ReplyTargetID(publicEvent); ok {
		t.Fatal("positive-only recall helper accepted a negative reply id")
	}
}

func sdkSegments(evt *event.Event) []sdk.Segment {
	segments := make([]sdk.Segment, len(evt.Message))
	for index, segment := range evt.Message {
		segments[index] = sdk.Segment{Type: segment.Type, Data: segment.Data}
	}
	return segments
}

// TestDecodeEventSenderFields 验证 sender.user_id/role 等字段真实解码。此前
// event.Sender 缺少 json 标签，这些字段永远是零值（2026-11-15 Z2 采证）。
func TestDecodeEventSenderFields(t *testing.T) {
	raw := `{"post_type":"message","message_type":"group","group_id":20001,` +
		`"message":[{"type":"text","data":{"text":"bench 1"}}],` +
		`"sender":{"user_id":15885,"nickname":"bench-user","card":"bench-card","sex":"male","age":18,"role":"owner"}}`
	evt, err := DecodeEvent([]byte(raw))
	if err != nil {
		t.Fatalf("DecodeEvent() error = %v", err)
	}
	if evt.Sender.UserID != 15885 {
		t.Fatalf("Sender.UserID = %d, want 15885（无 json 标签时恒为 0）", evt.Sender.UserID)
	}
	if evt.Sender.Role != "owner" || evt.Sender.Nickname != "bench-user" || evt.Sender.Card != "bench-card" || evt.Sender.Age != 18 || evt.Sender.Sex != "male" {
		t.Fatalf("sender fields not decoded: %+v", evt.Sender)
	}
}
