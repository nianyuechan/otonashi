package renderer

// This test measures the real DOM geometry of every captured sign card in a
// real Chromium window. PNG dimensions only prove the screenshot was taken at
// the requested size; they say nothing about whether the illustration, the
// complete quote and the footer are all inside it. The 2026-11-18 review found
// a 620 px illustration pushing the quote out of a 720 px viewport while the
// PNG still measured 1600x1440, so the assertions below compare the actual
// element boxes instead of trusting the image size.
//
// Enable with RENDER_SMOKE_CHROMIUM, RENDER_SMOKE_SIGN_REQUESTS (the JSON
// exported by TestCaptureSignStyleRenderRequests) and
// RENDER_SMOKE_SIGN_GEOMETRY_OUTPUT.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

type signRect struct {
	Top    float64 `json:"top"`
	Bottom float64 `json:"bottom"`
	Left   float64 `json:"left"`
	Right  float64 `json:"right"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type signPageGeometry struct {
	Name                string   `json:"name"`
	ViewportWidth       float64  `json:"viewportWidth"`
	ViewportHeight      float64  `json:"viewportHeight"`
	Card                signRect `json:"card"`
	Header              signRect `json:"header"`
	Date                signRect `json:"date"`
	Image               signRect `json:"image"`
	ImageNatural        signRect `json:"imageNatural"`
	ImageFit            string   `json:"imageFit"`
	ImageCropFraction   float64  `json:"imageCropFraction"`
	Quote               signRect `json:"quote"`
	QuoteText           signRect `json:"quoteText"`
	Footer              signRect `json:"footer"`
	CardScrollHeight    float64  `json:"cardScrollHeight"`
	CardClientHeight    float64  `json:"cardClientHeight"`
	ContentScrollHeight float64  `json:"contentScrollHeight"`
	ContentClientHeight float64  `json:"contentClientHeight"`
	DocumentScrollWidth float64  `json:"documentScrollWidth"`
}

var signImageHeightPattern = regexp.MustCompile(`(?s)<img[^>]*height:\s*(\d+(?:\.\d+)?)px`)

func TestSignCardGeometry(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	requestsPath := os.Getenv("RENDER_SMOKE_SIGN_REQUESTS")
	outputPath := os.Getenv("RENDER_SMOKE_SIGN_GEOMETRY_OUTPUT")
	if executable == "" || requestsPath == "" || outputPath == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM, RENDER_SMOKE_SIGN_REQUESTS and RENDER_SMOKE_SIGN_GEOMETRY_OUTPUT to measure real sign geometry")
	}
	payload, err := os.ReadFile(requestsPath)
	if err != nil {
		t.Fatalf("read sign requests: %v", err)
	}
	var cases []struct {
		Name    string      `json:"name"`
		Request api.Request `json:"request"`
	}
	if err := json.Unmarshal(payload, &cases); err != nil {
		t.Fatalf("decode sign requests: %v", err)
	}
	if len(cases) == 0 {
		t.Fatal("no sign render requests to measure")
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(executable), chromedp.DisableGPU)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancelAlloc()
	pageCtx, cancelPage := chromedp.NewContext(allocCtx)
	defer cancelPage()

	geometries := make([]signPageGeometry, 0, len(cases))
	tempDir := t.TempDir()
	for index, testCase := range cases {
		testCase := testCase
		if strings.TrimSpace(testCase.Name) == "" {
			t.Fatalf("sign case has no name")
		}
		width := testCase.Request.Options.Width
		height := testCase.Request.Options.Height
		if width <= 0 || height <= 0 {
			t.Fatalf("%s viewport = %dx%d", testCase.Name, width, height)
		}
		casePath := filepath.Join(tempDir, fmt.Sprintf("sign-%02d.html", index))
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
		geometry, err := chromedp.Run(pageCtx, chromedp.Evaluate[signPageGeometry](signGeometryExpression))
		if err != nil {
			t.Fatalf("%s: measure card: %v", testCase.Name, err)
		}
		geometry.Name = testCase.Name
		geometry.ViewportWidth = float64(width)
		geometry.ViewportHeight = float64(height)
		geometries = append(geometries, geometry)
		assertSignGeometry(t, geometry, testCase.Request.HTML)
	}

	encoded, err := json.MarshalIndent(geometries, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outputPath, append(encoded, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("measured %d sign cards at %s", len(geometries), outputPath)
}

func assertSignGeometry(t *testing.T, geometry signPageGeometry, html string) {
	t.Helper()
	if geometry.Card.Top < -0.5 || geometry.Card.Bottom > geometry.ViewportHeight+0.5 {
		t.Errorf("%s: card spans %.2f..%.2f outside the %.2f px screenshot",
			geometry.Name, geometry.Card.Top, geometry.Card.Bottom, geometry.ViewportHeight)
	}
	// Every visible box must stay inside the screenshot. The card's scrollHeight
	// is deliberately not used here: #content keeps a bottom padding that the
	// absolutely positioned footer overlaps, so the scroll height is always a
	// little larger than the viewport even when nothing is hidden.
	for _, box := range []struct {
		label string
		rect  signRect
	}{
		{"header", geometry.Header},
		{"date", geometry.Date},
		{"illustration", geometry.Image},
		{"quote", geometry.Quote},
		{"footer", geometry.Footer},
	} {
		if box.rect.Top < geometry.Card.Top-0.5 || box.rect.Bottom > geometry.Card.Bottom+0.5 {
			t.Errorf("%s: %s spans %.2f..%.2f outside the card %.2f..%.2f", geometry.Name,
				box.label, box.rect.Top, box.rect.Bottom, geometry.Card.Top, geometry.Card.Bottom)
		}
	}
	if geometry.ContentClientHeight <= 0 {
		t.Errorf("%s: content box has no height", geometry.Name)
	}
	if geometry.Header.Bottom > geometry.Date.Top+0.5 {
		t.Errorf("%s: date overlaps the header by %.2f px", geometry.Name, geometry.Header.Bottom-geometry.Date.Top)
	}
	if geometry.Date.Bottom > geometry.Image.Top+0.5 {
		t.Errorf("%s: illustration overlaps the date by %.2f px", geometry.Name, geometry.Date.Bottom-geometry.Image.Top)
	}
	if geometry.Image.Height <= 0 {
		t.Fatalf("%s: no illustration box", geometry.Name)
	}
	if geometry.Image.Bottom > geometry.Quote.Top+0.5 {
		t.Errorf("%s: quote overlaps the illustration by %.2f px", geometry.Name, geometry.Image.Bottom-geometry.Quote.Top)
	}
	if geometry.QuoteText.Height <= 0 {
		t.Fatalf("%s: the quote has no measurable text", geometry.Name)
	}
	if geometry.QuoteText.Bottom > geometry.Footer.Top+0.5 {
		t.Errorf("%s: the quote runs behind the footer by %.2f px (quote bottom=%.2f footer top=%.2f)",
			geometry.Name, geometry.QuoteText.Bottom-geometry.Footer.Top, geometry.QuoteText.Bottom, geometry.Footer.Top)
	}
	if geometry.Quote.Bottom > geometry.Card.Bottom+0.5 {
		t.Errorf("%s: quote exceeds the card by %.2f px", geometry.Name, geometry.Quote.Bottom-geometry.Card.Bottom)
	}
	if geometry.Footer.Bottom > geometry.Card.Bottom+0.5 {
		t.Errorf("%s: footer exceeds the card by %.2f px", geometry.Name, geometry.Footer.Bottom-geometry.Card.Bottom)
	}
	if geometry.DocumentScrollWidth > geometry.ViewportWidth+0.5 {
		t.Errorf("%s: horizontal overflow, document scrollWidth=%.2f viewport=%.2f",
			geometry.Name, geometry.DocumentScrollWidth, geometry.ViewportWidth)
	}
	// The illustration box must be the height the plugin asked for, otherwise
	// object-fit:cover silently crops a picture that "looks" complete.
	declared := declaredSignImageHeight(html)
	if declared > 0 {
		if delta := geometry.Image.Height - declared; delta > 1.5 || delta < -1.5 {
			t.Errorf("%s: illustration box is %.2f px but the request declared %.2f px",
				geometry.Name, geometry.Image.Height, declared)
		}
	}
	// Pictures whose natural aspect maps outside the 428..620 px slot are
	// clamped on purpose. That is a real crop, not an exemption: assert the
	// exact visible fraction. In-band pictures must not be cropped at all.
	if natural := geometry.ImageNatural; natural.Width > 0 && natural.Height > 0 && geometry.Image.Width > 0 && declared > 0 {
		ideal := geometry.Image.Width * natural.Height / natural.Width
		switch {
		case ideal < 427.5:
			if math.Abs(declared-428) > 1.5 {
				t.Errorf("%s: short picture should clamp to 428 px, declared %.2f (ideal %.2f)",
					geometry.Name, declared, ideal)
			}
			assertSignImageCrop(t, geometry, true)
		case ideal > 620.5:
			if math.Abs(declared-620) > 1.5 {
				t.Errorf("%s: tall picture should clamp to 620 px, declared %.2f (ideal %.2f)",
					geometry.Name, declared, ideal)
			}
			assertSignImageCrop(t, geometry, true)
		default:
			if math.Abs(declared-ideal) > 1.5 {
				t.Errorf("%s: in-band picture declared %.2f px, natural aspect needs %.2f",
					geometry.Name, declared, ideal)
			}
			assertSignImageCrop(t, geometry, false)
		}
	}
}

// assertSignImageCrop compares the measured visible fraction with object-fit:
// cover arithmetic. In-band pictures must be essentially uncropped; clamped
// pictures must be cropped by the expected amount instead of silently passing.
func assertSignImageCrop(t *testing.T, geometry signPageGeometry, expected bool) {
	t.Helper()
	sourceAspect := geometry.ImageNatural.Width / geometry.ImageNatural.Height
	boxAspect := geometry.Image.Width / geometry.Image.Height
	visible := boxAspect / sourceAspect
	if visible > 1 {
		visible = sourceAspect / boxAspect
	}
	want := 1 - visible
	if want < 0 {
		want = 0
	}
	if math.Abs(geometry.ImageCropFraction-want) > 0.01 {
		t.Errorf("%s: measured crop %.4f, object-fit:cover predicts %.4f", geometry.Name, geometry.ImageCropFraction, want)
	}
	if expected && want < 0.05 {
		t.Errorf("%s: clamped picture is only %.4f cropped; the case does not exercise cropping", geometry.Name, want)
	}
	if !expected && geometry.ImageCropFraction > 0.01 {
		t.Errorf("%s: in-band picture is cropped by %.4f", geometry.Name, geometry.ImageCropFraction)
	}
}

func declaredSignImageHeight(html string) float64 {
	match := signImageHeightPattern.FindStringSubmatch(html)
	if len(match) != 2 {
		return 0
	}
	value, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0
	}
	return value
}

// signGeometryExpression measures the layout in CSS pixels, including the last
// line of the quote text (a Range rect, not the element box, so a quote that
// overflows its own block is still caught).
const signGeometryExpression = `(() => {
  const rect = (element) => {
    const box = element.getBoundingClientRect();
    return {top: box.top, bottom: box.bottom, left: box.left, right: box.right, width: box.width, height: box.height};
  };
  const textRect = (element) => {
    if (!element) { return {top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0}; }
    const range = document.createRange();
    range.selectNodeContents(element);
    const box = range.getBoundingClientRect();
    return {top: box.top, bottom: box.bottom, left: box.left, right: box.right, width: box.width, height: box.height};
  };
  const card = document.querySelector('#ready');
  const header = document.querySelector('#header');
  const date = document.querySelector('.date-text');
  const image = document.querySelector('#content img');
  const quote = document.querySelector('.quote');
  const footer = document.querySelector('#footer');
  const content = document.querySelector('#content');
  const natural = image
    ? {top: 0, bottom: 0, left: 0, right: 0, width: image.naturalWidth, height: image.naturalHeight}
    : {top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0};
  let cropFraction = 0;
  if (image && natural.width > 0 && natural.height > 0) {
    const box = image.getBoundingClientRect();
    if (box.width > 0 && box.height > 0) {
      const scale = Math.max(box.width / natural.width, box.height / natural.height);
      const shownWidth = box.width / scale;
      const shownHeight = box.height / scale;
      cropFraction = 1 - (shownWidth * shownHeight) / (natural.width * natural.height);
    }
  }
  return {
    card: rect(card),
    header: rect(header),
    date: rect(date),
    image: rect(image),
    imageNatural: natural,
    imageFit: image ? getComputedStyle(image).objectFit : '',
    imageCropFraction: cropFraction,
    quote: rect(quote),
    quoteText: textRect(quote),
    footer: rect(footer),
    cardScrollHeight: card.scrollHeight,
    cardClientHeight: card.clientHeight,
    contentScrollHeight: content.scrollHeight,
    contentClientHeight: content.clientHeight,
    documentScrollWidth: document.documentElement.scrollWidth
  };
})()`
