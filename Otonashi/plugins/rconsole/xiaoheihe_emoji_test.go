package rconsole

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func newXhhEmojiTestPlugin(t *testing.T, fetcher XHHImageFetcher) *plugin {
	t.Helper()
	instance := New(Options{
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		XHHEmojiFetcher: fetcher,
		Workers:         1,
		QueueSize:       8,
	}).(*plugin)
	return instance
}

func TestXHHEmojiCatalogIncludesOfficialCubeAndHeygirlPacks(t *testing.T) {
	catalog := xhhBuiltinEmojiCatalog()
	cases := map[string]string{
		"[cube_笑cry]":    "https://imgheybox.max-c.com/heybox/emoji/cube_32.png",
		"[cube_摘墨镜]":     "https://imgheybox.max-c.com/heybox/emoji/cube_104.png",
		"[cube_鳄鱼]":      "https://imgheybox.max-c.com/heybox/emoji/cube_185.png",
		"[heygirl_rua!]": "https://imgheybox.max-c.com/heybox/emoji/heygirl_25.png",
	}
	for label, want := range cases {
		if got := catalog[label]; got != want {
			t.Fatalf("catalog[%s] = %q, want %q", label, got, want)
		}
	}
	if len(catalog) < 100 {
		t.Fatalf("official catalog is unexpectedly small: %d", len(catalog))
	}
}

func TestXHHEmojiCatalogUses24HourKVCache(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"result": map[string]any{
				"emoji": []any{
					map[string]any{"type": "cube", "name": "测试表情", "id": "999"},
				},
			},
		})
	}))
	defer server.Close()
	instance := New(Options{
		HTTPClient:         server.Client(),
		XHHEmojiCatalogURL: server.URL,
		Logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
	}).(*plugin)
	store := newTestStore()
	instance.xhh.bindStore(store)
	catalog, err := instance.xhh.emojiCatalog(context.Background(), 10001)
	if err != nil {
		t.Fatal(err)
	}
	if catalog["[cube_测试表情]"] != "https://imgheybox.max-c.com/heybox/emoji/cube_999.png" {
		t.Fatalf("remote catalog was not merged: %#v", catalog["[cube_测试表情]"])
	}
	if catalog["[cube_笑cry]"] == "" {
		t.Fatal("built-in official catalog disappeared after remote merge")
	}
	key := "rconsole:xhh:emoji:v2:10001:catalog"
	store.mu.Lock()
	ttl := store.ttls[key]
	_, cached := store.data[key]
	store.mu.Unlock()
	if !cached {
		t.Fatal("catalog was not written to KV")
	}
	if ttl != 24*time.Hour {
		t.Fatalf("catalog TTL = %s, want 24h", ttl)
	}
	if _, err := instance.xhh.emojiCatalog(context.Background(), 10001); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("catalog upstream calls = %d, want 1 (second read must hit KV)", calls.Load())
	}
}

func TestXHHEmojiCatalogFailureIsNotCached(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		http.Error(writer, "upstream unavailable", http.StatusBadGateway)
	}))
	defer server.Close()
	instance := New(Options{
		HTTPClient:         server.Client(),
		XHHEmojiCatalogURL: server.URL,
		Logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
	}).(*plugin)
	store := newTestStore()
	instance.xhh.bindStore(store)
	key := "rconsole:xhh:emoji:v2:10001:catalog"
	for index := 0; index < 2; index++ {
		if _, err := instance.xhh.emojiCatalog(context.Background(), 10001); err == nil {
			t.Fatal("failed catalog was accepted")
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("failure cache was reused: calls = %d, want 2", calls.Load())
	}
	if _, err := store.Get(context.Background(), key); !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("failed catalog was cached: %v", err)
	}
}

func TestXHHEmojiImageWhitelistAnd512KiBLimit(t *testing.T) {
	instance := newXhhEmojiTestPlugin(t, nil)
	if _, err := instance.xhhEmojiImage(context.Background(), "https://evil.example/cube_32.png"); err == nil {
		t.Fatal("non-whitelisted emoji host accepted")
	}
	oversized := &xhhImageTransport{body: bytes.Repeat([]byte{0x41}, xhhEmojiLimit+1)}
	httpClient := &http.Client{Transport: oversized}
	limited := New(Options{HTTPClient: httpClient, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}).(*plugin)
	if _, err := limited.xhhEmojiImage(context.Background(), "https://imgheybox.max-c.com/heybox/emoji/cube_32.png"); err == nil {
		t.Fatal("emoji body over 512 KiB accepted")
	}
	if oversized.calls != 1 {
		t.Fatalf("official oversized request calls = %d, want 1", oversized.calls)
	}
}

func TestXHHEmojiDataURIsLimitDedupesAndFailsClosed(t *testing.T) {
	var calls atomic.Int64
	fetcher := func(context.Context, string) ([]byte, error) {
		calls.Add(1)
		return testCardPNG(t), nil
	}
	instance := newXhhEmojiTestPlugin(t, fetcher)
	var summary strings.Builder
	dynamic := make(map[string]string)
	for index := 0; index < 10; index++ {
		label := "[cube_test" + string(rune('A'+index)) + "]"
		summary.WriteString(label)
		dynamic[label] = "https://imgheybox.max-c.com/heybox/emoji/cube_32.png"
	}
	summary.WriteString("[cube_testA]") // duplicate must not cause a ninth fetch
	uris := instance.xhhEmojiDataURIs(context.Background(), 10001, summary.String(), dynamic)
	if len(uris) != 8 {
		t.Fatalf("emoji URI count = %d, want 8", len(uris))
	}
	if calls.Load() != 8 {
		t.Fatalf("emoji fetch count = %d, want 8 (deduped, capped)", calls.Load())
	}
	for label, uri := range uris {
		if !strings.HasPrefix(uri, "data:image/png;base64,") {
			t.Fatalf("%s URI prefix = %q", label, uri)
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri, "data:image/png;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		config, _, err := image.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if config.Width != xhhEmojiRenderSize || config.Height != xhhEmojiRenderSize {
			t.Fatalf("%s rendered size = %dx%d, want 36x36", label, config.Width, config.Height)
		}
	}
}

func TestXHHEmojiFetchConcurrencyCapped(t *testing.T) {
	var inFlight atomic.Int64
	var peak atomic.Int64
	fetcher := func(context.Context, string) ([]byte, error) {
		current := inFlight.Add(1)
		for {
			old := peak.Load()
			if current <= old || peak.CompareAndSwap(old, current) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		inFlight.Add(-1)
		return testCardPNG(t), nil
	}
	instance := newXhhEmojiTestPlugin(t, fetcher)
	var summary strings.Builder
	dynamic := make(map[string]string)
	for index := 0; index < 8; index++ {
		label := "[cube_cap" + string(rune('A'+index)) + "]"
		summary.WriteString(label)
		dynamic[label] = "https://imgheybox.max-c.com/heybox/emoji/cube_32.png"
	}
	if uris := instance.xhhEmojiDataURIs(context.Background(), 10001, summary.String(), dynamic); len(uris) != 8 {
		t.Fatalf("emoji URI count = %d, want 8", len(uris))
	}
	if peak.Load() > xhhEmojiWorkers {
		t.Fatalf("emoji concurrent fetches = %d, want <= %d", peak.Load(), xhhEmojiWorkers)
	}
}
func TestXHHEmojiFailureFallsBackToPlainLabel(t *testing.T) {
	fetcher := func(context.Context, string) ([]byte, error) {
		return nil, errors.New("emoji unavailable")
	}
	instance := newXhhEmojiTestPlugin(t, fetcher)
	summary := "[cube_笑cry]后文"
	dynamic := map[string]string{"[cube_笑cry]": "https://imgheybox.max-c.com/heybox/emoji/cube_32.png"}
	if uris := instance.xhhEmojiDataURIs(context.Background(), 10001, summary, dynamic); len(uris) != 0 {
		t.Fatalf("failed emoji produced URI: %#v", uris)
	}
	tokens := xhhSummaryTokens(summary, nil)
	if len(tokens) == 0 || tokens[0].Text != "[cube_笑cry]" || tokens[0].Emoji != nil {
		t.Fatalf("failed emoji token = %#v", tokens)
	}
}

func TestXHHSummaryTokensRenderInlineAndKeepUnknownText(t *testing.T) {
	uri, err := xhhEmojiDataURI(testCardPNG(t))
	if err != nil {
		t.Fatal(err)
	}
	data := buildXhhCardData(xhhMeta{
		Title: "表情卡片", Author: "作者", Topic: "话题", PublishTime: "2026.11.26",
		Summary: "前[cube_笑cry]中[cube_未知]后", URL: "https://www.xiaoheihe.cn/app/bbs/link/abc", LinkID: "abc",
	})
	data.SummaryTokens = xhhSummaryTokens(data.Summary, map[string]string{"[cube_笑cry]": uri})
	renderer := &recordingRenderer{image: testCardPNG(t)}
	// Use the real plugin so the embedded template and theme setup are covered.
	instance := New(Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}).(*plugin)
	card, err := instance.xhhCardRenderer(renderer, xhhCardHeight(data, false))
	if err != nil {
		t.Fatal(err)
	}
	result := card.Render(context.Background(), data, "fallback")
	if !result.Image {
		t.Fatalf("render result = %#v", result)
	}
	html := renderer.html()
	if !strings.Contains(html, `class="xhh-emoji"`) || !strings.Contains(html, `alt="[cube_笑cry]"`) || !strings.Contains(html, "data:image/png;base64,") {
		t.Fatalf("inline emoji missing from HTML: %s", html)
	}
	if !strings.Contains(html, "[cube_未知]") {
		t.Fatalf("unknown emoji label was lost: %s", html)
	}
}

func TestXHHSummaryTokenTruncationNeverSplitsBracket(t *testing.T) {
	long := strings.Repeat("[cube_笑cry]这是一段很长的正文", 30)
	got := truncateXhhText(long, 20)
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("truncated text lacks ellipsis: %q", got)
	}
	if strings.LastIndex(got, "[") > strings.LastIndex(got, "]") {
		t.Fatalf("truncation split an emoji tag: %q", got)
	}
	if strings.Count(got, "[") != strings.Count(got, "]") {
		t.Fatalf("unbalanced emoji tags after truncation: %q", got)
	}
	// A truncation boundary that would land inside [cube_...] must keep the
	// entire placeholder and spend one visual character on it.
	if got := truncateXhhText("1234[cube_摘墨镜]尾", 5); got != "1234[cube_摘墨镜]…" {
		t.Fatalf("boundary truncation = %q", got)
	}
	labels := xhhEmojiLabels("[cube_笑cry][cube_笑cry][cube_鳄鱼]")
	if len(labels) != 2 || labels[0] != "[cube_笑cry]" || labels[1] != "[cube_鳄鱼]" {
		t.Fatalf("deduped labels = %#v", labels)
	}
}

func TestXHHPostEmojiMapUsesResponseAndHTMLWithoutGalleryLeak(t *testing.T) {
	link := map[string]any{
		"title":       "表情帖",
		"description": "[cube_鳄鱼]",
		"text":        `[{"type":"html","text":"<p>前<span data-emoji=\"cube_笑cry\"><img src=\"https://imgheybox.max-c.com/heybox/emoji/cube_32.png\"></span>后[cube_测试表情]</p><img data-original=\"https://imgheybox1.max-c.com/photo.jpg\">"}]`,
		"emoji": []any{
			map[string]any{"type": "cube", "name": "测试表情", "id": "999"},
		},
	}
	meta := buildXhhMeta(xhhRef{ID: "emoji", URL: canonicalXhhURL("emoji")}, link)
	if !strings.Contains(meta.Summary, "[cube_笑cry]") {
		t.Fatalf("emoji placeholder lost from summary: %q", meta.Summary)
	}
	if meta.EmojiMap["[cube_笑cry]"] != "https://imgheybox.max-c.com/heybox/emoji/cube_32.png" {
		t.Fatalf("HTML emoji mapping = %#v", meta.EmojiMap)
	}
	if meta.EmojiMap["[cube_测试表情]"] != "https://imgheybox.max-c.com/heybox/emoji/cube_999.png" {
		t.Fatalf("JSON emoji mapping = %#v", meta.EmojiMap)
	}
	if len(meta.Images) != 1 || !strings.Contains(meta.Images[0], "photo.jpg") {
		t.Fatalf("emoji image leaked into gallery: %#v", meta.Images)
	}
}

func TestXHHCardTemplateHasWholeLineSummaryAndStandardCommentIcon(t *testing.T) {
	template := string(xhhCardHTML)
	for _, required := range []string{
		"-webkit-line-clamp:4",
		"line-height:1.65",
		"padding:14px 16px 16px",
		".xhh-emoji{display:inline-block;width:1.25em;height:1.25em;vertical-align:-0.22em;margin:0 1px",
		"width=\"18\" height=\"18\"",
		"M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z",
	} {
		if !strings.Contains(template, required) {
			t.Fatalf("card template lost %q", required)
		}
	}
	if strings.Contains(template, "M21 11.5a8.38 8.38") {
		t.Fatal("old comment bubble path is still present")
	}
	const lucideCommentIcon = `<svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/></svg>`
	if !strings.Contains(template, lucideCommentIcon) {
		t.Fatal("Lucide comment icon is not present exactly")
	}
	if strings.Contains(template, ".xhh-card--cover .xhh-summary") {
		t.Fatal("cover layout still overrides the four-line summary clamp")
	}
}

func TestXHHCardHeightAllowsFourSummaryLinesWithCover(t *testing.T) {
	data := buildXhhCardData(xhhMeta{
		Title:   "短标题",
		Summary: strings.Repeat("测", xhhSummaryUnitsPerLine*4+1),
	})
	got := xhhCardHeight(data, true)
	want := xhhCardBase + xhhTitleLineHeight + 4*xhhSummaryLineHeight + xhhCoverExtra
	if got != want {
		t.Fatalf("cover card height = %d, want %d", got, want)
	}
}

func TestXHHCardLiveRenderLongEmojiSummary(t *testing.T) {
	renderer := newLiveGoRenderRenderer(t)
	uri, err := xhhEmojiDataURI(testCardPNG(t))
	if err != nil {
		t.Fatal(err)
	}
	summary := strings.Repeat("这是一段需要完整显示四行的摘要，用来验证底部文字不会被半行裁切。", 4) + "[cube_笑cry][cube_鳄鱼]"
	meta := xhhMeta{
		Title: "长文本表情卡片验收", Author: "测试盒友", Topic: "游戏专区", PublishTime: "2026.11.26",
		Summary: summary, URL: "https://www.xiaoheihe.cn/app/bbs/link/emoji", LinkID: "emoji",
		Stats: xhhStats{Likes: 98, Comments: 260, Favorites: 48},
	}
	data := buildXhhCardData(meta)
	data.SummaryTokens = xhhSummaryTokens(summary, map[string]string{
		"[cube_笑cry]": uri,
		"[cube_鳄鱼]":   uri,
	})
	instance := New(Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}).(*plugin)
	card, err := instance.xhhCardRenderer(renderer, xhhCardHeight(data, false))
	if err != nil {
		t.Fatal(err)
	}
	for warmIndex := 0; warmIndex < 2; warmIndex++ {
		if warm := card.Render(context.Background(), data, "fallback"); !warm.Image {
			t.Fatalf("warm render returned text: %#v", warm)
		}
	}
	start := time.Now()
	result := card.Render(context.Background(), data, "fallback")
	elapsed := time.Since(start)
	if !result.Image {
		t.Fatalf("live render returned text: %#v", result)
	}
	bytesOut, format, err := pluginkit.DecodeCardBytes(result.Segment)
	if err != nil {
		t.Fatal(err)
	}
	if len(bytesOut) >= 256<<10 {
		t.Fatalf("outbound card = %d bytes, want < 256 KiB", len(bytesOut))
	}
	if !raceInstrumented && elapsed >= 200*time.Millisecond {
		t.Fatalf("live render = %s, want < 200ms", elapsed)
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(bytesOut))
	if err != nil {
		t.Fatal(err)
	}
	if config.Width != 700 {
		t.Fatalf("card width = %d, want 700", config.Width)
	}
	if config.Height != xhhCardHeight(data, false) {
		t.Fatalf("card height = %d, want estimated %d", config.Height, xhhCardHeight(data, false))
	}
	directory := filepath.Join(os.TempDir(), "otonashi-card-render-check")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "xhh-emoji.png")
	if err := os.WriteFile(path, bytesOut, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("xhh emoji card: %dx%d, format=%s, outbound=%d bytes (%.1f KiB), render=%s, file=%s",
		config.Width, config.Height, format, len(bytesOut), float64(len(bytesOut))/1024, elapsed, path)
}
