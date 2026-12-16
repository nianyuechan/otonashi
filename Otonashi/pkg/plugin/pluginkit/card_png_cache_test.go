package pluginkit

import (
	"bytes"
	"testing"
	"time"
)

func TestCardPNGCacheKeySeparatesTypeVersionAndHero(t *testing.T) {
	base := CardPNGKey("miao.profile.help", "1", "data:image/png;base64,AAAA")
	for _, other := range []string{
		CardPNGKey("rconsole.help", "1", "data:image/png;base64,AAAA"),
		CardPNGKey("miao.profile.help", "2", "data:image/png;base64,AAAA"),
		CardPNGKey("miao.profile.help", "1", "data:image/png;base64,BBBB"),
		CardPNGKey("miao.profile.help", "1", ""),
	} {
		if other == base {
			t.Fatalf("card PNG key collision: %q", other)
		}
	}
	if len(base) != 64 {
		t.Fatalf("key length = %d", len(base))
	}
}

func TestCardPNGCacheHitsEvictsAndClears(t *testing.T) {
	cache := NewCardPNGCache(2, 64<<10, time.Minute)
	cache.now = func() time.Time { return time.Unix(1000, 0) }
	first := []byte("first-card")
	cache.Put("a", first)
	first[0] = 'X'
	if image, ok := cache.Get("a"); !ok || !bytes.Equal(image, []byte("first-card")) {
		t.Fatalf("stored card was mutated through the caller slice: %q/%v", image, ok)
	}
	got, ok := cache.Get("a")
	if !ok {
		t.Fatal("stored card missing")
	}
	got[0] = 'Y'
	if image, _ := cache.Get("a"); image[0] != 'f' {
		t.Fatal("returned card shares storage with the cache")
	}
	cache.Put("b", []byte("second-card"))
	cache.Get("a") // a is now more recent than b
	cache.Put("c", []byte("third-card"))
	if _, ok := cache.Get("b"); ok {
		t.Fatal("least recently used entry was not evicted")
	}
	if _, ok := cache.Get("a"); !ok {
		t.Fatal("recent entry was evicted")
	}
	if _, ok := cache.Get("c"); !ok {
		t.Fatal("new entry was evicted")
	}

	cache.now = func() time.Time { return time.Unix(1000, 0).Add(2 * time.Minute) }
	if _, ok := cache.Get("a"); ok {
		t.Fatal("expired card stayed cached")
	}
	cache.Put("a", []byte("again"))
	if entries, bytes := cache.Size(); entries != 1 || bytes != int64(len("again")) {
		t.Fatalf("size = %d/%d", entries, bytes)
	}
	cache.Clear()
	if entries, bytes := cache.Size(); entries != 0 || bytes != 0 {
		t.Fatalf("clear left %d/%d", entries, bytes)
	}
}

func TestCardPNGCacheRejectsOversizedCard(t *testing.T) {
	cache := NewCardPNGCache(2, 8, time.Minute)
	cache.Put("huge", bytes.Repeat([]byte("x"), 9))
	if _, ok := cache.Get("huge"); ok {
		t.Fatal("oversized card exceeded the byte budget")
	}
}
