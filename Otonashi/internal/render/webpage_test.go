package render

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func tinyJPEG(t *testing.T) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 1, 1)), &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestInspectWebpageCallsIndependentEndpointAndDecodesResult(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody WebpageRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		payload, _ := json.Marshal(map[string]any{
			"url": gotBody.URL, "final_url": "https://example.com/final", "title": "标题",
			"description": "描述", "keywords": "关键词", "text": "正文", "status_code": 200,
			"content_type": "text/html; charset=utf-8",
			"redirects":    []string{gotBody.URL, "https://example.com/final"}, "screenshot": tinyJPEG(t),
		})
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	client, err := NewClient(Options{URL: server.URL, AuthToken: "secret", Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.InspectWebpage(context.Background(), WebpageRequest{
		URL: "https://example.com/", Mode: "both", Options: WebpageOptions{
			Width: 1024, Height: 768, ImageFormat: "jpeg", ImageQuality: 85,
			AllowedDomains: []string{"example.com"}, BlockedDomains: []string{"ads.example.com"},
		},
	})
	if err != nil {
		t.Fatalf("InspectWebpage() error = %v", err)
	}
	if gotPath != "/v1/webpage" {
		t.Fatalf("path = %q, want /v1/webpage", gotPath)
	}
	if gotAuth != "Bearer secret" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if gotBody.Mode != "both" || gotBody.Options.TimeoutMS != 2000 || gotBody.Options.MaxTextRunes != 6000 {
		t.Fatalf("request defaults = %+v", gotBody)
	}
	if gotBody.Options.ImageFormat != "jpeg" || gotBody.Options.ImageQuality != 85 {
		t.Fatalf("screenshot options = %+v", gotBody.Options)
	}
	if len(gotBody.Options.AllowedDomains) != 1 || gotBody.Options.AllowedDomains[0] != "example.com" ||
		len(gotBody.Options.BlockedDomains) != 1 || gotBody.Options.BlockedDomains[0] != "ads.example.com" {
		t.Fatalf("domain policy not transmitted: %+v", gotBody.Options)
	}
	if result.FinalURL != "https://example.com/final" || result.Description != "描述" || result.StatusCode != 200 ||
		result.ContentType != "text/html; charset=utf-8" || len(result.Screenshot) == 0 || len(result.Redirects) != 2 {
		t.Fatalf("result = %+v", result)
	}
}

func TestInspectWebpageMapsDisabledBlockedAndLargeErrors(t *testing.T) {
	cases := []struct {
		status int
		code   string
		want   ErrorKind
	}{
		{status: http.StatusServiceUnavailable, code: "webpage_disabled", want: ErrorWebpageDisabled},
		{status: http.StatusForbidden, code: "webpage_blocked", want: ErrorWebpageBlocked},
		{status: http.StatusRequestEntityTooLarge, code: "webpage_too_large", want: ErrorWebpageTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": tc.code, "message": "test"}})
			}))
			defer server.Close()
			client, err := NewClient(Options{URL: server.URL, MaxRetries: 2, Timeout: 2 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.InspectWebpage(context.Background(), WebpageRequest{URL: "https://example.com/"})
			var renderErr *Error
			if !errors.As(err, &renderErr) || renderErr.Kind != tc.want {
				t.Fatalf("error = %v, want kind %s", err, tc.want)
			}
			if renderErr.Attempts != 1 {
				t.Fatalf("attempts = %d, policy errors must not retry", renderErr.Attempts)
			}
		})
	}
}

func TestInspectWebpageRejectsInvalidRequestsLocally(t *testing.T) {
	called := false
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer server.Close()
	client, _ := NewClient(Options{URL: server.URL})
	cases := []WebpageRequest{
		{URL: "file:///etc/passwd"},
		{URL: "https://user:pass@example.com/"},
		{URL: "https://example.com/", Mode: "pdf"},
		{URL: "https://example.com/", Options: WebpageOptions{Height: 4097}},
		{URL: "https://example.com/", Options: WebpageOptions{WaitUntil: "document_stable"}},
		{URL: "https://example.com/", Options: WebpageOptions{ImageFormat: "webp"}},
		{URL: "https://example.com/", Options: WebpageOptions{ImageFormat: "jpeg", ImageQuality: 101}},
	}
	for _, request := range cases {
		_, err := client.InspectWebpage(context.Background(), request)
		var renderErr *Error
		if !errors.As(err, &renderErr) || renderErr.Kind != ErrorInvalidArgument {
			t.Errorf("request %+v error = %v, want invalid_argument", request, err)
		}
	}
	if called {
		t.Fatal("invalid requests reached the webpage endpoint")
	}
}

func TestWebpageResponseTooLargeAndInvalidPNG(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		response := map[string]any{"url": "https://example.com/", "status_code": 200, "screenshot": []byte("not-png")}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()
	client, _ := NewClient(Options{URL: server.URL})
	_, err := client.InspectWebpage(context.Background(), WebpageRequest{URL: "https://example.com/", Mode: "screenshot"})
	var renderErr *Error
	if !errors.As(err, &renderErr) || renderErr.Kind != ErrorInvalidImage {
		t.Fatalf("invalid PNG error = %v", err)
	}

	bigServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		body := `{"url":"https://example.com/","status_code":200,"text":"` + strings.Repeat("x", 2000) + `"}`
		_, _ = io.WriteString(w, body)
	}))
	defer bigServer.Close()
	client, _ = NewClient(Options{URL: bigServer.URL, MaxResponseBytes: 512})
	_, err = client.InspectWebpage(context.Background(), WebpageRequest{URL: "https://example.com/"})
	if !errors.As(err, &renderErr) || renderErr.Kind != ErrorWebpageTooLarge {
		t.Fatalf("oversized response error = %v", err)
	}
}
