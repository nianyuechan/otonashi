package renderer

// This test measures the real DOM geometry of every captured help/menu card in
// a real Edge window. PNG dimensions prove the screenshot was taken at the right
// size; they say nothing about whether the glass layers, rows and footer line up
// or whether the height model under-reserved space. The assertions here fail on
// a layout regression instead of relying on a visual review alone.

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

type helpRect struct {
	Top    float64 `json:"top"`
	Bottom float64 `json:"bottom"`
	Left   float64 `json:"left"`
	Right  float64 `json:"right"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type helpPageGeometry struct {
	Name                 string     `json:"name"`
	ViewportWidth        float64    `json:"viewportWidth"`
	ViewportHeight       float64    `json:"viewportHeight"`
	Backdrop             helpRect   `json:"backdrop"`
	Container            helpRect   `json:"container"`
	Header               helpRect   `json:"header"`
	Stats                []helpRect `json:"stats"`
	Groups               []helpRect `json:"groups"`
	Rows                 []helpRect `json:"rows"`
	MainRows             []helpRect `json:"mainRows"`
	Icons                []helpRect `json:"icons"`
	TitleGaps            []float64  `json:"titleGaps"`
	Usage                helpRect   `json:"usage"`
	Footer               helpRect   `json:"footer"`
	ContainerScrollH     float64    `json:"containerScrollHeight"`
	ContainerClientH     float64    `json:"containerClientHeight"`
	DocumentScrollHeight float64    `json:"documentScrollHeight"`
	DocumentScrollWidth  float64    `json:"documentScrollWidth"`
	HorizontalOverflow   bool       `json:"horizontalOverflow"`
	ClippedTextElements  []string   `json:"clippedTextElements"`
}

func TestHelpCardGeometry(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	requestsPath := os.Getenv("RENDER_SMOKE_HELP_REQUESTS")
	outputPath := os.Getenv("RENDER_SMOKE_GEOMETRY_OUTPUT")
	if executable == "" || requestsPath == "" || outputPath == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM, RENDER_SMOKE_HELP_REQUESTS and RENDER_SMOKE_GEOMETRY_OUTPUT to measure real help geometry")
	}
	payload, err := os.ReadFile(requestsPath)
	if err != nil {
		t.Fatalf("read help requests: %v", err)
	}
	var cases []struct {
		Name    string      `json:"name"`
		Request api.Request `json:"request"`
	}
	if err := json.Unmarshal(payload, &cases); err != nil {
		t.Fatalf("decode help requests: %v", err)
	}
	if len(cases) == 0 {
		t.Fatal("no help render requests to measure")
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(executable), chromedp.DisableGPU)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancelAlloc()
	pageCtx, cancelPage := chromedp.NewContext(allocCtx)
	defer cancelPage()

	geometries := make([]helpPageGeometry, 0, len(cases))
	tempDir := t.TempDir()
	for index, testCase := range cases {
		testCase := testCase
		if strings.TrimSpace(testCase.Name) == "" {
			t.Fatalf("help case has no name")
		}
		width := testCase.Request.Options.Width
		height := testCase.Request.Options.Height
		if width <= 0 || height <= 0 {
			t.Fatalf("%s viewport = %dx%d", testCase.Name, width, height)
		}
		// The 700 px poster embeds several data-URI images and is larger than
		// Chromium's data: URL limit, so navigate a local file instead. All assets
		// remain embedded in the HTML; the page needs no network access.
		casePath := filepath.Join(tempDir, fmt.Sprintf("help-%02d.html", index))
		if err := os.WriteFile(casePath, []byte(testCase.Request.HTML), 0o644); err != nil {
			t.Fatalf("%s: write card: %v", testCase.Name, err)
		}
		cardURL := "file:///" + filepath.ToSlash(casePath)
		err := chromedp.Do(pageCtx,
			chromedp.EmulateViewport(int64(width), int64(height)),
			chromedp.Navigate(cardURL),
			chromedp.WaitReady(chromedp.CSS("#ready")),
		)
		if err != nil {
			t.Fatalf("%s: load card: %v", testCase.Name, err)
		}
		geometry, err := chromedp.Run(pageCtx, chromedp.Evaluate[helpPageGeometry](helpGeometryExpression))
		if err != nil {
			t.Fatalf("%s: measure card: %v", testCase.Name, err)
		}
		geometry.Name = testCase.Name
		geometry.ViewportWidth = float64(width)
		geometry.ViewportHeight = float64(height)
		geometries = append(geometries, geometry)
		assertHelpGeometry(t, geometry)
	}

	encoded, err := json.MarshalIndent(geometries, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outputPath, append(encoded, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("measured %d help cards at %s", len(geometries), outputPath)
}

func assertHelpGeometry(t *testing.T, geometry helpPageGeometry) {
	t.Helper()
	// The rounded picture layer is the 700x(viewport-48) poster canvas at 24,24.
	if dimensionDiff(geometry.Backdrop.Left, 24) > 0.5 || dimensionDiff(geometry.Backdrop.Top, 24) > 0.5 {
		t.Errorf("%s: backdrop offset = %.2f,%.2f, want 24,24",
			geometry.Name, geometry.Backdrop.Left, geometry.Backdrop.Top)
	}
	if dimensionDiff(geometry.Backdrop.Width, geometry.ViewportWidth-48) > 1 {
		t.Errorf("%s: backdrop width = %.2f, want %.2f", geometry.Name,
			geometry.Backdrop.Width, geometry.ViewportWidth-48)
	}
	if dimensionDiff(geometry.Backdrop.Bottom, geometry.ViewportHeight-24) > 0.5 {
		t.Errorf("%s: backdrop bottom = %.2f, want %.2f", geometry.Name,
			geometry.Backdrop.Bottom, geometry.ViewportHeight-24)
	}
	// The glass sheet must sit inside the screenshot: an underestimated height
	// model would grow it past the viewport and clip the footer.
	if geometry.Container.Top < 23.5 || geometry.Container.Top > 24.5 {
		t.Errorf("%s: container top = %.2f, want 24", geometry.Name, geometry.Container.Top)
	}
	if geometry.Container.Height > geometry.ViewportHeight-48+0.5 {
		t.Errorf("%s: container height = %.2f exceeds the %.2f px poster canvas",
			geometry.Name, geometry.Container.Height, geometry.ViewportHeight-48)
	}
	if geometry.ContainerScrollH > geometry.ContainerClientH+1 {
		t.Errorf("%s: container content overflows by %.2f px", geometry.Name,
			geometry.ContainerScrollH-geometry.ContainerClientH)
	}
	if geometry.DocumentScrollHeight > geometry.ViewportHeight+1 {
		t.Errorf("%s: document scrollHeight = %.2f exceeds viewport %.2f",
			geometry.Name, geometry.DocumentScrollHeight, geometry.ViewportHeight)
	}
	if geometry.HorizontalOverflow || geometry.DocumentScrollWidth > geometry.ViewportWidth+0.5 {
		t.Errorf("%s: horizontal overflow, document scrollWidth=%.2f viewport width=%.2f",
			geometry.Name, geometry.DocumentScrollWidth, geometry.ViewportWidth)
	}
	// The header, stat strip, rows and footer share one 12 px content grid.
	if geometry.Header.Left < geometry.Container.Left+23.5 || geometry.Header.Right > geometry.Container.Right-23.5 {
		t.Errorf("%s: header spans %.2f..%.2f outside the container grid %.2f..%.2f", geometry.Name,
			geometry.Header.Left, geometry.Header.Right, geometry.Container.Left+24, geometry.Container.Right-24)
	}
	if len(geometry.Stats) != 3 {
		t.Errorf("%s: stat tiles = %d, want 3", geometry.Name, len(geometry.Stats))
	}
	for index, stat := range geometry.Stats {
		if stat.Height < 68 || stat.Height > 70 {
			t.Errorf("%s: stat %d height = %.2f, want 69", geometry.Name, index+1, stat.Height)
		}
		if dimensionDiff(stat.Left, geometry.Header.Left) > 0.5 && index == 0 {
			t.Errorf("%s: first stat left %.2f does not align with header %.2f",
				geometry.Name, stat.Left, geometry.Header.Left)
		}
	}
	for index, row := range geometry.Rows {
		if row.Height < 51.5 || row.Height > 52.5 {
			t.Errorf("%s: command row %d height = %.2f, want 52", geometry.Name, index+1, row.Height)
		}
		if row.Left < geometry.Container.Left+23.5 || row.Right > geometry.Container.Right-23.5 {
			t.Errorf("%s: command row %d spans %.2f..%.2f outside the content grid", geometry.Name,
				index+1, row.Left, row.Right)
		}
	}
	for index, row := range geometry.MainRows {
		if row.Height < 51.5 || row.Height > 52.5 {
			t.Errorf("%s: main entry %d height = %.2f, want 52", geometry.Name, index+1, row.Height)
		}
	}
	for index, icon := range geometry.Icons {
		if icon.Width < 31.5 || icon.Width > 32.5 || icon.Height < 31.5 || icon.Height > 32.5 {
			t.Errorf("%s: icon %d size = %.2fx%.2f, want 32x32", geometry.Name, index+1, icon.Width, icon.Height)
		}
	}
	for index, gap := range geometry.TitleGaps {
		if gap < 9.5 || gap > 10.5 {
			t.Errorf("%s: section %d title-to-row gap = %.2f, want 10", geometry.Name, index+1, gap)
		}
	}
	for index := 1; index < len(geometry.Groups); index++ {
		if geometry.Groups[index-1].Bottom > geometry.Groups[index].Top+0.5 {
			t.Errorf("%s: section %d overlaps section %d by %.2f px", geometry.Name, index,
				index+1, geometry.Groups[index-1].Bottom-geometry.Groups[index].Top)
		}
	}
	// The usage strip owns the notice, the back hint and the empty state; it may
	// never be pushed under the footer or outside the sheet.
	if geometry.Usage.Bottom > geometry.Footer.Top+0.5 {
		t.Errorf("%s: usage strip overlaps the footer by %.2f px", geometry.Name,
			geometry.Usage.Bottom-geometry.Footer.Top)
	}
	if geometry.Usage.Top < geometry.Header.Bottom {
		t.Errorf("%s: usage strip starts above the header bottom", geometry.Name)
	}
	if geometry.Footer.Bottom > geometry.ViewportHeight+0.5 {
		t.Errorf("%s: footer bottom %.2f exceeds the viewport %.2f",
			geometry.Name, geometry.Footer.Bottom, geometry.ViewportHeight)
	}
	if geometry.Footer.Bottom > geometry.Container.Bottom+0.5 {
		t.Errorf("%s: footer exceeds the container by %.2f px", geometry.Name,
			geometry.Footer.Bottom-geometry.Container.Bottom)
	}
	if geometry.Footer.Width < geometry.Container.Width-48.5 || geometry.Footer.Width > geometry.Container.Width-47.5 {
		t.Errorf("%s: footer width = %.2f, want container-48 = %.2f", geometry.Name,
			geometry.Footer.Width, geometry.Container.Width-48)
	}
	if len(geometry.ClippedTextElements) > 0 {
		t.Errorf("%s: text is clipped: %v", geometry.Name, geometry.ClippedTextElements)
	}
}

func dimensionDiff(left, right float64) float64 {
	if left > right {
		return left - right
	}
	return right - left
}

// helpGeometryExpression measures the glass-poster layout in CSS pixels. Rows are
// a fixed 52 px, icons 32 px, section headings keep a 10 px gap and every block
// shares the 12 px grid. Text ellipsis is horizontal by design, so only vertical
// clipping counts as a defect.
const helpGeometryExpression = `(() => {
  const rect = (element) => {
    if (!element) return {top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0};
    const box = element.getBoundingClientRect();
    return {top: box.top, bottom: box.bottom, left: box.left, right: box.right, width: box.width, height: box.height};
  };
  const backdrop = document.querySelector('.backdrop');
  const container = document.querySelector('.container');
  const header = document.querySelector('.header');
  const stats = Array.from(document.querySelectorAll('.stat'));
  const groups = Array.from(document.querySelectorAll('.section-title'));
  const rows = Array.from(document.querySelectorAll('.command-row'));
  const mainRows = Array.from(document.querySelectorAll('.main-row'));
  const icons = Array.from(document.querySelectorAll('.row .icon, .row .icon-img'));
  const usage = document.querySelector('.usage');
  const footer = document.querySelector('.footer');
  const titleGaps = groups.map((group) => {
    const rowsBox = group.nextElementSibling;
    const firstRow = rowsBox ? rowsBox.querySelector('.row') : null;
    return firstRow ? rect(firstRow).top - rect(group).bottom : 0;
  });
  const clipped = [];
  for (const node of Array.from(document.querySelectorAll('.row .name, .row .desc, .row .meta, .stat b, .stat span, .footer span, .usage p'))) {
    const box = rect(node);
    if (box.height === 0) continue;
    if (node.scrollHeight > box.height + 1 && node.scrollWidth <= node.clientWidth + 1) {
      clipped.push((node.className || node.tagName) + ':' + node.scrollHeight + '/' + box.height);
    }
  }
  return {
    backdrop: rect(backdrop),
    container: rect(container),
    header: rect(header),
    stats: stats.map(rect),
    groups: groups.map(rect),
    rows: rows.map(rect),
    mainRows: mainRows.map(rect),
    icons: icons.map(rect),
    titleGaps: titleGaps,
    usage: rect(usage),
    footer: rect(footer),
    containerScrollHeight: container.scrollHeight,
    containerClientHeight: container.clientHeight,
    documentScrollHeight: document.documentElement.scrollHeight,
    documentScrollWidth: document.documentElement.scrollWidth,
    horizontalOverflow: document.documentElement.scrollWidth > window.innerWidth + 1,
    clippedTextElements: clipped
  };
})()`
