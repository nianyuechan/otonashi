package rconsole

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	renderclient "github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const xhsTestNoteID = "64f0c8a1000000001203d4e5"

func newXhsTestPlugin(t *testing.T, server *httptest.Server, fetcher XHSImageFetcher) *plugin {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	options := Options{
		APIBase: "http://127.0.0.1:1", XHHAPIBase: "http://127.0.0.1:1", NeteaseAPIBase: "http://127.0.0.1:1",
		TempDir: t.TempDir(), Logger: logger, Workers: 1, QueueSize: 8,
		XHSImageFetcher: fetcher,
	}
	if server != nil {
		options.HTTPClient = server.Client()
		options.XHSBase = server.URL
	}
	instance, ok := New(options).(*plugin)
	if !ok {
		t.Fatal("New did not return *plugin")
	}
	if instance.setupErr != nil {
		t.Fatalf("plugin setup: %v", instance.setupErr)
	}
	return instance
}

func xhsFixtureNote(noteType string) map[string]any {
	note := map[string]any{
		"noteId": xhsTestNoteID,
		"type":   noteType,
		"title":  "在泉州老巷子里收集的蓝色夏天",
		"desc":   "今天的风很轻。沿着西街慢慢走，记录三个喜欢的角落。#泉州[话题]# #手账[话题]# 还有一点点晚霞。",
		"user":   map[string]any{"nickname": "海风手账屋"},
		"imageList": []any{
			map[string]any{
				"urlDefault": "http://sns-webpic-qc.xhscdn.com/one.jpg",
				"infoList": []any{
					map[string]any{"imageScene": "WB_DFT", "url": "https://sns-webpic-qc.xhscdn.com/one_hd.jpg"},
				},
			},
			map[string]any{"urlDefault": "https://sns-webpic-qc.xhscdn.com/two.jpg"},
			map[string]any{"urlDefault": "https://sns-webpic-qc.xhscdn.com/two.jpg"},
			map[string]any{"urlDefault": "https://evil.example/forged.jpg"},
		},
		"time":      int64(1720000000000),
		"pageStyle": nil,
		"interactInfo": map[string]any{
			"likedCount": "1.2万", "collectedCount": "3456", "commentCount": 78, "sharedCount": "12",
		},
	}
	if noteType == "video" {
		note["video"] = map[string]any{
			"media": map[string]any{"stream": map[string]any{
				"h264": []any{map[string]any{"masterUrl": "http://sns-video-bd.xhscdn.com/stream/abc.mp4"}},
			}},
			"capa": map[string]any{"duration": 83},
		}
	}
	return note
}

func xhsPageHTML(note map[string]any) string {
	state := map[string]any{
		"note": map[string]any{
			"noteDetailMap": map[string]any{xhsTestNoteID: map[string]any{"note": note}},
		},
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		panic(err)
	}
	document := "<!doctype html><html><head><title>小红书</title></head><body><script>window.__INITIAL_STATE__=" +
		string(encoded) + "</script></body></html>"
	return strings.Replace(document, `"pageStyle":null`, `"pageStyle":undefined`, 1)
}

func newXhsPageServer(t *testing.T, note map[string]any, calls *atomic.Int64) *httptest.Server {
	t.Helper()
	page := xhsPageHTML(note)
	return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if calls != nil {
			calls.Add(1)
		}
		if !strings.HasPrefix(request.URL.Path, "/explore/") {
			http.NotFound(writer, request)
			return
		}
		if request.URL.Query().Get("xsec_token") != "xsec-token-1" {
			t.Errorf("page request lost xsec_token: %q", request.URL.RawQuery)
		}
		if request.URL.Query().Get("xsec_source") != "pc_share" {
			t.Errorf("page request lost xsec_source: %q", request.URL.RawQuery)
		}
		if request.Header.Get("Referer") != xhsReferer {
			t.Errorf("page request referer = %q", request.Header.Get("Referer"))
		}
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(writer, page)
	}))
}

func xhsTestRef() xhsRef {
	return xhsRef{
		ID: xhsTestNoteID, URL: canonicalXhsURL(xhsTestNoteID, "xsec-token-1", "pc_share"),
		XSecToken: "xsec-token-1", XSecSource: "pc_share",
	}
}

func TestXhsMetadataParsesImageNote(t *testing.T) {
	var calls atomic.Int64
	server := newXhsPageServer(t, xhsFixtureNote("normal"), &calls)
	defer server.Close()
	instance := newXhsTestPlugin(t, server, nil)
	store := newTestStore()
	instance.xhs.bindStore(store)

	meta, err := instance.xhs.metadata(context.Background(), 1001, xhsTestRef())
	if err != nil {
		t.Fatalf("metadata: %v", err)
	}
	if meta.NoteID != xhsTestNoteID || meta.NoteType != "normal" {
		t.Fatalf("note identity = %q/%q", meta.NoteID, meta.NoteType)
	}
	if meta.Title != "在泉州老巷子里收集的蓝色夏天" {
		t.Fatalf("title = %q", meta.Title)
	}
	if !strings.Contains(meta.Desc, "#泉州[话题]#") || !strings.Contains(meta.Desc, "#手账[话题]#") {
		t.Fatalf("desc lost topics: %q", meta.Desc)
	}
	if meta.Author != "海风手账屋" {
		t.Fatalf("author = %q", meta.Author)
	}
	wantDate := time.Unix(1720000000, 0).In(time.Local).Format("2006.01.02")
	if meta.PublishTime != wantDate {
		t.Fatalf("publish time = %q, want %q", meta.PublishTime, wantDate)
	}
	if meta.Cover != "https://sns-webpic-qc.xhscdn.com/one_hd.jpg" {
		t.Fatalf("cover = %q", meta.Cover)
	}
	if len(meta.Images) != 2 || meta.Images[0] != meta.Cover {
		t.Fatalf("images = %#v", meta.Images)
	}
	if meta.Images[1] != "https://sns-webpic-qc.xhscdn.com/two.jpg" {
		t.Fatalf("second image = %q", meta.Images[1])
	}
	if meta.Stats != (xhsStats{Likes: 12000, Favorites: 3456, Comments: 78, Shares: 12}) {
		t.Fatalf("stats = %#v", meta.Stats)
	}
	if got := xhsTypeLabel(meta); got != "图文 · 2张" {
		t.Fatalf("type label = %q", got)
	}
	if !strings.Contains(meta.URL, "xsec_token=xsec-token-1") || !strings.Contains(meta.URL, "xsec_source=pc_share") {
		t.Fatalf("url lost security params: %q", meta.URL)
	}
	if calls.Load() != 1 {
		t.Fatalf("page calls = %d, want 1", calls.Load())
	}
}

func TestXhsMetadataParsesVideoNote(t *testing.T) {
	server := newXhsPageServer(t, xhsFixtureNote("video"), nil)
	defer server.Close()
	instance := newXhsTestPlugin(t, server, nil)
	instance.xhs.bindStore(newTestStore())

	meta, err := instance.xhs.metadata(context.Background(), 1001, xhsTestRef())
	if err != nil {
		t.Fatalf("metadata: %v", err)
	}
	if meta.NoteType != "video" || meta.VideoDuration != 83 {
		t.Fatalf("video note = %q / %ds", meta.NoteType, meta.VideoDuration)
	}
	if meta.VideoURL != "https://sns-video-bd.xhscdn.com/stream/abc.mp4" {
		t.Fatalf("video url = %q", meta.VideoURL)
	}
	if got := xhsTypeLabel(meta); got != "视频 · 01:23" {
		t.Fatalf("type label = %q", got)
	}
}

func TestXhsMetadataCacheIsolatesAccounts(t *testing.T) {
	var calls atomic.Int64
	server := newXhsPageServer(t, xhsFixtureNote("normal"), &calls)
	defer server.Close()
	instance := newXhsTestPlugin(t, server, nil)
	store := newTestStore()
	instance.xhs.bindStore(store)

	if _, err := instance.xhs.metadata(context.Background(), 1001, xhsTestRef()); err != nil {
		t.Fatal(err)
	}
	if _, err := instance.xhs.metadata(context.Background(), 1001, xhsTestRef()); err != nil {
		t.Fatal(err)
	}
	if _, err := instance.xhs.metadata(context.Background(), 1002, xhsTestRef()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("page calls = %d, want one per account", calls.Load())
	}
	for _, key := range []string{
		"rconsole:xhs:meta:v1:1001:" + xhsTestNoteID,
		"rconsole:xhs:meta:v1:1002:" + xhsTestNoteID,
	} {
		if _, err := store.Get(context.Background(), key); err != nil {
			t.Fatalf("cache key %q missing: %v", key, err)
		}
	}
}

func TestXhsBlockedPageIsNotCached(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(writer, "<!doctype html><html><body>website-login/captcha</body></html>")
	}))
	defer server.Close()
	instance := newXhsTestPlugin(t, server, nil)
	store := newTestStore()
	instance.xhs.bindStore(store)

	_, err := instance.xhs.metadata(context.Background(), 1001, xhsTestRef())
	if !errors.Is(err, errXhsBlocked) {
		t.Fatalf("blocked error = %v", err)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	for key := range store.data {
		if strings.HasPrefix(key, "rconsole:xhs:meta:") {
			t.Fatalf("verification failure was cached under %q", key)
		}
	}
}

func TestXhsSummaryTruncationKeepsTopicTags(t *testing.T) {
	desc := strings.Repeat("#泉州[话题]# ", 40) + "收尾"
	got := truncateXhsText(desc, 24)
	if runes := []rune(got); len(runes) > 25 {
		t.Fatalf("truncated desc = %d runes: %q", len(runes), got)
	}
	completeTags := len(xhsTopicTokenPattern.FindAllString(got, -1))
	if strings.Count(got, "#") != completeTags*2 {
		t.Fatalf("topic tag was split: %q", got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("truncation marker missing: %q", got)
	}
	if title := xhsTitleFromDesc("第一句标题。后面是正文"); title != "第一句标题" {
		t.Fatalf("title fallback = %q", title)
	}
}

func TestXhsCardHeightFollowsTitleAuthorAndCover(t *testing.T) {
	meta := xhsMeta{
		Title: "蓝色夏天", Author: "海风", NoteType: "normal",
		Images: []string{"https://sns-webpic-qc.xhscdn.com/one.jpg"}, PublishTime: "2024.07.03",
	}
	base := xhsCardHeight(buildXhsCardData(meta), false)

	longTitle := meta
	longTitle.Title = "在泉州老巷子里收集的蓝色夏天并把它写进一本很长很长的手账里"
	if got := xhsCardHeight(buildXhsCardData(longTitle), false); got != base+33 {
		t.Fatalf("two-line title height = %d, want %d", got, base+33)
	}

	longAuthor := meta
	longAuthor.Author = "超级无敌长名字的小红书作者工作室今天也在认真记录生活并分享蓝色夏天"
	if rows := xhsMetaRowCount(buildXhsCardData(longAuthor)); rows != 2 {
		t.Fatalf("long author meta rows = %d, want 2", rows)
	}
	if got := xhsCardHeight(buildXhsCardData(longAuthor), false); got != base+36 {
		t.Fatalf("wrapped meta height = %d, want %d", got, base+36)
	}

	if got := xhsCardHeight(buildXhsCardData(meta), true); got != base+316 {
		t.Fatalf("cover height = %d, want %d", got, base+316)
	}
}

type xhsViewportRenderer struct {
	image  []byte
	width  atomic.Int64
	height atomic.Int64
}

func (r *xhsViewportRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	r.width.Store(int64(request.Options.Width))
	r.height.Store(int64(request.Options.Height))
	return sdk.RenderImage{Data: append([]byte(nil), r.image...), Width: 4, Height: 4}, nil
}

func (r *xhsViewportRenderer) RenderWithFallback(ctx context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	image, _ := r.Render(ctx, request)
	return sdk.RenderOutcome{Image: &image}
}

func TestXhsCardRenderUsesMeasuredViewport(t *testing.T) {
	server := newXhsPageServer(t, xhsFixtureNote("normal"), nil)
	defer server.Close()
	frame := testCardPNG(t)
	instance := newXhsTestPlugin(t, server, func(context.Context, string) ([]byte, error) {
		return frame, nil
	})
	renderer := &xhsViewportRenderer{image: frame}
	meta := xhsMeta{
		NoteID: xhsTestNoteID, NoteType: "normal", Title: "蓝色夏天", Author: "海风手账屋",
		Desc: "今天的风很轻。", PublishTime: "2024.07.03",
		Cover: "https://sns-webpic-qc.xhscdn.com/one.jpg", Images: []string{
			"https://sns-webpic-qc.xhscdn.com/one.jpg", "https://sns-webpic-qc.xhscdn.com/two.jpg",
		},
	}
	result := instance.renderXhsCard(context.Background(), newTestStore(), renderer, 1001, meta, "fallback")
	if !result.Image {
		t.Fatalf("renderXhsCard returned text: %v", result.Err)
	}
	if got := renderer.width.Load(); got != 700 {
		t.Fatalf("render width = %d, want 700", got)
	}
	if got, want := renderer.height.Load(), int64(xhsCardHeight(buildXhsCardData(meta), true)); got != want {
		t.Fatalf("render height = %d, want measured %d", got, want)
	}
}

func TestXhsRedirectValidation(t *testing.T) {
	good, err := url.Parse("https://www.xiaohongshu.com/explore/" + xhsTestNoteID)
	if err != nil {
		t.Fatal(err)
	}
	evil, err := url.Parse("https://evil.example/explore/" + xhsTestNoteID)
	if err != nil {
		t.Fatal(err)
	}
	for hops := 1; hops <= xhsRedirectLimit; hops++ {
		if err := xhsCheckRedirect(&http.Request{URL: good}, make([]*http.Request, hops)); err != nil {
			t.Fatalf("%d redirect hops rejected: %v", hops, err)
		}
	}
	if err := xhsCheckRedirect(&http.Request{URL: evil}, make([]*http.Request, 1)); err == nil {
		t.Fatal("redirect to evil.example was accepted")
	}
	if err := xhsCheckRedirect(&http.Request{URL: good}, make([]*http.Request, xhsRedirectLimit+1)); err == nil {
		t.Fatal("sixth redirect hop was accepted")
	}
}

type xhsRewriteTransport struct {
	target *url.URL
}

func (transport *xhsRewriteTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	clone := request.Clone(request.Context())
	clone.URL.Scheme = transport.target.Scheme
	clone.URL.Host = transport.target.Host
	clone.Host = transport.target.Host
	response, err := http.DefaultTransport.RoundTrip(clone)
	if response != nil {
		// Keep the public URL visible to resolveShort even though the wire
		// request was rewritten to the local test server.
		response.Request = request
	}
	return response, err
}

func TestXhsShortLinkResolvesAndRejectsEvilRedirect(t *testing.T) {
	page := xhsPageHTML(xhsFixtureNote("normal"))
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/a/short":
			http.Redirect(writer, request, "https://www.xiaohongshu.com/explore/"+xhsTestNoteID+"?xsec_token=xsec-token-1&xsec_source=pc_share", http.StatusFound)
		case "/a/evil":
			http.Redirect(writer, request, "https://evil.example/explore/"+xhsTestNoteID, http.StatusFound)
		default:
			_, _ = io.WriteString(writer, page)
		}
	}))
	defer server.Close()
	instance := newXhsTestPlugin(t, server, nil)
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	instance.xhs.http = &http.Client{
		Transport:     &xhsRewriteTransport{target: target},
		CheckRedirect: xhsCheckRedirect,
	}
	resolved, err := instance.xhs.resolveShort(context.Background(), xhsRef{URL: "https://xhslink.com/a/short"})
	if err != nil {
		t.Fatalf("short link resolve: %v", err)
	}
	if resolved.ID != xhsTestNoteID || resolved.XSecToken != "xsec-token-1" {
		t.Fatalf("resolved ref = %#v", resolved)
	}
	if _, err := instance.xhs.resolveShort(context.Background(), xhsRef{URL: "https://xhslink.com/a/evil"}); err == nil {
		t.Fatal("evil short-link redirect was accepted")
	}
}

func TestXhsGalleryNodesAndGracefulForwardFailure(t *testing.T) {
	frames := [][]byte{testCardPNG(t), testCardPNG(t)}
	nodes := buildXhsGalleryNodes("测试图集", frames, 10001, time.Unix(1795622173, 0))
	if len(nodes) != 3 {
		t.Fatalf("gallery nodes = %d, want 3", len(nodes))
	}
	if nodes[0].Content[0].Type != "text" || nodes[1].Content[0].Type != "image" {
		t.Fatalf("gallery node shapes = %#v", nodes)
	}
	if len(buildXhsGalleryNodes("empty", nil, 10001, time.Now())) != 0 {
		t.Fatal("empty gallery produced nodes")
	}

	instance := newXhsTestPlugin(t, nil, func(context.Context, string) ([]byte, error) {
		return testCardPNG(t), nil
	})
	plain := &plainSender{ch: make(chan sdk.Outgoing, 4)}
	instance.deliverXhsGallery(context.Background(), xhsGalleryJob{
		sender: plain, outgoing: sdk.Outgoing{GroupID: 20001, AccountID: 10001},
		title: "图集", urls: []string{"https://sns-webpic-qc.xhscdn.com/one.jpg"}, selfID: 10001, noteID: xhsTestNoteID,
	})
	select {
	case <-plain.ch:
		t.Fatal("plain sender unexpectedly received a message")
	default:
	}

	bad := newCaptureSender()
	bad.forwardErr = errors.New("adapter does not support forward")
	instance.deliverXhsGallery(context.Background(), xhsGalleryJob{
		sender: bad, outgoing: sdk.Outgoing{GroupID: 20001, AccountID: 10001},
		title: "图集", urls: []string{"https://sns-webpic-qc.xhscdn.com/one.jpg"}, selfID: 10001, noteID: xhsTestNoteID,
	})
	select {
	case <-bad.forwardCh:
		t.Fatal("failed forward was delivered")
	default:
	}
}

func TestXhsVideoDownloadLimitAndTempCleanup(t *testing.T) {
	if xhsVideoLimit != 50<<20 {
		t.Fatalf("video limit = %d, want 50 MiB", xhsVideoLimit)
	}
	directory := t.TempDir()
	payload := append(testMP4Header(), bytes.Repeat([]byte{0x11}, 2048)...)
	opener := func(context.Context, string) (io.ReadCloser, int64, error) {
		return io.NopCloser(bytes.NewReader(payload)), int64(len(payload)), nil
	}
	if _, _, err := downloadXhsVideoStream(context.Background(), opener, directory,
		"https://sns-video-bd.xhscdn.com/x.mp4", int64(len(payload))); err != nil {
		t.Fatalf("video within limit: %v", err)
	}
	if entries, err := os.ReadDir(directory); err != nil || len(entries) != 1 {
		t.Fatalf("temp video not written: %v (%d)", err, len(entries))
	}
	for _, entry := range mustReadDir(t, directory) {
		_ = os.Remove(entry)
	}

	if _, _, err := downloadXhsVideoStream(context.Background(), opener, directory,
		"https://sns-video-bd.xhscdn.com/x.mp4", int64(len(payload)-1)); err == nil {
		t.Fatal("video over limit was accepted")
	}
	if entries := mustReadDir(t, directory); len(entries) != 0 {
		t.Fatalf("over-limit temp video leaked: %#v", entries)
	}

	wideOpener := func(context.Context, string) (io.ReadCloser, int64, error) {
		return io.NopCloser(bytes.NewReader(payload[:64])), int64(len(payload)), nil
	}
	if _, _, err := downloadXhsVideoStream(context.Background(), wideOpener, directory,
		"https://sns-video-bd.xhscdn.com/x.mp4", int64(len(payload)-1)); err == nil {
		t.Fatal("content-length over limit was accepted")
	}
	if entries := mustReadDir(t, directory); len(entries) != 0 {
		t.Fatalf("content-length rejection leaked a temp file: %#v", entries)
	}
}

func mustReadDir(t *testing.T, directory string) []string {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, directory+string(os.PathSeparator)+entry.Name())
	}
	return names
}

func TestXhsVideoDeliveryRemovesTempFile(t *testing.T) {
	instance := newXhsTestPlugin(t, nil, nil)
	payload := append(testMP4Header(), bytes.Repeat([]byte{0x22}, 512)...)
	instance.options.XHSVideoOpener = func(context.Context, string) (io.ReadCloser, int64, error) {
		return io.NopCloser(bytes.NewReader(payload)), int64(len(payload)), nil
	}
	sender := newCaptureSender()
	job := xhsVideoJob{
		sender: sender, outgoing: sdk.Outgoing{GroupID: 20001, AccountID: 10001},
		meta: xhsMeta{
			NoteID: xhsTestNoteID, NoteType: "video",
			VideoURL: "https://sns-video-bd.xhscdn.com/x.mp4",
			URL:      canonicalXhsURL(xhsTestNoteID, "", ""),
		},
		maxBytes: 1 << 20,
	}
	instance.deliverXhsVideo(context.Background(), job)
	outgoing := sender.next(t)
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "video" {
		t.Fatalf("video outgoing = %#v", outgoing.Message)
	}
	file, _ := outgoing.Message[0].Data["file"].(string)
	if file == "" {
		t.Fatal("video segment has no file")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("video temp file was not removed after send: %v", err)
	}
}

func TestXhsCardTemplateOmitsHeroWithoutCover(t *testing.T) {
	instance := newXhsTestPlugin(t, nil, nil)
	data := buildXhsCardData(xhsMeta{
		NoteID: xhsTestNoteID, NoteType: "normal", Title: "无封面笔记", Author: "海风",
		Desc: "没有封面时不应该留下占位框。", PublishTime: "2024.07.03",
	})
	page, err := instance.xhsTemplate.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(page, `<figure class="xhs-hero"`) {
		t.Fatal("no-cover card still contains a hero placeholder")
	}
	for _, marker := range []string{"OTONASHI", "XIAOHONGSHU · RCONSOLE", "作者 · 海风", "2024.07.03 发布"} {
		if !strings.Contains(page, marker) {
			t.Fatalf("card missing %q", marker)
		}
	}
}

func TestXhsHandlerSendsCardThenGallery(t *testing.T) {
	server := newXhsPageServer(t, xhsFixtureNote("normal"), nil)
	defer server.Close()
	frame := testCardPNG(t)
	instance := newXhsTestPlugin(t, server, func(context.Context, string) ([]byte, error) {
		return frame, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := instance.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = instance.Stop(context.Background()) }()

	sender := newCaptureSender()
	eventContext := testContext(sender, &captureRenderer{image: sdk.RenderImage{Data: frame, Width: 4, Height: 4}},
		map[string]any{"send_video": false})
	eventContext.Event.Message = []sdk.Segment{sdk.Text("https://www.xiaohongshu.com/explore/" + xhsTestNoteID + "?xsec_token=xsec-token-1&xsec_source=pc_share")}
	result, err := instance.handleXiaohongshuMessage(context.Background(), eventContext)
	if err != nil || result != sdk.Stop {
		t.Fatalf("handleXiaohongshuMessage = %v, %v", result, err)
	}
	if _, err := eventContext.Store.Get(context.Background(), "rconsole:xhs:card:v1:10001:"+xhsTestNoteID); err != nil {
		t.Fatalf("XHS card cache key missing: %v", err)
	}
	card := sender.next(t)
	if len(card.Message) != 1 || card.Message[0].Type != "image" {
		t.Fatalf("main card = %#v", card.Message)
	}
	forward := sender.nextForward(t)
	if len(forward.Message) != 1 || forward.Message[0].Type != "forward" {
		t.Fatalf("forward outgoing = %#v", forward.Message)
	}
	content, _ := forward.Message[0].Data["content"].([]map[string]any)
	if len(content) != 3 {
		t.Fatalf("forward nodes = %d, want intro + 2 valid images", len(content))
	}
}

func TestXhsCardLiveRender(t *testing.T) {
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("OTONASHI_GO_RENDER_URL")), "/")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:18080"
	}
	probe := &http.Client{Timeout: 3 * time.Second}
	probeResponse, err := probe.Get(baseURL + "/readyz")
	if err != nil {
		t.Skipf("go-render is not available at %s: %v", baseURL, err)
	}
	probeResponse.Body.Close()
	if probeResponse.StatusCode != http.StatusOK {
		t.Skipf("go-render readiness = %d", probeResponse.StatusCode)
	}
	instance := newXhsTestPlugin(t, nil, nil)
	data := buildXhsCardData(xhsMeta{
		NoteID: xhsTestNoteID, NoteType: "normal",
		Title:       "在泉州老巷子里收集的蓝色夏天并把它写进一本很长很长的手账里",
		Author:      "超级无敌长名字的小红书作者工作室今天也在认真记录生活并分享蓝色夏天和海边晚风",
		Desc:        "今天的风很轻。沿着西街慢慢走，记录三个喜欢的角落。#泉州[话题]# #手账[话题]# 还有一点点晚霞，以及街角咖啡店的蓝色招牌。",
		PublishTime: "2024.07.03",
		Stats:       xhsStats{Likes: 128_000, Favorites: 9_870, Comments: 1_260, Shares: 88},
	})
	data.Cover = template.URL(liveCover(t))
	height := xhsCardHeight(data, true)
	if rows := xhsMetaRowCount(data); rows != 2 {
		t.Fatalf("live fixture meta rows = %d, want 2", rows)
	}
	page, err := instance.xhsTemplate.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	client, err := renderclient.NewClient(renderclient.Options{URL: baseURL, Timeout: 30 * time.Second, MaxRetries: 0})
	if err != nil {
		t.Fatal(err)
	}
	request := renderclient.Request{
		HTML: page,
		Options: renderclient.RenderOptions{
			Width: 700, Height: height, DeviceScaleFactor: 1,
			WaitUntil: "dom_content_loaded", WaitSelector: "#ready",
		},
	}
	for warmIndex := 0; warmIndex < 2; warmIndex++ {
		if _, err := client.Render(context.Background(), request); err != nil {
			t.Fatalf("warm render %d: %v", warmIndex, err)
		}
	}
	var picture renderclient.Image
	timings := make([]int64, 0, 5)
	for attempt := 0; attempt < 5; attempt++ {
		start := time.Now()
		rendered, renderErr := client.Render(context.Background(), request)
		if renderErr != nil {
			t.Fatalf("timed render %d: %v", attempt, renderErr)
		}
		picture = rendered
		timings = append(timings, time.Since(start).Milliseconds())
	}
	sort.Slice(timings, func(i, j int) bool { return timings[i] < timings[j] })
	renderMS := timings[len(timings)/2]
	if picture.Width != 700 || picture.Height != height {
		t.Fatalf("render size = %dx%d, want 700x%d", picture.Width, picture.Height, height)
	}
	if !raceInstrumented && renderMS >= 200 {
		t.Fatalf("render took %dms, want < 200ms", renderMS)
	}
	rawBytes, outBytes, format := writeLiveCard(t, "rconsole-xiaohongshu", picture.Data)
	if outBytes >= 256<<10 {
		t.Fatalf("outbound card = %d bytes", outBytes)
	}
	t.Logf("xiaohongshu live render: samples_ms=%v render_ms=%d width=%d height=%d raw_bytes=%d outbound_bytes=%d format=%s",
		timings, renderMS, picture.Width, picture.Height, rawBytes, outBytes, format)
}
