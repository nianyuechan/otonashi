package phigros

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type staticConfig map[string]json.RawMessage

func (c staticConfig) Revision() uint64 { return 1 }

func (c staticConfig) Get(key string) (json.RawMessage, bool) {
	value, ok := c[key]
	return value, ok
}

type fakeSender struct {
	mu       sync.Mutex
	outgoing []sdk.Outgoing
}

func (s *fakeSender) SendMessage(_ context.Context, out sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outgoing = append(s.outgoing, out)
	return sdk.SendResult{MessageID: int64(len(s.outgoing))}, nil
}

func (s *fakeSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *fakeSender) messages() []sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdk.Outgoing(nil), s.outgoing...)
}

func (s *fakeSender) texts() []string {
	var texts []string
	for _, out := range s.messages() {
		for _, segment := range out.Message {
			if segment.Type != "text" {
				continue
			}
			if value, ok := segment.Data["text"].(string); ok {
				texts = append(texts, value)
			}
		}
	}
	return texts
}

func (s *fakeSender) imageCount() int {
	count := 0
	for _, out := range s.messages() {
		for _, segment := range out.Message {
			if segment.Type == "image" {
				count++
			}
		}
	}
	return count
}

func (s *fakeSender) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outgoing = nil
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	pic := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	pic.SetNRGBA(1, 1, color.NRGBA{R: 106, G: 133, B: 230, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, pic); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type fakeRenderer struct {
	mu       sync.Mutex
	requests []sdk.RenderRequest
	image    []byte
	err      error
}

func newFakeRenderer(t *testing.T) *fakeRenderer {
	t.Helper()
	return &fakeRenderer{image: testPNG(t)}
}

func (r *fakeRenderer) Render(context.Context, sdk.RenderRequest) (sdk.RenderImage, error) {
	return sdk.RenderImage{}, errors.New("phigros test renderer only supports RenderWithFallback")
}

func (r *fakeRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, request)
	if r.err != nil {
		return sdk.RenderOutcome{Err: r.err, Text: "渲染暂不可用"}
	}
	return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: append([]byte(nil), r.image...)}}
}

func (r *fakeRenderer) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}

func (r *fakeRenderer) lastRequest() sdk.RenderRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.requests) == 0 {
		return sdk.RenderRequest{}
	}
	return r.requests[len(r.requests)-1]
}

type fakeRouter struct {
	rules    []sdk.Rule
	handlers []sdk.HandlerFunc
}

func (r *fakeRouter) Rule(rule sdk.Rule, handler sdk.HandlerFunc) error {
	r.rules = append(r.rules, rule)
	r.handlers = append(r.handlers, handler)
	return nil
}

func (r *fakeRouter) Accept(sdk.AcceptFunc) error       { return nil }
func (r *fakeRouter) Task(sdk.Task, sdk.TaskFunc) error { return nil }

func newTestContext(sender sdk.Sender, renderer sdk.Renderer, cfg sdk.ConfigView, text string) *sdk.Context {
	return &sdk.Context{
		Event: &sdk.Event{
			PostType: "message", MessageType: "group", SelfID: 1, GroupID: 2, UserID: 3,
			Message: []sdk.Segment{sdk.Text(text)},
		},
		Sender:  sender,
		Render:  renderer,
		Config:  cfg,
		Runtime: sdk.RuntimeContext{AccountID: 1, GroupID: 2, UserID: 3, MessageType: "group"},
	}
}

func TestDescriptorAndConfigSchema(t *testing.T) {
	desc := New().Descriptor()
	if desc.ID != "phigros" || desc.Version != "1.2.0" || desc.Priority != 53 {
		t.Fatalf("descriptor = %+v", desc)
	}
	if len(desc.Events) != 1 || desc.Events[0] != "message" {
		t.Fatalf("events = %v", desc.Events)
	}
	if len(desc.Capabilities) != 3 {
		t.Fatalf("capabilities = %v", desc.Capabilities)
	}
	provider, ok := New().(sdk.ConfigSchemaProvider)
	if !ok {
		t.Fatal("plugin does not implement ConfigSchemaProvider")
	}
	schema := provider.ConfigSchema()
	if err := schema.Validate(); err != nil {
		t.Fatalf("schema invalid: %v", err)
	}
	fields := map[string]sdk.ConfigField{}
	for _, field := range schema.Fields {
		fields[field.Key] = field
		if field.Title == "" || field.Description == "" {
			t.Fatalf("field %q missing title or description", field.Key)
		}
	}
	wantKeys := []string{
		"enabled",
		"data_url",
		"local_data_dir",
		"illustration_dir",
		"illustration_url_template",
		"cache_ttl_minutes",
		"max_table_results",
		"allow_private_url",
		"timeout_ms",
	}
	if len(fields) != len(wantKeys) {
		t.Fatalf("fields = %d, want %d", len(fields), len(wantKeys))
	}
	if f := fields["enabled"]; f.Kind != sdk.ConfigFieldBool || f.Default != true {
		t.Fatalf("enabled = %+v", f)
	}
	if f := fields["data_url"]; f.Kind != sdk.ConfigFieldString || f.Default != "" {
		t.Fatalf("data_url = %+v", f)
	}
	if f := fields["local_data_dir"]; f.Kind != sdk.ConfigFieldString || f.Default != "" {
		t.Fatalf("local_data_dir = %+v", f)
	}
	if f := fields["illustration_dir"]; f.Kind != sdk.ConfigFieldString || f.Default != "" {
		t.Fatalf("illustration_dir = %+v", f)
	}
	if f := fields["illustration_url_template"]; f.Kind != sdk.ConfigFieldString || f.Default != "" {
		t.Fatalf("illustration_url_template = %+v", f)
	}
	if f := fields["cache_ttl_minutes"]; f.Kind != sdk.ConfigFieldInt || f.Default != 60 || f.Min == nil || *f.Min != 5 || f.Max == nil || *f.Max != 1440 {
		t.Fatalf("cache_ttl_minutes = %+v", f)
	}
	if f := fields["max_table_results"]; f.Kind != sdk.ConfigFieldInt || f.Default != 20 || f.Min == nil || *f.Min != 5 || f.Max == nil || *f.Max != 50 {
		t.Fatalf("max_table_results = %+v", f)
	}
	if f := fields["allow_private_url"]; f.Kind != sdk.ConfigFieldBool || f.Default != false {
		t.Fatalf("allow_private_url = %+v", f)
	}
	if f := fields["timeout_ms"]; f.Kind != sdk.ConfigFieldInt || f.Default != 10000 || f.Min == nil || *f.Min != 2000 || f.Max == nil || *f.Max != 30000 {
		t.Fatalf("timeout_ms = %+v", f)
	}
}

func TestRegisterRulesNoWildcard(t *testing.T) {
	router := &fakeRouter{}
	instance := NewWithOptions(Options{}).(*plugin)
	if err := instance.Register(router); err != nil {
		t.Fatal(err)
	}
	if len(router.rules) != 18 {
		t.Fatalf("rules = %d, want 18", len(router.rules))
	}
	compiled := make([]*regexp.Regexp, len(router.rules))
	for i, rule := range router.rules {
		if strings.Contains(rule.Pattern, ".*") {
			t.Fatalf("rule %q contains forbidden wildcard .*: %q", rule.ID, rule.Pattern)
		}
		if rule.Event != "message" || rule.Permission != sdk.PermissionAll || rule.Description == "" {
			t.Fatalf("rule %q missing metadata: %+v", rule.ID, rule)
		}
		compiled[i] = regexp.MustCompile(rule.Pattern)
	}
	for _, chat := range []string{"普通群聊消息", "#帮助", "#pid 12345", "#签到", "今天天气不错", "phi"} {
		for i, re := range compiled {
			if re.MatchString(chat) {
				t.Fatalf("rule %q unexpectedly matched %q", router.rules[i].ID, chat)
			}
		}
	}
	positives := []struct {
		idx  int
		text string
	}{
		{0, "#phi帮助"}, {0, "/PHI help"}, {0, "#phigros帮助"},
		{1, "#phi算分 15.5 98.5%"}, {1, "/phi rks算分 15 100"},
		{2, "#phi反推 15.5 14.2"}, {2, "/PHI反推 14 13.5"},
		{3, "#phi曲 Spasmodic"}, {3, "/phi song Igallta"}, {3, "#phi曲Spasmodic"}, {3, "#phi 曲 Spasmodic"},
		{4, "#phi定数 15.5"}, {4, "#phi定数 14.5-15.5"}, {4, "/phi table 14.5-15.5"},
		{5, "#phi随机"}, {5, "#phi rand 14.5-15.5 IN"},
		{6, "#phi tips"}, {6, "/PHI TIPS"},
		{7, "#phi绑定 abcdefghijklmnop1234"}, {7, "/phi bind Xy12Ab34Cd56Ef78Gh90"},
		{8, "#phi解绑"}, {8, "/phi unbind"},
		{9, "#phi更新"}, {9, "/PHI update"},
		{10, "#phi b30"}, {10, "#phi b19"}, {10, "#phi查分"}, {10, "#phi rks"}, {10, "/phi B30"},
		{11, "#phi单曲 Spasmodic"}, {11, "#phi score Glaciaxion"}, {11, "/phi 单曲 some song"}, {11, "#phi单曲Spasmodic"},
		{12, "#phi猜曲绘"}, {12, "#phi guess"}, {12, "/PHI Guess"},
		{13, "#phi开字母"}, {13, "#phi letter"},
		{14, "#phi提示"}, {14, "#phi hint"},
		{15, "#phi开 A"}, {15, "#phi开 曲"}, {15, "/phi 开 x"}, {15, "#phi开a"},
		{16, "#phi猜 Spasmodic"}, {16, "#phi答 测试"}, {16, "/phi 猜 some song"},
		{16, "#phi猜Swing Skip Drop"}, {16, "#phi猜<Swing Skip Drop>"}, {16, "#phi答Spasmodic"},
		{17, "#phi放弃"}, {17, "#phi答案"}, {17, "#phi结束"},
	}
	for _, tc := range positives {
		if !compiled[tc.idx].MatchString(tc.text) {
			t.Fatalf("rule %q missed %q", router.rules[tc.idx].ID, tc.text)
		}
	}
	if err := instance.Register(nil); err == nil {
		t.Fatal("Register(nil) returned nil error")
	}
}

func TestHelpCardBackgroundFallbackAndNoCaptureSelector(t *testing.T) {
	// Injected background URI.
	renderer := newFakeRenderer(t)
	var gotReq BackgroundImageRequest
	calls := 0
	instance := NewWithOptions(Options{
		Renderer: renderer,
		BackgroundImageWithOrigin: func(_ context.Context, req BackgroundImageRequest) BackgroundImage {
			calls++
			gotReq = req
			return BackgroundImage{URI: "data:image/png;base64,QUJD"}
		},
	}).(*plugin)
	sender := &fakeSender{}
	ctx := newTestContext(sender, nil, nil, "#phi帮助")
	ctx.Runtime = sdk.RuntimeContext{AccountID: 5, GroupID: 6, UserID: 7, MessageType: "group"}
	ctx.Event.UserID = 7
	if res, err := instance.handle(context.Background(), ctx); err != nil || res != sdk.Stop {
		t.Fatalf("help res=%v err=%v", res, err)
	}
	if calls != 1 || gotReq.AccountID != 5 || gotReq.GroupID != 6 || gotReq.UserID != 7 {
		t.Fatalf("bg calls=%d req=%+v", calls, gotReq)
	}
	if sender.imageCount() != 1 || len(sender.texts()) != 0 {
		t.Fatalf("help images=%d texts=%v", sender.imageCount(), sender.texts())
	}
	req := renderer.lastRequest()
	wantHeight := newHelpCardData("").Height
	if req.Options.CaptureSelector != "" || req.Options.Height != wantHeight || wantHeight <= 0 || !req.Options.OmitBackground {
		t.Fatalf("help options = %+v, want empty CaptureSelector and dynamic height %d", req.Options, wantHeight)
	}
	if !strings.Contains(req.HTML, `url("data:image/png;base64,QUJD")`) {
		t.Fatal("help card HTML missing injected backdrop URI")
	}

	// Empty hero falls back to gradient-only none.
	emptyRenderer := newFakeRenderer(t)
	emptyInst := NewWithOptions(Options{
		Renderer: emptyRenderer,
		BackgroundImageWithOrigin: func(context.Context, BackgroundImageRequest) BackgroundImage {
			return BackgroundImage{}
		},
	}).(*plugin)
	if res, err := emptyInst.handle(context.Background(), newTestContext(&fakeSender{}, nil, nil, "#phi help")); err != nil || res != sdk.Stop {
		t.Fatalf("empty hero res=%v err=%v", res, err)
	}
	if !strings.Contains(emptyRenderer.lastRequest().HTML, ",none,") {
		t.Fatal("empty hero should keep none gradient fallback")
	}

	// Render failure falls back to plain helpText.
	failRenderer := newFakeRenderer(t)
	failRenderer.err = errors.New("boom")
	failSender := &fakeSender{}
	failInst := NewWithOptions(Options{Renderer: failRenderer}).(*plugin)
	if res, err := failInst.handle(context.Background(), newTestContext(failSender, nil, nil, "#phigros帮助")); err != nil || res != sdk.Stop {
		t.Fatalf("fallback res=%v err=%v", res, err)
	}
	if texts := failSender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "【Phigros 音游工具") || failSender.imageCount() != 0 {
		t.Fatalf("fallback texts=%v images=%d", texts, failSender.imageCount())
	}
}

func assertGlassCardTemplateContract(t *testing.T, name, raw string) {
	t.Helper()
	for _, required := range []string{"{{.PosterCSS}}", "{{.BackgroundCSS}}", `class="poster-frame"`, `class="backdrop"`, `class="container"`, `id="ready"`} {
		if !strings.Contains(raw, required) {
			t.Fatalf("%s missing required %q", name, required)
		}
	}
	for _, banned := range []string{"http://", "https://", "<link", "<script", "oto-card", "OTONASHI_MEDIA_CARD"} {
		if strings.Contains(raw, banned) {
			t.Fatalf("%s contains forbidden %q", name, banned)
		}
	}
}

// assertLegacyDarkGlassTemplateStyle pins the shared styling of the unchanged
// table_card.html / calc_card.html templates from the previous restyle round.
func assertLegacyDarkGlassTemplateStyle(t *testing.T, name, raw string) {
	t.Helper()
	for _, required := range []string{
		// Single-layer glass: the outer sheet must not blur the backdrop again.
		"backdrop-filter: none; -webkit-backdrop-filter: none;",
		// Footer is vertically centered instead of pinned to the baseline.
		"padding: 10px 14px;",
		"min-height: 42px;",
		".footer span { transform: none; }",
		// Dark indigo translucent glass keeps white text readable over bright art.
		"background: rgba(14, 20, 48, .30);",
		"background: rgba(14, 20, 48, .24);",
		"background: rgba(14, 20, 48, .26);",
	} {
		if !strings.Contains(raw, required) {
			t.Fatalf("%s missing required %q", name, required)
		}
	}
}

// assertRandCardTemplateContract pins the clean-room rand_card.html redesign:
// a 16:9 full-art backdrop with only a bottom vignette and one compact glass
// info bar instead of the old hero panel plus four meta boxes.
func assertRandCardTemplateContract(t *testing.T, raw string) {
	t.Helper()
	for _, required := range []string{
		"min-height: 428px;",
		"padding: 16px 18px;",
		"justify-content: space-between;",
		"background-size: cover;",
		"background-position: center center;",
		"rgba(10, 14, 34, .58) 100%",
		".backdrop::after { content: none; }",
		"background: rgba(14, 20, 48, .42);",
		"backdrop-filter: blur(4px) saturate(1.1);",
		"background: rgba(14, 20, 48, .48);",
		`class="top-bar"`,
		`class="info-bar"`,
		`{{if gt .Notes 0}}<span class="notes-pill">`,
		`{{if and .Chapter (ne .Chapter "—")}}<span class="pill-badge chapter-badge">`,
		"PHIGROS · RANDOM",
		`class="footer" id="ready"`,
	} {
		if !strings.Contains(raw, required) {
			t.Fatalf("rand_card.html missing required %q", required)
		}
	}
	for _, banned := range []string{"hero-panel", "hero-const", "hero-notes", "hero-chart-bar", "meta-grid", "meta-box"} {
		if strings.Contains(raw, banned) {
			t.Fatalf("rand_card.html still contains legacy %q", banned)
		}
	}
}

// assertSongCardTemplateContract pins the clean-room song_card.html redesign:
// a full 16:9 artwork frame above a compact crystal info panel.
func assertSongCardTemplateContract(t *testing.T, raw string) {
	t.Helper()
	for _, required := range []string{
		"padding: 18px 20px;",
		"gap: 10px;",
		"overflow: hidden;",
		"filter: blur(22px) saturate(1.12);",
		"transform: scale(1.08);",
		"rgba(14, 18, 42, .56) 0%, rgba(12, 16, 38, .62) 55%, rgba(14, 18, 42, .68) 100%",
		"aspect-ratio: 16 / 9;",
		"border-radius: 14px;",
		`class="artwork-stage"`,
		`<img class="artwork-img" src="{{.CoverURI}}" alt="{{.Title}}" />`,
		"width: 100%; height: 100%; object-fit: cover; display: block;",
		"height: 24%;",
		"font-size: 22px;",
		"{{if .CoverURI}}",
		"{{else}}",
		`class="title-bar"`,
		"{{if not .CoverURI}}",
		"background: rgba(14, 20, 48, .44);",
		"backdrop-filter: blur(2px) saturate(1.08);",
		"background: rgba(14, 20, 48, .34);",
		"background: rgba(14, 20, 48, .36);",
		`<span class="chart-notes">{{if gt .Notes 0}}{{.Notes}} notes{{else}}—{{end}}</span>`,
		"PHIGROS · CATALOG",
		`class="footer" id="ready"`,
	} {
		if !strings.Contains(raw, required) {
			t.Fatalf("song_card.html missing required %q", required)
		}
	}
	for _, banned := range []string{"glass-panel", "meta-grid", "meta-box"} {
		if strings.Contains(raw, banned) {
			t.Fatalf("song_card.html still contains legacy %q", banned)
		}
	}
}

func assertRenderedGlassCardHTML(t *testing.T, name, html string, wantSubstrings ...string) {
	t.Helper()
	for _, banned := range []string{"{{.PosterCSS}}", "{{.BackgroundCSS}}", "http://", "https://", "<link", "<script", "ZgotmplZ", "oto-card"} {
		if strings.Contains(html, banned) {
			t.Fatalf("%s rendered HTML contains forbidden %q", name, banned)
		}
	}
	for _, required := range append([]string{`class="poster-frame"`, `class="backdrop"`, `class="container"`, `--glass-edge`, `id="ready"`}, wantSubstrings...) {
		if !strings.Contains(html, required) {
			t.Fatalf("%s rendered HTML missing %q", name, required)
		}
	}
}

func TestSongCardRenderAndFallbackAndCommands(t *testing.T) {
	assertGlassCardTemplateContract(t, "song_card.html", songCardHTMLRaw)
	assertGlassCardTemplateContract(t, "table_card.html", tableCardHTMLRaw)
	assertGlassCardTemplateContract(t, "rand_card.html", randCardHTMLRaw)
	assertGlassCardTemplateContract(t, "calc_card.html", calcCardHTMLRaw)
	assertSongCardTemplateContract(t, songCardHTMLRaw)
	assertRandCardTemplateContract(t, randCardHTMLRaw)
	assertLegacyDarkGlassTemplateStyle(t, "table_card.html", tableCardHTMLRaw)
	assertLegacyDarkGlassTemplateStyle(t, "calc_card.html", calcCardHTMLRaw)

	renderer := newFakeRenderer(t)
	instance := NewWithOptions(Options{Renderer: renderer}).(*plugin)
	sender := &fakeSender{}

	// #phi tips stays fast plain text without calling the renderer.
	if res, err := instance.handle(context.Background(), newTestContext(sender, nil, nil, "#phi tips")); err != nil || res != sdk.Stop {
		t.Fatalf("tips res=%v err=%v", res, err)
	}
	if texts := sender.texts(); len(texts) != 1 || !strings.HasPrefix(texts[0], "Phigros 小贴士：") || renderer.callCount() != 0 {
		t.Fatalf("tips texts=%v renderCalls=%d", texts, renderer.callCount())
	}

	// Song lookup renders card image (with .poster-frame capture selector) when catalog has a match.
	sample := instance.catalog.load(context.Background(), defaultConfig()).Songs
	if len(sample) == 0 {
		t.Fatal("built-in sample catalog is empty")
	}
	query := sample[0].Title
	sender.reset()
	if res, err := instance.handle(context.Background(), newTestContext(sender, nil, nil, "#phi曲 "+query)); err != nil || res != sdk.Stop {
		t.Fatalf("song res=%v err=%v", res, err)
	}
	if sender.imageCount() != 1 {
		t.Fatalf("song card imageCount = %d, texts = %v", sender.imageCount(), sender.texts())
	}
	req := renderer.lastRequest()
	if req.Options.CaptureSelector != ".poster-frame" || req.Options.Width != 760 || req.Options.DeviceScaleFactor != 2 || !req.Options.OmitBackground {
		t.Fatalf("song card req options=%+v", req.Options)
	}
	assertRenderedGlassCardHTML(t, "song_card", req.HTML, fallbackCatalogNotice, "PHIGROS · CATALOG", `class="title-bar"`)
	if strings.Contains(req.HTML, `class="artwork-stage"`) || strings.Contains(req.HTML, "data:image/") {
		t.Fatal("song card without cover must fall back to title-bar and not render artwork-stage")
	}

	// Render failure falls back to plain-text song info including fallback notice.
	failRenderer := newFakeRenderer(t)
	failRenderer.err = errors.New("render down")
	failSender := &fakeSender{}
	failInst := NewWithOptions(Options{Renderer: failRenderer}).(*plugin)
	if res, err := failInst.handle(context.Background(), newTestContext(failSender, nil, nil, "#phi song "+query)); err != nil || res != sdk.Stop {
		t.Fatalf("song fallback res=%v err=%v", res, err)
	}
	if texts := failSender.texts(); len(texts) != 1 || !strings.Contains(texts[0], query) || !strings.Contains(texts[0], fallbackCatalogNotice) {
		t.Fatalf("song fallback texts = %v", texts)
	}

	// Disabled plugin returns sdk.Next.
	disabledSender := &fakeSender{}
	if res, err := instance.handle(context.Background(), newTestContext(disabledSender, nil, staticConfig{"enabled": json.RawMessage("false")}, "#phi帮助")); err != nil || res != sdk.Next {
		t.Fatalf("disabled res=%v err=%v", res, err)
	}
}

func TestTableRandCalcCardsRenderAndFallback(t *testing.T) {
	// Happy-path renders for all 4 commands (+ impossible reverse mode).
	cases := []struct {
		name      string
		cmd       string
		wantText  []string
		wantPlain []string
	}{
		{
			name:      "table card",
			cmd:       "#phi定数 1-18",
			wantText:  []string{"CONSTANT TABLE", "定数表 1.0 – 18.0", "展示 20 条", "PHIGROS · TABLE", fallbackCatalogNotice},
			wantPlain: []string{"Phigros 定数表（1.0–18.0）", "未显示", fallbackCatalogNotice},
		},
		{
			name:      "rand card",
			cmd:       "#phi随机 14.5-16.5 IN",
			wantText:  []string{"RANDOM PICK", "14.5–16.5 · IN", "PHIGROS · RANDOM", fallbackCatalogNotice},
			wantPlain: []string{"Phigros 随机抽曲", "IN", fallbackCatalogNotice},
		},
		{
			name:      "calc card",
			cmd:       "#phi算分 15.5 100%",
			wantText:  []string{"单曲算分", "15.5000", "φ", "100.00%", "PHIGROS · CALC"},
			wantPlain: []string{"Phigros 单曲算分", "15.5000", "φ"},
		},
		{
			name:      "calc card below 70",
			cmd:       "#phi算分 15 69.99%",
			wantText:  []string{"单曲算分", "0.0000", "F", "低于 70%", "PHIGROS · CALC"},
			wantPlain: []string{"Phigros 单曲算分", "0.0000", "低于 70%"},
		},
		{
			name:      "reverse card reachable",
			cmd:       "#phi反推 15.5 14.2",
			wantText:  []string{"RKS 反推", "所需 ACC", "14.2000", "PHIGROS · CALC"},
			wantPlain: []string{"Phigros RKS 反推", "所需 ACC"},
		},
		{
			name:      "reverse card impossible",
			cmd:       "#phi反推 15 16",
			wantText:  []string{"RKS 反推", "无法达成", "超出上限", "16.0000", "PHIGROS · CALC"},
			wantPlain: []string{"无法达成", "16.0000"},
		},
		{
			name:      "reverse card below 70 threshold",
			cmd:       "#phi反推 15 1.0",
			wantText:  []string{"RKS 反推", "公式结果", "70.00%", "PHIGROS · CALC"},
			wantPlain: []string{"Phigros RKS 反推", "70.00%"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Available renderer -> card image (with injected global background for table/calc/reverse).
			renderer := newFakeRenderer(t)
			inst := NewWithOptions(Options{
				Renderer: renderer,
				BackgroundImageWithOrigin: func(context.Context, BackgroundImageRequest) BackgroundImage {
					return BackgroundImage{URI: "data:image/png;base64,QUJD"}
				},
			}).(*plugin)
			sender := &fakeSender{}
			if res, err := inst.handle(context.Background(), newTestContext(sender, nil, nil, tc.cmd)); err != nil || res != sdk.Stop {
				t.Fatalf("render res=%v err=%v", res, err)
			}
			if renderer.callCount() != 1 || sender.imageCount() != 1 || len(sender.texts()) != 0 {
				t.Fatalf("render calls=%d images=%d texts=%v", renderer.callCount(), sender.imageCount(), sender.texts())
			}
			req := renderer.lastRequest()
			if req.Options.CaptureSelector != ".poster-frame" || req.Options.WaitSelector != "#ready" || !req.Options.OmitBackground || req.Options.Width != 760 {
				t.Fatalf("render options = %+v", req.Options)
			}
			assertRenderedGlassCardHTML(t, tc.name, req.HTML, tc.wantText...)
			if !strings.HasPrefix(tc.cmd, "#phi随机") && !strings.Contains(req.HTML, "data:image/png;base64,QUJD") {
				t.Fatalf("%s missing injected global background URI", tc.name)
			}
			if strings.HasPrefix(tc.cmd, "#phi随机") && !strings.Contains(req.HTML, "none, linear-gradient") {
				t.Fatalf("%s without local cover should fall back to none gradient", tc.name)
			}

			// Nil renderer -> plain text fallback.
			nilSender := &fakeSender{}
			nilInst := NewWithOptions(Options{Renderer: nil}).(*plugin)
			if res, err := nilInst.handle(context.Background(), newTestContext(nilSender, nil, nil, tc.cmd)); err != nil || res != sdk.Stop {
				t.Fatalf("nil res=%v err=%v", res, err)
			}
			if nilSender.imageCount() != 0 || len(nilSender.texts()) != 1 {
				t.Fatalf("nil images=%d texts=%v", nilSender.imageCount(), nilSender.texts())
			}
			for _, want := range tc.wantPlain {
				if !strings.Contains(nilSender.texts()[0], want) {
					t.Fatalf("nil fallback missing %q in %q", want, nilSender.texts()[0])
				}
			}

			// Render error -> plain text fallback.
			errRenderer := newFakeRenderer(t)
			errRenderer.err = errors.New("render boom")
			errSender := &fakeSender{}
			errInst := NewWithOptions(Options{Renderer: errRenderer}).(*plugin)
			if res, err := errInst.handle(context.Background(), newTestContext(errSender, nil, nil, tc.cmd)); err != nil || res != sdk.Stop {
				t.Fatalf("err res=%v err=%v", res, err)
			}
			if errSender.imageCount() != 0 || len(errSender.texts()) != 1 {
				t.Fatalf("err images=%d texts=%v", errSender.imageCount(), errSender.texts())
			}
			for _, want := range tc.wantPlain {
				if !strings.Contains(errSender.texts()[0], want) {
					t.Fatalf("err fallback missing %q in %q", want, errSender.texts()[0])
				}
			}
		})
	}

	// Invalid, out-of-range, and 0-match commands must stay plain text without calling renderer.
	noRenderCases := []struct {
		name string
		cmd  string
		want string
	}{
		{name: "calc bad diff", cmd: "#phi算分 abc 98%", want: "定数格式无效"},
		{name: "calc diff out of range", cmd: "#phi算分 19 98", want: "定数超出范围"},
		{name: "calc acc out of range", cmd: "#phi算分 15 101%", want: "ACC 超出范围"},
		{name: "reverse bad target", cmd: "#phi反推 15 xyz", want: "目标 RKS 格式无效"},
		{name: "reverse negative target", cmd: "#phi反推 15 -1", want: "不能为负数"},
		{name: "reverse diff out of range", cmd: "#phi反推 0.5 0.2", want: "定数超出范围"},
		{name: "table bad range", cmd: "#phi定数 abc", want: "定数格式无效"},
		{name: "table zero matches", cmd: "#phi定数 17.9", want: "未找到符合条件的谱面"},
		{name: "rand bad arg", cmd: "#phi随机 abc", want: "参数无效"},
		{name: "rand bad diff", cmd: "#phi随机 14-15 XX", want: "难度仅支持"},
		{name: "rand zero matches", cmd: "#phi随机 17.9 AT", want: "没有符合条件的谱面"},
	}
	for _, tc := range noRenderCases {
		t.Run(tc.name, func(t *testing.T) {
			renderer := newFakeRenderer(t)
			inst := NewWithOptions(Options{Renderer: renderer}).(*plugin)
			sender := &fakeSender{}
			if res, err := inst.handle(context.Background(), newTestContext(sender, nil, nil, tc.cmd)); err != nil || res != sdk.Stop {
				t.Fatalf("res=%v err=%v", res, err)
			}
			if renderer.callCount() != 0 || sender.imageCount() != 0 || len(sender.texts()) != 1 || !strings.Contains(sender.texts()[0], tc.want) {
				t.Fatalf("calls=%d images=%d texts=%v want=%q", renderer.callCount(), sender.imageCount(), sender.texts(), tc.want)
			}
		})
	}
}

func TestTableCardDynamicViewportHeight(t *testing.T) {
	songs := make([]Song, 0, 55)
	for i := 0; i < 55; i++ {
		songs = append(songs, Song{
			ID:       fmt.Sprintf("song-%02d", i+1),
			Title:    fmt.Sprintf("Song %02d", i+1),
			Composer: "Composer",
			Charts: map[string]Chart{
				"IN": {Constant: 15.0, Notes: 1000, Charter: "Charter"},
			},
		})
	}
	payload, err := json.Marshal(songs)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	// Small result set (5 rows -> 520 + 5*64 = 840) clamps to floor 1600.
	smallRenderer := newFakeRenderer(t)
	smallInst := NewWithOptions(Options{Renderer: smallRenderer}).(*plugin)
	smallCfg := staticConfig{
		"data_url":          json.RawMessage(fmt.Sprintf("%q", server.URL)),
		"allow_private_url": json.RawMessage("true"),
		"max_table_results": json.RawMessage("5"),
	}
	if res, err := smallInst.handle(context.Background(), newTestContext(&fakeSender{}, nil, smallCfg, "#phi定数 15.0")); err != nil || res != sdk.Stop {
		t.Fatalf("small res=%v err=%v", res, err)
	}
	if smallRenderer.callCount() != 1 || smallRenderer.lastRequest().Options.Height != 1600 {
		t.Fatalf("small calls=%d height=%d, want 1/1600", smallRenderer.callCount(), smallRenderer.lastRequest().Options.Height)
	}

	// 25 rows -> 520 + 25*64 = 2120.
	midRenderer := newFakeRenderer(t)
	midInst := NewWithOptions(Options{Renderer: midRenderer}).(*plugin)
	midCfg := staticConfig{
		"data_url":          json.RawMessage(fmt.Sprintf("%q", server.URL)),
		"allow_private_url": json.RawMessage("true"),
		"max_table_results": json.RawMessage("25"),
	}
	if res, err := midInst.handle(context.Background(), newTestContext(&fakeSender{}, nil, midCfg, "#phi定数 15.0")); err != nil || res != sdk.Stop {
		t.Fatalf("25-row res=%v err=%v", res, err)
	}
	if midRenderer.callCount() != 1 || midRenderer.lastRequest().Options.Height != 520+25*64 {
		t.Fatalf("25-row calls=%d height=%d, want 1/%d", midRenderer.callCount(), midRenderer.lastRequest().Options.Height, 520+25*64)
	}
	if !strings.Contains(midRenderer.lastRequest().HTML, "展示 25 条") || !strings.Contains(midRenderer.lastRequest().HTML, "还有 30 条") {
		t.Fatal("25-row table card missing count badge or remaining hint")
	}

	// 50 rows -> 520 + 50*64 = 3720.
	maxRenderer := newFakeRenderer(t)
	maxInst := NewWithOptions(Options{Renderer: maxRenderer}).(*plugin)
	maxCfg := staticConfig{
		"data_url":          json.RawMessage(fmt.Sprintf("%q", server.URL)),
		"allow_private_url": json.RawMessage("true"),
		"max_table_results": json.RawMessage("50"),
	}
	if res, err := maxInst.handle(context.Background(), newTestContext(&fakeSender{}, nil, maxCfg, "#phi定数 15.0")); err != nil || res != sdk.Stop {
		t.Fatalf("50-row res=%v err=%v", res, err)
	}
	if maxRenderer.callCount() != 1 || maxRenderer.lastRequest().Options.Height != 520+50*64 {
		t.Fatalf("50-row calls=%d height=%d, want 1/%d", maxRenderer.callCount(), maxRenderer.lastRequest().Options.Height, 520+50*64)
	}
	if !strings.Contains(maxRenderer.lastRequest().HTML, "展示 50 条") || !strings.Contains(maxRenderer.lastRequest().HTML, "还有 5 条") {
		t.Fatal("50-row table card missing count badge or remaining hint")
	}
}

func TestSongAndRandAmbientCoverCards(t *testing.T) {
	infoDir := t.TempDir()
	illDir := t.TempDir()
	emptyIllDir := t.TempDir()

	infoCSV := "id,song,composer,illustrator,EZ,HD,IN,AT\n" +
		"demo.track,Demo Track,Demo Composer,Demo Artist,CharterE,CharterH,CharterI,CharterA\n"
	diffCSV := "id,EZ,HD,IN,AT\n" +
		"demo.track,3.0,8.5,14.2,16.1\n"
	nickYAML := "Demo Track:\n  - 演示曲\n"

	if err := os.WriteFile(filepath.Join(infoDir, "info.csv"), []byte(infoCSV), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(infoDir, "difficulty.csv"), []byte(diffCSV), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(infoDir, "nicklist.yaml"), []byte(nickYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(illDir, "demo.track.png"), testPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}

	makeCfg := func(coverDir string) staticConfig {
		return staticConfig{
			"local_data_dir":   json.RawMessage(fmt.Sprintf("%q", infoDir)),
			"illustration_dir": json.RawMessage(fmt.Sprintf("%q", coverDir)),
		}
	}
	assertNoForbidden := func(t *testing.T, name, html string) {
		t.Helper()
		for _, banned := range []string{"{{.PosterCSS}}", "{{.BackgroundCSS}}", "http://", "https://", "<link", "<script", "ZgotmplZ", "oto-card"} {
			if strings.Contains(html, banned) {
				t.Fatalf("%s contains forbidden %q", name, banned)
			}
		}
	}

	for _, tc := range []struct {
		name          string
		cmd           string
		footer        string
		wantCover     []string
		forbidCover   []string
		wantNoCover   []string
		forbidNoCover []string
	}{
		{
			name:          "song card by alias",
			cmd:           "#phi曲 演示曲",
			footer:        "PHIGROS · CATALOG",
			wantCover:     []string{`class="artwork-stage"`, `class="artwork-img"`, `src="data:image/png;base64,`, `class="info-panel"`},
			forbidCover:   []string{`class="title-bar"`},
			wantNoCover:   []string{`class="title-bar"`, `class="info-panel"`},
			forbidNoCover: []string{`class="artwork-stage"`, `class="artwork-img"`, "data:image/"},
		},
		{
			name:          "rand card",
			cmd:           "#phi随机 14.2 IN",
			footer:        "PHIGROS · RANDOM",
			wantCover:     []string{`class="top-bar"`, `class="info-bar"`},
			forbidCover:   []string{`class="artwork-stage"`, "hero-panel", "meta-grid"},
			wantNoCover:   []string{`class="info-bar"`},
			forbidNoCover: []string{"data:image/"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// With synthetic local cover -> PosterGlassCSS frame + data URI, no fallback notice.
			renderer := newFakeRenderer(t)
			inst := NewWithOptions(Options{Renderer: renderer}).(*plugin)
			sender := &fakeSender{}
			if res, err := inst.handle(context.Background(), newTestContext(sender, nil, makeCfg(illDir), tc.cmd)); err != nil || res != sdk.Stop {
				t.Fatalf("with-cover res=%v err=%v", res, err)
			}
			if renderer.callCount() != 1 || sender.imageCount() != 1 || len(sender.texts()) != 0 {
				t.Fatalf("with-cover calls=%d images=%d texts=%v", renderer.callCount(), sender.imageCount(), sender.texts())
			}
			html := renderer.lastRequest().HTML
			assertNoForbidden(t, tc.name+" with-cover", html)
			for _, want := range append([]string{`class="poster-frame"`, `class="backdrop"`, `class="container"`, "--glass-edge", "data:image/png;base64,", "Demo Track", tc.footer, `id="ready"`}, tc.wantCover...) {
				if !strings.Contains(html, want) {
					t.Fatalf("with-cover HTML missing %q", want)
				}
			}
			for _, bad := range tc.forbidCover {
				if strings.Contains(html, bad) {
					t.Fatalf("with-cover HTML unexpectedly contained %q", bad)
				}
			}
			if strings.Contains(html, fallbackCatalogNotice) {
				t.Fatalf("local CSV catalog should not show fallback notice")
			}

			// Without cover -> PosterGlassCSS gradient fallback (none, no data URI).
			noCoverRenderer := newFakeRenderer(t)
			noCoverInst := NewWithOptions(Options{Renderer: noCoverRenderer}).(*plugin)
			noCoverSender := &fakeSender{}
			if res, err := noCoverInst.handle(context.Background(), newTestContext(noCoverSender, nil, makeCfg(emptyIllDir), tc.cmd)); err != nil || res != sdk.Stop {
				t.Fatalf("no-cover res=%v err=%v", res, err)
			}
			noCoverHTML := noCoverRenderer.lastRequest().HTML
			assertNoForbidden(t, tc.name+" no-cover", noCoverHTML)
			if !strings.Contains(noCoverHTML, `class="poster-frame"`) || !strings.Contains(noCoverHTML, "none, linear-gradient") || strings.Contains(noCoverHTML, "data:image/") {
				t.Fatalf("no-cover HTML did not fall back to gradient-only poster")
			}
			for _, want := range tc.wantNoCover {
				if !strings.Contains(noCoverHTML, want) {
					t.Fatalf("no-cover HTML missing %q", want)
				}
			}
			for _, bad := range tc.forbidNoCover {
				if strings.Contains(noCoverHTML, bad) {
					t.Fatalf("no-cover HTML unexpectedly contained %q", bad)
				}
			}

			// Render error / nil renderer -> plain text fallback without fallbackCatalogNotice.
			failRenderer := newFakeRenderer(t)
			failRenderer.err = errors.New("render boom")
			failSender := &fakeSender{}
			failInst := NewWithOptions(Options{Renderer: failRenderer}).(*plugin)
			if res, err := failInst.handle(context.Background(), newTestContext(failSender, nil, makeCfg(illDir), tc.cmd)); err != nil || res != sdk.Stop {
				t.Fatalf("fail res=%v err=%v", res, err)
			}
			if failSender.imageCount() != 0 || len(failSender.texts()) != 1 || !strings.Contains(failSender.texts()[0], "Demo Track") || strings.Contains(failSender.texts()[0], fallbackCatalogNotice) {
				t.Fatalf("fail fallback images=%d texts=%v", failSender.imageCount(), failSender.texts())
			}

			nilSender := &fakeSender{}
			nilInst := NewWithOptions(Options{Renderer: nil}).(*plugin)
			if res, err := nilInst.handle(context.Background(), newTestContext(nilSender, nil, makeCfg(illDir), tc.cmd)); err != nil || res != sdk.Stop {
				t.Fatalf("nil res=%v err=%v", res, err)
			}
			if nilSender.imageCount() != 0 || len(nilSender.texts()) != 1 || !strings.Contains(nilSender.texts()[0], "Demo Track") || strings.Contains(nilSender.texts()[0], fallbackCatalogNotice) {
				t.Fatalf("nil fallback images=%d texts=%v", nilSender.imageCount(), nilSender.texts())
			}
		})
	}
}

func TestClearAmbientBackdropAndNotesDisplay(t *testing.T) {
	infoDir := t.TempDir()
	illDir := t.TempDir()

	infoCSV := strings.Join([]string{
		"id,song,composer,illustrator,EZ,HD,IN,AT",
		"demo.zero,Zero Notes Track,Comp,Art,CE,,CI,",
		"demo.full,Full Notes Track,Comp,Art,CE,,CI,",
	}, "\n")
	diffCSV := strings.Join([]string{
		"id,EZ,HD,IN,AT",
		"demo.zero,4.0,,14.0,",
		"demo.full,5.0,,15.2,",
	}, "\n")
	infoList := `{"demo.zero":{"bpm":"--","chapter":"--"},"demo.full":{"bpm":"168","chapter":"Test Chapter"}}`
	notesInfo := `{"demo.full":{"EZ":{"t":[100,20,30,10]},"IN":{"t":[500,100,80,40]}}}`

	for name, content := range map[string]string{
		"info.csv":       infoCSV,
		"difficulty.csv": diffCSV,
		"infolist.json":  infoList,
		"notesInfo.json": notesInfo,
	} {
		if err := os.WriteFile(filepath.Join(infoDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"demo.zero.png", "demo.full.png"} {
		if err := os.WriteFile(filepath.Join(illDir, name), testPNG(t), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := staticConfig{
		"local_data_dir":   json.RawMessage(fmt.Sprintf("%q", infoDir)),
		"illustration_dir": json.RawMessage(fmt.Sprintf("%q", illDir)),
	}

	// Verify PosterGlassCSS clarity, translucent glass tiles, and 0 notes hidden.
	for _, tc := range []struct {
		name      string
		cmd       string
		wantHTML  []string
		forbid    []string
		wantPlain []string
		banPlain  []string
	}{
		{
			name: "song card zero notes hidden",
			cmd:  "#phi曲 Zero Notes Track",
			wantHTML: []string{
				`class="poster-frame"`,
				`class="backdrop"`,
				`class="container"`,
				"--glass-edge",
				"data:image/png;base64,",
				`class="artwork-stage"`,
				`<img class="artwork-img" src="data:image/png;base64,`,
				"filter: blur(22px) saturate(1.12);",
				"background: rgba(14, 20, 48, .44);",
				"background: rgba(14, 20, 48, .34);",
				"backdrop-filter: blur(2px) saturate(1.08);",
				`<span class="chart-notes">—</span>`,
			},
			forbid:    []string{">0 notes<", "· 0 notes", "ZgotmplZ", "oto-card", `chapter-badge">`},
			wantPlain: []string{"Zero Notes Track", "IN 14.0 · 谱师：CI"},
			banPlain:  []string{"· 0 notes"},
		},
		{
			name: "rand card zero notes hidden",
			cmd:  "#phi随机 14.0 IN",
			wantHTML: []string{
				`class="poster-frame"`,
				`class="backdrop"`,
				`class="container"`,
				"--glass-edge",
				"data:image/png;base64,",
				`class="top-bar"`,
				`class="info-bar"`,
				"background: rgba(14, 20, 48, .48);",
				"backdrop-filter: blur(4px) saturate(1.1);",
				"曲师 Comp · 谱师 CI · BPM —",
			},
			forbid:    []string{`class="notes-pill"`, `chapter-badge">`, ">0 notes<", "ZgotmplZ", "oto-card", "hero-panel", "meta-grid"},
			wantPlain: []string{"Zero Notes Track", "谱面：IN 14.0\n"},
			banPlain:  []string{"· 0 notes"},
		},
		{
			name: "song card full infolist and notesInfo",
			cmd:  "#phi曲 Full Notes Track",
			wantHTML: []string{
				`class="poster-frame"`,
				"data:image/png;base64,",
				`class="artwork-stage"`,
				`<img class="artwork-img" src="data:image/png;base64,`,
				"Test Chapter",
				"168",
				"160 notes",
				"720 notes",
			},
			forbid:    []string{">0 notes<", "ZgotmplZ", "oto-card"},
			wantPlain: []string{"章节：Test Chapter · BPM：168", "IN 15.2 · 720 notes · 谱师：CI"},
			banPlain:  []string{"· 0 notes"},
		},
		{
			name: "rand card full infolist and notesInfo",
			cmd:  "#phi随机 15.2 IN",
			wantHTML: []string{
				`class="poster-frame"`,
				"data:image/png;base64,",
				`chapter-badge">Test Chapter<`,
				"168",
				`<span class="notes-pill">720 notes</span>`,
				`<span class="diff-badge diff-IN">IN</span>`,
				`<span class="info-const">15.2</span>`,
			},
			forbid:    []string{">0 notes<", "ZgotmplZ", "oto-card"},
			wantPlain: []string{"谱面：IN 15.2 · 720 notes"},
			banPlain:  []string{"· 0 notes"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			renderer := newFakeRenderer(t)
			inst := NewWithOptions(Options{Renderer: renderer}).(*plugin)
			sender := &fakeSender{}
			if res, err := inst.handle(context.Background(), newTestContext(sender, nil, cfg, tc.cmd)); err != nil || res != sdk.Stop {
				t.Fatalf("render res=%v err=%v", res, err)
			}
			if renderer.callCount() != 1 || sender.imageCount() != 1 {
				t.Fatalf("calls=%d images=%d texts=%v", renderer.callCount(), sender.imageCount(), sender.texts())
			}
			html := renderer.lastRequest().HTML
			for _, want := range tc.wantHTML {
				if !strings.Contains(html, want) {
					t.Fatalf("HTML missing %q", want)
				}
			}
			for _, bad := range tc.forbid {
				if strings.Contains(html, bad) {
					t.Fatalf("HTML unexpectedly contained %q", bad)
				}
			}

			nilSender := &fakeSender{}
			nilInst := NewWithOptions(Options{Renderer: nil}).(*plugin)
			if res, err := nilInst.handle(context.Background(), newTestContext(nilSender, nil, cfg, tc.cmd)); err != nil || res != sdk.Stop {
				t.Fatalf("plain res=%v err=%v", res, err)
			}
			if nilSender.imageCount() != 0 || len(nilSender.texts()) != 1 {
				t.Fatalf("plain images=%d texts=%v", nilSender.imageCount(), nilSender.texts())
			}
			plain := nilSender.texts()[0]
			for _, want := range tc.wantPlain {
				if !strings.Contains(plain, want) {
					t.Fatalf("plain fallback missing %q in %q", want, plain)
				}
			}
			for _, bad := range tc.banPlain {
				if strings.Contains(plain, bad) {
					t.Fatalf("plain fallback unexpectedly contained %q in %q", bad, plain)
				}
			}
		})
	}
}
