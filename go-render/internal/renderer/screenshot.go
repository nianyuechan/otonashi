package renderer

import "context"

// Screenshot encoding policy.
//
// A card that embeds inline art spends most of its render time in Chromium's
// screenshot raster and PNG encoder, not in image decoding: the 2026-11-18 help
// measurement put 910-944 ms of a 1.22 s render in CaptureScreenshot while
// document_stable (decode) was 50-69 ms. Requesting Chromium's
// optimize-for-speed PNG encoder keeps the exact same raster (PNG is still
// lossless) and cuts that stage sharply.
//
// The same holds for the small photo cards, so the fast encoder is not limited
// to multi-megabyte documents. On 2026-11-19 the sign (58,960 B of HTML) and
// fortune (56,500 B) cards were measured end to end with a fixed date, fixed
// randomness and a loopback fake OneBot, alternating the two encoders over two
// rounds: the first frame of #签到 fell from 588.7/587.6 ms to 297.2/284.7 ms
// and #今日运势 from 551.7/581.5 ms to 243.3/224.2 ms, while the PNG grew from
// 1,097,446 B to 1,560,016 B and from 860,565 B to 1,293,474 B. The larger
// OneBot frame only cost about 5-13 ms of extra send time, the decoded pixels
// of all six representative cards were identical, and the trailing help page in
// the +300 ms mixed runs did not regress. Very small documents keep the normal
// encoder because they have little raster to win back and the smaller file is
// the better default there.
//
// The threshold is on the request HTML because it is the only pre-capture
// signal the renderer has without changing the wire protocol; sign/fortune
// cards are about 57-60 KB of HTML with an inline photo, so 32 KiB moves them
// onto the fast encoder together with the multi-megabyte help card.
const fastPNGHTMLBytes = 32 << 10

// fastPNGMaxBytes mirrors sdk.MaxRenderImageBytes. It only decides whether the
// quick encoder's result is small enough to keep: an oversized fast PNG gets
// one normal-encoding capture, and the renderer still returns whatever that
// capture produces. The SDK, not this package, rejects a PNG over the budget
// and turns it into the plugin's text fallback, so independent clients keep
// receiving the renderer's normal over-budget result.
const fastPNGMaxBytes = 8 << 20

func fastPNGForHTML(htmlBytes int) bool {
	return htmlBytes >= fastPNGHTMLBytes
}

type screenshotCapture func(context.Context, bool) ([]byte, error)

// captureScreenshot keeps the quick first capture for large HTML pages. When
// that capture exceeds the fast-PNG budget, it makes one normal-encoding
// capture on the same page and under the original render context, so a
// high-resolution card can still fit the SDK's send budget.
func captureScreenshot(ctx context.Context, htmlBytes, maxFastPNGBytes int, capture screenshotCapture) ([]byte, error) {
	fast := fastPNGForHTML(htmlBytes)
	image, err := capture(ctx, fast)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !fast || maxFastPNGBytes <= 0 || len(image) <= maxFastPNGBytes {
		return image, nil
	}
	image, err = capture(ctx, false)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return image, nil
}
