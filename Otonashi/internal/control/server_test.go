package control

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestStartRejectsNonLoopbackAndEmptyInputs(t *testing.T) {
	plugins := newFakeCatalog()
	settings := newFakeSettings()
	if _, err := Start(Options{Listen: "0.0.0.0:0", Token: "x", Plugins: plugins, Settings: settings}); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("non-loopback listen error = %v", err)
	}
	if _, err := Start(Options{Listen: "127.0.0.1:0", Token: "", Plugins: plugins, Settings: settings}); err == nil {
		t.Fatal("empty token accepted")
	}
	if _, err := Start(Options{Listen: "", Token: "x", Plugins: plugins, Settings: settings}); err == nil {
		t.Fatal("empty listen accepted")
	}
	if _, err := Start(Options{Listen: "127.0.0.1:0", Token: "x", Settings: settings}); err == nil {
		t.Fatal("missing plugin catalog accepted")
	}
	if _, err := Start(Options{Listen: "127.0.0.1:0", Token: "x", Plugins: plugins}); err == nil {
		t.Fatal("missing settings service accepted")
	}
}

func TestUnauthenticatedRequestsAreRejected(t *testing.T) {
	catalog := newFakeCatalog()
	catalog.infos = []PluginInfo{{ID: "demo", Running: true}}
	server := startTestServer(t, Options{Plugins: catalog})
	client := sessionClient(t)

	result := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/overview", nil, nil)
	if result.status != http.StatusUnauthorized {
		t.Fatalf("anonymous overview status = %d, want 401", result.status)
	}
	if code := errorCode(result.decoded); code != "unauthorized" {
		t.Fatalf("error code = %q", code)
	}
	result = doRequest(t, client, http.MethodGet, baseURL(server)+"/api/overview", nil, map[string]string{"Authorization": "Bearer wrong"})
	if result.status != http.StatusUnauthorized {
		t.Fatalf("wrong bearer status = %d, want 401", result.status)
	}
	result = doRequest(t, client, http.MethodGet, baseURL(server)+"/api/overview", nil, bearer())
	if result.status != http.StatusOK {
		t.Fatalf("valid bearer status = %d: %s", result.status, result.body)
	}
	root := doRequest(t, client, http.MethodGet, baseURL(server)+"/", nil, nil)
	if root.status != http.StatusOK {
		t.Fatalf("root status = %d", root.status)
	}
}

func TestBearerSkipsCSRFButCookieDoesNot(t *testing.T) {
	catalog := newFakeCatalog()
	catalog.infos = []PluginInfo{{ID: "demo"}}
	server := startTestServer(t, Options{Plugins: catalog})
	client := sessionClient(t)

	result := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/plugins/demo/enable", nil, bearer())
	if result.status != http.StatusOK {
		t.Fatalf("bearer enable status = %d: %s", result.status, result.body)
	}
	enabled, _ := catalog.calls()
	if len(enabled) != 1 || enabled[0] != "demo" {
		t.Fatalf("enable calls = %v", enabled)
	}

	login := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"token": testControlToken}, nil)
	if login.status != http.StatusOK {
		t.Fatalf("login status = %d: %s", login.status, login.body)
	}
	result = doRequest(t, client, http.MethodPost, baseURL(server)+"/api/plugins/demo/disable", nil, nil)
	if result.status != http.StatusForbidden {
		t.Fatalf("cookie disable without CSRF header = %d, want 403", result.status)
	}
	result = doRequest(t, client, http.MethodPost, baseURL(server)+"/api/plugins/demo/disable", nil, map[string]string{
		csrfHeader: "1", "Origin": "http://evil.example:" + sessionPort(t, server),
	})
	if result.status != http.StatusForbidden {
		t.Fatalf("cross-origin disable = %d, want 403", result.status)
	}
	result = doRequest(t, client, http.MethodPost, baseURL(server)+"/api/plugins/demo/disable", nil, map[string]string{
		csrfHeader: "1", "Origin": "http://127.0.0.1:" + sessionPort(t, server),
	})
	if result.status != http.StatusOK {
		t.Fatalf("same-origin disable = %d: %s", result.status, result.body)
	}
	_, disabled := catalog.calls()
	if len(disabled) != 1 || disabled[0] != "demo" {
		t.Fatalf("disable calls = %v", disabled)
	}
}

func TestBearerSessionSkipsCSRFForUnsafeMethod(t *testing.T) {
	catalog := newFakeCatalog()
	catalog.infos = []PluginInfo{{ID: "demo"}}
	catalog.schemas["demo"] = boolSchema()
	settings := newFakeSettings()
	server := startTestServer(t, Options{Plugins: catalog, Settings: settings})
	client := sessionClient(t)
	login := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"token": testControlToken}, nil)
	if login.status != http.StatusOK {
		t.Fatalf("login status = %d: %s", login.status, login.body)
	}
	session := sessionCookieValue(t, login)
	target := baseURL(server) + "/api/plugins/demo/config"
	body := map[string]any{"defaults": map[string]any{"enabled": true}}

	cookieResult := doRequest(t, client, http.MethodPut, target, body, nil)
	if cookieResult.status != http.StatusForbidden {
		t.Fatalf("cookie PUT without CSRF header = %d, want 403", cookieResult.status)
	}
	bearerResult := doRequest(t, sessionClient(t), http.MethodPut, target, body, map[string]string{
		"Authorization": "Bearer " + session,
	})
	if bearerResult.status != http.StatusOK {
		t.Fatalf("bearer session PUT without CSRF header = %d: %s", bearerResult.status, bearerResult.body)
	}
	if _, ok := settings.savedLayers("demo"); !ok {
		t.Fatal("bearer session PUT did not reach the settings service")
	}
}

func TestLoginSessionLogoutAndCookieAttributes(t *testing.T) {
	server := startTestServer(t, Options{})
	client := sessionClient(t)

	login := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"token": testControlToken}, nil)
	if login.status != http.StatusOK {
		t.Fatalf("login status = %d: %s", login.status, login.body)
	}
	cookies := login.headers.Values("Set-Cookie")
	if len(cookies) != 1 {
		t.Fatalf("set-cookie count = %d", len(cookies))
	}
	cookie := strings.ToLower(cookies[0])
	for _, want := range []string{"httponly", "samesite=strict", "path=/"} {
		if !strings.Contains(cookie, want) {
			t.Fatalf("cookie %q missing %s", cookie, want)
		}
	}
	if _, ok := login.decoded["session_token"]; ok {
		t.Fatal("login must not expose the session token outside the HttpOnly cookie")
	}

	session := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/auth/session", nil, nil)
	if session.status != http.StatusOK || session.decoded["authenticated"] != true || session.decoded["method"] != "session" {
		t.Fatalf("session = %d %v", session.status, session.decoded)
	}

	logout := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/logout", nil, map[string]string{
		csrfHeader: "1", "Origin": "http://localhost:" + sessionPort(t, server),
	})
	if logout.status != http.StatusOK {
		t.Fatalf("logout status = %d: %s", logout.status, logout.body)
	}
	session = doRequest(t, client, http.MethodGet, baseURL(server)+"/api/auth/session", nil, nil)
	if session.decoded["authenticated"] != false {
		t.Fatalf("session after logout = %v", session.decoded)
	}
	protected := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/overview", nil, nil)
	if protected.status != http.StatusUnauthorized {
		t.Fatalf("protected after logout = %d, want 401", protected.status)
	}
}

func TestLoginRateLimitAndWindowReset(t *testing.T) {
	clock := newFakeClock()
	server := startTestServer(t, Options{Now: clock.Now})
	client := sessionClient(t)

	for i := 0; i < loginFailureLimit; i++ {
		result := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"token": "bad"}, nil)
		if result.status != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d", i, result.status)
		}
	}
	limited := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"token": testControlToken}, nil)
	if limited.status != http.StatusTooManyRequests {
		t.Fatalf("limited status = %d, want 429", limited.status)
	}
	if got := limited.headers.Get("Retry-After"); got != "60" {
		t.Fatalf("immediate Retry-After = %q, want 60", got)
	}
	clock.Advance(45 * time.Second)
	halfway := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"token": testControlToken}, nil)
	if halfway.status != http.StatusTooManyRequests {
		t.Fatalf("halfway status = %d, want 429", halfway.status)
	}
	if got := halfway.headers.Get("Retry-After"); got != "15" {
		t.Fatalf("halfway Retry-After = %q, want 15", got)
	}
	clock.Advance(14*time.Second + 900*time.Millisecond)
	nearWindowEnd := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"token": testControlToken}, nil)
	if nearWindowEnd.status != http.StatusTooManyRequests {
		t.Fatalf("near-window-end status = %d, want 429", nearWindowEnd.status)
	}
	if got := nearWindowEnd.headers.Get("Retry-After"); got != "1" {
		t.Fatalf("near-window-end Retry-After = %q, want 1", got)
	}
	clock.Advance(200 * time.Millisecond)
	allowed := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"token": testControlToken}, nil)
	if allowed.status != http.StatusOK {
		t.Fatalf("after window status = %d: %s", allowed.status, allowed.body)
	}
}

func TestSessionExpires(t *testing.T) {
	clock := newFakeClock()
	server := startTestServer(t, Options{Now: clock.Now, SessionTTL: time.Minute})
	client := sessionClient(t)
	login := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"token": testControlToken}, nil)
	if login.status != http.StatusOK {
		t.Fatalf("login status = %d", login.status)
	}
	clock.Advance(2 * time.Minute)
	session := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/auth/session", nil, nil)
	if session.decoded["authenticated"] != false {
		t.Fatalf("expired session still authenticated: %v", session.decoded)
	}
	protected := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/overview", nil, nil)
	if protected.status != http.StatusUnauthorized {
		t.Fatalf("expired session status = %d", protected.status)
	}
}

func TestLoginRejectsCrossSiteOrigin(t *testing.T) {
	server := startTestServer(t, Options{})
	client := sessionClient(t)
	result := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"token": testControlToken},
		map[string]string{"Origin": "http://evil.example"})
	if result.status != http.StatusForbidden {
		t.Fatalf("cross-origin login status = %d, want 403", result.status)
	}
	result = doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"token": testControlToken},
		map[string]string{
			"Origin":         "http://127.0.0.1:" + sessionPort(t, server),
			"Sec-Fetch-Site": "cross-site",
		})
	if result.status != http.StatusForbidden {
		t.Fatalf("cross-site fetch login status = %d, want 403", result.status)
	}
}

func TestCloseStopsListenerAndIsIdempotent(t *testing.T) {
	server := startTestServer(t, Options{})
	if server.Addr() == "" {
		t.Fatal("server did not bind")
	}
	if err := server.Close(); err != nil {
		t.Fatalf("first close: %v", err)
	}
	if err := server.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	select {
	case <-server.done:
	case <-time.After(time.Second):
		t.Fatal("serve goroutine did not exit after Close")
	}
	client := &http.Client{Timeout: 500 * time.Millisecond}
	if _, err := client.Get(baseURL(server) + "/"); err == nil {
		t.Fatal("listener still reachable after close")
	}
}

func TestPluginOperationErrors(t *testing.T) {
	catalog := newFakeCatalog()
	catalog.err = context.DeadlineExceeded
	server := startTestServer(t, Options{Plugins: catalog})
	client := sessionClient(t)
	result := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/plugins/demo/enable", nil, bearer())
	if result.status != http.StatusGatewayTimeout {
		t.Fatalf("deadline status = %d, want 504", result.status)
	}
}

func errorCode(decoded map[string]any) string {
	body, _ := decoded["error"].(map[string]any)
	code, _ := body["code"].(string)
	return code
}
