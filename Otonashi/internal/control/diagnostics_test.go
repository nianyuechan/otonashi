package control

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/observability"
)

func diagnosticOptions(t *testing.T) Options {
	t.Helper()
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "all_proxy", "no_proxy"} {
		t.Setenv(key, "")
	}
	return Options{
		Now: func() time.Time { return time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC) },
		Status: func() observability.StatusSnapshot {
			snap := statusWithCounters()
			snap.OneBot.Connected = true
			return snap
		},
		Accounts:    func() []Account { return []Account{{AccountID: 987654321, Online: true}, {AccountID: 987654322}} },
		Diagnostics: DiagnosticConfig{Backend: "redis", TokenConfigured: true, MastersConfigured: true, Forward: true},
	}
}

func diagnosticRequest(t *testing.T, s *Server, want string) diagnosticReport {
	t.Helper()
	result := doRequest(t, http.DefaultClient, "GET", baseURL(s)+"/api/diagnostics", nil, bearer())
	var report diagnosticReport
	if result.status != 200 || result.headers.Get("Cache-Control") != "no-store" || json.Unmarshal(result.body, &report) != nil || report.Overall != want || len(report.Checks) != 6 || report.Duration < 0 || report.Duration > 2500 || report.CheckedAt != "2026-12-19T04:00:00+08:00" {
		t.Fatalf("invalid report status=%d overall=%s checks=%d", result.status, report.Overall, len(report.Checks))
	}
	for i, id := range []string{"onebot", "render", "proxy", "storage", "runtime", "config"} {
		c := report.Checks[i]
		if c.ID != id || c.Title == "" || c.Summary == "" || len(c.Metrics) == 0 || !strings.Contains(report.Plain, c.Title) || c.Status != "ok" && c.Suggestion == "" {
			t.Errorf("incomplete check %s", id)
		}
	}
	for _, secret := range []string{testControlToken, "fake-user", "fake-password", "fake-render-token", "fake-bot-token", "private-db", "987654321", "987654322", "private-chat"} {
		if strings.Contains(string(result.body), secret) || strings.Contains(report.Plain, secret) {
			t.Error("sensitive data in diagnostics")
		}
	}
	return report
}

func TestDiagnosticsAuthAndReport(t *testing.T) {
	opts := diagnosticOptions(t)
	var hits atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.RequestURI != "/readyz" || r.Header.Get("Authorization") != "" || r.Method != "GET" {
			t.Error("unexpected render probe")
		}
		io.WriteString(w, `{"ready":true,"browser_alive":true,"workers":3,"webpage":"ready","reason":"private-chat fake-bot-token"}`)
	}))
	defer mock.Close()
	opts.Diagnostics.RenderURL = mock.URL + "/private-db?token=fake-render-token"
	opts.Diagnostics.Backend = "sqlite"
	opts.Diagnostics.SQLitePath = filepath.Join(t.TempDir(), "private-db")
	for suffix, size := range map[string]int{"": 2048, "-wal": 513} {
		if err := os.WriteFile(opts.Diagnostics.SQLitePath+suffix, make([]byte, size), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HTTP_PROXY", strings.Replace(mock.URL, "://", "://fake-user:fake-password@", 1)+"/private-db?secret=fake-render-token")
	t.Setenv("ALL_PROXY", "socks5://fake-user:fake-password@proxy.invalid:1080")
	t.Setenv("NO_PROXY", "bilibili.com,MIHOYO.COM,qq.com,,")
	server := startTestServer(t, opts)
	for _, headers := range []map[string]string{nil, {"Authorization": "Bearer invalid"}} {
		if got := doRequest(t, http.DefaultClient, "GET", baseURL(server)+"/api/diagnostics", nil, headers); got.status != 401 || hits.Load() != 0 {
			t.Fatal("authentication must precede probes")
		}
	}
	report := diagnosticRequest(t, server, "healthy")
	checks := report.Checks
	if hits.Load() != 1 || checks[0].Metrics["online"] != float64(1) || checks[1].Metrics["webpage"] != "ready" || checks[1].Metrics["workers"] != float64(3) {
		t.Fatal("bad snapshot")
	}
	proxy := checks[2].Metrics
	if proxy["HTTP_PROXY"] != mock.URL || proxy["HTTP_PROXY_tcp"] != true || proxy["no_proxy_count"] != float64(3) || proxy["qq.com"] != true || proxy["bilibili.com"] != true || proxy["mihoyo.com"] != true {
		t.Fatal("proxy snapshot mismatch")
	}
	db := checks[3].Metrics
	if db["database_bytes"] != float64(2048) || db["wal_bytes"] != float64(513) {
		t.Fatal("bad file sizes")
	}
	runtimeMetrics := checks[4].Metrics
	if runtimeMetrics["cooldown_entries"] != float64(3) || runtimeMetrics["cooldown_evictions"] != float64(7) {
		t.Fatalf("runtime cooldown metrics = %v / %v, want 3 / 7", runtimeMetrics["cooldown_entries"], runtimeMetrics["cooldown_evictions"])
	}
	for _, want := range []string{"cooldown_entries = 3", "cooldown_evictions = 7"} {
		if !strings.Contains(report.Plain, want) {
			t.Fatalf("plain summary missing %q: %s", want, report.Plain)
		}
	}
	if err := os.Remove(opts.Diagnostics.SQLitePath + "-wal"); err != nil {
		t.Fatal(err)
	}
	if c := storageDiagnostic(opts.Diagnostics); c.Status != "ok" || c.Metrics["wal_bytes"] != int64(0) {
		t.Fatal("missing WAL must be optional")
	}
	opts.Diagnostics.SQLitePath += ".absent"
	if c := storageDiagnostic(opts.Diagnostics); c.Status != "warn" {
		t.Fatal("missing main DB")
	}
}

func TestDiagnosticsRestrictedRender(t *testing.T) {
	opts := diagnosticOptions(t)
	for _, raw := range []string{"https://localhost", "http://example.invalid", "http://localhost.invalid", "http://192.0.2.1", "http://user@127.0.0.1", "file:///private-db", "http://[::]"} {
		if c := renderDiagnostic(t.Context(), raw); c.Status != "warn" {
			t.Error("expected skipped probe")
		}
	}
	if localIP("localhost") != "127.0.0.1" || localIP("127.3.4.5") != "127.3.4.5" || localIP("::1") != "::1" {
		t.Fatal("loopback addresses rejected")
	}
	opts.Diagnostics.RenderURL = "http://example.invalid/private-db"
	diagnosticRequest(t, startTestServer(t, opts), "degraded")
	opts.Status = statusWithCounters
	diagnosticRequest(t, startTestServer(t, opts), "unhealthy")

	var redirected atomic.Bool
	dst := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected.Store(true) }))
	defer dst.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, dst.URL, 302) }))
	defer redirect.Close()
	if c := renderDiagnostic(t.Context(), redirect.URL); c.Status != "error" || redirected.Load() {
		t.Error("redirect was followed")
	}
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer slow.Close()
	start := time.Now()
	if c := renderDiagnostic(t.Context(), slow.URL); c.Status != "error" || time.Since(start) > 1800*time.Millisecond {
		t.Error("probe failed to respect timeout")
	}
}

func TestDiagnosticsProxyBudget(t *testing.T) {
	calls := 0
	get := func(k string) string {
		switch k {
		case "HTTP_PROXY", "HTTPS_PROXY":
			return "localhost:10001"
		case "ALL_PROXY":
			return "http://proxy.invalid:10001"
		}
		return ""
	}
	c := proxyDiagnostic(t.Context(), get, func(ctx context.Context, addr string) bool {
		calls++
		until, ok := ctx.Deadline()
		if !ok || time.Until(until) > 300*time.Millisecond || addr != "127.0.0.1:10001" {
			t.Error("unsafe proxy probe")
		}
		return false
	})
	if c.Status != "warn" || calls != 1 || !strings.Contains(c.Suggestion, "start-otonashi.ps1") {
		t.Errorf("invalid dead proxy warning, calls=%d", calls)
	}
}

func TestDiagnosticsConcurrent(t *testing.T) {
	opts := diagnosticOptions(t)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"ready":true,"browser_alive":true,"workers":2}`)
	}))
	defer mock.Close()
	opts.Diagnostics.RenderURL = mock.URL
	s := startTestServer(t, opts)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			req, err := http.NewRequestWithContext(t.Context(), "GET", baseURL(s)+"/api/diagnostics", nil)
			if err != nil {
				t.Error(err)
				return
			}
			req.Header.Set("Authorization", "Bearer "+testControlToken)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			var report diagnosticReport
			if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&report) != nil || report.Overall != "healthy" || len(report.Checks) != 6 || report.Checks[1].Metrics["webpage"] != "unknown" {
				t.Error("bad concurrent response")
			}
		}()
	}
	close(start)
	wg.Wait()
}

func TestDiagnosticsDeadLocalProxyAndWebpageWarning(t *testing.T) {
	opts := diagnosticOptions(t)
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	t.Setenv("HTTPS_PROXY", dead.URL)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"ready":true,"browser_alive":true,"workers":2,"webpage":"not_ready"}`)
	}))
	defer mock.Close()
	opts.Diagnostics.RenderURL = mock.URL
	report := diagnosticRequest(t, startTestServer(t, opts), "degraded")
	if report.Checks[1].Status != "warn" || report.Checks[2].Status != "warn" || !strings.Contains(report.Plain, "start-otonashi.ps1") {
		t.Fatal("missing local proxy or webpage warning")
	}
}

func TestDiagnosticsTotalBudget(t *testing.T) {
	opts := diagnosticOptions(t)
	release := make(chan struct{})
	opts.Status = func() observability.StatusSnapshot { <-release; return statusWithCounters() }
	s := startTestServer(t, opts)
	defer close(release)
	req := httptest.NewRequest("GET", "/api/diagnostics", nil)
	req.Header.Set("Authorization", "Bearer "+testControlToken)
	w := httptest.NewRecorder()
	start := time.Now()
	s.httpServer.Handler.ServeHTTP(w, req)
	if w.Code != http.StatusGatewayTimeout || time.Since(start) > 2500*time.Millisecond {
		t.Errorf("overall timeout status=%d elapsed=%v", w.Code, time.Since(start))
	}
}
