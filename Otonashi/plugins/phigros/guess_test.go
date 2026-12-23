package phigros

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	htmlstd "html"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func gradientTestImage(width, height int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: uint8((x + y) % 256), A: 255})
		}
	}
	return img
}

func encodeTestPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func encodeTestJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func decodeTestPNG(t *testing.T, raw []byte) (image.Image, string) {
	t.Helper()
	img, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode png bytes: %v", err)
	}
	return img, format
}

func setupGuessCoverWorkspace(t *testing.T, names ...string) []byte {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "data", "phigros", "ill")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data := encodeTestPNG(t, gradientTestImage(160, 90))
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name+".png"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	return data
}

func writeInfoListForConfig(t *testing.T, cfg staticConfig, content string) {
	t.Helper()
	var dir string
	if err := json.Unmarshal(cfg["local_data_dir"], &dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "infolist.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCropGuessArtworkStdlib(t *testing.T) {
	pngBytes := encodeTestPNG(t, gradientTestImage(1000, 500))

	// randIntn always 0 -> height 45% of 500 = 225, width 4:3 = 300, at (0,0).
	cropped, err := cropGuessArtwork(pngBytes, func(int) int { return 0 })
	if err != nil {
		t.Fatalf("crop png: %v", err)
	}
	img, format := decodeTestPNG(t, cropped)
	if format != "png" {
		t.Fatalf("cropped format = %q, want png", format)
	}
	bounds := img.Bounds()
	if bounds.Dx() != 300 || bounds.Dy() != 225 {
		t.Fatalf("4:3 crop size = %dx%d, want 300x225", bounds.Dx(), bounds.Dy())
	}
	r, g, b, _ := img.At(bounds.Min.X+10, bounds.Min.Y+20).RGBA()
	if uint8(r>>8) != 10 || uint8(g>>8) != 20 || uint8(b>>8) != 30 {
		t.Fatalf("cropped pixel = %d/%d/%d, want 10/20/30", uint8(r>>8), uint8(g>>8), uint8(b>>8))
	}

	// Height 55% (pct selector 10) with deterministic offset x=123, y=45:
	// height 275, width 4:3 -> 366, pixel (0,0) = original (123, 45).
	sequence := []int{10, 123, 45}
	index := 0
	seqRand := func(n int) int {
		value := sequence[index]
		index++
		if value >= n {
			value %= n
		}
		return value
	}
	cropped55, err := cropGuessArtwork(pngBytes, seqRand)
	if err != nil {
		t.Fatalf("crop 55%%: %v", err)
	}
	img55, _ := decodeTestPNG(t, cropped55)
	bounds55 := img55.Bounds()
	if bounds55.Dx() != 366 || bounds55.Dy() != 275 {
		t.Fatalf("55%% crop size = %dx%d, want 366x275", bounds55.Dx(), bounds55.Dy())
	}
	r2, g2, b2, _ := img55.At(bounds55.Min.X, bounds55.Min.Y).RGBA()
	if uint8(r2>>8) != 123 || uint8(g2>>8) != 45 || uint8(b2>>8) != 168 {
		t.Fatalf("offset pixel = %d/%d/%d, want 123/45/168", uint8(r2>>8), uint8(g2>>8), uint8(b2>>8))
	}

	// Width is clamped by narrow images: on 200x400, 45% height (180) would
	// give width 240 > 200, so the crop becomes 200x150 (4:3).
	narrowBytes := encodeTestPNG(t, gradientTestImage(200, 400))
	narrow, err := cropGuessArtwork(narrowBytes, func(int) int { return 0 })
	if err != nil {
		t.Fatalf("crop narrow: %v", err)
	}
	imgNarrow, _ := decodeTestPNG(t, narrow)
	if b := imgNarrow.Bounds(); b.Dx() != 200 || b.Dy() != 150 {
		t.Fatalf("clamped crop size = %dx%d, want 200x150", b.Dx(), b.Dy())
	}

	// JPEG input decodes through the standard library and re-encodes as PNG.
	jpegBytes := encodeTestJPEG(t, gradientTestImage(400, 200))
	croppedJ, err := cropGuessArtwork(jpegBytes, func(int) int { return 0 })
	if err != nil {
		t.Fatalf("crop jpeg: %v", err)
	}
	imgJ, formatJ := decodeTestPNG(t, croppedJ)
	if formatJ != "png" {
		t.Fatalf("jpeg crop format = %q, want png", formatJ)
	}
	if b := imgJ.Bounds(); b.Dx() != 120 || b.Dy() != 90 {
		t.Fatalf("jpeg crop size = %dx%d, want 120x90", b.Dx(), b.Dy())
	}

	if _, err := cropGuessArtwork([]byte("definitely not an image"), func(int) int { return 0 }); err == nil {
		t.Fatal("expected invalid image bytes to fail")
	}
}

func TestGuessCardTemplateContract(t *testing.T) {
	raw := guessCardHTMLRaw
	assertGlassCardTemplateContract(t, "guess_card.html", raw)
	for _, required := range []string{
		"overflow: hidden;",
		"{{if .IsPrompt}}",
		"{{else}}",
		".prompt-mode .poster-frame { width: 540px; height: 405px; padding: 0; overflow: hidden; }",
		".reveal-mode .poster-frame { width: 760px; height: 428px; padding: 0; overflow: hidden; }",
		".full-art { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; display: block; }",
		`<img class="full-art" src="{{.ArtworkURI}}" alt="{{.Alt}}" />`,
		"prompt-top",
		"ttl-pill",
		"prompt-footer",
		`class="footer prompt-footer" id="ready"`,
		"background: rgba(10, 14, 34, .62);",
		"border-top: 1px solid rgba(226, 232, 255, .16);",
		"padding: 10px 14px;",
		"background: rgba(14, 20, 48, .48);",
		`{{if .HasArtwork}}<img class="full-art" src="{{.ArtworkURI}}" alt="{{.Alt}}" />{{end}}`,
		`class="backdrop"`,
		`class="container"`,
		`class="vignette"`,
		`class="reveal-bar"`,
		"{{if .Stats}}",
		"PHIGROS · GUESS",
		`class="footer" id="ready"`,
		".footer span { transform: none; }",
		"{{.BackgroundCSS}}",
	} {
		if !strings.Contains(raw, required) {
			t.Fatalf("guess_card.html missing %q", required)
		}
	}
	for _, banned := range []string{
		"<script", "<link", "http://", "https://", "ZgotmplZ", "oto-card",
		"object-fit: contain", "slice-stage", "prompt-bar", "blur(22px)", "scale(1.08)",
		"rgba(14, 18, 42, .56)", "background: rgba(14, 20, 48, .35);",
	} {
		if strings.Contains(raw, banned) {
			t.Fatalf("guess_card.html contains forbidden %q", banned)
		}
	}
}

func TestGuessArtworkFlow(t *testing.T) {
	coverBytes := setupGuessCoverWorkspace(t, "t.alpha")
	cfg := newSaveTestCatalogConfig(t)
	writeInfoListForConfig(t, cfg, `{"t.alpha":{"bpm":"168","chapter":"第 1 章"}}`)

	renderer := newFakeRenderer(t)
	instance := NewWithOptions(Options{
		Renderer: renderer,
		Now:      func() time.Time { return fixedSaveNow },
		RandIntn: func(int) int { return 0 },
	}).(*plugin)
	sender := &fakeSender{}
	sendText := func(text string) string {
		t.Helper()
		sender.reset()
		if res, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, text)); err != nil || res != sdk.Stop {
			t.Fatalf("%q res=%v err=%v", text, res, err)
		}
		texts := sender.texts()
		if len(texts) != 1 {
			t.Fatalf("%q texts=%v", text, texts)
		}
		return texts[0]
	}

	// Start: full-bleed 540x405 prompt card (the slice fills the whole canvas).
	// Only t.alpha has local artwork, so the answer is deterministic.
	if res, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi猜曲绘")); err != nil || res != sdk.Stop {
		t.Fatalf("guess start res=%v err=%v", res, err)
	}
	if renderer.callCount() != 1 || sender.imageCount() != 1 || len(sender.texts()) != 0 {
		t.Fatalf("guess start calls=%d images=%d texts=%v", renderer.callCount(), sender.imageCount(), sender.texts())
	}
	startReq := renderer.lastRequest()
	if startReq.Options.Width != 760 || startReq.Options.Height != guessPromptViewportHeight || startReq.Options.CaptureSelector != ".poster-frame" ||
		startReq.Options.WaitSelector != "#ready" || !startReq.Options.OmitBackground || startReq.Options.DeviceScaleFactor != 2 {
		t.Fatalf("prompt render options = %+v, want height %d", startReq.Options, guessPromptViewportHeight)
	}
	html := startReq.HTML
	for _, banned := range []string{"{{.PosterCSS}}", "{{.BackgroundCSS}}", "http://", "https://", "<link", "<script", "ZgotmplZ", "oto-card",
		"Alpha Track", "t.alpha", "CompA", "IllA", `<body class="reveal-mode">`, `class="container"`, `class="backdrop"`, `class="vignette"`,
		`class="reveal-bar"`, "猜猜这是哪首", "object-fit: contain"} {
		if strings.Contains(html, banned) {
			t.Fatalf("prompt card contains forbidden/leaked %q", banned)
		}
	}
	for _, want := range []string{
		`<body class="prompt-mode">`,
		"PHIGROS",
		"猜曲绘",
		"5 分钟有效",
		`<div class="prompt-top">`,
		`class="footer prompt-footer" id="ready"`,
		"#phi猜 曲名 · #phi提示 · #phi放弃",
		"OTONASHI · 音无",
		"object-fit: cover;",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("prompt card missing %q", want)
		}
	}
	// The full-bleed slice image: 4:3 crop of the 160x90 artwork with
	// RandIntn=0 -> pct 45, 53x40 at (0,0).
	artIndex := strings.Index(html, `<img class="full-art" src="data:image/png;base64,`)
	if artIndex < 0 {
		t.Fatal("prompt card missing full-art slice image")
	}
	uriRest := html[artIndex+len(`<img class="full-art" src="`):]
	sliceURI := htmlstd.UnescapeString(uriRest[:strings.Index(uriRest, `"`)])
	rawSlice, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(sliceURI, "data:image/png;base64,"))
	if err != nil {
		t.Fatalf("decode slice data URI: %v", err)
	}
	if bytes.Contains(rawSlice, []byte("Alpha")) || bytes.Contains(rawSlice, []byte("CompA")) {
		t.Fatal("slice PNG bytes leaked answer strings")
	}
	cropImg, cropFormat := decodeTestPNG(t, rawSlice)
	if cropFormat != "png" {
		t.Fatalf("crop format = %q", cropFormat)
	}
	if b := cropImg.Bounds(); b.Dx() != 53 || b.Dy() != 40 {
		t.Fatalf("crop size = %dx%d, want 53x40 (4:3, 45%% of 160x90)", b.Dx(), b.Dy())
	}
	cr, cg, cb, _ := cropImg.At(cropImg.Bounds().Min.X+10, cropImg.Bounds().Min.Y+20).RGBA()
	if uint8(cr>>8) != 10 || uint8(cg>>8) != 20 || uint8(cb>>8) != 30 {
		t.Fatalf("crop pixel = %d/%d/%d, want 10/20/30", uint8(cr>>8), uint8(cg>>8), uint8(cb>>8))
	}
	if instance.guess.activeCount() != 1 {
		t.Fatalf("active sessions = %d, want 1", instance.guess.activeCount())
	}

	// Duplicate starts are rejected without rendering or sending another image.
	if dup := sendText("#phi猜曲绘"); !strings.Contains(dup, "已有进行中的猜曲绘对局") {
		t.Fatalf("duplicate start reply = %q", dup)
	}
	if sender.imageCount() != 0 || renderer.callCount() != 1 {
		t.Fatalf("duplicate start should be text-only: images=%d calls=%d", sender.imageCount(), renderer.callCount())
	}

	// Three progressive hints, then exhaustion.
	if hint := sendText("#phi提示"); !strings.Contains(hint, "线索 1/3") || !strings.Contains(hint, "第 1 章") {
		t.Fatalf("hint 1 = %q", hint)
	}
	if hint := sendText("#phi提示"); !strings.Contains(hint, "线索 2/3") || !strings.Contains(hint, "CompA") || !strings.Contains(hint, "IllA") {
		t.Fatalf("hint 2 = %q", hint)
	}
	if hint := sendText("#phi提示"); !strings.Contains(hint, "线索 3/3") || !strings.Contains(hint, "168") || !strings.Contains(hint, "16.0") {
		t.Fatalf("hint 3 = %q", hint)
	}
	if hint := sendText("#phi提示"); !strings.Contains(hint, "没有更多提示了") {
		t.Fatalf("hint 4 = %q", hint)
	}

	// Wrong guesses keep the round alive and count up.
	if wrong := sendText("#phi猜 Beta Track"); !strings.Contains(wrong, "未猜中（已猜 1 次）") {
		t.Fatalf("wrong 1 = %q", wrong)
	}
	if wrong := sendText("#phi答 不存在的曲目"); !strings.Contains(wrong, "未猜中（已猜 2 次）") {
		t.Fatalf("wrong 2 = %q", wrong)
	}
	if instance.guess.activeCount() != 1 {
		t.Fatal("wrong guesses must keep the session alive")
	}

	// Correct guess by ID ends the round and sends the full-artwork card.
	sender.reset()
	if res, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi猜 t.alpha")); err != nil || res != sdk.Stop {
		t.Fatalf("correct res=%v err=%v", res, err)
	}
	if renderer.callCount() != 2 || sender.imageCount() != 1 {
		t.Fatalf("result render calls=%d images=%d", renderer.callCount(), sender.imageCount())
	}
	resultHTML := renderer.lastRequest().HTML
	for _, want := range []string{
		"Alpha Track",
		"猜中了",
		"共猜 3 次",
		"CompA",
		"IllA",
		"PHIGROS · GUESS",
		"object-fit: cover;",
		"data:image/png;base64," + base64.StdEncoding.EncodeToString(coverBytes),
	} {
		if !strings.Contains(resultHTML, want) {
			t.Fatalf("result card missing %q", want)
		}
	}
	if strings.Contains(resultHTML, "object-fit: contain") {
		t.Fatal("result card must use object-fit: cover to avoid black bars")
	}
	if !strings.Contains(resultHTML, `<body class="reveal-mode">`) || !strings.Contains(resultHTML, `<img class="full-art" src="data:image/png;base64,`) ||
		!strings.Contains(resultHTML, `class="reveal-bar"`) || !strings.Contains(resultHTML, `class="vignette"`) {
		t.Fatal("reveal card must use the 760x428 full-bleed reveal layout")
	}
	if strings.Contains(resultHTML, `<body class="prompt-mode">`) || strings.Contains(resultHTML, `class="prompt-footer"`) {
		t.Fatal("reveal card must not use the prompt layout")
	}
	if instance.guess.activeCount() != 0 {
		t.Fatal("correct guess must end the session")
	}

	// No active round afterwards; whitespace/case-normalized answers match.
	if msg := sendText("#phi猜 Alpha Track"); !strings.Contains(msg, "没有进行中的对局") {
		t.Fatalf("post-solve reply = %q", msg)
	}
	if res, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi猜曲绘")); err != nil || res != sdk.Stop {
		t.Fatalf("restart res=%v err=%v", res, err)
	}
	sender.reset()
	if res, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi答   alpha   TRACK  ")); err != nil || res != sdk.Stop {
		t.Fatalf("normalized answer res=%v err=%v", res, err)
	}
	if !strings.Contains(renderer.lastRequest().HTML, "猜中了") || instance.guess.activeCount() != 0 {
		t.Fatal("normalized answer should solve the round")
	}
}

func TestGuessArtworkGiveUpAndExpiry(t *testing.T) {
	setupGuessCoverWorkspace(t, "t.alpha")
	cfg := newSaveTestCatalogConfig(t)
	renderer := newFakeRenderer(t)
	now := fixedSaveNow
	instance := NewWithOptions(Options{
		Renderer: renderer,
		Now:      func() time.Time { return now },
		RandIntn: func(int) int { return 0 },
	}).(*plugin)
	sender := &fakeSender{}

	// Start then give up. The start renders the compact prompt card.
	if _, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi猜曲绘")); err != nil {
		t.Fatal(err)
	}
	if renderer.callCount() != 1 || sender.imageCount() != 1 {
		t.Fatalf("start should render the compact prompt card: calls=%d images=%d", renderer.callCount(), sender.imageCount())
	}
	if !strings.Contains(renderer.lastRequest().HTML, `<body class="prompt-mode">`) {
		t.Fatal("start should render the compact prompt layout")
	}
	sender.reset()
	if res, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi放弃")); err != nil || res != sdk.Stop {
		t.Fatalf("giveup res=%v err=%v", res, err)
	}
	if sender.imageCount() != 1 || instance.guess.activeCount() != 0 {
		t.Fatalf("giveup images=%d active=%d", sender.imageCount(), instance.guess.activeCount())
	}
	if renderer.callCount() != 2 {
		t.Fatalf("giveup render calls = %d, want 2", renderer.callCount())
	}
	giveUpHTML := renderer.lastRequest().HTML
	for _, want := range []string{"Alpha Track", "答案揭晓", "已揭晓答案", "CompA", "object-fit: cover;"} {
		if !strings.Contains(giveUpHTML, want) {
			t.Fatalf("give-up card missing %q", want)
		}
	}
	if strings.Contains(giveUpHTML, "object-fit: contain") {
		t.Fatal("give-up card must use object-fit: cover to avoid black bars")
	}
	if !strings.Contains(giveUpHTML, `<body class="reveal-mode">`) || !strings.Contains(giveUpHTML, `<img class="full-art" src="data:image/png;base64,`) ||
		!strings.Contains(giveUpHTML, `class="reveal-bar"`) || !strings.Contains(giveUpHTML, `class="vignette"`) {
		t.Fatal("give-up card must use the 760x428 full-bleed reveal layout")
	}
	if strings.Contains(giveUpHTML, `<body class="prompt-mode">`) || strings.Contains(giveUpHTML, `class="prompt-footer"`) {
		t.Fatal("give-up card must not use the prompt layout")
	}

	// 答案 / 结束 aliases.
	for _, alias := range []string{"#phi答案", "#phi结束"} {
		if _, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi猜曲绘")); err != nil {
			t.Fatal(err)
		}
		sender.reset()
		if _, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, alias)); err != nil {
			t.Fatal(err)
		}
		if sender.imageCount() != 1 || !strings.Contains(renderer.lastRequest().HTML, "Alpha Track") || instance.guess.activeCount() != 0 {
			t.Fatalf("%s did not reveal the answer", alias)
		}
	}

	// TTL: after 5 minutes every session command reports no active round and a
	// new round can start.
	if _, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi猜曲绘")); err != nil {
		t.Fatal(err)
	}
	if instance.guess.activeCount() != 1 {
		t.Fatal("session should be active")
	}
	now = now.Add(guessSessionTTL + time.Second)
	sender.reset()
	if _, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi猜 Alpha Track")); err != nil {
		t.Fatal(err)
	}
	if texts := sender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "没有进行中的对局") {
		t.Fatalf("expired guess reply = %v", sender.texts())
	}
	if instance.guess.activeCount() != 0 {
		t.Fatal("expired session must be purged")
	}
	sender.reset()
	if _, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi猜曲绘")); err != nil {
		t.Fatal(err)
	}
	if sender.imageCount() != 1 || instance.guess.activeCount() != 1 {
		t.Fatal("expired session must not block a new round")
	}
}

func TestGuessStartDegradesWithoutCoverAndRunsWithoutRenderer(t *testing.T) {
	cfg := newSaveTestCatalogConfig(t)

	// No local artwork anywhere -> clear degradation hint, nothing rendered.
	t.Chdir(t.TempDir())
	renderer := newFakeRenderer(t)
	instance := NewWithOptions(Options{Renderer: renderer, RandIntn: func(int) int { return 0 }}).(*plugin)
	sender := &fakeSender{}
	if res, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi猜曲绘")); err != nil || res != sdk.Stop {
		t.Fatalf("no-cover res=%v err=%v", res, err)
	}
	if texts := sender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "没有可用曲绘") {
		t.Fatalf("no-cover reply = %v", sender.texts())
	}
	if renderer.callCount() != 0 || instance.guess.activeCount() != 0 {
		t.Fatalf("no-cover should not render or start: calls=%d active=%d", renderer.callCount(), instance.guess.activeCount())
	}

	// Covers exist but there is no renderer: the round still starts with the
	// raw slice image + caption, and the reveal degrades to plain text.
	setupGuessCoverWorkspace(t, "t.alpha")
	noRenderer := NewWithOptions(Options{RandIntn: func(int) int { return 0 }}).(*plugin)
	sender.reset()
	if res, err := noRenderer.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi猜曲绘")); err != nil || res != sdk.Stop {
		t.Fatalf("no-renderer start res=%v err=%v", res, err)
	}
	if sender.imageCount() != 1 {
		t.Fatalf("no-renderer start images = %d, want 1", sender.imageCount())
	}
	if texts := sender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "Phigros 猜曲绘") {
		t.Fatalf("no-renderer start caption = %v", sender.texts())
	}
	if noRenderer.guess.activeCount() != 1 {
		t.Fatal("no-renderer start should create a session")
	}

	sender.reset()
	if res, err := noRenderer.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi猜 t.alpha")); err != nil || res != sdk.Stop {
		t.Fatalf("no-renderer reveal res=%v err=%v", res, err)
	}
	if sender.imageCount() != 0 || len(sender.texts()) != 1 {
		t.Fatalf("no-renderer reveal should be plain text: images=%d texts=%v", sender.imageCount(), sender.texts())
	}
	reveal := sender.texts()[0]
	for _, want := range []string{"Phigros 猜曲绘结算", "Alpha Track", "CompA", "共猜 1 次"} {
		if !strings.Contains(reveal, want) {
			t.Fatalf("no-renderer reveal missing %q: %q", want, reveal)
		}
	}
	if noRenderer.guess.activeCount() != 0 {
		t.Fatal("reveal must end the session")
	}

	// A failing renderer also degrades to the raw slice + caption.
	failRenderer := newFakeRenderer(t)
	failRenderer.err = errors.New("render boom")
	failInstance := NewWithOptions(Options{Renderer: failRenderer, RandIntn: func(int) int { return 0 }}).(*plugin)
	sender.reset()
	if res, err := failInstance.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi猜曲绘")); err != nil || res != sdk.Stop {
		t.Fatalf("render-fail start res=%v err=%v", res, err)
	}
	if failRenderer.callCount() != 1 || sender.imageCount() != 1 || len(sender.texts()) != 1 || !strings.Contains(sender.texts()[0], "Phigros 猜曲绘") {
		t.Fatalf("render-fail fallback calls=%d images=%d texts=%v", failRenderer.callCount(), sender.imageCount(), sender.texts())
	}
	if failInstance.guess.activeCount() != 1 {
		t.Fatal("render-fail start should still create a session")
	}
}

func TestStripGuessWrappers(t *testing.T) {
	cases := map[string]string{
		"Alpha Track":       "Alpha Track",
		"  <Alpha Track>  ": "Alpha Track",
		"《Alpha Track》":     "Alpha Track",
		"「Alpha Track」":     "Alpha Track",
		"【Alpha Track】":     "Alpha Track",
		"<《Alpha Track》>":   "Alpha Track",
		"< >":               "< >",
		"Alpha <Track>":     "Alpha <Track>",
	}
	for input, want := range cases {
		if got := stripGuessWrappers(input); got != want {
			t.Fatalf("stripGuessWrappers(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestGuessCommandToleranceAndPrecedence(t *testing.T) {
	setupGuessCoverWorkspace(t, "t.alpha")
	cfg := newSaveTestCatalogConfig(t)
	renderer := newFakeRenderer(t)
	instance := NewWithOptions(Options{
		Renderer: renderer,
		Now:      func() time.Time { return fixedSaveNow },
		RandIntn: func(int) int { return 0 },
	}).(*plugin)
	sender := &fakeSender{}
	send := func(text string) {
		t.Helper()
		sender.reset()
		if res, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, text)); err != nil || res != sdk.Stop {
			t.Fatalf("%q res=%v err=%v", text, res, err)
		}
	}
	scopeKey := guessScopeKey(newTestContext(sender, nil, cfg, "x"))

	// #phi猜曲绘 always starts the game (guess rule is checked before the
	// answer rule, so it is never swallowed as a guess for "曲绘").
	send("#phi猜曲绘")
	if sender.imageCount() != 1 || renderer.callCount() != 1 || instance.guess.activeCount() != 1 {
		t.Fatalf("start precedence broken: images=%d calls=%d active=%d", sender.imageCount(), renderer.callCount(), instance.guess.activeCount())
	}
	if snap := instance.guess.peek(scopeKey); snap == nil || snap.kind != guessKindArtwork {
		t.Fatalf("session kind = %+v, want artwork", snap)
	}

	// Answer without whitespace after 猜: #phi猜Alpha Track.
	send("#phi猜Alpha Track")
	if !strings.Contains(renderer.lastRequest().HTML, "猜中了") || instance.guess.activeCount() != 0 {
		t.Fatal("#phi猜Alpha Track should solve the round")
	}

	// Angle-bracket wrapped answer copied from prompts: #phi猜<Alpha Track>.
	send("#phi猜曲绘")
	sender.reset()
	send("#phi猜<Alpha Track>")
	if sender.imageCount() != 1 || !strings.Contains(renderer.lastRequest().HTML, "猜中了") {
		t.Fatal("#phi猜<Alpha Track> should strip wrappers and solve the round")
	}

	// Other wrapper pairs on #phi答.
	for _, wrapped := range []string{"#phi答《Alpha Track》", "#phi答「Alpha Track」", "#phi答【Alpha Track】"} {
		send("#phi猜曲绘")
		sender.reset()
		send(wrapped)
		if !strings.Contains(renderer.lastRequest().HTML, "猜中了") {
			t.Fatalf("%s should strip wrappers and solve the round", wrapped)
		}
	}

	// Song lookup also strips wrappers.
	send("#phi曲《Alpha Track》")
	if !strings.Contains(renderer.lastRequest().HTML, "Alpha Track") {
		t.Fatal("#phi曲《Alpha Track》 should match after stripping wrappers")
	}

	// #phi开字母 starts the letter game (letter rule before open rule) and
	// #phi开a without a space opens the character.
	send("#phi开字母")
	if texts := sender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "Phigros 开字母") {
		t.Fatalf("letter start reply = %v", sender.texts())
	}
	if snap := instance.guess.peek(scopeKey); snap == nil || snap.kind != guessKindLetter {
		t.Fatalf("session kind = %+v, want letter", snap)
	}
	send("#phi猜曲绘")
	if !strings.Contains(sender.texts()[0], "已有进行中的开字母对局") {
		t.Fatalf("#phi猜曲绘 during letter game reply = %q", sender.texts()[0])
	}
	send("#phi开字母")
	if !strings.Contains(sender.texts()[0], "已有进行中的开字母对局") {
		t.Fatalf("#phi开字母 while active reply = %q", sender.texts()[0])
	}
	send("#phi开a")
	if !strings.Contains(sender.texts()[0], "翻开了字符「a」") {
		t.Fatalf("#phi开a (no space) reply = %q", sender.texts()[0])
	}
}

func TestGuessTTLRefreshOnInteraction(t *testing.T) {
	setupGuessCoverWorkspace(t, "t.alpha")
	cfg := newSaveTestCatalogConfig(t)
	renderer := newFakeRenderer(t)
	now := fixedSaveNow
	instance := NewWithOptions(Options{
		Renderer: renderer,
		Now:      func() time.Time { return now },
		RandIntn: func(int) int { return 0 },
	}).(*plugin)
	sender := &fakeSender{}
	send := func(text string) string {
		t.Helper()
		sender.reset()
		if res, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, text)); err != nil || res != sdk.Stop {
			t.Fatalf("%q res=%v err=%v", text, res, err)
		}
		texts := sender.texts()
		if len(texts) != 1 {
			t.Fatalf("%q texts=%v", text, texts)
		}
		return texts[0]
	}

	// Artwork game: a hint at +4m renews the 5m TTL, so answering at +8m works
	// even though the original deadline (T0+5m) has passed.
	if _, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi猜曲绘")); err != nil {
		t.Fatal(err)
	}
	now = now.Add(4 * time.Minute)
	if hint := send("#phi提示"); !strings.Contains(hint, "线索 1/3") {
		t.Fatalf("hint at +4m = %q", hint)
	}
	now = now.Add(4 * time.Minute)
	sender.reset()
	if res, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi猜 Alpha Track")); err != nil || res != sdk.Stop {
		t.Fatalf("refreshed answer res=%v err=%v", res, err)
	}
	if !strings.Contains(renderer.lastRequest().HTML, "猜中了") || instance.guess.activeCount() != 0 {
		t.Fatal("interaction must refresh TTL so the round survives past the original deadline")
	}

	// Letter game: opening a character also renews the TTL.
	send("#phi开字母")
	now = now.Add(4 * time.Minute)
	if reply := send("#phi开 a"); !strings.Contains(reply, "翻开了字符") {
		t.Fatalf("open at +4m = %q", reply)
	}
	now = now.Add(4 * time.Minute)
	if reply := send("#phi猜 Alpha Track"); !strings.Contains(reply, "猜中了「Alpha Track」") {
		t.Fatalf("letter answer after refresh = %q", reply)
	}
	// Clear the remaining rows.
	if reply := send("#phi放弃"); !strings.Contains(reply, "全部答案") {
		t.Fatalf("letter give-up reply = %q", reply)
	}

	// Without interaction the round still expires at T0+5m.
	if _, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi猜曲绘")); err != nil {
		t.Fatal(err)
	}
	now = now.Add(guessSessionTTL + time.Second)
	if reply := send("#phi提示"); !strings.Contains(reply, "没有进行中的对局") {
		t.Fatalf("expired hint reply = %q", reply)
	}
}

func TestLetterGameFlow(t *testing.T) {
	cfg := newSaveTestCatalogConfig(t)
	instance := NewWithOptions(Options{
		Now:      func() time.Time { return fixedSaveNow },
		RandIntn: func(int) int { return 0 },
	}).(*plugin)
	sender := &fakeSender{}
	send := func(text string) string {
		t.Helper()
		sender.reset()
		if res, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, text)); err != nil || res != sdk.Stop {
			t.Fatalf("%q res=%v err=%v", text, res, err)
		}
		texts := sender.texts()
		if len(texts) != 1 {
			t.Fatalf("%q texts=%v", text, texts)
		}
		return texts[0]
	}

	board := send("#phi开字母")
	for _, want := range []string{"Phigros 开字母", "\n1. ****", "\n5. ****", "**** *****", "已翻开字符：无", "#phi开 <字符>"} {
		if !strings.Contains(board, want) {
			t.Fatalf("initial letter board missing %q:\n%s", want, board)
		}
	}
	maskedFullLines := 0
	for _, line := range strings.Split(board, "\n") {
		if strings.HasPrefix(line, "1. ") && !strings.Contains(line, "**** *****") {
			t.Fatalf("row 1 should mask Beta Track as **** *****: %q", line)
		}
		if strings.Contains(line, "***** *****") {
			maskedFullLines++
		}
	}
	if maskedFullLines != 4 {
		t.Fatalf("expected 4 five-letter rows masked as ***** *****, got %d:\n%s", maskedFullLines, board)
	}
	for _, leaked := range []string{"Alpha", "Track", "Beta"} {
		if strings.Contains(board, leaked) {
			t.Fatalf("initial letter board leaked %q", leaked)
		}
	}
	if instance.guess.activeCount() != 1 {
		t.Fatal("letter session should be active")
	}

	// Duplicate starts of either game are rejected.
	if dup := send("#phi开字母"); !strings.Contains(dup, "已有进行中的开字母对局") {
		t.Fatalf("duplicate letter start reply = %q", dup)
	}
	if dup := send("#phi猜曲绘"); !strings.Contains(dup, "已有进行中的开字母对局") {
		t.Fatalf("cross-game start reply = %q", dup)
	}

	// Opening 'a' reveals all 12 occurrences (case-insensitive).
	opened := send("#phi开 A")
	if !strings.Contains(opened, "翻开了字符「A」（共 12 处）") {
		t.Fatalf("open A reply = %s", opened)
	}
	for _, want := range []string{"A***a **a**", "*a**a **a**", "****a **a**", "***a **a**", "已翻开字符：a"} {
		if !strings.Contains(opened, want) {
			t.Fatalf("board after opening A missing %q:\n%s", want, opened)
		}
	}
	if strings.Contains(opened, "Alpha Track") || strings.Contains(opened, "Gamma") {
		t.Fatalf("board after opening A leaked a full title:\n%s", opened)
	}
	if again := send("#phi开 a"); !strings.Contains(again, "已经翻开过了") {
		t.Fatalf("duplicate open reply = %q", again)
	}
	if msg := send("#phi开 ab"); !strings.Contains(msg, "请发送单个字符") {
		t.Fatalf("multi-char open reply = %q", msg)
	}
	if msg := send("#phi开 !"); !strings.Contains(msg, "只能翻开字母") {
		t.Fatalf("punct open reply = %q", msg)
	}
	if msg := send("#phi开 z"); !strings.Contains(msg, "都没有「z」") {
		t.Fatalf("unused letter reply = %q", msg)
	}

	// Hints name chapter/composer of the next unsolved row.
	if hint := send("#phi提示"); !strings.Contains(hint, "提示：第 ") || !strings.Contains(hint, "曲师 Comp") {
		t.Fatalf("letter hint = %q", hint)
	}

	// Wrong guess keeps the board.
	if wrong := send("#phi猜 Not A Song"); !strings.Contains(wrong, "没有匹配到列表里未解出的曲目") {
		t.Fatalf("letter wrong guess = %q", wrong)
	}

	// Solving one row lights it up; guessing it again reports it is solved.
	solved := send("#phi猜 Alpha Track")
	if !strings.Contains(solved, "猜中了「Alpha Track」") || !strings.Contains(solved, "Alpha Track（已猜出）") {
		t.Fatalf("letter solve reply = %s", solved)
	}
	if dup := send("#phi答 alpha track"); !strings.Contains(dup, "已经解出来了") {
		t.Fatalf("solved-row reply = %q", dup)
	}

	// Solving the remaining rows ends the game automatically.
	for _, id := range []string{"t.beta", "t.gamma", "t.delta"} {
		if reply := send("#phi猜 " + id); !strings.Contains(reply, "猜中了") {
			t.Fatalf("solve %s reply = %q", id, reply)
		}
	}
	final := send("#phi答 t.omega")
	if !strings.Contains(final, "全部 5 首均已解出") {
		t.Fatalf("final letter reply = %s", final)
	}
	if instance.guess.activeCount() != 0 {
		t.Fatal("all-solved letter game must end the session")
	}
	if msg := send("#phi提示"); !strings.Contains(msg, "没有进行中的对局") {
		t.Fatalf("post-end hint reply = %q", msg)
	}
	if board2 := send("#phi开字母"); !strings.Contains(board2, "Phigros 开字母") {
		t.Fatalf("new letter game failed: %q", board2)
	}
}

func TestLetterGiveUpRevealsAll(t *testing.T) {
	cfg := newSaveTestCatalogConfig(t)
	instance := NewWithOptions(Options{
		Now:      func() time.Time { return fixedSaveNow },
		RandIntn: func(int) int { return 0 },
	}).(*plugin)
	sender := &fakeSender{}
	if _, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi开字母")); err != nil {
		t.Fatal(err)
	}
	sender.reset()
	if res, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi放弃")); err != nil || res != sdk.Stop {
		t.Fatalf("giveup res=%v err=%v", res, err)
	}
	text := sender.texts()[0]
	if !strings.Contains(text, "全部答案") {
		t.Fatalf("give-up header missing: %q", text)
	}
	for _, title := range []string{"Alpha Track", "Beta Track", "Gamma Track", "Delta Track", "Omega Track"} {
		if !strings.Contains(text, title) {
			t.Fatalf("give-up reply missing %q:\n%s", title, text)
		}
	}
	if instance.guess.activeCount() != 0 {
		t.Fatal("give-up must end the session")
	}
	for _, alias := range []string{"#phi答案", "#phi结束"} {
		if _, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, "#phi开字母")); err != nil {
			t.Fatal(err)
		}
		sender.reset()
		if _, err := instance.handle(context.Background(), newTestContext(sender, nil, cfg, alias)); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(sender.texts()[0], "全部答案") || instance.guess.activeCount() != 0 {
			t.Fatalf("%s alias did not reveal all titles", alias)
		}
	}
}

func TestMaskLetterTitleAndMatching(t *testing.T) {
	if got := maskLetterTitle("Spasmodic", nil); got != "*********" {
		t.Fatalf("mask = %q", got)
	}
	if got := maskLetterTitle("Song 2 (Edit)!", nil); got != "**** * (****)!" {
		t.Fatalf("mask with punctuation = %q", got)
	}
	opened := map[rune]bool{'a': true, 's': true}
	if got := maskLetterTitle("Spasmodic", opened); got != "S*as*****" {
		t.Fatalf("partially opened mask = %q", got)
	}

	song := Song{ID: "spasmodic.haocore", Title: "Spasmodic", Aliases: []string{"痉挛"}}
	for _, guess := range []string{"  spasmodic ", "痉挛", "SPASMODIC.HAOCORE", "Spasmodic"} {
		if !guessMatchesSong(song, guess) {
			t.Fatalf("guess %q should match", guess)
		}
	}
	for _, guess := range []string{"Spas", "spasmodic.haocore.0", ""} {
		if guessMatchesSong(song, guess) {
			t.Fatalf("guess %q must not match", guess)
		}
	}
}

func TestGuessManagerBounds(t *testing.T) {
	now := fixedSaveNow
	manager := newGuessManager(func() time.Time { return now })
	manager.maxSessions = 2

	first, existing := manager.start("group:1", &guessSession{kind: guessKindArtwork})
	if first == nil || existing != nil {
		t.Fatalf("first start = %v/%v", first, existing)
	}
	if again, conflict := manager.start("group:1", &guessSession{kind: guessKindLetter}); again != nil || conflict == nil || conflict.kind != guessKindArtwork {
		t.Fatalf("conflicting start = %v/%v", again, conflict)
	}

	now = now.Add(30 * time.Second)
	if _, conflict := manager.start("group:2", &guessSession{kind: guessKindLetter}); conflict != nil {
		t.Fatal("second start should install")
	}
	if manager.activeCount() != 2 {
		t.Fatalf("active = %d, want 2", manager.activeCount())
	}

	now = now.Add(30 * time.Second)
	if _, conflict := manager.start("group:3", &guessSession{kind: guessKindArtwork}); conflict != nil {
		t.Fatal("third start should evict the earliest-expiring session")
	}
	if manager.activeCount() != 2 {
		t.Fatalf("capped active = %d, want 2", manager.activeCount())
	}
	if manager.peek("group:1") != nil {
		t.Fatal("earliest-expiring session should be evicted")
	}
	if manager.peek("group:2") == nil || manager.peek("group:3") == nil {
		t.Fatal("newer sessions must survive eviction")
	}

	// Advancing past the TTL expires everything.
	now = now.Add(guessSessionTTL)
	if manager.peek("group:2") != nil || manager.peek("group:3") != nil {
		t.Fatal("expired sessions should be purged on access")
	}
	if manager.activeCount() != 0 {
		t.Fatalf("active after expiry = %d, want 0", manager.activeCount())
	}
	if snapshot := manager.mutate("group:2", func(*guessSession) bool { return true }); snapshot != nil {
		t.Fatal("mutate on expired session should return nil")
	}
}

func TestGuessScopeIsolationAndConcurrency(t *testing.T) {
	setupGuessCoverWorkspace(t, "t.alpha")
	cfg := newSaveTestCatalogConfig(t)
	renderer := newFakeRenderer(t)
	instance := NewWithOptions(Options{
		Renderer: renderer,
		Now:      func() time.Time { return fixedSaveNow },
		RandIntn: func(int) int { return 0 },
	}).(*plugin)

	// Group chat and private chat from the same user hold independent sessions.
	groupSender := &fakeSender{}
	if _, err := instance.handle(context.Background(), newTestContext(groupSender, nil, cfg, "#phi猜曲绘")); err != nil {
		t.Fatal(err)
	}
	privateSender := &fakeSender{}
	privateCtx := newSaveTestContext(privateSender, nil, cfg, nil, "#phi开字母")
	if _, err := instance.handle(context.Background(), privateCtx); err != nil {
		t.Fatal(err)
	}
	if instance.guess.activeCount() != 2 {
		t.Fatalf("scope isolation active = %d, want 2", instance.guess.activeCount())
	}
	// Ending the private game leaves the group game alive.
	if _, err := instance.handle(context.Background(), newSaveTestContext(privateSender, nil, cfg, nil, "#phi放弃")); err != nil {
		t.Fatal(err)
	}
	if instance.guess.activeCount() != 1 {
		t.Fatalf("active after private give-up = %d, want 1", instance.guess.activeCount())
	}

	// Hammer the shared group scope from several goroutines (run with -race).
	commands := []string{
		"#phi猜曲绘", "#phi猜曲绘", "#phi开字母", "#phi开字母",
		"#phi提示", "#phi开 A", "#phi猜 Alpha Track", "#phi答 t.beta",
		"#phi猜 Gamma Track", "#phi放弃", "#phi答案", "#phi结束",
		"#phi猜曲绘", "#phi提示", "#phi开 t", "#phi猜 Delta Track",
	}
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			sender := &fakeSender{}
			for i := 0; i < 40; i++ {
				command := commands[(worker+i)%len(commands)]
				ctx := newTestContext(sender, nil, cfg, command)
				if _, err := instance.handle(context.Background(), ctx); err != nil {
					t.Errorf("command %q err = %v", command, err)
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	if count := instance.guess.activeCount(); count > 1 {
		t.Fatalf("same group scope ended with %d sessions, want <= 1", count)
	}
}
