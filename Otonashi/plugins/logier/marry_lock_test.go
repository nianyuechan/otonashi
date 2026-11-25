package logier

import (
	"fmt"
	"testing"
)

func TestMarryLockSetReleasesAndRemovesEntries(t *testing.T) {
	var locks keyedLockSet
	release := locks.lock("account:group:user")
	locks.mu.Lock()
	entry := locks.entries["account:group:user"]
	locks.mu.Unlock()
	if entry == nil {
		t.Fatal("missing lock entry")
	}
	if entry.mu.TryLock() {
		entry.mu.Unlock()
		t.Fatal("an acquired state lock allowed a second acquisition")
	}
	release()
	if !entry.mu.TryLock() {
		t.Fatal("state lock remained locked after release")
	}
	entry.mu.Unlock()
	for index := 0; index < 16; index++ {
		release := locks.lock(fmt.Sprintf("temporary:%d", index))
		release()
	}
	locks.mu.Lock()
	defer locks.mu.Unlock()
	if len(locks.entries) != 0 {
		t.Fatalf("lock entries accumulated = %d", len(locks.entries))
	}
}
