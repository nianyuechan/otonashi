package rconsole

import (
	"bytes"
	"context"
	"html/template"
	"image"
	"image/color"
	"image/png"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	renderclient "github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type scrimLiveCase struct {
	name      string
	template  *sdk.HTMLTemplate
	data      any
	height    int
	waitUntil string
	// scale is the device scale factor; 0 keeps the 1x default. width 0 keeps
	// the legacy 700 px scrim viewport.
	width    int
	scale    float64
	budgetMS int
}

func TestScrimBilibiliLiveRenderScenarios(t *testing.T) {
	baseURL := strings.TrimSpace(os.Getenv("JOURNAL_RENDER_BASE_URL"))
	if baseURL == "" {
		t.Skip("set JOURNAL_RENDER_BASE_URL to render the card through go-render")
	}
	parsed := newCardTemplate(t)
	cover := douyinLiveCover(t, 1280, 720)
	bright := brightStressCoverSize(t, 640, 360)

	withDesc := scrimBiliData(cover, "大小姐驾到《千问GO》！", "千问APP", "今天的舞台、灯光和一句“交给我吧”，都装进这张手账里。", true)
	withoutDesc := scrimBiliData(cover, "大小姐驾到《千问GO》！", "千问APP", "", false)
	brightLong := scrimBiliData(bright, "极亮白底也能保持清晰：信息层可读性压力测试与长标题折行", "千问APP", "", false)
	noCover := scrimBiliData("", "无封面也能保持干净的奶霜纸底排版", "千问APP", "", false)

	cases := []scrimLiveCase{
		{name: "bili-glass-16x9-desc", template: parsed, data: withDesc, height: biliCardHeight(withDesc), width: biliCardWidth, scale: 2, budgetMS: douyinGlassRenderBudgetMS},
		{name: "bili-glass-16x9-no-desc", template: parsed, data: withoutDesc, height: biliCardHeight(withoutDesc), width: biliCardWidth, scale: 2, budgetMS: douyinGlassRenderBudgetMS},
		{name: "bili-glass-bright-long", template: parsed, data: brightLong, height: biliCardHeight(brightLong), width: biliCardWidth, scale: 2, budgetMS: douyinGlassRenderBudgetMS},
		{name: "bili-glass-no-cover", template: parsed, data: noCover, height: biliCardHeight(noCover), width: biliCardWidth, scale: 2, budgetMS: douyinGlassRenderBudgetMS},
	}
	for _, testCase := range cases {
		runScrimLiveCase(t, baseURL, testCase)
	}
}

func TestScrimDouyinLiveRenderScenarios(t *testing.T) {
	baseURL := strings.TrimSpace(os.Getenv("JOURNAL_RENDER_BASE_URL"))
	if baseURL == "" {
		t.Skip("set JOURNAL_RENDER_BASE_URL to render the Douyin card through go-render")
	}
	parsed, err := sdk.ParseHTMLTemplate("rconsole.douyin", string(douyinCardHTML))
	if err != nil {
		t.Fatal(err)
	}
	wide := scrimDouyinData(t, douyinLiveCover(t, 1280, 720), 1280, 720)
	fourThree := scrimDouyinData(t, douyinLiveCover(t, 800, 600), 800, 600)
	portrait := scrimDouyinData(t, douyinPortraitCover(t), 720, 1280)
	noCover := scrimDouyinData(t, "", 0, 0)

	cases := []scrimLiveCase{
		{name: "douyin-glass-16x9", template: parsed, data: wide, height: douyinCardHeight(wide), scale: 2, budgetMS: douyinGlassRenderBudgetMS},
		{name: "douyin-glass-4x3", template: parsed, data: fourThree, height: douyinCardHeight(fourThree), scale: 2, budgetMS: douyinGlassRenderBudgetMS},
		{name: "douyin-glass-9x16", template: parsed, data: portrait, height: douyinCardHeight(portrait), scale: 2, budgetMS: douyinGlassRenderBudgetMS},
		{name: "douyin-glass-no-cover", template: parsed, data: noCover, height: douyinCardHeight(noCover), scale: 2, budgetMS: douyinGlassRenderBudgetMS},
	}
	for _, testCase := range cases {
		runScrimLiveCase(t, baseURL, testCase)
	}
}

func runScrimLiveCase(t *testing.T, baseURL string, testCase scrimLiveCase) {
	t.Helper()
	html, err := testCase.template.Render(testCase.data)
	if err != nil {
		t.Fatal(err)
	}
	client, err := renderclient.NewClient(renderclient.Options{URL: baseURL, Timeout: 30 * time.Second, MaxRetries: 0})
	if err != nil {
		t.Fatal(err)
	}
	waitUntil := testCase.waitUntil
	if waitUntil == "" {
		waitUntil = sdk.WaitDocumentStable
	}
	scale := testCase.scale
	if scale <= 0 {
		scale = 1
	}
	budget := testCase.budgetMS
	if budget <= 0 {
		budget = 200
	}
	width := testCase.width
	if width <= 0 {
		width = 700
	}
	request := renderclient.Request{
		HTML: html,
		Options: renderclient.RenderOptions{
			Width: width, Height: testCase.height, DeviceScaleFactor: scale,
			WaitUntil: waitUntil, WaitSelector: "#ready",
		},
	}
	for warmIndex := 0; warmIndex < 2; warmIndex++ {
		if _, err := client.Render(context.Background(), request); err != nil {
			t.Fatalf("%s warm render %d: %v", testCase.name, warmIndex, err)
		}
	}
	samples := make([]int, 0, 3)
	var rendered renderclient.Image
	for sampleIndex := 0; sampleIndex < 3; sampleIndex++ {
		start := time.Now()
		var renderErr error
		rendered, renderErr = client.Render(context.Background(), request)
		if renderErr != nil {
			t.Fatal(renderErr)
		}
		samples = append(samples, int(time.Since(start).Milliseconds()))
	}
	sort.Ints(samples)
	median := samples[len(samples)/2]
	wantWidth := int(float64(width) * scale)
	wantHeight := int(float64(testCase.height) * scale)
	if rendered.Width != wantWidth || rendered.Height != wantHeight {
		t.Fatalf("%s size = %dx%d, want %dx%d", testCase.name, rendered.Width, rendered.Height, wantWidth, wantHeight)
	}
	rawBytes, outBytes, format := writeLiveCard(t, testCase.name, rendered.Data)
	t.Logf("%s: samples_ms=%v median_ms=%d width=%d height=%d raw_bytes=%d outbound_bytes=%d format=%s",
		testCase.name, samples, median, rendered.Width, rendered.Height, rawBytes, outBytes, format)
	if outBytes > pluginkit.MaxCardBytes {
		t.Fatalf("%s outbound = %d bytes, limit %d", testCase.name, outBytes, pluginkit.MaxCardBytes)
	}
	if !raceInstrumented && median >= budget {
		t.Errorf("%s median = %dms, want < %dms", testCase.name, median, budget)
	}
}

func scrimBiliData(cover, title, owner, desc string, online bool) cardData {
	meta := videoMeta{
		BVID: "BV1A5yzzVEs7", Title: title, Owner: owner, Desc: desc, Duration: 189,
		PubDate: time.Date(2026, 11, 25, 12, 0, 0, 0, time.Local).Unix(), Page: 1,
		Stats: videoStat{View: 514_000, Like: 30_000, Coin: 11_000, Favorite: 6_959, Share: 7_995, Reply: 3_425},
	}
	if online {
		meta.Online = &onlineViewers{Total: 295, Count: 0}
	}
	data := buildCardData(meta)
	if cover != "" {
		data.Cover = template.URL(cover)
		data.HasCover = true
		data.CoverHeight = glassCoverBandHeight(1280, 720)
	}
	return data
}

func scrimDouyinData(t *testing.T, cover string, coverW, coverH int) douyinCardData {
	t.Helper()
	meta := douyinMeta{
		AwemeID: "7388149561765760266", MediaType: "video",
		Title:  "为什么飞机跑道灯一碰就碎？ #冷知识 #工程科普 #飞机 #航空安全 #机械设计",
		Author: "@奇趣科学", DurationSec: 21, PublishTime: "2026.11.03",
		MusicTitle: "原声 - 奇趣科学",
		Stats:      douyinStats{Likes: 9_341, Comments: 271, Favorites: 2_206, Shares: 277},
	}
	data := buildDouyinCardData(meta)
	if cover != "" {
		data.Cover = template.URL(cover)
		data.HasCover = true
		data.CoverHeight = glassCoverBandHeight(coverW, coverH)
	}
	return data
}

func brightStressCoverSize(t *testing.T, width, height int) string {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	scaleY := func(value int) int { return value * height / 720 }
	scaleX := func(value int) int { return value * width / 1280 }
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			var pixel color.RGBA
			switch {
			case y < scaleY(340):
				pixel = color.RGBA{R: uint8(110 + x*70/width), G: uint8(120 + x*40/width), B: 235, A: 255}
			case y > scaleY(430):
				pixel = color.RGBA{R: 252, G: 253, B: 255, A: 255}
			default:
				shade := uint8(180 + (y-scaleY(340))*60/(scaleY(430)-scaleY(340)))
				pixel = color.RGBA{R: shade, G: shade + 8, B: 250, A: 255}
			}
			picture.SetRGBA(x, y, pixel)
		}
	}
	for _, rect := range []image.Rectangle{
		image.Rect(scaleX(90), scaleY(470), scaleX(990), scaleY(502)),
		image.Rect(scaleX(90), scaleY(540), scaleX(760), scaleY(570)),
		image.Rect(scaleX(90), scaleY(608), scaleX(560), scaleY(636)),
		image.Rect(scaleX(1040), scaleY(120), scaleX(1180), scaleY(260)),
	} {
		drawDarkRect(picture, rect)
	}
	var source bytes.Buffer
	if err := png.Encode(&source, picture); err != nil {
		t.Fatal(err)
	}
	uri, err := pluginkit.ImageDataURI(source.Bytes(), width)
	if err != nil {
		t.Fatal(err)
	}
	return uri
}

func drawDarkRect(picture *image.RGBA, rect image.Rectangle) {
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			picture.SetRGBA(x, y, color.RGBA{R: 35, G: 45, B: 60, A: 255})
		}
	}
}
