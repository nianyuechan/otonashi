package profile

import "testing"

// TestNewBootstrapsPublicProviderFromEnv pins the production opt-in: the app
// assembles profile.New(Options{}) unconditionally, and only the operator's
// OTONASHI_MIAO_RESOURCE_ROOT decides whether the slice becomes active.
func TestNewBootstrapsPublicProviderFromEnv(t *testing.T) {
	t.Setenv("OTONASHI_MIAO_RESOURCE_ROOT", "")
	dormant := New(Options{}).(*plugin)
	if dormant.provider != nil {
		t.Fatal("provider enabled without a resource root")
	}

	root := t.TempDir()
	t.Setenv("OTONASHI_MIAO_RESOURCE_ROOT", root)
	enabled := New(Options{}).(*plugin)
	if enabled.provider == nil {
		t.Fatal("provider not bootstrapped from OTONASHI_MIAO_RESOURCE_ROOT")
	}
	if enabled.resourceRoot != root {
		t.Fatalf("resource root = %q, want %q", enabled.resourceRoot, root)
	}
}

// TestNewEnvDoesNotOverrideExplicitOptions keeps injected providers and
// resource roots authoritative for tests and other deployments.
func TestNewEnvDoesNotOverrideExplicitOptions(t *testing.T) {
	t.Setenv("OTONASHI_MIAO_RESOURCE_ROOT", t.TempDir())
	explicit := &publicProvider{}
	configured := New(Options{Provider: explicit, ResourceRoot: "custom-root"}).(*plugin)
	if configured.provider != explicit {
		t.Fatal("environment replaced the explicitly injected provider")
	}
	if configured.resourceRoot != "custom-root" {
		t.Fatalf("resource root = %q, want custom-root", configured.resourceRoot)
	}
}
