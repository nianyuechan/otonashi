package rconsole

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func newXhhTestPlugin(t *testing.T, server *httptest.Server, fetcher XHHImageFetcher) *plugin {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	instance := New(Options{
		HTTPClient: server.Client(), APIBase: server.URL, XHHAPIBase: server.URL,
		XHHImageFetcher: fetcher, Logger: logger, Workers: 1, QueueSize: 8,
	})
	plugin, ok := instance.(*plugin)
	if !ok {
		t.Fatalf("New returned %T", instance)
	}
	return plugin
}

func xhhFixtureLink() map[string]any {
	textSegments, _ := json.Marshal([]map[string]any{
		{"type": "html", "text": `<p>正文&nbsp;第一段&nbsp;&amp;&nbsp;第二段</p><p>&quot;引号&quot; &#34;双引号&#34;</p><img data-original="https://imgheybox1.max-c.com/a.jpg">`},
		{"type": "img", "url": "https://imgheybox.max-c.com/b.jpg"},
		{"type": "img", "url": "https://evil.example/c.jpg"},
	})
	return map[string]any{
		"linkid":      197821301,
		"title":       "测试帖子标题",
		"description": "描述兜底",
		"text":        string(textSegments),
		"imgs": []any{
			"https://imgheybox1.max-c.com/a.jpg",
			"https://imgheybox1.max-c.com/a.jpg",
			"https://imgheybox.max-c.com/b.jpg",
			"https://evil.example/c.jpg",
		},
		"thumb":          "https://imgheybox1.max-c.com/cover.jpg",
		"up":             95,
		"link_award_num": 98,
		"award_num":      0,
		"comment_num":    34,
		"favour_count":   560,
		"create_at":      1795622173,
		"user":           map[string]any{"username": "测试盒友"},
		"topics":         []any{map[string]any{"name": "测试专区"}},
		"hashtags":       []any{map[string]any{"name": "测试话题"}},
		"content_tags": []any{
			map[string]any{"text": "测试标签"},
		},
	}
}

func newXhhAPIServer(t *testing.T, status int, link map[string]any) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/bbs/app/link/tree" {
			http.NotFound(writer, request)
			return
		}
		calls.Add(1)
		if request.URL.Query().Get("hkey") == "" || request.URL.Query().Get("nonce") == "" {
			http.Error(writer, "missing signature", http.StatusBadRequest)
			return
		}
		if !strings.Contains(request.URL.RawQuery, "h_src&link_id=") {
			http.Error(writer, "missing h_src marker", http.StatusBadRequest)
			return
		}
		if status != http.StatusOK {
			http.Error(writer, "upstream unavailable", status)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"status": "ok",
			"result": map[string]any{"link": link},
		})
	}))
	return server, &calls
}

func TestXHHMetadataLikesCompatibilityPriority(t *testing.T) {
	cases := []struct {
		name string
		link map[string]any
		want int64
	}{
		{name: "link_award_num", link: map[string]any{"link_award_num": 98, "award_num": 77, "like_num": 66, "up": 95}, want: 98},
		{name: "award_num", link: map[string]any{"award_num": "77", "like_num": 66, "up": 95}, want: 77},
		{name: "like_num", link: map[string]any{"like_num": 66, "up_num": 55, "up": 95}, want: 66},
		{name: "up_num", link: map[string]any{"up_num": 55, "up": 95}, want: 55},
		{name: "zero falls through", link: map[string]any{"link_award_num": 0, "award_num": 0, "up": 95}, want: 95},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			link := xhhFixtureLink()
			for _, key := range []string{"link_award_num", "award_num", "like_num", "up_num", "up", "like_count", "likes"} {
				delete(link, key)
			}
			for key, value := range test.link {
				link[key] = value
			}
			meta := buildXhhMeta(xhhRef{ID: "stats", URL: canonicalXhhURL("stats")}, link)
			if meta.Stats.Likes != test.want {
				t.Fatalf("likes = %d, want %d", meta.Stats.Likes, test.want)
			}
		})
	}
}

func TestXHHMetadataParsesFieldsCleansTextAndIsolatesAccounts(t *testing.T) {
	server, calls := newXhhAPIServer(t, http.StatusOK, xhhFixtureLink())
	defer server.Close()
	instance := newXhhTestPlugin(t, server, nil)
	store := newTestStore()
	instance.xhh.bindStore(store)
	ref := xhhRef{ID: "197821301", URL: canonicalXhhURL("197821301")}

	meta, err := instance.xhh.metadata(context.Background(), 10001, ref)
	if err != nil {
		t.Fatal(err)
	}
	if meta.LinkID != ref.ID || meta.Title != "测试帖子标题" || meta.Author != "测试盒友" {
		t.Fatalf("meta identity = %#v", meta)
	}
	if meta.Topic != "测试专区" || meta.GameName != "测试标签" {
		t.Fatalf("topic/game = %q/%q", meta.Topic, meta.GameName)
	}
	wantSummary := `正文 第一段 & 第二段 "引号" "双引号"`
	if meta.Summary != wantSummary {
		t.Fatalf("summary = %q, want %q", meta.Summary, wantSummary)
	}
	wantImages := []string{"https://imgheybox1.max-c.com/a.jpg", "https://imgheybox.max-c.com/b.jpg"}
	if len(meta.Images) != 2 || meta.Images[0] != wantImages[0] || meta.Images[1] != wantImages[1] {
		t.Fatalf("images = %#v, want %#v", meta.Images, wantImages)
	}
	if meta.Cover != "https://imgheybox1.max-c.com/cover.jpg" {
		t.Fatalf("cover = %q", meta.Cover)
	}
	if meta.Stats.Likes != 98 || meta.Stats.Comments != 34 || meta.Stats.Favorites != 560 {
		t.Fatalf("stats = %#v", meta.Stats)
	}
	wantDate := time.Unix(1795622173, 0).In(time.Local).Format("2006.01.02")
	if meta.PublishTime != wantDate {
		t.Fatalf("publish = %q, want %q", meta.PublishTime, wantDate)
	}
	if _, err := store.Get(context.Background(), "rconsole:xhh:meta:v2:10001:197821301"); err != nil {
		t.Fatalf("metadata cache key missing: %v", err)
	}
	if _, err := instance.xhh.metadata(context.Background(), 10001, ref); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("same account calls = %d, want 1", calls.Load())
	}
	if _, err := instance.xhh.metadata(context.Background(), 20002, ref); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("second account calls = %d, want 2", calls.Load())
	}
}

func TestXHHMetadataFailureIsNotCached(t *testing.T) {
	server, _ := newXhhAPIServer(t, http.StatusTooManyRequests, nil)
	defer server.Close()
	instance := newXhhTestPlugin(t, server, nil)
	store := newTestStore()
	instance.xhh.bindStore(store)
	ref := xhhRef{ID: "197821301", URL: canonicalXhhURL("197821301")}
	if _, err := instance.xhh.metadata(context.Background(), 10001, ref); err == nil {
		t.Fatal("metadata accepted a 429 response")
	}
	if _, err := store.Get(context.Background(), "rconsole:xhh:meta:v2:10001:197821301"); !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("failure was cached: %v", err)
	}
}

func TestXHHAPIBodyLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"status":"ok","result":{"link":{}}}`))
		_, _ = writer.Write(bytes.Repeat([]byte{' '}, xhhAPIResponseLimit+1))
	}))
	defer server.Close()
	instance := newXhhTestPlugin(t, server, nil)
	store := newTestStore()
	instance.xhh.bindStore(store)
	ref := xhhRef{ID: "197821301", URL: canonicalXhhURL("197821301")}
	if _, err := instance.xhh.metadata(context.Background(), 10001, ref); err == nil {
		t.Fatal("API response over 2 MiB accepted")
	}
	if _, err := store.Get(context.Background(), "rconsole:xhh:meta:v2:10001:197821301"); !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("oversized response was cached: %v", err)
	}
}

func TestXHHImageBodyLimitAndHostGate(t *testing.T) {
	transport := &xhhImageTransport{body: bytes.Repeat([]byte{0x41}, xhhImageLimit+1), calls: 0}
	httpClient := &http.Client{Transport: transport}
	instance := New(Options{HTTPClient: httpClient, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}).(*plugin)
	if _, err := instance.xhhImage(context.Background(), "https://imgheybox1.max-c.com/big.jpg"); err == nil {
		t.Fatal("image body over 5 MiB accepted")
	}
	if transport.calls != 1 {
		t.Fatalf("official image request count = %d", transport.calls)
	}
	if _, err := instance.xhhImage(context.Background(), "https://evil.example/big.jpg"); err == nil {
		t.Fatal("non-whitelisted image host accepted")
	}
	if transport.calls != 1 {
		t.Fatalf("non-whitelisted host reached the network: calls = %d", transport.calls)
	}
}

type xhhImageTransport struct {
	mu    sync.Mutex
	body  []byte
	calls int
}

func (t *xhhImageTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	t.mu.Lock()
	t.calls++
	t.mu.Unlock()
	return &http.Response{
		StatusCode: http.StatusOK, Status: "200 OK", Header: make(http.Header),
		Body: io.NopCloser(bytes.NewReader(t.body)), Request: request,
	}, nil
}

func TestXHHCardTextOnlyHTMLHasNoCoverContainer(t *testing.T) {
	instance := New(Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}).(*plugin)
	data := buildXhhCardData(xhhMeta{
		Title: "纯文字帖子", Author: "作者", Topic: "话题", PublishTime: "2026.11.26",
		Summary: "一段正文", URL: "https://www.xiaoheihe.cn/app/bbs/link/abc", LinkID: "abc",
	})
	renderer := &recordingRenderer{image: testCardPNG(t)}
	card, err := instance.xhhCardRenderer(renderer, xhhCardHeight(data, false))
	if err != nil {
		t.Fatal(err)
	}
	result := card.Render(context.Background(), data, "fallback")
	if !result.Image {
		t.Fatalf("text card render = %#v", result)
	}
	html := renderer.html()
	if strings.Contains(html, `<div class="cover-wrap">`) || strings.Contains(html, `<figure class="xhh-hero">`) {
		t.Fatal("text-only card left a cover placeholder")
	}
	if strings.Contains(html, `<img`) || strings.Contains(html, `class="ambient-cover"`) || strings.Contains(html, `has-ambient"`) {
		t.Fatal("text-only card rendered an ambient cover backdrop")
	}
	for _, want := range []string{
		`id="ready"`, `class="oto-card xhh-card"`, `class="oto-glass-wash"`, `class="oto-motif"`,
		`class="xhh-title"`, `class="Text"`, `class="author-pill"`, `class="card-footer"`,
		"XIAOHEIHE · POST", "OTONASHI · 音无",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("text card lost required structure %q: %s", want, html)
		}
	}
	for _, unwanted := range []string{"by Rukawa", "HEYBOX · RCONSOLE", "（暂无正文摘要）"} {
		if strings.Contains(html, unwanted) {
			t.Fatalf("text card contains forbidden marker %q", unwanted)
		}
	}
}

func TestXHHCardTemplateAmbientCoverBackdrop(t *testing.T) {
	instance := New(Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}).(*plugin)
	noCover := buildXhhCardData(xhhMeta{Title: "无封面帖子", Author: "作者", LinkID: "ambient-none"})
	noCoverHTML, err := instance.xhhTemplate.Render(noCover)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(noCoverHTML, `<img`) || strings.Contains(noCoverHTML, `class="ambient-cover"`) || strings.Contains(noCoverHTML, `has-ambient"`) {
		t.Fatal("no-cover xhh card rendered an ambient cover backdrop")
	}
	if !strings.Contains(noCoverHTML, `class="oto-card xhh-card"`) {
		t.Fatal("no-cover xhh card lost the default glass article")
	}
	covered := buildXhhCardData(xhhMeta{
		Title: "有封面帖子", Author: "作者", LinkID: "ambient-cover", Cover: liveCover(t),
	})
	coveredHTML, err := instance.xhhTemplate.Render(covered)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`class="oto-card xhh-card xhh-card--cover has-ambient"`,
		`class="ambient-cover"`, `src="data:image/`,
	} {
		if !strings.Contains(coveredHTML, want) {
			t.Fatalf("covered xhh card missing %q", want)
		}
	}
}

func TestXHHCardLiveRenderCoverAndText(t *testing.T) {
	renderer := newLiveGoRenderRenderer(t)
	instance := New(Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}).(*plugin)
	cover := testXhhCoverDataURI(t)
	base := xhhMeta{
		Title:  "小黑盒帖子：一封写给凌晨四点的信，关于游戏、朋友和一点点不甘心",
		Author: "测试盒友", Topic: "游戏专区", PublishTime: "2026.11.26",
		Summary: "这是一段用于真实渲染验收的正文摘要。它需要足够长，才能验证摘要区的行高、换行与省略号处理是否正确，同时不遮挡底部统计和页脚。",
		URL:     "https://www.xiaoheihe.cn/app/bbs/link/197821301", LinkID: "197821301",
		Stats: xhhStats{Likes: 12000, Comments: 345, Favorites: 6789},
	}
	cases := []struct {
		name  string
		cover string
	}{
		{name: "cover"},
		{name: "text"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			meta := base
			if test.name == "cover" {
				meta.Cover = cover
			}
			data := buildXhhCardData(meta)
			card, err := instance.xhhCardRenderer(renderer, xhhCardHeight(data, test.name == "cover"))
			if err != nil {
				t.Fatal(err)
			}
			// Warm the render service and this template twice; the measured samples
			// below are steady-state single renders, matching the 200 ms budget.
			for warmIndex := 0; warmIndex < 2; warmIndex++ {
				if warm := card.Render(context.Background(), data, "fallback"); !warm.Image {
					t.Fatalf("warm render returned text: %#v", warm)
				}
			}
			samples := make([]time.Duration, 0, 3)
			var result pluginkit.CardResult
			for sampleIndex := 0; sampleIndex < 3; sampleIndex++ {
				start := time.Now()
				result = card.Render(context.Background(), data, "fallback")
				samples = append(samples, time.Since(start))
			}
			sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
			elapsed := samples[len(samples)/2]
			if !result.Image {
				t.Fatalf("live render returned text: %#v", result)
			}
			bytesOut, format, err := pluginkit.DecodeCardBytes(result.Segment)
			if err != nil {
				t.Fatal(err)
			}
			if len(bytesOut) >= 256<<10 {
				t.Fatalf("outbound card = %d bytes, want < 256 KiB", len(bytesOut))
			}
			if !raceInstrumented && elapsed >= 200*time.Millisecond {
				t.Fatalf("live render = %s, want < 200ms", elapsed)
			}
			config, _, err := image.DecodeConfig(bytes.NewReader(bytesOut))
			if err != nil {
				t.Fatal(err)
			}
			if config.Width != 760 {
				t.Fatalf("card width = %d, want 760", config.Width)
			}
			directory := filepath.Join(os.TempDir(), "otonashi-card-render-check")
			if err := os.MkdirAll(directory, 0o755); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(directory, "xhh-"+test.name+".jpg")
			if err := os.WriteFile(path, bytesOut, 0o644); err != nil {
				t.Fatal(err)
			}
			t.Logf("xhh %s card: %dx%d, format=%s, outbound=%d bytes (%.1f KiB), render=%s, file=%s",
				test.name, config.Width, config.Height, format, len(bytesOut), float64(len(bytesOut))/1024, elapsed, path)
		})
	}
}

func testXhhCoverDataURI(t *testing.T) string {
	t.Helper()
	width, height := 700, 260
	picture := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			ratio := float64(x) / float64(width)
			picture.SetNRGBA(x, y, color.NRGBA{
				R: uint8(120 + 100*ratio),
				G: uint8(180 + 40*ratio),
				B: uint8(235 - 30*ratio),
				A: 255,
			})
		}
	}
	// A couple of soft clouds keep the render visually distinguishable from a
	// flat CSS background while staying deterministic in tests.
	draw.Draw(picture, image.Rect(120, 60, 330, 145), &image.Uniform{C: color.NRGBA{R: 245, G: 250, B: 255, A: 180}}, image.Point{}, draw.Over)
	draw.Draw(picture, image.Rect(390, 120, 610, 195), &image.Uniform{C: color.NRGBA{R: 255, G: 235, B: 245, A: 145}}, image.Point{}, draw.Over)
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, picture, &jpeg.Options{Quality: 86}); err != nil {
		t.Fatal(err)
	}
	uri, err := pluginkit.ImageDataURI(buffer.Bytes(), 700)
	if err != nil {
		t.Fatal(err)
	}
	return uri
}

func TestXHHGalleryNodesAndGracefulForwardFailure(t *testing.T) {
	frames := [][]byte{testCardPNG(t), testCardPNG(t)}
	nodes := buildXhhGalleryNodes("测试图集", frames, 10001, time.Unix(1795622173, 0))
	if len(nodes) != 3 {
		t.Fatalf("gallery nodes = %d, want 3", len(nodes))
	}
	if nodes[0].Content[0].Type != "text" || nodes[1].Content[0].Type != "image" {
		t.Fatalf("gallery node shapes = %#v", nodes)
	}
	if len(buildXhhGalleryNodes("empty", nil, 10001, time.Now())) != 0 {
		t.Fatal("empty gallery produced nodes")
	}

	instance := New(Options{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		XHHImageFetcher: func(context.Context, string) ([]byte, error) {
			return testCardPNG(t), nil
		},
	}).(*plugin)
	plain := &plainSender{ch: make(chan sdk.Outgoing, 4)}
	instance.deliverGallery(context.Background(), galleryJob{
		sender: plain, outgoing: sdk.Outgoing{GroupID: 20001, AccountID: 10001},
		title: "图集", urls: []string{"https://imgheybox1.max-c.com/a.jpg"}, selfID: 10001, linkID: "abc",
	})
	select {
	case <-plain.ch:
		t.Fatal("plain sender unexpectedly received a message")
	default:
	}

	bad := newCaptureSender()
	bad.forwardErr = errors.New("adapter does not support forward")
	instance.deliverGallery(context.Background(), galleryJob{
		sender: bad, outgoing: sdk.Outgoing{GroupID: 20001, AccountID: 10001},
		title: "图集", urls: []string{"https://imgheybox1.max-c.com/a.jpg"}, selfID: 10001, linkID: "abc",
	})
	select {
	case <-bad.forwardCh:
		t.Fatal("failed forward was delivered")
	default:
	}
}

func TestXHHHandlerSendsCardThenGallery(t *testing.T) {
	link := xhhFixtureLink()
	link["text"] = ""
	link["imgs"] = []any{
		"https://imgheybox1.max-c.com/one.jpg",
		"https://imgheybox1.max-c.com/two.jpg",
		"https://imgheybox1.max-c.com/fail.jpg",
	}
	server, _ := newXhhAPIServer(t, http.StatusOK, link)
	defer server.Close()
	frame := testCardPNG(t)
	instance := newXhhTestPlugin(t, server, func(_ context.Context, rawURL string) ([]byte, error) {
		if strings.Contains(rawURL, "fail") {
			return nil, errors.New("image unavailable")
		}
		return append([]byte(nil), frame...), nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := instance.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = instance.Stop(context.Background()) }()

	sender := newCaptureSender()
	store := newTestStore()
	eventContext := testContext(sender, &captureRenderer{image: sdk.RenderImage{Data: testCardPNG(t), Width: 4, Height: 4}},
		map[string]any{"send_video": false})
	eventContext.Event.Message = []sdk.Segment{sdk.Text("https://www.xiaoheihe.cn/bbs/link/197821301")}
	eventContext.Store = store
	result, err := instance.handleXiaoheiheMessage(context.Background(), eventContext)
	if err != nil || result != sdk.Stop {
		t.Fatalf("handleXiaoheiheMessage = %v, %v", result, err)
	}
	if _, err := store.Get(context.Background(), "rconsole:xhh:card:v8:10001:197821301"); err != nil {
		t.Fatalf("v8 card cache key missing: %v", err)
	}
	if _, err := store.Get(context.Background(), "rconsole:xhh:card:v7:10001:197821301"); err == nil {
		t.Fatal("xhh card cache still wrote old v7 key")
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

func TestAcceptJSONCardRoutesXiaoheiheWithoutBilibili(t *testing.T) {
	link := xhhFixtureLink()
	server, _ := newXhhAPIServer(t, http.StatusOK, link)
	defer server.Close()
	instance := newXhhTestPlugin(t, server, func(context.Context, string) ([]byte, error) {
		return testCardPNG(t), nil
	})
	sender := newCaptureSender()
	renderer := &captureRenderer{image: sdk.RenderImage{Data: testCardPNG(t), Width: 4, Height: 4}}
	eventContext := testContext(sender, renderer, map[string]any{"send_video": false})
	payload := `{"app":"com.tencent.structmsg","meta":{"news":{"jumpUrl":"https:\/\/www.xiaoheihe.cn\/bbs\/link\/197821301"}}}`
	eventContext.Event.Message = []sdk.Segment{jsonCardSegment(payload)}
	decision, err := instance.acceptJSONCard(context.Background(), eventContext)
	if err != nil || decision != sdk.AcceptReturn {
		t.Fatalf("acceptJSONCard = %v, %v", decision, err)
	}
	card := sender.next(t)
	if len(card.Message) != 1 || card.Message[0].Type != "image" {
		t.Fatalf("Heybox JSON card reply = %#v", card.Message)
	}
	if renderer.calls.Load() == 0 {
		t.Fatal("Heybox JSON card was not rendered")
	}
}

type plainSender struct {
	ch chan sdk.Outgoing
}

func (s *plainSender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.ch <- outgoing
	return sdk.SendResult{MessageID: 1}, nil
}

func (s *plainSender) DeleteMessage(context.Context, int64) error { return nil }

type liveGoRenderRenderer struct {
	base   string
	client *http.Client
}

func newLiveGoRenderRenderer(t *testing.T) *liveGoRenderRenderer {
	t.Helper()
	base := strings.TrimRight(os.Getenv("OTONASHI_GO_RENDER_URL"), "/")
	if base == "" {
		base = "http://127.0.0.1:18080"
	}
	client := &http.Client{Timeout: 15 * time.Second}
	request, _ := http.NewRequest(http.MethodGet, base+"/readyz", nil)
	response, err := client.Do(request)
	if err != nil {
		t.Skipf("go-render is not available at %s: %v", base, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Skipf("go-render readiness = %d", response.StatusCode)
	}
	return &liveGoRenderRenderer{base: base, client: client}
}

func (r *liveGoRenderRenderer) Render(ctx context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	options := map[string]any{"width": request.Options.Width, "height": request.Options.Height}
	if request.Options.WaitUntil != "" {
		options["wait_until"] = request.Options.WaitUntil
	}
	if request.Options.WaitSelector != "" {
		options["wait_selector"] = request.Options.WaitSelector
	}
	if request.Options.DeviceScaleFactor > 0 {
		options["device_scale_factor"] = request.Options.DeviceScaleFactor
	}
	if request.Options.OmitBackground {
		options["omit_background"] = true
	}
	if request.Options.Timeout > 0 {
		options["timeout_ms"] = request.Options.Timeout.Milliseconds()
	}
	payload, _ := json.Marshal(map[string]any{"html": request.HTML, "options": options})
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, r.base+"/v1/render", bytes.NewReader(payload))
	if err != nil {
		return sdk.RenderImage{}, err
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	response, err := r.client.Do(httpRequest)
	if err != nil {
		return sdk.RenderImage{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return sdk.RenderImage{}, errors.New("go-render returned non-200")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 16<<20))
	if err != nil {
		return sdk.RenderImage{}, err
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return sdk.RenderImage{}, err
	}
	return sdk.RenderImage{Data: data, Width: config.Width, Height: config.Height}, nil
}

func (r *liveGoRenderRenderer) RenderWithFallback(ctx context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	image, err := r.Render(ctx, request)
	if err != nil {
		return sdk.RenderOutcome{Text: "图片暂时不可用", Err: err}
	}
	return sdk.RenderOutcome{Image: &image}
}
