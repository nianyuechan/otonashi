package renderer

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

type miaoRect struct {
	Top    float64 `json:"top"`
	Bottom float64 `json:"bottom"`
	Left   float64 `json:"left"`
	Right  float64 `json:"right"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type miaoPageGeometry struct {
	Name                 string     `json:"name"`
	ViewportWidth        float64    `json:"viewportWidth"`
	ViewportHeight       float64    `json:"viewportHeight"`
	Backdrop             miaoRect   `json:"backdrop"`
	Container            miaoRect   `json:"container"`
	Header               miaoRect   `json:"header"`
	Stats                []miaoRect `json:"stats"`
	Usage                miaoRect   `json:"usage"`
	Footer               miaoRect   `json:"footer"`
	DocumentScrollHeight float64    `json:"documentScrollHeight"`
	DocumentScrollWidth  float64    `json:"documentScrollWidth"`
	HorizontalOverflow   bool       `json:"horizontalOverflow"`
	ClippedTextElements  []string   `json:"clippedTextElements"`
	OverlappingBlocks    []string   `json:"overlappingBlocks"`
	FooterContentGap     float64    `json:"footerContentGap"`
	PlanSwitch           miaoRect   `json:"planSwitch"`
	PlanSwitchMarginTop  float64    `json:"planSwitchMarginTop"`
}

func TestMiaoNativeGlassGeometry(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	requestsPath := os.Getenv("RENDER_SMOKE_MIAO_REQUESTS")
	outputPath := os.Getenv("RENDER_SMOKE_MIAO_GEOMETRY_OUTPUT")
	if executable == "" || requestsPath == "" || outputPath == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM, RENDER_SMOKE_MIAO_REQUESTS and RENDER_SMOKE_MIAO_GEOMETRY_OUTPUT to measure native miao geometry")
	}
	payload, err := os.ReadFile(requestsPath)
	if err != nil {
		t.Fatalf("read miao requests: %v", err)
	}
	var cases []struct {
		Name    string      `json:"name"`
		Request api.Request `json:"request"`
	}
	if err := json.Unmarshal(payload, &cases); err != nil {
		t.Fatalf("decode miao requests: %v", err)
	}
	if len(cases) != 13 {
		t.Fatalf("miao native case count = %d, want 13", len(cases))
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(executable), chromedp.DisableGPU)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancelAlloc()
	pageCtx, cancelPage := chromedp.NewContext(allocCtx)
	defer cancelPage()

	geometries := make([]miaoPageGeometry, 0, len(cases))
	tempDir := t.TempDir()
	for index, testCase := range cases {
		if strings.TrimSpace(testCase.Name) == "" {
			t.Fatal("miao case has no name")
		}
		width, height := testCase.Request.Options.Width, testCase.Request.Options.Height
		if width != 700 || height <= 0 {
			t.Fatalf("%s viewport = %dx%d, want 700 x content-derived height", testCase.Name, width, height)
		}
		casePath := filepath.Join(tempDir, fmt.Sprintf("miao-%02d.html", index))
		if err := os.WriteFile(casePath, []byte(testCase.Request.HTML), 0o644); err != nil {
			t.Fatalf("%s: write card: %v", testCase.Name, err)
		}
		cardURL := (&url.URL{Scheme: "file", Path: filepath.ToSlash(casePath)}).String()
		if err := chromedp.Do(pageCtx,
			chromedp.EmulateViewport(int64(width), int64(height)),
			chromedp.Navigate(cardURL),
			chromedp.WaitReady(chromedp.CSS("#ready")),
		); err != nil {
			t.Fatalf("%s: load card: %v", testCase.Name, err)
		}
		geometry, err := chromedp.Run(pageCtx, chromedp.Evaluate[miaoPageGeometry](miaoGeometryExpression))
		if err != nil {
			t.Fatalf("%s: measure card: %v", testCase.Name, err)
		}
		geometry.Name = testCase.Name
		geometry.ViewportWidth, geometry.ViewportHeight = float64(width), float64(height)
		geometries = append(geometries, geometry)
		assertMiaoGeometry(t, geometry)
	}
	encoded, err := json.MarshalIndent(geometries, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outputPath, append(encoded, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("measured %d native miao cards at %s", len(geometries), outputPath)
}

func assertMiaoGeometry(t *testing.T, geometry miaoPageGeometry) {
	t.Helper()
	if geometry.DocumentScrollHeight > geometry.ViewportHeight+1 {
		t.Errorf("%s: scrollHeight %.2f exceeds viewport %.2f", geometry.Name, geometry.DocumentScrollHeight, geometry.ViewportHeight)
	}
	if geometry.Footer.Bottom > geometry.ViewportHeight+0.5 {
		t.Errorf("%s: footer bottom %.2f exceeds viewport %.2f", geometry.Name, geometry.Footer.Bottom, geometry.ViewportHeight)
	}
	if geometry.HorizontalOverflow || geometry.DocumentScrollWidth > geometry.ViewportWidth+0.5 {
		t.Errorf("%s: horizontal overflow scrollWidth=%.2f viewport=%.2f", geometry.Name, geometry.DocumentScrollWidth, geometry.ViewportWidth)
	}
	if dimensionDiff(geometry.Backdrop.Left, 24) > 0.5 || dimensionDiff(geometry.Backdrop.Top, 24) > 0.5 || dimensionDiff(geometry.Backdrop.Width, 652) > 0.5 {
		t.Errorf("%s: backdrop = %+v, want 24,24 652px wide", geometry.Name, geometry.Backdrop)
	}
	if geometry.Container.Bottom > geometry.ViewportHeight-23.5 {
		t.Errorf("%s: container bottom %.2f exceeds transparent inset", geometry.Name, geometry.Container.Bottom)
	}
	if geometry.Header.Bottom > geometry.Footer.Top {
		t.Errorf("%s: header overlaps footer", geometry.Name)
	}
	for index, stat := range geometry.Stats {
		if stat.Height < 68.5 || stat.Height > 69.5 {
			t.Errorf("%s: stat %d height = %.2f, want 69", geometry.Name, index+1, stat.Height)
		}
	}
	if geometry.Usage.Bottom > geometry.Footer.Top+0.5 {
		t.Errorf("%s: usage overlaps footer by %.2f", geometry.Name, geometry.Usage.Bottom-geometry.Footer.Top)
	}
	if geometry.FooterContentGap > 24.5 || geometry.FooterContentGap < 13.5 {
		t.Errorf("%s: usage-to-footer gap = %.2f px, want 14px without overlap or being flush", geometry.Name, geometry.FooterContentGap)
	}
	if geometry.Name == "sr-damage" && geometry.PlanSwitch.Height == 0 {
		t.Errorf("sr-damage: plan switcher is missing")
	}
	if geometry.PlanSwitch.Height > 0 {
		if dimensionDiff(geometry.PlanSwitch.Height, 32) > 0.5 {
			t.Errorf("%s: plan switcher height = %.2f, want 32", geometry.Name, geometry.PlanSwitch.Height)
		}
		if dimensionDiff(geometry.PlanSwitchMarginTop, 8) > 0.5 {
			t.Errorf("%s: plan switcher margin-top = %.2f, want 8", geometry.Name, geometry.PlanSwitchMarginTop)
		}
		if dimensionDiff(geometry.PlanSwitch.Height+geometry.PlanSwitchMarginTop, 40) > 0.5 {
			t.Errorf("%s: plan switcher block = %.2f, want 40", geometry.Name, geometry.PlanSwitch.Height+geometry.PlanSwitchMarginTop)
		}
	}
	if len(geometry.ClippedTextElements) > 0 {
		t.Errorf("%s: clipped text: %v", geometry.Name, geometry.ClippedTextElements)
	}
	if len(geometry.OverlappingBlocks) > 0 {
		t.Errorf("%s: overlapping blocks: %v", geometry.Name, geometry.OverlappingBlocks)
	}
}

const miaoGeometryExpression = `(() => {
  const rect = (node) => {
    if (!node) return {top:0,bottom:0,left:0,right:0,width:0,height:0};
    const box = node.getBoundingClientRect();
    return {top:box.top,bottom:box.bottom,left:box.left,right:box.right,width:box.width,height:box.height};
  };
  const container = document.querySelector('.container');
  const usage = document.querySelector('.usage');
  const footer = document.querySelector('.footer');
  const clipped = [];
  const textSelector = '.title,.subtitle,.stat b,.stat span,.weapon-name,.weapon-meta,.weapon-source,.attr-tile span,.attr-tile b,.talent-item span,.talent-item b,.artifact-score b,.artifact-score span,.artifact-set span,.artifact-mini span,.artifact-mini b,.artifact-mini em,.damage-title,.damage-number span,.damage-number b,.damage-note,.artifact-position,.artifact-mark,.artifact-equip-name b,.artifact-equip-name span,.artifact-main span,.artifact-main b,.artifact-line span,.artifact-line b,.rule-note,.character-name,.character-meta,.uid-name,.uid-meta,.empty-binding,.plan-switch-label,.plan-chip,.plan-switch-current,.plan-switch-command,.usage p,.footer span,.row .name,.row .desc';
  for (const node of Array.from(document.querySelectorAll(textSelector))) {
    const box = rect(node);
    if (box.height === 0) continue;
    const vertical = node.scrollHeight > Math.ceil(box.height) + 1;
    const horizontal = node.scrollWidth > Math.ceil(box.width) + 1;
    if (vertical || horizontal) clipped.push((node.className || node.tagName) + ':scroll=' + node.scrollWidth + 'x' + node.scrollHeight + ':box=' + Math.ceil(box.width) + 'x' + Math.ceil(box.height));
  }
  const overlaps = [];
  const blockSelector = '.header,.stats,.weapon-strip,.native-section,.section-title,.attr-grid,.talent-strip,.artifact-summary-box,.artifact-mini-grid,.damage-list,.plan-switch,.damage-notes,.artifact-grid,.rule-note,.character-grid,.command-rows,.rows,.uid-rows,.usage,.footer';
  const blocks = Array.from(document.querySelectorAll(blockSelector)).filter((node) => rect(node).height > 0).sort((a,b) => rect(a).top - rect(b).top);
  for (let index = 1; index < blocks.length; index++) {
    const previous = rect(blocks[index-1]);
    const current = rect(blocks[index]);
    if (previous.bottom > current.top + 0.5 && previous.top <= current.top + 0.5) overlaps.push((blocks[index-1].className || blocks[index-1].tagName) + ' -> ' + (blocks[index].className || blocks[index].tagName) + ':' + (previous.bottom-current.top));
  }
  return {
    backdrop: rect(document.querySelector('.backdrop')),
    container: rect(container),
    header: rect(document.querySelector('.header')),
    stats: Array.from(document.querySelectorAll('.stat')).map(rect),
    usage: rect(usage),
    footer: rect(footer),
    documentScrollHeight: document.documentElement.scrollHeight,
    documentScrollWidth: document.documentElement.scrollWidth,
    horizontalOverflow: document.documentElement.scrollWidth > window.innerWidth + 1,
    clippedTextElements: clipped,
    overlappingBlocks: overlaps,
    footerContentGap: usage && footer ? rect(footer).top - rect(usage).bottom : 0,
    planSwitch: rect(document.querySelector('.plan-switch')),
    planSwitchMarginTop: (() => {
      const node = document.querySelector('.plan-switch');
      return node ? (parseFloat(getComputedStyle(node).marginTop) || 0) : 0;
    })()
  };
})()`
