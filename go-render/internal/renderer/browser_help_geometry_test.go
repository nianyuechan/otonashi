package renderer

// This test measures the real DOM geometry of every captured help card in a
// real Edge window. PNG dimensions prove the screenshot was taken at the right
// size; they say nothing about whether the groups, notice and footer overlap.
// The assertions here fail on a layout regression instead of relying on a
// visual review alone.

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
	ViewportHeight       float64    `json:"viewportHeight"`
	Card                 helpRect   `json:"card"`
	Content              helpRect   `json:"content"`
	Groups               []helpRect `json:"groups"`
	Notice               helpRect   `json:"notice"`
	Footer               helpRect   `json:"footer"`
	CardScrollHeight     float64    `json:"cardScrollHeight"`
	CardClientHeight     float64    `json:"cardClientHeight"`
	ContentScrollHeight  float64    `json:"contentScrollHeight"`
	ContentClientHeight  float64    `json:"contentClientHeight"`
	DocumentScrollWidth  float64    `json:"documentScrollWidth"`
	HorizontalOverflow   bool       `json:"horizontalOverflow"`
	ClippedTextElements  []string   `json:"clippedTextElements"`
	UnclampedTextOverrun []string   `json:"unclampedTextOverrun"`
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
		// The 825 px help card embeds several data-URI images and is larger than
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
	if geometry.Card.Top < -0.5 || geometry.Card.Bottom > geometry.ViewportHeight+0.5 {
		t.Errorf("%s: card spans %.2f..%.2f outside the %.2f px screenshot",
			geometry.Name, geometry.Card.Top, geometry.Card.Bottom, geometry.ViewportHeight)
	}
	if geometry.CardScrollHeight > geometry.CardClientHeight+1 {
		t.Errorf("%s: card content overflows the card by %.2f px", geometry.Name,
			geometry.CardScrollHeight-geometry.CardClientHeight)
	}
	if geometry.ContentScrollHeight > geometry.ContentClientHeight+1 {
		t.Errorf("%s: content overflows its box by %.2f px", geometry.Name,
			geometry.ContentScrollHeight-geometry.ContentClientHeight)
	}
	for index := 1; index < len(geometry.Groups); index++ {
		if geometry.Groups[index-1].Bottom > geometry.Groups[index].Top+0.5 {
			t.Errorf("%s: group %d overlaps group %d by %.2f px", geometry.Name, index,
				index+1, geometry.Groups[index-1].Bottom-geometry.Groups[index].Top)
		}
	}
	if len(geometry.Groups) == 0 {
		// The empty card has no groups; the notice must still precede the footer.
	} else {
		last := geometry.Groups[len(geometry.Groups)-1]
		if last.Bottom > geometry.Notice.Top+0.5 {
			t.Errorf("%s: last group overlaps the notice by %.2f px", geometry.Name, last.Bottom-geometry.Notice.Top)
		}
		if last.Bottom > geometry.Card.Bottom+0.5 {
			t.Errorf("%s: last group exceeds the card by %.2f px", geometry.Name, last.Bottom-geometry.Card.Bottom)
		}
	}
	// The notice may start above the footer and still overlap it with its
	// lower lines; compare the bottom edge with the footer top (0.5 px for
	// fractional layout rounding).
	if geometry.Notice.Bottom > geometry.Footer.Top+0.5 {
		t.Errorf("%s: notice overlaps the footer by %.2f px", geometry.Name, geometry.Notice.Bottom-geometry.Footer.Top)
	}
	if geometry.Footer.Bottom > geometry.Card.Bottom+0.5 {
		t.Errorf("%s: footer exceeds the card by %.2f px", geometry.Name, geometry.Footer.Bottom-geometry.Card.Bottom)
	}
	if geometry.HorizontalOverflow || geometry.DocumentScrollWidth > float64(geometry.Card.Width)+0.5 {
		t.Errorf("%s: horizontal overflow, document scrollWidth=%.2f card width=%.2f",
			geometry.Name, geometry.DocumentScrollWidth, geometry.Card.Width)
	}
	if len(geometry.ClippedTextElements) > 0 {
		t.Errorf("%s: text is clipped inside the tile: %v", geometry.Name, geometry.ClippedTextElements)
	}
	if len(geometry.UnclampedTextOverrun) > 0 {
		t.Errorf("%s: text exceeds its reserved lines without the clamp: %v", geometry.Name, geometry.UnclampedTextOverrun)
	}
}

// helpGeometryExpression measures the layout in CSS pixels. It checks text
// that is not intentionally line-clamped; the help card clamps titles and
// descriptions to two lines by design, and the row-height estimate budgets for
// exactly those two lines. The card uses #ready/.container/.cont-box (the
// original logier help template selectors) instead of the old .card/.group
// fixture.
const helpGeometryExpression = `(() => {
  const rect = (element) => {
    const box = element.getBoundingClientRect();
    return {top: box.top, bottom: box.bottom, left: box.left, right: box.right, width: box.width, height: box.height};
  };
  const card = document.querySelector('#ready');
  const content = document.querySelector('.container');
  const groupNodes = Array.from(document.querySelectorAll('.cont-box'));
  const notice = document.querySelector('.notice');
  const footer = document.querySelector('.brand-footer');
  const clipped = [];
  const overrun = [];
  for (const [index, node] of Array.from(document.querySelectorAll('.help-title, .help-desc')).entries()) {
    const lineClamp = getComputedStyle(node).webkitLineClamp;
    if (lineClamp === 'none' || lineClamp === '') {
      const saved = node.style.cssText;
      const lineHeight = parseFloat(getComputedStyle(node).lineHeight);
      const boxHeight = node.getBoundingClientRect().height;
      node.style.display = 'block';
      node.style.webkitLineClamp = 'unset';
      node.style.overflow = 'visible';
      const natural = node.scrollHeight;
      node.style.cssText = saved;
      if (natural > boxHeight + 1) {
        clipped.push(node.className + '#' + index);
      }
      if (natural > lineHeight * 2 + 1) {
        overrun.push(node.className + '#' + index + ':' + natural + '/' + (lineHeight * 2));
      }
    }
  }
  return {
    card: rect(card),
    content: rect(content),
    groups: groupNodes.map(rect),
    notice: rect(notice),
    footer: rect(footer),
    cardScrollHeight: card.scrollHeight,
    cardClientHeight: card.clientHeight,
    contentScrollHeight: content.scrollHeight,
    contentClientHeight: content.clientHeight,
    documentScrollWidth: document.documentElement.scrollWidth,
    horizontalOverflow: document.documentElement.scrollWidth > card.getBoundingClientRect().width + 1,
    clippedTextElements: clipped,
    unclampedTextOverrun: overrun
  };
})()`
