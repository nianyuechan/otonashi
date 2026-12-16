package pluginkit

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type cardRendererStub struct {
	image   sdk.RenderImage
	outcome sdk.RenderOutcome
	err     error
	request sdk.RenderRequest
}

func (s *cardRendererStub) Render(context.Context, sdk.RenderRequest) (sdk.RenderImage, error) {
	if s.err != nil {
		return sdk.RenderImage{}, s.err
	}
	return s.image, nil
}

func (s *cardRendererStub) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	s.request = request
	if s.err != nil {
		return sdk.RenderOutcome{Text: "core fallback", Err: s.err}
	}
	return s.outcome
}

func cardPNG(t *testing.T, width, height int, noise bool) []byte {
	t.Helper()
	picture := image.NewNRGBA(image.Rect(0, 0, width, height))
	var seed uint32 = 0x9e3779b9
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			if noise {
				seed ^= seed << 13
				seed ^= seed >> 17
				seed ^= seed << 5
				picture.SetNRGBA(x, y, color.NRGBA{
					R: uint8(seed >> 24), G: uint8(seed >> 16),
					B: uint8(seed >> 8), A: 255,
				})
			} else {
				picture.SetNRGBA(x, y, color.NRGBA{R: 20, G: 40, B: 60, A: 255})
			}
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestCompressCardKeepsSmallPNGAndCompressesLargePNG(t *testing.T) {
	small := cardPNG(t, 4, 4, false)
	segment, err := CompressCard(small)
	if err != nil {
		t.Fatal(err)
	}
	decoded, format, err := DecodeCardBytes(segment)
	if err != nil {
		t.Fatal(err)
	}
	if format != "png" || !bytes.Equal(decoded, small) {
		t.Fatalf("small card format=%s bytes=%d, want png/%d", format, len(decoded), len(small))
	}

	large := cardPNG(t, 1000, 1000, true)
	if len(large) <= MaxCardBytes {
		t.Skip("fixture unexpectedly fits without compression")
	}
	segment, err = CompressCardTo(large, 200<<10)
	if err != nil {
		t.Fatal(err)
	}
	decoded, format, err = DecodeCardBytes(segment)
	if err != nil {
		t.Fatal(err)
	}
	if format != "jpeg" {
		t.Fatalf("large card format = %s, want jpeg", format)
	}
	if len(decoded) > 200<<10 {
		t.Fatalf("compressed card = %d bytes, want <= %d", len(decoded), 200<<10)
	}
}

func TestCardRendererReturnsTextWhenRenderFails(t *testing.T) {
	renderer := &cardRendererStub{err: errors.New("render unavailable")}
	card, err := NewCardRenderer(renderer, "test", `<html><body><div id="ready">{{.Title}}</div></body></html>`, CardOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result := card.Render(context.Background(), map[string]string{"Title": "标题"}, "兜底文本")
	if result.Image || result.Text != "兜底文本" {
		t.Fatalf("fallback result = %+v", result)
	}
	if result.Err == nil {
		t.Fatal("fallback did not preserve the render error")
	}
}

func TestCardRendererCompressesRenderedPNG(t *testing.T) {
	renderer := &cardRendererStub{outcome: sdk.RenderOutcome{
		Image: &sdk.RenderImage{Data: cardPNG(t, 2, 2, false), Width: 2, Height: 2},
	}}
	card, err := NewCardRenderer(renderer, "test", `<html><body><div id="ready">{{.Title}}</div></body></html>`, CardOptions{Width: 320, Height: 200})
	if err != nil {
		t.Fatal(err)
	}
	result := card.Render(context.Background(), map[string]string{"Title": "标题"}, "兜底")
	if !result.Image || result.Err != nil {
		t.Fatalf("render result = %+v", result)
	}
	if _, format, err := DecodeCardBytes(result.Segment); err != nil || format != "png" {
		t.Fatalf("card segment format=%s err=%v", format, err)
	}
}

func TestCardRendererForwardsTransparentBackgroundOption(t *testing.T) {
	renderer := &cardRendererStub{outcome: sdk.RenderOutcome{
		Image: &sdk.RenderImage{Data: cardPNG(t, 2, 2, false), Width: 2, Height: 2},
	}}
	card, err := NewCardRenderer(renderer, "test", `<html><body><div id="ready">{{.Title}}</div></body></html>`, CardOptions{OmitBackground: true})
	if err != nil {
		t.Fatal(err)
	}
	if result := card.Render(context.Background(), map[string]string{"Title": "标题"}, "兜底"); !result.Image {
		t.Fatalf("render result = %+v", result)
	}
	if !renderer.request.Options.OmitBackground {
		t.Fatal("transparent background option was dropped")
	}
}

func TestCardRendererRejectsMalformedTemplate(t *testing.T) {
	renderer := &cardRendererStub{}
	if _, err := NewCardRenderer(renderer, "bad", `<html>{{if}}</html>`, CardOptions{}); err == nil {
		t.Fatal("malformed template was accepted")
	}
}

func TestCardRendererTextFallbackWhenOutcomeHasNoImage(t *testing.T) {
	renderer := &cardRendererStub{outcome: sdk.RenderOutcome{Text: "core text"}}
	card, err := NewCardRenderer(renderer, "test", `<html><body><div id="ready">{{.Title}}</div></body></html>`, CardOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result := card.Render(context.Background(), map[string]string{"Title": "标题"}, "")
	if result.Image || result.Text != "core text" {
		t.Fatalf("empty image result = %+v", result)
	}
}

func TestDecodeCardBytesRejectsNonInlineSegment(t *testing.T) {
	if _, _, err := DecodeCardBytes(sdk.Text("not an image")); err == nil {
		t.Fatal("text segment was treated as an image")
	}
	if _, _, err := DecodeCardBytes(sdk.Segment{Type: "image", Data: map[string]any{"file": "https://example.com/a.png"}}); err == nil {
		t.Fatal("remote image was treated as inline bytes")
	}
}

func TestCompressCardToRejectsEmpty(t *testing.T) {
	if _, err := CompressCardTo(nil, 1); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty card error = %v", err)
	}
}
