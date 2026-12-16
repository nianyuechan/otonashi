package rconsole

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func redirectChainServer(t *testing.T, seen *http.Header) *httptest.Server {
	t.Helper()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			*seen = r.Header.Clone()
		}
		remaining, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if remaining <= 0 {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("/?n=%d", remaining-1), http.StatusFound)
	})
	return httptest.NewServer(handler)
}

// TestNewBiliHTTPClientBoundsRedirects keeps the dedicated Bilibili pool on the
// shared redirect guard without adding any host allow-list or loopback dial
// policy: the short-link redirector, the API and the CDN share this client.
func TestNewBiliHTTPClientBoundsRedirects(t *testing.T) {
	server := redirectChainServer(t, nil)
	defer server.Close()
	client := newBiliHTTPClient()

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
		w.Header().Set("Location", "ftp://cdn.example.com/file")
		w.WriteHeader(http.StatusFound)
	}))
	defer badScheme.Close()
	if _, err := client.Get(badScheme.URL); err == nil {
		t.Fatal("a non-http(s) redirect was allowed")
	}

	credentials := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "https://user:pass@cdn.example.com/file")
		w.WriteHeader(http.StatusFound)
	}))
	defer credentials.Close()
	if _, err := client.Get(credentials.URL); err == nil {
		t.Fatal("a redirect URL carrying credentials was allowed")
	}
}

// TestBiliRedirectKeepsRefererAndDropsCredentials proves the header rule on a
// real cross-host hop (127.0.0.1 -> localhost is a different host string).
func TestBiliRedirectKeepsRefererAndDropsCredentials(t *testing.T) {
	var received http.Header
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	port := strings.TrimPrefix(target.URL, "http://127.0.0.1:")
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "http://localhost:"+port+"/cover.jpg")
		w.WriteHeader(http.StatusFound)
	}))
	defer source.Close()

	request, err := http.NewRequest(http.MethodGet, source.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer secret")
	request.Header.Set("Cookie", "session=1")
	request.Header.Set("Referer", "https://www.bilibili.com/video/BV1")
	response, err := newBiliHTTPClient().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if received == nil {
		t.Fatal("the redirect target was never reached")
	}
	if got := received.Get("Authorization"); got != "" {
		t.Fatalf("Authorization crossed hosts: %q", got)
	}
	if got := received.Get("Cookie"); got != "" {
		t.Fatalf("Cookie crossed hosts: %q", got)
	}
	if got := received.Get("Referer"); got == "" {
		t.Fatal("Referer was dropped; the CDN requires it")
	}
}
