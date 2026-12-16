package renderer

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

func TestChromedpSmoke(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	if executable == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM to run the real Chromium smoke test")
	}
	registry := prometheus.NewRegistry()
	service := NewService(func(ctx context.Context) (Browser, error) {
		return NewChromedpBrowser(ctx, executable)
	}, Config{Concurrency: 2, QueueSize: 2, BrowserStartTimeout: 20 * time.Second}, testLogger(), NewMetrics(registry))
	startCtx, cancelStart := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancelStart()
	if err := service.Start(startCtx); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := service.Close(ctx); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	}()

	req := api.Request{
		HTML: `<!doctype html><html><head><style>html,body{margin:0;background:#eef7ff}#ready{width:320px;height:200px;box-sizing:border-box;padding:24px;font:24px sans-serif;color:#123}</style></head><body><div id="ready">Go + Chromium</div></body></html>`,
		Options: api.Options{
			Width:             320,
			Height:            200,
			DeviceScaleFactor: 2,
			TimeoutMS:         15000,
			WaitUntil:         api.WaitNetworkIdle,
			WaitSelector:      "#ready",
		},
	}
	if err := req.Validate(20 * time.Second); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	start := time.Now()
	image, err := service.Render(context.Background(), req)
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	elapsed := time.Since(start)
	decoded, err := png.DecodeConfig(bytes.NewReader(image))
	if err != nil {
		t.Fatalf("rendered image is not PNG: %v", err)
	}
	if decoded.Width != 640 || decoded.Height != 400 {
		t.Fatalf("image dimensions = %dx%d, want 640x400", decoded.Width, decoded.Height)
	}
	t.Logf("smoke render succeeded: duration=%s bytes=%d dimensions=%dx%d", elapsed, len(image), decoded.Width, decoded.Height)

	// The fast-PNG policy is selected by request HTML size. Feed the same card
	// with an invisible comment that pushes it past the threshold and prove the
	// decoder sees identical pixels, not just a valid PNG.
	padded := req
	padded.HTML = strings.Replace(req.HTML, "</body>", "<!--"+strings.Repeat("x", fastPNGHTMLBytes)+"--></body>", 1)
	if !fastPNGForHTML(len(padded.HTML)) {
		t.Fatalf("padded HTML length %d did not select the fast PNG encoder", len(padded.HTML))
	}
	if err := padded.Validate(20 * time.Second); err != nil {
		t.Fatalf("padded Validate() error = %v", err)
	}
	fastImage, err := service.Render(context.Background(), padded)
	if err != nil {
		t.Fatalf("fast PNG Render() error = %v", err)
	}
	basePixels, err := png.Decode(bytes.NewReader(image))
	if err != nil {
		t.Fatalf("decode default PNG: %v", err)
	}
	fastPixels, err := png.Decode(bytes.NewReader(fastImage))
	if err != nil {
		t.Fatalf("decode fast PNG: %v", err)
	}
	if !imagesEqual(basePixels, fastPixels) {
		t.Fatal("fast PNG changed decoded pixels")
	}
	t.Logf("fast PNG kept pixels: default_bytes=%d fast_bytes=%d", len(image), len(fastImage))

	// Decode the request from JSON so this also proves the public wire option is
	// preserved. A transparent page must produce transparent PNG corners, while
	// the glass panel itself keeps a genuinely partial alpha channel.
	var transparentRequest api.Request
	if err := json.Unmarshal([]byte(`{"html":"<!doctype html><html><head><style>html,body{margin:0;background:transparent}.glass{position:absolute;inset:8px;border-radius:12px;background:rgba(60,70,140,.5)}</style></head><body><div class=\"glass\" id=\"ready\"></div></body></html>","options":{"width":64,"height":64,"device_scale_factor":1,"wait_selector":"#ready","omit_background":true}}`), &transparentRequest); err != nil {
		t.Fatalf("decode transparent request: %v", err)
	}
	if err := transparentRequest.Validate(20 * time.Second); err != nil {
		t.Fatalf("transparent Validate() error = %v", err)
	}
	transparentImage, err := service.Render(context.Background(), transparentRequest)
	if err != nil {
		t.Fatalf("transparent Render() error = %v", err)
	}
	transparentPixels, err := png.Decode(bytes.NewReader(transparentImage))
	if err != nil {
		t.Fatalf("decode transparent PNG: %v", err)
	}
	bounds := transparentPixels.Bounds()
	for _, point := range []struct{ x, y int }{{bounds.Min.X, bounds.Min.Y}, {bounds.Max.X - 1, bounds.Min.Y}, {bounds.Min.X, bounds.Max.Y - 1}, {bounds.Max.X - 1, bounds.Max.Y - 1}} {
		if _, _, _, alpha := transparentPixels.At(point.x, point.y).RGBA(); alpha != 0 {
			t.Fatalf("transparent corner %v alpha = %d, want 0", point, alpha)
		}
	}
	if _, _, _, alpha := transparentPixels.At((bounds.Min.X+bounds.Max.X)/2, (bounds.Min.Y+bounds.Max.Y)/2).RGBA(); alpha == 0 || alpha == 0xffff {
		t.Fatalf("glass center alpha = %d, want a partial alpha channel", alpha)
	}

	requestsPath := os.Getenv("RENDER_SMOKE_LOGIER_REQUESTS")
	deerPath := os.Getenv("RENDER_SMOKE_DEER_REQUESTS")
	helpPath := os.Getenv("RENDER_SMOKE_HELP_REQUESTS")
	accountHelpPath := os.Getenv("RENDER_SMOKE_HELP_ACCOUNT_REQUESTS")
	pluginHelpPath := os.Getenv("RENDER_SMOKE_PLUGIN_HELP_REQUESTS")
	remoteHelpPath := os.Getenv("RENDER_SMOKE_REMOTE_HELP_REQUESTS")
	memesPath := os.Getenv("RENDER_SMOKE_MEMES_REQUESTS")
	miaoPath := os.Getenv("RENDER_SMOKE_MIAO_REQUESTS")
	templatePath := os.Getenv("RENDER_SMOKE_TEMPLATE_REQUESTS")
	rconsoleHelpPath := os.Getenv("RENDER_SMOKE_RCONSOLE_REQUESTS")
	neteasePath := os.Getenv("RENDER_SMOKE_NETEASE_REQUESTS")
	if requestsPath == "" && deerPath == "" && helpPath == "" && accountHelpPath == "" && pluginHelpPath == "" && remoteHelpPath == "" && memesPath == "" && miaoPath == "" && templatePath == "" && rconsoleHelpPath == "" && neteasePath == "" {
		return
	}
	outputDir := os.Getenv("RENDER_SMOKE_OUTPUT")
	if outputDir == "" {
		t.Fatal("RENDER_SMOKE_OUTPUT is required with captured render requests")
	}
	if requestsPath != "" {
		renderCapturedCards(t, service, requestsPath, outputDir, 24, "logier")
	}
	if deerPath != "" {
		renderCapturedCards(t, service, deerPath, outputDir, 12, "deer")
	}
	if helpPath != "" {
		renderCapturedCards(t, service, helpPath, outputDir, 7, "help")
	}
	if accountHelpPath != "" {
		renderCapturedCards(t, service, accountHelpPath, outputDir, 5, "help-account")
	}
	if pluginHelpPath != "" {
		renderCapturedCards(t, service, pluginHelpPath, outputDir, 4, "plugin-help")
	}
	if remoteHelpPath != "" {
		renderCapturedCards(t, service, remoteHelpPath, outputDir, 3, "remote-help")
	}
	if rconsoleHelpPath != "" {
		renderCapturedCards(t, service, rconsoleHelpPath, outputDir, 2, "rconsole-help")
	}
	if neteasePath != "" {
		renderCapturedCards(t, service, neteasePath, outputDir, 3, "rconsole-netease")
	}
	if memesPath != "" {
		renderCapturedCards(t, service, memesPath, outputDir, 3, "memes")
	}
	if miaoPath != "" {
		renderCapturedCards(t, service, miaoPath, outputDir, 12, "miao")
	}
	if templatePath != "" {
		renderLegacyCapturedCards(t, service, templatePath, outputDir, 1)
	}
}

func TestChromedpLegacyElementJPEG(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	if executable == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM to run the real Chromium legacy capture test")
	}
	service := NewService(func(ctx context.Context) (Browser, error) {
		return NewChromedpBrowser(ctx, executable)
	}, Config{Concurrency: 1, QueueSize: 1, BrowserStartTimeout: 20 * time.Second}, testLogger(), NewMetrics(prometheus.NewRegistry()))
	startCtx, cancelStart := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancelStart()
	if err := service.Start(startCtx); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := service.Close(ctx); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	}()

	req := api.Request{
		HTML: `<!doctype html><html><head><style>html,body{margin:0;background:#d02020}#container{position:absolute;left:10px;top:12px;width:40px;height:30px;background:#2040d0}</style></head><body><div id="container"></div></body></html>`,
		Options: api.Options{
			Width:             160,
			Height:            120,
			DeviceScaleFactor: 2,
			TimeoutMS:         15000,
			WaitUntil:         api.WaitDocumentStable,
			CaptureSelector:   "#container",
			ImageFormat:       api.ImageFormatJPEG,
			ImageQuality:      90,
		},
	}
	if err := req.Validate(20 * time.Second); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	captured, err := service.Render(context.Background(), req)
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(captured))
	if err != nil {
		t.Fatalf("rendered image is not JPEG: %v", err)
	}
	if config.Width != 80 || config.Height != 60 {
		t.Fatalf("JPEG dimensions = %dx%d, want 80x60 element pixels", config.Width, config.Height)
	}
	pixels, err := jpeg.Decode(bytes.NewReader(captured))
	if err != nil {
		t.Fatalf("decode JPEG: %v", err)
	}
	r, g, b, _ := pixels.At(config.Width/2, config.Height/2).RGBA()
	if r>>8 > 80 || g>>8 > 110 || b>>8 < 150 {
		t.Fatalf("element center = (%d,%d,%d), want the blue container instead of the red page", r>>8, g>>8, b>>8)
	}
}

// TestChromedpFileURLRendering proves the file_path pipeline end to end: the
// static document and its in-root subresource load through file://, an http(s)
// subresource stays blocked by the offline policy, and the allowlisted root
// does not leak into the next inline render on the same page.
func TestChromedpFileURLRendering(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	if executable == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM to run the real Chromium file:// test")
	}
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(solidPNG(t, 8, 8, color.RGBA{R: 30, G: 60, B: 220, A: 255}))
	}))
	defer server.Close()

	service := NewService(func(ctx context.Context) (Browser, error) {
		return NewChromedpBrowser(ctx, executable)
	}, Config{Concurrency: 1, QueueSize: 1, BrowserStartTimeout: 20 * time.Second}, testLogger(), NewMetrics(prometheus.NewRegistry()))
	startCtx, cancelStart := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancelStart()
	if err := service.Start(startCtx); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := service.Close(ctx); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	}()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assetDir := filepath.Join(root, "res")
	if err := os.MkdirAll(assetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, fill := range map[string]color.RGBA{
		"red.png":   {R: 220, G: 30, B: 30, A: 255},
		"green.png": {R: 30, G: 200, B: 40, A: 255},
	} {
		if err := os.WriteFile(filepath.Join(assetDir, name), solidPNG(t, 8, 8, fill), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cardHTML := fmt.Sprintf(`<!doctype html><html><head><style>html,body{margin:0;background:#fff}#ready{width:200px;height:100px}#ready img{display:inline-block;width:50px;height:50px}</style></head><body><div id="ready"><img src="res/red.png" alt=""><img src="%s" alt=""></div></body></html>`, server.URL+"/blocked.png")
	cardPath := filepath.Join(root, "card.html")
	if err := os.WriteFile(cardPath, []byte(cardHTML), 0o644); err != nil {
		t.Fatal(err)
	}

	fileRequest := api.Request{
		FilePath: cardPath,
		FileRoot: root,
		Options: api.Options{
			Width:             200,
			Height:            100,
			DeviceScaleFactor: 1,
			TimeoutMS:         15000,
			WaitUntil:         api.WaitDocumentStable,
			WaitSelector:      "#ready",
		},
	}
	if err := fileRequest.Validate(20 * time.Second); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	rendered, err := service.Render(context.Background(), fileRequest)
	if err != nil {
		t.Fatalf("file:// Render() error = %v", err)
	}
	decoded, err := png.Decode(bytes.NewReader(rendered))
	if err != nil {
		t.Fatalf("decode file:// render: %v", err)
	}
	if r, g, b, _ := decoded.At(10, 10).RGBA(); r>>8 < 180 || g>>8 > 90 || b>>8 > 90 {
		t.Fatalf("in-root subresource pixel = (%d,%d,%d), want red: the file:// asset was blocked", r>>8, g>>8, b>>8)
	}
	if r, g, b, _ := decoded.At(60, 10).RGBA(); r>>8 < 180 || g>>8 < 180 || b>>8 < 180 {
		t.Fatalf("http subresource pixel = (%d,%d,%d), want the white background instead of a loaded image", r>>8, g>>8, b>>8)
	}
	if hits.Load() != 0 {
		t.Fatalf("blocked http subresource reached the server %d times", hits.Load())
	}

	// A fresh asset that was never cached: if the allowlisted root leaked, this
	// inline render would load it even though no file root is set anymore.
	leakedURL := fileURLFromPath(filepath.Join(assetDir, "green.png"))
	inlineRequest := api.Request{
		HTML: fmt.Sprintf(`<!doctype html><html><head><style>html,body{margin:0;background:#fff}#ready{width:200px;height:100px}#ready img{display:inline-block;width:50px;height:50px}</style></head><body><div id="ready"><img src="%s" alt=""></div></body></html>`, leakedURL),
		Options: api.Options{
			Width:             200,
			Height:            100,
			DeviceScaleFactor: 1,
			TimeoutMS:         15000,
			WaitUntil:         api.WaitDocumentStable,
			WaitSelector:      "#ready",
		},
	}
	if err := inlineRequest.Validate(20 * time.Second); err != nil {
		t.Fatalf("inline Validate() error = %v", err)
	}
	inlineImage, err := service.Render(context.Background(), inlineRequest)
	if err != nil {
		t.Fatalf("inline Render() error = %v", err)
	}
	inlinePixels, err := png.Decode(bytes.NewReader(inlineImage))
	if err != nil {
		t.Fatalf("decode inline render: %v", err)
	}
	if r, g, b, _ := inlinePixels.At(10, 10).RGBA(); g>>8 > 150 && r>>8 < 120 {
		t.Fatalf("inline render loaded file:// pixel (%d,%d,%d): the allowlisted root leaked", r>>8, g>>8, b>>8)
	}
}

func imagesEqual(left, right image.Image) bool {
	if left.Bounds() != right.Bounds() {
		return false
	}
	bounds := left.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			lr, lg, lb, la := left.At(x, y).RGBA()
			rr, rg, rb, ra := right.At(x, y).RGBA()
			if lr != rr || lg != rg || lb != rb || la != ra {
				return false
			}
		}
	}
	return true
}

func solidPNG(t *testing.T, width, height int, fill color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, fill)
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatalf("encode fixture image: %v", err)
	}
	return buffer.Bytes()
}

// TestChromedpDocumentStableWaitsForInlineAssets proves the wait mode added for
// self-contained cards: both an <img> and a CSS background image must already be
// decoded when the screenshot is taken, without the 500 ms network-idle quiet
// window. Sampling the rendered pixels is the assertion; a missing asset would
// leave the page background visible.
func TestChromedpDocumentStableWaitsForInlineAssets(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	if executable == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM to run the real Chromium smoke test")
	}
	service := NewService(func(ctx context.Context) (Browser, error) {
		return NewChromedpBrowser(ctx, executable)
	}, Config{Concurrency: 1, QueueSize: 1, BrowserStartTimeout: 20 * time.Second}, testLogger(), NewMetrics(prometheus.NewRegistry()))
	startCtx, cancelStart := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancelStart()
	if err := service.Start(startCtx); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := service.Close(ctx); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	}()

	red := "data:image/png;base64," + base64.StdEncoding.EncodeToString(solidPNG(t, 8, 8, color.RGBA{R: 220, G: 30, B: 30, A: 255}))
	blue := "data:image/png;base64," + base64.StdEncoding.EncodeToString(solidPNG(t, 8, 8, color.RGBA{R: 30, G: 60, B: 220, A: 255}))
	html := fmt.Sprintf(`<!doctype html><html><head><style>html,body{margin:0;background:#fff}#ready{width:320px;height:200px;background-image:url("%s");background-size:cover}#ready img{display:block;width:100px;height:100px}</style></head><body><div id="ready"><img src="%s" alt=""></div></body></html>`, blue, red)
	request := api.Request{
		HTML: html,
		Options: api.Options{
			Width:             320,
			Height:            200,
			DeviceScaleFactor: 1,
			TimeoutMS:         15000,
			WaitUntil:         api.WaitDocumentStable,
			WaitSelector:      "#ready",
		},
	}
	if err := request.Validate(20 * time.Second); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	start := time.Now()
	rendered, err := service.Render(context.Background(), request)
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	decoded, err := png.Decode(bytes.NewReader(rendered))
	if err != nil {
		t.Fatalf("decode rendered PNG: %v", err)
	}
	redPixel := decoded.At(20, 20)
	r, g, b, _ := redPixel.RGBA()
	if r>>8 < 180 || g>>8 > 80 || b>>8 > 80 {
		t.Fatalf("img pixel = %v, want red: the image was not decoded before the screenshot", redPixel)
	}
	bluePixel := decoded.At(300, 150)
	r, g, b, _ = bluePixel.RGBA()
	if b>>8 < 180 || r>>8 > 80 || g>>8 > 100 {
		t.Fatalf("background pixel = %v, want blue: the CSS background image was not decoded before the screenshot", bluePixel)
	}
	t.Logf("document_stable render succeeded: duration=%s bytes=%d", time.Since(start), len(rendered))
}

func renderLegacyCapturedCards(t *testing.T, service *Service, requestsPath, outputDir string, wantCount int) {
	t.Helper()
	referenceDir := os.Getenv("RENDER_SMOKE_MIAO_REFERENCE")
	payload, err := os.ReadFile(requestsPath)
	if err != nil {
		t.Fatalf("read miao render requests: %v", err)
	}
	var cases []struct {
		Name    string      `json:"name"`
		Request api.Request `json:"request"`
	}
	if err := json.Unmarshal(payload, &cases); err != nil {
		t.Fatalf("decode miao render requests: %v", err)
	}
	if len(cases) != wantCount {
		t.Fatalf("miao render case count = %d, want %d", len(cases), wantCount)
	}
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, testCase := range cases {
		t.Run("miao-"+testCase.Name, func(t *testing.T) {
			if testCase.Name == "" || filepath.Base(testCase.Name) != testCase.Name || strings.ContainsAny(testCase.Name, `/\\`) {
				t.Fatalf("unsafe output case name %q", testCase.Name)
			}
			req := testCase.Request
			if err := req.Validate(20 * time.Second); err != nil {
				t.Fatalf("Validate() error = %v", err)
			}
			started := time.Now()
			captured, err := service.Render(context.Background(), req)
			if err != nil {
				t.Fatalf("Render() error = %v", err)
			}
			var config image.Config
			extension := ".png"
			if req.Options.ImageFormat == api.ImageFormatJPEG {
				config, err = jpeg.DecodeConfig(bytes.NewReader(captured))
				extension = ".jpg"
			} else {
				config, err = png.DecodeConfig(bytes.NewReader(captured))
			}
			if err != nil {
				t.Fatalf("decode rendered %s: %v", req.Options.ImageFormat, err)
			}
			if config.Width <= 0 || config.Height <= 0 {
				t.Fatalf("invalid capture dimensions %dx%d", config.Width, config.Height)
			}
			if len(captured) > 8<<20 {
				t.Fatalf("legacy card exceeds the 8 MiB send budget: %d bytes", len(captured))
			}
			outputPath := filepath.Join(outputDir, testCase.Name+extension)
			if err := os.WriteFile(outputPath, captured, 0o644); err != nil {
				t.Fatal(err)
			}
			if referenceDir != "" {
				reference, err := os.ReadFile(filepath.Join(referenceDir, testCase.Name+extension))
				if err != nil {
					t.Fatalf("read TRSS reference: %v", err)
				}
				actualPixels, err := jpeg.Decode(bytes.NewReader(captured))
				if err != nil {
					t.Fatal(err)
				}
				referencePixels, err := jpeg.Decode(bytes.NewReader(reference))
				if err != nil {
					t.Fatalf("decode TRSS reference: %v", err)
				}
				if actualPixels.Bounds() != referencePixels.Bounds() {
					t.Fatalf("dimensions differ: go-render=%v TRSS=%v", actualPixels.Bounds(), referencePixels.Bounds())
				}
				different, maximumDelta := legacyPixelDifference(actualPixels, referencePixels)
				if different != 0 {
					t.Fatalf("pixels differ from TRSS: %d pixels, maximum channel delta %d", different, maximumDelta)
				}
				t.Logf("pixel parity passed; byte_identical=%v go_bytes=%d trss_bytes=%d", bytes.Equal(captured, reference), len(captured), len(reference))
			}
			t.Logf("miao card saved=%s bytes=%d format=%s dimensions=%dx%d elapsed=%s", outputPath, len(captured), req.Options.ImageFormat, config.Width, config.Height, time.Since(started))
		})
	}
}

func legacyPixelDifference(left, right image.Image) (int, uint32) {
	different := 0
	var maximum uint32
	bounds := left.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			lr, lg, lb, la := left.At(x, y).RGBA()
			rr, rg, rb, ra := right.At(x, y).RGBA()
			changed := false
			for _, delta := range []uint32{legacyChannelDelta(lr, rr), legacyChannelDelta(lg, rg), legacyChannelDelta(lb, rb), legacyChannelDelta(la, ra)} {
				if delta != 0 {
					changed = true
				}
				maximum = max(maximum, delta)
			}
			if changed {
				different++
			}
		}
	}
	return different, maximum
}

func legacyChannelDelta(left, right uint32) uint32 {
	if left >= right {
		return left - right
	}
	return right - left
}

func renderCapturedCards(t *testing.T, service *Service, requestsPath, outputDir string, wantCount int, label string) {
	t.Helper()
	payload, err := os.ReadFile(requestsPath)
	if err != nil {
		t.Fatalf("read %s render requests: %v", label, err)
	}
	var cases []struct {
		Name    string      `json:"name"`
		Request api.Request `json:"request"`
	}
	if err := json.Unmarshal(payload, &cases); err != nil {
		t.Fatalf("decode %s render requests: %v", label, err)
	}
	if len(cases) != wantCount {
		t.Fatalf("%s render case count = %d, want %d", label, len(cases), wantCount)
	}
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		t.Fatalf("create smoke output directory: %v", err)
	}
	for _, testCase := range cases {
		testCase := testCase
		t.Run(testCase.Name, func(t *testing.T) {
			if strings.TrimSpace(testCase.Name) == "" || filepath.Base(testCase.Name) != testCase.Name || strings.ContainsAny(testCase.Name, `/\\`) {
				t.Fatalf("unsafe output case name %q", testCase.Name)
			}
			req := testCase.Request
			if err := req.Validate(20 * time.Second); err != nil {
				t.Fatalf("Validate() error = %v", err)
			}
			started := time.Now()
			image, err := service.Render(context.Background(), req)
			if err != nil {
				t.Fatalf("Render() error = %v", err)
			}
			decoded, err := png.DecodeConfig(bytes.NewReader(image))
			if err != nil {
				t.Fatalf("rendered image is not PNG: %v", err)
			}
			wantWidth := int(math.Round(float64(req.Options.Width) * req.Options.DeviceScaleFactor))
			wantHeight := int(math.Round(float64(req.Options.Height) * req.Options.DeviceScaleFactor))
			if decoded.Width != wantWidth || decoded.Height != wantHeight {
				t.Fatalf("PNG dimensions = %dx%d, want %dx%d (CSS %dx%d, scale %v)",
					decoded.Width, decoded.Height, wantWidth, wantHeight, req.Options.Width, req.Options.Height, req.Options.DeviceScaleFactor)
			}
			if req.Options.OmitBackground {
				pixels, err := png.Decode(bytes.NewReader(image))
				if err != nil {
					t.Fatalf("decode transparent business card: %v", err)
				}
				bounds := pixels.Bounds()
				width, height := bounds.Dx(), bounds.Dy()
				for _, point := range []struct{ x, y int }{
					{0, 0}, {width - 1, 0}, {0, height - 1}, {width - 1, height - 1},
					{width / 2, 0}, {0, height / 2}, {width - 1, height / 2}, {width / 2, height - 1},
				} {
					if _, _, _, alpha := pixels.At(point.x, point.y).RGBA(); alpha != 0 {
						t.Fatalf("transparent margin %v alpha = %d, want 0", point, alpha)
					}
				}
				if _, _, _, alpha := pixels.At(width/2, height/2).RGBA(); alpha == 0 {
					t.Fatal("card center is transparent; the glass content was lost")
				}
				t.Log("transparent PNG margins and glass center verified")
			}
			if len(image) > 8<<20 {
				t.Fatalf("business card exceeds the 8 MiB send budget: %d bytes", len(image))
			}
			outputPath := filepath.Join(outputDir, testCase.Name+".png")
			if err := os.WriteFile(outputPath, image, 0o644); err != nil {
				t.Fatalf("save rendered card: %v", err)
			}
			t.Logf("%s card saved=%s bytes=%d css=%s scale=%v png=%dx%d elapsed=%s",
				label, outputPath, len(image), fmt.Sprintf("%dx%d", req.Options.Width, req.Options.Height), req.Options.DeviceScaleFactor,
				decoded.Width, decoded.Height, time.Since(started))
		})
	}
}
