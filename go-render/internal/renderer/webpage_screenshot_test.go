package renderer

import (
	"context"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

func TestFetchRequestPatternsNarrowScreenshotAssets(t *testing.T) {
	for _, mode := range []string{api.ModeScreenshot, api.ModeBoth} {
		patterns := fetchRequestPatterns(mode)
		if !hasResourcePattern(patterns, network.ResourceTypeDocument) || !hasResourcePattern(patterns, network.ResourceTypeMedia) {
			t.Fatalf("%s patterns missing document/media: %+v", mode, patterns)
		}
		if hasResourcePattern(patterns, network.ResourceTypeImage) || hasResourcePattern(patterns, network.ResourceTypeFont) {
			t.Fatalf("%s patterns intercept chrome-handled image/font assets: %+v", mode, patterns)
		}
		if !hasURLPattern(patterns, "file://*") || !hasURLPattern(patterns, "wss://*") {
			t.Fatalf("%s patterns missing non-http scheme guard: %+v", mode, patterns)
		}
	}

	patterns := fetchRequestPatterns(api.ModeExtract)
	for _, resource := range []network.ResourceType{network.ResourceTypeDocument, network.ResourceTypeImage, network.ResourceTypeFont, network.ResourceTypeMedia} {
		if !hasResourcePattern(patterns, resource) {
			t.Fatalf("extract patterns missing %s: %+v", resource, patterns)
		}
	}
}

func hasResourcePattern(patterns []*fetch.RequestPattern, resource network.ResourceType) bool {
	for _, pattern := range patterns {
		if pattern != nil && pattern.ResourceType == resource {
			return true
		}
	}
	return false
}

func hasURLPattern(patterns []*fetch.RequestPattern, raw string) bool {
	for _, pattern := range patterns {
		if pattern != nil && pattern.URLPattern == raw {
			return true
		}
	}
	return false
}

func TestWebpageScreenshotEarlyStop(t *testing.T) {
	cases := []struct {
		status      int
		contentType string
		want        bool
	}{
		{status: 404, contentType: "text/html", want: true},
		{status: 500, contentType: "", want: true},
		{status: 200, contentType: "application/pdf", want: true},
		{status: 200, contentType: "application/octet-stream; charset=binary", want: true},
		{status: 200, contentType: "text/html; charset=utf-8", want: false},
		{status: 200, contentType: "application/xhtml+xml", want: false},
		{status: 200, contentType: "text/plain", want: false},
		{status: 200, contentType: "", want: false},
		{status: 0, contentType: "", want: false},
	}
	for _, tc := range cases {
		if got := webpageScreenshotEarlyStop(tc.status, tc.contentType); got != tc.want {
			t.Errorf("earlyStop(%d, %q) = %v, want %v", tc.status, tc.contentType, got, tc.want)
		}
	}
}

func TestWebpageProbeRecordsDocumentContentType(t *testing.T) {
	frame := cdp.FrameID("frame")
	probe := newWebpageProbe(frame, "https://example.com/")
	probe.recordResponse(&network.EventResponseReceived{
		FrameID: frame, Type: network.ResourceTypeDocument,
		Response: &network.Response{
			URL: "https://example.com/final", Status: 200, MimeType: "text/html",
			Headers: network.Headers{"Content-Type": "text/html; charset=utf-8"},
		},
	})
	if got := probe.contentTypeValue(); got != "text/html; charset=utf-8" {
		t.Fatalf("content type = %q", got)
	}

	probe = newWebpageProbe(frame, "https://example.com/")
	probe.recordResponse(&network.EventResponseReceived{
		FrameID: frame, Type: network.ResourceTypeDocument,
		Response: &network.Response{URL: "https://example.com/file", Status: 200, MimeType: "application/pdf"},
	})
	if got := probe.contentTypeValue(); got != "application/pdf" {
		t.Fatalf("mime fallback = %q", got)
	}
}

func TestWebpageLoadWaitWindowReservesSnapshotBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if got := webpageLoadWaitWindow(ctx, 15000); got > 5*time.Second || got <= 0 {
		t.Fatalf("full-budget window = %s", got)
	}

	ctx, cancel = context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if got := webpageLoadWaitWindow(ctx, 15000); got > time.Second || got <= 0 {
		t.Fatalf("tight-budget window = %s", got)
	}

	ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if got := webpageLoadWaitWindow(ctx, 15000); got != 0 {
		t.Fatalf("reserved budget window = %s", got)
	}
}
