package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDBPathUsesTempDirectory(t *testing.T) {
	dir := t.TempDir()
	got := dbPath(dir, "wal-normal")
	want := filepath.Join(dir, "diag-wal-normal.db")
	if got != want {
		t.Fatalf("dbPath = %q, want %q", got, want)
	}
	if !strings.HasSuffix(got, ".db") {
		t.Fatalf("dbPath = %q, missing .db suffix", got)
	}
}

func TestDirLabelHandlesShortAndLongPaths(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{".", "."},
		{"C:\\", "C:"},
		{"/tmp/long/path", "/t"},
		{"中文路径/子目录", "中文"},
	}
	for _, tc := range cases {
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					t.Fatalf("dirLabel(%q) panicked: %v", tc.in, recovered)
				}
			}()
			if got := dirLabel(tc.in); got != tc.want {
				t.Fatalf("dirLabel(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}()
	}
}

func TestRunDiagnosticsIsolatesAndCleansTempDir(t *testing.T) {
	base := t.TempDir()
	var out, errOut bytes.Buffer
	if err := runDiagnostics([]string{base}, 3, &out, &errOut); err != nil {
		t.Fatalf("runDiagnostics: %v (stderr=%s)", err, errOut.String())
	}
	if errOut.Len() != 0 {
		t.Fatalf("unexpected stderr: %s", errOut.String())
	}
	text := out.String()
	for _, needle := range []string{"--- round 1 ---", "--- round 2 ---", "full-del", "wal-normal", "n=3"} {
		if !strings.Contains(text, needle) {
			t.Fatalf("output misses %q:\n%s", needle, text)
		}
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("isolated temp subdirectory survived: %v", entries)
	}
}

func TestRunDiagnosticsRejectsInvalidInput(t *testing.T) {
	base := t.TempDir()
	if err := runDiagnostics([]string{base}, 0, nil, nil); err == nil {
		t.Fatal("iterations <= 0 did not return an error")
	}
	if err := runDiagnostics(nil, 1, nil, nil); err == nil {
		t.Fatal("empty base dir list did not return an error")
	}
	if err := runDiagnostics([]string{""}, 1, nil, nil); err == nil {
		t.Fatal("empty base dir did not return an error")
	}
	file, err := os.CreateTemp(t.TempDir(), "not-a-dir-*")
	if err != nil {
		t.Fatal(err)
	}
	path := file.Name()
	_ = file.Close()
	if err := runDiagnostics([]string{path}, 1, nil, nil); err == nil {
		t.Fatal("file path base dir did not return an error")
	}
}
