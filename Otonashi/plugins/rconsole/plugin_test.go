package rconsole

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type staticConfig struct {
	values map[string]json.RawMessage
}

func (c staticConfig) Revision() uint64 { return 1 }

func (c staticConfig) Get(key string) (json.RawMessage, bool) {
	value, ok := c.values[key]
	return append(json.RawMessage(nil), value...), ok
}

type captureSender struct {
	mu         sync.Mutex
	ch         chan sdk.Outgoing
	forwardCh  chan sdk.Outgoing
	forwardErr error
	videoOK    []bool
	sequence   int64
}

func newCaptureSender() *captureSender {
	return &captureSender{ch: make(chan sdk.Outgoing, 16), forwardCh: make(chan sdk.Outgoing, 16)}
}

func (s *captureSender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	for _, segment := range outgoing.Message {
		if segment.Type == "video" {
			file, _ := segment.Data["file"].(string)
			if _, err := os.Stat(file); err == nil {
				s.videoOK = append(s.videoOK, true)
			} else {
				s.videoOK = append(s.videoOK, false)
			}
		}
	}
	s.sequence++
	identifier := s.sequence
	s.mu.Unlock()
	s.ch <- outgoing
	return sdk.SendResult{MessageID: identifier}, nil
}

func (s *captureSender) SendForwardMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	s.sequence++
	identifier := s.sequence
	err := s.forwardErr
	s.mu.Unlock()
	if err != nil {
		return sdk.SendResult{}, err
	}
	s.forwardCh <- outgoing
	return sdk.SendResult{MessageID: identifier}, nil
}

func (s *captureSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *captureSender) next(t *testing.T) sdk.Outgoing {
	t.Helper()
	select {
	case outgoing := <-s.ch:
		return outgoing
	case <-time.After(8 * time.Second):
		t.Fatal("timed out waiting for outbound message")
		return sdk.Outgoing{}
	}
}

func (s *captureSender) nextForward(t *testing.T) sdk.Outgoing {
	t.Helper()
	select {
	case outgoing := <-s.forwardCh:
		return outgoing
	case <-time.After(8 * time.Second):
		t.Fatal("timed out waiting for forward message")
		return sdk.Outgoing{}
	}
}

type captureRenderer struct {
	image sdk.RenderImage
	calls atomic.Int64
}

func (r *captureRenderer) Render(context.Context, sdk.RenderRequest) (sdk.RenderImage, error) {
	r.calls.Add(1)
	return r.image, nil
}

func (r *captureRenderer) RenderWithFallback(context.Context, sdk.RenderRequest) sdk.RenderOutcome {
	r.calls.Add(1)
	return sdk.RenderOutcome{Image: &sdk.RenderImage{
		Data: append([]byte(nil), r.image.Data...), Width: r.image.Width, Height: r.image.Height,
	}}
}

// recordingRenderer keeps the generated HTML so a test can prove the real
// cover data URI reaches the template, not just the renderer's image payload.
type recordingRenderer struct {
	mu       sync.Mutex
	lastHTML string
	calls    atomic.Int64
	image    []byte
}

func (r *recordingRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	return r.record(request)
}

func (r *recordingRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	image, _ := r.record(request)
	return sdk.RenderOutcome{Image: &image}
}

func (r *recordingRenderer) record(request sdk.RenderRequest) (sdk.RenderImage, error) {
	r.mu.Lock()
	r.lastHTML = request.HTML
	r.mu.Unlock()
	r.calls.Add(1)
	return sdk.RenderImage{Data: append([]byte(nil), r.image...), Width: 4, Height: 4}, nil
}

func (r *recordingRenderer) html() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastHTML
}

func testCardPNG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	picture.SetNRGBA(1, 1, color.NRGBA{R: 240, G: 80, B: 120, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func testMP4Header() []byte {
	return []byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'}
}

func newRConsoleTestServer(t *testing.T, videoBytes int, reportedSize int64) *httptest.Server {
	t.Helper()
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/x/web-interface/nav":
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"code": -101, "data": map[string]any{"wbi_img": map[string]any{
					"img_url": "https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png",
					"sub_url": "https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png",
				}},
			})
		case "/x/web-interface/view":
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"code": 0, "data": map[string]any{
					"bvid": "BV1xx411c7mD", "aid": 170001, "title": "测试视频",
					"pic": "", "desc": "测试简介", "duration": 65,
					"owner": map[string]any{"name": "测试UP"},
					"stat":  map[string]any{"view": 1000, "like": 100, "danmaku": 20, "coin": 10, "favorite": 30},
					"pages": []any{map[string]any{"cid": 987654, "page": 1, "part": "P1"}},
				},
			})
		case "/x/player/online/total":
			writer.WriteHeader(http.StatusServiceUnavailable)
		case "/x/player/playurl":
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"code": 0, "data": map[string]any{
					"durl": []any{map[string]any{"url": server.URL + "/video.mp4", "size": reportedSize}},
				},
			})
		case "/video.mp4":
			writer.Header().Set("Content-Type", "video/mp4")
			_, _ = writer.Write(testMP4Header())
			_, _ = writer.Write(bytes.Repeat([]byte{0x11}, videoBytes))
		default:
			http.NotFound(writer, request)
		}
	}))
	return server
}

func newTestPlugin(t *testing.T, server *httptest.Server, tempDir string) *plugin {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	instance := New(Options{
		HTTPClient: server.Client(), APIBase: server.URL, TempDir: tempDir,
		Logger: logger, Workers: 1, QueueSize: 8,
	})
	plugin, ok := instance.(*plugin)
	if !ok {
		t.Fatalf("New returned %T", instance)
	}
	return plugin
}

func testEvent() *sdk.Event {
	return &sdk.Event{
		PostType: "message", MessageType: "group", SelfID: 10001,
		UserID: 30001, GroupID: 20001,
		Message: []sdk.Segment{sdk.Text("看看 BV1xx411c7mD")},
	}
}

func testContext(sender *captureSender, renderer *captureRenderer, values map[string]any) *sdk.Context {
	raw := make(map[string]json.RawMessage, len(values))
	for key, value := range values {
		data, _ := json.Marshal(value)
		raw[key] = data
	}
	return &sdk.Context{
		Event: testEvent(), Sender: sender, Render: renderer,
		Runtime: sdk.RuntimeContext{AccountID: 10001, UserID: 30001, GroupID: 20001, MessageType: "group"},
		Store:   newTestStore(), Config: staticConfig{values: raw},
	}
}

func TestRConsoleConcurrentGroupsShareOneCardRender(t *testing.T) {
	server := newRConsoleTestServer(t, 0, 0)
	defer server.Close()
	plugin := newTestPlugin(t, server, t.TempDir())
	sender := newCaptureSender()
	renderer := &captureRenderer{image: sdk.RenderImage{Data: testCardPNG(t), Width: 4, Height: 4}}
	sharedStore := newTestStore()

	const groups = 10
	var wait sync.WaitGroup
	errors := make(chan error, groups)
	for index := 0; index < groups; index++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			eventContext := testContext(sender, renderer, map[string]any{"send_video": false})
			eventContext.Store = sharedStore
			groupID := int64(20001 + index)
			eventContext.Event.GroupID = groupID
			eventContext.Runtime.GroupID = groupID
			if result, err := plugin.handleMessage(context.Background(), eventContext); err != nil || result != sdk.Stop {
				errors <- fmt.Errorf("handleMessage(%d) = %v, %v", index, result, err)
			}
		}(index)
	}
	wait.Wait()
	close(errors)
	for err := range errors {
		t.Error(err)
	}
	if calls := renderer.calls.Load(); calls != 1 {
		t.Fatalf("render calls = %d, want one shared render", calls)
	}
	for index := 0; index < groups; index++ {
		outgoing := sender.next(t)
		if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" {
			t.Fatalf("outbound %d = %#v", index, outgoing.Message)
		}
	}
}

func TestRConsoleOnlineFailureStillRendersCard(t *testing.T) {
	server := newRConsoleTestServer(t, 0, 0)
	defer server.Close()
	plugin := newTestPlugin(t, server, t.TempDir())
	sender := newCaptureSender()
	renderer := &captureRenderer{image: sdk.RenderImage{Data: testCardPNG(t), Width: 4, Height: 4}}
	ctx := testContext(sender, renderer, map[string]any{"send_video": false})
	result, err := plugin.handleMessage(context.Background(), ctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("handleMessage = %v, %v", result, err)
	}
	if renderer.calls.Load() != 1 {
		t.Fatalf("render calls = %d", renderer.calls.Load())
	}
	outgoing := sender.next(t)
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" {
		t.Fatalf("online failure degraded the card: %#v", outgoing.Message)
	}
}

func TestRConsoleCachedCardSkipsOnlineAndCover(t *testing.T) {
	coverBytes := testCoverJPEG(t)
	var onlineCalls, coverCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case request.URL.Path == "/x/web-interface/view":
			writer.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"code": 0, "data": map[string]any{
					"bvid": "BV1xx411c7mD", "aid": 170001, "title": "测试视频",
					"pic": "https://i0.hdslb.com/bfs/archive/cover.jpg", "desc": "测试简介", "duration": 65,
					"owner": map[string]any{"name": "测试UP"},
					"stat":  map[string]any{"view": 1000, "like": 100, "danmaku": 20, "coin": 10, "favorite": 30},
					"pages": []any{map[string]any{"cid": 987654, "page": 1, "part": "P1"}},
				},
			})
		case request.URL.Path == "/x/player/online/total":
			onlineCalls.Add(1)
			writer.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"code": 0, "data": map[string]any{"total": "7", "count": "3"},
			})
		case strings.HasSuffix(request.URL.Path, biliCoverDirectSuffix):
			coverCalls.Add(1)
			writer.Header().Set("Content-Type", "image/jpeg")
			_, _ = writer.Write(coverBytes)
		case strings.HasSuffix(request.URL.Path, biliCoverResizeSuffix):
			coverCalls.Add(1)
			writer.Header().Set("Content-Type", "image/jpeg")
			_, _ = writer.Write(coverBytes)
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &biliHostRewriteTransport{base: server.Client().Transport, target: target}}
	var logs bytes.Buffer
	instance, ok := New(Options{
		HTTPClient: client, APIBase: server.URL, TempDir: t.TempDir(),
		Logger: slog.New(slog.NewTextHandler(&logs, nil)), Workers: 1, QueueSize: 8,
	}).(*plugin)
	if !ok {
		t.Fatal("New returned a non-rconsole plugin")
	}
	sender := newCaptureSender()
	renderer := &captureRenderer{image: sdk.RenderImage{Data: testCardPNG(t), Width: 4, Height: 4}}
	store := newTestStore()
	for _, groupID := range []int64{20001, 20002} {
		eventContext := testContext(sender, renderer, map[string]any{"send_video": false})
		eventContext.Store = store
		eventContext.Event.GroupID = groupID
		eventContext.Runtime.GroupID = groupID
		if result, err := instance.handleMessage(context.Background(), eventContext); err != nil || result != sdk.Stop {
			t.Fatalf("group %d handleMessage = %v, %v", groupID, result, err)
		}
		outgoing := sender.next(t)
		if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" {
			t.Fatalf("group %d outbound = %#v", groupID, outgoing.Message)
		}
	}
	if calls := renderer.calls.Load(); calls != 1 {
		t.Fatalf("render calls = %d, want the second group to reuse the cached card", calls)
	}
	if onlineCalls.Load() != 1 {
		t.Fatalf("online calls = %d, want cache hit to skip the online request", onlineCalls.Load())
	}
	if coverCalls.Load() != 1 {
		t.Fatalf("cover calls = %d, want cache hit to skip the cover request", coverCalls.Load())
	}
	meta := videoMeta{BVID: "BV1xx411c7mD", Title: "测试视频", Page: 1}
	key := biliCardCacheKey(10001, meta)
	if ttl := store.ttls[key]; ttl != biliCardCacheTTL {
		t.Fatalf("Bilibili card cache TTL = %s, want %s", ttl, biliCardCacheTTL)
	}
	logText := logs.String()
	if !strings.Contains(logText, "card_cache_hit=true") {
		t.Fatalf("timing log did not record the cache hit: %s", logText)
	}
	if !strings.Contains(logText, "send_ms=") || !strings.Contains(logText, "card_bytes=") || !strings.Contains(logText, "card_fmt=") {
		t.Fatalf("timing log fields missing: %s", logText)
	}
}

func TestBiliCardCacheKeyIgnoresOnlineAndHashesTitle(t *testing.T) {
	meta := videoMeta{BVID: "BV1xx411c7mD", Title: "测试视频", Page: 1}
	base := biliCardCacheKey(10001, meta)
	meta.Online = &onlineViewers{Total: 7, Count: 3}
	if key := biliCardCacheKey(10001, meta); key != base {
		t.Fatalf("online counters changed the card key: %q vs %q", key, base)
	}
	if !strings.HasPrefix(base, "rconsole:card:v20:10001:BV1xx411c7mD:1:") {
		t.Fatalf("card key = %q, want the v20 title-hash format", base)
	}
	meta.Title = "另一个标题"
	if key := biliCardCacheKey(10001, meta); key == base {
		t.Fatalf("title change did not rotate the card key: %q", key)
	}
}

type b23Transport struct {
	target *url.URL
	base   http.RoundTripper
}

func (transport b23Transport) RoundTrip(request *http.Request) (*http.Response, error) {
	if strings.EqualFold(request.URL.Hostname(), "b23.tv") {
		clone := request.Clone(request.Context())
		clone.URL.Scheme = transport.target.Scheme
		clone.URL.Host = transport.target.Host
		return transport.base.RoundTrip(clone)
	}
	return transport.base.RoundTrip(request)
}

func TestRConsoleQQJSONCardsRenderFromBothShareFormats(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		short   bool
	}{
		{
			name: "miniapp qqdocurl b23",
			payload: `{"app":"com.tencent.miniapp_01","meta":{"detail_1":{` +
				`"qqdocurl":"https:\/\/b23.tv\/abc123"}}}`,
			short: true,
		},
		{
			name: "structmsg news jumpUrl",
			payload: `{"app":"com.tencent.structmsg","meta":{"news":{` +
				`"jumpUrl":"https://www.bilibili.com/video/BV1xx411c7mD"}}}`,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			server := newRConsoleTestServer(t, 0, 0)
			defer server.Close()
			instance := newTestPlugin(t, server, t.TempDir())
			if test.short {
				redirectServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					if request.URL.Path != "/abc123" {
						http.NotFound(writer, request)
						return
					}
					http.Redirect(writer, request, "https://www.bilibili.com/video/BV1xx411c7mD", http.StatusFound)
				}))
				defer redirectServer.Close()
				target, err := url.Parse(redirectServer.URL)
				if err != nil {
					t.Fatal(err)
				}
				instance.resolver = newShortResolver(&http.Client{
					Transport: b23Transport{target: target, base: http.DefaultTransport},
				})
			}
			sender := newCaptureSender()
			renderer := &captureRenderer{image: sdk.RenderImage{Data: testCardPNG(t), Width: 4, Height: 4}}
			ctx := testContext(sender, renderer, map[string]any{"send_video": false})
			ctx.Event.Message = []sdk.Segment{{
				Type: "json", Data: map[string]any{"data": test.payload},
			}}
			result, err := instance.acceptJSONCard(context.Background(), ctx)
			if err != nil || result != sdk.AcceptReturn {
				t.Fatalf("acceptJSONCard = %v, %v", result, err)
			}
			if renderer.calls.Load() != 1 {
				t.Fatalf("render calls = %d", renderer.calls.Load())
			}
			outgoing := sender.next(t)
			if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" {
				t.Fatalf("QQ card outbound = %#v", outgoing.Message)
			}
		})
	}
}

func TestRConsoleQQJSONCardRejectsForgedHost(t *testing.T) {
	server := newRConsoleTestServer(t, 0, 0)
	defer server.Close()
	instance := newTestPlugin(t, server, t.TempDir())
	sender := newCaptureSender()
	renderer := &captureRenderer{image: sdk.RenderImage{Data: testCardPNG(t), Width: 4, Height: 4}}
	ctx := testContext(sender, renderer, map[string]any{"send_video": false})
	ctx.Event.Message = []sdk.Segment{{
		Type: "json",
		Data: map[string]any{"data": `{"app":"com.tencent.miniapp_01","meta":{"detail_1":{"qqdocurl":"https://evil.example/video/BV1xx411c7mD"}}}`},
	}}
	result, err := instance.acceptJSONCard(context.Background(), ctx)
	if err != nil || result != sdk.AcceptNextPlugin {
		t.Fatalf("forged card accept = %v, %v", result, err)
	}
	if renderer.calls.Load() != 0 {
		t.Fatalf("forged card triggered %d renders", renderer.calls.Load())
	}
	select {
	case outgoing := <-sender.ch:
		t.Fatalf("forged card sent %#v", outgoing)
	default:
	}
}

func TestRConsoleFastCardThenBackgroundVideo(t *testing.T) {
	tempDir := t.TempDir()
	server := newRConsoleTestServer(t, 512<<10, 512<<10)
	defer server.Close()
	plugin := newTestPlugin(t, server, tempDir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := plugin.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		_ = plugin.Stop(stopCtx)
	}()
	sender := newCaptureSender()
	renderer := &captureRenderer{image: sdk.RenderImage{Data: testCardPNG(t), Width: 4, Height: 4}}
	eventContext := testContext(sender, renderer, nil)
	if result, err := plugin.handleMessage(ctx, eventContext); err != nil || result != sdk.Stop {
		t.Fatalf("handleMessage = %v, %v", result, err)
	}
	first := sender.next(t)
	if len(first.Message) != 1 || first.Message[0].Type != "image" {
		t.Fatalf("first outbound = %#v", first.Message)
	}
	second := sender.next(t)
	if len(second.Message) != 1 || second.Message[0].Type != "video" {
		t.Fatalf("second outbound = %#v", second.Message)
	}
	sender.mu.Lock()
	videoOK := append([]bool(nil), sender.videoOK...)
	sender.mu.Unlock()
	if len(videoOK) != 1 || !videoOK[0] {
		t.Fatalf("video temp file was missing at send time: %v", videoOK)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		entries, err := os.ReadDir(tempDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("temp video was not removed: %v", entries)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRConsoleVideoLimitCircuitBreaker(t *testing.T) {
	tempDir := t.TempDir()
	server := newRConsoleTestServer(t, 2<<20, 0)
	defer server.Close()
	plugin := newTestPlugin(t, server, tempDir)
	ctx := context.Background()
	path, written, err := plugin.downloadVideo(ctx, server.URL+"/video.mp4", 1<<20)
	if err == nil || path != "" || written != 0 {
		t.Fatalf("oversized download = %q %d %v", path, written, err)
	}
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("oversized download left files: %v", entries)
	}
}

func TestRConsoleVideoOverLimitSendsLink(t *testing.T) {
	tempDir := t.TempDir()
	server := newRConsoleTestServer(t, 0, 2<<20)
	defer server.Close()
	plugin := newTestPlugin(t, server, tempDir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := plugin.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		_ = plugin.Stop(stopCtx)
	}()
	sender := newCaptureSender()
	renderer := &captureRenderer{image: sdk.RenderImage{Data: testCardPNG(t), Width: 4, Height: 4}}
	eventContext := testContext(sender, renderer, map[string]any{"max_video_mb": 1})
	if result, err := plugin.handleMessage(ctx, eventContext); err != nil || result != sdk.Stop {
		t.Fatalf("handleMessage = %v, %v", result, err)
	}
	first := sender.next(t)
	if len(first.Message) != 1 || first.Message[0].Type != "image" {
		t.Fatalf("first outbound = %#v", first.Message)
	}
	second := sender.next(t)
	if len(second.Message) != 1 || second.Message[0].Type != "text" {
		t.Fatalf("second outbound = %#v", second.Message)
	}
	text, _ := second.Message[0].Data["text"].(string)
	if !bytes.Contains([]byte(text), []byte("https://www.bilibili.com/video/BV1xx411c7mD")) {
		t.Fatalf("link fallback text = %q", text)
	}
}

func TestRConsoleHelpAndDisabled(t *testing.T) {
	server := newRConsoleTestServer(t, 0, 0)
	defer server.Close()
	plugin := newTestPlugin(t, server, t.TempDir())
	sender := newCaptureSender()
	renderer := &captureRenderer{}
	eventContext := testContext(sender, renderer, nil)
	eventContext.Event.Message = []sdk.Segment{sdk.Text("#R帮助")}
	if result, err := plugin.handleHelp(context.Background(), eventContext); err != nil || result != sdk.Stop {
		t.Fatalf("handleHelp = %v, %v", result, err)
	}
	outgoing := sender.next(t)
	if len(outgoing.Message) != 2 || outgoing.Message[0].Type != "at" || outgoing.Message[1].Type != "image" {
		t.Fatalf("help card outbound = %#v", outgoing.Message)
	}
	if renderer.calls.Load() != 1 {
		t.Fatalf("help card renders = %d, want 1", renderer.calls.Load())
	}
	// Without a renderer the complete plain menu must still answer, so a build
	// with rendering disabled keeps the old contract.
	textContext := testContext(sender, renderer, nil)
	textContext.Render = nil
	textContext.Event.Message = []sdk.Segment{sdk.Text("#R帮助")}
	if result, err := plugin.handleHelp(context.Background(), textContext); err != nil || result != sdk.Stop {
		t.Fatalf("text handleHelp = %v, %v", result, err)
	}
	textOutgoing := sender.next(t)
	if len(textOutgoing.Message) != 1 || textOutgoing.Message[0].Type != "text" ||
		!strings.Contains(textOutgoing.Message[0].Data["text"].(string), "#R帮助") {
		t.Fatalf("help text fallback = %#v", textOutgoing.Message)
	}
	eventContext.Config = staticConfig{values: map[string]json.RawMessage{"enabled": json.RawMessage("false")}}
	if result, err := plugin.handleHelp(context.Background(), eventContext); err != nil || result != sdk.Next {
		t.Fatalf("disabled handleHelp = %v, %v", result, err)
	}
}

func TestRConsoleHelpCardUsesInjectedGlassBackground(t *testing.T) {
	server := newRConsoleTestServer(t, 0, 0)
	defer server.Close()
	renderer := &recordingRenderer{image: testCardPNG(t)}
	var requested BackgroundImageRequest
	instance := New(Options{
		HTTPClient: server.Client(), APIBase: server.URL, TempDir: t.TempDir(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Workers: 1, QueueSize: 8,
		BackgroundImageWithOrigin: func(_ context.Context, request BackgroundImageRequest) BackgroundImage {
			requested = request
			return BackgroundImage{
				URI: "data:image/png;base64,QUJD", Original: []byte("original"), OriginalMIME: "image/png",
			}
		},
	})
	plugin, ok := instance.(*plugin)
	if !ok {
		t.Fatalf("New returned %T", instance)
	}
	sender := newCaptureSender()
	sender.sequence = -2
	eventContext := testContext(sender, &captureRenderer{}, nil)
	eventContext.Render = renderer
	eventContext.Event.Message = []sdk.Segment{sdk.Text("#R帮助")}
	if result, err := plugin.handleHelp(context.Background(), eventContext); err != nil || result != sdk.Stop {
		t.Fatalf("handleHelp = %v, %v", result, err)
	}
	if requested.AccountID != 10001 || requested.GroupID != 20001 || requested.UserID != 30001 {
		t.Fatalf("background request = %+v", requested)
	}
	html := renderer.html()
	for _, want := range []string{
		`url("data:image/png;base64,QUJD")`, "RCONSOLE MENU · 媒体解析与点歌索引", "#点歌", "#听N",
		`id="ready"`, "backdrop-filter:blur(2px) saturate(1.12)", "backdrop-filter:blur(2px) saturate(1.08)",
		"background:linear-gradient(168deg,rgba(255,255,255,.10)", "background:rgba(255,255,255,.07)",
		"border-radius:22px", "OTONASHI · 音无",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("rconsole help card misses %q", want)
		}
	}
	for _, stale := range []string{"inset 0 0 0 8px #FFFFFF", ".container::after"} {
		if strings.Contains(html, stale) {
			t.Fatalf("legacy poster frame remains: %q", stale)
		}
	}
	outgoing := sender.next(t)
	if len(outgoing.Message) != 2 || outgoing.Message[1].Type != "image" {
		t.Fatalf("help card outbound = %#v", outgoing.Message)
	}
	if renderer.calls.Load() != 1 {
		t.Fatalf("render calls = %d, want 1", renderer.calls.Load())
	}
	if _, err := eventContext.Store.Get(context.Background(), pluginkit.OriginMessageKey(10001, -1)); err != nil {
		t.Fatalf("signed help card origin receipt missing: %v", err)
	}
}

func TestRConsoleHelpCardCacheRendersOnceAndKeepsOrigin(t *testing.T) {
	server := newRConsoleTestServer(t, 0, 0)
	defer server.Close()
	var requested atomic.Int32
	instance := New(Options{
		HTTPClient: server.Client(), APIBase: server.URL, TempDir: t.TempDir(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Workers: 1, QueueSize: 8,
		BackgroundImageWithOrigin: func(context.Context, BackgroundImageRequest) BackgroundImage {
			requested.Add(1)
			return BackgroundImage{
				URI: "data:image/png;base64,QUJD", Original: []byte("original"), OriginalMIME: "image/png",
			}
		},
	})
	plugin, ok := instance.(*plugin)
	if !ok {
		t.Fatalf("New returned %T", instance)
	}
	renderer := &recordingRenderer{image: testCardPNG(t)}
	sender := newCaptureSender()
	eventContext := testContext(sender, &captureRenderer{}, nil)
	eventContext.Render = renderer
	eventContext.Event.Message = []sdk.Segment{sdk.Text("#R帮助")}
	for call := 0; call < 2; call++ {
		if result, err := plugin.handleHelp(context.Background(), eventContext); err != nil || result != sdk.Stop {
			t.Fatalf("handleHelp %d = %v, %v", call, result, err)
		}
		outgoing := sender.next(t)
		if len(outgoing.Message) != 2 || outgoing.Message[0].Type != "at" || outgoing.Message[1].Type != "image" {
			t.Fatalf("help reply %d = %#v", call, outgoing.Message)
		}
	}
	if renderer.calls.Load() != 1 {
		t.Fatalf("help renders = %d, want 1", renderer.calls.Load())
	}
	if requested.Load() != 1 {
		t.Fatalf("hero picks = %d, want the 30m slot to pin one", requested.Load())
	}
	for _, messageID := range []int64{1, 2} {
		if _, err := eventContext.Store.Get(context.Background(), pluginkit.OriginMessageKey(10001, messageID)); err != nil {
			t.Fatalf("help reply %d missing origin receipt: %v", messageID, err)
		}
	}
}

func TestValidateMP4(t *testing.T) {
	directory := t.TempDir()
	valid := filepath.Join(directory, "valid.mp4")
	if err := os.WriteFile(valid, testMP4Header(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateMP4(valid); err != nil {
		t.Fatal(err)
	}
	invalid := filepath.Join(directory, "invalid.mp4")
	if err := os.WriteFile(invalid, []byte("not mp4"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateMP4(invalid); err == nil {
		t.Fatal("non-MP4 file accepted")
	}
	if err := validateMP4(filepath.Join(directory, "missing.mp4")); err == nil {
		t.Fatal("missing file accepted")
	}
}

func TestRConsoleCardTemplateRendersDataURI(t *testing.T) {
	server := newRConsoleTestServer(t, 0, 0)
	defer server.Close()
	plugin := newTestPlugin(t, server, t.TempDir())
	meta := videoMeta{
		BVID: "BV1xx411c7mD", Title: "标题", Owner: "UP", Desc: "简介",
		URL: canonicalVideoURL("BV1xx411c7mD"), Stats: videoStat{View: 1234, Like: 56},
	}
	data := buildCardData(meta)
	data.Cover = template.URL("data:image/jpeg;base64,AAAA")
	data.HasCover = true
	html, err := plugin.template.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(html, "ZgotmplZ") {
		t.Fatal("html/template rejected the cover data URI")
	}
	if !strings.Contains(html, "data:image/jpeg;base64,AAAA") {
		t.Fatal("cover data URI missing from card HTML")
	}
}

func TestBuildCardDataCarriesCover(t *testing.T) {
	const cover = "https://i0.hdslb.com/bfs/archive/cover.jpg"
	data := buildCardData(videoMeta{BVID: "BV1xx411c7mD", Cover: cover})
	if string(data.Cover) != cover {
		t.Fatalf("card cover = %q, want %q", data.Cover, cover)
	}
}

func TestRConsoleCardEmbedsRealCoverInsteadOfPlaceholder(t *testing.T) {
	coverServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(testCardPNG(t))
	}))
	defer coverServer.Close()
	server := newRConsoleTestServer(t, 0, 0)
	defer server.Close()
	plugin := newTestPlugin(t, server, t.TempDir())
	renderer := &recordingRenderer{image: testCardPNG(t)}
	store := newTestStore()
	meta := videoMeta{
		BVID: "BV1ftaJ6qE7X", Title: "封面测试", Owner: "UP", Desc: "简介", Page: 1,
		Cover: coverServer.URL + "/cover.png", URL: canonicalVideoURL("BV1ftaJ6qE7X"),
		Stats: videoStat{View: 1234, Like: 56, Coin: 78, Favorite: 9, Share: 10, Reply: 11},
	}
	result := plugin.renderCard(context.Background(), store, renderer, 10001, meta, "fallback")
	if !result.Image {
		t.Fatalf("renderCard returned text fallback: %v", result.Err)
	}
	html := renderer.html()
	if !strings.Contains(html, `src="data:image/jpeg;base64,`) {
		t.Fatal("real cover data URI missing from card HTML")
	}
	if !strings.Contains(html, `class="cover-wrap"`) || !strings.Contains(html, `class="cover-frame"`) || !strings.Contains(html, `grid-template-columns:repeat(6,minmax(0,1fr))`) {
		t.Fatal("real cover card did not use the cover frame and dynamic six-column stats strip")
	}
	if strings.Contains(html, `<div class="placeholder">`) || strings.Contains(html, `url("data:image/`) {
		t.Fatal("card still rendered the fallback placeholder or a cover backdrop")
	}
	if !strings.Contains(html, `<span>BILIBILI · VIDEO</span>`) {
		t.Fatal("real cover card missing balanced footer note")
	}
	cacheKey := biliCardCacheKey(10001, meta)
	if _, err := store.Get(context.Background(), cacheKey); err != nil {
		t.Fatalf("successful cover card was not cached: %v", err)
	}
}

func TestRConsoleCoverFailureIsNotCached(t *testing.T) {
	coverServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		http.Error(writer, "forbidden", http.StatusForbidden)
	}))
	defer coverServer.Close()
	server := newRConsoleTestServer(t, 0, 0)
	defer server.Close()
	plugin := newTestPlugin(t, server, t.TempDir())
	renderer := &recordingRenderer{image: testCardPNG(t)}
	store := newTestStore()
	meta := videoMeta{
		BVID: "BV1ftaJ6qE7X", Title: "失败测试", Owner: "UP", Desc: "简介", Page: 1,
		Cover: coverServer.URL + "/cover.png", URL: canonicalVideoURL("BV1ftaJ6qE7X"),
	}
	for attempt := 0; attempt < 2; attempt++ {
		result := plugin.renderCard(context.Background(), store, renderer, 10001, meta, "fallback")
		if !result.Image {
			t.Fatalf("attempt %d returned text fallback: %v", attempt, result.Err)
		}
		if !strings.Contains(renderer.html(), `class="oto-glass-wash"`) {
			t.Fatalf("attempt %d did not render the crystal-glass wash", attempt)
		}
		if strings.Contains(renderer.html(), `class="cover-wrap"`) || strings.Contains(renderer.html(), `<img`) {
			t.Fatalf("attempt %d rendered a broken cover frame", attempt)
		}
	}
	cacheKey := biliCardCacheKey(10001, meta)
	if _, err := store.Get(context.Background(), cacheKey); !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("cover failure was cached: %v", err)
	}
	if calls := renderer.calls.Load(); calls != 2 {
		t.Fatalf("render calls = %d, want 2 uncached renders", calls)
	}
}

func TestReadSettings(t *testing.T) {
	config := readSettings(staticConfig{values: map[string]json.RawMessage{
		"enabled":      json.RawMessage("false"),
		"send_video":   json.RawMessage("false"),
		"max_video_mb": json.RawMessage("70"),
	}})
	if config.Enabled || config.SendVideo || config.MaxVideoMB != 70 {
		t.Fatalf("settings = %+v", config)
	}
	config = readSettings(staticConfig{values: map[string]json.RawMessage{
		"max_video_mb": json.RawMessage("0"),
	}})
	if !config.Enabled || !config.SendVideo || config.MaxVideoMB != defaultMaxVideoMB {
		t.Fatalf("default settings = %+v", config)
	}
}
