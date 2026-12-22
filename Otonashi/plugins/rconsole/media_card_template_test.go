package rconsole

import (
	"strings"
	"testing"
)

func TestMediaCardTemplatesInjectSharedPluginkitFragments(t *testing.T) {
	templates := []struct {
		name string
		body string
	}{
		{"card.html", string(cardHTML)},
		{"douyin_card.html", string(douyinCardHTML)},
		{"miyoushe_card.html", string(miyousheCardHTML)},
		{"netease_card.html", string(neteaseCardHTML)},
		{"xiaoheihe_card.html", string(xhhCardHTML)},
		{"xiaohongshu_card.html", string(xhsCardHTML)},
	}
	shared := []string{
		"--indigo-900: #1b244d",
		"--indigo-800: #2b386b",
		"--indigo-600: #4f5f91",
		"--indigo-500: #6f7fab",
		"--periwinkle-500: #6a85e6",
		"--periwinkle-400: #87a0f2",
		"width: 760px",
		"border-radius: 28px",
		"linear-gradient(158deg, #fcfdff 0%, #f1f6ff 52%, #e6eeff 100%)",
		"opacity: 0.085",
		`<svg class="oto-motif" viewBox="0 0 120 120" fill="none" aria-hidden="true">`,
		"M60 12 C69 34, 86 51, 108 60 C86 69, 69 86, 60 108 C51 86, 34 69, 12 60 C34 51, 51 34, 60 12 Z",
		".card-footer",
		".footer-brand",
		"border-top: 1px solid rgba(106, 133, 230, 0.14)",
		".ambient-cover",
		".oto-card.has-ambient .oto-glass-wash",
		".oto-card.has-ambient .up-pill,",
		".oto-card.has-ambient .author-pill",
		".oto-card.has-ambient .desc-card,",
		".oto-card.has-ambient .summary-card",
		".oto-card.has-ambient .stats-strip",
		".oto-card.has-ambient .cover-frame",
	}
	for _, item := range templates {
		for _, want := range shared {
			if !strings.Contains(item.body, want) {
				t.Errorf("%s missing shared fragment %q", item.name, want)
			}
		}
		for _, token := range []string{
			mediaCardBaseCSSPlaceholder,
			mediaCardFooterCSSPlaceholder,
			mediaCardMotifPlaceholder,
		} {
			if strings.Contains(item.body, token) {
				t.Errorf("%s still contains placeholder %q", item.name, token)
			}
		}
		if got := strings.Count(item.body, "--indigo-900: #1b244d"); got != 1 {
			t.Errorf("%s palette declarations = %d, want 1", item.name, got)
		}
		if got := strings.Count(item.body, "M60 12 C69 34, 86 51, 108 60"); got != 1 {
			t.Errorf("%s motif markup = %d, want 1", item.name, got)
		}
		for _, banned := range []string{"http://", "https://", "<link", "<script"} {
			if strings.Contains(item.body, banned) {
				t.Errorf("%s contains external resource %q", item.name, banned)
			}
		}
	}
}

func TestNeteaseTemplateKeepsLightGlassBackdropTrackAndFooter(t *testing.T) {
	body := string(neteaseCardHTML)
	for _, want := range []string{
		"radial-gradient(circle at 88% 8%, rgba(169, 196, 255, 0.30) 0%, rgba(169, 196, 255, 0) 46%)",
		"radial-gradient(circle at 8% 92%, rgba(135, 160, 242, 0.20) 0%, rgba(135, 160, 242, 0) 48%)",
		"linear-gradient(180deg, rgba(248, 251, 255, 0.24) 0%, rgba(238, 245, 255, 0.38) 100%)",
		"object-position: center top",
		"opacity: 0.86;",
		"filter: blur(4px) saturate(1.12);",
		"background: rgba(255, 255, 255, 0.70);",
		"backdrop-filter: blur(18px) saturate(1.25);",
		"-webkit-backdrop-filter: blur(18px) saturate(1.25);",
		"border-top: 1px solid rgba(255, 255, 255, 0.55);",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("netease template missing %q", want)
		}
	}
	if defaultWash, lightWash := strings.Index(body, "rgba(169, 196, 255, 0.36)"), strings.Index(body, "rgba(169, 196, 255, 0.30)"); defaultWash < 0 || lightWash < defaultWash {
		t.Fatalf("netease light wash order = default %d, light %d; light override must follow shared wash", defaultWash, lightWash)
	}
}

func TestXiaohongshuTemplateNeutralizesSharedFooterDivider(t *testing.T) {
	body := string(xhsCardHTML)
	sharedFooter := strings.Index(body, ".card-footer {\n  display: flex;")
	overridePadding := strings.Index(body, "padding-top: 0;")
	overrideBorder := strings.Index(body, "border-top: 0;")
	if sharedFooter < 0 || overridePadding < sharedFooter || overrideBorder < sharedFooter {
		t.Fatalf("xiaohongshu footer order = shared %d, padding %d, border %d; override must follow shared footer",
			sharedFooter, overridePadding, overrideBorder)
	}
}
