package control

import (
	"net/http"
	"strings"
	"testing"
)

func TestEmbeddedUIIndexAndSecurityHeaders(t *testing.T) {
	server := startTestServer(t, Options{})
	client := sessionClient(t)

	index := doRequest(t, client, http.MethodGet, baseURL(server)+"/", nil, nil)
	if index.status != http.StatusOK {
		t.Fatalf("index status = %d: %s", index.status, index.body)
	}
	if !strings.Contains(string(index.body), "OTONASHI") || !strings.Contains(string(index.body), "app.js") {
		t.Fatalf("index is not the control UI shell: %s", index.body)
	}
	if got := index.headers.Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
		t.Fatalf("index content type = %q", got)
	}
	if got := index.headers.Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("index cache-control = %q, want no-cache", got)
	}
	if index.headers.Get("ETag") == "" {
		t.Fatal("index is missing an ETag")
	}
	assertSecurityHeaders(t, index.headers)
}

func TestLoginBootstrapScriptUsesFragmentAndCleansBothCodeSources(t *testing.T) {
	server := startTestServer(t, Options{})
	asset := doRequest(t, sessionClient(t), http.MethodGet, baseURL(server)+"/assets/app.js", nil, nil)
	if asset.status != http.StatusOK {
		t.Fatalf("app.js status = %d: %s", asset.status, asset.body)
	}
	js := string(asset.body)
	for _, want := range []string{
		"window.location.hash.replace(/^#/, '')",
		"const code = hashParams.get('code') || params.get('code');",
		"hashParams.delete('code');",
		"params.delete('code');",
		"window.history.replaceState(null, '', cleanURL);",
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("app.js missing login bootstrap contract %q", want)
		}
	}
}

func TestEmbeddedAssetsCacheAndConditionalGet(t *testing.T) {
	server := startTestServer(t, Options{})
	client := sessionClient(t)

	asset := doRequest(t, client, http.MethodGet, baseURL(server)+"/assets/app.css", nil, nil)
	if asset.status != http.StatusOK {
		t.Fatalf("css status = %d: %s", asset.status, asset.body)
	}
	if !strings.Contains(string(asset.body), "--bg") || !strings.Contains(string(asset.body), ".login-card") {
		t.Fatal("css body does not look like the Otonashi control sheet")
	}
	if got := asset.headers.Get("Content-Type"); !strings.HasPrefix(got, "text/css") {
		t.Fatalf("css content type = %q", got)
	}
	if got := asset.headers.Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("asset cache-control = %q, want no-cache (revalidate before every use)", got)
	}
	etag := asset.headers.Get("ETag")
	if etag == "" {
		t.Fatal("asset is missing an ETag")
	}
	assertSecurityHeaders(t, asset.headers)

	conditional := doRequest(t, client, http.MethodGet, baseURL(server)+"/assets/app.css", nil, map[string]string{"If-None-Match": etag})
	if conditional.status != http.StatusNotModified {
		t.Fatalf("conditional status = %d, want 304", conditional.status)
	}
	if len(conditional.body) != 0 {
		t.Fatalf("conditional body = %q, want empty", conditional.body)
	}
	if conditional.headers.Get("ETag") != etag {
		t.Fatal("304 response lost the ETag")
	}
	if got := conditional.headers.Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("304 cache-control = %q, want no-cache", got)
	}

	stale := doRequest(t, client, http.MethodGet, baseURL(server)+"/assets/app.css", nil, map[string]string{"If-None-Match": `"stale-etag"`})
	if stale.status != http.StatusOK || len(stale.body) == 0 {
		t.Fatalf("stale ETag response = %d len=%d, want 200 with body", stale.status, len(stale.body))
	}

	head := doRequest(t, client, http.MethodHead, baseURL(server)+"/assets/app.js", nil, nil)
	if head.status != http.StatusOK || len(head.body) != 0 {
		t.Fatalf("HEAD js = %d len=%d", head.status, len(head.body))
	}
	if head.headers.Get("Content-Length") == "" {
		t.Fatal("HEAD response is missing Content-Length")
	}

	background := doRequest(t, client, http.MethodGet, baseURL(server)+"/assets/control-bg.webp", nil, nil)
	if background.status != http.StatusOK {
		t.Fatalf("background status = %d: %s", background.status, background.body)
	}
	if got := background.headers.Get("Content-Type"); got != "image/webp" {
		t.Fatalf("background content type = %q", got)
	}
	if len(background.body) < 12 || string(background.body[0:4]) != "RIFF" || string(background.body[8:12]) != "WEBP" {
		t.Fatalf("background is not a WebP payload: len=%d", len(background.body))
	}
	assertSecurityHeaders(t, background.headers)
}

func TestStaticUIRejectsTraversalAndUnknownPaths(t *testing.T) {
	server := startTestServer(t, Options{})
	client := sessionClient(t)
	for _, target := range []string{
		"/assets/..%2fserver.go",
		"/assets/%2e%2e%2fserver.go",
		"/assets/missing.css",
		"/assets/",
		"/does-not-exist",
		"/api/does-not-exist",
	} {
		result := doRequest(t, client, http.MethodGet, baseURL(server)+target, nil, nil)
		if result.status != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", target, result.status)
		}
		if strings.Contains(string(result.body), "package control") {
			t.Fatalf("%s leaked a source file", target)
		}
	}
}

func TestAPIResponsesKeepNoStoreAndCSP(t *testing.T) {
	server := startTestServer(t, Options{})
	client := sessionClient(t)

	session := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/auth/session", nil, nil)
	if session.status != http.StatusOK {
		t.Fatalf("session status = %d", session.status)
	}
	if got := session.headers.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("API cache-control = %q, want no-store", got)
	}
	assertSecurityHeaders(t, session.headers)

	unauthorized := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/overview", nil, nil)
	if unauthorized.status != http.StatusUnauthorized {
		t.Fatalf("overview status = %d", unauthorized.status)
	}
	if got := unauthorized.headers.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("401 cache-control = %q, want no-store", got)
	}
	assertSecurityHeaders(t, unauthorized.headers)
}

func TestStaticAssetsDoNotRequireAuthentication(t *testing.T) {
	server := startTestServer(t, Options{})
	client := sessionClient(t)

	for _, target := range []string{"/assets/app.css", "/assets/app.js", "/assets/favicon.svg", "/assets/control-bg.webp"} {
		result := doRequest(t, client, http.MethodGet, baseURL(server)+target, nil, nil)
		if result.status != http.StatusOK || len(result.body) == 0 {
			t.Fatalf("%s without auth = %d len=%d", target, result.status, len(result.body))
		}
	}
}

func assertSecurityHeaders(t *testing.T, headers http.Header) {
	t.Helper()
	if got := headers.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("x-content-type-options = %q", got)
	}
	if got := headers.Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("x-frame-options = %q", got)
	}
	csp := headers.Get("Content-Security-Policy")
	for _, token := range []string{
		"default-src 'self'",
		"script-src 'self'",
		"style-src 'self'",
		"img-src 'self'",
		"object-src 'none'",
		"frame-ancestors 'none'",
		"base-uri 'self'",
		"form-action 'self'",
	} {
		if !strings.Contains(csp, token) {
			t.Fatalf("CSP %q missing %q", csp, token)
		}
	}
}
