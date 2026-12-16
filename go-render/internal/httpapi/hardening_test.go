package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

// The /v1/webpage endpoint used to answer CodeInternal with the /v1/render
// wording ("render failed") because writeError rewrote the message. It must
// keep its own sanitized message while the real cause is logged server-side.
func TestWebpageInternalErrorIsLoggedAndSanitized(t *testing.T) {
	var logs bytes.Buffer
	handler := NewHandler(rendererFunc(func(context.Context, api.Request) ([]byte, error) {
		return []byte("png"), nil
	}), Config{
		MaxTimeout: 30 * time.Second,
		BodyLimit:  4096,
		Logger:     slog.New(slog.NewTextHandler(&logs, nil)),
		Registry:   prometheus.NewRegistry(),
		Webpage: webpageFunc(func(context.Context, api.WebpageRequest) (api.WebpageResponse, error) {
			return api.WebpageResponse{}, &api.Error{Code: api.CodeInternal, Message: "boom internal detail"}
		}),
	})
	request := httptest.NewRequest(http.MethodPost, "/v1/webpage", bytes.NewBufferString(`{"url":"https://example.com/"}`))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500, body = %s", recorder.Code, recorder.Body.String())
	}
	var response api.ErrorResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	if response.Error == nil || response.Error.Code != api.CodeInternal {
		t.Fatalf("error = %+v, want internal", response.Error)
	}
	if response.Error.Message != "webpage inspection failed" {
		t.Fatalf("error message = %q, want webpage inspection failed", response.Error.Message)
	}
	if strings.Contains(recorder.Body.String(), "boom internal detail") {
		t.Fatalf("client body leaked the internal detail: %s", recorder.Body.String())
	}
	if !strings.Contains(logs.String(), "boom internal detail") {
		t.Fatalf("server log missing the real internal error: %s", logs.String())
	}
}

// /v1/render keeps its historical sanitized wording for CodeInternal.
func TestRenderInternalErrorStaysSanitized(t *testing.T) {
	handler := newTestHandler(t, rendererFunc(func(context.Context, api.Request) ([]byte, error) {
		return nil, &api.Error{Code: api.CodeInternal, Message: "render internal detail"}
	}))
	request := httptest.NewRequest(http.MethodPost, "/v1/render", bytes.NewBufferString(`{"html":"<p>ok</p>"}`))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", recorder.Code)
	}
	var response api.ErrorResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	if response.Error == nil || response.Error.Code != api.CodeInternal || response.Error.Message != "render failed" {
		t.Fatalf("error = %+v, want internal render failed", response.Error)
	}
	if strings.Contains(recorder.Body.String(), "render internal detail") {
		t.Fatalf("render response leaked the internal detail: %s", recorder.Body.String())
	}
}
