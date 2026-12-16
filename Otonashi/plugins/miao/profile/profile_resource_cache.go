package profile

import (
	"container/list"
	"os"
	"sync"
)

const (
	profileResourceCacheMaxItems = 128
	profileResourceCacheMaxBytes = 32 << 20
	profileResourceCacheMaxFile  = 8 << 20
)

type profileResourceFileEntry struct {
	key     string
	data    []byte
	element *list.Element
}

// profileResourceFiles is a bounded read-only cache for the metadata files the
// native cards and list renderer read on every cold calculation. Resource roots
// are deployment assets and are not edited while the plugin is running; Stop()
// clears the cache together with the plugin lifecycle.
type profileResourceFiles struct {
	mu      sync.Mutex
	entries map[string]*profileResourceFileEntry
	lru     *list.List
	bytes   int
}

var profileResourceCache = &profileResourceFiles{
	entries: map[string]*profileResourceFileEntry{}, lru: list.New(),
}

func readProfileResourceFile(path string) ([]byte, error) {
	profileResourceCache.mu.Lock()
	if entry, ok := profileResourceCache.entries[path]; ok {
		profileResourceCache.lru.MoveToFront(entry.element)
		data := entry.data
		profileResourceCache.mu.Unlock()
		return data, nil
	}
	profileResourceCache.mu.Unlock()

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > profileResourceCacheMaxFile {
		return data, nil
	}
	profileResourceCache.mu.Lock()
	defer profileResourceCache.mu.Unlock()
	if existing, ok := profileResourceCache.entries[path]; ok {
		profileResourceCache.lru.MoveToFront(existing.element)
		return existing.data, nil
	}
	entry := &profileResourceFileEntry{key: path, data: data}
	entry.element = profileResourceCache.lru.PushFront(path)
	profileResourceCache.entries[path] = entry
	profileResourceCache.bytes += len(data)
	for len(profileResourceCache.entries) > profileResourceCacheMaxItems || profileResourceCache.bytes > profileResourceCacheMaxBytes {
		oldest := profileResourceCache.lru.Back()
		if oldest == nil {
			break
		}
		profileResourceCache.removeLocked(profileResourceCache.entries[oldest.Value.(string)])
	}
	return data, nil
}

func (c *profileResourceFiles) removeLocked(entry *profileResourceFileEntry) {
	if entry == nil {
		return
	}
	delete(c.entries, entry.key)
	c.bytes -= len(entry.data)
	if entry.element != nil {
		c.lru.Remove(entry.element)
	}
}

var profileResourceExistence = struct {
	sync.Mutex
	entries map[string]bool
}{entries: map[string]bool{}}

func profileResourceExists(path string) bool {
	profileResourceExistence.Lock()
	if value, ok := profileResourceExistence.entries[path]; ok {
		profileResourceExistence.Unlock()
		return value
	}
	profileResourceExistence.Unlock()
	_, err := os.Stat(path)
	exists := err == nil
	profileResourceExistence.Lock()
	profileResourceExistence.entries[path] = exists
	profileResourceExistence.Unlock()
	return exists
}

func clearProfileResourceCaches() {
	profileResourceCache.mu.Lock()
	profileResourceCache.entries = map[string]*profileResourceFileEntry{}
	profileResourceCache.lru.Init()
	profileResourceCache.bytes = 0
	profileResourceCache.mu.Unlock()
	profileResourceExistence.Lock()
	profileResourceExistence.entries = map[string]bool{}
	profileResourceExistence.Unlock()
}
