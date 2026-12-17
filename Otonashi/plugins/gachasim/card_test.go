package gachasim

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestCardGeometryConstants(t *testing.T) {
	if got := tenGridHeight(); got != 460 {
		t.Fatalf("ten grid height = %d, want 460", got)
	}
	if got := tenCardHeight(); got != 860 {
		t.Fatalf("ten card height = %d, want 860", got)
	}
	if got := singleCardHeight(); got != 570 {
		t.Fatalf("single card height = %d, want 570", got)
	}
	if got := poolListHeight(); got != 356 {
		t.Fatalf("pool list height = %d, want 356", got)
	}
	if got := statusCardHeight(); got != 734 {
		t.Fatalf("status card height = %d, want 734", got)
	}
	if barWidth(0, 90) != 0 || barWidth(45, 90) != 100 || barWidth(90, 90) != 200 || barWidth(120, 90) != 200 || barWidth(1, 0) != 0 {
		t.Fatalf("barWidth mapping unexpected: %d %d %d %d", barWidth(0, 90), barWidth(45, 90), barWidth(90, 90), barWidth(120, 90))
	}
}

func TestTemplateStaticRules(t *testing.T) {
	if cardTemplateErr != nil || cardTemplate == nil {
		t.Fatalf("template load error: %v", cardTemplateErr)
	}
	for _, banned := range []string{"<script", `style="`, "http://", "https://", "@import", "url(", "<img", ".ttf", ".woff", ".otf", "cdn."} {
		if strings.Contains(cardHTML, banned) {
			t.Fatalf("card template contains banned %q", banned)
		}
	}
	for _, want := range []string{
		"760px", "28px", "opacity:.085", `id="ready"`, "GACHA SIM",
		`viewBox="0 0 200 8"`, `class="star"`, `{{.FooterLeft}}`, `{{.FooterRight}}`,
	} {
		if !strings.Contains(cardHTML, want) {
			t.Fatalf("card template missing %q", want)
		}
	}
	if !strings.Contains(cardHTML, "GACHA SIM") || !strings.Contains(cardHTML, `{{.FooterLeft}}`) || !strings.Contains(cardHTML, `{{.FooterRight}}`) {
		t.Fatal("card template lost brand copy")
	}
}

func TestResultViewHelpers(t *testing.T) {
	record := drawRecord{
		Name: "测试角色", Rarity: 5, Kind: "character", Pool: poolRole1, Pity: 90,
		IsUp: true, IsBigGuarantee: true, IsEpitomized: true,
	}
	view := buildResultView(record)
	if view.KindLabel != "角色" || len(view.Stars) != 5 || view.PityLabel != "第 90 抽" {
		t.Fatalf("result view = %+v", view)
	}
	mustContain(t, view.Badge, "UP", "大保底", "定轨")
	if view.Accent < 0 || view.Accent >= 7 || accentFor("测试角色") != view.Accent || accentFor("测试角色") != accentFor("测试角色") {
		t.Fatalf("accent = %d, want deterministic 0..6", view.Accent)
	}
	weapon := buildResultView(drawRecord{Name: "测试武器", Rarity: 3, Kind: "weapon", Pool: poolWeapon})
	if weapon.KindLabel != "武器" || len(weapon.Stars) != 3 || weapon.PityLabel != "" || weapon.Badge != "" {
		t.Fatalf("weapon view = %+v", weapon)
	}
}

func TestDrawCardRenderingEscapingAndOptions(t *testing.T) {
	env := newTestEnv(t)
	malicious := `<script>alert("x")</script>`
	cfg := env.config(map[string]any{
		"use_picture":      true,
		"up5_role_banner1": []string{malicious},
	})
	dayKey, weekKey := timeKeys(env.now, env.loc)
	env.store.putState(t, env.stateKey(0, 3001), userState{
		Version: stateVersion, DayKey: dayKey, WeekKey: weekKey, CoinDay: dayKey,
		Pink: 100, Blue: 100,
		Role: poolState{Pity5: 89, Guarantee5: true},
	})
	env.rng.reset(9999)
	result, err := env.call("gachasim.single", env.contextFor("#单抽", cfg, 0, 3001))
	if err != nil || result != sdk.Stop {
		t.Fatalf("single card = %v, %v", result, err)
	}
	requests := env.renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("render requests = %d, want 1", len(requests))
	}
	request := requests[0]
	if request.Options.Width != 760 || request.Options.Height != 570 || request.Options.DeviceScaleFactor != 2 ||
		request.Options.WaitUntil != sdk.WaitDocumentStable || request.Options.WaitSelector != "#ready" ||
		!request.Options.OmitBackground || request.Options.CaptureSelector != ".card" {
		t.Fatalf("render options = %+v", request.Options)
	}
	html := request.HTML
	for _, want := range []string{
		"GACHA SIM", "单抽", "角色活动祈愿 · 1 期",
		`&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;`,
		"OTONASHI · 音无", "GACHA SIM · 模拟抽卡", `id="ready"`,
		`class="star"`, `class="element-bar"`, `class="results results--single"`,
		"五星垫抽 0 / 90", "四星垫抽 0 / 10", "五星小保底 · 四星小保底",
		`width="0"`, "今日 1 抽 · 五星 1 个", "纠缠之缘（粉球）99",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("card HTML missing %q", want)
		}
	}
	for _, banned := range []string{"<script", `style="`, "http://", "https://", "onerror=", "url("} {
		if strings.Contains(html, banned) {
			t.Fatalf("card HTML contains banned %q", banned)
		}
	}
	last := env.sender.last()
	if len(last.Message) != 1 || last.Message[0].Type != "image" {
		t.Fatalf("reply = %+v", last)
	}
	decoded, format, err := decodeCard(last.Message[0])
	if err != nil || format != "png" || !bytes.Equal(decoded, testPNG(t)) {
		t.Fatalf("card payload format=%s err=%v", format, err)
	}
}

func TestTenPullCardRendering(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(map[string]any{"use_picture": true})
	dayKey, weekKey := timeKeys(env.now, env.loc)
	env.store.putState(t, env.stateKey(0, 3002), userState{
		Version: stateVersion, DayKey: dayKey, WeekKey: weekKey, CoinDay: dayKey,
		Pink: 100, Blue: 100,
		Role: poolState{Pity5: 89, Guarantee5: true},
	})
	env.rng.reset(9999)
	result, err := env.call("gachasim.ten", env.contextFor("#十连", cfg, 0, 3002))
	if err != nil || result != sdk.Stop {
		t.Fatalf("ten card = %v, %v", result, err)
	}
	requests := env.renderer.snapshot()
	if len(requests) != 1 || requests[0].Options.Height != 860 {
		t.Fatalf("ten render requests = %d options=%+v", len(requests), requests[0].Options)
	}
	html := requests[0].HTML
	if count := strings.Count(html, `class="result rarity-`); count != 10 {
		t.Fatalf("ten card result tiles = %d, want 10", count)
	}
	for _, want := range []string{`class="results"`, "本次五星 1 / 四星 0", "五星垫抽 9 / 90", "四星垫抽 9 / 10", "今日 10 抽 · 五星 1 个"} {
		if !strings.Contains(html, want) {
			t.Fatalf("ten card missing %q", want)
		}
	}
	if strings.Contains(html, `class="results results--single"`) || strings.Contains(html, `style="`) || strings.Contains(html, "<script") {
		t.Fatal("ten card contains single layout, inline style or script")
	}
}

func TestStatusCardRendering(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(map[string]any{"use_picture": true})
	dayKey, weekKey := timeKeys(env.now, env.loc)
	seeded := userState{
		Version: stateVersion, DayKey: dayKey, WeekKey: weekKey, CoinDay: dayKey,
		Pink: 7, Blue: 3,
		Role:     poolState{Pity5: 73, Pity4: 9, Guarantee5: true, Guarantee4: true},
		Weapon:   poolState{Pity5: 61, Pity4: 3, Guarantee5: true, EpitomizedTarget: 2, FatePoints: 2},
		Standard: poolState{Pity5: 12, Pity4: 1},
		Today: periodStats{Pulls: 20, FiveCount: 2, FiveStars: []fiveStarRecord{
			{Name: "测试五星A", Pool: "角色池 1 期", Pity: 90, IsUp: true, IsBigGuarantee: true},
			{Name: "测试五星B", Pool: "武器池", Pity: 80, IsUp: true, IsEpitomized: true},
		}},
		Week: periodStats{Pulls: 50, FiveCount: 1, FiveStars: []fiveStarRecord{{Name: "本周金", Pool: "角色池 2 期", Pity: 30, IsUp: true}}},
	}
	env.store.putState(t, env.stateKey(0, 3001), seeded)
	result, err := env.call("gachasim.status", env.contextFor("#我的抽卡", cfg, 0, 3001))
	if err != nil || result != sdk.Stop {
		t.Fatalf("status card = %v, %v", result, err)
	}
	requests := env.renderer.snapshot()
	if len(requests) != 1 || requests[0].Options.Height != 734 {
		t.Fatalf("status render requests = %d options=%+v", len(requests), requests[0].Options)
	}
	html := requests[0].HTML
	for _, want := range []string{
		`class="pool-list"`, `class="pool-card"`, "角色活动祈愿（1/2 期共享保底）",
		"五星 73 / 90", "五星大保底 · 四星大保底", "定轨：鹤鸣余音 ｜ 命定值 2/2",
		"常驻池无 UP 保底", "常驻祈愿",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("status card missing %q", want)
		}
	}
	for _, want := range []string{
		"今日 20 抽 · 五星 2 个：测试五星A（90抽·UP·大保底）、测试五星B（80抽·UP·定轨）",
		"本周 50 抽 · 五星 1 个：本周金（30抽·UP）",
		"width=\"162\"", "width=\"180\"", "width=\"152\"", "width=\"60\"", "width=\"26\"", "width=\"20\"",
		"纠缠之缘（粉球）7 · 相遇之缘（蓝球）3", "OTONASHI · 音无", "GACHA SIM · 模拟抽卡", `id="ready"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("status card missing %q", want)
		}
	}
	if count := strings.Count(html, `class="pool-card"`); count != 3 {
		t.Fatalf("status pool cards = %d, want 3", count)
	}
	for _, banned := range []string{`style="`, "<script", "http://", "https://", "<img", "url("} {
		if strings.Contains(html, banned) {
			t.Fatalf("status card contains banned %q", banned)
		}
	}
}

func TestCardRenderFallbackBranches(t *testing.T) {
	t.Run("renderer failure", func(t *testing.T) {
		env := newTestEnv(t)
		cfg := env.config(map[string]any{"use_picture": true})
		env.renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
			return sdk.RenderOutcome{Err: errors.New("render timeout")}
		}
		env.rng.reset(9999)
		result, err := env.call("gachasim.single", env.contextFor("#单抽", cfg, 0, 3001))
		if err != nil || result != sdk.Stop {
			t.Fatalf("handler = %v, %v", result, err)
		}
		if len(env.renderer.snapshot()) != 1 {
			t.Fatal("renderer was not attempted")
		}
		mustContain(t, env.sender.lastText(), "【单抽 · 角色活动祈愿 · 1 期】", "★★★", "五星垫抽 1 / 90", "本次结果：五星 0 · 四星 0 · 三星 1")
		if last := env.sender.last(); len(last.Message) != 1 || last.Message[0].Type != "text" {
			t.Fatalf("fallback reply = %+v", last)
		}
	})

	t.Run("oversize corrupt render bytes", func(t *testing.T) {
		env := newTestEnv(t)
		cfg := env.config(map[string]any{"use_picture": true})
		env.renderer.data = bytes.Repeat([]byte{0x01}, pluginkit.MaxCardBytes+128)
		env.rng.reset(9999)
		if _, err := env.call("gachasim.ten", env.contextFor("#十连", cfg, 0, 3001)); err != nil {
			t.Fatal(err)
		}
		mustContain(t, env.sender.lastText(), "【十连 · 角色活动祈愿 · 1 期】", "本次结果：五星 0 · 四星 1 · 三星 9")
		if last := env.sender.last(); len(last.Message) != 1 || last.Message[0].Type != "text" {
			t.Fatalf("fallback reply = %+v", last)
		}
	})

	t.Run("use_picture false skips render", func(t *testing.T) {
		env := newTestEnv(t)
		cfg := env.config(map[string]any{"use_picture": false})
		env.rng.reset(9999)
		if _, err := env.call("gachasim.single", env.contextFor("#单抽", cfg, 0, 3001)); err != nil {
			t.Fatal(err)
		}
		if len(env.renderer.snapshot()) != 0 {
			t.Fatal("use_picture=false still rendered")
		}
		mustContain(t, env.sender.lastText(), "【单抽 · 角色活动祈愿 · 1 期】")
	})

	t.Run("nil renderer falls back", func(t *testing.T) {
		env := newTestEnv(t)
		cfg := env.config(map[string]any{"use_picture": true})
		ctx := env.contextFor("#单抽", cfg, 0, 3001)
		ctx.Render = nil
		env.rng.reset(9999)
		if _, err := env.call("gachasim.single", ctx); err != nil {
			t.Fatal(err)
		}
		mustContain(t, env.sender.lastText(), "【单抽 · 角色活动祈愿 · 1 期】")
		if len(env.renderer.snapshot()) != 0 {
			t.Fatal("nil renderer somehow reached the fake renderer")
		}
	})

	t.Run("status render failure falls back to text", func(t *testing.T) {
		env := newTestEnv(t)
		cfg := env.config(map[string]any{"use_picture": true})
		env.renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
			return sdk.RenderOutcome{}
		}
		if _, err := env.call("gachasim.status", env.contextFor("#抽卡保底", cfg, 0, 3001)); err != nil {
			t.Fatal(err)
		}
		mustContain(t, env.sender.lastText(), "【抽卡保底一览】", "角色活动祈愿（1/2 期共享保底）", "武器活动祈愿", "常驻祈愿", "今日 0 抽", "本周 0 抽")
	})
}
