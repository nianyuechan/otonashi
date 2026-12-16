package app

import (
	"errors"
	"os"
	"testing"
	"time"
)

// retryTempDir is t.TempDir for directories that may hold just-closed files.
// Windows can keep a just-closed database or YAML file delete-pending and make
// the testing package's RemoveAll report "The directory is not empty" (it only
// retries "Access is denied"). Reclaim the tree with a bounded retry so a
// transient scanner or handle cannot fail an otherwise passing test, then
// explicitly assert that nothing remains. A genuinely leaked handle still
// surfaces after the deadline.
func retryTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "app-store-")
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
				t.Errorf("retryTempDir cleanup failed with %d entries remaining: %v", len(entries), err)
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("retryTempDir cleanup left directory present: %v", err)
		}
	})
	return dir
}

// sqliteTempDir keeps the historical name used by SQLite-backed tests.
func sqliteTempDir(t *testing.T) string {
	t.Helper()
	return retryTempDir(t)
}
