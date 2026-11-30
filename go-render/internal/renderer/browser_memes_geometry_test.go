package renderer

// This test measures the real DOM geometry of the 土块 meme list cards. PNG
// dimensions only prove the viewport size; they cannot show whether the footer
// and the usage block were clipped by a too-small height model, which is exactly
// what the first version of the card did. The assertions here fail on that
// regression and dump the measured geometry for calibration.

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

type memeRect struct {
	Top    float64 `json:"top"`
	Bottom float64 `json:"bottom"`
	Left   float64 `json:"left"`
	Right  float64 `json:"right"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type memePageGeometry struct {
	Name                 string     `json:"name"`
	ViewportWidth        float64    `json:"viewportWidth"`
	ViewportHeight       float64    `json:"viewportHeight"`
	Container            memeRect   `json:"container"`
	Footer               memeRect   `json:"footer"`
	Stats                memeRect   `json:"stats"`
	Entries              []memeRect `json:"entries"`
	Groups               []memeRect `json:"groups"`
	UsageItems           []memeRect `json:"usageItems"`
	SectionTitles        []memeRect `json:"sectionTitles"`
	DocumentScrollHeight float64    `json:"documentScrollHeight"`
	DocumentScrollWidth  float64    `json:"documentScrollWidth"`
	HorizontalOverflow   bool       `json:"horizontalOverflow"`
}

func TestMemeListCardGeometry(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	requestsPath := os.Getenv("RENDER_SMOKE_MEMES_REQUESTS")
	outputPath := os.Getenv("RENDER_SMOKE_MEMES_GEOMETRY_OUTPUT")
	if executable == "" || requestsPath == "" || outputPath == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM, RENDER_SMOKE_MEMES_REQUESTS and RENDER_SMOKE_MEMES_GEOMETRY_OUTPUT to measure real meme list geometry")
	}
	payload, err := os.ReadFile(requestsPath)
	if err != nil {
		t.Fatalf("read meme requests: %v", err)
	}
	var cases []struct {
		Name    string      `json:"name"`
		Request api.Request `json:"request"`
	}
	if err := json.Unmarshal(payload, &cases); err != nil {
		t.Fatalf("decode meme requests: %v", err)
	}
	if len(cases) == 0 {
		t.Fatal("no meme render requests to measure")
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(executable), chromedp.DisableGPU)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancelAlloc()
	pageCtx, cancelPage := chromedp.NewContext(allocCtx)
	defer cancelPage()

	geometries := make([]memePageGeometry, 0, len(cases))
	tempDir := t.TempDir()
	for index, testCase := range cases {
		if strings.TrimSpace(testCase.Name) == "" {
			t.Fatal("meme case has no name")
		}
		width := testCase.Request.Options.Width
		height := testCase.Request.Options.Height
		if width <= 0 || height <= 0 {
			t.Fatalf("%s viewport = %dx%d", testCase.Name, width, height)
		}
		casePath := filepath.Join(tempDir, fmt.Sprintf("memes-%02d.html", index))
		if err := os.WriteFile(casePath, []byte(testCase.Request.HTML), 0o644); err != nil {
			t.Fatalf("%s: write card: %v", testCase.Name, err)
		}
		cardURL := "file:///" + filepath.ToSlash(casePath)
		if err := chromedp.Do(pageCtx,
			chromedp.EmulateViewport(int64(width), int64(height)),
			chromedp.Navigate(cardURL),
			chromedp.WaitReady(chromedp.CSS("#ready")),
		); err != nil {
			t.Fatalf("%s: load card: %v", testCase.Name, err)
		}
		geometry, err := chromedp.Run(pageCtx, chromedp.Evaluate[memePageGeometry](memeGeometryExpression))
		if err != nil {
			t.Fatalf("%s: measure card: %v", testCase.Name, err)
		}
		geometry.Name = testCase.Name
		geometry.ViewportWidth = float64(width)
		geometry.ViewportHeight = float64(height)
		geometries = append(geometries, geometry)
		assertMemeGeometry(t, geometry)
	}

	encoded, err := json.MarshalIndent(geometries, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outputPath, append(encoded, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("measured %d meme list cards at %s", len(geometries), outputPath)
}

func assertMemeGeometry(t *testing.T, geometry memePageGeometry) {
	t.Helper()
	// The whole document must fit the captured viewport: a larger scroll height
	// means the footer, usage block or More hint was clipped out of the PNG.
	if geometry.DocumentScrollHeight > geometry.ViewportHeight+1 {
		t.Errorf("%s: document scroll height %.2f exceeds the %.2f px viewport by %.2f px",
			geometry.Name, geometry.DocumentScrollHeight, geometry.ViewportHeight, geometry.DocumentScrollHeight-geometry.ViewportHeight)
	}
	if geometry.Footer.Bottom > geometry.ViewportHeight+0.5 {
		t.Errorf("%s: footer bottom %.2f exceeds the %.2f px viewport",
			geometry.Name, geometry.Footer.Bottom, geometry.ViewportHeight)
	}
	if geometry.Container.Bottom > geometry.ViewportHeight+0.5 {
		t.Errorf("%s: container bottom %.2f exceeds the %.2f px viewport",
			geometry.Name, geometry.Container.Bottom, geometry.ViewportHeight)
	}
	if geometry.Container.Top < 23.5 || geometry.Container.Top > 24.5 || geometry.Container.Left < 23.5 || geometry.Container.Left > 24.5 {
		t.Errorf("%s: card outer offset = %.2f,%.2f, want 24,24", geometry.Name, geometry.Container.Left, geometry.Container.Top)
	}
	if geometry.HorizontalOverflow || geometry.DocumentScrollWidth > geometry.ViewportWidth+0.5 {
		t.Errorf("%s: horizontal overflow, scrollWidth=%.2f viewport=%.2f",
			geometry.Name, geometry.DocumentScrollWidth, geometry.ViewportWidth)
	}
}

const memeGeometryExpression = `(() => {
  const rect = (element) => {
    if (!element) return {top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0};
    const box = element.getBoundingClientRect();
    return {top: box.top, bottom: box.bottom, left: box.left, right: box.right, width: box.width, height: box.height};
  };
  return {
    container: rect(document.querySelector('.container')),
    footer: rect(document.querySelector('.footer')),
    stats: rect(document.querySelector('.stats')),
    entries: Array.from(document.querySelectorAll('.entry')).map(rect),
    groups: Array.from(document.querySelectorAll('.group')).map(rect),
    usageItems: Array.from(document.querySelectorAll('.usage li')).map(rect),
    sectionTitles: Array.from(document.querySelectorAll('.section-title')).map(rect),
    documentScrollHeight: document.documentElement.scrollHeight,
    documentScrollWidth: document.documentElement.scrollWidth,
    horizontalOverflow: document.documentElement.scrollWidth > window.innerWidth + 1
  };
})()`
