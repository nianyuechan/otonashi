package rconsole

import (
	"html/template"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestRConsoleCardUsesCoverScrimTheme(t *testing.T) {
	meta := videoMeta{
		BVID: "BV1xx411c7mD", Title: "测试视频", Owner: "测试UP", Desc: "测试简介",
		Duration: 3661, PubDate: time.Date(2026, 11, 20, 12, 0, 0, 0, time.Local).Unix(),
		Stats: videoStat{View: 1234, Like: 56, Danmaku: 78, Coin: 90, Favorite: 12, Share: 34, Reply: 56},
		Page:  1, Online: &onlineViewers{Total: 73, Count: 29},
	}
	data := buildCardData(meta)
	data.Cover = template.URL(liveCover(t))
	data.HasCover = true
	data.CoverHeight = 381
	data.ContentTop = biliContentTop(data)
	if data.ThemeClass != "theme-media-light" {
		t.Fatalf("theme class = %q", data.ThemeClass)
	}
	if data.Published != "2026.11.20" {
		t.Fatalf("published = %q", data.Published)
	}
	parsed := newCardTemplate(t)
	html, err := parsed.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`class="scrim-card theme-media-light"`,
		`class="scrim-frame"`,
		`--hero-h:381px`,
		`class="scrim-bg"`,
		`class="scrim-hero"`,
		`class="scrim-scrim"`,
		`class="scrim-content"`,
		`class="scrim-title"`,
		`class="scrim-meta"`,
		`class="scrim-dot"`,
		`class="scrim-meta-item scrim-online"`,
		`class="scrim-online-dot"`,
		`class="scrim-stats scrim-stats--3x2"`,
		`class="scrim-stat-value"`,
		`class="scrim-stat-label"`,
		`class="brand-mark"`,
		`by Rukawa`,
		`width:700px`,
		`--brand-title:#7680a6`,
		`BV1xx411c7mD`,
		`P1`,
		`1:01:01`,
		`2026.11.20 发布`,
		`当前 73 人在看`,
		`网页端 29 人`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("card HTML missing %q", want)
		}
	}
	if count := strings.Count(html, `class="scrim-stat-icon"`); count != 6 {
		t.Fatalf("stat icon count = %d, want 6", count)
	}
	for _, forbidden := range []string{
		`class="pill"`, `class="stat-panel`, `class="hero-banner"`, `class="card-header"`,
		`class="source-badge"`, `BILIBILI · RCONSOLE`, `class="footer-link"`,
		`backdrop-filter`, `http://`, `https://`,
	} {
		if strings.Contains(html, forbidden) {
			t.Fatalf("card HTML still contains forbidden %q", forbidden)
		}
	}
	footerStart := strings.Index(html, `<footer class="scrim-footer">`)
	if footerStart < 0 {
		t.Fatal("scrim footer not found")
	}
	footerEnd := strings.Index(html[footerStart:], `</footer>`)
	if footerEnd < 0 {
		t.Fatal("scrim footer end not found")
	}
	footer := html[footerStart : footerStart+footerEnd]
	if !strings.Contains(footer, `<span class="brand-mark">`) ||
		!strings.Contains(footer, `OTONASHI`) ||
		!strings.Contains(footer, `by Rukawa`) {
		t.Fatalf("brand footer placement changed: %s", footer)
	}
	if strings.Contains(footer, `class="source-badge"`) || strings.Contains(footer, "DOUYIN") || strings.Contains(footer, "BILIBILI") {
		t.Fatal("scrim footer still contains a right-side source label")
	}

	meta.Desc = ""
	plain := buildCardData(meta)
	plain.Cover = template.URL(liveCover(t))
	plain.HasCover = true
	plain.CoverHeight = 381
	plain.ContentTop = biliContentTop(plain)
	plainHTML, err := parsed.Render(plain)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plainHTML, "暂无简介") || strings.Contains(plainHTML, `class="scrim-desc"`) {
		t.Fatal("empty description still rendered the placeholder/description block")
	}

	blank := buildCardData(videoMeta{BVID: "BV1xx411c7mD", Title: "无封面视频", Page: 1})
	blankHTML, err := parsed.Render(blank)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(blankHTML, `class="scrim-bg scrim-bg--paper"`) {
		t.Fatal("no-cover card did not render the paper fallback")
	}
	if strings.Contains(blankHTML, `class="scrim-scrim"`) || strings.Contains(blankHTML, `--hero-h:`) ||
		strings.Contains(blankHTML, `class="scrim-hero"`) || strings.Contains(blankHTML, `<img src=""`) {
		t.Fatal("no-cover card rendered a scrim layer or broken hero image")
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
