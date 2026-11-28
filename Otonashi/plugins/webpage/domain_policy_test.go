package webpage

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestFetchPageRejectsDomainRedirectBeforeDialing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://blocked.example.com/landing", http.StatusFound)
	}))
	defer server.Close()
	policy := newTargetPolicy(true, []int{serverPort(t, server.URL)}).withDomains(
		[]string{"127.0.0.1"}, []string{"blocked.example.com"},
	)
	_, err := fetchPage(context.Background(), newSafeHTTPClient(policy), policy, server.URL, staticBodyLimit, true)
	if !errors.Is(err, errTargetDomainBlocked) {
		t.Fatalf("domain redirect = %v, want domain blocked", err)
	}
}

func TestBrowserResultDomainRecheck(t *testing.T) {
	policy := newTargetPolicy(false, []int{80, 443}).withDomains(
		[]string{"example.com"}, []string{"ads.example.com"},
	)
	if err := policy.validateResultDomains("https://example.com/final", []string{"https://example.com/start"}); err != nil {
		t.Fatalf("allowed result rejected: %v", err)
	}
	for _, result := range []struct {
		final     string
		redirects []string
	}{
		{final: "https://evil.test/", redirects: []string{"https://example.com/"}},
		{final: "https://example.com/", redirects: []string{"https://example.com", "https://ads.example.com/"}},
	} {
		if err := policy.validateResultDomains(result.final, result.redirects); !errors.Is(err, errTargetDomainBlocked) {
			t.Fatalf("result domains = %q %v, error = %v", result.final, result.redirects, err)
		}
	}
}

func TestBrowserParseRejectsOutOfPolicyFinalURL(t *testing.T) {
	p := New(Options{}).(*plugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{result: sdk.WebpageResult{
		URL: "https://example.com/", FinalURL: "https://evil.test/", Title: "bad", Text: "bad", StatusCode: 200,
	}}
	cfg := loadSettings(configMap{"allowed_domains": []any{"example.com"}})
	c := testContext(sender, configMap{"enabled": true, "master_only": false}, inspector)
	result, err := p.browserParse(context.Background(), c, cfg, "https://example.com/")
	if err != nil || result != sdk.Stop || sender.count() != 1 {
		t.Fatalf("result=%v err=%v replies=%d", result, err, sender.count())
	}
	if !strings.Contains(sender.lastText(), msgDomainBlocked) {
		t.Fatalf("reply = %q, want domain-blocked text", sender.lastText())
	}
}

func TestTargetPolicyEnforcesExactDomainAndSubdomainOnly(t *testing.T) {
	policy := newTargetPolicy(false, []int{80, 443}).withDomains(
		[]string{"example.com"}, []string{"ads.example.com"},
	)
	cases := []struct {
		raw  string
		kind error
	}{
		{raw: "https://example.com/", kind: nil},
		{raw: "https://news.example.com/", kind: nil},
		{raw: "https://notexample.com/", kind: errTargetDomainBlocked},
		{raw: "https://example.com.evil.test/", kind: errTargetDomainBlocked},
		{raw: "https://ads.example.com/", kind: errTargetDomainBlocked},
	}
	for _, tc := range cases {
		_, err := policy.validate(tc.raw)
		if tc.kind == nil {
			if err != nil {
				t.Errorf("validate(%q) = %v", tc.raw, err)
			}
			continue
		}
		if !errors.Is(err, tc.kind) {
			t.Errorf("validate(%q) = %v, want %v", tc.raw, err, tc.kind)
		}
	}
}

func TestMatchDomainPolicy(t *testing.T) {
	cases := []struct {
		host   string
		domain string
		want   bool
	}{
		{host: "example.com", domain: "example.com", want: true},
		{host: "Example.COM.", domain: "example.com", want: true},
		{host: "news.example.com", domain: "example.com", want: true},
		{host: "notexample.com", domain: "example.com", want: false},
		{host: "example.com.evil.test", domain: "example.com", want: false},
	}
	for _, tc := range cases {
		if got := matchDomainPolicy(tc.host, tc.domain); got != tc.want {
			t.Errorf("matchDomainPolicy(%q, %q) = %v, want %v", tc.host, tc.domain, got, tc.want)
		}
	}
}

func TestLoadSettingsRejectsMalformedDomainConfig(t *testing.T) {
	cases := []struct {
		name string
		cfg  configMap
	}{
		{name: "allowed scalar", cfg: configMap{"allowed_domains": "example.com"}},
		{name: "blocked scalar", cfg: configMap{"blocked_domains": 42}},
		{name: "allowed null", cfg: configMap{"allowed_domains": nil}},
		{name: "allowed non-string item", cfg: configMap{"allowed_domains": []any{"example.com", 1}}},
		{name: "blocked wildcard", cfg: configMap{"blocked_domains": []any{"*.example.com"}}},
		{name: "allowed leading dot", cfg: configMap{"allowed_domains": []any{".example.com"}}},
		{name: "allowed empty item", cfg: configMap{"allowed_domains": []any{" "}}},
		{name: "allowed path", cfg: configMap{"allowed_domains": []any{"example.com/path"}}},
		{name: "bypass non-bool", cfg: configMap{"master_bypass_domains": "yes"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			settings := loadSettings(tc.cfg)
			if settings.DomainPolicyErr == nil {
				t.Fatalf("malformed config was silently accepted: %+v", settings)
			}
		})
	}
}

func TestLoadSettingsNormalizesDomainConfig(t *testing.T) {
	empty := loadSettings(configMap{"allowed_domains": []any{}, "blocked_domains": []any{}})
	if empty.DomainPolicyErr != nil || len(empty.AllowedDomains) != 0 || len(empty.BlockedDomains) != 0 {
		t.Fatalf("empty domain arrays = %+v", empty)
	}
	settings := loadSettings(configMap{
		"allowed_domains":       []any{" Example.COM. ", "example.com", "news.example.com"},
		"blocked_domains":       []any{"ADS.Example.COM."},
		"master_bypass_domains": false,
	})
	if settings.DomainPolicyErr != nil {
		t.Fatal(settings.DomainPolicyErr)
	}
	if len(settings.AllowedDomains) != 2 || settings.AllowedDomains[0] != "example.com" || settings.AllowedDomains[1] != "news.example.com" {
		t.Fatalf("allowed domains = %#v", settings.AllowedDomains)
	}
	if len(settings.BlockedDomains) != 1 || settings.BlockedDomains[0] != "ads.example.com" {
		t.Fatalf("blocked domains = %#v", settings.BlockedDomains)
	}
	if settings.MasterBypassDomains {
		t.Fatal("master bypass must honor the configured false value")
	}
}

func TestMalformedDomainConfigRejectsCommands(t *testing.T) {
	p := New(Options{}).(*plugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{result: sdk.WebpageResult{Text: "must not be called"}}
	c := testContext(sender, configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0,
		"allowed_domains": []any{"*.example.com"},
	}, inspector)
	c.Event.Message = []sdk.Segment{sdk.Text("#网页截图 https://example.com/")}
	result, err := p.handleScreenshot(context.Background(), c)
	if err != nil || result != sdk.Stop || sender.count() != 1 {
		t.Fatalf("result=%v err=%v replies=%d", result, err, sender.count())
	}
	if !strings.Contains(sender.lastText(), msgBadDomainCfg) {
		t.Fatalf("reply = %q, want %q", sender.lastText(), msgBadDomainCfg)
	}
	if len(inspector.requests) != 0 {
		t.Fatalf("malformed config reached renderer: %+v", inspector.requests)
	}
}

func TestBrowserParsePassesDomainPolicy(t *testing.T) {
	p := New(Options{}).(*plugin)
	sender := &fakeSender{}
	inspector := &fakeInspector{result: sdk.WebpageResult{URL: "https://example.com/", FinalURL: "https://example.com/", Title: "ok", Text: "正文", StatusCode: 200}}
	cfg := loadSettings(configMap{
		"allowed_domains": []any{"example.com"},
		"blocked_domains": []any{"ads.example.com"},
	})
	c := testContext(sender, configMap{"enabled": true, "master_only": false}, inspector)
	if _, err := p.browserParse(context.Background(), c, cfg, "https://example.com/"); err != nil {
		t.Fatal(err)
	}
	if len(inspector.requests) != 1 {
		t.Fatalf("requests = %d", len(inspector.requests))
	}
	request := inspector.requests[0]
	if len(request.Options.AllowedDomains) != 1 || request.Options.AllowedDomains[0] != "example.com" ||
		len(request.Options.BlockedDomains) != 1 || request.Options.BlockedDomains[0] != "ads.example.com" {
		t.Fatalf("domain policy not forwarded: %+v", request.Options)
	}
}

func TestMasterBypassClearsAllowlistButKeepsBlockedDomains(t *testing.T) {
	c := testContext(&fakeSender{}, configMap{}, nil)
	c.Permissions.IsMaster = true
	allowed, blocked := effectiveDomainPolicy(c, settings{
		AllowedDomains: []string{"example.com"},
		BlockedDomains: []string{"ads.example.com"}, MasterBypassDomains: true,
	})
	if len(allowed) != 0 {
		t.Fatalf("master allowlist = %#v, want empty", allowed)
	}
	if len(blocked) != 1 || blocked[0] != "ads.example.com" {
		t.Fatalf("master blocked = %#v", blocked)
	}

	allowed, _ = effectiveDomainPolicy(c, settings{
		AllowedDomains: []string{"example.com"}, MasterBypassDomains: false,
	})
	if len(allowed) != 1 || allowed[0] != "example.com" {
		t.Fatalf("non-bypass allowlist = %#v", allowed)
	}
}
