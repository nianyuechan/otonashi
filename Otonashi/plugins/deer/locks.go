package deer

import "sync"

// deerLockSet serialises one shared storage key at a time without serialising
// unrelated months or accounts. The month record keeps every user of one
// account+month in a single JSON value, so the lock key must be the month key
// rather than a user key: two different users writing the same month would
// otherwise overwrite each other's day counts.
//
// Entries are reference counted and removed after the last waiter leaves, so a
// long-lived process cannot accumulate one mutex per month it has ever seen.
type deerLockSet struct {
	mu      sync.Mutex
	entries map[string]*deerLockEntry
}

type deerLockEntry struct {
	mu   sync.Mutex
	refs int
}

func (s *deerLockSet) lock(key string) func() {
	s.mu.Lock()
	if s.entries == nil {
		s.entries = make(map[string]*deerLockEntry)
	}
	entry := s.entries[key]
	if entry == nil {
		entry = &deerLockEntry{}
		s.entries[key] = entry
	}
	entry.refs++
	s.mu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		s.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(s.entries, key)
		}
		s.mu.Unlock()
	}
}
