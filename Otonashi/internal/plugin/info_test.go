package plugin

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestPluginInfosReportStaticMetadataAndRunningState(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	manager := NewWithOptions(nil, logger, Options{})
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{
			ID: "demo.info", Version: "1.2.3", Priority: 7,
			Capabilities: []sdk.Capability{sdk.CapabilityMessages},
		},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "demo.info.rule", Event: "message", Pattern: `^demo$`, Permission: sdk.PermissionMaster},
				func(context.Context, *sdk.Context) (sdk.Result, error) { return sdk.Next, nil })
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	infos := manager.PluginInfos()
	if len(infos) != 1 {
		t.Fatalf("infos = %#v", infos)
	}
	info := infos[0]
	if info.Running {
		t.Fatal("plugin reported running before Start")
	}
	if info.Description != info.ID {
		t.Fatalf("empty description fallback = %q", info.Description)
	}
	if len(info.Rules) != 1 || info.Rules[0].RuleID != "demo.info.rule" || info.Rules[0].PluginID != "demo.info" {
		t.Fatalf("rules = %#v", info.Rules)
	}
	if manager.PluginRunning("demo.info") {
		t.Fatal("PluginRunning true before Start")
	}

	startManager(t, manager)
	info, ok := manager.PluginInfoByID("demo.info")
	if !ok || !info.Running {
		t.Fatalf("started info = %#v, %v", info, ok)
	}
	if !manager.PluginRunning("demo.info") {
		t.Fatal("PluginRunning false after Start")
	}
	if manager.PluginRunning("missing") {
		t.Fatal("unknown plugin reported running")
	}
	if _, ok := manager.PluginInfoByID("missing"); ok {
		t.Fatal("unknown plugin reported info")
	}
}
