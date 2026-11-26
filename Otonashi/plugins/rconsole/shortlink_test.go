package rconsole

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

func TestShortResolverFollowsBilibiliRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Redirect(writer, request, "https://www.bilibili.com/video/BV1xx411c7mD?p=2", http.StatusFound)
	}))
	defer server.Close()
	resolver := newShortResolver(server.Client())
	ref, err := resolver.resolve(context.Background(), videoRef{URL: server.URL + "/short"})
	if err != nil {
		t.Fatal(err)
	}
	if ref.ID != "BV1xx411c7mD" || ref.URL != "https://www.bilibili.com/video/BV1xx411c7mD" {
		t.Fatalf("resolved = %#v", ref)
	}
}

func TestShortResolverRejectsNonBilibiliRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Redirect(writer, request, "https://evil.example/video/BV1xx411c7mD", http.StatusFound)
	}))
	defer server.Close()
	resolver := newShortResolver(server.Client())
	if _, err := resolver.resolve(context.Background(), videoRef{URL: server.URL + "/short"}); err == nil {
		t.Fatal("non-Bilibili redirect was accepted")
	}
}

func TestShortResolverCachesB23Redirect(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/abc123" {
			http.NotFound(writer, request)
			return
		}
		hits.Add(1)
		http.Redirect(writer, request, "https://www.bilibili.com/video/BV1xx411c7mD", http.StatusFound)
	}))
	defer server.Close()
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: b23Transport{target: target, base: server.Client().Transport}}
	resolver := newShortResolver(client)
	store := newTestStore()
	resolver.bindStore(store)
	ref := videoRef{URL: "https://b23.tv/abc123"}
	for attempt := 0; attempt < 2; attempt++ {
		resolved, err := resolver.resolve(context.Background(), ref)
		if err != nil {
			t.Fatalf("attempt %d: %v", attempt, err)
		}
		if resolved.ID != "BV1xx411c7mD" || resolved.URL != canonicalVideoURL("BV1xx411c7mD") {
			t.Fatalf("attempt %d resolved = %#v", attempt, resolved)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("short-link requests = %d, want one cached redirect", hits.Load())
	}
	key := shortLinkCacheKey(ref.URL)
	if _, err := store.Get(context.Background(), key); err != nil {
		t.Fatalf("short-link result was not cached: %v", err)
	}
	if ttl := store.ttls[key]; ttl != shortLinkCacheTTL {
		t.Fatalf("short-link cache TTL = %s, want %s", ttl, shortLinkCacheTTL)
	}
}

func TestShortResolverDoesNotCacheRejectedRedirect(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		hits.Add(1)
		http.Redirect(writer, request, "https://evil.example/video/BV1xx411c7mD", http.StatusFound)
	}))
	defer server.Close()
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: b23Transport{target: target, base: server.Client().Transport}}
	resolver := newShortResolver(client)
	store := newTestStore()
	resolver.bindStore(store)
	ref := videoRef{URL: "https://b23.tv/evil"}
	for attempt := 0; attempt < 2; attempt++ {
		if _, err := resolver.resolve(context.Background(), ref); err == nil {
			t.Fatalf("attempt %d accepted a non-Bilibili redirect", attempt)
		}
	}
	if hits.Load() != 2 {
		t.Fatalf("short-link requests = %d, want rejected results to stay uncached", hits.Load())
	}
	if _, err := store.Get(context.Background(), shortLinkCacheKey(ref.URL)); err == nil {
		t.Fatal("rejected redirect was cached")
	}
}

func TestShortResolverRejectsNoRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	resolver := newShortResolver(server.Client())
	if _, err := resolver.resolve(context.Background(), videoRef{URL: server.URL + "/short"}); err == nil {
		t.Fatal("short link without redirect resolved")
	}
}
