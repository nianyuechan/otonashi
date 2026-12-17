package gachasim

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestProductionFilesRespectImportBoundary(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		checked++
		parsed, err := parser.ParseFile(fset, filepath.Join(".", entry.Name()), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", entry.Name(), err)
		}
		for _, importSpec := range parsed.Imports {
			path, err := strconv.Unquote(importSpec.Path.Value)
			if err != nil {
				t.Fatalf("unquote import in %s: %v", entry.Name(), err)
			}
			if strings.HasPrefix(path, "github.com/nianyuechan/otonashi/Otonashi/internal/") {
				t.Fatalf("%s imports forbidden internal package %q", entry.Name(), path)
			}
			switch {
			case path == "github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk",
				path == "github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit":
			case strings.Contains(strings.Split(path, "/")[0], "."):
				t.Fatalf("%s imports unexpected third-party package %q", entry.Name(), path)
			}
		}
	}
	if checked < 4 {
		t.Fatalf("checked only %d production files", checked)
	}
}
