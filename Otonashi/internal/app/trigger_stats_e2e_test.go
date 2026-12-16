package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// statsProbe is a real plugin with one literal rule. It stops without replying
// because sdk.Stop is the framework's only "handled" signal, and it reports on a
// channel so the test waits for the dispatch instead of sleeping.
type statsProbe struct {
	hits chan struct{}
}

func (p *statsProbe) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{ID: "probe.stats", Version: "1.0.0", Priority: 1, Events: []string{"message"}}
}

func (p *statsProbe) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{ID: "probe.stats.hit", Event: "message", Pattern: `^__stats_probe__$`},
		func(context.Context, *sdk.Context) (sdk.Result, error) {
			select {
			case p.hits <- struct{}{}:
			default:
			}
			return sdk.Stop, nil
		})
}

func (p *statsProbe) Start(context.Context) error { return nil }
func (p *statsProbe) Stop(context.Context) error  { return nil }

func statsE2EConfig(t *testing.T) config.Config {
	t.Helper()
	cfg := config.Default()
	cfg.OneBot.AccessToken = "stats-e2e-token"
	cfg.OneBot.URL = "ws://127.0.0.1:9/"
	cfg.OneBot.RequestTimeout = 200 * time.Millisecond
	cfg.OneBot.Reconnect.Initial = 50 * time.Millisecond
	cfg.OneBot.Reconnect.Max = 200 * time.Millisecond
	// Port 1 is never a renderer: a suite must not depend on an ambient
	// go-render, because a live one would really capture cards and the 32 KiB
	// fake OneBot read limit would then fail the run with StatusMessageTooBig.
	cfg.Render.URL = "http://127.0.0.1:1"
	cfg.Render.Timeout = 200 * time.Millisecond
	cfg.Render.MaxRetries = 0
	cfg.Render.RetryBackoff = time.Millisecond
	cfg.Storage.Path = filepath.Join(sqliteTempDir(t), "trigger-stats.sqlite")
	cfg.Dispatch = config.Dispatch{MaxConcurrent: 2, QueueSize: 8}
	cfg.Observability.StatusAddr = ""
	withOfflineMemes(t, &cfg)
	return cfg
}

func waitForProbe(t *testing.T, application *App) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, id := range application.plugins.RunningPluginIDs() {
			if id == "probe.stats" {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("probe.stats never reached the running state")
}

// TestTriggerStatsFlushBeforeStoreClose proves the shutdown order from ADR 0014
// §6: Run merges the last deltas after both barriers and before Close releases
// storage, and a second process-lifetime finds them.
func TestTriggerStatsFlushBeforeStoreClose(t *testing.T) {
	cfg := statsE2EConfig(t)
	probe := &statsProbe{hits: make(chan struct{}, 1)}
	first, err := NewWith(cfg, Options{ExtraPlugins: []sdk.Plugin{probe}})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- first.Run(ctx) }()
	waitForProbe(t, first)

	first.dispatcher.Dispatch(context.Background(), &event.Event{
		SelfID: 10001, PostType: "message", MessageType: "private", UserID: 20002,
		Message: []message.Segment{{Type: "text", Data: map[string]any{"text": "__stats_probe__"}}},
	})
	select {
	case <-probe.hits:
	case <-time.After(10 * time.Second):
		t.Fatal("probe.stats never handled the dispatch")
	}

	// The /status projection is in-memory only and must already see the trigger.
	if got := first.statusSnapshot().TriggerStats; got.TriggeredTotal < 1 || got.Plugins["probe.stats"] < 1 {
		t.Fatalf("/status trigger_stats = %+v, want probe.stats counted", got)
	}

	cancel()
	select {
	case runErr := <-done:
		if runErr != nil {
			t.Fatalf("Run() error = %v", runErr)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Run did not return after cancel")
	}

	// Read the bucket while the App still owns storage: this is only possible if
	// Run flushed before returning, i.e. before Close().
	readCtx, readCancel := context.WithTimeout(context.Background(), 10*time.Second)
	reader, err := storage.Open(readCtx, cfg.Storage.Path)
	readCancel()
	if err != nil {
		t.Fatalf("open side reader: %v", err)
	}
	raw, err := reader.Scope(pluginmanager.TriggerStatsNamespace).Get(context.Background(), "global:total")
	if closeErr := reader.Close(); closeErr != nil {
		t.Fatalf("close side reader: %v", closeErr)
	}
	if err != nil {
		t.Fatalf("read global:total before Close: %v", err)
	}
	var payload struct {
		Version int               `json:"version"`
		Entries map[string]uint64 `json:"entries"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode global:total: %v", err)
	}
	if payload.Version != 1 || payload.Entries["probe.stats|probe.stats.hit"] < 1 {
		t.Fatalf("persisted bucket = %s, want probe.stats counted at version 1", raw)
	}

	if err := first.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	// A fresh App over the same file seeds its cumulative baseline from disk.
	second, err := NewWith(cfg, Options{ExtraPlugins: []sdk.Plugin{&statsProbe{hits: make(chan struct{}, 1)}}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := second.Close(); err != nil {
			t.Fatalf("second Close() error = %v", err)
		}
	}()
	summary := second.statusSnapshot().TriggerStats
	if summary.TriggeredTotal < 1 || summary.Plugins["probe.stats"] < 1 {
		t.Fatalf("seeded /status trigger_stats = %+v, want the persisted baseline", summary)
	}
	counts, err := second.triggerStats.Bucket(context.Background(), pluginmanager.TriggerWindowTotal, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, count := range counts {
		if count.PluginID == "probe.stats" && count.RuleID == "probe.stats.hit" && count.Count >= 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("seeded bucket = %+v, want probe.stats.hit", counts)
	}
}
