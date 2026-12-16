package minigames

import (
	"context"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"strings"
	"testing"
	"time"
)

type fake struct {
	sdk.Sender
	next sdk.HandlerFunc
	text string
	ttl  time.Duration
}

func (f *fake) Set(d time.Duration, h sdk.HandlerFunc) error { f.ttl = d; f.next = h; return nil }
func (f *fake) Clear()                                       { f.next = nil }
func (f *fake) SendMessage(_ context.Context, m sdk.Outgoing) (sdk.SendResult, error) {
	f.text = m.Message[0].Data["text"].(string)
	return sdk.SendResult{}, nil
}
func TestTurns(t *testing.T) {
	for i := range 3 {
		if !strings.Contains(outcome(i, i), "平局") || !strings.Contains(outcome(i, (i+1)%3), "你赢") || !strings.Contains(outcome(i, (i+2)%3), "我赢") {
			t.Fatal(i)
		}
	}
	now := time.Unix(100, 0)
	p := plugin{now: func() time.Time { return now }}
	f := &fake{}
	c := &sdk.Context{Session: f, Sender: f, Event: &sdk.Event{UserID: 1, MessageType: "private"}}
	f.next = p.continueGame(game{answer: 123, position: 7, askAfter: now.Add(10 * time.Second), until: now.Add(time.Minute)})
	run := func(s string) sdk.Result {
		c.Event.Message = []sdk.Segment{sdk.Text(s)}
		h := f.next
		f.Clear()
		r, err := h(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if run("闲聊") != sdk.Next || f.next == nil {
		t.Fatal("unrelated")
	}
	run("#记忆提问")
	if !strings.Contains(f.text, "再看") {
		t.Fatal(f.text)
	}
	now = now.Add(12 * time.Second)
	run("#记忆提问")
	if !strings.Contains(f.text, "第 7") || f.ttl != 48*time.Second {
		t.Fatal(f.text, f.ttl)
	}
	run("#我猜 123")
	if !strings.Contains(f.text, "答对") || f.next != nil {
		t.Fatal("answer")
	}
	f.next = p.continueGame(game{until: now.Add(time.Second)})
	now = now.Add(time.Second)
	if run("布") != sdk.Next {
		t.Fatal("expired")
	}
}

func TestMemoryDirectGuessAfterWaitSettlesWithoutPrompt(t *testing.T) {
	now := time.Unix(200, 0)
	p := plugin{now: func() time.Time { return now }}
	f := &fake{}
	c := &sdk.Context{Session: f, Sender: f, Event: &sdk.Event{UserID: 1, MessageType: "private"}}
	run := func(g game, text string) sdk.Result {
		t.Helper()
		f.next = p.continueGame(g)
		c.Event.Message = []sdk.Segment{sdk.Text(text)}
		h := f.next
		f.Clear()
		r, err := h(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	// After the ten-second wait, a direct #我猜 settles the answer even though
	// #记忆提问 was never sent.
	now = now.Add(11 * time.Second)
	r := run(game{answer: 123, position: 7, askAfter: time.Unix(210, 0), until: now.Add(time.Minute)}, "#我猜 123")
	if r != sdk.Stop || !strings.Contains(f.text, "答对") {
		t.Fatalf("direct correct guess r=%v text=%q", r, f.text)
	}
	r = run(game{answer: 123, position: 7, askAfter: time.Unix(210, 0), until: now.Add(time.Minute)}, "#我猜 456")
	if r != sdk.Stop || !strings.Contains(f.text, "第 7 个数是 123") {
		t.Fatalf("direct wrong guess r=%v text=%q", r, f.text)
	}
	// Before the wait ends both #我猜 and #记忆提问 ask the player to wait.
	now = time.Unix(300, 0)
	r = run(game{answer: 123, position: 7, askAfter: time.Unix(310, 0), until: now.Add(time.Minute)}, "#我猜 123")
	if r != sdk.Stop || !strings.Contains(f.text, "再看") {
		t.Fatalf("early guess r=%v text=%q", r, f.text)
	}
	r = run(game{answer: 123, position: 7, askAfter: time.Unix(310, 0), until: now.Add(time.Minute)}, "#记忆提问")
	if r != sdk.Stop || !strings.Contains(f.text, "再看") {
		t.Fatalf("early prompt r=%v text=%q", r, f.text)
	}
}
