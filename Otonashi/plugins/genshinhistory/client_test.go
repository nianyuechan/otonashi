package genshinhistory

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

func TestHostPolicyAndURLValidation(t *testing.T) {
	policy := newHostPolicy(nil, nil)
	allowed := []string{
		"mihoyo.com", "api-takumi.mihoyo.com", "api-static.mihoyo.com",
		"uploadstatic.mihoyo.com", "bbs.mihoyo.com", "webstatic.mihoyo.com",
		"miyoushe.com", "upload-bbs.miyoushe.com", "API-TAKUMI.MIHOYO.COM",
	}
	for _, host := range allowed {
		if !policy.allowsHost(host) {
			t.Fatalf("allowsHost(%q) = false, want true", host)
		}
	}
	blocked := []string{
		"evilmihoyo.com", "mihoyo.com.evil.com", "mihoyo.com.evil-example.net",
		"evil.example", "localhost", "127.0.0.1", "github.com", "",
	}
	for _, host := range blocked {
		if policy.allowsHost(host) {
			t.Fatalf("allowsHost(%q) = true, want false", host)
		}
	}

	valid := []string{
		"https://api-takumi.mihoyo.com/common/blackboard/ys_obc/v1/search/content?app_sn=ys_obc&keyword=x&page=1",
		"http://api-static.mihoyo.com/common/blackboard/ys_obc/v1/content/info?app_sn=ys_obc&content_id=1",
		"https://uploadstatic.mihoyo.com/obc/icon.png",
	}
	for _, raw := range valid {
		if _, err := policy.validateURL(raw); err != nil {
			t.Fatalf("validateURL(%q) error = %v", raw, err)
		}
	}
	invalid := []string{
		"",
		"not a url",
		"ftp://api-takumi.mihoyo.com/x",
		"javascript:alert(1)",
		"https://user:pass@api-takumi.mihoyo.com/x",
		"https://evil.example/x",
		"https://mihoyo.com.evil.example/x",
		"https://api-takumi.mihoyo.com:8443/x",
		"https://api-takumi.mihoyo.com/x\nInjected",
	}
	for _, raw := range invalid {
		if _, err := policy.validateURL(raw); err == nil {
			t.Fatalf("validateURL(%q) accepted", raw)
		}
	}
	if _, err := policy.validateURL("https://evil.example/x"); !errors.Is(err, errHostBlocked) {
		t.Fatalf("host error = %v, want errHostBlocked", err)
	}

	custom := newHostPolicy([]string{"127.0.0.1"}, []int{18080})
	if _, err := custom.validateURL("http://127.0.0.1:18080/x"); err != nil {
		t.Fatalf("custom host/port rejected: %v", err)
	}
	if _, err := custom.validateURL("http://127.0.0.1:18081/x"); err == nil {
		t.Fatal("unlisted port accepted")
	}
}

func TestRedirectPolicyStaysOnWhitelist(t *testing.T) {
	policy := newHostPolicy(nil, nil)
	check := policy.redirectPolicy(3)

	request := func(raw string) *http.Request {
		req, err := http.NewRequest(http.MethodGet, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	initial := request("https://api-takumi.mihoyo.com/a")
	if err := check(request("https://api-static.mihoyo.com/b"), []*http.Request{initial}); err != nil {
		t.Fatalf("same-whitelist redirect rejected: %v", err)
	}
	if err := check(request("https://uploadstatic.mihoyo.com/c"), []*http.Request{initial, request("https://api-static.mihoyo.com/b")}); err != nil {
		t.Fatalf("second whitelisted hop rejected: %v", err)
	}
	if err := check(request("https://evil.example/x"), []*http.Request{initial}); !errors.Is(err, errHostBlocked) {
		t.Fatalf("cross-whitelist redirect err = %v", err)
	}
	if err := check(request("http://api-takumi.mihoyo.com/x"), []*http.Request{initial, initial, initial}); err == nil {
		t.Fatal("fourth redirect hop accepted")
	}
	if err := check(nil, []*http.Request{initial}); err == nil {
		t.Fatal("nil redirect request accepted")
	}
}

func TestIPBlockingRules(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "127.255.255.254", "::1",
		"10.0.0.1", "172.16.0.1", "172.31.255.255", "192.168.1.1",
		"100.64.0.1", "100.127.255.255",
		"169.254.169.254", "fe80::1",
		"0.0.0.0", "::", "0.1.2.3",
		"192.0.0.8", "192.0.2.1", "192.88.99.1", "198.18.0.1", "198.19.255.1",
		"198.51.100.1", "203.0.113.1", "224.0.0.1", "239.255.255.255", "240.0.0.1",
		"255.255.255.255", "ff02::1", "fc00::1", "fd12::1", "2001:db8::1",
	}
	for _, raw := range blocked {
		if !isBlockedIP(net.ParseIP(raw)) {
			t.Fatalf("isBlockedIP(%s) = false, want true", raw)
		}
	}
	public := []string{
		"8.8.8.8", "1.1.1.1", "203.0.114.1", "104.16.0.1",
		"2606:4700:4700::1111", "2001:4860:4860::8888",
	}
	for _, raw := range public {
		if isBlockedIP(net.ParseIP(raw)) {
			t.Fatalf("isBlockedIP(%s) = true, want false", raw)
		}
	}
	if !isBlockedIP(nil) {
		t.Fatal("nil IP must be blocked")
	}
}

func TestPublicDialContextRejectsLoopback(t *testing.T) {
	_, err := publicDialContext(context.Background(), "tcp", "127.0.0.1:443")
	if !errors.Is(err, errHostBlocked) {
		t.Fatalf("loopback dial err = %v, want errHostBlocked", err)
	}
	_, err = publicDialContext(context.Background(), "tcp", "[::1]:443")
	if !errors.Is(err, errHostBlocked) {
		t.Fatalf("ipv6 loopback dial err = %v, want errHostBlocked", err)
	}
}

func TestSafeHTTPClientDefaults(t *testing.T) {
	policy := newHostPolicy(nil, nil)
	client := newSafeHTTPClient(policy)
	if client.Timeout != 0 {
		t.Fatalf("client timeout = %v, want per-request context timeout", client.Timeout)
	}
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport = %T", client.Transport)
	}
	if transport.Proxy != nil {
		t.Fatal("safe transport must not use environment proxy")
	}
	if transport.DialContext == nil || transport.ResponseHeaderTimeout <= 0 {
		t.Fatal("safe transport missing dial guard or header timeout")
	}
	if client.CheckRedirect == nil {
		t.Fatal("safe client missing redirect policy")
	}
	if err := client.CheckRedirect(mustRequest(t, "https://evil.example/x"), []*http.Request{mustRequest(t, "https://api-takumi.mihoyo.com/a")}); err == nil {
		t.Fatal("safe client followed non-whitelisted redirect")
	}
}

func mustRequest(t *testing.T, raw string) *http.Request {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func TestParseDetailResponseSectionsContent(t *testing.T) {
	fallback := searchItem{ContentID: "2410", Title: "钟离", Template: "character"}
	payload := `{"retcode":0,"data":{"content":{"content_id":2410,"title":"钟离","icon":"https://x/icon.png",` +
		`"contents":[{"name":"角色介绍","text":"<p>往生堂客卿</p>"},{"name":"","text":"<p>补充段落</p>"}]}}}`
	detail, err := parseDetailResponse([]byte(payload), fallback)
	if err != nil {
		t.Fatalf("parseDetailResponse: %v", err)
	}
	want := `<h2>角色介绍</h2><p>往生堂客卿</p><p>补充段落</p>`
	if detail.ContentHTML != want {
		t.Fatalf("ContentHTML = %q, want %q", detail.ContentHTML, want)
	}
	if detail.ContentID != "2410" || detail.Title != "钟离" || detail.Icon != "https://x/icon.png" {
		t.Fatalf("detail metadata = %+v", detail)
	}

	// findHTMLString also recognises a bare "text" field as a last resort.
	if got := findHTMLString(map[string]any{"sections": []any{map[string]any{"text": "<p>正文段落</p>"}}}, 0); got != "<p>正文段落</p>" {
		t.Fatalf("findHTMLString text fallback = %q", got)
	}
}

func TestMapToSearchItemAcceptsIDFallback(t *testing.T) {
	item, ok := mapToSearchItem(map[string]json.RawMessage{
		"id":    json.RawMessage(`"9001"`),
		"title": json.RawMessage(`"钟离"`),
	})
	if !ok || item.ContentID != "9001" || item.Title != "钟离" {
		t.Fatalf("mapToSearchItem id fallback = %+v, %v", item, ok)
	}
	if _, ok := mapToSearchItem(map[string]json.RawMessage{}); ok {
		t.Fatal("empty fields accepted")
	}
}

func TestClientSendsBrowserUserAgentAndReferer(t *testing.T) {
	var gotUA, gotReferer string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		gotReferer = r.Header.Get("Referer")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"retcode":0,"data":{"list":[{"content_id":"1","title":"钟离"}]}}`))
	}))
	defer server.Close()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatal(err)
	}
	policy := newHostPolicy([]string{"127.0.0.1"}, []int{port})
	client := &obcClient{http: server.Client(), searchBase: server.URL, infoBase: server.URL, policy: policy}
	if _, err := client.search(context.Background(), "钟离"); err != nil {
		t.Fatalf("search: %v", err)
	}
	if gotUA != pluginkit.MiyousheUserAgent || !strings.Contains(gotUA, "Chrome/") {
		t.Fatalf("User-Agent = %q, want browser UA %q", gotUA, pluginkit.MiyousheUserAgent)
	}
	if gotReferer != "https://bbs.mihoyo.com/" {
		t.Fatalf("Referer = %q, want https://bbs.mihoyo.com/", gotReferer)
	}
}

func TestClientTimeoutConstant(t *testing.T) {
	if obcTimeout != 8*time.Second {
		t.Fatalf("obcTimeout = %v, want 8s", obcTimeout)
	}
	if maxAPIResponseBytes != 2<<20 || maxIconBytes != 2<<20 {
		t.Fatalf("limits = api %d icon %d, want 2MiB each", maxAPIResponseBytes, maxIconBytes)
	}
}
