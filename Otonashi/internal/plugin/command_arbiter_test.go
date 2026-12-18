package plugin

import (
	"context"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestCommandArbiterHonorsDispatchPriorityAndRegistrationOrder(t *testing.T) {
	manager := newReservationManager(t,
		&messagePatternPlugin{id: "early", priority: 10, rules: []sdk.Rule{
			{ID: "early.deer", Event: "message", Pattern: `^鹿$`},
		}},
		&messagePatternPlugin{id: "same-before", priority: 36, rules: []sdk.Rule{
			{ID: "same-before.command", Event: "message", Pattern: `^早到$`},
		}},
		&messagePatternPlugin{id: "requester", priority: 36, rules: []sdk.Rule{
			{ID: "requester.own", Event: "message", Pattern: `^自己$`},
		}},
		&messagePatternPlugin{id: "same-after", priority: 36, rules: []sdk.Rule{
			{ID: "same-after.command", Event: "message", Pattern: `^晚到$`},
		}},
		&messagePatternPlugin{id: "late", priority: 50, rules: []sdk.Rule{
			{ID: "late.command", Event: "message", Pattern: `^猫$`},
		}},
	)

	arbiter := manager.CommandArbiterFor("requester")
	if arbiter == nil {
		t.Fatal("CommandArbiterFor returned nil")
	}
	cases := []struct {
		name string
		text string
		high bool
		any  bool
	}{
		{"higher priority claims", "鹿", true, true},
		{"same priority registered earlier claims", "早到", true, true},
		{"same priority registered later cannot claim earlier", "晚到", false, true},
		{"lower priority cannot claim earlier", "猫", false, true},
		{"own rule is never a collision", "自己", false, false},
		{"unmatched text is free", "任意文本", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := arbiter.ClaimsHigherPriority(tc.text); got != tc.high {
				t.Fatalf("ClaimsHigherPriority(%q) = %v, want %v", tc.text, got, tc.high)
			}
			if got := arbiter.ClaimsLiteral(tc.text); got != tc.any {
				t.Fatalf("ClaimsLiteral(%q) = %v, want %v", tc.text, got, tc.any)
			}
			if got := arbiter.ClaimsText(tc.text); got != tc.any {
				t.Fatalf("ClaimsText(%q) = %v, want %v", tc.text, got, tc.any)
			}
		})
	}

	// The legacy all-plugin query remains conservative and deliberately ignores
	// priority, so existing CustomAPI/help callers keep their old answer.
	if !manager.MessagePatternClaims("猫", "requester") {
		t.Fatal("legacy MessagePatternClaims lost the lower-priority claim")
	}

	// The arbiter is late-bound: a plugin registered after it was obtained is
	// visible on the next query.
	if err := manager.Register(&messagePatternPlugin{id: "new-early", priority: 5, rules: []sdk.Rule{
		{ID: "new-early.command", Event: "message", Pattern: `^新命令$`},
	}}); err != nil {
		t.Fatal(err)
	}
	if !arbiter.ClaimsLiteral("新命令") {
		t.Fatal("arbiter did not observe a later registration")
	}

	// A non-message rule never claims text even when its pattern matches.
	if err := manager.Register(&messagePatternPlugin{id: "notice-late", priority: 5, rules: []sdk.Rule{
		{ID: "notice-late.command", Event: "notice.group_increase", Pattern: `^新通知$`},
	}}); err != nil {
		t.Fatal(err)
	}
	if arbiter.ClaimsText("新通知") {
		t.Fatal("notice rule claimed a text command")
	}
}

func TestCommandArbiterReturnsNilWithoutManagerOrPlugin(t *testing.T) {
	var nilManager *Manager
	if nilManager.CommandArbiterFor("x") != nil {
		t.Fatal("nil manager returned an arbiter")
	}
	manager := newReservationManager(t, &messagePatternPlugin{id: "requester", priority: 10})
	if manager.CommandArbiterFor("missing").ClaimsText("任意") {
		t.Fatal("arbiter for an unknown plugin claimed text")
	}
	if manager.CommandClaimsFor("missing", "任意") {
		t.Fatal("CommandClaimsFor for an unknown plugin claimed text")
	}
}

func TestManagersContextCarriesCommandArbiter(t *testing.T) {
	var commands sdk.CommandArbiter
	p := &fakePlugin{descriptor: sdk.Descriptor{ID: "observer", Version: "1", Priority: 10}, rules: func(r sdk.Router) error {
		return r.Rule(sdk.Rule{ID: "message", Event: "message"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
			commands = c.Commands
			return sdk.Stop, nil
		})
	}}
	manager := New(&fakeSender{}, nil)
	if err := manager.Register(p); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	if err := manager.HandleEvent(context.Background(), &event.Event{PostType: "message", MessageType: "private", UserID: 20, SelfID: 10}); err != nil {
		t.Fatal(err)
	}
	if commands == nil {
		t.Fatal("sdk.Context.Commands was nil")
	}
}

func TestDisabledOwnerYieldsOnlyInEventScope(t *testing.T) {
	m := newReservationManager(t, &messagePatternPlugin{id: "owner", priority: 10, rules: []sdk.Rule{{ID: "owner.rule", Event: "message", Pattern: "^shared$"}}})
	var calls int
	observer := &fakePlugin{descriptor: sdk.Descriptor{ID: "observer", Priority: 20, Version: "1"}, rules: func(r sdk.Router) error {
		return r.Rule(sdk.Rule{ID: "watch", Event: "message"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
			calls++
			if c.Commands.ClaimsHigherPriority("shared") != (c.Event.GroupID != 2) {
				t.Error("wrong event reservation")
			}
			return sdk.Next, nil
		})
	}}
	if err := m.Register(observer); err != nil {
		t.Fatal(err)
	}
	if err := m.configs.Replace(map[string]pluginconfig.Layers{"owner": {Groups: map[string]map[string]any{"1:2": {"enabled": false}}}}); err != nil {
		t.Fatal(err)
	}
	startManager(t, m)
	for _, group := range []int64{2, 3} {
		if err := m.HandleEvent(t.Context(), &event.Event{PostType: "message", MessageType: "group", SelfID: 1, GroupID: group, UserID: 4}); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 || !m.MessagePatternClaims("shared", "observer") {
		t.Fatal("observer blocked or static reservation changed")
	}
}
