package logier

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"time"
)

// illustrationCache is a bounded LRU of validated pictures keyed by content
// hash. It never holds a rendered card, a nickname, or any business field.
//
// Content and provenance are separate: one picture may have been produced by
// several configured sources (and by several accounts), and the same bytes may
// be acceptable to one account while another did not opt into private hosts.
// The entry therefore keeps a bounded per-source map instead of one sourceKey.
type illustrationCache struct {
	mu         sync.Mutex
	entries    map[string]*illustrationCacheEntry
	index      *lruIndex
	bytes      int64
	maxEntries int
	maxBytes   int64
	ttl        time.Duration
	now        func() time.Time
}

type illustrationCacheEntry struct {
	image Illustration
	// sources maps a source key to whether its bytes arrived over a non-public
	// peer address. A non-private account may only reuse an entry whose source
	// says false.
	sources     map[string]bool
	sourceOrder []string
	expires     time.Time
	bytes       int64
}

func newIllustrationCache(now func() time.Time) *illustrationCache {
	return &illustrationCache{
		entries:    map[string]*illustrationCacheEntry{},
		index:      newLRUIndex(illustrationCacheEntries),
		maxEntries: illustrationCacheEntries,
		maxBytes:   illustrationCacheBytes,
		ttl:        illustrationCacheTTL,
		now:        now,
	}
}

func illustrationKey(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// add stores one validated picture and merges its provenance with any existing
// entry for the same bytes. The byte accounting includes the retained original,
// not only the card JPEG, so the LRU budget tracks the real memory footprint.
func (c *illustrationCache) add(image Illustration, sourceKey string) {
	if len(image.Data) == 0 || len(image.Data) > illustrationMaxInlineBytes || sourceKey == "" {
		return
	}
	key := illustrationID(image)
	if key == "" {
		key = illustrationKey(image.Data)
	}
	retained := int64(len(image.Data)) + int64(len(image.Original))
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.prune(now)
	if existing, ok := c.entries[key]; ok {
		existing.expires = now.Add(c.ttl)
		existing.mergeSource(sourceKey, image.privateOnly)
		c.index.touch(key)
		return
	}
	entry := &illustrationCacheEntry{
		image:       image,
		sources:     map[string]bool{sourceKey: image.privateOnly},
		sourceOrder: []string{sourceKey},
		expires:     now.Add(c.ttl),
		bytes:       retained,
	}
	c.entries[key] = entry
	c.index.add(key)
	c.bytes += entry.bytes
	c.evict()
}

// mergeSource records that this picture is reachable through sourceKey. The
// private flag is sticky: if any fetch of that source arrived over a private
// peer, the source is treated as private forever.
func (e *illustrationCacheEntry) mergeSource(sourceKey string, privateOnly bool) {
	if existing, ok := e.sources[sourceKey]; ok {
		e.sources[sourceKey] = existing || privateOnly
		return
	}
	if len(e.sourceOrder) >= illustrationCacheSourceLimit {
		oldest := e.sourceOrder[0]
		e.sourceOrder = e.sourceOrder[1:]
		delete(e.sources, oldest)
	}
	e.sources[sourceKey] = privateOnly
	e.sourceOrder = append(e.sourceOrder, sourceKey)
}

// allowedFor reports whether this entry may be served to a caller whose
// configured sources are `allowed` and whose policy is `allowPrivate`.
func (e *illustrationCacheEntry) allowedFor(allowed map[string]bool, allowPrivate bool) bool {
	for _, sourceKey := range e.sourceOrder {
		if !allowed[sourceKey] {
			continue
		}
		if private, ok := e.sources[sourceKey]; ok && private && !allowPrivate {
			continue
		}
		return true
	}
	return false
}

func (c *illustrationCache) randomSource(now time.Time, rnd func(int) int, allowed map[string]bool, allowPrivate bool) (Illustration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prune(now)
	candidates := c.candidates(allowed, allowPrivate)
	if len(candidates) == 0 {
		return Illustration{}, false
	}
	pick := 0
	if len(candidates) > 1 {
		pick = rnd(len(candidates)) % len(candidates)
		if pick < 0 {
			pick += len(candidates)
		}
	}
	key := candidates[pick]
	c.index.touch(key)
	return c.entries[key].image, true
}

// usableCount is the size of the pool a caller may actually be served from.
func (c *illustrationCache) usableCount(now time.Time, allowed map[string]bool, allowPrivate bool) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prune(now)
	return len(c.candidates(allowed, allowPrivate))
}

// hasSourceFor reports whether a pooled picture already covers this source for
// the caller's network policy. Bytes that arrived over a private peer do not
// count for a public-only caller: that caller must be allowed to fetch the
// source itself instead of being starved by another account's provenance.
func (c *illustrationCache) hasSourceFor(now time.Time, sourceKey string, allowPrivate bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prune(now)
	for key := range c.entries {
		entry := c.entries[key]
		private, ok := entry.sources[sourceKey]
		if !ok {
			continue
		}
		if private && !allowPrivate {
			continue
		}
		return true
	}
	return false
}

func (c *illustrationCache) candidates(allowed map[string]bool, allowPrivate bool) []string {
	if len(c.entries) == 0 || len(allowed) == 0 {
		return nil
	}
	keys := make([]string, 0, len(c.entries))
	for _, key := range c.index.keys() {
		entry, ok := c.entries[key]
		if !ok {
			continue
		}
		if entry.allowedFor(allowed, allowPrivate) {
			keys = append(keys, key)
		}
	}
	return keys
}

func (c *illustrationCache) prune(now time.Time) {
	for key, entry := range c.entries {
		if !now.Before(entry.expires) {
			c.remove(key, entry)
		}
	}
}

func (c *illustrationCache) evict() {
	for len(c.entries) > c.maxEntries || c.bytes > c.maxBytes {
		victim, ok := c.index.front()
		if !ok {
			return
		}
		entry, ok := c.entries[victim]
		if !ok {
			c.index.remove(victim)
			continue
		}
		c.remove(victim, entry)
	}
}

// remove drops the picture, its derived index key, its provenance and its byte
// accounting in one place.
func (c *illustrationCache) remove(key string, entry *illustrationCacheEntry) {
	delete(c.entries, key)
	c.index.remove(key)
	c.bytes -= entry.bytes
}

func (c *illustrationCache) size() (entries int, bytes int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.bytes
}

// metadata reports data, bytes, index and provenance sizes so tests can assert
// that every dimension stays bounded together.
func (c *illustrationCache) metadata() (entries int, bytes int64, index int, sources int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, entry := range c.entries {
		sources += len(entry.sources)
	}
	return len(c.entries), c.bytes, c.index.len(), sources
}

// illustrationLocalCache caches the snapshot of one configured path for a
// short TTL. The process-wide cache is bounded by both a path count and a byte
// budget: a per-path limit alone lets every account's directories add up.
type illustrationLocalCache struct {
	mu         sync.Mutex
	entries    map[string]illustrationLocalEntry
	flights    *illustrationLocalFlights
	now        func() time.Time
	ttl        time.Duration
	maxEntries int
	maxBytes   int64
	bytes      int64
}

type illustrationLocalEntry struct {
	images  []Illustration
	expires time.Time
	used    time.Time
	bytes   int64
}

func newIllustrationLocalCache(now func() time.Time, parent context.Context) *illustrationLocalCache {
	if parent == nil {
		parent = context.Background()
	}
	return &illustrationLocalCache{
		entries:    map[string]illustrationLocalEntry{},
		flights:    newFlightGroup[[]Illustration](parent),
		now:        now,
		ttl:        illustrationLocalTTL,
		maxEntries: illustrationLocalCachePaths,
		maxBytes:   illustrationLocalCacheBytes,
	}
}

// newIllustrationBatchCache is a second, policy-bucketed snapshot cache for
// .remote-batch. It has its own byte budget so a full gallery cannot evict the
// live batch on every render.
func newIllustrationBatchCache(now func() time.Time, parent context.Context) *illustrationLocalCache {
	cache := newIllustrationLocalCache(now, parent)
	cache.ttl = illustrationBatchCacheTTL
	cache.maxEntries = illustrationLocalCachePaths
	cache.maxBytes = illustrationRemoteBatchBytes
	return cache
}

func (c *illustrationLocalCache) images(ctx context.Context, paths []string) []Illustration {
	if len(paths) == 0 {
		return nil
	}
	c.sweep()
	var collected []Illustration
	seen := make(map[string]bool)
	for _, path := range paths {
		images := c.imagesForPath(ctx, path)
		for _, image := range images {
			key := illustrationKey(image.Data)
			if seen[key] {
				continue
			}
			seen[key] = true
			collected = append(collected, image)
			if len(collected) >= illustrationMaxLocalImages {
				return collected
			}
		}
	}
	return collected
}

func (c *illustrationLocalCache) imagesForPath(ctx context.Context, path string) []Illustration {
	images, err := c.load(ctx, path, func() ([]Illustration, error) {
		return loadIllustrationPath(path)
	})
	if err != nil {
		return nil
	}
	return images
}

// load is the shared snapshot path. cacheKey may be a filesystem path or a
// namespaced pseudo-key such as "batch:<abs bucket>"; the loader owns the actual
// read so the same TTL, single-flight and byte budget cover both galleries and
// policy batches.
func (c *illustrationLocalCache) load(ctx context.Context, cacheKey string, loader func() ([]Illustration, error)) ([]Illustration, error) {
	now := c.now()
	c.mu.Lock()
	if entry, ok := c.entries[cacheKey]; ok && now.Before(entry.expires) {
		entry.used = now
		c.entries[cacheKey] = entry
		c.mu.Unlock()
		return entry.images, nil
	}
	c.mu.Unlock()
	images, err := c.flights.do(ctx, cacheKey, func(context.Context) ([]Illustration, error) {
		return loader()
	})
	if err != nil {
		return nil, err
	}
	c.store(cacheKey, images)
	return images, nil
}

// invalidate drops one snapshot so the next request reloads it. A successful
// batch swap calls this instead of waiting for the TTL.
func (c *illustrationLocalCache) invalidate(cacheKey string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry, ok := c.entries[cacheKey]; ok {
		c.removeLocked(cacheKey, entry)
	}
}

// store replaces one path's snapshot and then brings the shared cache back
// inside its budgets.
func (c *illustrationLocalCache) store(path string, images []Illustration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.sweepLocked(now)
	bytes := int64(0)
	for _, image := range images {
		bytes += int64(len(image.Data))
	}
	if previous, ok := c.entries[path]; ok {
		c.bytes -= previous.bytes
	}
	c.entries[path] = illustrationLocalEntry{images: images, expires: now.Add(c.ttl), used: now, bytes: bytes}
	c.bytes += bytes
	c.enforceLocked(path)
}

func (c *illustrationLocalCache) sweep() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked(c.now())
}

// sweepLocked drops every expired snapshot, not only the paths this call
// mentions: other accounts' material must not keep the shared budget.
func (c *illustrationLocalCache) sweepLocked(now time.Time) {
	for path, entry := range c.entries {
		if !now.Before(entry.expires) {
			c.removeLocked(path, entry)
		}
	}
	c.enforceLocked("")
}

// enforceLocked evicts the least recently used snapshot until the path count
// and the byte budget both hold. keep (when non-empty) is never the victim.
func (c *illustrationLocalCache) enforceLocked(keep string) {
	for len(c.entries) > c.maxEntries || c.bytes > c.maxBytes {
		victim := ""
		var oldest time.Time
		for path, entry := range c.entries {
			if path == keep {
				continue
			}
			if victim == "" || entry.used.Before(oldest) {
				victim, oldest = path, entry.used
			}
		}
		if victim == "" {
			return
		}
		c.removeLocked(victim, c.entries[victim])
	}
}

func (c *illustrationLocalCache) removeLocked(path string, entry illustrationLocalEntry) {
	delete(c.entries, path)
	c.bytes -= entry.bytes
}

func (c *illustrationLocalCache) size() (paths int, bytes int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.bytes
}

// flightGroup merges simultaneous work for one key. The worker runs on a
// detached, bounded context: a caller that goes away never cancels a download
// another caller is still waiting for, and the result is still cached. The
// parent context is the provider's lifetime, so Close can stop unclaimed work.
type flightGroup[T any] struct {
	mu     sync.Mutex
	parent context.Context
	calls  map[string]*flight[T]
}

type flight[T any] struct {
	done chan struct{}
	// guarded by flightGroup.mu before done is closed
	value T
	err   error
}

type illustrationFlights = flightGroup[Illustration]
type illustrationLocalFlights = flightGroup[[]Illustration]

func newFlightGroup[T any](parent context.Context) *flightGroup[T] {
	if parent == nil {
		parent = context.Background()
	}
	return &flightGroup[T]{parent: parent, calls: map[string]*flight[T]{}}
}

func (g *flightGroup[T]) do(ctx context.Context, key string, work func(context.Context) (T, error)) (T, error) {
	g.mu.Lock()
	if existing, ok := g.calls[key]; ok {
		g.mu.Unlock()
		return waitFlight(ctx, existing)
	}
	flight := &flight[T]{done: make(chan struct{})}
	g.calls[key] = flight
	g.mu.Unlock()

	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				var zero T
				g.mu.Lock()
				flight.value, flight.err = zero, fmt.Errorf("logier.illustration: panic: %v", recovered)
				delete(g.calls, key)
				g.mu.Unlock()
				close(flight.done)
			}
		}()
		workCtx, cancel := context.WithTimeout(g.parent, illustrationFetchTimeout+time.Second)
		defer cancel()
		value, err := work(workCtx)
		g.mu.Lock()
		flight.value, flight.err = value, err
		delete(g.calls, key)
		g.mu.Unlock()
		close(flight.done)
	}()

	return waitFlight(ctx, flight)
}

func waitFlight[T any](ctx context.Context, flight *flight[T]) (T, error) {
	select {
	case <-flight.done:
		return flight.value, flight.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

// illustrationFailures keeps a short per-source failure mark. The map is small
// by construction (one entry per configured source and network policy), and it
// has both a time window and a hard active-entry cap: pruning expired marks
// alone does not bound live entries when a caller fabricates many keys.
type illustrationFailures struct {
	mu      sync.Mutex
	until   map[string]time.Time
	now     func() time.Time
	backoff time.Duration
	limit   int
}

func newIllustrationBackoff(now func() time.Time) *illustrationFailures {
	return &illustrationFailures{until: map[string]time.Time{}, now: now, backoff: illustrationBackoffWindow, limit: illustrationFailureLimit}
}

func (b *illustrationFailures) available(key string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	until, ok := b.until[key]
	if !ok {
		return true
	}
	if !b.now().Before(until) {
		delete(b.until, key)
		return true
	}
	return false
}

func (b *illustrationFailures) fail(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	b.pruneLocked(now)
	if _, exists := b.until[key]; !exists && len(b.until) >= b.limit {
		b.evictOldestLocked()
	}
	b.until[key] = now.Add(b.backoff)
}

func (b *illustrationFailures) success(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.until, key)
}

func (b *illustrationFailures) pruneLocked(now time.Time) {
	for key, until := range b.until {
		if !now.Before(until) {
			delete(b.until, key)
		}
	}
}

// evictOldestLocked removes the entry with the earliest expiry. All failures
// inside one burst share a timestamp, so any victim is equivalent; the point is
// that the live map never exceeds the cap.
func (b *illustrationFailures) evictOldestLocked() {
	var victim string
	var oldest time.Time
	for key, until := range b.until {
		if victim == "" || until.Before(oldest) {
			victim, oldest = key, until
		}
	}
	if victim != "" {
		delete(b.until, victim)
	}
}

func (b *illustrationFailures) size() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.until)
}

// illustrationAttempts remembers when a source was last probed, so a source
// that keeps returning an already-pooled picture is not re-fetched on every
// card. Entries older than the refill interval are useless and pruned.
type illustrationAttempts struct {
	mu     sync.Mutex
	at     map[string]time.Time
	now    func() time.Time
	window time.Duration
	limit  int
}

func newIllustrationAttempts(now func() time.Time) *illustrationAttempts {
	return &illustrationAttempts{at: map[string]time.Time{}, now: now, window: illustrationRefillInterval, limit: illustrationAttemptLimit}
}

func (a *illustrationAttempts) recent(key string, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	at, ok := a.at[key]
	if !ok {
		return false
	}
	if now.Sub(at) >= a.window {
		delete(a.at, key)
		return false
	}
	return true
}

func (a *illustrationAttempts) mark(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.pruneLocked(now)
	if _, exists := a.at[key]; !exists && len(a.at) >= a.limit {
		a.evictOldestLocked()
	}
	a.at[key] = now
}

func (a *illustrationAttempts) pruneLocked(now time.Time) {
	for probe, at := range a.at {
		if now.Sub(at) >= a.window {
			delete(a.at, probe)
		}
	}
}

func (a *illustrationAttempts) evictOldestLocked() {
	var victim string
	var oldest time.Time
	for probe, at := range a.at {
		if victim == "" || at.Before(oldest) {
			victim, oldest = probe, at
		}
	}
	if victim != "" {
		delete(a.at, victim)
	}
}

func (a *illustrationAttempts) size() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.at)
}
