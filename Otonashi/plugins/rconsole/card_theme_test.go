package rconsole

import (
	"html/template"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestRConsoleCardUsesCrystalGlassPoster(t *testing.T) {
	meta := videoMeta{
		BVID: "BV1xx411c7mD", Title: "测试视频", Owner: "测试UP", Desc: "测试简介",
		Duration: 3661, PubDate: time.Date(2026, 11, 20, 12, 0, 0, 0, time.Local).Unix(),
		Stats: videoStat{View: 1234, Like: 56, Danmaku: 78, Coin: 90, Favorite: 12, Share: 34, Reply: 56},
		Page:  1, Online: &onlineViewers{Total: 73, Count: 29},
	}
	data := buildCardData(meta)
	data.Cover = template.URL(liveCover(t))
	data.HasCover = true
	if data.Platform != "BILIBILI" || data.Author != "测试UP" || data.BVID != "BV1xx411c7mD" {
		t.Fatalf("card identity fields = %+v", data)
	}
	if data.PubDate != "2026.11.20 发布" || data.WebOnline != "网页端 29 人" {
		t.Fatalf("meta fields = pubdate %q, webonline %q", data.PubDate, data.WebOnline)
	}
	if data.PageLabel != "P1" || data.DurationLabel != "1:01:01" || data.WatchingText != "73 人在看" || !data.HasWatching {
		t.Fatalf("badge fields = page %q, duration %q, watching %q/%v",
			data.PageLabel, data.DurationLabel, data.WatchingText, data.HasWatching)
	}
	if !strings.Contains(data.Subtitle, "2026.11.20 发布") {
		t.Fatalf("legacy subtitle = %q", data.Subtitle)
	}
	parsed := newCardTemplate(t)
	html, err := parsed.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`class="oto-card has-ambient"`, `class="ambient-cover"`, `class="oto-glass-wash"`, `class="oto-motif"`,
		`class="cover-wrap"`, `class="cover-frame"`, `class="cover-scrim"`,
		`class="cover-badge badge-platform"`, `class="cover-badge badge-watching"`,
		`class="cover-badge badge-duration"`, `class="card-body"`, `class="header-block"`,
		`class="video-title"`, `class="meta-row"`, `class="up-pill"`, `class="up-tag"`,
		`class="meta-mono"`, `class="meta-sep"`, `class="desc-card"`, `class="desc-label"`,
		`class="desc-text"`, `class="stats-strip"`, `class="stat-cell"`, `class="stat-val"`,
		`class="stat-head"`, `class="card-footer"`, `class="footer-brand"`, `id="ready"`,
		`OTONASHI · 音无`, `BILIBILI · VIDEO`, `src="data:image/`,
		`grid-template-columns:repeat(6,minmax(0,1fr))`,
		`linear-gradient(158deg, #fcfdff 0%, #f1f6ff 52%, #e6eeff 100%)`,
		`--indigo-900: #1b244d`, `aspect-ratio: 16 / 8.2`,
		`-webkit-line-clamp: 4`,
		`>BILIBILI<`, `测试UP`, `BV1xx411c7mD`, `P1 · 1:01:01`, `2026.11.20 发布`,
		`73 人在看`, `网页端 29 人`, `测试简介`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("card HTML missing %q", want)
		}
	}
	if count := strings.Count(html, `class="stat-cell"`); count != 6 {
		t.Fatalf("stat tile count = %d, want 6", count)
	}
	if count := strings.Count(html, `class="meta-sep"`); count != 2 {
		t.Fatalf("meta separator count = %d, want 2", count)
	}
	if strings.Contains(html, `url("data:image/`) || strings.Contains(html, `class="cover-band"`) {
		t.Fatal("card still renders the cover as a backdrop or old cover band")
	}
	for _, forbidden := range []string{
		`class="backdrop"`, `class="container"`, `class="usage desc"`, `class="footer"`,
		`class="scrim-`, `class="brand-mark"`, `class="pill"`, `class="stat-panel`,
		`class="hero-banner"`, `class="card-header"`, `class="source-badge"`,
		`BILIBILI · RCONSOLE`, `by Rukawa`, `http://`, `https://`,
	} {
		if strings.Contains(html, forbidden) {
			t.Fatalf("card HTML still contains forbidden %q", forbidden)
		}
	}

	// Empty and whitespace-only descriptions omit the whole description card.
	for _, emptyDesc := range []string{"", " \n\t "} {
		meta.Desc = emptyDesc
		plain := buildCardData(meta)
		plain.Cover = template.URL(liveCover(t))
		plain.HasCover = true
		plainHTML, err := parsed.Render(plain)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(plainHTML, `class="desc-card"`) || strings.Contains(plainHTML, "暂无简介") {
			t.Fatalf("description %q still rendered the description card", emptyDesc)
		}
	}

	// A card without a cover keeps the clean crystal background and no <img>.
	blank := buildCardData(videoMeta{BVID: "BV1xx411c7mD", Title: "无封面视频", Page: 1})
	blankHTML, err := parsed.Render(blank)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(blankHTML, `class="cover-wrap"`) || strings.Contains(blankHTML, `<img`) {
		t.Fatal("no-cover card still rendered a cover frame")
	}
	if strings.Contains(blankHTML, `class="oto-card has-ambient"`) || strings.Contains(blankHTML, `class="ambient-cover"`) {
		t.Fatal("no-cover card still enabled the ambient cover backdrop")
	}
	if !strings.Contains(blankHTML, `class="oto-glass-wash"`) || !strings.Contains(blankHTML, `class="oto-motif"`) {
		t.Fatal("no-cover card lost the crystal-glass background layers")
	}
}

func TestRConsoleCardOmitsEmptyBadgesAndSeparators(t *testing.T) {
	parsed := newCardTemplate(t)
	cover := liveCover(t)

	blank := buildCardData(videoMeta{Title: "无元信息"})
	blankHTML, err := parsed.Render(blank)
	if err != nil {
		t.Fatal(err)
	}
	for _, absent := range []string{
		`class="meta-row"`, `class="badge-watching"`, `class="badge-duration"`,
		`class="stats-strip"`, `class="desc-card"`, `class="up-pill"`, `<img`,
	} {
		if strings.Contains(blankHTML, absent) {
			t.Fatalf("empty card still rendered %q", absent)
		}
	}
	if !strings.Contains(blankHTML, `BILIBILI · VIDEO`) {
		t.Fatal("empty card lost the platform footer")
	}

	onlyDuration := buildCardData(videoMeta{BVID: "BV1only", Title: "仅时长", Duration: 96})
	onlyDuration.Cover = template.URL(cover)
	onlyDuration.HasCover = true
	onlyDurationHTML, err := parsed.Render(onlyDuration)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(onlyDurationHTML, `class="meta-sep"`) || strings.Contains(onlyDurationHTML, `class="up-pill"`) {
		t.Fatal("single meta item rendered a stray pill or separator")
	}
	if !strings.Contains(onlyDurationHTML, `cover-badge badge-duration">01:36<`) {
		t.Fatal("duration-only badge missing")
	}
	if strings.Contains(onlyDurationHTML, `P1`) {
		t.Fatal("empty page label still rendered")
	}

	onlyAuthor := buildCardData(videoMeta{Title: "仅作者", Owner: "UP甲"})
	onlyAuthorHTML, err := parsed.Render(onlyAuthor)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(onlyAuthorHTML, `class="up-pill"`) || strings.Contains(onlyAuthorHTML, `class="meta-sep"`) {
		t.Fatal("author-only meta row rendered wrong")
	}
	if strings.Contains(onlyAuthorHTML, `class="badge-watching"`) || strings.Contains(onlyAuthorHTML, `class="badge-duration"`) {
		t.Fatal("no-cover card rendered cover badges")
	}

	noWeb := buildCardData(videoMeta{
		BVID: "BV1nw", Title: "在线人数测试", Owner: "UP乙",
		PubDate: time.Date(2026, 11, 20, 12, 0, 0, 0, time.Local).Unix(),
		Online:  &onlineViewers{Total: 295, Count: 0},
	})
	noWeb.Cover = template.URL(cover)
	noWeb.HasCover = true
	noWebHTML, err := parsed.Render(noWeb)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(noWebHTML, `295 人在看`) || strings.Contains(noWebHTML, `网页端`) {
		t.Fatal("zero web viewers should keep only the watching badge")
	}
	if count := strings.Count(noWebHTML, `class="meta-sep"`); count != 1 {
		t.Fatalf("BVID/PubDate separator count = %d, want 1", count)
	}
	if count := strings.Count(noWebHTML, `class="meta-mono"`); count != 2 {
		t.Fatalf("meta-mono count = %d, want BVID and PubDate only", count)
	}

	pubOnly := buildCardData(videoMeta{
		Title: "仅发布", PubDate: time.Date(2026, 11, 20, 12, 0, 0, 0, time.Local).Unix(),
		Online: &onlineViewers{Total: 12, Count: 5},
	})
	pubOnlyHTML, err := parsed.Render(pubOnly)
	if err != nil {
		t.Fatal(err)
	}
	if count := strings.Count(pubOnlyHTML, `class="meta-sep"`); count != 1 {
		t.Fatalf("pubdate/web separator count = %d, want 1", count)
	}
	if !strings.Contains(pubOnlyHTML, `2026.11.20 发布`) || !strings.Contains(pubOnlyHTML, `网页端 5 人`) {
		t.Fatal("pubdate/web meta items missing")
	}
}

func TestRConsoleCardStatsFollowAvailableMetrics(t *testing.T) {
	parsed := newCardTemplate(t)

	partial := buildCardData(videoMeta{
		Title: "部分指标",
		Stats: videoStat{View: 1234, Like: 56, Favorite: 12, Reply: 9},
	})
	if len(partial.Stats) != 4 {
		t.Fatalf("partial stats = %d, want 4", len(partial.Stats))
	}
	html, err := parsed.Render(partial)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, `grid-template-columns:repeat(4,minmax(0,1fr))`) {
		t.Fatal("partial stats grid did not use 4 columns")
	}
	if count := strings.Count(html, `class="stat-cell"`); count != 4 {
		t.Fatalf("partial stat tile count = %d, want 4", count)
	}
	for _, want := range []string{`<span>播放</span>`, `<span>点赞</span>`, `<span>收藏</span>`, `<span>评论</span>`} {
		if !strings.Contains(html, want) {
			t.Fatalf("partial stats missing %q", want)
		}
	}
	for _, absent := range []string{`<span>投币</span>`, `<span>分享</span>`} {
		if strings.Contains(html, absent) {
			t.Fatalf("partial stats rendered zero metric %q", absent)
		}
	}

	none := buildCardData(videoMeta{Title: "无指标"})
	noneHTML, err := parsed.Render(none)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(noneHTML, `class="stats-strip"`) || strings.Contains(noneHTML, `class="stat-cell"`) {
		t.Fatal("zero metrics still rendered the stats strip")
	}
}

func TestRConsoleCardEscapesUntrustedFields(t *testing.T) {
	parsed := newCardTemplate(t)
	meta := videoMeta{
		Title: "标题<script>alert(1)</script>",
		Owner: `UP<b>&"x"`,
		BVID:  "BV<script>alert(2)</script>",
		Desc:  `简介 <img src=x onerror=alert(3)> & "quoted"`,
		Stats: videoStat{View: 1, Like: 2},
	}
	data := buildCardData(meta)
	data.Cover = template.URL(liveCover(t))
	data.HasCover = true
	html, err := parsed.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{
		"<script>alert(1)</script>", "<script>alert(2)</script>", "<img src=x onerror=alert(3)>", `UP<b>`,
	} {
		if strings.Contains(html, forbidden) {
			t.Fatalf("untrusted field rendered raw: %q", forbidden)
		}
	}
	for _, want := range []string{
		`标题&lt;script&gt;alert(1)&lt;/script&gt;`,
		`UP&lt;b&gt;&amp;&#34;x&#34;`,
		`简介 &lt;img src=x onerror=alert(3)&gt; &amp; &#34;quoted&#34;`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("escaped field missing %q", want)
		}
	}
	if strings.Contains(html, "ZgotmplZ") {
		t.Fatal("html/template rejected a value")
	}
}

func TestRConsoleCardLongTitleIsNotClamped(t *testing.T) {
	parsed := newCardTemplate(t)
	longTitle := strings.Repeat("长标题测试用来确认折行高度模型", 4)
	data := buildCardData(videoMeta{Title: longTitle, Desc: "简介", Stats: videoStat{View: 1}})
	html, err := parsed.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, longTitle) {
		t.Fatal("long title was truncated in HTML")
	}
	if !strings.Contains(html, `-webkit-line-clamp: 4`) {
		t.Fatal("description card lost the four-line clamp")
	}
	if strings.Contains(html, `-webkit-line-clamp: 2`) {
		t.Fatal("title still carries an old two-line clamp")
	}
}

func newCardTemplate(t *testing.T) *sdk.HTMLTemplate {
	t.Helper()
	parsed, err := sdk.ParseHTMLTemplate("rconsole.card", string(cardHTML))
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}
