package plugin

import (
	"context"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type routedTestSender struct {
	accountID int64
	forward   message.Outgoing
	poke      message.Poke
}

func (s *routedTestSender) SendMessage(context.Context, message.Outgoing) (message.Result, error) {
	return message.Result{MessageID: 1}, nil
}
func (s *routedTestSender) DeleteMessage(context.Context, int64) error { return nil }
func (s *routedTestSender) SendMessageForAccount(_ context.Context, accountID int64, _ message.Outgoing) (message.Result, error) {
	s.accountID = accountID
	return message.Result{MessageID: 2}, nil
}
func (s *routedTestSender) DeleteMessageForAccount(context.Context, int64, int64) error { return nil }
func (s *routedTestSender) SendForwardMessage(context.Context, message.Outgoing) (message.Result, error) {
	return message.Result{MessageID: 3}, nil
}
func (s *routedTestSender) SendForwardMessageForAccount(_ context.Context, accountID int64, outgoing message.Outgoing) (message.Result, error) {
	s.accountID = accountID
	s.forward = outgoing
	return message.Result{MessageID: 4}, nil
}
func (s *routedTestSender) SendPoke(context.Context, message.Poke) error { return nil }
func (s *routedTestSender) SendPokeForAccount(_ context.Context, accountID int64, poke message.Poke) error {
	s.accountID = accountID
	s.poke = poke
	return nil
}

func TestScopedSenderRoutesForwardAndPokeByAccount(t *testing.T) {
	router := &routedTestSender{}
	sender := scopedSender{
		sender: router, run: &pluginRun{ctx: context.Background()}, pluginID: "test.sender", accountID: 10001,
	}
	content := []sdk.Segment{{Type: "node", Data: map[string]any{
		"name": "甲", "uin": "10001", "content": []sdk.Segment{sdk.Text("合并")},
	}}}
	outgoing := sdk.Outgoing{
		MessageType: "group", GroupID: 7001,
		Message: []sdk.Segment{{Type: "forward", Data: map[string]any{"content": content}}},
	}
	if _, err := sender.SendForwardMessage(context.Background(), outgoing); err != nil {
		t.Fatal(err)
	}
	if router.accountID != 10001 || router.forward.GroupID != 7001 ||
		len(router.forward.Message) != 1 || router.forward.Message[0].Type != "forward" {
		t.Fatalf("forward route = %+v account=%d", router.forward, router.accountID)
	}
	if err := sender.SendPoke(context.Background(), sdk.Poke{UserID: 2001, GroupID: 7001}); err != nil {
		t.Fatal(err)
	}
	if router.accountID != 10001 || router.poke.UserID != 2001 || router.poke.GroupID != 7001 {
		t.Fatalf("poke route = %+v account=%d", router.poke, router.accountID)
	}

	// An explicit target account wins over the event-bound account.
	if _, err := sender.SendForwardMessage(context.Background(), sdk.Outgoing{
		AccountID: 10002, MessageType: "private", UserID: 3001, Message: outgoing.Message,
	}); err != nil {
		t.Fatal(err)
	}
	if router.accountID != 10002 || router.forward.UserID != 3001 {
		t.Fatalf("explicit forward route = %+v account=%d", router.forward, router.accountID)
	}
}

func TestScopedSenderForwardAndPokeFailAfterStop(t *testing.T) {
	runCtx, cancel := context.WithCancel(context.Background())
	cancel()
	sender := scopedSender{
		sender: &routedTestSender{}, run: &pluginRun{ctx: runCtx}, pluginID: "test.sender",
	}
	if _, err := sender.SendForwardMessage(context.Background(), sdk.Outgoing{}); err == nil {
		t.Fatal("SendForwardMessage succeeded after plugin stop")
	}
	if err := sender.SendPoke(context.Background(), sdk.Poke{UserID: 1}); err == nil {
		t.Fatal("SendPoke succeeded after plugin stop")
	}
}
