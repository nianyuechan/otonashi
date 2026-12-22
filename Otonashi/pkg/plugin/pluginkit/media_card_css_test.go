package pluginkit

import (
	"html/template"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestMediaCardBaseCSSMatchesCrystalGlassShell(t *testing.T) {
	var css template.CSS = MediaCardBaseCSS()
	for _, want := range []string{
		"--indigo-900: #1b244d",
		"--indigo-800: #2b386b",
		"--indigo-600: #4f5f91",
		"--indigo-500: #6f7fab",
		"--periwinkle-500: #6a85e6",
		"--periwinkle-400: #87a0f2",
		"box-sizing: border-box",
		"width: 760px",
		"border-radius: 28px",
		"linear-gradient(158deg, #fcfdff 0%, #f1f6ff 52%, #e6eeff 100%)",
		"radial-gradient(circle at 88% 8%, rgba(169, 196, 255, 0.36) 0%, rgba(169, 196, 255, 0) 46%)",
		"radial-gradient(circle at 8% 92%, rgba(135, 160, 242, 0.22) 0%, rgba(135, 160, 242, 0) 48%)",
		"linear-gradient(180deg, rgba(255, 255, 255, 0.72) 0%, rgba(246, 250, 255, 0.84) 100%)",
		".oto-glass-wash",
		".oto-motif",
		"opacity: 0.085",
		"width: 126px",
		"height: 126px",
		".ambient-cover",
		"filter: blur(46px) saturate(1.72) brightness(1.06)",
		"opacity: 0.78",
		".oto-card.has-ambient .oto-glass-wash",
		"linear-gradient(180deg, rgba(255, 255, 255, 0.42) 0%, rgba(252, 253, 255, 0.58) 48%, rgba(248, 251, 255, 0.68) 100%)",
		".oto-card.has-ambient .up-pill,",
		".oto-card.has-ambient .author-pill",
		".oto-card.has-ambient .desc-card,",
		".oto-card.has-ambient .summary-card",
		".oto-card.has-ambient .stats-strip",
		".oto-card.has-ambient .cover-frame",
	} {
		if !strings.Contains(string(css), want) {
			t.Fatalf("MediaCardBaseCSS missing %q", want)
		}
	}
	for _, forbidden := range []string{"http://", "https://", "<link", "<script", "url(", "@import"} {
		if strings.Contains(string(css), forbidden) {
			t.Fatalf("MediaCardBaseCSS contains external resource %q", forbidden)
		}
	}
}

func TestMediaCardFooterCSSMatchesSharedFooter(t *testing.T) {
	var css template.CSS = MediaCardFooterCSS()
	for _, want := range []string{
		".card-footer",
		"display: flex",
		"justify-content: space-between",
		"padding-top: 11px",
		"border-top: 1px solid rgba(106, 133, 230, 0.14)",
		"font-size: 11.5px",
		"letter-spacing: 0.11em",
		".footer-brand",
		"gap: 6px",
		"color: var(--indigo-600)",
		".footer-brand svg",
		"width: 14px",
		"height: 14px",
		"color: var(--periwinkle-500)",
	} {
		if !strings.Contains(string(css), want) {
			t.Fatalf("MediaCardFooterCSS missing %q", want)
		}
	}
	for _, forbidden := range []string{"http://", "https://", "<link", "<script", "url(", "@import"} {
		if strings.Contains(string(css), forbidden) {
			t.Fatalf("MediaCardFooterCSS contains external resource %q", forbidden)
		}
	}
}

func TestMediaCardMotifSVGMatchesSharedMarkup(t *testing.T) {
	var svg template.HTML = MediaCardMotifSVG()
	for _, want := range []string{
		`<svg class="oto-motif" viewBox="0 0 120 120" fill="none" aria-hidden="true">`,
		`M60 12 C69 34, 86 51, 108 60 C86 69, 69 86, 60 108 C51 86, 34 69, 12 60 C34 51, 51 34, 60 12 Z`,
		`stroke="#6a85e6"`,
		`fill="rgba(106,133,230,0.16)"`,
		`<circle cx="60" cy="60" r="8" fill="#6a85e6" />`,
		`M98 18 L101 25 L108 28 L101 31 L98 38 L95 31 L88 28 L95 25 Z`,
		`</svg>`,
	} {
		if !strings.Contains(string(svg), want) {
			t.Fatalf("MediaCardMotifSVG missing %q", want)
		}
	}
	for _, forbidden := range []string{"http://", "https://", "<link", "<script", "url("} {
		if strings.Contains(string(svg), forbidden) {
			t.Fatalf("MediaCardMotifSVG contains external resource %q", forbidden)
		}
	}
}

func TestMediaCardFragmentsAreExperimental(t *testing.T) {
	for _, name := range []string{"MediaCardBaseCSS", "MediaCardFooterCSS", "MediaCardMotifSVG"} {
		level, ok := StabilityOf(name)
		if !ok || level != sdk.StabilityExperimental {
			t.Fatalf("StabilityOf(%q) = %v, %v; want experimental, true", name, level, ok)
		}
	}
}
