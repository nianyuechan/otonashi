package app

// control_save_test.go pins the real application path: two concurrent control
// plane PUTs for the same plugin, one editing defaults and one editing a group
// override, must both land in the persisted YAML file and in the hot-applied
// settings view.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
)

type controlSaveResult struct {
	status int
	body   string
}

func writeControlSaveConfig(t *testing.T, sqlitePath string) string {
	t.Helper()
	path := filepath.Join(retryTempDir(t), "control-save.yaml")
	document := fmt.Sprintf(`onebot:
  url: "ws://127.0.0.1:9/"
  access_token: "app-bot-secret"
storage:
  backend: sqlite
  path: %q
log:
  level: error
control:
  enabled: true
  listen: "127.0.0.1:0"
  token: "app-control-secret"
  session_ttl: 1m
`, filepath.ToSlash(sqlitePath))
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatalf("write control-save config: %v", err)
	}
	return path
}

// putControlConfig never touches *testing.T so goroutines can use it.
func putControlConfig(client *http.Client, target, body string) controlSaveResult {
	request, err := http.NewRequest(http.MethodPut, target, strings.NewReader(body))
	if err != nil {
		return controlSaveResult{body: err.Error()}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer app-control-secret")
	response, err := client.Do(request)
	if err != nil {
		return controlSaveResult{body: err.Error()}
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	return controlSaveResult{status: response.StatusCode, body: string(data)}
}

func writeControlPatchConfig(t *testing.T, sqlitePath string) string {
	t.Helper()
	path := filepath.Join(retryTempDir(t), "control-patch.yaml")
	document := fmt.Sprintf(`# control patch e2e comment
onebot:
  url: "ws://127.0.0.1:9/"
  access_token: "app-bot-secret"
storage:
  backend: sqlite
  path: %q
log:
  level: error
control:
  enabled: true
  listen: "127.0.0.1:0"
  token: "app-control-secret"
  session_ttl: 1m
plugins:
  settings:
    logier.illustration:
      defaults:
        illustration_dir: "./data/illustrations-base"
      groups:
        "30":
          avatar_enabled: false
`, filepath.ToSlash(sqlitePath))
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatalf("write control patch config: %v", err)
	}
	return path
}

func TestControlSaveGroupPatchesEndToEndPersistsAndRejectsStaleRevision(t *testing.T) {
	configPath := writeControlPatchConfig(t, filepath.Join(sqliteTempDir(t), "control-patch.sqlite"))
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	application, err := NewWith(cfg, Options{ConfigPath: configPath, DisableBuiltinDebug: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = application.Close() }()
	if err := application.startControlServer(); err != nil {
		t.Fatalf("start control server: %v", err)
	}
	const pluginID = "logier.illustration"
	target := "http://" + application.ControlAddr() + "/api/plugins/" + pluginID + "/config"
	client := &http.Client{Timeout: 10 * time.Second}

	getConfigRevision := func() uint64 {
		t.Helper()
		request, err := http.NewRequest(http.MethodGet, target, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer app-control-secret")
		response, err := client.Do(request)
		if err != nil {
			t.Fatalf("GET config: %v", err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusOK {
			t.Fatalf("GET config status = %d body = %s", response.StatusCode, body)
		}
		var decoded struct {
			Revision uint64 `json:"revision"`
		}
		if err := json.Unmarshal(body, &decoded); err != nil {
			t.Fatalf("decode config response: %v body=%s", err, body)
		}
		return decoded.Revision
	}

	revision := getConfigRevision()
	if revision == 0 {
		t.Fatal("initial settings revision is 0")
	}
	original, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(configPath + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("unexpected backup before any write: %v", err)
	}

	// A stale expected_revision is rejected with 409 and leaves the file
	// byte-identical without creating a backup or temp file.
	stale := putControlConfig(client, target, fmt.Sprintf(`{"group_patches":{"10":{"avatar_enabled":true}},"expected_revision":%d}`, revision-1))
	if stale.status != http.StatusConflict || !strings.Contains(stale.body, "revision_conflict") {
		t.Fatalf("stale save status=%d body=%s, want 409 revision_conflict", stale.status, stale.body)
	}
	afterStale, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterStale) != string(original) {
		t.Fatal("stale save modified the configuration file")
	}
	if _, err := os.Stat(configPath + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("stale save created a backup file: %v", err)
	}
	entries, err := os.ReadDir(filepath.Dir(configPath))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp-") {
			t.Fatalf("stale save left a temp file: %s", entry.Name())
		}
	}

	first := putControlConfig(client, target, fmt.Sprintf(`{"group_patches":{"10":{"avatar_enabled":true}},"expected_revision":%d}`, revision))
	if first.status != http.StatusOK {
		t.Fatalf("first group_patches save status=%d body=%s", first.status, first.body)
	}
	loaded, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("reload config after first patch: %v", err)
	}
	layers := loaded.Plugins.Settings[pluginID]
	if layers.Groups["10"]["avatar_enabled"] != true || layers.Groups["30"]["avatar_enabled"] != false {
		t.Fatalf("groups after first patch = %#v", layers.Groups)
	}
	if layers.Defaults["illustration_dir"] != "./data/illustrations-base" {
		t.Fatalf("defaults lost after patch: %#v", layers.Defaults)
	}
	disk, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(disk), "# control patch e2e comment") {
		t.Fatalf("comment lost after patch:\n%s", disk)
	}

	nextRevision := getConfigRevision()
	second := putControlConfig(client, target, fmt.Sprintf(`{"group_patches":{"20":{"avatar_enabled":true}},"expected_revision":%d}`, nextRevision))
	if second.status != http.StatusOK {
		t.Fatalf("second group_patches save status=%d body=%s", second.status, second.body)
	}
	finalCfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("reload config after second patch: %v", err)
	}
	finalLayers := finalCfg.Plugins.Settings[pluginID]
	if finalLayers.Groups["10"]["avatar_enabled"] != true || finalLayers.Groups["20"]["avatar_enabled"] != true || finalLayers.Groups["30"]["avatar_enabled"] != false {
		t.Fatalf("final groups = %#v, want 10/20 true and 30 false", finalLayers.Groups)
	}
	finalDisk, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(finalDisk), "# control patch e2e comment") {
		t.Fatalf("comment lost after second patch:\n%s", finalDisk)
	}
}

func TestControlSystemConfigUpdatesPluginSettingsCountAfterHotSave(t *testing.T) {
	configPath := writeControlSaveConfig(t, filepath.Join(sqliteTempDir(t), "control-settings-count.sqlite"))
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	application, err := NewWith(cfg, Options{ConfigPath: configPath, DisableBuiltinDebug: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = application.Close() }()
	if err := application.startControlServer(); err != nil {
		t.Fatalf("start control server: %v", err)
	}
	base := "http://" + application.ControlAddr()
	client := &http.Client{Timeout: 10 * time.Second}
	settingsCount := func() int {
		t.Helper()
		request, err := http.NewRequest(http.MethodGet, base+"/api/system/config", nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer app-control-secret")
		response, err := client.Do(request)
		if err != nil {
			t.Fatalf("GET system config: %v", err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusOK {
			t.Fatalf("GET system config status = %d body = %s", response.StatusCode, body)
		}
		var decoded struct {
			Entries []struct {
				Key   string `json:"key"`
				Value any    `json:"value"`
			} `json:"entries"`
		}
		if err := json.Unmarshal(body, &decoded); err != nil {
			t.Fatalf("decode system config: %v", err)
		}
		for _, entry := range decoded.Entries {
			if entry.Key == "plugins.settings" {
				number, ok := entry.Value.(float64)
				if !ok {
					t.Fatalf("plugins.settings value = %#v, want number", entry.Value)
				}
				return int(number)
			}
		}
		t.Fatalf("plugins.settings entry missing: %s", body)
		return -1
	}

	if got := settingsCount(); got != 0 {
		t.Fatalf("initial plugins.settings = %d, want 0", got)
	}
	target := base + "/api/plugins/logier.illustration/config"
	saved := putControlConfig(client, target, `{"defaults":{"illustration_dir":"./data/illustrations-hot"}}`)
	if saved.status != http.StatusOK {
		t.Fatalf("save status=%d body=%s", saved.status, saved.body)
	}
	if got := settingsCount(); got != 1 {
		t.Fatalf("plugins.settings after save = %d, want 1", got)
	}
	removed := putControlConfig(client, target, `{"defaults":{}}`)
	if removed.status != http.StatusOK {
		t.Fatalf("remove status=%d body=%s", removed.status, removed.body)
	}
	if got := settingsCount(); got != 0 {
		t.Fatalf("plugins.settings after removal = %d, want 0", got)
	}
}

func TestControlSaveSamePluginConcurrentRequestsKeepBothLayers(t *testing.T) {
	configPath := writeControlSaveConfig(t, filepath.Join(sqliteTempDir(t), "control-save.sqlite"))
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	application, err := NewWith(cfg, Options{ConfigPath: configPath, DisableBuiltinDebug: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = application.Close() }()
	if err := application.startControlServer(); err != nil {
		t.Fatalf("start control server: %v", err)
	}
	const pluginID = "logier.illustration"
	target := "http://" + application.ControlAddr() + "/api/plugins/" + pluginID + "/config"
	client := &http.Client{Timeout: 10 * time.Second}

	for round := 1; round <= 4; round++ {
		directory := fmt.Sprintf("./data/illustrations-round-%d", round)
		defaultsBody := fmt.Sprintf(`{"defaults":{"illustration_dir":%q}}`, directory)
		avatar := round%2 == 0
		groupsBody := fmt.Sprintf(`{"groups":{"10":{"avatar_enabled":%t}}}`, avatar)

		start := make(chan struct{})
		results := make(chan controlSaveResult, 2)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			results <- putControlConfig(client, target, defaultsBody)
		}()
		go func() {
			defer wg.Done()
			<-start
			results <- putControlConfig(client, target, groupsBody)
		}()
		close(start)
		wg.Wait()
		close(results)
		for result := range results {
			if result.status != http.StatusOK {
				t.Fatalf("round %d: save status = %d body = %s", round, result.status, result.body)
			}
		}

		layers, ok := application.settings.Layers(pluginID)
		if !ok {
			t.Fatalf("round %d: hot settings missing", round)
		}
		if layers.Defaults["illustration_dir"] != directory {
			t.Fatalf("round %d: defaults lost in memory: %#v", round, layers.Defaults)
		}
		if value, ok := layers.Groups["10"]["avatar_enabled"].(bool); !ok || value != avatar {
			t.Fatalf("round %d: groups lost in memory: %#v", round, layers.Groups)
		}

		onDisk, err := config.Load(configPath)
		if err != nil {
			t.Fatalf("round %d: reload persisted config: %v", round, err)
		}
		diskLayers := onDisk.Plugins.Settings[pluginID]
		if diskLayers.Defaults["illustration_dir"] != directory {
			t.Fatalf("round %d: defaults lost on disk: %#v", round, diskLayers.Defaults)
		}
		if value, ok := diskLayers.Groups["10"]["avatar_enabled"].(bool); !ok || value != avatar {
			t.Fatalf("round %d: groups lost on disk: %#v", round, diskLayers.Groups)
		}
	}
}
