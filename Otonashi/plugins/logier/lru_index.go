package logier

// lru_index.go owns the recency order of a bounded in-memory cache. The
// 2026-11-18 review found helpImageCache deleting entries without deleting their
// keys from `order`: after 1000 short-lived menus the map held 4 images while
// the slice kept ~1000 dead keys and every eviction re-scanned that growing
// prefix. Data, index and provenance must expire together, so both the help
// image cache and the illustration cache use this one structure.

// lruIndex keeps the eviction order plus an O(1) position map. The front of
// `order` is the eviction victim. Keys are never duplicated: adding an existing
// key only refreshes its position.
type lruIndex struct {
	order []string
	pos   map[string]int
}

func newLRUIndex(capacity int) *lruIndex {
	if capacity < 0 {
		capacity = 0
	}
	return &lruIndex{order: make([]string, 0, capacity), pos: make(map[string]int, capacity)}
}

// add appends key as the most recently used entry.
func (i *lruIndex) add(key string) {
	if _, ok := i.pos[key]; ok {
		i.touch(key)
		return
	}
	i.pos[key] = len(i.order)
	i.order = append(i.order, key)
}

// touch moves key to the back. It reports whether the key was present.
func (i *lruIndex) touch(key string) bool {
	index, ok := i.pos[key]
	if !ok {
		return false
	}
	if index == len(i.order)-1 {
		return true
	}
	copy(i.order[index:], i.order[index+1:])
	i.order[len(i.order)-1] = key
	for position := index; position < len(i.order); position++ {
		i.pos[i.order[position]] = position
	}
	return true
}

// remove deletes key from the order and the position map. Removing an unknown
// key is a no-op so callers can drop data first and clean the index afterwards.
func (i *lruIndex) remove(key string) bool {
	index, ok := i.pos[key]
	if !ok {
		return false
	}
	delete(i.pos, key)
	copy(i.order[index:], i.order[index+1:])
	i.order = i.order[:len(i.order)-1]
	for position := index; position < len(i.order); position++ {
		i.pos[i.order[position]] = position
	}
	return true
}

// front returns the least recently used key.
func (i *lruIndex) front() (string, bool) {
	if len(i.order) == 0 {
		return "", false
	}
	return i.order[0], true
}

func (i *lruIndex) contains(key string) bool {
	_, ok := i.pos[key]
	return ok
}

func (i *lruIndex) len() int {
	return len(i.order)
}

// keys returns a copy so a caller cannot mutate the internal order.
func (i *lruIndex) keys() []string {
	return append([]string(nil), i.order...)
}
