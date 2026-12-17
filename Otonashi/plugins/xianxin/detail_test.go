package xianxin

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type detailFakeRenderer struct {
	mu       sync.Mutex
	requests []sdk.RenderRequest
	outcome  func(sdk.RenderRequest) sdk.RenderOutcome
	data     []byte
}

func (r *detailFakeRenderer) Render(ctx context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	out := r.RenderWithFallback(ctx, request)
	if out.Image != nil {
		return *out.Image, nil
	}
	if out.Err != nil {
		return sdk.RenderImage{}, out.Err
	}
	return sdk.RenderImage{}, errors.New("render produced no image")
}

func (r *detailFakeRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	r.mu.Lock()
	r.requests = append(r.requests, request)
	outcome := r.outcome
	data := append([]byte(nil), r.data...)
	r.mu.Unlock()
	if outcome != nil {
		return outcome(request)
	}
	if len(data) == 0 {
		return sdk.RenderOutcome{Text: "empty renderer fixture", Err: errors.New("empty renderer fixture")}
	}
	return sdk.RenderOutcome{Image: &sdk.RenderImage{
		Data: data, Width: request.Options.Width, Height: request.Options.Height, Format: "png",
	}}
}

func (r *detailFakeRenderer) snapshot() []sdk.RenderRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]sdk.RenderRequest(nil), r.requests...)
}

func writeRaw(writer http.ResponseWriter, contentType, body string) {
	writer.Header().Set("Content-Type", contentType)
	_, _ = writer.Write([]byte(body))
}

func TestWikiDetailRendersGlassCard(t *testing.T) {
	const (
		officialImage   = "https://upload.miyoushe.com/bfs/wiki-pic.png"
		emoticonImage   = "https://upload.miyoushe.com/emoticon/smile.png"
		disallowedImage = "https://evil.example/map.png"
	)
	handler := func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/common/blackboard/ys_obc/v1/search/content":
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"list": []any{
				map[string]any{
					"title": "钟离", "bbs_url": "https://bbs.miyoushe.com/ys/article/2410",
					"content_id": "2410", "channels": []any{map[string]any{"name": "角色"}},
				},
			}}})
		case "/common/blackboard/ys_obc/v1/content/info":
			if got := request.URL.Query().Get("content_id"); got != "2410" {
				t.Errorf("content_id = %q, want 2410", got)
			}
			if got := request.URL.Query().Get("app_sn"); got != "ys_obc" {
				t.Errorf("app_sn = %q, want ys_obc", got)
			}
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"content": map[string]any{
				"content_id": 2410, "title": "钟离", "type_name": "角色",
				"contents": []any{map[string]any{"name": "角色介绍", "text": `<p>往生堂的客卿。</p>` +
					`<div class="wiki-map-card"><p>地图噪音</p></div>` +
					`<script>alert("x")</script><style>.x{background:url(https://evil.example/x.png)}</style>` +
					`<p>通晓提瓦特的诸多往事。</p>` +
					`<img class="emoticon" alt="微笑" src="` + emoticonImage + `">` +
					`<img src="` + officialImage + `">` +
					`<img src="` + disallowedImage + `">`}},
			}}})
		case "/misc/api/emoticon_set":
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"list": []any{
				map[string]any{"id": "7", "name": "微笑", "icon": emoticonImage},
			}}})
		default:
			http.NotFound(writer, request)
		}
	}
	instance, log, images := newTestPlugin(t, handler, nil)
	renderer := &detailFakeRenderer{data: testPNG(t)}
	sender := &captureSender{}
	ctx := groupContext(sender, "#wiki 钟离", map[string]any{"cooldown_seconds": 0})
	ctx.Render = renderer

	result, err := instance.handleCommand(context.Background(), ctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("wiki detail = %v, %v", result, err)
	}
	sent := sender.sent()
	if len(sent) != 1 || !isImageMessage(sent[0]) {
		t.Fatalf("wiki card reply = %#v", sent)
	}
	requests := renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("render calls = %d, want 1", len(requests))
	}
	request := requests[0]
	if request.Options.Width != 760 || request.Options.DeviceScaleFactor != 2 ||
		request.Options.WaitUntil != sdk.WaitDocumentStable || request.Options.WaitSelector != "#ready" ||
		!request.Options.OmitBackground || request.Options.CaptureSelector != ".card" ||
		request.Options.Height <= 0 {
		t.Fatalf("render options = %+v", request.Options)
	}
	for _, want := range []string{"MIYOUSHE · WIKI", "钟离", "角色介绍", "往生堂的客卿", "通晓提瓦特的诸多往事", "[微笑]", `src="data:image/jpeg;base64,`} {
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("card HTML missing %q", want)
		}
	}
	for _, banned := range []string{"<script", "wiki-map-card", "地图噪音", "alert(", "evil.example", "https://", "http://", `src="` + "http", `<link`} {
		if strings.Contains(request.HTML, banned) {
			t.Fatalf("card HTML contains banned %q", banned)
		}
	}
	if got := images.requested(); len(got) != 1 || got[0] != officialImage {
		t.Fatalf("detail image fetches = %v, want [%s]", got, officialImage)
	}
	var foundDetail, foundEmoticon bool
	for _, item := range log.snapshot() {
		switch item.Path {
		case "/common/blackboard/ys_obc/v1/content/info":
			foundDetail = true
			if item.Header.Get("User-Agent") == "" || item.Header.Get("Referer") != pluginkit.MiyousheReferer {
				t.Fatalf("detail headers = UA %q Referer %q", item.Header.Get("User-Agent"), item.Header.Get("Referer"))
			}
		case "/misc/api/emoticon_set":
			foundEmoticon = true
			if item.Header.Get("User-Agent") == "" || item.Header.Get("Referer") != pluginkit.MiyousheReferer {
				t.Fatalf("emoticon headers = UA %q Referer %q", item.Header.Get("User-Agent"), item.Header.Get("Referer"))
			}
		}
	}
	if !foundDetail || !foundEmoticon {
		t.Fatalf("detail=%v emoticon=%v requests = %+v", foundDetail, foundEmoticon, log.snapshot())
	}
}

func TestStrategyDetailRendersAndCachesEmoticonTable(t *testing.T) {
	const (
		contentImage = "https://upload.miyoushe.com/bfs/strategy.png"
		coverImage   = "https://upload.miyoushe.com/bfs/cover.png"
	)
	emoticonCalls := 0
	handler := func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/common/blackboard/ys_strategy/v1/search/content":
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"list": []any{
				map[string]any{"title": "深渊 12 层攻略", "bbs_url": "https://bbs.miyoushe.com/ys/article/555", "post_id": "555"},
			}}})
		case "/post/wapi/getPostFull":
			if got := request.URL.Query().Get("post_id"); got != "555" {
				t.Errorf("post_id = %q, want 555", got)
			}
			if request.Header.Get("DS") == "" || request.Header.Get("User-Agent") == "" || request.Header.Get("Referer") == "" {
				t.Errorf("strategy headers missing: %v", request.Header)
			}
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"post": map[string]any{
				"post": map[string]any{
					"post_id": "555", "subject": "深渊 12 层攻略",
					"content":    `<h2>配队</h2><p>第一队优先。</p><img src="` + contentImage + `">`,
					"images":     []any{"https://evil.example/blocked.png"},
					"cover":      coverImage,
					"created_at": int64(1764172800),
				},
				"user":   map[string]any{"nickname": "攻略作者"},
				"forum":  map[string]any{"name": "原神攻略"},
				"topics": []any{map[string]any{"name": "深境螺旋"}},
				"stat":   map[string]any{"view_num": 123, "like_num": 45},
			}}})
		case "/misc/api/emoticon_set":
			emoticonCalls++
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"list": []any{}}})
		default:
			http.NotFound(writer, request)
		}
	}
	instance, log, images := newTestPlugin(t, handler, nil)
	renderer := &detailFakeRenderer{data: testPNG(t)}

	for run := 0; run < 2; run++ {
		sender := &captureSender{}
		ctx := groupContext(sender, "#攻略 深渊 12 层", map[string]any{"cooldown_seconds": 0})
		ctx.Render = renderer
		result, err := instance.handleCommand(context.Background(), ctx)
		if err != nil || result != sdk.Stop {
			t.Fatalf("run %d strategy detail = %v, %v", run, result, err)
		}
		sent := sender.sent()
		if len(sent) != 1 || !isImageMessage(sent[0]) {
			t.Fatalf("run %d strategy card reply = %#v", run, sent)
		}
	}
	requests := renderer.snapshot()
	if len(requests) != 2 {
		t.Fatalf("render calls = %d, want 2", len(requests))
	}
	html := requests[0].HTML
	for _, want := range []string{"MIYOUSHE · GUIDE", "深渊 12 层攻略", "配队", "第一队优先", "攻略作者", `src="data:image/jpeg;base64,`} {
		if !strings.Contains(html, want) {
			t.Fatalf("strategy card missing %q", want)
		}
	}
	for _, banned := range []string{"evil.example", "https://", "http://", "<script", "wiki-map-card"} {
		if strings.Contains(html, banned) {
			t.Fatalf("strategy card contains banned %q", banned)
		}
	}
	if got := images.requested(); len(got) != 4 || got[0] != contentImage || got[1] != coverImage || got[2] != contentImage || got[3] != coverImage {
		t.Fatalf("strategy images = %v, want two renders of [%s %s]", got, contentImage, coverImage)
	}
	if emoticonCalls != 1 {
		t.Fatalf("emoticon endpoint calls = %d, want 1 cached across two details", emoticonCalls)
	}
	strategyDetailCalls := 0
	for _, item := range log.snapshot() {
		if item.Path == "/post/wapi/getPostFull" {
			strategyDetailCalls++
		}
	}
	if strategyDetailCalls != 2 {
		t.Fatalf("strategy detail calls = %d, want 2", strategyDetailCalls)
	}
}

func TestDetailFallbackPaths(t *testing.T) {
	searchHandler := func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/common/blackboard/ys_obc/v1/search/content":
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"list": []any{
				map[string]any{"title": "钟离", "bbs_url": "https://bbs.miyoushe.com/ys/article/2410", "content_id": "2410",
					"channels": []any{map[string]any{"name": "角色"}}},
			}}})
		case "/common/blackboard/ys_obc/v1/content/info":
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"content": map[string]any{
				"title": "钟离", "contents": []any{map[string]any{"name": "角色介绍", "text": "<p>往生堂的客卿。</p>"}},
			}}})
		case "/misc/api/emoticon_set":
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"list": []any{}}})
		default:
			http.NotFound(writer, request)
		}
	}

	run := func(t *testing.T, renderer sdk.Renderer, text string, values map[string]any) (*captureSender, *detailFakeRenderer, *requestLog) {
		t.Helper()
		instance, log, _ := newTestPlugin(t, searchHandler, nil)
		fake, _ := renderer.(*detailFakeRenderer)
		sender := &captureSender{}
		if values == nil {
			values = map[string]any{}
		}
		values["cooldown_seconds"] = 0
		ctx := groupContext(sender, text, values)
		ctx.Render = renderer
		result, err := instance.handleCommand(context.Background(), ctx)
		if err != nil || result != sdk.Stop {
			t.Fatalf("fallback run = %v, %v", result, err)
		}
		return sender, fake, log
	}

	t.Run("renderer failure falls back to summary text", func(t *testing.T) {
		renderer := &detailFakeRenderer{outcome: func(sdk.RenderRequest) sdk.RenderOutcome {
			return sdk.RenderOutcome{Text: "render timeout", Err: sdk.ErrRenderUnavailable}
		}}
		sender, _, _ := run(t, renderer, "#wiki 钟离", nil)
		sent := sender.sent()
		if len(sent) != 1 || sent[0].Message[0].Type != "text" {
			t.Fatalf("render failure reply = %#v", sent)
		}
		got := messageText(t, sent[0])
		for _, want := range []string{"标题：钟离", "标签：角色", "链接：https://bbs.miyoushe.com/ys/article/2410", "摘要：往生堂的客卿。"} {
			if !strings.Contains(got, want) {
				t.Fatalf("render fallback missing %q in %q", want, got)
			}
		}
	})

	t.Run("nil renderer falls back without rendering", func(t *testing.T) {
		sender, _, _ := run(t, nil, "#wiki 钟离", nil)
		sent := sender.sent()
		if len(sent) != 1 || sent[0].Message[0].Type != "text" {
			t.Fatalf("nil renderer reply = %#v", sent)
		}
		if got := messageText(t, sent[0]); !strings.Contains(got, "摘要：往生堂的客卿。") {
			t.Fatalf("nil renderer text = %q", got)
		}
	})

	t.Run("use_picture false skips rendering", func(t *testing.T) {
		renderer := &detailFakeRenderer{data: testPNG(t)}
		sender, fake, _ := run(t, renderer, "#wiki 钟离", map[string]any{"use_picture": false})
		if len(fake.snapshot()) != 0 {
			t.Fatal("use_picture=false still rendered")
		}
		sent := sender.sent()
		if len(sent) != 1 || !strings.Contains(messageText(t, sent[0]), "摘要：往生堂的客卿。") {
			t.Fatalf("use_picture=false reply = %#v", sent)
		}
	})

	t.Run("oversized render output falls back", func(t *testing.T) {
		renderer := &detailFakeRenderer{outcome: func(request sdk.RenderRequest) sdk.RenderOutcome {
			garbage := make([]byte, pluginkit.MaxCardBytes+128)
			return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: garbage, Width: request.Options.Width, Height: request.Options.Height, Format: "png"}}
		}}
		sender, _, _ := run(t, renderer, "#wiki 钟离", nil)
		sent := sender.sent()
		if len(sent) != 1 || !strings.Contains(messageText(t, sent[0]), "标题：钟离") {
			t.Fatalf("oversized render reply = %#v", sent)
		}
	})

	t.Run("over limit content falls back without rendering", func(t *testing.T) {
		renderer := &detailFakeRenderer{data: testPNG(t)}
		// Replace the fixture's content_id in the search result by using a
		// dedicated handler for the over-limit case.
		limitHandler := func(writer http.ResponseWriter, request *http.Request) {
			switch request.URL.Path {
			case "/common/blackboard/ys_obc/v1/search/content":
				writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"list": []any{
					map[string]any{"title": "超长词条", "bbs_url": "https://bbs.miyoushe.com/ys/article/big", "content_id": "big"},
				}}})
			case "/common/blackboard/ys_obc/v1/content/info":
				writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"content": map[string]any{
					"title": "超长词条", "contents": []any{map[string]any{"name": "正文", "text": "<p>" + strings.Repeat("长内容", 400) + "</p>"}},
				}}})
			case "/misc/api/emoticon_set":
				writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"list": []any{}}})
			default:
				http.NotFound(writer, request)
			}
		}
		instance, _, _ := newTestPlugin(t, limitHandler, nil)
		sender := &captureSender{}
		ctx := groupContext(sender, "#wiki 超长", map[string]any{"cooldown_seconds": 0})
		ctx.Render = renderer
		if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
		if len(renderer.snapshot()) != 0 {
			t.Fatal("over-limit content still rendered")
		}
		sent := sender.sent()
		if len(sent) != 1 || sent[0].Message[0].Type != "text" {
			t.Fatalf("over-limit reply = %#v", sent)
		}
		got := messageText(t, sent[0])
		if !strings.Contains(got, "标题：超长词条") || !strings.Contains(got, "链接：https://bbs.miyoushe.com/ys/article/big") {
			t.Fatalf("over-limit fallback = %q", got)
		}
	})
}

func TestDetailRejectsNonWhitelistedBasesAndLargeResponses(t *testing.T) {
	for _, field := range []string{"PostAPIBase", "StaticAPIBase", "BBSStaticAPIBase", "MapAPIBase"} {
		options := Options{}
		switch field {
		case "PostAPIBase":
			options.PostAPIBase = "https://evil.example"
		case "StaticAPIBase":
			options.StaticAPIBase = "https://evil.example"
		case "BBSStaticAPIBase":
			options.BBSStaticAPIBase = "https://evil.example"
		case "MapAPIBase":
			options.MapAPIBase = "https://evil.example"
		}
		if err := New(options).Register(&captureRouter{}); err == nil {
			t.Fatalf("production %s accepted non-whitelisted host", field)
		}
	}
	official := New(Options{
		PostAPIBase:      "https://bbs-api.mihoyo.com",
		StaticAPIBase:    "https://api-static.mihoyo.com",
		BBSStaticAPIBase: "https://bbs-api-static.mihoyo.com",
		MapAPIBase:       "https://waf-api-takumi.mihoyo.com",
	})
	if err := official.Register(&captureRouter{}); err != nil {
		t.Fatalf("official detail bases rejected: %v", err)
	}

	handler := func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/common/blackboard/ys_obc/v1/search/content":
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"list": []any{
				map[string]any{"title": "钟离", "bbs_url": "https://bbs.miyoushe.com/ys/article/2410", "content_id": "2410"},
			}}})
		case "/common/blackboard/ys_obc/v1/content/info":
			writeRaw(writer, "application/json", strings.Repeat("a", pluginkit.MiyousheAPIResponseLimit+64))
		default:
			http.NotFound(writer, request)
		}
	}
	instance, _, _ := newTestPlugin(t, handler, nil)
	renderer := &detailFakeRenderer{data: testPNG(t)}
	sender := &captureSender{}
	ctx := groupContext(sender, "#wiki 钟离", map[string]any{"cooldown_seconds": 0})
	ctx.Render = renderer
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if len(renderer.snapshot()) != 0 {
		t.Fatal("oversized detail response still rendered")
	}
	sent := sender.sent()
	if len(sent) != 1 || !strings.Contains(messageText(t, sent[0]), "标题：钟离") {
		t.Fatalf("oversized detail fallback = %#v", sent)
	}
}

func TestDetailConcurrentRequestsAreSafe(t *testing.T) {
	var mu sync.Mutex
	emoticonCalls := 0
	handler := func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/common/blackboard/ys_obc/v1/search/content":
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"list": []any{
				map[string]any{"title": "钟离", "bbs_url": "https://bbs.miyoushe.com/ys/article/2410", "content_id": "2410"},
			}}})
		case "/common/blackboard/ys_obc/v1/content/info":
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"content": map[string]any{
				"title": "钟离", "contents": []any{map[string]any{"name": "角色介绍", "text": "<p>往生堂的客卿。</p>"}},
			}}})
		case "/misc/api/emoticon_set":
			mu.Lock()
			emoticonCalls++
			mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"list": []any{}}})
		default:
			http.NotFound(writer, request)
		}
	}
	instance, _, _ := newTestPlugin(t, handler, nil)
	renderer := &detailFakeRenderer{data: testPNG(t)}
	const workers = 12
	var wait sync.WaitGroup
	senders := make([]*captureSender, workers)
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			sender := &captureSender{}
			senders[index] = sender
			ctx := groupContext(sender, "#wiki 钟离", map[string]any{"cooldown_seconds": 0})
			ctx.Render = renderer
			result, err := instance.handleCommand(context.Background(), ctx)
			if err != nil {
				errs <- err
				return
			}
			if result != sdk.Stop {
				errs <- errors.New("handler did not stop")
			}
		}(i)
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent detail: %v", err)
	}
	for i, sender := range senders {
		sent := sender.sent()
		if len(sent) != 1 || !isImageMessage(sent[0]) {
			t.Fatalf("worker %d reply = %#v", i, sent)
		}
	}
	mu.Lock()
	calls := emoticonCalls
	mu.Unlock()
	if calls != 1 {
		t.Fatalf("emoticon calls = %d, want 1 under concurrent singleflight", calls)
	}
}
