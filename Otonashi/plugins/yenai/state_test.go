package yenai

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// stateRuntimeFixture is a fully populated, entirely synthetic snapshot: every
// number is invented, so no real host value, account or group leaks into the
// test expectations.
func stateRuntimeFixture() StateRuntimeStatus {
	return StateRuntimeStatus{
		UptimeSeconds:         3*3600 + 25*60,
		OneBotConnected:       true,
		OneBotConnectTotal:    9,
		OneBotDisconnectTotal: 4,
		RunningPlugins:        25,

		CPUModel:        "Synthetic CPU 9000",
		LogicalCores:    16,
		ActiveCores:     3,
		CPUUsagePercent: 37.4,
		PerCorePercent:  []float64{1, 5, 12, 23, 34, 45, 56, 67, 78, 89, 99, 55, 22, 3, 0, 44},
		LoadAvg:         []float64{0.42, 0.55, 0.61},

		MemTotalBytes:   64 << 30,
		MemUsedBytes:    20 << 30,
		MemFreeBytes:    44 << 30,
		ProcessRSSBytes: 512 << 20,

		GoVersion:      "go1.25.5",
		OS:             "windows",
		Arch:           "amd64",
		HeapAllocBytes: 96 << 20,
		HeapSysBytes:   128 << 20,
		Goroutines:     123,
		NumGC:          7,

		DeliveredTotal:       1024,
		DroppedTotal:         2,
		QueueDepth:           3,
		MessagesTotal:        900,
		RenderRequestsTotal:  40,
		RenderFailuresTotal:  4,
		RenderFallbacksTotal: 6,
		TriggeredTotal:       88,
		FailedTotal:          3,
		TopPlugins: []StatePluginStat{
			{ID: "logier.sign", Count: 9},
			{ID: "yenai.assistant", Count: 12},
			{ID: "builtin.system", Count: 1},
		},
	}
}

// newStatePluginWithRuntime builds the state slice with the injected runtime and
// a fixed clock so the rendered time line is deterministic.
func newStatePluginWithRuntime(status StateRuntimeStatus) *statePlugin {
	clock := func() time.Time { return time.Date(2026, 12, 13, 21, 4, 5, 0, time.UTC) }
	return &statePlugin{
		options: StateOptions{
			RuntimeStatus: func(context.Context) StateRuntimeStatus { return status },
			Now:           clock,
			Location:      time.UTC,
		},
		heroes: newHelpHeroCache(clock),
	}
}

func stateContextForTest(text string, sender *fakeSender, renderer *fakeRenderer, members []sdk.GroupMemberInfo) *sdk.Context {
	c := newContext(textEvent(text), sender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	c.Permissions.IsMaster = true
	c.Query = &fakeQuerier{
		login:   sdk.LoginInfo{UserID: 10001, Nickname: "状态姬"},
		members: members,
	}
	c.Render = renderer
	return c
}

func TestStatePatternCoversProFormsOnly(t *testing.T) {
	cases := []struct {
		text  string
		match bool
		pro   bool
	}{
		{"#椰奶状态", true, false},
		{"#椰奶状态 ", true, false},
		{"#椰奶状态pro", true, true},
		{"#椰奶状态PRO", true, true},
		{"#椰奶状态 pro", true, true},
		{"#状态pro", true, true},
		{"#状态 pro", true, true},
		{"#状态", false, false},
		{"#统计", false, false},
		{"椰奶状态", false, false},
		{"#椰奶状态pro 附加参数", false, false},
		{"#状态prooo", false, false},
	}
	for _, tc := range cases {
		if got := stateProPattern.MatchString(tc.text); got != tc.match {
			t.Fatalf("%q match = %t, want %t", tc.text, got, tc.match)
		}
		if !tc.match {
			continue
		}
		if got := stateProRequested(tc.text); got != tc.pro {
			t.Fatalf("%q pro = %t, want %t", tc.text, got, tc.pro)
		}
	}
}

// TestStateProCardRendersInjectedRuntime proves the pro branch reaches the
// template: the core matrix, both detail blocks and the trigger ranking all use
// the injected, already sanitized snapshot.
func TestStateProCardRendersInjectedRuntime(t *testing.T) {
	sender := &fakeSender{}
	renderer := &fakeRenderer{image: &sdk.RenderImage{Data: []byte("png"), Format: "png"}}
	c := stateContextForTest("#椰奶状态pro", sender, renderer, []sdk.GroupMemberInfo{{UserID: 2, Nickname: "member"}})
	plugin := newStatePluginWithRuntime(stateRuntimeFixture())
	if _, err := plugin.handleState(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if len(renderer.requests) != 1 {
		t.Fatalf("render requests = %d", len(renderer.requests))
	}
	request := renderer.requests[0]
	for _, want := range []string{
		"PRO",
		"CPU 核心热力",
		"grid-8",
		"Go 运行时",
		"go1.25.5 · windows/amd64",
		"分发与渲染",
		"渲染", "请求 40 · 失败 4 · 兜底 6",
		"Top 插件触发",
		"yenai.assistant",
		"分发 1024", "消息 900 · 丢弃 2",
		"Synthetic CPU 9000 · 16 核 / 3 活跃",
		"id=\"ready\"",
	} {
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("pro card HTML is missing %q", want)
		}
	}
	if request.Options.Width != 760 || request.Options.DeviceScaleFactor != 2 {
		t.Fatalf("render options = %+v", request.Options)
	}
	// 16 cores over an 8 column grid is two rows; three trigger rows.
	if want := 271 + 464 + 125 + 112 + 12; request.Options.Height != want {
		t.Fatalf("pro height = %d, want %d", request.Options.Height, want)
	}
	if sender.last().Message[0].Type != "image" {
		t.Fatalf("pro card did not send the rendered image: %+v", sender.last())
	}
}

// TestStateStandardCardHidesProBlocks keeps the two versions visibly distinct.
func TestStateStandardCardHidesProBlocks(t *testing.T) {
	sender := &fakeSender{}
	renderer := &fakeRenderer{image: &sdk.RenderImage{Data: []byte("png"), Format: "png"}}
	c := stateContextForTest("#椰奶状态", sender, renderer, nil)
	plugin := newStatePluginWithRuntime(stateRuntimeFixture())
	if _, err := plugin.handleState(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	html := renderer.requests[0].HTML
	for _, unwanted := range []string{">PRO</span>", "CPU 核心热力", "Go 运行时", "Top 插件触发"} {
		if strings.Contains(html, unwanted) {
			t.Fatalf("standard card leaked the pro block %q", unwanted)
		}
	}
	for _, want := range []string{"运行插件", "25", "断连 4 · 连接 9"} {
		if !strings.Contains(html, want) {
			t.Fatalf("standard card is missing %q", want)
		}
	}
}

// TestStateProFallbackCarriesEveryNumber covers the no-image path: the pro
// version must still deliver its own numbers as text instead of a half card.
func TestStateProFallbackCarriesEveryNumber(t *testing.T) {
	sender := &fakeSender{}
	renderer := &fakeRenderer{}
	c := stateContextForTest("#椰奶状态 pro", sender, renderer, nil)
	plugin := newStatePluginWithRuntime(stateRuntimeFixture())
	if _, err := plugin.handleState(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	text := textOf(sender.last())
	for _, want := range []string{
		"音无 · 状态 · PRO",
		"在线：在线",
		"运行 3 小时 25 分",
		"CPU：37%（Synthetic CPU 9000 · 16 核 / 3 活跃）",
		"每核占用： #0 1% #1 5%",
		"运行态：",
		"Go：go1.25.5 · windows/amd64",
		"内存空闲：44.0 GiB",
		"负载：0.42 · 0.55 · 0.61",
		"链路：",
		"渲染：请求 40 · 失败 4 · 兜底 6",
		"Top 插件触发：",
		"yenai.assistant：12 次",
		"logier.sign：9 次",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("pro fallback is missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "成员快照：") {
		t.Fatalf("pro fallback invented members:\n%s", text)
	}
}

// TestStateWithoutOptionsDegrades keeps the zero-dependency constructor honest:
// unknown blocks read as an em dash and no empty parentheses appear.
func TestStateWithoutOptionsDegrades(t *testing.T) {
	sender := &fakeSender{}
	c := newContext(textEvent("#椰奶状态"), sender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	c.Permissions.IsMaster = true
	c.Query = &fakeQuerier{login: sdk.LoginInfo{UserID: 10001, Nickname: "状态姬"}}
	c.Render = nil
	if _, err := newStatePluginForTest().handleState(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	text := textOf(sender.last())
	for _, want := range []string{"音无 · 状态", "在线：离线", "CPU：—", "内存：—", "运行插件：0（断连 0 · 连接 0）"} {
		if !strings.Contains(text, want) {
			t.Fatalf("degraded fallback is missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "（）") {
		t.Fatalf("degraded fallback kept empty parentheses:\n%s", text)
	}
	if strings.Contains(text, "PRO") || strings.Contains(text, "每核占用") {
		t.Fatalf("degraded fallback reported pro-only blocks:\n%s", text)
	}
}

func TestStateCardHeightModel(t *testing.T) {
	// Measured in Chromium at 760 px: 469 px with the empty note, 464 px for a
	// single member row, 572 px for four rows (eight members, two columns).
	if got := stateCardHeight(stateCardData{}); got != 469+12 {
		t.Fatalf("standard height = %d, want %d", got, 469+12)
	}
	if got := stateCardHeight(stateCardData{Members: make([]stateMember, 8)}); got != 428+36*4+12 {
		t.Fatalf("standard height with members = %d", got)
	}
	if got := stateCardHeight(stateCardData{Members: make([]stateMember, 1)}); got != 428+36+12 {
		t.Fatalf("standard height with one member = %d", got)
	}
	pro := stateCardData{
		Pro:        true,
		HasCores:   true,
		GridCols:   8,
		Cores:      make([]stateCore, 16),
		HasTop:     true,
		TopPlugins: make([]statePluginRow, 2),
		Members:    make([]stateMember, 3),
	}
	// 271 pro base + (428 + 36*2 members) + (47*2 + 31 grid) + (24*2 + 40 top) + 12.
	if got, want := stateCardHeight(pro), 271+500+125+88+12; got != want {
		t.Fatalf("pro height = %d, want %d", got, want)
	}
	if got := stateCardHeight(stateCardData{Pro: true}); got != 271+469+12 {
		t.Fatalf("pro height without runtime = %d", got)
	}
	// The viewport stays within its documented bounds even for absurd input.
	huge := stateCardData{Pro: true, TopPlugins: make([]statePluginRow, 200), Members: make([]stateMember, 200)}
	if got := stateCardHeight(huge); got != 1500 {
		t.Fatalf("clamped height = %d, want 1500", got)
	}
}

func TestStateLevelsAndGridAreDiscrete(t *testing.T) {
	levels := map[float64]int{-10: 0, 0: 0, 4: 1, 50: 5, 95: 10, 100: 10, 130: 10}
	for percent, want := range levels {
		if got := stateLevel(percent); got != want {
			t.Fatalf("stateLevel(%v) = %d, want %d", percent, got, want)
		}
	}
	grids := map[int]int{0: 0, 1: 4, 8: 4, 12: 8, 16: 8, 32: 8, 64: 10}
	for cores, want := range grids {
		if got := stateGridColumns(cores); got != want {
			t.Fatalf("stateGridColumns(%d) = %d, want %d", cores, got, want)
		}
	}
}

func TestStateFormatting(t *testing.T) {
	durations := map[float64]string{0: "—", -5: "—", 90: "1 分", 3700: "1 小时 1 分", 90000: "1 天 1 小时"}
	for seconds, want := range durations {
		if got := stateDuration(seconds); got != want {
			t.Fatalf("stateDuration(%v) = %q, want %q", seconds, got, want)
		}
	}
	sizes := map[uint64]string{0: "0 KiB", 1536: "1 KiB", 5 << 20: "5 MiB", 3 << 30: "3.0 GiB"}
	for value, want := range sizes {
		if got := stateBytes(value); got != want {
			t.Fatalf("stateBytes(%d) = %q, want %q", value, got, want)
		}
	}
	if got := stateLoadAvg(nil); got != "—" {
		t.Fatalf("stateLoadAvg(nil) = %q", got)
	}
}

// TestStateHeroIsTrustedCSSOnly pins the injection surface: the provider data
// URI is the only thing that may reach template.CSS, and an empty URI keeps the
// gradient-only card.
func TestStateHeroIsTrustedCSSOnly(t *testing.T) {
	if got := (stateCardData{}).BackgroundCSS(); got != "none" {
		t.Fatalf("empty background = %q, want none", got)
	}
	uri := "data:image/jpeg;base64,AAAA"
	data := stateCardData{HeroURI: uri}
	if got, want := string(data.BackgroundCSS()), `url("`+uri+`")`; got != want {
		t.Fatalf("background css = %q, want %q", got, want)
	}

	sender := &fakeSender{}
	renderer := &fakeRenderer{}
	c := stateContextForTest("#椰奶状态", sender, renderer, nil)
	plugin := newStatePluginWithRuntime(stateRuntimeFixture())
	plugin.options.BackgroundImageWithOrigin = func(context.Context, BackgroundImageRequest) BackgroundImage {
		return BackgroundImage{URI: uri}
	}
	plugin.heroes = newHelpHeroCache(plugin.options.Now)
	if _, err := plugin.handleState(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if html := renderer.requests[0].HTML; !strings.Contains(html, `background-image: url("`+uri+`");`) {
		t.Fatalf("hero was not injected into the card CSS")
	}
}

// TestStateTemplateIsEmbedded guards the //go:embed asset and its parse step.
func TestStateTemplateIsEmbedded(t *testing.T) {
	tmpl := stateTemplate()
	if tmpl == nil {
		t.Fatal("state template is not embedded or does not parse")
	}
	if _, err := tmpl.Render(stateCardData{Title: "音无 · 状态"}); err != nil {
		t.Fatalf("render empty card: %v", err)
	}
}

// TestStateProIsReadFromEitherAlternative makes sure the second regular
// expression alternative (#状态pro) really reaches the pro branch.
func TestStateProIsReadFromEitherAlternative(t *testing.T) {
	for _, text := range []string{"#椰奶状态pro", "#椰奶状态 pro", "#状态pro", "#状态 pro", "#椰奶状态PRO"} {
		sender := &fakeSender{}
		renderer := &fakeRenderer{}
		c := stateContextForTest(text, sender, renderer, nil)
		plugin := newStatePluginWithRuntime(stateRuntimeFixture())
		if _, err := plugin.handleState(context.Background(), c); err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		if !strings.Contains(textOf(sender.last()), "音无 · 状态 · PRO") {
			t.Fatalf("%q did not open the pro card:\n%s", text, textOf(sender.last()))
		}
	}
}

// TestFormatCPUModel keeps the tail identifier that matters: vendor marks are
// stripped before the rune budget applies, so "i9-13980HX" survives.
func TestFormatCPUModel(t *testing.T) {
	cases := map[string]string{
		"13th Gen Intel(R) Core(TM) i9-13980HX":     "13th Gen Intel Core i9-13980HX",
		"AMD Ryzen 9 7950X 16-Core Processor":       "AMD Ryzen 9 7950X 16-Core",
		"Intel(R) Xeon(R) CPU E5-2670 v3 @ 2.30GHz": "Intel Xeon CPU E5-2670 v3 @ 2.30GHz",
		"Synthetic CPU 9000":                        "Synthetic CPU 9000",
		"  Ampere(R)   Altra(TM)   Processor  ":     "Ampere Altra",
		"":                                          "",
	}
	for raw, want := range cases {
		if got := formatCPUModel(raw); got != want {
			t.Fatalf("formatCPUModel(%q) = %q, want %q", raw, got, want)
		}
	}
	// truncateRunes keeps 36 runes and appends an ellipsis, so a truncated model
	// is 37 runes wide.
	if got := formatCPUModel("An Extremely Long Vendor Model Name That Cannot Fit The Budget"); len([]rune(got)) != 37 || !strings.HasSuffix(got, "…") {
		t.Fatalf("long model = %q (%d runes), want 36 runes plus an ellipsis", got, len([]rune(got)))
	}
}

// TestStateWindowsRuntimeReplacesLoadAvg proves the 2x3 grid stays full on a
// platform without loadavg: the fifth cell reports the process working set, and
// the pro chain block spends its fourth cell on the event composition instead of
// repeating the top row's connection counters (ADR 0026 §4).
func TestStateWindowsRuntimeReplacesLoadAvg(t *testing.T) {
	status := stateRuntimeFixture()
	status.LoadAvg = nil

	sender := &fakeSender{}
	renderer := &fakeRenderer{image: &sdk.RenderImage{Data: []byte("png"), Format: "png"}}
	c := stateContextForTest("#椰奶状态pro", sender, renderer, nil)
	plugin := newStatePluginWithRuntime(status)
	if _, err := plugin.handleState(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	html := renderer.requests[0].HTML
	for _, want := range []string{"进程常驻", "512 MiB", "事件构成", "消息 900 · 其他 124"} {
		if !strings.Contains(html, want) {
			t.Fatalf("windows pro card is missing %q", want)
		}
	}
	if strings.Contains(html, "负载") {
		t.Fatal("windows pro card still renders a load average cell")
	}
	if strings.Contains(html, "OneBot 断连") {
		t.Fatal("pro card repeats the OneBot connection counters")
	}
	// The top row keeps the standard-version contract.
	if !strings.Contains(html, "断连 4 · 连接 9") {
		t.Fatal("the top overview no longer shows the connection counters")
	}

	// The text fallback follows the same data model.
	renderer.image = nil
	if _, err := plugin.handleState(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	text := textOf(sender.last())
	for _, want := range []string{"进程常驻：512 MiB", "事件构成：消息 900 · 其他 124"} {
		if !strings.Contains(text, want) {
			t.Fatalf("windows pro fallback is missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "负载：—") || strings.Contains(text, "OneBot 断连") {
		t.Fatalf("windows pro fallback kept an empty or duplicated cell:\n%s", text)
	}
}

// TestStateHeroTogglesTheGlassClass keeps the two底态 separable in CSS: only a
// real hero URI may turn on the translucent glass layer.
func TestStateHeroTogglesTheGlassClass(t *testing.T) {
	plain := &fakeRenderer{image: &sdk.RenderImage{Data: []byte("png"), Format: "png"}}
	c := stateContextForTest("#椰奶状态", &fakeSender{}, plain, nil)
	if _, err := newStatePluginWithRuntime(stateRuntimeFixture()).handleState(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plain.requests[0].HTML, "class=\"stage\"") {
		t.Fatal("the no-hero card does not use the plain stage class")
	}

	withHero := &fakeRenderer{image: &sdk.RenderImage{Data: []byte("png"), Format: "png"}}
	c = stateContextForTest("#椰奶状态", &fakeSender{}, withHero, nil)
	plugin := newStatePluginWithRuntime(stateRuntimeFixture())
	plugin.options.BackgroundImageWithOrigin = func(context.Context, BackgroundImageRequest) BackgroundImage {
		return BackgroundImage{URI: "data:image/jpeg;base64,AAAA"}
	}
	plugin.heroes = newHelpHeroCache(plugin.options.Now)
	if _, err := plugin.handleState(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(withHero.requests[0].HTML, "class=\"stage has-hero\"") {
		t.Fatal("the hero card does not switch to the glass stage class")
	}
}
