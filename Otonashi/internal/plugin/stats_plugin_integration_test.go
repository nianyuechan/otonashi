package plugin

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/stats"
)

type recordingSender struct {
	mu       sync.Mutex
	outgoing []message.Outgoing
}

func (s *recordingSender) SendMessage(_ context.Context, outgoing message.Outgoing) (message.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outgoing = append(s.outgoing, outgoing)
	return message.Result{MessageID: int64(len(s.outgoing))}, nil
}

func (s *recordingSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *recordingSender) messages() []message.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]message.Outgoing(nil), s.outgoing...)
}

type stubStatsProvider struct {
	entry stats.Entry
}

func (p stubStatsProvider) Snapshot(_ context.Context, window stats.Window, _ stats.Scope) (stats.Snapshot, error) {
	snapshot := stats.Snapshot{
		Window: window, Total: 7, WindowCount: 7, Max: 7,
		Entries: []stats.Entry{p.entry},
	}
	return snapshot, nil
}

func (p stubStatsProvider) Overview() stats.Overview { return stats.Overview{Failed: 1} }

func groupTextEvent(selfID, groupID int64, text string) *event.Event {
	return &event.Event{
		Time: 1, SelfID: selfID, PostType: "message", MessageType: "group",
		UserID: selfID + 1, GroupID: groupID,
		Message: []message.Segment{message.Text(text)},
	}
}

func TestStatsPluginReadsCoreCountersAndCountsItself(t *testing.T) {
	sender := &recordingSender{}
	engine := NewTriggerStats(TriggerStatsOptions{})
	manager := NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{TriggerStats: engine})
	registerStats := stats.New(stats.Options{Provider: stubStatsProvider{
		entry: stats.Entry{PluginID: "logier.sign", RuleID: "logier.sign", Stage: stats.StageRule, Description: "签到", Count: 7},
	}})
	if err := manager.Register(registerStats); err != nil {
		t.Fatalf("Register(stats): %v", err)
	}
	startManager(t, manager)

	if err := manager.HandleEvent(context.Background(), groupTextEvent(10000, 20000, "#指令排行")); err != nil {
		t.Fatalf("HandleEvent: %v", err)
	}
	messages := sender.messages()
	if len(messages) != 1 {
		t.Fatalf("replies = %d, want 1", len(messages))
	}
	if len(messages[0].Message) == 0 || messages[0].Message[0].Type != "text" {
		t.Fatalf("reply segments = %+v, want text fallback without renderer", messages[0].Message)
	}
	if text, _ := messages[0].Message[0].Data["text"].(string); !strings.Contains(text, "本群指令排行") {
		t.Fatalf("reply = %q", text)
	}

	summary := engine.Status()
	if summary.Triggered != 1 || summary.Plugins[stats.PluginID] != 1 {
		t.Fatalf("summary = %+v, want one self-counted trigger", summary)
	}
	counts, err := engine.Bucket(context.Background(), TriggerWindowTotal, 10000, 20000)
	if err != nil {
		t.Fatalf("Bucket: %v", err)
	}
	found := false
	for _, count := range counts {
		if count.PluginID == stats.PluginID && count.RuleID == "stats.rank" && count.Count == 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("group bucket = %+v, want stats.rank counted", counts)
	}
}

func TestStatsPluginCooldownStaysPerGroup(t *testing.T) {
	sender := &recordingSender{}
	engine := NewTriggerStats(TriggerStatsOptions{})
	manager := NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{TriggerStats: engine})
	if err := manager.Register(stats.New(stats.Options{Provider: stubStatsProvider{
		entry: stats.Entry{PluginID: "logier.sign", RuleID: "logier.sign", Stage: stats.StageRule, Count: 1},
	}})); err != nil {
		t.Fatalf("Register(stats): %v", err)
	}
	startManager(t, manager)

	ctx := context.Background()
	if err := manager.HandleEvent(ctx, groupTextEvent(10000, 20000, "#指令排行")); err != nil {
		t.Fatalf("group A first: %v", err)
	}
	if err := manager.HandleEvent(ctx, groupTextEvent(10000, 20000, "#指令排行")); err != nil {
		t.Fatalf("group A second: %v", err)
	}
	if got := len(sender.messages()); got != 1 {
		t.Fatalf("same group replies = %d, want 1 (cooldown)", got)
	}
	if err := manager.HandleEvent(ctx, groupTextEvent(10000, 30000, "#指令排行")); err != nil {
		t.Fatalf("group B first: %v", err)
	}
	if got := len(sender.messages()); got != 2 {
		t.Fatalf("second group replies = %d, want 2", got)
	}
	// Two visible replies; the throttled repeat ends as sdk.Next and is not
	// counted as a trigger.
	if summary := engine.Status(); summary.Triggered != 2 {
		t.Fatalf("triggered = %d, want 2", summary.Triggered)
	}
}

func TestStatsPluginMissingProviderDegradesToText(t *testing.T) {
	sender := &recordingSender{}
	manager := NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{})
	if err := manager.Register(stats.New(stats.Options{})); err != nil {
		t.Fatalf("Register(stats): %v", err)
	}
	startManager(t, manager)
	if err := manager.HandleEvent(context.Background(), groupTextEvent(10000, 20000, "#指令排行")); err != nil {
		t.Fatalf("HandleEvent: %v", err)
	}
	messages := sender.messages()
	if len(messages) != 1 {
		t.Fatalf("replies = %d, want 1", len(messages))
	}
	if text, _ := messages[0].Message[0].Data["text"].(string); !strings.Contains(text, "统计暂时不可用") {
		t.Fatalf("reply = %q", text)
	}
}

var _ sdk.Plugin = stats.New(stats.Options{})
