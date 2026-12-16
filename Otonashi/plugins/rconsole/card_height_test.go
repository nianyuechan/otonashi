package rconsole

import (
	"context"
	"fmt"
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

func TestGlassCoverBandHeightForDouyinRemainsClamped(t *testing.T) {
	if got := glassCoverBandHeight(720, 1280); got != int(glassCoverBandMax) {
		t.Fatalf("portrait cover band = %d, want %d", got, int(glassCoverBandMax))
	}
	if got := glassCoverBandHeight(4000, 500); got != int(glassCoverBandMin) {
		t.Fatalf("wide cover band = %d, want %d", got, int(glassCoverBandMin))
	}
	if got := glassCoverBandHeight(0, 0); got != int(glassCoverBandDefault) {
		t.Fatalf("unknown cover band = %d, want %d", got, int(glassCoverBandDefault))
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
