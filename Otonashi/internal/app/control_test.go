package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/control"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
)

func controlTestConfig(t *testing.T) config.Config {
	t.Helper()
	cfg := statusTestConfig(t, "http://127.0.0.1:8090")
	cfg.OneBot.AccessToken = "app-bot-secret"
	cfg.Render.AuthToken = "app-render-secret"
	cfg.Control = config.Control{
		Enabled: true, Listen: "127.0.0.1:0", Token: "app-control-secret", SessionTTL: time.Minute,
	}
	return cfg
}

func TestControlServerStartsOnLoopbackAndStops(t *testing.T) {
	cfg := controlTestConfig(t)
	application, err := NewWith(cfg, Options{DisableBuiltinDebug: true})
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()

	if err := application.startControlServer(); err != nil {
		t.Fatalf("start control: %v", err)
	}
	address := application.ControlAddr()
	if !strings.HasPrefix(address, "127.0.0.1:") {
		t.Fatalf("control address = %q", address)
	}
	response, err := http.Get("http://" + address + "/api/auth/session")
	if err != nil {
		t.Fatalf("control request: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("session status = %d", response.StatusCode)
	}
	application.stopControlServer()
	if address := application.ControlAddr(); address != "" {
		t.Fatalf("control address after stop = %q", address)
	}
	client := &http.Client{Timeout: 500 * time.Millisecond}
	if _, err := client.Get("http://" + address + "/"); err == nil {
		t.Fatal("control listener still reachable")
	}
}

func TestControlServerStaysOffWhenDisabledOrInBenchAssembly(t *testing.T) {
	disabled := controlTestConfig(t)
	disabled.Control.Enabled = false
	application, err := NewWith(disabled, Options{DisableBuiltinDebug: true})
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()
	if err := application.startControlServer(); err != nil {
		t.Fatal(err)
	}
	if address := application.ControlAddr(); address != "" {
		t.Fatalf("disabled control bound %q", address)
	}
	if _, _, err := application.controlLogin(context.Background()); err == nil {
		t.Fatal("disabled control login did not report an error")
	}

	bench := controlTestConfig(t)
	benchApplication, err := NewWith(bench, Options{DisableBuiltinDebug: true, DisableBuiltinPlugins: true})
	if err != nil {
		t.Fatal(err)
	}
	defer benchApplication.Close()
	if err := benchApplication.startControlServer(); err != nil {
		t.Fatal(err)
	}
	if address := benchApplication.ControlAddr(); address != "" {
		t.Fatalf("bench control bound %q", address)
	}
}

func TestControlCatalogExposesSchemasForBuiltinPlugins(t *testing.T) {
	cfg := controlTestConfig(t)
	application, err := NewWith(cfg, Options{DisableBuiltinDebug: true})
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()

	required := []string{
		"rconsole", "xianxin", "logier.poke", "logier.sign", "logier.jrys", "logier.marry",
		"logier.suangua", "logier.tarot", "logier.help", "logier.cpmaker",
		"logier.welcome", "logier.exit", "logier.hello", "logier.emojihub",
		"logier.customapi", "deer.core", "webpage", "webpage.auto", "webpage.github",
		"memes.core", "stats", "miao.profile", "genshinhistory",
		// A registered shared namespace has settings but no sdk.Plugin.
		"logier.illustration",
	}
	for _, id := range required {
		schema, ok := application.controlCatalog.Schema(id)
		if !ok {
			t.Fatalf("%s does not declare a schema", id)
		}
		if err := schema.Validate(); err != nil {
			t.Fatalf("%s schema invalid: %v", id, err)
		}
	}
	for _, info := range application.controlCatalog.List() {
		if schema, ok := application.controlCatalog.Schema(info.ID); ok {
			if err := schema.Validate(); err != nil {
				t.Fatalf("%s schema invalid: %v", info.ID, err)
			}
		}
	}
	shared := false
	for _, info := range application.controlCatalog.List() {
		if info.ID == "logier.illustration" {
			shared = info.Kind == control.PluginKindShared
		}
	}
	if !shared {
		t.Fatal("logier.illustration is not marked as a shared configuration namespace")
	}
	if err := application.controlCatalog.Enable(context.Background(), "logier.illustration"); !errors.Is(err, control.ErrLifecycleUnmanaged) {
		t.Fatalf("enable shared config error = %v", err)
	}
	if err := application.controlCatalog.Disable(context.Background(), "logier.illustration"); !errors.Is(err, control.ErrLifecycleUnmanaged) {
		t.Fatalf("disable shared config error = %v", err)
	}
}

func TestRunStopsControlPlaneOnCancellation(t *testing.T) {
	cfg := controlTestConfig(t)
	cfg.OneBot.URL = "ws://127.0.0.1:9/"
	cfg.OneBot.Reconnect.Initial = 50 * time.Millisecond
	cfg.OneBot.Reconnect.Max = 200 * time.Millisecond
	application, err := NewWith(cfg, Options{
		DisableBuiltinDebug:       true,
		TriggerStatsFlushInterval: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- application.Run(ctx) }()
	deadline := time.Now().Add(3 * time.Second)
	for application.ControlAddr() == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	address := application.ControlAddr()
	if address == "" {
		cancel()
		t.Fatal("control plane did not start with Run")
	}
	link, ttl, err := application.controlLogin(context.Background())
	if err != nil {
		cancel()
		t.Fatalf("control login callback: %v", err)
	}
	if !strings.HasPrefix(link, "http://"+address+"/#code=") {
		cancel()
		t.Fatalf("control login URL = %q, want bound address %s", link, address)
	}
	if ttl <= 0 || ttl > 3*time.Minute {
		cancel()
		t.Fatalf("control login ttl = %s", ttl)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancellation")
	}
	if address := application.ControlAddr(); address != "" {
		t.Fatalf("control address after Run = %q", address)
	}
	client := &http.Client{Timeout: 500 * time.Millisecond}
	if _, err := client.Get("http://" + address + "/"); err == nil {
		t.Fatal("control listener survived Run shutdown")
	}
}

func TestControlSystemConfigMasksSecrets(t *testing.T) {
	cfg := controlTestConfig(t)
	application, err := NewWith(cfg, Options{DisableBuiltinPlugins: true})
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()

	entries := application.controlSystemConfig()
	values := make(map[string]string)
	for _, entry := range entries {
		if text, ok := entry.Value.(string); ok {
			values[entry.Key] = text
		}
	}
	for _, key := range []string{"onebot.access_token", "render.auth_token", "control.token", "storage.path"} {
		if values[key] != "***" {
			t.Fatalf("%s = %q, want mask", key, values[key])
		}
	}
	encoded, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"app-bot-secret", "app-render-secret", "app-control-secret"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("system config leaked %q", secret)
		}
	}
	if strings.Contains(string(encoded), cfg.Storage.Path) {
		t.Fatal("system config leaked the storage path")
	}
}

func TestControlSystemConfigFallsBackWhenSettingsRegistryIsNil(t *testing.T) {
	cfg := controlTestConfig(t)
	cfg.Plugins.Settings = map[string]pluginconfig.Layers{
		"a": {Defaults: map[string]any{"enabled": true}},
		"b": {},
	}
	application := &App{cfg: cfg}
	found := false
	for _, entry := range application.controlSystemConfig() {
		if entry.Key != "plugins.settings" {
			continue
		}
		found = true
		if count, ok := entry.Value.(int); !ok || count != 2 {
			t.Fatalf("plugins.settings = %#v, want 2", entry.Value)
		}
	}
	if !found {
		t.Fatal("plugins.settings entry missing")
	}
}

func writeTestPNGFile(t *testing.T, path string, shade uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	c := color.RGBA{R: shade, G: 255 - shade, B: 180, A: 255}
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestControlBackgroundGroupIDCoversDefaultLayers(t *testing.T) {
	cases := []struct {
		name      string
		groups    map[string]map[string]any
		accountID int64
		want      int64
	}{
		{name: "no groups", groups: nil, want: 0},
		{name: "unrelated group only", groups: map[string]map[string]any{"42": {}}, accountID: 42, want: 0},
		{name: "plain default", groups: map[string]map[string]any{"default": {}}, accountID: 42, want: 1},
		{name: "account default", groups: map[string]map[string]any{"42:default": {}}, accountID: 42, want: 1},
		{name: "account default for another account", groups: map[string]map[string]any{"7:default": {}}, accountID: 42, want: 0},
		{name: "plain default skips real group", groups: map[string]map[string]any{"default": {}, "1": {}}, accountID: 42, want: 2},
		{name: "account default skips account group", groups: map[string]map[string]any{"42:default": {}, "42:1": {}}, accountID: 42, want: 2},
		{name: "plain default skips another account group", groups: map[string]map[string]any{"default": {}, "7:1": {}}, accountID: 42, want: 1},
		{name: "plain and account default skip both group forms", groups: map[string]map[string]any{"default": {}, "42:default": {}, "1": {}, "42:2": {}}, accountID: 42, want: 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := controlBackgroundGroupID(tc.groups, tc.accountID); got != tc.want {
				t.Fatalf("controlBackgroundGroupID(%v, %d) = %d, want %d", tc.groups, tc.accountID, got, tc.want)
			}
		})
	}
}

func TestControlBackgroundReadsFortuneGalleryAndHotReloads(t *testing.T) {
	dirA := t.TempDir()
	imgA := writeTestPNGFile(t, filepath.Join(dirA, "a.png"), 40)
	imgB := writeTestPNGFile(t, filepath.Join(dirA, "b.png"), 200)
	dirB := t.TempDir()
	imgC := writeTestPNGFile(t, filepath.Join(dirB, "c.png"), 120)
	emptyDir := t.TempDir()

	cfg := controlTestConfig(t)
	cfg.Plugins.Settings = map[string]pluginconfig.Layers{
		"logier.illustration": {
			Defaults: map[string]any{
				"illustration_dir":            dirA,
				"sources":                     []string{},
				"illustration_urls":           []string{},
				"remote_illustration_enabled": false,
			},
		},
	}
	withOfflineMemes(t, &cfg)
	application, err := NewWith(cfg, Options{DisableBuiltinDebug: true})
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()

	if err := application.startControlServer(); err != nil {
		t.Fatal(err)
	}
	baseURL := "http://" + application.ControlAddr()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: 3 * time.Second}

	loginReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/auth/login", strings.NewReader(`{"token":"app-control-secret"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginResp, err := client.Do(loginReq)
	if err != nil {
		t.Fatal(err)
	}
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", loginResp.StatusCode)
	}

	readBG := func() (string, []byte) {
		resp, err := client.Get(baseURL + "/api/background")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("background status = %d", resp.StatusCode)
		}
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.Header.Get("Content-Type"), body
	}

	ct1, body1 := readBG()
	if ct1 != "image/png" || (!bytes.Equal(body1, imgA) && !bytes.Equal(body1, imgB)) {
		t.Fatalf("first background ct=%q len=%d did not match dirA", ct1, len(body1))
	}
	// The provider retries a bounded number of draws to avoid repeating the
	// previous image, so two consecutive responses may legitimately coincide.
	// Verify instead that a small burst serves both gallery images.
	seen := map[string]bool{string(body1): true}
	for attempt := 0; attempt < 6 && len(seen) < 2; attempt++ {
		ct, body := readBG()
		if ct != "image/png" || (!bytes.Equal(body, imgA) && !bytes.Equal(body, imgB)) {
			t.Fatalf("background draw %d ct=%q len=%d did not match dirA", attempt+2, ct, len(body))
		}
		seen[string(body)] = true
	}
	if len(seen) < 2 {
		t.Fatalf("expected a burst of background draws to serve both images in dirA")
	}

	if err := application.settings.Replace(map[string]pluginconfig.Layers{
		"logier.illustration": {
			Groups: map[string]map[string]any{
				"default": {
					"illustration_dir":            dirA,
					"sources":                     []string{},
					"illustration_urls":           []string{},
					"remote_illustration_enabled": false,
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	ctGroup, bodyGroup := readBG()
	if ctGroup != "image/png" || (!bytes.Equal(bodyGroup, imgA) && !bytes.Equal(bodyGroup, imgB)) {
		t.Fatalf("group default background ct=%q len=%d did not match dirA", ctGroup, len(bodyGroup))
	}

	if err := application.settings.Replace(map[string]pluginconfig.Layers{
		"logier.illustration": {
			Defaults: map[string]any{
				"illustration_dir":            dirB,
				"sources":                     []string{},
				"illustration_urls":           []string{},
				"remote_illustration_enabled": false,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	ct3, body3 := readBG()
	if ct3 != "image/png" || !bytes.Equal(body3, imgC) {
		t.Fatalf("reloaded background ct=%q len=%d, want imgC (len=%d)", ct3, len(body3), len(imgC))
	}

	if err := application.settings.Replace(map[string]pluginconfig.Layers{
		"logier.illustration": {
			Defaults: map[string]any{
				"illustration_dir":            emptyDir,
				"sources":                     []string{},
				"illustration_urls":           []string{},
				"remote_illustration_enabled": false,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	ctFallback, bodyFallback := readBG()
	if ctFallback != "image/webp" || len(bodyFallback) < 12 || string(bodyFallback[0:4]) != "RIFF" {
		t.Fatalf("empty pool fallback ct=%q len=%d, want embedded webp", ctFallback, len(bodyFallback))
	}
}

func TestDiagnosticConfigUsesEffectiveTokens(t *testing.T) {
	cfg := controlTestConfig(t)
	cfg.OneBot.URL = "ws://127.0.0.1:1234"
	cfg.OneBot.AccessToken = "replace-with-onebot-access-token"
	a := &App{cfg: cfg}
	if d := a.diagnosticConfig(); !d.Forward || d.TokenConfigured {
		t.Fatal("placeholder accepted")
	}
	a.cfg.OneBot.URL = ""
	a.cfg.OneBot.ReverseWS.Enabled = true
	a.cfg.OneBot.ReverseWS.AccessToken = "test-only"
	if d := a.diagnosticConfig(); d.Forward || !d.Reverse || !d.TokenConfigured {
		t.Fatal("reverse token not recognized")
	}
}
