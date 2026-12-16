package control

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/observability"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestOverviewMasksAccountsAndReportsRenderProbe(t *testing.T) {
	catalog := newFakeCatalog()
	catalog.infos = []PluginInfo{{ID: "demo", Running: true}}
	settings := newFakeSettings()
	server := startTestServer(t, Options{
		Plugins:  catalog,
		Settings: settings,
		Status: func() observability.StatusSnapshot {
			return observability.StatusSnapshot{
				GeneratedAt: "2026-12-06T10:00:00Z", UptimeSeconds: 3,
				Plugins: observability.PluginStatus{Running: 1, IDs: []string{"demo"}},
				Dispatcher: observability.DispatcherStatus{
					DeliveredTotal: 9, DroppedTotal: 1, QueueDepth: 2, MessagesTotal: 4,
				},
				TriggerStats: observability.TriggerStatsStatus{
					TriggeredTotal: 7, Plugins: map[string]uint64{"demo": 7},
				},
			}
		},
		Accounts: func() []Account {
			return []Account{{AccountID: 123456789, Online: true}, {AccountID: 42, Online: false}}
		},
		RenderProbe: func(context.Context) error { return errors.New("down") },
	})
	client := sessionClient(t)
	result := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/overview", nil, bearer())
	if result.status != http.StatusOK {
		t.Fatalf("overview status = %d: %s", result.status, result.body)
	}
	accounts, _ := result.decoded["accounts"].([]any)
	if len(accounts) != 2 {
		t.Fatalf("accounts = %v", result.decoded["accounts"])
	}
	first, _ := accounts[0].(map[string]any)
	masked, _ := first["account_id"].(string)
	if masked == "123456789" || !strings.Contains(masked, "*") {
		t.Fatalf("account id not masked: %q", masked)
	}
	probe, _ := result.decoded["render_probe"].(map[string]any)
	if probe["ok"] != false {
		t.Fatalf("render probe = %v", probe)
	}
	dispatcher, _ := result.decoded["dispatcher"].(map[string]any)
	if dispatcher["messages_total"] != float64(4) || dispatcher["delivered_total"] != float64(9) {
		t.Fatalf("dispatcher counters = %v", dispatcher)
	}
	if strings.Contains(string(result.body), "123456789") {
		t.Fatal("overview leaked a full account id")
	}
}

func TestPluginsListExposesSharedConfigWithoutLifecycle(t *testing.T) {
	catalog := newFakeCatalog()
	catalog.infos = []PluginInfo{
		{ID: "demo", Running: true},
		{ID: "shared.asset", Kind: PluginKindShared, Description: "shared"},
	}
	catalog.schemas["shared.asset"] = sdk.ConfigSchema{Fields: []sdk.ConfigField{
		{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true},
	}}
	server := startTestServer(t, Options{Plugins: catalog, Settings: newFakeSettings()})
	client := sessionClient(t)
	list := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/plugins", nil, bearer())
	if list.status != http.StatusOK {
		t.Fatalf("plugins status = %d: %s", list.status, list.body)
	}
	plugins, _ := list.decoded["plugins"].([]any)
	var shared map[string]any
	for _, raw := range plugins {
		plugin, _ := raw.(map[string]any)
		if plugin["id"] == "shared.asset" {
			shared = plugin
		}
	}
	if shared == nil {
		t.Fatal("shared config entry missing from /api/plugins")
	}
	if shared["kind"] != PluginKindShared || shared["manageable_lifecycle"] != false {
		t.Fatalf("shared metadata = kind=%v lifecycle=%v", shared["kind"], shared["manageable_lifecycle"])
	}
	catalog.err = ErrLifecycleUnmanaged
	result := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/plugins/shared.asset/enable", nil, bearer())
	if result.status != http.StatusConflict {
		t.Fatalf("shared enable status = %d: %s", result.status, result.body)
	}
	body, _ := result.decoded["error"].(map[string]any)
	if body["code"] != "lifecycle_unmanaged" {
		t.Fatalf("shared enable code = %v", body["code"])
	}
}

func TestPluginsListAndConfigRoundTrip(t *testing.T) {
	catalog := newFakeCatalog()
	catalog.infos = []PluginInfo{
		{ID: "demo", Version: "1.0.0", Description: "Demo", Priority: 10, Running: true,
			Capabilities: []string{"messages"}, Tasks: 2,
			Rules: []RuleInfo{{ID: "demo.rule", Description: "rule", Event: "message", Pattern: "^demo$", Permission: sdk.PermissionMaster}}},
		{ID: "plain", Description: "no schema", Running: false},
	}
	catalog.schemas["demo"] = boolSchema()
	settings := newFakeSettings()
	settings.layers["demo"] = pluginconfig.Layers{
		Defaults: map[string]any{"enabled": true, "token": "real-secret", "legacy": map[string]any{"opaque": true}},
		User:     map[string]any{"level": 3},
		Groups:   map[string]map[string]any{"10": {"enabled": false}},
	}
	settings.layers["plain"] = pluginconfig.Layers{Defaults: map[string]any{"credential": "plain-secret"}}
	server := startTestServer(t, Options{Plugins: catalog, Settings: settings})
	client := sessionClient(t)

	list := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/plugins", nil, bearer())
	if list.status != http.StatusOK {
		t.Fatalf("plugins status = %d: %s", list.status, list.body)
	}
	items, _ := list.decoded["plugins"].([]any)
	if len(items) != 2 {
		t.Fatalf("plugins = %v", list.decoded["plugins"])
	}
	var demo map[string]any
	for _, item := range items {
		entry := item.(map[string]any)
		if entry["id"] == "demo" {
			demo = entry
		}
		if entry["id"] == "plain" {
			if entry["has_schema"] != false {
				t.Fatal("plain plugin reported a schema")
			}
			if fields, ok := entry["schema"].(map[string]any)["fields"].([]any); !ok || len(fields) != 0 {
				t.Fatalf("plain schema fields = %v", entry["schema"])
			}
		}
	}
	if demo == nil || demo["has_schema"] != true {
		t.Fatalf("demo entry = %v", demo)
	}
	if strings.Contains(string(list.body), "schema-default-secret") {
		t.Fatal("plugins response leaked a secret schema default")
	}
	if rules, _ := demo["rules"].([]any); len(rules) != 1 {
		t.Fatalf("demo rules = %v", demo["rules"])
	}

	config := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/plugins/demo/config", nil, bearer())
	if config.status != http.StatusOK {
		t.Fatalf("config status = %d: %s", config.status, config.body)
	}
	if config.decoded["writable"] != true {
		t.Fatalf("writable = %v", config.decoded["writable"])
	}
	layers, _ := config.decoded["layers"].(map[string]any)
	defaults, _ := layers["defaults"].(map[string]any)
	if defaults["token"] != secretMask {
		t.Fatalf("secret not masked: %v", defaults["token"])
	}
	if defaults["enabled"] != true {
		t.Fatalf("enabled = %v", defaults["enabled"])
	}
	if _, ok := defaults["legacy"]; ok {
		t.Fatalf("opaque key must not be exposed by the config view: %v", defaults)
	}
	if strings.Contains(string(config.body), "opaque") {
		t.Fatal("config response exposed an undeclared setting value")
	}
	if strings.Contains(string(config.body), "real-secret") {
		t.Fatal("config response leaked the real secret")
	}
	if strings.Contains(string(config.body), "schema-default-secret") {
		t.Fatal("config response leaked a secret schema default")
	}

	saved := doRequest(t, client, http.MethodPut, baseURL(server)+"/api/plugins/demo/config", map[string]any{
		"defaults": map[string]any{"enabled": false, "token": "***", "level": 5},
		"groups":   map[string]any{"10": map[string]any{"enabled": true}},
	}, bearer())
	if saved.status != http.StatusOK {
		t.Fatalf("save status = %d: %s", saved.status, saved.body)
	}
	if saved.decoded["restart_required"] != false || saved.decoded["saved"] != true {
		t.Fatalf("save response = %v", saved.decoded)
	}
	savedLayers, ok := settings.savedLayers("demo")
	if !ok {
		t.Fatal("settings service did not receive a save")
	}
	if savedLayers.Defaults["enabled"] != false {
		t.Fatalf("enabled saved = %v", savedLayers.Defaults["enabled"])
	}
	if savedLayers.Defaults["token"] != "real-secret" {
		t.Fatalf("secret was overwritten: %v", savedLayers.Defaults["token"])
	}
	if value, ok := savedLayers.Defaults["level"].(int64); !ok || value != 5 {
		t.Fatalf("level saved = %#v", savedLayers.Defaults["level"])
	}
	if _, ok := savedLayers.Defaults["legacy"].(map[string]any); !ok {
		t.Fatalf("opaque key dropped on save: %v", savedLayers.Defaults)
	}
	if savedLayers.Groups["10"]["enabled"] != true {
		t.Fatalf("group layer = %v", savedLayers.Groups)
	}

	plain := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/plugins/plain/config", nil, bearer())
	if plain.status != http.StatusOK || plain.decoded["writable"] != false {
		t.Fatalf("plain config = %d %v", plain.status, plain.decoded)
	}
	if layers, _ := plain.decoded["layers"].(map[string]any); len(layers) != 0 {
		// A schemaless plugin has no declared safe field, so no layer may be
		// returned even if the file contains values.
		defaults, _ := layers["defaults"].(map[string]any)
		if len(defaults) != 0 {
			t.Fatalf("schemaless plugin exposed layers: %v", layers)
		}
	}
	if strings.Contains(string(plain.body), "plain-secret") {
		t.Fatal("schemaless plugin leaked an undeclared value")
	}
	missing := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/plugins/missing/config", nil, bearer())
	if missing.status != http.StatusNotFound {
		t.Fatalf("missing config = %d", missing.status)
	}
	writePlain := doRequest(t, client, http.MethodPut, baseURL(server)+"/api/plugins/plain/config", map[string]any{"defaults": map[string]any{"x": 1}}, bearer())
	if writePlain.status != http.StatusBadRequest || errorCode(writePlain.decoded) != "schema_unavailable" {
		t.Fatalf("plain save = %d %v", writePlain.status, writePlain.decoded)
	}
	writeMissing := doRequest(t, client, http.MethodPut, baseURL(server)+"/api/plugins/missing/config", map[string]any{}, bearer())
	if writeMissing.status != http.StatusNotFound {
		t.Fatalf("missing save = %d", writeMissing.status)
	}
}

func TestConfigPutRejectsInvalidValues(t *testing.T) {
	catalog := newFakeCatalog()
	catalog.infos = []PluginInfo{{ID: "demo"}}
	catalog.schemas["demo"] = boolSchema()
	settings := newFakeSettings()
	settings.layers["demo"] = pluginconfig.Layers{Defaults: map[string]any{"token": "real"}}
	server := startTestServer(t, Options{Plugins: catalog, Settings: settings})
	client := sessionClient(t)

	cases := []map[string]any{
		{"defaults": map[string]any{"unknown": 1}},
		{"defaults": map[string]any{"enabled": "yes"}},
		{"defaults": map[string]any{"level": 99}},
		{"defaults": map[string]any{"level": 1.5}},
		{"defaults": map[string]any{"mode": "c"}},
		{"defaults": map[string]any{"names": []any{"ok", 1}}},
		{"groups": map[string]any{"default:10": map[string]any{"enabled": true}}},
		{"defaults": map[string]any{"token": 123}},
	}
	for _, body := range cases {
		result := doRequest(t, client, http.MethodPut, baseURL(server)+"/api/plugins/demo/config", body, bearer())
		if result.status != http.StatusBadRequest || errorCode(result.decoded) != "invalid_settings" {
			t.Fatalf("body %v status = %d (%v)", body, result.status, result.decoded)
		}
	}
	if _, ok := settings.savedLayers("demo"); ok {
		t.Fatal("invalid settings reached the save path")
	}
}

func TestPluginConfigPutPromotesUserOverlayIntoDefaults(t *testing.T) {
	catalog := newFakeCatalog()
	catalog.infos = []PluginInfo{{ID: "demo"}}
	catalog.schemas["demo"] = promoteSettingsSchema()
	settings := newFakeSettings()
	settings.layers["demo"] = pluginconfig.Layers{
		Defaults: map[string]any{"enabled": false},
		User: map[string]any{
			"enabled":       true,
			"proxy_url":     "http://user:pass@proxy.example.com:8080",
			"avatar_source": "https://user:pass@example.com/img",
			"commands":      []any{"one"},
		},
	}
	server := startTestServer(t, Options{Plugins: catalog, Settings: settings})
	client := sessionClient(t)

	saved := doRequest(t, client, http.MethodPut, baseURL(server)+"/api/plugins/demo/config", map[string]any{
		"defaults": map[string]any{
			"enabled":       true,
			"proxy_url":     secretMask,
			"avatar_source": "https://***@example.com/img",
		},
		"promote_user_to_defaults": true,
	}, bearer())
	if saved.status != http.StatusOK {
		t.Fatalf("save status = %d: %s", saved.status, saved.body)
	}
	savedLayers, ok := settings.savedLayers("demo")
	if !ok {
		t.Fatal("settings service did not receive a save")
	}
	if savedLayers.Defaults["enabled"] != true {
		t.Fatalf("enabled saved = %v", savedLayers.Defaults["enabled"])
	}
	if savedLayers.Defaults["proxy_url"] != "http://user:pass@proxy.example.com:8080" {
		t.Fatalf("secret saved = %v", savedLayers.Defaults["proxy_url"])
	}
	if savedLayers.Defaults["avatar_source"] != "https://user:pass@example.com/img" {
		t.Fatalf("avatar_source saved = %v", savedLayers.Defaults["avatar_source"])
	}
	for _, key := range []string{"enabled", "proxy_url", "avatar_source"} {
		if _, ok := savedLayers.User[key]; ok {
			t.Fatalf("schema key %q survived in the user layer: %v", key, savedLayers.User)
		}
	}
	if _, ok := savedLayers.User["commands"]; !ok {
		t.Fatalf("opaque user key dropped: %v", savedLayers.User)
	}
	if _, ok := savedLayers.Defaults["commands"]; ok {
		t.Fatalf("opaque user key leaked into the defaults layer: %v", savedLayers.Defaults)
	}

	// The promoted overlay must not come back through the read path, and the
	// promoted secret must still be masked there.
	config := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/plugins/demo/config", nil, bearer())
	if config.status != http.StatusOK {
		t.Fatalf("config status = %d: %s", config.status, config.body)
	}
	layers, _ := config.decoded["layers"].(map[string]any)
	if user, _ := layers["user"].(map[string]any); len(user) != 0 {
		t.Fatalf("user layer still exposes values: %v", user)
	}
	defaults, _ := layers["defaults"].(map[string]any)
	if defaults["proxy_url"] != secretMask {
		t.Fatalf("proxy_url = %v", defaults["proxy_url"])
	}
	if strings.Contains(string(config.body), "user:pass") {
		t.Fatal("config response leaked an embedded credential")
	}
}

func TestPluginConfigPutRejectsMalformedPromoteRequests(t *testing.T) {
	catalog := newFakeCatalog()
	catalog.infos = []PluginInfo{{ID: "demo"}}
	catalog.schemas["demo"] = promoteSettingsSchema()
	settings := newFakeSettings()
	settings.layers["demo"] = pluginconfig.Layers{User: map[string]any{"enabled": true}}
	server := startTestServer(t, Options{Plugins: catalog, Settings: settings})
	client := sessionClient(t)

	cases := []map[string]any{
		{"promote_user_to_defaults": true},
		{"defaults": map[string]any{}, "user": map[string]any{}, "promote_user_to_defaults": true},
	}
	for _, body := range cases {
		result := doRequest(t, client, http.MethodPut, baseURL(server)+"/api/plugins/demo/config", body, bearer())
		if result.status != http.StatusBadRequest || errorCode(result.decoded) != "invalid_settings" {
			t.Fatalf("body %v = %d %v", body, result.status, result.decoded)
		}
		errorBody, _ := result.decoded["error"].(map[string]any)
		message, _ := errorBody["message"].(string)
		if !strings.Contains(message, "promote_user_to_defaults") {
			t.Fatalf("error message = %q", message)
		}
	}
	unknown := doRequest(t, client, http.MethodPut, baseURL(server)+"/api/plugins/demo/config",
		map[string]any{"nope": true}, bearer())
	if unknown.status != http.StatusBadRequest || errorCode(unknown.decoded) != "invalid_request" {
		t.Fatalf("unknown field = %d %v", unknown.status, unknown.decoded)
	}
	if _, ok := settings.savedLayers("demo"); ok {
		t.Fatal("malformed promote request reached the save path")
	}
}

func TestSystemConfigMasksSecrets(t *testing.T) {
	server := startTestServer(t, Options{SystemConfig: func() []SystemEntry {
		return []SystemEntry{
			{Key: "onebot.access_token", Value: "top-secret", Secret: true, RestartRequired: true},
			{Key: "control.enabled", Value: true, RestartRequired: true},
			{Key: "plugins.settings", Value: 3},
		}
	}})
	client := sessionClient(t)
	result := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/system/config", nil, bearer())
	if result.status != http.StatusOK {
		t.Fatalf("system config status = %d: %s", result.status, result.body)
	}
	entries, _ := result.decoded["entries"].([]any)
	if len(entries) != 3 {
		t.Fatalf("entries = %v", result.decoded["entries"])
	}
	for _, item := range entries {
		entry := item.(map[string]any)
		if entry["key"] == "onebot.access_token" {
			if entry["value"] != secretMask || entry["secret"] != true {
				t.Fatalf("secret entry = %v", entry)
			}
		}
	}
	if strings.Contains(string(result.body), "top-secret") {
		t.Fatal("system config leaked a secret")
	}
	if result.decoded["restart_required_count"].(float64) != 2 {
		t.Fatalf("restart count = %v", result.decoded["restart_required_count"])
	}
}

func TestMethodMismatchReturns405(t *testing.T) {
	server := startTestServer(t, Options{})
	client := sessionClient(t)
	result := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/overview", nil, bearer())
	if result.status != http.StatusMethodNotAllowed {
		t.Fatalf("POST overview = %d, want 405", result.status)
	}
}

func TestBackgroundRequiresAuthenticationAndServesProvider(t *testing.T) {
	pngBytes := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00\x90wS\xde")
	server := startTestServer(t, Options{
		Background: func(context.Context) ([]byte, string, error) {
			return pngBytes, "IMAGE/PNG; charset=utf-8", nil
		},
	})
	client := sessionClient(t)

	unauth := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/background", nil, nil)
	if unauth.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated background status = %d, want 401", unauth.status)
	}
	assertSecurityHeaders(t, unauth.headers)

	// Cookie auth GET must succeed without requiring CSRF custom headers.
	login := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"token": testControlToken}, nil)
	if login.status != http.StatusOK {
		t.Fatalf("login = %d: %s", login.status, login.body)
	}
	bg := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/background?v=1", nil, nil)
	if bg.status != http.StatusOK {
		t.Fatalf("authenticated background = %d: %s", bg.status, bg.body)
	}
	if got := bg.headers.Get("Content-Type"); got != "image/png" {
		t.Fatalf("background content-type = %q, want image/png", got)
	}
	if got := bg.headers.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("background cache-control = %q, want no-store", got)
	}
	if !bytes.Equal(bg.body, pngBytes) {
		t.Fatalf("background payload len = %d, want %d", len(bg.body), len(pngBytes))
	}
	assertSecurityHeaders(t, bg.headers)

	head := doRequest(t, client, http.MethodHead, baseURL(server)+"/api/background", nil, bearer())
	if head.status != http.StatusOK || len(head.body) != 0 {
		t.Fatalf("HEAD background = %d len=%d", head.status, len(head.body))
	}
	if head.headers.Get("Content-Length") == "" {
		t.Fatal("HEAD background missing Content-Length")
	}
}

func TestBackgroundFallsBackToEmbeddedAssetOnMissingOrUnsafeResult(t *testing.T) {
	cases := []struct {
		name string
		fn   func(context.Context) ([]byte, string, error)
	}{
		{name: "nil provider", fn: nil},
		{name: "error provider", fn: func(context.Context) ([]byte, string, error) {
			return nil, "", errors.New("empty")
		}},
		{name: "unsafe svg mime", fn: func(context.Context) ([]byte, string, error) {
			return []byte("<svg></svg>"), "image/svg+xml", nil
		}},
		{name: "unsafe html mime", fn: func(context.Context) ([]byte, string, error) {
			return []byte("<html></html>"), "text/html", nil
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := startTestServer(t, Options{Background: tc.fn})
			client := sessionClient(t)
			bg := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/background", nil, bearer())
			if bg.status != http.StatusOK {
				t.Fatalf("fallback status = %d", bg.status)
			}
			if got := bg.headers.Get("Content-Type"); got != "image/webp" {
				t.Fatalf("fallback content-type = %q, want image/webp", got)
			}
			if len(bg.body) < 12 || string(bg.body[0:4]) != "RIFF" || string(bg.body[8:12]) != "WEBP" {
				t.Fatalf("fallback payload is not embedded control-bg.webp (len=%d)", len(bg.body))
			}
		})
	}
}

func TestHostEndpointRequiresAuthenticationAndExposesNoHostIdentity(t *testing.T) {
	server := startTestServer(t, Options{Plugins: newFakeCatalog(), Settings: newFakeSettings()})
	client := sessionClient(t)

	unauthenticated := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/host", nil, nil)
	if unauthenticated.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/host status = %d: %s", unauthenticated.status, unauthenticated.body)
	}

	result := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/host", nil, bearer())
	if result.status != http.StatusOK {
		t.Fatalf("/api/host status = %d: %s", result.status, result.body)
	}
	if got := result.headers.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("cache-control = %q, want no-store", got)
	}
	cpu, _ := result.decoded["cpu"].(map[string]any)
	if cpu == nil {
		t.Fatalf("/api/host missing cpu: %s", result.body)
	}
	cores, _ := cpu["logical_cores"].(float64)
	if cores <= 0 {
		t.Fatalf("logical cores = %v", cpu["logical_cores"])
	}
	if _, ok := cpu["per_core_percent"].([]any); !ok {
		t.Fatalf("per core percent missing: %v", cpu["per_core_percent"])
	}
	memory, _ := result.decoded["memory"].(map[string]any)
	if memory == nil {
		t.Fatalf("/api/host missing memory: %s", result.body)
	}
	total, _ := memory["total_bytes"].(float64)
	if total <= 0 {
		t.Fatalf("total memory = %v", memory["total_bytes"])
	}
	process, _ := result.decoded["process"].(map[string]any)
	if process == nil {
		t.Fatalf("/api/host missing process: %s", result.body)
	}
	pid, _ := process["pid"].(float64)
	if pid <= 0 {
		t.Fatalf("pid = %v", process["pid"])
	}
	if goroutines, _ := process["goroutines"].(float64); goroutines <= 0 {
		t.Fatalf("goroutines = %v", process["goroutines"])
	}
	if _, ok := result.decoded["sampled_at"].(string); !ok {
		t.Fatalf("sampled_at missing: %s", result.body)
	}

	hostname, _ := os.Hostname()
	if hostname != "" && strings.Contains(string(result.body), hostname) {
		t.Fatal("/api/host leaked the machine hostname")
	}
	executable, _ := os.Executable()
	if executable != "" && strings.Contains(string(result.body), executable) {
		t.Fatal("/api/host leaked the executable path")
	}
	lowered := strings.ToLower(string(result.body))
	for _, forbidden := range []string{"hostname", "username", "executable", "command_line"} {
		if strings.Contains(lowered, forbidden) {
			t.Fatalf("/api/host leaked %q", forbidden)
		}
	}
}

func TestOverviewCarriesTheSameHostView(t *testing.T) {
	server := startTestServer(t, Options{Plugins: newFakeCatalog(), Settings: newFakeSettings()})
	client := sessionClient(t)
	result := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/overview", nil, bearer())
	if result.status != http.StatusOK {
		t.Fatalf("overview status = %d: %s", result.status, result.body)
	}
	host, _ := result.decoded["host"].(map[string]any)
	if host == nil {
		t.Fatalf("/api/overview missing host: %s", result.body)
	}
	cpu, _ := host["cpu"].(map[string]any)
	if cpu == nil {
		t.Fatalf("/api/overview host missing cpu: %v", host)
	}
	if cores, _ := cpu["logical_cores"].(float64); cores <= 0 {
		t.Fatalf("overview host logical cores = %v", cpu["logical_cores"])
	}
}
