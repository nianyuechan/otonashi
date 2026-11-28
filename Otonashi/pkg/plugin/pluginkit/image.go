package pluginkit

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"

	_ "golang.org/x/image/webp"
)

const (
	// DefaultCoverMaxWidth keeps a Bilibili cover useful inside a 720 px card
	// while shrinking the HTML passed to go-render by an order of magnitude.
	DefaultCoverMaxWidth = 640
	// MaxCoverInputBytes bounds one remote cover download before decoding.
	MaxCoverInputBytes = 8 << 20
	// MaxCoverOutputBytes bounds the encoded JPEG that becomes a data URI. A
	// card should not spend its whole 256 KiB send budget on the cover.
	MaxCoverOutputBytes = 128 << 10
	// maxCoverPixels rejects decompression bombs before allocating pixels.
	maxCoverPixels = 16_000_000
	// maxCoverHeight keeps an unusually tall image from producing a huge
	// intermediate NRGBA buffer.
	maxCoverHeight = 4096
	// coverUserAgent is a normal desktop Chrome UA. Some CDNs reject unknown
	// clients outright, so CoverDataURI must not look like a custom scraper.
	coverUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	// bilibiliReferer is required by hdslb.com image responses; without it the
	// CDN returns 403 even when the signed URL itself is valid.
	bilibiliReferer = "https://www.bilibili.com/"
)

// CoverDataURI downloads one image, scales it proportionally to maxWidth (and
// at most maxCoverHeight), flattens transparency onto white, and returns a
// JPEG data URI. maxWidth <= 0 uses DefaultCoverMaxWidth. The response body is
// bounded before decoding; unsupported formats and oversized payloads are
// reported as errors so the caller can render without a cover.
func CoverDataURI(ctx context.Context, client *http.Client, rawURL string, maxWidth int) (string, error) {
	if client == nil {
		client = HTTPClient()
	}
	if err := validateImageURL(rawURL); err != nil {
		return "", err
	}
	if maxWidth <= 0 {
		maxWidth = DefaultCoverMaxWidth
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", errors.New("cover: build request")
	}
	request.Header.Set("Accept", "image/jpeg,image/png,image/webp,image/gif;q=0.9")
	request.Header.Set("User-Agent", coverUserAgent)
	if parsed, parseErr := url.Parse(rawURL); parseErr == nil && isBilibiliImageHost(parsed.Hostname()) {
		request.Header.Set("Referer", bilibiliReferer)
	}
	response, err := client.Do(request)
	if err != nil {
		return "", errors.New("cover: request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("cover: http status %d", response.StatusCode)
	}
	if response.ContentLength > MaxCoverInputBytes {
		return "", errors.New("cover: content length exceeds limit")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, MaxCoverInputBytes+1))
	if err != nil {
		return "", errors.New("cover: read failed")
	}
	if len(data) > MaxCoverInputBytes {
		return "", errors.New("cover: body exceeds limit")
	}
	return ImageDataURI(data, maxWidth)
}

// ImageDataURI decodes one supported image and returns a JPEG data URI. It is
// the in-memory half of CoverDataURI and is exported for tests and local
// material; it performs no network access.
func ImageDataURI(data []byte, maxWidth int) (string, error) {
	if len(data) == 0 {
		return "", errors.New("cover: empty image")
	}
	if maxWidth <= 0 {
		maxWidth = DefaultCoverMaxWidth
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", errors.New("cover: unsupported image format")
	}
	if config.Width <= 0 || config.Height <= 0 || config.Width > maxCoverPixels || config.Height > maxCoverPixels ||
		int64(config.Width)*int64(config.Height) > maxCoverPixels {
		return "", errors.New("cover: image dimensions exceed limit")
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", errors.New("cover: decode failed")
	}
	scaled := scaleToFit(source, maxWidth, maxCoverHeight)
	encoded, err := encodeJPEGWithin(scaled, MaxCoverOutputBytes)
	if err != nil {
		return "", err
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(encoded), nil
}

// isBilibiliImageHost covers the image CDN and the main site host. The
// comparison is case-insensitive because URL host casing is not normalized
// consistently across callers.
func isBilibiliImageHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == "hdslb.com" || strings.HasSuffix(host, ".hdslb.com") ||
		host == "bilibili.com" || strings.HasSuffix(host, ".bilibili.com")
}

func validateImageURL(rawURL string) error {
	if rawURL == "" {
		return errors.New("cover: url is required")
	}
	if len(rawURL) > 16384 || strings.ContainsAny(rawURL, " \t\r\n") {
		return errors.New("cover: malformed url")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return errors.New("cover: malformed url")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return errors.New("cover: url scheme must be http or https")
	}
	if parsed.User != nil {
		return errors.New("cover: url must not contain credentials")
	}
	return nil
}

// scaleToFit returns an opaque NRGBA image fitted inside maxWidth/maxHeight.
// Bilinear sampling is implemented locally so the SDK has no image-resize
// dependency and no third-party code runs on the render hot path.
func scaleToFit(source image.Image, maxWidth, maxHeight int) *image.NRGBA {
	bounds := source.Bounds()
	sourceWidth, sourceHeight := bounds.Dx(), bounds.Dy()
	width, height := fitDimensions(sourceWidth, sourceHeight, maxWidth, maxHeight)
	if width == sourceWidth && height == sourceHeight {
		return flattenOnWhite(source)
	}
	destination := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		sourceY := (float64(y)+0.5)*float64(sourceHeight)/float64(height) - 0.5
		y0, y1, yFraction := sampleBounds(sourceY, sourceHeight)
		for x := 0; x < width; x++ {
			sourceX := (float64(x)+0.5)*float64(sourceWidth)/float64(width) - 0.5
			x0, x1, xFraction := sampleBounds(sourceX, sourceWidth)
			c00 := nrgbaAt(source, bounds, x0, y0)
			c10 := nrgbaAt(source, bounds, x1, y0)
			c01 := nrgbaAt(source, bounds, x0, y1)
			c11 := nrgbaAt(source, bounds, x1, y1)
			c := bilinear(c00, c10, c01, c11, xFraction, yFraction)
			destination.SetNRGBA(x, y, flattenPixel(c))
		}
	}
	return destination
}

// scaleCenterSquare crops the largest centered square and scales it to size x
// size. QQ avatars are normally square already; this keeps a non-square fallback
// from being stretched or left below the requested box.
func scaleCenterSquare(source image.Image, size int) *image.NRGBA {
	if size <= 0 {
		size = QQAvatarOutputSize
	}
	bounds := source.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	side := min(width, height)
	if side <= 0 {
		return image.NewNRGBA(image.Rect(0, 0, size, size))
	}
	left := (width - side) / 2
	top := (height - side) / 2
	destination := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		sourceY := (float64(y)+0.5)*float64(side)/float64(size) - 0.5
		y0, y1, yFraction := sampleBounds(sourceY, side)
		for x := 0; x < size; x++ {
			sourceX := (float64(x)+0.5)*float64(side)/float64(size) - 0.5
			x0, x1, xFraction := sampleBounds(sourceX, side)
			c00 := nrgbaAt(source, bounds, left+x0, top+y0)
			c10 := nrgbaAt(source, bounds, left+x1, top+y0)
			c01 := nrgbaAt(source, bounds, left+x0, top+y1)
			c11 := nrgbaAt(source, bounds, left+x1, top+y1)
			destination.SetNRGBA(x, y, flattenPixel(bilinear(c00, c10, c01, c11, xFraction, yFraction)))
		}
	}
	return destination
}

func fitDimensions(width, height, maxWidth, maxHeight int) (int, int) {
	if width <= 0 || height <= 0 {
		return 1, 1
	}
	scale := 1.0
	if maxWidth > 0 && width > maxWidth {
		scale = float64(maxWidth) / float64(width)
	}
	if maxHeight > 0 && float64(height)*scale > float64(maxHeight) {
		scale = float64(maxHeight) / float64(height)
	}
	if scale >= 1 {
		return width, height
	}
	return max(1, int(math.Round(float64(width)*scale))), max(1, int(math.Round(float64(height)*scale)))
}

func sampleBounds(value float64, limit int) (int, int, float64) {
	if value <= 0 {
		return 0, 0, 0
	}
	last := limit - 1
	if value >= float64(last) {
		return last, last, 0
	}
	base := int(math.Floor(value))
	fraction := value - float64(base)
	return base, min(base+1, last), fraction
}

func nrgbaAt(source image.Image, bounds image.Rectangle, x, y int) color.NRGBA {
	return color.NRGBAModel.Convert(source.At(bounds.Min.X+x, bounds.Min.Y+y)).(color.NRGBA)
}

func bilinear(c00, c10, c01, c11 color.NRGBA, xFraction, yFraction float64) color.NRGBA {
	return color.NRGBA{
		R: interpolate(c00.R, c10.R, c01.R, c11.R, xFraction, yFraction),
		G: interpolate(c00.G, c10.G, c01.G, c11.G, xFraction, yFraction),
		B: interpolate(c00.B, c10.B, c01.B, c11.B, xFraction, yFraction),
		A: interpolate(c00.A, c10.A, c01.A, c11.A, xFraction, yFraction),
	}
}

func interpolate(c00, c10, c01, c11 uint8, xFraction, yFraction float64) uint8 {
	top := float64(c00)*(1-xFraction) + float64(c10)*xFraction
	bottom := float64(c01)*(1-xFraction) + float64(c11)*xFraction
	value := top*(1-yFraction) + bottom*yFraction
	if value < 0 {
		return 0
	}
	if value > 255 {
		return 255
	}
	return uint8(math.Round(value))
}

func flattenOnWhite(source image.Image) *image.NRGBA {
	bounds := source.Bounds()
	destination := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	for y := 0; y < bounds.Dy(); y++ {
		for x := 0; x < bounds.Dx(); x++ {
			destination.SetNRGBA(x, y, flattenPixel(nrgbaAt(source, bounds, x, y)))
		}
	}
	return destination
}

func flattenPixel(pixel color.NRGBA) color.NRGBA {
	if pixel.A == 255 {
		return pixel
	}
	alpha := float64(pixel.A) / 255
	return color.NRGBA{
		R: uint8(math.Round(float64(pixel.R)*alpha + 255*(1-alpha))),
		G: uint8(math.Round(float64(pixel.G)*alpha + 255*(1-alpha))),
		B: uint8(math.Round(float64(pixel.B)*alpha + 255*(1-alpha))),
		A: 255,
	}
}

func encodeJPEGWithin(picture image.Image, maxBytes int) ([]byte, error) {
	var best []byte
	for _, quality := range []int{82, 72, 60, 48} {
		var encoded bytes.Buffer
		if err := jpeg.Encode(&encoded, picture, &jpeg.Options{Quality: quality}); err != nil {
			return nil, errors.New("cover: jpeg encode failed")
		}
		if encoded.Len() <= maxBytes {
			return encoded.Bytes(), nil
		}
		if best == nil || encoded.Len() < len(best) {
			best = append([]byte(nil), encoded.Bytes()...)
		}
	}
	// A noisy source can stay above the budget even at low quality. Shrink it
	// until the JPEG fits; a cover is decorative, not a full-resolution asset.
	width, height := picture.Bounds().Dx(), picture.Bounds().Dy()
	for width > 64 && height > 64 {
		width = max(1, int(float64(width)*0.8))
		height = max(1, int(float64(height)*0.8))
		resized := scaleToFit(picture, width, height)
		var encoded bytes.Buffer
		if err := jpeg.Encode(&encoded, resized, &jpeg.Options{Quality: 60}); err != nil {
			return nil, errors.New("cover: jpeg encode failed")
		}
		if encoded.Len() <= maxBytes {
			return encoded.Bytes(), nil
		}
		if best == nil || encoded.Len() < len(best) {
			best = append([]byte(nil), encoded.Bytes()...)
		}
	}
	if best != nil && len(best) <= maxBytes {
		return best, nil
	}
	return nil, errors.New("cover: encoded image exceeds budget")
}
