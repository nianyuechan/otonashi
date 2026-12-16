package renderer

// Env-gated real-browser verification for the minigames cards (help, blackjack
// playing/settled, seecolor 2x2/5x5/8x8 grids and the color board): renders
// exported requests with one local Chromium, saves every PNG and compares the
// DOM .card height, 2x PNG height and fixed block heights against the model.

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

type minigamesRect struct {
	Top    float64 `json:"top"`
	Bottom float64 `json:"bottom"`
	Left   float64 `json:"left"`
	Right  float64 `json:"right"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type minigamesCardGeometry struct {
	Name                 string          `json:"name"`
	TableRows            []minigamesRect `json:"tableRows"`
	TableNote            minigamesRect   `json:"tableNote"`
	TableCards           int             `json:"tableCards"`
	ActiveRows           int             `json:"activeRows"`
	WinnerRows           int             `json:"winnerRows"`
	ViewportWidth        float64         `json:"viewportWidth"`
	ViewportHeight       float64         `json:"viewportHeight"`
	Card                 minigamesRect   `json:"card"`
	Glass                minigamesRect   `json:"glass"`
	Rows                 []minigamesRect `json:"rows"`
	Tiles                []minigamesRect `json:"tiles"`
	Grid                 minigamesRect   `json:"grid"`
	Stage                minigamesRect   `json:"stage"`
	StageBackground      string          `json:"stageBackground"`
	HandBlocks           []minigamesRect `json:"handBlocks"`
	Status               minigamesRect   `json:"status"`
	PcardFace            int             `json:"pcardFace"`
	PcardBack            int             `json:"pcardBack"`
	SelfRows             int             `json:"selfRows"`
	GridClass            string          `json:"gridClass"`
	FooterBottom         float64         `json:"footerBottom"`
	DocumentScrollHeight float64         `json:"documentScrollHeight"`
	DocumentScrollWidth  float64         `json:"documentScrollWidth"`
	HorizontalOverflow   bool            `json:"horizontalOverflow"`
	InlineStyleCount     int             `json:"inlineStyleCount"`
	ExpectedHeight       float64         `json:"expectedHeight"`
	ExpectedWidth        float64         `json:"expectedWidth"`
}

const minigamesCardGeometryExpression = `(() => {
  const rect = (el) => {
    if (!el) return {top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0};
    const box = el.getBoundingClientRect();
    return {top: box.top, bottom: box.bottom, left: box.left, right: box.right, width: box.width, height: box.height};
  };
  const rows = Array.from(document.querySelectorAll('.rows .row')).map(rect);
  const tiles = Array.from(document.querySelectorAll('.color-grid .tile')).map(rect);
  const grid = document.querySelector('.color-grid');
  const stage = document.querySelector('.color-stage');
  const handBlocks = Array.from(document.querySelectorAll('.hand-block')).map(rect);
  const status = document.querySelector('.bj-status');
  const tableRows = Array.from(document.querySelectorAll('.table-rows .trow')).map(rect);
  const tableNote = document.querySelector('.table-note');
  const footer = document.querySelector('.footer');
  return {
    card: rect(document.querySelector('.card')),
    tableRows: tableRows,
    tableNote: rect(tableNote),
    tableCards: document.querySelectorAll('.table-rows .tcard').length,
    activeRows: document.querySelectorAll('.table-rows .trow.active').length,
    winnerRows: document.querySelectorAll('.table-rows .trow.winner').length,
    glass: rect(document.querySelector('.glass')),
    rows: rows,
    tiles: tiles,
    grid: rect(grid),
    stage: rect(stage),
    stageBackground: stage ? getComputedStyle(stage).backgroundColor : '',
    handBlocks: handBlocks,
    status: rect(status),
    pcardFace: document.querySelectorAll('.pcard.face').length,
    pcardBack: document.querySelectorAll('.pcard.back').length,
    selfRows: document.querySelectorAll('.rows .row.self').length,
    gridClass: grid ? grid.className : '',
    footerBottom: footer ? rect(footer).bottom : 0,
    documentScrollHeight: document.documentElement.scrollHeight,
    documentScrollWidth: document.documentElement.scrollWidth,
    horizontalOverflow: document.documentElement.scrollWidth > window.innerWidth + 1,
    inlineStyleCount: document.querySelectorAll('[style]').length
  };
})()`

var minigamesGridModels = map[int]struct {
	gridHeight float64
	tileSize   float64
}{
	2:  {248, 120},
	3:  {316, 100},
	4:  {368, 86},
	5:  {402, 74},
	6:  {424, 64},
	7:  {454, 58},
	8:  {456, 50},
	9:  {498, 50},
	10: {525, 48},
	11: {545, 45},
	12: {571, 43},
	13: {581, 41},
	14: {598, 39},
	15: {626, 38},
	16: {636, 36},
}

// TestChromedpMinigamesCards renders captured minigames card requests. Enable
// with RENDER_SMOKE_CHROMIUM, RENDER_SMOKE_MINIGAMES_REQUESTS and
// RENDER_SMOKE_MINIGAMES_OUTPUT; RENDER_SMOKE_MINIGAMES_GEOMETRY optionally
// writes the geometry JSON.
func TestChromedpMinigamesCards(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	requestsPath := os.Getenv("RENDER_SMOKE_MINIGAMES_REQUESTS")
	outputDir := os.Getenv("RENDER_SMOKE_MINIGAMES_OUTPUT")
	geometryPath := os.Getenv("RENDER_SMOKE_MINIGAMES_GEOMETRY")
	if executable == "" || requestsPath == "" || outputDir == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM, RENDER_SMOKE_MINIGAMES_REQUESTS and RENDER_SMOKE_MINIGAMES_OUTPUT to render minigames cards")
	}
	var cases []struct {
		Name    string      `json:"name"`
		Request api.Request `json:"request"`
	}
	for _, path := range filepath.SplitList(requestsPath) {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read minigames requests %s: %v", path, err)
		}
		var part []struct {
			Name    string      `json:"name"`
			Request api.Request `json:"request"`
		}
		if err := json.Unmarshal(raw, &part); err != nil {
			t.Fatalf("decode minigames requests %s: %v", path, err)
		}
		cases = append(cases, part...)
	}
	if len(cases) == 0 {
		t.Fatal("no minigames render requests to render")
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
	geometries := make([]minigamesCardGeometry, 0, len(cases))
	for index, testCase := range cases {
		testCase := testCase
		if strings.TrimSpace(testCase.Name) == "" || filepath.Base(testCase.Name) != testCase.Name || strings.ContainsAny(testCase.Name, `/\`) {
			t.Fatalf("unsafe minigames case name %q", testCase.Name)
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
		casePath := filepath.Join(tempDir, fmt.Sprintf("minigames-%02d.html", index))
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
		geometry, err := chromedp.Run(pageCtx, chromedp.Evaluate[minigamesCardGeometry](minigamesCardGeometryExpression))
		if err != nil {
			t.Fatalf("%s: measure card: %v", testCase.Name, err)
		}
		geometry.Name = testCase.Name
		geometry.ViewportWidth = float64(req.Options.Width)
		geometry.ViewportHeight = float64(req.Options.Height)
		geometry.ExpectedHeight = float64(req.Options.Height)
		geometry.ExpectedWidth = float64(req.Options.Width)
		geometries = append(geometries, geometry)
		assertMinigamesCardGeometry(t, geometry)
		t.Logf("%s saved=%s bytes=%d png=%dx%d card=%.1fx%.1f rows=%d tiles=%d hands=%d",
			testCase.Name, outputPath, len(rendered), decoded.Width, decoded.Height,
			geometry.Card.Width, geometry.Card.Height, len(geometry.Rows), len(geometry.Tiles), len(geometry.HandBlocks))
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
	t.Logf("rendered %d minigames cards at %s", len(geometries), outputDir)
}

func assertMinigamesCardGeometry(t *testing.T, geometry minigamesCardGeometry) {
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
	case geometry.Name == "minigames-help":
		if len(geometry.Rows) != 4 {
			t.Errorf("%s: help rows = %d, want 4", geometry.Name, len(geometry.Rows))
		}
		for index, row := range geometry.Rows {
			if difference(row.Height, 56) > 0.5 {
				t.Errorf("%s: help row %d height = %.2f, want 56", geometry.Name, index+1, row.Height)
			}
		}
	case strings.HasPrefix(geometry.Name, "bj-table-"):
		wantRows, wantCards, wantActive, wantWinners := 0, 0, 0, 0
		wantDealerFace, wantDealerBack := 1, 1
		switch geometry.Name {
		case "bj-table-playing-hero":
			wantRows, wantCards, wantActive = 4, 8, 1
		case "bj-table-6-settle-hero":
			wantRows, wantCards, wantWinners = 6, 16, 3
			wantDealerFace, wantDealerBack = 2, 0
		case "bj-table-nohero":
			wantRows, wantCards, wantActive = 4, 8, 1
		default:
			t.Fatalf("%s: unexpected multiplayer table case", geometry.Name)
		}
		if len(geometry.HandBlocks) != 1 {
			t.Errorf("%s: dealer hand blocks = %d, want 1", geometry.Name, len(geometry.HandBlocks))
		} else if difference(geometry.HandBlocks[0].Height, 146) > 0.5 {
			t.Errorf("%s: dealer hand block height = %.2f, want 146", geometry.Name, geometry.HandBlocks[0].Height)
		}
		if geometry.PcardFace != wantDealerFace || geometry.PcardBack != wantDealerBack {
			t.Errorf("%s: dealer face/back = %d/%d, want %d/%d", geometry.Name, geometry.PcardFace, geometry.PcardBack, wantDealerFace, wantDealerBack)
		}
		if len(geometry.TableRows) != wantRows {
			t.Errorf("%s: table rows = %d, want %d", geometry.Name, len(geometry.TableRows), wantRows)
		}
		for index, row := range geometry.TableRows {
			if difference(row.Height, 68) > 0.5 {
				t.Errorf("%s: table row %d height = %.2f, want 68", geometry.Name, index+1, row.Height)
			}
		}
		if geometry.TableCards != wantCards {
			t.Errorf("%s: table cards = %d, want %d", geometry.Name, geometry.TableCards, wantCards)
		}
		if geometry.ActiveRows != wantActive {
			t.Errorf("%s: active rows = %d, want %d", geometry.Name, geometry.ActiveRows, wantActive)
		}
		if geometry.WinnerRows != wantWinners {
			t.Errorf("%s: winner rows = %d, want %d", geometry.Name, geometry.WinnerRows, wantWinners)
		}
		if difference(geometry.TableNote.Height, 66) > 0.5 {
			t.Errorf("%s: table note height = %.2f, want 66", geometry.Name, geometry.TableNote.Height)
		}
	case strings.HasPrefix(geometry.Name, "blackjack-"):
		if len(geometry.HandBlocks) != 2 {
			t.Errorf("%s: hand blocks = %d, want 2", geometry.Name, len(geometry.HandBlocks))
		}
		for index, block := range geometry.HandBlocks {
			if difference(block.Height, 146) > 0.5 {
				t.Errorf("%s: hand block %d height = %.2f, want 146 (2 cards)", geometry.Name, index+1, block.Height)
			}
		}
		if difference(geometry.Status.Height, 66) > 0.5 {
			t.Errorf("%s: status height = %.2f, want 66", geometry.Name, geometry.Status.Height)
		}
		if geometry.Name == "blackjack-playing-hero" {
			if geometry.PcardFace != 3 || geometry.PcardBack != 1 {
				t.Errorf("%s: face/back = %d/%d, want 3/1", geometry.Name, geometry.PcardFace, geometry.PcardBack)
			}
		} else if geometry.PcardFace != 4 || geometry.PcardBack != 0 {
			t.Errorf("%s: face/back = %d/%d, want 4/0", geometry.Name, geometry.PcardFace, geometry.PcardBack)
		}
	case strings.HasPrefix(geometry.Name, "seecolor-board-"):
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
	case strings.HasPrefix(geometry.Name, "seecolor-"):
		side := 0
		for _, field := range strings.Fields(geometry.GridClass) {
			if strings.HasPrefix(field, "grid-") {
				fmt.Sscanf(strings.TrimPrefix(field, "grid-"), "%d", &side)
			}
		}
		model, ok := minigamesGridModels[side]
		if !ok {
			t.Fatalf("%s: unexpected grid class %q", geometry.Name, geometry.GridClass)
		}
		if difference(geometry.Grid.Width, model.gridHeight) > 0.5 || difference(geometry.Grid.Height, model.gridHeight) > 0.5 {
			t.Errorf("%s: grid box = %.2fx%.2f, want %.0fx%.0f", geometry.Name, geometry.Grid.Width, geometry.Grid.Height, model.gridHeight, model.gridHeight)
		}
		if len(geometry.Tiles) != side*side {
			t.Errorf("%s: tiles = %d, want %d", geometry.Name, len(geometry.Tiles), side*side)
		}
		for index, tile := range geometry.Tiles {
			if difference(tile.Width, model.tileSize) > 0.5 || difference(tile.Height, model.tileSize) > 0.5 {
				t.Errorf("%s: tile %d size = %.2fx%.2f, want %.0fx%.0f", geometry.Name, index+1, tile.Width, tile.Height, model.tileSize, model.tileSize)
				break
			}
		}
		wantStage := model.gridHeight + 26
		if difference(geometry.Stage.Width, wantStage) > 0.5 || difference(geometry.Stage.Height, wantStage) > 0.5 {
			t.Errorf("%s: color-stage = %.2fx%.2f, want %.0fx%.0f", geometry.Name, geometry.Stage.Width, geometry.Stage.Height, wantStage, wantStage)
		}
		if geometry.Stage.Left < geometry.Glass.Left-0.5 || geometry.Stage.Right > geometry.Glass.Right+0.5 ||
			geometry.Stage.Top < geometry.Glass.Top-0.5 || geometry.Stage.Bottom > geometry.Glass.Bottom+0.5 {
			t.Errorf("%s: color-stage %.2f,%.2f..%.2f,%.2f escapes glass %.2f,%.2f..%.2f,%.2f",
				geometry.Name, geometry.Stage.Left, geometry.Stage.Top, geometry.Stage.Right, geometry.Stage.Bottom,
				geometry.Glass.Left, geometry.Glass.Top, geometry.Glass.Right, geometry.Glass.Bottom)
		}
		if difference(geometry.Grid.Left-geometry.Stage.Left, 13) > 0.5 || difference(geometry.Grid.Top-geometry.Stage.Top, 13) > 0.5 {
			t.Errorf("%s: grid offset inside stage = %.2f,%.2f, want 13,13", geometry.Name, geometry.Grid.Left-geometry.Stage.Left, geometry.Grid.Top-geometry.Stage.Top)
		}
		if geometry.StageBackground != "rgb(30, 34, 46)" {
			t.Errorf("%s: color-stage background = %q, want rgb(30, 34, 46)", geometry.Name, geometry.StageBackground)
		}
	}
}
