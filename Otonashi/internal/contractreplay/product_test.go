package contractreplay

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/app"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/system"
)

// TestProductWiringRecallOverFakeOneBot is the thin limit-open wiring check:
// config.Load -> app.NewWith -> real OneBot client -> dispatcher -> plugin
// manager -> system plugin -> wire. It deliberately registers one product
// plugin instead of the full built-in set so the test observes the assembly
// path, not the whole product surface.
//
// The input event, policy setup, and expected canonical actions come from the
// same reviewed b1/system/recall/master-wire manifest case used by the replay
// suite. Completion is proven by App.Run returning after the dispatcher drain
// barrier, not by sleeping for a fixed interval or stopping at the moment two
// frames happen to appear.
func TestProductWiringRecallOverFakeOneBot(t *testing.T) {
	fixture := loadProductCase(t, "b1/system/recall/master-wire")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	const token = "contract-replay-product-token"
	wire := newFakeWire(ctx, token, 0)
	defer wire.Close()

	configPath, _ := writeProductConfig(t, wire.URL(), token, fixture)
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if cfg.OneBot.URL != wire.URL() {
		t.Fatalf("config.Load did not carry the fake OneBot URL: %q", cfg.OneBot.URL)
	}

	application, err := app.NewWith(cfg, app.Options{
		DisableBuiltinPlugins: true,
		ExtraPlugins:          []sdk.Plugin{system.New(system.Options{})},
	})
	if err != nil {
		t.Fatalf("app.NewWith: %v", err)
	}
	defer func() {
		if err := application.Close(); err != nil {
			t.Errorf("application.Close: %v", err)
		}
	}()

	runCtx, runCancel := context.WithCancel(ctx)
	runDone := make(chan error, 1)
	go func() { runDone <- application.Run(runCtx) }()
	if err := wire.WaitConnected(5 * time.Second); err != nil {
		runCancel()
		t.Fatalf("fake OneBot never connected: %v", err)
	}

	if err := wire.Push(fixture.Event); err != nil {
		runCancel()
		t.Fatalf("push event: %v", err)
	}
	wantActions := len(fixture.Expected.Actions)
	waitWireActions(t, wire, wantActions, 5*time.Second)

	// The event handler has produced every expected action. Cancellation stops
	// the adapter; App.Run then waits for the dispatcher queue to drain. Its
	// return is the completion evidence: no further action can appear after it.
	runCancel()
	select {
	case err := <-runDone:
		if err != nil && err != context.Canceled {
			t.Fatalf("application.Run returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("application.Run did not stop")
	}

	frames, responses := wire.snapshot()
	if len(frames) != wantActions {
		t.Fatalf("final action count = %d, want %d: %+v", len(frames), wantActions, frames)
	}
	if len(responses) != len(frames) {
		t.Fatalf("final response count = %d, want %d", len(responses), len(frames))
	}

	observation := Observation{
		CaseID:    fixture.CaseID,
		Actions:   frames,
		Responses: responses,
		Completed: true,
	}
	if diffs := CompareObservation(fixture.Expected, observation, fixture.Transport, fixture.Trace); len(diffs) != 0 {
		t.Fatalf("product observation diverged from the manifest expectation: %v", diffs)
	}
}

func loadProductCase(t *testing.T, id string) Case {
	t.Helper()
	manifest, err := Load(filepath.Join("testdata", "b1-plugin-manifest.json"))
	if err != nil {
		t.Fatalf("load b1-plugin manifest: %v", err)
	}
	for _, item := range manifest.Cases {
		if item.CaseID == id {
			return item
		}
	}
	t.Fatalf("case %q missing from b1-plugin manifest", id)
	return Case{}
}

func writeProductConfig(t *testing.T, url, token string, fixture Case) (string, string) {
	t.Helper()
	directory := t.TempDir()
	configPath := filepath.Join(directory, "config.yaml")
	storagePath := filepath.Join(directory, "plugin-state.sqlite")
	var document strings.Builder
	fmt.Fprintf(&document, "onebot:\n  url: %q\n  access_token: %q\nstorage:\n  backend: sqlite\n  path: %q\n", url, token, storagePath)
	if fixture.Setup.Policy != nil && len(fixture.Setup.Policy.Masters) > 0 {
		accounts := make([]string, 0, len(fixture.Setup.Policy.Masters))
		for account := range fixture.Setup.Policy.Masters {
			accounts = append(accounts, account)
		}
		sort.Strings(accounts)
		document.WriteString("plugins:\n  masters:\n")
		for _, account := range accounts {
			fmt.Fprintf(&document, "    %s:\n", account)
			for _, master := range fixture.Setup.Policy.Masters[account] {
				fmt.Fprintf(&document, "      - %d\n", master)
			}
		}
	}
	document.WriteString("log:\n  level: error\n")
	if err := os.WriteFile(configPath, []byte(document.String()), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return configPath, storagePath
}

// waitWireActions is only a bounded liveness wait: it proves the handler started
// emitting. The final count is asserted after App.Run's dispatcher drain.
func waitWireActions(t *testing.T, wire *fakeWire, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		frames, responses := wire.snapshot()
		if len(frames) >= want && len(responses) >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d wire actions, got %d frames / %d responses", want, len(frames), len(responses))
		}
		<-ticker.C
	}
}
