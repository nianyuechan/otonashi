package logier_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

func TestSignCardUsesWarmLightPosterTheme(t *testing.T) {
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
	if request.Options.Width != 700 || request.Options.Height != 1020 ||
		request.Options.DeviceScaleFactor != 1.0 ||
		request.Options.WaitUntil != sdk.WaitDocumentStable || request.Options.WaitSelector != "#ready" {
		t.Fatalf("sign render options = %+v", request.Options)
	}
	for _, want := range []string{
		`class="card theme-warm-light"`,
		`--page-bg:#F6F5FF`,
		`class="paper poster`,
		`class="poster-head"`,
		`class="poster-panel"`,
		`class="poster-status"`,
		`class="stat-grid stats"`,
		`class="note-box note"`,
		`class="pill pill--accent"`,
		`journal-corner--tl`,
		`.poster-panel{position:relative;z-index:4;flex:0 0 auto`,
		`.poster-stage{flex:1 1 auto;min-height:458px`,
		`.poster-status{position:absolute;top:-15px`,
		`#content{display:flex;flex-direction:column;flex:0 0 auto;min-height:0}`,
		`.note{margin-top:16px;display:block;padding:14px 18px 14px 20px`,
		`.stats{margin-top:16px;grid-template-columns:repeat(3,minmax(0,1fr));gap:10px}`,
		`.card-footer{flex:0 0 auto;margin-top:16px`,
		`background-color:#F6F5FF`,
	} {
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("sign HTML missing %q", want)
		}
	}
	if strings.Contains(request.HTML, `class="poster-bg"`) {
		t.Fatal("sign HTML without a picture must keep the theme-gradient fallback")
	}
	if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") {
		t.Fatal("sign HTML contains a public-network URL")
	}
	if strings.Contains(request.HTML, `<img src=""`) || strings.Contains(request.HTML, "data:image/svg+xml") {
		t.Fatal("sign HTML rendered an empty or self-drawn SVG illustration")
	}
}

func TestFortuneCardUsesMysticDarkPosterTheme(t *testing.T) {
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newFortuneManager(t, &captureSender{}, logier.FortuneOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local) },
		Rand: func(int) int { return 0 },
	}, nil, renderer, true)
	if err := manager.HandleEvent(context.Background(), fortuneGroupEvent(20, "今日运势")); err != nil {
		t.Fatal(err)
	}
	request := renderer.last()
	if request.Options.Width != 700 || request.Options.Height != 1020 ||
		request.Options.DeviceScaleFactor != 1.0 ||
		request.Options.WaitUntil != sdk.WaitDocumentStable || request.Options.WaitSelector != "#ready" {
		t.Fatalf("fortune render options = %+v", request.Options)
	}
	for _, want := range []string{
		`class="card theme-mystic-dark"`,
		`--page-bg:#13162B`,
		`class="paper poster`,
		`class="poster-head"`,
		`class="poster-panel"`,
		`class="stat-grid fortune-stats"`,
		`class="luck-row"`,
		`class="note-box verse-note"`,
		`journal-corner--tl`,
		`.paper{display:flex;flex-direction:column;padding:0`,
		`.fortune-stats{margin-top:18px;grid-template-columns:1fr 1fr;gap:12px}`,
		`.fortune-stats .stat-card{min-height:84px`,
		`.poster-panel{position:relative;z-index:4;flex:0 0 auto`,
		`.poster-stage{flex:1 1 auto;min-height:458px`,
		`.luck-pill{display:flex;align-items:center;gap:8px;min-height:48px;padding:9px 14px`,
		`.verse-note{margin-top:16px;padding:14px 18px 14px 20px`,
		`.identity{display:grid;grid-template-columns:minmax(0,1fr) auto`,
		`.card-footer{flex:0 0 auto;margin-top:16px`,
		`background-position:center top`,
		`background-color:#13162B`,
	} {
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("fortune HTML missing %q", want)
		}
	}
	if got := strings.Count(request.HTML, `class="stat-label"`); got != 1 {
		t.Errorf("fortune stat labels = %d, want only the star caption", got)
	}
	if !strings.Contains(request.HTML, `<span class="stat-label">幸运星级</span>`) {
		t.Error("fortune star caption was removed")
	}
	if !strings.Contains(request.HTML, `.fortune-stats .stat-card:first-child{justify-content:center}`) {
		t.Error("single fortune result is not vertically centered")
	}
	if !strings.Contains(request.HTML, `.fortune-stats .stat-card:last-child{justify-content:center}`) {
		t.Error("fortune star group is not vertically centered")
	}
	if strings.Contains(request.HTML, `class="poster-bg"`) {
		t.Fatal("fortune HTML without a picture must keep the theme-gradient fallback")
	}
	if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") {
		t.Fatal("fortune HTML contains a public-network URL")
	}
	if strings.Contains(request.HTML, `<img src=""`) || strings.Contains(request.HTML, "data:image/svg+xml") {
		t.Fatal("fortune HTML rendered an empty or self-drawn SVG illustration")
	}
}
