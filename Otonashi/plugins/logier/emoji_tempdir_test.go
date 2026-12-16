package logier

import (
	"os"
	"testing"
	"time"
)

// emojiTempDir is t.TempDir for the budget tests that create large image trees.
// Windows can keep recently closed files delete-pending and make the testing
// package's RemoveAll report "The directory is not empty" (it only retries
// "Access is denied"). Reclaim the tree with a bounded retry so a transient
// scanner or handle cannot fail an otherwise passing test, while a genuinely
// leaked handle still surfaces after the deadline.
func emojiTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "logier-emoji-")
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
				t.Errorf("emojiTempDir cleanup: %v", err)
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
	})
	return dir
}
