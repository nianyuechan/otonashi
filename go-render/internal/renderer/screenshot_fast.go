package renderer

import (
	"context"

	"github.com/chromedp/cdproto/cdp"
	cdpage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

// captureFastPNG takes the same viewport PNG with optimizeForSpeed enabled.
// Chromium only changes how hard it compresses the lossless PNG; decoded pixels
// are identical, while the file is larger.
func captureConfiguredImage(options api.Options, clip *cdpage.Viewport, optimize bool) chromedp.Action[[]byte] {
	return func(ctx context.Context, target *chromedp.Target) ([]byte, error) {
		fromSurface := true
		params := cdpage.CaptureScreenshotParams{
			Format:      cdpage.CaptureScreenshotFormat(options.ImageFormat),
			FromSurface: &fromSurface,
			Clip:        clip,
		}
		if clip != nil {
			beyondViewport := true
			params.CaptureBeyondViewport = &beyondViewport
		}
		if options.ImageFormat == api.ImageFormatJPEG {
			quality := int64(options.ImageQuality)
			params.Quality = &quality
		} else {
			params.OptimizeForSpeed = &optimize
		}
		result, err := cdp.Call(ctx, target, cdpage.CaptureScreenshot, params)
		if err != nil {
			return nil, err
		}
		return result.Data, nil
	}
}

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
