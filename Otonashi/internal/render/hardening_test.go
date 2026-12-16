package render

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// A caller that hands an already-cancelled context must not reach the server:
// neither endpoint may grab a semaphore slot or write a frame.
func TestCancelledContextMakesNoHTTPRequest(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	client := newTestClient(t, server.URL, 3)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := client.Render(ctx, validRequest())
	renderErr := requireErrorKind(t, err, ErrorUnavailable)
	if renderErr.Code != "canceled" || renderErr.Attempts != 0 {
		t.Fatalf("Render() error = %+v, want canceled with 0 attempts", renderErr)
	}

	_, err = client.InspectWebpage(ctx, WebpageRequest{URL: "https://example.com/"})
	renderErr = requireErrorKind(t, err, ErrorUnavailable)
	if renderErr.Code != "canceled" || renderErr.Attempts != 0 {
		t.Fatalf("InspectWebpage() error = %+v, want canceled with 0 attempts", renderErr)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("server received %d requests from canceled callers, want 0", got)
	}
}

// A nil context falls back to context.Background() instead of panicking.
func TestNilContextFallsBackToBackground(t *testing.T) {
	pngData := makePNG(t, 2, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/render" {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngData)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"url":"https://example.com/","status_code":200}`))
	}))
	defer server.Close()
	client := newTestClient(t, server.URL, 0)
	//nolint:staticcheck // nil ctx is the behaviour under test.
	if _, err := client.Render(nil, validRequest()); err != nil {
		t.Fatalf("Render(nil ctx) error = %v", err)
	}
	//nolint:staticcheck // nil ctx is the behaviour under test.
	if _, err := client.InspectWebpage(nil, WebpageRequest{URL: "https://example.com/"}); err != nil {
		t.Fatalf("InspectWebpage(nil ctx) error = %v", err)
	}
}

// A server that sends headers and then stalls the body makes the timeout hit
// io.ReadAll; the client must classify that as ErrorTimeout, not a generic
// read_response unavailability.
func TestBodyReadTimeoutIsErrorTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/render" {
			w.Header().Set("Content-Type", "image/png")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		<-r.Context().Done()
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, 0)
	client.timeout = 60 * time.Millisecond
	_, err := client.Render(context.Background(), validRequest())
	renderErr := requireErrorKind(t, err, ErrorTimeout)
	if renderErr.Code != "http_timeout" || renderErr.Attempts != 1 {
		t.Fatalf("render body-read timeout = %+v, want http_timeout attempt 1", renderErr)
	}

	_, err = client.InspectWebpage(context.Background(), WebpageRequest{URL: "https://example.com/"})
	renderErr = requireErrorKind(t, err, ErrorTimeout)
	if renderErr.Code != "http_timeout" || renderErr.Attempts != 1 {
		t.Fatalf("webpage body-read timeout = %+v, want http_timeout attempt 1", renderErr)
	}
}

// Caller cancellation during the body read must surface as the caller's own
// context error (code canceled), not read_response.
func TestBodyReadCallerCancelIsContextError(t *testing.T) {
	started := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		started <- struct{}{}
		<-r.Context().Done()
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, 3)
	client.timeout = 5 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := client.Render(ctx, validRequest())
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("server never started streaming the body")
	}
	cancel()
	select {
	case err := <-done:
		renderErr := requireErrorKind(t, err, ErrorUnavailable)
		if renderErr.Code != "canceled" || renderErr.Attempts != 1 {
			t.Fatalf("body-read cancel error = %+v, want canceled attempt 1", renderErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Render() did not return after caller cancellation")
	}

	// The webpage endpoint shares the same classification.
	webStarted := make(chan struct{}, 1)
	webServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		webStarted <- struct{}{}
		<-r.Context().Done()
	}))
	defer webServer.Close()
	webClient := newTestClient(t, webServer.URL, 3)
	webClient.timeout = 5 * time.Second
	webCtx, webCancel := context.WithCancel(context.Background())
	defer webCancel()
	webDone := make(chan error, 1)
	go func() {
		_, err := webClient.InspectWebpage(webCtx, WebpageRequest{URL: "https://example.com/"})
		webDone <- err
	}()
	select {
	case <-webStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("webpage server never started streaming the body")
	}
	webCancel()
	select {
	case err := <-webDone:
		renderErr := requireErrorKind(t, err, ErrorUnavailable)
		if renderErr.Code != "canceled" || renderErr.Attempts != 1 {
			t.Fatalf("webpage body-read cancel error = %+v, want canceled attempt 1", renderErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("InspectWebpage() did not return after caller cancellation")
	}
}

// 404/405/422 are caller-side outcomes and must not be retried; 408 is a
// timeout and stays retryable.
func TestClientDoesNotRetryOther4xxAndTimesOutOn408(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusUnprocessableEntity} {
		for _, endpoint := range []string{"render", "webpage"} {
			t.Run(fmt.Sprintf("%s-%d", endpoint, status), func(t *testing.T) {
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					writeError(w, status, "custom_code", "custom message")
				}))
				defer server.Close()
				client := newTestClient(t, server.URL, 3)
				var err error
				if endpoint == "render" {
					_, err = client.Render(context.Background(), validRequest())
				} else {
					_, err = client.InspectWebpage(context.Background(), WebpageRequest{URL: "https://example.com/"})
				}
				renderErr := requireErrorKind(t, err, ErrorInvalidArgument)
				if renderErr.Attempts != 1 || calls.Load() != 1 {
					t.Fatalf("attempts = %d calls = %d, want 1 (no retry)", renderErr.Attempts, calls.Load())
				}
			})
		}
	}

	t.Run("408", func(t *testing.T) {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusRequestTimeout)
		}))
		defer server.Close()
		client := newTestClient(t, server.URL, 1)
		_, err := client.Render(context.Background(), validRequest())
		renderErr := requireErrorKind(t, err, ErrorTimeout)
		if renderErr.Attempts != 2 || calls.Load() != 2 {
			t.Fatalf("render 408 attempts = %d calls = %d, want retried (2)", renderErr.Attempts, calls.Load())
		}
		_, err = client.InspectWebpage(context.Background(), WebpageRequest{URL: "https://example.com/"})
		renderErr = requireErrorKind(t, err, ErrorTimeout)
		if renderErr.Attempts != 2 {
			t.Fatalf("webpage 408 attempts = %d, want retried (2)", renderErr.Attempts)
		}
	})
}

// Blank code/message in the service error body must keep the http_status
// default and the standard status text instead of overwriting them with "".
func TestEmptyErrorFieldsDoNotOverwriteDefaults(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"code":"   ","message":""}}`))
	}))
	defer server.Close()
	client := newTestClient(t, server.URL, 0)

	_, err := client.Render(context.Background(), validRequest())
	renderErr := requireErrorKind(t, err, ErrorUnavailable)
	if renderErr.Code != "http_status" || renderErr.Message != http.StatusText(http.StatusServiceUnavailable) {
		t.Fatalf("render defaults overwritten: %+v", renderErr)
	}
	_, err = client.InspectWebpage(context.Background(), WebpageRequest{URL: "https://example.com/"})
	renderErr = requireErrorKind(t, err, ErrorUnavailable)
	if renderErr.Code != "http_status" || renderErr.Message != http.StatusText(http.StatusServiceUnavailable) {
		t.Fatalf("webpage defaults overwritten: %+v", renderErr)
	}
}

// A present code with a blank message keeps the code but falls back to the
// standard status text for the message.
func TestPartialErrorFieldKeepsProvidedValue(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"invalid_argument","message":"  "}}`))
	}))
	defer server.Close()
	client := newTestClient(t, server.URL, 0)
	_, err := client.Render(context.Background(), validRequest())
	renderErr := requireErrorKind(t, err, ErrorInvalidArgument)
	if renderErr.Code != "invalid_argument" || renderErr.Message != http.StatusText(http.StatusBadRequest) {
		t.Fatalf("partial error fields = %+v, want code kept and default message", renderErr)
	}
}
