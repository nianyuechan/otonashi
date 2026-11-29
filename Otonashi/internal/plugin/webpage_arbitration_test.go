package plugin

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/rconsole"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/webpage"
)

type failingRoundTripper struct {
	calls *atomic.Int64
}

func (f failingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	f.calls.Add(1)
	return nil, io.ErrUnexpectedEOF
}

func integrationPNG(t *testing.T) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// TestWebpageWinsPassiveRconsoleLinksByPriority proves the five passive link
// entries yield to a higher-priority owner through the public arbitration
// interface. Registering rconsole first makes registration order adversarial;
// descriptor priority still puts webpage's screenshot rule earlier.
func TestWebpageWinsPassiveRconsoleLinksByPriority(t *testing.T) {
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		"webpage": {Defaults: map[string]any{
			"enabled": true, "master_only": false, "cooldown_seconds": 0,
			"always_browser_on_parse": true, "screenshot_timeout_seconds": 1,
		}},
		"webpage.auto": {Defaults: map[string]any{
			"enabled": true, "master_only": false, "cooldown_seconds": 0,
			"dedup_seconds": 0, "always_browser_on_parse": true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var networkCalls atomic.Int64
	failingClient := &http.Client{Transport: failingRoundTripper{calls: &networkCalls}}
	sender := &sequenceSender{}
	manager := NewWithOptions(
		sender,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		Options{
			Config: registry,
			Webpage: &fakeWebpage{result: sdk.WebpageResult{
				URL: "https://example.com/", FinalURL: "https://example.com/", Title: "网页",
				StatusCode: 200, Screenshot: integrationPNG(t),
			}},
		},
	)
	if err := manager.Register(&priorityProbePlugin{}); err != nil {
		t.Fatalf("register priority probe: %v", err)
	}
	if err := manager.Register(rconsole.New(rconsole.Options{
		Logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
		HTTPClient:         failingClient,
		DouyinHTTPClient:   failingClient,
		MiyousheHTTPClient: failingClient,
	})); err != nil {
		t.Fatalf("register rconsole: %v", err)
	}
	if err := manager.Register(webpage.New(webpage.Options{})); err != nil {
		t.Fatalf("register webpage: %v", err)
	}
	if err := manager.Register(webpage.NewAuto(webpage.Options{})); err != nil {
		t.Fatalf("register webpage.auto: %v", err)
	}
	startManager(t, manager)

	links := []string{
		"#网页截图 https://www.bilibili.com/video/BV1xx411c7mD",
		"#网页截图 https://v.douyin.com/abc123/",
		"#网页截图 https://www.xiaoheihe.cn/bbs/link/197821301",
		"#网页截图 https://www.miyoushe.com/ys/article/58931234",
		"#网页截图 https://www.xiaohongshu.com/explore/64f0c8a1000000001203d4e5?xsec_token=t1",
	}
	for _, link := range links {
		if err := manager.HandleEvent(context.Background(), &event.Event{
			PostType: "message", MessageType: "private", SelfID: 10001, UserID: 20002,
			Message: []message.Segment{message.Text(link)},
		}); err != nil {
			t.Fatalf("HandleEvent(%q): %v", link, err)
		}
	}
	if got := networkCalls.Load(); got != 0 {
		t.Fatalf("rconsole made %d network calls instead of yielding", got)
	}
	texts := sender.texts()
	if len(texts) != len(links) {
		t.Fatalf("replies = %d (%v), want exactly %d webpage replies", len(texts), texts, len(links))
	}
	for _, text := range texts {
		if !bytes.Contains([]byte(text), []byte("网页截图")) {
			t.Fatalf("unexpected non-webpage reply: %q", text)
		}
	}

	// A bare link has no higher-priority owner: rconsole must still enter its
	// normal handler. The failing transport makes the metadata call return an
	// explicit fallback reply instead of reaching a real platform API.
	if err := manager.HandleEvent(context.Background(), &event.Event{
		PostType: "message", MessageType: "private", SelfID: 10001, UserID: 20002,
		Message: []message.Segment{message.Text("https://www.bilibili.com/video/BV1xx411c7mD")},
	}); err != nil {
		t.Fatalf("HandleEvent(bare link): %v", err)
	}
	if got := networkCalls.Load(); got == 0 {
		t.Fatal("bare link did not reach rconsole")
	}
	texts = sender.texts()
	if len(texts) != len(links)+1 || !bytes.Contains([]byte(texts[len(texts)-1]), []byte("B站视频解析失败")) {
		t.Fatalf("bare-link replies = %d (%v), want one rconsole fallback", len(texts), texts)
	}

	// All five passive platform entries must keep the bare link. webpage.auto
	// sees the same text but claims no priority over rconsole, so every event
	// produces exactly one rconsole fallback and no automatic webpage reply.
	beforeRconsole := networkCalls.Load()
	for _, link := range []string{
		"https://v.douyin.com/abc123/",
		"https://www.xiaoheihe.cn/bbs/link/197821301",
		"https://www.miyoushe.com/ys/article/58931234",
		"https://www.xiaohongshu.com/explore/64f0c8a1000000001203d4e5?xsec_token=t1",
	} {
		if err := manager.HandleEvent(context.Background(), &event.Event{
			PostType: "message", MessageType: "private", SelfID: 10001, UserID: 20002,
			Message: []message.Segment{message.Text(link)},
		}); err != nil {
			t.Fatalf("HandleEvent(%q): %v", link, err)
		}
	}
	if got := networkCalls.Load(); got <= beforeRconsole {
		t.Fatal("passive platform links did not reach rconsole")
	}
	texts = sender.texts()
	if len(texts) != len(links)+5 {
		t.Fatalf("after passive links replies = %d (%v), want one rconsole fallback each", len(texts), texts)
	}
	for _, text := range texts[len(links)+1:] {
		if bytes.Contains([]byte(text), []byte("网页解析")) {
			t.Fatalf("webpage.auto double-replied to a passive platform link: %q", text)
		}
	}

	// A generic bare link has no rconsole pattern: webpage.auto is the only
	// owner and must produce exactly one automatic parse reply without network.
	beforeAuto := networkCalls.Load()
	if err := manager.HandleEvent(context.Background(), &event.Event{
		PostType: "message", MessageType: "private", SelfID: 10001, UserID: 20003,
		Message: []message.Segment{message.Text("帮我看下 https://example.com/hello ，谢谢")},
	}); err != nil {
		t.Fatalf("HandleEvent(auto link): %v", err)
	}
	if got := networkCalls.Load(); got != beforeAuto {
		t.Fatalf("webpage.auto used the rconsole transport: %d -> %d", beforeAuto, got)
	}
	texts = sender.texts()
	if len(texts) != len(links)+6 || !bytes.Contains([]byte(texts[len(texts)-1]), []byte("网页解析：网页")) {
		t.Fatalf("auto replies = %d (%v), want one webpage.auto reply", len(texts), texts)
	}

	// Explicit commands still win: #解析网页 and a distinct high-priority
	// command each produce one reply, not an extra automatic parse.
	explicitBefore := len(sender.texts())
	for _, text := range []string{
		"#解析网页 https://example.com/article",
		"#仲裁探针 https://example.com/song",
	} {
		if err := manager.HandleEvent(context.Background(), &event.Event{
			PostType: "message", MessageType: "private", SelfID: 10001, UserID: 20003,
			Message: []message.Segment{message.Text(text)},
		}); err != nil {
			t.Fatalf("HandleEvent(%q): %v", text, err)
		}
	}
	texts = sender.texts()
	if len(texts) != explicitBefore+2 {
		t.Fatalf("explicit replies = %d (%v), want exactly two", len(texts), texts)
	}
	if !bytes.Contains([]byte(texts[len(texts)-2]), []byte("网页解析：网页")) ||
		!bytes.Contains([]byte(texts[len(texts)-1]), []byte("仲裁接管")) {
		t.Fatalf("explicit reply order = %v", texts[len(texts)-2:])
	}
}

// TestGitHubPreviewArbitrationChain registers the explicit webpage slice,
// rconsole, the GitHub preview slice and webpage.auto together. It proves the
// live priority chain rather than only each plugin's private rule match.
func TestGitHubPreviewArbitrationChain(t *testing.T) {
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		"webpage": {Defaults: map[string]any{
			"enabled": true, "master_only": false, "cooldown_seconds": 0,
			"always_browser_on_parse": true, "screenshot_timeout_seconds": 1,
		}},
		"webpage.github": {Defaults: map[string]any{
			"enabled": true, "master_only": false, "cooldown_seconds": 0,
			"dedup_seconds": 0, "max_text_runes": 260,
		}},
		"webpage.auto": {Defaults: map[string]any{
			"enabled": true, "master_only": false, "cooldown_seconds": 0,
			"dedup_seconds": 0, "always_browser_on_parse": true,
			"mode": "screenshot", "screenshot_format": "png", "include_text": false,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var networkCalls atomic.Int64
	failingClient := &http.Client{Transport: failingRoundTripper{calls: &networkCalls}}
	githubClient := &http.Client{Transport: githubArbitrationTransport{image: integrationPNG(t)}}
	sender := &sequenceSender{}
	manager := NewWithOptions(
		sender,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		Options{
			Config: registry,
			Webpage: &fakeWebpage{result: sdk.WebpageResult{
				URL: "https://example.com/", FinalURL: "https://example.com/", Title: "网页",
				Text: "自动正文", StatusCode: 200, Screenshot: integrationPNG(t),
			}},
		},
	)
	if err := manager.Register(&priorityProbePlugin{}); err != nil {
		t.Fatalf("register priority probe: %v", err)
	}
	if err := manager.Register(rconsole.New(rconsole.Options{
		Logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
		HTTPClient:         failingClient,
		DouyinHTTPClient:   failingClient,
		MiyousheHTTPClient: failingClient,
	})); err != nil {
		t.Fatalf("register rconsole: %v", err)
	}
	if err := manager.Register(webpage.New(webpage.Options{})); err != nil {
		t.Fatalf("register webpage: %v", err)
	}
	if err := manager.Register(webpage.NewGitHub(webpage.Options{HTTPClient: githubClient})); err != nil {
		t.Fatalf("register webpage.github: %v", err)
	}
	if err := manager.Register(webpage.NewAuto(webpage.Options{})); err != nil {
		t.Fatalf("register webpage.auto: %v", err)
	}
	startManager(t, manager)

	handle := func(t *testing.T, text string) {
		t.Helper()
		if err := manager.HandleEvent(context.Background(), &event.Event{
			PostType: "message", MessageType: "private", SelfID: 10001, UserID: 20002,
			Message: []message.Segment{message.Text(text)},
		}); err != nil {
			t.Fatalf("HandleEvent(%q): %v", text, err)
		}
	}

	// Explicit #网页截图 must be answered by webpage (37), not GitHub (4600)
	// or webpage.auto (5100).
	before := len(sender.outgoing)
	handle(t, "#网页截图 https://github.com/ccch1mneyyy/dsh-go")
	if got := len(sender.outgoing); got != before+1 {
		t.Fatalf("explicit command replies = %d, want one", got-before)
	}
	if text := sender.texts()[len(sender.texts())-1]; !strings.Contains(text, "网页截图") {
		t.Fatalf("explicit command reply = %q, want webpage screenshot", text)
	}

	// A bare GitHub repository link belongs to webpage.github. A successful
	// OpenGraph image is the entire reply: exactly one image segment and no new
	// text from any slice. webpage.auto must never produce a second reply.
	textsBefore := len(sender.texts())
	before = len(sender.outgoing)
	handle(t, "https://github.com/ccch1mneyyy/dsh-go")
	if got := len(sender.outgoing); got != before+1 {
		t.Fatalf("bare GitHub replies = %d, want one", got-before)
	}
	outgoing := sender.outgoing[len(sender.outgoing)-1]
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" {
		t.Fatalf("bare GitHub outgoing = %+v, want exactly one image segment", outgoing)
	}
	if got := len(sender.texts()); got != textsBefore {
		t.Fatalf("bare GitHub added %d text segments, want zero", got-textsBefore)
	}

	// Five bare rconsole platform links keep their platform owner. Neither
	// GitHub nor auto may reply to them.
	before = len(sender.outgoing)
	for _, link := range []string{
		"https://www.bilibili.com/video/BV1xx411c7mD",
		"https://v.douyin.com/abc123/",
		"https://www.xiaoheihe.cn/bbs/link/197821301",
		"https://www.miyoushe.com/ys/article/58931234",
		"https://www.xiaohongshu.com/explore/64f0c8a1000000001203d4e5?xsec_token=t1",
	} {
		handle(t, link)
	}
	if got := len(sender.outgoing); got != before+5 {
		t.Fatalf("rconsole replies = %d, want five", got-before)
	}
	for _, text := range sender.texts()[len(sender.texts())-5:] {
		if strings.Contains(text, "GitHub：") || strings.Contains(text, "网页解析：") {
			t.Fatalf("non-rconsole slice double-replied: %q", text)
		}
	}

	// A generic public URL still falls through to webpage.auto (5100), now in
	// screenshot mode with include_text=false: exactly one image segment and zero
	// text segments.
	before = len(sender.outgoing)
	textsBefore = len(sender.texts())
	handle(t, "https://example.com/")
	if got := len(sender.outgoing); got != before+1 {
		t.Fatalf("generic URL replies = %d, want one", got-before)
	}
	outgoing = sender.outgoing[len(sender.outgoing)-1]
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" {
		t.Fatalf("generic URL outgoing = %+v, want exactly one image segment", outgoing)
	}
	if got := len(sender.texts()); got != textsBefore {
		t.Fatalf("generic URL added %d text segments, want zero", got-textsBefore)
	}

	// A higher-priority command outside these slices must still make GitHub
	// yield instead of producing a second reply.
	before = len(sender.outgoing)
	handle(t, "#仲裁探针 https://github.com/ccch1mneyyy/dsh-go")
	if got := len(sender.outgoing); got != before+1 {
		t.Fatalf("probe replies = %d, want one", got-before)
	}
	if text := sender.texts()[len(sender.texts())-1]; !strings.Contains(text, "仲裁接管") {
		t.Fatalf("probe reply = %q", text)
	}
}

// TestJSONCardArbitrationChain exercises the complete Session -> Accept ->
// Rule chain with real rconsole, webpage.github, webpage.auto and a lower-number
// priority probe. QQ json cards never reach the text-only rules.
func TestJSONCardArbitrationChain(t *testing.T) {
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		"webpage": {Defaults: map[string]any{
			"enabled": true, "master_only": false, "cooldown_seconds": 0,
			"always_browser_on_parse": true, "screenshot_timeout_seconds": 1,
		}},
		"webpage.github": {Defaults: map[string]any{
			"enabled": true, "master_only": false, "cooldown_seconds": 0,
			"dedup_seconds": 0, "max_text_runes": 260,
		}},
		"webpage.auto": {Defaults: map[string]any{
			"enabled": true, "master_only": false, "cooldown_seconds": 0,
			"dedup_seconds": 0, "always_browser_on_parse": true,
			"mode": "screenshot", "screenshot_format": "png", "include_text": false,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var networkCalls atomic.Int64
	failingClient := &http.Client{Transport: failingRoundTripper{calls: &networkCalls}}
	githubClient := &http.Client{Transport: githubArbitrationTransport{image: integrationPNG(t)}}
	sender := &sequenceSender{}
	inspector := &fakeWebpage{result: sdk.WebpageResult{
		URL: "https://example.com/", FinalURL: "https://example.com/", Title: "网页",
		Text: "自动正文", StatusCode: 200, Screenshot: integrationPNG(t),
	}}
	manager := NewWithOptions(
		sender,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		Options{Config: registry, Webpage: inspector},
	)
	if err := manager.Register(&priorityProbePlugin{}); err != nil {
		t.Fatalf("register priority probe: %v", err)
	}
	if err := manager.Register(rconsole.New(rconsole.Options{
		Logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
		HTTPClient:         failingClient,
		DouyinHTTPClient:   failingClient,
		MiyousheHTTPClient: failingClient,
	})); err != nil {
		t.Fatalf("register rconsole: %v", err)
	}
	if err := manager.Register(webpage.New(webpage.Options{})); err != nil {
		t.Fatalf("register webpage: %v", err)
	}
	if err := manager.Register(webpage.NewGitHub(webpage.Options{HTTPClient: githubClient})); err != nil {
		t.Fatalf("register webpage.github: %v", err)
	}
	if err := manager.Register(webpage.NewAuto(webpage.Options{})); err != nil {
		t.Fatalf("register webpage.auto: %v", err)
	}
	startManager(t, manager)

	jsonCard := func(url string) message.Segment {
		payload := fmt.Sprintf(`{"app":"com.tencent.structmsg","meta":{"detail_1":{"qqdocurl":%q}}}`, url)
		return message.Segment{Type: "json", Data: map[string]any{"data": payload}}
	}
	handle := func(t *testing.T, segments ...message.Segment) {
		t.Helper()
		if err := manager.HandleEvent(context.Background(), &event.Event{
			PostType: "message", MessageType: "private", SelfID: 10001, UserID: 20002,
			Message: segments,
		}); err != nil {
			t.Fatalf("HandleEvent(%v): %v", segments, err)
		}
	}

	// 1. Five platform share cards belong to rconsole. A failing platform
	// transport still produces rconsole's explicit fallback, never a second
	// GitHub or auto reply.
	platformURLs := []string{
		"https://www.bilibili.com/video/BV1xx411c7mD",
		"https://v.douyin.com/abc123/",
		"https://www.xiaoheihe.cn/bbs/link/197821301",
		"https://www.miyoushe.com/ys/article/58931234",
		"https://www.xiaohongshu.com/explore/64f0c8a1000000001203d4e5?xsec_token=t1",
	}
	before := len(sender.outgoing)
	beforeNetwork := networkCalls.Load()
	for _, url := range platformURLs {
		handle(t, jsonCard(url))
		if got := len(sender.outgoing); got != before+1 {
			t.Fatalf("platform card %q replies = %d, want one", url, got-before)
		}
		before++
	}
	if networkCalls.Load() <= beforeNetwork {
		t.Fatal("platform JSON cards did not reach rconsole handlers")
	}
	for _, out := range sender.outgoing[len(sender.outgoing)-5:] {
		for _, segment := range out.Message {
			if segment.Type == "text" {
				text, _ := segment.Data["text"].(string)
				if strings.Contains(text, "GitHub：") || strings.Contains(text, "网页解析：") || strings.Contains(text, "网页截图") {
					t.Fatalf("platform card was double-replied by another slice: %q", text)
				}
			}
		}
	}

	// 2. GitHub share card belongs to webpage.github and yields one image, no
	// auto screenshot.
	autoCallsBefore := inspector.calls
	before = len(sender.outgoing)
	handle(t, jsonCard("https://github.com/ccch1mneyyy/dsh-go"))
	if got := len(sender.outgoing); got != before+1 {
		t.Fatalf("GitHub card replies = %d, want one", got-before)
	}
	outgoing := sender.outgoing[len(sender.outgoing)-1]
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" {
		t.Fatalf("GitHub card outgoing = %+v, want one image", outgoing)
	}
	if inspector.calls != autoCallsBefore {
		t.Fatalf("webpage.auto ran for a GitHub card: %d -> %d", autoCallsBefore, inspector.calls)
	}

	// 3. A plain public share card belongs to webpage.auto and produces exactly
	// one image segment with zero text.
	autoCallsBefore = inspector.calls
	before = len(sender.outgoing)
	handle(t, jsonCard("https://example.com/"))
	if got := len(sender.outgoing); got != before+1 {
		t.Fatalf("generic card replies = %d, want one", got-before)
	}
	outgoing = sender.outgoing[len(sender.outgoing)-1]
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" {
		t.Fatalf("generic card outgoing = %+v, want one image", outgoing)
	}
	if inspector.calls != autoCallsBefore+1 {
		t.Fatalf("webpage.auto calls = %d, want one", inspector.calls-autoCallsBefore)
	}

	// 4. Explicit text commands beat every JSON Accept hook, including mixed
	// messages.
	for _, tc := range []struct {
		command string
		reply   string
	}{
		{"#网页截图 https://example.com/", "网页截图"},
		{"#仲裁探针 https://example.com/song", "仲裁接管"},
	} {
		before = len(sender.outgoing)
		handle(t, message.Text(tc.command), jsonCard("https://example.com/"))
		if got := len(sender.outgoing); got != before+1 {
			t.Fatalf("mixed command %q replies = %d, want one", tc.command, got-before)
		}
		if got := sender.texts()[len(sender.texts())-1]; !strings.Contains(got, tc.reply) {
			t.Fatalf("mixed command reply = %q, want %q", got, tc.reply)
		}
	}

	// 5. Untrusted/private candidates are rejected before the renderer. A
	// file:// field has no HTTP(S) candidate at all.
	before = len(sender.outgoing)
	autoCallsBefore = inspector.calls
	for _, data := range []map[string]any{
		{"url": "http://127.0.0.1/secret"},
		{"url": "file:///etc/passwd"},
	} {
		handle(t, message.Segment{Type: "json", Data: data})
	}
	if got := len(sender.outgoing); got != before {
		t.Fatalf("unsafe cards produced %d replies", got-before)
	}
	if inspector.calls != autoCallsBefore {
		t.Fatalf("unsafe cards reached renderer: %d calls", inspector.calls-autoCallsBefore)
	}
}

type githubArbitrationTransport struct {
	image []byte
}

func (t githubArbitrationTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	switch request.URL.Host {
	case "github.com":
		if request.URL.Path != "/ccch1mneyyy/dsh-go" {
			return nil, io.ErrUnexpectedEOF
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
			Body: io.NopCloser(bytes.NewReader([]byte(`<!doctype html><html><head>
<title>GitHub - ccch1mneyyy/dsh-go</title>
<meta property="og:description" content="dsh-go README">
</head><body><div class="sr-only">Skip to content</div>
<header><nav>Navigation Menu</nav></header>
<main><article class="markdown-body"><h1>dsh-go</h1>
<p>这是一个用于验证 GitHub 预览卡片正文摘要的 Go 项目说明，内容足够长以超过八十个字符阈值。</p>
<p>第二段继续介绍安装、配置和运行步骤，确保提取器选择 README 主内容而不是页面菜单。</p>
</article></main></body></html>`))),
		}, nil
	case "opengraph.githubassets.com":
		if request.URL.Path != "/otonashi/ccch1mneyyy/dsh-go" {
			return nil, io.ErrUnexpectedEOF
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"image/png"}},
			Body:       io.NopCloser(bytes.NewReader(t.image)),
		}, nil
	default:
		return nil, io.ErrUnexpectedEOF
	}
}

// priorityProbePlugin is a lower-number/higher-priority owner used to prove the
// passive slice yields to a command outside webpage and rconsole.
type priorityProbePlugin struct{}

func (*priorityProbePlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID: "probe.song", Version: "1", Priority: 100, Description: "arbitration probe",
		Events: []string{"message"}, Capabilities: []sdk.Capability{sdk.CapabilityMessages},
	}
}

func (*priorityProbePlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{
		ID: "probe.song", Event: "message", Pattern: `^#仲裁探针\s+https?://\S+$`, Description: "arbitration probe",
	}, func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
		_, err := c.Reply(ctx, sdk.Text("仲裁接管"))
		return sdk.Stop, err
	})
}

func (*priorityProbePlugin) Start(context.Context) error { return nil }
func (*priorityProbePlugin) Stop(context.Context) error  { return nil }
