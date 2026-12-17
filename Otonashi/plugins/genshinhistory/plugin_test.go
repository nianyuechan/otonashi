package genshinhistory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestDescriptorConfigSchemaAndRegister(t *testing.T) {
	built := New(Options{})
	descriptor := built.Descriptor()
	if descriptor.ID != PluginID || descriptor.Priority != Priority || descriptor.Version != Version {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	if len(descriptor.Events) != 1 || descriptor.Events[0] != "message" {
		t.Fatalf("events = %v", descriptor.Events)
	}
	caps := map[sdk.Capability]bool{}
	for _, capability := range descriptor.Capabilities {
		caps[capability] = true
	}
	if len(descriptor.Capabilities) != 2 || !caps[sdk.CapabilityMessages] || !caps[sdk.CapabilityRender] {
		t.Fatalf("capabilities = %v, want messages+render", descriptor.Capabilities)
	}
	provider, ok := built.(sdk.ConfigSchemaProvider)
	if !ok {
		t.Fatal("plugin does not implement ConfigSchemaProvider")
	}
	schema := provider.ConfigSchema()
	if err := schema.Validate(); err != nil {
		t.Fatalf("schema invalid: %v", err)
	}
	wantFields := []struct {
		key   string
		kind  sdk.ConfigFieldKind
		def   any
		title string
	}{
		{"enabled", sdk.ConfigFieldBool, true, "启用"},
		{"use_picture", sdk.ConfigFieldBool, true, "图片卡片"},
		{"group_enabled", sdk.ConfigFieldBool, true, "群聊启用"},
		{"cooldown_seconds", sdk.ConfigFieldInt, 5, "冷却秒数"},
		{"cache_ttl_minutes", sdk.ConfigFieldInt, 30, "缓存时长（分钟）"},
	}
	if len(schema.Fields) != len(wantFields) {
		t.Fatalf("schema fields = %d, want %d", len(schema.Fields), len(wantFields))
	}
	for index, want := range wantFields {
		field := schema.Fields[index]
		if field.Key != want.key || field.Kind != want.kind || field.Default != want.def || field.Title != want.title || field.Description == "" {
			t.Fatalf("field[%d] = %+v, want %+v", index, field, want)
		}
	}

	router := newMultiRuleRouter()
	if err := built.Register(router); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if len(router.rules) != 1 {
		t.Fatalf("rules = %+v", router.rules)
	}
	rule := router.rules[0]
	if rule.ID != "genshinhistory.lookup" || rule.Event != "message" || rule.Pattern != lookupPattern ||
		rule.Permission != sdk.PermissionAll || rule.Description == "" {
		t.Fatalf("rule = %+v", rule)
	}

	defaults := configFor(nil)
	if !defaults.Enabled || !defaults.UsePicture || !defaults.GroupEnabled ||
		defaults.Cooldown != 5*time.Second || defaults.CacheTTL != 30*time.Minute {
		t.Fatalf("default config = %+v", defaults)
	}
	overridden := configFor(configWith(map[string]any{
		"enabled": false, "use_picture": false, "group_enabled": false,
		"cooldown_seconds": -5, "cache_ttl_minutes": 99999,
	}))
	if overridden.Enabled || overridden.UsePicture || overridden.GroupEnabled ||
		overridden.Cooldown != 0 || overridden.CacheTTL != maxCacheTTLMinutes*time.Minute {
		t.Fatalf("overridden config = %+v", overridden)
	}
}

func TestParseKeywordAndPattern(t *testing.T) {
	cases := []struct {
		text  string
		want  string
		match bool
	}{
		{"#原史 钟离", "钟离", true},
		{"原史 雾切之回光", "雾切之回光", true},
		{"#原史钟离", "钟离", true},
		{"  原史   钟离  ", "钟离", true},
		{"#原史", "", true},
		{"原史   ", "", true},
		{"原史", "", true},
		{"#原史\n钟离", "钟离", true},
		{"今天天气", "", false},
		{"#help", "", false},
		{"", "", false},
	}
	for _, test := range cases {
		got, matched := parseKeyword(test.text)
		if got != test.want || matched != test.match {
			t.Fatalf("parseKeyword(%q) = (%q, %v), want (%q, %v)", test.text, got, matched, test.want, test.match)
		}
	}
}

func TestURLBuildingAndEncoding(t *testing.T) {
	keyword := "钟离 武器&x+y"
	got := buildSearchURL("https://api-takumi.mihoyo.com/", keyword)
	want := "https://api-takumi.mihoyo.com/common/blackboard/ys_obc/v1/search/content?app_sn=ys_obc&keyword=" + urlQueryEscape(keyword) + "&page=1"
	if got != want {
		t.Fatalf("buildSearchURL = %q, want %q", got, want)
	}
	if !strings.Contains(got, "keyword=%E9%92%9F%E7%A6%BB+%E6%AD%A6%E5%99%A8%26x%2By") {
		t.Fatalf("encoded keyword missing in %q", got)
	}
	info := buildInfoURL("https://api-static.mihoyo.com/", "2410")
	wantInfo := "https://api-static.mihoyo.com/common/blackboard/ys_obc/v1/content/info?app_sn=ys_obc&content_id=2410"
	if info != wantInfo {
		t.Fatalf("buildInfoURL = %q, want %q", info, wantInfo)
	}
	if link := obcContentLink("2410"); link != "https://bbs.mihoyo.com/ys/obc/content/2410/detail?bbs_presentation_style=no_header" {
		t.Fatalf("obcContentLink = %q", link)
	}
	if obcContentLink("") != "" {
		t.Fatal("empty content id must yield empty link")
	}
}

func TestHandlerEmptyKeywordUsageAndGates(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.simpleConfig(nil)

	// Empty keyword replies usage hint without touching upstream.
	result, err := env.call(env.contextFor(3001, 7001, "#原史", cfg))
	if err != nil || result != sdk.Stop {
		t.Fatalf("empty keyword = %v, %v", result, err)
	}
	if text := env.sender.lastText(); !strings.Contains(text, "用法：#原史 关键词") {
		t.Fatalf("usage text = %q", text)
	}
	if search, info, icons := env.upstream.counts(); search+info+icons != 0 {
		t.Fatalf("usage hint performed upstream calls: %d/%d/%d", search, info, icons)
	}
	env.sender.reset()

	// Disabled plugin yields Next.
	result, err = env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(map[string]any{"enabled": false})))
	if err != nil || result != sdk.Next || len(env.sender.snapshot()) != 0 {
		t.Fatalf("disabled = %v, %v msgs=%d", result, err, len(env.sender.snapshot()))
	}

	// Group switch off in group yields Next, still answers in private.
	result, err = env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(map[string]any{"group_enabled": false})))
	if err != nil || result != sdk.Next || len(env.sender.snapshot()) != 0 {
		t.Fatalf("group disabled in group = %v, %v msgs=%d", result, err, len(env.sender.snapshot()))
	}
	result, err = env.call(env.contextFor(3001, 0, "#原史 钟离", env.simpleConfig(map[string]any{"group_enabled": false})))
	if err != nil || result != sdk.Stop || len(env.sender.snapshot()) != 1 {
		t.Fatalf("group disabled in private = %v, %v msgs=%d", result, err, len(env.sender.snapshot()))
	}
	env.sender.reset()

	// Self message is ignored.
	selfCtx := env.contextFor(9001, 7001, "#原史 钟离", cfg)
	result, err = env.call(selfCtx)
	if err != nil || result != sdk.Next || len(env.sender.snapshot()) != 0 {
		t.Fatalf("self message = %v, %v", result, err)
	}

	// Higher-priority command arbiter claim yields Next.
	claimed := env.contextFor(3001, 7001, "#原史 钟离", cfg)
	claimed.Commands = highArbiter{}
	result, err = env.call(claimed)
	if err != nil || result != sdk.Next || len(env.sender.snapshot()) != 0 {
		t.Fatalf("claimed command = %v, %v", result, err)
	}

	// Overlong keyword replies with guidance and no upstream call.
	result, err = env.call(env.contextFor(3001, 7001, "#原史 "+strings.Repeat("长", maxKeywordRunes+1), cfg))
	if err != nil || result != sdk.Stop {
		t.Fatalf("overlong = %v, %v", result, err)
	}
	if text := env.sender.lastText(); !strings.Contains(text, "关键词太长") {
		t.Fatalf("overlong text = %q", text)
	}

	// Nil event/sender yields Next instead of panicking.
	result, err = env.call(&sdk.Context{Config: cfg})
	if err != nil || result != sdk.Next {
		t.Fatalf("nil context = %v, %v", result, err)
	}

	// Reply failure is propagated.
	env.sender.fail = errors.New("send failed")
	result, err = env.call(env.contextFor(3001, 7001, "#原史 钟离", cfg))
	if err == nil || result != sdk.Stop {
		t.Fatalf("send failure = %v, %v", result, err)
	}
}

func TestSearchDetailPipelineAndIconCard(t *testing.T) {
	env := newTestEnv(t)
	iconBytes := iconPNG(t)
	contentHTML := `<div class="wiki-map-card"><p>地图噪音</p></div>` +
		`<script>var leaked="x"</script><style>.x{color:red}</style>` +
		`<h2>人物介绍</h2>` +
		`<p>钟离，往生堂的客卿，通晓<strong>提瓦特</strong>的诸多往事。</p>` +
		`<p>他见证了璃月的千年变迁 &amp; 契约，也守护着秩序。</p>` +
		`<h2>角色故事</h2><p>岩之神摩拉克斯以尘世闲游之姿行走璃月。</p>`
	env.upstream.setSearch(func(w http.ResponseWriter, r *http.Request) {
		// First item is a near match (must not win); the exact title wins.
		writeJSON(w, map[string]any{
			"retcode": 0, "message": "OK",
			"data": map[string]any{"list": []map[string]any{
				{"content_id": "999", "title": "钟离的传说", "template": "book"},
				{"content_id": "2410", "title": "钟离", "template": "character", "icon": env.upstream.server.URL + "/icon.png"},
			}},
		})
	})
	env.upstream.setInfo(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, defaultInfoBody("2410", "钟离", "character", env.upstream.server.URL+"/icon.png", contentHTML))
	})
	env.upstream.setIcon(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(iconBytes)
	})

	result, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(nil)))
	if err != nil || result != sdk.Stop {
		t.Fatalf("handler = %v, %v", result, err)
	}
	search, info, icons := env.upstream.counts()
	if search != 1 || info != 1 || icons != 1 {
		t.Fatalf("upstream counts = search %d info %d icons %d, want 1/1/1", search, info, icons)
	}
	env.upstream.mu.Lock()
	searchURI := env.upstream.search[0]
	infoURI := env.upstream.info[0]
	env.upstream.mu.Unlock()
	if !strings.Contains(searchURI, "app_sn=ys_obc") || !strings.Contains(searchURI, "keyword="+urlQueryEscape("钟离")) || !strings.Contains(searchURI, "page=1") {
		t.Fatalf("search URI = %q", searchURI)
	}
	if !strings.Contains(infoURI, "content_id=2410") || !strings.Contains(infoURI, "app_sn=ys_obc") {
		t.Fatalf("info URI = %q", infoURI)
	}

	requests := env.renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("render requests = %d", len(requests))
	}
	request := requests[0]
	if request.Options.Width != 760 || request.Options.DeviceScaleFactor != 2 ||
		request.Options.WaitUntil != sdk.WaitDocumentStable || request.Options.WaitSelector != "#ready" ||
		!request.Options.OmitBackground || request.Options.CaptureSelector != ".card" {
		t.Fatalf("render options = %+v", request.Options)
	}
	cached, ok := env.plugin.cache.Get(normalizeKeyword("钟离"))
	if !ok {
		t.Fatal("resolved entry was not cached")
	}
	if view := buildCardView(cached); request.Options.Height != view.Height {
		t.Fatalf("render height = %d, want %d", request.Options.Height, view.Height)
	}
	for _, want := range []string{
		"MIYOUSHE · OBC", "角色", "钟离", "原神 · 观测枢词条",
		"人物介绍", "钟离，往生堂的客卿，通晓提瓦特的诸多往事。",
		"他见证了璃月的千年变迁 &amp; 契约，也守护着秩序。",
		"角色故事", "岩之神摩拉克斯以尘世闲游之姿行走璃月。",
		"资料来源 · 米游社观测枢", "OBC · #2410", "OTONASHI · 音无", "GENSHIN · LORE",
		`class="icon-box"`, `src="data:image/jpeg;base64,`, `id="ready"`,
	} {
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("card HTML missing %q", want)
		}
	}
	for _, banned := range []string{`style="`, "<script", "http://", "https://", "url(file:", "wiki-map-card", "var leaked"} {
		if strings.Contains(request.HTML, banned) {
			t.Fatalf("card HTML contains banned %q", banned)
		}
	}
	if strings.Contains(request.HTML, "地图噪音") {
		t.Fatal("wiki-map-card block leaked into card HTML")
	}

	last := env.sender.last()
	if len(last.Message) != 1 || last.Message[0].Type != "image" {
		t.Fatalf("reply = %+v", last)
	}
	decoded, format, err := decodeInlineCard(last.Message[0])
	if err != nil || format != "png" || !bytes.Equal(decoded, testPNG(t)) {
		t.Fatalf("card payload format=%s err=%v", format, err)
	}
}

func TestNoIconAndIconFailureBranches(t *testing.T) {
	t.Run("no icon anywhere", func(t *testing.T) {
		env := newTestEnv(t)
		env.upstream.setSearch(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, defaultSearchBody("2410", "钟离", "character", ""))
		})
		env.upstream.setInfo(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, defaultInfoBody("2410", "钟离", "character", "", `<h2>人物介绍</h2><p>只有文字的词条。</p>`))
		})
		result, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(nil)))
		if err != nil || result != sdk.Stop {
			t.Fatalf("handler = %v, %v", result, err)
		}
		requests := env.renderer.snapshot()
		if len(requests) != 1 {
			t.Fatalf("render requests = %d", len(requests))
		}
		html := requests[0].HTML
		if strings.Contains(html, `class="icon-box"`) || strings.Contains(html, "data:image") {
			t.Fatalf("no-icon card contains icon markup")
		}
		if !strings.Contains(html, "MIYOUSHE · OBC") || !strings.Contains(html, "只有文字的词条。") {
			t.Fatal("no-icon card missing expected content")
		}
		if strings.Contains(html, `style="`) || strings.Contains(html, "<script") {
			t.Fatal("no-icon card contains inline style or script")
		}
	})

	t.Run("icon download failure is ignored", func(t *testing.T) {
		env := newTestEnv(t)
		env.upstream.setIcon(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "nope", http.StatusInternalServerError)
		})
		result, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(nil)))
		if err != nil || result != sdk.Stop {
			t.Fatalf("handler = %v, %v", result, err)
		}
		requests := env.renderer.snapshot()
		if len(requests) != 1 || strings.Contains(requests[0].HTML, `class="icon-box"`) {
			t.Fatalf("icon failure should degrade to no-icon card, requests=%d", len(requests))
		}
	})

	t.Run("icon host outside whitelist is rejected", func(t *testing.T) {
		env := newTestEnv(t)
		env.upstream.setSearch(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, defaultSearchBody("2410", "钟离", "character", "https://evil.example/icon.png"))
		})
		env.upstream.setInfo(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, defaultInfoBody("2410", "钟离", "character", "https://evil.example/icon.png", `<p>正文内容在这里。</p>`))
		})
		result, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(nil)))
		if err != nil || result != sdk.Stop {
			t.Fatalf("handler = %v, %v", result, err)
		}
		requests := env.renderer.snapshot()
		if len(requests) != 1 || strings.Contains(requests[0].HTML, `class="icon-box"`) {
			t.Fatal("non-whitelisted icon must be omitted")
		}
	})

	t.Run("icon fallback from html img", func(t *testing.T) {
		env := newTestEnv(t)
		env.upstream.setSearch(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, defaultSearchBody("2410", "钟离", "character", ""))
		})
		env.upstream.setInfo(func(w http.ResponseWriter, r *http.Request) {
			html := `<p>带内嵌图标的正文。</p><img src="` + env.upstream.server.URL + `/icon.png" alt="">`
			writeJSON(w, defaultInfoBody("2410", "钟离", "character", "", html))
		})
		result, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(nil)))
		if err != nil || result != sdk.Stop {
			t.Fatalf("handler = %v, %v", result, err)
		}
		if _, _, icons := env.upstream.counts(); icons != 1 {
			t.Fatalf("icon requests = %d, want 1", icons)
		}
		requests := env.renderer.snapshot()
		if len(requests) != 1 || !strings.Contains(requests[0].HTML, `class="icon-box"`) {
			t.Fatal("html img icon did not render")
		}
	})

	t.Run("oversized icon is ignored", func(t *testing.T) {
		env := newTestEnv(t)
		env.upstream.setIcon(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(bytes.Repeat([]byte{0x89}, maxIconBytes+16))
		})
		result, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(nil)))
		if err != nil || result != sdk.Stop {
			t.Fatalf("handler = %v, %v", result, err)
		}
		requests := env.renderer.snapshot()
		if len(requests) != 1 || strings.Contains(requests[0].HTML, `class="icon-box"`) {
			t.Fatal("oversized icon must be ignored without failing the card")
		}
	})
}

func TestTemplateEscapingAndXSS(t *testing.T) {
	env := newTestEnv(t)
	maliciousTitle := `<script>alert("title")</script>`
	maliciousHTML := `<h2>简介 &lt;img src=x onerror=alert(1)&gt;</h2>` +
		`<p>&lt;img src=x onerror=alert(1)&gt; 正文 &amp; 更多文本。</p>` +
		`<script>alert("body")</script>`
	env.upstream.setSearch(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, defaultSearchBody("2410", maliciousTitle, "character", ""))
	})
	env.upstream.setInfo(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, defaultInfoBody("2410", maliciousTitle, "character", "", maliciousHTML))
	})
	result, err := env.call(env.contextFor(3001, 7001, "#原史 "+maliciousTitle, env.simpleConfig(nil)))
	if err != nil || result != sdk.Stop {
		t.Fatalf("handler = %v, %v", result, err)
	}
	requests := env.renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("render requests = %d", len(requests))
	}
	html := requests[0].HTML
	for _, banned := range []string{"<script>alert", `<img src=x`, "onerror=alert(1)>"} {
		if strings.Contains(html, banned) {
			t.Fatalf("rendered card contains unescaped payload %q", banned)
		}
	}
	for _, want := range []string{"&lt;script&gt;alert(&#34;title&#34;)&lt;/script&gt;", "&lt;img src=x onerror=alert(1)&gt;", "正文 &amp; 更多文本。"} {
		if !strings.Contains(html, want) {
			t.Fatalf("rendered card missing escaped text %q", want)
		}
	}
	if strings.Contains(html, `style="`) || strings.Contains(html, "http://") || strings.Contains(html, "https://") {
		t.Fatal("rendered card contains inline style or external URL")
	}
}

func TestLongContentTruncation(t *testing.T) {
	var builder strings.Builder
	paragraph := strings.Repeat("岩神摩拉克斯的故事源远流长。", 12) // 156 runes each
	for sectionIndex := 0; sectionIndex < 6; sectionIndex++ {
		fmt.Fprintf(&builder, "<h2>第%d章</h2>", sectionIndex+1)
		builder.WriteString("<p>" + paragraph + "</p>")
		builder.WriteString("<p>" + paragraph + "</p>")
	}
	env := newTestEnv(t)
	env.upstream.setInfo(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, defaultInfoBody("2410", "钟离", "character", "", builder.String()))
	})
	result, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(nil)))
	if err != nil || result != sdk.Stop {
		t.Fatalf("handler = %v, %v", result, err)
	}
	cached, ok := env.plugin.cache.Get(normalizeKeyword("钟离"))
	if !ok {
		t.Fatal("entry not cached")
	}
	if !cached.Truncated {
		t.Fatal("long content should be marked truncated")
	}
	if len(cached.Sections) > maxSections {
		t.Fatalf("sections = %d, want <= %d", len(cached.Sections), maxSections)
	}
	total := 0
	for _, part := range cached.Sections {
		for _, text := range part.Paragraphs {
			total += len([]rune(text))
		}
	}
	if total > maxTotalRunes || total < maxTotalRunes-5 {
		t.Fatalf("truncated body runes = %d, want close to %d", total, maxTotalRunes)
	}
	requests := env.renderer.snapshot()
	if len(requests) != 1 || !strings.Contains(requests[0].HTML, "节选，完整词条见米游社观测枢") {
		t.Fatal("card missing truncation note")
	}
	if !strings.Contains(fallbackText(cached), "节选，完整词条见米游社观测枢。") ||
		!strings.Contains(fallbackText(cached), cached.Link) {
		t.Fatalf("fallback missing truncation note or link: %q", fallbackText(cached))
	}
}

func TestCacheHitAndTTL(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.simpleConfig(nil)
	result, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", cfg))
	if err != nil || result != sdk.Stop {
		t.Fatalf("first call = %v, %v", result, err)
	}
	if search, info, _ := env.upstream.counts(); search != 1 || info != 1 {
		t.Fatalf("first upstream counts = %d/%d", search, info)
	}
	// Normalized keyword reuses the cached entry without any upstream request.
	result, err = env.call(env.contextFor(3002, 7001, "原史   钟离", cfg))
	if err != nil || result != sdk.Stop {
		t.Fatalf("second call = %v, %v", result, err)
	}
	if search, info, _ := env.upstream.counts(); search != 1 || info != 1 {
		t.Fatalf("cache hit performed upstream calls: %d/%d", search, info)
	}
	if renders := len(env.renderer.snapshot()); renders != 2 {
		t.Fatalf("renders = %d, want 2", renders)
	}
	// Advancing past the 30 minute TTL forces a fresh lookup.
	*env.now = env.now.Add(31 * time.Minute)
	result, err = env.call(env.contextFor(3003, 7001, "#原史 钟离", cfg))
	if err != nil || result != sdk.Stop {
		t.Fatalf("expired call = %v, %v", result, err)
	}
	if search, info, _ := env.upstream.counts(); search != 2 || info != 2 {
		t.Fatalf("expired cache counts = %d/%d, want 2/2", search, info)
	}

	// TTL 0 disables caching entirely.
	noCache := env.simpleConfig(map[string]any{"cache_ttl_minutes": 0})
	for index := 0; index < 2; index++ {
		if _, err := env.call(env.contextFor(int64(4000+index), 7001, "#原史 钟离", noCache)); err != nil {
			t.Fatalf("no-cache call %d: %v", index, err)
		}
	}
	if search, info, _ := env.upstream.counts(); search != 4 || info != 4 {
		t.Fatalf("TTL=0 counts = %d/%d, want 4/4", search, info)
	}
}

func TestCooldownThrottle(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.simpleConfig(map[string]any{"cooldown_seconds": 5, "cache_ttl_minutes": 0})
	result, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", cfg))
	if err != nil || result != sdk.Stop {
		t.Fatalf("first call = %v, %v", result, err)
	}
	*env.now = env.now.Add(4 * time.Second)
	result, err = env.call(env.contextFor(3001, 7001, "#原史 钟离", cfg))
	if err != nil || result != sdk.Stop {
		t.Fatalf("throttled call = %v, %v", result, err)
	}
	if len(env.sender.snapshot()) != 1 {
		t.Fatalf("throttled call replied: messages=%d", len(env.sender.snapshot()))
	}
	if search, info, _ := env.upstream.counts(); search != 1 || info != 1 {
		t.Fatalf("throttled call hit upstream: %d/%d", search, info)
	}
	if renders := len(env.renderer.snapshot()); renders != 1 {
		t.Fatalf("throttled call rendered: %d", renders)
	}
	// A different user in the same group is not throttled.
	result, err = env.call(env.contextFor(3002, 7001, "#原史 钟离", cfg))
	if err != nil || result != sdk.Stop || len(env.sender.snapshot()) != 2 {
		t.Fatalf("other user = %v, %v msgs=%d", result, err, len(env.sender.snapshot()))
	}
	// After the cooldown window the same user is allowed again.
	*env.now = env.now.Add(time.Second)
	result, err = env.call(env.contextFor(3001, 7001, "#原史 钟离", cfg))
	if err != nil || result != sdk.Stop || len(env.sender.snapshot()) != 3 {
		t.Fatalf("after cooldown = %v, %v msgs=%d", result, err, len(env.sender.snapshot()))
	}
	// Zero cooldown allows back-to-back queries.
	noCooldown := env.simpleConfig(map[string]any{"cooldown_seconds": 0, "cache_ttl_minutes": 0})
	for index := 0; index < 2; index++ {
		if _, err := env.call(env.contextFor(5001, 7001, "#原史 钟离", noCooldown)); err != nil {
			t.Fatalf("zero cooldown call %d: %v", index, err)
		}
	}
	if msgs := len(env.sender.snapshot()); msgs != 5 {
		t.Fatalf("zero cooldown messages = %d, want 5", msgs)
	}
}

func TestUpstreamErrorTextFallbacks(t *testing.T) {
	t.Run("search 404", func(t *testing.T) {
		env := newTestEnv(t)
		env.upstream.setSearch(func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
		result, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(nil)))
		if err != nil || result != sdk.Stop {
			t.Fatalf("result = %v, %v", result, err)
		}
		if got := env.sender.lastText(); got != "米游社观测枢暂时无法访问，请稍后再试。" {
			t.Fatalf("text = %q", got)
		}
		if len(env.renderer.snapshot()) != 0 {
			t.Fatal("upstream error must not render")
		}
	})

	t.Run("search 500", func(t *testing.T) {
		env := newTestEnv(t)
		env.upstream.setSearch(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "oops", http.StatusInternalServerError) })
		_, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(nil)))
		if err != nil {
			t.Fatal(err)
		}
		if got := env.sender.lastText(); !strings.Contains(got, "暂时无法访问") {
			t.Fatalf("text = %q", got)
		}
	})

	t.Run("detail 404", func(t *testing.T) {
		env := newTestEnv(t)
		env.upstream.setInfo(func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
		_, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(nil)))
		if err != nil {
			t.Fatal(err)
		}
		if got := env.sender.lastText(); !strings.Contains(got, "暂时无法访问") {
			t.Fatalf("text = %q", got)
		}
	})

	t.Run("retcode nonzero", func(t *testing.T) {
		env := newTestEnv(t)
		env.upstream.setSearch(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]any{"retcode": -1, "message": "error", "data": map[string]any{}})
		})
		_, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(nil)))
		if err != nil {
			t.Fatal(err)
		}
		if got := env.sender.lastText(); !strings.Contains(got, "暂时无法访问") {
			t.Fatalf("text = %q", got)
		}
	})

	t.Run("empty search result", func(t *testing.T) {
		env := newTestEnv(t)
		env.upstream.setSearch(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]any{"retcode": 0, "data": map[string]any{"list": []any{}}})
		})
		_, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(nil)))
		if err != nil {
			t.Fatal(err)
		}
		if got := env.sender.lastText(); !strings.Contains(got, "没有找到「钟离」") {
			t.Fatalf("text = %q", got)
		}
	})

	t.Run("empty detail content", func(t *testing.T) {
		env := newTestEnv(t)
		env.upstream.setInfo(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, defaultInfoBody("2410", "钟离", "character", "", `<script>only()</script>`))
		})
		_, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(nil)))
		if err != nil {
			t.Fatal(err)
		}
		if got := env.sender.lastText(); !strings.Contains(got, "暂时没有可展示的资料") {
			t.Fatalf("text = %q", got)
		}
	})

	t.Run("response exceeds 2MiB", func(t *testing.T) {
		env := newTestEnv(t)
		env.upstream.setSearch(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(bytes.Repeat([]byte{'a'}, maxAPIResponseBytes+64))
		})
		_, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(nil)))
		if err != nil {
			t.Fatal(err)
		}
		if got := env.sender.lastText(); !strings.Contains(got, "暂时无法访问") {
			t.Fatalf("text = %q", got)
		}
	})

	t.Run("context timeout", func(t *testing.T) {
		env := newTestEnv(t)
		block := make(chan struct{})
		env.upstream.setSearch(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-block:
			}
		})
		defer close(block)
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer cancel()
		handler := env.router.handlers["genshinhistory.lookup"]
		start := time.Now()
		result, err := handler(ctx, env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(nil)))
		if err != nil || result != sdk.Stop {
			t.Fatalf("timeout result = %v, %v", result, err)
		}
		if elapsed := time.Since(start); elapsed > 3*time.Second {
			t.Fatalf("timeout took %v", elapsed)
		}
		if got := env.sender.lastText(); !strings.Contains(got, "暂时无法访问") {
			t.Fatalf("text = %q", got)
		}
	})
}

func TestRenderFallbacks(t *testing.T) {
	t.Run("renderer failure falls back to text", func(t *testing.T) {
		env := newTestEnv(t)
		env.renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
			return sdk.RenderOutcome{Err: errors.New("render timeout")}
		}
		result, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(nil)))
		if err != nil || result != sdk.Stop {
			t.Fatalf("handler = %v, %v", result, err)
		}
		got := env.sender.lastText()
		for _, want := range []string{
			"【原史 · 钟离】",
			"钟离，往生堂的客卿，通晓提瓦特的诸多往事。",
			"来源：米游社观测枢",
			"完整词条：https://bbs.mihoyo.com/ys/obc/content/2410/detail?bbs_presentation_style=no_header",
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("fallback text missing %q: %q", want, got)
			}
		}
	})

	t.Run("oversized corrupt render falls back to text", func(t *testing.T) {
		env := newTestEnv(t)
		env.renderer.data = bytes.Repeat([]byte{0x01}, pluginkit.MaxCardBytes+128)
		result, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(nil)))
		if err != nil || result != sdk.Stop {
			t.Fatalf("handler = %v, %v", result, err)
		}
		if got := env.sender.lastText(); !strings.Contains(got, "【原史 · 钟离】") {
			t.Fatalf("fallback text = %q", got)
		}
	})

	t.Run("use_picture false skips render", func(t *testing.T) {
		env := newTestEnv(t)
		result, err := env.call(env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(map[string]any{"use_picture": false})))
		if err != nil || result != sdk.Stop {
			t.Fatalf("handler = %v, %v", result, err)
		}
		if len(env.renderer.snapshot()) != 0 {
			t.Fatal("use_picture=false still rendered")
		}
		if got := env.sender.lastText(); !strings.Contains(got, "完整词条：https://bbs.mihoyo.com/ys/obc/content/2410/detail?bbs_presentation_style=no_header") {
			t.Fatalf("fallback text = %q", got)
		}
	})

	t.Run("nil renderer falls back", func(t *testing.T) {
		env := newTestEnv(t)
		ctx := env.contextFor(3001, 7001, "#原史 钟离", env.simpleConfig(nil))
		ctx.Render = nil
		result, err := env.call(ctx)
		if err != nil || result != sdk.Stop {
			t.Fatalf("handler = %v, %v", result, err)
		}
		if got := env.sender.lastText(); !strings.Contains(got, "【原史 · 钟离】") {
			t.Fatalf("fallback text = %q", got)
		}
	})
}

func TestRedirectToNonWhitelistedHostIsBlocked(t *testing.T) {
	upstream := newFakeUpstream(t)
	upstream.setSearch(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example/steal", http.StatusFound)
	})
	parsed := mustURL(t, upstream.server.URL)
	port := mustPort(t, parsed)
	policy := newHostPolicy([]string{parsed.Hostname()}, []int{port})
	fixed := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	plugin := NewWithOptions(Options{
		Now:               func() time.Time { return fixed },
		SearchBaseURL:     upstream.server.URL,
		InfoBaseURL:       upstream.server.URL,
		HTTPClient:        &http.Client{Timeout: 5 * time.Second, CheckRedirect: policy.redirectPolicy(defaultMaxRedirects)},
		ExtraAllowedHosts: []string{parsed.Hostname()},
		AllowedPorts:      []int{port},
	}).(*plugin)
	router := newMultiRuleRouter()
	if err := plugin.Register(router); err != nil {
		t.Fatal(err)
	}
	sender := &captureSender{}
	renderer := &fakeRenderer{}
	event := &sdk.Event{SelfID: 9001, MessageType: "group", GroupID: 7001, UserID: 3001, Message: []sdk.Segment{sdk.Text("#原史 钟离")}}
	ctx := &sdk.Context{
		Event: event, Sender: sender, Render: renderer,
		Config:  configWith(map[string]any{"enabled": true, "use_picture": true, "group_enabled": true, "cooldown_seconds": 0}),
		Runtime: sdk.RuntimeContext{AccountID: 9001, GroupID: 7001, UserID: 3001, MessageType: "group"},
	}
	result, err := router.handlers["genshinhistory.lookup"](context.Background(), ctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("handler = %v, %v", result, err)
	}
	if search, info, _ := upstream.counts(); search != 1 || info != 0 {
		t.Fatalf("redirect was followed: search=%d info=%d", search, info)
	}
	if got := sender.lastText(); !strings.Contains(got, "暂时无法访问") {
		t.Fatalf("text = %q", got)
	}
	if len(renderer.snapshot()) != 0 {
		t.Fatal("blocked redirect rendered a card")
	}
}

func TestCardHeightModel(t *testing.T) {
	// Title 1 line, one section heading 1 line, one paragraph 1 line, no icon,
	// not truncated: fixed 379 px.
	base := &entry{
		Keyword: "钟离", ContentID: "2410", Title: "钟离", Category: "角色",
		Sections: []section{{Heading: "人物介绍", Paragraphs: []string{"钟离，往生堂客卿。"}}},
	}
	view := buildCardView(base)
	if view.TitleLines != 1 || view.Height != 379 {
		t.Fatalf("base view lines=%d height=%d, want 1/379", view.TitleLines, view.Height)
	}

	// Icon fits inside the 96 px text header, so it does not shrink or grow it.
	withIcon := *base
	withIcon.IconURI = "data:image/jpeg;base64," + strings.Repeat("A", 16)
	iconView := buildCardView(&withIcon)
	if !iconView.HasIcon || iconView.Height != 379 {
		t.Fatalf("icon view hasIcon=%v height=%d, want true/379", iconView.HasIcon, iconView.Height)
	}

	// Truncation adds the 58 px excerpt block.
	truncated := *base
	truncated.Truncated = true
	if got := buildCardView(&truncated).Height; got != 379+58 {
		t.Fatalf("truncated height = %d, want %d", got, 379+58)
	}

	// A second paragraph adds 8 px gap + one 25 px line.
	twoParas := *base
	twoParas.Sections = []section{{Heading: "人物介绍", Paragraphs: []string{"钟离，往生堂客卿。", "另一段。"}}}
	if got := buildCardView(&twoParas).Height; got != 379+8+25 {
		t.Fatalf("two-paragraph height = %d, want %d", got, 379+8+25)
	}

	// A very long title clamps at two lines (+36 px); with an icon the narrower
	// title column wraps sooner.
	longTitle := *base
	longTitle.Title = strings.Repeat("钟", 40)
	longView := buildCardView(&longTitle)
	if longView.TitleLines != 2 || longView.Height != 379+36 {
		t.Fatalf("long title lines=%d height=%d", longView.TitleLines, longView.Height)
	}
	longWithIcon := longTitle
	longWithIcon.IconURI = withIcon.IconURI
	if got := buildCardView(&longWithIcon).TitleLines; got != 2 {
		t.Fatalf("long title with icon lines = %d, want 2", got)
	}

	// Adding a section adds a 12 px gap plus the section box.
	extraSection := *base
	extraSection.Sections = append(append([]section{}, base.Sections...), section{Heading: "角色故事", Paragraphs: []string{"岩神故事。"}})
	expectedExtra := 12 + (sectionPadTop + sectionPadBottom + sectionBorderTot + sectionHeadingLn + sectionHeadingGap + sectionParaLine)
	if got := buildCardView(&extraSection).Height; got != 379+expectedExtra {
		t.Fatalf("extra section height = %d, want %d", got, 379+expectedExtra)
	}

	// Long paragraph wraps at 43 full-width chars per line on the 608 px section.
	longParagraph := strings.Repeat("字", 100)
	lines := estimateLines(longParagraph, sectionParaFont, sectionContentW)
	if lines != 3 {
		t.Fatalf("100-char paragraph lines = %d, want 3", lines)
	}
}

func TestClientParsesFlexiblePayloads(t *testing.T) {
	// Search payload with numeric content_id and top-level array data.
	item, err := parseSearchResponse([]byte(`{"retcode":"0","data":[{"content_id":2410,"title":"钟离","template":"character"}]}`), "钟离")
	if err != nil || item.ContentID != "2410" || item.Title != "钟离" {
		t.Fatalf("numeric search parse = %+v, %v", item, err)
	}
	// Nested results key and category.
	item, err = parseSearchResponse([]byte(`{"retcode":0,"data":{"result":{"items":[{"content_id":"99","title":"雾切之回光","type_name":"武器"}]}}}`), "雾切之回光")
	if err != nil || item.ContentID != "99" || item.Category != "武器" {
		t.Fatalf("nested search parse = %+v, %v", item, err)
	}
	// Non-exact keyword falls back to the first item.
	item, err = parseSearchResponse([]byte(`{"retcode":0,"data":{"list":[{"content_id":"1","title":"钟离的传说"}]}}`), "钟离")
	if err != nil || item.ContentID != "1" {
		t.Fatalf("fallback search parse = %+v, %v", item, err)
	}
	// Malformed payload and nonzero retcode both fail as upstream errors.
	if _, err := parseSearchResponse([]byte(`not-json`), "钟离"); err == nil {
		t.Fatal("malformed search accepted")
	}
	if _, err := parseSearchResponse([]byte(`{"retcode":-1,"data":{"list":[{"content_id":"1"}]}}`), "钟离"); !errors.Is(err, errUpstream) {
		t.Fatalf("nonzero retcode err = %v", err)
	}
	if _, err := parseSearchResponse([]byte(`{"retcode":0,"data":{"list":[]}}`), "钟离"); !errors.Is(err, errNotFound) {
		t.Fatalf("empty list err = %v", err)
	}

	fallback := searchItem{ContentID: "2410", Title: "钟离", Template: "character"}
	// Detail payload where data.content is an HTML string.
	detail, err := parseDetailResponse([]byte(`{"retcode":0,"data":{"content":"<p>正文</p>","title":"钟离"}}`), fallback)
	if err != nil || detail.ContentHTML != "<p>正文</p>" || detail.Title != "钟离" {
		t.Fatalf("string content detail = %+v, %v", detail, err)
	}
	// Detail payload with fields directly under data.
	detail, err = parseDetailResponse([]byte(`{"retcode":0,"data":{"content_id":2410,"title":"钟离","icon":"https://x/icon.png","content_html":"<p>直接字段</p>"}}`), fallback)
	if err != nil || detail.ContentHTML != "<p>直接字段</p>" || detail.Icon != "https://x/icon.png" || detail.ContentID != "2410" {
		t.Fatalf("direct detail = %+v, %v", detail, err)
	}
	// Detail payload with nested arbitrary key and empty content.
	if _, err := parseDetailResponse([]byte(`{"retcode":0,"data":{"content":{"content":""}}}`), fallback); !errors.Is(err, errEmptyContent) {
		t.Fatalf("empty detail err = %v", err)
	}
	// Detail numeric content_id is preserved via json.Number.
	detail, err = parseDetailResponse([]byte(`{"retcode":0,"data":{"content":{"content_id":9007199254740993,"content":"<p>大数字</p>"}}}`), fallback)
	if err != nil || detail.ContentID != "9007199254740993" {
		t.Fatalf("numeric detail id = %q err=%v", detail.ContentID, err)
	}
}

func TestCategoryLabel(t *testing.T) {
	cases := []struct {
		template string
		category string
		want     string
	}{
		{"character", "", "角色"},
		{"weapon", "", "武器"},
		{"artifact", "", "圣遗物"},
		{"", "区域", "区域"},
		{"", "map", "地名"},
		{"unknown-shape", "", "unknown-shape"},
		{"", "", "词条"},
	}
	for _, test := range cases {
		if got := categoryLabel(test.template, test.category); got != test.want {
			t.Fatalf("categoryLabel(%q, %q) = %q, want %q", test.template, test.category, got, test.want)
		}
	}
}

func TestResultCacheBoundaries(t *testing.T) {
	fixed := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	now := fixed
	cache := newResultCache(func() time.Time { return now }, 2, 1<<20)
	makeEntry := func(keyword string) *entry {
		return &entry{Keyword: keyword, Title: keyword, Sections: []section{{Heading: "词条资料", Paragraphs: []string{"正文"}}}}
	}
	cache.Put("a", makeEntry("a"), time.Minute)
	cache.Put("b", makeEntry("b"), time.Minute)
	if cache.Len() != 2 {
		t.Fatalf("len = %d, want 2", cache.Len())
	}
	// Accessing "a" refreshes it so "b" is evicted when "c" arrives.
	if _, ok := cache.Get("a"); !ok {
		t.Fatal("cache miss for a")
	}
	cache.Put("c", makeEntry("c"), time.Minute)
	if cache.Len() != 2 {
		t.Fatalf("len after eviction = %d, want 2", cache.Len())
	}
	if _, ok := cache.Get("b"); ok {
		t.Fatal("b should have been evicted by LRU")
	}
	if _, ok := cache.Get("a"); !ok {
		t.Fatal("a should remain after refresh")
	}
	now = now.Add(2 * time.Minute)
	if _, ok := cache.Get("a"); ok {
		t.Fatal("expired entry still returned")
	}
	if cache.Len() != 0 || cache.Bytes() != 0 {
		t.Fatalf("expired entries not cleaned: len=%d bytes=%d", cache.Len(), cache.Bytes())
	}
	// Byte budget: an entry bigger than the whole budget is never stored; a
	// smaller budget evicts old entries to fit.
	small := newResultCache(func() time.Time { return now }, 10, 1024)
	big := &entry{Title: "big", Sections: []section{{Paragraphs: []string{strings.Repeat("字", 500)}}}}
	small.Put("big", big, time.Minute)
	if small.Len() != 0 {
		t.Fatal("oversized entry was cached")
	}
	small.Put("x", makeEntry("x"), time.Minute)
	small.Put("y", makeEntry("y"), time.Minute)
	if small.Len() != 2 || small.Bytes() > 1024 {
		t.Fatalf("small cache len=%d bytes=%d", small.Len(), small.Bytes())
	}
	// TTL <= 0 means no caching.
	cache.Put("z", makeEntry("z"), 0)
	if _, ok := cache.Get("z"); ok {
		t.Fatal("zero TTL stored an entry")
	}
}

func TestCooldownTrackerCleanup(t *testing.T) {
	tracker := newCooldownTracker()
	base := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	if !tracker.allow("k", base, 5*time.Second) {
		t.Fatal("first call should pass")
	}
	if tracker.allow("k", base.Add(4*time.Second), 5*time.Second) {
		t.Fatal("call inside cooldown should be throttled")
	}
	if !tracker.allow("k", base.Add(5*time.Second), 5*time.Second) {
		t.Fatal("call after cooldown should pass")
	}
	if !tracker.allow("x", base, 0) || !tracker.allow("x", base, 0) {
		t.Fatal("zero cooldown should always pass")
	}
	tracker.mu.Lock()
	for index := 0; index < 1100; index++ {
		tracker.entries[fmt.Sprintf("old:%d", index)] = base.Add(-2 * time.Hour)
	}
	tracker.mu.Unlock()
	if !tracker.allow("fresh", base, time.Second) {
		t.Fatal("fresh key should pass")
	}
	tracker.mu.Lock()
	remaining := len(tracker.entries)
	tracker.mu.Unlock()
	if remaining > 5 {
		t.Fatalf("stale cooldown entries not pruned: %d", remaining)
	}
}

func TestSummaryAndFallbackText(t *testing.T) {
	if got := (&entry{}).summary(10); got != "" {
		t.Fatalf("empty summary = %q", got)
	}
	item := &entry{
		Keyword: "钟离", ContentID: "2410", Title: "钟离",
		Sections:  []section{{Heading: "人物介绍", Paragraphs: []string{strings.Repeat("长", 150)}}},
		Truncated: true,
		Link:      obcContentLink("2410"),
	}
	summary := item.summary(fallbackSummaryRunes)
	if !strings.HasSuffix(summary, "…") || len([]rune(summary)) != fallbackSummaryRunes+1 {
		t.Fatalf("summary length = %d (%q)", len([]rune(summary)), summary)
	}
	text := fallbackText(item)
	if !strings.Contains(text, "节选，完整词条见米游社观测枢。") || !strings.Contains(text, "完整词条：https://bbs.mihoyo.com/ys/obc/content/2410") {
		t.Fatalf("fallback = %q", text)
	}
	empty := &entry{Keyword: "空", Title: ""}
	if got := fallbackText(empty); !strings.Contains(got, "【原史 · 空】") {
		t.Fatalf("fallback with no title = %q", got)
	}
}

func TestBuildSectionsTruncationEdges(t *testing.T) {
	blocks := []rawBlock{
		{text: "开头的导语段落。"},
		{heading: true, text: "一"},
		{text: strings.Repeat("甲", 500)},
		{text: strings.Repeat("乙", 500)},
		{heading: true, text: "二"},
		{text: "后续段落"},
	}
	sections, truncated := buildSections(blocks)
	if !truncated || len(sections) == 0 {
		t.Fatalf("truncated=%v sections=%d", truncated, len(sections))
	}
	total := 0
	for _, part := range sections {
		if part.Heading == "" {
			t.Fatalf("section missing heading: %+v", part)
		}
		for _, paragraph := range part.Paragraphs {
			total += len([]rune(paragraph))
		}
	}
	if total > maxTotalRunes {
		t.Fatalf("total runes = %d, want <= %d", total, maxTotalRunes)
	}
	if sections[0].Heading != defaultSection {
		t.Fatalf("leading section heading = %q, want %q", sections[0].Heading, defaultSection)
	}
	// Many headings stop at maxSections and mark truncation.
	var many []rawBlock
	for index := 0; index < maxSections+2; index++ {
		many = append(many, rawBlock{heading: true, text: fmt.Sprintf("标题%d", index)})
		many = append(many, rawBlock{text: "正文内容。"})
	}
	limited, truncated := buildSections(many)
	if !truncated || len(limited) != maxSections {
		t.Fatalf("many headings truncated=%v sections=%d", truncated, len(limited))
	}
	if got, flag := buildSections(nil); got != nil || flag {
		t.Fatalf("nil blocks = %v, %v", got, flag)
	}
	// Consecutive headings replace the empty current heading.
	replaced, _ := buildSections([]rawBlock{{heading: true, text: "标题"}, {heading: true, text: "副标题"}, {text: "正文"}})
	if len(replaced) != 1 || replaced[0].Heading != "副标题" {
		t.Fatalf("replaced sections = %+v", replaced)
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func mustPort(t *testing.T, parsed *url.URL) int {
	t.Helper()
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func urlQueryEscape(value string) string {
	return url.QueryEscape(value)
}
