package logier

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
)

// TestFetchWelcomeAvatarFallsBackToSmallerSize proves the 640 px qlogo
// request degrades to the 100 px variant instead of losing the avatar.
func TestFetchWelcomeAvatarFallsBackToSmallerSize(t *testing.T) {
	var primaryCalls, fallbackCalls atomic.Int32
	payload := welcomeAvatarTestPNG(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("s") {
		case "640":
			primaryCalls.Add(1)
			http.Error(w, "boom", http.StatusInternalServerError)
		case "100":
			fallbackCalls.Add(1)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	endpoint := func(userID int64, size int) string {
		return server.URL + "/avatar?nk=" + strconv.FormatInt(userID, 10) + "&s=" + strconv.Itoa(size)
	}

	data, err := fetchWelcomeAvatar(context.Background(), server.Client(), endpoint, 42)
	if err != nil {
		t.Fatalf("fetchWelcomeAvatar: %v", err)
	}
	if !bytes.Equal(data, payload) {
		t.Fatal("avatar bytes differ from the fallback response")
	}
	if primaryCalls.Load() != 1 || fallbackCalls.Load() != 1 {
		t.Fatalf("calls = %d/%d, want one primary then one fallback", primaryCalls.Load(), fallbackCalls.Load())
	}
}

// TestFetchWelcomeAvatarRejectsNonImage keeps HTML error pages and other
// non-image payloads out of the outbound image segment.
func TestFetchWelcomeAvatarRejectsNonImage(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("not an image"))
	}))
	defer server.Close()
	endpoint := func(int64, int) string { return server.URL + "/text" }

	if _, err := fetchWelcomeAvatar(context.Background(), server.Client(), endpoint, 42); err == nil {
		t.Fatal("non-image payload was accepted")
	}
	if calls.Load() != 2 {
		t.Fatalf("attempts = %d, want both sizes tried", calls.Load())
	}
}

// TestFetchWelcomeAvatarSkipsCanceledContext keeps an abandoned event from
// spending the download budget: the caller's cancellation is checked before any
// request is issued.
func TestFetchWelcomeAvatarSkipsCanceledContext(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(welcomeAvatarTestPNG(t))
	}))
	defer server.Close()
	endpoint := func(int64, int) string { return server.URL + "/avatar" }

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := fetchWelcomeAvatar(ctx, server.Client(), endpoint, 42); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("requests = %d, want none for a canceled event", calls.Load())
	}
}

func welcomeAvatarTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
