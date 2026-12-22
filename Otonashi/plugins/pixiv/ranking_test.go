package pixiv

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func rankingEntryMap(rank int, restricted int, tags []string) map[string]any {
	if tags == nil {
		tags = []string{"插画"}
	}
	return map[string]any{
		"illust_id":         fmt.Sprintf("%d", 1000+rank),
		"title":             fmt.Sprintf("榜单作品%02d", rank),
		"illust_title":      fmt.Sprintf("榜单作品%02d", rank),
		"user_name":         fmt.Sprintf("画师%02d", rank),
		"illust_page_count": fmt.Sprintf("%d", rank%3+1),
		"url":               fmt.Sprintf("https://i.pximg.net/c/240x480/img-master/img/2026/01/02/rank%02d_thumb.jpg", rank),
		"rank":              rank,
		"x_restrict":        restricted,
		"tags":              tags,
	}
}

func rankingJSON(t *testing.T, entries []map[string]any) []byte {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"contents": entries,
		"mode":     "daily",
		"content":  "illust",
		"page":     1,
	})
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

// dailyRankingFixture has 12 entries: rank 3 is x_restrict=1 and rank 7 carries
// an R-18G tag, so the default filter yields ranks 1,2,4,5,6,8,9,10,11,12.
func dailyRankingFixture(t *testing.T) []byte {
	t.Helper()
	entries := make([]map[string]any, 0, 12)
	for rank := 1; rank <= 12; rank++ {
		switch rank {
		case 3:
			entries = append(entries, rankingEntryMap(rank, 1, nil))
		case 7:
			entries = append(entries, rankingEntryMap(rank, 0, []string{"R-18G"}))
		default:
			entries = append(entries, rankingEntryMap(rank, 0, nil))
		}
	}
	return rankingJSON(t, entries)
}

func TestRankingClientFiltersRestrictedEntries(t *testing.T) {
	env := newPixivTestEnv(t, nil)
	env.setRoute("/ranking.php?mode=daily&content=illust&p=1&format=json", dailyRankingFixture(t))
	cfg := defaultConfig()
	entries, err := env.plugin.client.fetchRanking(t.Context(), cfg, "daily")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 10 {
		t.Fatalf("filtered entries = %d, want 10", len(entries))
	}
	wantRanks := []int{1, 2, 4, 5, 6, 8, 9, 10, 11, 12}
	for index, want := range wantRanks {
		if entries[index].Rank != want {
			t.Fatalf("entries[%d].Rank = %d, want %d (all %+v)", index, entries[index].Rank, want, entries)
		}
	}
	if entries[2].ID != "1004" || entries[2].Title != "榜单作品04" || entries[2].Author != "画师04" {
		t.Fatalf("entries[2] = %+v", entries[2])
	}
	if entries[2].PageCount != 2 || !strings.Contains(entries[2].ThumbURL, "rank04_thumb") {
		t.Fatalf("entries[2] thumb/pages = %+v", entries[2])
	}
	for _, entry := range entries {
		if entry.Rank == 3 || entry.Rank == 7 {
			t.Fatalf("restricted entry survived the filter: %+v", entry)
		}
	}

	// allow_r18=true keeps the restricted entries and caps at the first 10.
	allowedCfg := defaultConfig()
	allowedCfg.AllowR18 = true
	allowed, err := env.plugin.client.fetchRanking(t.Context(), allowedCfg, "daily")
	if err != nil {
		t.Fatal(err)
	}
	if len(allowed) != 10 || allowed[2].Rank != 3 || allowed[6].Rank != 7 {
		t.Fatalf("allow_r18 entries = %+v", allowed)
	}

	// The headers carry the standard pixiv referer/UA and no cookie by default.
	_, headers := env.recordedAPI()
	checkPixivHeaders(t, headers[0], "")
}

func TestRankingCardRendersListWithThumbnails(t *testing.T) {
	env := newPixivTestEnv(t, nil)
	env.setRoute("/ranking.php?mode=daily&content=illust&p=1&format=json", dailyRankingFixture(t))

	result, err, _ := env.run(t, "#pixiv日榜", nil)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result = %v err = %v", result, err)
	}
	if uris := env.recordedAPIURIs(); len(uris) != 1 || uris[0] != "/ranking.php?mode=daily&content=illust&p=1&format=json" {
		t.Fatalf("ranking api uris = %v", uris)
	}
	// 10 filtered thumbnails are downloaded; each request carries the pixiv
	// referer and never the operator cookie.
	imagePaths, imageHeaders := env.recordedImages()
	if len(imagePaths) != 10 {
		t.Fatalf("thumbnail requests = %d, want 10 (%v)", len(imagePaths), imagePaths)
	}
	for index, header := range imageHeaders {
		if header.Get("Referer") != "https://www.pixiv.net/" {
			t.Fatalf("thumbnail[%d] Referer = %q", index, header.Get("Referer"))
		}
		if values := header.Values("Cookie"); len(values) != 0 {
			t.Fatalf("thumbnail[%d] forwarded Cookie = %v", index, values)
		}
	}
	if env.renderer.callCount() != 1 || env.sender.imageCount() != 1 || len(env.sender.texts()) != 0 {
		t.Fatalf("ranking render=%d images=%d texts=%v", env.renderer.callCount(), env.sender.imageCount(), env.sender.texts())
	}
	request := env.renderer.lastRequest()
	options := request.Options
	if options.Width != 760 || options.DeviceScaleFactor != 2 || options.WaitSelector != "#ready" ||
		options.WaitUntil != sdk.WaitDocumentStable || options.CaptureSelector != ".oto-card" || !options.OmitBackground {
		t.Fatalf("ranking render options = %+v", options)
	}
	html := request.HTML
	for _, want := range []string{
		`class="oto-card has-ambient"`, `class="ambient-cover"`, `class="oto-glass-wash"`, `class="oto-motif"`,
		`<h1 class="rk-title">Pixiv 插画日榜</h1>`,
		`<div class="rk-sub">PIXIV RANKING · 日榜 · 前 10 名</div>`,
		`<span class="rk-rank">01</span>`, `<span class="rk-rank">04</span>`, `<span class="rk-rank">12</span>`,
		`class="rk-name">榜单作品01</div>`, `class="rk-meta">画师01</div>`, `<span class="rk-pid">PID 1001</span>`,
		`<span class="rk-pid">PID 1012</span>`,
		`<div class="rk-hint">发送 #pid &lt;ID&gt; 查看作品详情。</div>`,
		`OTONASHI · 音无`, `PIXIV RANKING`, `id="ready"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("ranking card HTML missing %q", want)
		}
	}
	if got := strings.Count(html, `class="rk-row"`); got != 10 {
		t.Fatalf("ranking rows = %d, want 10", got)
	}
	if got := strings.Count(html, `<img class="rk-thumb"`); got != 10 {
		t.Fatalf("thumbnail imgs = %d, want 10", got)
	}
	for _, filtered := range []string{"榜单作品03", "榜单作品07"} {
		if strings.Contains(html, filtered) {
			t.Fatalf("restricted entry %q leaked into the ranking card", filtered)
		}
	}
	for _, banned := range []string{"http://", "https://"} {
		if strings.Contains(html, banned) {
			t.Fatalf("ranking card HTML leaks %q", banned)
		}
	}
}

func TestRankingWeeklyAndMonthlyModes(t *testing.T) {
	env := newPixivTestEnv(t, nil)
	entries := []map[string]any{rankingEntryMap(1, 0, nil), rankingEntryMap(2, 0, nil)}
	env.setRoute("/ranking.php?mode=weekly&content=illust&p=1&format=json", rankingJSON(t, entries))
	env.setRoute("/ranking.php?mode=monthly&content=illust&p=1&format=json", rankingJSON(t, entries))

	for _, testCase := range []struct {
		label   string
		wantURI string
		wantSub string
	}{
		{"#pixiv周榜", "/ranking.php?mode=weekly&content=illust&p=1&format=json", "Pixiv 插画周榜"},
		{"#p站月榜", "/ranking.php?mode=monthly&content=illust&p=1&format=json", "Pixiv 插画月榜"},
	} {
		env.sender.reset()
		before := len(env.recordedAPIURIs())
		result, err, _ := env.run(t, testCase.label, nil)
		if err != nil || result != sdk.Stop {
			t.Fatalf("%q result = %v err = %v", testCase.label, result, err)
		}
		uris := env.recordedAPIURIs()
		if len(uris) != before+1 || uris[len(uris)-1] != testCase.wantURI {
			t.Fatalf("%q api uris = %v, want %s", testCase.label, uris, testCase.wantURI)
		}
		if env.sender.imageCount() != 1 {
			t.Fatalf("%q image segments = %d, want 1 card", testCase.label, env.sender.imageCount())
		}
		html := env.renderer.lastHTML()
		if !strings.Contains(html, testCase.wantSub) || !strings.Contains(html, "· 前 2 名</div>") {
			t.Fatalf("%q card title/subtitle missing: %s", testCase.label, html)
		}
	}
}

func TestRankingThumbnailFailureShowsPlaceholder(t *testing.T) {
	env := newPixivTestEnv(t, nil)
	entries := []map[string]any{rankingEntryMap(1, 0, nil), rankingEntryMap(2, 0, nil), rankingEntryMap(3, 0, nil)}
	env.setRoute("/ranking.php?mode=daily&content=illust&p=1&format=json", rankingJSON(t, entries))
	env.failImagesContaining("rank02_thumb")

	result, err, _ := env.run(t, "#pixiv日榜", nil)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result = %v err = %v", result, err)
	}
	if env.renderer.callCount() != 1 || env.sender.imageCount() != 1 {
		t.Fatalf("partial thumb failure blocked the card: render=%d images=%d", env.renderer.callCount(), env.sender.imageCount())
	}
	html := env.renderer.lastHTML()
	if got := strings.Count(html, `class="rk-thumb rk-thumb--empty"`); got != 1 {
		t.Fatalf("placeholder thumbs = %d, want 1", got)
	}
	if got := strings.Count(html, `<img class="rk-thumb"`); got != 2 {
		t.Fatalf("rendered thumbs = %d, want 2", got)
	}
	if !strings.Contains(html, `class="ambient-cover"`) {
		t.Fatal("first successful thumbnail should drive the ambient cover")
	}

	// When every thumbnail fails the card still renders with placeholder
	// blocks, no <img> and the default crystal background.
	allFail := newPixivTestEnv(t, nil)
	allFail.setRoute("/ranking.php?mode=daily&content=illust&p=1&format=json", rankingJSON(t, entries))
	allFail.failImagesContaining("_thumb.jpg")
	if result, err, _ := allFail.run(t, "#pixiv日榜", nil); err != nil || result != sdk.Stop {
		t.Fatalf("all-fail result = %v err = %v", result, err)
	}
	if allFail.renderer.callCount() != 1 || allFail.sender.imageCount() != 1 {
		t.Fatalf("all-fail render=%d images=%d", allFail.renderer.callCount(), allFail.sender.imageCount())
	}
	allFailHTML := allFail.renderer.lastHTML()
	if strings.Contains(allFailHTML, `class="ambient-cover"`) || strings.Contains(allFailHTML, "<img") {
		t.Fatal("all-fail ranking card still rendered an <img>")
	}
	if !strings.Contains(allFailHTML, `class="oto-card"`) || !strings.Contains(allFailHTML, `class="oto-glass-wash"`) {
		t.Fatal("all-fail ranking card lost the default crystal-glass shell")
	}
	if got := strings.Count(allFailHTML, `class="rk-thumb rk-thumb--empty"`); got != 3 {
		t.Fatalf("all-fail placeholder thumbs = %d, want 3", got)
	}
}

func TestRankingAllowR18AndTextFallback(t *testing.T) {
	// allow_r18=true includes the restricted entries in the card.
	allowed := newPixivTestEnv(t, nil)
	allowed.setRoute("/ranking.php?mode=daily&content=illust&p=1&format=json", dailyRankingFixture(t))
	if result, err, _ := allowed.run(t, "#pixiv日榜", staticConfig{"allow_r18": json.RawMessage("true")}); err != nil || result != sdk.Stop {
		t.Fatalf("allowed result = %v err = %v", result, err)
	}
	allowedHTML := allowed.renderer.lastHTML()
	if !strings.Contains(allowedHTML, "榜单作品03") || !strings.Contains(allowedHTML, "榜单作品07") {
		t.Fatal("allow_r18=true ranking card still filtered restricted entries")
	}
	if got := strings.Count(allowedHTML, `class="rk-row"`); got != 10 {
		t.Fatalf("allow_r18 ranking rows = %d, want 10", got)
	}

	// A renderer failure falls back to the plain text ranking.
	env := newPixivTestEnv(t, nil)
	env.setRoute("/ranking.php?mode=daily&content=illust&p=1&format=json", dailyRankingFixture(t))
	env.renderer.err = errors.New("renderer exploded")
	result, err, _ := env.run(t, "#pixiv日榜", nil)
	if err != nil || result != sdk.Stop {
		t.Fatalf("fallback result = %v err = %v", result, err)
	}
	texts := env.sender.texts()
	if len(texts) != 1 || env.sender.imageCount() != 0 {
		t.Fatalf("fallback reply = %v images=%d", texts, env.sender.imageCount())
	}
	for _, want := range []string{
		"【Pixiv 插画日榜 Top 10】",
		"01. 榜单作品01 · 画师01 · PID 1001",
		"02. 榜单作品02 · 画师02 · PID 1002",
		"04. 榜单作品04 · 画师04 · PID 1004",
		"发送 #pid <ID> 查看作品详情。",
	} {
		if !strings.Contains(texts[0], want) {
			t.Fatalf("ranking fallback missing %q:\n%s", want, texts[0])
		}
	}
	if strings.Contains(texts[0], "榜单作品03") || strings.Contains(texts[0], "榜单作品07") {
		t.Fatalf("ranking fallback leaked restricted entries:\n%s", texts[0])
	}

	// Without any renderer the same text fallback is used.
	textEnv := newPixivTestEnv(t, nil)
	textEnv.setRoute("/ranking.php?mode=daily&content=illust&p=1&format=json", rankingJSON(t, []map[string]any{rankingEntryMap(1, 0, nil)}))
	textEnv.plugin.renderer = nil
	if result, err, _ := textEnv.run(t, "#pixiv日榜", nil); err != nil || result != sdk.Stop {
		t.Fatalf("no-renderer result = %v err = %v", result, err)
	}
	if texts := textEnv.sender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "【Pixiv 插画日榜 Top 1】") {
		t.Fatalf("no-renderer ranking reply = %v", texts)
	}
}

func TestRankingErrorMapping(t *testing.T) {
	// Invalid JSON from ranking.php maps to the parse-friendly message.
	broken := newPixivTestEnv(t, nil)
	broken.setRoute("/ranking.php?mode=daily&content=illust&p=1&format=json", []byte("<html>"))
	if result, err, _ := broken.run(t, "#pixiv日榜", nil); err != nil || result != sdk.Stop {
		t.Fatalf("broken result = %v err = %v", result, err)
	}
	if texts := broken.sender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "解析") {
		t.Fatalf("broken ranking reply = %v", texts)
	}

	// A 404 (no route) maps to the not-found message.
	missing := newPixivTestEnv(t, nil)
	if result, err, _ := missing.run(t, "#pixiv月榜", nil); err != nil || result != sdk.Stop {
		t.Fatalf("missing result = %v err = %v", result, err)
	}
	if texts := missing.sender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "不存在") {
		t.Fatalf("missing ranking reply = %v", texts)
	}

	// An empty ranking is reported politely instead of rendering an empty card.
	empty := newPixivTestEnv(t, nil)
	empty.setRoute("/ranking.php?mode=daily&content=illust&p=1&format=json", rankingJSON(t, nil))
	if result, err, _ := empty.run(t, "#pixiv日榜", nil); err != nil || result != sdk.Stop {
		t.Fatalf("empty result = %v err = %v", result, err)
	}
	if texts := empty.sender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "暂无") {
		t.Fatalf("empty ranking reply = %v", texts)
	}
}
