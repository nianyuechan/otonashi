package dmg

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/jsmini"
)

func TestResourceCacheServesStableBytesUntilCleared(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "resources", "meta-sr", "artifact", "artis-mark.js")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("export const version = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	first, err := readResourceFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("export const version = 2;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cached, err := readResourceFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(cached) != string(first) {
		t.Fatalf("resource bytes were re-read before ClearResourceCache: %q", cached)
	}
	ClearResourceCache()
	fresh, err := readResourceFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(fresh) != "export const version = 2;\n" {
		t.Fatalf("ClearResourceCache did not drop the entry: %q", fresh)
	}
}

func TestResourceCacheBoundsScriptAndJSONReads(t *testing.T) {
	root := t.TempDir()
	jsonPath := filepath.Join(root, "data.json")
	scriptPath := filepath.Join(root, "calc.js")
	if err := os.WriteFile(jsonPath, []byte(`{"version":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scriptPath, []byte("export const version = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	first, err := readJSONObject(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	if first["version"] != float64(1) {
		t.Fatalf("data = %#v", first)
	}
	module, err := runScript(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	if module == nil || module.Exports["version"] == nil {
		t.Fatalf("script exports = %#v", module)
	}
	firstProgram, err := loadProgram(scriptPath, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jsonPath, []byte(`{"version":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scriptPath, []byte("export const version = 2;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	second, err := readJSONObject(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	if second["version"] != float64(1) {
		t.Fatalf("JSON cache missed: %#v", second)
	}
	cachedProgram, err := loadProgram(scriptPath, true)
	if err != nil {
		t.Fatal(err)
	}
	if cachedProgram != firstProgram {
		t.Fatal("calc.js program cache missed")
	}
	cachedModule, err := runScript(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	if cachedModule.Exports["version"] != float64(1) {
		t.Fatalf("script cache missed: %#v", cachedModule.Exports)
	}
	ClearResourceCache()
	third, err := readJSONObject(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	if third["version"] != float64(2) {
		t.Fatalf("ClearResourceCache did not drop JSON: %#v", third)
	}
}

func TestRunScriptUsesPerEvaluationModuleState(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "calc.js")
	if err := os.WriteFile(path, []byte("let counter = 0\nexport const bump = () => { counter++; return counter }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const workers = 16
	results := make(chan float64, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			module, err := runScript(path)
			if err != nil {
				t.Errorf("runScript: %v", err)
				return
			}
			value, err := jsmini.Call(module.Exports["bump"])
			if err != nil {
				t.Errorf("bump: %v", err)
				return
			}
			results <- jsmini.ToNumber(value)
		}()
	}
	wg.Wait()
	close(results)
	for value := range results {
		if value != 1 {
			t.Fatalf("per-evaluation module state leaked: bump = %v", value)
		}
	}
}
