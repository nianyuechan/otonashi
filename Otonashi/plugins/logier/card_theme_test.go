package logier_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

func assertCrystalPoster(t *testing.T, html string) {
	t.Helper()
	for _, banned := range []string{`class="journal-corner`, "http://", "https://", "<script", "<link", "@import", "@font-face", `src=""`, "data:image/svg+xml", "ZgotmplZ"} {
		if strings.Contains(html, banned) {
			t.Fatalf("poster contains %q", banned)
		}
	}
	for selector, filter := range map[string]string{".poster-panel{": "blur(20px) saturate(1.28)", ".poster-head .source-badge{": "blur(10px)"} {
		_, tail, ok := strings.Cut(html, selector)
		rule, _, _ := strings.Cut(tail, "}")
		for _, prefix := range []string{";", "-webkit-"} {
			if !ok || !strings.Contains(rule, prefix+"backdrop-filter:"+filter) {
				t.Errorf("%s missing %s glass filter %s", selector, prefix, filter)
			}
		}
	}
}

func TestCrystalPosterWideImageReuse(t *testing.T) {
	provider := posterTestProvider{image: posterTestImage(t, 900, 500)}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	sign, _ := newSignManager(t, &captureSender{}, logier.SignOptions{Illustration: provider, Quote: fixedQuote{text: "晨光"}}, nil, renderer, true)
	fortune, _ := newFortuneManager(t, &captureSender{}, logier.FortuneOptions{Illustration: provider}, nil, renderer, true)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		html := renderer.last().HTML
		assertCrystalPoster(t, html)
		if !strings.Contains(html, `class="paper poster poster--wide"`) || strings.Count(html, "data:image/") != 1 || strings.Count(html, "var(--poster)") != 2 {
			t.Fatal("wide poster must reuse one inline image for both layers")
		}
	}
	check(sign.HandleEvent(context.Background(), signGroupEvent(20, "#签到")))
	check(fortune.HandleEvent(context.Background(), fortuneGroupEvent(20, "今日运势")))
}

func TestCrystalReadings(t *testing.T) {
	renderer := &fakePluginRenderer{image: tarotFakePNG}
	tarot, _ := newTarotManager(t, &captureSender{}, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(0, 0)})
	gua, _ := newSuanGuaManager(t, &captureSender{}, logier.SuanGuaOptions{}, nil, renderer, storage.NewMemory())
	check := func(err error, width int) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		r := renderer.last()
		if r.Options.Width != width || width == 560 && r.Options.Height != 900 || r.Options.WaitSelector != "#ready" {
			t.Fatalf("unexpected reading viewport %+v", r.Options)
		}
		for _, want := range []string{`id="ready"`, "pre-wrap", "rgba(130,192,255,.18)", "rgba(148,166,255,.14)", "inset 0 1px 0 rgba(236,247,255,.26)", "#8FD3FF,#8CA8FF"} {
			if !strings.Contains(r.HTML, want) {
				t.Errorf("reading missing %q", want)
			}
		}
		for _, banned := range []string{"http://", "https://", "url(", "@font-face", "@import", "<img", "<script", "<link"} {
			if strings.Contains(r.HTML, banned) {
				t.Errorf("reading contains resource %q", banned)
			}
		}
	}
	check(tarot.HandleEvent(t.Context(), cpGroupEvent(10, 100, 20, "#塔罗牌")), 640)
	check(gua.HandleEvent(t.Context(), suanGuaGroupEvent(20, "#算一卦 明日出行")), 560)
}

func TestCPMarryCrystalCards(t *testing.T) {
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	fixedNow := func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) }
	marry := newMarryManager(t, &captureSender{}, logier.MarryOptions{
		Now: fixedNow, Rand: func(int) int { return 0 },
	}, nil, renderer, storage.NewMemory(), &fakeMarryQuerier{members: standardMarryMembers()})
	cp := newCPManager(t, &captureSender{}, logier.CPMakerOptions{
		Now: fixedNow, Rand: func(int) int { return 0 },
	}, map[string]any{"enabled": true}, renderer, storage.NewMemory(), &fakeCPQuerier{members: standardCPMembers()})
	check := func(err error, label string) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		r := renderer.last()
		if r.Options.Width != 480 || r.Options.Height != 640 || r.Options.DeviceScaleFactor != 2 ||
			r.Options.WaitUntil != sdk.WaitDocumentStable || r.Options.WaitSelector != "#ready" {
			t.Fatalf("%s viewport = %+v", label, r.Options)
		}
		for _, want := range []string{
			`id="ready"`,
			"background:linear-gradient(155deg,#0B132C 0%,#182D54 52%,#101A38 100%)",
			"radial-gradient(circle at 84% 10%,rgba(130,192,255,.18),transparent 39%)",
			"radial-gradient(ellipse at 8% 82%,rgba(148,166,255,.14),transparent 50%)",
			"inset 0 1px 0 rgba(236,247,255,.26)",
			"-webkit-backdrop-filter:blur(18px) saturate(1.22);backdrop-filter:blur(18px) saturate(1.22)",
			"linear-gradient(180deg,#8FD3FF,#8CA8FF) left center/3px calc(100% - 20px) no-repeat,rgba(214,234,255,.09)",
			"box-shadow:inset 0 0 0 1px rgba(182,218,255,.24)",
			"color:#F2F7FF",
			"color:#B8CBEB",
			"color:#9EDCFF",
		} {
			if !strings.Contains(r.HTML, want) {
				t.Errorf("%s card missing %q", label, want)
			}
		}
		for _, banned := range []string{"http://", "https://", "url(", "@font-face", "@import", "<img", "<script", "<link", "ZgotmplZ"} {
			if strings.Contains(r.HTML, banned) {
				t.Errorf("%s card contains resource %q", label, banned)
			}
		}
	}
	check(marry.HandleEvent(context.Background(), marryGroupEvent(10, 100, 20, "#今日老婆")), "marry")
	check(cp.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#今日CP")), "cp")
}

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
		`.poster-panel{position:relative;z-index:4;flex:0 0 auto`,
		`.poster-stage{flex:1 1 auto;min-height:458px`,
		`.poster-status{position:absolute;top:-15px`,
		`#content{display:flex;flex-direction:column;flex:0 0 auto;min-height:0}`,
		`.note{margin-top:16px;display:block;padding:14px 18px 14px 20px`,
		`.stats{margin-top:16px;grid-template-columns:repeat(3,minmax(0,1fr));gap:10px}`,
		`.card-footer{flex:0 0 auto;margin-top:16px`,
		`background-color:#F5F9FF`,
		`#EBF3FF 52%,#E5EEFF 100%`,
		`linear-gradient(165deg,rgba(244,249,255,.52),rgba(232,243,255,.64))`,
		`rgba(244,249,255,.10) 82%,rgba(244,249,255,.26) 94%,rgba(244,249,255,.40) 100%`,
		`inset 0 1px 0 rgba(255,255,255,.96)`,
		`--ink:#1E2C4C`,
	} {
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("sign HTML missing %q", want)
		}
	}
	if strings.Contains(request.HTML, `class="poster-bg"`) {
		t.Fatal("sign HTML without a picture must keep the theme-gradient fallback")
	}
	assertCrystalPoster(t, request.HTML)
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
		`background-color:#101A38`,
		`linear-gradient(165deg,rgba(14,24,52,.44),rgba(10,18,42,.58))`,
		`rgba(8,10,24,.12) 58%,rgba(8,10,24,.18) 78%,rgba(8,10,24,.30) 90%,rgba(8,10,24,.44) 100%`,
		`inset 0 1px 0 rgba(242,250,255,.46)`,
		`.luck-pill .value,.verse,.verse-caption,.stat-card .stat-label{text-shadow:0 1px 3px rgba(4,10,28,.45)}`,
		`--ink:#F2F7FF;--muted:#B8CBEB`,
		`linear-gradient(180deg,#8FD3FF,#8CA8FF)`,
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
	assertCrystalPoster(t, request.HTML)
}
