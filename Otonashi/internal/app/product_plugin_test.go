package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/rconsole"
)

// The custom image command slice shares the startup emoji library snapshot and
// must stay out of the bench assembly. A configured but missing library root is
// the cheap offline probe: the ordinary assembly refuses it before Run, while
// the bench assembly neither loads the library nor registers the plugin.
func TestCustomAPIStaysOutOfTheBenchAssembly(t *testing.T) {
	build := func() config.Config {
		cfg := config.Default()
		cfg.Storage.Path = filepath.Join(sqliteTempDir(t), "plugins.sqlite")
		cfg.OneBot.AccessToken = "offline-test-token"
		cfg.Plugins.EmojiLibraryRoot = filepath.Join(t.TempDir(), "missing-library")
		cfg.Plugins.Settings = map[string]pluginconfig.Layers{
			"logier.customapi": {
				Defaults: map[string]any{
					"commands": []any{map[string]any{"command": "#今日猫图", "category": "猫图"}},
				},
			},
		}
		return cfg
	}

	application, err := New(build())
	if err == nil {
		application.Close()
		t.Fatal("ordinary assembly accepted a missing emoji_library_root")
	}
	if !strings.Contains(err.Error(), "emoji_library_root") {
		t.Fatalf("library error = %v, want the emoji_library_root prefix", err)
	}

	bench, err := NewWith(build(), Options{DisableBuiltinDebug: true, DisableBuiltinPlugins: true})
	if err != nil {
		t.Fatalf("bench assembly loaded the library or registered the plugin: %v", err)
	}
	defer bench.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := bench.plugins.Start(ctx); err != nil {
		t.Fatalf("start bench assembly: %v", err)
	}
	if ids := bench.plugins.RunningPluginIDs(); len(ids) != 0 {
		t.Fatalf("bench assembly ran %v", ids)
	}
}

// The default application must mount builtin.system, while Otonashi-bench (and
// any caller that opts out) must be able to keep the rule set to its own
// plugins only. A capability policy that excludes "messages" makes the default
// registration fail with the plugin id, which is a cheap, offline probe.
func TestBuiltinProductPluginsAreDefaultAndCanBeDisabled(t *testing.T) {
	cfg := config.Default()
	cfg.Storage.Path = filepath.Join(sqliteTempDir(t), "plugins.sqlite")
	cfg.OneBot.AccessToken = "offline-test-token"
	cfg.Plugins.AllowedCapabilities = []sdk.Capability{sdk.CapabilityRender}

	if _, err := New(cfg); err == nil || !strings.Contains(err.Error(), "builtin.system") {
		t.Fatalf("default registration did not include builtin.system: %v", err)
	}

	application, err := NewWith(cfg, Options{DisableBuiltinDebug: true, DisableBuiltinPlugins: true})
	if err != nil {
		t.Fatalf("NewWith(DisableBuiltinPlugins) rejected the config: %v", err)
	}
	defer application.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := application.plugins.Start(ctx); err != nil {
		t.Fatalf("start disabled product assembly: %v", err)
	}
	if ids := application.plugins.RunningPluginIDs(); len(ids) != 0 {
		t.Fatalf("DisableBuiltinPlugins still ran %v", ids)
	}
}

// The fortune plugin persists readings, so a capability policy that omits
// storage must refuse it at registration with the plugin id and the missing
// capability instead of mounting a plugin whose store is always nil.
func TestDefaultFortunePluginDeclaresStorageAndRender(t *testing.T) {
	cfg := config.Default()
	cfg.Storage.Path = filepath.Join(sqliteTempDir(t), "plugins.sqlite")
	cfg.OneBot.AccessToken = "offline-test-token"
	cfg.Plugins.AllowedCapabilities = []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender}

	_, err := NewWith(cfg, Options{DisableBuiltinDebug: true})
	if err == nil {
		t.Fatal("NewWith() mounted logier.jrys without the storage capability")
	}
	if errText := err.Error(); !strings.Contains(errText, "logier.jrys") || !strings.Contains(errText, "storage") {
		t.Fatalf("capability error = %q, want plugin id and capability", errText)
	}
}

// The default product assembly must include the logier slices added in B2,
// not just the older fortune/sign/marry plugins. Starting the manager without
// a OneBot connection exercises registration and lifecycle only.
func TestDefaultProductPluginsIncludeLogierSlices(t *testing.T) {
	cfg := config.Default()
	cfg.Storage.Path = filepath.Join(sqliteTempDir(t), "plugins.sqlite")
	cfg.OneBot.AccessToken = "offline-test-token"
	withOfflineMemes(t, &cfg)

	application, err := NewWith(cfg, Options{DisableBuiltinDebug: true})
	if err != nil {
		t.Fatalf("NewWith() failed: %v", err)
	}
	defer application.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := application.plugins.Start(ctx); err != nil {
		t.Fatalf("start default plugins: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		if err := application.plugins.Stop(stopCtx); err != nil {
			t.Errorf("stop default plugins: %v", err)
		}
	}()

	ids := application.plugins.RunningPluginIDs()
	want := []string{
		"builtin.system",
		rconsole.PluginID,
		"logier.poke",
		"logier.jrys",
		"logier.sign",
		"logier.marry",
		"logier.suangua",
		"logier.emojihub",
		"logier.hello",
		"logier.cpmaker",
		"logier.tarot",
		"logier.help",
		"logier.welcome",
		"logier.exit",
		"logier.customapi",
		"deer.core",
	}
	for _, id := range want {
		found := false
		for _, running := range ids {
			if running == id {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("default running plugins %v do not include %q", ids, id)
		}
	}
}
