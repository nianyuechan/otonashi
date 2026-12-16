package app

import (
	"context"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type depsProbe struct {
	id string
}

func (p *depsProbe) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{ID: p.id, Version: "1.0.0", Priority: 1}
}

func (p *depsProbe) Register(sdk.Router) error   { return nil }
func (p *depsProbe) Start(context.Context) error { return nil }
func (p *depsProbe) Stop(context.Context) error  { return nil }

// TestExtraPluginsWithDepsMatchesBuiltinAssembly pins the generic dependency
// seam: it is called once after the built-in set, hands over the same
// illustration provider, and stays nil when the built-in assembly is disabled.
func TestExtraPluginsWithDepsMatchesBuiltinAssembly(t *testing.T) {
	t.Run("builtin assembly", func(t *testing.T) {
		cfg := statsE2EConfig(t)
		var got *ExtraPluginDeps
		application, err := NewWith(cfg, Options{
			ExtraPluginsWithDeps: func(deps ExtraPluginDeps) []sdk.Plugin {
				got = &deps
				return []sdk.Plugin{&depsProbe{id: "probe.deps"}}
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer application.Close()
		if got == nil {
			t.Fatal("ExtraPluginsWithDeps was not called")
		}
		if got.Illustration == nil {
			t.Fatal("built-in assembly did not expose the illustration provider")
		}
		// The status and host seams must be live even when the status endpoint
		// is disabled: the state card needs them, and neither starts a
		// goroutine or performs IO.
		if got.Status == nil || got.Host == nil {
			t.Fatalf("status/host seams = %t/%t, want both wired", got.Status != nil, got.Host != nil)
		}
		if snapshot := got.Status(); snapshot.GeneratedAt == "" {
			t.Fatalf("status snapshot is not populated: %+v", snapshot)
		}
		if host := got.Host(); host.CPU.LogicalCores <= 0 || host.SampledAt == "" {
			t.Fatalf("host snapshot looks unpopulated: %+v", host)
		}
		if _, ok := application.plugins.PluginInfoByID("probe.deps"); !ok {
			t.Fatal("dependency plugin was not registered")
		}
	})

	t.Run("bench assembly", func(t *testing.T) {
		cfg := statsE2EConfig(t)
		cfg.Observability.StatusAddr = ""
		var got *ExtraPluginDeps
		application, err := NewWith(cfg, Options{
			DisableBuiltinPlugins: true,
			ExtraPlugins:          []sdk.Plugin{&depsProbe{id: "probe.plain"}},
			ExtraPluginsWithDeps: func(deps ExtraPluginDeps) []sdk.Plugin {
				got = &deps
				return []sdk.Plugin{&depsProbe{id: "probe.deps"}}
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer application.Close()
		if got == nil {
			t.Fatal("ExtraPluginsWithDeps was not called")
		}
		if got.Illustration != nil {
			t.Fatalf("disabled built-in assembly exposed an illustration provider: %T", got.Illustration)
		}
		for _, want := range []string{"probe.plain", "probe.deps"} {
			if _, ok := application.plugins.PluginInfoByID(want); !ok {
				t.Fatalf("plugin %q was not registered", want)
			}
		}
	})
}
