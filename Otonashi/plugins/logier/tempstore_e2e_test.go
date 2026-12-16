package logier_test

import (
	"os"
	"testing"
	"time"
)

// tempStoreDir is t.TempDir for directories that hold SQLite files. Windows
// can keep a just-closed database delete-pending and make the testing
// package's RemoveAll report "The directory is not empty" (it only retries
// "Access is denied"). Reclaim the tree with a bounded retry so a transient
// scanner or handle cannot fail an otherwise passing test, while a genuinely
// leaked handle still surfaces after the deadline.
func tempStoreDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "logier-store-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for {
			err := os.RemoveAll(dir)
			if err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Errorf("tempStoreDir cleanup: %v", err)
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
	})
	return dir
}
