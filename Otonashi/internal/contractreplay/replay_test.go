package contractreplay

import (
	"context"
	"path/filepath"
	"testing"
)

// TestOfficialManifestsPass runs every reviewed fixture through the real core.
// Only PASS is acceptable: NOT_RUN and ERROR are failures in this gate.
func TestOfficialManifestsPass(t *testing.T) {
	manifests := []string{
		filepath.Join("testdata", "decoder-manifest.json"),
		filepath.Join("testdata", "b1-core-manifest.json"),
		filepath.Join("testdata", "b1-plugin-manifest.json"),
	}
	for _, path := range manifests {
		path := path
		manifest, err := Load(path)
		if err != nil {
			t.Fatalf("Load(%s) error = %v", path, err)
		}
		results := RunManifest(context.Background(), manifest)
		if len(results) != len(manifest.Cases) {
			t.Fatalf("%s: results = %d, cases = %d", path, len(results), len(manifest.Cases))
		}
		for _, result := range results {
			if result.Status != StatusPass {
				t.Fatalf("%s: case %s status=%s reason=%s diffs=%v",
					path, result.CaseID, result.Status, result.Reason, result.Diffs)
			}
		}
	}
}

// TestManifestCaseCounts keeps the reviewed matrix visible and stops an
// accidental case deletion from silently shrinking coverage.
func TestManifestCaseCounts(t *testing.T) {
	want := map[string]int{
		"decoder-manifest.json":   6,
		"b1-core-manifest.json":   16,
		"b1-plugin-manifest.json": 30,
	}
	for name, expected := range want {
		manifest, err := Load(filepath.Join("testdata", name))
		if err != nil {
			t.Fatalf("Load(%s) error = %v", name, err)
		}
		if len(manifest.Cases) != expected {
			t.Fatalf("%s: cases = %d, want %d", name, len(manifest.Cases), expected)
		}
	}
}
