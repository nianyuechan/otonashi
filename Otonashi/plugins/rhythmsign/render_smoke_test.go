package rhythmsign

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type rhythmSmokeOptions struct {
	Width             int     `json:"width,omitempty"`
	Height            int     `json:"height,omitempty"`
	DeviceScaleFactor float64 `json:"device_scale_factor,omitempty"`
	TimeoutMS         int     `json:"timeout_ms,omitempty"`
	WaitUntil         string  `json:"wait_until,omitempty"`
	WaitSelector      string  `json:"wait_selector,omitempty"`
	OmitBackground    bool    `json:"omit_background,omitempty"`
	CaptureSelector   string  `json:"capture_selector,omitempty"`
}

type rhythmSmokeRequest struct {
	HTML    string             `json:"html"`
	Options rhythmSmokeOptions `json:"options"`
}

type rhythmRenderSmokeCase struct {
	Name    string             `json:"name"`
	Request rhythmSmokeRequest `json:"request"`
}

func rhythmSampleIllustration(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "logier", "assets", "help-main.png"))
	if err != nil || len(data) == 0 {
		t.Fatalf("read sample illustration: %v (%d bytes)", err, len(data))
	}
	return data
}

func rhythmPaleIllustration(t *testing.T, source []byte) []byte {
	t.Helper()
	decoded, _, err := image.Decode(bytes.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	bounds := decoded.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, a := decoded.At(x, y).RGBA()
			whiten := func(channel uint32) uint8 {
				value := int(channel>>8)*18/100 + 255*82/100
				if value > 255 {
					value = 255
				}
				return uint8(value)
			}
			out.SetNRGBA(x-bounds.Min.X, y-bounds.Min.Y, color.NRGBA{R: whiten(r), G: whiten(g), B: whiten(b), A: uint8(a >> 8)})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, out); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func rhythmDataURI(data []byte) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
}

func buildRhythmSmokeCases(t *testing.T) []rhythmRenderSmokeCase {
	t.Helper()
	if signTemplateErr != nil || signTemplate == nil {
		t.Fatalf("sign template: %v", signTemplateErr)
	}
	fixedNow := time.Date(2026, 12, 15, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
	data := buildSignData(fixedNow, 9001, 3001)
	realImage := rhythmSampleIllustration(t)
	heroURI := rhythmDataURI(realImage)
	paleURI := rhythmDataURI(rhythmPaleIllustration(t, realImage))

	capture := func(name, backgroundURI string) rhythmRenderSmokeCase {
		t.Helper()
		view := buildSignCardView(data, backgroundURI, signStyle)
		page, err := signTemplate.Render(view)
		if err != nil {
			t.Fatalf("%s: render template: %v", name, err)
		}
		if strings.Contains(page, `style="`) || strings.Contains(page, "<script") {
			t.Fatalf("%s: rendered HTML contains inline style or script", name)
		}
		if strings.Contains(page, "http://") || strings.Contains(page, "https://") || strings.Contains(page, "url(file:") {
			t.Fatalf("%s: rendered HTML contains external URL", name)
		}
		return rhythmRenderSmokeCase{
			Name: name,
			Request: rhythmSmokeRequest{
				HTML: page,
				Options: rhythmSmokeOptions{
					Width:             cardWidth,
					Height:            view.Height,
					DeviceScaleFactor: cardScale,
					WaitUntil:         sdk.WaitDocumentStable,
					WaitSelector:      "#ready",
					OmitBackground:    true,
					CaptureSelector:   ".card",
				},
			},
		}
	}
	return []rhythmRenderSmokeCase{
		capture("rhythmsign-hero", heroURI),
		capture("rhythmsign-pale", paleURI),
		capture("rhythmsign-nohero", ""),
	}
}

// TestCaptureRenderRequests exports three deterministic rhythmsign card
// requests for offline Chromium rendering. Set RHYTHMSIGN_RENDER_SMOKE_REQUESTS
// to the output JSON path.
func TestCaptureRenderRequests(t *testing.T) {
	output := os.Getenv("RHYTHMSIGN_RENDER_SMOKE_REQUESTS")
	if output == "" {
		t.Skip("set RHYTHMSIGN_RENDER_SMOKE_REQUESTS to export rhythmsign card render requests")
	}
	cases := buildRhythmSmokeCases(t)
	payload, err := json.MarshalIndent(cases, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, append(payload, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("captured %d rhythmsign render requests at %s", len(cases), output)
}

// TestCompressRenderedEvidenceCards validates the 256 KiB outbound cap against
// PNGs rendered by the env-gated Chromium geometry test. Set
// RHYTHMSIGN_CARD_RENDERED_DIR to the rendered PNG directory.
func TestCompressRenderedEvidenceCards(t *testing.T) {
	dir := os.Getenv("RHYTHMSIGN_CARD_RENDERED_DIR")
	if dir == "" {
		t.Skip("set RHYTHMSIGN_CARD_RENDERED_DIR to compress rendered rhythmsign card PNGs")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "rhythmsign-") || !strings.HasSuffix(strings.ToLower(entry.Name()), ".png") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		segment, err := pluginkit.CompressCardTo(data, pluginkit.MaxCardBytes)
		if err != nil {
			t.Fatalf("%s: CompressCardTo: %v", entry.Name(), err)
		}
		decoded, format, err := pluginkit.DecodeCardBytes(segment)
		if err != nil {
			t.Fatalf("%s: DecodeCardBytes: %v", entry.Name(), err)
		}
		if len(decoded) > pluginkit.MaxCardBytes || (format != "png" && format != "jpeg") {
			t.Fatalf("%s: outbound %d bytes format=%s", entry.Name(), len(decoded), format)
		}
		checked++
		t.Logf("%s raw=%d outbound=%d format=%s", entry.Name(), len(data), len(decoded), format)
	}
	if checked == 0 {
		t.Fatalf("no rendered rhythmsign PNG files found in %s", dir)
	}
}
