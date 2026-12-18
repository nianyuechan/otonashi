package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/nianyuechan/otonashi/go-render/internal/renderer"
	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

type webpageFunc func(context.Context, api.WebpageRequest) (api.WebpageResponse, error)

func (f webpageFunc) Inspect(ctx context.Context, req api.WebpageRequest) (api.WebpageResponse, error) {
	return f(ctx, req)
}

func newWebpageHandler(t *testing.T, webpage WebpageRenderer, token string) http.Handler {
	t.Helper()
	return NewHandler(rendererFunc(func(context.Context, api.Request) ([]byte, error) {
		return []byte("png"), nil
	}), Config{
		MaxTimeout: 30 * time.Second,
		BodyLimit:  8 << 20,
		AuthToken:  token,
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Registry:   prometheus.NewRegistry(),
		Webpage:    webpage,
	})
}

func TestWebpageDisabledIsExplicitAndAuthenticated(t *testing.T) {
	handler := newWebpageHandler(t, nil, "secret")
	request := httptest.NewRequest(http.MethodPost, "/v1/webpage", bytes.NewBufferString(`{"url":"https://example.com/"}`))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("missing auth status = %d, want 401", recorder.Code)
	}

	request = httptest.NewRequest(http.MethodPost, "/v1/webpage", bytes.NewBufferString(`{"url":"https://example.com/"}`))
	request.Header.Set("Authorization", "Bearer secret")
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var response api.ErrorResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Error == nil || response.Error.Code != api.CodeWebpageDisabled {
		t.Fatalf("error = %+v, want webpage_disabled", response.Error)
	}
}

// TestWebpageTypedNilServiceIsDisabledNotPanic guards the production wiring: with
// -allow-webpage off, main passes a typed-nil *renderer.WebpageService into
// Config.Webpage, so the interface is non-nil while its receiver is nil. The
// handler must report webpage_disabled (503) instead of panicking on s.limits.
func TestWebpageTypedNilServiceIsDisabledNotPanic(t *testing.T) {
	var service *renderer.WebpageService
	handler := newWebpageHandler(t, service, "secret")
	request := httptest.NewRequest(http.MethodPost, "/v1/webpage", bytes.NewBufferString(`{"url":"https://example.com/"}`))
	request.Header.Set("Authorization", "Bearer secret")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("typed-nil service status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var response api.ErrorResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Error == nil || response.Error.Code != api.CodeWebpageDisabled {
		t.Fatalf("error = %+v, want webpage_disabled", response.Error)
	}
}

func TestWebpageReturnsExtractedMetadataAndScreenshot(t *testing.T) {
	var got api.WebpageRequest
	handler := newWebpageHandler(t, webpageFunc(func(_ context.Context, req api.WebpageRequest) (api.WebpageResponse, error) {
		got = req
		return api.WebpageResponse{
			URL: req.URL, FinalURL: "https://example.com/final", Title: "标题",
			Text: "正文", StatusCode: 200, Screenshot: []byte("png"),
		}, nil
	}), "")
	request := httptest.NewRequest(http.MethodPost, "/v1/webpage", bytes.NewBufferString(`{"url":"https://example.com/","mode":"both","options":{"width":1024,"height":768}}`))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if got.Options.Width != 1024 || got.Options.Height != 768 || got.Options.TimeoutMS != 15000 || got.Mode != api.ModeBoth {
		t.Fatalf("normalized request = %+v", got)
	}
	var response api.WebpageResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.FinalURL != "https://example.com/final" || response.Title != "标题" || response.StatusCode != 200 ||
		!bytes.Equal(response.Screenshot, []byte("png")) {
		t.Fatalf("response = %+v", response)
	}
}

func TestWebpageRejectsInvalidInputWithoutCallingPool(t *testing.T) {
	called := false
	handler := newWebpageHandler(t, webpageFunc(func(context.Context, api.WebpageRequest) (api.WebpageResponse, error) {
		called = true
		return api.WebpageResponse{}, nil
	}), "")
	for _, body := range []string{
		`{"url":"file:///etc/passwd"}`,
		`{"url":"https://user:pass@example.com/"}`,
		`{"url":"https://example.com/","mode":"pdf"}`,
		`{"url":"https://example.com/","options":{"height":5000}}`,
		`{"url":"https://example.com/","options":{"timeout_ms":40000}}`,
	} {
		request := httptest.NewRequest(http.MethodPost, "/v1/webpage", bytes.NewBufferString(body))
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("body %s status = %d, want 400", body, recorder.Code)
		}
	}
	if called {
		t.Fatal("invalid requests reached the webpage pool")
	}
}

func TestWebpageErrorStatusMapping(t *testing.T) {
	cases := []struct {
		code string
		want int
	}{
		{code: api.CodeWebpageBlocked, want: http.StatusForbidden},
		{code: api.CodeWebpageTooLarge, want: http.StatusRequestEntityTooLarge},
		{code: api.CodeQueueFull, want: http.StatusTooManyRequests},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			handler := newWebpageHandler(t, webpageFunc(func(context.Context, api.WebpageRequest) (api.WebpageResponse, error) {
				return api.WebpageResponse{}, &api.Error{Code: tc.code, Message: "test"}
			}), "")
			request := httptest.NewRequest(http.MethodPost, "/v1/webpage", bytes.NewBufferString(`{"url":"https://example.com/"}`))
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			if recorder.Code != tc.want {
				t.Fatalf("status = %d, want %d", recorder.Code, tc.want)
			}
		})
	}
}

type diagnosticWebpage struct {
	webpageFunc
	ready bool
}

func (w diagnosticWebpage) WebpageReady() bool { return w.ready }

func TestReadyzIncludesIndependentWebpageState(t *testing.T) {
	for want, pool := range map[string]WebpageRenderer{"disabled": nil, "ready": diagnosticWebpage{ready: true}, "not_ready": diagnosticWebpage{}} {
		handler := newWebpageHandler(t, pool, "")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		var got struct{ Webpage string }
		if recorder.Code != http.StatusServiceUnavailable || json.Unmarshal(recorder.Body.Bytes(), &got) != nil || got.Webpage != want {
			t.Errorf("readiness = %d / %q, want unavailable / %q", recorder.Code, got.Webpage, want)
		}
	}
}
