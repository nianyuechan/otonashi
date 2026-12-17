package rconsole

import (
	"bytes"
	"encoding/base64"
	"html/template"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// xhsCardFixtureMeta builds the baseline Xiaohongshu metadata used by the
// calibrated height assertions: landscape cover, one-line title, author pill
// and published date on one meta row, a short summary and all four counters.
func xhsCardFixtureMeta() xhsMeta {
	return xhsMeta{
		NoteID:      xhsTestNoteID,
		NoteType:    "normal",
		Title:       "在泉州老巷子里收集的蓝色夏天",
		Desc:        "今天的风很轻。沿着西街慢慢走，记录三个喜欢的角落。#泉州[话题]# #手账[话题]# 还有一点点晚霞。",
		Author:      "海风手账屋",
		PublishTime: "2024.07.03",
		Cover:       "https://sns-webpic-qc.xhscdn.com/one.jpg",
		Images:      []string{"https://sns-webpic-qc.xhscdn.com/one.jpg", "https://sns-webpic-qc.xhscdn.com/two.jpg"},
		Stats: xhsStats{
			Likes: 128_000, Favorites: 9_870, Comments: 1_260, Shares: 88,
		},
	}
}

func xhsCardFixtureData(t *testing.T) xhsCardData {
	t.Helper()
	data := buildXhsCardData(xhsCardFixtureMeta())
	data.Cover = template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(xhsCalibrationPNG(t, 640, 360)))
	data.HasCover = true
	return data
}

func xhsCalibrationPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			picture.SetRGBA(x, y, color.RGBA{R: uint8(80 + x*120/width), G: uint8(120 + y*100/height), B: 220, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// TestXhsCardHeightMatchesChromiumLayout pins the viewport ceilings measured
// from the real xiaohongshu_card.html layout in headless Chrome (760 px
// viewport, Microsoft YaHei stack, device scale factor 1). Raw .oto-card
// heights measured in Chrome and the model ceilings:
//
//	full-landscape    682.4375 -> 683   full-portrait     682.4375 -> 683
//	no-cover          294.3125 -> 295   two-line-title    716.7500 -> 717
//	three-line-title  751.0625 -> 752   wrapping-meta     705.4375 -> 706
//	no-summary        599.4375 -> 600   clamped-summary   751.4375 -> 752
//	published-only    743.0625 -> 744   no-meta           648.4375 -> 649
//
// Sub-box measurements also matched exactly: cover-frame 374.125, title line
// 34.3125/line, author pill 25, published-only meta line 17, summary block
// 69 + 23/line (4-line clamp 138), stats strip 60, footer 15.
func TestXhsCardHeightMatchesChromiumLayout(t *testing.T) {
	base := buildXhsCardData(xhsCardFixtureMeta())
	base.HasCover = true
	if got := xhsCardHeight(base); got != 683 {
		t.Fatalf("full landscape height = %d, want 683", got)
	}
	if layout := xhsCardLayoutFromData(base); layout.TitleLines != 1 || layout.MetaRows != 1 || layout.SummaryLines != 1 || !layout.HasCover {
		t.Fatalf("full landscape layout = %+v", layout)
	}

	portrait := base
	portrait.IsPortrait = true
	if got := xhsCardHeight(portrait); got != 683 {
		t.Fatalf("full portrait height = %d, want 683", got)
	}

	noCover := base
	noCover.HasCover = false
	if got := xhsCardHeight(noCover); got != 295 {
		t.Fatalf("no-cover height = %d, want 295", got)
	}

	twoLine := base
	twoLine.Title = "在泉州老巷子里收集的蓝色夏天并把它写进一本很长很长的手账里和海边晚风"
	if got := xhsCardHeight(twoLine); got != 717 {
		t.Fatalf("two-line title height = %d, want 717", got)
	}

	threeLine := base
	threeLine.Title = "在泉州老巷子里收集的蓝色夏天并把它写进一本很长很长的手账里还要加上海边晚风和街角的蓝色招牌与咖啡香以及夜晚的灯光与海风声音和朋友的合影与明信片"
	if got := xhsCardHeight(threeLine); got != 752 {
		t.Fatalf("three-line title height = %d, want 752", got)
	}

	wrapping := base
	wrapping.Author = strings.Repeat("非常长名字的小红书创作者工作室", 4)
	if layout := xhsCardLayoutFromData(wrapping); layout.MetaRows != 2 {
		t.Fatalf("wrapping meta rows = %d, want 2", layout.MetaRows)
	}
	if got := xhsCardHeight(wrapping); got != 706 {
		t.Fatalf("wrapping meta height = %d, want 706", got)
	}

	noSummary := base
	noSummary.Summary = ""
	if got := xhsCardHeight(noSummary); got != 600 {
		t.Fatalf("no-summary height = %d, want 600", got)
	}

	clampedSummary := base
	clampedSummary.Summary = strings.Repeat("很长的简介内容用来确认最多四行截断。", 30)
	if layout := xhsCardLayoutFromData(clampedSummary); layout.SummaryLines != xhsSummaryMaxLines {
		t.Fatalf("clamped summary lines = %d, want %d", layout.SummaryLines, xhsSummaryMaxLines)
	}
	if got := xhsCardHeight(clampedSummary); got != 752 {
		t.Fatalf("clamped summary height = %d, want 752", got)
	}

	publishedOnly := base
	publishedOnly.Author = ""
	publishedOnly.Title = "超长标题折行保护测试超长标题折行保护测试超长标题折行保护测试超长标题折行保护测试超长标题折行保护测试超长标题折行保护测试"
	if layout := xhsCardLayoutFromData(publishedOnly); layout.TitleLines != xhsTitleMaxLines || layout.MetaRows != 1 {
		t.Fatalf("published-only layout = %+v", layout)
	}
	if got := xhsCardHeight(publishedOnly); got != 744 {
		t.Fatalf("published-only height = %d, want 744", got)
	}

	noMeta := base
	noMeta.Author = ""
	noMeta.Published = ""
	if layout := xhsCardLayoutFromData(noMeta); layout.HasMeta {
		t.Fatalf("no-meta layout = %+v", layout)
	}
	if got := xhsCardHeight(noMeta); got != 649 {
		t.Fatalf("no-meta height = %d, want 649", got)
	}

	// Calibrated sub-box arithmetic used by the height sum.
	if got := xhsCardPillHeight(); got != 25 {
		t.Fatalf("author pill height = %v, want 25", got)
	}
	if got := xhsCardSummaryHeight(4); got != 138 {
		t.Fatalf("four-line summary block = %v, want 138", got)
	}
	if got := biliCardStatsStripHeight(); got != 60 {
		t.Fatalf("stats strip height = %v, want 60", got)
	}
	if got := xhsFooterHeight; got != 15 {
		t.Fatalf("footer height = %v, want 15", got)
	}
	if got := biliCardCoverWrapHeight(); got < 388.125-1e-9 || got > 388.125+1e-9 {
		t.Fatalf("cover wrap height = %v, want 388.125", got)
	}
}

func TestXhsCardHeightFollowsContent(t *testing.T) {
	base := xhsCardFixtureData(t)
	baseLayout := xhsCardLayoutFromData(base)
	if baseLayout.TitleLines != 1 || !baseLayout.HasMeta || baseLayout.MetaRows != 1 ||
		!baseLayout.HasSummary || baseLayout.SummaryLines != 1 || !baseLayout.HasCover {
		t.Fatalf("base layout = %+v", baseLayout)
	}
	baseHeight := xhsCardHeight(base)
	if baseHeight != baseLayout.Height() {
		t.Fatalf("height helper drift: %d != %d", baseHeight, baseLayout.Height())
	}

	// Two- and three-line titles add one title line each; a fourth line is
	// clamped by the three-line box and stops growing the card.
	twoLine := base
	twoLine.Title = "在泉州老巷子里收集的蓝色夏天并把它写进一本很长很长的手账里和海边晚风"
	twoLayout := xhsCardLayoutFromData(twoLine)
	if twoLayout.TitleLines != 2 {
		t.Fatalf("two-line title lines = %d, want 2", twoLayout.TitleLines)
	}
	if got, want := xhsCardHeight(twoLine), baseHeight+34; got != want {
		t.Fatalf("two-line title height = %d, want %d", got, want)
	}
	threeLine := base
	threeLine.Title = "在泉州老巷子里收集的蓝色夏天并把它写进一本很长很长的手账里还要加上海边晚风和街角的蓝色招牌与咖啡香以及夜晚的灯光与海风声音和朋友的合影与明信片"
	threeLayout := xhsCardLayoutFromData(threeLine)
	if threeLayout.TitleLines != 3 {
		t.Fatalf("three-line title lines = %d, want 3", threeLayout.TitleLines)
	}
	if got := xhsCardHeight(threeLine); got <= xhsCardHeight(twoLine) {
		t.Fatalf("three-line height = %d, want greater than two-line %d", got, xhsCardHeight(twoLine))
	}
	huge := base
	huge.Title = strings.Repeat("超长标题折行保护测试", 20)
	hugeLayout := xhsCardLayoutFromData(huge)
	if hugeLayout.TitleLines != xhsTitleMaxLines {
		t.Fatalf("clamped title lines = %d, want %d", hugeLayout.TitleLines, xhsTitleMaxLines)
	}
	threeClamp := threeLine
	threeClamp.Title = huge.Title
	if xhsCardHeight(threeClamp) != xhsCardHeight(huge) {
		t.Fatal("title longer than the clamp still grew the card")
	}

	// A really long author wraps the flex meta row and grows the height by one
	// meta row plus the 6 px row gap.
	wrapping := base
	wrapping.Author = strings.Repeat("非常长名字的小红书创作者工作室", 4)
	wrappingLayout := xhsCardLayoutFromData(wrapping)
	if wrappingLayout.MetaRows < 2 {
		t.Fatalf("wrapping meta rows = %d, want >= 2 (height=%v)", wrappingLayout.MetaRows, wrappingLayout.MetaHeight)
	}
	if got := xhsCardHeight(wrapping); got <= baseHeight {
		t.Fatalf("wrapped meta height = %d, want greater than %d", got, baseHeight)
	}

	// Summary grows with lines until the four-line clamp, then stops. The base
	// fixture summary already wraps to one line; a two-line summary adds one
	// 23 px line to the frosted block.
	if baseLayout.SummaryLines != 1 {
		t.Fatalf("base summary lines = %d, want 1", baseLayout.SummaryLines)
	}
	twoLineSummary := base
	twoLineSummary.Summary = "今天的风很轻。沿着西街慢慢走，记录三个喜欢的角落。#泉州[话题]# #手账[话题]# 还有一点点晚霞，以及街角咖啡店的蓝色招牌与一只正在晒太阳的橘猫。"
	if layout := xhsCardLayoutFromData(twoLineSummary); layout.SummaryLines != 2 {
		t.Fatalf("two-line summary lines = %d, want 2", layout.SummaryLines)
	}
	if got, want := xhsCardHeight(twoLineSummary), baseHeight+23; got != want {
		t.Fatalf("two-line summary height = %d, want %d", got, want)
	}
	hugeSummary := base
	hugeSummary.Summary = strings.Repeat("很长的简介内容用来确认最多四行截断。", 30)
	hugeSummaryLayout := xhsCardLayoutFromData(hugeSummary)
	if hugeSummaryLayout.SummaryLines != xhsSummaryMaxLines {
		t.Fatalf("clamped summary lines = %d, want %d", hugeSummaryLayout.SummaryLines, xhsSummaryMaxLines)
	}
	longer := hugeSummary
	longer.Summary += "再多写一些内容也不会继续变高。"
	if xhsCardHeight(longer) != xhsCardHeight(hugeSummary) {
		t.Fatal("summary longer than the clamp still grew the card")
	}

	// Empty summary drops the frosted block entirely.
	noSummary := base
	noSummary.Summary = ""
	noSummaryLayout := xhsCardLayoutFromData(noSummary)
	if noSummaryLayout.HasSummary {
		t.Fatal("empty summary claimed a summary block")
	}
	summaryBlockHeight := xhsCardSummaryHeight(baseLayout.SummaryLines)
	if got := xhsCardHeight(noSummary); got != baseHeight-int(summaryBlockHeight)-14 {
		t.Fatalf("no-summary height = %d, want %d (block %v + flex gap)", got, baseHeight-int(summaryBlockHeight)-14, summaryBlockHeight)
	}

	// Empty author and published omit the whole meta row.
	noMeta := base
	noMeta.Author = ""
	noMeta.Published = ""
	noMetaLayout := xhsCardLayoutFromData(noMeta)
	if noMetaLayout.HasMeta {
		t.Fatal("empty meta still claimed a meta row")
	}
	if got := xhsCardHeight(noMeta); got >= baseHeight {
		t.Fatalf("no-meta height = %d, want less than %d", got, baseHeight)
	}
	// Published-only meta renders a single text line without the pill height.
	publishedOnly := base
	publishedOnly.Author = ""
	publishedOnlyLayout := xhsCardLayoutFromData(publishedOnly)
	if !publishedOnlyLayout.HasMeta || publishedOnlyLayout.MetaRows != 1 {
		t.Fatalf("published-only layout = %+v", publishedOnlyLayout)
	}
}

// TestXhsCardCalibrationFixturesExport writes deterministic measurement pages
// for headless Chrome calibration when XHS_CARD_CALIBRATION_DIR is set. Each
// page renders the real template and appends a synchronous script that records
// element bounding boxes into a <pre id="measure-report"> node.
func TestXhsCardCalibrationFixturesExport(t *testing.T) {
	dir := strings.TrimSpace(os.Getenv("XHS_CARD_CALIBRATION_DIR"))
	if dir == "" {
		t.Skip("set XHS_CARD_CALIBRATION_DIR to export Xiaohongshu measurement pages")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	instance := newXhsTestPlugin(t, nil, nil)
	landscape := base64.StdEncoding.EncodeToString(xhsCalibrationPNG(t, 640, 360))
	portrait := base64.StdEncoding.EncodeToString(xhsCalibrationPNG(t, 360, 640))

	baseData := buildXhsCardData(xhsCardFixtureMeta())
	baseData.Cover = template.URL("data:image/png;base64," + landscape)
	baseData.HasCover = true

	scenarios := map[string]xhsCardData{}
	scenarios["full-landscape"] = baseData

	portraitData := baseData
	portraitData.IsPortrait = true
	portraitData.Cover = template.URL("data:image/png;base64," + portrait)
	scenarios["full-portrait"] = portraitData

	noCover := baseData
	noCover.HasCover = false
	noCover.Cover = ""
	scenarios["no-cover"] = noCover

	twoLine := baseData
	twoLine.Title = "在泉州老巷子里收集的蓝色夏天并把它写进一本很长很长的手账里和海边晚风"
	scenarios["two-line-title"] = twoLine

	threeLine := baseData
	threeLine.Title = "在泉州老巷子里收集的蓝色夏天并把它写进一本很长很长的手账里还要加上海边晚风和街角的蓝色招牌与咖啡香以及夜晚的灯光与海风声音和朋友的合影与明信片"
	scenarios["three-line-title"] = threeLine

	wrapping := baseData
	wrapping.Author = strings.Repeat("非常长名字的小红书创作者工作室", 4)
	scenarios["wrapping-meta"] = wrapping

	noSummary := baseData
	noSummary.Summary = ""
	scenarios["no-summary"] = noSummary

	oneLineSummary := baseData
	oneLineSummary.Summary = "只有一行简介。"
	scenarios["one-line-summary"] = oneLineSummary

	fourLineSummary := baseData
	fourLineSummary.Summary = strings.Repeat("很长的简介内容用来确认最多四行截断。", 30)
	scenarios["clamped-summary"] = fourLineSummary

	publishedOnly := baseData
	publishedOnly.Author = ""
	scenarios["published-only"] = publishedOnly

	publishedOnly.Title = "超长标题折行保护测试超长标题折行保护测试超长标题折行保护测试超长标题折行保护测试超长标题折行保护测试超长标题折行保护测试"
	scenarios["published-only"] = publishedOnly

	noMeta := baseData
	noMeta.Author = ""
	noMeta.Published = ""
	scenarios["no-meta"] = noMeta

	measurementScript := `<script>
(function () {
  function rect(selector) {
    var element = document.querySelector(selector);
    if (!element) { return null; }
    var r = element.getBoundingClientRect();
    return { top: r.top, bottom: r.bottom, left: r.left, right: r.right, width: r.width, height: r.height };
  }
  function styleOf(selector, property) {
    var element = document.querySelector(selector);
    return element ? getComputedStyle(element)[property] : null;
  }
  var report = {
    innerWidth: window.innerWidth,
    innerHeight: window.innerHeight,
    scrollHeight: document.documentElement.scrollHeight,
    scrollWidth: document.documentElement.scrollWidth,
    card: rect('.oto-card'),
    coverWrap: rect('.cover-wrap'),
    coverFrame: rect('.cover-frame'),
    body: rect('.card-body'),
    header: rect('.header-block'),
    title: rect('.note-title'),
    titleLineHeight: styleOf('.note-title', 'lineHeight'),
    meta: rect('.meta-row'),
    authorPill: rect('.author-pill'),
    summary: rect('.summary-card'),
    summaryText: rect('.summary-text'),
    summaryLineHeight: styleOf('.summary-text', 'lineHeight'),
    stats: rect('.stats-strip'),
    statCell: rect('.stat-cell'),
    footer: rect('.card-footer'),
    footerLineHeight: styleOf('.card-footer', 'lineHeight')
  };
  var pre = document.createElement('pre');
  pre.id = 'measure-report';
  pre.textContent = JSON.stringify(report);
  document.body.appendChild(pre);
})();
</script>`

	for name, data := range scenarios {
		page, err := instance.xhsTemplate.Render(data)
		if err != nil {
			t.Fatalf("%s: render template: %v", name, err)
		}
		page = strings.Replace(page, "</body>", measurementScript+"\n</body>", 1)
		if err := os.WriteFile(filepath.Join(dir, name+".html"), []byte(page), 0o644); err != nil {
			t.Fatal(err)
		}
		layout := xhsCardLayoutFromData(data)
		t.Logf("%s model=%d layout=%+v", name, layout.Height(), layout)
	}
}
