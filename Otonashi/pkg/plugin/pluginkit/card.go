package pluginkit

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image/png"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// MaxCardBytes is the hard outbound ceiling for one rendered card. OneBot
	// array messages carry the image as base64, so 256 KiB of decoded bytes is
	// about 341 KiB on the wire.
	MaxCardBytes = 256 << 10
	// DefaultCardWidth is the shared journal-sheet width.
	DefaultCardWidth = 700
	// PosterGlassWidth is the shared 760 px canvas of the crystal-glass poster
	// family (media, help and menu cards).
	PosterGlassWidth = 760
	// DefaultCardHeight is the default portrait viewport for a hero-first card.
	DefaultCardHeight = 760
)

// CardOptions controls one card template. Zero values use practical defaults:
// 700x760, scale 1, document_stable, #ready, 15s render timeout, 256 KiB cap.
type CardOptions struct {
	Width             int
	Height            int
	DeviceScaleFactor float64
	Timeout           time.Duration
	WaitUntil         string
	WaitSelector      string
	OmitBackground    bool
	MaxBytes          int
}

// CardRenderer is a precompiled template plus the four-stage pipeline:
// html/template bind -> go-render -> JPEG/PNG cap -> text fallback. The
// template is immutable and safe for concurrent Render calls.
type CardRenderer struct {
	renderer sdk.Renderer
	template *sdk.HTMLTemplate
	options  sdk.RenderOptions
	maxBytes int
}

// CardResult contains exactly one usable payload. Image is true when Segment
// carries a PNG/JPEG; otherwise Text carries the fallback the caller supplied.
type CardResult struct {
	Segment sdk.Segment
	Text    string
	Image   bool
	Err     error
}

// NewCardRenderer parses one template at startup. A malformed template fails
// plugin registration instead of producing a broken card on the first event.
func NewCardRenderer(renderer sdk.Renderer, name, source string, options CardOptions) (*CardRenderer, error) {
	if renderer == nil {
		return nil, errors.New("pluginkit: card renderer requires a render backend")
	}
	template, err := sdk.ParseHTMLTemplate(name, source)
	if err != nil {
		return nil, err
	}
	return NewCardRendererFromTemplate(renderer, template, options)
}

// NewCardRendererFromTemplate binds an already parsed template. Plugins use
// this when they parse their embedded HTML at startup, before a render backend
// is injected into the first event context.
func NewCardRendererFromTemplate(renderer sdk.Renderer, template *sdk.HTMLTemplate, options CardOptions) (*CardRenderer, error) {
	if renderer == nil {
		return nil, errors.New("pluginkit: card renderer requires a render backend")
	}
	if template == nil {
		return nil, errors.New("pluginkit: card renderer requires a parsed template")
	}
	if options.Width <= 0 {
		options.Width = DefaultCardWidth
	}
	if options.Height <= 0 {
		options.Height = DefaultCardHeight
	}
	if options.DeviceScaleFactor <= 0 {
		options.DeviceScaleFactor = 1
	}
	if options.WaitUntil == "" {
		options.WaitUntil = sdk.WaitDocumentStable
	}
	if options.WaitSelector == "" {
		options.WaitSelector = "#ready"
	}
	if options.MaxBytes <= 0 {
		options.MaxBytes = MaxCardBytes
	}
	return &CardRenderer{
		renderer: renderer,
		template: template,
		options: sdk.RenderOptions{
			Width:             options.Width,
			Height:            options.Height,
			DeviceScaleFactor: options.DeviceScaleFactor,
			Timeout:           options.Timeout,
			WaitUntil:         options.WaitUntil,
			WaitSelector:      options.WaitSelector,
			OmitBackground:    options.OmitBackground,
		},
		maxBytes: options.MaxBytes,
	}, nil
}

// Render binds data and returns an image segment or the supplied text fallback.
// Template, render, and compression failures never escape as an empty reply.
func (r *CardRenderer) Render(ctx context.Context, data any, fallback string) CardResult {
	if r == nil || r.template == nil || r.renderer == nil {
		return CardResult{Text: fallback, Err: errors.New("pluginkit: card renderer is not initialized")}
	}
	html, err := r.template.Render(data)
	if err != nil {
		return CardResult{Text: fallback, Err: err}
	}
	outcome := r.renderer.RenderWithFallback(ctx, sdk.RenderRequest{HTML: html, Options: r.options})
	if outcome.Image == nil || len(outcome.Image.Data) == 0 {
		text := fallback
		if text == "" {
			text = outcome.Text
		}
		return CardResult{Text: text, Err: outcome.Err}
	}
	segment, err := CompressCardTo(outcome.Image.Data, r.maxBytes)
	if err != nil {
		return CardResult{Text: fallback, Err: err}
	}
	return CardResult{Segment: segment, Image: true}
}

// CompressCard applies the standard 256 KiB ceiling.
func CompressCard(data []byte) (sdk.Segment, error) {
	return CompressCardTo(data, MaxCardBytes)
}

// CompressCardTo keeps a small PNG byte-for-byte and transcodes a large
// Chromium capture to JPEG. Quality steps down first; a noisy image that still
// does not fit is proportionally shrunk until it does. This is the only place
// that owns the outbound size policy for cards.
func CompressCardTo(data []byte, maxBytes int) (sdk.Segment, error) {
	if len(data) == 0 {
		return sdk.Segment{}, errors.New("pluginkit: empty card image")
	}
	if maxBytes <= 0 {
		maxBytes = MaxCardBytes
	}
	if len(data) <= maxBytes {
		return sdk.ImagePNG(data), nil
	}
	picture, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return sdk.Segment{}, errors.New("pluginkit: card is not a PNG")
	}
	encoded, err := encodeJPEGWithin(picture, maxBytes)
	if err != nil {
		return sdk.Segment{}, err
	}
	return sdk.ImageJPEG(encoded), nil
}

// DecodeCardBytes is a small test/diagnostic helper for callers that need to
// inspect the decoded payload and format without duplicating base64 handling.
func DecodeCardBytes(segment sdk.Segment) ([]byte, string, error) {
	file, ok := segment.Data["file"].(string)
	if !ok || len(file) < len("base64://") || file[:len("base64://")] != "base64://" {
		return nil, "", errors.New("pluginkit: segment is not an inline image")
	}
	decoded, err := base64.StdEncoding.DecodeString(file[len("base64://"):])
	if err != nil {
		return nil, "", errors.New("pluginkit: malformed base64 image")
	}
	format := "png"
	if len(decoded) >= 2 && decoded[0] == 0xff && decoded[1] == 0xd8 {
		format = "jpeg"
	}
	return decoded, format, nil
}
