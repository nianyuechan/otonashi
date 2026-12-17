package rconsole

import (
	"context"
	"strings"
	"testing"
)

// xhhCardFixtureMeta returns the metadata used by the headless-Chrome
// calibration table below.
func xhhCardFixtureMeta() xhhMeta {
	return xhhMeta{
		Title: "小黑盒帖子：一封写给凌晨四点的信", Author: "测试盒友", Topic: "游戏专区",
		PublishTime: "2026.11.26", Summary: "这是一段简短的正文摘要。",
		URL: "https://www.xiaoheihe.cn/app/bbs/link/197821301", LinkID: "197821301",
		Stats: xhhStats{Likes: 12000, Comments: 345, Favorites: 6789},
	}
}

// TestXHHCardHeightMatchesChromiumLayout pins the viewport heights measured
// from the real xiaoheihe_card.html layout in headless Chrome (760 px viewport,
// Microsoft YaHei stack, document scale 1). Chrome reports 678.125 px with a
// cover (ceil 679) and integral heights without one; every ceiling below is
// ceil(measured), so the screenshot contains the whole card with no spare
// strip below the footer.
func TestXHHCardHeightMatchesChromiumLayout(t *testing.T) {
	meta := xhhCardFixtureMeta()
	meta.Cover = "https://imgheybox1.max-c.com/cover.jpg"
	withCover := buildXhhCardData(meta)
	if got := xhhCardHeight(withCover, true); got != 679 {
		t.Fatalf("cover card height = %d, want 679", got)
	}
	noCover := buildXhhCardData(xhhCardFixtureMeta())
	if got := xhhCardHeight(noCover, false); got != 290 {
		t.Fatalf("no-cover card height = %d, want 290", got)
	}
	// A portrait cover uses the same fixed 16:8.2 frame.
	portrait := withCover
	portrait.IsPortrait = true
	if got := xhhCardHeight(portrait, true); got != 679 {
		t.Fatalf("portrait cover height = %d, want 679", got)
	}
	// Minimal card: title + footer only.
	minimal := buildXhhCardData(xhhMeta{Title: "纯文字帖子"})
	if got := xhhCardHeight(minimal, false); got != 115 {
		t.Fatalf("minimal card height = %d, want 115", got)
	}
	// No summary block still keeps meta + stats + footer.
	noSummaryMeta := xhhCardFixtureMeta()
	noSummaryMeta.Summary = ""
	noSummary := buildXhhCardData(noSummaryMeta)
	if got := xhhCardHeight(noSummary, false); got != 224 {
		t.Fatalf("no-summary height = %d, want 224", got)
	}
	// Zeroed stats hide the stats strip.
	noStatsMeta := xhhCardFixtureMeta()
	noStatsMeta.Stats = xhhStats{}
	noStats := buildXhhCardData(noStatsMeta)
	if got := xhhCardHeight(noStats, false); got != 216 {
		t.Fatalf("no-stats height = %d, want 216", got)
	}
}

func TestXHHCardHeightFollowsTitleSummaryAndMeta(t *testing.T) {
	meta := xhhCardFixtureMeta()
	meta.Cover = "https://imgheybox1.max-c.com/cover.jpg"
	base := buildXhhCardData(meta)
	if got := xhhCardHeight(base, true); got != 679 {
		t.Fatalf("base height = %d", got)
	}

	title2 := meta
	title2.Title = "这是一个大约两行的测试帖子标题用来验证卡片标题折行时高度模型是否准确地增长"
	if got := xhhCardHeight(buildXhhCardData(title2), true); got != 713 {
		t.Fatalf("two-line title height = %d, want 713", got)
	}
	title3 := meta
	title3.Title = "这是一个非常长的测试帖子标题用来验证三行标题折行时高度模型是否准确地增长并且第四行以后会被隐藏不再继续撑高卡片高度直到结束位置"
	if got := xhhCardHeight(buildXhhCardData(title3), true); got != 747 {
		t.Fatalf("three-line title height = %d, want 747", got)
	}
	huge := meta
	huge.Title = strings.Repeat("超长标题折行保护测试", 10)
	if got := xhhCardHeight(buildXhhCardData(huge), true); got != 747 {
		t.Fatalf("clamped title height = %d, want 747 (three-line clamp)", got)
	}

	// Summary lines grow until the four-line clamp: 45 CJK glyphs fit one
	// 676 px line at 15 px, so 46 → 2 lines and 91 → 3 lines.
	twoLines := meta
	twoLines.Summary = strings.Repeat("测", 46)
	if got := xhhCardHeight(buildXhhCardData(twoLines), true); got != 703 {
		t.Fatalf("two-line summary height = %d, want 703", got)
	}
	threeLines := meta
	threeLines.Summary = strings.Repeat("测", 91)
	if got := xhhCardHeight(buildXhhCardData(threeLines), true); got != 727 {
		t.Fatalf("three-line summary height = %d, want 727", got)
	}
	hugeSummary := meta
	hugeSummary.Summary = strings.Repeat("测", 400)
	if got := xhhCardHeight(buildXhhCardData(hugeSummary), true); got != 751 {
		t.Fatalf("clamped summary height = %d, want 751 (four-line clamp)", got)
	}

	// Inline emoji tokens count as a 1.25em glyph plus 2 px margins and do not
	// change the 24 px line box.
	emoji := meta
	emoji.Summary = strings.Repeat("这是一段需要完整显示四行的摘要，用来验证底部文字不会被半行裁切。", 3) + "[cube_笑cry][cube_鳄鱼]"
	emojiData := buildXhhCardData(emoji)
	emojiData.SummaryTokens = xhhSummaryTokens(emoji.Summary, map[string]string{"[cube_笑cry]": "data:image/png;base64,AAAA"})
	if got := xhhCardHeight(emojiData, true); got != 727 {
		t.Fatalf("emoji summary height = %d, want 727", got)
	}

	// A very long author + topic wraps the meta row onto a second line (+24).
	longMeta := meta
	longMeta.Title = "标题较短"
	longMeta.Author = "这是一个超级超级长的盒子创作者名字用来把元信息行撑开并换行到第二行"
	longMeta.Topic = "一个同样很长很长的话题名称"
	if got := xhhCardHeight(buildXhhCardData(longMeta), true); got != 703 {
		t.Fatalf("wrapped meta height = %d, want 703", got)
	}
}

func TestXHHCardHeightMatchesStructureAssumptions(t *testing.T) {
	// Fixed-ratio cover contributes ceil(14 + 730*8.2/16) = 389 px.
	if got := int(xhhCoverWrapHeight() + 0.999); got != 389 {
		t.Fatalf("cover wrap height = %v", xhhCoverWrapHeight())
	}
	// The legacy constants stay aligned with the new model for the
	// four-line-summary-with-cover regression in xiaoheihe_emoji_test.go.
	if xhhCardBase+xhhTitleLineHeight+4*xhhSummaryLineHeight+xhhCoverExtra != 642 {
		t.Fatalf("legacy height constants drifted: %d",
			xhhCardBase+xhhTitleLineHeight+4*xhhSummaryLineHeight+xhhCoverExtra)
	}
}

func TestXHHCardRenderUsesMeasuredViewport(t *testing.T) {
	instance := New(Options{}).(*plugin)
	meta := xhhCardFixtureMeta()
	meta.Cover = "https://imgheybox1.max-c.com/cover.jpg"
	data := buildXhhCardData(meta)
	renderer := &optionsCaptureRenderer{image: testCardPNG(t)}
	card, err := instance.xhhCardRenderer(renderer, xhhCardHeight(data, true))
	if err != nil {
		t.Fatal(err)
	}
	if result := card.Render(context.Background(), data, "fallback"); !result.Image {
		t.Fatalf("render returned text: %#v", result)
	}
	if got := renderer.width.Load(); got != 760 {
		t.Fatalf("render width = %d, want 760", got)
	}
	if got, want := renderer.height.Load(), int64(xhhCardHeight(data, true)); got != want {
		t.Fatalf("render height = %d, want %d", got, want)
	}
}

func TestXHHCardTemplateUsesGlassDesignWithoutExternalLinks(t *testing.T) {
	template := string(xhhCardHTML)
	for _, want := range []string{
		"width: 760px", "border-radius: 28px", "opacity: 0.085", "oto-glass-wash",
		`id="ready"`, "aspect-ratio: 16 / 8.2", `class="badge badge-platform"`, `class="Text"`,
		"XIAOHEIHE · 小黑盒", "XIAOHEIHE · POST", "OTONASHI · 音无",
	} {
		if !strings.Contains(template, want) {
			t.Fatalf("xiaoheihe template missing %q", want)
		}
	}
	for _, unwanted := range []string{"http://", "https://", "<link", "<script"} {
		if strings.Contains(template, unwanted) {
			t.Fatalf("xiaoheihe template references external asset %q", unwanted)
		}
	}
}
