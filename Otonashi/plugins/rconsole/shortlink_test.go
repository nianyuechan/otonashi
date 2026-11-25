package rconsole

import (
	"context"
	"net/http"
	"net/http/httptest"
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
