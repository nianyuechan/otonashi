package renderer

// Env-gated real-browser verification for the Batch 1 rhythmsign and bakery
// cards: renders the exported request JSON with one local Chromium, saves
// every PNG and asserts the DOM .card height, PNG height / 2, fixed block
// heights, zero inline styles and no overflow.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

type batch1Rect struct {
	Top    float64 `json:"top"`
	Bottom float64 `json:"bottom"`
	Left   float64 `json:"left"`
	Right  float64 `json:"right"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type batch1CardGeometry struct {
	Name                 string       `json:"name"`
	ViewportWidth        float64      `json:"viewportWidth"`
	ViewportHeight       float64      `json:"viewportHeight"`
	Card                 batch1Rect   `json:"card"`
	Glass                batch1Rect   `json:"glass"`
	Rows                 []batch1Rect `json:"rows"`
	Stats                []batch1Rect `json:"stats"`
	Fates                []batch1Rect `json:"fates"`
	Notice               batch1Rect   `json:"notice"`
	Note                 batch1Rect   `json:"note"`
	ScorePanel           batch1Rect   `json:"scorePanel"`
	MeterClass           string       `json:"meterClass"`
	ScoreText            string       `json:"scoreText"`
	SelfRows             int          `json:"selfRows"`
	FooterBottom         float64      `json:"footerBottom"`
	DocumentScrollHeight float64      `json:"documentScrollHeight"`
	DocumentScrollWidth  float64      `json:"documentScrollWidth"`
	HorizontalOverflow   bool         `json:"horizontalOverflow"`
	InlineStyleCount     int          `json:"inlineStyleCount"`
	ExpectedHeight       float64      `json:"expectedHeight"`
	ExpectedWidth        float64      `json:"expectedWidth"`
}

const batch1CardGeometryExpression = `(() => {
  const rect = (el) => {
    if (!el) return {top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0};
    const box = el.getBoundingClientRect();
    return {top: box.top, bottom: box.bottom, left: box.left, right: box.right, width: box.width, height: box.height};
  };
  const rows = Array.from(document.querySelectorAll('.rows .row')).map(rect);
  const stats = Array.from(document.querySelectorAll('.stats .stat')).map(rect);
  const fates = Array.from(document.querySelectorAll('.fates .fate')).map(rect);
  const notice = document.querySelector('.notice');
  const note = document.querySelector('.note');
  const scorePanel = document.querySelector('.score-panel');
  const meter = document.querySelector('.meter');
  const scoreNum = document.querySelector('.score-num');
  const footer = document.querySelector('.footer');
  return {
    card: rect(document.querySelector('.card')),
    glass: rect(document.querySelector('.glass')),
    rows: rows,
    stats: stats,
    fates: fates,
    notice: rect(notice),
    note: rect(note),
    scorePanel: rect(scorePanel),
    meterClass: meter ? meter.className : '',
    scoreText: scoreNum ? scoreNum.textContent : '',
    selfRows: document.querySelectorAll('.rows .row.self').length,
    footerBottom: footer ? rect(footer).bottom : 0,
    documentScrollHeight: document.documentElement.scrollHeight,
    documentScrollWidth: document.documentElement.scrollWidth,
    horizontalOverflow: document.documentElement.scrollWidth > window.innerWidth + 1,
    inlineStyleCount: document.querySelectorAll('[style]').length
  };
})()`

var batch1ScorePattern = regexp.MustCompile(`^[0-9]{1,3}$`)

// TestChromedpRhythmsignBakeryCards renders captured Batch 1 card requests and
// measures the real DOM. Enable with RENDER_SMOKE_CHROMIUM,
// RENDER_SMOKE_BATCH1_REQUESTS (one or more JSON files separated by the OS path
// list separator) and RENDER_SMOKE_BATCH1_OUTPUT;
// RENDER_SMOKE_BATCH1_GEOMETRY optionally writes the measurement JSON.
func TestChromedpRhythmsignBakeryCards(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	requestsPath := os.Getenv("RENDER_SMOKE_BATCH1_REQUESTS")
	outputDir := os.Getenv("RENDER_SMOKE_BATCH1_OUTPUT")
	geometryPath := os.Getenv("RENDER_SMOKE_BATCH1_GEOMETRY")
	if executable == "" || requestsPath == "" || outputDir == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM, RENDER_SMOKE_BATCH1_REQUESTS and RENDER_SMOKE_BATCH1_OUTPUT to render Batch 1 cards")
	}
	var cases []struct {
		Name    string      `json:"name"`
		Request api.Request `json:"request"`
	}
	for _, path := range filepath.SplitList(requestsPath) {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read Batch 1 requests %s: %v", path, err)
		}
		var part []struct {
			Name    string      `json:"name"`
			Request api.Request `json:"request"`
		}
		if err := json.Unmarshal(raw, &part); err != nil {
			t.Fatalf("decode Batch 1 requests %s: %v", path, err)
		}
		cases = append(cases, part...)
	}
	if len(cases) == 0 {
		t.Fatal("no Batch 1 render requests to render")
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
	geometries := make([]batch1CardGeometry, 0, len(cases))
	for index, testCase := range cases {
		testCase := testCase
		if strings.TrimSpace(testCase.Name) == "" || filepath.Base(testCase.Name) != testCase.Name || strings.ContainsAny(testCase.Name, `/\`) {
			t.Fatalf("unsafe Batch 1 case name %q", testCase.Name)
		}
		req := testCase.Request
		if err := req.Validate(20 * time.Second); err != nil {
			t.Fatalf("%s: Validate() = %v", testCase.Name, err)
		}
		if req.Options.Width != 760 || req.Options.Height <= 0 || req.Options.DeviceScaleFactor != 2 ||
			req.Options.WaitUntil == "" || req.Options.WaitSelector != "#ready" ||
			!req.Options.OmitBackground || req.Options.CaptureSelector != ".card" {
			t.Fatalf("%s: options = %+v, want 760 px DPR2 capture .card waiting #ready", testCase.Name, req.Options)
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

		casePath := filepath.Join(tempDir, fmt.Sprintf("batch1-%02d.html", index))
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
		geometry, err := chromedp.Run(pageCtx, chromedp.Evaluate[batch1CardGeometry](batch1CardGeometryExpression))
		if err != nil {
			t.Fatalf("%s: measure card: %v", testCase.Name, err)
		}
		geometry.Name = testCase.Name
		geometry.ViewportWidth = float64(req.Options.Width)
		geometry.ViewportHeight = float64(req.Options.Height)
		geometry.ExpectedHeight = float64(req.Options.Height)
		geometry.ExpectedWidth = float64(req.Options.Width)
		geometries = append(geometries, geometry)
		assertBatch1CardGeometry(t, geometry)
		t.Logf("%s saved=%s bytes=%d png=%dx%d card=%.1fx%.1f rows=%d stats=%d fates=%d",
			testCase.Name, outputPath, len(rendered), decoded.Width, decoded.Height,
			geometry.Card.Width, geometry.Card.Height, len(geometry.Rows), len(geometry.Stats), len(geometry.Fates))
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
	t.Logf("rendered %d Batch 1 cards at %s", len(geometries), outputDir)
}

func assertBatch1CardGeometry(t *testing.T, geometry batch1CardGeometry) {
	t.Helper()
	if difference(geometry.Card.Width, geometry.ExpectedWidth) > 0.5 {
		t.Errorf("%s: .card width = %.2f, want %.2f", geometry.Name, geometry.Card.Width, geometry.ExpectedWidth)
	}
	if difference(geometry.Card.Height, geometry.ExpectedHeight) > 0.5 {
		t.Errorf("%s: .card height = %.2f, want model height %.2f", geometry.Name, geometry.Card.Height, geometry.ExpectedHeight)
	}
	if geometry.HorizontalOverflow || geometry.DocumentScrollWidth > geometry.ViewportWidth+0.5 {
		t.Errorf("%s: horizontal overflow scrollWidth=%.2f viewport=%.2f", geometry.Name, geometry.DocumentScrollWidth, geometry.ViewportWidth)
	}
	if geometry.DocumentScrollHeight > geometry.ExpectedHeight+1 {
		t.Errorf("%s: document scrollHeight=%.2f exceeds height %.2f", geometry.Name, geometry.DocumentScrollHeight, geometry.ExpectedHeight)
	}
	if geometry.FooterBottom > geometry.ExpectedHeight+0.5 || geometry.FooterBottom <= 0 {
		t.Errorf("%s: footer bottom=%.2f out of bounds (height %.2f)", geometry.Name, geometry.FooterBottom, geometry.ExpectedHeight)
	}
	if geometry.InlineStyleCount != 0 {
		t.Errorf("%s: inline style attributes = %d, want 0", geometry.Name, geometry.InlineStyleCount)
	}
	switch {
	case strings.HasPrefix(geometry.Name, "rhythmsign-"):
		if len(geometry.Fates) != 2 {
			t.Errorf("%s: fate cards = %d, want 2", geometry.Name, len(geometry.Fates))
		}
		for index, fate := range geometry.Fates {
			if difference(fate.Height, 88) > 0.5 {
				t.Errorf("%s: fate %d height = %.2f, want 88", geometry.Name, index+1, fate.Height)
			}
		}
		if difference(geometry.ScorePanel.Height, 168) > 0.5 {
			t.Errorf("%s: score panel height = %.2f, want 168", geometry.Name, geometry.ScorePanel.Height)
		}
		if difference(geometry.Note.Height, 46) > 0.5 {
			t.Errorf("%s: note height = %.2f, want 46", geometry.Name, geometry.Note.Height)
		}
		if !strings.Contains(geometry.MeterClass, "lv") {
			t.Errorf("%s: meter class = %q, want lvN", geometry.Name, geometry.MeterClass)
		}
		if !batch1ScorePattern.MatchString(strings.TrimSpace(geometry.ScoreText)) {
			t.Errorf("%s: score text = %q, want 0..100", geometry.Name, geometry.ScoreText)
		}
	case strings.HasPrefix(geometry.Name, "bakery-help-"):
		if len(geometry.Rows) != 4 {
			t.Errorf("%s: help rows = %d, want 4", geometry.Name, len(geometry.Rows))
		}
		for index, row := range geometry.Rows {
			if difference(row.Height, 56) > 0.5 {
				t.Errorf("%s: help row %d height = %.2f, want 56", geometry.Name, index+1, row.Height)
			}
		}
	case strings.HasPrefix(geometry.Name, "bakery-record-"):
		if len(geometry.Stats) != 3 {
			t.Errorf("%s: record stats = %d, want 3", geometry.Name, len(geometry.Stats))
		}
		for index, stat := range geometry.Stats {
			if difference(stat.Height, 104) > 0.5 {
				t.Errorf("%s: stat %d height = %.2f, want 104", geometry.Name, index+1, stat.Height)
			}
		}
		if difference(geometry.Notice.Height, 66) > 0.5 {
			t.Errorf("%s: notice height = %.2f, want 66", geometry.Name, geometry.Notice.Height)
		}
	case strings.HasPrefix(geometry.Name, "bakery-board-"):
		if len(geometry.Rows) != 6 {
			t.Errorf("%s: board rows = %d, want 6", geometry.Name, len(geometry.Rows))
		}
		for index, row := range geometry.Rows {
			if difference(row.Height, 56) > 0.5 {
				t.Errorf("%s: board row %d height = %.2f, want 56", geometry.Name, index+1, row.Height)
			}
		}
		if geometry.SelfRows != 1 {
			t.Errorf("%s: self rows = %d, want 1", geometry.Name, geometry.SelfRows)
		}
	}
}
