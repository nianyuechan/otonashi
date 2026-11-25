package renderer

import (
	"context"

	"github.com/chromedp/cdproto/cdp"
	cdpage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// captureFastPNG takes the same viewport PNG with optimizeForSpeed enabled.
// Chromium only changes how hard it compresses the lossless PNG; decoded pixels
// are identical, while the file is larger.
func captureFastPNG(ctx context.Context, target *chromedp.Target) ([]byte, error) {
	optimize, fromSurface := true, true
	result, err := cdp.Call(ctx, target, cdpage.CaptureScreenshot, cdpage.CaptureScreenshotParams{
		Format:           cdpage.CaptureScreenshotFormatPng,
		FromSurface:      &fromSurface,
		OptimizeForSpeed: &optimize,
	})
	if err != nil {
		return nil, err
	}
	return result.Data, nil
}
