package sdk

import (
	"context"
	"encoding/json"
	"testing"
)

func TestReplyInfersTargetForNoticeEvents(t *testing.T) {
	for _, test := range []struct {
		name            string
		event           *Event
		wantType        string
		wantUserID      int64
		wantGroupID     int64
		wantDescription string
	}{
		{
			name:        "group notice pokes the bot",
			event:       &Event{PostType: "notice", NoticeType: "notify", SubType: "poke", SelfID: 10, UserID: 20, GroupID: 30, TargetID: 10},
			wantType:    "group",
			wantGroupID: 30,
		}, {
			name:       "private notice pokes the bot",
			event:      &Event{PostType: "notice", NoticeType: "notify", SubType: "poke", SelfID: 10, UserID: 20, TargetID: 10},
			wantType:   "private",
			wantUserID: 20,
		}, {
			name:            "notice without any target identifiers",
			event:           &Event{PostType: "notice", NoticeType: "notify"},
			wantDescription: "requires a private or group message",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			sender := &captureSender{}
			c := &Context{Event: test.event, Sender: sender}
			result, err := c.Reply(context.Background(), Segment{Type: "text", Data: map[string]any{"text": "reply"}})
			if test.wantDescription != "" {
				if err == nil {
					t.Fatal("Reply accepted an event without a reply target")
				}
				return
			}
			if err != nil || result.MessageID != 42 {
				t.Fatalf("Reply = %+v, %v", result, err)
			}
			if sender.message.MessageType != test.wantType || sender.message.UserID != test.wantUserID || sender.message.GroupID != test.wantGroupID {
				t.Fatalf("reply target = %+v", sender.message)
			}
		})
	}
}

func TestReplyKeepsExplicitMessageTypeValidation(t *testing.T) {
	for _, evt := range []*Event{
		{MessageType: "private", UserID: 0, GroupID: 30},
		{MessageType: "group", UserID: 20, GroupID: 0},
		{MessageType: "guild", UserID: 20, GroupID: 30},
	} {
		if _, err := (&Context{Event: evt, Sender: &captureSender{}}).Reply(context.Background()); err == nil {
			t.Fatalf("Reply accepted invalid explicit target: %+v", evt)
		}
	}
}

func TestReplyTargetIDFormats(t *testing.T) {
	for _, test := range []struct {
		name     string
		segments []Segment
		want     int64
		ok       bool
	}{
		{name: "string id", segments: []Segment{{Type: "reply", Data: map[string]any{"id": "12345"}}}, want: 12345, ok: true},
		{name: "int64 id", segments: []Segment{{Type: "reply", Data: map[string]any{"id": int64(54321)}}}, want: 54321, ok: true},
		{name: "int id", segments: []Segment{{Type: "reply", Data: map[string]any{"id": 42}}}, want: 42, ok: true},
		{name: "float64 id", segments: []Segment{{Type: "reply", Data: map[string]any{"id": float64(9001)}}}, want: 9001, ok: true},
		{name: "json number id", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number("70001")}}}, want: 70001, ok: true},
		{name: "json number exponent", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number("1e2")}}}, want: 100, ok: true},
		{name: "json number capital exponent", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number("1E2")}}}, want: 100, ok: true},
		{name: "json number explicit plus exponent", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number("1e+2")}}}, want: 100, ok: true},
		{name: "json number trailing fraction zero", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number("23.0")}}}, want: 23, ok: true},
		{name: "json number max int64", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number("9223372036854775807")}}}, want: 9223372036854775807, ok: true},
		{name: "json number near integer below", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number("22.9999999999999999")}}}},
		{name: "json number near integer above", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number("23.0000000000000001")}}}},
		{name: "json number near integer exponent", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number("2.30000000000000001e1")}}}},
		{name: "json number exponent overflow", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number("1e19")}}}},
		{name: "json number integer overflow", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number("9223372036854775808")}}}},
		{name: "json number malformed exponent signs", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number("1e--2")}}}},
		{name: "json number mixed exponent signs", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number("1e+-2")}}}},
		{name: "json number trailing decimal point", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number("1.")}}}},
		{name: "json number leading zero", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number("01")}}}},
		{name: "json number leading plus", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number("+1")}}}},
		{name: "json number empty exponent", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number("1e")}}}},
		{name: "json number bare fraction", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number(".5")}}}},
		{name: "json number double decimal point", segments: []Segment{{Type: "reply", Data: map[string]any{"id": json.Number("1.2.3")}}}},
		{name: "trimmed string id", segments: []Segment{{Type: "reply", Data: map[string]any{"id": " 88 "}}}, want: 88, ok: true},
		{name: "first matching reply segment wins", segments: []Segment{
			{Type: "text", Data: map[string]any{"text": "look"}},
			{Type: "reply", Data: map[string]any{"id": "1"}},
			{Type: "reply", Data: map[string]any{"id": "2"}},
		}, want: 1, ok: true},
		{name: "no reply segment", segments: []Segment{{Type: "text", Data: map[string]any{"text": "hi"}}}},
		{name: "inline reply segment has no id", segments: []Segment{{Type: "reply", Data: map[string]any{"text": "hi"}}}},
		{name: "zero id", segments: []Segment{{Type: "reply", Data: map[string]any{"id": "0"}}}},
		{name: "negative id", segments: []Segment{{Type: "reply", Data: map[string]any{"id": int64(-1)}}}},
		{name: "fractional float", segments: []Segment{{Type: "reply", Data: map[string]any{"id": 1.5}}}},
		{name: "malformed string", segments: []Segment{{Type: "reply", Data: map[string]any{"id": "not-a-number"}}}},
		{name: "nil event", segments: nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			var evt *Event
			if test.segments != nil {
				evt = &Event{Message: test.segments}
			}
			id, ok := ReplyTargetID(evt)
			if id != test.want || ok != test.ok {
				t.Fatalf("ReplyTargetID() = %d, %v; want %d, %v", id, ok, test.want, test.ok)
			}
		})
	}
}

func TestReplyTargetMessageIDAcceptsSignedNonZeroIDs(t *testing.T) {
	for _, test := range []struct {
		name string
		data map[string]any
		want int64
		ok   bool
	}{
		{name: "positive", data: map[string]any{"id": "12345"}, want: 12345, ok: true},
		{name: "negative string", data: map[string]any{"id": "-1086832118"}, want: -1086832118, ok: true},
		{name: "negative number", data: map[string]any{"id": json.Number("-1955666391")}, want: -1955666391, ok: true},
		{name: "negative int64", data: map[string]any{"id": int64(-42)}, want: -42, ok: true},
		{name: "zero", data: map[string]any{"id": 0}},
		{name: "malformed", data: map[string]any{"id": "not-a-number"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			evt := &Event{Message: []Segment{{Type: "reply", Data: test.data}}}
			id, ok := ReplyTargetMessageID(evt)
			if id != test.want || ok != test.ok {
				t.Fatalf("ReplyTargetMessageID() = %d, %v; want %d, %v", id, ok, test.want, test.ok)
			}
		})
	}
}
