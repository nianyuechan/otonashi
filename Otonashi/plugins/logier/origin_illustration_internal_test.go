package logier

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestIllustrationRemoteRetainsUnscaledOriginal(t *testing.T) {
	raw := illustrationPNG(t, 960, 540, color.RGBA{R: 24, G: 92, B: 160, A: 255})
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(raw)
	}))
	defer server.Close()

	request := IllustrationRequest{Kind: "fortune", AccountID: 42, GroupID: 100, UserID: 20}
	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_illustration_enabled": true,
				"allow_private_hosts":         true,
				"illustration_urls":           []string{server.URL + "/random.png?nonce=1"},
			})
		},
		DisableDefaultLocalDir: true,
	})
	defer func() {
		if err := provider.(interface{ Close() error }).Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	}()

	picture, err := provider.Illustration(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Fatalf("remote hits = %d, want exactly one download", hits.Load())
	}
	if !bytes.Equal(picture.Original, raw) {
		t.Fatalf("original bytes = %d, want the exact %d-byte source", len(picture.Original), len(raw))
	}
	if picture.OriginalMIME != "image/png" {
		t.Fatalf("original MIME = %q, want image/png", picture.OriginalMIME)
	}
	if picture.Width != 960 || picture.Height != 540 {
		t.Fatalf("source dimensions = %dx%d, want 960x540", picture.Width, picture.Height)
	}
	if picture.MIME != "image/jpeg" || len(picture.Data) < 2 || picture.Data[0] != 0xff || picture.Data[1] != 0xd8 {
		t.Fatalf("card payload = %q %x, want inline JPEG", picture.MIME, picture.Data[:min(len(picture.Data), 4)])
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(picture.Data))
	if err != nil {
		t.Fatal(err)
	}
	if format != "jpeg" || config.Width != 700 {
		t.Fatalf("card JPEG = %s %dx%d, want jpeg 700px wide", format, config.Width, config.Height)
	}
	if bytes.Equal(picture.Data, picture.Original) {
		t.Fatal("card JPEG must be a scaled rendering, not the original payload")
	}

	poster := IllustrationJPEGPoster(context.Background(), staticIllustrationProvider{image: picture}, request, 700)
	if !bytes.Equal(poster.Original, raw) || poster.OriginalMIME != "image/png" {
		t.Fatalf("poster original = %d bytes %q, want retained source", len(poster.Original), poster.OriginalMIME)
	}
}

func TestIllustrationRemoteWebPOriginalIsTranscoded(t *testing.T) {
	webpBytes, err := base64.StdEncoding.DecodeString("UklGRjYAAABXRUJQVlA4ICoAAADwAQCdASoIAAgAAgA0JaACdLoB+AAF9AAA2m/8zRMcx+1f/5BcsLriMAA=")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/webp")
		_, _ = w.Write(webpBytes)
	}))
	defer server.Close()

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_illustration_enabled": true,
				"allow_private_hosts":         true,
				"illustration_urls":           []string{server.URL + "/random.webp"},
			})
		},
		DisableDefaultLocalDir: true,
	})
	defer func() {
		if err := provider.(interface{ Close() error }).Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	}()

	picture, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 7})
	if err != nil {
		t.Fatal(err)
	}
	if picture.OriginalMIME != "image/jpeg" || len(picture.Original) == 0 {
		t.Fatalf("WebP original = %q %d bytes, want safe JPEG", picture.OriginalMIME, len(picture.Original))
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(picture.Original))
	if err != nil {
		t.Fatal(err)
	}
	if format != "jpeg" || config.Width != 8 || config.Height != 8 {
		t.Fatalf("WebP original decode = %s %dx%d, want jpeg 8x8", format, config.Width, config.Height)
	}
	if bytes.Equal(picture.Original, webpBytes) {
		t.Fatal("WebP bytes must not be retained verbatim")
	}
}

func TestIllustrationRemoteRejectsOverOriginalBudget(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Length", strconv.FormatInt(int64(illustrationOriginalMaxBytes)+1, 10))
	}))
	defer server.Close()

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor:              func(int64, int64) sdk.ConfigView { return nil },
		DisableDefaultLocalDir: true,
	}).(*illustrationProvider)
	defer func() {
		if err := provider.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	}()

	_, err := provider.fetchWithPluginkit(context.Background(), server.URL+"/oversize.png", true)
	if !errors.Is(err, errIllustrationTooLarge) {
		t.Fatalf("oversize download error = %v, want %v", err, errIllustrationTooLarge)
	}
}

type staticIllustrationProvider struct {
	image Illustration
}

func (s staticIllustrationProvider) Illustration(context.Context, IllustrationRequest) (Illustration, error) {
	return s.image, nil
}
