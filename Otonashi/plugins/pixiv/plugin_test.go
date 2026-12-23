package pixiv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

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

func (r *fakeRenderer) Render(_ context.Context, _ sdk.RenderRequest) (sdk.RenderImage, error) {
	return sdk.RenderImage{}, errors.New("pixiv test renderer only supports RenderWithFallback")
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

func (r *fakeRenderer) lastHTML() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.requests) == 0 {
		return ""
	}
	return r.requests[len(r.requests)-1].HTML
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

type claimedArbiter struct{}

func (claimedArbiter) ClaimsText(string) bool           { return true }
func (claimedArbiter) ClaimsLiteral(string) bool        { return true }
func (claimedArbiter) ClaimsHigherPriority(string) bool { return true }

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

// pixivTestEnv wires one local Pixiv API server, one local image server and
// the production client pointed at both through a rewriting transport.
type pixivTestEnv struct {
	t         *testing.T
	api       *httptest.Server
	img       *httptest.Server
	transport *rewriteTransport
	renderer  *fakeRenderer
	sender    *fakeSender
	plugin    *plugin

	mu          sync.Mutex
	detailBody  []byte
	pagesBody   []byte
	coverStatus int
	imageStatus int
	imageBytes  []byte
	apiPaths    []string
	apiURIs     []string
	imgPaths    []string
	apiHeaders  []http.Header
	imgHeaders  []http.Header
	// routes maps a request URI (or path) to a canned JSON response for the
	// phase-2 novel, series and ranking endpoints.
	routes map[string][]byte
	// failImageSubstrings marks image paths that should answer 404.
	failImageSubstrings []string
}

func newPixivTestEnv(t *testing.T, detailOverrides map[string]any) *pixivTestEnv {
	t.Helper()
	env := &pixivTestEnv{
		t: t, detailBody: detailJSON(t, detailOverrides),
		coverStatus: http.StatusOK, imageStatus: http.StatusOK, imageBytes: testPNG(t),
	}
	env.api = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.mu.Lock()
		env.apiPaths = append(env.apiPaths, r.URL.Path)
		env.apiURIs = append(env.apiURIs, r.URL.RequestURI())
		env.apiHeaders = append(env.apiHeaders, r.Header.Clone())
		detail, pages := env.detailBody, env.pagesBody
		var routeBody []byte
		var hasRoute bool
		if env.routes != nil {
			routeBody, hasRoute = env.routes[r.URL.RequestURI()]
			if !hasRoute {
				routeBody, hasRoute = env.routes[r.URL.Path]
			}
		}
		env.mu.Unlock()
		if hasRoute {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(routeBody)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/pages"):
			if pages == nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(pages)
		case strings.HasPrefix(r.URL.Path, "/ajax/illust/"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(detail)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(env.api.Close)
	env.img = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.mu.Lock()
		env.imgPaths = append(env.imgPaths, r.URL.Path)
		env.imgHeaders = append(env.imgHeaders, r.Header.Clone())
		status := env.imageStatus
		if strings.Contains(r.URL.Path, "master1200") {
			status = env.coverStatus
		}
		for _, fragment := range env.failImageSubstrings {
			if fragment != "" && strings.Contains(r.URL.Path, fragment) {
				status = http.StatusNotFound
				break
			}
		}
		body := env.imageBytes
		env.mu.Unlock()
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write(body)
		}
	}))
	t.Cleanup(env.img.Close)
	imgURL, err := url.Parse(env.img.URL)
	if err != nil {
		t.Fatal(err)
	}
	env.transport = &rewriteTransport{target: imgURL, inner: env.img.Client().Transport}
	env.renderer = newFakeRenderer(t)
	env.sender = &fakeSender{}
	instance := NewWithOptions(Options{
		HTTPClient: &http.Client{Transport: env.transport},
		APIBase:    env.api.URL,
		Renderer:   env.renderer,
		Now:        func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) },
	})
	plugin, ok := instance.(*plugin)
	if !ok {
		t.Fatalf("NewWithOptions returned %T", instance)
	}
	env.plugin = plugin
	return env
}

func (env *pixivTestEnv) setDetail(t *testing.T, overrides map[string]any) {
	t.Helper()
	payload := detailJSON(t, overrides)
	env.mu.Lock()
	env.detailBody = payload
	env.mu.Unlock()
}

func (env *pixivTestEnv) setPages(t *testing.T, count int) {
	t.Helper()
	payload := pagesJSON(t, count)
	env.mu.Lock()
	env.pagesBody = payload
	env.mu.Unlock()
}

func (env *pixivTestEnv) setStatus(coverStatus, imageStatus int) {
	env.mu.Lock()
	env.coverStatus = coverStatus
	env.imageStatus = imageStatus
	env.mu.Unlock()
}

func (env *pixivTestEnv) recordedAPI() (paths []string, headers []http.Header) {
	env.mu.Lock()
	defer env.mu.Unlock()
	return append([]string(nil), env.apiPaths...), append([]http.Header(nil), env.apiHeaders...)
}

func (env *pixivTestEnv) recordedAPIURIs() []string {
	env.mu.Lock()
	defer env.mu.Unlock()
	return append([]string(nil), env.apiURIs...)
}

// setRoute installs one canned JSON response for a request URI (or path).
func (env *pixivTestEnv) setRoute(uri string, payload []byte) {
	env.mu.Lock()
	defer env.mu.Unlock()
	if env.routes == nil {
		env.routes = map[string][]byte{}
	}
	env.routes[uri] = payload
}

// failImagesContaining makes any image request whose path contains one of the
// fragments answer 404 (used to simulate thumbnail/cover failures).
func (env *pixivTestEnv) failImagesContaining(fragments ...string) {
	env.mu.Lock()
	defer env.mu.Unlock()
	env.failImageSubstrings = append(env.failImageSubstrings, fragments...)
}

func (env *pixivTestEnv) recordedImages() (paths []string, headers []http.Header) {
	env.mu.Lock()
	defer env.mu.Unlock()
	return append([]string(nil), env.imgPaths...), append([]http.Header(nil), env.imgHeaders...)
}

func (env *pixivTestEnv) run(t *testing.T, text string, cfg sdk.ConfigView) (sdk.Result, error, *sdk.Context) {
	t.Helper()
	ctx := newTestContext(env.sender, nil, cfg, text)
	result, err := env.plugin.handle(context.Background(), ctx)
	return result, err, ctx
}

func TestDescriptorAndSchema(t *testing.T) {
	descriptor := New().Descriptor()
	if descriptor.ID != "pixiv" || descriptor.Version != "1.0.0" || descriptor.Priority != 51 {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	if len(descriptor.Capabilities) != 2 {
		t.Fatalf("capabilities = %v", descriptor.Capabilities)
	}
	capabilities := map[sdk.Capability]bool{}
	for _, capability := range descriptor.Capabilities {
		capabilities[capability] = true
	}
	if !capabilities[sdk.CapabilityMessages] || !capabilities[sdk.CapabilityRender] {
		t.Fatalf("capabilities = %v, want messages+render only", descriptor.Capabilities)
	}
	if len(descriptor.Events) != 1 || descriptor.Events[0] != "message" {
		t.Fatalf("events = %v", descriptor.Events)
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
			t.Fatalf("field %q lacks title or description", field.Key)
		}
	}
	wantKeys := []string{"enabled", "cookie", "proxy_url", "pximg_mirror", "auto_parse_links", "send_images", "max_images", "send_novel_content", "max_novel_segments", "allow_r18", "timeout_ms"}
	if len(fields) != len(wantKeys) {
		t.Fatalf("schema fields = %d, want %d", len(fields), len(wantKeys))
	}
	for _, key := range wantKeys {
		if _, ok := fields[key]; !ok {
			t.Fatalf("schema missing %q", key)
		}
	}
	if field := fields["enabled"]; field.Kind != sdk.ConfigFieldBool || field.Default != true {
		t.Fatalf("enabled = %+v", field)
	}
	if field := fields["cookie"]; field.Kind != sdk.ConfigFieldString || !field.Secret {
		t.Fatalf("cookie = %+v, want secret string", field)
	}
	if field := fields["proxy_url"]; field.Kind != sdk.ConfigFieldString || field.Default != "" {
		t.Fatalf("proxy_url = %+v", field)
	}
	if field := fields["pximg_mirror"]; field.Kind != sdk.ConfigFieldString || field.Default != "" {
		t.Fatalf("pximg_mirror = %+v", field)
	}
	if field := fields["auto_parse_links"]; field.Kind != sdk.ConfigFieldBool || field.Default != true {
		t.Fatalf("auto_parse_links = %+v", field)
	}
	if field := fields["send_images"]; field.Kind != sdk.ConfigFieldBool || field.Default != true {
		t.Fatalf("send_images = %+v", field)
	}
	if field := fields["max_images"]; field.Kind != sdk.ConfigFieldInt || field.Default != 3 ||
		field.Min == nil || *field.Min != 1 || field.Max == nil || *field.Max != 10 {
		t.Fatalf("max_images = %+v", field)
	}
	if field := fields["send_novel_content"]; field.Kind != sdk.ConfigFieldBool || field.Default != true {
		t.Fatalf("send_novel_content = %+v", field)
	}
	if field := fields["max_novel_segments"]; field.Kind != sdk.ConfigFieldInt || field.Default != 3 ||
		field.Min == nil || *field.Min != 1 || field.Max == nil || *field.Max != 10 {
		t.Fatalf("max_novel_segments = %+v", field)
	}
	if field := fields["allow_r18"]; field.Kind != sdk.ConfigFieldBool || field.Default != false {
		t.Fatalf("allow_r18 = %+v", field)
	}
	if field := fields["timeout_ms"]; field.Kind != sdk.ConfigFieldInt || field.Default != 12000 ||
		field.Min == nil || *field.Min != 2000 || field.Max == nil || *field.Max != 30000 {
		t.Fatalf("timeout_ms = %+v", field)
	}
}

func TestRegisterRules(t *testing.T) {
	router := &fakeRouter{}
	plugin := NewWithOptions(Options{}).(*plugin)
	if err := plugin.Register(router); err != nil {
		t.Fatal(err)
	}
	if len(router.rules) != 7 || len(router.handlers) != 7 {
		t.Fatalf("rules = %d handlers = %d, want 7/7", len(router.rules), len(router.handlers))
	}
	want := []struct{ id, pattern string }{
		{"pixiv.help", `(?i)^[#/]?(?:pixiv|p站)(?:帮助|help)\s*$`},
		{"pixiv.illust", `(?i)^[#/]?(?:pid|pixiv)\s+(\d{1,12})\s*$`},
		{"pixiv.link", `(?i)pixiv\.net/(?:[a-z]{2}/)?artworks/(\d{1,12})`},
		{"pixiv.novel", `(?i)^[#/]?(?:pnid|pixiv小说)\s+(\d{1,12})\s*$`},
		{"pixiv.novel_series", `(?i)^[#/]?(?:pns|pixiv小说系列)\s+(\d{1,12})\s*$`},
		{"pixiv.novel_link", `(?i)pixiv\.net/novel/(?:show\.php\?[^\s]*\bid=(\d{1,12})|series/(\d{1,12}))`},
		{"pixiv.ranking", `(?i)^[#/]?(?:pixiv|p站)(日榜|周榜|月榜)\s*$`},
	}
	for index, expected := range want {
		rule := router.rules[index]
		if rule.ID != expected.id || rule.Pattern != expected.pattern {
			t.Fatalf("rule[%d] = %q %q, want %q %q", index, rule.ID, rule.Pattern, expected.id, expected.pattern)
		}
		if rule.Event != "message" || rule.Permission != sdk.PermissionAll || rule.Description == "" {
			t.Fatalf("rule %q missing metadata: %+v", rule.ID, rule)
		}
		if rule.Pattern == ".*" || rule.Pattern == "^.*$" || rule.Pattern == "" {
			t.Fatalf("rule %q uses a wildcard pattern", rule.ID)
		}
	}
	compiled := make([]*regexp.Regexp, len(router.rules))
	for index, rule := range router.rules {
		compiled[index] = regexp.MustCompile(rule.Pattern)
	}
	for _, chat := range []string{"普通群聊消息", "今天天气不错", "周末 游戏 咖啡"} {
		for index, pattern := range compiled {
			if pattern.MatchString(chat) {
				t.Fatalf("rule %q shadows ordinary chat %q", router.rules[index].ID, chat)
			}
		}
	}
	if compiled[0].MatchString("pixiv 12345") || compiled[1].MatchString("看看 pixiv 12345 吧") || compiled[2].MatchString("https://example.com/artworks/12345") {
		t.Fatal("rule patterns are not narrow enough")
	}
	if compiled[3].MatchString("#pixiv小说系列 123") || compiled[4].MatchString("#pixiv小说 123") || compiled[5].MatchString("#pnid 123") || compiled[6].MatchString("pixiv 12345") {
		t.Fatal("novel/ranking patterns are not narrow enough")
	}
	if compiled[0].MatchString("#pixiv帮助") == false || compiled[1].MatchString("#pid 12345") == false || compiled[2].MatchString("https://www.pixiv.net/artworks/12345") == false ||
		compiled[3].MatchString("#pnid 12345") == false || compiled[3].MatchString("#pixiv小说 12345") == false ||
		compiled[4].MatchString("#pns 98765") == false || compiled[4].MatchString("#pixiv小说系列 98765") == false ||
		compiled[5].MatchString("https://www.pixiv.net/novel/show.php?id=12345") == false || compiled[5].MatchString("https://www.pixiv.net/novel/series/98765") == false ||
		compiled[6].MatchString("#pixiv日榜") == false || compiled[6].MatchString("#p站月榜") == false {
		t.Fatal("rule patterns miss their canonical commands")
	}
	if err := plugin.Register(nil); err == nil {
		t.Fatal("Register(nil) returned nil error")
	}
}

func TestHelpCommand(t *testing.T) {
	env := newPixivTestEnv(t, nil)
	variants := []string{"#pixiv帮助", "/pixivhelp", "#p站帮助", "PIXIVHELP", "pixivhelp"}
	for index, text := range variants {
		env.sender.reset()
		result, err, _ := env.run(t, text, nil)
		if err != nil || result != sdk.Stop {
			t.Fatalf("%q: result = %v err = %v", text, result, err)
		}
		if env.sender.imageCount() != 1 || len(env.sender.texts()) != 0 {
			t.Fatalf("%q: want one help card image, got images=%d texts=%v", text, env.sender.imageCount(), env.sender.texts())
		}
		if env.renderer.callCount() != index+1 {
			t.Fatalf("%q: renderer calls = %d, want %d", text, env.renderer.callCount(), index+1)
		}
	}
	apiPaths, _ := env.recordedAPI()
	imagePaths, _ := env.recordedImages()
	if len(apiPaths) != 0 || len(imagePaths) != 0 {
		t.Fatalf("help called the network: api=%v img=%v", apiPaths, imagePaths)
	}
	request := env.renderer.lastRequest()
	options := request.Options
	wantHeight := newHelpCardData("").Height
	if options.Width != 760 || options.Height != wantHeight || wantHeight <= 0 || options.DeviceScaleFactor != 2 ||
		options.WaitUntil != sdk.WaitDocumentStable || options.WaitSelector != "#ready" ||
		options.CaptureSelector != "" || !options.OmitBackground {
		t.Fatalf("help render options = %+v, want full-page height %d and no capture selector", options, wantHeight)
	}
	html := env.renderer.lastHTML()
	for _, want := range []string{
		`<div class="backdrop" aria-hidden="true"></div>`,
		`class="container"`, `class="header"`, `class="stats"`, `class="section-title"`,
		`class="row command-row"`, `class="usage"`, `class="footer" id="ready"`,
		`--glass-edge:rgba(226,232,255,.30)`,
		`,none,`,
		`<div class="title">Pixiv 解析</div>`,
		`<div class="subtitle">PIXIV MENU · 插画 / 小说 / 排行榜 · v1.0.0</div>`,
		`#pixiv帮助 / #p站帮助`,
		`#pid &lt;作品ID&gt; / #pixiv &lt;作品ID&gt;`,
		`#pnid &lt;小说ID&gt; / #pixiv小说 &lt;小说ID&gt;`,
		`#pns &lt;系列ID&gt; / #pixiv小说系列 &lt;系列ID&gt;`,
		`pixiv.net/artworks/&lt;作品ID&gt;`,
		`pixiv.net/novel/show.php?id=&lt;ID&gt; / pixiv.net/novel/series/&lt;ID&gt;`,
		`#pixiv日榜 / #p站日榜`,
		`#pixiv月榜 / #p站月榜`,
		`max_images`, `max_novel_segments`, `send_novel_content`,
		`R-18 / R-18G 拦截`, `allow_r18`, `proxy_url`, `cookie`,
		`OTONASHI · 音无`, `PIXIV MENU · v1.0.0`, `1/1`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("help card HTML missing %q", want)
		}
	}
}

func TestHelpCardUsesInjectedBackdrop(t *testing.T) {
	renderer := newFakeRenderer(t)
	var gotRequest BackgroundImageRequest
	var calls int
	instance, ok := NewWithOptions(Options{
		Renderer: renderer,
		BackgroundImageWithOrigin: func(_ context.Context, request BackgroundImageRequest) BackgroundImage {
			calls++
			gotRequest = request
			return BackgroundImage{URI: "data:image/png;base64,QUJD", Original: []byte{1, 2, 3}, OriginalMIME: "image/png"}
		},
	}).(*plugin)
	if !ok {
		t.Fatal("NewWithOptions did not return *plugin")
	}
	sender := &fakeSender{}
	ctx := newTestContext(sender, nil, nil, "#pixiv帮助")
	ctx.Runtime = sdk.RuntimeContext{AccountID: 5, GroupID: 6, UserID: 7, MessageType: "group"}
	ctx.Event.UserID = 7
	result, err := instance.handle(context.Background(), ctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result = %v err = %v", result, err)
	}
	if calls != 1 {
		t.Fatalf("background provider calls = %d, want 1", calls)
	}
	if gotRequest.AccountID != 5 || gotRequest.GroupID != 6 || gotRequest.UserID != 7 {
		t.Fatalf("background request = %+v", gotRequest)
	}
	request := renderer.lastRequest()
	options := request.Options
	if options.CaptureSelector != "" {
		t.Fatalf("help render must not capture a selector: %+v", options)
	}
	if want := newHelpCardData("").Height; options.Height != want || want <= 0 {
		t.Fatalf("help height = %d, want dynamic %d", options.Height, want)
	}
	html := request.HTML
	if !strings.Contains(html, `url("data:image/png;base64,QUJD")`) || !strings.Contains(html, "data:image/png;base64,QUJD") {
		t.Fatal("help card HTML missing the injected backdrop URI")
	}
	if strings.Contains(html, ",none,") {
		t.Fatal("injected backdrop should replace the none fallback")
	}

	// Zero Runtime falls back to the Event SelfID / GroupID identifiers.
	fallbackInstance, _ := NewWithOptions(Options{
		Renderer: newFakeRenderer(t),
		BackgroundImageWithOrigin: func(_ context.Context, request BackgroundImageRequest) BackgroundImage {
			gotRequest = request
			return BackgroundImage{URI: "data:image/png;base64,QUJD"}
		},
	}).(*plugin)
	fallbackCtx := newTestContext(&fakeSender{}, nil, nil, "#pixiv帮助")
	fallbackCtx.Runtime = sdk.RuntimeContext{}
	fallbackCtx.Event.SelfID = 9
	fallbackCtx.Event.GroupID = 10
	fallbackCtx.Event.UserID = 11
	if result, err := fallbackInstance.handle(context.Background(), fallbackCtx); err != nil || result != sdk.Stop {
		t.Fatalf("fallback result = %v err = %v", result, err)
	}
	if gotRequest.AccountID != 9 || gotRequest.GroupID != 10 || gotRequest.UserID != 11 {
		t.Fatalf("fallback request = %+v", gotRequest)
	}

	// An empty provider image keeps the gradient-only none fallback.
	emptyRenderer := newFakeRenderer(t)
	emptyInstance, _ := NewWithOptions(Options{
		Renderer: emptyRenderer,
		BackgroundImageWithOrigin: func(context.Context, BackgroundImageRequest) BackgroundImage {
			return BackgroundImage{}
		},
	}).(*plugin)
	emptySender := &fakeSender{}
	if result, err := emptyInstance.handle(context.Background(), newTestContext(emptySender, nil, nil, "#pixiv帮助")); err != nil || result != sdk.Stop {
		t.Fatalf("empty backdrop result = %v err = %v", result, err)
	}
	emptyHTML := emptyRenderer.lastHTML()
	if !strings.Contains(emptyHTML, ",none,") || strings.Contains(emptyHTML, `url("data:image`) {
		t.Fatal("empty backdrop URI should keep the gradient-only none fallback")
	}
}

func TestHelpFallsBackToText(t *testing.T) {
	// A render failure falls back to the original plain helpText.
	env := newPixivTestEnv(t, nil)
	env.renderer.err = errors.New("renderer exploded")
	result, err, _ := env.run(t, "#pixiv帮助", nil)
	if err != nil || result != sdk.Stop {
		t.Fatalf("render-failure result = %v err = %v", result, err)
	}
	texts := env.sender.texts()
	if len(texts) != 1 || env.sender.imageCount() != 0 {
		t.Fatalf("render-failure reply = %v images=%d", texts, env.sender.imageCount())
	}
	for _, want := range []string{"【Pixiv 插画/漫画解析】", "#pixiv帮助", "#pid", "max_images", "R-18"} {
		if !strings.Contains(texts[0], want) {
			t.Fatalf("fallback help text missing %q: %q", want, texts[0])
		}
	}

	// No renderer at all (no Context.Render and no Options.Renderer) -> text.
	textEnv := newPixivTestEnv(t, nil)
	textEnv.plugin.renderer = nil
	result, err, _ = textEnv.run(t, "#p站帮助", nil)
	if err != nil || result != sdk.Stop {
		t.Fatalf("no-renderer result = %v err = %v", result, err)
	}
	if fallback := textEnv.sender.texts(); len(fallback) != 1 || !strings.Contains(fallback[0], "#pid") || textEnv.sender.imageCount() != 0 {
		t.Fatalf("no-renderer reply = %v images=%d", fallback, textEnv.sender.imageCount())
	}
}

func TestIllustCommandSendsCardAndSingleImage(t *testing.T) {
	env := newPixivTestEnv(t, map[string]any{"aiType": 2})
	result, err, _ := env.run(t, "#pid 12345", nil)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result = %v err = %v", result, err)
	}
	apiPaths, apiHeaders := env.recordedAPI()
	if len(apiPaths) != 1 || apiPaths[0] != "/ajax/illust/12345" {
		t.Fatalf("api paths = %v", apiPaths)
	}
	checkPixivHeaders(t, apiHeaders[0], "")
	imagePaths, imageHeaders := env.recordedImages()
	if len(imagePaths) != 2 {
		t.Fatalf("image requests = %v, want cover + one original", imagePaths)
	}
	if !strings.Contains(imagePaths[0], "master1200") || imagePaths[1] != "/img-original/img/2026/01/02/12345_p0.png" {
		t.Fatalf("image order = %v", imagePaths)
	}
	checkPixivHeaders(t, imageHeaders[0], "")
	checkPixivHeaders(t, imageHeaders[1], "")
	if env.renderer.callCount() != 1 {
		t.Fatalf("renderer calls = %d", env.renderer.callCount())
	}
	request := env.renderer.lastRequest()
	options := request.Options
	if options.Width != 760 || options.DeviceScaleFactor != 2 || options.WaitSelector != "#ready" ||
		options.WaitUntil != sdk.WaitDocumentStable || options.CaptureSelector != ".oto-card" || !options.OmitBackground {
		t.Fatalf("render options = %+v", options)
	}
	messages := env.sender.messages()
	if len(messages) != 2 {
		t.Fatalf("outgoing messages = %d, want card + one image", len(messages))
	}
	if env.sender.imageCount() != 2 {
		t.Fatalf("image segments = %d, want 2", env.sender.imageCount())
	}
	if texts := env.sender.texts(); len(texts) != 0 {
		t.Fatalf("unexpected text replies = %v", texts)
	}

	html := env.renderer.lastHTML()
	for _, want := range []string{
		`class="oto-card has-ambient"`, `class="ambient-cover"`, `class="oto-glass-wash"`, `class="oto-motif"`,
		`class="cover-wrap"`, `class="cover-frame"`, `class="cover-scrim"`,
		`class="cover-badge badge-platform">PIXIV<`, `class="cover-badge badge-ai">AI 生成<`,
		`class="video-title">测试标题</h1>`,
		`class="up-pill"`, `class="up-tag">画师<`, `测试画师`, `PID 12345`, `2026.01.02`,
		`class="tags-row"`, `class="tag-chip">女孩<`, `class="tag-chip">original<`,
		`class="desc-card"`, `class="desc-text">这是 简介 &amp; 说明</div>`,
		`grid-template-columns: repeat(4, minmax(0, 1fr))`,
		`class="stat-val">1.2万</div>`, `class="stat-val">678</div>`, `class="stat-val">100</div>`, `class="stat-val">5</div>`,
		`<span>浏览</span>`, `<span>点赞</span>`, `<span>收藏</span>`, `<span>评论</span>`,
		`OTONASHI · 音无`, `PIXIV · ARTWORK`, `id="ready"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("card HTML missing %q", want)
		}
	}
	if strings.Contains(html, `class="cover-badge badge-pages"`) {
		t.Fatal("single-page card rendered the page badge")
	}
	if strings.Contains(html, `class="cover-frame is-portrait"`) {
		t.Fatal("landscape card marked the cover as portrait")
	}
	if strings.Contains(html, "http://") || strings.Contains(html, "https://") {
		t.Fatal("card HTML leaks an external URL")
	}
}

func TestPixivCommandAliasAndSlashPrefix(t *testing.T) {
	env := newPixivTestEnv(t, nil)
	for _, text := range []string{"#pixiv 12345", "/pid 12345", "PID 12345"} {
		env.sender.reset()
		env.renderer.mu.Lock()
		env.renderer.requests = nil
		env.renderer.mu.Unlock()
		result, err, _ := env.run(t, text, staticConfig{"send_images": json.RawMessage("false")})
		if err != nil || result != sdk.Stop {
			t.Fatalf("%q: result = %v err = %v", text, result, err)
		}
		if env.renderer.callCount() != 1 {
			t.Fatalf("%q: renderer calls = %d", text, env.renderer.callCount())
		}
	}
}

func TestLinkAutoParseAndDisable(t *testing.T) {
	env := newPixivTestEnv(t, nil)
	result, err, _ := env.run(t, "快看这个 https://www.pixiv.net/artworks/12345 太好看了", nil)
	if err != nil || result != sdk.Stop {
		t.Fatalf("link result = %v err = %v", result, err)
	}
	apiPaths, _ := env.recordedAPI()
	if len(apiPaths) == 0 || apiPaths[0] != "/ajax/illust/12345" {
		t.Fatalf("api paths = %v", apiPaths)
	}
	if env.renderer.callCount() != 1 || env.sender.imageCount() != 2 {
		t.Fatalf("link render=%d images=%d", env.renderer.callCount(), env.sender.imageCount())
	}

	// A language-prefixed URL extracts the id from the link itself.
	env2 := newPixivTestEnv(t, map[string]any{"illustId": "67890", "id": "67890"})
	result, err, _ = env2.run(t, "https://www.pixiv.net/en/artworks/67890", staticConfig{"send_images": json.RawMessage("false")})
	if err != nil || result != sdk.Stop {
		t.Fatalf("localized link result = %v err = %v", result, err)
	}
	apiPaths, _ = env2.recordedAPI()
	if len(apiPaths) != 1 || apiPaths[0] != "/ajax/illust/67890" {
		t.Fatalf("localized api paths = %v", apiPaths)
	}

	// auto_parse_links=false leaves the message to the next plugin.
	disabledEnv := newPixivTestEnv(t, nil)
	result, err, _ = disabledEnv.run(t, "https://www.pixiv.net/artworks/12345", staticConfig{"auto_parse_links": json.RawMessage("false")})
	if err != nil || result != sdk.Next {
		t.Fatalf("auto_parse_links=false result = %v err = %v", result, err)
	}
	apiPaths, _ = disabledEnv.recordedAPI()
	if len(apiPaths) != 0 || disabledEnv.renderer.callCount() != 0 || disabledEnv.sender.imageCount() != 0 {
		t.Fatalf("auto_parse_links=false still acted: api=%v render=%d", apiPaths, disabledEnv.renderer.callCount())
	}

	// Other links are ignored entirely.
	neutralEnv := newPixivTestEnv(t, nil)
	if result, _, _ := neutralEnv.run(t, "https://example.com/artworks/12345", nil); result != sdk.Next {
		t.Fatalf("foreign link result = %v", result)
	}
	apiPaths, _ = neutralEnv.recordedAPI()
	if len(apiPaths) != 0 {
		t.Fatalf("foreign link called api: %v", apiPaths)
	}
}

func TestR18BlockedByDefaultAndAllowed(t *testing.T) {
	env := newPixivTestEnv(t, map[string]any{"xRestrict": 1})
	result, err, _ := env.run(t, "#pid 12345", nil)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result = %v err = %v", result, err)
	}
	texts := env.sender.texts()
	if len(texts) != 1 || texts[0] != "该作品为 R-18 / 限制级内容，当前配置已拦截。" {
		t.Fatalf("r18 reply = %v", texts)
	}
	if env.renderer.callCount() != 0 {
		t.Fatalf("r18 blocked artwork still rendered: %d", env.renderer.callCount())
	}
	imagePaths, _ := env.recordedImages()
	if len(imagePaths) != 0 {
		t.Fatalf("r18 blocked artwork downloaded images before blocking: %v", imagePaths)
	}
	apiPaths, _ := env.recordedAPI()
	if len(apiPaths) != 1 {
		t.Fatalf("api paths = %v, want metadata only", apiPaths)
	}

	// Tag-based R-18 is blocked the same way.
	tagEnv := newPixivTestEnv(t, map[string]any{
		"tags": map[string]any{"tags": []map[string]any{{"tag": "R-18G", "translated_tag_name": ""}}},
	})
	result, err, _ = tagEnv.run(t, "#pid 12345", nil)
	if err != nil || result != sdk.Stop {
		t.Fatalf("tag r18 result = %v err = %v", result, err)
	}
	if texts := tagEnv.sender.texts(); len(texts) != 1 || texts[0] != r18BlockedText {
		t.Fatalf("tag r18 reply = %v", texts)
	}
	if tagEnv.renderer.callCount() != 0 || tagEnv.sender.imageCount() != 0 {
		t.Fatal("tag r18 artwork was rendered")
	}

	// allow_r18=true lets the same artwork through.
	allowedEnv := newPixivTestEnv(t, map[string]any{"xRestrict": 1})
	result, err, _ = allowedEnv.run(t, "#pid 12345", staticConfig{"allow_r18": json.RawMessage("true")})
	if err != nil || result != sdk.Stop {
		t.Fatalf("allowed result = %v err = %v", result, err)
	}
	if allowedEnv.renderer.callCount() != 1 || allowedEnv.sender.imageCount() != 2 {
		t.Fatalf("allowed render=%d images=%d", allowedEnv.renderer.callCount(), allowedEnv.sender.imageCount())
	}
}

func TestMultiPageMaxImagesTruncation(t *testing.T) {
	env := newPixivTestEnv(t, map[string]any{"pageCount": 5})
	env.setPages(t, 5)
	result, err, _ := env.run(t, "#pid 12345", nil)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result = %v err = %v", result, err)
	}
	apiPaths, _ := env.recordedAPI()
	if len(apiPaths) != 2 || apiPaths[0] != "/ajax/illust/12345" || apiPaths[1] != "/ajax/illust/12345/pages" {
		t.Fatalf("api paths = %v", apiPaths)
	}
	imagePaths, _ := env.recordedImages()
	if len(imagePaths) != 4 {
		t.Fatalf("image requests = %v, want cover + 3 pages", imagePaths)
	}
	for index := 1; index <= 3; index++ {
		want := fmt.Sprintf("/img-original/img/2026/01/02/12345_p%d.png", index-1)
		if imagePaths[index] != want {
			t.Fatalf("page image[%d] = %q, want %q", index, imagePaths[index], want)
		}
	}
	if got := env.sender.imageCount(); got != 4 {
		t.Fatalf("image segments = %d, want card + 3 pages", got)
	}
	texts := env.sender.texts()
	if len(texts) != 1 || !strings.Contains(texts[0], "已发送 3 / 5 页") || !strings.Contains(texts[0], "还有 2 页未发送") {
		t.Fatalf("remaining hint = %v", texts)
	}

	// max_images=2 truncates to two pages and reports the remaining three.
	env2 := newPixivTestEnv(t, map[string]any{"pageCount": 5})
	env2.setPages(t, 5)
	if result, err, _ := env2.run(t, "#pid 12345", staticConfig{"max_images": json.RawMessage("2")}); err != nil || result != sdk.Stop {
		t.Fatalf("max2 result = %v err = %v", result, err)
	}
	if got := env2.sender.imageCount(); got != 3 {
		t.Fatalf("max2 image segments = %d, want card + 2 pages", got)
	}
	if texts := env2.sender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "已发送 2 / 5 页") || !strings.Contains(texts[0], "还有 3 页未发送") {
		t.Fatalf("max2 hint = %v", texts)
	}

	// max_images above the page count sends every page with no remaining hint.
	env3 := newPixivTestEnv(t, map[string]any{"pageCount": 5})
	env3.setPages(t, 5)
	if result, err, _ := env3.run(t, "#pid 12345", staticConfig{"max_images": json.RawMessage("10")}); err != nil || result != sdk.Stop {
		t.Fatalf("max10 result = %v err = %v", result, err)
	}
	if got := env3.sender.imageCount(); got != 6 {
		t.Fatalf("max10 image segments = %d, want card + 5 pages", got)
	}
	if texts := env3.sender.texts(); len(texts) != 0 {
		t.Fatalf("max10 unexpected hint = %v", texts)
	}

	// send_images=false skips the pages call and sends only the card.
	env4 := newPixivTestEnv(t, map[string]any{"pageCount": 5})
	env4.setPages(t, 5)
	if result, err, _ := env4.run(t, "#pid 12345", staticConfig{"send_images": json.RawMessage("false")}); err != nil || result != sdk.Stop {
		t.Fatalf("send_images=false result = %v err = %v", result, err)
	}
	apiPaths, _ = env4.recordedAPI()
	if len(apiPaths) != 1 || apiPaths[0] != "/ajax/illust/12345" {
		t.Fatalf("send_images=false api paths = %v", apiPaths)
	}
	imagePaths, _ = env4.recordedImages()
	if len(imagePaths) != 1 {
		t.Fatalf("send_images=false image requests = %v, want cover only", imagePaths)
	}
	if got := env4.sender.imageCount(); got != 1 {
		t.Fatalf("send_images=false image segments = %d, want 1 card", got)
	}
	if texts := env4.sender.texts(); len(texts) != 0 {
		t.Fatalf("send_images=false text replies = %v", texts)
	}
}

func TestCardHTMLWithAndWithoutCover(t *testing.T) {
	// Portrait artwork uses the blurred underlay and a contained foreground.
	portraitEnv := newPixivTestEnv(t, map[string]any{"width": 900, "height": 1200, "pageCount": 3, "aiType": 2})
	portraitEnv.setPages(t, 3)
	if result, err, _ := portraitEnv.run(t, "#pid 12345", staticConfig{"send_images": json.RawMessage("false")}); err != nil || result != sdk.Stop {
		t.Fatalf("portrait result = %v err = %v", result, err)
	}
	portraitHTML := portraitEnv.renderer.lastHTML()
	for _, want := range []string{
		`class="cover-frame is-portrait"`, `class="cover-bg"`, `class="cover-fg"`,
		`object-fit: contain`, `class="cover-badge badge-pages">1 / 3 P<`, `AI 生成`,
	} {
		if !strings.Contains(portraitHTML, want) {
			t.Fatalf("portrait card missing %q", want)
		}
	}

	// A failed cover download drops the ambient backdrop and every <img>.
	noCoverEnv := newPixivTestEnv(t, map[string]any{"aiType": 0})
	noCoverEnv.setStatus(http.StatusNotFound, http.StatusOK)
	if result, err, _ := noCoverEnv.run(t, "#pid 12345", nil); err != nil || result != sdk.Stop {
		t.Fatalf("no-cover result = %v err = %v", result, err)
	}
	noCoverHTML := noCoverEnv.renderer.lastHTML()
	if strings.Contains(noCoverHTML, `class="oto-card has-ambient"`) || strings.Contains(noCoverHTML, `class="ambient-cover"`) {
		t.Fatal("no-cover card still enabled the ambient backdrop")
	}
	if strings.Contains(noCoverHTML, "<img") {
		t.Fatal("no-cover card still rendered an <img>")
	}
	if !strings.Contains(noCoverHTML, `class="oto-card"`) || !strings.Contains(noCoverHTML, `class="oto-glass-wash"`) {
		t.Fatal("no-cover card lost the default crystal-glass shell")
	}
	if strings.Contains(noCoverHTML, "AI 生成") || strings.Contains(noCoverHTML, `class="cover-badge badge-pages"`) {
		t.Fatal("no-cover card rendered badges without a cover frame")
	}
	// The plain artwork image is still sent after the text/card fallback.
	if got := noCoverEnv.sender.imageCount(); got != 2 {
		t.Fatalf("no-cover image segments = %d, want card + original", got)
	}

	// Untrusted artwork fields are escaped by html/template.
	escapeEnv := newPixivTestEnv(t, map[string]any{
		"illustTitle": `<script>alert("t")</script>`, "userName": `<b>画师</b>`,
		"illustComment": `<img src=x onerror=alert(1)>简介`, "description": "",
	})
	if result, err, _ := escapeEnv.run(t, "#pid 12345", staticConfig{"send_images": json.RawMessage("false")}); err != nil || result != sdk.Stop {
		t.Fatalf("escape result = %v err = %v", result, err)
	}
	escapeHTML := escapeEnv.renderer.lastHTML()
	for _, forbidden := range []string{`<script>alert("t")</script>`, "<b>画师</b>", "<img src=x onerror=alert(1)>"} {
		if strings.Contains(escapeHTML, forbidden) {
			t.Fatalf("card HTML rendered raw %q", forbidden)
		}
	}
	if !strings.Contains(escapeHTML, "&lt;script&gt;alert(&#34;t&#34;)&lt;/script&gt;") {
		t.Fatal("escaped title missing")
	}

	// Template contract: shared placeholders are present in the raw template,
	// the injected template carries the shared crystal-glass fragments and the
	// raw template never embeds external resources or scripts.
	for _, placeholder := range []string{mediaCardBaseCSSPlaceholder, mediaCardFooterCSSPlaceholder, mediaCardMotifPlaceholder} {
		if !strings.Contains(cardHTMLRaw, placeholder) {
			t.Fatalf("card.html is missing placeholder %q", placeholder)
		}
	}
	for _, banned := range []string{"http://", "https://", "<link", "<script"} {
		if strings.Contains(cardHTMLRaw, banned) {
			t.Fatalf("card.html contains forbidden %q", banned)
		}
	}
	for _, want := range []string{
		"--indigo-900: #1b244d", "border-radius: 28px", ".oto-glass-wash", ".oto-motif",
		".ambient-cover", ".oto-card.has-ambient .oto-glass-wash", ".card-footer", ".footer-brand",
	} {
		if !strings.Contains(cardHTML, want) {
			t.Fatalf("injected card HTML missing %q", want)
		}
	}
}

func TestRenderFallbackToText(t *testing.T) {
	// Renderer error -> plain text summary, artwork image still sent.
	env := newPixivTestEnv(t, nil)
	env.renderer.err = errors.New("renderer exploded")
	result, err, _ := env.run(t, "#pid 12345", nil)
	if err != nil || result != sdk.Stop {
		t.Fatalf("fallback result = %v err = %v", result, err)
	}
	texts := env.sender.texts()
	if len(texts) != 1 || !strings.Contains(texts[0], "Pixiv 作品 #12345：测试标题") || !strings.Contains(texts[0], "画师：测试画师") ||
		!strings.Contains(texts[0], "标签：女孩 / original") || !strings.Contains(texts[0], "https://www.pixiv.net/artworks/12345") {
		t.Fatalf("fallback text = %v", texts)
	}
	if got := env.sender.imageCount(); got != 1 {
		t.Fatalf("fallback image segments = %d, want the artwork image", got)
	}

	// No renderer at all (no Context.Render, no Options.Renderer) -> text.
	textEnv := newPixivTestEnv(t, nil)
	textEnv.plugin.renderer = nil
	if result, err, _ := textEnv.run(t, "#pid 12345", staticConfig{"send_images": json.RawMessage("false")}); err != nil || result != sdk.Stop {
		t.Fatalf("text-only result = %v err = %v", result, err)
	}
	if texts := textEnv.sender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "Pixiv 作品 #12345") {
		t.Fatalf("text-only reply = %v", texts)
	}
	if textEnv.sender.imageCount() != 0 {
		t.Fatalf("text-only image segments = %d, want 0", textEnv.sender.imageCount())
	}

	// Context.Render takes precedence over the Options.Renderer seam.
	contextEnv := newPixivTestEnv(t, nil)
	contextRenderer := newFakeRenderer(t)
	ctx := newTestContext(contextEnv.sender, contextRenderer, staticConfig{"send_images": json.RawMessage("false")}, "#pid 12345")
	if result, err := contextEnv.plugin.handle(context.Background(), ctx); err != nil || result != sdk.Stop {
		t.Fatalf("context renderer result = %v err = %v", result, err)
	}
	if contextRenderer.callCount() != 1 || contextEnv.renderer.callCount() != 0 {
		t.Fatalf("context renderer calls = %d, options renderer calls = %d", contextRenderer.callCount(), contextEnv.renderer.callCount())
	}
}

func TestCommandGuardsAndDisabled(t *testing.T) {
	env := newPixivTestEnv(t, nil)

	// A higher-priority owner already handling the text wins.
	ctx := newTestContext(env.sender, nil, nil, "#pid 12345")
	ctx.Commands = claimedArbiter{}
	if result, err := env.plugin.handle(context.Background(), ctx); err != nil || result != sdk.Next {
		t.Fatalf("claimed result = %v err = %v", result, err)
	}
	apiPaths, _ := env.recordedAPI()
	if len(apiPaths) != 0 {
		t.Fatalf("claimed message still called api: %v", apiPaths)
	}

	// enabled=false leaves the message alone.
	if result, _, _ := env.run(t, "#pid 12345", staticConfig{"enabled": json.RawMessage("false")}); result != sdk.Next {
		t.Fatalf("disabled result = %v", result)
	}
	// Ordinary chat is left alone.
	if result, _, _ := env.run(t, "普通群聊消息", nil); result != sdk.Next {
		t.Fatalf("chat result = %v", result)
	}
	// Non-message events are ignored.
	noticeCtx := newTestContext(env.sender, nil, nil, "#pid 12345")
	noticeCtx.Event.PostType = "notice"
	if result, err := env.plugin.handle(context.Background(), noticeCtx); err != nil || result != sdk.Next {
		t.Fatalf("notice result = %v err = %v", result, err)
	}
	apiPaths, _ = env.recordedAPI()
	if len(apiPaths) != 0 || env.renderer.callCount() != 0 {
		t.Fatalf("guarded messages still acted: api=%v render=%d", apiPaths, env.renderer.callCount())
	}

	// Commands arbiter absent still allows the help command (renders a card).
	helpCtx := newTestContext(env.sender, nil, nil, "#pixiv帮助")
	helpCtx.Commands = nil
	if result, err := env.plugin.handle(context.Background(), helpCtx); err != nil || result != sdk.Stop {
		t.Fatalf("help without arbiter result = %v err = %v", result, err)
	}
	if env.sender.imageCount() != 1 || len(env.sender.texts()) != 0 {
		t.Fatalf("help without arbiter reply images=%d texts=%v", env.sender.imageCount(), env.sender.texts())
	}
}

func TestHandlerMapsUpstreamErrors(t *testing.T) {
	statusServer := func(code int) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
		}))
	}
	notFound := statusServer(http.StatusNotFound)
	defer notFound.Close()
	denied := statusServer(http.StatusForbidden)
	defer denied.Close()

	envPlugin := func(server *httptest.Server) *plugin {
		return NewWithOptions(Options{HTTPClient: server.Client(), APIBase: server.URL}).(*plugin)
	}
	sender := &fakeSender{}
	result, err := envPlugin(notFound).handle(context.Background(), newTestContext(sender, nil, nil, "#pid 12345"))
	if err != nil || result != sdk.Stop {
		t.Fatalf("404 result = %v err = %v", result, err)
	}
	if texts := sender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "私密") {
		t.Fatalf("404 reply = %v", texts)
	}

	sender.reset()
	result, err = envPlugin(denied).handle(context.Background(), newTestContext(sender, nil, nil, "#pid 12345"))
	if err != nil || result != sdk.Stop {
		t.Fatalf("403 result = %v err = %v", result, err)
	}
	if texts := sender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "proxy_url") || !strings.Contains(texts[0], "cookie") {
		t.Fatalf("403 reply = %v", texts)
	}

	// The cookie value is never echoed in any reply.
	cookieSender := &fakeSender{}
	ctx := newTestContext(cookieSender, nil, staticConfig{"cookie": json.RawMessage(`"super-secret-cookie"`)}, "#pid 12345")
	if result, err := envPlugin(denied).handle(context.Background(), ctx); err != nil || result != sdk.Stop {
		t.Fatalf("cookie error result = %v err = %v", result, err)
	}
	for _, text := range cookieSender.texts() {
		if strings.Contains(text, "super-secret-cookie") || strings.Contains(text, "PHPSESSID") {
			t.Fatalf("cookie leaked into reply: %q", text)
		}
	}
}

func TestResolveArtworkEmptyURLsHint(t *testing.T) {
	emptyURLs := map[string]any{
		"urls": map[string]any{
			"original": "",
			"regular":  "",
			"small":    "",
			"thumb":    "",
			"mini":     "",
		},
	}

	// Empty urls without cookie -> card first, then hint to configure Pixiv Cookie.
	noCookieEnv := newPixivTestEnv(t, emptyURLs)
	result, err, _ := noCookieEnv.run(t, "#pid 12345", nil)
	if err != nil || result != sdk.Stop {
		t.Fatalf("no-cookie result = %v err = %v", result, err)
	}
	messages := noCookieEnv.sender.messages()
	if len(messages) != 2 || len(messages[0].Message) != 1 || messages[0].Message[0].Type != "image" ||
		len(messages[1].Message) != 1 || messages[1].Message[0].Type != "text" {
		t.Fatalf("no-cookie message order = %+v, want [image, text]", messages)
	}
	texts := noCookieEnv.sender.texts()
	if len(texts) != 1 || texts[0] != "Pixiv 未返回该作品的图片链接（敏感或登录可见作品需要在控制面配置 Pixiv Cookie 后才可获取原图）。" ||
		!strings.Contains(texts[0], "配置 Pixiv Cookie") {
		t.Fatalf("no-cookie reply = %v", texts)
	}
	if noCookieEnv.renderer.callCount() != 1 || noCookieEnv.sender.imageCount() != 1 {
		t.Fatalf("no-cookie render=%d images=%d, want 1/1", noCookieEnv.renderer.callCount(), noCookieEnv.sender.imageCount())
	}

	// Empty urls with cookie set -> card first, then invalid-cookie hint without echoing cookie.
	const secretCookie = "PHPSESSID=super-secret-cookie"
	cookieEnv := newPixivTestEnv(t, emptyURLs)
	result, err, _ = cookieEnv.run(t, "#pid 12345", staticConfig{"cookie": json.RawMessage(`"` + secretCookie + `"`)})
	if err != nil || result != sdk.Stop {
		t.Fatalf("cookie result = %v err = %v", result, err)
	}
	messages = cookieEnv.sender.messages()
	if len(messages) != 2 || len(messages[0].Message) != 1 || messages[0].Message[0].Type != "image" ||
		len(messages[1].Message) != 1 || messages[1].Message[0].Type != "text" {
		t.Fatalf("cookie message order = %+v, want [image, text]", messages)
	}
	texts = cookieEnv.sender.texts()
	if len(texts) != 1 || texts[0] != "Pixiv 未返回该作品的图片链接（Cookie 可能已失效或该作品受访问限制）。" ||
		!strings.Contains(texts[0], "Cookie 可能已失效") {
		t.Fatalf("cookie reply = %v", texts)
	}
	for _, text := range texts {
		if strings.Contains(text, secretCookie) || strings.Contains(text, "super-secret-cookie") || strings.Contains(text, "PHPSESSID") {
			t.Fatalf("cookie leaked into reply: %q", text)
		}
	}
	if cookieEnv.renderer.callCount() != 1 || cookieEnv.sender.imageCount() != 1 {
		t.Fatalf("cookie render=%d images=%d, want 1/1", cookieEnv.renderer.callCount(), cookieEnv.sender.imageCount())
	}

	// Empty urls with send_images=false -> card only, no hint appended.
	disabledEnv := newPixivTestEnv(t, emptyURLs)
	result, err, _ = disabledEnv.run(t, "#pid 12345", staticConfig{"send_images": json.RawMessage("false")})
	if err != nil || result != sdk.Stop {
		t.Fatalf("send_images=false result = %v err = %v", result, err)
	}
	if got := disabledEnv.sender.messages(); len(got) != 1 || disabledEnv.sender.imageCount() != 1 || len(disabledEnv.sender.texts()) != 0 {
		t.Fatalf("send_images=false messages=%+v images=%d texts=%v, want card only", got, disabledEnv.sender.imageCount(), disabledEnv.sender.texts())
	}
	if disabledEnv.renderer.callCount() != 1 {
		t.Fatalf("send_images=false render=%d, want 1", disabledEnv.renderer.callCount())
	}
}
