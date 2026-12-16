package renderer

// Env-gated real-browser verification for the party cards (help, dice result,
// score/trivia boards and the long story collection card): renders the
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

type partyGeometryRect struct {
	Top    float64 `json:"top"`
	Bottom float64 `json:"bottom"`
	Left   float64 `json:"left"`
	Right  float64 `json:"right"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type partyCardGeometry struct {
	Name                 string              `json:"name"`
	ViewportWidth        float64             `json:"viewportWidth"`
	ViewportHeight       float64             `json:"viewportHeight"`
	Card                 partyGeometryRect   `json:"card"`
	Glass                partyGeometryRect   `json:"glass"`
	Rows                 []partyGeometryRect `json:"rows"`
	Opening              partyGeometryRect   `json:"opening"`
	Meta                 partyGeometryRect   `json:"meta"`
	Segments             []partyGeometryRect `json:"segments"`
	TextHeights          []float64           `json:"textHeights"`
	DiceCount            int                 `json:"diceCount"`
	SegCount             int                 `json:"segCount"`
	SummaryHeight        float64             `json:"summaryHeight"`
	FooterBottom         float64             `json:"footerBottom"`
	DocumentScrollHeight float64             `json:"documentScrollHeight"`
	DocumentScrollWidth  float64             `json:"documentScrollWidth"`
	HorizontalOverflow   bool                `json:"horizontalOverflow"`
	InlineStyleCount     int                 `json:"inlineStyleCount"`
	ExpectedHeight       float64             `json:"expectedHeight"`
	ExpectedWidth        float64             `json:"expectedWidth"`
}

const partyCardGeometryExpression = `(() => {
  const rect = (el) => {
    if (!el) return {top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0};
    const box = el.getBoundingClientRect();
    return {top: box.top, bottom: box.bottom, left: box.left, right: box.right, width: box.width, height: box.height};
  };
  const rows = Array.from(document.querySelectorAll('.rows .row')).map(rect);
  const segments = Array.from(document.querySelectorAll('.story-seg')).map(rect);
  const textHeights = Array.from(document.querySelectorAll('.story-text')).map((el) => rect(el).height);
  const opening = document.querySelector('.story-opening');
  const meta = document.querySelector('.story-meta');
  const summary = document.querySelector('.summary');
  const footer = document.querySelector('.footer');
  return {
    card: rect(document.querySelector('.card')),
    glass: rect(document.querySelector('.glass')),
    rows: rows,
    opening: rect(opening),
    meta: rect(meta),
    segments: segments,
    textHeights: textHeights,
    diceCount: document.querySelectorAll('.row .die').length,
    segCount: segments.length,
    summaryHeight: summary ? rect(summary).height : 0,
    footerBottom: footer ? rect(footer).bottom : 0,
    documentScrollHeight: document.documentElement.scrollHeight,
    documentScrollWidth: document.documentElement.scrollWidth,
    horizontalOverflow: document.documentElement.scrollWidth > window.innerWidth + 1,
    inlineStyleCount: document.querySelectorAll('[style]').length
  };
})()`

// TestChromedpPartyCards renders captured party card requests and measures the
// real DOM. Enable with RENDER_SMOKE_CHROMIUM, RENDER_SMOKE_PARTY_REQUESTS and
// RENDER_SMOKE_PARTY_OUTPUT; RENDER_SMOKE_PARTY_GEOMETRY optionally writes the
// measurement JSON.
func TestChromedpPartyCards(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	requestsPath := os.Getenv("RENDER_SMOKE_PARTY_REQUESTS")
	outputDir := os.Getenv("RENDER_SMOKE_PARTY_OUTPUT")
	geometryPath := os.Getenv("RENDER_SMOKE_PARTY_GEOMETRY")
	if executable == "" || requestsPath == "" || outputDir == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM, RENDER_SMOKE_PARTY_REQUESTS and RENDER_SMOKE_PARTY_OUTPUT to render party cards")
	}
	payload, err := os.ReadFile(requestsPath)
	if err != nil {
		t.Fatalf("read party requests: %v", err)
	}
	var cases []struct {
		Name    string      `json:"name"`
		Request api.Request `json:"request"`
	}
	if err := json.Unmarshal(payload, &cases); err != nil {
		t.Fatalf("decode party requests: %v", err)
	}
	if len(cases) == 0 {
		t.Fatal("no party render requests to render")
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
	geometries := make([]partyCardGeometry, 0, len(cases))

	for index, testCase := range cases {
		testCase := testCase
		if strings.TrimSpace(testCase.Name) == "" || filepath.Base(testCase.Name) != testCase.Name || strings.ContainsAny(testCase.Name, `/\`) {
			t.Fatalf("unsafe party case name %q", testCase.Name)
		}
		req := testCase.Request
		if err := req.Validate(20 * time.Second); err != nil {
			t.Fatalf("%s: Validate() = %v", testCase.Name, err)
		}
		if req.Options.Width != 760 || req.Options.DeviceScaleFactor != 2 || req.Options.CaptureSelector != ".card" ||
			req.Options.WaitSelector != "#ready" || req.Options.WaitUntil == "" || !req.Options.OmitBackground || req.Options.Height <= 0 {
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

		casePath := filepath.Join(tempDir, fmt.Sprintf("party-%02d.html", index))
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
		geometry, err := chromedp.Run(pageCtx, chromedp.Evaluate[partyCardGeometry](partyCardGeometryExpression))
		if err != nil {
			t.Fatalf("%s: measure card: %v", testCase.Name, err)
		}
		geometry.Name = testCase.Name
		geometry.ViewportWidth = float64(req.Options.Width)
		geometry.ViewportHeight = float64(req.Options.Height)
		geometry.ExpectedHeight = float64(req.Options.Height)
		geometry.ExpectedWidth = float64(req.Options.Width)
		geometries = append(geometries, geometry)
		assertPartyCardGeometry(t, geometry)
		t.Logf("%s saved=%s bytes=%d png=%dx%d card=%.1fx%.1f rows=%d segs=%d dice=%d",
			testCase.Name, outputPath, len(rendered), decoded.Width, decoded.Height,
			geometry.Card.Width, geometry.Card.Height, len(geometry.Rows), geometry.SegCount, geometry.DiceCount)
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
	t.Logf("rendered %d party cards at %s", len(geometries), outputDir)
}

func assertPartyCardGeometry(t *testing.T, geometry partyCardGeometry) {
	t.Helper()
	if difference(geometry.Card.Width, geometry.ExpectedWidth) > 0.5 {
		t.Errorf("%s: .card width = %.2f, want %.2f", geometry.Name, geometry.Card.Width, geometry.ExpectedWidth)
	}
	if difference(geometry.Card.Height, geometry.ExpectedHeight) > 0.5 {
		t.Errorf("%s: .card height = %.2f, want go model height %.2f", geometry.Name, geometry.Card.Height, geometry.ExpectedHeight)
	}
	if geometry.HorizontalOverflow || geometry.DocumentScrollWidth > geometry.ViewportWidth+0.5 {
		t.Errorf("%s: horizontal overflow scrollWidth=%.2f viewport=%.2f", geometry.Name, geometry.DocumentScrollWidth, geometry.ViewportWidth)
	}
	if geometry.DocumentScrollHeight > geometry.ExpectedHeight+1 {
		t.Errorf("%s: document scrollHeight=%.2f exceeds cardHeight %.2f", geometry.Name, geometry.DocumentScrollHeight, geometry.ExpectedHeight)
	}
	if geometry.FooterBottom > geometry.ExpectedHeight+0.5 || geometry.FooterBottom <= 0 {
		t.Errorf("%s: footer bottom=%.2f out of card bounds (height %.2f)", geometry.Name, geometry.FooterBottom, geometry.ExpectedHeight)
	}
	if geometry.InlineStyleCount != 0 {
		t.Errorf("%s: inline style attributes = %d, want 0", geometry.Name, geometry.InlineStyleCount)
	}
	switch {
	case strings.HasPrefix(geometry.Name, "help-"):
		if len(geometry.Rows) != 8 {
			t.Errorf("%s: help rows = %d, want 8", geometry.Name, len(geometry.Rows))
		}
		for index, row := range geometry.Rows {
			if difference(row.Height, 56) > 0.5 {
				t.Errorf("%s: help row %d height = %.2f, want 56", geometry.Name, index+1, row.Height)
			}
		}
		if geometry.DiceCount != 0 || geometry.SegCount != 0 {
			t.Errorf("%s: unexpected dice=%d segments=%d", geometry.Name, geometry.DiceCount, geometry.SegCount)
		}
	case strings.HasPrefix(geometry.Name, "dice-"):
		if len(geometry.Rows) != 6 {
			t.Errorf("%s: dice rows = %d, want 6", geometry.Name, len(geometry.Rows))
		}
		for index, row := range geometry.Rows {
			if difference(row.Height, 64) > 0.5 {
				t.Errorf("%s: dice row %d height = %.2f, want 64", geometry.Name, index+1, row.Height)
			}
		}
		if geometry.DiceCount != 30 {
			t.Errorf("%s: dice faces = %d, want 30", geometry.Name, geometry.DiceCount)
		}
	case strings.HasPrefix(geometry.Name, "score-"):
		wantRows := 0
		switch geometry.Name {
		case "score-guess":
			wantRows = 8
		case "score-trivia":
			wantRows = 10
		}
		if wantRows > 0 && len(geometry.Rows) != wantRows {
			t.Errorf("%s: score rows = %d, want %d", geometry.Name, len(geometry.Rows), wantRows)
		}
		for index, row := range geometry.Rows {
			if difference(row.Height, 56) > 0.5 {
				t.Errorf("%s: score row %d height = %.2f, want 56", geometry.Name, index+1, row.Height)
			}
		}
	case strings.HasPrefix(geometry.Name, "story-"):
		if geometry.SegCount != 10 || len(geometry.Segments) != 10 {
			t.Errorf("%s: story segments = %d, want 10", geometry.Name, geometry.SegCount)
		}
		if geometry.Opening.Height <= 0 || geometry.Meta.Height <= 0 {
			t.Errorf("%s: opening/meta missing (%.2f / %.2f)", geometry.Name, geometry.Opening.Height, geometry.Meta.Height)
		}
		if len(geometry.TextHeights) != 11 {
			t.Errorf("%s: story text blocks = %d, want 11 (opening + 10 segments)", geometry.Name, len(geometry.TextHeights))
		}
		for index, height := range geometry.TextHeights {
			if height < 24 {
				t.Errorf("%s: story text %d height = %.2f, want at least one 24 px line", geometry.Name, index, height)
			}
		}
		for index, segment := range geometry.Segments {
			if segment.Height <= 46 {
				t.Errorf("%s: story segment %d height = %.2f, want > 46", geometry.Name, index+1, segment.Height)
			}
		}
		if geometry.Meta.Bottom > geometry.ExpectedHeight+0.5 {
			t.Errorf("%s: story meta bottom=%.2f exceeds card height %.2f", geometry.Name, geometry.Meta.Bottom, geometry.ExpectedHeight)
		}
	}
}
