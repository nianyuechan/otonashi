package rconsole

import (
	"html/template"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestRConsoleCardUsesGlassPoster(t *testing.T) {
	meta := videoMeta{
		BVID: "BV1xx411c7mD", Title: "测试视频", Owner: "测试UP", Desc: "测试简介",
		Duration: 3661, PubDate: time.Date(2026, 11, 20, 12, 0, 0, 0, time.Local).Unix(),
		Stats: videoStat{View: 1234, Like: 56, Danmaku: 78, Coin: 90, Favorite: 12, Share: 34, Reply: 56},
		Page:  1, Online: &onlineViewers{Total: 73, Count: 29},
	}
	data := buildCardData(meta)
	data.Cover = template.URL(liveCover(t))
	data.HasCover = true
	data.CoverHeight = glassCoverBandHeight(640, 360)
	if !strings.Contains(data.Subtitle, "2026.11.20 发布") {
		t.Fatalf("subtitle = %q", data.Subtitle)
	}
	parsed := newCardTemplate(t)
	html, err := parsed.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`class="backdrop"`, `class="container"`, `class="header"`, `class="title"`, `class="subtitle"`,
		`class="cover-band"`, `class="stats"`, `class="stat"`, `class="usage desc"`, `class="footer"`, `id="ready"`,
		`OTONASHI · 音无`, `BILIBILI · VIDEO`, `src="data:image/`,
		`grid-template-columns:repeat(3,minmax(0,1fr))`,
		`linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%)`,
		`UP 主 测试UP`, `BV1xx411c7mD`, `P1`, `1:01:01`, `2026.11.20 发布`,
		`当前 73 人在看`, `网页端 29 人`, `测试简介`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("card HTML missing %q", want)
		}
	}
	if count := strings.Count(html, `<div class="stat">`); count != 6 {
		t.Fatalf("stat tile count = %d, want 6", count)
	}
	// 封面只能是独立横带，不能出现在数据后面。
	if strings.Contains(html, `url("data:image/`) || strings.Contains(html, `class="cover-window"`) {
		t.Fatal("card still renders the cover as a backdrop or window")
	}
	for _, forbidden := range []string{
		`class="scrim-`, `class="brand-mark"`, `class="pill"`, `class="stat-panel`, `class="hero-banner"`,
		`class="card-header"`, `class="source-badge"`, `BILIBILI · RCONSOLE`, `by Rukawa`,
		`http://`, `https://`,
	} {
		if strings.Contains(html, forbidden) {
			t.Fatalf("card HTML still contains forbidden %q", forbidden)
		}
	}

	meta.Desc = ""
	plain := buildCardData(meta)
	plain.Cover = template.URL(liveCover(t))
	plain.HasCover = true
	plain.CoverHeight = glassCoverBandHeight(640, 360)
	plainHTML, err := parsed.Render(plain)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plainHTML, `class="usage desc"`) || strings.Contains(plainHTML, "暂无简介") {
		t.Fatal("empty description still rendered the description block")
	}

	blank := buildCardData(videoMeta{BVID: "BV1xx411c7mD", Title: "无封面视频", Page: 1})
	blankHTML, err := parsed.Render(blank)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(blankHTML, `class="cover-band"`) || strings.Contains(blankHTML, `<img`) {
		t.Fatal("no-cover card still rendered a cover band")
	}
	if !strings.Contains(blankHTML, `class="backdrop"`) {
		t.Fatal("no-cover card lost the gradient backdrop")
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
