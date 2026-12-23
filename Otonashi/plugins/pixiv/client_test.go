package pixiv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

func testPNG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	picture.SetNRGBA(1, 1, color.NRGBA{R: 240, G: 80, B: 120, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func detailJSON(t *testing.T, overrides map[string]any) []byte {
	t.Helper()
	body := map[string]any{
		"illustId": "12345", "id": "12345",
		"illustTitle": "测试标题", "title": "测试标题",
		"userName": "测试画师", "userId": "67890",
		"createDate": "2026-01-02T03:04:05+09:00",
		"pageCount":  1, "xRestrict": 0, "aiType": 0,
		"illustComment": "<p>这是<strong>简介</strong> &amp; 说明</p>",
		"description":   "这是简介 & 说明",
		"width":         1200, "height": 900,
		"viewCount": 12345, "likeCount": 678, "bookmarkCount": 100, "commentCount": 5,
		"tags": map[string]any{"tags": []map[string]any{
			{"tag": "女の子", "translated_tag_name": "女孩"},
			{"tag": "original", "translated_tag_name": ""},
		}},
		"urls": map[string]any{
			"original": "https://i.pximg.net/img-original/img/2026/01/02/12345_p0.png",
			"regular":  "https://i.pximg.net/img-master/img/2026/01/02/12345_p0_master1200.jpg",
			"small":    "https://i.pximg.net/c/540x540_70/img-master/img/2026/01/02/12345_p0_master1200.jpg",
			"thumb":    "https://i.pximg.net/c/250x250_80_a2/img-master/img/2026/01/02/12345_p0_square1200.jpg",
			"mini":     "https://i.pximg.net/c/48x48/img-master/img/2026/01/02/12345_p0_square1200.jpg",
		},
	}
	for key, value := range overrides {
		body[key] = value
	}
	payload, err := json.Marshal(map[string]any{"error": false, "message": "", "body": body})
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func pagesJSON(t *testing.T, count int) []byte {
	t.Helper()
	pages := make([]map[string]any, 0, count)
	for index := 0; index < count; index++ {
		pages = append(pages, map[string]any{
			"urls": map[string]any{
				"original": fmt.Sprintf("https://i.pximg.net/img-original/img/2026/01/02/12345_p%d.png", index),
				"regular":  fmt.Sprintf("https://i.pximg.net/img-master/img/2026/01/02/12345_p%d_master1200.jpg", index),
			},
			"width": 1200, "height": 1600,
		})
	}
	payload, err := json.Marshal(map[string]any{"error": false, "message": "", "body": pages})
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func detailBody(t *testing.T, overrides map[string]any) illustBody {
	t.Helper()
	var envelope illustEnvelope
	if err := json.Unmarshal(detailJSON(t, overrides), &envelope); err != nil {
		t.Fatal(err)
	}
	var body illustBody
	if err := json.Unmarshal(envelope.Body, &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func TestClientFetchIllustAndPagesHeaders(t *testing.T) {
	var headers []http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers = append(headers, r.Header.Clone())
		switch r.URL.Path {
		case "/ajax/illust/12345":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(detailJSON(t, map[string]any{"pageCount": 3}))
		case "/ajax/illust/12345/pages":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(pagesJSON(t, 3))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := newPixivClient(Options{APIBase: server.URL, HTTPClient: server.Client()})
	cfg := defaultConfig()
	detail, err := client.fetchIllust(context.Background(), cfg, "12345")
	if err != nil {
		t.Fatal(err)
	}
	if detail.IllustTitle != "测试标题" || detail.UserName != "测试画师" || detail.PageCount != 3 ||
		detail.AIType != 0 || detail.XRestrict != 0 || detail.CreateDate == "" {
		t.Fatalf("detail = %+v", detail)
	}
	if detail.pid("0") != "12345" {
		t.Fatalf("pid = %q", detail.pid("0"))
	}
	if len(detail.Tags.Tags) != 2 || detail.Tags.Tags[0].TranslatedTagName != "女孩" {
		t.Fatalf("tags = %+v", detail.Tags.Tags)
	}
	if !strings.HasPrefix(detail.URLs.Regular, "https://i.pximg.net/") || !strings.HasPrefix(detail.URLs.Original, "https://i.pximg.net/") {
		t.Fatalf("urls = %+v", detail.URLs)
	}
	if len(headers) != 1 {
		t.Fatalf("requests = %d, want 1", len(headers))
	}
	checkPixivHeaders(t, headers[0], "")

	pages, err := client.fetchPages(context.Background(), cfg, "12345")
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 3 || pages[2].URLs.Original != "https://i.pximg.net/img-original/img/2026/01/02/12345_p2.png" {
		t.Fatalf("pages = %+v", pages)
	}
	if len(headers) != 2 {
		t.Fatalf("requests = %d, want 2", len(headers))
	}
	checkPixivHeaders(t, headers[1], "")

	// A bare PHPSESSID value gets the prefix; a full Cookie containing "=" is
	// sent verbatim.
	cfg.Cookie = "abcdef123"
	if _, err := client.fetchIllust(context.Background(), cfg, "12345"); err != nil {
		t.Fatal(err)
	}
	checkPixivHeaders(t, headers[len(headers)-1], "PHPSESSID=abcdef123")
	cfg.Cookie = "PHPSESSID=full=session"
	if _, err := client.fetchIllust(context.Background(), cfg, "12345"); err != nil {
		t.Fatal(err)
	}
	checkPixivHeaders(t, headers[len(headers)-1], "PHPSESSID=full=session")
}

func checkPixivHeaders(t *testing.T, header http.Header, wantCookie string) {
	t.Helper()
	if got := header.Get("Referer"); got != "https://www.pixiv.net/" {
		t.Fatalf("Referer = %q", got)
	}
	if got := header.Get("User-Agent"); !strings.Contains(got, "Mozilla/5.0") {
		t.Fatalf("User-Agent = %q, want a browser UA", got)
	}
	if got := header.Get("Cookie"); got != wantCookie {
		t.Fatalf("Cookie = %q, want %q", got, wantCookie)
	}
}

func TestClientErrorClassification(t *testing.T) {
	statusHandler := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
	}
	bodyHandler := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
		}
	}
	cases := []struct {
		name     string
		handler  http.HandlerFunc
		wantErr  error
		wantText []string
	}{
		{"not-found", statusHandler(http.StatusNotFound), errNotFound, []string{"不存在", "私密"}},
		{"forbidden", statusHandler(http.StatusForbidden), errAccessDenied, []string{"proxy_url", "cookie"}},
		{"rate-limited", statusHandler(http.StatusTooManyRequests), errAccessDenied, []string{"proxy_url", "cookie"}},
		{"invalid-json", bodyHandler("{broken"), errInvalidJSON, []string{"解析"}},
		{"error-flag", bodyHandler(`{"error":true,"message":"not found","body":[]}`), errNotFound, []string{"不存在", "私密"}},
	}
	for _, testCase := range cases {
		server := httptest.NewServer(testCase.handler)
		client := newPixivClient(Options{APIBase: server.URL, HTTPClient: server.Client()})
		_, err := client.fetchIllust(context.Background(), defaultConfig(), "12345")
		server.Close()
		if !errors.Is(err, testCase.wantErr) {
			t.Fatalf("%s: err = %v, want %v", testCase.name, err, testCase.wantErr)
		}
		text := friendlyError(err)
		for _, want := range testCase.wantText {
			if !strings.Contains(text, want) {
				t.Fatalf("%s: friendlyError(%v) = %q, want %q", testCase.name, err, text, want)
			}
		}
	}

	server := httptest.NewServer(statusHandler(http.StatusInternalServerError))
	client := newPixivClient(Options{APIBase: server.URL, HTTPClient: server.Client()})
	if _, err := client.fetchIllust(context.Background(), defaultConfig(), "12345"); err == nil {
		server.Close()
		t.Fatal("HTTP 500 returned no error")
	}
	server.Close()

	if text := friendlyError(context.DeadlineExceeded); !strings.Contains(text, "proxy_url") || !strings.Contains(text, "超时") {
		t.Fatalf("timeout text = %q", text)
	}
	if text := friendlyError(errors.New("dial tcp: connection refused")); !strings.Contains(text, "proxy_url") || !strings.Contains(text, "网络不可达") {
		t.Fatalf("unreachable text = %q", text)
	}
}

func TestIllustRestrictedDetection(t *testing.T) {
	cases := []struct {
		name      string
		overrides map[string]any
		want      bool
	}{
		{"xrestrict-1", map[string]any{"xRestrict": 1}, true},
		{"xrestrict-2", map[string]any{"xRestrict": 2}, true},
		{"tag-r18", map[string]any{"tags": map[string]any{"tags": []map[string]any{{"tag": "R-18", "translated_tag_name": ""}}}}, true},
		{"tag-r18g-lower", map[string]any{"tags": map[string]any{"tags": []map[string]any{{"tag": "r-18g", "translated_tag_name": ""}}}}, true},
		{"translated-r18", map[string]any{"tags": map[string]any{"tags": []map[string]any{{"tag": "nsfw", "translated_tag_name": "R-18"}}}}, true},
		{"all-ages", nil, false},
	}
	for _, testCase := range cases {
		body := detailBody(t, testCase.overrides)
		if got := body.restricted(); got != testCase.want {
			t.Fatalf("%s: restricted = %v, want %v", testCase.name, got, testCase.want)
		}
	}
}

func TestImageTargetMirrorAndHostPolicy(t *testing.T) {
	client := newPixivClient(Options{})
	cfg := defaultConfig()
	target, err := client.imageTarget(cfg, "https://i.pximg.net/img-original/img/a.png")
	if err != nil || target.String() != "https://i.pximg.net/img-original/img/a.png" {
		t.Fatalf("direct target = %v, %v", target, err)
	}

	mirrorCfg := cfg
	mirrorCfg.PximgMirror = normalizePximgMirror("I.Pixiv.RE")
	if mirrorCfg.PximgMirror != "i.pixiv.re" {
		t.Fatalf("mirror normalize = %q", mirrorCfg.PximgMirror)
	}
	target, err = client.imageTarget(mirrorCfg, "https://i.pximg.net/img-original/img/a.png?x=1")
	if err != nil || target.Hostname() != "i.pixiv.re" || target.Path != "/img-original/img/a.png" || target.RawQuery != "x=1" {
		t.Fatalf("mirror target = %v, %v", target, err)
	}
	if target, err = client.imageTarget(mirrorCfg, "https://i.pixiv.re/img-original/img/a.png"); err != nil || target.Hostname() != "i.pixiv.re" {
		t.Fatalf("already-mirror target = %v, %v", target, err)
	}

	for _, blocked := range []string{
		"https://evil.example/a.png",
		"http://i.pximg.net/a.png",
		"https://i.pximg.net:8443/a.png",
		"https://user@i.pximg.net/a.png",
		"https://i.pixiv.re/a.png",
		"",
		"not a url",
	} {
		if _, err := client.imageTarget(cfg, blocked); !errors.Is(err, errHostBlocked) {
			t.Fatalf("blocked URL %q: err = %v, want errHostBlocked", blocked, err)
		}
	}

	for _, valid := range []string{"i.pixiv.re", "I.Pixiv.RE", "img.example.com", "a-b.c-d.example"} {
		if got := normalizePximgMirror(valid); got != strings.ToLower(valid) {
			t.Fatalf("normalizePximgMirror(%q) = %q", valid, got)
		}
	}
	for _, invalid := range []string{
		"", "https://i.pixiv.re", "127.0.0.1", "localhost", "foo", "a b.com", "a..b.com",
		"-bad.com", "bad-.com", "i.pixiv.re/x", "i.pixiv.re:8080", "user@x.com", "[::1]",
	} {
		if got := normalizePximgMirror(invalid); got != "" {
			t.Fatalf("normalizePximgMirror(%q) = %q, want empty", invalid, got)
		}
	}
}

// rewriteTransport redirects requests for the whitelisted image hosts to one
// local httptest server while recording what the production code requested.
type rewriteTransport struct {
	target *url.URL
	inner  http.RoundTripper

	mu      sync.Mutex
	hosts   []string
	paths   []string
	headers []http.Header
}

func (t *rewriteTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	clone := request.Clone(request.Context())
	host := strings.ToLower(clone.URL.Hostname())
	if host == pximgHost || host == "i.pixiv.re" {
		t.mu.Lock()
		t.hosts = append(t.hosts, host)
		t.paths = append(t.paths, clone.URL.Path)
		t.headers = append(t.headers, clone.Header.Clone())
		t.mu.Unlock()
		clone.URL.Scheme = t.target.Scheme
		clone.URL.Host = t.target.Host
	}
	return t.inner.RoundTrip(clone)
}

func (t *rewriteTransport) recorded() (hosts, paths []string, headers []http.Header) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.hosts...), append([]string(nil), t.paths...), append([]http.Header(nil), t.headers...)
}

func TestFetchImageHeadersMirrorSizeAndContentChecks(t *testing.T) {
	pngData := testPNG(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/missing.png":
			http.NotFound(w, r)
			return
		case "/denied.png":
			w.WriteHeader(http.StatusForbidden)
			return
		case "/text.png":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("not an image"))
			return
		default:
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngData)
		}
	}))
	defer server.Close()
	target, _ := url.Parse(server.URL)
	transport := &rewriteTransport{target: target, inner: server.Client().Transport}
	client := newPixivClient(Options{HTTPClient: &http.Client{Transport: transport}})

	cfg := defaultConfig()
	cfg.Cookie = "sess-abc"
	cfg.PximgMirror = "i.pixiv.re"
	data, err := client.fetchImage(context.Background(), cfg, "https://i.pximg.net/img-original/a.png", coverMaxBytes)
	if err != nil || !bytes.Equal(data, pngData) {
		t.Fatalf("fetchImage = %d bytes, %v", len(data), err)
	}
	hosts, paths, headers := transport.recorded()
	if hosts[0] != "i.pixiv.re" || paths[0] != "/img-original/a.png" {
		t.Fatalf("mirror request = host %q path %q", hosts[0], paths[0])
	}
	if got := headers[0].Get("Referer"); got != "https://www.pixiv.net/" {
		t.Fatalf("image Referer = %q", got)
	}
	if got := headers[0].Get("Cookie"); got != "" {
		t.Fatalf("image request forwarded Cookie = %q, want none", got)
	}
	if !strings.Contains(headers[0].Get("User-Agent"), "Mozilla/5.0") {
		t.Fatalf("image User-Agent = %q", headers[0].Get("User-Agent"))
	}

	if _, err := client.fetchImage(context.Background(), cfg, "https://i.pximg.net/missing.png", coverMaxBytes); !errors.Is(err, errNotFound) {
		t.Fatalf("404 err = %v", err)
	}
	if _, err := client.fetchImage(context.Background(), cfg, "https://i.pximg.net/denied.png", coverMaxBytes); !errors.Is(err, errAccessDenied) {
		t.Fatalf("403 err = %v", err)
	}
	if _, err := client.fetchImage(context.Background(), cfg, "https://i.pximg.net/text.png", coverMaxBytes); !errors.Is(err, errNotImage) {
		t.Fatalf("text err = %v", err)
	}
	if _, err := client.fetchImage(context.Background(), cfg, "https://i.pximg.net/small-limit.png", 16); !errors.Is(err, errImageTooLarge) {
		t.Fatalf("size-limit err = %v", err)
	}
	if coverMaxBytes != 8<<20 || imageMaxBytes != 15<<20 {
		t.Fatalf("size limits = cover %d image %d, want 8 MiB / 15 MiB", coverMaxBytes, imageMaxBytes)
	}
}

func TestSSRFGuards(t *testing.T) {
	for _, raw := range []string{
		"127.0.0.1", "::1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "169.254.1.1",
		"100.64.0.1", "0.0.0.0", "224.0.0.1", "198.18.0.1", "198.51.100.1", "203.0.113.1",
		"240.0.0.1", "fe80::1", "fc00::1",
	} {
		if !isBlockedIP(net.ParseIP(raw)) {
			t.Fatalf("isBlockedIP(%q) = false, want blocked", raw)
		}
	}
	for _, raw := range []string{"8.8.8.8", "1.1.1.1", "203.104.209.7", "2606:4700:4700::1111"} {
		if isBlockedIP(net.ParseIP(raw)) {
			t.Fatalf("isBlockedIP(%q) = true, want public", raw)
		}
	}
	if _, err := guardedDialContext(context.Background(), "tcp", "127.0.0.1:443"); !errors.Is(err, errBlockedIP) {
		t.Fatalf("loopback dial err = %v, want errBlockedIP", err)
	}
	if _, err := guardedDialContext(context.Background(), "tcp", "[::1]:443"); !errors.Is(err, errBlockedIP) {
		t.Fatalf("ipv6 loopback dial err = %v, want errBlockedIP", err)
	}
	client := newSafeHTTPClient(nil)
	request, _ := http.NewRequest(http.MethodGet, "https://i.pximg.net/x.png", nil)
	if err := client.CheckRedirect(request, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("CheckRedirect err = %v, want ErrUseLastResponse", err)
	}
	proxyURL, _ := url.Parse("http://127.0.0.1:7890")
	proxied := newSafeHTTPClient(proxyURL)
	transport, ok := proxied.Transport.(*http.Transport)
	if !ok || transport.Proxy == nil {
		t.Fatal("proxied transport has no proxy")
	}
	proxyFor, err := transport.Proxy(request)
	if err != nil || proxyFor == nil || proxyFor.Host != "127.0.0.1:7890" {
		t.Fatalf("proxy = %v, %v", proxyFor, err)
	}
}

func TestFetchImageNeverForwardsCookie(t *testing.T) {
	pngData := testPNG(t)
	imageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngData)
	}))
	defer imageServer.Close()
	target, _ := url.Parse(imageServer.URL)
	transport := &rewriteTransport{target: target, inner: imageServer.Client().Transport}
	client := newPixivClient(Options{HTTPClient: &http.Client{Transport: transport}})

	cfg := defaultConfig()
	cfg.Cookie = "secret-session"
	cfg.PximgMirror = "i.pixiv.re"
	if _, err := client.fetchImage(context.Background(), cfg, "https://i.pximg.net/img-original/a.png", coverMaxBytes); err != nil {
		t.Fatal(err)
	}
	if _, err := client.fetchImage(context.Background(), cfg, "https://i.pixiv.re/img-original/b.png", coverMaxBytes); err != nil {
		t.Fatal(err)
	}
	hosts, _, headers := transport.recorded()
	if len(headers) != 2 || hosts[0] != "i.pixiv.re" || hosts[1] != "i.pixiv.re" {
		t.Fatalf("image hosts = %v (headers %d)", hosts, len(headers))
	}
	for index, header := range headers {
		if values := header.Values("Cookie"); len(values) != 0 {
			t.Fatalf("image request %d forwarded Cookie = %v, want none", index, values)
		}
		if got := header.Get("Referer"); got != "https://www.pixiv.net/" {
			t.Fatalf("image request %d Referer = %q", index, got)
		}
		if got := header.Get("User-Agent"); !strings.Contains(got, "Mozilla/5.0") {
			t.Fatalf("image request %d User-Agent = %q", index, got)
		}
		if got := header.Get("Accept"); !strings.Contains(got, "image/") {
			t.Fatalf("image request %d Accept = %q", index, got)
		}
	}

	// The metadata API request still carries the normalised cookie.
	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Cookie"); got != "PHPSESSID=secret-session" {
			t.Errorf("API Cookie = %q, want PHPSESSID=secret-session", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(detailJSON(t, nil))
	}))
	defer apiServer.Close()
	apiClient := newPixivClient(Options{APIBase: apiServer.URL, HTTPClient: apiServer.Client()})
	if _, err := apiClient.fetchIllust(context.Background(), cfg, "12345"); err != nil {
		t.Fatal(err)
	}
}

func TestIllustTagTranslationMapFallback(t *testing.T) {
	body := detailBody(t, map[string]any{
		"tags": map[string]any{"tags": []map[string]any{
			{"tag": "tag-name", "translated_tag_name": "译名优先", "translation": map[string]string{"zh": "中文名"}},
			{"tag": "女の子", "translated_tag_name": "", "translation": map[string]string{"zh": "女孩", "en": "girl"}},
			{"tag": "silent", "translated_tag_name": "", "translation": map[string]string{"zh_tw": "繁體標籤", "en": "traditional"}},
			{"tag": "english-only", "translated_tag_name": "", "translation": map[string]string{"en": "english label"}},
			{"tag": "原文标签", "translated_tag_name": "", "translation": map[string]string{}},
			{"tag": "  ", "translated_tag_name": "", "translation": map[string]string{"zh": "  "}},
		}},
	})
	tags := displayTags(body.Tags.Tags, maxDisplayTags)
	want := []string{"译名优先", "女孩", "繁體標籤", "english label", "原文标签"}
	if len(tags) != len(want) {
		t.Fatalf("displayTags = %v, want %v", tags, want)
	}
	for index := range want {
		if tags[index] != want[index] {
			t.Fatalf("displayTags[%d] = %q, want %q (all %v)", index, tags[index], want[index], tags)
		}
	}

	// The preference is strictly zh -> zh_tw -> en when several exist.
	body = detailBody(t, map[string]any{
		"tags": map[string]any{"tags": []map[string]any{
			{"tag": "x", "translation": map[string]string{"zh": "中文", "zh_tw": "繁中", "en": "en"}},
			{"tag": "y", "translation": map[string]string{"zh_tw": "繁中", "en": "en"}},
			{"tag": "z", "translation": map[string]string{"en": "en"}},
		}},
	})
	tags = displayTags(body.Tags.Tags, maxDisplayTags)
	want = []string{"中文", "繁中", "en"}
	if len(tags) != len(want) {
		t.Fatalf("translation preference = %v, want %v", tags, want)
	}
	for index := range want {
		if tags[index] != want[index] {
			t.Fatalf("translation preference[%d] = %q, want %q", index, tags[index], want[index])
		}
	}

	// The 8-tag cap still applies after translation.
	many := make([]illustTag, 0, 12)
	for index := 0; index < 12; index++ {
		many = append(many, illustTag{Tag: fmt.Sprintf("t%d", index), Translation: map[string]string{"zh": fmt.Sprintf("标签%d", index)}})
	}
	if got := displayTags(many, maxDisplayTags); len(got) != maxDisplayTags || got[0] != "标签0" || got[maxDisplayTags-1] != "标签7" {
		t.Fatalf("cap result = %v", got)
	}
}

func TestConfigParsing(t *testing.T) {
	cfg := defaultConfig()
	if !cfg.Enabled || !cfg.AutoParseLinks || !cfg.SendImages || cfg.MaxImages != 3 || cfg.AllowR18 ||
		cfg.TimeoutMS != 12000 || cfg.Cookie != "" || cfg.ProxyURL != "" || cfg.PximgMirror != "" {
		t.Fatalf("defaults = %+v", cfg)
	}
	parsed := parseConfig(staticConfig{
		"enabled":          json.RawMessage("false"),
		"cookie":           json.RawMessage(`"  abc=def  "`),
		"proxy_url":        json.RawMessage(`" http://127.0.0.1:7890 "`),
		"pximg_mirror":     json.RawMessage(`"I.Pixiv.RE"`),
		"auto_parse_links": json.RawMessage("false"),
		"send_images":      json.RawMessage("false"),
		"max_images":       json.RawMessage("99"),
		"allow_r18":        json.RawMessage("true"),
		"timeout_ms":       json.RawMessage("500"),
	})
	if parsed.Enabled || parsed.Cookie != "abc=def" || parsed.ProxyURL != "http://127.0.0.1:7890" ||
		parsed.PximgMirror != "i.pixiv.re" || parsed.AutoParseLinks || parsed.SendImages ||
		parsed.MaxImages != 10 || !parsed.AllowR18 || parsed.TimeoutMS != 2000 {
		t.Fatalf("parsed = %+v", parsed)
	}
	parsed = parseConfig(staticConfig{
		"max_images":   json.RawMessage("-5"),
		"timeout_ms":   json.RawMessage("999999"),
		"pximg_mirror": json.RawMessage(`"http://evil.example"`),
		"proxy_url":    json.RawMessage(`"ftp://127.0.0.1:21"`),
	})
	if parsed.MaxImages != 1 || parsed.TimeoutMS != 30000 || parsed.PximgMirror != "" || parsed.ProxyURL != "" {
		t.Fatalf("clamped = %+v", parsed)
	}
	parsed = parseConfig(staticConfig{
		"enabled":    json.RawMessage(`"yes"`),
		"max_images": json.RawMessage(`"3"`),
	})
	if !parsed.Enabled || parsed.MaxImages != 3 {
		t.Fatalf("wrong-type fallback = %+v", parsed)
	}
}

func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"HTTP_PROXY", "http_proxy",
		"HTTPS_PROXY", "https_proxy",
		"ALL_PROXY", "all_proxy",
		"NO_PROXY", "no_proxy",
	} {
		t.Setenv(key, "")
	}
}

func TestClientForEnvProxyFallback(t *testing.T) {
	request, err := http.NewRequest(http.MethodGet, defaultAPIBase, nil)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("inherits HTTPS_PROXY when proxy_url is empty", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7897")
		client := newPixivClient(Options{})
		defer client.close()

		httpClient := client.clientFor(defaultConfig())
		transport, ok := httpClient.Transport.(*http.Transport)
		if !ok || transport.Proxy == nil {
			t.Fatalf("expected proxied transport, got %#v", httpClient.Transport)
		}
		got, proxyErr := transport.Proxy(request)
		if proxyErr != nil || got == nil || got.String() != "http://127.0.0.1:7897" {
			t.Fatalf("proxy = %v, err = %v, want http://127.0.0.1:7897", got, proxyErr)
		}
		if err := httpClient.CheckRedirect(request, nil); !errors.Is(err, http.ErrUseLastResponse) {
			t.Fatalf("CheckRedirect err = %v, want ErrUseLastResponse", err)
		}
	})

	t.Run("honours scheme-less and fallback candidate order", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv("HTTPS_PROXY", "127.0.0.1:7897")
		t.Setenv("HTTP_PROXY", "http://127.0.0.1:7898")
		if got := resolveEnvProxy(""); got == nil || got.String() != "http://127.0.0.1:7897" {
			t.Fatalf("default target proxy = %v, want http://127.0.0.1:7897", got)
		}
		if got := resolveEnvProxy("http://example.com"); got == nil || got.String() != "http://127.0.0.1:7898" {
			t.Fatalf("http target proxy = %v, want http://127.0.0.1:7898", got)
		}
	})

	t.Run("skips env proxy when NO_PROXY matches", func(t *testing.T) {
		for _, noProxy := range []string{"pixiv.net", ".pixiv.net", "*"} {
			t.Run(noProxy, func(t *testing.T) {
				clearProxyEnv(t)
				t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7897")
				t.Setenv("NO_PROXY", noProxy)
				client := newPixivClient(Options{})
				defer client.close()

				httpClient := client.clientFor(defaultConfig())
				transport, ok := httpClient.Transport.(*http.Transport)
				if !ok || transport.Proxy != nil {
					t.Fatalf("NO_PROXY=%q: expected direct transport (Proxy==nil), got %#v", noProxy, httpClient.Transport)
				}
			})
		}
		t.Run("lowercase no_proxy", func(t *testing.T) {
			clearProxyEnv(t)
			t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7897")
			t.Setenv("no_proxy", "pixiv.net")
			client := newPixivClient(Options{})
			defer client.close()

			transport, ok := client.clientFor(defaultConfig()).Transport.(*http.Transport)
			if !ok || transport.Proxy != nil {
				t.Fatalf("expected direct transport with lowercase no_proxy, got %#v", transport)
			}
		})
	})

	t.Run("explicit proxy_url takes precedence over env proxy", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7897")
		client := newPixivClient(Options{})
		defer client.close()

		cfg := defaultConfig()
		cfg.ProxyURL = "http://127.0.0.1:7890"
		transport, ok := client.clientFor(cfg).Transport.(*http.Transport)
		if !ok || transport.Proxy == nil {
			t.Fatalf("expected proxied transport, got %#v", transport)
		}
		got, proxyErr := transport.Proxy(request)
		if proxyErr != nil || got == nil || got.String() != "http://127.0.0.1:7890" {
			t.Fatalf("proxy = %v, err = %v, want http://127.0.0.1:7890", got, proxyErr)
		}
	})

	t.Run("direct transport keeps guardedDialContext when both are empty", func(t *testing.T) {
		clearProxyEnv(t)
		client := newPixivClient(Options{})
		defer client.close()

		httpClient := client.clientFor(defaultConfig())
		transport, ok := httpClient.Transport.(*http.Transport)
		if !ok || transport.Proxy != nil {
			t.Fatalf("expected direct transport (Proxy==nil), got %#v", httpClient.Transport)
		}
		if transport.DialContext == nil {
			t.Fatal("direct transport DialContext is nil")
		}
		if _, dialErr := transport.DialContext(context.Background(), "tcp", "127.0.0.1:443"); !errors.Is(dialErr, errBlockedIP) {
			t.Fatalf("loopback dial err = %v, want errBlockedIP", dialErr)
		}
	})

	t.Run("ignores invalid env proxy and falls back safely", func(t *testing.T) {
		for _, invalid := range []string{
			"ftp://127.0.0.1:21",
			"http://127.0.0.1:7897 bad",
			"http://127.0.0.1:7897\nextra",
			"http://",
			strings.Repeat("a", 513),
		} {
			t.Run(fmt.Sprintf("len-%d", len(invalid)), func(t *testing.T) {
				clearProxyEnv(t)
				t.Setenv("HTTPS_PROXY", invalid)
				client := newPixivClient(Options{})
				defer client.close()

				httpClient := client.clientFor(defaultConfig())
				transport, ok := httpClient.Transport.(*http.Transport)
				if !ok || transport.Proxy != nil {
					t.Fatalf("invalid HTTPS_PROXY=%q: expected direct transport, got %#v", invalid, httpClient.Transport)
				}
				if _, dialErr := transport.DialContext(context.Background(), "tcp", "127.0.0.1:443"); !errors.Is(dialErr, errBlockedIP) {
					t.Fatalf("invalid HTTPS_PROXY=%q: loopback dial err = %v, want errBlockedIP", invalid, dialErr)
				}
			})
		}

		t.Run("skips invalid candidate to next valid one", func(t *testing.T) {
			clearProxyEnv(t)
			t.Setenv("HTTPS_PROXY", "ftp://127.0.0.1:21")
			t.Setenv("HTTP_PROXY", "socks5h://127.0.0.1:1080")
			got := resolveEnvProxy(defaultAPIBase)
			if got == nil || got.String() != "socks5h://127.0.0.1:1080" {
				t.Fatalf("proxy = %v, want socks5h://127.0.0.1:1080", got)
			}
		})
	})
}

func TestHostMatchesNoProxy(t *testing.T) {
	cases := []struct {
		name       string
		host       string
		rawNoProxy string
		want       bool
	}{
		{"empty no_proxy", "www.pixiv.net", "", false},
		{"empty host", "", "*", false},
		{"wildcard", "www.pixiv.net", "localhost, * ,example.com", true},
		{"exact match", "pixiv.net", "pixiv.net", true},
		{"subdomain match", "www.pixiv.net", "pixiv.net", true},
		{"leading dot matches apex", "pixiv.net", ".pixiv.net", true},
		{"leading dot matches subdomain", "www.pixiv.net", ".pixiv.net", true},
		{"case whitespace trailing dot", "WWW.Pixiv.NET.", " , .PIXIV.NET. , ", true},
		{"no partial label match", "notpixiv.net", "pixiv.net", false},
		{"no reverse subdomain match", "pixiv.net", "www.pixiv.net", false},
		{"optional port", "www.pixiv.net", "pixiv.net:443", true},
		{"ipv4 cidr match", "127.0.0.1", "127.0.0.0/8", true},
		{"ipv4 cidr miss", "8.8.8.8", "127.0.0.0/8", false},
		{"hostname vs cidr", "www.pixiv.net", "127.0.0.0/8", false},
		{"ipv6 bare literal", "::1", "::1", true},
		{"ipv6 bracketed host", "[::1]", "::1", true},
		{"ipv6 bracketed entry with port", "::1", "[::1]:8080", true},
		{"ipv6 cidr match", "2001:db8::5", "2001:db8::/32", true},
		{"ipv6 cidr miss", "2606:4700::1", "2001:db8::/32", false},
		{"dot only ignored", "www.pixiv.net", ".", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hostMatchesNoProxy(tc.host, tc.rawNoProxy); got != tc.want {
				t.Fatalf("hostMatchesNoProxy(%q, %q) = %v, want %v", tc.host, tc.rawNoProxy, got, tc.want)
			}
		})
	}
}
