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
		".journal-corner--tl", ".journal-corner--tr", ".journal-corner--bl", ".journal-corner--br",
	} {
		if !strings.Contains(css, component) {
			t.Fatalf("shared component %s missing", component)
		}
	}
	for _, value := range []string{"border-radius:18px", "border-radius:14px", "border-radius:999px"} {
		if !strings.Contains(css, value) {
			t.Fatalf("shared radius %s missing", value)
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
