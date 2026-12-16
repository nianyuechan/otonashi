package rconsole

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type testStore struct {
	mu   sync.Mutex
	data map[string][]byte
	ttls map[string]time.Duration
}

func newTestStore() *testStore {
	return &testStore{data: make(map[string][]byte), ttls: make(map[string]time.Duration)}
}

func (s *testStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.data[key]
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), value...), nil
}

func (s *testStore) Set(_ context.Context, key string, value []byte, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[key] = append([]byte(nil), value...)
	s.ttls[key] = ttl
	return nil
}

func (s *testStore) SetNX(context.Context, string, []byte, time.Duration) (bool, error) {
	return false, nil
}

func (s *testStore) CompareAndSwap(context.Context, string, []byte, []byte, time.Duration) (bool, error) {
	return false, nil
}

func (s *testStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
	return nil
}

func TestBilibiliMetadataAndPlayURL(t *testing.T) {
	var navCalls, viewCalls, playCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/x/web-interface/nav":
			navCalls.Add(1)
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"code": -101, "data": map[string]any{"wbi_img": map[string]any{
					"img_url": "https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png",
					"sub_url": "https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png",
				}},
			})
		case "/x/web-interface/view":
			viewCalls.Add(1)
			if request.URL.Query().Get("w_rid") != "" {
				t.Errorf("anonymous view request was unexpectedly WBI-signed")
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"code": 0, "data": map[string]any{
					"bvid": "BV1xx411c7mD", "aid": 170001, "title": "标题",
					"pic":  "http://i0.hdslb.com/bfs/archive/cover.jpg@320w.webp",
					"desc": "简介", "duration": 3661, "pubdate": 1700000000,
					"owner": map[string]any{"name": "UP"},
					"stat":  map[string]any{"view": 123456, "danmaku": 789, "like": 1000, "coin": 200, "favorite": 300, "share": 400, "reply": 500},
					"pages": []any{map[string]any{"cid": 987654, "page": 1, "part": "P1"}},
				},
			})
		case "/x/player/playurl":
			playCalls.Add(1)
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"code": 0, "data": map[string]any{
					"durl": []any{map[string]any{"url": "https://cdn.example/video.mp4", "size": 123}},
				},
			})
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	client, err := newBiliClient(server.Client(), server.URL, func() time.Time { return time.Unix(1702204169, 0) })
	if err != nil {
		t.Fatal(err)
	}
	store := newTestStore()
	client.bindStore(store)
	meta, err := client.metadata(context.Background(), 10001, videoRef{ID: "BV1xx411c7mD", URL: canonicalVideoURL("BV1xx411c7mD")})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Title != "标题" || meta.Owner != "UP" || meta.CID != 987654 || meta.URL != canonicalVideoURL("BV1xx411c7mD") {
		t.Fatalf("metadata = %+v", meta)
	}
	if meta.Cover != "https://i0.hdslb.com/bfs/archive/cover.jpg" {
		t.Fatalf("cover = %q", meta.Cover)
	}
	if meta.Stats.View != 123456 || meta.Stats.Like != 1000 || meta.Stats.Favorite != 300 ||
		meta.Stats.Share != 400 || meta.Stats.Reply != 500 {
		t.Fatalf("stats = %+v", meta.Stats)
	}
	if _, err := client.metadata(context.Background(), 10001, videoRef{ID: "BV1xx411c7mD"}); err != nil {
		t.Fatal(err)
	}
	if viewCalls.Load() != 1 || navCalls.Load() != 0 {
		t.Fatalf("cache miss: view=%d nav=%d, want no WBI nav before playURL", viewCalls.Load(), navCalls.Load())
	}
	stream, size, err := client.playURL(context.Background(), meta)
	if err != nil {
		t.Fatal(err)
	}
	if stream != "https://cdn.example/video.mp4" || size != 123 || playCalls.Load() != 1 {
		t.Fatalf("playURL = %q %d calls=%d", stream, size, playCalls.Load())
	}
	if navCalls.Load() != 1 {
		t.Fatalf("playURL nav calls = %d, want the lazy WBI fetch to happen exactly once", navCalls.Load())
	}
}

func TestBilibiliMetadataSelectsRequestedPage(t *testing.T) {
	var viewCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if request.URL.Path != "/x/web-interface/view" {
			http.NotFound(writer, request)
			return
		}
		viewCalls.Add(1)
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"code": 0, "data": map[string]any{
				"bvid": "BV1xx411c7mD", "aid": 170001, "title": "多分P", "pic": "",
				"desc": "简介", "duration": 3661, "pubdate": 1700000000,
				"owner": map[string]any{"name": "UP"},
				"stat":  map[string]any{"view": 1, "like": 2, "coin": 3, "favorite": 4, "share": 5, "reply": 6},
				"pages": []any{
					map[string]any{"cid": 111111, "page": 1, "part": "P1"},
					map[string]any{"cid": 222222, "page": 2, "part": "P2"},
				},
			},
		})
	}))
	defer server.Close()

	client, err := newBiliClient(server.Client(), server.URL, func() time.Time { return time.Unix(1702204169, 0) })
	if err != nil {
		t.Fatal(err)
	}
	store := newTestStore()
	client.bindStore(store)
	meta, err := client.metadata(context.Background(), 10001, videoRef{ID: "BV1xx411c7mD", Page: 2})
	if err != nil {
		t.Fatal(err)
	}
	if meta.CID != 222222 || meta.Page != 2 || meta.URL != canonicalVideoURL("BV1xx411c7mD")+"?p=2" {
		t.Fatalf("page metadata = %+v", meta)
	}
	if viewCalls.Load() != 1 {
		t.Fatalf("view calls = %d", viewCalls.Load())
	}
}

func TestBilibiliMetadataDoesNotWaitForWBI(t *testing.T) {
	var navCalls, viewCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/x/web-interface/nav":
			navCalls.Add(1)
			<-request.Context().Done()
		case "/x/web-interface/view":
			viewCalls.Add(1)
			if request.URL.Query().Get("w_rid") != "" {
				t.Errorf("anonymous view request was unexpectedly WBI-signed")
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"code": 0, "data": map[string]any{
					"bvid": "BV1xx411c7mD", "aid": 170001, "title": "匿名可读",
					"pic": "", "desc": "简介", "duration": 65,
					"owner": map[string]any{"name": "UP"},
					"stat":  map[string]any{"view": 1, "like": 2, "coin": 3, "favorite": 4},
					"pages": []any{map[string]any{"cid": 987654, "page": 1, "part": "P1"}},
				},
			})
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	client, err := newBiliClient(server.Client(), server.URL, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	meta, err := client.metadata(ctx, 10001, videoRef{ID: "BV1xx411c7mD"})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Title != "匿名可读" {
		t.Fatalf("metadata = %+v", meta)
	}
	if navCalls.Load() != 0 || viewCalls.Load() != 1 {
		t.Fatalf("nav=%d view=%d, want unsigned view without a WBI nav request", navCalls.Load(), viewCalls.Load())
	}
}

func TestBilibiliViewRetriesWithWBIOnRiskCode(t *testing.T) {
	var navCalls, viewCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/x/web-interface/nav":
			navCalls.Add(1)
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"code": -101, "data": map[string]any{"wbi_img": map[string]any{
					"img_url": "https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png",
					"sub_url": "https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png",
				}},
			})
		case "/x/web-interface/view":
			viewCalls.Add(1)
			if request.URL.Query().Get("w_rid") == "" {
				_ = json.NewEncoder(writer).Encode(map[string]any{"code": -412, "message": "risk control"})
				return
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"code": 0, "data": map[string]any{
					"bvid": "BV1xx411c7mD", "aid": 170001, "title": "签名重试",
					"pic": "", "desc": "简介", "duration": 65,
					"owner": map[string]any{"name": "UP"},
					"stat":  map[string]any{"view": 1, "like": 2, "coin": 3, "favorite": 4},
					"pages": []any{map[string]any{"cid": 987654, "page": 1, "part": "P1"}},
				},
			})
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	client, err := newBiliClient(server.Client(), server.URL, func() time.Time { return time.Unix(1702204169, 0) })
	if err != nil {
		t.Fatal(err)
	}
	meta, err := client.fetchView(context.Background(), videoRef{ID: "BV1xx411c7mD"})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Title != "签名重试" {
		t.Fatalf("metadata = %+v", meta)
	}
	if viewCalls.Load() != 2 || navCalls.Load() != 1 {
		t.Fatalf("view=%d nav=%d, want one unsigned attempt, one signed retry and one WBI fetch", viewCalls.Load(), navCalls.Load())
	}
}

func TestBilibiliOnlineTotalParsesStringCounts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if request.URL.Path != "/x/player/online/total" {
			http.NotFound(writer, request)
			return
		}
		if got := request.Header.Get("User-Agent"); got != biliUserAgent {
			t.Errorf("online User-Agent = %q", got)
		}
		if got := request.Header.Get("Referer"); got != "https://www.bilibili.com/" {
			t.Errorf("online Referer = %q", got)
		}
		if request.URL.Query().Get("bvid") != "BV1xx411c7mD" || request.URL.Query().Get("cid") != "987654" {
			t.Errorf("online query = %q", request.URL.RawQuery)
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"code": 0, "data": map[string]any{"total": "73", "count": "29"},
		})
	}))
	defer server.Close()

	client, err := newBiliClient(server.Client(), server.URL, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	viewers, err := client.onlineTotal(context.Background(), "BV1xx411c7mD", 987654)
	if err != nil {
		t.Fatal(err)
	}
	if viewers.Total != 73 || viewers.Count != 29 {
		t.Fatalf("viewers = %+v", viewers)
	}
}

func TestBilibiliOnlineTotalTimeoutIsSoftFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/x/player/online/total" {
			http.NotFound(writer, request)
			return
		}
		<-request.Context().Done()
	}))
	defer server.Close()

	client, err := newBiliClient(server.Client(), server.URL, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if _, err := client.onlineTotal(ctx, "BV1xx411c7mD", 987654); err == nil {
		t.Fatal("online timeout unexpectedly succeeded")
	}
}

func TestBilibiliCoverResizeURL(t *testing.T) {
	for _, test := range []struct {
		name string
		raw  string
		want string
		ok   bool
	}{
		{
			name: "jpg", raw: "https://i0.hdslb.com/bfs/archive/cover.jpg",
			want: "https://i0.hdslb.com/bfs/archive/cover.jpg" + biliCoverResizeSuffix, ok: true,
		},
		{
			name: "png", raw: "https://i1.hdslb.com/bfs/archive/cover.png",
			want: "https://i1.hdslb.com/bfs/archive/cover.png" + biliCoverResizeSuffix, ok: true,
		},
		{
			name: "webp", raw: "https://i2.hdslb.com/bfs/archive/cover.webp",
			want: "https://i2.hdslb.com/bfs/archive/cover.webp" + biliCoverResizeSuffix, ok: true,
		},
		{
			name: "already processed", raw: "https://i0.hdslb.com/bfs/archive/cover.jpg@320w.webp",
			want: "https://i0.hdslb.com/bfs/archive/cover.jpg@320w.webp", ok: false,
		},
		{
			name: "gif", raw: "https://i0.hdslb.com/bfs/archive/cover.gif",
			want: "https://i0.hdslb.com/bfs/archive/cover.gif", ok: false,
		},
		{
			name: "other host", raw: "https://example.com/cover.jpg",
			want: "https://example.com/cover.jpg", ok: false,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, ok := biliCoverResizeURL(test.raw)
			if got != test.want || ok != test.ok {
				t.Fatalf("biliCoverResizeURL(%q) = %q, %v; want %q, %v", test.raw, got, ok, test.want, test.ok)
			}
		})
	}
}

func TestBilibiliCoverDirectJPEGPassesThrough(t *testing.T) {
	source := testCoverJPEG(t)
	var mu sync.Mutex
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mu.Lock()
		paths = append(paths, request.URL.Path)
		mu.Unlock()
		writer.Header().Set("Content-Type", "image/jpeg")
		_, _ = writer.Write(source)
	}))
	defer server.Close()
	client := newBiliCoverTestClient(t, server)
	bili, err := newBiliClient(client, "https://api.bilibili.com", time.Now)
	if err != nil {
		t.Fatal(err)
	}
	uri, err := bili.coverDataURI(context.Background(), "https://i0.hdslb.com/bfs/archive/cover.jpg", 640)
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "data:image/jpeg;base64,"
	if !strings.HasPrefix(uri, prefix) {
		t.Fatalf("cover URI = %q", uri[:min(len(uri), 32)])
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri, prefix))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, source) {
		t.Fatalf("direct cover was re-encoded: got %d bytes, want %d", len(decoded), len(source))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 1 || !strings.Contains(paths[0], biliCoverDirectSuffix) {
		t.Fatalf("cover requests = %v, want one direct 640x360 request", paths)
	}
}

func TestBilibiliCoverDirectOversizedFallsBack(t *testing.T) {
	oversized := testCoverJPEGSize(t, 1000, 1000)
	resized := testCoverJPEG(t)
	var mu sync.Mutex
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mu.Lock()
		paths = append(paths, request.URL.Path)
		mu.Unlock()
		writer.Header().Set("Content-Type", "image/jpeg")
		if strings.Contains(request.URL.Path, biliCoverDirectSuffix) {
			_, _ = writer.Write(oversized)
			return
		}
		_, _ = writer.Write(resized)
	}))
	defer server.Close()
	client := newBiliCoverTestClient(t, server)
	bili, err := newBiliClient(client, "https://api.bilibili.com", time.Now)
	if err != nil {
		t.Fatal(err)
	}
	uri, err := bili.coverDataURI(context.Background(), "https://i0.hdslb.com/bfs/archive/cover.jpg", 640)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(uri, "data:image/jpeg;base64,") {
		t.Fatalf("cover URI = %q", uri[:min(len(uri), 32)])
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 2 || !strings.Contains(paths[0], biliCoverDirectSuffix) || !strings.Contains(paths[1], biliCoverResizeSuffix) {
		t.Fatalf("cover requests = %v, want direct oversized then resized fallback", paths)
	}
}

func testCoverJPEG(t *testing.T) []byte {
	t.Helper()
	return testCoverJPEGSize(t, 640, 360)
}

func testCoverJPEGSize(t *testing.T, width, height int) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, width, height)), &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestNewBiliHTTPClientUsesDedicatedPool(t *testing.T) {
	client := newBiliHTTPClient()
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport = %T, want *http.Transport", client.Transport)
	}
	if transport.MaxIdleConns != 64 || transport.MaxIdleConnsPerHost != 16 {
		t.Fatalf("idle pool = %d/%d, want 64/16", transport.MaxIdleConns, transport.MaxIdleConnsPerHost)
	}
	if transport.IdleConnTimeout != 60*time.Second {
		t.Fatalf("idle timeout = %s, want 60s", transport.IdleConnTimeout)
	}
	if !transport.ForceAttemptHTTP2 {
		t.Fatal("ForceAttemptHTTP2 is false")
	}
}

// biliHostRewriteTransport sends requests addressed to i0.hdslb.com to a local
// httptest server, so cover URL rewriting can be exercised without real DNS.
type biliHostRewriteTransport struct {
	base   http.RoundTripper
	target *url.URL
}

func (t *biliHostRewriteTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	clone := request.Clone(request.Context())
	clone.URL.Scheme = t.target.Scheme
	clone.URL.Host = t.target.Host
	clone.Host = ""
	return t.base.RoundTrip(clone)
}

func newBiliCoverTestClient(t *testing.T, server *httptest.Server) *http.Client {
	t.Helper()
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Transport: &biliHostRewriteTransport{base: http.DefaultTransport, target: target}}
}

func TestBilibiliCoverDataURIUsesResizedURL(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mu.Lock()
		paths = append(paths, request.URL.Path)
		mu.Unlock()
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(testCardPNG(t))
	}))
	defer server.Close()
	client := newBiliCoverTestClient(t, server)
	bili, err := newBiliClient(client, "https://api.bilibili.com", time.Now)
	if err != nil {
		t.Fatal(err)
	}
	uri, err := bili.coverDataURI(context.Background(), "https://i0.hdslb.com/bfs/archive/cover.jpg", 640)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(uri, "data:image/jpeg;base64,") {
		t.Fatalf("cover URI = %q", uri[:min(len(uri), 32)])
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 2 {
		t.Fatalf("cover requests = %v, want direct then resized requests", paths)
	}
	if !strings.Contains(paths[0], biliCoverDirectSuffix) {
		t.Fatalf("first cover path = %q, want direct suffix", paths[0])
	}
	if !strings.Contains(paths[1], biliCoverResizeSuffix) {
		t.Fatalf("second cover path = %q, want resize suffix", paths[1])
	}
}

func TestBilibiliCoverDataURIFallsBackToOriginalURL(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mu.Lock()
		paths = append(paths, request.URL.Path)
		mu.Unlock()
		if strings.Contains(request.URL.Path, biliCoverResizeSuffix) {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(testCardPNG(t))
	}))
	defer server.Close()
	client := newBiliCoverTestClient(t, server)
	bili, err := newBiliClient(client, "https://api.bilibili.com", time.Now)
	if err != nil {
		t.Fatal(err)
	}
	uri, err := bili.coverDataURI(context.Background(), "https://i0.hdslb.com/bfs/archive/cover.jpg", 640)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(uri, "data:image/jpeg;base64,") {
		t.Fatalf("cover URI = %q", uri[:min(len(uri), 32)])
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 3 {
		t.Fatalf("cover requests = %v, want direct then resized then original", paths)
	}
	if !strings.Contains(paths[0], biliCoverDirectSuffix) {
		t.Fatalf("direct cover path = %q, want direct suffix", paths[0])
	}
	if !strings.Contains(paths[1], biliCoverResizeSuffix) {
		t.Fatalf("first fallback cover path = %q, want resize suffix", paths[1])
	}
	if strings.Contains(paths[2], "@") {
		t.Fatalf("last fallback cover path = %q, want the original URL", paths[2])
	}
}

type onlineHangTransport func(*http.Request) (*http.Response, error)

func (f onlineHangTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestBilibiliOnlineTimeoutDoesNotBlockCard(t *testing.T) {
	var onlineStarted, onlineCanceled, onlineHadDeadline atomic.Bool
	var onlineDeadline atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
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
					"bvid": "BV1xx411c7mD", "aid": 170001, "title": "测试视频", "pic": "",
					"desc": "测试简介", "duration": 65, "pubdate": 1700000000,
					"owner": map[string]any{"name": "测试UP"},
					"stat":  map[string]any{"view": 1000, "like": 100, "danmaku": 20, "coin": 10, "favorite": 30},
					"pages": []any{map[string]any{"cid": 987654, "page": 1, "part": "P1"}},
				},
			})
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	// A deterministic fake transport for the optional online request: it hangs
	// until the request context expires, records the deadline it was given and
	// only then returns, so the handler can only finish after the budget fired.
	baseTransport := server.Client().Transport
	fixedNow := time.Now()
	httpClient := &http.Client{Transport: onlineHangTransport(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path != "/x/player/online/total" {
			return baseTransport.RoundTrip(request)
		}
		onlineStarted.Store(true)
		if deadline, ok := request.Context().Deadline(); ok {
			onlineDeadline.Store(deadline.UnixNano())
			onlineHadDeadline.Store(true)
		}
		<-request.Context().Done()
		onlineCanceled.Store(true)
		return nil, request.Context().Err()
	})}

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	instance, ok := New(Options{
		HTTPClient: httpClient, APIBase: server.URL, TempDir: t.TempDir(),
		Logger: logger, Workers: 1, QueueSize: 8,
		Now: func() time.Time { return fixedNow },
	}).(*plugin)
	if !ok {
		t.Fatal("New returned a non-rconsole plugin")
	}
	sender := newCaptureSender()
	renderer := &recordingRenderer{image: testCardPNG(t)}
	eventContext := testContext(sender, nil, map[string]any{"send_video": false})
	eventContext.Render = renderer

	handlerDone := make(chan error, 1)
	go func() {
		_, err := instance.handleMessage(context.Background(), eventContext)
		handlerDone <- err
	}()
	// 30s deadlock watchdog only; no wall-clock latency bounds. The lower-bound
	// proof is deterministic: the fake transport hangs until the request context
	// expires and sets onlineCanceled before returning (happens-before the
	// handler receiving the online result), and the recorded deadline must equal
	// fixedNow + 800ms (+/-1ms), so a budget change (e.g. 800ms -> 60s) fails.
	select {
	case err := <-handlerDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		server.CloseClientConnections()
		t.Fatal("Bilibili handler did not return while online/total was hanging; want the 800 ms online budget to cancel it")
	}
	if !onlineStarted.Load() {
		t.Fatal("online/total request was not attempted")
	}
	if !onlineCanceled.Load() {
		t.Fatal("handler returned before the 800 ms online budget canceled the hanging request")
	}
	if !onlineHadDeadline.Load() {
		t.Fatal("online/total request context had no deadline")
	}
	if got := time.Unix(0, onlineDeadline.Load()).Sub(fixedNow); got < onlineTimeout-time.Millisecond || got > onlineTimeout+time.Millisecond {
		t.Fatalf("online budget = %v, want %v +/-1ms", got, onlineTimeout)
	}
	html := renderer.html()
	if !strings.Contains(html, "测试视频") {
		t.Fatal("card did not render while online/total was still hanging")
	}
	if strings.Contains(html, "人在看") {
		t.Fatal("online pill was rendered even though online/total timed out")
	}
	if logText := logs.String(); !strings.Contains(logText, "online_ms=") || !strings.Contains(logText, "total_ms=") ||
		!strings.Contains(logText, "cover_ms=") || !strings.Contains(logText, "render_ms=") ||
		!strings.Contains(logText, "send_ms=") || !strings.Contains(logText, "card_bytes=") ||
		!strings.Contains(logText, "card_fmt=") || !strings.Contains(logText, "card_cache_hit=") {
		t.Fatalf("timing log fields missing: %s", logText)
	}
}

func TestParseOnlineCount(t *testing.T) {
	for _, test := range []struct {
		name string
		raw  json.RawMessage
		want int64
		err  bool
	}{
		{name: "string", raw: json.RawMessage(`"73"`), want: 73},
		{name: "number", raw: json.RawMessage(`29`), want: 29},
		{name: "blank", raw: json.RawMessage(`""`), err: true},
		{name: "null", raw: json.RawMessage(`null`), err: true},
		{name: "garbage", raw: json.RawMessage(`{"n":1}`), err: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseOnlineCount(test.raw)
			if test.err {
				if err == nil {
					t.Fatalf("parseOnlineCount(%s) unexpectedly succeeded: %d", test.raw, got)
				}
				return
			}
			if err != nil || got != test.want {
				t.Fatalf("parseOnlineCount(%s) = %d, %v; want %d", test.raw, got, err, test.want)
			}
		})
	}
}
