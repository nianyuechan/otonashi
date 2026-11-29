package logier_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

type posterTestProvider struct {
	image logier.Illustration
}

func (p posterTestProvider) Illustration(context.Context, logier.IllustrationRequest) (logier.Illustration, error) {
	return p.image, nil
}

func posterTestImage(t *testing.T, width, height int) logier.Illustration {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 180, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatal(err)
	}
	return logier.Illustration{Data: buffer.Bytes(), MIME: "image/png", Width: width, Height: height}
}

func TestIllustrationJPEGPosterClassifiesComposition(t *testing.T) {
	cases := []struct {
		name          string
		width         int
		height        int
		wantClass     string
		wantArtHeight bool
	}{
		{name: "portrait", width: 600, height: 900, wantClass: "poster--portrait"},
		{name: "near square", width: 800, height: 800, wantClass: "poster--portrait"},
		{name: "wide", width: 900, height: 500, wantClass: "poster--wide", wantArtHeight: true},
		{name: "wide boundary", width: 690, height: 600, wantClass: "poster--wide", wantArtHeight: true},
		{name: "portrait boundary", width: 688, height: 600, wantClass: "poster--portrait"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			source := posterTestImage(t, testCase.width, testCase.height)
			poster := logier.IllustrationJPEGPoster(context.Background(), posterTestProvider{image: source}, logier.IllustrationRequest{}, 700)
			if poster.Class != testCase.wantClass {
				t.Fatalf("class = %q, want %q", poster.Class, testCase.wantClass)
			}
			if poster.URL == "" || !strings.HasPrefix(string(poster.URL), "data:image/jpeg;base64,") {
				t.Fatalf("poster URL is not an inline JPEG: %q", poster.URL)
			}
			css := string(poster.CSS)
			if got := strings.Count(css, "data:image/jpeg;base64,"); got != 1 {
				t.Fatalf("poster CSS embeds the picture %d times, want once", got)
			}
			if !strings.Contains(css, `.poster{--poster:url("data:image/jpeg;base64,`) {
				t.Fatalf("poster CSS does not declare the shared custom property: %q", css)
			}
			if testCase.wantArtHeight {
				want := int(math.Round(float64(cardPosterTestArtWidth) * float64(testCase.height) / float64(testCase.width)))
				if poster.ArtHeight != want {
					t.Fatalf("art height = %d, want %d", poster.ArtHeight, want)
				}
				if poster.ArtHeight < 120 || poster.ArtHeight > 820 {
					t.Fatalf("art height %d is outside the clamped range", poster.ArtHeight)
				}
			} else if poster.ArtHeight != 0 {
				t.Fatalf("portrait art height = %d, want 0", poster.ArtHeight)
			}
		})
	}
}

const cardPosterTestArtWidth = 672

func TestIllustrationJPEGPosterWithoutPictureLeavesThemeFallback(t *testing.T) {
	poster := logier.IllustrationJPEGPoster(context.Background(), nil, logier.IllustrationRequest{}, 700)
	if poster.URL != "" || poster.Class != "" || poster.CSS != "" || poster.ArtHeight != 0 {
		t.Fatalf("empty provider produced a poster: %+v", poster)
	}
}
