package rconsole

import (
	"context"
	"sync/atomic"
	"testing"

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

func TestBiliCardHeightFollowsTitleAndMetaRows(t *testing.T) {
	short := videoMeta{
		BVID: "BV1xx411c7mD", Title: "测试视频", Owner: "测试UP", Desc: "测试简介",
		Duration: 65, Page: 1,
	}
	base := biliCardHeight(buildCardData(short))

	longTitle := short
	longTitle.Title = "这是一个非常非常长的测试视频标题用来确认标题折行时卡片高度会跟着增长"
	if got := biliCardHeight(buildCardData(longTitle)); got != base+30 {
		t.Fatalf("two-line title height = %d, want %d", got, base+30)
	}

	longOwner := short
	longOwner.Owner = "超级无敌长名字的UP主工作室"
	longOwner.Online = &onlineViewers{Total: 1200, Count: 360}
	if rows := biliMetaRowCount(buildCardData(longOwner)); rows != 2 {
		t.Fatalf("long owner meta rows = %d, want 2", rows)
	}
	if got := biliCardHeight(buildCardData(longOwner)); got != base+22 {
		t.Fatalf("wrapped meta height = %d, want %d", got, base+22)
	}

	if got := biliCardHeight(buildCardData(short)); got != base {
		t.Fatalf("height is not deterministic: %d != %d", got, base)
	}
}

func TestBiliCoverLayoutUsesFullBleedFrame(t *testing.T) {
	cases := []struct {
		width, height int
		want          int
		portrait      bool
	}{
		{640, 360, 381, false},
		{800, 600, 420, false},
		{720, 1280, biliCoverPortrait, true},
		{0, 0, biliCoverDefaultHeight, false},
	}
	for _, testCase := range cases {
		got, portrait := biliCoverLayout(testCase.width, testCase.height)
		if got != testCase.want || portrait != testCase.portrait {
			t.Fatalf("biliCoverLayout(%d,%d) = (%d,%v), want (%d,%v)",
				testCase.width, testCase.height, got, portrait, testCase.want, testCase.portrait)
		}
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
	}
	result := instance.renderCard(context.Background(), newTestStore(), renderer, 10001, meta, "fallback")
	if !result.Image {
		t.Fatalf("renderCard returned text fallback: %v", result.Err)
	}
	if got, want := renderer.width.Load(), int64(700); got != want {
		t.Fatalf("render width = %d, want %d", got, want)
	}
	if got, want := renderer.height.Load(), int64(biliCardHeight(buildCardData(meta))); got != want {
		t.Fatalf("render height = %d, want measured %d", got, want)
	}
}
