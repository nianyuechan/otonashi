package plugin

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// messagePatternPlugin registers one rule per entry so the reservation helper is
// tested against real registration instead of a hand-built rule list.
type messagePatternPlugin struct {
	id       string
	priority int
	rules    []sdk.Rule
}

func (p *messagePatternPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{ID: p.id, Version: "1.0.0", Priority: p.priority, Events: []string{"message"}}
}

func (p *messagePatternPlugin) Register(router sdk.Router) error {
	for _, rule := range p.rules {
		if err := router.Rule(rule, func(context.Context, *sdk.Context) (sdk.Result, error) {
			return sdk.Next, nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func (p *messagePatternPlugin) Start(context.Context) error { return nil }
func (p *messagePatternPlugin) Stop(context.Context) error  { return nil }

func newReservationManager(t *testing.T, plugins ...*messagePatternPlugin) *Manager {
	t.Helper()
	manager := New(&fakeSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for _, p := range plugins {
		if err := manager.Register(p); err != nil {
			t.Fatalf("Register(%q) error = %v", p.id, err)
		}
	}
	return manager
}

// TestMessagePatternClaimsUsesRegisteredRulePatterns pins the exact semantics the
// custom image command slice relies on: only registered non-empty message
// patterns claim a literal, the compiled pattern keeps its anchors, a rule
// without a pattern claims nothing, and non-message rules are ignored. Message
// sub-kind rules are deliberately conservative: a private-only command stays
// reserved in other scenes too.
func TestMessagePatternClaimsUsesRegisteredRulePatterns(t *testing.T) {
	manager := newReservationManager(t,
		&messagePatternPlugin{id: "builtin", priority: 10, rules: []sdk.Rule{
			{ID: "builtin.greeting", Event: "message", Pattern: `^(早上好|早安)$`},
		}},
		&messagePatternPlugin{id: "catchall", priority: 20, rules: []sdk.Rule{
			{ID: "catchall.any", Event: "message"},
		}},
		&messagePatternPlugin{id: "notices", priority: 30, rules: []sdk.Rule{
			{ID: "notices.join", Event: "notice.group_increase", Pattern: `^进群通知$`},
		}},
		&messagePatternPlugin{id: "private", priority: 40, rules: []sdk.Rule{
			{ID: "private.command", Event: "message.private", Pattern: `^私聊命令$`},
		}},
		&messagePatternPlugin{id: "notes", priority: 50, rules: []sdk.Rule{
			// A prefix-shaped built-in rule: the wrapper must keep its anchor and
			// word boundary instead of matching every text that starts with "#note".
			{ID: "notes.note", Event: "message", Pattern: `^#note(?:\s|$)`},
		}},
	)

	cases := []struct {
		name    string
		text    string
		exclude string
		want    bool
	}{
		{"anchored literal", "早上好", "", true},
		{"anchored alternative", "早安", "", true},
		{"anchor rejects a longer message", "早上好呀", "", false},
		{"anchor rejects a shorter message", "早", "", false},
		{"catch-all claims nothing", "随便一句话", "", false},
		{"notice rule is not a text command", "进群通知", "", false},
		{"excluded owner releases the literal", "早上好", "builtin", false},
		{"sub-kind rule stays conservative", "私聊命令", "", true},
		{"prefix rule claims its literal", "#note", "", true},
		{"prefix rule claims its body form", "#note 内容", "", true},
		{"prefix rule keeps its boundary", "#notebook", "", false},
		{"empty text is never claimed", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := manager.MessagePatternClaims(tc.text, tc.exclude); got != tc.want {
				t.Fatalf("MessagePatternClaims(%q, %q) = %v, want %v", tc.text, tc.exclude, got, tc.want)
			}
		})
	}

	// A nil manager must not panic: the helper is called from a handler, and a
	// standalone construction can leave the receiver unset.
	var nilManager *Manager
	if nilManager.MessagePatternClaims("早上好", "") {
		t.Fatal("nil manager claimed a literal")
	}
}

// TestMessagePatternClaimsFollowsDynamicLoadAndUnload documents the boundary of
// the live view: the registered rules are the fact source, so a dynamic load
// reserves a literal immediately and an unload releases it. A plugin's own
// enabled=false never releases anything because its rules stay registered.
func TestMessagePatternClaimsFollowsDynamicLoadAndUnload(t *testing.T) {
	manager := New(&fakeSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	startManager(t, manager)

	if manager.MessagePatternClaims("动态命令", "") {
		t.Fatal("literal claimed before the plugin was loaded")
	}
	loaded := &messagePatternPlugin{id: "dynamic.commands", priority: 50, rules: []sdk.Rule{
		{ID: "dynamic.command", Event: "message", Pattern: `^动态命令$`},
	}}
	if err := manager.Load(context.Background(), loaded); err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !manager.MessagePatternClaims("动态命令", "") {
		t.Fatal("a loaded rule did not reserve its literal")
	}
	if err := manager.Unload(context.Background(), "dynamic.commands"); err != nil {
		t.Fatalf("Unload() error = %v", err)
	}
	if manager.MessagePatternClaims("动态命令", "") {
		t.Fatal("an unloaded rule still reserved its literal")
	}
}
