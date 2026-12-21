package rconsole

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// optionsCaptureRenderer records the viewport a card render request actually
// used, so the measured height is proven to reach the render service.
type optionsCaptureRenderer struct {
	image  []byte
	width  atomic.Int64
	height atomic.Int64
}

func (r *optionsCaptureRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	r.width.Store(int64(request.Options.Width))
	r.height.Store(int64(request.Options.Height))
	return sdk.RenderImage{Data: append([]byte(nil), r.image...), Width: 4, Height: 4}, nil
}

func (r *optionsCaptureRenderer) RenderWithFallback(ctx context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	image, _ := r.Render(ctx, request)
	return sdk.RenderOutcome{Image: &image}
}

func cardHeightFixtureMeta() videoMeta {
	return videoMeta{
		BVID: "BV1ftaJ6qE7X", Title: "把今天的风，装进一只透明的玻璃瓶里", Owner: "夜航手账",
		Desc: "一段关于城市夜色、晚风与回家路的记录。", Duration: 754,
		PubDate: time.Date(2026, 11, 20, 12, 0, 0, 0, time.Local).Unix(), Page: 1,
		Stats:  videoStat{View: 128_000, Like: 9_870, Coin: 742, Favorite: 2_310, Share: 88, Reply: 36},
		Online: &onlineViewers{Total: 73, Count: 29},
	}
}

func TestBiliCardHeightMatchesChromiumLayout(t *testing.T) {
	// These four ceilings were measured from the actual card.html layout in
	// headless Chromium (760 px viewport, Microsoft YaHei stack). The height
	// model must keep the full footer inside the viewport without leaving a
	// spare strip below the card.
	full := buildCardData(cardHeightFixtureMeta())
	full.HasCover = true
	if got := biliCardHeight(full); got != 698 {
		t.Fatalf("full card height = %d, want 698", got)
	}
	noDesc := full
	noDesc.HasDesc = false
	noDesc.Desc = ""
	if got := biliCardHeight(noDesc); got != 612 {
		t.Fatalf("no-desc card height = %d, want 612", got)
	}
	noCover := full
	noCover.HasCover = false
	if got := biliCardHeight(noCover); got != 310 {
		t.Fatalf("no-cover card height = %d, want 310", got)
	}
	minimal := buildCardData(videoMeta{Title: "无封面视频"})
	if got := biliCardHeight(minimal); got != 116 {
		t.Fatalf("minimal card height = %d, want 116", got)
	}
}

func TestBiliCardHeightFollowsTitleAndDesc(t *testing.T) {
	short := buildCardData(cardHeightFixtureMeta())
	short.HasCover = true
	baseLayout := biliCardLayoutFromData(short)
	base := biliCardHeight(short)
	if base != baseLayout.Height() {
		t.Fatalf("height helper drift: %d != %d", base, baseLayout.Height())
	}
	if baseLayout.TitleLines != 1 || baseLayout.DescLines != 1 || !baseLayout.HasStats || !baseLayout.HasMeta || !baseLayout.HasCover {
		t.Fatalf("base layout = %+v", baseLayout)
	}

	longTitleMeta := cardHeightFixtureMeta()
	longTitleMeta.Title = "这是一个非常非常长的测试视频标题用来确认标题折行时卡片高度会跟着增长"
	longTitle := buildCardData(longTitleMeta)
	longTitle.HasCover = true
	longTitleLayout := biliCardLayoutFromData(longTitle)
	if longTitleLayout.TitleLines != 2 {
		t.Fatalf("long title lines = %d, want 2", longTitleLayout.TitleLines)
	}
	if got, want := biliCardHeight(longTitle), longTitleLayout.Height(); got != want {
		t.Fatalf("two-line title height = %d, want %d", got, want)
	}
	if got := biliCardHeight(longTitle); got <= base {
		t.Fatalf("two-line title height = %d, want greater than one-line %d", got, base)
	}

	// A normal long owner still fits on one meta row and does not grow height.
	longOwnerMeta := cardHeightFixtureMeta()
	longOwnerMeta.Owner = "超级无敌长名字的UP主工作室"
	longOwnerMeta.Online = &onlineViewers{Total: 1200, Count: 360}
	longOwner := buildCardData(longOwnerMeta)
	longOwner.HasCover = true
	if got := biliCardHeight(longOwner); got != base {
		t.Fatalf("normal long owner height = %d, want %d", got, base)
	}

	// A really long owner wraps the flex meta row and adds its row height.
	wrappingOwnerMeta := cardHeightFixtureMeta()
	wrappingOwnerMeta.Owner = fmt.Sprintf("%s%s%s%s", "非常长名字的创作者工作室", "非常长名字的创作者工作室", "非常长名字的创作者工作室", "非常长名字的创作者工作室")
	wrappingOwner := buildCardData(wrappingOwnerMeta)
	wrappingOwner.HasCover = true
	wrappingLayout := biliCardLayoutFromData(wrappingOwner)
	if wrappingLayout.MetaHeight <= baseLayout.MetaHeight {
		t.Fatalf("wrapping owner meta height = %v, want > %v", wrappingLayout.MetaHeight, baseLayout.MetaHeight)
	}

	// Description text grows with lines until the four-line clamp, then stops.
	shortDesc := buildCardData(cardHeightFixtureMeta())
	shortDesc.HasCover = true
	twoLineMeta := cardHeightFixtureMeta()
	twoLineMeta.Desc = "这是一段会折成两行的视频简介内容用来确认简介卡片能正确增长高度并在四行处截断而不是无限撑高整张卡片"
	twoLine := buildCardData(twoLineMeta)
	twoLine.HasCover = true
	twoLineLayout := biliCardLayoutFromData(twoLine)
	if twoLineLayout.DescLines < 2 || twoLineLayout.DescLines > biliDescMaxLines {
		t.Fatalf("two-line desc lines = %d", twoLineLayout.DescLines)
	}
	if twoLineLayout.Height() <= biliCardLayoutFromData(shortDesc).Height() {
		t.Fatal("longer description did not grow the card")
	}
	hugeMeta := cardHeightFixtureMeta()
	hugeMeta.Desc = ""
	for index := 0; index < 30; index++ {
		hugeMeta.Desc += "很长的简介内容用来确认最多四行截断。"
	}
	huge := buildCardData(hugeMeta)
	huge.HasCover = true
	hugeLayout := biliCardLayoutFromData(huge)
	if hugeLayout.DescLines != biliDescMaxLines {
		t.Fatalf("clamped desc lines = %d, want %d", hugeLayout.DescLines, biliDescMaxLines)
	}
	// Any description longer than four lines shares the clamped height.
	longerMeta := hugeMeta
	longerMeta.Desc += "再多写一些内容也不会继续变高。"
	longer := buildCardData(longerMeta)
	longer.HasCover = true
	if biliCardHeight(longer) != biliCardHeight(huge) {
		t.Fatalf("clamped description heights differ: %d vs %d", biliCardHeight(longer), biliCardHeight(huge))
	}

	noDescMeta := cardHeightFixtureMeta()
	noDescMeta.Desc = ""
	noDesc := buildCardData(noDescMeta)
	noDesc.HasCover = true
	noDescLayout := biliCardLayoutFromData(noDesc)
	if noDescLayout.HasDesc || noDescLayout.Height() >= baseLayout.Height() {
		t.Fatalf("no-desc layout = %+v", noDescLayout)
	}

	// The cover frame is fixed 16:8.2, so old CoverHeight values cannot change
	// the card height.
	withoutCover := buildCardData(cardHeightFixtureMeta())
	withCover := withoutCover
	withCover.HasCover = true
	withCover.CoverHeight = 200
	otherCoverHeight := withCover
	otherCoverHeight.CoverHeight = 900
	if biliCardHeight(withCover) != biliCardHeight(otherCoverHeight) {
		t.Fatal("legacy CoverHeight changed the fixed-ratio cover height")
	}
	if biliCardLayoutFromData(withCover).Height() <= biliCardLayoutFromData(withoutCover).Height() {
		t.Fatal("cover frame did not add height")
	}

	// Stats strip present only when at least one metric has a value; its single
	// row height does not depend on the number of columns.
	noStatsMeta := cardHeightFixtureMeta()
	noStatsMeta.Stats = videoStat{}
	noStats := buildCardData(noStatsMeta)
	noStats.HasCover = true
	if biliCardLayoutFromData(noStats).HasStats {
		t.Fatal("zero metrics still claimed a stats strip")
	}
	if got := biliCardHeight(noStats); got >= base {
		t.Fatalf("no-stats height = %d, want less than %d", got, base)
	}
	minimal := buildCardData(videoMeta{Title: "无指标", Owner: "UP"})
	if biliCardLayoutFromData(minimal).HasStats {
		t.Fatal("zero metrics still claimed a stats strip")
	}
	oneStatMeta := cardHeightFixtureMeta()
	oneStatMeta.Stats = videoStat{View: 1}
	oneStat := buildCardData(oneStatMeta)
	oneStat.HasCover = true
	if got := biliCardHeight(oneStat); got != base {
		t.Fatalf("one-stat height = %d, want same single-row height %d", got, base)
	}

	if got := biliCardHeight(buildCardData(cardHeightFixtureMeta())); got == 0 {
		t.Fatal("height is not deterministic")
	}
}

// TestDouyinCardHeightMatchesChromiumLayout pins the viewport heights measured
// from the real douyin_card.html layout in headless Chromium (760 px viewport,
// Microsoft YaHei stack). The ceilings round up the measured card heights
// (611.438, 223.313, 645.75, 680.063, 636.438, 537.438) so the screenshot
// contains the whole card without leaving a spare strip below the footer.
func TestDouyinCardHeightMatchesChromiumLayout(t *testing.T) {
	base := douyinCardFixtureMeta()
	withCover := buildDouyinCardData(base)
	withCover.HasCover = true
	if got := douyinCardHeight(withCover); got != 612 {
		t.Fatalf("with-cover height = %d, want 612", got)
	}
	portrait := withCover
	portrait.IsPortrait = true
	if got := douyinCardHeight(portrait); got != 612 {
		t.Fatalf("portrait height = %d, want the same fixed-ratio 612", got)
	}
	noCover := buildDouyinCardData(base)
	if got := douyinCardHeight(noCover); got != 224 {
		t.Fatalf("no-cover height = %d, want 224", got)
	}

	twoLine := base
	twoLine.Title = "这是一个大约两行的抖音视频标题用来验证标题折行时卡片高度会增长一点点"
	twoLineData := buildDouyinCardData(twoLine)
	twoLineData.HasCover = true
	if got := douyinCardHeight(twoLineData); got != 646 {
		t.Fatalf("two-line title height = %d, want 646", got)
	}
	threeLine := base
	threeLine.Title = "这是一个三行的抖音视频标题用来验证高度模型三行截断的行为是否正确并且不会继续增长卡片高度而是停在第三行结束的位置并且第四行后的文字被隐藏"
	threeLineData := buildDouyinCardData(threeLine)
	threeLineData.HasCover = true
	if got := douyinCardHeight(threeLineData); got != 681 {
		t.Fatalf("three-line title height = %d, want 681", got)
	}
	huge := base
	huge.Title = "超长标题折行保护测试超长标题折行保护测试超长标题折行保护测试超长标题折行保护测试超长标题折行保护测试超长标题折行保护测试超长标题折行保护测试超长标题折行保护测试"
	hugeData := buildDouyinCardData(huge)
	hugeData.HasCover = true
	if got := douyinCardHeight(hugeData); got != 681 {
		t.Fatalf("clamped title height = %d, want 681 (three-line clamp)", got)
	}

	wrapping := base
	wrapping.Title = "元信息换行"
	wrapping.Author = "这是一个超级超级长的抖音创作者账号名称用来撑开元信息行"
	wrapping.MusicTitle = "这是一首超级超级长的抖音原声音乐名称用来把配乐胶囊挤到下一行去"
	wrapping.PublishTime = "2026.11.26"
	wrappingData := buildDouyinCardData(wrapping)
	wrappingData.HasCover = true
	if got := douyinCardHeight(wrappingData); got != 637 {
		t.Fatalf("wrapped meta height = %d, want 637", got)
	}

	noStats := withCover
	noStats.Stats = nil
	if got := douyinCardHeight(noStats); got != 538 {
		t.Fatalf("no-stats height = %d, want 538", got)
	}

	wideMeta := buildDouyinCardData(douyinMeta{
		Title:       "基米斗战斗更新！预计一月上架steam~ #无业游咪 #小游戏开发 #猫咪的迷惑行为 #老吴",
		Author:      "Kuku裤裤（游戏综艺）",
		MusicTitle:  "@Kuku裤裤（游戏综艺）创作的原声—Kuku裤裤（游戏综艺）",
		PublishTime: "2026.12.20",
	})
	wideMeta.HasCover = true
	if got := douyinCardHeight(wideMeta); got != 671 {
		t.Fatalf("wide meta height = %d, want 671 (2-line title and 2-line meta)", got)
	}
}

func TestDouyinCardRenderUsesMeasuredViewport(t *testing.T) {
	cover := douyinSolidPNG(t, 1280, 720)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(cover)
	}))
	defer server.Close()
	plugin := newDouyinTestPlugin(t, server, server.URL, t.TempDir())
	renderer := &optionsCaptureRenderer{image: testCardPNG(t)}
	meta := douyinCardFixtureMeta()
	meta.CoverURL = server.URL + "/cover.png"
	meta.URL = canonicalDouyinURL(meta.AwemeID, "video")
	result, _, _ := plugin.renderDouyinCard(context.Background(), newTestStore(), renderer, 10001, meta, douyinFallback(meta))
	if !result.Image {
		t.Fatalf("renderDouyinCard returned text fallback: %v", result.Err)
	}
	if got, want := renderer.width.Load(), int64(760); got != want {
		t.Fatalf("render width = %d, want %d", got, want)
	}
	expected := buildDouyinCardData(meta)
	expected.Cover = template.URL("data:image/png;base64,x")
	expected.HasCover = true
	if got, want := renderer.height.Load(), int64(douyinCardHeight(expected)); got != want {
		t.Fatalf("render height = %d, want measured %d", got, want)
	}
}

func TestBiliCardRenderUsesMeasuredViewport(t *testing.T) {
	server := newRConsoleTestServer(t, 0, 0)
	defer server.Close()
	instance := newTestPlugin(t, server, t.TempDir())
	renderer := &optionsCaptureRenderer{image: testCardPNG(t)}
	meta := videoMeta{
		BVID: "BV1xx411c7mD", Title: "这是一个非常非常长的测试视频标题用来确认标题折行时卡片高度会跟着增长",
		Owner: "超级无敌长名字的UP主工作室", Desc: "测试简介", Duration: 65, Page: 1,
		Online: &onlineViewers{Total: 1200, Count: 360},
		Stats:  videoStat{View: 1234, Like: 56, Coin: 78, Favorite: 9, Share: 10, Reply: 11},
	}
	result := instance.renderCard(context.Background(), newTestStore(), renderer, 10001, meta, "fallback")
	if !result.Image {
		t.Fatalf("renderCard returned text fallback: %v", result.Err)
	}
	if got, want := renderer.width.Load(), int64(760); got != want {
		t.Fatalf("render width = %d, want %d", got, want)
	}
	if got, want := renderer.height.Load(), int64(biliCardHeight(buildCardData(meta))); got != want {
		t.Fatalf("render height = %d, want measured %d", got, want)
	}
}
