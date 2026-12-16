package rconsole

import (
	"bytes"
	"context"
	"encoding/base64"
	"html/template"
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
)

// TestRConsoleCardLiveRender is opt-in: it posts the real 760 px card to the
// locally running go-render service and writes both the raw screenshot and the
// compressed outbound payload for visual review. The normal suite stays
// browser-free.
func TestRConsoleCardLiveRender(t *testing.T) {
	baseURL := strings.TrimSpace(os.Getenv("JOURNAL_RENDER_BASE_URL"))
	if baseURL == "" {
		t.Skip("set JOURNAL_RENDER_BASE_URL to render the card through go-render")
	}
	cover := liveCover(t)
	meta := videoMeta{
		BVID: "BV1ftaJ6qE7X", Title: "把今天的风，装进一只透明的玻璃瓶里", Owner: "夜航手账",
		Desc: "一段关于城市夜色、晚风与回家路的记录。", Duration: 754,
		PubDate: time.Date(2026, 11, 20, 18, 30, 0, 0, time.Local).Unix(), Page: 1,
		Stats:  videoStat{View: 128_000, Like: 9_870, Danmaku: 1_260, Coin: 742, Favorite: 2_310, Share: 88, Reply: 36},
		Online: &onlineViewers{Total: 73, Count: 29},
	}
	data := buildCardData(meta)
	data.Cover = template.URL(cover)
	data.HasCover = true
	data.CoverHeight = glassCoverBandHeight(640, 360)
	height := biliCardHeight(data)

	template, err := newCardTemplate(t).Render(data)
	if err != nil {
		t.Fatal(err)
	}
	client, err := renderclient.NewClient(renderclient.Options{URL: baseURL, Timeout: 30 * time.Second, MaxRetries: 0})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	image, err := client.Render(context.Background(), renderclient.Request{
		HTML: template,
		Options: renderclient.RenderOptions{
			Width: 760, Height: height, DeviceScaleFactor: 2,
			WaitUntil: "document_stable", WaitSelector: "#ready",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	renderMS := time.Since(start).Milliseconds()
	if image.Width != 1520 || image.Height != 2*height {
		t.Fatalf("render size = %dx%d, want 1520x%d", image.Width, image.Height, 2*height)
	}
	rawBytes, outBytes, format := writeLiveCard(t, "rconsole", image.Data)
	t.Logf("rconsole live render: render_ms=%d width=%d height=%d raw_bytes=%d outbound_bytes=%d format=%s",
		renderMS, image.Width, image.Height, rawBytes, outBytes, format)
}

// TestRConsoleRealBilibiliCoverLiveRender is opt-in and exercises the exact
// production metadata, cover download and go-render chain for a real video.
// It proves the cover bytes are fetched from hdslb.com and embedded as a JPEG
// data URI instead of falling back to the BILIBILI gradient.
func TestRConsoleRealBilibiliCoverLiveRender(t *testing.T) {
	baseURL := strings.TrimSpace(os.Getenv("JOURNAL_RENDER_BASE_URL"))
	if baseURL == "" {
		t.Skip("set JOURNAL_RENDER_BASE_URL to render the card through go-render")
	}
	bili, err := newBiliClient(pluginkit.HTTPClient(), "https://api.bilibili.com", time.Now)
	if err != nil {
		t.Fatal(err)
	}
	metadataCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	meta, err := bili.metadata(metadataCtx, 0, videoRef{ID: "BV1ftaJ6qE7X"})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Cover == "" || !strings.HasPrefix(meta.Cover, "https://") {
		t.Fatalf("real Bilibili cover was not normalized to https: %q", meta.Cover)
	}
	onlineCtx, onlineCancel := context.WithTimeout(context.Background(), 3*time.Second)
	viewers, onlineErr := bili.onlineTotal(onlineCtx, meta.BVID, meta.CID)
	onlineCancel()
	if onlineErr == nil {
		meta.Online = &viewers
	} else {
		t.Logf("real Bilibili online count skipped: %v", onlineErr)
	}
	coverStart := time.Now()
	coverCtx, coverCancel := context.WithTimeout(context.Background(), 10*time.Second)
	cover, err := pluginkit.CoverDataURI(coverCtx, pluginkit.HTTPClient(), meta.Cover, pluginkit.DefaultCoverMaxWidth)
	coverCancel()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cover, "data:image/jpeg;base64,") {
		t.Fatalf("real cover is not a JPEG data URI: %q", cover[:min(len(cover), 32)])
	}
	coverMS := time.Since(coverStart).Milliseconds()
	data := buildCardData(meta)
	data.Cover = template.URL(cover)
	data.HasCover = true
	if width, height, ok := dataURICoverSize(cover); ok {
		data.CoverHeight = glassCoverBandHeight(width, height)
	} else {
		data.CoverHeight = int(glassCoverBandDefault)
	}
	height := biliCardHeight(data)
	html, err := newCardTemplate(t).Render(data)
	if err != nil {
		t.Fatal(err)
	}
	client, err := renderclient.NewClient(renderclient.Options{URL: baseURL, Timeout: 30 * time.Second, MaxRetries: 0})
	if err != nil {
		t.Fatal(err)
	}
	renderStart := time.Now()
	image, err := client.Render(context.Background(), renderclient.Request{
		HTML: html,
		Options: renderclient.RenderOptions{
			Width: 760, Height: height, DeviceScaleFactor: 2,
			WaitUntil: "document_stable", WaitSelector: "#ready",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	renderMS := time.Since(renderStart).Milliseconds()
	rawBytes, outBytes, format := writeLiveCard(t, "rconsole-real-cover", image.Data)
	t.Logf("rconsole real cover render: cover_ms=%d render_ms=%d width=%d height=%d raw_bytes=%d outbound_bytes=%d format=%s",
		coverMS, renderMS, image.Width, image.Height, rawBytes, outBytes, format)
}

func liveCover(t *testing.T) string {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 640, 360))
	for y := 0; y < 360; y++ {
		for x := 0; x < 640; x++ {
			picture.SetRGBA(x, y, color.RGBA{
				R: uint8(40 + x*120/640),
				G: uint8(88 + y*80/360),
				B: uint8(145 + x*80/640),
				A: 255,
			})
		}
	}
	var source bytes.Buffer
	if err := png.Encode(&source, picture); err != nil {
		t.Fatal(err)
	}
	uri, err := pluginkit.ImageDataURI(source.Bytes(), 640)
	if err != nil {
		t.Fatal(err)
	}
	return uri
}

func writeLiveCard(t *testing.T, name string, raw []byte) (int, int, string) {
	t.Helper()
	outDir := strings.TrimSpace(os.Getenv("JOURNAL_RENDER_OUT_DIR"))
	if outDir == "" {
		outDir = filepath.Join(os.TempDir(), "otonashi-card-render-check")
	}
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
	return len(raw), len(encoded), format
}
