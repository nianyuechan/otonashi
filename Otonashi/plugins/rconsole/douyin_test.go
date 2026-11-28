package rconsole

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	renderclient "github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func newDouyinTestPlugin(t *testing.T, server *httptest.Server, pageBase, tempDir string) *plugin {
	t.Helper()
	if pageBase == "" && server != nil {
		pageBase = server.URL
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	options := Options{
		APIBase: "http://127.0.0.1:1", XHHAPIBase: "http://127.0.0.1:1", NeteaseAPIBase: "http://127.0.0.1:1",
		TempDir: tempDir, Logger: logger, Workers: 1, QueueSize: 8,
		DouyinPageBase: pageBase,
	}
	if server != nil {
		options.HTTPClient = server.Client()
		options.DouyinHTTPClient = server.Client()
	}
	instance := New(options)
	plugin, ok := instance.(*plugin)
	if !ok {
		t.Fatalf("New returned %T", instance)
	}
	return plugin
}

func douyinTextContext(sender *captureSender, renderer *captureRenderer, message string) *sdk.Context {
	context := testContext(sender, renderer, nil)
	context.Event.Message = []sdk.Segment{sdk.Text(message)}
	context.Store = newTestStore()
	return context
}

func douyinVideoItem() map[string]any {
	return map[string]any{
		"aweme_id":    "7388149561765760266",
		"desc":        "夜色里的城市漫游 #城市 #夜行",
		"create_time": int64(1720187646),
		"aweme_type":  4,
		"author":      map[string]any{"nickname": "夜行手账", "unique_id": "night_note"},
		"music":       map[string]any{"title": "晚风原声"},
		"video": map[string]any{
			"duration": int64(1616112),
			"cover": map[string]any{"url_list": []any{
				"https://p9-sign.douyinpic.com/tos-cn-i-dy/cover.webp?x=1",
			}},
			"origin_cover": map[string]any{"url_list": []any{
				"https://p9-sign.douyinpic.com/tos-cn-i-dy/origin.webp?x=1",
			}},
			"dynamic_cover": map[string]any{"url_list": []any{
				"https://p9-sign.douyinpic.com/tos-cn-i-dy/dynamic.webp?x=1",
			}},
			"play_addr": map[string]any{
				"uri": "v0200fg10000testvideo",
				"url_list": []any{
					"https://aweme.snssdk.com/aweme/v1/playwm/?video_id=v0200fg10000testvideo&ratio=720p&line=0",
				},
			},
		},
		"statistics": map[string]any{
			"digg_count": int64(1135669), "comment_count": int64(35973),
			"collect_count": int64(108046), "share_count": int64(199180),
		},
	}
}

func douyinNoteItem() map[string]any {
	return map[string]any{
		"aweme_id":    "7643104807914401929",
		"desc":        "天气越来越热了 #日常 #记录",
		"create_time": int64(1770000000),
		"aweme_type":  2,
		"author":      map[string]any{"nickname": "七亦凹瞧", "unique_id": "Jiaowoxiaoqiao."},
		"music":       map[string]any{"title": "有个头晕的问题"},
		"images": []any{
			map[string]any{"uri": "one", "url_list": []any{"https://p5-sign.douyinpic.com/tos-cn-i-dy/one.webp?x=1"}},
			map[string]any{"uri": "two", "url_list": []any{"https://p26-sign.douyinpic.com/tos-cn-i-dy/two.webp?x=1"}},
			map[string]any{"uri": "one", "url_list": []any{"https://p9-sign.douyinpic.com/tos-cn-i-dy/one.webp?x=1"}},
			map[string]any{"uri": "three", "url_list": []any{"https://p11-sign.douyinpic.com/tos-cn-i-dy/three.webp?x=1"}},
		},
		"statistics": map[string]any{
			"digg_count": int64(103), "comment_count": int64(3),
			"collect_count": int64(6), "share_count": int64(7),
		},
	}
}

func douyinPageHTML(t *testing.T, nodeName string, item map[string]any) []byte {
	t.Helper()
	document := map[string]any{
		"loaderData": map[string]any{
			nodeName: map[string]any{
				"videoInfoRes": map[string]any{
					"status_code": 0,
					"item_list":   []any{item},
				},
			},
		},
	}
	payload, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	return []byte(`<html><script>window._ROUTER_DATA = ` + string(payload) + `</script></html>`)
}

func douyinShellHTML(id string) []byte {
	document := map[string]any{
		"loaderData": map[string]any{
			"video_(id)/page": map[string]any{
				"renderInSSR": 1,
				"lastPath":    id,
				"itemId":      id,
			},
		},
	}
	payload, _ := json.Marshal(document)
	return []byte(`<html><script>window._ROUTER_DATA = ` + string(payload) + `</script></html>`)
}

func TestDouyinMetadataVideoAndNote(t *testing.T) {
	video, err := buildDouyinMeta(douyinVideoItem(), douyinRef{ID: "7388149561765760266"})
	if err != nil {
		t.Fatal(err)
	}
	if video.MediaType != "video" || video.DurationLabel() != "26:56" {
		t.Fatalf("video media/duration = %q/%q", video.MediaType, video.DurationLabel())
	}
	if video.Author != "夜行手账" || video.AuthorID != "night_note" || video.MusicTitle != "晚风原声" {
		t.Fatalf("video author/music = %#v", video)
	}
	if video.Stats.Likes != 1135669 || video.Stats.Comments != 35973 ||
		video.Stats.Favorites != 108046 || video.Stats.Shares != 199180 {
		t.Fatalf("video stats = %#v", video.Stats)
	}
	if !strings.Contains(video.CoverURL, "/cover.webp") {
		t.Fatalf("video cover = %q, want video.cover before origin/dynamic cover", video.CoverURL)
	}
	if !strings.Contains(video.VideoURL, "/aweme/v1/play/") || strings.Contains(video.VideoURL, "playwm") {
		t.Fatalf("video URL is not watermark-free: %q", video.VideoURL)
	}
	wantPublish := time.Unix(1720187646, 0).In(time.Local).Format("2006.01.02")
	if video.PublishTime != wantPublish {
		t.Fatalf("video publish = %q, want %q", video.PublishTime, wantPublish)
	}

	note, err := buildDouyinMeta(douyinNoteItem(), douyinRef{ID: "7643104807914401929", MediaHint: "note"})
	if err != nil {
		t.Fatal(err)
	}
	if note.MediaType != "note" || note.DurationLabel() != "图文 · 3张" {
		t.Fatalf("note media/duration = %q/%q", note.MediaType, note.DurationLabel())
	}
	if note.ImageCount != 3 || len(note.Images) != 3 {
		t.Fatalf("note deduplicated images = %d/%d", note.ImageCount, len(note.Images))
	}
	if note.CoverURL != note.Images[0] || note.VideoURL != "" {
		t.Fatalf("note cover/video = %q/%q", note.CoverURL, note.VideoURL)
	}
	if note.Stats.Likes != 103 || note.Stats.Shares != 7 {
		t.Fatalf("note stats = %#v", note.Stats)
	}
}

func TestDouyinMetadataCacheIsolationAndFailureNotCached(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch request.URL.Path {
		case "/share/video/7388149561765760266":
			_, _ = writer.Write(douyinPageHTML(t, "video_(id)/page", douyinVideoItem()))
		case "/share/note/7643104807914401929":
			_, _ = writer.Write(douyinPageHTML(t, "note_(id)/page", douyinNoteItem()))
		case "/share/video/7000000000000000001":
			http.Error(writer, "upstream blocked", http.StatusBadGateway)
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	plugin := newDouyinTestPlugin(t, server, server.URL, t.TempDir())
	store := newTestStore()
	plugin.douyin.bindStore(store)

	videoRef := douyinRef{ID: "7388149561765760266"}
	first, cacheHit, err := plugin.douyin.metadata(context.Background(), 10001, videoRef)
	if err != nil {
		t.Fatal(err)
	}
	if cacheHit {
		t.Fatal("first metadata call unexpectedly hit cache")
	}
	if first.MediaType != "video" || first.Endpoint != "mobile_share" {
		t.Fatalf("first media/endpoint = %q/%q", first.MediaType, first.Endpoint)
	}
	second, cacheHit, err := plugin.douyin.metadata(context.Background(), 10002, videoRef)
	if err != nil {
		t.Fatal(err)
	}
	if cacheHit {
		t.Fatal("second account unexpectedly hit the first account cache")
	}
	if second.AwemeID != first.AwemeID {
		t.Fatalf("account-isolated second = %#v", second)
	}
	if calls.Load() != 2 {
		t.Fatalf("metadata upstream calls = %d, want 2 account-isolated fetches", calls.Load())
	}
	if _, cacheHit, err := plugin.douyin.metadata(context.Background(), 10001, videoRef); err != nil {
		t.Fatal(err)
	} else if !cacheHit {
		t.Fatal("metadata cache was not reported as a hit")
	}
	if calls.Load() != 2 {
		t.Fatalf("metadata cache was not reused, calls = %d", calls.Load())
	}
	store.mu.Lock()
	keys := make([]string, 0, len(store.data))
	for key := range store.data {
		keys = append(keys, key)
	}
	store.mu.Unlock()
	if len(keys) != 2 {
		t.Fatalf("metadata cache keys = %v, want account-isolated pair", keys)
	}
	for _, key := range keys {
		if !strings.HasPrefix(key, "rconsole:douyin:meta:v3:") {
			t.Fatalf("metadata key lacks version/account prefix: %q", key)
		}
	}

	badCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, _, err := plugin.douyin.metadata(badCtx, 10001, douyinRef{ID: "7000000000000000001"}); err == nil {
		t.Fatal("blocked upstream unexpectedly cached or succeeded")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if _, cached := store.data["rconsole:douyin:meta:v3:10001:7000000000000000001"]; cached {
		t.Fatal("failed upstream was written into metadata cache")
	}
}

func TestDouyinMetadataRetriesShellAfterCookieWarmup(t *testing.T) {
	const id = "7704614158565998507"
	var calls atomic.Int32
	var cookieSeen atomic.Bool
	item := douyinVideoItem()
	item["aweme_id"] = id
	good := douyinPageHTML(t, "video_(id)/page", item)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		call := calls.Add(1)
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		if call == 1 {
			http.SetCookie(writer, &http.Cookie{Name: "ttwid", Value: "test-ttwid", Path: "/"})
			_, _ = writer.Write(douyinShellHTML(id))
			return
		}
		if _, err := request.Cookie("ttwid"); err == nil {
			cookieSeen.Store(true)
		}
		_, _ = writer.Write(good)
	}))
	defer server.Close()

	plugin := newDouyinTestPlugin(t, server, server.URL, t.TempDir())
	store := newTestStore()
	plugin.douyin.bindStore(store)
	meta, cacheHit, err := plugin.douyin.metadata(context.Background(), 10001, douyinRef{ID: id})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("upstream calls = %d, want shell plus one cookie retry", calls.Load())
	}
	if !cookieSeen.Load() {
		t.Fatal("retry did not reuse the ttwid cookie from the shell response")
	}
	if cacheHit || meta.AwemeID != id || meta.MediaType != "video" {
		t.Fatalf("retry metadata = %#v cacheHit=%v", meta, cacheHit)
	}
	if _, cacheHit, err := plugin.douyin.metadata(context.Background(), 10001, douyinRef{ID: id}); err != nil || !cacheHit {
		t.Fatalf("retry result was not cached: cacheHit=%v err=%v", cacheHit, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("cached retry unexpectedly refetched, calls = %d", calls.Load())
	}
}

func TestDouyinShellRetryIsBounded(t *testing.T) {
	const id = "7000000000000000002"
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = writer.Write(douyinShellHTML(id))
	}))
	defer server.Close()

	plugin := newDouyinTestPlugin(t, server, server.URL, t.TempDir())
	store := newTestStore()
	plugin.douyin.bindStore(store)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err := plugin.douyin.metadata(ctx, 10001, douyinRef{ID: id})
	if err == nil {
		t.Fatal("persistent shell unexpectedly succeeded")
	}
	if calls.Load() != 2 {
		t.Fatalf("upstream calls = %d, want exactly one warmup retry", calls.Load())
	}
	if !strings.Contains(err.Error(), "cookie warm-up retry") {
		t.Fatalf("shell error is not explicit: %v", err)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if _, cached := store.data["rconsole:douyin:meta:v3:10001:"+id]; cached {
		t.Fatal("shell failure was written into metadata cache")
	}
}

func TestDouyinHedgedMetadataBeatsBlockingPrimary(t *testing.T) {
	page := douyinPageHTML(t, "video_(id)/page", douyinVideoItem())
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/primary":
			select {
			case <-request.Context().Done():
				return
			case <-time.After(2 * time.Second):
			}
			http.Error(writer, "blocked", http.StatusInternalServerError)
		case "/fallback":
			time.Sleep(50 * time.Millisecond)
			writer.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = writer.Write(page)
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	plugin := newDouyinTestPlugin(t, server, server.URL, t.TempDir())
	store := newTestStore()
	plugin.douyin.bindStore(store)
	plugin.douyin.pageTargets = []douyinPageTarget{
		{URL: server.URL + "/primary", Endpoint: "mobile_share"},
		{URL: server.URL + "/fallback", Endpoint: "fallback"},
	}
	started := time.Now()
	meta, cacheHit, err := plugin.douyin.metadata(context.Background(), 10001, douyinRef{ID: "7388149561765760266"})
	elapsed := time.Since(started)
	if err != nil {
		t.Fatal(err)
	}
	if cacheHit {
		t.Fatal("hedged metadata unexpectedly hit cache")
	}
	if elapsed >= 600*time.Millisecond {
		t.Fatalf("hedged metadata took %s, want < 600ms", elapsed)
	}
	if meta.AwemeID != "7388149561765760266" || meta.Endpoint != "fallback" {
		t.Fatalf("hedged metadata = %#v", meta)
	}
}

func TestDouyinTimingLogFields(t *testing.T) {
	var logs bytes.Buffer
	plugin := newDouyinTestPlugin(t, nil, "", t.TempDir())
	plugin.logger = slog.New(slog.NewTextHandler(&logs, nil))
	job := douyinJob{
		outgoing: outgoingFor(testEvent(), 10001, nil),
		meta: douyinMeta{
			AwemeID: "7388149561765760266", MediaType: "video",
			Endpoint: "mobile_share",
		},
		timing: douyinTiming{
			started:    time.Now().Add(-300 * time.Millisecond),
			redirectMS: 20, metaMS: 40, renderMS: 50, sendMS: 10,
			cacheHit: "card", cardBytes: 123974, cardFmt: "png",
			mediaStart: time.Now().Add(-100 * time.Millisecond),
		},
	}
	plugin.logDouyinTiming(job, "video", nil)
	text := logs.String()
	for _, field := range []string{
		"aweme_id=7388149561765760266", "media_type=video", "cache_hit=card",
		"endpoint=mobile_share", "redirect_ms=20", "meta_ms=40", "render_ms=50",
		"send_ms=10", "media_ms=", "total_ms=", "card_bytes=123974", "card_fmt=png",
	} {
		if !strings.Contains(text, field) {
			t.Fatalf("timing log missing %q: %s", field, text)
		}
	}
}

func TestDouyinParseHTMLFixture(t *testing.T) {
	item, err := parseDouyinPage(douyinPageHTML(t, "video_(id)/page", douyinVideoItem()))
	if err != nil {
		t.Fatal(err)
	}
	if douyinString(item, "aweme_id") != "7388149561765760266" {
		t.Fatalf("parsed id = %q", douyinString(item, "aweme_id"))
	}
	note, err := parseDouyinPage(douyinPageHTML(t, "note_(id)/page", douyinNoteItem()))
	if err != nil {
		t.Fatal(err)
	}
	if len(douyinImageURLs(note)) != 3 {
		t.Fatalf("parsed note images = %d", len(douyinImageURLs(note)))
	}
}

func TestDouyinCardTemplateScrimAndStats(t *testing.T) {
	instance := New(Options{TempDir: t.TempDir(), Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	plugin := instance.(*plugin)
	meta, err := buildDouyinMeta(douyinNoteItem(), douyinRef{ID: "7643104807914401929", MediaHint: "note"})
	if err != nil {
		t.Fatal(err)
	}
	data := buildDouyinCardData(meta)
	data.Cover = template.URL(liveCover(t))
	data.CoverHeight, data.IsPortrait = coverLayout(640, 360)
	data.HasCover = true
	data.ContentTop = douyinContentTop(data, true)
	html, err := plugin.douyinTemplate.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`class="scrim-card theme-media-light"`, `class="scrim-frame"`,
		`--hero-h:381px`,
		`class="scrim-bg"`, `class="scrim-hero"`, `style="height:381px"`,
		`class="scrim-scrim"`, `class="scrim-content"`,
		`class="scrim-title"`, `class="scrim-meta"`, `class="scrim-dot"`, `class="scrim-meta-item"`,
		`class="scrim-stats scrim-stats--4x1"`, `viewBox="0 0 24 24"`,
		`class="brand-mark"`, `OTONASHI`, `by Rukawa`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("Douyin template missing %q", want)
		}
	}
	if strings.Contains(html, `class="scrim-hero scrim-hero--portrait"`) || strings.Contains(html, `class="scrim-feather-x"`) {
		t.Fatal("landscape template unexpectedly rendered the portrait cover layers")
	}
	if strings.Contains(html, `class="dy-pill"`) || strings.Contains(html, `class="stat-panel`) {
		t.Fatal("Douyin template still renders the old pill/2x2 layout")
	}
	if strings.Contains(html, "max-width:280px") || strings.Contains(html, "dy-footer::before") {
		t.Fatal("Douyin template still contains old pill/footer decoration rules")
	}

	data.HasCover = false
	data.Cover = ""
	data.ContentTop = douyinContentTop(data, false)
	html, err = plugin.douyinTemplate.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(html, `class="scrim-scrim"`) || strings.Contains(html, `--hero-h:`) ||
		strings.Contains(html, `class="scrim-hero"`) || strings.Contains(html, `<img src=""`) {
		t.Fatal("no-cover fallback still rendered the scrim/hero layers")
	}
	if !strings.Contains(html, `class="scrim-bg scrim-bg--paper"`) {
		t.Fatal("no-cover fallback did not render the paper base")
	}

	data.Cover = template.URL(douyinLiveCover(t, 720, 1280))
	data.CoverHeight = douyinCoverPortraitHeight
	data.IsPortrait = true
	data.HasCover = true
	data.ContentTop = douyinContentTop(data, true)
	html, err = plugin.douyinTemplate.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`class="scrim-hero scrim-hero--portrait"`, `style="height:440px"`, `--hero-h:440px`,
		`class="scrim-feather-x"`, `object-fit:contain`,
		`linear-gradient(90deg,transparent 0%,#000 8%,#000 92%,transparent 100%)`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("Douyin portrait template missing %q", want)
		}
	}
}

func TestDouyinCoverLayout(t *testing.T) {
	cases := []struct {
		width, height int
		want          int
		portrait      bool
	}{
		{1280, 720, 381, false},
		{800, 600, 480, false},
		{720, 1280, 440, true},
		{0, 0, 381, false},
	}
	for _, testCase := range cases {
		got, portrait := coverLayout(testCase.width, testCase.height)
		if got != testCase.want || portrait != testCase.portrait {
			t.Fatalf("coverLayout(%d,%d) = (%d,%v), want (%d,%v)",
				testCase.width, testCase.height, got, portrait, testCase.want, testCase.portrait)
		}
	}
}

func TestDouyinCoverDataURIReportsDimensions(t *testing.T) {
	card := testCardPNG(t)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(card)
	}))
	defer server.Close()
	plugin := newDouyinTestPlugin(t, server, server.URL, t.TempDir())
	uri, width, height, err := plugin.douyinCoverDataURI(context.Background(), server.URL+"/cover.png", 700)
	if err != nil {
		t.Fatal(err)
	}
	if width != 4 || height != 4 {
		t.Fatalf("cover dimensions = %dx%d, want 4x4", width, height)
	}
	if !strings.HasPrefix(uri, "data:image/jpeg;base64,") {
		t.Fatalf("cover URI = %q", uri)
	}
}

func TestDouyinCardCacheKeyV7(t *testing.T) {
	store := newTestStore()
	plugin := newDouyinTestPlugin(t, nil, "", t.TempDir())
	renderer := &douyinDelayedRenderer{
		delay: 0,
		image: sdk.RenderImage{Data: testCardPNG(t), Width: 4, Height: 4},
	}
	meta := douyinMeta{
		AwemeID: "7388149561765760266", MediaType: "video", Title: "缓存键测试",
		URL: canonicalDouyinURL("7388149561765760266", "video"),
	}
	result, _, cacheHit := plugin.renderDouyinCard(context.Background(), store, renderer, 10001, meta, douyinFallback(meta))
	if !result.Image || result.Err != nil {
		t.Fatalf("card result = %#v", result)
	}
	if cacheHit {
		t.Fatal("first render unexpectedly hit cache")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	want := "rconsole:douyin:card:v7:10001:7388149561765760266"
	if _, ok := store.data[want]; !ok {
		t.Fatalf("Douyin card cache key missing %q; keys = %v", want, storeKeys(store.data))
	}
	for _, old := range []string{
		"rconsole:douyin:card:v6:10001:7388149561765760266",
		"rconsole:douyin:card:v5:10001:7388149561765760266",
		"rconsole:douyin:card:v4:10001:7388149561765760266",
		"rconsole:douyin:card:v3:10001:7388149561765760266",
		"rconsole:douyin:card:v2:10001:7388149561765760266",
		"rconsole:douyin:card:v1:10001:7388149561765760266",
	} {
		if _, ok := store.data[old]; ok {
			t.Fatalf("Douyin card cache still wrote old key %q", old)
		}
	}
}

func storeKeys(data map[string][]byte) []string {
	keys := make([]string, 0, len(data))
	for key := range data {
		keys = append(keys, key)
	}
	return keys
}

func TestDouyinRedirectPolicyRejectsForgedTargets(t *testing.T) {
	allowed := []string{
		"https://www.douyin.com/video/7388149561765760266",
		"https://v.douyin.com/abc123/",
		"https://p9-sign.douyinpic.com/a.webp",
		"https://v11-colds.douyinvod.com/a.mp4",
	}
	for _, raw := range allowed {
		if !isAllowedDouyinURL(raw) {
			t.Fatalf("official Douyin URL rejected: %s", raw)
		}
	}
	rejected := []string{
		"https://douyin.com.evil.example/video/7388149561765760266",
		"https://evil-douyin.com/video/7388149561765760266",
		"https://v.douyin.com@evil.example/abc123/",
		"https://v.douyin.com:8443/abc123/",
		"https://evil.example/video/7388149561765760266",
		"https://p9-sign.douyinpic.com.evil.example/a.webp",
	}
	for _, raw := range rejected {
		if isAllowedDouyinURL(raw) {
			t.Fatalf("forged URL accepted by host policy: %s", raw)
		}
	}
	request := httptest.NewRequest(http.MethodGet, "https://evil.example/redirect", nil)
	if err := douyinCheckRedirect(request, []*http.Request{{URL: mustDouyinURL(t, "https://v.douyin.com/abc123/")}}); err == nil {
		t.Fatal("redirect to forged host accepted")
	}
	request = httptest.NewRequest(http.MethodGet, "https://www.douyin.com/video/7388149561765760266", nil)
	if err := douyinCheckRedirect(request, nil); err != nil {
		t.Fatalf("official redirect rejected: %v", err)
	}
	for _, raw := range []string{
		"https://user:pass@www.douyin.com/video/7388149561765760266",
		"https://www.douyin.com:8443/video/7388149561765760266",
	} {
		request = httptest.NewRequest(http.MethodGet, raw, nil)
		if err := douyinCheckRedirect(request, nil); err == nil {
			t.Fatalf("unsafe redirect accepted: %s", raw)
		}
	}
	request = httptest.NewRequest(http.MethodGet, "https://www.douyin.com:443/video/7388149561765760266", nil)
	if err := douyinCheckRedirect(request, nil); err != nil {
		t.Fatalf("standard HTTPS port rejected: %v", err)
	}
	via := make([]*http.Request, douyinMaxRedirects)
	request = httptest.NewRequest(http.MethodGet, "https://www.douyin.com/video/7388149561765760266", nil)
	if err := douyinCheckRedirect(request, via); err == nil {
		t.Fatal("redirect chain above the limit was accepted")
	}
}

func TestDouyinPageCandidatesIncludeFallback(t *testing.T) {
	client, err := newDouyinClient(nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	pages, err := client.pageCandidates(douyinRef{ID: "7388149561765760266"})
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 2 || pages[0].URL != "https://www.iesdouyin.com/share/video/7388149561765760266/" ||
		pages[0].Endpoint != "mobile_share" ||
		pages[1].URL != "https://m.douyin.com/share/video/7388149561765760266" ||
		pages[1].Endpoint != "fallback" {
		t.Fatalf("video page candidates = %#v", pages)
	}
	pages, err = client.pageCandidates(douyinRef{ID: "7643104807914401929", MediaHint: "note"})
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 2 || pages[0].URL != "https://www.iesdouyin.com/share/note/7643104807914401929/" ||
		pages[0].Endpoint != "mobile_share" ||
		pages[1].URL != "https://m.douyin.com/share/note/7643104807914401929" ||
		pages[1].Endpoint != "fallback" {
		t.Fatalf("note page candidates = %#v", pages)
	}
}

func TestDouyinHTTPClientPoolSettings(t *testing.T) {
	client := newDouyinHTTPClient()
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("Douyin transport = %T", client.Transport)
	}
	if transport.MaxIdleConns != 64 || transport.MaxIdleConnsPerHost != 16 ||
		transport.IdleConnTimeout != 60*time.Second || transport.TLSHandshakeTimeout != 5*time.Second ||
		!transport.ForceAttemptHTTP2 {
		t.Fatalf("Douyin pool settings = max=%d perHost=%d idle=%s tls=%s h2=%v",
			transport.MaxIdleConns, transport.MaxIdleConnsPerHost,
			transport.IdleConnTimeout, transport.TLSHandshakeTimeout, transport.ForceAttemptHTTP2)
	}
	if client.Jar == nil || client.CheckRedirect == nil {
		t.Fatal("Douyin shared client lacks cookie jar or redirect policy")
	}
}

func TestDouyinCoverPriorityAndStaticURL(t *testing.T) {
	cases := []struct {
		name   string
		video  map[string]any
		images []string
		want   string
	}{
		{
			name: "composed cover before origin and dynamic",
			video: map[string]any{
				"cover":         map[string]any{"url_list": []any{"https://p9-sign.douyinpic.com/tos-cn-i-dy/cover.webp"}},
				"origin_cover":  map[string]any{"url_list": []any{"https://p9-sign.douyinpic.com/tos-cn-i-dy/origin.webp"}},
				"dynamic_cover": map[string]any{"url_list": []any{"https://p9-sign.douyinpic.com/tos-cn-i-dy/dynamic.webp"}},
			},
			want: "/cover.webp",
		},
		{
			name: "origin cover before dynamic cover",
			video: map[string]any{
				"origin_cover":  map[string]any{"url_list": []any{"https://p9-sign.douyinpic.com/tos-cn-i-dy/origin.webp"}},
				"dynamic_cover": map[string]any{"url_list": []any{"https://p9-sign.douyinpic.com/tos-cn-i-dy/dynamic.webp"}},
			},
			want: "/origin.webp",
		},
		{
			name: "dynamic cover fallback",
			video: map[string]any{
				"dynamic_cover": map[string]any{"url_list": []any{"https://p9-sign.douyinpic.com/tos-cn-i-dy/dynamic.webp"}},
			},
			want: "/dynamic.webp",
		},
		{
			name: "skip heic still image",
			video: map[string]any{
				"cover": map[string]any{"url_list": []any{
					"https://p9-sign.douyinpic.com/tos-cn-i-dy/cover.heic",
					"https://p9-sign.douyinpic.com/tos-cn-i-dy/cover.webp",
				}},
			},
			want: "/cover.webp",
		},
		{
			name: "heic fallback when it is the only cover",
			video: map[string]any{
				"cover": map[string]any{"url_list": []any{"https://p9-sign.douyinpic.com/tos-cn-i-dy/cover.heic"}},
			},
			want: "/cover.heic",
		},
		{
			name: "note image before video cover",
			video: map[string]any{
				"cover": map[string]any{"url_list": []any{"https://p9-sign.douyinpic.com/tos-cn-i-dy/cover.webp"}},
			},
			images: []string{"https://p5-sign.douyinpic.com/tos-cn-i-dy/note-first.webp"},
			want:   "/note-first.webp",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := douyinCoverURL(nil, testCase.video, testCase.images); !strings.Contains(got, testCase.want) {
				t.Fatalf("video cover = %q, want suffix %q", got, testCase.want)
			}
		})
	}
}

func TestDouyinPrefetchGalleryDoesNotRefetch(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(testCardPNG(t))
	}))
	defer server.Close()
	plugin := newDouyinTestPlugin(t, server, server.URL, t.TempDir())
	urls := make([]string, 0, douyinGalleryMax)
	for index := 0; index < douyinGalleryMax; index++ {
		urls = append(urls, server.URL+"/image"+strconv.Itoa(index)+".png")
	}
	meta := douyinTestMetaForMedia(urls)
	prefetch := plugin.startDouyinPrefetch(context.Background(), meta)
	result, err := prefetch.wait(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.images) != douyinGalleryMax {
		t.Fatalf("prefetched images = %d, want %d", len(result.images), douyinGalleryMax)
	}
	if calls.Load() != douyinGalleryMax {
		t.Fatalf("prefetch calls = %d, want %d", calls.Load(), douyinGalleryMax)
	}
	sender := newCaptureSender()
	job := douyinJob{
		sender: sender, outgoing: outgoingFor(testEvent(), 10001, nil),
		selfID: 10001, meta: meta, prefetch: prefetch,
	}
	plugin.deliverDouyin(context.Background(), job)
	if calls.Load() != douyinGalleryMax {
		t.Fatalf("delivery refetched images: calls = %d", calls.Load())
	}
	outgoing := sender.nextForward(t)
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "forward" {
		t.Fatalf("gallery outgoing = %#v", outgoing.Message)
	}
}

func TestDouyinPrefetchVideoSendAndCleanup(t *testing.T) {
	tempDir := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "video/mp4")
		_, _ = writer.Write(testMP4Header())
	}))
	defer server.Close()
	plugin := newDouyinTestPlugin(t, server, server.URL, tempDir)
	meta := douyinMeta{
		AwemeID: "7388149561765760266", MediaType: "video", Title: "预取视频",
		VideoURL: server.URL + "/video.mp4", URL: canonicalDouyinURL("7388149561765760266", "video"),
	}
	prefetch := plugin.startDouyinPrefetch(context.Background(), meta)
	result, err := prefetch.wait(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.err != nil || result.videoPath == "" || result.videoSize == 0 {
		t.Fatalf("prefetch result = %#v", result)
	}
	sender := newCaptureSender()
	job := douyinJob{
		sender: sender, outgoing: outgoingFor(testEvent(), 10001, nil),
		selfID: 10001, meta: meta, prefetch: prefetch,
	}
	plugin.deliverDouyin(context.Background(), job)
	outgoing := sender.next(t)
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "video" {
		t.Fatalf("video outgoing = %#v", outgoing.Message)
	}
	if len(sender.videoOK) != 1 || !sender.videoOK[0] {
		t.Fatalf("prefetched video path was missing when protocol send ran: %v", sender.videoOK)
	}
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("prefetched Douyin video was not removed: %v", entries)
	}
}

type douyinTimedSender struct {
	mu         sync.Mutex
	sequence   int64
	cardAt     time.Time
	videoAt    time.Time
	cardCount  int
	videoCount int
	videoCh    chan time.Time
}

func newDouyinTimedSender() *douyinTimedSender {
	return &douyinTimedSender{videoCh: make(chan time.Time, 4)}
}

func (s *douyinTimedSender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	now := time.Now()
	isVideo := false
	for _, segment := range outgoing.Message {
		if segment.Type == "video" {
			isVideo = true
			break
		}
	}
	s.mu.Lock()
	s.sequence++
	identifier := s.sequence
	if isVideo {
		s.videoAt = now
		s.videoCount++
	} else {
		s.cardAt = now
		s.cardCount++
	}
	s.mu.Unlock()
	if isVideo {
		s.videoCh <- now
	}
	return sdk.SendResult{MessageID: identifier}, nil
}

func (s *douyinTimedSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *douyinTimedSender) times() (time.Time, time.Time, int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cardAt, s.videoAt, s.cardCount, s.videoCount
}

type douyinDelayedRenderer struct {
	delay time.Duration
	image sdk.RenderImage
}

func (r *douyinDelayedRenderer) Render(ctx context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	image, err := r.render(ctx)
	return image, err
}

func (r *douyinDelayedRenderer) RenderWithFallback(ctx context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	image, err := r.render(ctx)
	if err != nil {
		return sdk.RenderOutcome{Err: err}
	}
	return sdk.RenderOutcome{Image: &image}
}

func (r *douyinDelayedRenderer) render(ctx context.Context) (sdk.RenderImage, error) {
	timer := time.NewTimer(r.delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return sdk.RenderImage{
			Data: append([]byte(nil), r.image.Data...), Width: r.image.Width, Height: r.image.Height,
		}, nil
	case <-ctx.Done():
		return sdk.RenderImage{}, ctx.Err()
	}
}

func TestDouyinPipelineSendsCardBeforeVideo(t *testing.T) {
	tempDir := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		select {
		case <-request.Context().Done():
			return
		case <-time.After(300 * time.Millisecond):
		}
		writer.Header().Set("Content-Type", "video/mp4")
		_, _ = writer.Write(testMP4Header())
	}))
	defer server.Close()
	plugin := newDouyinTestPlugin(t, server, server.URL, tempDir)
	meta := douyinMeta{
		AwemeID: "7388149561765760266", MediaType: "video", Title: "流水线视频",
		VideoURL: server.URL + "/video.mp4", URL: canonicalDouyinURL("7388149561765760266", "video"),
	}
	prefetch := plugin.startDouyinPrefetch(context.Background(), meta)
	cardSent := make(chan struct{})
	sender := newDouyinTimedSender()
	job := douyinJob{
		sender: sender, outgoing: outgoingFor(testEvent(), 10001, nil),
		selfID: 10001, meta: meta, prefetch: prefetch, cardSent: cardSent,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		plugin.deliverDouyin(context.Background(), job)
	}()

	renderer := &douyinDelayedRenderer{
		delay: 50 * time.Millisecond,
		image: sdk.RenderImage{Data: testCardPNG(t), Width: 4, Height: 4},
	}
	result, cardMeta, cacheHit := plugin.renderDouyinCard(context.Background(), newTestStore(), renderer, 10001, meta, douyinFallback(meta))
	if !result.Image || result.Err != nil {
		t.Fatalf("pipeline card = %#v", result)
	}
	if cacheHit {
		t.Fatal("first pipeline card unexpectedly hit cache")
	}
	if cardMeta.bytes == 0 || cardMeta.format == "" {
		t.Fatalf("pipeline card meta = %#v", cardMeta)
	}
	cardTime := time.Now()
	if _, err := sender.SendMessage(context.Background(), outgoingWithSegment(result.Segment)); err != nil {
		t.Fatal(err)
	}
	close(cardSent)
	select {
	case videoTime := <-sender.videoCh:
		cardAt, videoAt, cardCount, videoCount := sender.times()
		if cardCount != 1 || videoCount != 1 {
			t.Fatalf("pipeline sends = card:%d video:%d", cardCount, videoCount)
		}
		if !cardAt.Before(videoAt) || videoAt.Sub(cardAt) < 100*time.Millisecond {
			t.Fatalf("card/video send order = %s/%s", cardAt.Sub(cardTime), videoTime.Sub(cardTime))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pipeline video")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("pipeline delivery did not finish")
	}
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("pipeline video temp file leaked: %v", entries)
	}
}

func outgoingWithSegment(segment sdk.Segment) sdk.Outgoing {
	outgoing := outgoingFor(testEvent(), 10001, nil)
	outgoing.Message = []sdk.Segment{segment}
	return outgoing
}

func TestDouyinImageLimitAndPageLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/image":
			writer.Header().Set("Content-Type", "image/png")
			writer.Header().Set("Content-Length", strconv.FormatInt(douyinImageBytes+1, 10))
			writer.WriteHeader(http.StatusOK)
		case "/page":
			writer.Header().Set("Content-Type", "text/html")
			writer.Header().Set("Content-Length", strconv.FormatInt(douyinPageBytes+1, 10))
			writer.WriteHeader(http.StatusOK)
		default:
			writer.Header().Set("Content-Type", "text/html")
			writer.Header().Set("Content-Length", strconv.FormatInt(douyinPageBytes+1, 10))
			writer.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()
	plugin := newDouyinTestPlugin(t, server, server.URL, t.TempDir())
	if _, err := plugin.douyinImageBytes(context.Background(), server.URL+"/image"); err == nil {
		t.Fatal("oversized image body was accepted")
	}
	if _, err := plugin.douyin.fetchMetadata(context.Background(), douyinRef{ID: "7388149561765760266"}); err == nil {
		t.Fatal("oversized page body was accepted")
	}
}

func mustDouyinURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func douyinTestMetaForMedia(images []string) douyinMeta {
	return douyinMeta{
		AwemeID: "7643104807914401929", MediaType: "note", Title: "测试图文",
		Author: "测试作者", ImageCount: len(images), Images: images,
		URL: canonicalDouyinURL("7643104807914401929", "note"),
	}
}

func TestDouyinGalleryForwardBuildAndConcurrencyLimit(t *testing.T) {
	var active, peak atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		current := active.Add(1)
		for {
			old := peak.Load()
			if current <= old || peak.CompareAndSwap(old, current) {
				break
			}
		}
		defer active.Add(-1)
		time.Sleep(8 * time.Millisecond)
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(testCardPNG(t))
	}))
	defer server.Close()
	plugin := newDouyinTestPlugin(t, server, server.URL, t.TempDir())
	urls := make([]string, 0, douyinGalleryMax)
	for index := 0; index < douyinGalleryMax; index++ {
		urls = append(urls, server.URL+"/image"+strconv.Itoa(index)+".png")
	}
	sender := newCaptureSender()
	job := douyinJob{
		sender: sender, outgoing: outgoingFor(testEvent(), 10001, nil),
		selfID: 10001, meta: douyinTestMetaForMedia(urls),
	}
	plugin.deliverDouyin(context.Background(), job)
	outgoing := sender.nextForward(t)
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "forward" {
		t.Fatalf("gallery outgoing = %#v", outgoing.Message)
	}
	content, ok := outgoing.Message[0].Data["content"].([]map[string]any)
	if !ok || len(content) != douyinGalleryMax+1 {
		t.Fatalf("forward nodes = %#v, want %d", outgoing.Message[0].Data["content"], douyinGalleryMax+1)
	}
	if peak.Load() > douyinGalleryWorkers {
		t.Fatalf("gallery peak concurrency = %d, want <= %d", peak.Load(), douyinGalleryWorkers)
	}
	if peak.Load() == 0 {
		t.Fatal("gallery image fetches did not run")
	}
}

func TestDouyinGalleryForwardFailureDoesNotPanic(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(testCardPNG(t))
	}))
	defer server.Close()
	plugin := newDouyinTestPlugin(t, server, server.URL, t.TempDir())
	sender := newCaptureSender()
	sender.forwardErr = errors.New("forward unavailable")
	job := douyinJob{
		sender: sender, outgoing: outgoingFor(testEvent(), 10001, nil),
		selfID: 10001, meta: douyinTestMetaForMedia([]string{server.URL + "/a.png", server.URL + "/b.png"}),
	}
	plugin.deliverDouyin(context.Background(), job)
	select {
	case outgoing := <-sender.forwardCh:
		t.Fatalf("forward unexpectedly sent: %#v", outgoing)
	default:
	}
}

func TestDouyinVideoDownloadSendAndCleanup(t *testing.T) {
	tempDir := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "video/mp4")
		_, _ = writer.Write(testMP4Header())
	}))
	defer server.Close()
	plugin := newDouyinTestPlugin(t, server, server.URL, tempDir)
	sender := newCaptureSender()
	meta := douyinMeta{
		AwemeID: "7388149561765760266", MediaType: "video", Title: "测试视频",
		VideoURL: server.URL + "/video.mp4", URL: canonicalDouyinURL("7388149561765760266", "video"),
	}
	job := douyinJob{sender: sender, outgoing: outgoingFor(testEvent(), 10001, nil), selfID: 10001, meta: meta}
	plugin.deliverDouyin(context.Background(), job)
	outgoing := sender.next(t)
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "video" {
		t.Fatalf("video outgoing = %#v", outgoing.Message)
	}
	if len(sender.videoOK) != 1 || !sender.videoOK[0] {
		t.Fatalf("video path was missing when protocol send ran: %v", sender.videoOK)
	}
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temporary Douyin video was not removed: %v", entries)
	}
}

func TestDouyinVideoLimitAndCleanup(t *testing.T) {
	tempDir := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "video/mp4")
		writer.Header().Set("Content-Length", strconv.FormatInt(douyinVideoBytes+1, 10))
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	plugin := newDouyinTestPlugin(t, server, server.URL, tempDir)
	sender := newCaptureSender()
	meta := douyinMeta{
		AwemeID: "7388149561765760266", MediaType: "video", Title: "超限视频",
		VideoURL: server.URL + "/too-large.mp4", URL: canonicalDouyinURL("7388149561765760266", "video"),
	}
	job := douyinJob{sender: sender, outgoing: outgoingFor(testEvent(), 10001, nil), selfID: 10001, meta: meta}
	plugin.deliverDouyin(context.Background(), job)
	outgoing := sender.next(t)
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "text" {
		t.Fatalf("over-limit notice = %#v", outgoing.Message)
	}
	if text, _ := outgoing.Message[0].Data["text"].(string); !strings.Contains(text, "50 MiB") {
		t.Fatalf("over-limit notice = %q", text)
	}
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("over-limit temp file leaked: %v", entries)
	}
}

func TestDouyinCardLiveRender(t *testing.T) {
	baseURL := strings.TrimSpace(os.Getenv("JOURNAL_RENDER_BASE_URL"))
	if baseURL == "" {
		t.Skip("set JOURNAL_RENDER_BASE_URL to render the Douyin card through go-render")
	}
	plugin := newDouyinTestPlugin(t, nil, "", t.TempDir())
	meta, err := buildDouyinMeta(douyinNoteItem(), douyinRef{ID: "7643104807914401929", MediaHint: "note"})
	if err != nil {
		t.Fatal(err)
	}
	data := buildDouyinCardData(meta)
	data.Cover = template.URL(liveCover(t))
	data.CoverHeight, data.IsPortrait = coverLayout(640, 360)
	data.HasCover = true
	data.ContentTop = douyinContentTop(data, true)
	if data.CoverHeight != 381 || data.IsPortrait {
		t.Fatalf("16:9 layout = %d/%v", data.CoverHeight, data.IsPortrait)
	}
	html, err := plugin.douyinTemplate.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	client, err := renderclient.NewClient(renderclient.Options{URL: baseURL, Timeout: 30 * time.Second, MaxRetries: 0})
	if err != nil {
		t.Fatal(err)
	}
	height := douyinCardHeight(data, true)
	request := renderclient.Request{
		HTML: html,
		Options: renderclient.RenderOptions{
			Width: 700, Height: height, DeviceScaleFactor: 1,
			WaitUntil: "load", WaitSelector: "#ready",
		},
	}
	for warmIndex := 0; warmIndex < 2; warmIndex++ {
		if _, err := client.Render(context.Background(), request); err != nil {
			t.Fatalf("Douyin warm render %d: %v", warmIndex, err)
		}
	}
	samples := make([]int, 0, 3)
	var image renderclient.Image
	for sampleIndex := 0; sampleIndex < 3; sampleIndex++ {
		start := time.Now()
		var renderErr error
		image, renderErr = client.Render(context.Background(), request)
		if renderErr != nil {
			t.Fatal(renderErr)
		}
		samples = append(samples, int(time.Since(start).Milliseconds()))
	}
	sort.Ints(samples)
	renderMS := samples[len(samples)/2]
	if image.Width != 700 || image.Height != height {
		t.Fatalf("Douyin render size = %dx%d, want 700x%d", image.Width, image.Height, height)
	}
	rawBytes, outBytes, format := writeLiveCard(t, "douyin-card", image.Data)
	if outBytes > pluginkit.MaxCardBytes {
		t.Fatalf("Douyin outbound card = %d bytes", outBytes)
	}
	if !raceInstrumented && renderMS >= 200 {
		t.Fatalf("Douyin render took %dms, want < 200ms", renderMS)
	}
	t.Logf("douyin card live render: samples_ms=%v median_ms=%d width=%d height=%d raw_bytes=%d outbound_bytes=%d format=%s",
		samples, renderMS, image.Width, image.Height, rawBytes, outBytes, format)
}

func douyinLiveCover(t *testing.T, width, height int) string {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			picture.SetRGBA(x, y, color.RGBA{
				R: uint8(44 + x*120/width),
				G: uint8(96 + y*80/height),
				B: uint8(150 + x*70/width),
				A: 255,
			})
		}
	}
	var source bytes.Buffer
	if err := png.Encode(&source, picture); err != nil {
		t.Fatal(err)
	}
	uri, err := pluginkit.ImageDataURI(source.Bytes(), width)
	if err != nil {
		t.Fatal(err)
	}
	return uri
}

func douyinPortraitCover(t *testing.T) string {
	t.Helper()
	const width, height = 720, 1280
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			var pixel color.RGBA
			switch {
			case x < 8 || x >= width-8 || y < 8 || y >= height-8:
				pixel = color.RGBA{R: 250, G: 252, B: 255, A: 255}
			case y < 90:
				pixel = color.RGBA{R: 255, G: 182, B: 72, A: 255}
			case y >= height-90:
				pixel = color.RGBA{R: 48, G: 190, B: 160, A: 255}
			default:
				pixel = color.RGBA{
					R: uint8(52 + x*120/width),
					G: uint8(86 + y*70/height),
					B: uint8(160 + x*60/width),
					A: 255,
				}
			}
			picture.SetRGBA(x, y, pixel)
		}
	}
	var source bytes.Buffer
	if err := png.Encode(&source, picture); err != nil {
		t.Fatal(err)
	}
	uri, err := pluginkit.ImageDataURI(source.Bytes(), width)
	if err != nil {
		t.Fatal(err)
	}
	return uri
}

func TestDouyinCardLiveRenderFourThree(t *testing.T) {
	baseURL := strings.TrimSpace(os.Getenv("JOURNAL_RENDER_BASE_URL"))
	if baseURL == "" {
		t.Skip("set JOURNAL_RENDER_BASE_URL to render the Douyin card through go-render")
	}
	plugin := newDouyinTestPlugin(t, nil, "", t.TempDir())
	meta, err := buildDouyinMeta(douyinNoteItem(), douyinRef{ID: "7643104807914401929", MediaHint: "note"})
	if err != nil {
		t.Fatal(err)
	}
	meta.MusicTitle = "这是一个非常非常长的抖音原声标题用于验证音乐胶囊不会贴边硬截断"
	data := buildDouyinCardData(meta)
	data.Cover = template.URL(douyinLiveCover(t, 800, 600))
	data.CoverHeight, data.IsPortrait = coverLayout(800, 600)
	data.HasCover = true
	data.ContentTop = douyinContentTop(data, true)
	if data.CoverHeight != douyinCoverMaxHeight || data.IsPortrait {
		t.Fatalf("4:3 layout = %d/%v", data.CoverHeight, data.IsPortrait)
	}
	html, err := plugin.douyinTemplate.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	client, err := renderclient.NewClient(renderclient.Options{URL: baseURL, Timeout: 30 * time.Second, MaxRetries: 0})
	if err != nil {
		t.Fatal(err)
	}
	height := douyinCardHeight(data, true)
	request := renderclient.Request{
		HTML: html,
		Options: renderclient.RenderOptions{
			Width: 700, Height: height, DeviceScaleFactor: 1,
			WaitUntil: "load", WaitSelector: "#ready",
		},
	}
	for warmIndex := 0; warmIndex < 2; warmIndex++ {
		if _, err := client.Render(context.Background(), request); err != nil {
			t.Fatalf("Douyin 4:3 warm render %d: %v", warmIndex, err)
		}
	}
	samples := make([]int, 0, 3)
	var image renderclient.Image
	for sampleIndex := 0; sampleIndex < 3; sampleIndex++ {
		start := time.Now()
		var renderErr error
		image, renderErr = client.Render(context.Background(), request)
		if renderErr != nil {
			t.Fatal(renderErr)
		}
		samples = append(samples, int(time.Since(start).Milliseconds()))
	}
	sort.Ints(samples)
	renderMS := samples[len(samples)/2]
	if image.Width != 700 || image.Height != height {
		t.Fatalf("Douyin 4:3 render size = %dx%d, want 700x%d", image.Width, image.Height, height)
	}
	rawBytes, outBytes, format := writeLiveCard(t, "douyin-card-4x3", image.Data)
	if outBytes > pluginkit.MaxCardBytes {
		t.Fatalf("Douyin 4:3 outbound card = %d bytes", outBytes)
	}
	if !raceInstrumented && renderMS >= 200 {
		t.Fatalf("Douyin 4:3 render took %dms, want < 200ms", renderMS)
	}
	t.Logf("douyin 4:3 live render: samples_ms=%v median_ms=%d width=%d height=%d raw_bytes=%d outbound_bytes=%d format=%s",
		samples, renderMS, image.Width, image.Height, rawBytes, outBytes, format)
}

func TestDouyinCardLiveRenderPortrait(t *testing.T) {
	baseURL := strings.TrimSpace(os.Getenv("JOURNAL_RENDER_BASE_URL"))
	if baseURL == "" {
		t.Skip("set JOURNAL_RENDER_BASE_URL to render the Douyin card through go-render")
	}
	plugin := newDouyinTestPlugin(t, nil, "", t.TempDir())
	meta, err := buildDouyinMeta(douyinNoteItem(), douyinRef{ID: "7643104807914401929", MediaHint: "note"})
	if err != nil {
		t.Fatal(err)
	}
	meta.MusicTitle = "竖版封面模糊背景与原图完整展示验收用超长原声标题"
	data := buildDouyinCardData(meta)
	data.Cover = template.URL(douyinPortraitCover(t))
	data.CoverHeight, data.IsPortrait = coverLayout(720, 1280)
	data.HasCover = true
	data.ContentTop = douyinContentTop(data, true)
	if data.CoverHeight != douyinCoverPortraitHeight || !data.IsPortrait {
		t.Fatalf("portrait layout = %d/%v", data.CoverHeight, data.IsPortrait)
	}
	html, err := plugin.douyinTemplate.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	client, err := renderclient.NewClient(renderclient.Options{URL: baseURL, Timeout: 30 * time.Second, MaxRetries: 0})
	if err != nil {
		t.Fatal(err)
	}
	height := douyinCardHeight(data, true)
	request := renderclient.Request{
		HTML: html,
		Options: renderclient.RenderOptions{
			Width: 700, Height: height, DeviceScaleFactor: 1,
			WaitUntil: "load", WaitSelector: "#ready",
		},
	}
	for warmIndex := 0; warmIndex < 2; warmIndex++ {
		if _, err := client.Render(context.Background(), request); err != nil {
			t.Fatalf("Douyin 9:16 warm render %d: %v", warmIndex, err)
		}
	}
	samples := make([]int, 0, 3)
	var image renderclient.Image
	for sampleIndex := 0; sampleIndex < 3; sampleIndex++ {
		start := time.Now()
		var renderErr error
		image, renderErr = client.Render(context.Background(), request)
		if renderErr != nil {
			t.Fatal(renderErr)
		}
		samples = append(samples, int(time.Since(start).Milliseconds()))
	}
	sort.Ints(samples)
	renderMS := samples[len(samples)/2]
	if image.Width != 700 || image.Height != height {
		t.Fatalf("Douyin 9:16 render size = %dx%d, want 700x%d", image.Width, image.Height, height)
	}
	rawBytes, outBytes, format := writeLiveCard(t, "douyin-card-9x16", image.Data)
	if outBytes > pluginkit.MaxCardBytes {
		t.Fatalf("Douyin 9:16 outbound card = %d bytes", outBytes)
	}
	if !raceInstrumented && renderMS >= 200 {
		t.Fatalf("Douyin 9:16 render took %dms, want < 200ms", renderMS)
	}
	t.Logf("douyin 9:16 live render: samples_ms=%v median_ms=%d width=%d height=%d raw_bytes=%d outbound_bytes=%d format=%s",
		samples, renderMS, image.Width, image.Height, rawBytes, outBytes, format)
}

func TestDouyinMetaNoCoverCardDimensions(t *testing.T) {
	meta := douyinMeta{MediaType: "note", Title: "只有文字的图文作品", ImageCount: 3}
	data := buildDouyinCardData(meta)
	if got, want := douyinCardHeight(data, false), 286; got != want {
		t.Fatalf("no-cover height = %d, want %d", got, want)
	}
	if data.HasCover {
		t.Fatal("empty metadata unexpectedly requested a cover")
	}
	if data.ContentTop != douyinPlainContentTop {
		t.Fatalf("no-cover content top = %d, want %d", data.ContentTop, douyinPlainContentTop)
	}

	wrapped := douyinMeta{
		MediaType: "video", Title: "长作者加长原声换行保护测试",
		Author:      "这是一个超级超级长的抖音创作者账号名称用于触发胶囊换行",
		MusicTitle:  "这是一首超级超级长的原声音乐名称用于占满第二胶囊上限",
		DurationSec: 85, PublishTime: "2026.11.26",
	}
	wrappedData := buildDouyinCardData(wrapped)
	if rows := douyinMetaRowCount(wrappedData); rows != 2 {
		t.Fatalf("wrapped meta rows = %d, want 2", rows)
	}
	wantHeight := 286 + int(douyinMetaLineHeight+douyinMetaRowGap)
	if got := douyinCardHeight(wrappedData, false); got != wantHeight {
		t.Fatalf("wrapped meta height = %d, want %d", got, wantHeight)
	}
}
