package renderer

// Env-gated real-browser verification for the anime calendar card: renders the
// exported request JSON with one local Chromium, saves every PNG and compares
// the captured pixel height ÷ 2 and the DOM .card height against the Go height
// model stored in request.Options.Height.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

type animeRect struct {
	Top    float64 `json:"top"`
	Bottom float64 `json:"bottom"`
	Left   float64 `json:"left"`
	Right  float64 `json:"right"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type animeCardGeometry struct {
	Name                 string      `json:"name"`
	ViewportWidth        float64     `json:"viewportWidth"`
	ViewportHeight       float64     `json:"viewportHeight"`
	Card                 animeRect   `json:"card"`
	Glass                animeRect   `json:"glass"`
	Rows                 []animeRect `json:"rows"`
	SummaryHeight        float64     `json:"summaryHeight"`
	FooterBottom         float64     `json:"footerBottom"`
	DocumentScrollHeight float64     `json:"documentScrollHeight"`
	DocumentScrollWidth  float64     `json:"documentScrollWidth"`
	HorizontalOverflow   bool        `json:"horizontalOverflow"`
	InlineStyleCount     int         `json:"inlineStyleCount"`
	ExpectedHeight       float64     `json:"expectedHeight"`
	ExpectedWidth        float64     `json:"expectedWidth"`
}

const animeCardGeometryExpression = `(() => {
  const rect = (el) => {
    if (!el) return {top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0};
    const box = el.getBoundingClientRect();
    return {top: box.top, bottom: box.bottom, left: box.left, right: box.right, width: box.width, height: box.height};
  };
  const rows = Array.from(document.querySelectorAll('.rows .row')).map(rect);
  const summary = document.querySelector('.summary');
  const footer = document.querySelector('.footer');
  return {
    card: rect(document.querySelector('.card')),
    glass: rect(document.querySelector('.glass')),
    rows: rows,
    summaryHeight: summary ? rect(summary).height : 0,
    footerBottom: footer ? rect(footer).bottom : 0,
    documentScrollHeight: document.documentElement.scrollHeight,
    documentScrollWidth: document.documentElement.scrollWidth,
    horizontalOverflow: document.documentElement.scrollWidth > window.innerWidth + 1,
    inlineStyleCount: document.querySelectorAll('[style]').length
  };
})()`

// TestChromedpAnimeCards renders captured anime card requests and measures the
// real DOM. Enable with RENDER_SMOKE_CHROMIUM, RENDER_SMOKE_ANIME_REQUESTS and
// RENDER_SMOKE_ANIME_OUTPUT; RENDER_SMOKE_ANIME_GEOMETRY optionally writes the
// measurement JSON.
func TestChromedpAnimeCards(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	requestsPath := os.Getenv("RENDER_SMOKE_ANIME_REQUESTS")
	outputDir := os.Getenv("RENDER_SMOKE_ANIME_OUTPUT")
	geometryPath := os.Getenv("RENDER_SMOKE_ANIME_GEOMETRY")
	if executable == "" || requestsPath == "" || outputDir == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM, RENDER_SMOKE_ANIME_REQUESTS and RENDER_SMOKE_ANIME_OUTPUT to render anime cards")
	}
	payload, err := os.ReadFile(requestsPath)
	if err != nil {
		t.Fatalf("read anime requests: %v", err)
	}
	var cases []struct {
		Name    string      `json:"name"`
		Request api.Request `json:"request"`
	}
	if err := json.Unmarshal(payload, &cases); err != nil {
		t.Fatalf("decode anime requests: %v", err)
	}
	if len(cases) == 0 {
		t.Fatal("no anime render requests to render")
	}
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		t.Fatal(err)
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

	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(executable), chromedp.DisableGPU)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancelAlloc()
	pageCtx, cancelPage := chromedp.NewContext(allocCtx)
	defer cancelPage()
	tempDir := t.TempDir()
	geometries := make([]animeCardGeometry, 0, len(cases))

	for index, testCase := range cases {
		testCase := testCase
		if strings.TrimSpace(testCase.Name) == "" || filepath.Base(testCase.Name) != testCase.Name || strings.ContainsAny(testCase.Name, `/\`) {
			t.Fatalf("unsafe anime case name %q", testCase.Name)
		}
		req := testCase.Request
		if err := req.Validate(20 * time.Second); err != nil {
			t.Fatalf("%s: Validate() = %v", testCase.Name, err)
		}
		if req.Options.Width != 760 || req.Options.DeviceScaleFactor != 2 || req.Options.CaptureSelector != ".card" {
			t.Fatalf("%s: options = %+v, want 760 px DPR2 capture .card", testCase.Name, req.Options)
		}
		rendered, err := service.Render(context.Background(), req)
		if err != nil {
			t.Fatalf("%s: Render() error = %v", testCase.Name, err)
		}
		decoded, err := png.DecodeConfig(bytes.NewReader(rendered))
		if err != nil {
			t.Fatalf("%s: rendered image is not PNG: %v", testCase.Name, err)
		}
		wantWidth := int(math.Round(float64(req.Options.Width) * req.Options.DeviceScaleFactor))
		wantHeight := int(math.Round(float64(req.Options.Height) * req.Options.DeviceScaleFactor))
		if decoded.Width != wantWidth {
			t.Fatalf("%s: PNG width = %d, want %d", testCase.Name, decoded.Width, wantWidth)
		}
		if decoded.Height != wantHeight {
			t.Fatalf("%s: PNG height/2 = %.1f, want cardHeight %d", testCase.Name, float64(decoded.Height)/float64(req.Options.DeviceScaleFactor), req.Options.Height)
		}
		if len(rendered) > 8<<20 {
			t.Fatalf("%s: card exceeds 8 MiB: %d", testCase.Name, len(rendered))
		}
		outputPath := filepath.Join(outputDir, testCase.Name+".png")
		if err := os.WriteFile(outputPath, rendered, 0o644); err != nil {
			t.Fatal(err)
		}

		casePath := filepath.Join(tempDir, fmt.Sprintf("anime-%02d.html", index))
		if err := os.WriteFile(casePath, []byte(req.HTML), 0o644); err != nil {
			t.Fatal(err)
		}
		cardURL := "file:///" + filepath.ToSlash(casePath)
		if err := chromedp.Do(pageCtx,
			chromedp.EmulateViewport(int64(req.Options.Width), int64(req.Options.Height)),
			chromedp.Navigate(cardURL),
			chromedp.WaitReady(chromedp.CSS("#ready")),
		); err != nil {
			t.Fatalf("%s: load card: %v", testCase.Name, err)
		}
		geometry, err := chromedp.Run(pageCtx, chromedp.Evaluate[animeCardGeometry](animeCardGeometryExpression))
		if err != nil {
			t.Fatalf("%s: measure card: %v", testCase.Name, err)
		}
		geometry.Name = testCase.Name
		geometry.ViewportWidth = float64(req.Options.Width)
		geometry.ViewportHeight = float64(req.Options.Height)
		geometry.ExpectedHeight = float64(req.Options.Height)
		geometry.ExpectedWidth = float64(req.Options.Width)
		geometries = append(geometries, geometry)
		assertAnimeCardGeometry(t, geometry)
		t.Logf("%s saved=%s bytes=%d png=%dx%d card=%.1fx%.1f rows=%d", testCase.Name, outputPath, len(rendered),
			decoded.Width, decoded.Height, geometry.Card.Width, geometry.Card.Height, len(geometry.Rows))
	}
	if geometryPath != "" {
		encoded, err := json.MarshalIndent(geometries, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(geometryPath, append(encoded, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("rendered %d anime cards at %s", len(geometries), outputDir)
}

func assertAnimeCardGeometry(t *testing.T, geometry animeCardGeometry) {
	t.Helper()
	if difference(geometry.Card.Width, geometry.ExpectedWidth) > 0.5 {
		t.Errorf("%s: .card width = %.2f, want %.2f", geometry.Name, geometry.Card.Width, geometry.ExpectedWidth)
	}
	if difference(geometry.Card.Height, geometry.ExpectedHeight) > 0.5 {
		t.Errorf("%s: .card height = %.2f, want cardHeight %.2f", geometry.Name, geometry.Card.Height, geometry.ExpectedHeight)
	}
	if geometry.HorizontalOverflow || geometry.DocumentScrollWidth > geometry.ViewportWidth+0.5 {
		t.Errorf("%s: horizontal overflow scrollWidth=%.2f viewport=%.2f", geometry.Name, geometry.DocumentScrollWidth, geometry.ViewportWidth)
	}
	if geometry.DocumentScrollHeight > geometry.ExpectedHeight+1 {
		t.Errorf("%s: document scrollHeight=%.2f exceeds cardHeight %.2f", geometry.Name, geometry.DocumentScrollHeight, geometry.ExpectedHeight)
	}
	if geometry.FooterBottom > geometry.ExpectedHeight+0.5 {
		t.Errorf("%s: footer bottom=%.2f exceeds card height %.2f", geometry.Name, geometry.FooterBottom, geometry.ExpectedHeight)
	}
	if geometry.InlineStyleCount != 0 {
		t.Errorf("%s: inline style attributes = %d, want 0", geometry.Name, geometry.InlineStyleCount)
	}
	for index, row := range geometry.Rows {
		if difference(row.Height, 56) > 0.5 {
			t.Errorf("%s: row %d height = %.2f, want fixed 56", geometry.Name, index+1, row.Height)
		}
	}
}

func difference(a, b float64) float64 {
	if a > b {
		return a - b
	}
	return b - a
}
