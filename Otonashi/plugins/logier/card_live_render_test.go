package logier_test

import (
	"bytes"
	"context"
	"encoding/base64"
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

// TestJournalCardsLiveRender is opt-in: it renders the real sign and fortune
// cards through the local go-render service and writes raw/compressed images
// for visual review. The normal suite stays browser-free.
func TestJournalCardsLiveRender(t *testing.T) {
	baseURL := strings.TrimSpace(os.Getenv("JOURNAL_RENDER_BASE_URL"))
	if baseURL == "" {
		t.Skip("set JOURNAL_RENDER_BASE_URL to render the cards through go-render")
	}
	client, err := renderclient.NewClient(renderclient.Options{URL: baseURL, Timeout: 30 * time.Second, MaxRetries: 0})
	if err != nil {
		t.Fatal(err)
	}

	signRenderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	signManager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
		Now:      func() time.Time { return time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local) },
		RandIntn: func(int) int { return 2 },
		Quote:    fixedQuote{text: "愿今天的风，替你把烦恼吹远。"},
		Avatar: fixedAvatar{image: logier.Illustration{
			Data: liveAvatarJPEG(t), MIME: "image/jpeg", Width: 128, Height: 128,
		}},
	}, nil, signRenderer, true)
	if err := signManager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
		t.Fatal(err)
	}
	signRequest := signRenderer.last()

	fortuneRenderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	fortuneManager, _ := newFortuneManager(t, &captureSender{}, logier.FortuneOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local) },
		Rand: func(int) int { return 0 },
	}, nil, fortuneRenderer, true)
	if err := fortuneManager.HandleEvent(context.Background(), fortuneGroupEvent(20, "今日运势")); err != nil {
		t.Fatal(err)
	}
	fortuneRequest := fortuneRenderer.last()

	for _, testCase := range []struct {
		name    string
		request sdk.RenderRequest
		height  int
	}{
		{name: "sign", request: signRequest, height: signRequest.Options.Height},
		{name: "fortune", request: fortuneRequest, height: fortuneRequest.Options.Height},
	} {
		start := time.Now()
		rendered, err := client.Render(context.Background(), renderclient.Request{
			HTML: testCase.request.HTML,
			Options: renderclient.RenderOptions{
				Width: 700, Height: testCase.height, DeviceScaleFactor: testCase.request.Options.DeviceScaleFactor,
				WaitUntil: "document_stable", WaitSelector: "#ready",
			},
		})
		if err != nil {
			t.Fatalf("%s render: %v", testCase.name, err)
		}
		renderMS := time.Since(start).Milliseconds()
		rawBytes := len(rendered.Data)
		outBytes, format := writeLiveJournalCard(t, testCase.name, rendered.Data)
		t.Logf("%s live render: render_ms=%d width=%d height=%d raw_bytes=%d outbound_bytes=%d format=%s",
			testCase.name, renderMS, rendered.Width, rendered.Height, rawBytes, outBytes, format)
	}
}

func liveAvatarJPEG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewNRGBA(image.Rect(0, 0, 128, 128))
	for y := 0; y < 128; y++ {
		for x := 0; x < 128; x++ {
			picture.SetNRGBA(x, y, color.NRGBA{
				R: uint8(90 + x/4), G: uint8(130 + y/5), B: uint8(190), A: 255,
			})
		}
	}
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, picture, &jpeg.Options{Quality: 86}); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func writeLiveJournalCard(t *testing.T, name string, raw []byte) (int, string) {
	t.Helper()
	outDir := filepath.Join(os.TempDir(), "otonashi-card-render-check")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outDir, name+".png"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	segment, err := pluginkit.CompressCardTo(raw, pluginkit.MaxCardBytes)
	if err != nil {
		t.Fatal(err)
	}
	file, _ := segment.Data["file"].(string)
	payload, ok := strings.CutPrefix(file, "base64://")
	if !ok {
		t.Fatalf("outbound segment is not base64: %q", file)
	}
	encoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) > pluginkit.MaxCardBytes {
		t.Fatalf("outbound card = %d bytes", len(encoded))
	}
	format := "png"
	if len(encoded) >= 2 && encoded[0] == 0xff && encoded[1] == 0xd8 {
		format = "jpeg"
	}
	ext := "." + format
	if format == "jpeg" {
		ext = ".jpg"
	}
	if err := os.WriteFile(filepath.Join(outDir, name+ext), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	return len(encoded), format
}
