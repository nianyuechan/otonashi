package plugin

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// sequenceSender records every outgoing message in dispatch order.
type sequenceSender struct {
	outgoing []message.Outgoing
}

func (s *sequenceSender) SendMessage(_ context.Context, outgoing message.Outgoing) (message.Result, error) {
	s.outgoing = append(s.outgoing, outgoing)
	return message.Result{MessageID: int64(len(s.outgoing))}, nil
}

func (s *sequenceSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *sequenceSender) texts() []string {
	texts := make([]string, 0, len(s.outgoing))
	for _, outgoing := range s.outgoing {
		for _, segment := range outgoing.Message {
			if segment.Type != "text" {
				continue
			}
			if value, ok := segment.Data["text"].(string); ok {
				texts = append(texts, value)
			}
		}
	}
	return texts
}

// TestStopResultStaysInsideItsPlugin records the SDK contract this repository
// relies on: sdk.Stop ends only the current plugin's rule loop, and the
// dispatcher then continues with the next plugin. Two plugins matching the same
// literal therefore both reply. The custom image command slice must not depend on
// an earlier built-in rule's Stop; it filters collisions itself through the
// reservation check (see logier.customapi and MessagePatternClaims).
func TestStopResultStaysInsideItsPlugin(t *testing.T) {
	sender := &sequenceSender{}
	manager := New(sender, slog.New(slog.NewTextHandler(io.Discard, nil)))
	reply := func(text string) sdk.HandlerFunc {
		return func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
			if _, err := c.Reply(ctx, sdk.Text(text)); err != nil {
				return sdk.Stop, err
			}
			return sdk.Stop, nil
		}
	}
	first := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "first", Version: "1.0.0", Priority: 10, Events: []string{"message"}},
		rules: func(router sdk.Router) error {
			// Any literal matches here; the pattern only needs to prove both
			// plugins are real message rules.
			return router.Rule(sdk.Rule{ID: "first.command", Event: "message", Pattern: `^(早上好|内置命令)$`}, reply("内置回复"))
		},
	}
	second := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "second", Version: "1.0.0", Priority: 20, Events: []string{"message"}},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "second.command", Event: "message", Pattern: `^内置命令$`}, reply("后面的回复"))
		},
	}
	if err := manager.Register(first); err != nil {
		t.Fatal(err)
	}
	if err := manager.Register(second); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)

	if err := manager.HandleEvent(context.Background(), &event.Event{
		PostType:    "message",
		MessageType: "private",
		SelfID:      10,
		UserID:      20,
		Message:     []message.Segment{message.Text("内置命令")},
	}); err != nil {
		t.Fatalf("HandleEvent() error = %v", err)
	}
	if got, want := sender.texts(), []string{"内置回复", "后面的回复"}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("replies = %v, want %v: a Stop result must not suppress later plugins", got, want)
	}
}
