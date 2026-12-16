package renderer

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

type deerGeometryRect struct {
	Top    float64 `json:"top"`
	Bottom float64 `json:"bottom"`
	Left   float64 `json:"left"`
	Right  float64 `json:"right"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type deerPageGeometry struct {
	Name                 string             `json:"name"`
	ViewportWidth        float64            `json:"viewportWidth"`
	ViewportHeight       float64            `json:"viewportHeight"`
	Container            deerGeometryRect   `json:"container"`
	Stats                []deerGeometryRect `json:"stats"`
	Weekdays             deerGeometryRect   `json:"weekdays"`
	Weeks                deerGeometryRect   `json:"weeks"`
	Summary              deerGeometryRect   `json:"summary"`
	LastRow              deerGeometryRect   `json:"lastRow"`
	Usage                deerGeometryRect   `json:"usage"`
	Footer               deerGeometryRect   `json:"footer"`
	Names                []deerGeometryRect `json:"names"`
	Values               []deerGeometryRect `json:"values"`
	WeekColumns          []string           `json:"weekColumns"`
	TodayCells           int                `json:"todayCells"`
	Medals               []string           `json:"medals"`
	CountLabels          []string           `json:"countLabels"`
	DocumentScrollHeight float64            `json:"documentScrollHeight"`
	DocumentScrollWidth  float64            `json:"documentScrollWidth"`
}

func TestDeerCardGeometry(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	requestsPath := os.Getenv("RENDER_SMOKE_DEER_REQUESTS")
	outputPath := os.Getenv("RENDER_SMOKE_DEER_GEOMETRY_OUTPUT")
	if executable == "" || requestsPath == "" || outputPath == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM, RENDER_SMOKE_DEER_REQUESTS and RENDER_SMOKE_DEER_GEOMETRY_OUTPUT to measure deer geometry")
	}
	payload, err := os.ReadFile(requestsPath)
	if err != nil {
		t.Fatalf("read deer requests: %v", err)
	}
	var cases []struct {
		Name    string      `json:"name"`
		Request api.Request `json:"request"`
	}
	if err := json.Unmarshal(payload, &cases); err != nil {
		t.Fatalf("decode deer requests: %v", err)
	}
	if len(cases) != 12 {
		t.Fatalf("deer case count = %d, want 12", len(cases))
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(executable), chromedp.DisableGPU)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancelAlloc()
	pageCtx, cancelPage := chromedp.NewContext(allocCtx)
	defer cancelPage()

	geometries := make([]deerPageGeometry, 0, len(cases))
	tempDir := t.TempDir()
	for index, testCase := range cases {
		width := testCase.Request.Options.Width
		height := testCase.Request.Options.Height
		if width != 700 || height <= 0 {
			t.Fatalf("%s viewport = %dx%d", testCase.Name, width, height)
		}
		casePath := filepath.Join(tempDir, fmt.Sprintf("deer-%02d.html", index))
		if err := os.WriteFile(casePath, []byte(testCase.Request.HTML), 0o644); err != nil {
			t.Fatal(err)
		}
		cardURL := "file:///" + filepath.ToSlash(casePath)
		if err := chromedp.Do(pageCtx,
			chromedp.EmulateViewport(int64(width), int64(height)),
			chromedp.Navigate(cardURL),
			chromedp.WaitReady(chromedp.CSS("#ready")),
		); err != nil {
			t.Fatalf("%s: load card: %v", testCase.Name, err)
		}
		geometry, err := chromedp.Run(pageCtx, chromedp.Evaluate[deerPageGeometry](deerGeometryExpression))
		if err != nil {
			t.Fatalf("%s: measure card: %v", testCase.Name, err)
		}
		geometry.Name = testCase.Name
		geometry.ViewportWidth = float64(width)
		geometry.ViewportHeight = float64(height)
		geometries = append(geometries, geometry)
		assertDeerGeometry(t, geometry)
	}

	encoded, err := json.MarshalIndent(geometries, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outputPath, append(encoded, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("measured %d deer cards at %s", len(geometries), outputPath)
}

func assertDeerGeometry(t *testing.T, geometry deerPageGeometry) {
	t.Helper()
	if geometry.DocumentScrollHeight > geometry.ViewportHeight+1 {
		t.Errorf("%s: scroll height %.2f exceeds viewport %.2f", geometry.Name, geometry.DocumentScrollHeight, geometry.ViewportHeight)
	}
	if geometry.DocumentScrollWidth > geometry.ViewportWidth+1 {
		t.Errorf("%s: scroll width %.2f exceeds viewport %.2f", geometry.Name, geometry.DocumentScrollWidth, geometry.ViewportWidth)
	}
	if geometry.Container.Top != 24 || geometry.Container.Left != 24 || geometry.Container.Right != 676 {
		t.Errorf("%s: container edges = %.2f,%.2f,%.2f, want 24,24,676", geometry.Name, geometry.Container.Top, geometry.Container.Left, geometry.Container.Right)
	}
	if geometry.Footer.Bottom > geometry.Container.Bottom-19.5 {
		t.Errorf("%s: footer bottom %.2f crosses container padding %.2f", geometry.Name, geometry.Footer.Bottom, geometry.Container.Bottom)
	}
	isCalendar := strings.HasPrefix(geometry.Name, "deer-calendar-") || strings.HasPrefix(geometry.Name, "deer-help-")
	if isCalendar {
		assertDeerCalendarGeometry(t, geometry)
		return
	}
	if gap := geometry.Usage.Top - geometry.LastRow.Bottom; gap < 13.9 || gap > 14.1 {
		t.Errorf("%s: rows-to-usage gap = %.2f, want 14px", geometry.Name, gap)
	}
	if gap := geometry.Footer.Top - geometry.Usage.Bottom; gap < 13.9 || gap > 14.1 {
		t.Errorf("%s: usage-to-footer gap = %.2f, want 14px", geometry.Name, gap)
	}
	for index, name := range geometry.Names {
		if index < len(geometry.Values) && name.Right > geometry.Values[index].Left {
			t.Errorf("%s row %d name overlaps value", geometry.Name, index+1)
		}
	}
	if strings.HasPrefix(geometry.Name, "deer-board-") {
		for _, want := range []string{"top1", "top2", "top3"} {
			found := false
			for _, medal := range geometry.Medals {
				if strings.Contains(medal, want) {
					found = true
				}
			}
			if !found {
				t.Errorf("%s: missing %s medal", geometry.Name, want)
			}
		}
	}
}

func assertDeerCalendarGeometry(t *testing.T, geometry deerPageGeometry) {
	t.Helper()
	if len(geometry.Stats) != 3 {
		t.Errorf("%s: stat blocks = %d, want 3", geometry.Name, len(geometry.Stats))
	}
	if geometry.TodayCells != 1 {
		t.Errorf("%s: today cells = %d, want 1", geometry.Name, geometry.TodayCells)
	}
	for index, columns := range geometry.WeekColumns {
		if got := len(strings.Fields(columns)); got != 7 {
			t.Errorf("%s week %d columns = %d, want 7", geometry.Name, index+1, got)
		}
	}
	if gap := geometry.Summary.Top - geometry.Weeks.Bottom; gap < 13.9 || gap > 14.1 {
		t.Errorf("%s: weeks-to-summary gap = %.2f, want 14px", geometry.Name, gap)
	}
	if gap := geometry.Footer.Top - geometry.Summary.Bottom; gap < 13.9 || gap > 14.1 {
		t.Errorf("%s: summary-to-footer gap = %.2f, want 14px", geometry.Name, gap)
	}
	if geometry.Name == "deer-calendar-normal" {
		joined := strings.Join(geometry.CountLabels, ",")
		if !strings.Contains(joined, "✓") || !strings.Contains(joined, "x2") {
			t.Errorf("%s: single/multi-count labels = %q", geometry.Name, joined)
		}
	}
}

const deerGeometryExpression = `(() => {
  const rect = (element) => {
    if (!element) return {top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0};
    const box = element.getBoundingClientRect();
    return {top: box.top, bottom: box.bottom, left: box.left, right: box.right, width: box.width, height: box.height};
  };
  return {
    container: rect(document.querySelector('.container')),
    stats: Array.from(document.querySelectorAll('.stat')).map(rect),
    weekdays: rect(document.querySelector('.weekdays')),
    weeks: rect(document.querySelector('.weeks')),
    summary: rect(document.querySelector('.summary')),
    lastRow: rect(document.querySelector('.row:last-child')),
    usage: rect(document.querySelector('.usage')),
    footer: rect(document.querySelector('.footer')),
    names: Array.from(document.querySelectorAll('.row .name')).map(rect),
    values: Array.from(document.querySelectorAll('.row .total, .row .id')).map(rect),
    weekColumns: Array.from(document.querySelectorAll('.week')).map((element) => getComputedStyle(element).gridTemplateColumns),
    todayCells: document.querySelectorAll('.cell.today').length,
    medals: Array.from(document.querySelectorAll('.rank')).map((element) => element.className),
    countLabels: Array.from(document.querySelectorAll('.count')).map((element) => element.textContent.trim()),
    documentScrollHeight: document.documentElement.scrollHeight,
    documentScrollWidth: document.documentElement.scrollWidth
  };
})()`
