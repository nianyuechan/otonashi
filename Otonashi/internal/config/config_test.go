package config

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadOrCreateWritesBootablePortableTemplate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.yaml")
	cfg, created, err := LoadOrCreate(path)
	if err != nil || !created {
		t.Fatalf("LoadOrCreate() created=%v error=%v", created, err)
	}
	if !cfg.Control.Enabled || cfg.Control.EffectiveListen() != "127.0.0.1:6060" {
		t.Fatalf("template control = %+v, want enabled on 127.0.0.1:6060", cfg.Control)
	}
	if len(cfg.Control.Token) != 64 {
		t.Fatalf("template control token length = %d, want 64 hex chars", len(cfg.Control.Token))
	}
	if _, err := hex.DecodeString(cfg.Control.Token); err != nil || strings.ToLower(cfg.Control.Token) != cfg.Control.Token {
		t.Fatalf("template control token = %q, want lowercase 32-byte hex", cfg.Control.Token)
	}
	if cfg.OneBot.AccessToken != "" {
		t.Fatalf("template onebot access_token = %q, want empty setup mode", cfg.OneBot.AccessToken)
	}
	if !cfg.NeedsSetup() {
		t.Fatal("fresh template did not report setup mode")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"Otonashi 首次启动配置模板",
		"access_token: \"\"",
		"http://127.0.0.1:8080",
		"path: \"data/plugin-state.sqlite\"",
		"request_timeout: 30s",
		"masters: {}",
		"主人权限",
		"enabled: true",
		`listen: "127.0.0.1:6060"`,
		`token: "` + cfg.Control.Token + `"`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("template missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, controlTokenPlaceholder) {
		t.Fatal("template still contains the control token placeholder")
	}

	// A second call loads the existing setup-mode file without rewriting it.
	again, rewrote, err := LoadOrCreate(path)
	if err != nil {
		t.Fatalf("second LoadOrCreate() error = %v", err)
	}
	if rewrote {
		t.Fatal("second LoadOrCreate() rewrote the portable template")
	}
	if again.Control.Token != cfg.Control.Token || !again.NeedsSetup() {
		t.Fatalf("reloaded template = %+v, want same token and setup mode", again)
	}

	// Every fresh template gets an independent random token.
	other, otherCreated, err := LoadOrCreate(filepath.Join(t.TempDir(), "config.yaml"))
	if err != nil || !otherCreated {
		t.Fatalf("second template created=%v error=%v", otherCreated, err)
	}
	if len(other.Control.Token) != 64 || other.Control.Token == cfg.Control.Token {
		t.Fatalf("fresh template tokens are not distinct random hex values: %q vs %q", other.Control.Token, cfg.Control.Token)
	}

	// Filling onebot.access_token leaves setup mode while preserving the rest.
	replaced := strings.Replace(text, `access_token: ""`, `access_token: "template-test-token"`, 1)
	if err := os.WriteFile(path, []byte(replaced), 0o600); err != nil {
		t.Fatal(err)
	}
	configured, createdAfter, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	if createdAfter {
		t.Fatal("LoadOrCreate() rewrote an existing config")
	}
	if configured.OneBot.AccessToken != "template-test-token" || configured.NeedsSetup() {
		t.Fatalf("configured template = %+v, want token and no setup mode", configured)
	}
}

func TestSetupModeValidationAndNeedsSetup(t *testing.T) {
	setup := Default()
	setup.Control.Enabled = true
	setup.Control.Token = strings.Repeat("a", 64)
	setup.OneBot.AccessToken = ""
	if err := setup.Validate(); err != nil {
		t.Fatalf("setup-mode Validate() error = %v", err)
	}
	if !setup.NeedsSetup() {
		t.Fatal("control-enabled empty token did not report setup mode")
	}

	// Control disabled keeps the strict token requirement.
	disabled := Default()
	if err := disabled.Validate(); err == nil || !strings.Contains(err.Error(), "access_token is required") {
		t.Fatalf("control-disabled Validate() error = %v, want access_token requirement", err)
	}
	if disabled.NeedsSetup() {
		t.Fatal("control-disabled config reported setup mode")
	}

	// A configured token ends setup mode.
	ready := setup
	ready.OneBot.AccessToken = "bot-token"
	if err := ready.Validate(); err != nil {
		t.Fatalf("configured Validate() error = %v", err)
	}
	if ready.NeedsSetup() {
		t.Fatal("configured config still reported setup mode")
	}

	// Control enabled still requires a control token.
	noControlToken := setup
	noControlToken.Control.Token = ""
	t.Setenv(ControlTokenEnv, "")
	if err := noControlToken.Validate(); err == nil || !strings.Contains(err.Error(), "control.token is required") {
		t.Fatalf("missing control token Validate() error = %v", err)
	}

	// Multi-account tokens also end setup mode.
	multi := setup
	multi.OneBot.Accounts = []OneBotAccount{{SelfID: 10001, AccessToken: "account-token"}}
	multi.OneBot.DefaultAccount = 10001
	if err := multi.Validate(); err != nil {
		t.Fatalf("multi-account setup Validate() error = %v", err)
	}
	if multi.NeedsSetup() {
		t.Fatal("multi-account tokens still reported setup mode")
	}

	// Bad OneBot URL/token fields still fail even in setup mode.
	badURL := setup
	badURL.OneBot.URL = "http://127.0.0.1:3001"
	if err := badURL.Validate(); err == nil {
		t.Fatal("setup mode accepted a non-websocket OneBot URL")
	}
}

func TestGenerateControlTokenEncoding(t *testing.T) {
	first, err := generateControlToken()
	if err != nil {
		t.Fatal(err)
	}
	second, err := generateControlToken()
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 64 || len(second) != 64 || first == second {
		t.Fatalf("generated tokens = %q, %q; want distinct 64-char hex", first, second)
	}
	if _, err := hex.DecodeString(first); err != nil {
		t.Fatal(err)
	}
}

func TestLoadOrCreateDoesNotOverwriteExistingConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	original := "onebot:\n  access_token: existing-token\nstorage:\n  path: state.sqlite\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, created, err := LoadOrCreate(path)
	if err != nil || created {
		t.Fatalf("LoadOrCreate() created=%v error=%v", created, err)
	}
	if cfg.OneBot.AccessToken != "existing-token" {
		t.Fatal("existing config was not loaded")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != original {
		t.Fatal("LoadOrCreate() overwrote an existing config")
	}
}

func TestLoadOneBotLegacySingleConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.yaml")
	document := "onebot:\n  url: ws://127.0.0.1:3001/\n  access_token: legacy-token\nstorage:\n  path: state.sqlite\n"
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	connections := cfg.OneBot.Connections()
	if len(connections) != 1 {
		t.Fatalf("legacy connections = %d, want 1", len(connections))
	}
	if connections[0].URL != "ws://127.0.0.1:3001/" || connections[0].AccessToken != "legacy-token" || connections[0].SelfID != 0 {
		t.Fatalf("legacy connection = %+v", connections[0])
	}
}

func TestLoadOneBotMultiAccountConnections(t *testing.T) {
	path := filepath.Join(t.TempDir(), "accounts.yaml")
	document := `
onebot:
  url: ws://127.0.0.1:3001/
  access_token: inherited-token
  accounts:
    - self_id: 10001
      url: ws://127.0.0.1:31001/
    - self_id: 10002
    - self_id: 10003
      access_token: account-token
  default_account: 10001
storage:
  path: state.sqlite
`
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	connections := cfg.OneBot.Connections()
	if len(connections) != 3 {
		t.Fatalf("account connections = %d, want 3", len(connections))
	}
	want := []OneBotConnection{
		{SelfID: 10001, URL: "ws://127.0.0.1:31001/", AccessToken: "inherited-token"},
		{SelfID: 10002, URL: "ws://127.0.0.1:3001/", AccessToken: "inherited-token"},
		{SelfID: 10003, URL: "ws://127.0.0.1:3001/", AccessToken: "account-token"},
	}
	for i := range want {
		if connections[i] != want[i] {
			t.Fatalf("connection[%d] = %+v, want %+v", i, connections[i], want[i])
		}
	}
	if cfg.OneBot.DefaultAccount != 10001 {
		t.Fatalf("default_account = %d, want 10001", cfg.OneBot.DefaultAccount)
	}
}

func TestLoadOneBotAccountsRejectsDuplicateAndInvalid(t *testing.T) {
	base := `
onebot:
  access_token: shared-token
  accounts:
%s
  default_account: %d
storage:
  path: state.sqlite
`
	for _, testCase := range []struct {
		name           string
		entries        string
		defaultAccount int64
		want           string
	}{
		{
			name:    "duplicate self id",
			entries: "    - self_id: 10001\n    - self_id: 10001\n",
			want:    "duplicate self_id",
		},
		{
			name:    "negative self id",
			entries: "    - self_id: -1\n",
			want:    "self_id must be non-negative",
		},
		{
			name:           "unknown default",
			entries:        "    - self_id: 10001\n",
			defaultAccount: 10002,
			want:           "default_account 10002",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "invalid.yaml")
			document := fmt.Sprintf(base, testCase.entries, testCase.defaultAccount)
			if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(path); err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("Load() error = %v, want substring %q", err, testCase.want)
			}
		})
	}
}

func TestDefaultRequestTimeoutAllowsImageUpload(t *testing.T) {
	if got := Default().OneBot.RequestTimeout; got != 30*time.Second {
		t.Fatalf("default onebot.request_timeout = %s, want 30s", got)
	}
}

func TestLoadExample(t *testing.T) {
	cfg, err := Load("../../config.example.yaml")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.OneBot.URL != "ws://127.0.0.1:3001/" {
		t.Fatalf("unexpected URL %q", cfg.OneBot.URL)
	}
	if cfg.OneBot.AccessToken != "replace-with-onebot-access-token" {
		t.Fatal("example no longer contains the documented placeholder")
	}
	if cfg.OneBot.RequestTimeout != 30*time.Second || cfg.OneBot.HeartbeatInterval != 20*time.Second {
		t.Fatalf("durations were not decoded: %+v", cfg.OneBot)
	}
	if cfg.Log.Level != "info" || cfg.Debug.Reply != DefaultDebugReply {
		t.Fatalf("unexpected log/debug config: %+v", cfg)
	}
	if cfg.Render.URL != "http://127.0.0.1:8080" || cfg.Render.Timeout != 15*time.Second || cfg.Render.MaxRetries != 1 || cfg.Render.RetryBackoff != 100*time.Millisecond || cfg.Render.MaxConcurrent != 4 || cfg.Render.FallbackText != "图片暂时不可用" {
		t.Fatalf("unexpected render config: %+v", cfg.Render)
	}
	if cfg.Storage.Backend != "sqlite" || cfg.Storage.Path != "data/plugin-state.sqlite" || cfg.Storage.Redis.MaxRetries != 2 {
		t.Fatalf("unexpected storage config: %+v", cfg.Storage)
	}
	if cfg.Dispatch.MaxConcurrent != 256 || cfg.Dispatch.HandlerTimeout != 30*time.Second {
		t.Fatalf("unexpected dispatch config: %+v", cfg.Dispatch)
	}
	if cfg.Plugins.EmojiLibraryRoot != "" {
		t.Fatalf("example enabled an optional emoji library: %q", cfg.Plugins.EmojiLibraryRoot)
	}
	// The example documents the custom image command slice with an empty, valid
	// default list, so an operator starts from a no-command state rather than an
	// invalid one.
	customAPI, ok := cfg.Plugins.Settings["logier.customapi"]
	if !ok {
		t.Fatal("example no longer documents logier.customapi")
	}
	commands, ok := customAPI.Defaults["commands"]
	if !ok {
		t.Fatal("example customapi defaults have no commands field")
	}
	if list, ok := commands.([]any); !ok || len(list) != 0 {
		t.Fatalf("example customapi commands = %#v, want an empty list", commands)
	}
	if enabled, ok := customAPI.Defaults["enabled"].(bool); !ok || !enabled {
		t.Fatalf("example customapi enabled = %#v, want true", customAPI.Defaults["enabled"])
	}
	rconsole, ok := cfg.Plugins.Settings["rconsole"]
	if !ok {
		t.Fatal("example no longer documents rconsole")
	}
	if enabled, ok := rconsole.Defaults["enabled"].(bool); !ok || !enabled {
		t.Fatalf("example rconsole enabled = %#v, want true", rconsole.Defaults["enabled"])
	}
	if sendVideo, ok := rconsole.Defaults["send_video"].(bool); !ok || !sendVideo {
		t.Fatalf("example rconsole send_video = %#v, want true", rconsole.Defaults["send_video"])
	}
	if maxVideo, ok := rconsole.Defaults["max_video_mb"].(int); !ok || maxVideo != 70 {
		t.Fatalf("example rconsole max_video_mb = %#v, want 70", rconsole.Defaults["max_video_mb"])
	}
	webpageSettings, ok := cfg.Plugins.Settings["webpage"]
	if !ok {
		t.Fatal("example no longer documents webpage")
	}
	if enabled, ok := webpageSettings.Defaults["enabled"].(bool); !ok || enabled {
		t.Fatalf("example webpage enabled = %#v, want false", webpageSettings.Defaults["enabled"])
	}
	webpageAuto, ok := cfg.Plugins.Settings["webpage.auto"]
	if !ok {
		t.Fatal("example no longer documents webpage.auto")
	}
	if enabled, ok := webpageAuto.Defaults["enabled"].(bool); !ok || enabled {
		t.Fatalf("example webpage.auto enabled = %#v, want false", webpageAuto.Defaults["enabled"])
	}
	if masterOnly, ok := webpageAuto.Defaults["master_only"].(bool); !ok || !masterOnly {
		t.Fatalf("example webpage.auto master_only = %#v, want true", webpageAuto.Defaults["master_only"])
	}
	if mode, ok := webpageAuto.Defaults["mode"].(string); !ok || mode != "extract" {
		t.Fatalf("example webpage.auto mode = %#v, want extract", webpageAuto.Defaults["mode"])
	}
	if dedup, ok := webpageAuto.Defaults["dedup_seconds"].(int); !ok || dedup != 60 {
		t.Fatalf("example webpage.auto dedup_seconds = %#v, want 60", webpageAuto.Defaults["dedup_seconds"])
	}
	webpageGitHub, ok := cfg.Plugins.Settings["webpage.github"]
	if !ok {
		t.Fatal("example no longer documents webpage.github")
	}
	if enabled, ok := webpageGitHub.Defaults["enabled"].(bool); !ok || enabled {
		t.Fatalf("example webpage.github enabled = %#v, want false", webpageGitHub.Defaults["enabled"])
	}
	if masterOnly, ok := webpageGitHub.Defaults["master_only"].(bool); !ok || !masterOnly {
		t.Fatalf("example webpage.github master_only = %#v, want true", webpageGitHub.Defaults["master_only"])
	}
	if proxyURL, ok := webpageGitHub.Defaults["proxy_url"].(string); !ok || proxyURL != "" {
		t.Fatalf("example webpage.github proxy_url = %#v, want empty", webpageGitHub.Defaults["proxy_url"])
	}
	if maxRunes, ok := webpageGitHub.Defaults["max_text_runes"].(int); !ok || maxRunes != 260 {
		t.Fatalf("example webpage.github max_text_runes = %#v, want 260", webpageGitHub.Defaults["max_text_runes"])
	}
	if replyErrors, ok := webpageGitHub.Defaults["reply_errors"].(bool); !ok || replyErrors {
		t.Fatalf("example webpage.github reply_errors = %#v, want false", webpageGitHub.Defaults["reply_errors"])
	}
	if includeURL, ok := webpageGitHub.Defaults["include_url"].(bool); !ok || includeURL {
		t.Fatalf("example webpage.github include_url = %#v, want false", webpageGitHub.Defaults["include_url"])
	}
}

func TestLoadEmojiLibraryRoot(t *testing.T) {
	root := filepath.ToSlash(t.TempDir())
	path := filepath.Join(t.TempDir(), "emoji-library.yaml")
	document := fmt.Sprintf("onebot:\n  access_token: emoji-library-config-token\nstorage:\n  path: %q\nplugins:\n  emoji_library_root: %q\n",
		filepath.ToSlash(filepath.Join(t.TempDir(), "state.sqlite")), root)
	if err := os.WriteFile(path, []byte(document), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Plugins.EmojiLibraryRoot != root {
		t.Fatalf("emoji_library_root = %q, want %q", cfg.Plugins.EmojiLibraryRoot, root)
	}

	for _, testCase := range []struct {
		name string
		root string
		want string
	}{
		{"relative", "relative/library", "must be an absolute local directory"},
		{"padded", " " + root + " ", "surrounding whitespace"},
		{"unc", `\\server\share`, "not a network or device path"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			cfg := Default()
			cfg.OneBot.AccessToken = "emoji-library-config-token"
			cfg.Storage.Path = filepath.Join(t.TempDir(), "state.sqlite")
			cfg.Plugins.EmojiLibraryRoot = testCase.root
			if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("Validate() error = %v, want %q", err, testCase.want)
			}
		})
	}
}

func TestStorageBackendKindNormalizesOneWay(t *testing.T) {
	for _, testCase := range []struct{ configured, want string }{
		{"", "sqlite"},
		{"sqlite", "sqlite"},
		{" SQLITE ", "sqlite"},
		{"redis", "redis"},
		{" redis ", "redis"},
		{"\tReDiS\n", "redis"},
	} {
		if kind := (Storage{Backend: testCase.configured}).BackendKind(); kind != testCase.want {
			t.Fatalf("BackendKind(%q) = %q, want %q", testCase.configured, kind, testCase.want)
		}
	}
}

func TestValidateAcceptsOnlyNormalizedStorageBackends(t *testing.T) {
	base := Default()
	base.OneBot.AccessToken = "unit-test-token"
	base.Storage.Path = filepath.Join(t.TempDir(), "state.sqlite")

	sqliteCfg := base
	sqliteCfg.Storage.Backend = " SQLITE "
	if err := sqliteCfg.Validate(); err != nil {
		t.Fatalf("padded sqlite backend rejected: %v", err)
	}

	redisCfg := base
	redisCfg.Storage.Backend = "\tReDiS\n"
	redisCfg.Storage.Redis = RedisStorage{Addr: "127.0.0.1:6379"}
	if err := redisCfg.Validate(); err != nil {
		t.Fatalf("padded redis backend rejected: %v", err)
	}

	unknown := base
	unknown.Storage.Backend = " mongo "
	if err := unknown.Validate(); err == nil || !strings.Contains(err.Error(), "storage.backend must be sqlite or redis") {
		t.Fatalf("Validate() error = %v, want an unknown-backend rejection", err)
	}
}

func TestValidateRedisStorage(t *testing.T) {
	cfg := Default()
	cfg.OneBot.AccessToken = "unit-test-token"
	cfg.Storage = Storage{Backend: "redis", Redis: RedisStorage{Addr: "127.0.0.1:6379", MaxRetries: 2}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, modify := range []func(*Config){
		func(c *Config) { c.Storage.Backend = "unknown" },
		func(c *Config) { c.Storage.Redis.Addr = "" },
		func(c *Config) { c.Storage.Redis.DB = -1 },
		func(c *Config) { c.Storage.Redis.MaxRetries = -1 },
	} {
		invalid := cfg
		modify(&invalid)
		if err := invalid.Validate(); err == nil {
			t.Fatal("invalid Redis storage accepted")
		}
	}
}

func TestLoadPluginPolicyAndValidateSubjects(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.yaml")
	data := []byte("onebot:\n  access_token: offline-test-token\nplugins:\n  masters:\n    10: [20, 21]\n  allowed_capabilities: [messages, render]\n  deny_users: [30]\n  allow_groups: [40]\n  cooldown: 2s\n")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	policy := cfg.Plugins.SDKPolicy()
	if len(policy.Masters[10]) != 2 || policy.Masters[10][0] != 20 || len(policy.AllowedCapabilities) != 2 || policy.DenyUsers[0] != 30 || policy.AllowGroups[0] != 40 || policy.Cooldown != 2*time.Second {
		t.Fatalf("policy = %+v", policy)
	}
	for _, modify := range []func(*Config){
		func(c *Config) { c.Plugins.Cooldown = -time.Second },
		func(c *Config) { c.Plugins.Masters = map[int64][]int64{0: {20}} },
		func(c *Config) { c.Plugins.Masters = map[int64][]int64{10: {-1}} },
		func(c *Config) { c.Plugins.AllowUsers = []int64{0} },
	} {
		invalid := cfg
		modify(&invalid)
		if err := invalid.Validate(); err == nil {
			t.Fatal("invalid plugin policy accepted")
		}
	}
}

func TestValidateRejectsMissingToken(t *testing.T) {
	cfg := Default()
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate() accepted an empty token")
	}
}

func TestValidateDispatchConcurrency(t *testing.T) {
	cfg := Default()
	cfg.OneBot.AccessToken = "unit-test-token"
	cfg.Dispatch.MaxConcurrent = 0
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate() accepted zero dispatch concurrency")
	}
	cfg.Dispatch.MaxConcurrent = 4097
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate() accepted dispatch concurrency above 4096")
	}
	cfg.Dispatch.MaxConcurrent = 512
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid dispatch concurrency rejected: %v", err)
	}
	cfg.Dispatch.QueueSize = 0
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate() accepted zero dispatch queue size")
	}
	cfg.Dispatch.QueueSize = 1<<20 + 1
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate() accepted dispatch queue size above 1048576")
	}
	cfg.Dispatch.QueueSize = 2048
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid dispatch queue size rejected: %v", err)
	}

	cfg.Dispatch.QueueSize = 1024
	cfg.Dispatch.HandlerTimeout = -time.Second
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate() accepted negative dispatch handler_timeout")
	}
	cfg.Dispatch.HandlerTimeout = 0
	if err := cfg.Validate(); err != nil {
		t.Fatalf("zero handler_timeout (use package default) rejected: %v", err)
	}
	cfg.Dispatch.HandlerTimeout = 30 * time.Second
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid dispatch handler_timeout rejected: %v", err)
	}
}

func TestValidateRejectsCredentialURL(t *testing.T) {
	cfg := Default()
	cfg.OneBot.AccessToken = "unit-test-token"
	cfg.OneBot.URL = "ws://user:secret@127.0.0.1:3001/"
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate() accepted credentials in the URL")
	}
}

func writeTempConfig(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestLoadRejectsUnknownTopLevelField 证明 KnownFields(true) 会拒绝顶层
// 未知字段，而不是静默忽略；错误信息必须能定位到具体字段名。
func TestLoadRejectsUnknownTopLevelField(t *testing.T) {
	data := `onebot:
  access_token: offline-test-token
storage:
  backend: sqlite
  path: data/plugin-state.sqlite
nonexistent_top_level: 1
`
	_, err := Load(writeTempConfig(t, data))
	if err == nil {
		t.Fatal("Load() accepted an unknown top-level field")
	}
	if !strings.Contains(err.Error(), "nonexistent_top_level") {
		t.Fatalf("error should name the unknown field, got: %v", err)
	}
}

// TestLoadRejectsUnknownNestedField 证明嵌套层级的未知字段同样被拒绝，
// 且错误信息能指出是哪一个子字段。
func TestLoadRejectsUnknownNestedField(t *testing.T) {
	data := `onebot:
  access_token: offline-test-token
  bogus_token: x
storage:
  backend: sqlite
  path: data/plugin-state.sqlite
`
	_, err := Load(writeTempConfig(t, data))
	if err == nil {
		t.Fatal("Load() accepted an unknown nested field")
	}
	if !strings.Contains(err.Error(), "bogus_token") {
		t.Fatalf("error should name the unknown nested field, got: %v", err)
	}
}

// TestDecodeKeepsDefaultsWhenOmitted 证明合法配置里缺省的字段仍取 Default()
// 值，而不是被零值覆盖。
func TestDecodeKeepsDefaultsWhenOmitted(t *testing.T) {
	data := `onebot:
  access_token: offline-test-token
storage:
  backend: sqlite
  path: data/plugin-state.sqlite
`
	cfg, err := Load(writeTempConfig(t, data))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	def := Default()
	if cfg.OneBot.URL != def.OneBot.URL || cfg.OneBot.RequestTimeout != def.OneBot.RequestTimeout ||
		cfg.OneBot.HeartbeatInterval != def.OneBot.HeartbeatInterval ||
		cfg.OneBot.ReadLimit != def.OneBot.ReadLimit ||
		cfg.OneBot.Reconnect.Initial != def.OneBot.Reconnect.Initial ||
		cfg.OneBot.Reconnect.Max != def.OneBot.Reconnect.Max {
		t.Fatalf("OneBot defaults drifted: %+v", cfg.OneBot)
	}
	if cfg.Render != def.Render {
		t.Fatalf("Render defaults drifted: %+v", cfg.Render)
	}
	if cfg.Log.Level != def.Log.Level || cfg.Debug.Reply != def.Debug.Reply ||
		cfg.Dispatch.MaxConcurrent != def.Dispatch.MaxConcurrent ||
		cfg.Dispatch.HandlerTimeout != def.Dispatch.HandlerTimeout ||
		cfg.Storage.Backend != def.Storage.Backend || cfg.Storage.Path != def.Storage.Path {
		t.Fatalf("defaults drifted: %+v", cfg)
	}
}

// TestThreeStatesBoolDebugEnabled 钉住 bool 字段的三态解释：
// 缺省与显式 false 等价（都为 false）；显式 true 才开启。YAML 解码器无法
// 区分“没给”和“显式 false”，二者语义等同，这里不引入三态区分。
func TestThreeStatesBoolDebugEnabled(t *testing.T) {
	base := `onebot:
  access_token: offline-test-token
storage:
  backend: sqlite
  path: data/plugin-state.sqlite
`
	missing, err := Load(writeTempConfig(t, base))
	if err != nil {
		t.Fatal(err)
	}
	if missing.Debug.Enabled {
		t.Fatal("缺省 debug.enabled 必须为 false")
	}

	explicitFalse, err := Load(writeTempConfig(t, base+"debug:\n  enabled: false\n"))
	if err != nil {
		t.Fatal(err)
	}
	if explicitFalse.Debug.Enabled {
		t.Fatal("显式 false 的 debug.enabled 必须为 false")
	}
	if missing.Debug.Enabled != explicitFalse.Debug.Enabled {
		t.Fatal("缺省与显式 false 不等价")
	}

	explicitTrue, err := Load(writeTempConfig(t, base+"debug:\n  enabled: true\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !explicitTrue.Debug.Enabled {
		t.Fatal("显式 true 的 debug.enabled 必须为 true")
	}
}

// TestThreeStatesStringToken 钉住字符串字段的三态：缺省与显式空串都为空，
// 都会被校验拒绝；只有显式非空才通过。
func TestThreeStatesStringToken(t *testing.T) {
	base := `storage:
  backend: sqlite
  path: data/plugin-state.sqlite
`
	missing, err := Load(writeTempConfig(t, base))
	if err == nil {
		t.Fatal("缺省 access_token 必须被拒绝")
	}
	if missing.OneBot.AccessToken != "" {
		t.Fatal("缺省 token 必须解析为空串")
	}

	explicitEmpty, err := Load(writeTempConfig(t, "onebot:\n  access_token: \"\"\n"+base))
	if err == nil {
		t.Fatal("显式空串 access_token 必须被拒绝")
	}
	if explicitEmpty.OneBot.AccessToken != "" {
		t.Fatal("显式空串 token 必须解析为空串")
	}

	explicitSet, err := Load(writeTempConfig(t, "onebot:\n  access_token: offline-test-token\n"+base))
	if err != nil {
		t.Fatalf("显式非空 token 必须通过: %v", err)
	}
	if explicitSet.OneBot.AccessToken != "offline-test-token" {
		t.Fatalf("token = %q", explicitSet.OneBot.AccessToken)
	}
}

// TestThreeStatesIntDispatch 钉住整数字段的三态：缺省取默认 256；显式 0
// 覆盖默认值并被正数校验拒绝；显式合法值通过。
func TestThreeStatesIntDispatch(t *testing.T) {
	base := `onebot:
  access_token: offline-test-token
storage:
  backend: sqlite
  path: data/plugin-state.sqlite
`
	missing, err := Load(writeTempConfig(t, base))
	if err != nil {
		t.Fatal(err)
	}
	if missing.Dispatch.MaxConcurrent != 256 {
		t.Fatalf("缺省 dispatch.max_concurrent = %d, want 256", missing.Dispatch.MaxConcurrent)
	}

	explicitZero, err := Load(writeTempConfig(t, base+"dispatch:\n  max_concurrent: 0\n"))
	if err == nil {
		t.Fatal("显式 0 的 max_concurrent 必须被拒绝")
	}
	if explicitZero.Dispatch.MaxConcurrent != 0 {
		t.Fatal("显式 0 必须覆盖默认值")
	}

	explicitSet, err := Load(writeTempConfig(t, base+"dispatch:\n  max_concurrent: 512\n"))
	if err != nil {
		t.Fatalf("显式 512 必须通过: %v", err)
	}
	if explicitSet.Dispatch.MaxConcurrent != 512 {
		t.Fatalf("max_concurrent = %d", explicitSet.Dispatch.MaxConcurrent)
	}
}

func TestValidateRejectsQueryToken(t *testing.T) {
	for _, raw := range []string{
		"ws://127.0.0.1:3001/?access_token=secret",
		"ws://127.0.0.1:3001/?Token=secret",
		"ws://127.0.0.1:3001/?password=secret",
	} {
		cfg := Default()
		cfg.OneBot.AccessToken = "unit-test-token"
		cfg.OneBot.URL = raw
		if err := cfg.Validate(); err == nil {
			t.Fatalf("Validate() accepted query credentials in %q", raw)
		}
	}
}

func TestValidateOneBotReadLimit(t *testing.T) {
	for _, invalid := range []int64{-1, 0, MaxOneBotReadLimit + 1} {
		cfg := Default()
		cfg.OneBot.AccessToken = "unit-test-token"
		cfg.OneBot.ReadLimit = invalid
		if err := cfg.Validate(); err == nil {
			t.Fatalf("Validate() accepted read_limit=%d", invalid)
		}
	}
	cfg := Default()
	cfg.OneBot.AccessToken = "unit-test-token"
	cfg.OneBot.ReadLimit = 32 << 20
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() rejected valid read_limit: %v", err)
	}
}
