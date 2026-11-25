package render

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestClientSendsConfiguredBearerToken(t *testing.T) {
	pngData := makePNG(t, 4, 4)
	var authorization string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngData)
	}))
	defer server.Close()

	client, err := NewClient(Options{
		URL:           server.URL,
		Timeout:       2 * time.Second,
		MaxConcurrent: 1,
		AuthToken:     "s3cret",
	})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	defer client.Close()
	if _, err := client.Render(context.Background(), validRequest()); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if authorization != "Bearer s3cret" {
		t.Fatalf("Authorization = %q, want bearer token", authorization)
	}
}

func TestClientOmitsAuthorizationWithoutToken(t *testing.T) {
	pngData := makePNG(t, 4, 4)
	var authorization string
	var seen bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Authorization")
		seen = true
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngData)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, 0)
	if _, err := client.Render(context.Background(), validRequest()); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if seen && authorization != "" {
		t.Fatalf("Authorization = %q, want empty", authorization)
	}
}

func TestRenderUnauthorizedIsNotRetried(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		writeError(w, http.StatusUnauthorized, "unauthorized", "unauthorized")
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, 3)
	_, err := client.Render(context.Background(), validRequest())
	renderErr := requireErrorKind(t, err, ErrorUnauthorized)
	if renderErr.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", renderErr.Attempts)
	}
	if renderErr.Code != "unauthorized" || renderErr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unexpected unauthorized error: %+v", renderErr)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("requests = %d, want 1 (401 must not be retried)", got)
	}
}

func TestNewClientRejectsMultiLineAuthToken(t *testing.T) {
	for _, token := range []string{"line1\nline2", "s3cret ", " s3cret"} {
		if _, err := NewClient(Options{URL: "http://127.0.0.1:8080", AuthToken: token}); err == nil {
			t.Fatalf("NewClient() accepted auth token %q", token)
		}
	}
}
