package pluginkit

import (
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTTLLRUCacheTTLExpiryAndStats(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cache := NewTTLLRUCache[string, string](TTLLRUCacheConfig[string]{
		MaxEntries: 4,
		MaxBytes:   64,
		SizeFn:     func(value string) int64 { return int64(len(value)) },
		Now:        func() time.Time { return now },
	})
	if !cache.Set("session", "payload", time.Minute) {
		t.Fatal("Set rejected a value within budget")
	}
	if !cache.Set("permanent", "keep", 0) {
		t.Fatal("Set rejected a permanent value")
	}
	if got, ok := cache.Get("session"); !ok || got != "payload" {
		t.Fatalf("Get(session) = %q, %v; want payload, true", got, ok)
	}
	if got, ok := cache.Get("permanent"); !ok || got != "keep" {
		t.Fatalf("Get(permanent) = %q, %v; want keep, true", got, ok)
	}
	stats := cache.Stats()
	want := CacheStats{Entries: 2, Bytes: int64(len("payload") + len("keep")), Hits: 2}
	if stats != want {
		t.Fatalf("stats = %+v, want %+v", stats, want)
	}

	// The entry expires exactly at its deadline: now >= expires is expired.
	now = now.Add(time.Minute)
	if got, ok := cache.Get("session"); ok {
		t.Fatalf("expired session = %q, want miss", got)
	}
	stats = cache.Stats()
	want = CacheStats{
		Entries:     1,
		Bytes:       int64(len("keep")),
		Hits:        2,
		Misses:      1,
		Expirations: 1,
	}
	if stats != want {
		t.Fatalf("stats after expiry = %+v, want %+v", stats, want)
	}
	if got, ok := cache.Get("permanent"); !ok || got != "keep" {
		t.Fatalf("permanent entry expired: %q, %v", got, ok)
	}

	now = now.Add(24 * time.Hour)
	if got, ok := cache.Get("permanent"); !ok || got != "keep" {
		t.Fatalf("zero-TTL entry expired: %q, %v", got, ok)
	}
}

func TestTTLLRUCacheStatsPrunesExpiredEntries(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cache := NewTTLLRUCache[string, int](TTLLRUCacheConfig[int]{
		MaxEntries: 4,
		Now:        func() time.Time { return now },
	})
	cache.Set("a", 1, time.Second)
	cache.Set("b", 2, time.Second)
	now = now.Add(2 * time.Second)
	stats := cache.Stats()
	if stats.Entries != 0 || stats.Bytes != 0 || stats.Expirations != 2 {
		t.Fatalf("stats = %+v, want 0 entries/bytes and 2 expirations", stats)
	}
	if got := cache.Len(); got != 0 {
		t.Fatalf("Len = %d, want 0", got)
	}
	if keys := cache.Keys(); len(keys) != 0 {
		t.Fatalf("Keys = %v, want empty", keys)
	}
}

func TestTTLLRUCacheLRUEvictionOrder(t *testing.T) {
	cache := NewTTLLRUCache[string, int](TTLLRUCacheConfig[int]{MaxEntries: 2})
	cache.Set("a", 1, 0)
	cache.Set("b", 2, 0)
	if got, ok := cache.Get("a"); !ok || got != 1 {
		t.Fatalf("Get(a) = %d, %v; want 1, true", got, ok)
	}
	if keys := cache.Keys(); !reflect.DeepEqual(keys, []string{"b", "a"}) {
		t.Fatalf("Keys = %v, want [b a]", keys)
	}
	cache.Set("c", 3, 0)
	if _, ok := cache.Get("b"); ok {
		t.Fatal("least recently used entry survived eviction")
	}
	if keys := cache.Keys(); !reflect.DeepEqual(keys, []string{"a", "c"}) {
		t.Fatalf("Keys after eviction = %v, want [a c]", keys)
	}
	stats := cache.Stats()
	if stats.Entries != 2 || stats.Evictions != 1 {
		t.Fatalf("stats = %+v, want 2 entries and 1 eviction", stats)
	}

	// Replacing an existing key refreshes recency without growing the cache.
	cache.Set("a", 10, 0)
	if keys := cache.Keys(); !reflect.DeepEqual(keys, []string{"c", "a"}) {
		t.Fatalf("Keys after replace = %v, want [c a]", keys)
	}
	if got, ok := cache.Get("a"); !ok || got != 10 {
		t.Fatalf("replaced value = %d, %v; want 10, true", got, ok)
	}
	if !cache.Contains("c") || cache.Contains("missing") {
		t.Fatal("Contains reported the wrong presence")
	}
	if keys := cache.Keys(); !reflect.DeepEqual(keys, []string{"c", "a"}) {
		t.Fatalf("Contains changed recency order: %v", keys)
	}
	if !cache.Delete("c") || cache.Delete("c") {
		t.Fatal("Delete did not report presence correctly")
	}
	if _, ok := cache.Get("c"); ok {
		t.Fatal("deleted entry still served")
	}
}

func TestTTLLRUCacheByteBudgetEviction(t *testing.T) {
	cache := NewTTLLRUCache[string, string](TTLLRUCacheConfig[string]{
		MaxEntries: 10,
		MaxBytes:   8,
		SizeFn:     func(value string) int64 { return int64(len(value)) },
	})
	if !cache.Set("a", "aaaa", 0) || !cache.Set("b", "bbbb", 0) {
		t.Fatal("Set rejected values within budget")
	}
	if _, ok := cache.Get("a"); !ok {
		t.Fatal("cached a missing")
	}
	if !cache.Set("c", "cccc", 0) {
		t.Fatal("Set rejected value that fits after eviction")
	}
	if _, ok := cache.Get("b"); ok {
		t.Fatal("least recently used value survived byte-budget eviction")
	}
	stats := cache.Stats()
	if stats.Entries != 2 || stats.Bytes != 8 || stats.Evictions != 1 {
		t.Fatalf("stats = %+v, want 2 entries, 8 bytes, 1 eviction", stats)
	}

	if cache.Set("huge", "123456789", 0) {
		t.Fatal("oversized value was accepted")
	}
	stats = cache.Stats()
	if stats.Entries != 2 || stats.Bytes != 8 || stats.Evictions != 1 {
		t.Fatalf("oversized Set changed stats: %+v", stats)
	}
	if _, ok := cache.Get("huge"); ok {
		t.Fatal("oversized value was cached")
	}

	if !cache.Set("a", "aa", 0) {
		t.Fatal("shrinking replacement was rejected")
	}
	if stats := cache.Stats(); stats.Entries != 2 || stats.Bytes != 6 {
		t.Fatalf("stats after shrink = %+v, want 2 entries and 6 bytes", stats)
	}
}

func TestTTLLRUCacheExpiredEntriesAreNotEvictions(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cache := NewTTLLRUCache[string, int](TTLLRUCacheConfig[int]{
		MaxEntries: 2,
		Now:        func() time.Time { return now },
	})
	cache.Set("expired", 1, time.Minute)
	cache.Set("live", 2, 0)
	now = now.Add(2 * time.Minute)
	cache.Set("new", 3, 0)
	stats := cache.Stats()
	if stats.Entries != 2 || stats.Expirations != 1 || stats.Evictions != 0 {
		t.Fatalf("stats = %+v, want 2 entries, 1 expiration and 0 evictions", stats)
	}
	if cache.Contains("expired") {
		t.Fatal("expired entry survived budget enforcement")
	}
	if _, ok := cache.Get("live"); !ok {
		t.Fatal("live entry was evicted instead of the expired one")
	}
	if _, ok := cache.Get("new"); !ok {
		t.Fatal("new entry missing")
	}
}

func TestTTLLRUCacheSetLimitsAndDefaults(t *testing.T) {
	cache := NewTTLLRUCache[string, int](TTLLRUCacheConfig[int]{
		MaxEntries: 3,
		MaxBytes:   16,
		SizeFn:     func(int) int64 { return 4 },
	})
	for _, key := range []string{"a", "b", "c"} {
		cache.Set(key, 1, 0)
	}
	cache.SetLimits(2, 16)
	stats := cache.Stats()
	if stats.Entries != 2 || stats.Evictions != 1 {
		t.Fatalf("stats after shrink = %+v, want 2 entries and 1 eviction", stats)
	}
	if cache.Contains("a") {
		t.Fatal("oldest entry survived SetLimits shrink")
	}
	cache.SetLimits(0, 0) // falls back to default entries, disables bytes
	if _, ok := cache.Get("b"); !ok {
		t.Fatal("b missing after SetLimits with defaults")
	}
	defaults := NewTTLLRUCache[string, int](TTLLRUCacheConfig[int]{})
	if defaults.maxEntries != defaultTTLLRUCacheEntries || defaults.now == nil {
		t.Fatalf("defaults = maxEntries %d nowNil %v", defaults.maxEntries, defaults.now == nil)
	}
	for i := 0; i < defaultTTLLRUCacheEntries+1; i++ {
		defaults.Set(string(rune('a'+i%26))+string(rune('a'+i/26)), i, 0)
	}
	if got, want := defaults.Stats().Entries, defaultTTLLRUCacheEntries; got != want {
		t.Fatalf("default budget entries = %d, want %d", got, want)
	}
}

func TestTTLLRUCacheNilAndZeroValueSafety(t *testing.T) {
	var nilCache *TTLLRUCache[string, int]
	if got, ok := nilCache.Get("k"); ok || got != 0 {
		t.Fatalf("nil Get = %d, %v; want 0, false", got, ok)
	}
	if nilCache.Set("k", 1, 0) {
		t.Fatal("nil Set reported success")
	}
	if nilCache.Delete("k") {
		t.Fatal("nil Delete reported success")
	}
	if nilCache.Contains("k") || nilCache.Len() != 0 || len(nilCache.Keys()) != 0 {
		t.Fatal("nil cache reported entries")
	}
	if stats := nilCache.Stats(); stats != (CacheStats{}) {
		t.Fatalf("nil Stats = %+v", stats)
	}
	nilCache.Clear()
	nilCache.SetLimits(1, 1)

	var zero TTLLRUCache[string, int]
	if !zero.Set("a", 7, 0) {
		t.Fatal("zero-value Set failed")
	}
	if got, ok := zero.Get("a"); !ok || got != 7 {
		t.Fatalf("zero-value Get = %d, %v; want 7, true", got, ok)
	}
	if stats := zero.Stats(); stats.Entries != 1 {
		t.Fatalf("zero-value stats = %+v", stats)
	}
}

func TestTTLLRUCacheOldestKeyNilEmptyAndOrder(t *testing.T) {
	var nilCache *TTLLRUCache[string, int]
	if key, ok := nilCache.OldestKey(); ok || key != "" {
		t.Fatalf("nil OldestKey = %q, %v; want empty, false", key, ok)
	}
	empty := NewTTLLRUCache[string, int](TTLLRUCacheConfig[int]{MaxEntries: 3})
	if key, ok := empty.OldestKey(); ok || key != "" {
		t.Fatalf("empty OldestKey = %q, %v; want empty, false", key, ok)
	}
	empty.Set("a", 1, 0)
	empty.Set("b", 2, 0)
	empty.Set("c", 3, 0)
	before := empty.Stats()
	if key, ok := empty.OldestKey(); !ok || key != "a" {
		t.Fatalf("OldestKey = %q, %v; want a, true", key, ok)
	}
	if keys := empty.Keys(); !reflect.DeepEqual(keys, []string{"a", "b", "c"}) {
		t.Fatalf("OldestKey changed recency order: %v", keys)
	}
	after := empty.Stats()
	if after.Hits != before.Hits || after.Misses != before.Misses || after.Expirations != before.Expirations {
		t.Fatalf("OldestKey changed stats: before=%+v after=%+v", before, after)
	}
	if _, ok := empty.Get("a"); !ok {
		t.Fatal("cached a missing")
	}
	if key, ok := empty.OldestKey(); !ok || key != "b" {
		t.Fatalf("OldestKey after Get(a) = %q, %v; want b, true", key, ok)
	}
	if keys := empty.Keys(); !reflect.DeepEqual(keys, []string{"b", "c", "a"}) {
		t.Fatalf("OldestKey changed refreshed order: %v", keys)
	}
	if !empty.Delete("b") {
		t.Fatal("Delete(b) failed")
	}
	if key, ok := empty.OldestKey(); !ok || key != "c" {
		t.Fatalf("OldestKey after Delete(b) = %q, %v; want c, true", key, ok)
	}
}

func TestTTLLRUCacheOldestKeySkipsExpiredTailEntries(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cache := NewTTLLRUCache[string, string](TTLLRUCacheConfig[string]{
		MaxEntries: 4,
		MaxBytes:   64,
		SizeFn:     func(value string) int64 { return int64(len(value)) },
		Now:        func() time.Time { return now },
	})
	cache.Set("exp1", "one", time.Minute)
	cache.Set("exp2", "two2", time.Minute)
	cache.Set("live", "alive", 0)
	now = now.Add(2 * time.Minute)
	if key, ok := cache.OldestKey(); !ok || key != "live" {
		t.Fatalf("OldestKey = %q, %v; want live, true", key, ok)
	}
	stats := cache.Stats()
	want := CacheStats{Entries: 1, Bytes: int64(len("alive")), Expirations: 2}
	if stats != want {
		t.Fatalf("stats = %+v, want %+v", stats, want)
	}
	if keys := cache.Keys(); !reflect.DeepEqual(keys, []string{"live"}) {
		t.Fatalf("Keys after pruning = %v, want [live]", keys)
	}

	allExpired := NewTTLLRUCache[string, int](TTLLRUCacheConfig[int]{
		MaxEntries: 2,
		Now:        func() time.Time { return now },
	})
	allExpired.Set("gone", 1, time.Second)
	now = now.Add(2 * time.Second)
	if key, ok := allExpired.OldestKey(); ok || key != "" {
		t.Fatalf("all-expired OldestKey = %q, %v; want empty, false", key, ok)
	}
	stats = allExpired.Stats()
	if stats.Entries != 0 || stats.Bytes != 0 || stats.Expirations != 1 {
		t.Fatalf("all-expired stats = %+v, want empty with 1 expiration", stats)
	}
}

func TestTTLLRUCacheConcurrentAccess(t *testing.T) {
	cache := NewTTLLRUCache[int, []byte](TTLLRUCacheConfig[[]byte]{
		MaxEntries: 16,
		MaxBytes:   1 << 12,
		SizeFn:     func(value []byte) int64 { return int64(len(value)) },
	})
	const workers = 8
	const iterations = 300
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				key := (id*7 + i) % 32
				switch i % 5 {
				case 0:
					cache.Set(key, []byte(strings.Repeat("x", (i%17)+1)), time.Duration(i%5)*time.Millisecond)
				case 1:
					cache.Get(key)
				case 2:
					cache.Contains(key)
				case 3:
					cache.Delete(key)
				case 4:
					cache.Set(key, []byte(strings.Repeat("y", (i%31)+1)), 0)
				}
			}
		}(worker)
	}
	for observer := 0; observer < 2; observer++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iterations/4; i++ {
				_ = cache.Stats()
				_ = cache.Len()
				_ = cache.Keys()
				if i%50 == 0 {
					cache.SetLimits(16, 1<<12)
				}
				if id == 0 && i%100 == 0 {
					cache.Clear()
				}
			}
		}(observer)
	}
	wg.Wait()
	stats := cache.Stats()
	if stats.Entries < 0 || stats.Entries > 16 {
		t.Fatalf("Entries = %d, want within [0,16]", stats.Entries)
	}
	if stats.Bytes < 0 || stats.Bytes > 1<<12 {
		t.Fatalf("Bytes = %d, want within [0,4096]", stats.Bytes)
	}
	cache.Clear()
	if stats := cache.Stats(); stats.Entries != 0 || stats.Bytes != 0 {
		t.Fatalf("stats after Clear = %+v, want empty", stats)
	}
}
