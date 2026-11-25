package logier

import (
	"fmt"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestHelpImageKeyTracksHTMLAndOptions(t *testing.T) {
	base := sdk.RenderOptions{Width: 825, Height: 1278, DeviceScaleFactor: 2, WaitUntil: sdk.WaitDocumentStable, WaitSelector: "#ready"}
	key := helpImageKey("<html>one</html>", base)
	if key == "" {
		t.Fatal("empty cache key")
	}
	if key == helpImageKey("<html>two</html>", base) {
		t.Fatal("a different menu produced the same cache key")
	}
	changed := base
	changed.Height = 1288
	if key == helpImageKey("<html>one</html>", changed) {
		t.Fatal("a different page height produced the same cache key")
	}
	changed = base
	changed.DeviceScaleFactor = 1
	if key == helpImageKey("<html>one</html>", changed) {
		t.Fatal("a different scale factor produced the same cache key")
	}
}

func TestHelpImageCacheHonoursTTLAndEviction(t *testing.T) {
	now := time.Date(2026, 11, 18, 9, 0, 0, 0, time.Local)
	cache := newHelpImageCache(func() time.Time { return now })
	cache.maxEntries = 2
	cache.maxBytes = 1 << 20
	for i := 0; i < 3; i++ {
		cache.add(fmt.Sprintf("k%d", i), []byte{byte(i), 1, 2, 3})
	}
	entries, _ := cache.size()
	if entries != 2 {
		t.Fatalf("entries = %d, want 2 after eviction", entries)
	}
	if _, ok := cache.get("k0"); ok {
		t.Fatal("oldest entry survived eviction")
	}
	if _, ok := cache.get("k2"); !ok {
		t.Fatal("newest entry was evicted")
	}
	now = now.Add(helpImageCacheTTL + time.Minute)
	if _, ok := cache.get("k2"); ok {
		t.Fatal("expired entry was still served")
	}
}

func TestHelpImageCacheSkipsOversizeImage(t *testing.T) {
	cache := newHelpImageCache(nil)
	cache.maxBytes = 8
	cache.add("big", make([]byte, 9))
	if entries, bytes := cache.size(); entries != 0 || bytes != 0 {
		t.Fatalf("oversize image was cached: entries=%d bytes=%d", entries, bytes)
	}
}

// TestHelpImageCacheIndexStaysBounded is the 2026-11-18 review counterexample
// turned into a regression: 1000 distinct help pages must leave 4 images behind,
// not 4 images plus ~1000 dead index keys. The old evict() deleted the map entry
// and nothing else, so `order` grew without bound and every eviction re-scanned
// the dead prefix.
func TestHelpImageCacheIndexStaysBounded(t *testing.T) {
	now := time.Date(2026, 11, 18, 9, 0, 0, 0, time.Local)
	cache := newHelpImageCache(func() time.Time { return now })
	for i := 0; i < 1000; i++ {
		cache.add(fmt.Sprintf("help-%04d", i), make([]byte, 64))
	}
	entries, bytes, index := cache.metadata()
	if entries != helpImageCacheEntries {
		t.Fatalf("entries = %d, want %d", entries, helpImageCacheEntries)
	}
	if index != entries {
		t.Fatalf("index = %d, want %d (every evicted key must leave the index)", index, entries)
	}
	if bytes != int64(entries*64) {
		t.Fatalf("bytes = %d, want %d", bytes, entries*64)
	}
	if _, ok := cache.get("help-0999"); !ok {
		t.Fatal("newest page was evicted")
	}
	if _, ok := cache.get("help-0000"); ok {
		t.Fatal("oldest page survived eviction")
	}
}

// TestHelpImageCachePruneDropsIndexToo covers the TTL path: expired data must
// not leave index slots behind either.
func TestHelpImageCachePruneDropsIndexToo(t *testing.T) {
	now := time.Date(2026, 11, 18, 9, 0, 0, 0, time.Local)
	cache := newHelpImageCache(func() time.Time { return now })
	for i := 0; i < helpImageCacheEntries; i++ {
		cache.add(fmt.Sprintf("page-%d", i), []byte{byte(i)})
	}
	now = now.Add(helpImageCacheTTL + time.Minute)
	if _, ok := cache.get("page-0"); ok {
		t.Fatal("expired page was served")
	}
	entries, bytes, index := cache.metadata()
	if entries != 0 || bytes != 0 || index != 0 {
		t.Fatalf("after expiry entries=%d bytes=%d index=%d, want all zero", entries, bytes, index)
	}
}

// TestHelpImageCacheReuseKeepsHotEntry pins the LRU order the index owns: a
// hit must protect the page from the next eviction.
func TestHelpImageCacheReuseKeepsHotEntry(t *testing.T) {
	now := time.Date(2026, 11, 18, 9, 0, 0, 0, time.Local)
	cache := newHelpImageCache(func() time.Time { return now })
	cache.maxEntries = 2
	cache.maxBytes = 1 << 20
	cache.add("a", []byte{1})
	cache.add("b", []byte{2})
	if _, ok := cache.get("a"); !ok {
		t.Fatal("cached page a missing")
	}
	cache.add("c", []byte{3})
	if _, ok := cache.get("a"); !ok {
		t.Fatal("recently used page a was evicted")
	}
	if _, ok := cache.get("b"); ok {
		t.Fatal("least recently used page b survived")
	}
	if entries, _, index := cache.metadata(); entries != 2 || index != 2 {
		t.Fatalf("entries=%d index=%d, want 2 and 2", entries, index)
	}
}
