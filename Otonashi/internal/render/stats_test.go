package render

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
)

func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// 请求/失败/降级三个计数必须按逻辑调用计数：一次重试仍算一次失败，
// 降级只在真正返回文本时累加。
func TestStatsCountRequestsFailuresAndFallbacks(t *testing.T) {
	pngData := testPNG(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/render" {
			http.NotFound(w, r)
			return
		}
		http.Error(w, `{"error":{"code":"boom","message":"render failed"}}`, http.StatusInternalServerError)
	}))
	defer server.Close()

	client, err := NewClient(Options{URL: server.URL, MaxRetries: 1, RetryBackoff: 1})
	if err != nil {
		t.Fatal(err)
	}
	if stats := client.Stats(); stats.RequestsTotal != 0 || stats.FailuresTotal != 0 || stats.FallbacksTotal != 0 {
		t.Fatalf("fresh client stats = %+v", stats)
	}

	outcome := client.RenderWithFallback(context.Background(), Request{HTML: "<html></html>"})
	if outcome.Err == nil || outcome.Image != nil || outcome.Text == "" {
		t.Fatalf("fallback outcome = %+v", outcome)
	}
	stats := client.Stats()
	if stats.RequestsTotal != 1 || stats.FailuresTotal != 1 || stats.FallbacksTotal != 1 {
		t.Fatalf("stats after fallback = %+v", stats)
	}

	// 成功路径只增加请求计数，不增加失败或降级。
	success := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngData)
	}))
	defer success.Close()
	okClient, err := NewClient(Options{URL: success.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := okClient.Render(context.Background(), Request{HTML: "<html></html>"}); err != nil {
		t.Fatalf("successful render failed: %v", err)
	}
	okStats := okClient.Stats()
	if okStats.RequestsTotal != 1 || okStats.FailuresTotal != 0 || okStats.FallbacksTotal != 0 {
		t.Fatalf("stats after success = %+v", okStats)
	}
}
