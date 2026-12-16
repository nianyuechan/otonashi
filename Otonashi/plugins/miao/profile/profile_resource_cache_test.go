package profile

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestProfileStopClearsFinishedAndResourceCaches(t *testing.T) {
	root := t.TempDir()
	resource := filepath.Join(root, "plugins", "miao-plugin", "resources", "meta-gs", "character", "cache-test.json")
	if err := os.MkdirAll(filepath.Dir(resource), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(resource, []byte("before"), 0o644); err != nil {
		t.Fatal(err)
	}
	instance := New(Options{Provider: &profileTestProvider{}, ResourceRoot: root}).(*plugin)
	got, err := readProfileResourceFile(resource)
	if err != nil || string(got) != "before" {
		t.Fatalf("initial resource = %q err=%v", got, err)
	}
	if err := os.WriteFile(resource, []byte("after"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := readProfileResourceFile(resource); err != nil || string(got) != "before" {
		t.Fatalf("resource cache did not reuse bytes: %q err=%v", got, err)
	}
	instance.profilePNG.Put("finished", []byte("card"))
	if err := instance.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if entries, _ := instance.profilePNG.Size(); entries != 0 {
		t.Fatalf("profile card cache retained %d entries after Stop", entries)
	}
	if got, err := readProfileResourceFile(resource); err != nil || string(got) != "after" {
		t.Fatalf("resource cache not cleared by Stop: %q err=%v", got, err)
	}
}
