package app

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
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

type bridgeStubProvider struct {
	request logier.IllustrationRequest
	image   logier.Illustration
	err     error
}

func (p *bridgeStubProvider) Illustration(_ context.Context, request logier.IllustrationRequest) (logier.Illustration, error) {
	p.request = request
	return p.image, p.err
}

type bridgeStubStore struct {
	sdk.KVStore
}

func bridgeTestPNG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 2, 2))
	picture.Set(0, 0, color.RGBA{R: 30, G: 40, B: 50, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func assertEmptyCardBackground(t *testing.T, got CardBackground) {
	t.Helper()
	if got.URI != "" || len(got.Original) != 0 || got.OriginalMIME != "" {
		t.Fatalf("background = %+v, want zero value", got)
	}
}

func TestResolveCardBackgroundNilProvider(t *testing.T) {
	assertEmptyCardBackground(t, ResolveCardBackground(context.Background(), nil, "k", 1, 2, 3, &bridgeStubStore{}))
}

func TestResolveCardBackgroundProviderFailureOrEmptyData(t *testing.T) {
	t.Run("provider error", func(t *testing.T) {
		provider := &bridgeStubProvider{err: errors.New("illustration unavailable")}
		assertEmptyCardBackground(t, ResolveCardBackground(context.Background(), provider, "k", 1, 2, 3, &bridgeStubStore{}))
	})
	t.Run("empty data", func(t *testing.T) {
		data := bridgeTestPNG(t)
		provider := &bridgeStubProvider{image: logier.Illustration{
			MIME: "image/png", Original: data, OriginalMIME: "image/png",
		}}
		assertEmptyCardBackground(t, ResolveCardBackground(context.Background(), provider, "k", 1, 2, 3, &bridgeStubStore{}))
	})
}

func TestResolveCardBackgroundWithOriginal(t *testing.T) {
	original := bridgeTestPNG(t)
	resized := append([]byte(nil), original...)
	provider := &bridgeStubProvider{image: logier.Illustration{
		Data: resized, MIME: "image/png", Original: original, OriginalMIME: "image/png",
	}}
	store := &bridgeStubStore{}
	got := ResolveCardBackground(context.Background(), provider, "miao.profile", 10, 20, 30, store)
	if got.URI == "" || !strings.HasPrefix(got.URI, "data:image/png;base64,") {
		t.Fatalf("URI = %q", got.URI)
	}
	if !bytes.Equal(got.Original, original) || got.OriginalMIME != "image/png" {
		t.Fatalf("original = %d bytes mime=%q", len(got.Original), got.OriginalMIME)
	}
	if provider.request.Kind != "miao.profile" || provider.request.AccountID != 10 ||
		provider.request.GroupID != 20 || provider.request.UserID != 30 || provider.request.Store != store {
		t.Fatalf("illustration request = %+v", provider.request)
	}
}

func TestResolveCardBackgroundKeepsURIThatWhenNormalizationFails(t *testing.T) {
	picture := logier.Illustration{
		Data: bridgeTestPNG(t), MIME: "image/png",
		Original: []byte("not-an-image"), OriginalMIME: "image/webp",
	}
	provider := &bridgeStubProvider{image: picture}
	got := ResolveCardBackground(context.Background(), provider, "k", 1, 2, 3, &bridgeStubStore{})
	if got.URI != picture.DataURI() || got.URI == "" {
		t.Fatalf("URI = %q, want %q", got.URI, picture.DataURI())
	}
	if len(got.Original) != 0 || got.OriginalMIME != "" {
		t.Fatalf("original = %d bytes mime=%q, want omitted", len(got.Original), got.OriginalMIME)
	}
}
