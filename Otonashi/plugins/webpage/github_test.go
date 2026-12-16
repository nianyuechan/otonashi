package webpage

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestGitHubDefaultsAndDescriptor(t *testing.T) {
	config := loadGitHubSettings(configMap{})
	if config.Enabled || !config.MasterOnly || config.ReplyErrors || config.IncludeURL {
		t.Fatalf("unsafe GitHub defaults: %+v", config)
	}
	if config.Cooldown != 15*time.Second || config.Dedup != 60*time.Second || config.MaxTextRunes != 260 {
		t.Fatalf("GitHub defaults = %+v, want cooldown=15s dedup=60s max=260", config)
	}

	config = loadGitHubSettings(configMap{
		"max_text_runes": 0, "dedup_seconds": 0, "reply_errors": true, "include_url": true,
	})
	if config.MaxTextRunes != 0 || config.Dedup != 0 || !config.ReplyErrors || !config.IncludeURL {
		t.Fatalf("explicit GitHub settings = %+v", config)
	}

	plugin := NewGitHub(Options{}).(*githubPlugin)
	descriptor := plugin.Descriptor()
	if descriptor.ID != GitHubPluginID || descriptor.Priority != GitHubPriority || descriptor.Version != Version {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	if len(descriptor.Capabilities) != 1 || descriptor.Capabilities[0] != sdk.CapabilityMessages {
		t.Fatalf("GitHub capabilities = %v, want messages only", descriptor.Capabilities)
	}
}

func TestParseGitHubTarget(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		segments []sdk.Segment
		want     bool
		owner    string
		repo     string
		kind     string
		number   string
		pageURL  string
		fallback string
	}{
		{
			name: "https repo", text: "https://github.com/ccch1mneyyy/dsh-go",
			want: true, owner: "ccch1mneyyy", repo: "dsh-go", kind: "repo",
			pageURL:  "https://github.com/ccch1mneyyy/dsh-go",
			fallback: "https://opengraph.githubassets.com/otonashi/ccch1mneyyy/dsh-go",
		},
		{
			name: "issue", text: "https://github.com/owner/repo/issues/12",
			want: true, owner: "owner", repo: "repo", kind: "issue", number: "12",
			pageURL:  "https://github.com/owner/repo/issues/12",
			fallback: "https://opengraph.githubassets.com/otonashi/owner/repo/issues/12",
		},
		{
			name: "pull", text: "github.com/owner/repo/pull/34",
			want: true, owner: "owner", repo: "repo", kind: "pull", number: "34",
			pageURL:  "https://github.com/owner/repo/pull/34",
			fallback: "https://opengraph.githubassets.com/otonashi/owner/repo/pull/34",
		},
		{
			name: "dot git", text: "（https://github.com/owner/repo.git）",
			want: true, owner: "owner", repo: "repo", kind: "repo",
			pageURL:  "https://github.com/owner/repo",
			fallback: "https://opengraph.githubassets.com/otonashi/owner/repo",
		},
		{
			name: "tree preserves page path", text: "https://github.com/owner/repo/tree/main",
			want: true, owner: "owner", repo: "repo", kind: "repo",
			pageURL:  "https://github.com/owner/repo/tree/main",
			fallback: "https://opengraph.githubassets.com/otonashi/owner/repo",
		},
		{
			name: "www normalized", text: "https://www.github.com/owner/repo",
			want: true, owner: "owner", repo: "repo", kind: "repo",
			pageURL:  "https://github.com/owner/repo",
			fallback: "https://opengraph.githubassets.com/otonashi/owner/repo",
		},
		{name: "topics reserved", text: "https://github.com/topics/go", want: false},
		{name: "features reserved", text: "https://github.com/features/copilot", want: false},
		{name: "evil prefix", text: "https://evilgithub.com/a/b", want: false},
		{name: "gist host", text: "https://gist.github.com/a/b", want: false},
		{name: "not a repository", text: "https://github.com/owner", want: false},
		{name: "invalid repo", text: "https://github.com/owner/..", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event := &sdk.Event{Message: []sdk.Segment{sdk.Text(tc.text)}}
			if tc.segments != nil {
				event.Message = tc.segments
			}
			target, ok := parseGitHubTarget(event)
			if ok != tc.want {
				t.Fatalf("parseGitHubTarget(%q) ok = %v, want %v", tc.text, ok, tc.want)
			}
			if !ok {
				return
			}
			if target.Owner != tc.owner || target.Repo != tc.repo || target.Kind != tc.kind || target.Number != tc.number {
				t.Fatalf("target = %+v, want owner=%s repo=%s kind=%s number=%s", target, tc.owner, tc.repo, tc.kind, tc.number)
			}
			if target.PageURL.String() != tc.pageURL || target.FallbackImage.String() != tc.fallback {
				t.Fatalf("target URLs = %s / %s, want %s / %s", target.PageURL, target.FallbackImage, tc.pageURL, tc.fallback)
			}
		})
	}

	imageOnly := &sdk.Event{Message: []sdk.Segment{{Type: "image", Data: map[string]any{"file": "base64://AAAA"}}}}
	if _, ok := parseGitHubTarget(imageOnly); ok {
		t.Fatal("image-only segment was parsed as a GitHub target")
	}
	jsonOnly := &sdk.Event{Message: []sdk.Segment{{Type: "json", Data: map[string]any{"json": `{"url":"https://github.com/owner/repo"}`}}}}
	if _, ok := parseGitHubTarget(jsonOnly); ok {
		t.Fatal("json-only segment was parsed as a GitHub target")
	}
}

func TestGitHubRulePattern(t *testing.T) {
	pattern := regexpForTest(t, githubRulePattern)
	for _, text := range []string{
		"github.com/owner/repo",
		"请看（https://github.com/owner/repo）。",
		"https://www.github.com/owner/repo",
	} {
		if !pattern.MatchString(text) {
			t.Fatalf("rule pattern does not match %q", text)
		}
	}
	for _, text := range []string{
		"evilgithub.com/owner/repo",
		"https://gist.github.com/owner/repo",
	} {
		if pattern.MatchString(text) {
			t.Fatalf("rule pattern matched non-GitHub %q", text)
		}
	}
}

func TestGitHubAcceptJSONCard(t *testing.T) {
	var requested []string
	plugin := NewGitHub(Options{HTTPClient: githubTestClient(func(r *http.Request) (*http.Response, error) {
		requested = append(requested, r.URL.String())
		switch r.URL.Host {
		case "github.com":
			if r.URL.Path == "/card.png" {
				return githubResponse(http.StatusOK, "image/png", testPNG(t))
			}
			return githubResponse(http.StatusOK, "text/html; charset=utf-8",
				[]byte(githubHTML("QQ 卡片仓库简介", "https://github.com/card.png",
					"这是来自 QQ JSON 分享卡片的仓库正文，内容足够长以进入主内容区域。第二段继续补充说明，确保摘要可用。")))
		default:
			return githubResponse(http.StatusBadGateway, "text/plain", []byte("unexpected host"))
		}
	})}).(*githubPlugin)
	sender := &fakeSender{}
	c := testContext(sender, configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0,
		"dedup_seconds": 60, "max_text_runes": 260,
	}, nil)
	payload := `{"app":"com.tencent.structmsg","meta":{"detail_1":{` +
		`"qqdocurl":"https:\/\/github.com\/owner\/repo",` +
		`"url":"https:\/\/github.com\/decoy\/repo"}}}`
	c.Event.Message = []sdk.Segment{{Type: "json", Data: map[string]any{"data": strconv.Quote(payload)}}}
	decision, err := plugin.acceptJSONCard(context.Background(), c)
	if err != nil || decision != sdk.AcceptReturn {
		t.Fatalf("decision=%v err=%v", decision, err)
	}
	if sender.count() != 1 {
		t.Fatalf("replies = %d, want one image-only reply", sender.count())
	}
	outgoing := sender.lastOutgoing()
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" || sender.lastText() != "" {
		t.Fatalf("outgoing = %+v, text = %q", outgoing, sender.lastText())
	}
	if len(requested) != 2 || !strings.Contains(requested[0], "github.com/owner/repo") {
		t.Fatalf("requested URLs = %v, want qqdocurl ahead of url", requested)
	}
}

func TestGitHubAcceptJSONCardYieldsAndFilters(t *testing.T) {
	plugin := NewGitHub(Options{}).(*githubPlugin)
	config := configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0,
		"dedup_seconds": 0,
	}
	nonGitHub := []sdk.Segment{{Type: "json", Data: map[string]any{
		"url": "https://example.com/ordinary",
	}}}
	sender := &fakeSender{}
	c := testContext(sender, config, nil)
	c.Event.Message = nonGitHub
	if decision, err := plugin.acceptJSONCard(context.Background(), c); err != nil || decision != sdk.AcceptNextPlugin {
		t.Fatalf("non-GitHub decision=%v err=%v", decision, err)
	}
	if sender.count() != 0 {
		t.Fatalf("non-GitHub card replied %d times", sender.count())
	}

	githubCard := []sdk.Segment{{Type: "json", Data: map[string]any{
		"url": "https://github.com/owner/repo",
	}}}
	c.Event.Message = append([]sdk.Segment{sdk.Text("#解析网页 https://example.com/")}, githubCard...)
	c.Commands = &fakeArbiter{higher: true}
	if decision, err := plugin.acceptJSONCard(context.Background(), c); err != nil || decision != sdk.AcceptNextPlugin {
		t.Fatalf("explicit command decision=%v err=%v", decision, err)
	}
	if sender.count() != 0 {
		t.Fatalf("explicit command card replied %d times", sender.count())
	}

	c.Event.Message = githubCard
	if decision, err := plugin.acceptJSONCard(context.Background(), c); err != nil || decision != sdk.AcceptNextPlugin {
		t.Fatalf("claimed URL decision=%v err=%v", decision, err)
	}
	if sender.count() != 0 {
		t.Fatalf("claimed URL card replied %d times", sender.count())
	}
}

func TestGitHubAcceptJSONCardCooldownAndDedup(t *testing.T) {
	var requests atomic.Int32
	plugin := NewGitHub(Options{HTTPClient: githubTestClient(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		if r.URL.Host == "github.com" && r.URL.Path == "/card.png" {
			return githubResponse(http.StatusOK, "image/png", testPNG(t))
		}
		return githubResponse(http.StatusOK, "text/html; charset=utf-8",
			[]byte(githubHTML("缓存仓库", "https://github.com/card.png",
				"缓存正文足够长以进入主内容区域。继续补充说明，确保卡片摘要可用。")))
	})}).(*githubPlugin)
	sender := &fakeSender{}
	c := testContext(sender, configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 10,
		"dedup_seconds": 60, "max_text_runes": 260,
	}, nil)
	c.Event.Message = []sdk.Segment{{Type: "json", Data: map[string]any{
		"qqdocurl": "https://github.com/owner/repo",
	}}}
	decision, err := plugin.acceptJSONCard(context.Background(), c)
	if err != nil || decision != sdk.AcceptReturn || sender.count() != 1 {
		t.Fatalf("first decision=%v err=%v replies=%d", decision, err, sender.count())
	}
	before := requests.Load()
	decision, err = plugin.acceptJSONCard(context.Background(), c)
	if err != nil || decision != sdk.AcceptNextPlugin || sender.count() != 1 {
		t.Fatalf("second decision=%v err=%v replies=%d", decision, err, sender.count())
	}
	if after := requests.Load(); after != before {
		t.Fatalf("cooldown/dedup still issued %d extra requests", after-before)
	}
}

func TestGitHubPreviewThroughProxy(t *testing.T) {
	proxy := newFakeHTTPProxy(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Host == "github.com" && r.URL.Path == "/owner/repo":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(githubHTML("GitHub 仓库简介", "http://github.com/card.png", "这是 README 的第一段核心说明，内容足够长以便提取器选择主内容区域。第二段继续介绍安装和运行步骤，避免顶栏菜单进入摘要。")))
		case r.URL.Host == "github.com" && r.URL.Path == "/card.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(testPNG(t))
		default:
			http.NotFound(w, r)
		}
	})
	config := configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0,
		"dedup_seconds": 60, "proxy_url": proxy.URL(t).String(),
		"max_text_runes": 260,
	}
	plugin := NewGitHub(Options{}).(*githubPlugin)
	sender := &fakeSender{}
	c := testContext(sender, config, nil)
	c.Event.Message = []sdk.Segment{sdk.Text("看看 http://github.com/owner/repo")}
	result, err := plugin.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result=%v err=%v", result, err)
	}
	if sender.count() != 1 {
		t.Fatalf("replies = %d, want one image-only message", sender.count())
	}
	outgoing := sender.lastOutgoing()
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" {
		t.Fatalf("outgoing = %+v, want exactly one image segment", outgoing)
	}
	if text := sender.lastText(); text != "" {
		t.Fatalf("image success leaked text: %q", text)
	}
	proxy.assertCount(t, 2)
}

func TestGitHubFallbackImageAndIssueURL(t *testing.T) {
	var requested []string
	plugin := NewGitHub(Options{HTTPClient: githubTestClient(func(r *http.Request) (*http.Response, error) {
		requested = append(requested, r.URL.String())
		switch r.URL.Host {
		case "github.com":
			return githubResponse(http.StatusOK, "text/html; charset=utf-8",
				[]byte(githubHTML("Issue 简介", "", "Issue 正文第一段说明足够长以进入主内容区域。第二段继续解释复现步骤与期望行为，确保摘要来自正文。")))
		case "opengraph.githubassets.com":
			if r.URL.Path != "/otonashi/owner/repo/issues/12" {
				return githubResponse(http.StatusNotFound, "text/plain", []byte("not found"))
			}
			return githubResponse(http.StatusOK, "image/png", testPNG(t))
		default:
			return githubResponse(http.StatusBadGateway, "text/plain", []byte("unexpected host"))
		}
	})}).(*githubPlugin)
	sender := &fakeSender{}
	config := configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0,
		"dedup_seconds": 60, "max_text_runes": 260, "include_url": true,
	}
	c := testContext(sender, config, nil)
	c.Event.Message = []sdk.Segment{sdk.Text("https://github.com/owner/repo/issues/12")}
	result, err := plugin.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result=%v err=%v", result, err)
	}
	if sender.count() != 1 {
		t.Fatalf("replies = %d", sender.count())
	}
	outgoing := sender.lastOutgoing()
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" {
		t.Fatalf("outgoing = %+v, want exactly one fallback image segment", outgoing)
	}
	if text := sender.lastText(); text != "" {
		t.Fatalf("fallback image success leaked text: %q", text)
	}
	if len(requested) != 2 || !strings.Contains(requested[0], "github.com/owner/repo/issues/12") ||
		!strings.Contains(requested[1], "opengraph.githubassets.com/otonashi/owner/repo/issues/12") {
		t.Fatalf("requested URLs = %v", requested)
	}
}

func TestGitHubRejectsUntrustedOGImage(t *testing.T) {
	for _, imageURL := range []string{"http://127.0.0.1/secret.png", "https://evil.example/track.png"} {
		t.Run(imageURL, func(t *testing.T) {
			var mu sync.Mutex
			var requested []string
			plugin := NewGitHub(Options{HTTPClient: githubTestClient(func(r *http.Request) (*http.Response, error) {
				mu.Lock()
				requested = append(requested, r.URL.String())
				mu.Unlock()
				switch r.URL.Host {
				case "github.com":
					return githubResponse(http.StatusOK, "text/html; charset=utf-8",
						[]byte(githubHTML("安全简介", imageURL, "安全正文内容足够长以进入主内容区域。这里继续补充说明，确保摘要不会被恶意图片地址污染。")))
				case "opengraph.githubassets.com":
					return githubResponse(http.StatusOK, "image/png", testPNG(t))
				default:
					return githubResponse(http.StatusBadGateway, "text/plain", []byte("third-party image fetched"))
				}
			})}).(*githubPlugin)
			sender := &fakeSender{}
			config := configMap{
				"enabled": true, "master_only": false, "cooldown_seconds": 0,
				"dedup_seconds": 0, "max_text_runes": 0,
			}
			c := testContext(sender, config, nil)
			c.Event.Message = []sdk.Segment{sdk.Text("https://github.com/owner/repo")}
			if result, err := plugin.handleMessage(context.Background(), c); err != nil || result != sdk.Stop {
				t.Fatalf("result=%v err=%v", result, err)
			}
			if sender.count() != 1 {
				t.Fatalf("replies = %d, want one safe fallback image", sender.count())
			}
			outgoing := sender.lastOutgoing()
			if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" {
				t.Fatalf("reply = %+v, want exactly one image segment", outgoing)
			}
			if text := sender.lastText(); text != "" {
				t.Fatalf("safe fallback image leaked text: %q", text)
			}
			mu.Lock()
			defer mu.Unlock()
			for _, raw := range requested {
				if strings.Contains(raw, "127.0.0.1") || strings.Contains(raw, "evil.example") {
					t.Fatalf("untrusted og:image was fetched: %v", requested)
				}
			}
			if len(requested) != 2 {
				t.Fatalf("requested URLs = %v, want page + fallback image", requested)
			}
		})
	}
}

func TestGitHubImageFailureFallsBackToText(t *testing.T) {
	cases := []struct {
		name        string
		path        string
		message     string
		includeURL  bool
		description string
		body        string
		wants       []string
		unwanted    []string
	}{
		{
			name: "repository default", path: "/owner/repo", message: "https://github.com/owner/repo",
			description: "降级简介", body: "降级正文足够长以进入主内容区域。继续补充说明，确保文字摘要可用。",
			wants:    []string{"GitHub：owner/repo", "简介：降级简介", "摘要：", "降级正文"},
			unwanted: []string{"Skip to content", "Navigation Menu", "https://"},
		},
		{
			name: "issue includes URL", path: "/owner/repo/issues/12", message: "https://github.com/owner/repo/issues/12",
			includeURL: true, description: "Issue 降级简介", body: "Issue 降级正文足够长以进入主内容区域。继续补充复现步骤，确保文字摘要可用。",
			wants:    []string{"GitHub：owner/repo #12", "链接：https://github.com/owner/repo/issues/12"},
			unwanted: []string{"Skip to content", "Navigation Menu"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plugin := NewGitHub(Options{HTTPClient: githubTestClient(func(r *http.Request) (*http.Response, error) {
				switch {
				case r.URL.Host == "github.com" && r.URL.Path == tc.path:
					return githubResponse(http.StatusOK, "text/html; charset=utf-8",
						[]byte(githubHTML(tc.description, "https://github.com/card.png", tc.body)))
				case r.URL.Host == "github.com" && r.URL.Path == "/card.png":
					return githubResponse(http.StatusBadGateway, "text/plain", []byte("broken"))
				default:
					return githubResponse(http.StatusNotFound, "text/plain", []byte("not found"))
				}
			})}).(*githubPlugin)
			sender := &fakeSender{}
			config := configMap{
				"enabled": true, "master_only": false, "cooldown_seconds": 0,
				"dedup_seconds": 0, "max_text_runes": 260, "include_url": tc.includeURL,
			}
			c := testContext(sender, config, nil)
			c.Event.Message = []sdk.Segment{sdk.Text(tc.message)}
			result, err := plugin.handleMessage(context.Background(), c)
			if err != nil || result != sdk.Stop {
				t.Fatalf("result=%v err=%v", result, err)
			}
			if sender.count() != 1 || len(sender.lastOutgoing().Message) != 1 {
				t.Fatalf("reply = %+v, want one text-only fallback", sender.lastOutgoing())
			}
			if segment := sender.lastOutgoing().Message[0]; segment.Type != "text" {
				t.Fatalf("fallback segment = %+v, want text", segment)
			}
			text := sender.lastText()
			for _, want := range tc.wants {
				if !strings.Contains(text, want) {
					t.Fatalf("text fallback missing %q: %s", want, text)
				}
			}
			for _, unwanted := range tc.unwanted {
				if strings.Contains(text, unwanted) {
					t.Fatalf("text fallback contains %q: %s", unwanted, text)
				}
			}
		})
	}
}

// TestGitHubCardBudgetExhaustionFallsBackToText proves the image phase is a
// bounded best effort: once the shared budget is gone the remaining candidates
// are skipped and the reply degrades to text instead of eating the handler
// timeout.
func TestGitHubCardBudgetExhaustionFallsBackToText(t *testing.T) {
	var imageRequests atomic.Int32
	var fallbackRequests atomic.Int32
	plugin := NewGitHub(Options{HTTPClient: githubTestClient(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Host == "github.com" && r.URL.Path == "/owner/repo":
			return githubResponse(http.StatusOK, "text/html; charset=utf-8",
				[]byte(githubHTML("预算简介", "https://github.com/card.png", "预算正文足够长以进入主内容区域。继续补充说明，确保文字摘要可用。")))
		case r.URL.Host == "github.com" && r.URL.Path == "/card.png":
			imageRequests.Add(1)
			return githubResponse(http.StatusInternalServerError, "text/plain", []byte("boom"))
		case r.URL.Host == "opengraph.githubassets.com":
			fallbackRequests.Add(1)
			return githubResponse(http.StatusInternalServerError, "text/plain", []byte("boom"))
		default:
			return githubResponse(http.StatusNotFound, "text/plain", []byte("not found"))
		}
	})}).(*githubPlugin)
	plugin.imageBudget = 150 * time.Millisecond
	sender := &fakeSender{}
	c := testContext(sender, configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0,
		"dedup_seconds": 60, "max_text_runes": 260,
	}, nil)
	c.Event.Message = []sdk.Segment{sdk.Text("https://github.com/owner/repo")}
	started := time.Now()
	result, err := plugin.handleMessage(context.Background(), c)
	elapsed := time.Since(started)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result=%v err=%v", result, err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("image phase overran the budget: %v", elapsed)
	}
	outgoing := sender.lastOutgoing()
	if sender.count() != 1 || len(outgoing.Message) != 1 || outgoing.Message[0].Type != "text" {
		t.Fatalf("reply = %+v, want one text-only fallback", outgoing)
	}
	if text := sender.lastText(); !strings.Contains(text, "GitHub：owner/repo") {
		t.Fatalf("text fallback = %q", text)
	}
	if imageRequests.Load() == 0 {
		t.Fatal("the preferred image candidate was never attempted")
	}
	if fallbackRequests.Load() > 1 {
		t.Fatalf("repository card attempts = %d, want at most one inside the spent budget", fallbackRequests.Load())
	}
}

func TestGitHubCardRetriesTransientImageFailure(t *testing.T) {
	var imageRequests atomic.Int32
	var fallbackRequests atomic.Int32
	plugin := NewGitHub(Options{HTTPClient: githubTestClient(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Host == "github.com" && r.URL.Path == "/owner/repo":
			return githubResponse(http.StatusOK, "text/html; charset=utf-8",
				[]byte(githubHTML("重试简介", "https://github.com/card.png", "重试正文足够长以进入主内容区域。继续补充说明，确保摘要可用。")))
		case r.URL.Host == "github.com" && r.URL.Path == "/card.png":
			if imageRequests.Add(1) == 1 {
				return githubResponse(http.StatusTooManyRequests, "text/plain", []byte("rate limited"))
			}
			return githubResponse(http.StatusOK, "image/png", testPNG(t))
		case r.URL.Host == "opengraph.githubassets.com":
			fallbackRequests.Add(1)
			return githubResponse(http.StatusOK, "image/png", testPNG(t))
		default:
			return githubResponse(http.StatusNotFound, "text/plain", []byte("not found"))
		}
	})}).(*githubPlugin)
	sender := &fakeSender{}
	c := testContext(sender, configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0,
		"dedup_seconds": 60, "max_text_runes": 260,
	}, nil)
	c.Event.Message = []sdk.Segment{sdk.Text("https://github.com/owner/repo")}
	result, err := plugin.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result=%v err=%v", result, err)
	}
	outgoing := sender.lastOutgoing()
	if sender.count() != 1 || len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" {
		t.Fatalf("reply = %+v, want one retried image card", outgoing)
	}
	if text := sender.lastText(); text != "" {
		t.Fatalf("retried image success leaked text: %q", text)
	}
	if got := imageRequests.Load(); got != 2 {
		t.Fatalf("og:image requests = %d, want one retry", got)
	}
	if got := fallbackRequests.Load(); got != 0 {
		t.Fatalf("repository card requests = %d, want none after a successful retry", got)
	}
}

func TestGitHubCardFallsBackToRepositoryCardImage(t *testing.T) {
	plugin := NewGitHub(Options{HTTPClient: githubTestClient(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Host == "github.com" && r.URL.Path == "/owner/repo":
			return githubResponse(http.StatusOK, "text/html; charset=utf-8",
				[]byte(githubHTML("二次图片简介", "https://github.com/card.png", "二次图片正文足够长以进入主内容区域。继续补充说明，确保摘要可用。")))
		case r.URL.Host == "github.com" && r.URL.Path == "/card.png":
			return githubResponse(http.StatusNotFound, "text/plain", []byte("gone"))
		case r.URL.Host == "opengraph.githubassets.com" && r.URL.Path == "/otonashi/owner/repo":
			return githubResponse(http.StatusOK, "image/png", testPNG(t))
		default:
			return githubResponse(http.StatusNotFound, "text/plain", []byte("not found"))
		}
	})}).(*githubPlugin)
	sender := &fakeSender{}
	c := testContext(sender, configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0,
		"dedup_seconds": 60, "max_text_runes": 260,
	}, nil)
	c.Event.Message = []sdk.Segment{sdk.Text("https://github.com/owner/repo")}
	result, err := plugin.handleMessage(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result=%v err=%v", result, err)
	}
	outgoing := sender.lastOutgoing()
	if sender.count() != 1 || len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" {
		t.Fatalf("reply = %+v, want the repository card image", outgoing)
	}
	if text := sender.lastText(); text != "" {
		t.Fatalf("fallback card success leaked text: %q", text)
	}
}

func TestGitHub404DoesNotConsumeDedup(t *testing.T) {
	var pageStatus atomic.Int32
	pageStatus.Store(http.StatusNotFound)
	now := time.Date(2026, 11, 29, 1, 0, 0, 0, time.UTC)
	var requests atomic.Int32
	plugin := NewGitHub(Options{
		Now: func() time.Time { return now },
		HTTPClient: githubTestClient(func(r *http.Request) (*http.Response, error) {
			requests.Add(1)
			if r.URL.Host == "github.com" && r.URL.Path == "/owner/repo" {
				status := int(pageStatus.Load())
				if status == http.StatusOK {
					return githubResponse(status, "text/html; charset=utf-8",
						[]byte(githubHTML("恢复简介", "https://github.com/card.png", "恢复正文足够长以进入主内容区域。继续补充说明，确保摘要可用。")))
				}
				return githubResponse(status, "text/html", []byte("missing"))
			}
			if r.URL.Host == "github.com" && r.URL.Path == "/card.png" {
				return githubResponse(http.StatusOK, "image/png", testPNG(t))
			}
			return githubResponse(http.StatusNotFound, "text/plain", []byte("not found"))
		}),
	}).(*githubPlugin)
	sender := &fakeSender{}
	config := configMap{
		"enabled": true, "master_only": false, "cooldown_seconds": 0,
		"dedup_seconds": 60, "reply_errors": false, "max_text_runes": 100,
	}
	c := testContext(sender, config, nil)
	c.Event.Message = []sdk.Segment{sdk.Text("https://github.com/owner/repo")}
	if result, err := plugin.handleMessage(context.Background(), c); err != nil || result != sdk.Next {
		t.Fatalf("404 result=%v err=%v", result, err)
	}
	if sender.count() != 0 {
		t.Fatalf("404 sent %d replies, want quiet", sender.count())
	}
	pageStatus.Store(http.StatusOK)
	if result, err := plugin.handleMessage(context.Background(), c); err != nil || result != sdk.Stop {
		t.Fatalf("successful retry result=%v err=%v", result, err)
	}
	if sender.count() != 1 {
		t.Fatalf("retry replies = %d, want one", sender.count())
	}
	before := requests.Load()
	if result, err := plugin.handleMessage(context.Background(), c); err != nil || result != sdk.Next {
		t.Fatalf("dedup replay result=%v err=%v", result, err)
	}
	if requests.Load() != before || sender.count() != 1 {
		t.Fatalf("dedup replay made %d requests and %d replies", requests.Load()-before, sender.count())
	}
}

func TestGitHubBadConfigFailsClosed(t *testing.T) {
	var requests atomic.Int32
	cases := []struct {
		name      string
		config    configMap
		wantReply bool
	}{
		{name: "bad proxy", config: configMap{"enabled": true, "master_only": false, "proxy_url": "ftp://127.0.0.1:7897"}, wantReply: true},
		{name: "bad allowed domains", config: configMap{"enabled": true, "master_only": false, "allowed_domains": "github.com"}, wantReply: false},
		{name: "bad allowed item", config: configMap{"enabled": true, "master_only": false, "allowed_domains": []any{"github.com", 1}}, wantReply: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plugin := NewGitHub(Options{HTTPClient: githubTestClient(func(*http.Request) (*http.Response, error) {
				requests.Add(1)
				return githubResponse(http.StatusOK, "text/plain", []byte("should-not-be-called"))
			})}).(*githubPlugin)
			sender := &fakeSender{}
			c := testContext(sender, tc.config, nil)
			c.Event.Message = []sdk.Segment{sdk.Text("https://github.com/owner/repo")}
			result, err := plugin.handleMessage(context.Background(), c)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantReply {
				if result != sdk.Stop || sender.count() != 1 || !strings.Contains(sender.lastText(), "配置无效") {
					t.Fatalf("bad config reply = %+v, result=%v", sender.outgoing, result)
				}
			} else if result != sdk.Next || sender.count() != 0 {
				t.Fatalf("bad config was not quiet/fail-closed: result=%v replies=%d", result, sender.count())
			}
			if requests.Load() != 0 {
				t.Fatalf("bad config reached network %d times", requests.Load())
			}
		})
	}
}

func githubHTML(description, imageURL, body string) string {
	var builder strings.Builder
	builder.WriteString(`<!doctype html><html><head><title>GitHub - owner/repo</title>`)
	builder.WriteString(`<meta property="og:description" content="`)
	builder.WriteString(description)
	builder.WriteString(`">`)
	if imageURL != "" {
		builder.WriteString(`<meta property="og:image" content="`)
		builder.WriteString(imageURL)
		builder.WriteString(`">`)
	}
	builder.WriteString(`</head><body><div class="sr-only">Skip to content</div>`)
	builder.WriteString(`<header><nav>Navigation Menu</nav><a>Sign in</a></header><main><article class="markdown-body"><h1>repo</h1><p>`)
	builder.WriteString(body)
	builder.WriteString(`</p></article></main><footer>GitHub footer links</footer></body></html>`)
	return builder.String()
}

type githubTransportFunc func(*http.Request) (*http.Response, error)

func (f githubTransportFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func githubTestClient(fn githubTransportFunc) *http.Client {
	return &http.Client{Transport: fn}
}

func githubResponse(status int, contentType string, body []byte) (*http.Response, error) {
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:     http.Header{"Content-Type": []string{contentType}},
		Body:       io.NopCloser(strings.NewReader(string(body))),
	}, nil
}

func regexpForTest(t *testing.T, pattern string) *regexp.Regexp {
	t.Helper()
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		t.Fatal(err)
	}
	return compiled
}
