package pixiv

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func novelJSON(t *testing.T, overrides map[string]any) []byte {
	t.Helper()
	body := map[string]any{
		"id":             "123456",
		"title":          "雪夜列车",
		"description":    "<p>一段关于<b>雪夜</b>的短篇 &amp; 回忆</p>",
		"content":        "第一段正文[newpage]第二段正文",
		"userName":       "冬野作者",
		"userId":         "67890",
		"createDate":     "2026-01-02T03:04:05+09:00",
		"xRestrict":      0,
		"aiType":         2,
		"textCount":      4000,
		"characterCount": 4000,
		"readingTime":    7,
		"bookmarkCount":  321,
		"viewCount":      5000,
		"commentCount":   12,
		"coverUrl":       "https://i.pximg.net/c/600x600/novel-cover-master/img/2026/01/02/123456_abcdef_master1200.jpg",
		"tags": map[string]any{"tags": []map[string]any{
			{"tag": "雪", "translated_tag_name": "", "translation": map[string]string{"zh": "雪景"}},
			{"tag": "短編集", "translated_tag_name": "短篇集"},
		}},
	}
	for key, value := range overrides {
		body[key] = value
	}
	payload, err := json.Marshal(map[string]any{"error": false, "message": "", "body": body})
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func novelSeriesJSON(t *testing.T, overrides map[string]any) []byte {
	t.Helper()
	body := map[string]any{
		"id":          "98765",
		"title":       "雪国系列",
		"description": "系列简介",
		"userName":    "冬野作者",
		"userId":      "67890",
		"xRestrict":   0,
		"total":       "12",
		"tags": map[string]any{"tags": []map[string]any{
			{"tag": "旅行", "translated_tag_name": "旅行"},
		}},
	}
	for key, value := range overrides {
		body[key] = value
	}
	payload, err := json.Marshal(map[string]any{"error": false, "message": "", "body": body})
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func seriesContentsJSON(t *testing.T, count int) []byte {
	t.Helper()
	items := make([]map[string]any, 0, count)
	for index := 0; index < count; index++ {
		items = append(items, map[string]any{
			"id":             fmt.Sprintf("%d", 55501+index),
			"title":          fmt.Sprintf("第 %d 章 雪夜", index+1),
			"order":          index + 1,
			"characterCount": 1200 * (index + 1),
		})
	}
	payload, err := json.Marshal(map[string]any{"error": false, "message": "", "body": map[string]any{
		"page":           map[string]any{"page": 1},
		"seriesContents": items,
	}})
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestNovelConfigDefaultsAndClamp(t *testing.T) {
	cfg := defaultConfig()
	if !cfg.SendNovelContent || cfg.MaxNovelSegments != 3 {
		t.Fatalf("novel config defaults = %+v", cfg)
	}
	parsed := parseConfig(staticConfig{
		"send_novel_content": json.RawMessage("false"),
		"max_novel_segments": json.RawMessage("99"),
	})
	if parsed.SendNovelContent || parsed.MaxNovelSegments != 10 {
		t.Fatalf("novel config parse = %+v", parsed)
	}
	parsed = parseConfig(staticConfig{"max_novel_segments": json.RawMessage("-5")})
	if parsed.MaxNovelSegments != 1 {
		t.Fatalf("max_novel_segments low clamp = %d, want 1", parsed.MaxNovelSegments)
	}
	parsed = parseConfig(staticConfig{"send_novel_content": json.RawMessage(`"yes"`), "max_novel_segments": json.RawMessage(`"x"`)})
	if !parsed.SendNovelContent || parsed.MaxNovelSegments != 3 {
		t.Fatalf("novel config wrong-type fallback = %+v", parsed)
	}
}

func TestNovelClientParsesDetail(t *testing.T) {
	env := newPixivTestEnv(t, nil)
	env.setRoute("/ajax/novel/123456", novelJSON(t, nil))
	novel, err := env.plugin.client.fetchNovel(context.Background(), defaultConfig(), "123456")
	if err != nil {
		t.Fatal(err)
	}
	if novel.Title != "雪夜列车" || novel.UserName != "冬野作者" || novel.AIType != 2 || novel.XRestrict != 0 {
		t.Fatalf("novel = %+v", novel)
	}
	if novel.characterTotal() != 4000 || novel.readingLabel() != "7 分钟" {
		t.Fatalf("novel metrics = chars %d reading %q", novel.characterTotal(), novel.readingLabel())
	}
	if int(novel.ViewCount) != 5000 || int(novel.BookmarkCount) != 321 || int(novel.CommentCount) != 12 {
		t.Fatalf("novel stats = %+v", novel)
	}
	if !strings.Contains(novel.CoverURL, "master1200") || novel.pid("0") != "123456" {
		t.Fatalf("novel cover/pid = %q %q", novel.CoverURL, novel.pid("0"))
	}
	if len(novel.Tags.Tags) != 2 || novel.Tags.Tags[0].Translation["zh"] != "雪景" {
		t.Fatalf("novel tags = %+v", novel.Tags.Tags)
	}
	if novel.restricted() {
		t.Fatal("all-ages novel reported restricted")
	}
	_, headers := env.recordedAPI()
	if len(headers) != 1 {
		t.Fatalf("api requests = %d, want 1", len(headers))
	}
	checkPixivHeaders(t, headers[0], "")
}

func TestNovelRestrictedDetection(t *testing.T) {
	cases := []struct {
		name      string
		overrides map[string]any
		want      bool
	}{
		{"xrestrict-1", map[string]any{"xRestrict": 1}, true},
		{"xrestrict-2", map[string]any{"xRestrict": 2}, true},
		{"tag-r18", map[string]any{"tags": map[string]any{"tags": []map[string]any{{"tag": "R-18", "translated_tag_name": ""}}}}, true},
		{"tag-r18g-lower", map[string]any{"tags": map[string]any{"tags": []map[string]any{{"tag": "r-18g", "translated_tag_name": ""}}}}, true},
		{"translation-r18", map[string]any{"tags": map[string]any{"tags": []map[string]any{{"tag": "nsfw", "translation": map[string]string{"zh": "R-18"}}}}}, true},
		{"all-ages", nil, false},
	}
	for _, testCase := range cases {
		var envelope novelEnvelope
		if err := json.Unmarshal(novelJSON(t, testCase.overrides), &envelope); err != nil {
			t.Fatal(err)
		}
		var body novelBody
		if err := json.Unmarshal(envelope.Body, &body); err != nil {
			t.Fatal(err)
		}
		if got := body.restricted(); got != testCase.want {
			t.Fatalf("%s: restricted = %v, want %v", testCase.name, got, testCase.want)
		}
	}
}

func TestNovelReadingTimeFallback(t *testing.T) {
	var clock struct {
		Body novelBody `json:"body"`
	}
	// Numeric minutes.
	if err := json.Unmarshal(novelJSON(t, map[string]any{"readingTime": 3}), &clock); err != nil {
		t.Fatal(err)
	}
	if got := clock.Body.readingLabel(); got != "3 分钟" {
		t.Fatalf("numeric readingTime = %q, want 3 分钟", got)
	}
	// Pre-formatted string.
	if err := json.Unmarshal(novelJSON(t, map[string]any{"readingTime": "約 5 分"}), &clock); err != nil {
		t.Fatal(err)
	}
	if got := clock.Body.readingLabel(); got != "約 5 分" {
		t.Fatalf("string readingTime = %q", got)
	}
	// Missing readingTime derives from characterCount (~500 chars/min).
	if err := json.Unmarshal(novelJSON(t, map[string]any{"readingTime": nil, "characterCount": 1200, "textCount": 0}), &clock); err != nil {
		t.Fatal(err)
	}
	if got := clock.Body.readingLabel(); got != "约 3 分钟" {
		t.Fatalf("derived readingTime = %q, want 约 3 分钟", got)
	}
}

func TestCleanNovelContentMarkers(t *testing.T) {
	raw := "第一段文字\r\n第二行[[rb:漢字 > かんじ]]继续[newpage]第二页开始[chapter:第二章 启程]\n章节正文"
	segments := cleanNovelContent(raw)
	if len(segments) != 2 {
		t.Fatalf("segments = %d, want 2 (%v)", len(segments), segments)
	}
	if !strings.Contains(segments[0], "第一段文字\n第二行漢字继续") {
		t.Fatalf("segment[0] = %q", segments[0])
	}
	if strings.Contains(segments[0], "かんじ") || strings.Contains(segments[0], "[[rb:") {
		t.Fatalf("ruby marker leaked: %q", segments[0])
	}
	for _, want := range []string{"第二页开始", "【第二章 启程】", "章节正文"} {
		if !strings.Contains(segments[1], want) {
			t.Fatalf("segment[1] = %q, missing %q", segments[1], want)
		}
	}
	joined := strings.Join(segments, "\n")
	for _, banned := range []string{"[newpage]", "[chapter:", "[[rb:"} {
		if strings.Contains(joined, banned) {
			t.Fatalf("cleaned content still contains %q: %q", banned, joined)
		}
	}

	// Long content is cut into <= 1000 rune segments.
	long := cleanNovelContent(strings.Repeat("字", 2500))
	if len(long) != 3 {
		t.Fatalf("long segments = %d, want 3", len(long))
	}
	wantLengths := []int{1000, 1000, 500}
	for index, want := range wantLengths {
		if got := utf8.RuneCountInString(long[index]); got != want {
			t.Fatalf("long segment[%d] = %d runes, want %d", index, got, want)
		}
	}

	// A newline inside the last 40% of the window is preferred as the cut.
	boundary := strings.Repeat("甲", 900) + "\n" + strings.Repeat("乙", 200)
	pieces := cleanNovelContent(boundary)
	if len(pieces) != 2 || pieces[0] != strings.Repeat("甲", 900) || pieces[1] != strings.Repeat("乙", 200) {
		t.Fatalf("newline-preferred cut = %d pieces (first %d runes, second %d runes)",
			len(pieces), utf8.RuneCountInString(pieces[0]), utf8.RuneCountInString(pieces[1]))
	}

	// Blank-only content produces no segments; [newpage] with empty pages is skipped.
	if cleanNovelContent("  \n\t ") != nil {
		t.Fatal("blank content produced segments")
	}
	if got := cleanNovelContent("[newpage][newpage]内容[newpage]"); len(got) != 1 || got[0] != "内容" {
		t.Fatalf("empty pages = %v", got)
	}
}

func TestNovelPluginFlow(t *testing.T) {
	content := "第一页内容[newpage]第二页内容[newpage]第三页内容[newpage]第四页内容"
	env := newPixivTestEnv(t, nil)
	env.setRoute("/ajax/novel/123456", novelJSON(t, map[string]any{"content": content}))

	result, err, _ := env.run(t, "#pnid 123456", nil)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result = %v err = %v", result, err)
	}
	uris := env.recordedAPIURIs()
	if len(uris) != 1 || uris[0] != "/ajax/novel/123456" {
		t.Fatalf("api uris = %v", uris)
	}
	_, apiHeaders := env.recordedAPI()
	checkPixivHeaders(t, apiHeaders[0], "")
	imagePaths, imageHeaders := env.recordedImages()
	if len(imagePaths) != 1 || !strings.Contains(imagePaths[0], "master1200") {
		t.Fatalf("image requests = %v, want cover only", imagePaths)
	}
	if got := imageHeaders[0].Get("Cookie"); got != "" {
		t.Fatalf("cover request leaked Cookie = %q", got)
	}
	if env.renderer.callCount() != 1 {
		t.Fatalf("renderer calls = %d, want 1", env.renderer.callCount())
	}
	request := env.renderer.lastRequest()
	options := request.Options
	if options.Width != 760 || options.DeviceScaleFactor != 2 || options.WaitSelector != "#ready" ||
		options.WaitUntil != sdk.WaitDocumentStable || options.CaptureSelector != ".oto-card" || !options.OmitBackground {
		t.Fatalf("novel render options = %+v", options)
	}
	html := request.HTML
	for _, want := range []string{
		`class="oto-card has-ambient"`, `class="ambient-cover"`, `class="oto-glass-wash"`, `class="oto-motif"`,
		`class="cover-wrap"`, `class="cover-frame"`, `class="cover-badge badge-platform">PIXIV NOVEL<`,
		`class="cover-badge badge-ai">AI 生成<`,
		`class="video-title">雪夜列车</h1>`,
		`class="up-pill"`, `class="up-tag">作者<`, `冬野作者`, `NID 123456`, `2026.01.02`,
		`class="tags-row"`, `class="tag-chip">雪景<`, `class="tag-chip">短篇集<`,
		`class="desc-card"`, `class="desc-text">一段关于 雪夜 的短篇 &amp; 回忆</div>`,
		`grid-template-columns: repeat(4, minmax(0, 1fr))`,
		`<span>字数</span>`, `<span>阅读</span>`, `<span>浏览</span>`, `<span>收藏</span>`,
		`class="stat-val">4000</div>`, `class="stat-val">7 分钟</div>`,
		`class="stat-val">5000</div>`, `class="stat-val">321</div>`,
		`OTONASHI · 音无`, `PIXIV · NOVEL`, `id="ready"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("novel card HTML missing %q", want)
		}
	}
	for _, banned := range []string{"http://", "https://"} {
		if strings.Contains(html, banned) {
			t.Fatalf("novel card HTML leaks %q", banned)
		}
	}
	if env.sender.imageCount() != 1 {
		t.Fatalf("image segments = %d, want 1 novel card", env.sender.imageCount())
	}
	texts := env.sender.texts()
	if len(texts) != 4 {
		t.Fatalf("text segments = %d, want 3 segments + hint: %v", len(texts), texts)
	}
	if texts[0] != "第一页内容" || texts[1] != "第二页内容" || texts[2] != "第三页内容" {
		t.Fatalf("first three segments = %v", texts[:3])
	}
	for _, want := range []string{"已发送前 3 / 4 段", "剩余约 5 字未展示", "https://www.pixiv.net/novel/show.php?id=123456"} {
		if !strings.Contains(texts[3], want) {
			t.Fatalf("truncation hint = %q, missing %q", texts[3], want)
		}
	}
}

func TestNovelAliasesToggleAndSegmentLimit(t *testing.T) {
	content := "第一页内容[newpage]第二页内容[newpage]第三页内容[newpage]第四页内容"

	// Aliases resolve to the same novel and send_novel_content=false skips content.
	env := newPixivTestEnv(t, nil)
	env.setRoute("/ajax/novel/123456", novelJSON(t, map[string]any{"content": content}))
	for _, text := range []string{"#pixiv小说 123456", "/pnid 123456"} {
		env.sender.reset()
		before := env.renderer.callCount()
		result, err, _ := env.run(t, text, staticConfig{"send_novel_content": json.RawMessage("false")})
		if err != nil || result != sdk.Stop {
			t.Fatalf("%q: result = %v err = %v", text, result, err)
		}
		if env.renderer.callCount() != before+1 {
			t.Fatalf("%q: renderer calls = %d", text, env.renderer.callCount())
		}
		if env.sender.imageCount() != 1 || len(env.sender.texts()) != 0 {
			t.Fatalf("%q: send_novel_content=false still produced texts: images=%d texts=%v",
				text, env.sender.imageCount(), env.sender.texts())
		}
	}

	// max_novel_segments=2 sends two segments and reports the rest.
	env2 := newPixivTestEnv(t, nil)
	env2.setRoute("/ajax/novel/123456", novelJSON(t, map[string]any{"content": content}))
	if result, err, _ := env2.run(t, "#pnid 123456", staticConfig{"max_novel_segments": json.RawMessage("2")}); err != nil || result != sdk.Stop {
		t.Fatalf("max2 result = %v err = %v", result, err)
	}
	texts := env2.sender.texts()
	if len(texts) != 3 || texts[0] != "第一页内容" || texts[1] != "第二页内容" {
		t.Fatalf("max2 segments = %v", texts)
	}
	if !strings.Contains(texts[2], "已发送前 2 / 4 段") || !strings.Contains(texts[2], "剩余约 10 字未展示") {
		t.Fatalf("max2 hint = %q", texts[2])
	}

	// A limit above the page count sends every segment with no remaining hint.
	env3 := newPixivTestEnv(t, nil)
	env3.setRoute("/ajax/novel/123456", novelJSON(t, map[string]any{"content": content}))
	if result, err, _ := env3.run(t, "#pnid 123456", staticConfig{"max_novel_segments": json.RawMessage("10")}); err != nil || result != sdk.Stop {
		t.Fatalf("max10 result = %v err = %v", result, err)
	}
	if texts := env3.sender.texts(); len(texts) != 4 || texts[3] != "第四页内容" {
		t.Fatalf("max10 segments = %v", texts)
	}
}

func TestNovelR18BlockedAndAllowed(t *testing.T) {
	env := newPixivTestEnv(t, nil)
	env.setRoute("/ajax/novel/123456", novelJSON(t, map[string]any{"xRestrict": 1}))
	result, err, _ := env.run(t, "#pnid 123456", nil)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result = %v err = %v", result, err)
	}
	if texts := env.sender.texts(); len(texts) != 1 || texts[0] != r18BlockedText {
		t.Fatalf("r18 reply = %v", texts)
	}
	if env.renderer.callCount() != 0 || env.sender.imageCount() != 0 {
		t.Fatalf("r18 blocked novel rendered: render=%d images=%d", env.renderer.callCount(), env.sender.imageCount())
	}
	if imagePaths, _ := env.recordedImages(); len(imagePaths) != 0 {
		t.Fatalf("r18 blocked novel downloaded images before blocking: %v", imagePaths)
	}
	if uris := env.recordedAPIURIs(); len(uris) != 1 || uris[0] != "/ajax/novel/123456" {
		t.Fatalf("r18 blocked api uris = %v", uris)
	}

	// Tag-based R-18 is blocked the same way.
	tagEnv := newPixivTestEnv(t, nil)
	tagEnv.setRoute("/ajax/novel/123456", novelJSON(t, map[string]any{
		"tags": map[string]any{"tags": []map[string]any{{"tag": "R-18G", "translated_tag_name": ""}}},
	}))
	if result, err, _ := tagEnv.run(t, "#pnid 123456", nil); err != nil || result != sdk.Stop {
		t.Fatalf("tag r18 result = %v err = %v", result, err)
	}
	if texts := tagEnv.sender.texts(); len(texts) != 1 || texts[0] != r18BlockedText {
		t.Fatalf("tag r18 reply = %v", texts)
	}
	if tagEnv.renderer.callCount() != 0 || tagEnv.sender.imageCount() != 0 {
		t.Fatal("tag r18 novel was rendered")
	}

	// allow_r18=true lets the same novel through, card and content included.
	allowed := newPixivTestEnv(t, nil)
	allowed.setRoute("/ajax/novel/123456", novelJSON(t, map[string]any{"xRestrict": 1}))
	if result, err, _ := allowed.run(t, "#pnid 123456", staticConfig{"allow_r18": json.RawMessage("true")}); err != nil || result != sdk.Stop {
		t.Fatalf("allowed result = %v err = %v", result, err)
	}
	if allowed.renderer.callCount() != 1 || allowed.sender.imageCount() != 1 || len(allowed.sender.texts()) != 2 {
		t.Fatalf("allowed render=%d images=%d texts=%v", allowed.renderer.callCount(), allowed.sender.imageCount(), allowed.sender.texts())
	}
}

func TestNovelSeriesFlow(t *testing.T) {
	env := newPixivTestEnv(t, nil)
	env.setRoute("/ajax/novel/series/98765", novelSeriesJSON(t, nil))
	env.setRoute("/ajax/novel/series_content/98765?limit=10&last_order=0&order_by=asc", seriesContentsJSON(t, 3))

	result, err, _ := env.run(t, "#pns 98765", nil)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result = %v err = %v", result, err)
	}
	uris := env.recordedAPIURIs()
	if len(uris) != 2 || uris[0] != "/ajax/novel/series/98765" ||
		uris[1] != "/ajax/novel/series_content/98765?limit=10&last_order=0&order_by=asc" {
		t.Fatalf("series api uris = %v", uris)
	}
	texts := env.sender.texts()
	if len(texts) != 1 {
		t.Fatalf("series replies = %v", texts)
	}
	for _, want := range []string{
		"【Pixiv 小说系列】雪国系列", "作者：冬野作者", "总篇数：12 篇", "简介：系列简介",
		"目录（前 3 篇）：",
		"01. 第 1 章 雪夜（1200 字） #pnid 55501",
		"02. 第 2 章 雪夜（2400 字） #pnid 55502",
		"03. 第 3 章 雪夜（3600 字） #pnid 55503",
		"发送 #pnid <ID>", "https://www.pixiv.net/novel/series/98765",
	} {
		if !strings.Contains(texts[0], want) {
			t.Fatalf("series reply missing %q:\n%s", want, texts[0])
		}
	}
	if env.renderer.callCount() != 0 || env.sender.imageCount() != 0 {
		t.Fatalf("series should be a text directory: render=%d images=%d", env.renderer.callCount(), env.sender.imageCount())
	}

	// The alias also works.
	aliasEnv := newPixivTestEnv(t, nil)
	aliasEnv.setRoute("/ajax/novel/series/98765", novelSeriesJSON(t, nil))
	aliasEnv.setRoute("/ajax/novel/series_content/98765?limit=10&last_order=0&order_by=asc", seriesContentsJSON(t, 1))
	if result, err, _ := aliasEnv.run(t, "#pixiv小说系列 98765", nil); err != nil || result != sdk.Stop {
		t.Fatalf("alias result = %v err = %v", result, err)
	}
	if texts := aliasEnv.sender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "雪国系列") {
		t.Fatalf("alias reply = %v", texts)
	}
}

func TestNovelSeriesR18BlockedAndAllowed(t *testing.T) {
	for _, testCase := range []struct {
		name      string
		overrides map[string]any
	}{
		{"xrestrict", map[string]any{"xRestrict": 1}},
		{"tag", map[string]any{"tags": []any{"R-18"}}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			env := newPixivTestEnv(t, nil)
			env.setRoute("/ajax/novel/series/98765", novelSeriesJSON(t, testCase.overrides))
			env.setRoute("/ajax/novel/series_content/98765?limit=10&last_order=0&order_by=asc", seriesContentsJSON(t, 3))
			result, err, _ := env.run(t, "#pns 98765", nil)
			if err != nil || result != sdk.Stop {
				t.Fatalf("result = %v err = %v", result, err)
			}
			if texts := env.sender.texts(); len(texts) != 1 || texts[0] != r18BlockedText {
				t.Fatalf("series r18 reply = %v", texts)
			}
			// The content listing must not be requested after the block.
			if uris := env.recordedAPIURIs(); len(uris) != 1 || uris[0] != "/ajax/novel/series/98765" {
				t.Fatalf("series r18 api uris = %v", uris)
			}
		})
	}

	allowed := newPixivTestEnv(t, nil)
	allowed.setRoute("/ajax/novel/series/98765", novelSeriesJSON(t, map[string]any{"xRestrict": 1}))
	allowed.setRoute("/ajax/novel/series_content/98765?limit=10&last_order=0&order_by=asc", seriesContentsJSON(t, 2))
	if result, err, _ := allowed.run(t, "#pns 98765", staticConfig{"allow_r18": json.RawMessage("true")}); err != nil || result != sdk.Stop {
		t.Fatalf("allowed result = %v err = %v", result, err)
	}
	if texts := allowed.sender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "雪国系列") {
		t.Fatalf("allowed series reply = %v", texts)
	}
}

func TestNovelLinkAutoParse(t *testing.T) {
	// show.php?id= link with surrounding text.
	env := newPixivTestEnv(t, nil)
	env.setRoute("/ajax/novel/123456", novelJSON(t, nil))
	result, err, _ := env.run(t, "推荐 https://www.pixiv.net/novel/show.php?id=123456 这部", staticConfig{"send_novel_content": json.RawMessage("false")})
	if err != nil || result != sdk.Stop {
		t.Fatalf("novel link result = %v err = %v", result, err)
	}
	if uris := env.recordedAPIURIs(); len(uris) != 1 || uris[0] != "/ajax/novel/123456" {
		t.Fatalf("novel link api uris = %v", uris)
	}
	if env.renderer.callCount() != 1 || env.sender.imageCount() != 1 {
		t.Fatalf("novel link render=%d images=%d", env.renderer.callCount(), env.sender.imageCount())
	}

	// Extra query parameters before id= are accepted.
	extraEnv := newPixivTestEnv(t, nil)
	extraEnv.setRoute("/ajax/novel/123456", novelJSON(t, nil))
	if result, err, _ := extraEnv.run(t, "https://www.pixiv.net/novel/show.php?lang=zh&id=123456", staticConfig{"send_novel_content": json.RawMessage("false")}); err != nil || result != sdk.Stop {
		t.Fatalf("extra query link result = %v err = %v", result, err)
	}
	if uris := extraEnv.recordedAPIURIs(); len(uris) != 1 || uris[0] != "/ajax/novel/123456" {
		t.Fatalf("extra query api uris = %v", uris)
	}

	// Novel series link.
	seriesEnv := newPixivTestEnv(t, nil)
	seriesEnv.setRoute("/ajax/novel/series/98765", novelSeriesJSON(t, nil))
	seriesEnv.setRoute("/ajax/novel/series_content/98765?limit=10&last_order=0&order_by=asc", seriesContentsJSON(t, 2))
	result, err, _ = seriesEnv.run(t, "https://www.pixiv.net/novel/series/98765", nil)
	if err != nil || result != sdk.Stop {
		t.Fatalf("series link result = %v err = %v", result, err)
	}
	if texts := seriesEnv.sender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "雪国系列") {
		t.Fatalf("series link reply = %v", texts)
	}

	// auto_parse_links=false leaves both links to the next plugin.
	disabledEnv := newPixivTestEnv(t, nil)
	for _, text := range []string{
		"https://www.pixiv.net/novel/show.php?id=123456",
		"https://www.pixiv.net/novel/series/98765",
	} {
		result, err, _ := disabledEnv.run(t, text, staticConfig{"auto_parse_links": json.RawMessage("false")})
		if err != nil || result != sdk.Next {
			t.Fatalf("%q with auto_parse_links=false result = %v err = %v", text, result, err)
		}
	}
	if uris := disabledEnv.recordedAPIURIs(); len(uris) != 0 {
		t.Fatalf("auto_parse_links=false still called %v", uris)
	}

	// Foreign links are ignored entirely.
	foreignEnv := newPixivTestEnv(t, nil)
	if result, _, _ := foreignEnv.run(t, "https://example.com/novel/show.php?id=123456", nil); result != sdk.Next {
		t.Fatalf("foreign novel link result = %v", result)
	}
	if uris := foreignEnv.recordedAPIURIs(); len(uris) != 0 {
		t.Fatalf("foreign novel link called %v", uris)
	}
}

func TestNovelClientErrorMapping(t *testing.T) {
	// 404 -> not-found message.
	notFoundEnv := newPixivTestEnv(t, nil)
	result, err, _ := notFoundEnv.run(t, "#pnid 999999", nil)
	if err != nil || result != sdk.Stop {
		t.Fatalf("404 result = %v err = %v", result, err)
	}
	if texts := notFoundEnv.sender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "不存在") {
		t.Fatalf("404 reply = %v", texts)
	}

	// Invalid JSON -> parse-friendly message.
	brokenEnv := newPixivTestEnv(t, nil)
	brokenEnv.setRoute("/ajax/novel/777", []byte("{broken"))
	if result, err, _ := brokenEnv.run(t, "#pnid 777", nil); err != nil || result != sdk.Stop {
		t.Fatalf("broken result = %v err = %v", result, err)
	}
	if texts := brokenEnv.sender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "解析") {
		t.Fatalf("broken reply = %v", texts)
	}

	// error:true envelope -> not-found message.
	errorEnv := newPixivTestEnv(t, nil)
	errorEnv.setRoute("/ajax/novel/888", []byte(`{"error":true,"message":"not found","body":null}`))
	if result, err, _ := errorEnv.run(t, "#pnid 888", nil); err != nil || result != sdk.Stop {
		t.Fatalf("error-flag result = %v err = %v", result, err)
	}
	if texts := errorEnv.sender.texts(); len(texts) != 1 || !strings.Contains(texts[0], "不存在") {
		t.Fatalf("error-flag reply = %v", texts)
	}
}
