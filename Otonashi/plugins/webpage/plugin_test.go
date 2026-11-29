package webpage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestExtractHTML(t *testing.T) {
	document := []byte(`<!doctype html><html><head><title> 示例 &amp; 页面 </title>
<meta name="description" content="一句话简介">
<meta name="keywords" content="网页,解析">
<style>body{color:red}</style></head><body>
<h1>标题</h1><p>第一段&nbsp;文字</p><script>ignoreMe()</script>
<footer>结尾</footer></body></html>`)
	got := extractHTML(document, 1500)
	if got.Title != "示例 & 页面" {
		t.Fatalf("title = %q", got.Title)
	}
	if got.Description != "一句话简介" || got.Keywords != "网页,解析" {
		t.Fatalf("meta = %+v", got)
	}
	if strings.Contains(got.Text, "ignoreMe") || strings.Contains(got.Text, "color:red") {
		t.Fatalf("script/style leaked into text: %q", got.Text)
	}
	if !strings.Contains(got.Text, "第一段") {
		t.Fatalf("text = %q", got.Text)
	}
	if truncated := extractHTML(document, 10); !truncated.Truncated {
		t.Fatalf("expected truncation: %+v", truncated)
	}
}

func TestExtractHTMLFlagsShell(t *testing.T) {
	document := []byte(`<html><body><div id="root"></div><script src="/app.js"></script><p>Loading</p></body></html>`)
	got := extractHTML(document, 1500)
	if !got.SPAHint {
		t.Fatalf("SPA shell was not detected: %+v", got)
	}
}

func TestTargetPolicyBlocksSchemesUserinfoAndPorts(t *testing.T) {
	policy := newTargetPolicy(false, []int{80, 443})
	cases := []struct {
		raw  string
		kind error
	}{
		{"file:///etc/passwd", errTargetInvalid},
		{"ftp://example.com/", errTargetInvalid},
		{"http://user:pass@example.com/", errTargetInvalid},
		{"http://example.com:8080/", errTargetBlocked},
		{"http://127.0.0.1/", errTargetBlocked},
		{"http://169.254.169.254/latest/meta-data", errTargetBlocked},
		{"http://[::1]/", errTargetBlocked},
	}
	for _, tc := range cases {
		if _, err := policy.validate(tc.raw); !errors.Is(err, tc.kind) {
			t.Errorf("validate(%q) = %v, want %v", tc.raw, err, tc.kind)
		}
	}
	if _, err := policy.validate("https://example.com/path?q=1"); err != nil {
		t.Fatalf("public URL rejected: %v", err)
	}
}

func TestFetchPageRevalidatesRedirects(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
	}))
	defer server.Close()
	policy := newTargetPolicy(true, []int{serverPort(t, server.URL)})
	_, err := fetchPage(context.Background(), newSafeHTTPClient(policy), policy, server.URL, staticBodyLimit, true)
	if !errors.Is(err, errTargetBlocked) {
		t.Fatalf("redirect to link-local = %v, want blocked", err)
	}
}

func TestFetchPageAllowsPrivateOnlyWhenConfigured(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body>ok</body></html>"))
	}))
	defer server.Close()
	port := serverPort(t, server.URL)

	blocked := newTargetPolicy(false, []int{port})
	if _, err := fetchPage(context.Background(), newSafeHTTPClient(blocked), blocked, server.URL, staticBodyLimit, true); !errors.Is(err, errTargetBlocked) {
		t.Fatalf("private URL with allowPrivate=false = %v", err)
	}

	allowed := newTargetPolicy(true, []int{port})
	page, err := fetchPage(context.Background(), newSafeHTTPClient(allowed), allowed, server.URL, staticBodyLimit, true)
	if err != nil {
		t.Fatalf("private URL with allowPrivate=true: %v", err)
	}
	if page.StatusCode != http.StatusOK || !strings.Contains(string(page.Body), "ok") {
		t.Fatalf("page = %+v", page)
	}
}

func TestFetchPageRejectsOversizeBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(strings.Repeat("x", staticBodyLimit+1)))
	}))
	defer server.Close()
	policy := newTargetPolicy(true, []int{serverPort(t, server.URL)})
	_, err := fetchPage(context.Background(), newSafeHTTPClient(policy), policy, server.URL, staticBodyLimit, true)
	if !errors.Is(err, errTargetTooLarge) {
		t.Fatalf("oversize body = %v, want too large", err)
	}
}

func TestPluginDefaultsAndGating(t *testing.T) {
	settings := loadSettings(configMap{})
	if settings.Enabled || !settings.MasterOnly || settings.AllowPrivateHosts || settings.Cooldown != 10*time.Second {
		t.Fatalf("unsafe defaults: %+v", settings)
	}

	p := New(Options{}).(*plugin)
	sender := &fakeSender{}
	c := testContext(sender, configMap{"enabled": false}, &fakeInspector{})
	result, err := p.handleParse(context.Background(), c)
	if err != nil || result != sdk.Next || sender.count() != 0 {
		t.Fatalf("disabled plugin result=%v err=%v replies=%d", result, err, sender.count())
	}

	c.Config = configMap{"enabled": true, "master_only": true}
	c.Permissions.IsMaster = false
	result, err = p.handleParse(context.Background(), c)
	if err != nil || result != sdk.Next || sender.count() != 0 {
		t.Fatalf("non-master plugin result=%v err=%v replies=%d", result, err, sender.count())
	}
}

func TestPluginStaticParse(t *testing.T) {
	pageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>静态页</title><meta name="description" content="简介"></head><body><p>正文内容</p></body></html>`))
	}))
	defer pageServer.Close()

	p := New(Options{AllowedPorts: []int{serverPort(t, pageServer.URL)}}).(*plugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{}
	c := testContext(sender, configMap{"enabled": true, "master_only": false, "allow_private_hosts": true}, inspector)
	text := "#解析网页 " + pageServer.URL
	c.Event.Message = []sdk.Segment{sdk.Text(text)}

	result, err := p.handleParse(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result=%v err=%v", result, err)
	}
	if inspector.count() != 0 {
		t.Fatalf("static HTML unexpectedly used browser: %+v", inspector.requests)
	}
	reply := sender.lastText()
	for _, want := range []string{"网页解析：静态页", "HTTP 200", "简介", "正文内容"} {
		if !strings.Contains(reply, want) {
			t.Fatalf("reply missing %q: %s", want, reply)
		}
	}
}

func TestPluginSPAFallsBackToBrowser(t *testing.T) {
	pageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<div id="app"></div><script src="/app.js"></script>`))
	}))
	defer pageServer.Close()

	p := New(Options{AllowedPorts: []int{serverPort(t, pageServer.URL)}}).(*plugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{result: StatusFinalURL("https://example.com/final", "浏览器标题", "浏览器正文")}
	c := testContext(sender, configMap{"enabled": true, "master_only": false, "allow_private_hosts": true}, inspector)
	c.Event.Message = []sdk.Segment{sdk.Text("#解析网页 " + pageServer.URL)}
	if _, err := p.handleParse(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if inspector.count() != 1 || inspector.requests[0].Mode != sdk.WebpageModeExtract {
		t.Fatalf("inspector = %+v", inspector.requests)
	}
	if !strings.Contains(sender.lastText(), "浏览器正文") {
		t.Fatalf("reply = %s", sender.lastText())
	}
}

func TestPluginScreenshotSendsPNG(t *testing.T) {
	image := testPNG(t)
	p := New(Options{}).(*plugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{result: sdk.WebpageResult{
		URL: "https://example.com/", FinalURL: "https://example.com/", Title: "截图页",
		StatusCode: 200, Screenshot: image,
	}}
	c := testContext(sender, configMap{"enabled": true, "master_only": false}, inspector)
	c.Event.Message = []sdk.Segment{sdk.Text("#网页截图 https://example.com/")}
	result, err := p.handleScreenshot(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result=%v err=%v", result, err)
	}
	if inspector.count() != 1 || inspector.requests[0].Mode != sdk.WebpageModeScreenshot {
		t.Fatalf("inspector = %+v", inspector.requests)
	}
	if inspector.requests[0].Options.ImageFormat != "png" {
		t.Fatalf("explicit screenshot format = %q, want png", inspector.requests[0].Options.ImageFormat)
	}
	if sender.count() != 1 || len(sender.lastOutgoing().Message) != 2 || sender.lastOutgoing().Message[1].Type != "image" {
		t.Fatalf("outgoing = %+v", sender.lastOutgoing())
	}
	if !strings.Contains(sender.lastText(), "网页截图：截图页") {
		t.Fatalf("summary = %s", sender.lastText())
	}
}

func TestPluginScreenshotPolicyAndBackendErrors(t *testing.T) {
	p := New(Options{}).(*plugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{}
	c := testContext(sender, configMap{"enabled": true, "master_only": false, "cooldown_seconds": 0}, inspector)
	c.Event.Message = []sdk.Segment{sdk.Text("#网页截图 http://127.0.0.1/")}
	if _, err := p.handleScreenshot(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if inspector.count() != 0 || !strings.Contains(sender.lastText(), "SSRF") {
		t.Fatalf("request=%+v reply=%s", inspector.requests, sender.lastText())
	}

	sender.outgoing = nil
	inspector.err = sdk.ErrWebpageDisabled
	c.Event.Message = []sdk.Segment{sdk.Text("#网页截图 https://example.com/")}
	if _, err := p.handleScreenshot(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sender.lastText(), "未开启") {
		t.Fatalf("disabled reply = %s", sender.lastText())
	}
}

func TestPluginScreenshotRejectsOversize(t *testing.T) {
	p := New(Options{}).(*plugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{result: sdk.WebpageResult{
		URL: "https://example.com/", FinalURL: "https://example.com/", Title: "大图",
		StatusCode: 200, Screenshot: make([]byte, sdk.MaxRenderImageBytes+1),
	}}
	c := testContext(sender, configMap{"enabled": true, "master_only": false, "cooldown_seconds": 0}, inspector)
	c.Event.Message = []sdk.Segment{sdk.Text("#网页截图 https://example.com/")}
	if _, err := p.handleScreenshot(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if sender.count() != 1 || len(sender.lastOutgoing().Message) != 1 {
		t.Fatalf("oversize screenshot was sent: %+v", sender.lastOutgoing())
	}
	if !strings.Contains(sender.lastText(), "8 MiB") {
		t.Fatalf("reply = %s", sender.lastText())
	}
}

func TestPluginStaticFailureFallsBackToBrowser(t *testing.T) {
	p := New(Options{AllowedPorts: []int{1}}).(*plugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{result: StatusFinalURL("http://127.0.0.1:1/", "回退页", "浏览器回退正文")}
	c := testContext(sender, configMap{"enabled": true, "master_only": false, "allow_private_hosts": true, "cooldown_seconds": 0}, inspector)
	c.Event.Message = []sdk.Segment{sdk.Text("#解析网页 http://127.0.0.1:1/")}
	if _, err := p.handleParse(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if inspector.count() != 1 || !strings.Contains(sender.lastText(), "浏览器回退正文") {
		t.Fatalf("inspector=%+v reply=%s", inspector.requests, sender.lastText())
	}
}

func TestPluginMultiAccountReplyRouting(t *testing.T) {
	pageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<title>账号页</title><body>正文</body>"))
	}))
	defer pageServer.Close()
	p := New(Options{AllowedPorts: []int{serverPort(t, pageServer.URL)}}).(*plugin)
	config := configMap{"enabled": true, "master_only": false, "allow_private_hosts": true, "cooldown_seconds": 0}
	senderA, senderB := &fakeSender{}, &fakeSender{}
	contextA := testContext(senderA, config, &fakeInspector{})
	contextA.Event.SelfID = 10001
	contextA.Runtime.AccountID = 10001
	contextA.Event.Message = []sdk.Segment{sdk.Text("#解析网页 " + pageServer.URL)}
	contextB := testContext(senderB, config, &fakeInspector{})
	contextB.Event.SelfID = 10002
	contextB.Runtime.AccountID = 10002
	contextB.Event.Message = []sdk.Segment{sdk.Text("#解析网页 " + pageServer.URL)}
	if _, err := p.handleParse(context.Background(), contextA); err != nil {
		t.Fatal(err)
	}
	if _, err := p.handleParse(context.Background(), contextB); err != nil {
		t.Fatal(err)
	}
	if senderA.lastOutgoing().AccountID != 10001 || senderB.lastOutgoing().AccountID != 10002 {
		t.Fatalf("routing = %d/%d", senderA.lastOutgoing().AccountID, senderB.lastOutgoing().AccountID)
	}
}

func TestPluginStatusReportsRedirect(t *testing.T) {
	var serverURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, serverURL+"/final", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("final"))
	}))
	defer server.Close()
	serverURL = server.URL

	p := New(Options{AllowedPorts: []int{serverPort(t, serverURL)}}).(*plugin)
	sender := &fakeSender{}
	c := testContext(sender, configMap{"enabled": true, "master_only": false, "allow_private_hosts": true}, &fakeInspector{})
	c.Event.Message = []sdk.Segment{sdk.Text("#http状态 " + serverURL + "/start")}
	if _, err := p.handleStatus(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	reply := sender.lastText()
	for _, want := range []string{"状态：200 OK", "跳转：1 次", "text/html"} {
		if !strings.Contains(reply, want) {
			t.Fatalf("reply missing %q: %s", want, reply)
		}
	}
}

func TestPluginCooldown(t *testing.T) {
	pageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<title>ok</title>"))
	}))
	defer pageServer.Close()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	p := New(Options{AllowedPorts: []int{serverPort(t, pageServer.URL)}, Now: func() time.Time { return now }}).(*plugin)
	sender := &fakeSender{}
	c := testContext(sender, configMap{"enabled": true, "master_only": false, "allow_private_hosts": true, "cooldown_seconds": 10}, &fakeInspector{})
	c.Event.Message = []sdk.Segment{sdk.Text("#解析网页 " + pageServer.URL)}
	if _, err := p.handleParse(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	second, err := p.handleParse(context.Background(), c)
	if err != nil || second != sdk.Next || sender.count() != 1 {
		t.Fatalf("second result=%v err=%v replies=%d", second, err, sender.count())
	}
}

func testContext(sender sdk.Sender, config sdk.ConfigView, inspector sdk.WebpageInspector) *sdk.Context {
	return &sdk.Context{
		Event: &sdk.Event{
			SelfID: 10001, UserID: 20002, GroupID: 30003, MessageType: "group", PostType: "message",
			Message: []sdk.Segment{sdk.Text("#解析网页 https://example.com/")},
		},
		Sender:      sender,
		Webpage:     inspector,
		Config:      config,
		Permissions: sdk.Permissions{},
	}
}

func serverPort(t *testing.T, raw string) int {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func testJPEG(t *testing.T) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 1, 1)), &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

type configMap map[string]any

func (c configMap) Revision() uint64 { return 1 }

func (c configMap) Get(key string) (json.RawMessage, bool) {
	value, ok := c[key]
	if !ok {
		return nil, false
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, false
	}
	return raw, true
}

type fakeSender struct {
	mu       sync.Mutex
	outgoing []sdk.Outgoing
}

func (s *fakeSender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outgoing = append(s.outgoing, outgoing)
	return sdk.SendResult{}, nil
}

func (s *fakeSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *fakeSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.outgoing)
}

func (s *fakeSender) lastText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.outgoing) == 0 {
		return ""
	}
	var builder strings.Builder
	for _, segment := range s.outgoing[len(s.outgoing)-1].Message {
		if segment.Type == "text" {
			if text, ok := segment.Data["text"].(string); ok {
				builder.WriteString(text)
			}
		}
	}
	return builder.String()
}

func (s *fakeSender) lastOutgoing() sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.outgoing) == 0 {
		return sdk.Outgoing{}
	}
	return s.outgoing[len(s.outgoing)-1]
}

type fakeInspector struct {
	mu       sync.Mutex
	requests []sdk.WebpageRequest
	result   sdk.WebpageResult
	err      error
}

func (f *fakeInspector) Inspect(_ context.Context, request sdk.WebpageRequest) (sdk.WebpageResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, request)
	return f.result, f.err
}

func (f *fakeInspector) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

// StatusFinalURL is a tiny test helper to keep the SPA fixture readable.
func StatusFinalURL(finalURL, title, text string) sdk.WebpageResult {
	return sdk.WebpageResult{FinalURL: finalURL, Title: title, Text: text, StatusCode: 200}
}
