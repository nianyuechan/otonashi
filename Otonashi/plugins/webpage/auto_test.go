package webpage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestAutoPluginDescriptorAndDefaults(t *testing.T) {
	settings := loadAutoSettings(configMap{})
	if settings.Enabled || !settings.MasterOnly {
		t.Fatalf("unsafe auto defaults: %+v", settings)
	}
	if settings.Cooldown != 15*time.Second || settings.Dedup != 60*time.Second {
		t.Fatalf("auto windows = %s/%s", settings.Cooldown, settings.Dedup)
	}
	if settings.Mode != sdk.WebpageModeExtract || settings.ReplyErrors {
		t.Fatalf("auto defaults = %+v", settings)
	}
	if settings.ScreenshotFormat != "jpeg" || settings.ScreenshotQuality != 85 || settings.IncludeText {
		t.Fatalf("auto screenshot defaults = %+v", settings)
	}
	p := NewAuto(Options{}).(*autoPlugin)
	desc := p.Descriptor()
	if desc.ID != AutoPluginID || desc.Priority != AutoPriority || desc.Version != Version {
		t.Fatalf("descriptor = %+v", desc)
	}
	if desc.Description != "自动解析消息中的网页链接" {
		t.Fatalf("description = %q", desc.Description)
	}
}

func TestExtractFirstHTTPURL(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{"plain", "https://example.com/path", "https://example.com/path"},
		{"first", "看 https://example.com/a 和 https://example.com/b", "https://example.com/a"},
		{"chinese-comma", "看这个 https://example.com/a，后面还有字", "https://example.com/a"},
		{"ascii-parens", "（参见 https://example.com/post?x=1）", "https://example.com/post?x=1"},
		{"outer-parenthesis", "(https://example.com/a)", "https://example.com/a"},
		{"balanced-parenthesis", "https://example.com/wiki/Go_(language)", "https://example.com/wiki/Go_(language)"},
		{"trailing-punctuation", "https://example.com/a).", "https://example.com/a"},
		{"angle", "<https://example.com/a>", "https://example.com/a"},
		{"quote", `"https://example.com/a"`, "https://example.com/a"},
		{"uppercase", "HTTPS://EXAMPLE.COM/Path", "HTTPS://EXAMPLE.COM/Path"},
		{"no-url", "这里没有链接，只有文字。", ""},
		{"image-only", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event := &sdk.Event{}
			if tc.name == "image-only" {
				event.Message = []sdk.Segment{{Type: "image", Data: map[string]any{"url": "https://example.com/a.png"}}}
			} else {
				event.Message = []sdk.Segment{sdk.Text(tc.text)}
			}
			if got := extractFirstHTTPURL(event); got != tc.want {
				t.Fatalf("extractFirstHTTPURL(%q) = %q, want %q", tc.text, got, tc.want)
			}
		})
	}

	event := &sdk.Event{Message: []sdk.Segment{
		sdk.Text("只有说明文字"),
		{Type: "json", Data: map[string]any{"url": "https://example.com/card"}},
	}}
	if got := extractFirstHTTPURL(event); got != "" {
		t.Fatalf("non-text json segment triggered extraction: %q", got)
	}
}

func TestAutoPluginConfigFailClosed(t *testing.T) {
	cases := []struct {
		name   string
		config configMap
	}{
		{"null-list", configMap{"enabled": true, "master_only": false, "allowed_domains": nil}},
		{"non-string-item", configMap{"enabled": true, "master_only": false, "blocked_domains": []any{"ok.test", 7}}},
		{"wildcard", configMap{"enabled": true, "master_only": false, "allowed_domains": []any{"*.example.com"}}},
		{"invalid-mode", configMap{"enabled": true, "master_only": false, "mode": "video"}},
		{"invalid-format", configMap{"enabled": true, "master_only": false, "mode": "screenshot", "screenshot_format": "webp"}},
		{"bad-quality", configMap{"enabled": true, "master_only": false, "mode": "screenshot", "screenshot_quality": 0}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewAuto(Options{}).(*autoPlugin)
			sender := &fakeSender{}
			inspector := &fakeInspector{}
			c := testContext(sender, tc.config, inspector)
			c.Event.Message = []sdk.Segment{sdk.Text("https://example.com/")}
			result, err := p.handleMessage(context.Background(), c)
			if err != nil || result != sdk.Next || sender.count() != 0 || inspector.count() != 0 {
				t.Fatalf("result=%v err=%v replies=%d browser=%d", result, err, sender.count(), inspector.count())
			}
		})
	}
}

func TestAutoPluginConfigErrorWithReplyErrors(t *testing.T) {
	p := NewAuto(Options{}).(*autoPlugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{}
	c := testContext(sender, configMap{
		"enabled": true, "master_only": false, "reply_errors": true,
		"allowed_domains": nil,
	}, inspector)
	c.Event.Message = []sdk.Segment{sdk.Text("https://example.com/")}
	result, err := p.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Stop || sender.count() != 1 {
		t.Fatalf("result=%v err=%v replies=%d", result, err, sender.count())
	}
	if !strings.Contains(sender.lastText(), "配置无效") || inspector.count() != 0 {
		t.Fatalf("reply=%q browser=%d", sender.lastText(), inspector.count())
	}
}

func TestAutoPluginEligibilityAndArbitration(t *testing.T) {
	p := NewAuto(Options{}).(*autoPlugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{}
	base := configMap{"enabled": true, "master_only": false, "cooldown_seconds": 0, "dedup_seconds": 0, "always_browser_on_parse": true}
	c := testContext(sender, base, inspector)
	c.Event.Message = []sdk.Segment{sdk.Text("https://example.com/")}

	c.Permissions.IsMaster = false
	c.Commands = &fakeArbiter{higher: true}
	result, err := p.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Next || sender.count() != 0 || inspector.count() != 0 {
		t.Fatalf("higher-priority result=%v err=%v replies=%d browser=%d", result, err, sender.count(), inspector.count())
	}

	// The yield must not consume the user's cooldown: the same URL without a
	// higher-priority owner still proceeds immediately.
	c.Commands = &fakeArbiter{}
	c.Permissions.IsMaster = true
	result, err = p.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Stop || sender.count() != 1 {
		t.Fatalf("after yield result=%v err=%v replies=%d", result, err, sender.count())
	}

	sender.outgoing = nil
	inspector.requests = nil
	c.Config = configMap{"enabled": true, "master_only": true}
	c.Permissions.IsMaster = false
	result, err = p.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Next || sender.count() != 0 || inspector.count() != 0 {
		t.Fatalf("master-only result=%v err=%v replies=%d", result, err, sender.count())
	}

	c.Event.UserID = c.Event.SelfID
	c.Config = base
	c.Permissions.IsMaster = true
	result, err = p.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Next || sender.count() != 0 || inspector.count() != 0 {
		t.Fatalf("self result=%v err=%v replies=%d", result, err, sender.count())
	}
}

func TestAutoPluginStaticParseAndAccountRouting(t *testing.T) {
	pageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>裸链页</title></head><body>自动正文</body></html>`))
	}))
	defer pageServer.Close()

	p := NewAuto(Options{AllowedPorts: []int{serverPort(t, pageServer.URL)}}).(*autoPlugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{}
	c := testContext(sender, configMap{
		"enabled": true, "master_only": false, "allow_private_hosts": true,
		"cooldown_seconds": 0, "dedup_seconds": 0,
	}, inspector)
	c.Event.SelfID = 10007
	c.Runtime.AccountID = 10007
	c.Event.Message = []sdk.Segment{sdk.Text("随手分享 " + pageServer.URL + "/article")}
	result, err := p.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Stop || sender.count() != 1 {
		t.Fatalf("result=%v err=%v replies=%d", result, err, sender.count())
	}
	for _, want := range []string{"网页解析：裸链页", "自动正文"} {
		if !strings.Contains(sender.lastText(), want) {
			t.Fatalf("reply missing %q: %s", want, sender.lastText())
		}
	}
	if inspector.count() != 0 {
		t.Fatalf("static page unexpectedly used browser: %+v", inspector.requests)
	}
	if sender.lastOutgoing().AccountID != 10007 {
		t.Fatalf("reply account = %d, want 10007", sender.lastOutgoing().AccountID)
	}
}

func TestAutoPluginSPAFallsBackToBrowser(t *testing.T) {
	pageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<div id="app"></div><script src="/app.js"></script>`))
	}))
	defer pageServer.Close()
	p := NewAuto(Options{AllowedPorts: []int{serverPort(t, pageServer.URL)}}).(*autoPlugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{result: StatusFinalURL("https://example.com/final", "浏览器裸链", "浏览器正文")}
	c := testContext(sender, configMap{
		"enabled": true, "master_only": false, "allow_private_hosts": true,
		"cooldown_seconds": 0, "dedup_seconds": 0,
	}, inspector)
	c.Event.Message = []sdk.Segment{sdk.Text(pageServer.URL)}
	if _, err := p.handleMessage(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if inspector.count() != 1 || inspector.requests[0].Mode != sdk.WebpageModeExtract {
		t.Fatalf("inspector = %+v", inspector.requests)
	}
	if !strings.Contains(sender.lastText(), "浏览器正文") {
		t.Fatalf("reply = %s", sender.lastText())
	}
}

func TestAutoPluginCooldownDedupAndCanonicalURL(t *testing.T) {
	pageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<title>窗口页</title><body>正文</body>"))
	}))
	defer pageServer.Close()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	p := NewAuto(Options{AllowedPorts: []int{serverPort(t, pageServer.URL)}, Now: func() time.Time { return now }}).(*autoPlugin)
	sender := &fakeSender{}
	cfg := configMap{
		"enabled": true, "master_only": false, "allow_private_hosts": true,
		"cooldown_seconds": 10, "dedup_seconds": 60,
	}
	c := testContext(sender, cfg, &fakeInspector{})
	c.Event.Message = []sdk.Segment{sdk.Text(pageServer.URL + "/page#frag")}
	if _, err := p.handleMessage(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if sender.count() != 1 {
		t.Fatalf("first reply count = %d", sender.count())
	}

	// Same canonical URL in the same group is deduplicated across users.
	c.Event.UserID = 20003
	c.Event.Message = []sdk.Segment{sdk.Text(pageServer.URL + "/page")}
	result, err := p.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Next || sender.count() != 1 {
		t.Fatalf("dedup result=%v err=%v replies=%d", result, err, sender.count())
	}

	// The deduplicated user did not consume their own cooldown, so a different
	// URL from the same user still proceeds.
	c.Event.UserID = 20003
	c.Event.Message = []sdk.Segment{sdk.Text(pageServer.URL + "/other")}
	result, err = p.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Stop || sender.count() != 2 {
		t.Fatalf("other-url result=%v err=%v replies=%d", result, err, sender.count())
	}

	// The first user's per-user cooldown still applies to a different URL.
	c.Event.UserID = 20002
	c.Event.Message = []sdk.Segment{sdk.Text(pageServer.URL + "/third")}
	result, err = p.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Next || sender.count() != 2 {
		t.Fatalf("cooldown result=%v err=%v replies=%d", result, err, sender.count())
	}
}

func TestAutoPluginBlockedURLDoesNotConsumeCooldown(t *testing.T) {
	pageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<title>恢复页</title><body>正文</body>"))
	}))
	defer pageServer.Close()
	p := NewAuto(Options{AllowedPorts: []int{serverPort(t, pageServer.URL)}}).(*autoPlugin)
	sender := &fakeSender{}
	c := testContext(sender, configMap{
		"enabled": true, "master_only": false, "allow_private_hosts": false,
		"cooldown_seconds": 10, "dedup_seconds": 0,
	}, &fakeInspector{})
	c.Event.Message = []sdk.Segment{sdk.Text(pageServer.URL)}
	result, err := p.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Next || sender.count() != 0 {
		t.Fatalf("private block result=%v err=%v replies=%d", result, err, sender.count())
	}

	c.Config = configMap{
		"enabled": true, "master_only": false, "allow_private_hosts": true,
		"cooldown_seconds": 10, "dedup_seconds": 0,
	}
	result, err = p.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Stop || sender.count() != 1 {
		t.Fatalf("after block result=%v err=%v replies=%d", result, err, sender.count())
	}
}

func TestAutoPluginSilentFailures(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/nonhtml", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte("%PDF-1.7"))
	})
	mux.HandleFunc("/404", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("<html><title>missing</title><body>404</body></html>"))
	})
	mux.HandleFunc("/403", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<html><title>forbidden</title><body>403</body></html>"))
	})
	mux.HandleFunc("/spa", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<div id="app"></div><script src="/app.js"></script>`))
	})
	mux.HandleFunc("/oversize", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(strings.Repeat("x", staticBodyLimit+1)))
	})
	mux.HandleFunc("/redirect-private", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://10.0.0.1/", http.StatusFound)
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	base := configMap{
		"enabled": true, "master_only": false, "allow_private_hosts": true,
		"cooldown_seconds": 0, "dedup_seconds": 0,
	}
	cases := []struct {
		name        string
		path        string
		config      configMap
		inspector   *fakeInspector
		wantBrowser int
	}{
		{"non-html", "/nonhtml", base, &fakeInspector{}, 0},
		{"http-404", "/404", base, &fakeInspector{}, 0},
		{"http-403", "/403", base, &fakeInspector{}, 0},
		{"oversize", "/oversize", base, &fakeInspector{}, 0},
		{"redirect-private", "/redirect-private", base, &fakeInspector{}, 0},
		{"browser-disabled", "/spa", base, &fakeInspector{err: sdk.ErrWebpageDisabled}, 1},
		{"domain-blocked", "/nonhtml", configMap{
			"enabled": true, "master_only": false, "allow_private_hosts": true,
			"cooldown_seconds": 0, "dedup_seconds": 0,
			"allowed_domains": []any{"allowed.test"},
		}, &fakeInspector{}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewAuto(Options{AllowedPorts: []int{serverPort(t, server.URL)}}).(*autoPlugin)
			sender := &fakeSender{}
			c := testContext(sender, tc.config, tc.inspector)
			c.Event.Message = []sdk.Segment{sdk.Text(server.URL + tc.path)}
			result, err := p.handleMessage(context.Background(), c)
			if err != nil || result != sdk.Next || sender.count() != 0 {
				t.Fatalf("result=%v err=%v replies=%d", result, err, sender.count())
			}
			if tc.inspector.count() != tc.wantBrowser {
				t.Fatalf("browser calls = %d, want %d", tc.inspector.count(), tc.wantBrowser)
			}
		})
	}
}

func TestAutoPluginReplyErrors(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/404", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("<html><title>missing</title><body>404</body></html>"))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	p := NewAuto(Options{AllowedPorts: []int{serverPort(t, server.URL)}}).(*autoPlugin)
	sender := &fakeSender{}
	c := testContext(sender, configMap{
		"enabled": true, "master_only": false, "allow_private_hosts": true,
		"cooldown_seconds": 0, "dedup_seconds": 0, "reply_errors": true,
	}, &fakeInspector{})
	c.Event.Message = []sdk.Segment{sdk.Text(server.URL + "/404")}
	result, err := p.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Stop || sender.count() != 1 {
		t.Fatalf("404 result=%v err=%v replies=%d", result, err, sender.count())
	}
	if !strings.Contains(sender.lastText(), "HTTP 404") {
		t.Fatalf("reply = %s", sender.lastText())
	}

	sender.outgoing = nil
	c.Config = configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0, "dedup_seconds": 0,
		"reply_errors": true, "allowed_domains": []any{"allowed.test"},
	}
	c.Event.Message = []sdk.Segment{sdk.Text("https://example.com/")}
	result, err = p.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Stop || sender.count() != 1 {
		t.Fatalf("domain result=%v err=%v replies=%d", result, err, sender.count())
	}
	if !strings.Contains(sender.lastText(), "域名") {
		t.Fatalf("domain reply = %s", sender.lastText())
	}
}

func TestAutoPluginModes(t *testing.T) {
	pngBytes := testPNG(t)
	base := configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0, "dedup_seconds": 0,
	}
	t.Run("screenshot", func(t *testing.T) {
		jpegBytes := testJPEG(t)
		p := NewAuto(Options{}).(*autoPlugin)
		sender := &fakeSender{}
		inspector := &fakeInspector{result: sdk.WebpageResult{
			URL: "https://example.com/", FinalURL: "https://example.com/", Title: "截图页",
			StatusCode: 200, Screenshot: jpegBytes,
		}}
		c := testContext(sender, configMap{
			"enabled": true, "master_only": false, "cooldown_seconds": 0, "dedup_seconds": 0,
			"mode": "screenshot",
		}, inspector)
		c.Event.Message = []sdk.Segment{sdk.Text("https://example.com/")}
		result, err := p.handleMessage(context.Background(), c)
		if err != nil || result != sdk.Stop || sender.count() != 1 {
			t.Fatalf("result=%v err=%v replies=%d", result, err, sender.count())
		}
		if inspector.count() != 1 || inspector.requests[0].Mode != sdk.WebpageModeScreenshot {
			t.Fatalf("inspector = %+v", inspector.requests)
		}
		if inspector.requests[0].Options.ImageFormat != "jpeg" || inspector.requests[0].Options.ImageQuality != 85 {
			t.Fatalf("screenshot options = %+v", inspector.requests[0].Options)
		}
		if len(sender.lastOutgoing().Message) != 1 || sender.lastOutgoing().Message[0].Type != "image" {
			t.Fatalf("outgoing = %+v", sender.lastOutgoing())
		}
	})

	t.Run("screenshot-include-text", func(t *testing.T) {
		jpegBytes := testJPEG(t)
		p := NewAuto(Options{}).(*autoPlugin)
		sender := &fakeSender{}
		inspector := &fakeInspector{result: sdk.WebpageResult{
			URL: "https://example.com/", FinalURL: "https://example.com/", Title: "截图页",
			StatusCode: 200, Screenshot: jpegBytes,
		}}
		c := testContext(sender, configMap{
			"enabled": true, "master_only": false, "cooldown_seconds": 0, "dedup_seconds": 0,
			"mode": "screenshot", "screenshot_format": "png", "screenshot_quality": 92, "include_text": true,
		}, inspector)
		c.Event.Message = []sdk.Segment{sdk.Text("https://example.com/")}
		if _, err := p.handleMessage(context.Background(), c); err != nil {
			t.Fatal(err)
		}
		if inspector.requests[0].Options.ImageFormat != "png" || inspector.requests[0].Options.ImageQuality != 92 {
			t.Fatalf("screenshot options = %+v", inspector.requests[0].Options)
		}
		if len(sender.lastOutgoing().Message) != 2 || sender.lastOutgoing().Message[0].Type != "text" ||
			!strings.Contains(sender.lastText(), "网页截图：截图页") {
			t.Fatalf("outgoing = %+v", sender.lastOutgoing())
		}
	})

	t.Run("screenshot-non-html-reply-errors", func(t *testing.T) {
		p := NewAuto(Options{}).(*autoPlugin)
		sender := &fakeSender{}
		inspector := &fakeInspector{result: sdk.WebpageResult{
			URL: "https://example.com/a.pdf", FinalURL: "https://example.com/a.pdf",
			StatusCode: 200, ContentType: "application/pdf",
		}}
		c := testContext(sender, configMap{
			"enabled": true, "master_only": false, "cooldown_seconds": 0, "dedup_seconds": 0,
			"mode": "screenshot", "reply_errors": true,
		}, inspector)
		c.Event.Message = []sdk.Segment{sdk.Text("https://example.com/a.pdf")}
		result, err := p.handleMessage(context.Background(), c)
		if err != nil || result != sdk.Stop || sender.count() != 1 {
			t.Fatalf("result=%v err=%v replies=%d", result, err, sender.count())
		}
		if !strings.Contains(sender.lastText(), "不是 HTML") {
			t.Fatalf("reply = %s", sender.lastText())
		}
	})

	t.Run("screenshot-non-html-silent", func(t *testing.T) {
		p := NewAuto(Options{}).(*autoPlugin)
		sender := &fakeSender{}
		inspector := &fakeInspector{result: sdk.WebpageResult{
			URL: "https://example.com/a.pdf", FinalURL: "https://example.com/a.pdf",
			StatusCode: 200, ContentType: "application/pdf",
		}}
		c := testContext(sender, configMap{
			"enabled": true, "master_only": false, "cooldown_seconds": 0, "dedup_seconds": 0,
			"mode": "screenshot",
		}, inspector)
		c.Event.Message = []sdk.Segment{sdk.Text("https://example.com/a.pdf")}
		result, err := p.handleMessage(context.Background(), c)
		if err != nil || result != sdk.Next || sender.count() != 0 {
			t.Fatalf("result=%v err=%v replies=%d", result, err, sender.count())
		}
	})

	t.Run("screenshot-http-status-silent", func(t *testing.T) {
		p := NewAuto(Options{}).(*autoPlugin)
		sender := &fakeSender{}
		inspector := &fakeInspector{result: sdk.WebpageResult{
			URL: "https://example.com/missing", FinalURL: "https://example.com/missing",
			StatusCode: 404, ContentType: "text/html",
		}}
		c := testContext(sender, configMap{
			"enabled": true, "master_only": false, "cooldown_seconds": 0, "dedup_seconds": 0,
			"mode": "screenshot",
		}, inspector)
		c.Event.Message = []sdk.Segment{sdk.Text("https://example.com/missing")}
		result, err := p.handleMessage(context.Background(), c)
		if err != nil || result != sdk.Next || sender.count() != 0 {
			t.Fatalf("result=%v err=%v replies=%d", result, err, sender.count())
		}
	})

	t.Run("both-degrades-oversize-screenshot", func(t *testing.T) {
		p := NewAuto(Options{}).(*autoPlugin)
		sender := &fakeSender{}
		inspector := &fakeInspector{result: sdk.WebpageResult{
			URL: "https://example.com/", FinalURL: "https://example.com/", Title: "双模页",
			Text: "双模正文", StatusCode: 200, Screenshot: make([]byte, sdk.MaxRenderImageBytes+1),
		}}
		c := testContext(sender, configMap{"enabled": true, "master_only": false, "cooldown_seconds": 0, "dedup_seconds": 0, "mode": "both"}, inspector)
		c.Event.Message = []sdk.Segment{sdk.Text("https://example.com/")}
		result, err := p.handleMessage(context.Background(), c)
		if err != nil || result != sdk.Stop || sender.count() != 1 {
			t.Fatalf("result=%v err=%v replies=%d", result, err, sender.count())
		}
		if inspector.requests[0].Mode != sdk.WebpageModeBoth {
			t.Fatalf("mode = %s", inspector.requests[0].Mode)
		}
		if len(sender.lastOutgoing().Message) != 1 || !strings.Contains(sender.lastText(), "双模正文") {
			t.Fatalf("degraded outgoing = %+v", sender.lastOutgoing())
		}
	})

	t.Run("both-valid", func(t *testing.T) {
		p := NewAuto(Options{}).(*autoPlugin)
		sender := &fakeSender{}
		inspector := &fakeInspector{result: sdk.WebpageResult{
			URL: "https://example.com/", FinalURL: "https://example.com/", Title: "双模页",
			Text: "双模正文", StatusCode: 200, Screenshot: pngBytes,
		}}
		c := testContext(sender, base, inspector)
		c.Config = configMap{"enabled": true, "master_only": false, "cooldown_seconds": 0, "dedup_seconds": 0, "mode": "both"}
		c.Event.Message = []sdk.Segment{sdk.Text("https://example.com/")}
		if _, err := p.handleMessage(context.Background(), c); err != nil {
			t.Fatal(err)
		}
		if len(sender.lastOutgoing().Message) != 2 || sender.lastOutgoing().Message[1].Type != "image" {
			t.Fatalf("outgoing = %+v", sender.lastOutgoing())
		}
	})
}

func TestAutoPluginRequiresNoURL(t *testing.T) {
	p := NewAuto(Options{}).(*autoPlugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{}
	c := testContext(sender, configMap{"enabled": true, "master_only": false}, inspector)
	c.Event.Message = []sdk.Segment{sdk.Text("只有普通聊天内容")}
	result, err := p.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Next || sender.count() != 0 || inspector.count() != 0 {
		t.Fatalf("result=%v err=%v replies=%d", result, err, sender.count())
	}
}

func TestAutoAcceptJSONCardScreenshot(t *testing.T) {
	p := NewAuto(Options{}).(*autoPlugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{result: sdk.WebpageResult{
		URL: "https://example.com/", FinalURL: "https://example.com/", Title: "JSON 卡片页",
		StatusCode: http.StatusOK, ContentType: "text/html", Screenshot: testJPEG(t),
	}}
	c := testContext(sender, configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0, "dedup_seconds": 0,
		"mode": "screenshot", "screenshot_format": "jpeg", "screenshot_quality": 85,
		"include_text": false,
	}, inspector)
	c.Event.Message = []sdk.Segment{{Type: "json", Data: map[string]any{
		"data": `{"app":"com.tencent.structmsg","meta":{"detail_1":{` +
			`"url":"https://example.com/","qqdocurl":"https://example.com/card"}}}`,
	}}}
	decision, err := p.acceptJSONCard(context.Background(), c)
	if err != nil || decision != sdk.AcceptReturn {
		t.Fatalf("decision=%v err=%v", decision, err)
	}
	if inspector.count() != 1 || sender.count() != 1 {
		t.Fatalf("browser=%d replies=%d", inspector.count(), sender.count())
	}
	request := inspector.requests[0]
	if request.URL != "https://example.com/card" || request.Mode != sdk.WebpageModeScreenshot ||
		request.Options.ImageFormat != "jpeg" || request.Options.ImageQuality != 85 {
		t.Fatalf("webpage request = %+v", request)
	}
	outgoing := sender.lastOutgoing()
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" || sender.lastText() != "" {
		t.Fatalf("outgoing = %+v, text = %q", outgoing, sender.lastText())
	}
	if file, _ := outgoing.Message[0].Data["file"].(string); !strings.HasPrefix(file, "base64://") {
		t.Fatalf("image payload = %q, want base64 inline image", file)
	}
}

func TestAutoAcceptJSONCardSecurityAndPolicy(t *testing.T) {
	base := configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0, "dedup_seconds": 0,
		"mode": "screenshot", "screenshot_format": "jpeg", "screenshot_quality": 85,
	}
	cases := []struct {
		name string
		data map[string]any
	}{
		{"loopback", map[string]any{"url": "http://127.0.0.1/secret"}},
		{"private", map[string]any{"url": "http://10.0.0.8/secret"}},
		{"file scheme", map[string]any{"url": "file:///etc/passwd"}},
		{"non-http", map[string]any{"url": "mqqapi://forward?url=https://example.com/"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewAuto(Options{}).(*autoPlugin)
			sender := &fakeSender{}
			inspector := &fakeInspector{}
			c := testContext(sender, base, inspector)
			c.Event.Message = []sdk.Segment{{Type: "json", Data: tc.data}}
			decision, err := p.acceptJSONCard(context.Background(), c)
			if err != nil || decision != sdk.AcceptNextPlugin {
				t.Fatalf("decision=%v err=%v", decision, err)
			}
			if inspector.count() != 0 || sender.count() != 0 {
				t.Fatalf("unsafe card browser=%d replies=%d", inspector.count(), sender.count())
			}
		})
	}

	t.Run("blocked candidate falls through to safe candidate", func(t *testing.T) {
		p := NewAuto(Options{}).(*autoPlugin)
		sender := &fakeSender{}
		inspector := &fakeInspector{result: sdk.WebpageResult{
			URL: "https://example.com/ok", FinalURL: "https://example.com/ok",
			StatusCode: http.StatusOK, ContentType: "text/html", Screenshot: testJPEG(t),
		}}
		c := testContext(sender, configMap{
			"enabled": true, "master_only": false, "cooldown_seconds": 0, "dedup_seconds": 0,
			"mode": "screenshot", "screenshot_format": "jpeg", "screenshot_quality": 85,
			"blocked_domains": []any{"blocked.example"},
		}, inspector)
		c.Event.Message = []sdk.Segment{{Type: "json", Data: map[string]any{
			"qqdocurl": "https://blocked.example/secret",
			"url":      "https://example.com/ok",
		}}}
		decision, err := p.acceptJSONCard(context.Background(), c)
		if err != nil || decision != sdk.AcceptReturn || inspector.count() != 1 {
			t.Fatalf("decision=%v err=%v browser=%d", decision, err, inspector.count())
		}
		if request := inspector.requests[0]; request.URL != "https://example.com/ok" {
			t.Fatalf("requested %q, want safe candidate", request.URL)
		}
	})

	t.Run("status error and non-HTML stay silent", func(t *testing.T) {
		for _, result := range []sdk.WebpageResult{
			{URL: "https://example.com/missing", FinalURL: "https://example.com/missing",
				StatusCode: http.StatusNotFound, ContentType: "text/html"},
			{URL: "https://example.com/file.pdf", FinalURL: "https://example.com/file.pdf",
				StatusCode: http.StatusOK, ContentType: "application/pdf"},
		} {
			p := NewAuto(Options{}).(*autoPlugin)
			sender := &fakeSender{}
			inspector := &fakeInspector{result: result}
			c := testContext(sender, base, inspector)
			c.Event.Message = []sdk.Segment{{Type: "json", Data: map[string]any{"url": result.URL}}}
			decision, err := p.acceptJSONCard(context.Background(), c)
			if err != nil || decision != sdk.AcceptNextPlugin || sender.count() != 0 {
				t.Fatalf("result=%v decision=%v err=%v replies=%d", result, decision, err, sender.count())
			}
			if inspector.count() != 1 {
				t.Fatalf("browser calls = %d, want one attempted fetch", inspector.count())
			}
		}
	})

	t.Run("arbitration yields before browser", func(t *testing.T) {
		p := NewAuto(Options{}).(*autoPlugin)
		sender := &fakeSender{}
		inspector := &fakeInspector{}
		c := testContext(sender, base, inspector)
		c.Event.Message = []sdk.Segment{
			sdk.Text("#网页截图 https://example.com/"),
			{Type: "json", Data: map[string]any{"url": "https://example.com/"}},
		}
		c.Commands = &fakeArbiter{higher: true}
		decision, err := p.acceptJSONCard(context.Background(), c)
		if err != nil || decision != sdk.AcceptNextPlugin || inspector.count() != 0 {
			t.Fatalf("decision=%v err=%v browser=%d", decision, err, inspector.count())
		}
		c.Event.Message = c.Event.Message[1:]
		decision, err = p.acceptJSONCard(context.Background(), c)
		if err != nil || decision != sdk.AcceptNextPlugin || inspector.count() != 0 {
			t.Fatalf("claimed candidate decision=%v err=%v browser=%d", decision, err, inspector.count())
		}
	})
}

func TestAutoAcceptJSONCardDedup(t *testing.T) {
	p := NewAuto(Options{}).(*autoPlugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{result: sdk.WebpageResult{
		URL: "https://example.com/", FinalURL: "https://example.com/",
		StatusCode: http.StatusOK, ContentType: "text/html", Screenshot: testJPEG(t),
	}}
	c := testContext(sender, configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0, "dedup_seconds": 60,
		"mode": "screenshot", "screenshot_format": "jpeg", "screenshot_quality": 85,
	}, inspector)
	c.Event.Message = []sdk.Segment{{Type: "json", Data: map[string]any{"url": "https://example.com/"}}}
	decision, err := p.acceptJSONCard(context.Background(), c)
	if err != nil || decision != sdk.AcceptReturn || inspector.count() != 1 {
		t.Fatalf("first decision=%v err=%v browser=%d", decision, err, inspector.count())
	}
	c.Event.UserID = 20003
	decision, err = p.acceptJSONCard(context.Background(), c)
	if err != nil || decision != sdk.AcceptNextPlugin || inspector.count() != 1 || sender.count() != 1 {
		t.Fatalf("dedup decision=%v err=%v browser=%d replies=%d", decision, err, inspector.count(), sender.count())
	}
}

type fakeArbiter struct {
	higher bool
}

func (f *fakeArbiter) ClaimsText(string) bool           { return f.higher }
func (f *fakeArbiter) ClaimsLiteral(string) bool        { return f.higher }
func (f *fakeArbiter) ClaimsHigherPriority(string) bool { return f.higher }

var _ sdk.CommandArbiter = (*fakeArbiter)(nil)

func TestAutoErrorText(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{&webpageStatusError{statusCode: 503}, fmt.Sprintf("网页返回 HTTP 503 %s，未自动解析。", http.StatusText(503))},
		{fmt.Errorf("wrap: %w", errTargetNotHTML), msgAutoNotHTML},
		{fmt.Errorf("wrap: %w", sdk.ErrWebpageDisabled), ""},
		{fmt.Errorf("wrap: %w", sdk.ErrWebpageUnavailable), ""},
		{fmt.Errorf("wrap: %w", errScreenshotBroken), ""},
		{fmt.Errorf("wrap: %w", errScreenshotBlank), ""},
		{fmt.Errorf("wrap: %w", errTargetTooLarge), ""},
		{fmt.Errorf("wrap: %w", errTargetDomainBlocked), msgDomainBlocked},
		{errors.New("plain"), msgAutoGenericError},
	}
	for _, tc := range cases {
		if got := autoErrorText(tc.err); got != tc.want {
			t.Fatalf("autoErrorText(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}
