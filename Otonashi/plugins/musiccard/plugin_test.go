package musiccard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type testRouter struct {
	rules    []sdk.Rule
	handlers map[string]sdk.HandlerFunc
	accept   sdk.AcceptFunc
}

func (r *testRouter) Rule(rule sdk.Rule, handler sdk.HandlerFunc) error {
	r.rules = append(r.rules, rule)
	if r.handlers == nil {
		r.handlers = make(map[string]sdk.HandlerFunc)
	}
	r.handlers[rule.ID] = handler
	return nil
}

func (r *testRouter) Accept(accept sdk.AcceptFunc) error {
	r.accept = accept
	return nil
}

func (*testRouter) Task(sdk.Task, sdk.TaskFunc) error { return nil }

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func newTestPlugin(t *testing.T, server *httptest.Server, nowFn func() time.Time, logger *slog.Logger) (*plugin, *rewriteTransport) {
	t.Helper()
	client := newRewriteClient(t, server)
	transport := client.Transport.(*rewriteTransport)
	if nowFn == nil {
		nowFn = fixedNow
	}
	if logger == nil {
		logger = discardLogger()
	}
	built := NewWithOptions(Options{Now: nowFn, HTTPClient: client, Logger: logger, Timeout: 2 * time.Second})
	p, ok := built.(*plugin)
	if !ok {
		t.Fatalf("NewWithOptions returned %T", built)
	}
	return p, transport
}

func TestDescriptorConfigSchemaAndRegister(t *testing.T) {
	built := New()
	p, ok := built.(*plugin)
	if !ok {
		t.Fatalf("New returned %T", built)
	}
	desc := p.Descriptor()
	if desc.ID != PluginID || desc.Version != Version || desc.Priority != Priority ||
		len(desc.Events) != 1 || desc.Events[0] != "message" {
		t.Fatalf("descriptor = %+v", desc)
	}
	caps := map[sdk.Capability]bool{}
	for _, capability := range desc.Capabilities {
		caps[capability] = true
	}
	if len(desc.Capabilities) != 2 || !caps[sdk.CapabilityMessages] || !caps[sdk.CapabilityRender] {
		t.Fatalf("capabilities = %v, want messages/render", desc.Capabilities)
	}
	provider, ok := built.(sdk.ConfigSchemaProvider)
	if !ok {
		t.Fatal("plugin does not implement ConfigSchemaProvider")
	}
	schema := provider.ConfigSchema()
	if err := schema.Validate(); err != nil {
		t.Fatalf("schema invalid: %v", err)
	}
	if len(schema.Fields) != 4 {
		t.Fatalf("schema fields = %+v", schema.Fields)
	}
	wantFields := []struct {
		key  string
		kind sdk.ConfigFieldKind
		def  any
	}{
		{"enabled", sdk.ConfigFieldBool, true},
		{"show_lyric", sdk.ConfigFieldBool, true},
		{"cooldown_seconds", sdk.ConfigFieldInt, defaultCooldownSeconds},
		{"cache_minutes", sdk.ConfigFieldInt, defaultCacheMinutes},
	}
	for index, want := range wantFields {
		field := schema.Fields[index]
		if field.Key != want.key || field.Kind != want.kind || field.Default != want.def || field.Title == "" {
			t.Fatalf("field[%d] = %+v, want %+v", index, field, want)
		}
	}
	cooldown := schema.Fields[2]
	if cooldown.Min == nil || cooldown.Max == nil || *cooldown.Min != minCooldownSeconds || *cooldown.Max != maxCooldownSeconds {
		t.Fatalf("cooldown bounds = %+v", cooldown)
	}
	cache := schema.Fields[3]
	if cache.Min == nil || cache.Max == nil || *cache.Min != minCacheMinutes || *cache.Max != maxCacheMinutes {
		t.Fatalf("cache bounds = %+v", cache)
	}

	defaults := configFor(nil)
	if !defaults.Enabled || !defaults.ShowLyric || defaults.CooldownSeconds != 30 || defaults.CacheMinutes != 30 {
		t.Fatalf("default config = %+v", defaults)
	}
	overridden := configFor(configWith(map[string]any{
		"enabled": false, "show_lyric": false, "cooldown_seconds": 10, "cache_minutes": 5,
	}))
	if overridden.Enabled || overridden.ShowLyric || overridden.CooldownSeconds != 10 || overridden.CacheMinutes != 5 {
		t.Fatalf("overridden config = %+v", overridden)
	}
	clamped := configFor(configWith(map[string]any{"cooldown_seconds": 9999, "cache_minutes": -5}))
	if clamped.CooldownSeconds != maxCooldownSeconds || clamped.CacheMinutes != minCacheMinutes {
		t.Fatalf("clamped config = %+v", clamped)
	}
	malformed := configFor(configWith(map[string]any{"cooldown_seconds": "bad", "cache_minutes": "bad"}))
	if malformed.CooldownSeconds != defaultCooldownSeconds || malformed.CacheMinutes != defaultCacheMinutes {
		t.Fatalf("malformed config = %+v", malformed)
	}

	router := &testRouter{}
	if err := p.Register(router); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if len(router.rules) != 1 || router.accept == nil {
		t.Fatalf("rules=%d accept=%v", len(router.rules), router.accept != nil)
	}
	rule := router.rules[0]
	if rule.ID != "musiccard.link" || rule.Event != "message" || rule.Permission != sdk.PermissionAll || rule.Description == "" {
		t.Fatalf("rule = %+v", rule)
	}
	for _, sample := range []string{
		"https://music.163.com/song?id=1", "https://163cn.tv/abc", "https://y.qq.com/n/ryqq/songDetail/0039MnYb0qxYhV",
		"https://c6.y.qq.com/base/fcgi-bin/u?__=abc",
	} {
		if !regexpMatch(rule.Pattern, sample) {
			t.Fatalf("rule pattern does not match %q", sample)
		}
	}
}

func TestNeteaseCardJapaneseTitleRender(t *testing.T) {
	coverBytes := testPNG(t)
	var detailCalls, lyricCalls, coverCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/api/song/detail/":
			detailCalls.Add(1)
			if request.URL.Query().Get("id") != "186016" || request.URL.Query().Get("ids") != "[186016]" {
				http.Error(writer, "bad detail query", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"code": 200,
				"songs": []any{map[string]any{
					"id": 186016, "name": "U.N.オーエンは彼女なのか？",
					"ar": []any{map[string]any{"name": "上海アリス幻樂団"}},
					"al": map[string]any{"name": "東方紅魔郷", "picUrl": "https://p1.music.126.net/cover.jpg?param=200y200"},
					"dt": 305000,
				}},
			})
		case "/api/song/lyric":
			lyricCalls.Add(1)
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"code": 200,
				"lrc":  map[string]any{"lyric": "[00:00.00] 作词 : 测试词人\n[00:01.00]U.N.オーエンは彼女なのか？\n[00:05.00]夢の中でも踊りましょう\n[00:10.00]第三行歌词\n[00:15.00]第四行歌词\n[00:20.00]第五行不应出现"},
			})
		case "/cover.jpg":
			coverCalls.Add(1)
			_, _ = writer.Write(coverBytes)
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	p, _ := newTestPlugin(t, server, fixedNow, nil)
	renderer := &fakeRenderer{data: testPNG(t)}
	sender := &captureSender{}
	ctx := testContext(sender, renderer, configWith(map[string]any{
		"enabled": true, "show_lyric": true, "cooldown_seconds": 0, "cache_minutes": 0,
	}), 20001, 30001)
	ctx.Event.Message = []sdk.Segment{{Type: "json", Data: map[string]any{"data": `{"app":"com.tencent.structmsg","meta":{"music":{` +
		`"jumpUrl":"https:\/\/music.163.com\/song?id=186016","title":"卡片旧标题","desc":"卡片旧歌手"}}}`}}}
	decision, err := p.acceptJSONCard(context.Background(), ctx)
	if err != nil || decision != sdk.AcceptReturn {
		t.Fatalf("acceptJSONCard = %v, %v", decision, err)
	}
	if detailCalls.Load() != 1 || lyricCalls.Load() != 1 || coverCalls.Load() != 1 {
		t.Fatalf("calls detail=%d lyric=%d cover=%d", detailCalls.Load(), lyricCalls.Load(), coverCalls.Load())
	}
	if sender.count() != 1 {
		t.Fatalf("replies = %d", sender.count())
	}
	outgoing := sender.last()
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" {
		t.Fatalf("outgoing = %+v", outgoing.Message)
	}
	if file, _ := outgoing.Message[0].Data["file"].(string); !strings.HasPrefix(file, "base64://") {
		t.Fatalf("image payload = %q", file)
	}
	requests := renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("render requests = %d", len(requests))
	}
	options := requests[0].Options
	if options.Width != 760 || options.DeviceScaleFactor != 2 || options.WaitUntil != sdk.WaitDocumentStable ||
		options.WaitSelector != "#ready" || !options.OmitBackground || options.CaptureSelector != ".card" || options.Height <= 0 {
		t.Fatalf("render options = %+v", options)
	}
	html := requests[0].HTML
	for _, want := range []string{
		"U.N.オーエンは彼女なのか？", "上海アリス幻樂団", "東方紅魔郷", "时长 05:05",
		"NETEASE · 网易云音乐", "data:image/png;base64,", "U.N.オーエンは彼女なのか？",
		"夢の中でも踊りましょう", "第三行歌词", "第四行歌词",
		"Otonashi · 音乐卡片解析", "来源 · music.163.com", `id="ready"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("rendered HTML missing %q", want)
		}
	}
	for _, banned := range []string{"卡片旧标题", "第五行不应出现", "作词 :", "<script"} {
		if strings.Contains(html, banned) {
			t.Fatalf("rendered HTML contains banned %q", banned)
		}
	}
}

func TestNeteaseShortLinkExpandsAndTextFallback(t *testing.T) {
	var detailCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/abc123":
			if request.Method != http.MethodGet || request.Header.Get("Range") != "bytes=0-0" ||
				!strings.Contains(request.Header.Get("User-Agent"), "Mozilla/5.0") {
				http.Error(writer, "bad short request", http.StatusBadRequest)
				return
			}
			http.Redirect(writer, request, "https://music.163.com/song?id=1974443814", http.StatusFound)
		case "/api/song/detail/":
			detailCalls.Add(1)
			writer.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"code": 200,
				"songs": []any{map[string]any{
					"id": 1974443814, "name": "短链之歌",
					"ar": []any{map[string]any{"name": "短链歌手"}},
					"al": map[string]any{"name": "短链专辑"},
					"dt": 123000,
				}},
			})
		case "/api/song/lyric":
			writer.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"code": 200,
				"lrc":  map[string]any{"lyric": "[00:00.00]第一句\n[00:01.00]第二句"},
			})
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	p, transport := newTestPlugin(t, server, fixedNow, nil)
	sender := &captureSender{}
	ctx := testContext(sender, nil, configWith(map[string]any{
		"enabled": true, "show_lyric": true, "cooldown_seconds": 0, "cache_minutes": 0,
	}), 20001, 30001)
	ctx.Event.Message = []sdk.Segment{sdk.Text("分享一首歌 https://163cn.tv/abc123 很好听")}
	result, err := p.handleMessage(context.Background(), ctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("handleMessage = %v, %v", result, err)
	}
	if sender.count() != 1 {
		t.Fatalf("replies = %d", sender.count())
	}
	text := sender.lastText()
	for _, want := range []string{
		"【网易云音乐】短链之歌", "歌手：短链歌手", "专辑：短链专辑 · 时长 02:03",
		"「第一句」", "「第二句」", "链接：https://music.163.com/song?id=1974443814",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("fallback text missing %q: %s", want, text)
		}
	}
	if detailCalls.Load() != 1 {
		t.Fatalf("detail calls = %d", detailCalls.Load())
	}
	requests := transport.snapshot()
	if len(requests) < 3 {
		t.Fatalf("transport requests = %#v", requests)
	}
	first := requests[0]
	if first.method != http.MethodGet || first.url != "https://163cn.tv/abc123" || first.rangeH != "bytes=0-0" ||
		!strings.Contains(first.ua, "Mozilla/5.0") {
		t.Fatalf("first short-link request = %+v", first)
	}
}

func TestQQMusicCardShortLinkAndCover(t *testing.T) {
	var shortCalls, coverCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/base/fcgi-bin/u":
			shortCalls.Add(1)
			if request.Method != http.MethodGet || request.Header.Get("Range") != "bytes=0-0" {
				http.Error(writer, "bad short request", http.StatusBadRequest)
				return
			}
			http.Redirect(writer, request, "https://y.qq.com/n/ryqq/songDetail/0039MnYb0qxYhV", http.StatusFound)
		case "/qq-cover.jpg":
			coverCalls.Add(1)
			_, _ = writer.Write(testJPEG(t))
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	p, _ := newTestPlugin(t, server, fixedNow, nil)
	renderer := &fakeRenderer{data: testPNG(t)}
	sender := &captureSender{}
	ctx := testContext(sender, renderer, configWith(map[string]any{
		"enabled": true, "show_lyric": true, "cooldown_seconds": 0, "cache_minutes": 0,
	}), 20001, 30001)
	ctx.Event.Message = []sdk.Segment{{Type: "json", Data: map[string]any{"data": `{"app":"com.tencent.structmsg","meta":{"news":{` +
		`"jumpUrl":"https:\/\/c6.y.qq.com\/base\/fcgi-bin\/u?__=abc123",` +
		`"title":"晴天","desc":"周杰伦","album":"叶惠美",` +
		`"preview":"https:\/\/y.gtimg.cn\/qq-cover.jpg"}}}`}}}
	decision, err := p.acceptJSONCard(context.Background(), ctx)
	if err != nil || decision != sdk.AcceptReturn {
		t.Fatalf("acceptJSONCard = %v, %v", decision, err)
	}
	if shortCalls.Load() != 1 || coverCalls.Load() != 1 || sender.count() != 1 {
		t.Fatalf("short=%d cover=%d replies=%d", shortCalls.Load(), coverCalls.Load(), sender.count())
	}
	requests := renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("render requests = %d", len(requests))
	}
	html := requests[0].HTML
	for _, want := range []string{
		"晴天", "周杰伦", "叶惠美", "QQ MUSIC · QQ音乐",
		"data:image/jpeg;base64,", "来源 · y.qq.com", "Otonashi · 音乐卡片解析",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("QQ card missing %q", want)
		}
	}
}

func TestUpstreamFailureFallsBackToCardFieldsWithSanitizedLog(t *testing.T) {
	var detailCalls, lyricCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/song/detail/":
			detailCalls.Add(1)
			http.Error(writer, "upstream unavailable", http.StatusServiceUnavailable)
		case "/api/song/lyric":
			lyricCalls.Add(1)
			http.Error(writer, "should not be called", http.StatusInternalServerError)
		case "/cover.jpg":
			_, _ = writer.Write(testPNG(t))
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	p, _ := newTestPlugin(t, server, fixedNow, logger)
	sender := &captureSender{}
	ctx := testContext(sender, nil, configWith(map[string]any{
		"enabled": true, "show_lyric": true, "cooldown_seconds": 0, "cache_minutes": 0,
	}), 20001, 30001)
	ctx.Event.Message = []sdk.Segment{{Type: "json", Data: map[string]any{"data": `{"app":"com.tencent.structmsg","meta":{"music":{` +
		`"jumpUrl":"https:\/\/music.163.com\/song?id=186016",` +
		`"title":"卡片降级歌名","desc":"卡片降级歌手","album":"卡片专辑",` +
		`"preview":"https:\/\/p1.music.126.net\/cover.jpg"}}}`}}}
	decision, err := p.acceptJSONCard(context.Background(), ctx)
	if err != nil || decision != sdk.AcceptReturn {
		t.Fatalf("acceptJSONCard = %v, %v", decision, err)
	}
	if detailCalls.Load() != 1 || lyricCalls.Load() != 0 || sender.count() != 1 {
		t.Fatalf("detail=%d lyric=%d replies=%d", detailCalls.Load(), lyricCalls.Load(), sender.count())
	}
	text := sender.lastText()
	for _, want := range []string{
		"【网易云音乐】卡片降级歌名", "歌手：卡片降级歌手", "专辑：卡片专辑",
		"链接：https://music.163.com/song?id=186016",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("fallback missing %q: %s", want, text)
		}
	}
	for _, banned := range []string{"503", "解析失败", "错误", "upstream unavailable"} {
		if strings.Contains(text, banned) {
			t.Fatalf("fallback exposed ugly error %q: %s", banned, text)
		}
	}
	logged := logs.String()
	for _, want := range []string{"musiccard upstream failed", "platform=netease", "stage=detail", "reason=http_status"} {
		if !strings.Contains(logged, want) {
			t.Fatalf("warn log missing %q: %s", want, logged)
		}
	}
	for _, leak := range []string{"music.163.com", "186016", "upstream unavailable", "/api/song/detail"} {
		if strings.Contains(logged, leak) {
			t.Fatalf("warn log leaked %q: %s", leak, logged)
		}
	}
}

func TestCoverFailureUsesPlaceholderAndLogs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/song/detail/":
			writer.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"code": 200,
				"songs": []any{map[string]any{
					"id": 186016, "name": "封面失败歌曲",
					"ar": []any{map[string]any{"name": "歌手"}},
					"al": map[string]any{"name": "专辑", "picUrl": "https://p1.music.126.net/bad.jpg"},
					"dt": 60000,
				}},
			})
		case "/bad.jpg":
			_, _ = writer.Write([]byte("<html>not image</html>"))
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	p, _ := newTestPlugin(t, server, fixedNow, logger)
	renderer := &fakeRenderer{data: testPNG(t)}
	sender := &captureSender{}
	ctx := testContext(sender, renderer, configWith(map[string]any{
		"enabled": true, "show_lyric": false, "cooldown_seconds": 0, "cache_minutes": 0,
	}), 20001, 30001)
	ctx.Event.Message = []sdk.Segment{sdk.Text("https://music.163.com/song?id=186016")}
	result, err := p.handleMessage(context.Background(), ctx)
	if err != nil || result != sdk.Stop || sender.count() != 1 {
		t.Fatalf("handleMessage = %v, %v replies=%d", result, err, sender.count())
	}
	requests := renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("render requests = %d", len(requests))
	}
	html := requests[0].HTML
	if !strings.Contains(html, `class="cover-placeholder"`) || strings.Contains(html, "data:image/") {
		t.Fatalf("cover placeholder missing: %s", html)
	}
	logged := logs.String()
	for _, want := range []string{"musiccard upstream failed", "stage=cover", "reason=content_type"} {
		if !strings.Contains(logged, want) {
			t.Fatalf("cover warn log missing %q: %s", want, logged)
		}
	}
	for _, leak := range []string{"p1.music.126.net", "/bad.jpg"} {
		if strings.Contains(logged, leak) {
			t.Fatalf("cover log leaked %q: %s", leak, logged)
		}
	}
}

func TestCooldownDedupeAndLazyCleanup(t *testing.T) {
	var detailCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/song/detail/":
			detailCalls.Add(1)
			writer.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"code": 200,
				"songs": []any{map[string]any{
					"id": 186016, "name": "冷却歌曲",
					"ar": []any{map[string]any{"name": "冷却歌手"}},
					"al": map[string]any{"name": "冷却专辑"},
					"dt": 90000,
				}},
			})
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	now := fixedNow()
	p, _ := newTestPlugin(t, server, func() time.Time { return now }, nil)
	sender := &captureSender{}
	cfg := configWith(map[string]any{
		"enabled": true, "show_lyric": false, "cooldown_seconds": 30, "cache_minutes": 0,
	})
	call := func(group, user int64) (sdk.Result, error) {
		ctx := testContext(sender, nil, cfg, group, user)
		ctx.Event.Message = []sdk.Segment{sdk.Text("https://music.163.com/song?id=186016")}
		return p.handleMessage(context.Background(), ctx)
	}
	if result, err := call(20001, 30001); err != nil || result != sdk.Stop || sender.count() != 1 || detailCalls.Load() != 1 {
		t.Fatalf("first = %v, %v replies=%d detail=%d", result, err, sender.count(), detailCalls.Load())
	}
	if result, err := call(20001, 30002); err != nil || result != sdk.Next || sender.count() != 1 || detailCalls.Load() != 1 {
		t.Fatalf("same group dedupe = %v, %v replies=%d detail=%d", result, err, sender.count(), detailCalls.Load())
	}
	if result, err := call(20002, 30001); err != nil || result != sdk.Stop || sender.count() != 2 || detailCalls.Load() != 2 {
		t.Fatalf("other group = %v, %v replies=%d detail=%d", result, err, sender.count(), detailCalls.Load())
	}
	if result, err := call(0, 30001); err != nil || result != sdk.Stop || sender.count() != 3 || detailCalls.Load() != 3 {
		t.Fatalf("private first = %v, %v replies=%d detail=%d", result, err, sender.count(), detailCalls.Load())
	}
	if result, err := call(0, 30001); err != nil || result != sdk.Next || sender.count() != 3 || detailCalls.Load() != 3 {
		t.Fatalf("private dedupe = %v, %v replies=%d detail=%d", result, err, sender.count(), detailCalls.Load())
	}
	now = now.Add(31 * time.Second)
	if result, err := call(20001, 30003); err != nil || result != sdk.Stop || sender.count() != 4 || detailCalls.Load() != 4 {
		t.Fatalf("after expiry = %v, %v replies=%d detail=%d", result, err, sender.count(), detailCalls.Load())
	}
	p.cooldowns.mu.Lock()
	remaining := len(p.cooldowns.entries)
	p.cooldowns.mu.Unlock()
	if remaining != 1 {
		t.Fatalf("expired cooldown entries not lazily cleaned: %d", remaining)
	}
}

func TestSingleflightAndCacheTTL(t *testing.T) {
	var detailCalls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		detailCalls.Add(1)
		first := false
		once.Do(func() { first = true; close(entered) })
		if first {
			<-release
		}
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"code": 200,
			"songs": []any{map[string]any{
				"id": 186016, "name": "并发歌曲",
				"ar": []any{map[string]any{"name": "并发歌手"}},
				"al": map[string]any{"name": "并发专辑"},
				"dt": 60000,
			}},
		})
	}))
	defer server.Close()
	now := fixedNow()
	p, _ := newTestPlugin(t, server, func() time.Time { return now }, nil)
	sender := &captureSender{}
	cfg := configWith(map[string]any{
		"enabled": true, "show_lyric": false, "cooldown_seconds": 0, "cache_minutes": 30,
	})
	call := func(group int64) (sdk.Result, error) {
		ctx := testContext(sender, nil, cfg, group, 30001)
		ctx.Event.Message = []sdk.Segment{sdk.Text("https://music.163.com/song?id=186016")}
		return p.handleMessage(context.Background(), ctx)
	}
	var wg sync.WaitGroup
	results := make([]sdk.Result, 2)
	errs := make([]error, 2)
	wg.Add(1)
	go func() {
		defer wg.Done()
		results[0], errs[0] = call(20001)
	}()
	<-entered
	wg.Add(1)
	go func() {
		defer wg.Done()
		results[1], errs[1] = call(20002)
	}()
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	for index := range results {
		if errs[index] != nil || results[index] != sdk.Stop {
			t.Fatalf("concurrent call %d = %v, %v", index, results[index], errs[index])
		}
	}
	if detailCalls.Load() != 1 || sender.count() != 2 {
		t.Fatalf("detail calls=%d replies=%d, want 1/2", detailCalls.Load(), sender.count())
	}
	if result, err := call(20003); err != nil || result != sdk.Stop || detailCalls.Load() != 1 || sender.count() != 3 {
		t.Fatalf("cache hit = %v, %v detail=%d replies=%d", result, err, detailCalls.Load(), sender.count())
	}
	now = now.Add(31 * time.Minute)
	if result, err := call(20004); err != nil || result != sdk.Stop || detailCalls.Load() != 2 || sender.count() != 4 {
		t.Fatalf("cache expiry = %v, %v detail=%d replies=%d", result, err, detailCalls.Load(), sender.count())
	}
}

func TestRenderFailureDisabledAndContextCancel(t *testing.T) {
	var detailCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/song/detail/":
			detailCalls.Add(1)
			writer.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"code": 200,
				"songs": []any{map[string]any{
					"id": 186016, "name": "渲染失败歌曲",
					"ar": []any{map[string]any{"name": "歌手"}},
					"al": map[string]any{"name": "专辑"},
					"dt": 60000,
				}},
			})
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	p, _ := newTestPlugin(t, server, fixedNow, nil)

	t.Run("render failure falls back to text", func(t *testing.T) {
		sender := &captureSender{}
		renderer := &fakeRenderer{outcome: func(sdk.RenderRequest) sdk.RenderOutcome {
			return sdk.RenderOutcome{Text: "renderer fallback", Err: errors.New("render backend down")}
		}}
		ctx := testContext(sender, renderer, configWith(map[string]any{
			"enabled": true, "show_lyric": false, "cooldown_seconds": 0, "cache_minutes": 0,
		}), 20001, 30001)
		ctx.Event.Message = []sdk.Segment{sdk.Text("https://music.163.com/song?id=186016")}
		result, err := p.handleMessage(context.Background(), ctx)
		if err != nil || result != sdk.Stop || sender.count() != 1 {
			t.Fatalf("result=%v err=%v replies=%d", result, err, sender.count())
		}
		if outgoing := sender.last(); len(outgoing.Message) != 1 || outgoing.Message[0].Type != "text" {
			t.Fatalf("outgoing = %+v", outgoing.Message)
		}
		if !strings.Contains(sender.lastText(), "【网易云音乐】渲染失败歌曲") {
			t.Fatalf("text fallback = %q", sender.lastText())
		}
	})

	t.Run("disabled does not fetch or reply", func(t *testing.T) {
		before := detailCalls.Load()
		sender := &captureSender{}
		ctx := testContext(sender, nil, configWith(map[string]any{"enabled": false}), 20001, 30001)
		ctx.Event.Message = []sdk.Segment{sdk.Text("https://music.163.com/song?id=186016")}
		result, err := p.handleMessage(context.Background(), ctx)
		if err != nil || result != sdk.Next || sender.count() != 0 || detailCalls.Load() != before {
			t.Fatalf("disabled result=%v err=%v replies=%d detail=%d", result, err, sender.count(), detailCalls.Load())
		}
	})

	t.Run("canceled context stops before network", func(t *testing.T) {
		before := detailCalls.Load()
		sender := &captureSender{}
		ctx := testContext(sender, nil, configWith(map[string]any{
			"enabled": true, "cooldown_seconds": 0, "cache_minutes": 0,
		}), 20001, 30001)
		ctx.Event.Message = []sdk.Segment{sdk.Text("https://music.163.com/song?id=186016")}
		canceled, cancel := context.WithCancel(context.Background())
		cancel()
		result, err := p.handleMessage(canceled, ctx)
		if !errors.Is(err, context.Canceled) || result != sdk.Next || sender.count() != 0 || detailCalls.Load() != before {
			t.Fatalf("canceled result=%v err=%v replies=%d detail=%d", result, err, sender.count(), detailCalls.Load())
		}
	})

	t.Run("self message ignored", func(t *testing.T) {
		before := detailCalls.Load()
		sender := &captureSender{}
		ctx := testContext(sender, nil, configWith(map[string]any{"enabled": true}), 20001, 10001)
		ctx.Event.UserID = ctx.Event.SelfID
		ctx.Event.Message = []sdk.Segment{sdk.Text("https://music.163.com/song?id=186016")}
		result, err := p.handleMessage(context.Background(), ctx)
		if err != nil || result != sdk.Next || sender.count() != 0 || detailCalls.Load() != before {
			t.Fatalf("self result=%v err=%v replies=%d detail=%d", result, err, sender.count(), detailCalls.Load())
		}
	})
}

func regexpMatch(pattern, sample string) bool {
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return false
	}
	return compiled.MatchString(sample)
}
