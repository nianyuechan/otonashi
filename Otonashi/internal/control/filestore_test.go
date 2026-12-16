package control

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
)

const validConfigYAML = `# otonashi test config
onebot:
  access_token: "bot-token"
  url: "ws://127.0.0.1:3001/"
storage:
  backend: "sqlite"
  path: "state.sqlite"
# keep this comment above plugins
plugins:
  settings:
    other:
      user:
        keep: true
`

// retryTempDir is t.TempDir with a bounded retry and an explicit zero-entry
// assertion. On Windows RemoveAll can report "The directory is not empty"
// while a just-closed handle is still delete-pending, and the testing package
// only retries "Access is denied".
func retryTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "control-filestore-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for {
			err := os.RemoveAll(dir)
			if err == nil {
				break
			}
			if time.Now().After(deadline) {
				entries, _ := os.ReadDir(dir)
				t.Errorf("temp dir cleanup failed with %d entries remaining: %v", len(entries), err)
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("temp dir still present after cleanup: %v", err)
		}
	})
	return dir
}

func writeConfig(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(retryTempDir(t), "config.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRenameWithRetryRetriesTransientPermissionErrors(t *testing.T) {
	attempts := 0
	var sleeps []time.Duration
	err := renameWithRetryFunc("src", "dst", func(src, dst string) error {
		attempts++
		if attempts < 3 {
			return &os.LinkError{Op: "rename", Old: src, New: dst, Err: os.ErrPermission}
		}
		return nil
	}, func(delay time.Duration) {
		sleeps = append(sleeps, delay)
	})
	if err != nil {
		t.Fatalf("renameWithRetryFunc: %v", err)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
	wantSleeps := []time.Duration{25 * time.Millisecond, 50 * time.Millisecond}
	if len(sleeps) != len(wantSleeps) {
		t.Fatalf("sleeps = %v, want %v", sleeps, wantSleeps)
	}
	for i := range wantSleeps {
		if sleeps[i] != wantSleeps[i] {
			t.Fatalf("sleeps = %v, want %v", sleeps, wantSleeps)
		}
	}
}

func TestRenameWithRetryStopsAfterThreeRetries(t *testing.T) {
	attempts := 0
	var sleeps []time.Duration
	boom := &os.LinkError{Op: "rename", Old: "src", New: "dst", Err: os.ErrPermission}
	err := renameWithRetryFunc("src", "dst", func(string, string) error {
		attempts++
		return boom
	}, func(delay time.Duration) {
		sleeps = append(sleeps, delay)
	})
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("error = %v, want permission error", err)
	}
	if attempts != 1+len(renameRetryDelays) {
		t.Fatalf("attempts = %d, want %d", attempts, 1+len(renameRetryDelays))
	}
	if len(sleeps) != len(renameRetryDelays) || sleeps[0] != 25*time.Millisecond || sleeps[1] != 50*time.Millisecond || sleeps[2] != 100*time.Millisecond {
		t.Fatalf("sleeps = %v, want %v", sleeps, renameRetryDelays)
	}
}

func TestRenameWithRetryReturnsOtherErrorsImmediately(t *testing.T) {
	attempts := 0
	sleeps := 0
	boom := errors.New("disk full")
	err := renameWithRetryFunc("src", "dst", func(string, string) error {
		attempts++
		return boom
	}, func(time.Duration) {
		sleeps++
	})
	if !errors.Is(err, boom) {
		t.Fatalf("error = %v, want %v", err, boom)
	}
	if attempts != 1 || sleeps != 0 {
		t.Fatalf("attempts = %d sleeps = %d, want 1 and 0", attempts, sleeps)
	}
}

func TestRenameWithRetryTreatsWindowsSharingViolationAsTransient(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows sharing violation semantics")
	}
	attempts := 0
	err := renameWithRetryFunc("src", "dst", func(string, string) error {
		attempts++
		if attempts == 1 {
			return &os.LinkError{Op: "rename", Old: "src", New: "dst", Err: syscall.Errno(32)}
		}
		return nil
	}, func(time.Duration) {})
	if err != nil || attempts != 2 {
		t.Fatalf("err=%v attempts=%d, want nil and 2", err, attempts)
	}
}

func TestFileStoreWritesAtomicallyAndKeepsBackupAndComments(t *testing.T) {
	path := writeConfig(t, validConfigYAML)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	store := NewFileStore(path)
	var applied map[string]pluginconfig.Layers
	revision, err := store.SavePluginLayers(context.Background(), "demo", pluginconfig.Layers{
		Defaults: map[string]any{"enabled": true, "token": "real-secret"},
		Groups:   map[string]map[string]any{"10": {"enabled": false}},
	}, func(settings map[string]pluginconfig.Layers) (uint64, error) {
		applied = settings
		return 9, nil
	})
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if revision != 9 {
		t.Fatalf("revision = %d, want 9", revision)
	}
	if applied == nil {
		t.Fatal("apply callback was not called")
	}
	if applied["demo"].Defaults["token"] != "real-secret" {
		t.Fatalf("applied settings = %#v", applied["demo"])
	}
	if applied["other"].User["keep"] != true {
		t.Fatalf("other plugin lost: %#v", applied["other"])
	}
	updated, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(updated), "# keep this comment above plugins") {
		t.Fatalf("comment lost:\n%s", updated)
	}
	loaded, err := config.Load(path)
	if err != nil {
		t.Fatalf("written config is invalid: %v\n%s", err, updated)
	}
	if loaded.Plugins.Settings["demo"].Defaults["enabled"] != true {
		t.Fatalf("demo defaults = %#v", loaded.Plugins.Settings["demo"].Defaults)
	}
	if loaded.Plugins.Settings["other"].User["keep"] != true {
		t.Fatalf("other settings lost: %#v", loaded.Plugins.Settings)
	}
	backup, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if string(backup) != string(original) {
		t.Fatal("backup is not the previous clean file")
	}
}

func TestFileStoreRefusesInvalidSettingsWithoutTouchingFile(t *testing.T) {
	path := writeConfig(t, validConfigYAML)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	store := NewFileStore(path)
	called := false
	apply := func(map[string]pluginconfig.Layers) (uint64, error) {
		called = true
		return 1, nil
	}
	if _, err := store.SavePluginLayers(context.Background(), "demo", pluginconfig.Layers{
		Groups: map[string]map[string]any{"default:10": {"enabled": true}},
	}, apply); err == nil {
		t.Fatal("invalid group selector accepted")
	}
	if called {
		t.Fatal("apply ran for an invalid file")
	}
	if _, err := store.SavePluginLayers(context.Background(), "demo", pluginconfig.Layers{
		Defaults: map[string]any{"callback": func() {}},
	}, apply); err == nil {
		t.Fatal("non-serializable value accepted")
	}
	current, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(current) != string(original) {
		t.Fatal("invalid save changed the file")
	}
	if _, err := os.Stat(path + ".bak"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid save created a backup: %v", err)
	}
}

func TestFileStoreRestoresFileWhenApplyFails(t *testing.T) {
	path := writeConfig(t, validConfigYAML)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	store := NewFileStore(path)
	_, err = store.SavePluginLayers(context.Background(), "demo", pluginconfig.Layers{
		Defaults: map[string]any{"enabled": true},
	}, func(map[string]pluginconfig.Layers) (uint64, error) {
		return 0, errors.New("registry refused")
	})
	if err == nil || !strings.Contains(err.Error(), "registry refused") {
		t.Fatalf("apply error = %v", err)
	}
	current, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(current) != string(original) {
		t.Fatal("failed apply did not restore the previous file")
	}
}

func TestFileStoreWithoutPathRefusesWrites(t *testing.T) {
	store := NewFileStore("")
	if _, err := store.SavePluginLayers(context.Background(), "demo", pluginconfig.Layers{},
		func(map[string]pluginconfig.Layers) (uint64, error) { return 0, nil }); !errors.Is(err, ErrNoConfigFile) {
		t.Fatalf("empty path error = %v", err)
	}
	if _, err := store.SavePluginLayers(context.Background(), "demo", pluginconfig.Layers{},
		func(map[string]pluginconfig.Layers) (uint64, error) { return 0, nil }); !errors.Is(err, ErrNoConfigFile) {
		t.Fatalf("nil store error = %v", err)
	}
	var nilStore *FileStore
	if _, err := nilStore.SavePluginLayers(context.Background(), "demo", pluginconfig.Layers{},
		func(map[string]pluginconfig.Layers) (uint64, error) { return 0, nil }); !errors.Is(err, ErrNoConfigFile) {
		t.Fatalf("nil store error = %v", err)
	}
}

func TestFileStoreMissingFileReportsReadError(t *testing.T) {
	path := filepath.Join(retryTempDir(t), "missing.yaml")
	store := NewFileStore(path)
	if _, err := store.SavePluginLayers(context.Background(), "demo", pluginconfig.Layers{},
		func(map[string]pluginconfig.Layers) (uint64, error) { return 0, nil }); err == nil {
		t.Fatal("missing file accepted")
	}
}

func TestFileStoreCreatesPluginsSectionWhenMissing(t *testing.T) {
	path := writeConfig(t, "onebot:\n  access_token: \"bot-token\"\nstorage:\n  path: state.sqlite\n")
	store := NewFileStore(path)
	if _, err := store.SavePluginLayers(context.Background(), "demo", pluginconfig.Layers{
		Defaults: map[string]any{"enabled": true},
	}, func(settings map[string]pluginconfig.Layers) (uint64, error) {
		if settings["demo"].Defaults["enabled"] != true {
			t.Fatalf("settings = %#v", settings)
		}
		return 2, nil
	}); err != nil {
		t.Fatalf("save: %v", err)
	}
	loaded, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Plugins.Settings["demo"].Defaults["enabled"] != true {
		t.Fatalf("plugins.settings missing: %#v", loaded.Plugins.Settings)
	}
}

func TestFileStoreRemovesPluginWhenLayersBecomeEmpty(t *testing.T) {
	path := writeConfig(t, validConfigYAML)
	store := NewFileStore(path)
	if _, err := store.SavePluginLayers(context.Background(), "other", pluginconfig.Layers{},
		func(settings map[string]pluginconfig.Layers) (uint64, error) {
			if _, ok := settings["other"]; ok {
				t.Fatalf("other still present: %#v", settings)
			}
			return 3, nil
		}); err != nil {
		t.Fatalf("save: %v", err)
	}
	loaded, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := loaded.Plugins.Settings["other"]; ok {
		t.Fatal("empty layers left an entry behind")
	}
}

func TestFileStoreConcurrentSavesDoNotLosePlugins(t *testing.T) {
	path := writeConfig(t, validConfigYAML)
	store := NewFileStore(path)
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			id := fmt.Sprintf("plugin%d", index)
			_, err := store.SavePluginLayers(context.Background(), id, pluginconfig.Layers{
				Defaults: map[string]any{"index": index, "enabled": true},
			}, func(settings map[string]pluginconfig.Layers) (uint64, error) {
				if _, ok := settings[id]; !ok {
					return 0, fmt.Errorf("%s missing after its own save", id)
				}
				return uint64(index + 1), nil
			})
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent save: %v", err)
	}
	loaded, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("plugin%d", i)
		if _, ok := loaded.Plugins.Settings[id]; !ok {
			t.Fatalf("%s lost after concurrent saves: %#v", id, loaded.Plugins.Settings)
		}
	}
	if loaded.Plugins.Settings["other"].User["keep"] != true {
		t.Fatal("unrelated plugin layer lost")
	}
}
