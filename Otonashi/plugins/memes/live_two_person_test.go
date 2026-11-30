package memes

// Live proof for the two group-reported issues, against the real generator:
// two-person templates generate with the official parameter contract, and an
// unknown key reports "template unavailable" instead of an image-count error.

import (
	"context"
	"os"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func liveAcceptContext(sender *fakeSender, store *fakeStore, text string) *sdk.Context {
	return &sdk.Context{
		Event: &sdk.Event{
			PostType: "message", MessageType: "group", SelfID: 10, GroupID: 100, UserID: 20,
			Message: []sdk.Segment{sdk.Text(text), sdk.At(30)},
			Sender:  sdk.SenderInfo{UserID: 20, Nickname: "发送者"},
		},
		Sender:  sender,
		Query:   &fakeQuerier{member: sdk.GroupMemberInfo{Card: "被艾特的人"}},
		Store:   store,
		Runtime: sdk.RuntimeContext{AccountID: 10, GroupID: 100, UserID: 20, MessageType: "group"},
	}
}

// TestLiveTwoPersonTemplateGenerates proves the official two-person template
// generates once the live parameter contract is used: it needs one image, not
// the two that bq.json declares.
func TestLiveTwoPersonTemplateGenerates(t *testing.T) {
	base := os.Getenv("MEMES_LIVE_BASE_URL")
	if base == "" {
		t.Skip("set MEMES_LIVE_BASE_URL to run the live two-person generation")
	}
	sender := &fakeSender{}
	p := New(Options{BaseURL: base}).(*plugin)
	decision, err := p.accept(context.Background(), liveAcceptContext(sender, newFakeStore(), "一直"))
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	if decision != sdk.AcceptReturn {
		t.Fatalf("decision = %v, want AcceptReturn", decision)
	}
	out := sender.last(t)
	if len(out.Message) != 1 || out.Message[0].Type != "image" {
		t.Fatalf("reply = %+v, want one generated image", out.Message)
	}
	t.Log("two-person template generated an image")
}

// TestLiveUnknownTemplateReportsUnavailable proves 撅 (key "do") is reported as
// an unavailable template instead of the misleading image-count message.
func TestLiveUnknownTemplateReportsUnavailable(t *testing.T) {
	base := os.Getenv("MEMES_LIVE_BASE_URL")
	if base == "" {
		t.Skip("set MEMES_LIVE_BASE_URL to run the live unknown-template check")
	}
	sender := &fakeSender{}
	p := New(Options{BaseURL: base}).(*plugin)
	decision, err := p.accept(context.Background(), liveAcceptContext(sender, newFakeStore(), "撅"))
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	if decision != sdk.AcceptReturn {
		t.Fatalf("decision = %v, want AcceptReturn", decision)
	}
	if got := textOf(sender.last(t)); got != "该表情模板暂不可用" {
		t.Fatalf("reply = %q, want 该表情模板暂不可用", got)
	}
}
