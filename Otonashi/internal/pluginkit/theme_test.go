package pluginkit

import (
	"strings"
	"testing"
)

func TestCardDesignCSSProvidesAllFourThemes(t *testing.T) {
	themes := []CardTheme{ThemeMediaLight, ThemeWarmLight, ThemeMysticDark, ThemeFreshLight}
	required := []string{
		"--ink:", "--muted:", "--accent:", "--accent-2:", "--accent-ink:",
		"--page-bg:", "--page-decor:", "--paper:", "--paper-glow:",
		"--line:", "--corner:", "--stat-bg:", "--note-bg:", "--chip-bg:",
	}
	for _, theme := range themes {
		css := CardDesignCSS(theme)
		if !strings.Contains(css, "body{width:700px") {
			t.Fatalf("%s CSS does not pin the 700px sheet", theme)
		}
		if !strings.Contains(css, "."+string(theme)+"{") && !strings.Contains(css, ":root{") {
			t.Fatalf("%s CSS has no theme block", theme)
		}
		for _, variable := range required {
			if !strings.Contains(css, variable) {
				t.Fatalf("%s CSS missing variable %s", theme, variable)
			}
		}
		if strings.Contains(css, "http://") || strings.Contains(css, "https://") {
			t.Fatalf("%s CSS reaches the public network", theme)
		}
	}
}

func TestCardDesignCSSContainsSharedComponents(t *testing.T) {
	css := CardDesignCSS(ThemeMediaLight)
	for _, component := range []string{
		".card-header", ".source-badge", ".time-label", ".pill",
		".hero-banner", ".stat-grid", ".stat-card", ".note-box", ".card-footer",
		".stat-panel", ".stat-panel--2x2", ".stat-panel--3x2", ".stat-panel--3x1",
		".stat-cell", ".stat-body", ".stat-num", ".stat-caption", ".stat-badge",
		".stat-badge--like", ".stat-badge--comment", ".stat-badge--collect", ".stat-badge--share",
		".stat-badge--play", ".stat-badge--coin",
		".brand-mark", ".brand-star", ".brand-copy", ".brand-title", ".brand-sub",
		".journal-corner--tl", ".journal-corner--tr", ".journal-corner--bl", ".journal-corner--br",
	} {
		if !strings.Contains(css, component) {
			t.Fatalf("shared component %s missing", component)
		}
	}
	for _, value := range []string{"border-radius:18px", "border-radius:14px", "border-radius:16px", "border-radius:999px"} {
		if !strings.Contains(css, value) {
			t.Fatalf("shared radius %s missing", value)
		}
	}
}

func TestCardDesignCSSProvidesFrostedStatPanel(t *testing.T) {
	css := CardDesignCSS(ThemeMediaLight)
	for _, want := range []string{
		".stat-panel{position:relative;display:grid;border-radius:16px;overflow:hidden",
		"background:linear-gradient(180deg,rgba(255,255,255,.92) 0%,rgba(247,250,255,.84) 100%)",
		"border:1px solid rgba(196,211,236,.58)",
		"box-shadow:0 6px 20px rgba(86,115,168,.08),inset 0 1px 0 rgba(255,255,255,.96)",
		".stat-panel--2x2::before",
		".stat-panel--2x2::after,.stat-panel--3x2::after",
		".stat-panel--3x1::before",
		"background-position:33.333% 0,66.667% 0",
		".stat-cell{position:relative;z-index:2;display:flex;align-items:center;min-width:0;min-height:72px;gap:14px;padding:14px 20px 14px 26px}",
		".stat-panel--3x1 .stat-cell{min-height:70px}",
		".stat-num{font-size:22px;line-height:1.15;font-weight:800;color:#28324b;font-variant-numeric:tabular-nums",
		".stat-caption{margin-top:2px;font-size:12px;line-height:1.25;font-weight:600;color:#8c96ad",
		".stat-badge{flex:0 0 auto;display:flex;align-items:center;justify-content:center;width:44px;height:44px",
		".stat-badge--like{background:linear-gradient(145deg,#ffeaf1 0%,#ffdbe7 100%)}",
		".stat-badge--coin{background:linear-gradient(145deg,#f4edff 0%,#eadcff 100%)}",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("frosted stat panel declaration %q missing", want)
		}
	}
	if strings.Contains(css, "http://") || strings.Contains(css, "https://") {
		t.Fatal("stat panel CSS reaches the public network")
	}
}

func TestBrandWatermarkIsSelfContainedAndKeepsCase(t *testing.T) {
	css := CardDesignCSS(ThemeMediaLight)
	markup := BrandWatermarkHTML()
	if !strings.Contains(css, ".brand-mark") || !strings.Contains(markup, "by Rukawa") {
		t.Fatal("brand watermark CSS or copy is missing")
	}
	for _, want := range []string{`.brand-mark`, `class="brand-mark"`, `class="brand-star"`, `OTONASHI`, `by Rukawa`, `#b5bcf0`, `#e6fff6`, `#ffffff`} {
		if !strings.Contains(css+markup, want) {
			t.Fatalf("brand watermark declaration %q missing", want)
		}
	}
	if strings.Contains(css, "url(") || strings.Contains(markup, "url(") {
		t.Fatal("brand watermark uses a gradient url()")
	}
	for _, forbidden := range []string{"http://", "https://", "@font-face", "<img", "<script", "linearGradient", "fill=\"url"} {
		if strings.Contains(css, forbidden) || strings.Contains(markup, forbidden) {
			t.Fatalf("brand watermark contains forbidden reference %q", forbidden)
		}
	}
	if strings.Contains(markup, "OTONASHI By Rukawa") || strings.Contains(markup, "BY RUKAWA") {
		t.Fatal("brand watermark changed by Rukawa casing")
	}
	if got := strings.Count(markup, "<path "); got != 11 {
		t.Fatalf("brand star path count = %d, want 8 facets + outline + 2 highlights", got)
	}
	if strings.Contains(markup, "<linearGradient") || strings.Contains(markup, "id=") {
		t.Fatal("brand star must not use a gradient element or id")
	}

	dark := CardDesignCSS(ThemeMysticDark)
	for _, want := range []string{"--brand-title:#d3daf8", "--brand-sub:#9da5cf", "--brand-star-filter:brightness(1.14) drop-shadow"} {
		if !strings.Contains(dark, want) {
			t.Fatalf("dark brand variable %q missing", want)
		}
	}
	for _, theme := range []CardTheme{ThemeMediaLight, ThemeWarmLight, ThemeFreshLight} {
		light := CardDesignCSS(theme)
		if !strings.Contains(light, "--brand-title:#7b82ae") || !strings.Contains(light, "--brand-star-filter:none") {
			t.Fatalf("%s brand variables are not the light palette", theme)
		}
	}
}

func TestJournalCornersAreSelfContained(t *testing.T) {
	corners := JournalCornersHTML()
	if got := strings.Count(corners, "<svg "); got != 4 {
		t.Fatalf("corner SVG count = %d, want 4", got)
	}
	if strings.Contains(corners, "http") || strings.Contains(corners, "<image") {
		t.Fatal("corner decoration contains an external or bitmap reference")
	}
	for _, corner := range []string{"journal-corner--tl", "journal-corner--tr", "journal-corner--bl", "journal-corner--br"} {
		if !strings.Contains(corners, corner) {
			t.Fatalf("corner class %s missing", corner)
		}
	}
}

func TestCardThemeClassFallsBackToMediaLight(t *testing.T) {
	if got := CardThemeClass(ThemeMysticDark); got != "theme-mystic-dark" {
		t.Fatalf("theme class = %q", got)
	}
	if got := CardThemeClass("unknown"); got != "theme-media-light" {
		t.Fatalf("unknown theme = %q, want media light", got)
	}
}
