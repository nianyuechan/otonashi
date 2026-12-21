package logier

// lru_index.go owns the recency order of a bounded in-memory cache. The
// 2026-11-18 review found helpImageCache deleting entries without deleting their
// keys from `order`: after 1000 short-lived menus the map held 4 images while
// the slice kept ~1000 dead keys and every eviction re-scanned that growing
// prefix. Data, index and provenance must expire together, so the illustration
// cache and help cover resolver share this structure (helpImageCache now uses
// pluginkit.TTLLRUCache directly).
//
// The recency bookkeeping is backed by pluginkit.TTLLRUCache instead of a
// hand-rolled slice+position map. Callers still own the data map and decide
// when to evict, so the backing cache is created with TTL disabled and an
// effectively unbounded entry budget; add/touch/remove/front/keys keep their
// historical semantics.

import "github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"

const lruIndexEntryCeiling = int(^uint(0) >> 1)

// lruIndex keeps the eviction order plus O(1) touch/remove. The oldest key is
// the front (the eviction victim), and keys are never duplicated: adding an
// existing key only refreshes its position.
type lruIndex struct {
	cache *pluginkit.TTLLRUCache[string, struct{}]
}

func newLRUIndex(capacity int) *lruIndex {
	// capacity is kept for the historical signature; callers enforce their own
	// budget through the accompanying data map.
	_ = capacity
	return &lruIndex{cache: pluginkit.NewTTLLRUCache[string, struct{}](pluginkit.TTLLRUCacheConfig[struct{}]{
		MaxEntries: lruIndexEntryCeiling,
	})}
}

// add appends key as the most recently used entry.
func (i *lruIndex) add(key string) {
	i.cache.Set(key, struct{}{}, 0)
}

// touch moves key to the back. It reports whether the key was present.
func (i *lruIndex) touch(key string) bool {
	_, ok := i.cache.Get(key)
	return ok
}

// remove deletes key from the order. Removing an unknown key is a no-op so
// callers can drop data first and clean the index afterwards.
func (i *lruIndex) remove(key string) bool {
	return i.cache.Delete(key)
}

// front returns the least recently used key.
func (i *lruIndex) front() (string, bool) {
	return i.cache.OldestKey()
}

func (i *lruIndex) contains(key string) bool {
	return i.cache.Contains(key)
}

func (i *lruIndex) len() int {
	return i.cache.Len()
}

// keys returns a copy so a caller cannot mutate the internal order.
func (i *lruIndex) keys() []string {
	return i.cache.Keys()
}
