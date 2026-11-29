package plugins_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const internalImportPrefix = "github.com/nianyuechan/otonashi/Otonashi/internal/"

// pluginInternalImportExemptions is intentionally empty. Every production
// plugin under plugins/ must depend only on the public SDK, pluginkit, and its
// own package; a historical debug-file exemption is no longer permitted.
var pluginInternalImportExemptions = map[string]bool{}

type internalImportViolation struct {
	File string
	Path string
}

func TestProductionPluginsDoNotImportInternal(t *testing.T) {
	violations := scanInternalImports(t, ".", pluginInternalImportExemptions)
	if len(violations) == 0 {
		return
	}
	for _, violation := range violations {
		t.Errorf("%s imports forbidden internal package %q", violation.File, violation.Path)
	}
}

func TestPluginkitHasNoInternalImports(t *testing.T) {
	violations := scanInternalImports(t, filepath.Join("..", "pkg", "plugin", "pluginkit"), nil)
	if len(violations) == 0 {
		return
	}
	for _, violation := range violations {
		t.Errorf("%s imports forbidden internal package %q", violation.File, violation.Path)
	}
}

// scanInternalImports parses only the import block of every non-test Go file
// below root. Test files are excluded so test-only helpers cannot hide a
// production dependency.
func scanInternalImports(t *testing.T, root string, exemptions map[string]bool) []internalImportViolation {
	t.Helper()
	root, err := filepath.Abs(root)
	if err != nil {
		t.Fatalf("resolve root %q: %v", root, err)
	}
	var violations []internalImportViolation
	fset := token.NewFileSet()
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		parsed, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		for _, spec := range parsed.Imports {
			importPath, unquoteErr := strconv.Unquote(spec.Path.Value)
			if unquoteErr != nil {
				t.Errorf("parse import in %s: %v", filepath.ToSlash(rel), unquoteErr)
				continue
			}
			if isForbiddenInternalImport(rel, importPath, exemptions) {
				violations = append(violations, internalImportViolation{
					File: filepath.ToSlash(rel),
					Path: importPath,
				})
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan %q: %v", root, err)
	}
	return violations
}

// isForbiddenInternalImport is the single policy decision point used by both
// production scans and the reverse-logic table test below.
func isForbiddenInternalImport(relPath, importPath string, exemptions map[string]bool) bool {
	if !strings.HasPrefix(importPath, internalImportPrefix) {
		return false
	}
	return !exemptions[filepath.ToSlash(relPath)]
}

func TestInternalImportPolicy(t *testing.T) {
	tests := []struct {
		name       string
		relPath    string
		importPath string
		want       bool
	}{
		{
			name:       "legacy debug.go is not exempt",
			relPath:    "builtin/debug.go",
			importPath: internalImportPrefix + "config",
			want:       true,
		},
		{
			name:       "debug_plugin.go is not exempt",
			relPath:    "builtin/debug_plugin.go",
			importPath: internalImportPrefix + "render",
			want:       true,
		},
		{
			name:       "arbitrary plugin is not exempt",
			relPath:    "other/plugin.go",
			importPath: internalImportPrefix + "event",
			want:       true,
		},
		{
			name:       "deer internal import",
			relPath:    "deer/calendar.go",
			importPath: internalImportPrefix + "event",
			want:       true,
		},
		{
			name:       "system internal import",
			relPath:    "system/command.go",
			importPath: internalImportPrefix + "message",
			want:       true,
		},
		{
			name:       "public sdk is allowed",
			relPath:    "logier/sign.go",
			importPath: "github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk",
			want:       false,
		},
		{
			name:       "public pluginkit is allowed",
			relPath:    "rconsole/plugin.go",
			importPath: "github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit",
			want:       false,
		},
		{
			name:       "standard library is allowed",
			relPath:    "deer/calendar.go",
			importPath: "context",
			want:       false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := isForbiddenInternalImport(test.relPath, test.importPath, pluginInternalImportExemptions); got != test.want {
				t.Fatalf("isForbiddenInternalImport(%q, %q) = %v; want %v", test.relPath, test.importPath, got, test.want)
			}
		})
	}
}
