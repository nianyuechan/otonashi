package anime

import (
	"bytes"
	"context"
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

	renderclient "github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type animeRenderSmokeCase struct {
	Name    string               `json:"name"`
	Request renderclient.Request `json:"request"`
}

func animeSampleIllustration(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "logier", "assets", "help-main.png"))
	if err != nil || len(data) == 0 {
		t.Fatalf("read sample illustration: %v (%d bytes)", err, len(data))
	}
	return data
}

// paleIllustration whitens the sample picture so the card text shadows can be
// reviewed against an almost-white backdrop.
func paleIllustration(t *testing.T, source []byte) []byte {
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

func dataURIForImage(data []byte) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
}

// smokeCalendarJSON builds a deterministic weekday fixture with the requested
// number of entries. The 10-entry list mixes long names, subtitles, scored and
// unscored shows; 18 fills the row cap.
func smokeCalendarJSON(t *testing.T, count int) string {
	t.Helper()
	type item struct {
		name, chinese string
		score         float64
	}
	named := []item{
		{"Skybound Wanderers: The Long Journey Beyond the Horizon", "苍穹之上的旅人", 9.2},
		{"Star Picker", "星海拾贝", 8.6},
		{"Very Long Title", "这是一个特别特别特别长的中文番剧标题用来验证省略号显示是否正确不撑破布局", 7.9},
		{"No Score Anime", "无评分的新番", 0},
		{"Drinking Alone Under Moon", "月下独酌", 8.1},
		{"Mechanical Heart", "机械之心", 9.8},
		{"", "海边小镇的夏天", 8.4},
		{"Origami & Wind: Let the Paper Fly", "折纸与风", 0},
		{"Midnight Table", "深夜食堂物语", 7.4},
		{"Another Very Long English Title Without Chinese Name To Test Ellipsis", "", 8.9},
	}
	items := make([]map[string]any, 0, count)
	for index := 0; index < count; index++ {
		var chosen item
		if index < len(named) {
			chosen = named[index]
		} else {
			chosen = item{"Extra Show " + string(rune('A'+index%26)), "追加番剧" + string(rune('A'+index%26)), 7.0 + float64(index%3)*0.5}
		}
		entry := map[string]any{"name": chosen.name, "name_cn": chosen.chinese}
		if chosen.score > 0 {
			entry["rating"] = map[string]any{"score": chosen.score}
		}
		items = append(items, entry)
	}
	payload, err := json.Marshal([]map[string]any{{
		"weekday": map[string]any{"id": 2},
		"items":   items,
	}})
	if err != nil {
		t.Fatal(err)
	}
	return string(payload)
}

// TestCaptureRenderRequests exports six deterministic card requests through
// the real handler for offline Chromium rendering and geometry measurement.
// Set ANIME_RENDER_SMOKE_REQUESTS to the output JSON path.
func TestCaptureRenderRequests(t *testing.T) {
	output := os.Getenv("ANIME_RENDER_SMOKE_REQUESTS")
	if output == "" {
		t.Skip("set ANIME_RENDER_SMOKE_REQUESTS to export anime card render requests")
	}
	if templateErr != nil {
		t.Fatal(templateErr)
	}
	fixedNow := time.Date(2026, 12, 15, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
	realImage := animeSampleIllustration(t)
	heroURI := dataURIForImage(realImage)
	paleURI := dataURIForImage(paleIllustration(t, realImage))

	capture := func(name string, count int, backgroundURI string) animeRenderSmokeCase {
		t.Helper()
		var background func(context.Context, BackgroundImageRequest) BackgroundImage
		if backgroundURI != "" {
			background = func(context.Context, BackgroundImageRequest) BackgroundImage {
				return BackgroundImage{URI: backgroundURI, Original: realImage, OriginalMIME: "image/png"}
			}
		}
		p := NewWithOptions(Options{
			Now:                       func() time.Time { return fixedNow },
			Location:                  fixedNow.Location(),
			BackgroundImageWithOrigin: background,
		}).(*plugin)
		p.client.Transport = &transport{body: smokeCalendarJSON(t, count)}
		router := registerCardPlugin(t, p)
		renderer := &fakeCardRenderer{}
		sender := &cardSender{}
		event := &sdk.Event{
			SelfID: 10, MessageType: "group", GroupID: 100, UserID: 20,
			Message: []sdk.Segment{sdk.Text("#今日番剧")},
		}
		c := &sdk.Context{
			Render: renderer, Sender: sender,
			Runtime: sdk.RuntimeContext{AccountID: 10, GroupID: 100},
			Event:   event,
			Config:  mapConfigView{"use_picture": json.RawMessage("true")},
		}
		if result, err := router.handlers["anime.today"](t.Context(), c); err != nil || result != sdk.Stop {
			t.Fatalf("%s: handleToday = %v, %v", name, result, err)
		}
		requests := renderer.snapshot()
		if len(requests) != 1 {
			t.Fatalf("%s: render requests = %d, want 1", name, len(requests))
		}
		request := requests[0]
		if request.Options.Width != cardWidth || request.Options.DeviceScaleFactor != cardScale ||
			request.Options.WaitUntil != sdk.WaitDocumentStable || request.Options.WaitSelector != "#ready" ||
			!request.Options.OmitBackground || request.Options.CaptureSelector != ".card" ||
			!strings.Contains(request.HTML, `id="ready"`) {
			t.Fatalf("%s: unexpected render options %+v", name, request.Options)
		}
		if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") ||
			strings.Contains(request.HTML, "url(file:") || strings.Contains(request.HTML, "style=\"") {
			t.Fatalf("%s: HTML contains a network resource or inline style", name)
		}
		return animeRenderSmokeCase{
			Name: name,
			Request: renderclient.Request{
				HTML: request.HTML,
				Options: renderclient.RenderOptions{
					Width:             request.Options.Width,
					Height:            request.Options.Height,
					DeviceScaleFactor: request.Options.DeviceScaleFactor,
					TimeoutMS:         int(request.Options.Timeout / time.Millisecond),
					WaitUntil:         request.Options.WaitUntil,
					WaitSelector:      request.Options.WaitSelector,
					OmitBackground:    request.Options.OmitBackground,
					CaptureSelector:   request.Options.CaptureSelector,
				},
			},
		}
	}

	cases := []animeRenderSmokeCase{
		capture("hero-10", 10, heroURI),
		capture("pale-10", 10, paleURI),
		capture("nohero-10", 10, ""),
		capture("hero-18", 18, heroURI),
		capture("hero-1", 1, heroURI),
		capture("hero-0", 0, heroURI),
	}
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
	t.Logf("captured %d anime card render requests at %s", len(cases), output)
}

// TestCompressRenderedEvidenceCards validates the outbound 256 KiB cap against
// PNGs rendered by the env-gated Chromium geometry test. Set
// ANIME_CARD_RENDERED_DIR to the directory holding the rendered hero-*.png /
// pale-*.png / nohero-*.png files.
func TestCompressRenderedEvidenceCards(t *testing.T) {
	dir := os.Getenv("ANIME_CARD_RENDERED_DIR")
	if dir == "" {
		t.Skip("set ANIME_CARD_RENDERED_DIR to compress rendered anime card PNGs")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".png") {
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
		if len(decoded) > pluginkit.MaxCardBytes {
			t.Fatalf("%s: outbound %d bytes > %d", entry.Name(), len(decoded), pluginkit.MaxCardBytes)
		}
		if format != "png" && format != "jpeg" {
			t.Fatalf("%s: outbound format = %q", entry.Name(), format)
		}
		checked++
		t.Logf("%s raw=%d outbound=%d format=%s", entry.Name(), len(data), len(decoded), format)
	}
	if checked == 0 {
		t.Fatalf("no rendered PNG files found in %s", dir)
	}
}
