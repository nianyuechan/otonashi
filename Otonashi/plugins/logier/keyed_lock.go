package logier

import "sync"

// keyedLockSet serialises one keyed transition without serialising unrelated
// keys. Entries are reference counted and removed after the last waiter leaves,
// so the key set cannot grow for the process lifetime. It is intentionally not
// a cross-process lock: callers must not claim multi-process atomicity.
type keyedLockSet struct {
	mu      sync.Mutex
	entries map[string]*keyedLockEntry
}

type keyedLockEntry struct {
	mu   sync.Mutex
	refs int
}

func (s *keyedLockSet) lock(key string) func() {
	s.mu.Lock()
	if s.entries == nil {
		s.entries = make(map[string]*keyedLockEntry)
	}
	entry := s.entries[key]
	if entry == nil {
		entry = &keyedLockEntry{}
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
