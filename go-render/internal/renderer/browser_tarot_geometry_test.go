package renderer

// This test measures the real DOM geometry of the seven tarot cards in a real
// Edge window. It proves the fixed viewport contains the header, both text
// sections, the optional question and reading note, the notice and the footer
// without clipping, overlap or horizontal overflow. PNG dimensions alone cannot
// show that.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

type tarotRect struct {
	Top    float64 `json:"top"`
	Bottom float64 `json:"bottom"`
	Left   float64 `json:"left"`
	Right  float64 `json:"right"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type tarotPageGeometry struct {
	Name                string      `json:"name"`
	ViewportHeight      float64     `json:"viewportHeight"`
	Card                tarotRect   `json:"card"`
	Sections            []tarotRect `json:"sections"`
	Descriptions        []tarotRect `json:"descriptions"`
	Meanings            []tarotRect `json:"meanings"`
	Question            *tarotRect  `json:"question"`
	ReadingNote         *tarotRect  `json:"readingNote"`
	Notice              tarotRect   `json:"notice"`
	Footer              tarotRect   `json:"footer"`
	LastContentBottom   float64     `json:"lastContentBottom"`
	CardScrollHeight    float64     `json:"cardScrollHeight"`
	CardClientHeight    float64     `json:"cardClientHeight"`
	ViewportWidth       float64     `json:"viewportWidth"`
	DocumentScrollWidth float64     `json:"documentScrollWidth"`
	HorizontalOverflow  bool        `json:"horizontalOverflow"`
	ClippedTextElements []string    `json:"clippedTextElements"`
}

func TestTarotCardGeometry(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	requestsPath := os.Getenv("RENDER_SMOKE_TAROT_REQUESTS")
	outputPath := os.Getenv("RENDER_SMOKE_TAROT_GEOMETRY_OUTPUT")
	if executable == "" || requestsPath == "" || outputPath == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM, RENDER_SMOKE_TAROT_REQUESTS and RENDER_SMOKE_TAROT_GEOMETRY_OUTPUT to measure real tarot geometry")
	}
	payload, err := os.ReadFile(requestsPath)
	if err != nil {
		t.Fatalf("read tarot requests: %v", err)
	}
	var cases []struct {
		Name    string      `json:"name"`
		Request api.Request `json:"request"`
	}
	if err := json.Unmarshal(payload, &cases); err != nil {
		t.Fatalf("decode tarot requests: %v", err)
	}
	tarotCases := make([]struct {
		Name    string      `json:"name"`
		Request api.Request `json:"request"`
	}, 0, 11)
	for _, testCase := range cases {
		if strings.HasPrefix(testCase.Name, "tarot-") {
			tarotCases = append(tarotCases, testCase)
		}
	}
	if len(tarotCases) != 11 {
		t.Fatalf("tarot render cases = %d, want 11", len(tarotCases))
	}
	// The two Batch 1 additions must stay in the export: a mixed-orientation
	// three-card draw whose first page has the longest description and question,
	// and the rainbow major arcana at 0.
	names := make(map[string]bool, len(tarotCases))
	for _, testCase := range tarotCases {
		names[testCase.Name] = true
	}
	for _, want := range []string{"tarot-three-mixed-1", "tarot-three-mixed-2", "tarot-three-mixed-3", "tarot-rainbow-zero"} {
		if !names[want] {
			t.Fatalf("tarot render cases do not include %q", want)
		}
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(executable), chromedp.DisableGPU)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancelAlloc()
	pageCtx, cancelPage := chromedp.NewContext(allocCtx)
	defer cancelPage()

	geometries := make([]tarotPageGeometry, 0, len(tarotCases))
	for _, testCase := range tarotCases {
		testCase := testCase
		if strings.TrimSpace(testCase.Name) == "" {
			t.Fatalf("tarot case has no name")
		}
		width := testCase.Request.Options.Width
		height := testCase.Request.Options.Height
		if width != 640 || height <= 0 {
			t.Fatalf("%s viewport = %dx%d, want 640x(height>0)", testCase.Name, width, height)
		}
		err := chromedp.Do(pageCtx,
			chromedp.EmulateViewport(int64(width), int64(height)),
			chromedp.Navigate("data:text/html;base64,"+base64.StdEncoding.EncodeToString([]byte(testCase.Request.HTML))),
			chromedp.WaitReady(chromedp.CSS("#ready")),
		)
		if err != nil {
			t.Fatalf("%s: load card: %v", testCase.Name, err)
		}
		geometry, err := chromedp.Run(pageCtx, chromedp.Evaluate[tarotPageGeometry](tarotGeometryExpression))
		if err != nil {
			t.Fatalf("%s: measure card: %v", testCase.Name, err)
		}
		geometry.Name = testCase.Name
		geometry.ViewportHeight = float64(height)
		geometries = append(geometries, geometry)
		assertTarotGeometry(t, geometry)
	}

	encoded, err := json.MarshalIndent(geometries, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outputPath, append(encoded, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("measured %d tarot cards at %s", len(geometries), outputPath)
}

func assertTarotGeometry(t *testing.T, geometry tarotPageGeometry) {
	t.Helper()
	if geometry.Card.Top < -0.5 || geometry.Card.Bottom > geometry.ViewportHeight+0.5 {
		t.Errorf("%s: card spans %.2f..%.2f outside the %.2f px screenshot",
			geometry.Name, geometry.Card.Top, geometry.Card.Bottom, geometry.ViewportHeight)
	}
	if geometry.CardScrollHeight > geometry.CardClientHeight+1 {
		t.Errorf("%s: card content overflows the card by %.2f px", geometry.Name,
			geometry.CardScrollHeight-geometry.CardClientHeight)
	}
	if len(geometry.Descriptions) != 1 || len(geometry.Meanings) != 1 {
		t.Errorf("%s: description/meaning boxes = %d/%d, want one each",
			geometry.Name, len(geometry.Descriptions), len(geometry.Meanings))
	}
	for index, rect := range geometry.Descriptions {
		if rect.Height <= 0 || rect.Width <= 0 {
			t.Errorf("%s: description %d has an empty box", geometry.Name, index)
		}
	}
	for index, rect := range geometry.Meanings {
		if rect.Height <= 0 || rect.Width <= 0 {
			t.Errorf("%s: meaning %d has an empty box", geometry.Name, index)
		}
	}
	for index := 1; index < len(geometry.Sections); index++ {
		if geometry.Sections[index-1].Bottom > geometry.Sections[index].Top+0.5 {
			t.Errorf("%s: section %d overlaps section %d", geometry.Name, index, index+1)
		}
	}
	if geometry.Question != nil {
		if last := geometry.Sections[len(geometry.Sections)-1]; last.Bottom > geometry.Question.Top+0.5 {
			t.Errorf("%s: last section overlaps the question box by %.2f px",
				geometry.Name, last.Bottom-geometry.Question.Top)
		}
	}
	if geometry.ReadingNote != nil {
		if geometry.Question != nil && geometry.Question.Bottom > geometry.ReadingNote.Top+0.5 {
			t.Errorf("%s: question overlaps the reading note by %.2f px",
				geometry.Name, geometry.Question.Bottom-geometry.ReadingNote.Top)
		}
		if geometry.Question == nil {
			if last := geometry.Sections[len(geometry.Sections)-1]; last.Bottom > geometry.ReadingNote.Top+0.5 {
				t.Errorf("%s: last section overlaps the reading note by %.2f px",
					geometry.Name, last.Bottom-geometry.ReadingNote.Top)
			}
		}
	}
	if geometry.LastContentBottom > geometry.Notice.Top+0.5 {
		t.Errorf("%s: last text content overlaps the notice by %.2f px",
			geometry.Name, geometry.LastContentBottom-geometry.Notice.Top)
	}
	// A notice that starts below the footer can still have its lower half
	// overlap it, so compare the bottom edge with the footer top. The 0.5 px
	// tolerance absorbs fractional layout rounding.
	if geometry.Notice.Bottom > geometry.Footer.Top+0.5 {
		t.Errorf("%s: notice overlaps the footer by %.2f px", geometry.Name,
			geometry.Notice.Bottom-geometry.Footer.Top)
	}
	if geometry.Footer.Bottom > geometry.Card.Bottom+0.5 {
		t.Errorf("%s: footer exceeds the card by %.2f px", geometry.Name,
			geometry.Footer.Bottom-geometry.Card.Bottom)
	}
	if geometry.HorizontalOverflow || geometry.DocumentScrollWidth > geometry.ViewportWidth+0.5 {
		t.Errorf("%s: horizontal overflow, document scrollWidth=%.2f viewport width=%.2f",
			geometry.Name, geometry.DocumentScrollWidth, geometry.ViewportWidth)
	}
	if len(geometry.ClippedTextElements) > 0 {
		t.Errorf("%s: text is clipped: %v", geometry.Name, geometry.ClippedTextElements)
	}
}

// tarotGeometryExpression measures the layout in CSS pixels. Every text block
// is checked with scrollHeight against clientHeight; the template has no line
// clamp or overflow:hidden, so a non-zero difference is a real layout failure.
const tarotGeometryExpression = `(() => {
  const rect = (element) => {
    const box = element.getBoundingClientRect();
    return {top: box.top, bottom: box.bottom, left: box.left, right: box.right, width: box.width, height: box.height};
  };
  const rects = (selector) => Array.from(document.querySelectorAll(selector)).map(rect);
  const card = document.querySelector('.card');
  const sections = rects('.section');
  const descriptions = rects('.description');
  const meanings = rects('.meaning');
  const questionNode = document.querySelector('.question');
  const noteNode = document.querySelector('.reading-note');
  const notice = document.querySelector('.notice');
  const footer = document.querySelector('.footer');
  const clipped = [];
  for (const [index, node] of Array.from(document.querySelectorAll('.meaning, .description, .question-text, .reading-note, .notice')).entries()) {
    if (node.scrollHeight > node.clientHeight + 1) {
      clipped.push(node.className + '#' + index + ':' + node.scrollHeight + '/' + node.clientHeight);
    }
  }
  const bottoms = [];
  for (const group of [sections, descriptions, meanings]) {
    for (const item of group) {
      bottoms.push(item.bottom);
    }
  }
  if (questionNode) {
    bottoms.push(rect(questionNode).bottom);
  }
  if (noteNode) {
    bottoms.push(rect(noteNode).bottom);
  }
  return {
    card: rect(card),
    sections: sections,
    descriptions: descriptions,
    meanings: meanings,
    question: questionNode ? rect(questionNode) : null,
    readingNote: noteNode ? rect(noteNode) : null,
    notice: rect(notice),
    footer: rect(footer),
    lastContentBottom: Math.max(...bottoms),
    cardScrollHeight: card.scrollHeight,
    cardClientHeight: card.clientHeight,
    viewportWidth: document.documentElement.clientWidth,
    documentScrollWidth: document.documentElement.scrollWidth,
    horizontalOverflow: document.documentElement.scrollWidth > document.documentElement.clientWidth + 1,
    clippedTextElements: clipped
  };
})()`
