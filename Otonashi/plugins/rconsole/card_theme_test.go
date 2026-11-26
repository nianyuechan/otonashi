package rconsole

import (
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestRConsoleCardUsesMediaLightJournalTheme(t *testing.T) {
	meta := videoMeta{
		BVID: "BV1xx411c7mD", Title: "测试视频", Owner: "测试UP", Desc: "测试简介",
		Duration: 3661, PubDate: time.Date(2026, 11, 20, 12, 0, 0, 0, time.Local).Unix(),
		Stats: videoStat{View: 1234, Like: 56, Danmaku: 78, Coin: 90, Favorite: 12, Share: 34, Reply: 56},
		Page:  1, Online: &onlineViewers{Total: 73, Count: 29},
	}
	data := buildCardData(meta)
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
		`class="card theme-media-light"`,
		`class="hero-banner"`,
		`class="stat-panel stat-panel--3x2 stats"`,
		`class="pill owner-label"`,
		`class="pill meta-pill"`,
		`BV1xx411c7mD · P1`,
		`1:01:01`,
		`2026.11.20 发布`,
		`class="brand-mark"`,
		`by Rukawa`,
		`--page-bg:#f6f4ee`,
		`width:700px`,
		`cover-star--tl`,
		`cover-star--tr`,
		`class="stat-body"`,
		`class="stat-badge stat-badge--play"`,
		`class="stat-badge stat-badge--like"`,
		`class="stat-badge stat-badge--coin"`,
		`class="stat-badge stat-badge--collect"`,
		`class="stat-badge stat-badge--share"`,
		`class="stat-badge stat-badge--comment"`,
		`class="pill online-pill"`,
		`当前 73 人在看`,
		`网页端 29 人`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("card HTML missing %q", want)
		}
	}
	if count := strings.Count(html, `class="stat-badge stat-badge--`); count != 6 {
		t.Fatalf("stat badge count = %d, want 6", count)
	}
	if strings.Contains(html, `class="hero-caption"`) {
		t.Fatal("card still renders the cover caption")
	}
	if strings.Contains(html, `class="card-header"`) || strings.Contains(html, "视频简介") {
		t.Fatal("card still renders the removed header")
	}
	if strings.Contains(html, `<svg class="journal-corner`) {
		t.Fatal("card still renders shared journal corner decorations")
	}
	ownerStart := strings.Index(html, `<div class="owner-row">`)
	if ownerStart < 0 {
		t.Fatal("card owner row not found")
	}
	ownerEnd := strings.Index(html[ownerStart:], `</div>`)
	if ownerEnd < 0 {
		t.Fatal("card owner row end not found")
	}
	owner := html[ownerStart : ownerStart+ownerEnd]
	if !strings.Contains(owner, "UP 主 · 测试UP") ||
		!strings.Contains(owner, "BV1xx411c7mD · P1") ||
		!strings.Contains(owner, "1:01:01") ||
		!strings.Contains(owner, "2026.11.20 发布") ||
		!strings.Contains(owner, `class="pill online-pill"`) {
		t.Fatalf("card owner row changed: %s", owner)
	}
	footerStart := strings.Index(html, `<footer class="card-footer">`)
	footerEnd := strings.Index(html, `</footer>`)
	if footerStart < 0 || footerEnd < footerStart {
		t.Fatal("card footer not found")
	}
	footer := html[footerStart:footerEnd]
	if !strings.Contains(footer, `<span class="brand-mark">`) ||
		!strings.Contains(footer, `OTONASHI`) ||
		!strings.Contains(footer, `by Rukawa`) {
		t.Fatalf("card footer placement changed: %s", footer)
	}
	if strings.Contains(footer, `class="source-badge"`) || strings.Contains(footer, "BILIBILI · RCONSOLE") {
		t.Fatal("card footer still contains the right-hand source badge")
	}
	if strings.Contains(footer, "BILIBILI CARD") {
		t.Fatal("card footer still contains the old brand suffix")
	}
	if strings.Contains(html, `class="footer-link"`) {
		t.Fatal("card footer still repeats the BV label")
	}
	if strings.Contains(html, "http://") || strings.Contains(html, "https://") {
		t.Fatal("card HTML contains a public-network URL")
	}

	meta.Online = nil
	plainHTML, err := parsed.Render(buildCardData(meta))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plainHTML, "2026.11.20 发布") {
		t.Fatal("card without online data lost the publish date")
	}
	if strings.Contains(plainHTML, "公开视频") {
		t.Fatal("card without online data still renders the public-video label")
	}
	if strings.Contains(plainHTML, `class="pill online-pill"`) {
		t.Fatal("card without online data rendered an online pill")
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
