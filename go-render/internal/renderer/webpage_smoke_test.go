package renderer

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

func webpageSmokeConfig(executable string, port int) WebpageServiceConfig {
	return WebpageServiceConfig{
		ChromiumPath:         executable,
		Concurrency:          1,
		QueueSize:            4,
		MaxTimeout:           30 * time.Second,
		StartTimeout:         25 * time.Second,
		AllowedPorts:         []int{port},
		AllowPrivateForTests: true,
	}
}

func webpageSmokePort(t *testing.T, server *httptest.Server) int {
	t.Helper()
	_, portText, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatalf("parse httptest url %q: %v", server.URL, err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatalf("parse httptest port %q: %v", portText, err)
	}
	return port
}

// TestWebpageBrowserAndServiceCleanShutdownSmoke exercises the real Chromium
// webpage pool and proves CloseContext returns nil instead of ErrInvalidContext
// (ADR 0013 §3.3). Enable with RENDER_SMOKE_CHROMIUM.
func TestWebpageBrowserAndServiceCleanShutdownSmoke(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	if executable == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM to run the real Chromium webpage shutdown smoke test")
	}
	body := "<!doctype html><html><head><title>webpage smoke</title></head><body><article><p>hello real chromium webpage " + strings.Repeat("article content ", 8) + "</p></article></body></html>"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	service := NewWebpageService(context.Background(), webpageSmokeConfig(executable, webpageSmokePort(t, server)))
	if err := service.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	response, err := service.Inspect(context.Background(), api.WebpageRequest{URL: server.URL + "/ok", Mode: api.ModeExtract})
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	if response.StatusCode != 200 || !strings.Contains(response.Text, "hello real chromium webpage") {
		t.Fatalf("unexpected response: %+v", response)
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := service.CloseContext(closeCtx); err != nil {
		t.Fatalf("CloseContext() error = %v, want nil (ErrInvalidContext regression)", err)
	}
}

// TestWebpageTimeoutReleasesWorkerSmoke proves a hanging real page times out and
// the same single worker immediately serves a healthy page afterwards.
func TestWebpageTimeoutReleasesWorkerSmoke(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	if executable == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM to run the real Chromium webpage timeout smoke test")
	}
	release := make(chan struct{})
	okBody := "<!doctype html><html><head><title>ok page</title></head><body><article><p>ok page content " + strings.Repeat("fast worker response ", 8) + "</p></article></body></html>"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/hang" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<!doctype html><html><head><title>hang</title></head><body><p>hanging page"))
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-release:
			}
			return
		}
		_, _ = w.Write([]byte(okBody))
	}))
	defer server.Close()
	defer close(release)
	service := NewWebpageService(context.Background(), webpageSmokeConfig(executable, webpageSmokePort(t, server)))
	if err := service.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := service.CloseContext(ctx); err != nil {
			t.Errorf("CloseContext() error = %v, want nil", err)
		}
	}()

	start := time.Now()
	_, err := service.Inspect(context.Background(), api.WebpageRequest{
		URL:     server.URL + "/hang",
		Mode:    api.ModeExtract,
		Options: api.WebpageOptions{TimeoutMS: 600},
	})
	hangElapsed := time.Since(start)
	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Code != api.CodeTimeout {
		t.Fatalf("hang request error = %v, want timeout", err)
	}
	if hangElapsed > 5*time.Second {
		t.Fatalf("hang request took %s, want a prompt timeout near 600ms", hangElapsed)
	}

	recoveryStart := time.Now()
	response, err := service.Inspect(context.Background(), api.WebpageRequest{
		URL:     server.URL + "/ok",
		Mode:    api.ModeExtract,
		Options: api.WebpageOptions{TimeoutMS: 10000},
	})
	if err != nil {
		t.Fatalf("request after timeout failed: %v", err)
	}
	if response.StatusCode != 200 || !strings.Contains(response.Title, "ok page") || !strings.Contains(response.Text, "ok page content") {
		t.Fatalf("unexpected response after timeout: %+v", response)
	}
	t.Logf("timeout smoke: hang_cancel=%s recovery=%s", hangElapsed, time.Since(recoveryStart))
}
