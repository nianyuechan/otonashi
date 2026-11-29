package logier_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

func TestSignCardUsesWarmLightJournalTheme(t *testing.T) {
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
		Now:      func() time.Time { return time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local) },
		RandIntn: func(int) int { return 2 },
		Quote:    fixedQuote{text: "愿今天的风，替你把烦恼吹远。"},
	}, nil, renderer, true)
	if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
		t.Fatal(err)
	}
	request := renderer.last()
	if request.Options.Width != 700 || request.Options.Height < 820 ||
		request.Options.DeviceScaleFactor != 1.0 ||
		request.Options.WaitUntil != sdk.WaitDocumentStable || request.Options.WaitSelector != "#ready" {
		t.Fatalf("sign render options = %+v", request.Options)
	}
	for _, want := range []string{
		`class="card theme-warm-light"`,
		`--page-bg:#F6F5FF`,
		`class="hero-banner"`,
		`class="stat-grid stats"`,
		`class="note-box note"`,
		`class="pill pill--accent"`,
		`journal-corner--tl`,
		`.card-header{padding:0 14px}`,
		`.card-footer{padding-left:14px;padding-right:14px}`,
	} {
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("sign HTML missing %q", want)
		}
	}
	if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") {
		t.Fatal("sign HTML contains a public-network URL")
	}
	if strings.Contains(request.HTML, `<img src=""`) || strings.Contains(request.HTML, "data:image/svg+xml") {
		t.Fatal("sign HTML rendered an empty or self-drawn SVG illustration")
	}
}

func TestFortuneCardUsesMysticDarkJournalTheme(t *testing.T) {
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newFortuneManager(t, &captureSender{}, logier.FortuneOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local) },
		Rand: func(int) int { return 0 },
	}, nil, renderer, true)
	if err := manager.HandleEvent(context.Background(), fortuneGroupEvent(20, "今日运势")); err != nil {
		t.Fatal(err)
	}
	request := renderer.last()
	if request.Options.Width != 700 || request.Options.Height != 807 ||
		request.Options.DeviceScaleFactor != 1.0 ||
		request.Options.WaitUntil != sdk.WaitDocumentStable || request.Options.WaitSelector != "#ready" {
		t.Fatalf("fortune render options = %+v", request.Options)
	}
	for _, want := range []string{
		`class="card theme-mystic-dark"`,
		`--page-bg:#13162B`,
		`class="hero-banner"`,
		`class="stat-grid fortune-stats"`,
		`class="luck-row"`,
		`class="note-box verse-note"`,
		`journal-corner--tl`,
		`.paper{display:flex;flex-direction:column}`,
		`.fortune-stats{margin-top:14px;grid-template-columns:1fr 1fr}`,
		`.fortune-stats .stat-card{display:flex;flex-direction:column;justify-content:space-between}`,
		`.luck-pill{display:flex;align-items:center;gap:8px;min-height:46px;padding:8px 13px`,
		`.identity{display:flex;align-items:center`,
		`.card-footer{margin-top:auto;padding-left:14px;padding-right:14px}`,
		`object-position:center top`,
	} {
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("fortune HTML missing %q", want)
		}
	}
	if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") {
		t.Fatal("fortune HTML contains a public-network URL")
	}
	if strings.Contains(request.HTML, `<img src=""`) || strings.Contains(request.HTML, "data:image/svg+xml") {
		t.Fatal("fortune HTML rendered an empty or self-drawn SVG illustration")
	}
}
