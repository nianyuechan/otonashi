package pluginkit

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestCommandTextNilAndMixedSegments(t *testing.T) {
	if got := CommandText(nil); got != "" {
		t.Fatalf("CommandText(nil) = %q, want empty", got)
	}
	if got := CommandText(&sdk.Event{}); got != "" {
		t.Fatalf("CommandText(empty event) = %q, want empty", got)
	}
	at := func(id string) sdk.Segment {
		return sdk.Segment{Type: "at", Data: map[string]any{"qq": id}}
	}
	event := &sdk.Event{Message: []sdk.Segment{
		at("10001"),
		sdk.Text("  #五"),
		at("10002"),
		{Type: "image", Data: map[string]any{"file": "https://example.invalid/x.png"}},
		sdk.Text("子棋 H8  "),
		{Type: "text", Data: map[string]any{"text": 42}},
	}}
	if got := CommandText(event); got != "#五子棋 H8" {
		t.Fatalf("CommandText(mixed) = %q, want %q", got, "#五子棋 H8")
	}
	// A leading mention must not leak CQ-like text from segment data.
	mention := &sdk.Event{Message: []sdk.Segment{at("[CQ:at,qq=1]")}}
	if got := CommandText(mention); got != "" {
		t.Fatalf("CommandText(mention only) = %q, want empty", got)
	}
}

func TestReplyTextNilContextIsSafe(t *testing.T) {
	result, err := ReplyText(context.Background(), nil, "hello")
	if err == nil || !strings.Contains(err.Error(), "nil context") {
		t.Fatalf("ReplyText(nil) error = %v, want nil context error", err)
	}
	if result != sdk.Stop {
		t.Fatalf("ReplyText(nil) result = %v, want sdk.Stop", result)
	}
}

type commandTestSender struct {
	sent []sdk.Outgoing
	err  error
}

func (s *commandTestSender) SendMessage(_ context.Context, m sdk.Outgoing) (sdk.SendResult, error) {
	s.sent = append(s.sent, m)
	return sdk.SendResult{MessageID: 1}, s.err
}

func (*commandTestSender) DeleteMessage(context.Context, int64) error { return nil }

func TestReplyTextSendsSingleTextSegment(t *testing.T) {
	sender := &commandTestSender{}
	c := &sdk.Context{
		Sender: sender,
		Event: &sdk.Event{
			MessageType: "group", GroupID: 7, UserID: 8,
			Message: []sdk.Segment{sdk.Text("#文字工具")},
		},
		Runtime: sdk.RuntimeContext{AccountID: 9},
	}
	result, err := ReplyText(context.Background(), c, "reply text")
	if err != nil || result != sdk.Stop {
		t.Fatalf("ReplyText() = %v, %v; want Stop, nil", result, err)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("sent messages = %d, want 1", len(sender.sent))
	}
	out := sender.sent[0]
	if out.MessageType != "group" || out.GroupID != 7 || out.AccountID != 9 || len(out.Message) != 1 {
		t.Fatalf("outgoing = %+v", out)
	}
	if out.Message[0].Type != "text" || out.Message[0].Data["text"] != "reply text" {
		t.Fatalf("segment = %+v", out.Message[0])
	}

	sender.err = errors.New("send failed")
	result, err = ReplyText(context.Background(), c, "again")
	if err == nil || result != sdk.Stop {
		t.Fatalf("ReplyText() on send error = %v, %v; want Stop and error", result, err)
	}
}
