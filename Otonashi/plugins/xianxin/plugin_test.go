package xianxin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// --- test doubles -----------------------------------------------------------

type apiRequest struct {
	Path     string
	RawQuery string
	Header   http.Header
	Query    url.Values
}

type requestLog struct {
	mu    sync.Mutex
	items []apiRequest
}

func (l *requestLog) add(r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.items = append(l.items, apiRequest{
		Path: r.URL.Path, RawQuery: r.URL.RawQuery, Header: r.Header.Clone(), Query: r.URL.Query(),
	})
}

func (l *requestLog) snapshot() []apiRequest {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]apiRequest(nil), l.items...)
}

type captureSender struct {
	mu       sync.Mutex
	messages []sdk.Outgoing
	response bool
}

func (s *captureSender) SendMessage(_ context.Context, out sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, out)
	return sdk.SendResult{MessageID: int64(len(s.messages))}, nil
}

func (s *captureSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *captureSender) sent() []sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdk.Outgoing(nil), s.messages...)
}

type forwardCaptureSender struct {
	*captureSender
	fMu      sync.Mutex
	forwards []sdk.Outgoing
}

func newForwardCaptureSender() *forwardCaptureSender {
	return &forwardCaptureSender{captureSender: &captureSender{}}
}

func (s *forwardCaptureSender) SendForwardMessage(_ context.Context, out sdk.Outgoing) (sdk.SendResult, error) {
	s.fMu.Lock()
	defer s.fMu.Unlock()
	s.forwards = append(s.forwards, out)
	return sdk.SendResult{MessageID: int64(len(s.forwards))}, nil
}

func (s *forwardCaptureSender) sentForwards() []sdk.Outgoing {
	s.fMu.Lock()
	defer s.fMu.Unlock()
	return append([]sdk.Outgoing(nil), s.forwards...)
}

type fixedArbiter struct {
	claimed bool
}

func (a fixedArbiter) ClaimsText(string) bool           { return a.claimed }
func (a fixedArbiter) ClaimsLiteral(string) bool        { return a.claimed }
func (a fixedArbiter) ClaimsHigherPriority(string) bool { return a.claimed }

type imageRecorder struct {
	mu   sync.Mutex
	urls []string
	png  []byte
	fail bool
}

func (r *imageRecorder) fetch(_ context.Context, rawURL string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.urls = append(r.urls, rawURL)
	if r.fail {
		return nil, errors.New("image fetch failed")
	}
	return r.png, nil
}

func (r *imageRecorder) requested() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.urls...)
}

type sleepRecorder struct {
	mu     sync.Mutex
	delays []time.Duration
}

func (s *sleepRecorder) sleep(_ context.Context, delay time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delays = append(s.delays, delay)
	return nil
}

func (s *sleepRecorder) snapshot() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Duration(nil), s.delays...)
}

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) advance(delta time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(delta)
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			picture.SetRGBA(x, y, color.RGBA{R: 120, G: 80, B: 200, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func defaultTestOptions(t *testing.T, server *httptest.Server, images *imageRecorder) Options {
	t.Helper()
	return Options{
		APIBase:       server.URL,
		TakumiAPIBase: server.URL,
		HTTPClient:    server.Client(),
		Now:           func() time.Time { return time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local) },
		Rand:          func(int) int { return 0 },
		Sleep:         func(context.Context, time.Duration) error { return nil },
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		ImageFetcher:  images.fetch,
	}
}

func newTestPlugin(t *testing.T, handler http.HandlerFunc, configure func(*Options)) (*plugin, *requestLog, *imageRecorder) {
	t.Helper()
	log := &requestLog{}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		log.add(request)
		handler(writer, request)
	}))
	t.Cleanup(server.Close)
	images := &imageRecorder{png: testPNG(t)}
	options := defaultTestOptions(t, server, images)
	if configure != nil {
		configure(&options)
	}
	instance, ok := New(options).(*plugin)
	if !ok {
		t.Fatal("New did not return *plugin")
	}
	if instance.setupErr != nil {
		t.Fatalf("plugin setup: %v", instance.setupErr)
	}
	return instance, log, images
}

func groupContext(sender sdk.Sender, text string, values map[string]any) *sdk.Context {
	return &sdk.Context{
		Event: &sdk.Event{
			PostType: "message", MessageType: "group", GroupID: 20001, UserID: 10001, SelfID: 30001,
			Message: []sdk.Segment{sdk.Text(text)},
		},
		Sender: sender,
		Config: fakeConfigView{values: values},
		Runtime: sdk.RuntimeContext{
			AccountID: 30001, UserID: 10001, GroupID: 20001, MessageType: "group",
		},
	}
}

func privateContext(sender sdk.Sender, text string, values map[string]any) *sdk.Context {
	return &sdk.Context{
		Event: &sdk.Event{
			PostType: "message", MessageType: "private", UserID: 10001, SelfID: 30001,
			Message: []sdk.Segment{sdk.Text(text)},
		},
		Sender: sender,
		Config: fakeConfigView{values: values},
		Runtime: sdk.RuntimeContext{
			AccountID: 30001, UserID: 10001, MessageType: "private",
		},
	}
}

func writeJSON(t *testing.T, writer http.ResponseWriter, document map[string]any) {
	t.Helper()
	writer.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(writer).Encode(document); err != nil {
		t.Errorf("encode fixture: %v", err)
	}
}

func imagePostItem(postID, title, author string, likes int64, images ...string) map[string]any {
	raw := make([]any, 0, len(images))
	for _, item := range images {
		raw = append(raw, item)
	}
	return map[string]any{
		"post": map[string]any{"post_id": postID, "subject": title, "images": raw},
		"user": map[string]any{"nickname": author},
		"stat": map[string]any{"like_num": likes},
	}
}

func messageText(t *testing.T, out sdk.Outgoing) string {
	t.Helper()
	if len(out.Message) != 1 || out.Message[0].Type != "text" {
		t.Fatalf("outgoing is not a single text segment: %#v", out.Message)
	}
	text, _ := out.Message[0].Data["text"].(string)
	return text
}

func isImageMessage(out sdk.Outgoing) bool {
	return len(out.Message) == 1 && out.Message[0].Type == "image"
}

func forwardNodes(t *testing.T, out sdk.Outgoing) []map[string]any {
	t.Helper()
	if len(out.Message) != 1 || out.Message[0].Type != "forward" {
		t.Fatalf("outgoing is not a forward segment: %#v", out.Message)
	}
	nodes, _ := out.Message[0].Data["content"].([]map[string]any)
	return nodes
}

func nodeData(t *testing.T, node map[string]any) map[string]any {
	t.Helper()
	data, ok := node["data"].(map[string]any)
	if !ok {
		t.Fatalf("node has no data map: %#v", node)
	}
	return data
}

func nodeText(t *testing.T, node map[string]any) string {
	t.Helper()
	content, _ := nodeData(t, node)["content"].([]map[string]any)
	if len(content) == 0 {
		return ""
	}
	segmentData, _ := content[0]["data"].(map[string]any)
	text, _ := segmentData["text"].(string)
	return text
}

// --- tests ------------------------------------------------------------------

func TestListCommandSelectsIndexRandomAndCategory(t *testing.T) {
	handler := func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/post/wapi/getImagePostList" {
			http.NotFound(writer, request)
			return
		}
		switch request.URL.Query().Get("forum_id") {
		case "49", "47", "29":
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"list": []any{
				imagePostItem("101", "标题1", "作者1", 11, "https://upload.miyoushe.com/bfs/101.jpg"),
				imagePostItem("102", "标题2", "作者2", 22, "https://upload.miyoushe.com/bfs/102.jpg"),
				imagePostItem("103", "标题3", "作者3", 33, "https://upload.miyoushe.com/bfs/103.jpg"),
			}}})
		default:
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"list": []any{}}})
		}
	}
	instance, log, images := newTestPlugin(t, handler, nil)

	sender := newForwardCaptureSender()
	ctx := groupContext(sender, "#cos", map[string]any{"cooldown_seconds": 0})
	result, err := instance.handleCommand(context.Background(), ctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("random #cos = %v, %v", result, err)
	}
	sent := sender.sent()
	if len(sent) != 1 || !isImageMessage(sent[0]) {
		t.Fatalf("random #cos messages = %#v", sent)
	}
	if got := images.requested(); len(got) != 1 || got[0] != "https://upload.miyoushe.com/bfs/101.jpg" {
		t.Fatalf("random #cos fetched %v", got)
	}
	first := log.snapshot()[0]
	if first.Query.Get("forum_id") != "49" || first.Query.Get("gids") != "2" ||
		first.Query.Get("page_size") != "20" || first.Query.Get("type") != "1" {
		t.Fatalf("list query = %v", first.Query)
	}
	for _, header := range []string{"DS", "x-rpc-app_version", "x-rpc-client_type", "User-Agent", "Referer"} {
		if first.Header.Get(header) == "" {
			t.Fatalf("missing request header %q", header)
		}
	}

	// Indexed selection: #cos 2 picks the second post.
	sender = newForwardCaptureSender()
	ctx = groupContext(sender, "#cos 2", map[string]any{"cooldown_seconds": 0})
	if result, err := instance.handleCommand(context.Background(), ctx); err != nil || result != sdk.Stop {
		t.Fatalf("#cos 2 = %v, %v", result, err)
	}
	requested := images.requested()
	if requested[len(requested)-1] != "https://upload.miyoushe.com/bfs/102.jpg" {
		t.Fatalf("#cos 2 fetched %v", requested)
	}

	// Out-of-range index replies with a text hint and no image.
	sender = newForwardCaptureSender()
	ctx = groupContext(sender, "#cos 9", map[string]any{"cooldown_seconds": 0})
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	sent = sender.sent()
	if len(sent) != 1 || !strings.Contains(messageText(t, sent[0]), "序号超出范围") {
		t.Fatalf("#cos 9 reply = %#v", sent)
	}
	if len(images.requested()) != 2 {
		t.Fatalf("out-of-range index still fetched images: %v", images.requested())
	}

	// #cosdby list uses forum 47 with gids 2.
	sender = newForwardCaptureSender()
	ctx = groupContext(sender, "#cosdby 1", map[string]any{"cooldown_seconds": 0})
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	last := log.snapshot()
	dby := last[len(last)-1]
	if dby.Query.Get("forum_id") != "47" || dby.Query.Get("gids") != "2" {
		t.Fatalf("dby list query = %v", dby.Query)
	}

	// Details default to the first post and format all fields.
	sender = newForwardCaptureSender()
	ctx = groupContext(sender, "#cos详情", map[string]any{"cooldown_seconds": 0})
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	sent = sender.sent()
	want := "标题：标题1\n地址：https://www.miyoushe.com/ys/article/101\n作者：作者1\n点赞：11"
	if len(sent) != 1 || messageText(t, sent[0]) != want {
		t.Fatalf("cos detail = %#v, want %q", sent, want)
	}

	sender = newForwardCaptureSender()
	ctx = groupContext(sender, "#cos 2 详情", map[string]any{"cooldown_seconds": 0})
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	sent = sender.sent()
	if len(sent) != 1 || !strings.Contains(messageText(t, sent[0]), "标题：标题2") || !strings.Contains(messageText(t, sent[0]), "点赞：22") {
		t.Fatalf("cos 2 详情 = %#v", sent)
	}

	// 同人 list and detail use forum 29.
	sender = newForwardCaptureSender()
	ctx = groupContext(sender, "#同人2详情", map[string]any{"cooldown_seconds": 0})
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	sent = sender.sent()
	if len(sent) != 1 || !strings.Contains(messageText(t, sent[0]), "标题：标题2") || !strings.Contains(messageText(t, sent[0]), "作者：作者2") {
		t.Fatalf("同人2详情 = %#v", sent)
	}
	last = log.snapshot()
	if q := last[len(last)-1].Query; q.Get("forum_id") != "29" || q.Get("gids") != "2" {
		t.Fatalf("acgn query = %v", q)
	}
}

func TestSearchCommandsEncodeKeywordAndUseCategoryParams(t *testing.T) {
	handler := func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/post/wapi/searchPosts" {
			http.NotFound(writer, request)
			return
		}
		writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"posts": []any{
			imagePostItem("200", "无图帖", "作者", 1),
			imagePostItem("201", "有图帖", "作者", 2, "https://upload.miyoushe.com/bfs/201.jpg"),
		}}})
	}
	instance, log, images := newTestPlugin(t, handler, nil)

	cases := []struct {
		text      string
		forum     string
		gids      string
		keyword   string
		rawNeedle string
	}{
		{"#cos 刻晴 &测试", "49", "2", "刻晴 &测试", "keyword=%E5%88%BB%E6%99%B4+%26%E6%B5%8B%E8%AF%95"},
		{"#cosdby 芙宁娜", "47", "5", "芙宁娜", "keyword=%E8%8A%99%E5%AE%81%E5%A8%9C"},
		{"#同人 芙宁娜", "29", "2", "芙宁娜", "keyword=%E8%8A%99%E5%AE%81%E5%A8%9C"},
	}
	for _, test := range cases {
		sender := newForwardCaptureSender()
		ctx := groupContext(sender, test.text, map[string]any{"cooldown_seconds": 0})
		result, err := instance.handleCommand(context.Background(), ctx)
		if err != nil || result != sdk.Stop {
			t.Fatalf("%q = %v, %v", test.text, result, err)
		}
		requests := log.snapshot()
		last := requests[len(requests)-1]
		if last.Path != "/post/wapi/searchPosts" {
			t.Fatalf("%q path = %q", test.text, last.Path)
		}
		query := last.Query
		if query.Get("forum_id") != test.forum || query.Get("gids") != test.gids ||
			query.Get("keyword") != test.keyword || query.Get("last_id") != "1" || query.Get("size") != "20" {
			t.Fatalf("%q query = %v", test.text, query)
		}
		if !strings.Contains(last.RawQuery, test.rawNeedle) {
			t.Fatalf("%q raw query = %q, want %q", test.text, last.RawQuery, test.rawNeedle)
		}
		sent := sender.sent()
		if len(sent) != 1 || !isImageMessage(sent[0]) {
			t.Fatalf("%q reply = %#v", test.text, sent)
		}
		if got := images.requested(); got[len(got)-1] != "https://upload.miyoushe.com/bfs/201.jpg" {
			t.Fatalf("%q fetched %v", test.text, got)
		}
	}
}

func TestSearchRetryLimitAndRecovery(t *testing.T) {
	// Always image-less: exactly maxSearchAttempts API calls, then a text hint.
	attempts := 0
	handler := func(writer http.ResponseWriter, request *http.Request) {
		attempts++
		writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"posts": []any{
			imagePostItem("300", "无图一", "作者", 1),
			imagePostItem("301", "无图二", "作者", 2),
		}}})
	}
	instance, log, _ := newTestPlugin(t, handler, nil)
	sender := newForwardCaptureSender()
	ctx := groupContext(sender, "#cos 不存在", nil)
	result, err := instance.handleCommand(context.Background(), ctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("image-less search = %v, %v", result, err)
	}
	if attempts != maxSearchAttempts || len(log.snapshot()) != maxSearchAttempts {
		t.Fatalf("attempts = %d, calls = %d, want %d", attempts, len(log.snapshot()), maxSearchAttempts)
	}
	sent := sender.sent()
	if len(sent) != 1 || !strings.Contains(messageText(t, sent[0]), "没有找到合适的") {
		t.Fatalf("image-less reply = %#v", sent)
	}

	// Succeeds on the third attempt once an image post appears at the drawn index.
	recoveredCalls := 0
	recoverHandler := func(writer http.ResponseWriter, request *http.Request) {
		recoveredCalls++
		if recoveredCalls < 3 {
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"posts": []any{
				imagePostItem("300", "无图一", "作者", 1),
				imagePostItem("301", "无图二", "作者", 2),
			}}})
			return
		}
		writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"posts": []any{
			imagePostItem("300", "无图一", "作者", 1),
			imagePostItem("302", "有图", "作者", 2, "https://upload.miyoushe.com/bfs/302.jpg"),
		}}})
	}
	recovered, _, _ := newTestPlugin(t, recoverHandler, nil)
	sender = newForwardCaptureSender()
	ctx = groupContext(sender, "#cos 刻晴", nil)
	if _, err := recovered.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if recoveredCalls != 3 {
		t.Fatalf("recovered calls = %d, want 3", recoveredCalls)
	}
	sent = sender.sent()
	if len(sent) != 1 || !isImageMessage(sent[0]) {
		t.Fatalf("recovered reply = %#v", sent)
	}

	// Upstream retcode error aborts immediately instead of retrying.
	errorCalls := 0
	errorHandler := func(writer http.ResponseWriter, request *http.Request) {
		errorCalls++
		writeJSON(t, writer, map[string]any{"retcode": 1, "message": "busy"})
	}
	failing, _, _ := newTestPlugin(t, errorHandler, nil)
	sender = newForwardCaptureSender()
	ctx = groupContext(sender, "#cos 刻晴", nil)
	if _, err := failing.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if errorCalls != 1 {
		t.Fatalf("error calls = %d, want 1", errorCalls)
	}
	sent = sender.sent()
	if len(sent) != 1 || !strings.Contains(messageText(t, sent[0]), "暂时不可用") {
		t.Fatalf("error reply = %#v", sent)
	}
}

func TestSearchFallsBackToImagePostWithinPage(t *testing.T) {
	posts := []any{
		imagePostItem("500", "无图一", "作者", 1),
		imagePostItem("501", "无图二", "作者", 2),
		imagePostItem("502", "有图A", "作者", 3, "https://upload.miyoushe.com/bfs/same-page-a.jpg"),
		imagePostItem("503", "有图B", "作者", 4, "https://upload.miyoushe.com/bfs/same-page-b.jpg"),
	}
	handler := func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/post/wapi/searchPosts" {
			http.NotFound(writer, request)
			return
		}
		writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"posts": posts}})
	}
	cases := []struct {
		name      string
		randFn    func(n int) int
		wantImage string
	}{
		{
			// randomIndex=10 → index 10 is out of range for a 4-post page.
			name: "index out of range picks a random image post",
			randFn: func(n int) int {
				if n == 100 {
					return 9
				}
				if n == 2 {
					return 0
				}
				return 0
			},
			wantImage: "https://upload.miyoushe.com/bfs/same-page-a.jpg",
		},
		{
			// randomIndex=1 → index 1 points at an image-less post.
			name: "image-less candidate picks a random image post",
			randFn: func(n int) int {
				if n == 100 {
					return 0
				}
				if n == 2 {
					return 1
				}
				return 0
			},
			wantImage: "https://upload.miyoushe.com/bfs/same-page-b.jpg",
		},
	}
	for _, tc := range cases {
		tc := tc
		instance, log, images := newTestPlugin(t, handler, func(options *Options) {
			options.Rand = tc.randFn
		})
		sender := newForwardCaptureSender()
		ctx := groupContext(sender, "#cos 刻晴", map[string]any{"cooldown_seconds": 0})
		result, err := instance.handleCommand(context.Background(), ctx)
		if err != nil || result != sdk.Stop {
			t.Fatalf("%s: result=%v err=%v", tc.name, result, err)
		}
		if requests := log.snapshot(); len(requests) != 1 {
			t.Fatalf("%s: requests = %d, want 1", tc.name, len(requests))
		}
		sent := sender.sent()
		if len(sent) != 1 || !isImageMessage(sent[0]) {
			t.Fatalf("%s: reply = %#v", tc.name, sent)
		}
		fetched := images.requested()
		if len(fetched) != 1 || fetched[0] != tc.wantImage {
			t.Fatalf("%s: fetched = %v, want [%s]", tc.name, fetched, tc.wantImage)
		}
	}
}

func TestSearchRareKeywordFallsBackToFirstPage(t *testing.T) {
	pageOne := []any{
		imagePostItem("401", "冷门一", "作者A", 1, "https://upload.miyoushe.com/bfs/rare-1.jpg"),
		imagePostItem("402", "冷门二", "作者B", 2, "https://upload.miyoushe.com/bfs/rare-2.jpg"),
		imagePostItem("403", "冷门三", "作者C", 3, "https://upload.miyoushe.com/bfs/rare-3.jpg"),
	}
	handler := func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/post/wapi/searchPosts" {
			http.NotFound(writer, request)
			return
		}
		if request.URL.Query().Get("last_id") == "1" {
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"posts": pageOne}})
			return
		}
		writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"posts": []any{}}})
	}
	instance, log, images := newTestPlugin(t, handler, func(options *Options) {
		// Always draw the last slot: randomIndex=100 → last_id=5, so the first
		// maxSearchAttempts-1 attempts never reach page 1.
		options.Rand = func(n int) int {
			if n <= 0 {
				return 0
			}
			return n - 1
		}
	})
	for run := 0; run < 3; run++ {
		sender := newForwardCaptureSender()
		ctx := groupContext(sender, "#cos 极冷门词条", map[string]any{"cooldown_seconds": 0})
		result, err := instance.handleCommand(context.Background(), ctx)
		if err != nil || result != sdk.Stop {
			t.Fatalf("run %d: result=%v err=%v", run, result, err)
		}
		sent := sender.sent()
		if len(sent) != 1 || !isImageMessage(sent[0]) {
			t.Fatalf("run %d: reply = %#v, want an image", run, sent)
		}
	}
	requests := log.snapshot()
	if len(requests) != 3*maxSearchAttempts {
		t.Fatalf("requests = %d, want %d", len(requests), 3*maxSearchAttempts)
	}
	for run := 0; run < 3; run++ {
		for attempt := 0; attempt < maxSearchAttempts; attempt++ {
			got := requests[run*maxSearchAttempts+attempt].Query.Get("last_id")
			want := "5"
			if attempt == maxSearchAttempts-1 {
				want = "1"
			}
			if got != want {
				t.Fatalf("run %d attempt %d last_id = %q, want %q", run, attempt, got, want)
			}
		}
	}
	fetched := images.requested()
	if len(fetched) != 3 {
		t.Fatalf("fetched = %v, want one image per run", fetched)
	}
	for _, rawURL := range fetched {
		if rawURL != "https://upload.miyoushe.com/bfs/rare-3.jpg" {
			t.Fatalf("fetched = %q, want rare-3.jpg (random image post on page 1)", rawURL)
		}
	}
}

func TestImageDeliveryBranches(t *testing.T) {
	multi := []string{
		"https://upload.miyoushe.com/bfs/a.jpg",
		"https://upload.miyoushe.com/bfs/b.jpg",
		"https://upload.miyoushe.com/bfs/c.jpg",
	}
	handlerFor := func(images []string) http.HandlerFunc {
		return func(writer http.ResponseWriter, request *http.Request) {
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"list": []any{
				imagePostItem("400", "三图帖子", "作者", 10, images...),
			}}})
		}
	}

	// Group + !isReplyMulti: only one random image is fetched and sent.
	instance, _, images := newTestPlugin(t, handlerFor(multi), nil)
	sender := newForwardCaptureSender()
	ctx := groupContext(sender, "#cos", nil)
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if got := sender.sent(); len(got) != 1 || !isImageMessage(got[0]) {
		t.Fatalf("single-image reply = %#v", got)
	}
	if got := images.requested(); len(got) != 1 || got[0] != multi[0] {
		t.Fatalf("single-image fetch = %v", got)
	}
	if len(sender.sentForwards()) != 0 {
		t.Fatal("single image unexpectedly used forward")
	}

	// Group + isReplyMulti: merged forward with intro node + one node per image.
	instance, _, images = newTestPlugin(t, handlerFor(multi), nil)
	sender = newForwardCaptureSender()
	ctx = groupContext(sender, "#cos", map[string]any{"is_reply_multi": true})
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if len(sender.sent()) != 0 {
		t.Fatalf("multi-image group sent plain messages: %#v", sender.sent())
	}
	forwards := sender.sentForwards()
	if len(forwards) != 1 {
		t.Fatalf("forwards = %d, want 1", len(forwards))
	}
	nodes := forwardNodes(t, forwards[0])
	if len(nodes) != 4 {
		t.Fatalf("forward nodes = %d, want intro + 3 images", len(nodes))
	}
	if nodeData(t, nodes[0])["name"] != "OTONASHI" || nodeData(t, nodes[1])["name"] != "MIYOUSHE · XIANXIN" {
		t.Fatalf("node names = %v / %v", nodeData(t, nodes[0])["name"], nodeData(t, nodes[1])["name"])
	}
	intro := nodeText(t, nodes[0])
	if !strings.Contains(intro, "三图帖子") || !strings.Contains(intro, "共 3 张") {
		t.Fatalf("intro = %q", intro)
	}
	if got := images.requested(); len(got) != 3 {
		t.Fatalf("multi-image fetched %d, want 3", len(got))
	}

	// Group + isReplyMulti + single-image post still sends a plain image.
	instance, _, _ = newTestPlugin(t, handlerFor(multi[:1]), nil)
	sender = newForwardCaptureSender()
	ctx = groupContext(sender, "#cos", map[string]any{"is_reply_multi": true})
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if got := sender.sent(); len(got) != 1 || !isImageMessage(got[0]) || len(sender.sentForwards()) != 0 {
		t.Fatalf("single-image multi config reply = %#v / %#v", got, sender.sentForwards())
	}

	// Private + isReplyMulti: one message per image with the configured pause.
	sleeps := &sleepRecorder{}
	instance, _, _ = newTestPlugin(t, handlerFor(multi), func(options *Options) {
		options.Sleep = sleeps.sleep
	})
	sender = newForwardCaptureSender()
	ctx = privateContext(sender, "#cos", map[string]any{"is_reply_multi": true})
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	sent := sender.sent()
	if len(sent) != 3 {
		t.Fatalf("private messages = %d, want 3", len(sent))
	}
	for _, out := range sent {
		if !isImageMessage(out) || out.MessageType != "private" || out.UserID != 10001 {
			t.Fatalf("private outgoing = %#v", out)
		}
	}
	delays := sleeps.snapshot()
	if len(delays) != 2 || delays[0] != privateImageInterval || delays[1] != privateImageInterval {
		t.Fatalf("private sleeps = %v", delays)
	}
	if len(sender.sentForwards()) != 0 {
		t.Fatal("private chat used forward")
	}

	// Adapter without ForwardSender: group multi-image falls back to one-by-one.
	instance, _, _ = newTestPlugin(t, handlerFor(multi), nil)
	plain := &captureSender{}
	ctx = groupContext(plain, "#cos", map[string]any{"is_reply_multi": true})
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if sent := plain.sent(); len(sent) != 3 {
		t.Fatalf("fallback messages = %d, want 3", len(sent))
	}

	// Image download failure gets a text fallback carrying the post link.
	instance, _, images = newTestPlugin(t, handlerFor(multi[:1]), nil)
	images.fail = true
	sender = newForwardCaptureSender()
	ctx = groupContext(sender, "#cos", nil)
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	sent = sender.sent()
	if len(sent) != 1 || !strings.Contains(messageText(t, sent[0]), "图片下载失败") ||
		!strings.Contains(messageText(t, sent[0]), "https://www.miyoushe.com/ys/article/400") {
		t.Fatalf("download failure reply = %#v", sent)
	}

	// Non-official image hosts are dropped before download.
	instance, _, images = newTestPlugin(t, handlerFor([]string{"https://evil.example/a.jpg"}), nil)
	sender = newForwardCaptureSender()
	ctx = groupContext(sender, "#cos", nil)
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	sent = sender.sent()
	if len(sent) != 1 || !strings.Contains(messageText(t, sent[0]), "没有可用的图片") {
		t.Fatalf("disallowed host reply = %#v", sent)
	}
	if len(images.requested()) != 0 {
		t.Fatalf("disallowed host was fetched: %v", images.requested())
	}
}

func TestCooldownAndGroupSwitch(t *testing.T) {
	clock := &testClock{now: time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)}
	handler := func(writer http.ResponseWriter, request *http.Request) {
		writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"list": []any{
			imagePostItem("500", "单图", "作者", 1, "https://upload.miyoushe.com/bfs/500.jpg"),
		}}})
	}
	instance, log, _ := newTestPlugin(t, handler, func(options *Options) {
		options.Now = clock.Now
	})

	sender := newForwardCaptureSender()
	ctx := groupContext(sender, "#cos", nil)
	if result, err := instance.handleCommand(context.Background(), ctx); err != nil || result != sdk.Stop {
		t.Fatalf("first call = %v, %v", result, err)
	}
	if len(sender.sent()) != 1 {
		t.Fatalf("first call sent %d", len(sender.sent()))
	}
	callsAfterFirst := len(log.snapshot())

	// Same user, same group within 5s: silent Stop, no API call, no reply.
	result, err := instance.handleCommand(context.Background(), ctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("cooldown call = %v, %v", result, err)
	}
	if len(sender.sent()) != 1 || len(log.snapshot()) != callsAfterFirst {
		t.Fatalf("cooldown leaked: sent=%d calls=%d", len(sender.sent()), len(log.snapshot()))
	}

	// Another user in the same group is not blocked.
	other := groupContext(sender, "#cos", nil)
	other.Event.UserID = 10002
	other.Runtime.UserID = 10002
	if _, err := instance.handleCommand(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	if len(sender.sent()) != 2 {
		t.Fatalf("other user blocked by cooldown: sent=%d", len(sender.sent()))
	}

	// Private conversation has its own key.
	privateSender := newForwardCaptureSender()
	privateCtx := privateContext(privateSender, "#cos", nil)
	if _, err := instance.handleCommand(context.Background(), privateCtx); err != nil {
		t.Fatal(err)
	}
	if len(privateSender.sent()) != 1 {
		t.Fatalf("private call blocked: sent=%d", len(privateSender.sent()))
	}

	// Advancing past the cooldown window allows the first user again.
	clock.advance(6 * time.Second)
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if len(sender.sent()) != 3 {
		t.Fatalf("post-cooldown call sent=%d, want 3", len(sender.sent()))
	}

	// cooldown_seconds=0 disables the limiter entirely.
	noCooldown := groupContext(sender, "#cos", map[string]any{"cooldown_seconds": 0})
	for i := 0; i < 2; i++ {
		if _, err := instance.handleCommand(context.Background(), noCooldown); err != nil {
			t.Fatal(err)
		}
	}
	if len(sender.sent()) != 5 {
		t.Fatalf("cooldown_seconds=0 sent=%d, want 5", len(sender.sent()))
	}

	// enabled=false (a group-layer override) yields Next and never calls the API.
	before := len(log.snapshot())
	disabled := groupContext(sender, "#cos", map[string]any{"enabled": false})
	result, err = instance.handleCommand(context.Background(), disabled)
	if err != nil || result != sdk.Next {
		t.Fatalf("disabled = %v, %v", result, err)
	}
	if len(log.snapshot()) != before || len(sender.sent()) != 5 {
		t.Fatal("disabled plugin still called API or replied")
	}

	// Higher-priority claim from another plugin also yields Next.
	claimed := groupContext(sender, "#cos", nil)
	claimed.Commands = fixedArbiter{claimed: true}
	result, err = instance.handleCommand(context.Background(), claimed)
	if err != nil || result != sdk.Next {
		t.Fatalf("claimed = %v, %v", result, err)
	}
}

func TestHotTopicsFilteringSortingAndFallback(t *testing.T) {
	day := func(month time.Month, dayOfMonth, hour int) int64 {
		return time.Date(2026, month, dayOfMonth, hour, 0, 0, 0, time.Local).Unix()
	}
	pages := map[string][]any{
		"1": {
			map[string]any{
				"post": map[string]any{"post_id": "601", "subject": "昨晚吃什么吗", "created_at": day(time.December, 16, 11)},
				"stat": map[string]any{"reply_num": 5},
			},
			map[string]any{
				"post": map[string]any{"post_id": "602", "subject": "今天做什么吗", "created_at": day(time.December, 17, 9)},
				"stat": map[string]any{"reply_num": 99},
			},
			map[string]any{
				"post": map[string]any{"post_id": "603", "subject": "深渊怎么打呢", "created_at": day(time.December, 16, 10)},
				"stat": map[string]any{"reply_num": 10},
			},
		},
		"2": {
			map[string]any{
				"post": map[string]any{"post_id": "604", "subject": "普通话题吧", "created_at": day(time.December, 14, 10)},
				"stat": map[string]any{"reply_num": 200},
			},
			map[string]any{
				"post": map[string]any{"post_id": "605", "subject": "有人在吗？", "created_at": day(time.December, 16, 8)},
				"stat": map[string]any{"reply_num": 3},
			},
		},
		"3": {},
	}
	handler := func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/post/wapi/getForumPostList" {
			http.NotFound(writer, request)
			return
		}
		writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"list": pages[request.URL.Query().Get("last_id")]}})
	}
	instance, log, _ := newTestPlugin(t, handler, nil)

	sender := newForwardCaptureSender()
	ctx := groupContext(sender, "#热门话题", map[string]any{"cooldown_seconds": 0})
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	sent := sender.sent()
	want := "热门话题：深渊怎么打呢\n话题地址：https://www.miyoushe.com/ys/article/603"
	if len(sent) != 1 || messageText(t, sent[0]) != want {
		t.Fatalf("hot topic top = %#v, want %q", sent, want)
	}
	requests := log.snapshot()
	if len(requests) != 3 {
		t.Fatalf("hot requests = %d, want 3", len(requests))
	}
	for index, request := range requests {
		query := request.Query
		if query.Get("forum_id") != "26" || query.Get("gids") != "2" ||
			query.Get("is_good") != "false" || query.Get("is_hot") != "true" ||
			query.Get("page_size") != "20" || query.Get("sort_type") != "2" ||
			query.Get("last_id") != string(rune('1'+index)) {
			t.Fatalf("hot request %d query = %v", index, query)
		}
	}

	sender = newForwardCaptureSender()
	ctx = groupContext(sender, "#热门话题 2", map[string]any{"cooldown_seconds": 0})
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	sent = sender.sent()
	if len(sent) != 1 || !strings.Contains(messageText(t, sent[0]), "昨晚吃什么吗") {
		t.Fatalf("hot topic 2 = %#v", sent)
	}

	sender = newForwardCaptureSender()
	ctx = groupContext(sender, "#热门话题 4", map[string]any{"cooldown_seconds": 0})
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	sent = sender.sent()
	if len(sent) != 1 || !strings.Contains(messageText(t, sent[0]), "序号超出范围") {
		t.Fatalf("hot topic out of range = %#v", sent)
	}

	// No yesterday question matches: fall back to all posts sorted by reply count.
	fallbackPages := map[string][]any{
		"1": {
			map[string]any{
				"post": map[string]any{"post_id": "701", "subject": "今日公告", "created_at": day(time.December, 17, 9)},
				"stat": map[string]any{"reply_num": 12},
			},
			map[string]any{
				"post": map[string]any{"post_id": "702", "subject": "最新活动", "created_at": day(time.December, 15, 9)},
				"stat": map[string]any{"reply_num": 80},
			},
		},
	}
	fallbackHandler := func(writer http.ResponseWriter, request *http.Request) {
		writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"list": fallbackPages[request.URL.Query().Get("last_id")]}})
	}
	fallback, _, _ := newTestPlugin(t, fallbackHandler, nil)
	sender = newForwardCaptureSender()
	ctx = groupContext(sender, "#热门话题", map[string]any{"cooldown_seconds": 0})
	if _, err := fallback.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	sent = sender.sent()
	if len(sent) != 1 || !strings.Contains(messageText(t, sent[0]), "最新活动") {
		t.Fatalf("hot fallback = %#v", sent)
	}
}

func TestWikiAndStrategyTextLists(t *testing.T) {
	handler := func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/common/blackboard/ys_obc/v1/search/content", "/common/blackboard/ys_strategy/v1/search/content":
			writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"list": []any{
				map[string]any{
					"title": "雷电将军", "bbs_url": "https://bbs.miyoushe.com/ys/article/111",
					"channels": []any{map[string]any{"name": "角色"}, map[string]any{"name": "攻略"}},
				},
				map[string]any{
					"title": "雷电将军配队", "bbs_url": "https://bbs.miyoushe.com/ys/article/112",
					"channels": []any{map[string]any{"name": "配队"}},
				},
			}}})
		default:
			http.NotFound(writer, request)
		}
	}
	instance, log, _ := newTestPlugin(t, handler, nil)

	// Default is_exact_match=true truncates to the first entry.
	sender := newForwardCaptureSender()
	ctx := groupContext(sender, "#wiki 雷 电", map[string]any{"cooldown_seconds": 0})
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	sent := sender.sent()
	want := "标题：雷电将军\n标签：角色，攻略\n链接：https://bbs.miyoushe.com/ys/article/111"
	if len(sent) != 1 || messageText(t, sent[0]) != want {
		t.Fatalf("wiki exact = %#v, want %q", sent, want)
	}
	last := log.snapshot()[0]
	if last.Path != "/common/blackboard/ys_obc/v1/search/content" {
		t.Fatalf("wiki path = %q", last.Path)
	}
	if last.Query.Get("app_sn") != "ys_obc" || last.Query.Get("keyword") != "雷 电" || last.Query.Get("page") != "1" {
		t.Fatalf("wiki query = %v", last.Query)
	}
	if !strings.Contains(last.RawQuery, "keyword=%E9%9B%B7+%E7%94%B5") {
		t.Fatalf("wiki raw query = %q", last.RawQuery)
	}

	// is_exact_match=false forwards every result as its own text node.
	sender = newForwardCaptureSender()
	ctx = groupContext(sender, "#wiki 雷 电", map[string]any{"cooldown_seconds": 0, "is_exact_match": false})
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if len(sender.sent()) != 0 {
		t.Fatalf("wiki list sent plain messages: %#v", sender.sent())
	}
	forwards := sender.sentForwards()
	if len(forwards) != 1 {
		t.Fatalf("wiki forwards = %d, want 1", len(forwards))
	}
	nodes := forwardNodes(t, forwards[0])
	if len(nodes) != 2 || nodeData(t, nodes[0])["name"] != "米游社百科" {
		t.Fatalf("wiki nodes = %#v", nodes)
	}
	if !strings.Contains(nodeText(t, nodes[1]), "雷电将军配队") {
		t.Fatalf("wiki second node = %q", nodeText(t, nodes[1]))
	}

	// Strategy board path and node label.
	sender = newForwardCaptureSender()
	ctx = groupContext(sender, "#攻略 深渊", map[string]any{"cooldown_seconds": 0, "is_exact_match": false})
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	requests := log.snapshot()
	last = requests[len(requests)-1]
	if last.Path != "/common/blackboard/ys_strategy/v1/search/content" || last.Query.Get("app_sn") != "ys_strategy" {
		t.Fatalf("strategy request = %+v", last)
	}
	forwards = sender.sentForwards()
	if len(forwards) != 1 {
		t.Fatalf("strategy forwards = %d", len(forwards))
	}
	if nodes := forwardNodes(t, forwards[0]); len(nodes) != 2 || nodeData(t, nodes[0])["name"] != "米游社攻略" {
		t.Fatalf("strategy nodes = %#v", nodes)
	}

	// Forward-unsupported adapters get each entry as a plain text reply.
	plain := &captureSender{}
	ctx = groupContext(plain, "#wiki 雷 电", map[string]any{"is_exact_match": false})
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if sent := plain.sent(); len(sent) != 2 {
		t.Fatalf("wiki fallback messages = %d, want 2", len(sent))
	}

	// Bare command asks for a keyword.
	before := len(log.snapshot())
	sender = newForwardCaptureSender()
	ctx = groupContext(sender, "#wiki", map[string]any{"cooldown_seconds": 0})
	if _, err := instance.handleCommand(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	sent = sender.sent()
	if len(sent) != 1 || !strings.Contains(messageText(t, sent[0]), "关键词") {
		t.Fatalf("wiki hint = %#v", sent)
	}
	if len(log.snapshot()) != before {
		t.Fatal("bare wiki command still called the API")
	}
}

func TestErrorFallbacksAreGraceful(t *testing.T) {
	cases := []struct {
		name string
		body string
		code int
	}{
		{name: "http-500", code: http.StatusInternalServerError, body: `oops`},
		{name: "retcode", code: http.StatusOK, body: `{"retcode":5,"message":"err"}`},
		{name: "invalid-json", code: http.StatusOK, body: `{not json`},
		{name: "non-object", code: http.StatusOK, body: `[1,2,3]`},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			handler := func(writer http.ResponseWriter, request *http.Request) {
				writer.WriteHeader(test.code)
				_, _ = writer.Write([]byte(test.body))
			}
			instance, _, _ := newTestPlugin(t, handler, nil)
			for _, command := range []string{"#cos", "#同人", "#热门话题", "#wiki 测试", "#攻略 测试"} {
				sender := newForwardCaptureSender()
				ctx := groupContext(sender, command, map[string]any{"cooldown_seconds": 0})
				result, err := instance.handleCommand(context.Background(), ctx)
				if err != nil || result != sdk.Stop {
					t.Fatalf("%s %s = %v, %v", test.name, command, result, err)
				}
				sent := sender.sent()
				if len(sent) != 1 || !strings.Contains(messageText(t, sent[0]), "暂时不可用") {
					t.Fatalf("%s %s reply = %#v", test.name, command, sent)
				}
			}
		})
	}

	// Empty result sets produce friendly text, never panics.
	emptyHandler := func(writer http.ResponseWriter, request *http.Request) {
		writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{
			"list": []any{}, "posts": []any{},
		}})
	}
	instance, _, _ := newTestPlugin(t, emptyHandler, nil)
	for _, command := range []string{"#cos", "#cos详情", "#同人", "#热门话题", "#wiki 测试", "#攻略 测试"} {
		sender := newForwardCaptureSender()
		ctx := groupContext(sender, command, map[string]any{"cooldown_seconds": 0})
		result, err := instance.handleCommand(context.Background(), ctx)
		if err != nil || result != sdk.Stop {
			t.Fatalf("empty %s = %v, %v", command, result, err)
		}
		sent := sender.sent()
		if len(sent) != 1 || sent[0].Message[0].Type != "text" {
			t.Fatalf("empty %s reply = %#v", command, sent)
		}
	}
}

type captureRouter struct {
	rules []sdk.Rule
}

func (r *captureRouter) Rule(rule sdk.Rule, _ sdk.HandlerFunc) error {
	r.rules = append(r.rules, rule)
	return nil
}
func (r *captureRouter) Accept(sdk.AcceptFunc) error       { return nil }
func (r *captureRouter) Task(sdk.Task, sdk.TaskFunc) error { return nil }

func TestRegisterRulesAndProductionPolicy(t *testing.T) {
	instance := New(Options{})
	descriptor := instance.Descriptor()
	if descriptor.ID != PluginID || descriptor.Priority != pluginPriority || len(descriptor.Events) != 1 || descriptor.Events[0] != "message" {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	if len(descriptor.Capabilities) != 2 || descriptor.Capabilities[0] != sdk.CapabilityMessages || descriptor.Capabilities[1] != sdk.CapabilityRender {
		t.Fatalf("capabilities = %v", descriptor.Capabilities)
	}
	router := &captureRouter{}
	if err := instance.Register(router); err != nil {
		t.Fatalf("default Register = %v", err)
	}
	wantIDs := []string{
		"xianxin.cos_detail", "xianxin.acgn_detail", "xianxin.cos_list", "xianxin.cos_search",
		"xianxin.acgn_list", "xianxin.acgn_search", "xianxin.hot", "xianxin.wiki", "xianxin.strategy",
		"xianxin.map",
	}
	if len(router.rules) != len(wantIDs) {
		t.Fatalf("rules = %d, want %d", len(router.rules), len(wantIDs))
	}
	for index, rule := range router.rules {
		if rule.ID != wantIDs[index] {
			t.Fatalf("rule %d = %q, want %q", index, rule.ID, wantIDs[index])
		}
		if rule.Description == "" || rule.Pattern == "" || rule.Event != "message" {
			t.Fatalf("rule %d incomplete: %+v", index, rule)
		}
	}

	for _, base := range []string{
		"https://evil.example",
		"https://bbs-api.miyoushe.com:8443",
		"ftp://bbs-api.miyoushe.com",
		"http://user@bbs-api.miyoushe.com",
	} {
		if err := New(Options{APIBase: base}).Register(&captureRouter{}); err == nil {
			t.Fatalf("production base %q accepted", base)
		}
		if err := New(Options{TakumiAPIBase: base}).Register(&captureRouter{}); err == nil {
			t.Fatalf("production takumi base %q accepted", base)
		}
	}
	if err := New(Options{APIBase: "https://api-takumi.mihoyo.com"}).Register(&captureRouter{}); err != nil {
		t.Fatalf("official mihoyo base rejected: %v", err)
	}
}
