package bakery

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"html/template"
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

type bakerySmokeOptions struct {
	Width             int     `json:"width,omitempty"`
	Height            int     `json:"height,omitempty"`
	DeviceScaleFactor float64 `json:"device_scale_factor,omitempty"`
	TimeoutMS         int     `json:"timeout_ms,omitempty"`
	WaitUntil         string  `json:"wait_until,omitempty"`
	WaitSelector      string  `json:"wait_selector,omitempty"`
	OmitBackground    bool    `json:"omit_background,omitempty"`
	CaptureSelector   string  `json:"capture_selector,omitempty"`
}

type bakerySmokeRequest struct {
	HTML    string             `json:"html"`
	Options bakerySmokeOptions `json:"options"`
}

type bakeryRenderSmokeCase struct {
	Name    string             `json:"name"`
	Request bakerySmokeRequest `json:"request"`
}

func bakerySampleIllustration(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "logier", "assets", "help-main.png"))
	if err != nil || len(data) == 0 {
		t.Fatalf("read sample illustration: %v (%d bytes)", err, len(data))
	}
	return data
}

func bakeryPaleIllustration(t *testing.T, source []byte) []byte {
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

func bakeryDataURI(data []byte) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
}

func renderSmokeBakeryPage(t *testing.T, name, kind string, view bakeryCardView, backgroundURI string) bakeryRenderSmokeCase {
	t.Helper()
	if bakeryTemplateErr != nil || bakeryTemplates == nil || bakeryTemplates[kind] == nil {
		t.Fatalf("%s: bakery template: %v", name, bakeryTemplateErr)
	}
	chrome := view.chrome()
	chrome.Style = template.CSS(bakeryStyle)
	chrome.BackgroundURI = backgroundURI
	page, err := bakeryTemplates[kind].Render(view)
	if err != nil {
		t.Fatalf("%s: render template: %v", name, err)
	}
	if strings.Contains(page, `style="`) || strings.Contains(page, "<script") {
		t.Fatalf("%s: rendered HTML contains inline style or script", name)
	}
	if strings.Contains(page, "http://") || strings.Contains(page, "https://") || strings.Contains(page, "url(file:") {
		t.Fatalf("%s: rendered HTML contains external URL", name)
	}
	return bakeryRenderSmokeCase{
		Name: name,
		Request: bakerySmokeRequest{
			HTML: page,
			Options: bakerySmokeOptions{
				Width:             cardWidth,
				Height:            chrome.Height,
				DeviceScaleFactor: cardScale,
				WaitUntil:         sdk.WaitDocumentStable,
				WaitSelector:      "#ready",
				OmitBackground:    true,
				CaptureSelector:   ".card",
			},
		},
	}
}

func buildBakerySmokeCases(t *testing.T) []bakeryRenderSmokeCase {
	t.Helper()
	fixedNow := time.Date(2026, 12, 15, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
	realImage := bakerySampleIllustration(t)
	heroURI := bakeryDataURI(realImage)

	helpView := buildHelpCardView()
	helpCase := renderSmokeBakeryPage(t, "bakery-help-hero", "help", helpView, heroURI)

	recordBag := inventory{
		Owned: 7, Eaten: 14, Next: fixedNow.Add(18 * time.Second).Unix(), Name: "阿甲",
	}
	recordBoard := board{3001: 7, 910002: 12, 910003: 3, 910004: 5, 910005: 1}
	recordView := buildRecordCardView(recordBag, recordBoard, 3001, fixedNow.Unix())
	recordCase := renderSmokeBakeryPage(t, "bakery-record-hero", "record", recordView, heroURI)

	fixtureBoard := board{
		910001: 18, 910002: 25, 910003: 22, 910004: 15, 910005: 9, 910006: 4,
	}
	fixtureNames := map[int64]string{
		910001: "小甲", 910002: "长名字测试玩家四个字", 910003: "阿乙",
		910004: "Alice", 910005: "小戊", 910006: "",
	}
	boardViewHero := buildBoardCardView(fixtureBoard, 910004, fixtureNames)
	boardHeroCase := renderSmokeBakeryPage(t, "bakery-board-hero", "board", boardViewHero, heroURI)
	boardViewNoHero := buildBoardCardView(fixtureBoard, 910004, fixtureNames)
	boardNoHeroCase := renderSmokeBakeryPage(t, "bakery-board-nohero", "board", boardViewNoHero, "")

	return []bakeryRenderSmokeCase{helpCase, recordCase, boardHeroCase, boardNoHeroCase}
}

// TestCaptureRenderRequests exports four deterministic bakery card requests
// for offline Chromium rendering. Set BAKERY_RENDER_SMOKE_REQUESTS to the
// output JSON path.
func TestCaptureRenderRequests(t *testing.T) {
	output := os.Getenv("BAKERY_RENDER_SMOKE_REQUESTS")
	if output == "" {
		t.Skip("set BAKERY_RENDER_SMOKE_REQUESTS to export bakery card render requests")
	}
	cases := buildBakerySmokeCases(t)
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
	t.Logf("captured %d bakery render requests at %s", len(cases), output)
}

// TestCompressRenderedEvidenceCards validates the 256 KiB outbound cap against
// PNGs rendered by the env-gated Chromium geometry test. Set
// BAKERY_CARD_RENDERED_DIR to the rendered PNG directory.
func TestCompressRenderedEvidenceCards(t *testing.T) {
	dir := os.Getenv("BAKERY_CARD_RENDERED_DIR")
	if dir == "" {
		t.Skip("set BAKERY_CARD_RENDERED_DIR to compress rendered bakery card PNGs")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "bakery-") || !strings.HasSuffix(strings.ToLower(entry.Name()), ".png") {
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
		t.Fatalf("no rendered bakery PNG files found in %s", dir)
	}
}
