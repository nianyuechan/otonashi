package jsmini

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestRealCalcScripts loads every miao-plugin character calc script from the
// TRSS-Yunzai checkout named by MIAO_TRSS_ROOT. The test is skipped when the
// environment variable is absent.
func TestRealCalcScripts(t *testing.T) {
	root := os.Getenv("MIAO_TRSS_ROOT")
	if root == "" {
		t.Skip("MIAO_TRSS_ROOT is not set; skipping real calc.js integration test")
	}
	files := collectCalcScripts(t, root)
	if len(files) == 0 {
		t.Fatalf("no calc.js found under %q", root)
	}
	t.Logf("evaluating %d calc.js files under %s", len(files), root)

	var total time.Duration
	var slowest time.Duration
	var slowestPath string
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("%s: read: %v", path, err)
			continue
		}
		start := time.Now()
		mod, err := RunModule(string(src), nil)
		elapsed := time.Since(start)
		total += elapsed
		if elapsed > slowest {
			slowest, slowestPath = elapsed, path
		}
		if err != nil {
			t.Errorf("%s: RunModule: %v", path, err)
			continue
		}
		if err := checkCalcModule(mod); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
	if slowest > 100*time.Millisecond {
		t.Errorf("slowest script %s took %v, want millisecond-scale evaluation", slowestPath, slowest)
	}
	t.Logf("%d scripts evaluated in %v (slowest %v: %s)", len(files), total, slowest, filepath.Base(filepath.Dir(slowestPath)))
}

// checkCalcModule validates the shape miao's damage engine relies on.
func checkCalcModule(mod *Module) error {
	details, ok := mod.Exports["details"]
	if !ok {
		return errDetails("module does not export details")
	}
	arr, ok := details.(*Array)
	if !ok {
		return errDetails("details is " + typeName(details) + ", want array")
	}
	if arr.Len() == 0 {
		return errDetails("details is empty")
	}
	for i := 0; i < arr.Len(); i++ {
		entry, err := detailObject(arr.Index(i))
		if err != nil {
			return errDetails("details[" + itoa(i) + "]: " + err.Error())
		}
		title, ok := entry.Get("title")
		if !ok || title == nil {
			return errDetails("details[" + itoa(i) + "] has no title")
		}
		switch title.(type) {
		case string, *Function:
		default:
			return errDetails("details[" + itoa(i) + "].title is " + typeName(title) + ", want string or function")
		}
	}
	if buffs, ok := mod.Exports["buffs"]; ok {
		if _, ok := buffs.(*Array); !ok {
			return errDetails("buffs is " + typeName(buffs) + ", want array")
		}
	}
	return nil
}

// detailObject accepts both detail shapes miao supports: a plain object, or a
// factory function that miao calls with the current params to build one lazily.
func detailObject(v any) (*Object, error) {
	switch item := v.(type) {
	case *Object:
		return item, nil
	case *Function:
		res, err := Call(item, detailParams())
		if err != nil {
			return nil, err
		}
		obj, ok := res.(*Object)
		if !ok {
			return nil, errDetails("factory returned " + typeName(res) + ", want object")
		}
		return obj, nil
	}
	return nil, errDetails("is " + typeName(v) + ", want object or factory function")
}

// detailParams builds the minimal params shape detail factories read.
func detailParams() *Object {
	noop := NewNativeFunc("noop", func(args []any) (any, error) { return 0.0, nil })
	params := NewObject()
	params.Set("cons", 0.0)
	params.Set("weapon", NewObject())
	params.Set("attr", NewObject())
	params.Set("talent", NewObject())
	params.Set("calc", noop)
	return params
}

type detailError string

func (e detailError) Error() string { return string(e) }

func errDetails(msg string) error { return detailError(msg) }

func typeName(v any) string {
	switch v.(type) {
	case nil:
		return "undefined"
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	case *Object:
		return "object"
	case *Array:
		return "array"
	case *Function:
		return "function"
	}
	return "unknown"
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var digits []byte
	for i > 0 {
		digits = append([]byte{byte('0' + i%10)}, digits...)
		i /= 10
	}
	return string(digits)
}

// collectCalcScripts walks meta-gs/character and meta-sr/character, matching
// calc.js at any depth (e.g. 旅行者/electro/calc.js).
func collectCalcScripts(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	for _, game := range []string{"meta-gs", "meta-sr"} {
		base := filepath.Join(root, "plugins", "miao-plugin", "resources", game, "character")
		info, err := os.Stat(base)
		if err != nil {
			t.Fatalf("stat %q: %v", base, err)
		}
		if !info.IsDir() {
			t.Fatalf("%q is not a directory", base)
		}
		err = filepath.WalkDir(base, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				return nil
			}
			if strings.EqualFold(entry.Name(), "calc.js") {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %q: %v", base, err)
		}
	}
	sort.Strings(files)
	return files
}
