package storage

import (
	"os"
	"testing"
	"time"
)

// removeTestTree reclaims dir before the testing package's own TempDir
// cleanup runs. Windows can keep a just-closed SQLite file delete-pending and
// make os.RemoveAll report "The directory is not empty"; Go's testing cleanup
// only retries "Access is denied", so a transient scanner or handle would fail
// an otherwise passing test. The bounded retry tolerates that window while
// still failing when a handle is genuinely leaked.
func removeTestTree(t *testing.T, dir string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := os.RemoveAll(dir)
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("remove test tree %q: %v", dir, err)
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
}
