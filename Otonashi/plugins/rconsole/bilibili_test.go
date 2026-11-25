package rconsole

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
			if request.URL.Query().Get("w_rid") == "" {
				t.Errorf("view request was not WBI-signed")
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
	if viewCalls.Load() != 1 || navCalls.Load() != 1 {
		t.Fatalf("cache miss: view=%d nav=%d", viewCalls.Load(), navCalls.Load())
	}
	stream, size, err := client.playURL(context.Background(), meta)
	if err != nil {
		t.Fatal(err)
	}
	if stream != "https://cdn.example/video.mp4" || size != 123 || playCalls.Load() != 1 {
		t.Fatalf("playURL = %q %d calls=%d", stream, size, playCalls.Load())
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
