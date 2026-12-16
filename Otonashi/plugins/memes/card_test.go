package memes

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// fakeRenderer records render requests and returns a scripted outcome.
type fakeRenderer struct {
	mu       sync.Mutex
	requests []sdk.RenderRequest
	outcome  sdk.RenderOutcome
}

func (r *fakeRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, request)
	if r.outcome.Image != nil {
		return *r.outcome.Image, nil
	}
	return sdk.RenderImage{}, r.outcome.Err
}

func (r *fakeRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, request)
	return r.outcome
}

func (r *fakeRenderer) last(t *testing.T) sdk.RenderRequest {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.requests) == 0 {
		t.Fatal("no render request recorded")
	}
	return r.requests[len(r.requests)-1]
}

// TestMemeListCardSummaryHTML pins the offline card contract: inline only, a
// #ready node for the wait selector, and the full corpus facts visible.
func TestMemeListCardSummaryHTML(t *testing.T) {
	f := newMemeFixture(t)
	card := f.plugin.listCard("")
	if !strings.Contains(card.fallback, "768") || !strings.Contains(card.fallback, "1090") {
		t.Fatalf("summary fallback lost corpus counts: %q", card.fallback)
	}
	html, err := renderMemeListCard(card)
	if err != nil {
		t.Fatalf("renderMemeListCard: %v", err)
	}
	for _, want := range []string{"土块表情", "768", "1090", "动漫游戏", `id="ready"`, "TONASHI"} {
		if !strings.Contains(html, want) {
			t.Fatalf("summary card HTML misses %q", want)
		}
	}
	for _, forbidden := range []string{"http://", "https://", "url(file:", "url(../", "url(/"} {
		if strings.Contains(html, forbidden) {
			t.Fatalf("summary card HTML contains external resource %q", forbidden)
		}
	}
	if card.height <= 0 {
		t.Fatalf("summary card height = %d, want positive", card.height)
	}
}

func TestMemeListCardGlassLayersHTML(t *testing.T) {
	f := newMemeFixture(t)
	html, err := renderMemeListCard(f.plugin.listCard(""))
	if err != nil {
		t.Fatalf("renderMemeListCard: %v", err)
	}
	for _, want := range []string{
		"html,body{background:transparent}",
		".backdrop{position:absolute;inset:24px;overflow:hidden;border-radius:22px",
		"backdrop-filter:blur(2px)",
		"backdrop-filter:blur(2px) saturate(1.12)",
		"backdrop-filter:blur(2px) saturate(1.08)",
		"backdrop-filter:blur(3px)",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("glass card HTML misses %q", want)
		}
	}
	if strings.Contains(html, "body::after") {
		t.Fatal("glass card still paints an opaque page-level overlay outside the rounded card")
	}
}

func TestMemeListCardStatsStackVertically(t *testing.T) {
	f := newMemeFixture(t)
	html, err := renderMemeListCard(f.plugin.listCard(""))
	if err != nil {
		t.Fatalf("renderMemeListCard: %v", err)
	}
	for _, want := range []string{
		".stat b{display:block;font-size:24px;line-height:30px;color:#F5F7FF;text-shadow:0 0 2px rgba(8,12,34,.7)}",
		".stat span{display:block;font-size:12px;line-height:17px;color:#DCE5FF}",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("stat value and label must stack vertically; HTML misses %q", want)
		}
	}
}

// TestMemeListCardFilterHTML checks the filtered card lists template keys and
// trigger keywords, and that its height follows the row count.
func TestMemeListCardFilterHTML(t *testing.T) {
	f := newMemeFixture(t)
	filtered := f.plugin.listCard("打棒球")
	html, err := renderMemeListCard(filtered)
	if err != nil {
		t.Fatalf("renderMemeListCard: %v", err)
	}
	for _, want := range []string{"打棒球", "play_baseball", `id="ready"`} {
		if !strings.Contains(html, want) {
			t.Fatalf("filtered card HTML misses %q", want)
		}
	}
	summary := f.plugin.listCard("")
	if filtered.height >= summary.height {
		t.Fatalf("filtered height %d should be shorter than summary height %d", filtered.height, summary.height)
	}
	// A tag with many templates must produce a taller card than a single-keyword
	// filter, proving the height is content-driven instead of fixed.
	tagged := f.plugin.listCard("米哈游")
	if tagged.height <= filtered.height {
		t.Fatalf("tag height %d should exceed single-keyword height %d", tagged.height, filtered.height)
	}
}

// TestListCommandRendersImage drives the full handler with a working renderer:
// the reply becomes one image and the request uses the offline render options.
func TestListCommandRendersImage(t *testing.T) {
	f := newMemeFixture(t)
	renderer := &fakeRenderer{outcome: sdk.RenderOutcome{Image: &sdk.RenderImage{Data: testPNG(t), Width: 1400, Height: 800}}}
	ctx := f.context("#土块表情列表")
	ctx.Render = renderer
	if _, err := f.plugin.handleList(context.Background(), ctx); err != nil {
		t.Fatalf("handleList: %v", err)
	}
	out := f.sender.last(t)
	if len(out.Message) != 1 || out.Message[0].Type != "image" {
		t.Fatalf("reply = %+v, want one rendered image", out.Message)
	}
	request := renderer.last(t)
	if !strings.Contains(request.HTML, "768") || !strings.Contains(request.HTML, `id="ready"`) {
		t.Fatal("render request HTML lost the corpus summary or ready node")
	}
	options := request.Options
	if options.Width != 760 || options.DeviceScaleFactor != 2 {
		t.Fatalf("render options = %+v, want width 760 and DSF 2", options)
	}
	if options.WaitSelector != "#ready" || options.WaitUntil != sdk.WaitDocumentStable {
		t.Fatalf("wait options = %q/%q, want #ready/document_stable", options.WaitSelector, options.WaitUntil)
	}
	if options.Height <= 0 {
		t.Fatalf("render height = %d, want positive", options.Height)
	}
}

// TestListCommandRenderFailureFallsBackToText proves a render outage never
// loses the list: the user still gets the complete text index plus a hint.
func TestListCommandRenderFailureFallsBackToText(t *testing.T) {
	f := newMemeFixture(t)
	renderer := &fakeRenderer{outcome: sdk.RenderOutcome{Text: "渲染服务暂不可用", Err: context.DeadlineExceeded}}
	ctx := f.context("#土块表情列表")
	ctx.Render = renderer
	if _, err := f.plugin.handleList(context.Background(), ctx); err != nil {
		t.Fatalf("handleList: %v", err)
	}
	out := f.sender.last(t)
	if len(out.Message) != 1 || out.Message[0].Type != "text" {
		t.Fatalf("reply = %+v, want the text fallback", out.Message)
	}
	text := textOf(out)
	if !strings.Contains(text, "768") || !strings.Contains(text, "1090") {
		t.Fatalf("fallback lost the corpus counts: %q", text)
	}
	if !strings.Contains(text, "渲染提示") {
		t.Fatalf("fallback lost the render hint: %q", text)
	}
}

// TestPluginDescriptorDeclaresRender updates the capability contract: image
// answers require CapabilityRender or the facade rejects the call.
func TestPluginDescriptorDeclaresRender(t *testing.T) {
	f := newMemeFixture(t)
	capabilities := map[sdk.Capability]bool{}
	for _, capability := range f.plugin.Descriptor().Capabilities {
		capabilities[capability] = true
	}
	if !capabilities[sdk.CapabilityRender] {
		t.Fatal("memes descriptor does not declare CapabilityRender")
	}
}
