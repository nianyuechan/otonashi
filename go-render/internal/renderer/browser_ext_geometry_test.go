package renderer

// This env-gated test renders the request JSON exported by the gomoku,
// notecard and extension help capture tests with a real local Chromium. It
// writes one PNG per case and measures the DOM geometry so a short height
// model, clipped bottom content or a mispositioned bullet fails the run.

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

type extRect struct {
	Top    float64 `json:"top"`
	Bottom float64 `json:"bottom"`
	Left   float64 `json:"left"`
	Right  float64 `json:"right"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type extBlock struct {
	Tag           string  `json:"tag"`
	Class         string  `json:"class"`
	Rect          extRect `json:"rect"`
	ScrollHeight  float64 `json:"scrollHeight"`
	ClientHeight  float64 `json:"clientHeight"`
	FontSize      string  `json:"fontSize"`
	LineHeight    string  `json:"lineHeight"`
	MarginTop     string  `json:"marginTop"`
	PaddingTop    string  `json:"paddingTop"`
	PaddingBottom string  `json:"paddingBottom"`
}

type extGeometry struct {
	Name                 string     `json:"name"`
	ViewportWidth        float64    `json:"viewportWidth"`
	ViewportHeight       float64    `json:"viewportHeight"`
	Paper                extRect    `json:"paper"`
	Card                 extRect    `json:"card"`
	Ready                extRect    `json:"ready"`
	PaperScrollHeight    float64    `json:"paperScrollHeight"`
	PaperClientHeight    float64    `json:"paperClientHeight"`
	Blocks               []extBlock `json:"blocks"`
	BottomGap            float64    `json:"bottomGap"`
	DocumentScrollHeight float64    `json:"documentScrollHeight"`
	DocumentScrollWidth  float64    `json:"documentScrollWidth"`
	HorizontalOverflow   bool       `json:"horizontalOverflow"`
	Clipped              []string   `json:"clipped"`
	BulletPosition       string     `json:"bulletPosition"`
}

const extGeometryExpression = `(() => {
  const rect = (el) => {
    if (!el) return {top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0};
    const box = el.getBoundingClientRect();
    return {top: box.top, bottom: box.bottom, left: box.left, right: box.right, width: box.width, height: box.height};
  };
  const paper = document.querySelector('.paper');
  const blocks = Array.from(document.querySelectorAll('article.paper > *')).map((el) => {
    const cs = getComputedStyle(el);
    return {
      tag: el.tagName,
      class: el.className,
      rect: rect(el),
      scrollHeight: el.scrollHeight,
      clientHeight: el.clientHeight,
      fontSize: cs.fontSize,
      lineHeight: cs.lineHeight,
      marginTop: cs.marginTop,
      paddingTop: cs.paddingTop,
      paddingBottom: cs.paddingBottom
    };
  });
  const clipped = [];
  for (const el of [paper, ...Array.from(document.querySelectorAll('article.paper > *'))]) {
    if (!el) continue;
    if (el.scrollHeight > el.clientHeight + 1 && el.scrollWidth <= el.clientWidth + 1) {
      clipped.push((el.className || el.tagName) + ':' + el.scrollHeight + '/' + el.clientHeight);
    }
  }
  const bullet = document.querySelector('.bullet');
  return {
    paper: rect(paper),
    card: rect(document.querySelector('.card')),
    ready: rect(document.querySelector('#ready')),
    paperScrollHeight: paper ? paper.scrollHeight : 0,
    paperClientHeight: paper ? paper.clientHeight : 0,
    blocks: blocks,
    documentScrollHeight: document.documentElement.scrollHeight,
    documentScrollWidth: document.documentElement.scrollWidth,
    horizontalOverflow: document.documentElement.scrollWidth > window.innerWidth + 1,
    clipped: clipped,
    bulletPosition: bullet ? getComputedStyle(bullet).position : ''
  };
})()`

// TestChromedpExtensionCards renders captured gomoku/notecard/extension-help
// requests with a real Chromium and validates the PNG dimensions plus the
// measured layout. Enable with RENDER_SMOKE_CHROMIUM, RENDER_SMOKE_EXT_REQUESTS,
// RENDER_SMOKE_EXT_OUTPUT and optionally RENDER_SMOKE_EXT_GEOMETRY (JSON file).
func TestChromedpExtensionCards(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	requestsPath := os.Getenv("RENDER_SMOKE_EXT_REQUESTS")
	outputDir := os.Getenv("RENDER_SMOKE_EXT_OUTPUT")
	geometryPath := os.Getenv("RENDER_SMOKE_EXT_GEOMETRY")
	if executable == "" || requestsPath == "" || outputDir == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM, RENDER_SMOKE_EXT_REQUESTS and RENDER_SMOKE_EXT_OUTPUT to render extension cards")
	}
	var cases []struct {
		Name    string      `json:"name"`
		Request api.Request `json:"request"`
	}
	for _, path := range filepath.SplitList(requestsPath) {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read extension render requests %s: %v", path, err)
		}
		var part []struct {
			Name    string      `json:"name"`
			Request api.Request `json:"request"`
		}
		if err := json.Unmarshal(raw, &part); err != nil {
			t.Fatalf("decode extension render requests %s: %v", path, err)
		}
		cases = append(cases, part...)
	}
	if len(cases) == 0 {
		t.Fatal("no extension render requests to render")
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

	geometries := make([]extGeometry, 0, len(cases))
	for index, testCase := range cases {
		testCase := testCase
		if strings.TrimSpace(testCase.Name) == "" || filepath.Base(testCase.Name) != testCase.Name || strings.ContainsAny(testCase.Name, `/\\`) {
			t.Fatalf("unsafe case name %q", testCase.Name)
		}
		req := testCase.Request
		if err := req.Validate(20 * time.Second); err != nil {
			t.Fatalf("%s: Validate() = %v", testCase.Name, err)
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
		if decoded.Width != wantWidth || decoded.Height != wantHeight {
			t.Fatalf("%s: PNG dimensions = %dx%d, want %dx%d", testCase.Name, decoded.Width, decoded.Height, wantWidth, wantHeight)
		}
		if len(rendered) > 8<<20 {
			t.Fatalf("%s: card exceeds 8 MiB: %d", testCase.Name, len(rendered))
		}
		outputPath := filepath.Join(outputDir, testCase.Name+".png")
		if err := os.WriteFile(outputPath, rendered, 0o644); err != nil {
			t.Fatal(err)
		}

		casePath := filepath.Join(tempDir, fmt.Sprintf("ext-%02d.html", index))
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
		geometry, err := chromedp.Run(pageCtx, chromedp.Evaluate[extGeometry](extGeometryExpression))
		if err != nil {
			t.Fatalf("%s: measure card: %v", testCase.Name, err)
		}
		geometry.Name = testCase.Name
		geometry.ViewportWidth = float64(req.Options.Width)
		geometry.ViewportHeight = float64(req.Options.Height)
		if len(geometry.Blocks) > 0 {
			last := geometry.Blocks[len(geometry.Blocks)-1]
			geometry.BottomGap = geometry.Paper.Bottom - last.Rect.Bottom
		}
		geometries = append(geometries, geometry)
		assertExtGeometry(t, geometry)
		t.Logf("%s saved=%s bytes=%d png=%dx%d paper=%+.1f..%+.1f gap=%.1f", testCase.Name, outputPath, len(rendered),
			decoded.Width, decoded.Height, geometry.Paper.Top, geometry.Paper.Bottom, geometry.BottomGap)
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
	t.Logf("rendered %d extension cards at %s", len(geometries), outputDir)
}

func assertExtGeometry(t *testing.T, geometry extGeometry) {
	t.Helper()
	if geometry.HorizontalOverflow || geometry.DocumentScrollWidth > geometry.ViewportWidth+0.5 {
		t.Errorf("%s: horizontal overflow, scrollWidth=%.2f viewport=%.2f", geometry.Name, geometry.DocumentScrollWidth, geometry.ViewportWidth)
	}
	if geometry.DocumentScrollHeight > geometry.ViewportHeight+1 {
		t.Errorf("%s: document scrollHeight=%.2f exceeds viewport %.2f", geometry.Name, geometry.DocumentScrollHeight, geometry.ViewportHeight)
	}
	if geometry.Ready.Height <= 0 {
		t.Errorf("%s: #ready footer has no height", geometry.Name)
	}
	if len(geometry.Clipped) > 0 {
		t.Errorf("%s: clipped elements: %v", geometry.Name, geometry.Clipped)
	}
	if geometry.BulletPosition != "" && geometry.BulletPosition != "relative" {
		t.Errorf("%s: bullet position = %q, want relative", geometry.Name, geometry.BulletPosition)
	}
	if geometry.Paper.Width > 0 {
		if geometry.Paper.Bottom > geometry.ViewportHeight+0.5 {
			t.Errorf("%s: paper bottom=%.2f exceeds viewport %.2f", geometry.Name, geometry.Paper.Bottom, geometry.ViewportHeight)
		}
		if geometry.PaperScrollHeight > geometry.PaperClientHeight+1 {
			t.Errorf("%s: paper content clipped, scrollHeight=%.2f clientHeight=%.2f", geometry.Name, geometry.PaperScrollHeight, geometry.PaperClientHeight)
		}
		if geometry.BottomGap < 16 {
			t.Errorf("%s: bottom gap=%.2f, want at least 16 px", geometry.Name, geometry.BottomGap)
		}
		return
	}
	// Help poster cards keep their footer (#ready) as the bottom-most block.
	if geometry.Ready.Bottom > geometry.ViewportHeight+0.5 {
		t.Errorf("%s: help footer bottom=%.2f exceeds viewport %.2f", geometry.Name, geometry.Ready.Bottom, geometry.ViewportHeight)
	}
}
