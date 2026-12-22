package rconsole

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/json"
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
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	renderclient "github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const miyousheTestPostID = "58931234"

func newMiyousheTestPlugin(t *testing.T, server *httptest.Server, imageFetcher MiyousheImageFetcher, videoOpener MiyousheVideoOpener) *plugin {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	options := Options{
		APIBase: "http://127.0.0.1:1", XHHAPIBase: "http://127.0.0.1:1", NeteaseAPIBase: "http://127.0.0.1:1",
		TempDir: t.TempDir(), Logger: logger, Workers: 1, QueueSize: 8,
		MiyousheImageFetcher: imageFetcher, MiyousheVideoOpener: videoOpener,
	}
	if server != nil {
		options.MiyousheHTTPClient = server.Client()
		options.MiyousheAPIBase = server.URL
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

func miyoushePostFixture() map[string]any {
	post := map[string]any{
		"post_id":            miyousheTestPostID,
		"subject":            "往世乐土里的黄昏：一份写给新手的完整攻略",
		"content":            `{"describe":"黄昏的光落在往世乐土的旧城墙上，这篇攻略记录了路线、配队和三个容易错过的宝箱位置。","imgs":["https://upload.miyoushe.com/bfs/article/content1.jpg"]}`,
		"structured_content": `[{"insert":"开场先沿着海岸线走，"},{"insert":{"image":"https://upload.miyoushe.com/bfs/article/inline.png"}},{"insert":"\n最后回到传送点。"}]`,
		"images": []any{
			"https://upload.miyoushe.com/bfs/article/one.png",
			"http://upload.miyoushe.com/bfs/article/two.png",
			"https://upload.miyoushe.com/bfs/article/one.png",
		},
		"cover":      "https://upload.miyoushe.com/bfs/article/cover.png",
		"created_at": int64(1764172800),
		"game_id":    2,
	}
	container := map[string]any{
		"post":  post,
		"user":  map[string]any{"nickname": "海风手账屋"},
		"forum": map[string]any{"name": "官方发布"},
		"topics": []any{
			map[string]any{"name": "攻略"},
			map[string]any{"name": "往世乐土"},
		},
		"stat": map[string]any{
			"view_num": int64(98765), "like_num": int64(4321),
			"reply_num": int64(321), "bookmark_num": int64(876), "forward_num": int64(54),
		},
		"image_list": []any{
			map[string]any{"url": "https://upload.miyoushe.com/bfs/article/three.jpg"},
			map[string]any{"url": "https://upload.miyoushe.com/bfs/article/two.png"},
		},
	}
	return map[string]any{"retcode": 0, "message": "OK", "data": map[string]any{"post": container}}
}

func miyousheVideoFixture() map[string]any {
	post := map[string]any{
		"post_id":    miyousheTestPostID,
		"subject":    "星穹铁道版本短片：三分钟看懂新地图",
		"content":    "<p>这一期用三分钟走完新地图的主线路线。</p>",
		"cover":      "https://upload.miyoushe.com/bfs/article/video-cover.jpg",
		"created_at": int64(1764172800),
		"game_id":    6,
		"images":     []any{},
	}
	container := map[string]any{
		"post":   post,
		"user":   map[string]any{"nickname": "星穹列车播报"},
		"forum":  map[string]any{"name": "官方发布"},
		"topics": []any{map[string]any{"name": "版本前瞻"}},
		"stat": map[string]any{
			"view_num": int64(500000), "like_num": int64(12000),
			"reply_num": int64(900), "bookmark_num": int64(3000), "share_num": int64(700),
		},
		"vod_list": []any{map[string]any{
			"duration": int64(135),
			"cover":    "https://upload.miyoushe.com/bfs/article/vod-cover.jpg",
			"resolutions": []any{
				map[string]any{"url": "https://vod2.myqcloud.com/abc/1080.mp4", "definition": "original", "label": "1080P", "size": int64(80 << 20), "width": 1920, "height": 1080},
				map[string]any{"url": "https://vod2.myqcloud.com/abc/720.mp4", "definition": "hd", "label": "720P", "size": int64(20 << 20), "width": 1280, "height": 720},
				map[string]any{"url": "https://vod2.myqcloud.com/abc/index.m3u8", "size": int64(1), "width": 1920, "height": 1080},
			},
		}},
	}
	return map[string]any{"retcode": 0, "data": map[string]any{"post": container}}
}

func newMiyousheAPIServer(t *testing.T, document func() map[string]any) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	calls := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/post/wapi/getPostFull" {
			http.NotFound(writer, request)
			return
		}
		calls.Add(1)
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(document())
	}))
	return server, calls
}

func TestMiyousheParseLinks(t *testing.T) {
	accepted := []struct {
		raw       string
		wantID    string
		wantGame  string
		wantCanon string
	}{
		{"https://www.miyoushe.com/ys/article/58931234", "58931234", "ys", "https://www.miyoushe.com/ys/article/58931234"},
		{"https://www.miyoushe.com/sr/article/58931234?share_type=1&share_from=qq", "58931234", "sr", "https://www.miyoushe.com/sr/article/58931234"},
		{"https://www.miyoushe.com/article/58931234", "58931234", "", "https://www.miyoushe.com/ys/article/58931234"},
		{"https://m.miyoushe.com/ys/#/article/58931234", "58931234", "ys", "https://www.miyoushe.com/ys/article/58931234"},
		{"https://bbs.mihoyo.com/ys/article/58931234", "58931234", "ys", "https://www.miyoushe.com/ys/article/58931234"},
		{"https://www.miyoushe.com/zzz/article/58931234/", "58931234", "zzz", "https://www.miyoushe.com/zzz/article/58931234"},
		{"https://www.miyoushe.com/bh3/article/58931234?from=app", "58931234", "bh3", "https://www.miyoushe.com/bh3/article/58931234"},
	}
	for _, test := range accepted {
		ref, ok := parseMiyousheRef(test.raw)
		if !ok {
			t.Fatalf("parseMiyousheRef(%q) rejected", test.raw)
		}
		if ref.PostID != test.wantID || ref.GameHint != test.wantGame || ref.URL != test.wantCanon {
			t.Fatalf("parseMiyousheRef(%q) = %+v", test.raw, ref)
		}
		if ref.key() != "mys:"+test.wantID {
			t.Fatalf("ref key = %q", ref.key())
		}
	}

	rejected := []string{
		"https://evilmiyoushe.com/ys/article/1",
		"https://miyoushe.com.evil.example/ys/article/1",
		"http://user@www.miyoushe.com/ys/article/1",
		"https://www.miyoushe.com:8443/ys/article/1",
		"ftp://www.miyoushe.com/ys/article/1",
		"javascript:alert(1)",
		"https://www.miyoushe.com/ys/article/abc",
		"https://www.miyoushe.com/ys/article/",
		"https://www.miyoushe.com/ys/foo/article/1",
		"https://www.miyoushe.com/sr/",
		"https://www.miyoushe.com.evil/ys/article/1",
	}
	for _, raw := range rejected {
		if ref, ok := parseMiyousheRef(raw); ok {
			t.Fatalf("parseMiyousheRef(%q) accepted as %+v", raw, ref)
		}
	}
}

func TestMiyousheParseTextBoundaryAndMultiLink(t *testing.T) {
	text := "先看这个：https://www.miyoushe.com/ys/article/58931234，再看 https://www.miyoushe.com/sr/article/58931235?share_type=1 。"
	refs := parseMiyousheRefs(text)
	if len(refs) != 2 {
		t.Fatalf("text refs = %d, want 2", len(refs))
	}
	if refs[0].PostID != "58931234" || refs[0].GameHint != "ys" || refs[1].PostID != "58931235" || refs[1].GameHint != "sr" {
		t.Fatalf("text refs = %+v", refs)
	}

	if refs := parseMiyousheRefs("联系邮箱 user@www.miyoushe.com/ys/article/58931234 谢谢"); len(refs) != 0 {
		t.Fatalf("email-like userinfo link was accepted: %+v", refs)
	}
	if refs := parseMiyousheRefs("域名 evilmiyoushe.com/ys/article/58931234"); len(refs) != 0 {
		t.Fatalf("non-boundary host was accepted: %+v", refs)
	}
	if refs := parseMiyousheRefs("（https://m.miyoushe.com/ys/#/article/58931234）"); len(refs) != 1 {
		t.Fatalf("full-width punctuation link was rejected: %+v", refs)
	}
}

func TestMiyousheParseJSONCard(t *testing.T) {
	payload := `{"app":"com.tencent.structmsg","meta":{"news":{"title":"往世乐土攻略","jumpUrl":"https:\/\/www.miyoushe.com\/ys\/article\/58931234?share_type=1&amp;from=qq"}}}`
	segments := []sdk.Segment{jsonCardSegment(payload)}
	refs := parseMiyousheRefsFromSegments(segments)
	if len(refs) != 1 || refs[0].PostID != "58931234" || refs[0].GameHint != "ys" {
		t.Fatalf("json card refs = %+v", refs)
	}

	segments = append(segments, sdk.Text("同一帖：https://www.miyoushe.com/ys/article/58931234"))
	if refs := parseMiyousheRefsFromSegments(segments); len(refs) != 1 {
		t.Fatalf("duplicate json/text ref was not deduplicated: %+v", refs)
	}

	evil := `{"app":"com.tencent.structmsg","meta":{"news":{"jumpUrl":"https:\/\/evilmiyoushe.com\/ys\/article\/58931234","title":"https://www.miyoushe.com/ys/article/58931234"}}}`
	if refs := parseMiyousheRefsFromSegments([]sdk.Segment{jsonCardSegment(evil)}); len(refs) != 0 {
		t.Fatalf("evil card URL accepted: %+v", refs)
	}
}

func TestMiyousheDSHasSixRandomCharacters(t *testing.T) {
	now := time.Unix(1764172800, 0)
	ds, err := miyousheDS(now)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(ds, ",")
	if len(parts) != 3 {
		t.Fatalf("DS = %q", ds)
	}
	if parts[0] != fmt.Sprintf("%d", now.Unix()) {
		t.Fatalf("DS t = %q", parts[0])
	}
	if len(parts[1]) != 6 {
		t.Fatalf("DS random = %q, want 6 chars (the upstream bug produced 0)", parts[1])
	}
	for _, char := range parts[1] {
		if !(char >= '0' && char <= '9') && !(char >= 'a' && char <= 'z') && !(char >= 'A' && char <= 'Z') {
			t.Fatalf("DS random contains %q", char)
		}
	}
	hash := md5.Sum([]byte(fmt.Sprintf("salt=%s&t=%d&r=%s", miyousheDSSalt, now.Unix(), parts[1])))
	if parts[2] != fmt.Sprintf("%x", hash) {
		t.Fatalf("DS signature = %q", parts[2])
	}
	if second, _ := miyousheDS(now); second == ds {
		t.Fatalf("two DS values reused the same random suffix: %q", ds)
	}
}

func TestMiyousheMetadataFieldsAndCacheIsolation(t *testing.T) {
	server, calls := newMiyousheAPIServer(t, miyoushePostFixture)
	defer server.Close()
	plugin := newMiyousheTestPlugin(t, server, nil, nil)
	client := plugin.miyoushe
	store := newTestStore()
	client.bindStore(store)
	ref, ok := parseMiyousheRef("https://www.miyoushe.com/ys/article/58931234")
	if !ok {
		t.Fatal("ref rejected")
	}

	meta, cacheHit, err := client.metadata(context.Background(), 10001, ref)
	if err != nil {
		t.Fatal(err)
	}
	if cacheHit {
		t.Fatal("first metadata call reported a cache hit")
	}
	if meta.Title == "" || meta.Author != "海风手账屋" || meta.Game != "原神" || meta.Source != "原神 · 官方发布" {
		t.Fatalf("meta header = %+v", meta)
	}
	if meta.PostID != miyousheTestPostID || meta.URL != "https://www.miyoushe.com/ys/article/58931234" {
		t.Fatalf("meta id/url = %+v", meta)
	}
	if meta.Stats.Views != 98765 || meta.Stats.Likes != 4321 || meta.Stats.Replies != 321 ||
		meta.Stats.Bookmarks != 876 || meta.Stats.Shares != 54 {
		t.Fatalf("meta stats = %+v", meta.Stats)
	}
	if len(meta.Images) != 6 {
		t.Fatalf("merged images = %d, want 6: %#v", len(meta.Images), meta.Images)
	}
	if meta.Cover != "https://upload.miyoushe.com/bfs/article/cover.png" {
		t.Fatalf("cover = %q", meta.Cover)
	}
	wantPublish := time.Unix(1764172800, 0).In(time.Local).Format("2006.01.02")
	if meta.PublishTime != wantPublish {
		t.Fatalf("publish = %q, want %q", meta.PublishTime, wantPublish)
	}
	if meta.Summary != "黄昏的光落在往世乐土的旧城墙上，这篇攻略记录了路线、配队和三个容易错过的宝箱位置。" {
		t.Fatalf("summary = %q", meta.Summary)
	}
	if meta.HasVideo || meta.VideoURL != "" {
		t.Fatalf("article unexpectedly has video: %+v", meta)
	}
	if calls.Load() != 1 {
		t.Fatalf("API calls = %d, want 1", calls.Load())
	}

	again, cacheHit, err := client.metadata(context.Background(), 10001, ref)
	if err != nil || !cacheHit || again.PostID != meta.PostID {
		t.Fatalf("cached metadata = %+v, hit=%v, err=%v", again, cacheHit, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("same account cache miss: calls = %d", calls.Load())
	}
	if _, _, err := client.metadata(context.Background(), 10002, ref); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("cross-account metadata shared: calls = %d, want 2", calls.Load())
	}
}

func TestMiyousheMetadataFailureIsNotCached(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/post/wapi/getPostFull" {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			_, _ = writer.Write([]byte(`{"retcode":500,"message":"busy"}`))
			return
		}
		_ = json.NewEncoder(writer).Encode(miyoushePostFixture())
	}))
	defer server.Close()
	plugin := newMiyousheTestPlugin(t, server, nil, nil)
	client := plugin.miyoushe
	client.bindStore(newTestStore())
	ref, _ := parseMiyousheRef("https://www.miyoushe.com/ys/article/58931234")
	if _, _, err := client.metadata(context.Background(), 10001, ref); err == nil {
		t.Fatal("first retcode failure was accepted")
	}
	if calls.Load() != 1 {
		t.Fatalf("failure made extra calls: %d", calls.Load())
	}
	if _, _, err := client.metadata(context.Background(), 10001, ref); err != nil {
		t.Fatalf("failure was cached and blocked the retry: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("retry calls = %d, want 2", calls.Load())
	}
}

func TestMiyousheBuildMetaVideoAndDuration(t *testing.T) {
	container, _ := miyousheVideoFixture()["data"].(map[string]any)["post"].(map[string]any)
	meta, err := buildMiyousheMeta(miyousheRef{PostID: miyousheTestPostID, GameHint: "sr"}, container)
	if err != nil {
		t.Fatal(err)
	}
	if !meta.HasVideo || meta.VideoSeconds != 135 {
		t.Fatalf("video meta = %+v", meta)
	}
	if meta.Game != "崩坏：星穹铁道" || meta.URL != "https://www.miyoushe.com/sr/article/58931234" {
		t.Fatalf("video game/url = %+v", meta)
	}
	if meta.VideoURL != "https://vod2.myqcloud.com/abc/720.mp4" || meta.VideoSize != 20<<20 {
		t.Fatalf("selected video = %q/%d", meta.VideoURL, meta.VideoSize)
	}
	if miyousheMediaLabel(meta) != "视频 · 02:15" {
		t.Fatalf("media label = %q", miyousheMediaLabel(meta))
	}
	if meta.Cover != "https://upload.miyoushe.com/bfs/article/video-cover.jpg" {
		t.Fatalf("video cover = %q", meta.Cover)
	}
}

func TestMiyousheSelectVideoURL(t *testing.T) {
	resolutions := []miyousheResolution{
		{URL: "https://vod2.myqcloud.com/a/1080.mp4", Size: 80 << 20, Width: 1920, Height: 1080, Index: 0},
		{URL: "https://vod2.myqcloud.com/a/720.mp4", Size: 20 << 20, Width: 1280, Height: 720, Index: 1},
		{URL: "https://vod2.myqcloud.com/a/index.m3u8", Size: 1, Width: 1920, Height: 1080, Index: 2},
		{URL: "https://evil.example/a.mp4", Size: 1, Width: 3840, Height: 2160, Index: 3},
		{URL: "https://vod2.myqcloud.com/a/unknown.mp4", Size: 0, Width: 640, Height: 360, Index: 4},
	}
	if selected, size, err := selectMiyousheVideoURL(resolutions, miyousheVideoLimit); err != nil || selected != "https://vod2.myqcloud.com/a/720.mp4" || size != 20<<20 {
		t.Fatalf("50MB selection = %q/%d/%v", selected, size, err)
	}
	if selected, _, err := selectMiyousheVideoURL(resolutions, 100<<20); err != nil || selected != "https://vod2.myqcloud.com/a/720.mp4" {
		t.Fatalf("over-hard-cap selection = %q/%v", selected, err)
	}
	if selected, _, err := selectMiyousheVideoURL(resolutions[2:3], miyousheVideoLimit); err == nil || selected != "" {
		t.Fatalf("m3u8 was selected: %q/%v", selected, err)
	}
	oversized := []miyousheResolution{{URL: "https://vod2.myqcloud.com/a/4k.mp4", Size: 200 << 20, Height: 2160}}
	if selected, _, err := selectMiyousheVideoURL(oversized, miyousheVideoLimit); err == nil || !errorsIs(err, errMiyousheVideoTooBig) || selected != "" {
		t.Fatalf("oversized selection = %q/%v", selected, err)
	}
}

func errorsIs(err, target error) bool {
	return err != nil && target != nil && strings.Contains(err.Error(), target.Error())
}

func TestMiyousheContentFallbacks(t *testing.T) {
	post := map[string]any{
		"content": `{"describe":"<p>对象里的描述&nbsp;正文</p>","imgs":["https://upload.miyoushe.com/bfs/a.jpg"]}`,
	}
	text, images, isJSON := miyousheContent(post)
	if text != "对象里的描述 正文" || len(images) != 1 || !isJSON {
		t.Fatalf("content object = %q/%#v/%v", text, images, isJSON)
	}

	emptyJSON := `{"imgs":["https://upload.miyoushe.com/bfs/1.png"],"describe":""}`
	emptyText, emptyImages, emptyIsJSON := miyousheContent(map[string]any{"content": emptyJSON})
	if emptyText != "" || len(emptyImages) != 1 || !emptyIsJSON {
		t.Fatalf("empty describe object = %q/%#v/%v", emptyText, emptyImages, emptyIsJSON)
	}
	meta, err := buildMiyousheMeta(miyousheRef{PostID: miyousheTestPostID}, map[string]any{
		"post": map[string]any{
			"post_id": miyousheTestPostID, "subject": "只有图片没有描述",
			"content": emptyJSON,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Summary != "（暂无正文摘要）" || strings.Contains(meta.Summary, `{"imgs"`) {
		t.Fatalf("raw JSON leaked into summary: %q", meta.Summary)
	}

	structured := map[string]any{
		"structured_content": `[{"insert":"第一段"},{"insert":{"image":"https://upload.miyoushe.com/bfs/b.jpg"}},{"insert":"\n第二段 <strong>重点</strong>"}]`,
	}
	text, images = miyousheStructuredContent(structured)
	if text != "第一段 第二段 重点" || len(images) != 1 {
		t.Fatalf("structured = %q/%#v", text, images)
	}

	if got := cleanMiyousheText(`<div>正文&nbsp;内容 &amp; <a href="x">链接</a></div>`); got != "正文 内容 & 链接" {
		t.Fatalf("clean HTML = %q", got)
	}
	long := strings.Repeat("长", 200)
	truncated := truncateMiyousheText(long, miyousheSummaryLimit)
	if len([]rune(truncated)) != miyousheSummaryLimit || !strings.HasSuffix(truncated, "…") {
		t.Fatalf("truncate = %d runes / %q", len([]rune(truncated)), truncated)
	}
}

func TestMiyousheMediaHostWhitelist(t *testing.T) {
	allowed := []string{
		"https://upload.miyoushe.com/bfs/a.jpg",
		"http://upload-static.mihoyo.com/bfs/a.png",
		"//upload.miyoushe.com/bfs/a.webp",
		"https://upload.miyoushe.com/bfs/a.jpg?x=1&y=2",
	}
	for _, raw := range allowed {
		got := normalizeMiyousheMediaURL(raw)
		if !strings.HasPrefix(got, "https://") || !strings.Contains(got, "upload") {
			t.Fatalf("normalize %q = %q", raw, got)
		}
	}
	rejected := []string{
		"https://evilmiyoushe.com/bfs/a.jpg",
		"https://upload.miyoushe.com.evil.example/a.jpg",
		"https://127.0.0.1/a.jpg",
		"http://10.0.0.1/a.jpg",
		"https://upload.miyoushe.com:8443/a.jpg",
		"javascript:alert(1)",
		"data:image/png;base64,AAAA",
	}
	for _, raw := range rejected {
		if got := normalizeMiyousheMediaURL(raw); got != "" {
			t.Fatalf("normalize(%q) accepted as %q", raw, got)
		}
	}
	if got := normalizeMiyousheVideoURL("https://vod2.myqcloud.com/a/720.mp4"); got != "https://vod2.myqcloud.com/a/720.mp4" {
		t.Fatalf("video CDN normalize = %q", got)
	}
	if got := normalizeMiyousheVideoURL("https://upload.miyoushe.com/a/720.mp4"); got == "" {
		t.Fatal("official video host rejected")
	}
}

func TestMiyousheRedirectPolicy(t *testing.T) {
	allowed := []string{
		"https://www.miyoushe.com/ys/article/58931234",
		"https://upload.miyoushe.com/bfs/a.jpg",
		"https://vod2.myqcloud.com/a/720.mp4",
		"http://bbs.mihoyo.com/ys/article/58931234",
	}
	for _, raw := range allowed {
		parsed, _ := url.Parse(raw)
		if !miyousheRedirectAllowed(parsed) {
			t.Fatalf("redirect %q rejected", raw)
		}
	}
	rejected := []string{
		"https://evil.example/a",
		"https://www.miyoushe.com:8443/ys/article/1",
		"http://127.0.0.1/a",
		"http://[::1]/a",
		"https://user:pass@www.miyoushe.com/a",
		"javascript:alert(1)",
	}
	for _, raw := range rejected {
		parsed, err := url.Parse(raw)
		if err != nil {
			continue
		}
		if miyousheRedirectAllowed(parsed) {
			t.Fatalf("redirect %q accepted", raw)
		}
	}
}

func TestMiyousheProductionClientPolicy(t *testing.T) {
	if _, err := newMiyousheClient(nil, "https://bbs-api.miyoushe.com", nil); err != nil {
		t.Fatalf("official API base rejected: %v", err)
	}
	for _, base := range []string{
		"https://bbs-api.miyoushe.com:8443",
		"https://127.0.0.1:18080",
		"https://evil.example/api",
		"ftp://bbs-api.miyoushe.com",
	} {
		if _, err := newMiyousheClient(nil, base, nil); err == nil {
			t.Fatalf("production client accepted %q", base)
		}
	}
	client := newMiyousheHTTPClient()
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("Miyoushe transport = %T", client.Transport)
	}
	if transport.MaxIdleConns != 64 || transport.MaxIdleConnsPerHost != 16 ||
		transport.IdleConnTimeout != 60*time.Second || transport.TLSHandshakeTimeout != 5*time.Second ||
		!transport.ForceAttemptHTTP2 {
		t.Fatalf("Miyoushe pool = %+v", transport)
	}
	if client.Jar == nil || client.CheckRedirect == nil {
		t.Fatal("Miyoushe shared client lacks cookie jar or redirect policy")
	}
}

func TestMiyousheImageLimit(t *testing.T) {
	client := &miyousheClient{imageFetcher: func(context.Context, string) ([]byte, error) {
		return bytes.Repeat([]byte{0x33}, miyousheImageLimit+1), nil
	}}
	if _, err := client.downloadImage(context.Background(), "https://upload.miyoushe.com/bfs/a.jpg"); err == nil {
		t.Fatal("oversized fetched image was accepted")
	}
	client.imageFetcher = func(context.Context, string) ([]byte, error) {
		return []byte("small"), nil
	}
	if data, err := client.downloadImage(context.Background(), "https://upload.miyoushe.com/bfs/a.jpg"); err != nil || string(data) != "small" {
		t.Fatalf("small image = %q/%v", data, err)
	}
}

func TestMiyousheCardTemplateStates(t *testing.T) {
	instance := newMiyousheTestPlugin(t, nil, nil, nil)
	data := buildMiyousheCardData(miyousheMeta{
		PostID: miyousheTestPostID, Title: "没有封面的长攻略标题会占到三行而不是留下空白封面框",
		Author: "海风手账屋", Source: "绝区零 · 官方发布", PublishTime: "2026.11.27",
		Summary: "正文摘要", Stats: miyousheStats{Likes: 12, Bookmarks: 3, Replies: 4, Views: 5678},
	})
	page, err := instance.miyousheTemplate.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(page, `class="cover-wrap"`) {
		t.Fatal("no-cover card still renders a cover block")
	}
	if strings.Contains(page, `<img`) || strings.Contains(page, `class="oto-card has-ambient"`) || strings.Contains(page, `class="ambient-cover"`) {
		t.Fatal("no-cover card still rendered an img or ambient cover backdrop")
	}
	for _, marker := range []string{
		`class="oto-card"`, `class="oto-glass-wash"`, `class="oto-motif"`,
		`class="post-title"`, `class="meta-row"`,
		`class="author-pill">海风手账屋</span>`,
		`2026.11.27 发布`, `绝区零 · 官方发布`,
		`class="summary-card"`, `class="summary-text">正文摘要</div>`,
		`class="stats-strip"`, "点赞", "收藏", "评论", "浏览",
		`class="stat-val">12</div>`, `class="stat-val">3</div>`, `class="stat-val">4</div>`, `class="stat-val">5678</div>`,
		`class="card-footer" id="ready"`, "OTONASHI · 音无", "MIYOUSHE · POST",
	} {
		if !strings.Contains(page, marker) {
			t.Fatalf("card missing %q", marker)
		}
	}
	if got := strings.Count(page, `class="stat-cell"`); got != 4 {
		t.Fatalf("stat cells = %d, want 4", got)
	}
	if got := strings.Count(page, `class="stat-head"`); got != 4 {
		t.Fatalf("stat heads = %d, want 4", got)
	}
	// The rewritten template is a self-contained 760 px crystal-glass shell with
	// zero external resources and the shared visual constants.
	raw := string(miyousheCardHTML)
	for _, want := range []string{
		"width: 760px", "border-radius: 28px", "opacity: 0.085",
		"linear-gradient(158deg, #fcfdff 0%, #f1f6ff 52%, #e6eeff 100%)",
		"aspect-ratio: 16 / 8.2", "padding: 14px 14px 0",
		"border-radius: 20px", "font-size: 26px", "--indigo-900: #1b244d",
		"--periwinkle-500: #6a85e6", "--periwinkle-400: #87a0f2",
		"color: var(--periwinkle-400)",
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("template missing %q", want)
		}
	}
	for _, forbidden := range []string{"http://", "https://", "<script", "mys-hero", "mys-title", "stat-panel--2x2", "by Rukawa", "footer-badge"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("template contains forbidden %q", forbidden)
		}
	}

	// Cover states: landscape, portrait (blurred background + contained
	// foreground) and the non-empty media capsule.
	data.Cover = template.URL(liveCover(t))
	data.HasCover = true
	data.IsPortrait = false
	landscape, err := instance.miyousheTemplate.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{
		`class="oto-card has-ambient"`, `class="ambient-cover"`,
		`class="cover-wrap"`, `class="cover-frame"`,
		`class="cover-badge badge-platform"`, "MIYOUSHE · 米游社",
		`class="badge-source">绝区零 · 官方发布</span>`,
		`class="cover-badge badge-media">文章</div>`,
		`class="post-title is-cover"`,
	} {
		if !strings.Contains(landscape, marker) {
			t.Fatalf("landscape card missing %q", marker)
		}
	}
	if strings.Contains(landscape, `class="cover-frame is-portrait"`) || strings.Contains(landscape, `class="cover-bg"`) {
		t.Fatal("landscape card used the portrait cover layout")
	}

	data.IsPortrait = true
	portrait, err := instance.miyousheTemplate.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{
		`class="cover-frame is-portrait"`, `<img class="cover-bg"`, `<img class="cover-fg"`,
		"filter: blur(22px) saturate(1.15)", "object-fit: contain",
	} {
		if !strings.Contains(portrait, marker) {
			t.Fatalf("portrait card missing %q", marker)
		}
	}

	// Empty media, summary and stats blocks are omitted from the markup.
	sparse := buildMiyousheCardData(miyousheMeta{PostID: miyousheTestPostID, Title: "只有标题"})
	sparse.Cover = template.URL(liveCover(t))
	sparse.HasCover = true
	sparse.Media = ""
	sparsePage, err := instance.miyousheTemplate.Render(sparse)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sparsePage, `class="summary-card"`) || strings.Contains(sparsePage, `class="stats-strip"`) {
		t.Fatal("empty summary or stats still rendered their blocks")
	}
	if strings.Contains(sparsePage, `class="cover-badge badge-media"`) {
		t.Fatal("empty media still rendered the media capsule")
	}
	if !strings.Contains(sparsePage, "MIYOUSHE · 米游社") || strings.Contains(sparsePage, `class="badge-source"`) {
		t.Fatal("platform capsule did not omit the empty source subtitle")
	}
}

func TestMiyousheCardHeightCoversTitleMetaSummaryAndStats(t *testing.T) {
	longTitle := "这是一段非常长的米游社攻略标题，用来验证没有封面时标题最多三行、有封面时最多两行，并且页脚永远不会被裁掉，再多写一些内容继续折行测试"
	data := buildMiyousheCardData(miyousheMeta{
		PostID: miyousheTestPostID, Title: longTitle,
		Author: "这是一个非常非常长的米游社作者名字用来把元信息行挤到第二行去",
		Source: "原神 · 官方发布 · 往世乐土攻略征集活动", PublishTime: "2026.11.27",
		Summary: strings.Repeat("摘要内容", 50), Stats: miyousheStats{Likes: 1, Bookmarks: 2, Replies: 3, Views: 4},
	})
	noCoverLayout := miyousheCardLayoutFromData(data)
	if noCoverLayout.HasCover || !noCoverLayout.HasMeta || !noCoverLayout.HasSummary || !noCoverLayout.HasStats {
		t.Fatalf("no-cover layout = %+v", noCoverLayout)
	}
	if noCoverLayout.TitleLines != miyousheTitleMaxLines {
		t.Fatalf("no-cover title lines = %d, want %d", noCoverLayout.TitleLines, miyousheTitleMaxLines)
	}
	if noCoverLayout.SummaryLines != miyousheSummaryMaxLines {
		t.Fatalf("summary lines = %d, want %d", noCoverLayout.SummaryLines, miyousheSummaryMaxLines)
	}
	noCover := noCoverLayout.Height()
	if noCover != miyousheCardHeight(data) || noCover < 400 {
		t.Fatalf("no-cover height = %d (helper %d)", noCover, miyousheCardHeight(data))
	}
	if metaHeight, ok := miyousheCardMetaRowHeight(data); !ok || metaHeight <= miyousheCardPillHeight() {
		t.Fatalf("meta row did not wrap: height=%v ok=%v", metaHeight, ok)
	}
	data.HasCover = true
	data.Cover = template.URL(liveCover(t))
	withCoverLayout := miyousheCardLayoutFromData(data)
	if withCoverLayout.TitleLines != miyousheTitleMaxLinesCover {
		t.Fatalf("cover title lines = %d, want %d", withCoverLayout.TitleLines, miyousheTitleMaxLinesCover)
	}
	withCover := withCoverLayout.Height()
	if withCover <= noCover {
		t.Fatalf("cover height %d did not grow from %d", withCover, noCover)
	}
	data.HasSummary = false
	if got := miyousheCardHeight(data); got >= withCover {
		t.Fatalf("no-summary height = %d, want less than %d", got, withCover)
	}
	data.HasStats = false
	if got := miyousheCardHeight(data); got >= withCover {
		t.Fatalf("no-summary/no-stats height = %d, want less than %d", got, withCover)
	}
}

func TestMiyousheCardCoverFailureBypassesCache(t *testing.T) {
	instance := newMiyousheTestPlugin(t, nil, func(context.Context, string) ([]byte, error) {
		return nil, os.ErrNotExist
	}, nil)
	renderer := &recordingRenderer{image: testCardPNG(t)}
	store := newTestStore()
	meta := miyousheMeta{
		PostID: miyousheTestPostID, Title: "封面下载失败也要有卡片", Author: "海风",
		Source: "原神 · 官方发布", Cover: "https://upload.miyoushe.com/bfs/article/cover.png",
		Summary: "摘要", Stats: miyousheStats{Likes: 1}, URL: "https://www.miyoushe.com/ys/article/58931234",
	}
	first, _, _ := instance.renderMiyousheCardWithMeta(context.Background(), store, renderer, 10001, meta, "fallback")
	if !first.Image {
		t.Fatalf("first card = %+v", first)
	}
	if strings.Contains(renderer.html(), `class="cover-wrap"`) {
		t.Fatalf("failed cover still rendered a cover block: %s", renderer.html())
	}
	if _, err := store.Get(context.Background(), "rconsole:miyoushe:card:v5:10001:"+miyousheTestPostID); err == nil {
		t.Fatal("cover failure card was cached")
	}
	if _, err := store.Get(context.Background(), "rconsole:miyoushe:card:v4:10001:"+miyousheTestPostID); err == nil {
		t.Fatal("cover failure card wrote the old v4 key")
	}
	second, _, _ := instance.renderMiyousheCardWithMeta(context.Background(), store, renderer, 10001, meta, "fallback")
	if !second.Image || renderer.calls.Load() < 2 {
		t.Fatalf("second render did not run: calls=%d", renderer.calls.Load())
	}
}

func TestMiyousheHandlerSendsCardThenGallery(t *testing.T) {
	server, calls := newMiyousheAPIServer(t, miyoushePostFixture)
	defer server.Close()
	frame := testCardPNG(t)
	instance := newMiyousheTestPlugin(t, server, func(context.Context, string) ([]byte, error) {
		return frame, nil
	}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := instance.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = instance.Stop(context.Background()) }()

	sender := newCaptureSender()
	eventContext := testContext(sender, &captureRenderer{image: sdk.RenderImage{Data: frame, Width: 4, Height: 4}}, nil)
	eventContext.Event.Message = []sdk.Segment{sdk.Text("https://www.miyoushe.com/ys/article/" + miyousheTestPostID)}
	result, err := instance.handleMiyousheMessage(context.Background(), eventContext)
	if err != nil || result != sdk.Stop {
		t.Fatalf("handleMiyousheMessage = %v, %v", result, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("metadata calls = %d", calls.Load())
	}
	if _, err := eventContext.Store.Get(context.Background(), "rconsole:miyoushe:meta:v1:10001:"+miyousheTestPostID); err != nil {
		t.Fatalf("metadata cache key missing: %v", err)
	}
	if _, err := eventContext.Store.Get(context.Background(), "rconsole:miyoushe:card:v5:10001:"+miyousheTestPostID); err != nil {
		t.Fatalf("card cache key missing: %v", err)
	}
	if _, err := eventContext.Store.Get(context.Background(), "rconsole:miyoushe:card:v4:10001:"+miyousheTestPostID); err == nil {
		t.Fatal("card cache still wrote old v4 key")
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
	if len(content) != 7 {
		t.Fatalf("forward nodes = %d, want intro + 6 images", len(content))
	}
}

func TestMiyousheVideoDeliveryRemovesTempFile(t *testing.T) {
	instance := newMiyousheTestPlugin(t, nil, nil, nil)
	payload := append(testMP4Header(), bytes.Repeat([]byte{0x22}, 512)...)
	instance.miyoushe.videoOpener = func(context.Context, string) (io.ReadCloser, int64, error) {
		return io.NopCloser(bytes.NewReader(payload)), int64(len(payload)), nil
	}
	sender := newCaptureSender()
	job := miyousheJob{
		sender: sender, outgoing: sdk.Outgoing{GroupID: 20001, AccountID: 10001},
		meta: miyousheMeta{
			PostID: miyousheTestPostID, HasVideo: true,
			VideoURL: "https://vod2.myqcloud.com/abc/720.mp4",
			URL:      "https://www.miyoushe.com/sr/article/" + miyousheTestPostID,
			Title:    "视频",
		},
		maxBytes: 1 << 20,
	}
	instance.deliverMiyoushe(context.Background(), job)
	card := sender.next(t)
	if len(card.Message) != 1 || card.Message[0].Type != "video" {
		t.Fatalf("video outgoing = %#v", card.Message)
	}
	file, _ := card.Message[0].Data["file"].(string)
	if file == "" {
		t.Fatal("video segment has no file")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("video temp file was not removed after send: %v", err)
	}
}

func TestMiyousheHandlerVideoCardThenVideo(t *testing.T) {
	server, _ := newMiyousheAPIServer(t, miyousheVideoFixture)
	defer server.Close()
	payload := append(testMP4Header(), bytes.Repeat([]byte{0x44}, 512)...)
	instance := newMiyousheTestPlugin(t, server, func(context.Context, string) ([]byte, error) {
		return testCardPNG(t), nil
	}, func(context.Context, string) (io.ReadCloser, int64, error) {
		return io.NopCloser(bytes.NewReader(payload)), int64(len(payload)), nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := instance.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = instance.Stop(context.Background()) }()
	sender := newCaptureSender()
	eventContext := testContext(sender, &captureRenderer{image: sdk.RenderImage{Data: testCardPNG(t), Width: 4, Height: 4}},
		map[string]any{"send_video": true})
	eventContext.Event.Message = []sdk.Segment{sdk.Text("https://www.miyoushe.com/sr/article/" + miyousheTestPostID)}
	result, err := instance.handleMiyousheMessage(context.Background(), eventContext)
	if err != nil || result != sdk.Stop {
		t.Fatalf("video handler = %v/%v", result, err)
	}
	card := sender.next(t)
	if len(card.Message) != 1 || card.Message[0].Type != "image" {
		t.Fatalf("video card = %#v", card.Message)
	}
	video := sender.next(t)
	if len(video.Message) != 1 || video.Message[0].Type != "video" {
		t.Fatalf("video outgoing = %#v", video.Message)
	}
	file, _ := video.Message[0].Data["file"].(string)
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		if _, err := os.Stat(file); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("video temp file was not removed after send: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestMiyousheHandlerSendVideoDisabledSkipsMediaJob(t *testing.T) {
	server, calls := newMiyousheAPIServer(t, miyousheVideoFixture)
	defer server.Close()
	instance := newMiyousheTestPlugin(t, server, func(context.Context, string) ([]byte, error) {
		return testCardPNG(t), nil
	}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := instance.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = instance.Stop(context.Background()) }()
	sender := newCaptureSender()
	eventContext := testContext(sender, &captureRenderer{image: sdk.RenderImage{Data: testCardPNG(t), Width: 4, Height: 4}},
		map[string]any{"send_video": false})
	eventContext.Event.Message = []sdk.Segment{sdk.Text("https://www.miyoushe.com/sr/article/" + miyousheTestPostID)}
	result, err := instance.handleMiyousheMessage(context.Background(), eventContext)
	if err != nil || result != sdk.Stop {
		t.Fatalf("send_video=false handler = %v/%v", result, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("metadata calls = %d", calls.Load())
	}
	card := sender.next(t)
	if len(card.Message) != 1 || card.Message[0].Type != "image" {
		t.Fatalf("send_video=false card = %#v", card.Message)
	}
	sender.expectNoOutgoing(t)
}

func TestMiyousheHandlerPlainTextSkipsGallery(t *testing.T) {
	server, _ := newMiyousheAPIServer(t, func() map[string]any {
		container := miyoushePostFixture()["data"].(map[string]any)["post"].(map[string]any)
		post := container["post"].(map[string]any)
		delete(post, "images")
		delete(post, "cover")
		post["content"] = "<p>这是一篇没有配图的纯文字米游社帖子。</p>"
		delete(post, "structured_content")
		delete(container, "image_list")
		return map[string]any{"retcode": 0, "data": map[string]any{"post": container}}
	})
	defer server.Close()
	instance := newMiyousheTestPlugin(t, server, func(context.Context, string) ([]byte, error) {
		return testCardPNG(t), nil
	}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := instance.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = instance.Stop(context.Background()) }()
	sender := newCaptureSender()
	eventContext := testContext(sender, &captureRenderer{image: sdk.RenderImage{Data: testCardPNG(t), Width: 4, Height: 4}}, nil)
	eventContext.Event.Message = []sdk.Segment{sdk.Text("https://www.miyoushe.com/ys/article/" + miyousheTestPostID)}
	result, err := instance.handleMiyousheMessage(context.Background(), eventContext)
	if err != nil || result != sdk.Stop {
		t.Fatalf("plain handler = %v/%v", result, err)
	}
	card := sender.next(t)
	if len(card.Message) != 1 || card.Message[0].Type != "image" {
		t.Fatalf("plain card = %#v", card.Message)
	}
	sender.expectNoOutgoing(t)
}

func TestMiyousheStopDrainsQueuedGalleryPrefetch(t *testing.T) {
	instance := newMiyousheTestPlugin(t, nil, nil, nil)
	// A prefetch that only returns after the plugin context is cancelled proves
	// that Stop aborts the worker-owned download instead of leaving a goroutine.
	blocked := make(chan struct{})
	var blockOnce sync.Once
	instance.miyoushe.imageFetcher = func(ctx context.Context, _ string) ([]byte, error) {
		blockOnce.Do(func() { close(blocked) })
		<-ctx.Done()
		return nil, ctx.Err()
	}
	startCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := instance.Start(startCtx); err != nil {
		t.Fatal(err)
	}
	prefetch := instance.startMiyoushePrefetch(startCtx, miyousheMeta{
		PostID: miyousheTestPostID,
		Images: []string{"https://upload.miyoushe.com/bfs/article/one.png", "https://upload.miyoushe.com/bfs/article/two.png"},
	}, 1<<20)
	select {
	case <-blocked:
	case <-time.After(time.Second):
		t.Fatal("gallery prefetch did not start")
	}
	due := make(chan struct{})
	close(due)
	if !instance.enqueueMiyoushe(miyousheJob{
		sender: newCaptureSender(), outgoing: sdk.Outgoing{GroupID: 20001, AccountID: 10001},
		meta: miyousheMeta{PostID: miyousheTestPostID}, prefetch: prefetch, cardSent: due,
	}) {
		t.Fatal("Miyoushe job was not queued")
	}
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer stopCancel()
	if err := instance.Stop(stopCtx); err != nil {
		t.Fatalf("Stop = %v", err)
	}
}

func TestMiyousheVideoTooBigSendsShortLink(t *testing.T) {
	instance := newMiyousheTestPlugin(t, nil, nil, func(context.Context, string) (io.ReadCloser, int64, error) {
		return io.NopCloser(bytes.NewReader(bytes.Repeat([]byte{0x55}, 64))), int64(200 << 20), nil
	})
	meta := miyousheMeta{
		PostID: miyousheTestPostID, HasVideo: true,
		VideoURL: "https://vod2.myqcloud.com/abc/1080.mp4",
		URL:      "https://www.miyoushe.com/sr/article/" + miyousheTestPostID,
		Title:    "超限视频",
	}
	prefetch := instance.startMiyoushePrefetch(context.Background(), meta, 1<<20)
	defer prefetch.abort()
	sender := newCaptureSender()
	job := miyousheJob{sender: sender, outgoing: sdk.Outgoing{GroupID: 20001, AccountID: 10001}, meta: meta, prefetch: prefetch}
	instance.deliverMiyoushe(context.Background(), job)
	outgoing := sender.next(t)
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "text" {
		t.Fatalf("too-big notice = %#v", outgoing.Message)
	}
	text, _ := outgoing.Message[0].Data["text"].(string)
	if !strings.Contains(text, "超过体积上限") || !strings.Contains(text, meta.URL) {
		t.Fatalf("too-big notice = %q", text)
	}
}

func TestMiyousheHelpAndDescriptorMentionPlatform(t *testing.T) {
	plugin := newMiyousheTestPlugin(t, nil, nil, nil)
	if !strings.Contains(plugin.Descriptor().Description, "米游社") {
		t.Fatalf("descriptor = %q", plugin.Descriptor().Description)
	}
	if !strings.Contains(helpText, "米游社") {
		t.Fatal("help text does not mention Miyoushe")
	}
}

func (s *captureSender) expectNoOutgoing(t *testing.T) {
	t.Helper()
	select {
	case outgoing := <-s.ch:
		t.Fatalf("unexpected outgoing message: %#v", outgoing)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestMiyousheCardLiveRender(t *testing.T) {
	baseURL := strings.TrimSpace(os.Getenv("JOURNAL_RENDER_BASE_URL"))
	if baseURL == "" {
		t.Skip("set JOURNAL_RENDER_BASE_URL to render the Miyoushe card through go-render")
	}
	instance := newMiyousheTestPlugin(t, nil, nil, nil)
	cases := []struct {
		name     string
		width    int
		height   int
		cover    bool
		portrait bool
		longBody bool
	}{
		{name: "miyoushe-card-landscape", width: 1600, height: 900, cover: true},
		{name: "miyoushe-card-portrait", width: 720, height: 1280, cover: true, portrait: true},
		{name: "miyoushe-card-no-cover", cover: false, longBody: true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			meta := miyousheMeta{
				PostID: miyousheTestPostID, Title: "往世乐土里的黄昏：一份写给新手的完整攻略",
				Author: "海风手账屋", Source: "原神 · 官方发布", PublishTime: "2026.11.27",
				Summary: "黄昏的光落在往世乐土的旧城墙上，这篇攻略记录了路线、配队和三个容易错过的宝箱位置。沿着海岸线走，先点亮两个传送点，再回到旧城中央。",
				Stats:   miyousheStats{Likes: 4321, Bookmarks: 876, Replies: 321, Views: 98765},
				URL:     "https://www.miyoushe.com/ys/article/" + miyousheTestPostID,
			}
			if test.longBody {
				meta.Title = "没有封面的攻略长标题会完整占满三行空间而不是留下一个空白封面框，用来验证动态视口高度"
				meta.Summary = strings.Repeat("这是一段很长的正文摘要，用来验证四行截断和底部互动面板之间的间距。", 8)
			}
			data := buildMiyousheCardData(meta)
			if test.cover {
				if test.portrait {
					data.Cover = template.URL(douyinPortraitCover(t))
				} else {
					data.Cover = template.URL(miyousheLandscapeCover(t, test.width, test.height))
				}
				data.IsPortrait = test.portrait
				data.HasCover = true
			}
			html, err := instance.miyousheTemplate.Render(data)
			if err != nil {
				t.Fatal(err)
			}
			client, err := renderclient.NewClient(renderclient.Options{URL: baseURL, Timeout: 30 * time.Second, MaxRetries: 0})
			if err != nil {
				t.Fatal(err)
			}
			height := miyousheCardHeight(data)
			request := renderclient.Request{HTML: html, Options: renderclient.RenderOptions{
				Width: 760, Height: height, DeviceScaleFactor: 1,
				WaitUntil: "load", WaitSelector: "#ready",
			}}
			for warm := 0; warm < 2; warm++ {
				if _, err := client.Render(context.Background(), request); err != nil {
					t.Fatalf("warm render %d: %v", warm, err)
				}
			}
			samples := make([]int, 0, 3)
			var image renderclient.Image
			for sample := 0; sample < 3; sample++ {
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
			if image.Width != 760 || image.Height != height {
				t.Fatalf("render size = %dx%d, want 760x%d", image.Width, image.Height, height)
			}
			rawBytes, outBytes, format := writeLiveCard(t, test.name, image.Data)
			if outBytes > pluginkit.MaxCardBytes {
				t.Fatalf("outbound card = %d bytes", outBytes)
			}
			if !raceInstrumented && renderMS >= 200 {
				t.Fatalf("%s render took %dms, want < 200ms", test.name, renderMS)
			}
			t.Logf("%s: samples_ms=%v median_ms=%d width=%d height=%d raw_bytes=%d outbound_bytes=%d format=%s",
				test.name, samples, renderMS, image.Width, image.Height, rawBytes, outBytes, format)
		})
	}
}

func miyousheLandscapeCover(t *testing.T, width, height int) string {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			picture.SetRGBA(x, y, color.RGBA{
				R: uint8(40 + x*150/width), G: uint8(86 + y*90/height),
				B: uint8(150 + x*70/width), A: 255,
			})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	uri, err := pluginkit.ImageDataURI(buffer.Bytes(), 640)
	if err != nil {
		t.Fatal(err)
	}
	return uri
}
