package renderer

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

type neteaseRect struct {
	Top    float64 `json:"top"`
	Bottom float64 `json:"bottom"`
	Left   float64 `json:"left"`
	Right  float64 `json:"right"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type neteasePageGeometry struct {
	Name                 string        `json:"name"`
	ViewportWidth        float64       `json:"viewportWidth"`
	ViewportHeight       float64       `json:"viewportHeight"`
	Paper                neteaseRect   `json:"paper"`
	Header               neteaseRect   `json:"header"`
	Title                neteaseRect   `json:"title"`
	Count                neteaseRect   `json:"count"`
	LastTrack            neteaseRect   `json:"lastTrack"`
	Footer               neteaseRect   `json:"footer"`
	Tracks               []neteaseRect `json:"tracks"`
	Names                []neteaseRect `json:"names"`
	Durations            []neteaseRect `json:"durations"`
	DocumentScrollHeight float64       `json:"documentScrollHeight"`
	DocumentScrollWidth  float64       `json:"documentScrollWidth"`
}

func TestNeteaseCardGeometry(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	requestsPath := os.Getenv("RENDER_SMOKE_NETEASE_REQUESTS")
	outputPath := os.Getenv("RENDER_SMOKE_NETEASE_GEOMETRY_OUTPUT")
	if executable == "" || requestsPath == "" || outputPath == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM, RENDER_SMOKE_NETEASE_REQUESTS and RENDER_SMOKE_NETEASE_GEOMETRY_OUTPUT to measure NetEase geometry")
	}
	payload, err := os.ReadFile(requestsPath)
	if err != nil {
		t.Fatalf("read NetEase requests: %v", err)
	}
	var cases []struct {
		Name    string      `json:"name"`
		Request api.Request `json:"request"`
	}
	if err := json.Unmarshal(payload, &cases); err != nil {
		t.Fatalf("decode NetEase requests: %v", err)
	}
	if len(cases) != 3 {
		t.Fatalf("NetEase case count = %d, want 3", len(cases))
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(executable), chromedp.DisableGPU)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancelAlloc()
	pageCtx, cancelPage := chromedp.NewContext(allocCtx)
	defer cancelPage()

	geometries := make([]neteasePageGeometry, 0, len(cases))
	tempDir := t.TempDir()
	for index, testCase := range cases {
		width := testCase.Request.Options.Width
		height := testCase.Request.Options.Height
		if width != 700 || height <= 0 {
			t.Fatalf("%s viewport = %dx%d", testCase.Name, width, height)
		}
		casePath := filepath.Join(tempDir, fmt.Sprintf("netease-%02d.html", index))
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
		geometry, err := chromedp.Run(pageCtx, chromedp.Evaluate[neteasePageGeometry](neteaseGeometryExpression))
		if err != nil {
			t.Fatalf("%s: measure card: %v", testCase.Name, err)
		}
		geometry.Name = testCase.Name
		geometry.ViewportWidth = float64(width)
		geometry.ViewportHeight = float64(height)
		geometries = append(geometries, geometry)
		assertNeteaseGeometry(t, geometry)
	}

	encoded, err := json.MarshalIndent(geometries, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outputPath, append(encoded, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("measured %d NetEase cards at %s", len(geometries), outputPath)
}

func assertNeteaseGeometry(t *testing.T, geometry neteasePageGeometry) {
	t.Helper()
	if geometry.DocumentScrollHeight > geometry.ViewportHeight+1 {
		t.Errorf("%s: scroll height %.2f exceeds viewport %.2f", geometry.Name, geometry.DocumentScrollHeight, geometry.ViewportHeight)
	}
	if geometry.DocumentScrollWidth > geometry.ViewportWidth+1 {
		t.Errorf("%s: scroll width %.2f exceeds viewport %.2f", geometry.Name, geometry.DocumentScrollWidth, geometry.ViewportWidth)
	}
	if geometry.Paper.Top != 12 || geometry.Paper.Left != 12 || geometry.Paper.Right != 688 {
		t.Errorf("%s: paper edges = %.2f,%.2f,%.2f, want 12,12,688", geometry.Name, geometry.Paper.Top, geometry.Paper.Left, geometry.Paper.Right)
	}
	if geometry.Paper.Bottom > geometry.ViewportHeight-11.5 {
		t.Errorf("%s: paper bottom %.2f exceeds transparent inset", geometry.Name, geometry.Paper.Bottom)
	}
	if geometry.Footer.Bottom > geometry.Paper.Bottom-17.5 {
		t.Errorf("%s: footer bottom %.2f crosses paper padding %.2f", geometry.Name, geometry.Footer.Bottom, geometry.Paper.Bottom)
	}
	if gap := geometry.Footer.Top - geometry.LastTrack.Bottom; gap < 13.9 || gap > 14.1 {
		t.Errorf("%s: content-to-footer gap = %.2f, want 14px", geometry.Name, gap)
	}
	if geometry.Title.Right > geometry.Count.Left {
		t.Errorf("%s: title and candidate count overlap", geometry.Name)
	}
	for index, track := range geometry.Tracks {
		if track.Left < geometry.Paper.Left || track.Right > geometry.Paper.Right {
			t.Errorf("%s track %d escapes paper: %+v", geometry.Name, index+1, track)
		}
		if index < len(geometry.Names) && index < len(geometry.Durations) && geometry.Names[index].Right > geometry.Durations[index].Left {
			t.Errorf("%s track %d title overlaps duration", geometry.Name, index+1)
		}
	}
}

const neteaseGeometryExpression = `(() => {
  const rect = (element) => {
    if (!element) return {top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0};
    const box = element.getBoundingClientRect();
    return {top: box.top, bottom: box.bottom, left: box.left, right: box.right, width: box.width, height: box.height};
  };
  return {
    paper: rect(document.querySelector('.nt-paper')),
    header: rect(document.querySelector('.nt-header')),
    title: rect(document.querySelector('.nt-title')),
    count: rect(document.querySelector('.nt-count')),
    lastTrack: rect(document.querySelector('.nt-track:last-child')),
    footer: rect(document.querySelector('.nt-footer')),
    tracks: Array.from(document.querySelectorAll('.nt-track')).map(rect),
    names: Array.from(document.querySelectorAll('.nt-name')).map(rect),
    durations: Array.from(document.querySelectorAll('.nt-duration')).map(rect),
    documentScrollHeight: document.documentElement.scrollHeight,
    documentScrollWidth: document.documentElement.scrollWidth
  };
})()`
