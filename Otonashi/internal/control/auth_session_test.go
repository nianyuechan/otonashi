package control

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func sessionCookieValue(t *testing.T, result httpResult) string {
	t.Helper()
	for _, header := range result.headers.Values("Set-Cookie") {
		if !strings.HasPrefix(header, sessionCookieName+"=") {
			continue
		}
		value := strings.TrimPrefix(header, sessionCookieName+"=")
		if index := strings.IndexByte(value, ';'); index >= 0 {
			value = value[:index]
		}
		return value
	}
	t.Fatal("login response did not set a session cookie")
	return ""
}

func authSession(t *testing.T, client *http.Client, target, cookie string) httpResult {
	t.Helper()
	headers := map[string]string{}
	if cookie != "" {
		headers["Cookie"] = sessionCookieName + "=" + cookie
	}
	return doRequest(t, client, http.MethodGet, target+"/api/auth/session", nil, headers)
}

func TestSessionIsSignedAndUsableAsBearer(t *testing.T) {
	clock := newFakeClock()
	server := startTestServer(t, Options{Now: clock.Now})
	client := sessionClient(t)
	login := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"token": testControlToken}, nil)
	if login.status != http.StatusOK {
		t.Fatalf("login status = %d: %s", login.status, login.body)
	}
	session := sessionCookieValue(t, login)
	if !strings.HasPrefix(session, sessionVersionPrefix) {
		t.Fatalf("session = %q, want v1 prefix", session)
	}
	parts := strings.Split(session, ".")
	if len(parts) != 3 || len(parts[1]) == 0 || len(parts[2]) == 0 {
		t.Fatalf("session parts = %d", len(parts))
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("payload decode: %v", err)
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatalf("payload json: %v", err)
	}
	if claims["jti"] == "" || claims["exp"] == nil {
		t.Fatalf("claims = %v", claims)
	}
	if strings.Contains(session, testControlToken) {
		t.Fatal("session leaked the configured token")
	}
	if _, ok := server.sessions.verify(session); !ok {
		t.Fatal("freshly signed session did not verify")
	}

	// The same signed value must work as an explicit Bearer credential.
	bearerClient := sessionClient(t)
	info := doRequest(t, bearerClient, http.MethodGet, baseURL(server)+"/api/auth/session", nil, map[string]string{
		"Authorization": "Bearer " + session,
	})
	if info.status != http.StatusOK || info.decoded["authenticated"] != true || info.decoded["method"] != "session" {
		t.Fatalf("bearer session = %d %v", info.status, info.decoded)
	}
}

func TestSignedSessionSurvivesServerRestartWithSameToken(t *testing.T) {
	clock := newFakeClock()
	first := startTestServer(t, Options{Now: clock.Now})
	client := sessionClient(t)
	login := doRequest(t, client, http.MethodPost, baseURL(first)+"/api/auth/login", map[string]string{"token": testControlToken}, nil)
	if login.status != http.StatusOK {
		t.Fatalf("login status = %d", login.status)
	}
	session := sessionCookieValue(t, login)
	clock.Advance(time.Minute)

	second := startTestServer(t, Options{Now: clock.Now})
	info := authSession(t, sessionClient(t), baseURL(second), session)
	if info.status != http.StatusOK || info.decoded["authenticated"] != true {
		t.Fatalf("same token restart session = %d %v", info.status, info.decoded)
	}

	rotated := startTestServer(t, Options{Now: clock.Now, Token: "rotated-control-token"})
	rejected := doRequest(t, sessionClient(t), http.MethodGet, baseURL(rotated)+"/api/overview", nil, map[string]string{
		"Cookie": sessionCookieName + "=" + session,
	})
	if rejected.status != http.StatusUnauthorized {
		t.Fatalf("rotated token status = %d, want 401", rejected.status)
	}
}

func TestLogoutRevokesSignedSessionJTI(t *testing.T) {
	server := startTestServer(t, Options{})
	client := sessionClient(t)
	login := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"token": testControlToken}, nil)
	if login.status != http.StatusOK {
		t.Fatalf("login status = %d", login.status)
	}
	session := sessionCookieValue(t, login)
	logout := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/logout", nil, map[string]string{
		csrfHeader: "1", "Origin": "http://127.0.0.1:" + sessionPort(t, server),
	})
	if logout.status != http.StatusOK {
		t.Fatalf("logout status = %d: %s", logout.status, logout.body)
	}
	if server.sessions.revokedCount() != 1 {
		t.Fatalf("revoked count = %d, want 1", server.sessions.revokedCount())
	}
	replayed := doRequest(t, sessionClient(t), http.MethodGet, baseURL(server)+"/api/overview", nil, map[string]string{
		"Authorization": "Bearer " + session,
	})
	if replayed.status != http.StatusUnauthorized {
		t.Fatalf("replayed session status = %d, want 401", replayed.status)
	}
}

func TestLoginCodeIsSingleUseAndExpires(t *testing.T) {
	clock := newFakeClock()
	server := startTestServer(t, Options{Now: clock.Now})
	code, ttl, err := server.IssueLoginCode()
	if err != nil {
		t.Fatalf("IssueLoginCode: %v", err)
	}
	if code == "" || ttl != loginCodeTTL {
		t.Fatalf("code=%q ttl=%s", code, ttl)
	}
	if server.codes.count() != 1 {
		t.Fatalf("code count = %d", server.codes.count())
	}
	login := doRequest(t, sessionClient(t), http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"code": code}, nil)
	if login.status != http.StatusOK {
		t.Fatalf("code login status = %d: %s", login.status, login.body)
	}
	reused := doRequest(t, sessionClient(t), http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"code": code}, nil)
	if reused.status != http.StatusUnauthorized {
		t.Fatalf("reused code status = %d, want 401", reused.status)
	}
	if strings.Contains(string(reused.body), code) {
		t.Fatal("code rejection echoed the plaintext code")
	}

	expiredCode, _, err := server.IssueLoginCode()
	if err != nil {
		t.Fatalf("IssueLoginCode: %v", err)
	}
	clock.Advance(loginCodeTTL + time.Second)
	expired := doRequest(t, sessionClient(t), http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"code": expiredCode}, nil)
	if expired.status != http.StatusUnauthorized {
		t.Fatalf("expired code status = %d, want 401", expired.status)
	}
}

func TestLoginCodeConcurrentConsumptionOnlyOneWins(t *testing.T) {
	server := startTestServer(t, Options{})
	code, _, err := server.IssueLoginCode()
	if err != nil {
		t.Fatalf("IssueLoginCode: %v", err)
	}
	body, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		t.Fatal(err)
	}
	const attempts = 12
	statuses := make(chan int, attempts)
	var wg sync.WaitGroup
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			request, err := http.NewRequest(http.MethodPost, baseURL(server)+"/api/auth/login", bytes.NewReader(body))
			if err != nil {
				statuses <- 0
				return
			}
			request.Header.Set("Content-Type", "application/json")
			response, err := (&http.Client{Timeout: 5 * time.Second}).Do(request)
			if err != nil {
				statuses <- 0
				return
			}
			response.Body.Close()
			statuses <- response.StatusCode
		}()
	}
	wg.Wait()
	close(statuses)
	success := 0
	for status := range statuses {
		if status == http.StatusOK {
			success++
		}
		if status != http.StatusOK && status != http.StatusUnauthorized && status != http.StatusTooManyRequests {
			t.Fatalf("unexpected concurrent code status = %d", status)
		}
	}
	if success != 1 {
		t.Fatalf("concurrent code successes = %d, want exactly 1", success)
	}
}

func TestLoginRejectsMixedOrEmptyCredentials(t *testing.T) {
	server := startTestServer(t, Options{})
	client := sessionClient(t)
	cases := []map[string]any{
		{},
		{"token": "", "code": ""},
		{"token": testControlToken, "code": "anything"},
		{"token": "token", "code": "code"},
	}
	for _, body := range cases {
		result := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", body, nil)
		if result.status != http.StatusBadRequest {
			t.Fatalf("body %v status = %d, want 400", body, result.status)
		}
	}
	unknown := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", map[string]any{"code": "x", "extra": true}, nil)
	if unknown.status != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d, want 400", unknown.status)
	}
}

func TestLoginCodeSharesRateLimit(t *testing.T) {
	server := startTestServer(t, Options{})
	validCode, _, err := server.IssueLoginCode()
	if err != nil {
		t.Fatalf("IssueLoginCode: %v", err)
	}
	client := sessionClient(t)
	for i := 0; i < loginFailureLimit; i++ {
		result := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"code": "bad-code"}, nil)
		if result.status != http.StatusUnauthorized {
			t.Fatalf("bad code attempt %d status = %d", i, result.status)
		}
	}
	limited := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"code": validCode}, nil)
	if limited.status != http.StatusTooManyRequests {
		t.Fatalf("valid code after failures status = %d, want 429", limited.status)
	}
}

func TestLoginCodeStoreIsBoundedAndURLIsLoopback(t *testing.T) {
	clock := newFakeClock()
	server := startTestServer(t, Options{Now: clock.Now})
	var last string
	for i := 0; i < maxLoginCodes+3; i++ {
		code, _, err := server.IssueLoginCode()
		if err != nil {
			t.Fatalf("IssueLoginCode %d: %v", i, err)
		}
		last = code
	}
	if count := server.codes.count(); count != maxLoginCodes {
		t.Fatalf("code store count = %d, want %d", count, maxLoginCodes)
	}
	link, err := url.Parse(server.LoginURL(last))
	if err != nil {
		t.Fatal(err)
	}
	if link.Scheme != "http" || link.Host != server.Addr() || link.Path != "/" || link.RawQuery != "" || link.Query().Get("code") != "" {
		t.Fatalf("login URL = %s, want code only in the fragment", link)
	}
	fragment, err := url.ParseQuery(link.Fragment)
	if err != nil || fragment.Get("code") != last {
		t.Fatalf("login URL fragment = %q, want code=%q", link.Fragment, last)
	}
}
