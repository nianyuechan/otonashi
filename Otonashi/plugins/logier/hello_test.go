package logier_test

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

func helloEvent(text string, group bool) *event.Event {
	evt := &event.Event{
		PostType: "message", MessageType: "private", SelfID: 10,
		UserID: 20, MessageID: 702, Message: []message.Segment{message.Text(text)},
		Sender: event.Sender{UserID: 20, Nickname: "问候测试员"},
	}
	if group {
		evt.MessageType = "group"
		evt.GroupID = 100
	}
	return evt
}

func newHelloManager(t *testing.T, sender *captureSender, layers pluginconfig.Layers, opts logier.HelloOptions) *pluginmanager.Manager {
	t.Helper()
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.HelloPluginID: layers,
	})
	if err != nil {
		t.Fatal(err)
	}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)),
		pluginmanager.Options{Config: registry})
	if err := manager.Register(logier.NewHello(opts)); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Stop(ctx); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
	})
	return manager
}

func TestHelloGroupRepliesAtWithOfflineText(t *testing.T) {
	sender := &captureSender{}
	manager := newHelloManager(t, sender, pluginconfig.Layers{Defaults: map[string]any{"enabled": true}},
		logier.HelloOptions{
			Random: func(int) int { return 0 },
			Now:    func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		})

	for _, phrase := range []string{"早上好", "晚上好", "早安", "晚安", "早", "睡觉了", "中午好", "午安", "上午好", "下午好"} {
		before := len(sender.snapshot())
		if err := manager.HandleEvent(context.Background(), helloEvent(phrase, true)); err != nil {
			t.Fatal(err)
		}
		outgoing := sender.snapshot()
		if len(outgoing) != before+1 {
			t.Fatalf("%s sent %d messages", phrase, len(outgoing)-before)
		}
		got := outgoing[len(outgoing)-1]
		if got.MessageType != "group" || got.GroupID != 100 {
			t.Fatalf("%s target = %+v", phrase, got)
		}
		if len(got.Message) != 2 || got.Message[0].Type != "at" || got.Message[1].Type != "text" {
			t.Fatalf("%s segments = %+v", phrase, got.Message)
		}
		if outgoingAt(got) != "20" {
			t.Fatalf("%s at = %q", phrase, outgoingAt(got))
		}
		if text := outgoingText(got); strings.TrimSpace(text) == "" || strings.Contains(text, "http") {
			t.Fatalf("%s text = %q", phrase, text)
		}
	}
}

func TestHelloPrivateReplyHasNoAt(t *testing.T) {
	sender := &captureSender{}
	manager := newHelloManager(t, sender, pluginconfig.Layers{Defaults: map[string]any{"enabled": true}},
		logier.HelloOptions{
			Random: func(int) int { return 0 },
			Now:    func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		})
	if err := manager.HandleEvent(context.Background(), helloEvent("早安", false)); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 {
		t.Fatalf("private greetings = %d", len(outgoing))
	}
	if outgoing[0].MessageType != "private" || outgoing[0].UserID != 20 {
		t.Fatalf("private target = %+v", outgoing[0])
	}
	if len(outgoing[0].Message) != 1 || outgoing[0].Message[0].Type != "text" {
		t.Fatalf("private segments = %+v", outgoing[0].Message)
	}
}

func TestHelloTimeNoteUsesCurrentBucket(t *testing.T) {
	sender := &captureSender{}
	manager := newHelloManager(t, sender, pluginconfig.Layers{Defaults: map[string]any{"enabled": true}},
		logier.HelloOptions{
			Random: func(int) int { return 0 },
			Now:    func() time.Time { return time.Date(2026, 11, 16, 23, 30, 0, 0, time.Local) },
		})
	if err := manager.HandleEvent(context.Background(), helloEvent("早安", false)); err != nil {
		t.Fatal(err)
	}
	if text := outgoingText(sender.snapshot()[0]); !strings.Contains(text, "现在是晚上") {
		t.Fatalf("late morning greeting lost the time note: %q", text)
	}

	before := len(sender.snapshot())
	if err := manager.HandleEvent(context.Background(), helloEvent("晚安", false)); err != nil {
		t.Fatal(err)
	}
	if text := outgoingText(sender.snapshot()[before]); strings.Contains(text, "现在是") {
		t.Fatalf("night greeting gained a note at 晚上: %q", text)
	}
}

func TestHelloDisabledSilentlyIgnores(t *testing.T) {
	sender := &captureSender{}
	manager := newHelloManager(t, sender, pluginconfig.Layers{Defaults: map[string]any{"enabled": false}},
		logier.HelloOptions{Now: func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) }})
	if err := manager.HandleEvent(context.Background(), helloEvent("早安", true)); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 0 {
		t.Fatalf("disabled hello replied %d times", len(sender.snapshot()))
	}
}

func TestHelloMalformedEnabledFallsBackToOn(t *testing.T) {
	sender := &captureSender{}
	manager := newHelloManager(t, sender, pluginconfig.Layers{Defaults: map[string]any{"enabled": "not-a-bool"}},
		logier.HelloOptions{Now: func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) }})
	if err := manager.HandleEvent(context.Background(), helloEvent("早安", false)); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 1 {
		t.Fatalf("malformed enabled did not default to on: %d replies", len(sender.snapshot()))
	}
}

func TestHelloConfigLayerAppliesPerGroup(t *testing.T) {
	sender := &captureSender{}
	manager := newHelloManager(t, sender, pluginconfig.Layers{
		Defaults: map[string]any{"enabled": true},
		Groups:   map[string]map[string]any{"100": {"enabled": false}},
	}, logier.HelloOptions{Now: func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) }})

	if err := manager.HandleEvent(context.Background(), helloEvent("早安", true)); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 0 {
		t.Fatalf("group-disabled hello replied")
	}
	if err := manager.HandleEvent(context.Background(), helloEvent("早安", false)); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 1 {
		t.Fatalf("private account layer should stay enabled")
	}
}

func TestHelloIgnoresNonExactAndMixedMessages(t *testing.T) {
	sender := &captureSender{}
	manager := newHelloManager(t, sender, pluginconfig.Layers{Defaults: map[string]any{"enabled": true}},
		logier.HelloOptions{Now: func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) }})

	for _, text := range []string{"早安呀", " 早安", "早安 ", "今天早安", "早安\n", ""} {
		if err := manager.HandleEvent(context.Background(), helloEvent(text, true)); err != nil {
			t.Fatal(err)
		}
	}
	mixed := helloEvent("早安", true)
	mixed.Message = []message.Segment{message.ImagePNG([]byte{0x89}), message.Text("早安")}
	if err := manager.HandleEvent(context.Background(), mixed); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 0 {
		t.Fatalf("non-exact message replied %d times", len(sender.snapshot()))
	}
}

func TestHelloIgnoresSelfAndGroupWithoutID(t *testing.T) {
	sender := &captureSender{}
	manager := newHelloManager(t, sender, pluginconfig.Layers{Defaults: map[string]any{"enabled": true}},
		logier.HelloOptions{Now: func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) }})

	self := helloEvent("早安", true)
	self.UserID = 10
	if err := manager.HandleEvent(context.Background(), self); err != nil {
		t.Fatal(err)
	}
	noGroup := helloEvent("早安", true)
	noGroup.GroupID = 0
	if err := manager.HandleEvent(context.Background(), noGroup); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 0 {
		t.Fatalf("self or groupless greeting replied")
	}
}
