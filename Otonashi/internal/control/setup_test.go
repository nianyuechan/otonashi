package control

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
)

const setupConfigYAML = `# top comment stays
onebot:
  # onebot url comment stays
  url: "ws://127.0.0.1:3001/" # trailing url comment
  # token comment stays
  access_token: "original-secret-token"
  request_timeout: 30s
render:
  url: "http://127.0.0.1:8080"
  timeout: 15s
control:
  enabled: false
  listen: "127.0.0.1:6060"
  token: "keep-control-token"
dispatch:
  max_concurrent: 64
log:
  level: info
storage:
  backend: sqlite
  path: state.sqlite
`

func configLoadForTest(path string) (map[string]any, error) {
	loaded, err := config.Load(path)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"onebot.url":              loaded.OneBot.URL,
		"onebot.access_token":     loaded.OneBot.AccessToken,
		"render.url":              loaded.Render.URL,
		"control.token":           loaded.Control.Token,
		"control.enabled":         loaded.Control.Enabled,
		"dispatch.max_concurrent": loaded.Dispatch.MaxConcurrent,
		"log.level":               loaded.Log.Level,
		"storage.path":            loaded.Storage.Path,
	}, nil
}

func TestReadSetupConfigWhitelistsAndNeverExposesToken(t *testing.T) {
	path := writeConfig(t, setupConfigYAML)
	store := NewFileStore(path)
	config, err := store.ReadSetupConfig()
	if err != nil {
		t.Fatalf("ReadSetupConfig: %v", err)
	}
	if config.OneBotURL != "ws://127.0.0.1:3001/" || !config.HasAccessToken || config.RenderURL != "http://127.0.0.1:8080" || config.NeedsSetup {
		t.Fatalf("setup config = %+v", config)
	}
	encoded, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "original-secret-token") || strings.Contains(string(encoded), `"access_token"`) {
		t.Fatalf("setup JSON leaked token material: %s", encoded)
	}
	var keys map[string]any
	if err := json.Unmarshal(encoded, &keys); err != nil {
		t.Fatal(err)
	}
	if len(keys) != 4 || keys["onebot_url"] == nil || keys["render_url"] == nil || keys["has_access_token"] != true || keys["needs_setup"] != false {
		t.Fatalf("setup JSON shape = %s", encoded)
	}

	emptyToken := writeConfig(t, strings.Replace(setupConfigYAML, `access_token: "original-secret-token"`, `access_token: ""`, 1))
	config, err = NewFileStore(emptyToken).ReadSetupConfig()
	if err != nil {
		t.Fatal(err)
	}
	if config.HasAccessToken || !config.NeedsSetup {
		t.Fatalf("empty-token config = %+v", config)
	}

	partial := writeConfig(t, "onebot:\n  access_token: secret\n")
	config, err = NewFileStore(partial).ReadSetupConfig()
	if err != nil {
		t.Fatal(err)
	}
	if config.OneBotURL != "" || config.RenderURL != "" || !config.HasAccessToken || !config.NeedsSetup {
		t.Fatalf("partial config = %+v", config)
	}

	for name, candidate := range map[string]*FileStore{
		"nil store":  nil,
		"unset path": NewFileStore(""),
	} {
		if _, err := candidate.ReadSetupConfig(); !errors.Is(err, ErrNoConfigFile) {
			t.Fatalf("%s ReadSetupConfig err = %v, want ErrNoConfigFile", name, err)
		}
		if err := candidate.SaveSetupConfig(context.Background(), SetupConfigInput{
			OneBotURL: "ws://127.0.0.1:3001/", AccessToken: "x", RenderURL: "http://127.0.0.1:8080",
		}); !errors.Is(err, ErrNoConfigFile) {
			t.Fatalf("%s SaveSetupConfig err = %v, want ErrNoConfigFile", name, err)
		}
	}
}

func TestSaveSetupConfigUpdatesNodeTreePreservesCommentsAndBackup(t *testing.T) {
	path := writeConfig(t, setupConfigYAML)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	store := NewFileStore(path)
	if err := store.SaveSetupConfig(context.Background(), SetupConfigInput{
		OneBotURL:   "wss://bot.example.invalid:443/ws",
		AccessToken: "replacement-secret-token",
		RenderURL:   "https://render.example.invalid:8443/base",
	}); err != nil {
		t.Fatalf("SaveSetupConfig: %v", err)
	}
	updated, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(updated)
	for _, comment := range []string{
		"# top comment stays",
		"# onebot url comment stays",
		"# trailing url comment",
		"# token comment stays",
	} {
		if !strings.Contains(text, comment) {
			t.Fatalf("comment %q lost:\n%s", comment, text)
		}
	}
	if strings.Contains(text, "keep-control-token") == false {
		t.Fatalf("control.token lost: %s", text)
	}
	loaded, err := configLoadForTest(path)
	if err != nil {
		t.Fatalf("written config invalid: %v\n%s", err, text)
	}
	if loaded["onebot.url"] != "wss://bot.example.invalid:443/ws" ||
		loaded["onebot.access_token"] != "replacement-secret-token" ||
		loaded["render.url"] != "https://render.example.invalid:8443/base" {
		t.Fatalf("updated fields = %#v", loaded)
	}
	if loaded["control.token"] != "keep-control-token" || loaded["control.enabled"] != false ||
		loaded["dispatch.max_concurrent"] != 64 || loaded["log.level"] != "info" || loaded["storage.path"] != "state.sqlite" {
		t.Fatalf("unrelated fields changed: %#v", loaded)
	}
	backup, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if string(backup) != string(original) {
		t.Fatal("backup is not the exact previous file")
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp-") {
			t.Fatalf("temporary file left behind: %s", entry.Name())
		}
	}

	// Empty access_token keeps the stored token and its comment untouched.
	if err := store.SaveSetupConfig(context.Background(), SetupConfigInput{
		OneBotURL: "ws://127.0.0.1:3002/", AccessToken: "  ", RenderURL: "http://127.0.0.1:8081",
	}); err != nil {
		t.Fatalf("keep-token save: %v", err)
	}
	kept, err := configLoadForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	if kept["onebot.access_token"] != "replacement-secret-token" || kept["onebot.url"] != "ws://127.0.0.1:3002/" || kept["render.url"] != "http://127.0.0.1:8081" {
		t.Fatalf("keep-token fields = %#v", kept)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(current), "# token comment stays") {
		t.Fatalf("token comment lost on keep-token save:\n%s", current)
	}
	readBack, err := store.ReadSetupConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !readBack.HasAccessToken || readBack.OneBotURL != "ws://127.0.0.1:3002/" || readBack.NeedsSetup {
		t.Fatalf("read back = %+v", readBack)
	}

	// Missing render section is created while other content stays.
	minimal := writeConfig(t, "# minimal\nonebot:\n  url: \"ws://127.0.0.1:3001/\"\n  access_token: \"minimal-token\"\n")
	if err := NewFileStore(minimal).SaveSetupConfig(context.Background(), SetupConfigInput{
		OneBotURL: "ws://127.0.0.1:3003/", AccessToken: "", RenderURL: "http://127.0.0.1:8082",
	}); err != nil {
		t.Fatalf("minimal save: %v", err)
	}
	minimalLoaded, err := configLoadForTest(minimal)
	if err != nil {
		t.Fatalf("minimal config invalid: %v", err)
	}
	if minimalLoaded["render.url"] != "http://127.0.0.1:8082" || minimalLoaded["onebot.url"] != "ws://127.0.0.1:3003/" || minimalLoaded["onebot.access_token"] != "minimal-token" {
		t.Fatalf("minimal fields = %#v", minimalLoaded)
	}
	minimalText, _ := os.ReadFile(minimal)
	if !strings.Contains(string(minimalText), "# minimal") {
		t.Fatalf("minimal comment lost:\n%s", minimalText)
	}
}

func TestSaveSetupConfigRejectsInvalidInputWithoutTouchingFile(t *testing.T) {
	path := writeConfig(t, setupConfigYAML)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	store := NewFileStore(path)
	valid := SetupConfigInput{OneBotURL: "ws://127.0.0.1:3001/", AccessToken: "token", RenderURL: "http://127.0.0.1:8080"}
	cases := []struct {
		name  string
		input SetupConfigInput
	}{
		{"empty onebot", SetupConfigInput{OneBotURL: "", AccessToken: "t", RenderURL: valid.RenderURL}},
		{"http onebot", SetupConfigInput{OneBotURL: "http://127.0.0.1:3001/", AccessToken: "t", RenderURL: valid.RenderURL}},
		{"ftp onebot", SetupConfigInput{OneBotURL: "ftp://127.0.0.1:3001/", AccessToken: "t", RenderURL: valid.RenderURL}},
		{"onebot without host", SetupConfigInput{OneBotURL: "ws://", AccessToken: "t", RenderURL: valid.RenderURL}},
		{"onebot credentials", SetupConfigInput{OneBotURL: "ws://user:pass@127.0.0.1:3001/", AccessToken: "t", RenderURL: valid.RenderURL}},
		{"empty render", SetupConfigInput{OneBotURL: valid.OneBotURL, AccessToken: "t", RenderURL: ""}},
		{"ws render", SetupConfigInput{OneBotURL: valid.OneBotURL, AccessToken: "t", RenderURL: "ws://127.0.0.1:8080"}},
		{"ftp render", SetupConfigInput{OneBotURL: valid.OneBotURL, AccessToken: "t", RenderURL: "ftp://127.0.0.1:8080"}},
		{"render credentials", SetupConfigInput{OneBotURL: valid.OneBotURL, AccessToken: "t", RenderURL: "http://user:pass@127.0.0.1:8080"}},
		{"token newline", SetupConfigInput{OneBotURL: valid.OneBotURL, AccessToken: "bad\ntoken", RenderURL: valid.RenderURL}},
		{"token control", SetupConfigInput{OneBotURL: valid.OneBotURL, AccessToken: "bad\x00token", RenderURL: valid.RenderURL}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			err := store.SaveSetupConfig(context.Background(), test.input)
			if !errors.Is(err, errSetupInvalid) {
				t.Fatalf("err = %v, want errSetupInvalid", err)
			}
			current, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(current) != string(original) {
				t.Fatal("rejected save changed config.yaml")
			}
			if _, statErr := os.Stat(path + ".bak"); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("rejected save created backup: %v", statErr)
			}
		})
	}

	// Cancelled context never writes.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := store.SaveSetupConfig(ctx, valid); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled save err = %v", err)
	}
	current, _ := os.ReadFile(path)
	if string(current) != string(original) {
		t.Fatal("cancelled save changed config.yaml")
	}

	// An existing empty token with an empty update is refused by the first-run
	// token validation without touching the file.
	emptyTokenPath := writeConfig(t, strings.Replace(setupConfigYAML, `access_token: "original-secret-token"`, `access_token: ""`, 1))
	emptyOriginal, _ := os.ReadFile(emptyTokenPath)
	if err := NewFileStore(emptyTokenPath).SaveSetupConfig(context.Background(), SetupConfigInput{
		OneBotURL: valid.OneBotURL, AccessToken: "", RenderURL: valid.RenderURL,
	}); !errors.Is(err, errSetupInvalid) {
		t.Fatalf("missing-token save err = %v, want errSetupInvalid", err)
	}
	emptyCurrent, _ := os.ReadFile(emptyTokenPath)
	if string(emptyCurrent) != string(emptyOriginal) {
		t.Fatal("refused save changed file with empty token")
	}
	if _, statErr := os.Stat(emptyTokenPath + ".bak"); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("refused save created backup: %v", statErr)
	}
}

func TestSetupConfigRejectsBlankFirstRunTokenAndKeepsExistingToken(t *testing.T) {
	t.Run("first run requires access token", func(t *testing.T) {
		path := writeConfig(t, strings.Replace(setupConfigYAML, `access_token: "original-secret-token"`, `access_token: ""`, 1))
		original, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		store := NewFileStore(path)
		err = store.SaveSetupConfig(context.Background(), SetupConfigInput{
			OneBotURL: "ws://127.0.0.1:3001/", AccessToken: "", RenderURL: "http://127.0.0.1:8080",
		})
		if !errors.Is(err, errSetupInvalid) || !strings.Contains(err.Error(), "首次配置必须填写 OneBot Access Token") {
			t.Fatalf("first-run blank token err = %v, want errSetupInvalid with first-run message", err)
		}
		after, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(after) != string(original) {
			t.Fatal("first-run blank token save changed config.yaml")
		}
		if _, statErr := os.Stat(path + ".bak"); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("first-run blank token save created backup: %v", statErr)
		}

		server := startTestServer(t, Options{FileStore: NewFileStore(path)})
		client := sessionClient(t)
		put := doRequest(t, client, http.MethodPut, baseURL(server)+"/api/system/setup", map[string]any{
			"onebot_url":   "ws://127.0.0.1:3001/",
			"access_token": "",
			"render_url":   "http://127.0.0.1:8080",
		}, bearer())
		if put.status != http.StatusBadRequest || errorCodeOf(put) != "invalid_setup" {
			t.Fatalf("PUT blank first-run token status=%d body=%s", put.status, put.body)
		}
		if !strings.Contains(string(put.body), "首次配置必须填写 OneBot Access Token") {
			t.Fatalf("PUT blank first-run token body = %s", put.body)
		}
		afterAPI, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(afterAPI) != string(original) {
			t.Fatal("API blank first-run token save changed config.yaml")
		}
	})

	t.Run("existing token is kept when update omits it", func(t *testing.T) {
		path := writeConfig(t, setupConfigYAML)
		store := NewFileStore(path)
		if err := store.SaveSetupConfig(context.Background(), SetupConfigInput{
			OneBotURL: "ws://127.0.0.1:3006/", AccessToken: "", RenderURL: "http://127.0.0.1:8086",
		}); err != nil {
			t.Fatalf("SaveSetupConfig() with existing token: %v", err)
		}
		loaded, err := configLoadForTest(path)
		if err != nil {
			t.Fatal(err)
		}
		if loaded["onebot.url"] != "ws://127.0.0.1:3006/" || loaded["onebot.access_token"] != "original-secret-token" ||
			loaded["render.url"] != "http://127.0.0.1:8086" {
			t.Fatalf("saved config = %#v, want kept token and updated urls", loaded)
		}
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(text), "original-secret-token") || !strings.Contains(string(text), "# token comment stays") {
			t.Fatalf("kept token or comment missing:\n%s", text)
		}
	})

	t.Run("numeric scalar tag is reset for string rewrite", func(t *testing.T) {
		numeric := strings.Replace(setupConfigYAML, `access_token: "original-secret-token"`, `access_token: 123456`, 1)
		path := writeConfig(t, numeric)
		store := NewFileStore(path)
		if err := store.SaveSetupConfig(context.Background(), SetupConfigInput{
			OneBotURL: "ws://127.0.0.1:3007/", AccessToken: "alpha-token", RenderURL: "http://127.0.0.1:8087",
		}); err != nil {
			t.Fatalf("numeric scalar SaveSetupConfig() error = %v", err)
		}
		loaded, err := configLoadForTest(path)
		if err != nil {
			t.Fatalf("config.Load after numeric scalar rewrite: %v", err)
		}
		if loaded["onebot.url"] != "ws://127.0.0.1:3007/" || loaded["onebot.access_token"] != "alpha-token" ||
			loaded["render.url"] != "http://127.0.0.1:8087" {
			t.Fatalf("saved config = %#v", loaded)
		}
		if _, statErr := os.Stat(path + ".bak"); statErr != nil {
			t.Fatalf("backup missing after numeric scalar rewrite: %v", statErr)
		}
	})
}

func TestSaveSetupConfigSerializesConcurrentWrites(t *testing.T) {
	path := writeConfig(t, setupConfigYAML)
	store := NewFileStore(path)
	var wg sync.WaitGroup
	urls := []string{"ws://127.0.0.1:3011/", "ws://127.0.0.1:3012/", "wss://127.0.0.1:3013/ws", "ws://127.0.0.1:3014/"}
	for _, url := range urls {
		url := url
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := store.SaveSetupConfig(context.Background(), SetupConfigInput{
				OneBotURL: url, AccessToken: "", RenderURL: "http://127.0.0.1:8080",
			}); err != nil {
				t.Errorf("concurrent save %s: %v", url, err)
			}
		}()
	}
	wg.Wait()
	loaded, err := configLoadForTest(path)
	if err != nil {
		t.Fatalf("concurrent final config invalid: %v", err)
	}
	finalURL, _ := loaded["onebot.url"].(string)
	matched := false
	for _, url := range urls {
		if finalURL == url {
			matched = true
		}
	}
	if !matched {
		t.Fatalf("final onebot.url = %q, want one of %v", finalURL, urls)
	}
	if loaded["control.token"] != "keep-control-token" {
		t.Fatalf("control.token changed: %#v", loaded)
	}
}

func TestSetupConfigAPIRequiresAuthAndNeverReturnsPlaintextToken(t *testing.T) {
	path := writeConfig(t, setupConfigYAML)
	server := startTestServer(t, Options{FileStore: NewFileStore(path)})
	client := sessionClient(t)
	target := baseURL(server) + "/api/system/setup"

	for _, method := range []string{http.MethodGet, http.MethodPut} {
		var body any
		if method == http.MethodPut {
			body = map[string]any{"onebot_url": "ws://127.0.0.1:3001/", "access_token": "x", "render_url": "http://127.0.0.1:8080"}
		}
		unauthorized := doRequest(t, client, method, target, body, nil)
		if unauthorized.status != http.StatusUnauthorized {
			t.Fatalf("%s unauthenticated status = %d body = %s", method, unauthorized.status, unauthorized.body)
		}
		if code := errorCodeOf(unauthorized); code != "unauthorized" {
			t.Fatalf("%s unauthenticated code = %q", method, code)
		}
		if strings.Contains(string(unauthorized.body), "original-secret-token") {
			t.Fatalf("%s 401 leaked token", method)
		}
	}

	get := doRequest(t, client, http.MethodGet, target, nil, bearer())
	if get.status != http.StatusOK {
		t.Fatalf("GET status = %d body = %s", get.status, get.body)
	}
	if strings.Contains(string(get.body), "original-secret-token") || strings.Contains(string(get.body), `"access_token":`) {
		t.Fatalf("GET leaked token material: %s", get.body)
	}
	if get.decoded["onebot_url"] != "ws://127.0.0.1:3001/" || get.decoded["render_url"] != "http://127.0.0.1:8080" ||
		get.decoded["has_access_token"] != true || get.decoded["needs_setup"] != false {
		t.Fatalf("GET setup body = %s", get.body)
	}

	put := doRequest(t, client, http.MethodPut, target, map[string]any{
		"onebot_url":   "wss://127.0.0.1:3001/ws",
		"access_token": "new-secret-token-123",
		"render_url":   "https://127.0.0.1:8443",
	}, bearer())
	if put.status != http.StatusOK {
		t.Fatalf("PUT status = %d body = %s", put.status, put.body)
	}
	if put.decoded["ok"] != true || put.decoded["restart_required"] != true || put.decoded["message"] != "配置已保存，请重启音无生效" {
		t.Fatalf("PUT response = %s", put.body)
	}
	if strings.Contains(string(put.body), "new-secret-token-123") {
		t.Fatalf("PUT response leaked token: %s", put.body)
	}
	loaded, err := configLoadForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded["onebot.url"] != "wss://127.0.0.1:3001/ws" || loaded["onebot.access_token"] != "new-secret-token-123" || loaded["render.url"] != "https://127.0.0.1:8443" {
		t.Fatalf("saved config = %#v", loaded)
	}
	if loaded["control.token"] != "keep-control-token" {
		t.Fatalf("control.token changed: %#v", loaded)
	}

	// Empty access_token over the API keeps the stored token.
	keep := doRequest(t, client, http.MethodPut, target, map[string]any{
		"onebot_url": "ws://127.0.0.1:3005/", "access_token": "", "render_url": "http://127.0.0.1:8085",
	}, bearer())
	if keep.status != http.StatusOK {
		t.Fatalf("keep-token PUT status = %d body = %s", keep.status, keep.body)
	}
	loaded, err = configLoadForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded["onebot.access_token"] != "new-secret-token-123" || loaded["onebot.url"] != "ws://127.0.0.1:3005/" {
		t.Fatalf("keep-token saved config = %#v", loaded)
	}

	// Invalid schemes and malformed requests are rejected without writing.
	before, _ := os.ReadFile(path)
	invalid := doRequest(t, client, http.MethodPut, target, map[string]any{
		"onebot_url": "http://127.0.0.1:3001/", "access_token": "x", "render_url": "http://127.0.0.1:8080",
	}, bearer())
	if invalid.status != http.StatusBadRequest || errorCodeOf(invalid) != "invalid_setup" {
		t.Fatalf("invalid PUT = %d body %s", invalid.status, invalid.body)
	}
	if !strings.Contains(string(invalid.body), "ws://") {
		t.Fatalf("invalid PUT message = %s", invalid.body)
	}
	badRender := doRequest(t, client, http.MethodPut, target, map[string]any{
		"onebot_url": "ws://127.0.0.1:3001/", "access_token": "x", "render_url": "ftp://127.0.0.1:8080",
	}, bearer())
	if badRender.status != http.StatusBadRequest || errorCodeOf(badRender) != "invalid_setup" {
		t.Fatalf("bad render PUT = %d body %s", badRender.status, badRender.body)
	}
	unknownField := doRequest(t, client, http.MethodPut, target, map[string]any{
		"onebot_url": "ws://127.0.0.1:3001/", "access_token": "x", "render_url": "http://127.0.0.1:8080", "control_token": "evil",
	}, bearer())
	if unknownField.status != http.StatusBadRequest || errorCodeOf(unknownField) != "invalid_request" {
		t.Fatalf("unknown field PUT = %d body %s", unknownField.status, unknownField.body)
	}
	badJSON := doRequest(t, client, http.MethodPut, target, "not-an-object", bearer())
	if badJSON.status != http.StatusBadRequest {
		t.Fatalf("bad JSON PUT = %d body %s", badJSON.status, badJSON.body)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Fatal("rejected API writes changed config.yaml")
	}
}

func TestSetupConfigAPIReturns503WithoutFileStore(t *testing.T) {
	for name, store := range map[string]*FileStore{"nil": nil, "empty path": NewFileStore("")} {
		t.Run(name, func(t *testing.T) {
			server := startTestServer(t, Options{FileStore: store})
			client := sessionClient(t)
			target := baseURL(server) + "/api/system/setup"
			get := doRequest(t, client, http.MethodGet, target, nil, bearer())
			if get.status != http.StatusServiceUnavailable {
				t.Fatalf("GET status = %d body = %s", get.status, get.body)
			}
			if code := errorCodeOf(get); code != "setup_unavailable" {
				t.Fatalf("GET error code = %q body = %s", code, get.body)
			}
			put := doRequest(t, client, http.MethodPut, target, map[string]any{
				"onebot_url": "ws://127.0.0.1:3001/", "access_token": "x", "render_url": "http://127.0.0.1:8080",
			}, bearer())
			if put.status != http.StatusServiceUnavailable {
				t.Fatalf("PUT status = %d body = %s", put.status, put.body)
			}
			if code := errorCodeOf(put); code != "setup_unavailable" {
				t.Fatalf("PUT error code = %q body = %s", code, put.body)
			}
			if !strings.HasPrefix(put.headers.Get("Content-Type"), "application/json") {
				t.Fatalf("503 content type = %q", put.headers.Get("Content-Type"))
			}
			if strings.Contains(string(get.body), "package control") || strings.Contains(string(put.body), "package control") {
				t.Fatal("503 response leaked internal details")
			}
		})
	}
}

func TestSetupConfigAPIMissingFileReturns503(t *testing.T) {
	path := filepath.Join(retryTempDir(t), "missing-config.yaml")
	server := startTestServer(t, Options{FileStore: NewFileStore(path)})
	client := sessionClient(t)
	get := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/system/setup", nil, bearer())
	if get.status != http.StatusServiceUnavailable || errorCodeOf(get) != "setup_unavailable" {
		t.Fatalf("missing-file GET = %d body %s", get.status, get.body)
	}
	put := doRequest(t, client, http.MethodPut, baseURL(server)+"/api/system/setup", map[string]any{
		"onebot_url": "ws://127.0.0.1:3001/", "access_token": "x", "render_url": "http://127.0.0.1:8080",
	}, bearer())
	if put.status != http.StatusServiceUnavailable || errorCodeOf(put) != "setup_unavailable" {
		t.Fatalf("missing-file PUT = %d body %s", put.status, put.body)
	}
}

func TestSetupWizardEmbeddedAssets(t *testing.T) {
	server := startTestServer(t, Options{})
	client := sessionClient(t)

	index := doRequest(t, client, http.MethodGet, baseURL(server)+"/", nil, nil)
	if index.status != http.StatusOK {
		t.Fatalf("index status = %d", index.status)
	}
	for _, want := range []string{`modulepreload`, `/assets/app-view-wizard.js`, `/assets/app.js`} {
		if !strings.Contains(string(index.body), want) {
			t.Fatalf("index missing %q", want)
		}
	}

	wizard := doRequest(t, client, http.MethodGet, baseURL(server)+"/assets/app-view-wizard.js", nil, nil)
	if wizard.status != http.StatusOK {
		t.Fatalf("wizard asset status = %d: %s", wizard.status, wizard.body)
	}
	if got := wizard.headers.Get("Content-Type"); !strings.HasPrefix(got, "text/javascript") {
		t.Fatalf("wizard content type = %q", got)
	}
	if wizard.headers.Get("ETag") == "" {
		t.Fatal("wizard asset missing ETag")
	}
	wizardBody := string(wizard.body)
	for _, want := range []string{
		"SETUP_PATH", "/api/system/setup", "needs_setup", "has_access_token",
		"setup-onebot-url", "setup-access-token", "setup-render-url",
		"DEFAULT_RENDER_URL", "http://127.0.0.1:8080", "wizard-save",
		"首次向导", "otonashi.exe",
	} {
		if !strings.Contains(wizardBody, want) {
			t.Fatalf("wizard script missing %q", want)
		}
	}
	for _, forbidden := range []string{"cdn.", "unpkg", "googleapis", "cdnjs", "jsdelivr", "cloudflare"} {
		if strings.Contains(wizardBody, forbidden) {
			t.Fatalf("wizard script contains forbidden external reference %q", forbidden)
		}
	}

	appJS := doRequest(t, client, http.MethodGet, baseURL(server)+"/assets/app.js", nil, nil)
	if appJS.status != http.StatusOK {
		t.Fatalf("app.js status = %d", appJS.status)
	}
	for _, want := range []string{
		"app-view-wizard.js", "loadWizard", "renderWizardView", "saveWizard",
		"首次向导", "data-view=\"wizard\"", "setup-banner", "wizard-save",
		"loadWizard({ render: false })", "state.view = 'wizard'",
	} {
		if !strings.Contains(string(appJS.body), want) {
			t.Fatalf("app.js missing wizard integration %q", want)
		}
	}
	appJSBody := string(appJS.body)
	if strings.Contains(appJSBody, "http://") || strings.Contains(appJSBody, "https://") {
		t.Fatal("app.js contains an external URL")
	}

	coreJS := doRequest(t, client, http.MethodGet, baseURL(server)+"/assets/app-core.js", nil, nil)
	if coreJS.status != http.StatusOK {
		t.Fatalf("app-core.js status = %d", coreJS.status)
	}
	for _, want := range []string{"wizard: { title: '首次向导'", "wizard: null", "wizard: '<svg"} {
		if !strings.Contains(string(coreJS.body), want) {
			t.Fatalf("app-core.js missing wizard contract %q", want)
		}
	}

	css := doRequest(t, client, http.MethodGet, baseURL(server)+"/assets/app.css", nil, nil)
	if css.status != http.StatusOK {
		t.Fatalf("app.css status = %d", css.status)
	}
	for _, want := range []string{".setup-banner", ".wizard-view", ".wizard-form", ".wizard-success", ".wizard-actions"} {
		if !strings.Contains(string(css.body), want) {
			t.Fatalf("app.css missing wizard rule %q", want)
		}
	}
}
