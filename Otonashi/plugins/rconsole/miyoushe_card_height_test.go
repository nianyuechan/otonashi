package rconsole

import (
	"context"
	"html/template"
	"strings"
	"testing"
)

// The expected heights below were measured from the actual miyoushe_card.html
// layout in headless Chromium (760 px viewport, Microsoft YaHei stack). Each
// integer is math.Ceil of the measured .oto-card height:
//
//	cover-landscape-one-line  677.828 -> 678
//	cover-landscape-two-line  734.531 -> 735
//	cover-landscape-clamped   779.313 -> 780
//	cover-portrait-clamped    779.313 -> 780
//	cover-no-summary          613.438 -> 614
//	cover-no-stats            603.828 -> 604
//	no-cover-one-line         289.703 -> 290
//	no-cover-two-line         324.016 -> 325
//	no-cover-three-line       425.500 -> 426
//	no-cover-clamped          425.500 -> 426
//	no-cover-minimal          115.313 -> 116
//	meta-wrap                 702.828 -> 703
//	meta-wrap-no-cover        314.703 -> 315
//	cover-no-media            677.828 -> 678
//
// The height model must equal ceil(measured) so the screenshot contains the
// whole footer without leaving a spare strip below the card.
func TestMiyousheCardHeightMatchesChromiumLayout(t *testing.T) {
	shortTitle := "往世乐土里的黄昏"
	twoLineTitle := "往世乐土里的黄昏：一份写给新手的完整路线与宝箱攻略指南手册"
	threeLineTitle := "往世乐土里的黄昏：一份写给新手的完整路线与宝箱攻略指南，包含配队建议、传送点顺序、三个容易错过的隐藏宝箱位置以及最终首领的应对技巧与队伍配置详解"
	hugeTitle := strings.Repeat("超长标题折行保护测试用来验证标题达到最大行数后被正确截断而不是无限撑高整张卡片", 4)
	shortSummary := "黄昏的光落在往世乐土的旧城墙上，这篇攻略记录了路线、配队和三个容易错过的宝箱位置。"
	twoLineSummary := "黄昏的光落在往世乐土的旧城墙上，这篇攻略记录了路线、配队和三个容易错过的宝箱位置。沿着海岸线走，先点亮两个传送点，再回到旧城中央，沿途记得拾取散落的宝箱与材料，最后在钟楼前迎战首领。"
	hugeSummary := strings.Repeat("这是一段很长的正文摘要，用来验证四行截断和底部互动统计条之间的间距是否与高度模型一致。", 8)
	longAuthor := strings.Repeat("海风手账屋", 6)
	longSource := "原神 · 官方发布 · 往世乐土攻略征集活动 · 米游社观测枢"

	base := func() miyousheCardData {
		return miyousheCardData{
			Title: shortTitle, Author: "海风手账屋", Source: "原神 · 官方发布",
			Media: "图文 · 6张", Published: "2026.11.27", Summary: shortSummary,
			HasSummary: true, HasStats: true,
			Likes: "4321", Bookmarks: "876", Replies: "321", Views: "9.9万",
		}
	}
	cover := template.URL("data:image/png;base64,x")
	withCover := func(data miyousheCardData) miyousheCardData {
		data.Cover = cover
		data.HasCover = true
		return data
	}

	cases := []struct {
		name         string
		data         miyousheCardData
		height       int
		titleLines   int
		metaHeight   float64
		summaryLines int
	}{
		{
			name: "cover-landscape-one-line",
			data: func() miyousheCardData {
				d := base()
				d.Title = shortTitle
				return withCover(d)
			}(),
			height: 678, titleLines: 1, metaHeight: 27, summaryLines: 1,
		},
		{
			name: "cover-landscape-two-line",
			data: func() miyousheCardData {
				d := base()
				d.Title = twoLineTitle
				d.Summary = twoLineSummary
				return withCover(d)
			}(),
			height: 735, titleLines: 2, metaHeight: 27, summaryLines: 2,
		},
		{
			name: "cover-landscape-clamped",
			data: func() miyousheCardData {
				d := base()
				d.Title = hugeTitle
				d.Summary = hugeSummary
				return withCover(d)
			}(),
			height: 780, titleLines: 2, metaHeight: 27, summaryLines: 4,
		},
		{
			name: "cover-portrait-clamped",
			data: func() miyousheCardData {
				d := base()
				d.Title = hugeTitle
				d.Summary = hugeSummary
				d.IsPortrait = true
				return withCover(d)
			}(),
			height: 780, titleLines: 2, metaHeight: 27, summaryLines: 4,
		},
		{
			name: "cover-no-summary",
			data: func() miyousheCardData {
				d := base()
				d.Summary = ""
				d.HasSummary = false
				return withCover(d)
			}(),
			height: 614, titleLines: 1, metaHeight: 27, summaryLines: 0,
		},
		{
			name: "cover-no-stats",
			data: func() miyousheCardData {
				d := base()
				d.HasStats = false
				return withCover(d)
			}(),
			height: 604, titleLines: 1, metaHeight: 27, summaryLines: 1,
		},
		{
			name: "no-cover-one-line",
			data: func() miyousheCardData {
				return base()
			}(),
			height: 290, titleLines: 1, metaHeight: 27, summaryLines: 1,
		},
		{
			name: "no-cover-two-line",
			data: func() miyousheCardData {
				d := base()
				d.Title = twoLineTitle
				return d
			}(),
			height: 325, titleLines: 2, metaHeight: 27, summaryLines: 1,
		},
		{
			name: "no-cover-three-line",
			data: func() miyousheCardData {
				d := base()
				d.Title = threeLineTitle
				d.Summary = hugeSummary
				return d
			}(),
			height: 426, titleLines: 3, metaHeight: 27, summaryLines: 4,
		},
		{
			name: "no-cover-clamped",
			data: func() miyousheCardData {
				d := base()
				d.Title = hugeTitle
				d.Summary = hugeSummary
				return d
			}(),
			height: 426, titleLines: 3, metaHeight: 27, summaryLines: 4,
		},
		{
			name: "no-cover-minimal",
			data: miyousheCardData{
				Title: "米游社帖子",
			},
			height: 116, titleLines: 1, metaHeight: 0, summaryLines: 0,
		},
		{
			name: "meta-wrap",
			data: func() miyousheCardData {
				d := base()
				d.Author = longAuthor
				d.Source = longSource
				return withCover(d)
			}(),
			height: 703, titleLines: 1, metaHeight: 52, summaryLines: 1,
		},
		{
			name: "meta-wrap-no-cover",
			data: func() miyousheCardData {
				d := base()
				d.Author = longAuthor
				d.Published = "2026.11.27"
				d.Source = longSource
				d.Summary = shortSummary
				return d
			}(),
			height: 315, titleLines: 1, metaHeight: 52, summaryLines: 1,
		},
		{
			name: "cover-no-media",
			data: func() miyousheCardData {
				d := base()
				d.Media = ""
				return withCover(d)
			}(),
			height: 678, titleLines: 1, metaHeight: 27, summaryLines: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			layout := miyousheCardLayoutFromData(tc.data)
			if layout.HasCover != tc.data.HasCover {
				t.Fatalf("HasCover = %v, want %v", layout.HasCover, tc.data.HasCover)
			}
			if layout.TitleLines != tc.titleLines {
				t.Fatalf("TitleLines = %d, want %d", layout.TitleLines, tc.titleLines)
			}
			if tc.metaHeight == 0 {
				if layout.HasMeta {
					t.Fatalf("unexpected meta row height %v", layout.MetaHeight)
				}
			} else if !layout.HasMeta || layout.MetaHeight != tc.metaHeight {
				t.Fatalf("meta height = %v (has=%v), want %v", layout.MetaHeight, layout.HasMeta, tc.metaHeight)
			}
			if layout.SummaryLines != tc.summaryLines {
				t.Fatalf("SummaryLines = %d, want %d", layout.SummaryLines, tc.summaryLines)
			}
			if got := layout.Height(); got != tc.height {
				t.Fatalf("layout height = %d, want %d", got, tc.height)
			}
			if got := miyousheCardHeight(tc.data); got != tc.height {
				t.Fatalf("card height = %d, want %d", got, tc.height)
			}
		})
	}

	// The portrait layout keeps the fixed 16:8.2 cover frame, so changing only
	// IsPortrait never changes the measured height.
	landscape := withCover(base())
	portrait := landscape
	portrait.IsPortrait = true
	if miyousheCardHeight(landscape) != miyousheCardHeight(portrait) {
		t.Fatalf("portrait height %d differs from landscape %d", miyousheCardHeight(portrait), miyousheCardHeight(landscape))
	}
}

func TestMiyousheCardRenderUsesMeasuredViewport(t *testing.T) {
	cases := []struct {
		name     string
		cover    []byte
		portrait bool
	}{
		{"landscape", douyinSolidPNG(t, 1280, 720), false},
		{"portrait", douyinSolidPNG(t, 720, 1280), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			instance := newMiyousheTestPlugin(t, nil, func(context.Context, string) ([]byte, error) {
				return tc.cover, nil
			}, nil)
			renderer := &optionsCaptureRenderer{image: testCardPNG(t)}
			meta := miyousheMeta{
				PostID: miyousheTestPostID,
				Title:  "往世乐土里的黄昏：一份写给新手的完整路线与宝箱攻略指南手册",
				Author: "海风手账屋", Source: "原神 · 官方发布", PublishTime: "2026.11.27",
				Summary: "黄昏的光落在往世乐土的旧城墙上，这篇攻略记录了路线、配队和三个容易错过的宝箱位置。沿着海岸线走，先点亮两个传送点，再回到旧城中央。",
				Cover:   "https://upload.miyoushe.com/bfs/article/cover.png",
				Stats:   miyousheStats{Likes: 4321, Bookmarks: 876, Replies: 321, Views: 98765},
				URL:     "https://www.miyoushe.com/ys/article/" + miyousheTestPostID,
			}
			result, _, _ := instance.renderMiyousheCardWithMeta(context.Background(), newTestStore(), renderer, 10001, meta, "fallback")
			if !result.Image {
				t.Fatalf("renderMiyousheCard returned text fallback: %v", result.Err)
			}
			if got := renderer.width.Load(); got != 760 {
				t.Fatalf("render width = %d, want 760", got)
			}
			expected := buildMiyousheCardData(meta)
			expected.Cover = template.URL("data:image/png;base64,x")
			expected.HasCover = true
			expected.IsPortrait = tc.portrait
			if got, want := renderer.height.Load(), int64(miyousheCardHeight(expected)); got != want {
				t.Fatalf("render height = %d, want measured %d", got, want)
			}
		})
	}
}
