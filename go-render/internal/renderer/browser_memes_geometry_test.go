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
	Header               memeRect   `json:"header"`
	Title                memeRect   `json:"title"`
	TitleContent         memeRect   `json:"titleContent"`
	Footer               memeRect   `json:"footer"`
	FooterContent        memeRect   `json:"footerContent"`
	Stats                memeRect   `json:"stats"`
	FirstStatContent     memeRect   `json:"firstStatContent"`
	FirstStatValue       memeRect   `json:"firstStatValue"`
	FirstStatLabel       memeRect   `json:"firstStatLabel"`
	LastStatContent      memeRect   `json:"lastStatContent"`
	Usage                memeRect   `json:"usage"`
	UsageContent         memeRect   `json:"usageContent"`
	FirstGroupContent    memeRect   `json:"firstGroupContent"`
	FirstEntryContent    memeRect   `json:"firstEntryContent"`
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
	assertMemeGrid(t, geometry)
	if geometry.Stats.Width > 0 {
		if geometry.FirstStatValue.Height <= 0 || geometry.FirstStatLabel.Height <= 0 {
			t.Errorf("%s: stat value/label must both be visible: value=%+v label=%+v",
				geometry.Name, geometry.FirstStatValue, geometry.FirstStatLabel)
		} else if geometry.FirstStatValue.Bottom > geometry.FirstStatLabel.Top+0.5 {
			t.Errorf("%s: stat value bottom %.2f must stay above label top %.2f (vertical stack)",
				geometry.Name, geometry.FirstStatValue.Bottom, geometry.FirstStatLabel.Top)
		}
	}
}

func assertMemeGrid(t *testing.T, geometry memePageGeometry) {
	t.Helper()
	firstRow := geometry.FirstGroupContent
	if len(geometry.Groups) == 0 && len(geometry.Entries) > 0 {
		firstRow = geometry.FirstEntryContent
	}
	for name, rect := range map[string]memeRect{
		"title": geometry.TitleContent, "first row": firstRow,
		"usage": geometry.UsageContent, "footer": geometry.FooterContent,
	} {
		if rect.Left != 60 || rect.Right != 640 {
			t.Errorf("%s: %s content edges = %.2f,%.2f, want 60,640", geometry.Name, name, rect.Left, rect.Right)
		}
	}
	if geometry.Stats.Width > 0 && (geometry.FirstStatContent.Left != 60 || geometry.LastStatContent.Right != 640) {
		t.Errorf("%s: stat content edges = %.2f,%.2f, want 60,640",
			geometry.Name, geometry.FirstStatContent.Left, geometry.LastStatContent.Right)
	}
	outerReference := geometry.Stats
	if len(geometry.Groups) > 0 {
		outerReference = geometry.Groups[0]
	} else if len(geometry.Entries) > 0 {
		outerReference = geometry.Entries[0]
	}
	for name, rect := range map[string]memeRect{"header": geometry.Header, "usage": geometry.Usage, "footer": geometry.Footer} {
		if rect.Left != outerReference.Left || rect.Right != outerReference.Right {
			t.Errorf("%s: %s outer edges = %.2f,%.2f, want %.2f,%.2f",
				geometry.Name, name, rect.Left, rect.Right, outerReference.Left, outerReference.Right)
		}
	}
	if geometry.Stats.Width > 0 && (geometry.Stats.Left != outerReference.Left || geometry.Stats.Right != outerReference.Right) {
		t.Errorf("%s: stats outer edges = %.2f,%.2f, want %.2f,%.2f",
			geometry.Name, geometry.Stats.Left, geometry.Stats.Right, outerReference.Left, outerReference.Right)
	}
}

const memeGeometryExpression = `(() => {
  const rect = (element) => {
    if (!element) return {top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0};
    const box = element.getBoundingClientRect();
    return {top: box.top, bottom: box.bottom, left: box.left, right: box.right, width: box.width, height: box.height};
  };
  const contentRect = (element) => {
    if (!element) return rect(null);
    const box = rect(element);
    const style = getComputedStyle(element);
    const left = box.left + parseFloat(style.borderLeftWidth) + parseFloat(style.paddingLeft);
    const right = box.right - parseFloat(style.borderRightWidth) - parseFloat(style.paddingRight);
    return {...box, left, right, width: right - left};
  };
  return {
    container: rect(document.querySelector('.container')),
    header: rect(document.querySelector('.header')),
    title: rect(document.querySelector('.title')),
    titleContent: contentRect(document.querySelector('.title')),
    footer: rect(document.querySelector('.footer')),
    footerContent: contentRect(document.querySelector('.footer')),
    stats: rect(document.querySelector('.stats')),
    firstStatContent: contentRect(document.querySelector('.stat')),
    firstStatValue: rect(document.querySelector('.stat b')),
    firstStatLabel: rect(document.querySelector('.stat span')),
    lastStatContent: contentRect(document.querySelector('.stat:last-child')),
    usage: rect(document.querySelector('.usage')),
    usageContent: contentRect(document.querySelector('.usage')),
    firstGroupContent: contentRect(document.querySelector('.group')),
    firstEntryContent: contentRect(document.querySelector('.entry')),
    entries: Array.from(document.querySelectorAll('.entry')).map(rect),
    groups: Array.from(document.querySelectorAll('.group')).map(rect),
    usageItems: Array.from(document.querySelectorAll('.usage li')).map(rect),
    sectionTitles: Array.from(document.querySelectorAll('.section-title')).map(rect),
    documentScrollHeight: document.documentElement.scrollHeight,
    documentScrollWidth: document.documentElement.scrollWidth,
    horizontalOverflow: document.documentElement.scrollWidth > window.innerWidth + 1
  };
})()`
