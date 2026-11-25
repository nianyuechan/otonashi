package plugin

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type fakeSender struct {
	outgoing  message.Outgoing
	deleted   []int64
	deleteErr error
}

func (s *fakeSender) SendMessage(_ context.Context, outgoing message.Outgoing) (message.Result, error) {
	s.outgoing = outgoing
	return message.Result{MessageID: 1}, nil
}

func (s *fakeSender) DeleteMessage(_ context.Context, messageID int64) error {
	s.deleted = append(s.deleted, messageID)
	return s.deleteErr
}

type fakePlugin struct {
	descriptor sdk.Descriptor
	rules      func(sdk.Router) error
	startErr   error
	stopErr    error
	started    int
	stopped    int
}

func (p *fakePlugin) Descriptor() sdk.Descriptor { return p.descriptor }

func (p *fakePlugin) Register(router sdk.Router) error {
	if p.rules == nil {
		return nil
	}
	return p.rules(router)
}

func (p *fakePlugin) Start(context.Context) error {
	p.started++
	return p.startErr
}

func (p *fakePlugin) Stop(context.Context) error {
	p.stopped++
	return p.stopErr
}

func startManager(t *testing.T, manager *Manager) {
	t.Helper()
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
}

func TestManagerDispatchesByPriorityAndRuleResult(t *testing.T) {
	var calls []string
	manager := New(&fakeSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	low := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "low", Version: "1.0.0", Priority: 10},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "low.hello", Event: "message.private", Pattern: `^hello$`}, func(context.Context, *sdk.Context) (sdk.Result, error) {
				calls = append(calls, "low")
				return sdk.Next, nil
			})
		},
	}
	high := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "high", Version: "1.0.0", Priority: 20},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "high.message", Event: "message"}, func(context.Context, *sdk.Context) (sdk.Result, error) {
				calls = append(calls, "high")
				return sdk.Stop, nil
			})
		},
	}
	if err := manager.Register(high); err != nil {
		t.Fatal(err)
	}
	if err := manager.Register(low); err != nil {
		t.Fatal(err)
	}

	startManager(t, manager)
	err := manager.HandleEvent(context.Background(), &event.Event{
		PostType:    "message",
		MessageType: "private",
		Message:     []message.Segment{message.Text("hello")},
	})
	if err != nil {
		t.Fatalf("HandleEvent() error = %v", err)
	}
	if want := []string{"low", "high"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("handler order = %v, want %v", calls, want)
	}
}

func TestManagerRuleEngine(t *testing.T) {
	for _, tc := range []struct {
		name    string
		engine  sdk.RegexEngine
		pattern string
		wantErr string
	}{
		{name: "default engine", pattern: `^hello$`},
		{name: "explicit RE2", engine: sdk.RegexRE2, pattern: `^hello$`},
		{name: "unknown engine with pattern", engine: 255, pattern: `^hello$`, wantErr: `rule "hello" has unknown regex engine 255`},
		{name: "unknown engine without pattern", engine: 255, wantErr: `rule "hello" has unknown regex engine 255`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager := New(nil, nil)
			var calls []int64
			p := &fakePlugin{
				descriptor: sdk.Descriptor{ID: "engine-test", Version: "1"},
				rules: func(router sdk.Router) error {
					return router.Rule(sdk.Rule{ID: "hello", Event: "message", Pattern: tc.pattern, Engine: tc.engine}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
						calls = append(calls, c.Event.UserID)
						return sdk.Next, nil
					})
				},
			}
			err := manager.Register(p)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Register() error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			startManager(t, manager)
			miss := privateEvent(1002)
			miss.Message = []message.Segment{message.Text("hello!")}
			for _, evt := range []*event.Event{privateEvent(1001), miss} {
				if err := manager.HandleEvent(context.Background(), evt); err != nil {
					t.Fatal(err)
				}
			}
			if want := []int64{1001}; !reflect.DeepEqual(calls, want) {
				t.Fatalf("handler calls = %v, want %v", calls, want)
			}
		})
	}
}

// TestManagerRuleEmptyEventMatchesEveryCategory pins the SDK contract: an empty
// Rule.Event is a wildcard accepted at registration and evaluated for message,
// notice, request, and meta events alike.
func TestManagerRuleEmptyEventMatchesEveryCategory(t *testing.T) {
	var calls []string
	manager := New(&fakeSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "wildcard", Version: "1"},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "wildcard.any"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
				calls = append(calls, c.Event.PostType)
				return sdk.Next, nil
			})
		},
	}
	if err := manager.Register(p); err != nil {
		t.Fatalf("Register() rejected an empty Event rule: %v", err)
	}
	startManager(t, manager)
	for _, evt := range []*event.Event{
		{PostType: "message", MessageType: "private"},
		{PostType: "notice", NoticeType: "group_increase"},
		{PostType: "request", RequestType: "friend"},
		{PostType: "meta_event", MetaEventType: "heartbeat"},
	} {
		if err := manager.HandleEvent(context.Background(), evt); err != nil {
			t.Fatalf("HandleEvent(%s) error = %v", evt.PostType, err)
		}
	}
	if want := []string{"message", "notice", "request", "meta_event"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("wildcard rule calls = %v, want %v", calls, want)
	}
}

func TestManagerRuleRejectsWhitespaceOnlyEvent(t *testing.T) {
	manager := New(&fakeSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "blank-event", Version: "1"},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "blank", Event: "  "}, func(context.Context, *sdk.Context) (sdk.Result, error) {
				return sdk.Stop, nil
			})
		},
	}
	if err := manager.Register(p); err == nil || !strings.Contains(err.Error(), "event cannot consist only of whitespace") {
		t.Fatalf("Register() error = %v, want a whitespace-only Event rejection", err)
	}
}

func TestManagerPluginFailureDoesNotStopOtherPlugins(t *testing.T) {
	var calls []string
	manager := New(&fakeSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	failing := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "failing", Version: "1.0.0"},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "failing.any", Event: "message"}, func(context.Context, *sdk.Context) (sdk.Result, error) {
				calls = append(calls, "failing")
				return sdk.Stop, errors.New("synthetic failure")
			})
		},
	}
	working := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "working", Version: "1.0.0", Priority: 10},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "working.any", Event: "message"}, func(context.Context, *sdk.Context) (sdk.Result, error) {
				calls = append(calls, "working")
				return sdk.Stop, nil
			})
		},
	}
	if err := manager.Register(failing); err != nil {
		t.Fatal(err)
	}
	if err := manager.Register(working); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	if err := manager.HandleEvent(context.Background(), &event.Event{PostType: "message"}); err == nil {
		t.Fatal("HandleEvent() error = nil, want plugin error")
	}
	if want := []string{"failing", "working"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("handler calls = %v, want %v", calls, want)
	}
}

func TestManagerStartRollsBackOnFailure(t *testing.T) {
	manager := New(&fakeSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	first := &fakePlugin{descriptor: sdk.Descriptor{ID: "first", Version: "1.0.0"}}
	second := &fakePlugin{descriptor: sdk.Descriptor{ID: "second", Version: "1.0.0"}, startErr: errors.New("cannot start")}
	if err := manager.Register(first); err != nil {
		t.Fatal(err)
	}
	if err := manager.Register(second); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err == nil {
		t.Fatal("Start() error = nil, want failure")
	}
	if first.started != 1 || first.stopped != 1 {
		t.Fatalf("first lifecycle = started %d stopped %d, want 1/1", first.started, first.stopped)
	}
	if second.started != 1 || second.stopped != 0 {
		t.Fatalf("second lifecycle = started %d stopped %d, want 1/0", second.started, second.stopped)
	}
}

func TestManagerRejectsDuplicatePluginAndRule(t *testing.T) {
	manager := New(&fakeSender{}, nil)
	invalid := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "same", Version: "1.0.0"},
		rules: func(router sdk.Router) error {
			if err := router.Rule(sdk.Rule{ID: "same.rule", Event: "message"}, func(context.Context, *sdk.Context) (sdk.Result, error) { return sdk.Stop, nil }); err != nil {
				return err
			}
			return router.Rule(sdk.Rule{ID: "same.rule", Event: "message"}, func(context.Context, *sdk.Context) (sdk.Result, error) { return sdk.Stop, nil })
		},
	}
	if err := manager.Register(invalid); err == nil {
		t.Fatal("Register() error = nil, want duplicate rule error")
	}
	valid := &fakePlugin{descriptor: sdk.Descriptor{ID: "same", Version: "1.0.0"}}
	if err := manager.Register(valid); err != nil {
		t.Fatalf("Register(valid) error = %v", err)
	}
	if err := manager.Register(&fakePlugin{descriptor: sdk.Descriptor{ID: "same", Version: "1.0.0"}}); err == nil {
		t.Fatal("Register() error = nil, want duplicate plugin error")
	}
}

func TestManagerExposesMessageSenderToPlugin(t *testing.T) {
	sender := &fakeSender{}
	manager := New(sender, slog.New(slog.NewTextHandler(io.Discard, nil)))
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "sender", Version: "1.0.0"},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "sender.message", Event: "message.private"}, func(ctx context.Context, pluginCtx *sdk.Context) (sdk.Result, error) {
				_, err := pluginCtx.Sender.SendMessage(ctx, sdk.Outgoing{
					MessageType: "private",
					UserID:      pluginCtx.Event.UserID,
					Message:     []sdk.Segment{{Type: "text", Data: map[string]any{"text": "sdk reply"}}},
				})
				return sdk.Stop, err
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	if err := manager.HandleEvent(context.Background(), &event.Event{
		PostType:    "message",
		MessageType: "private",
		UserID:      1001,
		Message:     []message.Segment{message.Text("hello")},
	}); err != nil {
		t.Fatalf("HandleEvent() error = %v", err)
	}
	if sender.outgoing.UserID != 1001 || len(sender.outgoing.Message) != 1 || sender.outgoing.Message[0].Data["text"] != "sdk reply" {
		t.Fatalf("unexpected SDK outgoing message: %+v", sender.outgoing)
	}
}

func TestPluginRecallRequiresMessagesCapability(t *testing.T) {
	sender := &fakeSender{}
	manager := New(sender, slog.New(slog.NewTextHandler(io.Discard, nil)))
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "no-messages", Version: "1.0.0"},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "recall", Event: "message.private"}, func(ctx context.Context, pluginCtx *sdk.Context) (sdk.Result, error) {
				return sdk.Stop, pluginCtx.Recall(ctx, 5)
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	err := manager.HandleEvent(context.Background(), privateEvent(1001))
	if !errors.Is(err, sdk.ErrCapabilityRequired) {
		t.Fatalf("HandleEvent() error = %v, want ErrCapabilityRequired", err)
	}
	if len(sender.deleted) != 0 {
		t.Fatalf("未声明 messages 能力的插件仍然撤回了消息: %v", sender.deleted)
	}
}

func TestPluginRecallForwardsWhenCapabilityDeclared(t *testing.T) {
	sender := &fakeSender{}
	manager := New(sender, slog.New(slog.NewTextHandler(io.Discard, nil)))
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{
			ID: "with-messages", Version: "1.0.0",
			Capabilities: []sdk.Capability{sdk.CapabilityMessages},
		},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "recall", Event: "message.private"}, func(ctx context.Context, pluginCtx *sdk.Context) (sdk.Result, error) {
				return sdk.Stop, pluginCtx.Recall(ctx, 7)
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	if err := manager.HandleEvent(context.Background(), privateEvent(1002)); err != nil {
		t.Fatalf("HandleEvent() error = %v", err)
	}
	if len(sender.deleted) != 1 || sender.deleted[0] != 7 {
		t.Fatalf("deleted ids = %v, want [7]", sender.deleted)
	}
}

func TestStoppedPluginSenderReportsNotRunning(t *testing.T) {
	sender := &fakeSender{}
	manager := New(sender, slog.New(slog.NewTextHandler(io.Discard, nil)))
	var captured sdk.Sender
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{
			ID: "stale", Version: "1.0.0",
			Capabilities: []sdk.Capability{sdk.CapabilityMessages},
		},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "capture", Event: "message.private"}, func(ctx context.Context, pluginCtx *sdk.Context) (sdk.Result, error) {
				captured = pluginCtx.Sender
				return sdk.Stop, nil
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := manager.HandleEvent(context.Background(), privateEvent(1003)); err != nil {
		t.Fatalf("HandleEvent() error = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := manager.Stop(ctx); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	if captured == nil {
		t.Fatal("插件没有拿到 Sender")
	}
	if err := captured.DeleteMessage(context.Background(), 9); !errors.Is(err, sdk.ErrNotRunning) {
		t.Fatalf("卸载后的 DeleteMessage() error = %v, want ErrNotRunning", err)
	}
	if _, err := captured.SendMessage(context.Background(), sdk.Outgoing{MessageType: "private", UserID: 1}); !errors.Is(err, sdk.ErrNotRunning) {
		t.Fatalf("卸载后的 SendMessage() error = %v, want ErrNotRunning", err)
	}
	if len(sender.deleted) != 0 {
		t.Fatalf("卸载后的调用到达了适配器: %v", sender.deleted)
	}
}

func privateEvent(userID int64) *event.Event {
	return &event.Event{
		PostType:    "message",
		MessageType: "private",
		UserID:      userID,
		Message:     []message.Segment{message.Text("hello")},
	}
}

func TestManagerPolicyRejectsUndeclaredCapability(t *testing.T) {
	manager := NewWithOptions(&fakeSender{}, nil, Options{
		Policy: sdk.Policy{AllowedCapabilities: []sdk.Capability{sdk.CapabilityMessages}},
	})
	plugin := &fakePlugin{descriptor: sdk.Descriptor{
		ID:           "render-plugin",
		Version:      "1.0.0",
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender},
	}}
	if err := manager.Register(plugin); err == nil {
		t.Fatal("Register() error = nil, want capability policy failure")
	}
}

func TestManagerPolicyFiltersSubjectsAndProvidesRuntime(t *testing.T) {
	var runtime sdk.RuntimeContext
	var calls int
	manager := NewWithOptions(&fakeSender{}, nil, Options{
		Policy: sdk.Policy{
			AllowUsers: []int64{1001},
			DenyUsers:  []int64{1002},
		},
	})
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "policy", Version: "1.0.0"},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "policy.message", Event: "message"}, func(_ context.Context, pluginCtx *sdk.Context) (sdk.Result, error) {
				calls++
				runtime = pluginCtx.Runtime
				return sdk.Next, nil
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	for _, userID := range []int64{1001, 1002, 1003} {
		if err := manager.HandleEvent(context.Background(), &event.Event{PostType: "message", UserID: userID, MessageID: 9, SelfID: 2081344177}); err != nil {
			t.Fatalf("HandleEvent(%d) error = %v", userID, err)
		}
	}
	if calls != 1 {
		t.Fatalf("handler calls = %d, want 1", calls)
	}
	if runtime.AccountID != 2081344177 || runtime.UserID != 1001 || runtime.MessageID != 9 {
		t.Fatalf("runtime context = %+v", runtime)
	}
}

func TestManagerCooldownIsPerSubject(t *testing.T) {
	now := time.Unix(100, 0)
	var calls int
	manager := NewWithOptions(&fakeSender{}, nil, Options{
		Policy: sdk.Policy{Cooldown: time.Minute},
		Now:    func() time.Time { return now },
	})
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "cooldown", Version: "1.0.0"},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "cooldown.message", Event: "message"}, func(context.Context, *sdk.Context) (sdk.Result, error) {
				calls++
				return sdk.Next, nil
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	eventFor := func(userID int64) *event.Event {
		return &event.Event{PostType: "message", UserID: userID}
	}
	if err := manager.HandleEvent(context.Background(), eventFor(1001)); err != nil {
		t.Fatal(err)
	}
	if err := manager.HandleEvent(context.Background(), eventFor(1001)); err != nil {
		t.Fatal(err)
	}
	if err := manager.HandleEvent(context.Background(), eventFor(1002)); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("calls before expiry = %d, want 2", calls)
	}
	now = now.Add(time.Minute)
	if err := manager.HandleEvent(context.Background(), eventFor(1001)); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("calls after expiry = %d, want 3", calls)
	}
}

func TestManagerGatesStoreOnStorageCapability(t *testing.T) {
	for _, declared := range []bool{false, true} {
		name := "without storage capability"
		if declared {
			name = "with storage capability"
		}
		t.Run(name, func(t *testing.T) {
			manager := NewWithOptions(&fakeSender{}, nil, Options{})
			var hasStore bool
			descriptor := sdk.Descriptor{ID: "store-check", Version: "1"}
			if declared {
				descriptor.Capabilities = []sdk.Capability{sdk.CapabilityStorage}
			}
			if err := manager.Register(&fakePlugin{descriptor: descriptor, rules: func(r sdk.Router) error {
				return r.Rule(sdk.Rule{ID: "capture", Event: "message"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
					hasStore = c.Store != nil
					return sdk.Stop, nil
				})
			}}); err != nil {
				t.Fatal(err)
			}
			startManager(t, manager)
			if err := manager.HandleEvent(context.Background(), &event.Event{PostType: "message", UserID: 1001}); err != nil {
				t.Fatal(err)
			}
			if hasStore != declared {
				t.Fatalf("Store injected = %v, want %v", hasStore, declared)
			}
		})
	}
}

func TestManagerCooldownSweepsExpiredEntries(t *testing.T) {
	now := time.Unix(100, 0)
	manager := NewWithOptions(&fakeSender{}, nil, Options{
		Policy: sdk.Policy{Cooldown: time.Minute},
		Now:    func() time.Time { return now },
	})
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "cooldown", Version: "1.0.0"},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "cooldown.message", Event: "message"}, func(context.Context, *sdk.Context) (sdk.Result, error) {
				return sdk.Next, nil
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	for userID := int64(1); userID <= 50; userID++ {
		if err := manager.HandleEvent(context.Background(), &event.Event{PostType: "message", UserID: userID}); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(2 * time.Minute)
	if err := manager.HandleEvent(context.Background(), &event.Event{PostType: "message", UserID: 1}); err != nil {
		t.Fatal(err)
	}
	manager.cooldownMu.Lock()
	defer manager.cooldownMu.Unlock()
	if len(manager.cooldowns) != 1 {
		t.Fatalf("cooldown table kept %d expired entries, want 1", len(manager.cooldowns)-1)
	}
}
