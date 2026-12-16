package memes

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func memeRedirectServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remaining, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if remaining <= 0 {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("/?n=%d", remaining-1), http.StatusFound)
	}))
}

// TestDefaultMemeHTTPClientBoundsRedirects proves the generator client carries
// the standard guard, and that a loopback server (the managed meme-generator on
// 127.0.0.1:8000) still works: no private/loopback dial policy is installed.
func TestDefaultMemeHTTPClientBoundsRedirects(t *testing.T) {
	server := memeRedirectServer(t)
	defer server.Close()
	client := defaultMemeHTTPClient()

	allowed, err := client.Get(server.URL + "/?n=4")
	if err != nil {
		t.Fatalf("four hops were rejected: %v", err)
	}
	allowed.Body.Close()

	if _, err := client.Get(server.URL + "/?n=5"); err == nil {
		t.Fatal("a sixth hop was allowed")
	} else if !strings.Contains(err.Error(), "redirect limit") {
		t.Fatalf("unexpected redirect error: %v", err)
	}

	badScheme := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "file:///etc/passwd")
		w.WriteHeader(http.StatusFound)
	}))
	defer badScheme.Close()
	if _, err := client.Get(badScheme.URL); err == nil {
		t.Fatal("a file:// redirect was allowed")
	}
}

// TestFetchImageRejectsCredentialURLs keeps user:pass@ out of the request line,
// the error text and any proxy log; the server must never be reached.
func TestFetchImageRejectsCredentialURLs(t *testing.T) {
	var hits int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := &memeClient{http: server.Client()}
	target := strings.Replace(server.URL, "http://", "http://user:pass@", 1) + "/avatar.png"
	if _, err := client.fetchImage(context.Background(), target); err == nil {
		t.Fatal("a URL with userinfo was fetched")
	} else if strings.Contains(err.Error(), "user:pass") {
		t.Fatalf("the error echoed the credentials: %v", err)
	}
	if hits != 0 {
		t.Fatalf("the credential URL still reached the server (%d hits)", hits)
	}

	if _, err := client.fetchImage(context.Background(), "ftp://127.0.0.1/a.png"); err == nil {
		t.Fatal("a non-http(s) image URL was fetched")
	}
}
