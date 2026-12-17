package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
)

func TestPortableTemplateBootsInSetupMode(t *testing.T) {
	t.Setenv(noBrowserEnv, "")
	t.Setenv("OTONASHI_MIAO_RESOURCE_ROOT", "")
	t.Setenv("OTONASHI_MIAO_LIANGSHI_CALC", "")
	t.Setenv("OTONASHI_MEMES_EMBED_SERVER", "")
	t.Setenv("OTONASHI_CONTROL_TOKEN", "")

	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg, created, err := config.LoadOrCreate(path)
	if err != nil || !created {
		t.Fatalf("LoadOrCreate() created=%v err=%v", created, err)
	}
	if !cfg.NeedsSetup() || !cfg.Control.Enabled || cfg.OneBot.AccessToken != "" {
		t.Fatalf("portable template cfg = control %+v onebot token %q", cfg.Control, cfg.OneBot.AccessToken)
	}
	cfg.Control.Listen = "127.0.0.1:0"
	cfg.Storage.Path = filepath.Join(sqliteTempDir(t), "plugin-state.sqlite")
	cfg.Render.URL = "http://127.0.0.1:1"
	cfg.Render.MaxRetries = 0
	cfg.Render.RetryBackoff = time.Millisecond
	withOfflineMemes(t, &cfg)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("setup-mode Validate() error = %v", err)
	}

	opened := make(chan string, 1)
	application, err := NewWith(cfg, Options{
		DisableBuiltinDebug:       true,
		TriggerStatsFlushInterval: -1,
		ConfigPath:                path,
		OpenBrowser: func(target string) error {
			opened <- target
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()
	if len(application.accounts.clients) != 0 {
		t.Fatalf("setup mode assembled %d OneBot clients, want 0", len(application.accounts.clients))
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- application.Run(ctx) }()

	var link string
	select {
	case link = <-opened:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("setup login link was never opened")
	}
	address := application.ControlAddr()
	if address == "" || !strings.HasPrefix(address, "127.0.0.1:") {
		cancel()
		t.Fatalf("control address = %q", address)
	}
	prefix := "http://" + address + "/#code="
	if !strings.HasPrefix(link, prefix) {
		cancel()
		t.Fatalf("setup login link = %q, want prefix %q", link, prefix)
	}
	code := strings.TrimPrefix(link, prefix)
	if len(code) < 16 {
		cancel()
		t.Fatalf("one-time code = %q, want a long random code", code)
	}

	response, err := http.Get("http://" + address + "/")
	if err != nil {
		cancel()
		t.Fatalf("control root: %v", err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("control root status = %d", response.StatusCode)
	}

	body, _ := json.Marshal(map[string]string{"code": code})
	login, err := http.Post("http://"+address+"/api/auth/login", "application/json", bytes.NewReader(body))
	if err != nil {
		cancel()
		t.Fatalf("control login: %v", err)
	}
	var loginPayload struct {
		Authenticated bool `json:"authenticated"`
	}
	if err := json.NewDecoder(login.Body).Decode(&loginPayload); err != nil {
		login.Body.Close()
		cancel()
		t.Fatalf("decode login response: %v", err)
	}
	login.Body.Close()
	if login.StatusCode != http.StatusOK || !loginPayload.Authenticated {
		cancel()
		t.Fatalf("login status=%d payload=%+v", login.StatusCode, loginPayload)
	}

	if stats := application.accounts.Stats(); stats.Connected || stats.ConnectTotal != 0 {
		cancel()
		t.Fatalf("setup mode touched OneBot: %+v", stats)
	}
	if snapshot := application.statusSnapshot(); snapshot.OneBot.Connected {
		cancel()
		t.Fatal("setup mode status reported a connected OneBot")
	}

	cancel()
	select {
	case runErr := <-done:
		if runErr != nil {
			t.Fatalf("setup mode Run() error = %v", runErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("setup mode Run did not return after cancellation")
	}
	if address := application.ControlAddr(); address != "" {
		t.Fatalf("control address after Run = %q", address)
	}
	if err := application.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func TestSetupWizardFileStoreEndToEnd(t *testing.T) {
	t.Setenv(noBrowserEnv, "")
	t.Setenv("OTONASHI_MIAO_RESOURCE_ROOT", "")
	t.Setenv("OTONASHI_MIAO_LIANGSHI_CALC", "")
	t.Setenv("OTONASHI_MEMES_EMBED_SERVER", "")
	t.Setenv("OTONASHI_CONTROL_TOKEN", "")

	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg, created, err := config.LoadOrCreate(path)
	if err != nil || !created {
		t.Fatalf("LoadOrCreate() created=%v err=%v", created, err)
	}
	originalToken := cfg.Control.Token
	cfg.Control.Listen = "127.0.0.1:0"
	cfg.Storage.Path = filepath.Join(sqliteTempDir(t), "plugin-state.sqlite")
	cfg.Render.URL = "http://127.0.0.1:1"
	cfg.Render.MaxRetries = 0
	cfg.Render.RetryBackoff = time.Millisecond
	withOfflineMemes(t, &cfg)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("setup-mode Validate() error = %v", err)
	}

	opened := make(chan string, 1)
	application, err := NewWith(cfg, Options{
		DisableBuiltinDebug:       true,
		TriggerStatsFlushInterval: -1,
		ConfigPath:                path,
		OpenBrowser: func(target string) error {
			opened <- target
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- application.Run(ctx) }()

	var link string
	select {
	case link = <-opened:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("setup login link was never opened")
	}
	address := application.ControlAddr()
	prefix := "http://" + address + "/#code="
	if address == "" || !strings.HasPrefix(link, prefix) {
		cancel()
		t.Fatalf("setup link = %q, address = %q", link, address)
	}
	code := strings.TrimPrefix(link, prefix)

	jar, err := cookiejar.New(nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	loginBody, _ := json.Marshal(map[string]string{"code": code})
	loginRequest, err := http.NewRequest(http.MethodPost, "http://"+address+"/api/auth/login", bytes.NewReader(loginBody))
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	loginRequest.Header.Set("Content-Type", "application/json")
	login, err := client.Do(loginRequest)
	if err != nil {
		cancel()
		t.Fatalf("control login: %v", err)
	}
	loginPayload, _ := io.ReadAll(login.Body)
	login.Body.Close()
	if login.StatusCode != http.StatusOK || !strings.Contains(string(loginPayload), `"authenticated":true`) {
		cancel()
		t.Fatalf("login status=%d body=%s", login.StatusCode, loginPayload)
	}

	setupURL := "http://" + address + "/api/system/setup"
	getResponse, err := client.Get(setupURL)
	if err != nil {
		cancel()
		t.Fatalf("GET /api/system/setup: %v", err)
	}
	getBody, _ := io.ReadAll(getResponse.Body)
	getResponse.Body.Close()
	if getResponse.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("GET setup status=%d body=%s", getResponse.StatusCode, getBody)
	}
	var before struct {
		OneBotURL      string `json:"onebot_url"`
		HasAccessToken bool   `json:"has_access_token"`
		RenderURL      string `json:"render_url"`
		NeedsSetup     bool   `json:"needs_setup"`
	}
	if err := json.Unmarshal(getBody, &before); err != nil {
		cancel()
		t.Fatalf("decode GET setup: %v body=%s", err, getBody)
	}
	if !before.NeedsSetup || before.HasAccessToken || before.OneBotURL != "ws://127.0.0.1:3001/" || before.RenderURL != "http://127.0.0.1:8080" {
		cancel()
		t.Fatalf("GET setup = %+v body=%s", before, getBody)
	}

	putPayload, _ := json.Marshal(map[string]string{
		"onebot_url":   "ws://127.0.0.1:3005/",
		"access_token": "wizard-bot-secret",
		"render_url":   "http://127.0.0.1:18080",
	})
	putRequest, err := http.NewRequest(http.MethodPut, setupURL, bytes.NewReader(putPayload))
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	putRequest.Header.Set("Content-Type", "application/json")
	putRequest.Header.Set("X-Otonashi-Control", "1")
	putRequest.Header.Set("Origin", "http://"+address)
	putResponse, err := client.Do(putRequest)
	if err != nil {
		cancel()
		t.Fatalf("PUT /api/system/setup: %v", err)
	}
	putBody, _ := io.ReadAll(putResponse.Body)
	putResponse.Body.Close()
	if putResponse.StatusCode != http.StatusOK || !strings.Contains(string(putBody), `"ok":true`) {
		cancel()
		t.Fatalf("PUT setup status=%d body=%s", putResponse.StatusCode, putBody)
	}
	if strings.Contains(string(putBody), "wizard-bot-secret") {
		cancel()
		t.Fatal("PUT response leaked the OneBot access token")
	}

	cancel()
	select {
	case runErr := <-done:
		if runErr != nil {
			t.Fatalf("setup mode Run() error = %v", runErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("setup mode Run did not return after cancellation")
	}

	reloaded, err := config.Load(path)
	if err != nil {
		t.Fatalf("reload saved config: %v", err)
	}
	if reloaded.OneBot.URL != "ws://127.0.0.1:3005/" || reloaded.OneBot.AccessToken != "wizard-bot-secret" ||
		reloaded.Render.URL != "http://127.0.0.1:18080" {
		t.Fatalf("saved config values = onebot %q token %q render %q", reloaded.OneBot.URL, reloaded.OneBot.AccessToken, reloaded.Render.URL)
	}
	if reloaded.NeedsSetup() {
		t.Fatal("saved config still reports setup mode")
	}
	if reloaded.Control.Token != originalToken || !reloaded.Control.Enabled || reloaded.Control.Listen != "127.0.0.1:6060" {
		t.Fatalf("setup save changed control section: %+v", reloaded.Control)
	}
	if reloaded.Storage.Path != "data/plugin-state.sqlite" {
		t.Fatalf("setup save changed storage.path = %q", reloaded.Storage.Path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{
		"# Otonashi 首次启动配置模板",
		"# 主人权限",
		`path: "data/plugin-state.sqlite"`,
		"Otonashi 首次启动配置模板",
		"request_timeout: 30s",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("saved config lost comment/field %q:\n%s", want, text)
		}
	}
}

func TestSetupBrowserRespectsEnvAndWarnOnlyOnFailure(t *testing.T) {
	t.Setenv("OTONASHI_MIAO_RESOURCE_ROOT", "")
	t.Setenv("OTONASHI_MIAO_LIANGSHI_CALC", "")
	t.Setenv("OTONASHI_MEMES_EMBED_SERVER", "")
	cfg := statusTestConfig(t, "http://127.0.0.1:1")
	cfg.OneBot.AccessToken = ""
	cfg.Control = config.Control{Enabled: true, Listen: "127.0.0.1:0", Token: "setup-control-secret", SessionTTL: time.Minute}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if !cfg.NeedsSetup() {
		t.Fatal("config did not enter setup mode")
	}

	opened := make(chan string, 1)
	application, err := NewWith(cfg, Options{
		DisableBuiltinDebug:       true,
		TriggerStatsFlushInterval: -1,
		OpenBrowser: func(target string) error {
			opened <- target
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()

	t.Setenv(noBrowserEnv, "1")
	if err := application.startControlServer(); err != nil {
		t.Fatalf("startControlServer() error = %v", err)
	}
	if application.ControlAddr() == "" {
		t.Fatal("control plane did not bind in setup mode")
	}
	select {
	case target := <-opened:
		t.Fatalf("OTONASHI_NO_BROWSER=1 still opened %q", target)
	case <-time.After(100 * time.Millisecond):
	}
	if err := application.stopControlServer(); err != nil {
		t.Fatal(err)
	}

	// A failing browser hook is a warning only; the control plane stays up.
	t.Setenv(noBrowserEnv, "0")
	failed := make(chan struct{}, 1)
	application.openBrowser = func(string) error {
		failed <- struct{}{}
		return io.ErrClosedPipe
	}
	if err := application.startControlServer(); err != nil {
		t.Fatalf("startControlServer() with failing browser error = %v", err)
	}
	select {
	case <-failed:
	case <-time.After(2 * time.Second):
		t.Fatal("browser hook was not invoked")
	}
	if application.ControlAddr() == "" {
		t.Fatal("control plane stopped after browser failure")
	}
	if err := application.stopControlServer(); err != nil {
		t.Fatal(err)
	}
}
