package sdk

import (
	"context"
	"reflect"
	"testing"
)

type optionalSender struct {
	message Outgoing
	poke    Poke
}

func (s *optionalSender) SendMessage(context.Context, Outgoing) (SendResult, error) {
	return SendResult{MessageID: 1}, nil
}
func (s *optionalSender) DeleteMessage(context.Context, int64) error { return nil }
func (s *optionalSender) SendForwardMessage(_ context.Context, outgoing Outgoing) (SendResult, error) {
	s.message = outgoing
	return SendResult{MessageID: 7}, nil
}
func (s *optionalSender) SendPoke(_ context.Context, poke Poke) error {
	s.poke = poke
	return nil
}

func TestForwardSegmentUsesLowercaseNodeWireFormat(t *testing.T) {
	nodes := []ForwardNode{
		{Name: "甲", UserID: 10001, Time: 1700000000, Content: []Segment{Text("第一行")}},
		{Name: "乙", UserID: 10002, Content: []Segment{Text("second"), Face(14)}},
	}
	segment := Forward(nodes...)
	if segment.Type != "forward" {
		t.Fatalf("type = %q", segment.Type)
	}
	content, ok := segment.Data["content"].([]map[string]any)
	if !ok || len(content) != 2 {
		t.Fatalf("content = %#v", segment.Data["content"])
	}
	first := content[0]
	if first["type"] != "node" {
		t.Fatalf("node type = %#v", first["type"])
	}
	data, _ := first["data"].(map[string]any)
	if data["name"] != "甲" || data["uin"] != "10001" || data["time"] != "1700000000" {
		t.Fatalf("node data = %#v", data)
	}
	body, ok := data["content"].([]map[string]any)
	if !ok || len(body) != 1 || body[0]["type"] != "text" {
		t.Fatalf("node content = %#v", data["content"])
	}
}

func TestContextSendForwardAndSendPokeUseOptionalSender(t *testing.T) {
	sender := &optionalSender{}
	c := &Context{
		Event:  &Event{MessageType: "group", SelfID: 10001, GroupID: 20001, UserID: 30001},
		Sender: sender, Runtime: RuntimeContext{AccountID: 10001},
	}
	nodes := []ForwardNode{{Name: "甲", UserID: 10001, Content: []Segment{Text("合并")}}}
	result, err := c.SendForward(context.Background(), nodes...)
	if err != nil || result.MessageID != 7 {
		t.Fatalf("SendForward = %+v, %v", result, err)
	}
	if sender.message.MessageType != "group" || sender.message.GroupID != 20001 ||
		sender.message.AccountID != 10001 || len(sender.message.Message) != 1 || sender.message.Message[0].Type != "forward" {
		t.Fatalf("forward outgoing = %+v", sender.message)
	}
	if err := c.SendPoke(context.Background(), 40001); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sender.poke, Poke{UserID: 40001, GroupID: 20001, AccountID: 10001}) {
		t.Fatalf("poke = %+v", sender.poke)
	}
}

func TestContextSendForwardAndPokeRejectUnsupportedSender(t *testing.T) {
	c := &Context{Event: &Event{MessageType: "private", UserID: 30001}, Sender: &captureSender{}}
	if _, err := c.SendForward(context.Background(), ForwardNode{Content: []Segment{Text("x")}}); err == nil {
		t.Fatal("SendForward accepted a sender without forward support")
	}
	if err := c.SendPoke(context.Background(), 30001); err == nil {
		t.Fatal("SendPoke accepted a sender without poke support")
	}
	if _, err := c.SendForward(context.Background()); err == nil {
		t.Fatal("SendForward accepted no nodes")
	}
}
