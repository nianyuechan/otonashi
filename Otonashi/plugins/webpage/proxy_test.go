package webpage

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestParseProxyURLValidation(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{raw: "", want: true},
		{raw: "http://127.0.0.1:7897", want: true},
		{raw: "https://proxy.example.com:8443", want: true},
		{raw: "http://user:pass@127.0.0.1:7897", want: true},
		{raw: " http://127.0.0.1:7897", want: false},
		{raw: "http://127.0.0.1:7897/", want: true},
		{raw: "http://127.0.0.1:7897/#frag", want: false},
		{raw: "ftp://127.0.0.1:7897", want: false},
		{raw: "http://", want: false},
		{raw: "http://127.0.0.1:0", want: false},
		{raw: "http://127.0.0.1:7897/\x01", want: false},
	}
	for _, tc := range cases {
		parsed, err := parseProxyURL(tc.raw)
		if tc.want && (err != nil || (tc.raw != "" && parsed == nil)) {
			t.Errorf("parseProxyURL(%q) = %v, %v; want valid", tc.raw, parsed, err)
		}
		if !tc.want && err == nil {
			t.Errorf("parseProxyURL(%q) accepted invalid proxy", tc.raw)
		}
	}
}

func TestTargetPolicyBlocksInternalHostnames(t *testing.T) {
	policy := newTargetPolicy(false, []int{80, 443})
	for _, raw := range []string{
		"http://localhost/",
		"http://LOCALHOST./",
		"http://a.local/",
		"http://b.internal/",
		"http://c.localdomain./",
	} {
		if _, err := policy.validate(raw); !errors.Is(err, errTargetBlocked) {
			t.Errorf("validate(%q) = %v, want blocked", raw, err)
		}
	}
}

type fakeHTTPProxy struct {
	server   *httptest.Server
	requests atomic.Int64
}

func newFakeHTTPProxy(t *testing.T, handler http.HandlerFunc) *fakeHTTPProxy {
	t.Helper()
	fake := &fakeHTTPProxy{}
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.requests.Add(1)
		handler(w, r)
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

func (f *fakeHTTPProxy) URL(t *testing.T) *url.URL {
	t.Helper()
	parsed, err := url.Parse(f.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func (f *fakeHTTPProxy) assertCount(t *testing.T, want int64) {
	t.Helper()
	if got := f.requests.Load(); got != want {
		t.Fatalf("proxy request count = %d, want %d", got, want)
	}
}

func TestFetchPageUsesUpstreamProxy(t *testing.T) {
	proxy := newFakeHTTPProxy(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "example.com" || r.URL.Path != "/article" {
			t.Errorf("proxy got URL %q, want http://example.com/article", r.URL.String())
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><head><title>代理页</title></head><body>代理正文</body></html>"))
	})
	policy := newTargetPolicy(false, []int{80, 443})
	page, err := fetchPage(context.Background(), newProxyHTTPClient(proxy.URL(t)), policy,
		"http://example.com/article", staticBodyLimit, true)
	if err != nil {
		t.Fatalf("fetchPage through proxy: %v", err)
	}
	if page.StatusCode != http.StatusOK || !strings.Contains(string(page.Body), "代理正文") {
		t.Fatalf("page = %+v", page)
	}
	proxy.assertCount(t, 1)
}

func TestFetchPageBlocksInternalTargetsBeforeProxy(t *testing.T) {
	proxy := newFakeHTTPProxy(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("should-not-be-called"))
	})
	client := newProxyHTTPClient(proxy.URL(t))
	policy := newTargetPolicy(false, []int{80, 443})
	for _, raw := range []string{
		"http://127.0.0.1/",
		"http://169.254.169.254/latest/meta-data",
		"http://localhost/",
		"http://a.local/",
		"http://b.internal/",
		"http://example.com:8080/",
	} {
		t.Run(raw, func(t *testing.T) {
			_, err := fetchPage(context.Background(), client, policy, raw, staticBodyLimit, true)
			if !errors.Is(err, errTargetBlocked) {
				t.Fatalf("fetchPage(%q) = %v, want blocked", raw, err)
			}
			proxy.assertCount(t, 0)
		})
	}
}

func TestFetchPageBlocksRedirectBeforeProxyHop(t *testing.T) {
	proxy := newFakeHTTPProxy(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("first hop"))
	})
	client := newProxyHTTPClient(proxy.URL(t))
	policy := newTargetPolicy(false, []int{80, 443})
	_, err := fetchPage(context.Background(), client, policy, "http://example.com/start", staticBodyLimit, true)
	if !errors.Is(err, errTargetBlocked) {
		t.Fatalf("redirect to link-local = %v, want blocked", err)
	}
	// The first hop is necessarily fetched; the internal redirect target must
	// never be sent to the upstream proxy.
	proxy.assertCount(t, 1)
}

func TestPluginParsesStaticPageThroughProxy(t *testing.T) {
	proxy := newFakeHTTPProxy(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>代理静态页</title></head><body>代理静态正文</body></html>`))
	})
	p := New(Options{}).(*plugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{}
	config := configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0,
		"proxy_url": proxy.URL(t).String(),
	}
	c := testContext(sender, config, inspector)
	c.Event.Message = []sdk.Segment{sdk.Text("#解析网页 http://example.com/")}
	if _, err := p.handleParse(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if inspector.count() != 0 {
		t.Fatalf("static proxy parse unexpectedly used browser: %+v", inspector.requests)
	}
	reply := sender.lastText()
	if !strings.Contains(reply, "代理静态页") || !strings.Contains(reply, "代理静态正文") {
		t.Fatalf("reply = %s", reply)
	}
	proxy.assertCount(t, 1)
}

func TestPluginRejectsInternalTargetsBeforeProxy(t *testing.T) {
	proxy := newFakeHTTPProxy(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("should-not-be-called"))
	})
	p := New(Options{}).(*plugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{}
	config := configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0,
		"proxy_url": proxy.URL(t).String(),
	}
	c := testContext(sender, config, inspector)
	c.Event.Message = []sdk.Segment{sdk.Text("#解析网页 http://127.0.0.1/")}
	if _, err := p.handleParse(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sender.lastText(), "SSRF") {
		t.Fatalf("reply = %s", sender.lastText())
	}
	if inspector.count() != 0 {
		t.Fatalf("browser was called for blocked proxy target")
	}
	proxy.assertCount(t, 0)
}

func TestPluginRejectsBadProxyConfig(t *testing.T) {
	cases := []struct {
		name  string
		value any
	}{
		{name: "null", value: nil},
		{name: "non-string", value: 123},
		{name: "ftp", value: "ftp://127.0.0.1:7897"},
		{name: "whitespace", value: " http://127.0.0.1:7897"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := New(Options{}).(*plugin)
			sender := &fakeSender{}
			inspector := &fakeInspector{}
			config := configMap{
				"enabled": true, "master_only": false, "cooldown_seconds": 0,
				"proxy_url": tc.value,
			}
			c := testContext(sender, config, inspector)
			c.Event.Message = []sdk.Segment{sdk.Text("#解析网页 https://example.com/")}
			if _, err := p.handleParse(context.Background(), c); err != nil {
				t.Fatal(err)
			}
			if sender.count() != 1 || !strings.Contains(sender.lastText(), "代理配置无效") {
				t.Fatalf("reply = %s", sender.lastText())
			}
			if inspector.count() != 0 {
				t.Fatalf("bad proxy config reached browser")
			}
		})
	}
}

func TestInspectWaitUntilPerMode(t *testing.T) {
	cases := []struct {
		mode sdk.WebpageMode
		want string
	}{
		{mode: sdk.WebpageModeExtract, want: sdk.WebpageWaitDOMContentLoaded},
		{mode: sdk.WebpageModeScreenshot, want: sdk.WebpageWaitLoad},
		{mode: sdk.WebpageModeBoth, want: sdk.WebpageWaitLoad},
	}
	view := configMap{"enabled": true, "master_only": false}
	config := loadSettings(view)
	for _, tc := range cases {
		t.Run(string(tc.mode), func(t *testing.T) {
			p := New(Options{}).(*plugin)
			sender := &fakeSender{}
			inspector := &fakeInspector{result: StatusFinalURL("https://example.com/", "标题", "正文")}
			c := testContext(sender, view, inspector)
			if _, err := p.core.inspect(context.Background(), c, config, "https://example.com/", tc.mode, "", 0); err != nil {
				t.Fatal(err)
			}
			if inspector.count() != 1 || inspector.requests[0].Options.WaitUntil != tc.want {
				t.Fatalf("request = %+v, want wait_until %s", inspector.requests, tc.want)
			}
		})
	}
}

func TestAutoDoesNotDedupFailedReply(t *testing.T) {
	p := NewAuto(Options{}).(*autoPlugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{err: errors.New("temporary timeout")}
	config := configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0,
		"dedup_seconds": 60, "mode": "extract", "reply_errors": false,
		"always_browser_on_parse": true,
	}
	c := testContext(sender, config, inspector)
	c.Event.Message = []sdk.Segment{sdk.Text("https://example.com/")}
	if result, err := p.handleMessage(context.Background(), c); err != nil || result != sdk.Next {
		t.Fatalf("failed attempt result=%v err=%v", result, err)
	}
	if sender.count() != 0 {
		t.Fatalf("quiet failure sent %d replies", sender.count())
	}

	inspector.err = nil
	inspector.result = StatusFinalURL("https://example.com/", "成功页", "成功正文")
	if result, err := p.handleMessage(context.Background(), c); err != nil || result != sdk.Stop {
		t.Fatalf("successful retry result=%v err=%v", result, err)
	}
	if sender.count() != 1 || !strings.Contains(sender.lastText(), "成功正文") {
		t.Fatalf("successful retry reply = %s", sender.lastText())
	}

	if result, err := p.handleMessage(context.Background(), c); err != nil || result != sdk.Next {
		t.Fatalf("dedup replay result=%v err=%v", result, err)
	}
	if sender.count() != 1 {
		t.Fatalf("dedup replay sent extra reply: %d", sender.count())
	}
}

func TestAutoBadProxyFailsClosedEvenQuiet(t *testing.T) {
	p := NewAuto(Options{}).(*autoPlugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{}
	config := configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0,
		"proxy_url": "ftp://127.0.0.1:7897", "reply_errors": false,
	}
	c := testContext(sender, config, inspector)
	c.Event.Message = []sdk.Segment{sdk.Text("https://example.com/")}
	result, err := p.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result=%v err=%v", result, err)
	}
	if sender.count() != 1 || !strings.Contains(sender.lastText(), "自动解析配置无效") {
		t.Fatalf("reply = %s", sender.lastText())
	}
}
