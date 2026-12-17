package rconsole

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type failingRoundTripper func(*http.Request) (*http.Response, error)

func (f failingRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestRequestFailureReasonSanitizesNetworkErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, "unknown error"},
		{"deadline", context.DeadlineExceeded, "timeout"},
		{
			"proxy",
			errors.New(`Get "https://b23.tv/abc123": proxyconnect tcp: dial tcp 127.0.0.1:7897: connectex: No connection could be made because the target machine actively refused it`),
			"proxy connection failed",
		},
		{"refused", errors.New("dial tcp 127.0.0.1:443: connectex: No connection could be made because the target machine actively refused it"), "connection refused"},
		{"dns", errors.New("lookup b23.tv: no such host"), "dns lookup failed"},
		{"tls", errors.New("tls: failed to verify certificate: x509: certificate signed by unknown authority"), "tls handshake failed"},
		{"other", errors.New("EOF"), "network request failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := requestFailureReason(tc.err); got != tc.want {
				t.Fatalf("requestFailureReason(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}

func TestShortLinkProxyFailureLogIsSanitized(t *testing.T) {
	const secret = "proxy-secret-token-123"
	server := newRConsoleTestServer(t, 0, 0)
	defer server.Close()
	var logs bytes.Buffer
	instance := New(Options{
		HTTPClient: server.Client(), APIBase: server.URL, TempDir: t.TempDir(),
		Logger: slog.New(slog.NewTextHandler(&logs, nil)), Workers: 1, QueueSize: 8,
	}).(*plugin)
	instance.resolver = newShortResolver(&http.Client{Transport: failingRoundTripper(func(*http.Request) (*http.Response, error) {
		return nil, errors.New(`proxyconnect tcp: dial tcp http://proxy-user:` + secret + `@127.0.0.1:7897: connectex: No connection could be made because the target machine actively refused it`)
	})})
	sender := newCaptureSender()
	ctx := testContext(sender, &captureRenderer{}, map[string]any{"send_video": false})
	ctx.Event.Message = []sdk.Segment{sdk.Text("https://b23.tv/abc123")}
	result, err := instance.handleMessage(context.Background(), ctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("handleMessage = %v, %v", result, err)
	}
	outgoing := sender.next(t)
	if len(outgoing.Message) != 1 || !strings.Contains(outgoing.Message[0].Data["text"].(string), "B站短链解析失败") {
		t.Fatalf("outgoing = %+v", outgoing.Message)
	}
	logged := logs.String()
	if !strings.Contains(logged, "proxy connection failed") {
		t.Fatalf("log missing sanitized reason: %s", logged)
	}
	for _, leak := range []string{secret, "proxy-user", "127.0.0.1", "7897", "b23.tv"} {
		if strings.Contains(logged, leak) {
			t.Fatalf("log leaked %q: %s", leak, logged)
		}
	}
}

func TestXiaoheiheProxyFailureLogIsSanitized(t *testing.T) {
	const secret = "proxy-secret-token-456"
	server := newRConsoleTestServer(t, 0, 0)
	defer server.Close()
	var logs bytes.Buffer
	instance := New(Options{
		HTTPClient: &http.Client{Transport: failingRoundTripper(func(*http.Request) (*http.Response, error) {
			return nil, errors.New(`proxyconnect tcp: dial tcp http://proxy-user:` + secret + `@127.0.0.1:7897: connectex: No connection could be made because the target machine actively refused it`)
		})},
		APIBase: server.URL, XHHAPIBase: server.URL,
		Logger: slog.New(slog.NewTextHandler(&logs, nil)), Workers: 1, QueueSize: 8,
	}).(*plugin)
	sender := newCaptureSender()
	ctx := testContext(sender, &captureRenderer{}, map[string]any{"send_video": false})
	ctx.Event.Message = []sdk.Segment{sdk.Text("https://www.xiaoheihe.cn/app/bbs/link/52ef72fba2e3")}
	result, err := instance.handleXiaoheiheMessage(context.Background(), ctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("handleXiaoheiheMessage = %v, %v", result, err)
	}
	outgoing := sender.next(t)
	if len(outgoing.Message) != 1 || !strings.Contains(outgoing.Message[0].Data["text"].(string), "小黑盒帖子解析失败") {
		t.Fatalf("outgoing = %+v", outgoing.Message)
	}
	logged := logs.String()
	if !strings.Contains(logged, "Heybox request failed: proxy connection failed") {
		t.Fatalf("log missing sanitized reason: %s", logged)
	}
	for _, leak := range []string{secret, "proxy-user", "127.0.0.1", "7897", "xiaoheihe.cn", "hkey"} {
		if strings.Contains(logged, leak) {
			t.Fatalf("log leaked %q: %s", leak, logged)
		}
	}
}

func TestB23JSONCardResolvesThroughLocalServer(t *testing.T) {
	var method, path, byteRange, userAgent string
	redirectServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		method = request.Method
		path = request.URL.Path
		byteRange = request.Header.Get("Range")
		userAgent = request.Header.Get("User-Agent")
		if request.URL.Path != "/abc123" {
			http.NotFound(writer, request)
			return
		}
		http.Redirect(writer, request, "https://www.bilibili.com/video/BV1xx411c7mD?p=2", http.StatusFound)
	}))
	defer redirectServer.Close()
	target, err := url.Parse(redirectServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	resolver := newShortResolver(&http.Client{
		Transport: b23Transport{target: target, base: redirectServer.Client().Transport},
	})
	segments := []sdk.Segment{{Type: "json", Data: map[string]any{
		"data": `{"app":"com.tencent.miniapp_01","meta":{"detail_1":{` +
			`"qqdocurl":"https:\/\/b23.tv\/abc123"}}}`,
	}}}
	refs := parseVideoRefsFromSegments(segments)
	if len(refs) != 1 || refs[0].URL != "https://b23.tv/abc123" {
		t.Fatalf("parsed refs = %#v", refs)
	}
	resolved, err := resolver.resolve(context.Background(), refs[0])
	if err != nil {
		t.Fatal(err)
	}
	if resolved.ID != "BV1xx411c7mD" || resolved.URL != canonicalVideoURL("BV1xx411c7mD") {
		t.Fatalf("resolved = %#v", resolved)
	}
	if method != http.MethodGet || path != "/abc123" || byteRange != "bytes=0-0" || !strings.Contains(userAgent, "Otonashi") {
		t.Fatalf("request method=%q path=%q range=%q ua=%q", method, path, byteRange, userAgent)
	}
}

func TestXiaoheiheAppLinkCardFetchesThroughLocalServer(t *testing.T) {
	const linkID = "52ef72fba2e3"
	var method, path, requestLinkID, rawQuery, userAgent, referer string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		method = request.Method
		path = request.URL.Path
		requestLinkID = request.URL.Query().Get("link_id")
		rawQuery = request.URL.RawQuery
		userAgent = request.Header.Get("User-Agent")
		referer = request.Header.Get("Referer")
		if request.URL.Path != "/bbs/app/link/tree" {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		link := xhhFixtureLink()
		link["linkid"] = linkID
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"status": "ok",
			"result": map[string]any{"link": link},
		})
	}))
	defer server.Close()
	instance := newXhhTestPlugin(t, server, nil)
	instance.xhh.bindStore(newTestStore())
	segments := []sdk.Segment{{Type: "json", Data: map[string]any{
		"data": `{"app":"com.tencent.miniapp_01","meta":{"detail_1":{` +
			`"qqdocurl":"https:\/\/www.xiaoheihe.cn\/app\/bbs\/link\/` + linkID + `"}}}`,
	}}}
	refs := parseXiaoheiheRefsFromSegments(segments)
	if len(refs) != 1 || refs[0].ID != linkID || refs[0].URL != canonicalXhhURL(linkID) {
		t.Fatalf("parsed refs = %#v", refs)
	}
	meta, err := instance.xhh.metadata(context.Background(), 10001, refs[0])
	if err != nil {
		t.Fatal(err)
	}
	if meta.LinkID != linkID || meta.Title != "测试帖子标题" || meta.URL != canonicalXhhURL(linkID) {
		t.Fatalf("meta = %#v", meta)
	}
	if method != http.MethodGet || path != "/bbs/app/link/tree" || requestLinkID != linkID {
		t.Fatalf("request method=%q path=%q link_id=%q", method, path, requestLinkID)
	}
	if !strings.Contains(rawQuery, "h_src&link_id="+linkID) || !strings.Contains(rawQuery, "hkey=") || !strings.Contains(rawQuery, "nonce=") {
		t.Fatalf("query = %q", rawQuery)
	}
	if !strings.Contains(userAgent, "Android") || referer != "https://www.xiaoheihe.cn/" {
		t.Fatalf("headers ua=%q referer=%q", userAgent, referer)
	}
}
