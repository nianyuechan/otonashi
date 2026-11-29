package app

import (
	"context"
	"testing"
	"time"

	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/stats"
)

// TestStatsProviderJoinsDispatchMetadata proves the bridge is the only seam
// between the core counters and the public plugin: counts come from the engine,
// names and descriptions come from live rule metadata, and both stay read-only.
func TestStatsProviderJoinsDispatchMetadata(t *testing.T) {
	cfg := statusTestConfig(t, "http://127.0.0.1:1/render")
	application, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = application.Close() })
	if application.triggerStats == nil {
		t.Fatal("trigger stats engine is nil for the default assembly")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := application.plugins.Start(ctx); err != nil {
		t.Fatalf("plugins.Start: %v", err)
	}
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		_ = application.plugins.Stop(stopCtx)
	})

	application.triggerStats.Record(10000, 20000, "stats", "stats.rank", pluginmanager.TriggerOutcomeTriggered)
	application.triggerStats.Record(10000, 0, "stats", "stats.rank", pluginmanager.TriggerOutcomeFailed)

	provider := statsProvider{app: application}
	snapshot, err := provider.Snapshot(ctx, stats.WindowDay, stats.Scope{AccountID: 10000, GroupID: 20000})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snapshot.Total != 1 || snapshot.WindowCount != 1 || snapshot.Max != 1 {
		t.Fatalf("snapshot = %+v, want total=1 window=1 max=1", snapshot)
	}
	if len(snapshot.Entries) != 1 {
		t.Fatalf("entries = %+v", snapshot.Entries)
	}
	entry := snapshot.Entries[0]
	if entry.PluginID != "stats" || entry.RuleID != "stats.rank" || entry.Count != 1 {
		t.Fatalf("entry = %+v", entry)
	}
	if entry.Stage != stats.StageRule {
		t.Fatalf("stage = %q, want rule", entry.Stage)
	}
	if entry.Description != "本群指令排行（今日/本月/累计）" || entry.PluginName != "插件与指令触发统计" {
		t.Fatalf("joined metadata = %q/%q", entry.PluginName, entry.Description)
	}
	wantInfo := pluginmanager.RuleInfo{}
	for _, info := range application.plugins.RuleInfos() {
		if info.PluginID == entry.PluginID && info.RuleID == entry.RuleID {
			wantInfo = info
		}
	}
	if wantInfo.RuleID == "" {
		t.Fatal("stats.rank rule is not registered")
	}
	if entry.Description != wantInfo.Description || entry.PluginName != wantInfo.PluginDescription {
		t.Fatalf("joined metadata = %q/%q, want %q/%q",
			entry.PluginName, entry.Description, wantInfo.PluginDescription, wantInfo.Description)
	}

	if overview := provider.Overview(); overview.Failed != 1 {
		t.Fatalf("overview = %+v, want one failure", overview)
	}

	// A failed outcome has no count bucket, so the global day window holds only
	// the single successful group event.
	global, err := provider.Snapshot(ctx, stats.WindowDay, stats.Scope{})
	if err != nil {
		t.Fatalf("global Snapshot: %v", err)
	}
	if global.WindowCount != 1 {
		t.Fatalf("global window = %d, want 1", global.WindowCount)
	}
}

func TestStatsProviderWithoutEngineIsEmpty(t *testing.T) {
	provider := statsProvider{app: &App{}}
	snapshot, err := provider.Snapshot(context.Background(), stats.WindowDay, stats.Scope{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snapshot.WindowCount != 0 || len(snapshot.Entries) != 0 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	if overview := provider.Overview(); overview != (stats.Overview{}) {
		t.Fatalf("overview = %+v", overview)
	}
}
