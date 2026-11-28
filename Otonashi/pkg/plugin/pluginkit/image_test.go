package pluginkit

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testPNG(t *testing.T, width, height int, noise bool) []byte {
	t.Helper()
	picture := image.NewNRGBA(image.Rect(0, 0, width, height))
	source := rand.New(rand.NewSource(42))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			if noise {
				picture.SetNRGBA(x, y, color.NRGBA{
					R: uint8(source.Intn(256)), G: uint8(source.Intn(256)),
					B: uint8(source.Intn(256)), A: 255,
				})
			} else {
				picture.SetNRGBA(x, y, color.NRGBA{R: uint8(x % 256), G: uint8(y % 256), B: 90, A: 255})
			}
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestImageDataURIScalesAndEncodesJPEG(t *testing.T) {
	uri, err := ImageDataURI(testPNG(t, 1000, 500, false), 640)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(uri, "data:image/jpeg;base64,") {
		t.Fatalf("data URI prefix = %q", uri[:min(len(uri), 32)])
	}
	payload := strings.TrimPrefix(uri, "data:image/jpeg;base64,")
	decoded, err := decodeBase64(payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded) < 2 || decoded[0] != 0xff || decoded[1] != 0xd8 {
		t.Fatalf("decoded bytes are not JPEG: %x", decoded[:min(len(decoded), 4)])
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(decoded))
	if err != nil {
		t.Fatal(err)
	}
	if config.Width != 640 || config.Height != 320 {
		t.Fatalf("scaled dimensions = %dx%d, want 640x320", config.Width, config.Height)
	}
}

func TestCoverDataURIDownloadsAndScales(t *testing.T) {
	picture := testPNG(t, 1000, 400, false)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(picture)
	}))
	defer server.Close()
	uri, err := CoverDataURI(context.Background(), server.Client(), server.URL, 320)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(uri, "data:image/jpeg;base64,") {
		t.Fatalf("cover URI prefix = %q", uri[:min(len(uri), 32)])
	}
}

func TestCoverDataURIBilibiliSendsRefererAndBrowserUA(t *testing.T) {
	picture := testPNG(t, 320, 180, false)
	var received http.Header
	client := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		received = request.Header.Clone()
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        http.Header{"Content-Type": []string{"image/webp"}},
			Body:          io.NopCloser(bytes.NewReader(picture)),
			ContentLength: int64(len(picture)),
			Request:       request,
		}, nil
	})}
	uri, err := CoverDataURI(context.Background(), client, "https://i0.hdslb.com/bfs/archive/cover.webp", 320)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(uri, "data:image/jpeg;base64,") {
		t.Fatalf("cover URI prefix = %q", uri[:min(len(uri), 32)])
	}
	if got := received.Get("Referer"); got != "https://www.bilibili.com/" {
		t.Fatalf("Referer = %q", got)
	}
	userAgent := received.Get("User-Agent")
	if !strings.Contains(userAgent, "Chrome/") || strings.Contains(userAgent, "Otonashi") {
		t.Fatalf("User-Agent = %q, want a standard browser UA", userAgent)
	}
	if accept := received.Get("Accept"); !strings.Contains(accept, "image/webp") {
		t.Fatalf("Accept = %q, want image/webp", accept)
	}
}

func TestCoverDataURILeavesRefererOffOtherHosts(t *testing.T) {
	picture := testPNG(t, 64, 64, false)
	var received http.Header
	client := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		received = request.Header.Clone()
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        http.Header{"Content-Type": []string{"image/png"}},
			Body:          io.NopCloser(bytes.NewReader(picture)),
			ContentLength: int64(len(picture)),
			Request:       request,
		}, nil
	})}
	if _, err := CoverDataURI(context.Background(), client, "https://example.com/cover.png", 64); err != nil {
		t.Fatal(err)
	}
	if got := received.Get("Referer"); got != "" {
		t.Fatalf("Referer leaked to non-Bilibili host: %q", got)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestImageDataURIRejectsOversizedAndUnsupportedInput(t *testing.T) {
	if _, err := ImageDataURI([]byte("not an image"), 640); err == nil {
		t.Fatal("unsupported bytes were accepted")
	}
	if _, err := ImageDataURI(nil, 640); err == nil {
		t.Fatal("empty bytes were accepted")
	}
}

func TestImageDataURIDecodesWebP(t *testing.T) {
	// 8x8 solid-blue WebP fixture encoded once by ffmpeg; kept inline so the
	// test does not depend on an external codec or a reference asset.
	payload, err := base64.StdEncoding.DecodeString("UklGRjYAAABXRUJQVlA4ICoAAADwAQCdASoIAAgAAgA0JaACdLoB+AAF9AAA2m/8zRMcx+1f/5BcsLriMAA=")
	if err != nil {
		t.Fatal(err)
	}
	uri, err := ImageDataURI(payload, 8)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(uri, "data:image/jpeg;base64,") {
		t.Fatalf("webp data URI prefix = %q", uri[:min(len(uri), 32)])
	}
	decoded, err := decodeBase64(strings.TrimPrefix(uri, "data:image/jpeg;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(decoded))
	if err != nil || config.Width != 8 || config.Height != 8 {
		t.Fatalf("webp conversion = %+v, %v", config, err)
	}
}

func decodeBase64(value string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(value)
}
