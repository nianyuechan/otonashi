package logier_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	renderclient "github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

// TestJournalIllustrationLiveRender is opt-in. It feeds the real local
// illustration loader with a normal WebP, a 12M-pixel JPEG, and no picture,
// then renders the real sign and fortune cards through go-render. The output
// is a visual artifact, not a fake renderer image.
func TestJournalIllustrationLiveRender(t *testing.T) {
	baseURL := strings.TrimSpace(os.Getenv("JOURNAL_RENDER_BASE_URL"))
	outDir := strings.TrimSpace(os.Getenv("OTONASHI_ILLUSTRATION_RENDER_OUT"))
	normalPath := strings.TrimSpace(os.Getenv("OTONASHI_ILLUSTRATION_RENDER_NORMAL"))
	if baseURL == "" || outDir == "" || normalPath == "" {
		t.Skip("set JOURNAL_RENDER_BASE_URL, OTONASHI_ILLUSTRATION_RENDER_OUT and OTONASHI_ILLUSTRATION_RENDER_NORMAL")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	client, err := renderclient.NewClient(renderclient.Options{URL: baseURL, Timeout: 30 * time.Second, MaxRetries: 0})
	if err != nil {
		t.Fatal(err)
	}

	normalBytes, err := os.ReadFile(normalPath)
	if err != nil {
		t.Fatal(err)
	}
	normalDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(normalDir, "normal.webp"), normalBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	largeBytes := liveLargeJPEG(t, 4000, 3000)
	largeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(largeDir, "large.jpg"), largeBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	normal := liveIllustrationProvider(t, normalDir)
	large := liveIllustrationProvider(t, largeDir)
	empty := logier.NewIllustrationProvider(logier.IllustrationOptions{DisableDefaultLocalDir: true})
	defer closeLiveProvider(t, normal)
	defer closeLiveProvider(t, large)
	defer closeLiveProvider(t, empty)

	for _, testCase := range []struct {
		name       string
		provider   logier.IllustrationProvider
		wantImages bool
	}{
		{name: "normal-webp", provider: normal, wantImages: true},
		{name: "12m-pixel", provider: large, wantImages: true},
		{name: "empty-fallback", provider: empty, wantImages: false},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			signRenderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
			signManager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
				Now:          func() time.Time { return time.Date(2026, 11, 30, 10, 0, 0, 0, time.Local) },
				RandIntn:     func(int) int { return 2 },
				Quote:        fixedQuote{text: "愿今天的风，替你把烦恼吹远。"},
				Illustration: testCase.provider,
				Avatar: fixedAvatar{image: logier.Illustration{
					Data: liveAvatarJPEG(t), MIME: "image/jpeg", Width: 128, Height: 128,
				}},
			}, nil, signRenderer, true)
			if err := signManager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
				t.Fatal(err)
			}

			fortuneRenderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
			fortuneManager, _ := newFortuneManager(t, &captureSender{}, logier.FortuneOptions{
				Now:          func() time.Time { return time.Date(2026, 11, 30, 10, 0, 0, 0, time.Local) },
				Rand:         func(int) int { return 0 },
				Illustration: testCase.provider,
			}, nil, fortuneRenderer, true)
			if err := fortuneManager.HandleEvent(context.Background(), fortuneGroupEvent(20, "今日运势")); err != nil {
				t.Fatal(err)
			}

			for _, card := range []struct {
				kind       string
				request    sdk.RenderRequest
				wantImages int
			}{
				// Sign always embeds an avatar; the poster adds one more data URI.
				{kind: "sign", request: signRenderer.last(), wantImages: map[bool]int{true: 2, false: 1}[testCase.wantImages]},
				{kind: "fortune", request: fortuneRenderer.last(), wantImages: map[bool]int{true: 1, false: 0}[testCase.wantImages]},
			} {
				html := card.request.HTML
				if got := strings.Count(html, "data:image/jpeg;base64,"); got != card.wantImages {
					t.Fatalf("%s %s inline JPEG count = %d, want %d", testCase.name, card.kind, got, card.wantImages)
				}
				if got := strings.Count(html, `<span class="brand-title">OTONASHI</span>`); got != 1 {
					t.Fatalf("%s %s watermark count = %d, want 1", testCase.name, card.kind, got)
				}
				for _, corner := range []string{"journal-corner--tl", "journal-corner--tr", "journal-corner--bl", "journal-corner--br"} {
					needle := `class="journal-corner ` + corner + `"`
					if got := strings.Count(html, needle); got != 1 {
						t.Fatalf("%s %s %s count = %d, want 1", testCase.name, card.kind, corner, got)
					}
				}
				start := time.Now()
				rendered, err := client.Render(context.Background(), renderclient.Request{
					HTML: html,
					Options: renderclient.RenderOptions{
						Width: 700, Height: card.request.Options.Height, DeviceScaleFactor: card.request.Options.DeviceScaleFactor,
						WaitUntil: "document_stable", WaitSelector: "#ready",
					},
				})
				if err != nil {
					t.Fatalf("%s %s render: %v", testCase.name, card.kind, err)
				}
				name := testCase.name + "-" + card.kind
				pngPath := filepath.Join(outDir, name+".png")
				if err := os.WriteFile(pngPath, rendered.Data, 0o644); err != nil {
					t.Fatal(err)
				}
				outBytes, format, err := writeLiveCardOutput(outDir, name, rendered.Data)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("%s: render_ms=%d width=%d height=%d png_bytes=%d outbound_bytes=%d format=%s path=%s",
					name, time.Since(start).Milliseconds(), rendered.Width, rendered.Height, len(rendered.Data), outBytes, format, pngPath)
			}
		})
	}
}

func liveIllustrationProvider(t *testing.T, dir string) logier.IllustrationProvider {
	t.Helper()
	return logier.NewIllustrationProvider(logier.IllustrationOptions{
		LocalDir: dir,
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return newArtworkConfigView(t, map[string]any{"remote_enabled": false})
		},
	})
}

func closeLiveProvider(t *testing.T, provider logier.IllustrationProvider) {
	t.Helper()
	closer, ok := provider.(interface{ Close() error })
	if !ok {
		return
	}
	if err := closer.Close(); err != nil {
		t.Errorf("close illustration provider: %v", err)
	}
}

// liveLargeJPEG builds a smooth 12M-pixel picture whose JPEG stays under the
// local illustration byte cap, so the loader validates dimensions rather than
// file size.
func liveLargeJPEG(t *testing.T, width, height int) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			picture.SetRGBA(x, y, color.RGBA{
				R: uint8(28 + x*180/width),
				G: uint8(40 + y*150/height),
				B: uint8(96 + (x+y)*80/(width+height)),
				A: 255,
			})
		}
	}
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, picture, &jpeg.Options{Quality: 66}); err != nil {
		t.Fatal(err)
	}
	if _, err := jpeg.Decode(bytes.NewReader(buffer.Bytes())); err != nil {
		t.Fatal(err)
	}
	if len(buffer.Bytes()) > 1<<20 {
		t.Fatalf("12M fixture = %d bytes, over the local 1 MiB cap", len(buffer.Bytes()))
	}
	return buffer.Bytes()
}

func writeLiveCardOutput(outDir, name string, raw []byte) (int, string, error) {
	segment, err := pluginkit.CompressCardTo(raw, pluginkit.MaxCardBytes)
	if err != nil {
		return 0, "", err
	}
	file, _ := segment.Data["file"].(string)
	payload, ok := strings.CutPrefix(file, "base64://")
	if !ok {
		return 0, "", fmt.Errorf("outbound segment is not base64: %q", file)
	}
	encoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return 0, "", err
	}
	if len(encoded) > pluginkit.MaxCardBytes {
		return 0, "", fmt.Errorf("outbound card = %d bytes", len(encoded))
	}
	format := "png"
	ext := ".png"
	if len(encoded) >= 2 && encoded[0] == 0xff && encoded[1] == 0xd8 {
		format, ext = "jpeg", ".jpg"
	}
	if err := os.WriteFile(filepath.Join(outDir, name+ext), encoded, 0o644); err != nil {
		return 0, "", err
	}
	return len(encoded), format, nil
}
