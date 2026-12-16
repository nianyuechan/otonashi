package plugin

// whitespace_test.go pins the dispatcher and arbiter text view: a tapped
// @mention leaves a leading space in the first text segment, and every ^# rule
// must still fire without the message segments being rewritten.

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func atSegment(id int64) message.Segment {
	return message.Segment{Type: "at", Data: map[string]any{"qq": id}}
}

func TestMatchesPatternTrimsMentionWhitespace(t *testing.T) {
	manager := New(&fakeSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	calls := 0
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "trim", Version: "1.0.0", Priority: 10},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "trim.hello", Event: "message", Pattern: "^#hello$"}, func(context.Context, *sdk.Context) (sdk.Result, error) {
				calls++
				return sdk.Stop, nil
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}

	// A whitespace-only message must stay unmatchable by a catch-all rule; the
	// rule is registered before Start because registration is closed afterwards.
	catchAll := 0
	all := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "trim.all", Version: "1.0.0", Priority: 20},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "trim.all", Event: "message", Pattern: "^.+$"}, func(context.Context, *sdk.Context) (sdk.Result, error) {
				catchAll++
				return sdk.Stop, nil
			})
		},
	}
	if err := manager.Register(all); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)

	cases := []struct {
		name     string
		segments []message.Segment
	}{
		{"mention first", []message.Segment{atSegment(30), message.Text(" #hello")}},
		{"reply first", []message.Segment{{Type: "reply", Data: map[string]any{"id": "-1"}}, message.Text(" #hello")}},
		{"trailing space", []message.Segment{message.Text("#hello ")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := calls
			err := manager.HandleEvent(context.Background(), &event.Event{
				PostType: "message", MessageType: "group", SelfID: 10, GroupID: 100, UserID: 20,
				Message: tc.segments,
			})
			if err != nil {
				t.Fatal(err)
			}
			if calls != before+1 {
				t.Fatalf("handler calls = %d, want one more", calls-before)
			}
		})
	}

	before := catchAll
	if err := manager.HandleEvent(context.Background(), &event.Event{
		PostType: "message", MessageType: "group", Message: []message.Segment{message.Text("   ")},
	}); err != nil {
		t.Fatal(err)
	}
	if catchAll != before {
		t.Fatalf("a blank message matched ^.+$ (%d -> %d)", before, catchAll)
	}
}

func TestCommandArbiterTrimsMentionWhitespace(t *testing.T) {
	manager := New(&fakeSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	owner := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "owner", Version: "1.0.0", Priority: 5},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "owner.hello", Event: "message", Pattern: "^#hello$"}, func(context.Context, *sdk.Context) (sdk.Result, error) {
				return sdk.Stop, nil
			})
		},
	}
	late := &fakePlugin{descriptor: sdk.Descriptor{ID: "late", Version: "1.0.0", Priority: 50}}
	if err := manager.Register(owner); err != nil {
		t.Fatal(err)
	}
	if err := manager.Register(late); err != nil {
		t.Fatal(err)
	}
	arbiter := manager.CommandArbiterFor("late")
	if arbiter == nil {
		t.Fatal("arbiter is nil")
	}
	for _, text := range []string{"#hello", " #hello", " #hello ", "#hello "} {
		if !arbiter.ClaimsText(text) {
			t.Fatalf("ClaimsText(%q) = false, want true", text)
		}
	}
	if arbiter.ClaimsText("   ") {
		t.Fatal("a blank text was claimed")
	}
}
