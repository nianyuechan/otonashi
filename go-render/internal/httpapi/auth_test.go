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

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

func TestAuthorizedBearerToken(t *testing.T) {
	tests := []struct {
		name   string
		header string
		token  string
		want   bool
	}{
		{"disabled", "", "", true},
		{"disabled ignores header", "Bearer anything", "", true},
		{"exact", "Bearer s3cret", "s3cret", true},
		{"wrong token", "Bearer wrong", "s3cret", false},
		{"missing prefix", "s3cret", "s3cret", false},
		{"lowercase prefix", "bearer s3cret", "s3cret", true},
		{"uppercase prefix", "BEARER s3cret", "s3cret", true},
		{"mixed-case prefix", "bEaReR s3cret", "s3cret", true},
		{"lowercase prefix wrong token", "bearer wrong", "s3cret", false},
		{"empty credentials", "Bearer ", "s3cret", false},
		{"trailing space changes token", "Bearer s3cret ", "s3cret", false},
		{"prefix only", "Bearer", "s3cret", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := authorized(tt.header, tt.token); got != tt.want {
				t.Fatalf("authorized(%q, %q) = %v, want %v", tt.header, tt.token, got, tt.want)
			}
		})
	}
}

func newAuthHandler(t *testing.T, token string, called *bool) http.Handler {
	t.Helper()
	return NewHandler(rendererFunc(func(_ context.Context, _ api.Request) ([]byte, error) {
		*called = true
		return []byte("png-data"), nil
	}), Config{
		MaxTimeout: 30 * time.Second,
		BodyLimit:  4096,
		AuthToken:  token,
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Registry:   prometheus.NewRegistry(),
	})
}

func TestRenderRequiresBearerToken(t *testing.T) {
	called := false
	handler := newAuthHandler(t, "s3cret", &called)
	for _, header := range []string{"", "Bearer wrong", "s3cret"} {
		request := httptest.NewRequest(http.MethodPost, "/v1/render", bytes.NewBufferString(`{"html":"<p>ok</p>"}`))
		if header != "" {
			request.Header.Set("Authorization", header)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("Authorization %q: status = %d, want 401", header, recorder.Code)
		}
		if got := recorder.Header().Get("WWW-Authenticate"); got != `Bearer realm="otonashi-render"` {
			t.Fatalf("WWW-Authenticate = %q", got)
		}
		var response api.ErrorResponse
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatalf("401 body is not JSON: %v", err)
		}
		if response.Error == nil || response.Error.Code != api.CodeUnauthorized {
			t.Fatalf("401 body = %+v, want unauthorized", response)
		}
	}
	if called {
		t.Fatal("renderer was called without a valid token")
	}

	for _, header := range []string{"Bearer s3cret", "bearer s3cret", "BEARER s3cret"} {
		called = false
		request := httptest.NewRequest(http.MethodPost, "/v1/render", bytes.NewBufferString(`{"html":"<p>ok</p>"}`))
		request.Header.Set("Authorization", header)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK || !called {
			t.Fatalf("valid token %q: status = %d, called = %v", header, recorder.Code, called)
		}
	}
}

func TestHealthzStaysPublicWhenAuthEnabled(t *testing.T) {
	called := false
	handler := newAuthHandler(t, "s3cret", &called)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200", recorder.Code)
	}
}
