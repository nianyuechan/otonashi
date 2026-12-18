package ui

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"
)

func TestEmbeddedAssetsAreCompleteAndImmutable(t *testing.T) {
	index := Index()
	if index.Name != "index.html" || len(index.Body) == 0 {
		t.Fatalf("index asset = %+v", index)
	}
	if index.ContentType != "text/html; charset=utf-8" {
		t.Fatalf("index content type = %q", index.ContentType)
	}
	if !strings.HasPrefix(index.ETag, `"`) || !strings.HasSuffix(index.ETag, `"`) {
		t.Fatalf("index etag = %q", index.ETag)
	}
	for _, name := range []string{
		"app.css",
		"app.js",
		"app-core.js",
		"app-modals.js",
		"app-view-overview.js",
		"app-view-plugins.js",
		"app-view-help.js",
		"app-view-logs.js",
		"app-view-system.js",
		"favicon.svg",
		"control-bg.webp",
	} {
		asset, ok := AssetByName(name)
		if !ok || len(asset.Body) == 0 || asset.ETag == "" {
			t.Fatalf("asset %s = %+v ok=%v", name, asset, ok)
		}
	}
	if asset, ok := AssetByName("control-bg.webp"); !ok || asset.ContentType != "image/webp" {
		t.Fatalf("control-bg.webp = %+v ok=%v", asset, ok)
	}
}

func TestAssetByNameRejectsTraversal(t *testing.T) {
	for _, name := range []string{"", ".", "..", "../app.css", `..\app.css`, "nested/app.css", "assets/control-bg.webp", "control-bg.webp/..", "missing.css"} {
		if _, ok := AssetByName(name); ok {
			t.Fatalf("AssetByName(%q) unexpectedly succeeded", name)
		}
	}
}

func TestContentTypeMapping(t *testing.T) {
	cases := map[string]string{
		"index.html":           "text/html; charset=utf-8",
		"app.css":              "text/css; charset=utf-8",
		"app.js":               "text/javascript; charset=utf-8",
		"app-core.js":          "text/javascript; charset=utf-8",
		"app-modals.js":        "text/javascript; charset=utf-8",
		"app-view-overview.js": "text/javascript; charset=utf-8",
		"app-view-plugins.js":  "text/javascript; charset=utf-8",
		"app-view-system.js":   "text/javascript; charset=utf-8",
		"app-view-help.js":     "text/javascript; charset=utf-8",
		"app-view-logs.js":     "text/javascript; charset=utf-8",
		"favicon.svg":          "image/svg+xml",
		"control-bg.webp":      "image/webp",
		"control-bg.jpg":       "image/jpeg",
		"control-bg.jpeg":      "image/jpeg",
		"control-bg.png":       "image/png",
		"other.bin":            "application/octet-stream",
	}
	for name, want := range cases {
		if got := contentType(name); got != want {
			t.Fatalf("contentType(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestThemeTransitionAndSunMoonContract(t *testing.T) {
	js := allJavaScript(t)
	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)

	// 阶段 T：日月双态图标。旧的带点月亮必须消失，两枚新图标必须存在。
	for _, want := range []string{
		`sun: '<svg viewBox="0 0 24 24"`,
		`moon: '<svg viewBox="0 0 24 24"`,
		`<circle cx="12" cy="12" r="4.2"/>`,
		`<path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z"/>`,
		`<path d="M18.5 3.5v4M16.5 5.5h4"/>`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("sun/moon icon contract missing %q", want)
		}
	}
	if strings.Contains(js, `theme: '<svg`) {
		t.Fatal("the ambiguous dotted-moon theme icon must be removed")
	}
	// 月面内部不得再画斑点 / 短线。
	moonAt := strings.Index(js, `moon: '<svg`)
	if moonAt < 0 {
		t.Fatal("the moon icon is missing")
	}
	moonBlock := js[moonAt:]
	if end := strings.Index(moonBlock, "'</svg>'"); end > 0 {
		moonBlock = moonBlock[:end]
	}
	for _, spot := range []string{`M12 7v2`, `M12 15v2`, `M7 12h2`, `M15 12h2`} {
		if strings.Contains(moonBlock, spot) {
			t.Fatalf("the moon face must not carry the old %q speckles", spot)
		}
	}

	// 双层叠放 DOM 与 CSS 显隐过渡。
	for _, want := range []string{
		`class="icon-btn theme-cycle-btn"`,
		`class="theme-icon theme-icon--sun"`,
		`class="theme-icon theme-icon--moon"`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("the stacked theme icon markup is missing %q", want)
		}
	}
	for _, want := range []string{
		`.theme-cycle-btn {`,
		`.theme-icon {`,
		`html[data-theme="mist"] .theme-icon--sun,`,
		`html[data-theme="midnight"] .theme-icon--moon {`,
		`html[data-theme="mist"] .theme-icon--moon {`,
		`html[data-theme="midnight"] .theme-icon--sun {`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("app.css missing theme icon rule %q", want)
		}
	}
	// 隐藏态的图标必须旋转缩小并完全透明。
	mistMoon := cssRuleBody(t, css, `html[data-theme="mist"] .theme-icon--moon`)
	if !strings.Contains(mistMoon, "opacity: 0;") || !strings.Contains(mistMoon, "rotate(-75deg)") {
		t.Fatal("the hidden moon icon must fade out and rotate away")
	}
	midnightSun := cssRuleBody(t, css, `html[data-theme="midnight"] .theme-icon--sun`)
	if !strings.Contains(midnightSun, "opacity: 0;") || !strings.Contains(midnightSun, "rotate(75deg)") {
		t.Fatal("the hidden sun icon must fade out and rotate away")
	}
	// 切换必须来自 CSS 变量与合成器曲线，而不是常驻的逐元素色彩过渡。
	iconTransition := cssRuleBody(t, css, ".theme-icon")
	if !strings.Contains(iconTransition, "transition:") || !strings.Contains(iconTransition, "var(--ease-fluid)") {
		t.Fatal("the theme icon must cross-fade through the shared easing variables")
	}

	// View Transition 径向圆波：WAAPI + clipPath + 伪元素。
	for _, want := range []string{
		`document.startViewTransition(`,
		`pseudoElement: '::view-transition-new(root)'`,
		`clipPath: [`,
		`circle(0px at`,
		`function themeTransitionOrigin(`,
		`function themeMotionReduced(`,
		`activeThemeTransition.skipTransition()`,
		`root.dataset.themeVt = '1'`,
		`delete root.dataset.themeVt`,
		`dataset.themeFading = '1'`,
		`delete document.documentElement.dataset.themeFading`,
		`duration: 460`,
		`cubic-bezier(0.22, 1, 0.36, 1)`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("the theme transition contract is missing %q", want)
		}
	}
	// 点击源必须一路传到 setTheme。
	for _, want := range []string{
		`setTheme(actionEl.dataset.theme, actionEl)`,
		`setTheme(state.theme === 'midnight' ? 'mist' : 'midnight', actionEl)`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("the theme switch must pass the click origin, missing %q", want)
		}
	}

	// CSS：截帧冻结守卫、降级交叉过渡、View Transition 伪元素规则。
	for _, want := range []string{
		`html[data-theme-vt="1"] *,`,
		`html[data-theme-vt="1"] *::before,`,
		`html[data-theme-vt="1"] *::after {`,
		`transition-duration: 0s !important;`,
		`html[data-theme-fading="1"] body,`,
		`html[data-theme-fading="1"] .ambient__portrait {`,
		`::view-transition-old(root),`,
		`::view-transition-new(root) {`,
		`mix-blend-mode: normal;`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("app.css missing theme transition rule %q", want)
		}
	}
	// 降级通路不得给卡片加常驻色彩过渡。
	if strings.Contains(css, "html[data-theme-fading=\"1\"] .panel") ||
		strings.Contains(css, "html[data-theme-fading=\"1\"] .pulse-card") {
		t.Fatal("the fallback fade must not give cards a permanent colour transition")
	}
	// 冻结守卫必须能覆盖伪元素。
	guardAt := strings.Index(css, `html[data-theme-vt="1"] *,`)
	if guardAt < 0 {
		t.Fatal("the theme transition freeze guard is missing")
	}
	guard := css[guardAt:]
	if end := strings.Index(guard, "}"); end > 0 {
		guard = guard[:end]
	}
	if !strings.Contains(guard, "transition-duration: 0s !important;") {
		t.Fatal("the theme transition freeze guard must disable transitions")
	}
	for _, pseudo := range []string{`html[data-theme-vt="1"] *::before,`, `html[data-theme-vt="1"] *::after {`} {
		if !strings.Contains(guard, pseudo) {
			t.Fatalf("the freeze guard must cover %q", pseudo)
		}
	}

	// 全站红线：零 .style / 零内联 style / 零 window.confirm（含注释）。
	if strings.Contains(js, ".style") || strings.Contains(js, `style="`) {
		t.Fatal("the console must not use inline styles under style-src 'self'")
	}
	if strings.Contains(js, "window.confirm") {
		t.Fatal("the console must not fall back to the native window.confirm dialog")
	}
}

func TestThemeAndBackgroundContract(t *testing.T) {
	index := string(Index().Body)
	for _, want := range []string{
		`data-theme="mist"`,
		`data-aura="cool"`,
		`content="light dark"`,
		`content="#E8EDF8"`,
	} {
		if !strings.Contains(index, want) {
			t.Fatalf("index.html missing %q", want)
		}
	}

	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)
	for _, want := range []string{
		`:root,`,
		`html[data-theme="mist"]`,
		`html[data-theme="midnight"]`,
		`html[data-aura="warm"]`,
		`html[data-aura="lavender"]`,
		`html[data-aura="aqua"]`,
		`--portrait-top: 0;`,
		`--portrait-right: 0;`,
		`--portrait-height: min(100vh, 1000px);`,
		`body[data-stage] .ambient__portrait`,
		`html[data-theme="mist"] body[data-stage] .ambient__portrait[data-orient="portrait"]`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("app.css missing %q", want)
		}
	}
	if strings.Contains(css, "--portrait-top: 14vh;") {
		t.Fatal("app.css still contains the old inset portrait top")
	}
	if strings.Count(css, "--portrait-top: 0;") < 2 ||
		strings.Count(css, "--portrait-right: 0;") < 2 ||
		strings.Count(css, "--portrait-height: min(100vh, 1000px);") < 2 {
		t.Fatal("mist and midnight must share the edge-to-edge portrait geometry")
	}

	js := allJavaScript(t)
	for _, want := range []string{
		"THEME_KEY = 'otonashi.control.theme'",
		"function navPluginCount(",
		"function pluginIsShared(",
		"function detectPortraitAura(",
		"document.documentElement.dataset.aura",
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("app.js missing %q", want)
		}
	}
	if strings.Contains(js, ".style") || strings.Contains(js, `style="`) {
		t.Fatal("app.js must not use inline styles under style-src 'self'")
	}
}

func TestPluginSuiteAggregationContract(t *testing.T) {
	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)
	for _, want := range []string{
		`.plugin-directory__toolbar {`,
		`.plugin-summary__visible {`,
		`.plugin-layout {`,
		`.plugin-list--suites {`,
		`.plugin-card--suite {`,
		`.plugin-card--suite.is-expanded {`,
		`.plugin-suite__tags {`,
		`.plugin-suite__children {`,
		`.plugin-suite-row {`,
		`.plugin-status--on {`,
		`.plugin-status--off {`,
		`.plugin-status--shared {`,
		`.plugin-status--mixed {`,
		`.btn--temporary {`,
		`.btn--config {`,
		`.config-head__side {`,
		`.config-sidenav {`,
		`.config-sidenav__list {`,
		`.config-sidenav__item {`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("app.css missing plugin-suite contract %q", want)
		}
	}
	// 阶段 R：子功能栏固定在左侧竖排，宽度落在 210–224px 区间。
	sidenavCSS := cssRuleBody(t, css, ".config-sidenav")
	if !strings.Contains(sidenavCSS, "flex: 0 0 218px;") || !strings.Contains(sidenavCSS, "flex-direction: column;") {
		t.Fatal("the suite sidenav must stay a fixed vertical column on the left")
	}
	footStart := strings.Index(css, "\n.plugin-card__foot {")
	if footStart < 0 {
		t.Fatal("app.css missing .plugin-card__foot")
	}
	footStart++
	footEnd := strings.Index(css[footStart:], `}`)
	if footEnd < 0 {
		t.Fatal("app.css has an unterminated .plugin-card__foot rule")
	}
	if foot := css[footStart : footStart+footEnd]; !strings.Contains(foot, `margin-top: auto;`) {
		t.Fatal("plugin card footer must pin to the card bottom with margin-top: auto")
	}

	js := allJavaScript(t)
	for _, want := range []string{
		`const PLUGIN_TITLES = Object.freeze({`,
		`'logier.illustration': '共享图库'`,
		`const PLUGIN_DESCRIPTIONS = Object.freeze({`,
		`const PLUGIN_SUITES = Object.freeze({`,
		`logier: Object.freeze({`,
		`webpage: Object.freeze({`,
		`marker: 'logier.*'`,
		`marker: 'webpage*'`,
		`const PLUGIN_GROUP_ORDER = Object.freeze([`,
		`'builtin.system',`,
		`function suiteForPluginId(`,
		`function buildPluginGroups(`,
		`function pluginTitleMatches(`,
		`function pluginQueryMatches(`,
		`function pluginMatchesMode(`,
		`const titleHit = Boolean(query && !metaHit`,
		`filters: { query: '', mode: 'all', layout: 'suite', expanded: {} }`,
		`function pluginSuiteCard(`,
		`function pluginSuiteRow(`,
		`function pluginDisplayTitle(`,
		`modeButton('configurable', '可配置')`,
		`data-action="plugin-layout"`,
		`layoutButton('flat', '全部平铺')`,
		`按套件`,
		`全部平铺`,
		`个插件组 · <strong>${totals.pluginTotal}</strong> 个运行模块`,
		`data-suite-card`,
		`data-suite-row`,
		`子功能 (`,
		`共享资源配置`,
		`共享图库`,
		`plugin-status--mixed`,
		`plugin-status--shared`,
		`plugin-status--on`,
		`btn--temporary`,
		`btn--config`,
		`配置 (${count} 项)`,
		`仅本次运行生效`,
		`function openSuiteConfig(`,
		`function switchConfigSub(`,
		`function configTogglePlugin(`,
		`function configSidenavHTML(`,
		`data-action="config-subtab"`,
		`data-action="config-toggle"`,
		`config-head__life`,
		`未保存的修改，切换后会丢弃`,
		`configSidenavHTML()`,
		`function configToolbarHTML()`,
		`suiteKey: options.suiteKey`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("app.js missing plugin-suite contract %q", want)
		}
	}
	suiteStart := strings.Index(js, `logier: Object.freeze({`)
	suiteEnd := strings.Index(js, `webpage: Object.freeze({`)
	if suiteStart < 0 || suiteEnd < 0 || suiteStart >= suiteEnd {
		t.Fatal("app.js missing the logier suite block before the webpage suite")
	}
	logierSuite := js[suiteStart:suiteEnd]
	illustrationAt := strings.Index(logierSuite, `'logier.illustration',`)
	signAt := strings.Index(logierSuite, `'logier.sign',`)
	if illustrationAt < 0 || signAt < 0 || illustrationAt > signAt {
		t.Fatal("shared illustration resource must lead the logier suite")
	}
	if !strings.Contains(js, `standalone.forEach((plugin) => groups.push({ kind: 'plugin', key: `) {
		t.Fatal("unmapped extension plugins must fall back to standalone cards")
	}
	if strings.Contains(js, `id="plugin-shared-group"`) || strings.Contains(js, `plugin-group--shared`) {
		t.Fatal("shared resources must live inside the logier suite, not in a trailing group")
	}
	bodyStart := strings.Index(js, `function configSheetInnerHTML(`)
	if bodyStart < 0 {
		t.Fatal("app.js missing configSheetInnerHTML")
	}
	bodyEnd := strings.Index(js[bodyStart:], `function renderConfigSheet(`)
	if bodyEnd < 0 {
		t.Fatal("app.js missing renderConfigSheet after configSheetInnerHTML")
	}
	sheet := js[bodyStart : bodyStart+bodyEnd]
	sidenavAt := strings.Index(sheet, `configSidenavHTML()`)
	toolbarAt := strings.Index(sheet, `configToolbarHTML()`)
	if sidenavAt < 0 || toolbarAt < 0 || sidenavAt > toolbarAt {
		t.Fatal("the vertical suite sidenav must render before the compact layer toolbar inside the sheet body")
	}
	// 阶段 R：顶部药丸与两块常驻长提示横幅已整体移除。
	for _, stale := range []string{`config-suite-tabs`, `configContextHTML(`, `class="layer-note"`, `class="config-context`} {
		if strings.Contains(sheet, stale) {
			t.Fatalf("the config sheet must not keep the legacy %q block", stale)
		}
	}
	for _, stale := range []string{`function configSuiteTabsHTML(`, `function configContextHTML(`, `function layerNote(`} {
		if strings.Contains(js, stale) {
			t.Fatalf("app.js must not keep the legacy %q helper", stale)
		}
	}
	for _, stale := range []string{
		`SHARED CONFIG`,
		`NO LIFECYCLE`,
		`NO SCHEMA`,
		`PARAM `,
		`Load/Unload`,
		`分群开关`,
		`参数丰富`,
		`个条目`,
		`切片`,
		`modeButton('params'`,
		`modeButton('switches'`,
		`PLUGIN SETTINGS`,
		`SHARED SETTINGS`,
		`SCHEMA WRITABLE`,
		`READ ONLY`,
	} {
		if strings.Contains(js, stale) {
			t.Fatalf("app.js retained plugin-directory jargon %q", stale)
		}
	}
}

func TestGuobaConfigSheetContract(t *testing.T) {
	js := allJavaScript(t)
	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)

	// 阶段 R：锅巴式弹窗骨架。
	for _, want := range []string{
		`function configSidenavHTML(`,
		`function configToolbarHTML(`,
		`function fieldSwitch(`,
		`function fieldReveal(`,
		`class="config-sidenav"`,
		`class="config-main`,
		`class="config-content"`,
		`class="config-toolbar"`,
		`data-action="field-switch"`,
		`data-action="field-reveal"`,
		`data-action="field-inherit"`,
		`class="switch__track"`,
		`class="switch__knob"`,
		`已覆写`,
		`继承中`,
		`恢复继承`,
		`👁`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("guoba config sheet missing %q", want)
		}
	}

	// 三方格开关已换成拨动开关；旧三态与旧横幅彻底移除。
	for _, stale := range []string{`data-action="field-tri"`, `class="tri"`, `class="layer-note"`, `class="config-context`} {
		if strings.Contains(js, stale) {
			t.Fatalf("the config sheet must not keep the legacy %q markup", stale)
		}
	}

	// CSS 骨架：左竖栏、右侧独立滚动、吸底页脚、拨动开关、密文显隐。
	for _, want := range []string{
		`.config-sidenav {`,
		`.config-sidenav__item {`,
		`.config-main {`,
		`.config-content {`,
		`.config-toolbar {`,
		`.config-foot {`,
		`.switch {`,
		`.switch__track {`,
		`.switch__knob {`,
		`.switch-wrap {`,
		`.secret-wrap {`,
		`.secret-eye {`,
		`.field__row {`,
		`.field__help {`,
		`.field__badge {`,
		`.tag-add .btn {`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("app.css missing guoba config rule %q", want)
		}
	}

	// 中文标题不再逐字断行，key 仍保留任意位置断行；窄屏回到整行且解除宽度上限。
	title := cssRuleBody(t, css, ".field__title")
	if !strings.Contains(title, "flex: 0 0 auto;") || !strings.Contains(title, "max-width: 62%;") {
		t.Fatal("the field title column must stay at its content width")
	}
	titleStrong := cssRuleBody(t, css, ".field__title strong")
	if !strings.Contains(titleStrong, "white-space: nowrap;") || !strings.Contains(titleStrong, "word-break: keep-all;") {
		t.Fatal("the Chinese field title must not break into single characters")
	}
	if strings.Contains(titleStrong, "overflow-wrap: anywhere;") {
		t.Fatal("the field title must not inherit arbitrary character wrapping")
	}
	fieldKey := cssRuleBody(t, css, ".field__key")
	if !strings.Contains(fieldKey, "overflow-wrap: anywhere;") {
		t.Fatal("long YAML keys must still be able to wrap")
	}
	if !strings.Contains(css, "flex: 1 1 100%;") || !strings.Contains(css, "max-width: none;") {
		t.Fatal("the narrow viewport title rule must reset the desktop max-width")
	}

	// 「[添加]」必须单行：竖折成「添\n加」是本阶段要根治的排版事故。
	tagAdd := cssRuleBody(t, css, ".tag-add .btn")
	if !strings.Contains(tagAdd, "white-space: nowrap;") {
		t.Fatal("the tag add button must never wrap onto two lines")
	}
	if !strings.Contains(tagAdd, "flex-shrink: 0;") {
		t.Fatal("the tag add button must never shrink below its label width")
	}

	// 拨动开关的滑块必须是 160ms 平滑位移，而不是瞬时跳变。
	knob := cssRuleBody(t, css, ".switch__knob")
	if !strings.Contains(knob, "transition:") || !strings.Contains(knob, "160ms") {
		t.Fatal("the switch knob must glide over 160ms")
	}
	switchOn := cssRuleBody(t, css, ".switch.is-on .switch__knob")
	if !strings.Contains(switchOn, "transform: translateX(17px)") {
		t.Fatal("the switch knob must translate to the on position")
	}

	// 右侧内容区独立滚动，顶部与底部操作栏不跟着滚走。
	content := cssRuleBody(t, css, ".config-content")
	if !strings.Contains(content, "overflow-y: auto;") {
		t.Fatal("the config content column must scroll on its own")
	}
	main := cssRuleBody(t, css, ".config-main")
	if !strings.Contains(main, "overflow: hidden;") {
		t.Fatal("the config main row must clip so only the content column scrolls")
	}
	foot := cssRuleBody(t, css, ".config-foot")
	if !strings.Contains(foot, "flex: 0 0 auto;") {
		t.Fatal("the config footer must stay outside the scrolling column")
	}

	// 窄屏：左竖栏收敛成顶部横向滚动条，右区不被挤压。
	mobileAt := strings.Index(css, "@media (max-width: 900px) {")
	if mobileAt < 0 {
		t.Fatal("app.css missing the narrow-viewport media query")
	}
	mobile := css[mobileAt:]
	if !strings.Contains(mobile, ".config-sidenav {") {
		t.Fatal("the suite sidenav must collapse on narrow viewports")
	}

	// 全站红线：零 .style / 零内联 style / 零 window.confirm。
	if strings.Contains(js, ".style") || strings.Contains(js, `style="`) {
		t.Fatal("the console must not use inline styles under style-src 'self'")
	}
	if strings.Contains(js, "window.confirm") {
		t.Fatal("the console must not fall back to the native window.confirm dialog")
	}
}

func TestConfigSheetRulesContract(t *testing.T) {
	js := allJavaScript(t)
	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)

	bodyStart := strings.Index(js, `function configSheetInnerHTML(`)
	if bodyStart < 0 {
		t.Fatal("app.js missing configSheetInnerHTML")
	}
	bodyEnd := strings.Index(js[bodyStart:], `function renderConfigSheet(`)
	if bodyEnd < 0 {
		t.Fatal("app.js missing renderConfigSheet after configSheetInnerHTML")
	}
	sheet := js[bodyStart : bodyStart+bodyEnd]
	if !strings.Contains(sheet, `const rulesHTML = pluginRulesHTML(plugin, false, false);`) {
		t.Fatal("the config sheet must render the plugin's rules without capability badges")
	}
	toolbarAt := strings.Index(sheet, `${configToolbarHTML()}`)
	rulesAt := strings.Index(sheet, `${rulesHTML}`)
	fieldsAt := strings.Index(sheet, `id="config-fields"`)
	if toolbarAt < 0 || rulesAt < 0 || fieldsAt < 0 || !(toolbarAt < rulesAt && rulesAt < fieldsAt) {
		t.Fatal("the rules block must sit between the config toolbar and the field grid")
	}
	if !strings.Contains(js, "规则 ${rules.length} 条") {
		t.Fatal("the config rules summary must keep the accurate 规则 N 条 wording")
	}
	if strings.Contains(js, "指令 ${rules.length} 条") {
		t.Fatal("the config rules summary must not promise 指令 while listing notice/request rules")
	}
	if !strings.Contains(js, "if (pluginIsShared(plugin)) return '';") || !strings.Contains(js, "if (!rules.length && !tech) return '';") {
		t.Fatal("pluginRulesHTML must collapse shared/null and ruleless plugins to an empty string")
	}
	if strings.Contains(js, `<details class="rules open`) || strings.Contains(js, `<details class="rules " open`) {
		t.Fatal("the config rules block must be collapsed by default")
	}

	// 自定义样式只作用于配置弹窗，插件列表页的 .rules / .rule-row 保持原样。
	ruleBlock := cssRuleBody(t, css, ".config-content > details.rules")
	for _, want := range []string{"margin: 0 0 9px;", "padding:", "border: 1px solid var(--line-faint);", "background: var(--rule-bg);"} {
		if !strings.Contains(ruleBlock, want) {
			t.Fatalf("the config rules block is missing %q", want)
		}
	}
	mobileAt := strings.Index(css, "@media (max-width: 900px) {")
	if mobileAt < 0 {
		t.Fatal("app.css missing the narrow-viewport media query")
	}
	mobile := css[mobileAt:]
	rowAt := strings.Index(mobile, ".config-content > details.rules .rule-row {")
	if rowAt < 0 {
		t.Fatal("app.css missing the narrow-viewport config rule row")
	}
	rowEnd := strings.Index(mobile[rowAt:], "}")
	if rowEnd < 0 {
		t.Fatal("app.css has an unterminated narrow-viewport config rule row")
	}
	if !strings.Contains(mobile[rowAt:rowAt+rowEnd], "grid-template-columns: minmax(0, 1fr);") {
		t.Fatal("the config rules rows must collapse to one column on narrow viewports")
	}
}

func TestConfigTwoLayerModelContract(t *testing.T) {
	js := allJavaScript(t)

	// 阶段 S：层级只有「全局配置」与「分群覆盖」两枚。
	for _, want := range []string{
		`const LAYER_GLOBAL = 'global'`,
		`const LAYER_GROUPS = 'groups'`,
		`data-layer="${LAYER_GLOBAL}"`,
		`data-layer="${LAYER_GROUPS}"`,
		`全局配置`,
		`分群覆盖`,
		`function layerWorkingCopy(`,
		`promote_user_to_defaults: true`,
		`对所有群与私聊生效；未改动项使用默认预设`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("two-layer config contract missing %q", want)
		}
	}

	// 角标必须带单位：全局配置显示 schema 已设 / 总数，分群覆盖统计群规则数。
	if !strings.Contains(js, "已设 ${counts.global} / ${total} 项") {
		t.Fatal("the global tab badge must show the set / total schema field count")
	}
	if !strings.Contains(js, "${counts.groups} 群") {
		t.Fatal("the groups tab badge must carry the 群 unit")
	}
	if !strings.Contains(js, "共 ${fields.length} 项") {
		t.Fatal("the footer must label its item count as the schema total")
	}
	if !strings.Contains(js, "const count = fields.length ? `${fields.length} 项` : '只读';") {
		t.Fatal("the sidenav count must show the schema field total with its unit")
	}

	if !strings.Contains(js, "const globalSet = fields.filter((field) => Object.prototype.hasOwnProperty.call(global, field.key)).length;") {
		t.Fatal("the global count must intersect schema fields with the effective global map")
	}

	// 全局层只存在预设，不存在继承；占位词必须按层分支且共用同一个 helper。
	for _, want := range []string{
		`function layerBaseLabel(`,
		`${layerBaseLabel()}列表为空`,
		`${layerBaseLabel()}（无值）`,
		`${layerBaseLabel()} · 已设置，留空保持`,
		`const inheritedSecret = inherited.value !== undefined && inherited.value !== null && inherited.value !== ''`,
		`has ? '已设置 · 输入新值覆盖' : (inheritedSecret ?`,
		`${layerBaseLabel()} · ${displayValue(inherited.value, field)}`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("layer-aware placeholder missing %q", want)
		}
	}

	// 旧的三层术语不得再出现在任何 .js 资产里（默认层 / 用户层 / 群组层 / data-layer="user"）。
	for _, stale := range []string{"默认层", "用户层", "群组层", `data-layer="user"`, `data-layer="defaults"`} {
		if strings.Contains(js, stale) {
			t.Fatalf("the console must not show the legacy layer term %q", stale)
		}
	}

	// 全局配置的工作副本必须合并 defaults 与 user（旧的 user 覆盖层不再单独呈现）。
	if !strings.Contains(js, "{ ...(layers.defaults || {}), ...(layers.user || {}) }") {
		t.Fatal("the global working copy must merge defaults and user")
	}
	// 分群覆盖的工作副本取当前选择器。
	if !strings.Contains(js, "deepClone((layers.groups || {})[selector] || {})") {
		t.Fatal("the groups working copy must come from the selected selector")
	}

	// 字段状态文案按视图各安其位。
	for _, want := range []string{
		`function fieldStateBadge(`,
		`已自定义`,
		`预设`,
		`继承中`,
		`已覆写`,
		`恢复默认`,
		`恢复继承`,
		`来自全局配置`,
		`来自默认预设`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("field state contract missing %q", want)
		}
	}

	// 分群覆盖下的列表增删必须先把继承的生效值转成可编辑数组。
	if !strings.Contains(js, "function tagWorkingList(") {
		t.Fatal("tag editing must use the shared working-list helper")
	}
	if !strings.Contains(js, "function listFieldEntries(") {
		t.Fatal("list editing must support the legacy map-to-list bridge")
	}
	for _, want := range []string{
		`if (!value || typeof value !== 'object') return [];`,
		`if (pluginID && coverPath) items.push(`,
		`return listFieldEntries(field, effectiveInfo(field).value);`,
		`output[key] = listFieldEntries(field, value);`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("legacy list compatibility missing %q", want)
		}
	}

	// 底栏清空按钮与确认框文案随视图动态切换。
	for _, want := range []string{
		`function resetConfigLabels(`,
		`清空当前规则`,
		`恢复默认`,
		`清空该分群的非密钥覆盖？`,
		`清空当前全局非密钥自定义？`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("reset copy contract missing %q", want)
		}
	}

	// 覆盖顺序说明不再使用「群组层」前缀。
	if !strings.Contains(js, "覆盖顺序：default → 账号:default → 群号 → 账号:群号") {
		t.Fatal("the group order note must not repeat the legacy layer term")
	}

	// 长列表标签不能被输入框挤成竖排字：桌面横向滚动，窄屏标签行独占一行。
	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)
	tag := cssRuleBody(t, css, ".tag")
	if !strings.Contains(tag, "flex: 0 0 auto;") {
		t.Fatal("list tags must keep their intrinsic width instead of shrinking into vertical text")
	}
	mediaStart := strings.Index(css, "@media (max-width: 640px)")
	if mediaStart < 0 {
		t.Fatal("app.css missing the mobile breakpoint for list tags")
	}
	media := strings.ReplaceAll(css[mediaStart:], "\r\n", "\n")
	for _, want := range []string{
		".tag-editor {\n    flex-wrap: wrap;",
		".tag-row {\n    flex: 1 1 100%;",
		".tag-add {\n    flex: 1 1 100%;",
	} {
		if !strings.Contains(media, want) {
			t.Fatalf("mobile list-tag layout missing %q", want)
		}
	}
}

func TestOverviewPolishContract(t *testing.T) {
	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)

	side := cssRuleBody(t, css, ".hero--compact .hero__side")
	if !strings.Contains(side, "align-items: center;") {
		t.Fatal("compact hero side must center the clock against the two-line uptime")
	}
	if strings.Contains(side, "baseline") {
		t.Fatal("compact hero side must not baseline-align the clock against the uptime")
	}
	uptime := cssRuleBody(t, css, ".hero--compact .hero__uptime")
	if !strings.Contains(uptime, "gap: 2px;") {
		t.Fatal("compact uptime must keep a 2px breathing gap between label and duration")
	}

	facts := cssRuleBody(t, css, ".boundary-facts")
	if !strings.Contains(facts, "repeat(2, minmax(0, 1fr))") {
		t.Fatal("boundary facts must render as a 2x2 grid so labels never truncate")
	}
	if strings.Contains(facts, "repeat(4") {
		t.Fatal("boundary facts must not keep the truncated four-column layout")
	}
	preview := cssRuleBody(t, css, `#view-root[data-rendered-view="overview"] .system-entry--preview`)
	for _, want := range []string{"grid-template-columns:", "minmax(96px, 0.72fr)", "minmax(0, 1.48fr)", "auto", "padding: 5px 0;"} {
		if !strings.Contains(preview, want) {
			t.Fatalf("overview system preview missing %q", want)
		}
	}
	if strings.Contains(preview, "minmax(0, 1.2fr)") {
		t.Fatal("overview system preview must not keep the key-heavy column split that wraps render.url")
	}
	if !strings.Contains(css, `#view-root[data-rendered-view="overview"] .system-entry--preview .system-entry__value {`) {
		t.Fatal("overview system preview value must keep a single-line rule")
	}
	if !strings.Contains(css, `.badge--compact {`) {
		t.Fatal("overview restart badge needs a compact variant")
	}

	mediaStart := strings.Index(css, "@media (min-width: 901px) and (max-height: 820px)")
	if mediaStart < 0 {
		t.Fatal("app.css missing the compact laptop-height media query")
	}
	mediaEnd := strings.Index(css[mediaStart:], "\n@media (max-width: 1280px)")
	if mediaEnd < 0 {
		t.Fatal("app.css has an unterminated compact laptop-height media query")
	}
	compact := css[mediaStart : mediaStart+mediaEnd]
	for _, want := range []string{
		`#view-root[data-rendered-view="overview"] .panel:not(.hero)`,
		`padding: 11px 14px;`,
		`.hero--compact h2`,
		`.pulse-card`,
		`#view-root[data-rendered-view="overview"] .system-entry--preview`,
	} {
		if !strings.Contains(compact, want) {
			t.Fatalf("compact laptop-height overview missing %q", want)
		}
	}

	js := allJavaScript(t)
	for _, want := range []string{
		`const PLUGIN_SHARED_IDS = Object.freeze([`,
		`'logier.illustration',`,
		`const statModules = statEntries.filter((id) => !PLUGIN_SHARED_IDS.includes(id))`,
		`function pluginGroupLabelForId(`,
		`return PLUGIN_TITLES[id] || id || '扩展插件';`,
		`const key = suite ? ` + "`suite:${suite}`" + ` : ` + "`plugin:${id}`" + `;`,
		`<strong>${pluginGroupKeys(entries).length}</strong> 个插件组 · <strong>${fmtInt(entries.length)}</strong> 个运行模块 · <strong>${PLUGIN_SHARED_IDS.length}</strong> 项共享配置`,
		`id="ov-plugin-summary"`,
		`pluginChipsHTML(model.statModules)`,
		`system-entry system-entry--preview`,
		`entry.restart_required ? '<span class="badge badge--restart badge--compact">需重启</span>' : ''`,
		`restart_required: Boolean(entry.restart_required)`,
		`${group.entries.length} 项`,
		`${num(state.system.restart_required_count)} 项需重启`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("overview polish missing %q", want)
		}
	}
	for _, stale := range []string{
		`FIELDS`,
		`RESTART`,
		`卡片外侧开关`,
		`按分群`,
		`分群开关`,
		`个已加载`,
		`显式标记`,
		`entries.slice(0, 7)`,
	} {
		if strings.Contains(js, stale) {
			t.Fatalf("overview polish retained stale copy %q", stale)
		}
	}
}

func TestSystemConfigConsolidationContract(t *testing.T) {
	js := allJavaScript(t)

	for _, want := range []string{
		`const SYSTEM_GROUP_DEFS = Object.freeze([`,
		`'基础与运行边界'`,
		`prefixes: Object.freeze(['control', 'log', 'debug', 'observability'])`,
		`'OneBot 协议接入'`,
		`'渲染、存储与分发'`,
		`prefixes: Object.freeze(['render', 'storage', 'dispatch'])`,
		`'事件权限白名单'`,
		`key: 'extensions'`,
		`title: '扩展配置'`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("system consolidation missing %q", want)
		}
	}

	start := strings.Index(js, `const SYSTEM_GROUP_DEFS = Object.freeze([`)
	if start < 0 {
		t.Fatal("app.js missing SYSTEM_GROUP_DEFS")
	}
	end := strings.Index(js[start:], "\n  function formatSystemValue(")
	if end < 0 {
		t.Fatal("app.js missing formatSystemValue after the system view helpers")
	}
	view := js[start : start+end]
	for _, want := range []string{
		`运行参数快照（只读）`,
		`修改请编辑 <code>config.local.yaml</code> 并重启；仅 <code>plugins.settings</code> 支持在插件页热更新`,
		`id="system-search"`,
		`placeholder="搜索中文名、YAML key 或值…"`,
		`system-group__meta`,
		`group.entries.length} 项`,
		`entry.description`,
		`entry.key`,
		`systemKeyHTML(entry.key)`,
		`.<wbr>`,
		`badge--hot">热生效`,
		`badge--secret">已脱敏`,
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("system view missing %q", want)
		}
	}
	if strings.Count(view, "badge--restart") != 1 {
		t.Fatalf("system view must keep exactly one restart summary badge, got %d", strings.Count(view, "badge--restart"))
	}
	for _, stale := range []string{
		`核心配置白名单`,
		`boundary-banner`,
		`entry.restart_required ? '<span class="badge badge--restart`,
	} {
		if strings.Contains(view, stale) {
			t.Fatalf("system view retained stale copy %q", stale)
		}
	}

	searchStart := strings.Index(js, `function filterSystemEntries(`)
	if searchStart < 0 {
		t.Fatal("app.js missing filterSystemEntries")
	}
	searchEnd := strings.Index(js[searchStart:], "\n  function systemGroupsFor(")
	if searchEnd < 0 {
		t.Fatal("app.js missing systemGroupsFor after filterSystemEntries")
	}
	search := js[searchStart : searchStart+searchEnd]
	for _, want := range []string{`entry.description`, `entry.key`, `formatSystemValue(entry.value, entry.secret)`, `.includes(needle)`} {
		if !strings.Contains(search, want) {
			t.Fatalf("system search missing %q", want)
		}
	}

	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)
	group := cssRuleBody(t, css, ".system-group")
	for _, want := range []string{
		`backdrop-filter: blur(var(--blur-panel))`,
		`-webkit-backdrop-filter: blur(var(--blur-panel))`,
		`box-shadow: var(--panel-shadow)`,
		`var(--panel-sheen)`,
		`var(--system-group-bg)`,
	} {
		if !strings.Contains(group, want) {
			t.Fatalf("system group glass missing %q", want)
		}
	}
	entry := cssRuleBody(t, css, ".system-entry")
	if !strings.Contains(entry, "grid-template-columns: minmax(0, 1.3fr) minmax(140px, 0.9fr);") {
		t.Fatalf("system entry must give the Chinese description the primary column")
	}
	empty := cssRuleBody(t, css, ".system-grid > .system-empty")
	if !strings.Contains(empty, "grid-column: 1 / -1;") {
		t.Fatal("system empty search result must span the grid")
	}
	value := cssRuleBody(t, css, ".system-entry__value")
	if !strings.Contains(value, "text-align: right;") {
		t.Fatal("system value must align right on desktop")
	}
}

func TestMidnightSurfaceUnificationContract(t *testing.T) {
	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)

	midnight := cssThemeBlock(t, css, "midnight")
	for _, want := range []string{
		`--surface-bg: var(--card-bg);`,
		`--surface-sheen: var(--card-sheen);`,
		`--surface-fill: var(--surface-sheen), var(--surface-bg);`,
		`--surface-border: var(--line);`,
		`--surface-shadow: var(--card-inset);`,
		`--surface-radius-card: 15px;`,
		`--surface-radius-cell: 11px;`,
		`--surface-radius-control: 11px;`,
		`--panel-soft: var(--surface-fill);`,
		`--stat-cell-bg: var(--surface-fill);`,
		`--rule-bg: var(--surface-fill);`,
		`--system-group-bg: var(--surface-fill);`,
		`--toolbar-bg: var(--surface-fill);`,
		`--chip-bg: var(--surface-fill);`,
		`--tag-bg: var(--surface-fill);`,
		`--seg-bg: rgba(9, 12, 28, 0.24);`,
		`--text: #f2f5ff;`,
		`--text-soft: #e2e7ff;`,
		`--muted: #c8cfea;`,
		`--dim: #9da7d1;`,
	} {
		if !strings.Contains(midnight, want) {
			t.Fatalf("midnight surface token missing %q", want)
		}
	}

	mist := cssThemeBlock(t, css, "mist")
	if strings.Contains(mist, "--surface-") {
		t.Fatal("mist must not receive the midnight-only surface tokens")
	}

	scopeAt := strings.Index(css, `/* --- 阶段 AA：midnight 组件表面收敛到 pulse card 一档`)
	if scopeAt < 0 {
		t.Fatal("app.css missing the midnight surface scope")
	}
	scoped := css[scopeAt:]
	for _, want := range []string{
		`html[data-theme="midnight"] .panel {`,
		`border-radius: var(--surface-radius-card);`,
		`html[data-theme="midnight"] .system-group,`,
		`html[data-theme="midnight"] .help-fallback {`,
		`background: var(--surface-fill);`,
		`box-shadow: var(--surface-shadow);`,
		`.stat-cell,`,
		`.account-pill,`,
		`.host-cell,`,
		`.host-rows__row,`,
		`.rule-row,`,
		`.field,`,
		`.sidebar__ambience,`,
		`.config-content > details.rules`,
		`html[data-theme="midnight"] .config-content > details.rules .rule-row {`,
		`background: transparent;`,
		`.segmented,`,
		`.plugin-layout,`,
		`.board-metric,`,
		`.layer-tab:not(.is-active)`,
		`html[data-theme="midnight"] .logs__follow {`,
		`.tag:not(.tag--masked),`,
		`.chip:not(.chip--accent):not(.chip--good),`,
		`.plugin-suite__tag:not(.plugin-suite__tag--more),`,
		`.plugin-status:not(.plugin-status--on):not(.plugin-status--off):not(.plugin-status--shared),`,
		`.config-status:not(.config-status--on):not(.config-status--off):not(.config-status--shared),`,
		`.badge--suite,`,
		`.log-attr`,
		`border-radius: 999px;`,
	} {
		if !strings.Contains(scoped, want) {
			t.Fatalf("midnight surface scope missing %q", want)
		}
	}

	// pulse card 是基准：它的表面四要素必须保持阶段 Z 原样。
	pulse := cssRuleBody(t, css, ".pulse-card")
	for _, want := range []string{
		`border: 1px solid var(--line);`,
		`border-radius: 15px;`,
		`var(--card-sheen),`,
		`var(--card-bg);`,
	} {
		if !strings.Contains(pulse, want) {
			t.Fatalf("pulse card baseline changed: missing %q", want)
		}
	}
}

func cssThemeBlock(t *testing.T, css, theme string) string {
	t.Helper()
	start := strings.Index(css, `html[data-theme="`+theme+`"] {`)
	if start < 0 {
		t.Fatalf("app.css missing %s theme block", theme)
	}
	end := strings.Index(css[start:], "\n}")
	if end < 0 {
		t.Fatalf("app.css has an unterminated %s theme block", theme)
	}
	return css[start : start+end]
}

func cssRuleBody(t *testing.T, css, selector string) string {
	t.Helper()
	start := strings.Index(css, selector+" {")
	if start < 0 {
		t.Fatalf("app.css missing rule %q", selector)
	}
	end := strings.Index(css[start:], "}")
	if end < 0 {
		t.Fatalf("app.css has an unterminated rule %q", selector)
	}
	return css[start : start+end]
}

func cssVarValue(t *testing.T, block, name string) string {
	t.Helper()
	re := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(name) + `:\s*([^;]+);`)
	match := re.FindStringSubmatch(block)
	if len(match) != 2 {
		t.Fatalf("app.css missing variable %q", name)
	}
	return strings.TrimSpace(match[1])
}

func hexRGB(t *testing.T, value string) string {
	t.Helper()
	var r, g, b int
	if _, err := fmt.Sscanf(value, "#%02x%02x%02x", &r, &g, &b); err != nil {
		t.Fatalf("app.css variable %q is not a six-digit hex color: %v", value, err)
	}
	return fmt.Sprintf("%d, %d, %d", r, g, b)
}

// TestMistScrimUsesBackgroundFamily locks the stage AC invariant: the three
// mist scrims are composed from the same RGB triples as --bg / --bg-mid /
// --bg-violet, and never fall back to pre-stage-Z near-white literals.
func TestMistScrimUsesBackgroundFamily(t *testing.T) {
	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)
	mist := cssThemeBlock(t, css, "mist")
	for _, item := range []struct {
		bg    string
		token string
	}{
		{"--bg", "--scrim-rgb-bg"},
		{"--bg-mid", "--scrim-rgb-mid"},
		{"--bg-violet", "--scrim-rgb-violet"},
	} {
		want := hexRGB(t, cssVarValue(t, mist, item.bg))
		got := cssVarValue(t, mist, item.token)
		if got != want {
			t.Fatalf("%s = %q, want %q from %s", item.token, got, want, item.bg)
		}
	}
	for _, name := range []string{"--scrim-login", "--scrim-app", "--scrim-landscape"} {
		value := cssVarValue(t, mist, name)
		if !strings.Contains(value, "var(--scrim-rgb-") {
			t.Fatalf("%s must reference mist RGB tokens, got %q", name, value)
		}
		for _, stale := range []string{"243, 245, 252", "246, 248, 255", "246, 241, 252"} {
			if strings.Contains(value, stale) {
				t.Fatalf("%s retained pre-stage-Z color %q", name, stale)
			}
		}
	}
	if strings.Contains(cssThemeBlock(t, css, "midnight"), "--scrim-rgb-") {
		t.Fatal("midnight must not gain mist scrim RGB tokens")
	}
}

func TestLoginSharesStageAmbientAndGlass(t *testing.T) {
	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)

	// 登录页不再拥有独立环境层：portrait / scrim 全部走 body[data-stage] 共享规则。
	for _, want := range []string{
		`body[data-stage] .ambient__portrait {`,
		`body[data-stage] .ambient__portrait[data-orient="landscape"] {`,
		`body[data-stage] .ambient::after {`,
		`body[data-stage][data-portrait-orient="landscape"] .ambient::after {`,
		`html[data-theme="mist"] body[data-stage] .ambient__portrait[data-orient="portrait"] {`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("app.css missing shared stage rule %q", want)
		}
	}
	for _, stale := range []string{
		`body[data-stage="login"] .ambient`,
		`--login-portrait-opacity`,
		`--login-portrait-filter`,
	} {
		if strings.Contains(css, stale) {
			t.Fatalf("app.css retained login-only ambient rule or token %q", stale)
		}
	}

	// --scrim-login 仅作为 data-stage 写入前的启动兜底，登录态必须使用 --scrim-app。
	if !strings.Contains(css, "background: var(--scrim-login);") {
		t.Fatal("the boot fallback --scrim-login must stay on .ambient::after")
	}
	stageScrim := cssRuleBody(t, css, `body[data-stage] .ambient::after`)
	if !strings.Contains(stageScrim, "background: var(--scrim-app);") {
		t.Fatal("both login and app stages must share --scrim-app")
	}

	// 登录舞台满宽：左侧文案贴 36px，右侧卡片压回立绘；900px 以下断点仍单独收敛。
	stage := cssRuleBody(t, css, ".login-stage")
	if !strings.Contains(stage, "width: 100%;") {
		t.Fatal("login stage must be full width")
	}
	if strings.Contains(stage, "width: min(1160px, 100%);") {
		t.Fatal("login stage retained the centered 1160px cap")
	}

	// 阶段 AH：登录卡直接复用主页卡片玻璃，登录专用的 card/sheen/blur/shadow 全部退场。
	for _, stale := range []string{
		"--login-card-bg",
		"--login-card-sheen",
		"--blur-login",
		"--login-shadow",
		"--login-choice-ink",
		"--login-choice-active-ink",
		"--login-submit-shadow",
	} {
		if strings.Contains(css, stale) {
			t.Fatalf("app.css retained retired login glass token %q", stale)
		}
	}
	for _, item := range []struct {
		theme    string
		eyebrow  string
		bad      string
		gradient string
	}{
		{"mist", `--login-eyebrow-ink: #3345b0;`, `--login-bad-ink: #8f2444;`, `--login-submit-gradient: linear-gradient(135deg, #5266c9 0%, #4a5ec8 58%, #5548bd 100%);`},
		{"midnight", `--login-eyebrow-ink: #b8c4ff;`, `--login-bad-ink: #ffc0ce;`, `--login-submit-gradient: var(--primary-gradient);`},
	} {
		block := cssThemeBlock(t, css, item.theme)
		for _, want := range []string{item.eyebrow, item.bad, item.gradient} {
			if !strings.Contains(block, want) {
				t.Fatalf("%s login ink drifted: missing %q", item.theme, want)
			}
		}
	}

	card := cssRuleBody(t, css, ".login-card")
	for _, want := range []string{
		"background:",
		"var(--card-sheen),",
		"var(--card-bg);",
		"box-shadow: var(--card-inset);",
		"border-radius: var(--surface-radius-card, 15px);",
		"backdrop-filter: blur(var(--blur-panel)) saturate(1.06);",
		"-webkit-backdrop-filter: blur(var(--blur-panel)) saturate(1.06);",
	} {
		if !strings.Contains(card, want) {
			t.Fatalf(".login-card lost shared card glass %q", want)
		}
	}

	// 低 alpha 登录卡上的局部 ink 修正只作用于登录卡内部，不污染应用页。
	for _, want := range []string{
		".login-card .eyebrow {",
		"color: var(--login-eyebrow-ink);",
		".login-card .form-note {",
		"color: var(--muted);",
		".login-card .form-error {",
		"color: var(--login-bad-ink);",
		".login-preferences .atmosphere-switch__label {",
		".login-preferences .atmosphere-switch__btn {",
		".login-preferences .atmosphere-switch__btn.is-active {",
		"color: var(--text);",
		".login-submit.btn--primary {",
		"background: var(--login-submit-gradient);",
		"background: var(--login-submit-gradient-hover);",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("login readability fallback missing %q", want)
		}
	}
	foot := cssRuleBody(t, css, ".login-card__foot")
	if !strings.Contains(foot, "color: var(--muted);") {
		t.Fatal("login card foot must use --muted on the low-alpha glass")
	}
}

func TestMistGlassTiers(t *testing.T) {
	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)
	mist := cssThemeBlock(t, css, "mist")
	for _, item := range []struct {
		name  string
		value string
	}{
		{"--panel", "rgba(255, 255, 255, 0.80)"},
		{"--sidebar-bg", "rgba(250, 252, 255, 0.80)"},
		{"--card-bg", "rgba(255, 255, 255, 0.30)"},
		{"--card-off-bg", "rgba(255, 255, 255, 0.24)"},
		{"--card-shared-bg", "rgba(238, 250, 246, 0.26)"},
		{"--toolbar-bg", "rgba(255, 255, 255, 0.40)"},
		{"--stat-cell-bg", "rgba(255, 255, 255, 0.34)"},
		{"--rule-bg", "rgba(255, 255, 255, 0.34)"},
		{"--system-group-bg", "rgba(255, 255, 255, 0.80)"},
		{"--input-bg", "rgba(255, 255, 255, 0.40)"},
		{"--input-focus-bg", "rgba(255, 255, 255, 0.72)"},
		{"--button-bg", "rgba(255, 255, 255, 0.34)"},
		{"--button-hover-bg", "rgba(255, 255, 255, 0.58)"},
		{"--chip-bg", "rgba(255, 255, 255, 0.34)"},
		{"--tag-bg", "rgba(255, 255, 255, 0.34)"},
		{"--topbar-pill-bg", "rgba(255, 255, 255, 0.72)"},
		{"--topbar-icon-bg", "rgba(255, 255, 255, 0.68)"},
	} {
		if got := cssVarValue(t, mist, item.name); got != item.value {
			t.Fatalf("%s = %q, want %q", item.name, got, item.value)
		}
	}
	for _, item := range []struct {
		name  string
		value string
	}{
		{"--panel-solid", "rgba(250, 252, 255, 0.98)"},
		{"--sheet-bg", "rgba(250, 252, 255, 0.97)"},
		{"--toast-bg", "rgba(250, 252, 255, 0.97)"},
	} {
		if got := cssVarValue(t, mist, item.name); got != item.value {
			t.Fatalf("modal surface %s = %q, want %q", item.name, got, item.value)
		}
	}
	midnight := cssThemeBlock(t, css, "midnight")
	for _, want := range []string{
		`--panel: rgba(24, 29, 56, 0.48);`,
		`--sidebar-bg: rgba(19, 23, 46, 0.48);`,
		`--card-bg: rgba(18, 22, 44, 0.32);`,
		`--system-group-bg: var(--surface-fill);`,
		`--topbar-pill-bg: rgba(8, 11, 26, 0.36);`,
	} {
		if !strings.Contains(midnight, want) {
			t.Fatalf("midnight glass tier drifted: missing %q", want)
		}
	}
	for _, theme := range []struct {
		name  string
		block string
	}{{"mist", mist}, {"midnight", midnight}} {
		if strings.Contains(theme.block, "--login-card-bg") {
			t.Fatalf("%s retained retired --login-card-bg", theme.name)
		}
	}
}

func TestMistCardGlassBlur(t *testing.T) {
	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)
	for _, want := range []string{
		`html[data-theme="mist"] :is(.pulse-card, .plugin-card) {`,
		`backdrop-filter: blur(var(--blur-panel)) saturate(1.06);`,
		`-webkit-backdrop-filter: blur(var(--blur-panel)) saturate(1.06);`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("mist card glass contract missing %q", want)
		}
	}
	if strings.Contains(css, `html[data-theme="midnight"] :is(.pulse-card, .plugin-card)`) {
		t.Fatal("midnight must not receive the mist card blur rule")
	}
}

func TestOverviewOneScreenAndGlassContract(t *testing.T) {
	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)
	for _, want := range []string{
		`--panel: rgba(255, 255, 255, 0.80);`,
		`--panel-sheen: linear-gradient(145deg, rgba(255, 255, 255, 0.18), rgba(255, 255, 255, 0.02) 46%);`,
		`--card-bg: rgba(255, 255, 255, 0.30);`,
		`--sidebar-bg: rgba(250, 252, 255, 0.80);`,
		`--bg: #e8edf8;`,
		`--line: rgba(55, 72, 132, 0.24);`,
		`--portrait-opacity: 0.64;`,
		`--landscape-opacity: 0.56;`,
		`--muted: #3f486f;`,
		`--dim: #49537d;`,
		`mask-composite: intersect;`,
		`#view-root[data-rendered-view="overview"]`,
		`@media (min-width: 1181px)`,
		`.atmosphere-switch__btn:focus-visible {`,
		`box-shadow: var(--focus-ring);`,
		`.sidebar__ambience-swap {`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("app.css missing Direction A contract %q", want)
		}
	}
	for _, stale := range []string{
		`--panel: rgba(255, 255, 255, 0.86);`,
		`--panel: rgba(255, 255, 255, 0.82);`,
		`--panel: rgba(255, 255, 255, 0.44);`,
		`--card-bg: rgba(255, 255, 255, 0.84);`,
		`--card-bg: rgba(255, 255, 255, 0.76);`,
		`--card-bg: rgba(255, 255, 255, 0.32);`,
		`--sidebar-bg: rgba(250, 252, 255, 0.90);`,
		`--sidebar-bg: rgba(248, 250, 255, 0.86);`,
		`--sidebar-bg: rgba(248, 250, 255, 0.54);`,
		`--system-group-bg: rgba(255, 255, 255, 0.78);`,
		`--muted: #4b557f;`,
		`--dim: #56618e;`,
		`.topbar .eyebrow`,
	} {
		if strings.Contains(css, stale) {
			t.Fatalf("app.css retained superseded glass value %q", stale)
		}
	}
	if strings.Contains(css, "--card-alert-sheen") || strings.Contains(css, ".pulse-card--alert {") {
		t.Fatal("alert cards must share the base surface instead of overriding the whole card")
	}
	for _, want := range []string{
		`.pulse-card {`,
		`border: 1px solid var(--line);`,
		`var(--card-sheen),`,
		`var(--card-bg);`,
		`.pulse-card--alert .pulse-card__icon {`,
		`.pulse-card--alert .pulse-card__value {`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("unified pulse surface missing %q", want)
		}
	}

	js := allJavaScript(t)
	for _, want := range []string{
		`<span class="sidebar__ambience-label">APPEARANCE</span>`,
		`class="sidebar__ambience-head"`,
		`function backgroundSwapButton()`,
		`class="hero__kicker-date"`,
		`<div class="boundary-facts" id="ov-boundary-stats">`,
		`plugins: Object.freeze({ title: '插件工作台', sub: '' })`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("app.js missing Direction A shell contract %q", want)
		}
	}
	if got := strings.Count(js, `<div class="sidebar__spacer"></div>`); got != 1 {
		t.Fatalf("sidebar must keep exactly one flexible spacer, got %d", got)
	}
	if strings.Contains(js, "model.data.generated_at") {
		t.Fatal("hero must not repeat the generated_at timestamp")
	}
	topbarCopy := strings.Index(js, `<div class="topbar__copy">`)
	topbarTitle := strings.Index(js, `<h1 id="view-title">`)
	if topbarCopy < 0 || topbarTitle < 0 || topbarTitle < topbarCopy {
		t.Fatal("topbar must start its copy block with the view title")
	}
	if strings.Contains(js[topbarCopy:topbarTitle], `class="eyebrow"`) {
		t.Fatal("topbar must not place an eyebrow before the view title")
	}
}

// javaScriptAssetNames lists every embedded .js asset in file name order.
func javaScriptAssetNames(t *testing.T) []string {
	t.Helper()
	entries, err := embedded.ReadDir("assets")
	if err != nil {
		t.Fatalf("read embedded assets: %v", err)
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			t.Fatalf("assets must stay flat, found directory %q", entry.Name())
		}
		if strings.HasSuffix(entry.Name(), ".js") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names
}

// allJavaScript concatenates every embedded .js asset in file name order so
// front-end contracts can be asserted across the whole module set.
func allJavaScript(t *testing.T) string {
	t.Helper()
	var builder strings.Builder
	for _, name := range javaScriptAssetNames(t) {
		asset, ok := AssetByName(name)
		if !ok {
			t.Fatalf("asset %s missing", name)
		}
		builder.Write(asset.Body)
		builder.WriteString("\n")
	}
	return builder.String()
}

func TestJavaScriptModulesAreFlatStrictAndSelfContained(t *testing.T) {
	names := javaScriptAssetNames(t)
	if len(names) < 6 {
		t.Fatalf("expected the entry plus the flat modules, got %v", names)
	}
	inlineEvent := regexp.MustCompile(`(?i)\son(click|submit|input|change|keydown|keyup|load|error)=`)
	moduleRef := regexp.MustCompile(`from\s+'(\./[^']+)'`)
	importBlock := regexp.MustCompile(`(?s)import\s*\{(.*?)\}\s*from\s*'(\./[^']+)'`)
	exportBlock := regexp.MustCompile(`(?s)export\s*\{(.*?)\};`)
	declaration := regexp.MustCompile(`(?m)^  (?:async\s+)?(?:function|class|const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)`)

	exportsByModule := map[string]map[string]bool{}
	for _, name := range names {
		asset, ok := AssetByName(name)
		if !ok {
			t.Fatalf("asset %s missing", name)
		}
		body := string(asset.Body)
		for _, banned := range []string{".style", `style="`, "eval(", "new Function"} {
			if strings.Contains(body, banned) {
				t.Fatalf("%s must not contain %q under the control plane CSP", name, banned)
			}
		}
		if inlineEvent.MatchString(body) {
			t.Fatalf("%s must not use inline event attributes", name)
		}
		trimmed := strings.TrimLeft(body, " \t\r\n")
		if !strings.HasPrefix(trimmed, "import ") &&
			!strings.HasPrefix(trimmed, "const ") &&
			!strings.HasPrefix(trimmed, "let ") &&
			!strings.HasPrefix(trimmed, "var ") &&
			!strings.HasPrefix(trimmed, "function ") &&
			!strings.HasPrefix(trimmed, "class ") {
			t.Fatalf("%s must start with an import or a declaration", name)
		}
		declared := map[string]bool{}
		for _, match := range declaration.FindAllStringSubmatch(body, -1) {
			declared[match[1]] = true
		}
		block := exportBlock.FindStringSubmatch(body)
		if block == nil {
			t.Fatalf("%s must end with an export block", name)
		}
		exported := map[string]bool{}
		for _, part := range strings.Split(block[1], ",") {
			item := strings.TrimSpace(part)
			if item == "" {
				continue
			}
			exported[item] = true
			if !declared[item] {
				t.Fatalf("%s exports %q without declaring it at module level", name, item)
			}
		}
		exportsByModule[name] = exported
		for _, match := range moduleRef.FindAllStringSubmatch(body, -1) {
			ref := strings.TrimPrefix(match[1], "./")
			if _, ok := AssetByName(ref); !ok {
				t.Fatalf("%s imports missing module %q", name, ref)
			}
		}
	}
	for _, name := range names {
		asset, _ := AssetByName(name)
		body := string(asset.Body)
		for _, match := range importBlock.FindAllStringSubmatch(body, -1) {
			target := strings.TrimPrefix(match[2], "./")
			exported, ok := exportsByModule[target]
			if !ok {
				t.Fatalf("%s imports %q which is not an embedded module", name, target)
			}
			for _, part := range strings.Split(match[1], ",") {
				item := strings.TrimSpace(part)
				if item == "" {
					continue
				}
				if !exported[item] {
					t.Fatalf("%s imports %q which %q does not export", name, item, target)
				}
			}
		}
	}
}

func TestHelpViewContract(t *testing.T) {
	js := allJavaScript(t)
	for _, want := range []string{
		`const HELP_PATH = '/api/help/card'`,
		`?format=json`,
		`?format=image`,
		`data-action="help-refresh"`,
		`data-help-image`,
		`data-help-fallback`,
		`addEventListener('error'`,
		`只渲染不发送`,
		`不展示群成员`,
		`不读取账号 ID`,
		`help: { title: '帮助', sub: '指令总览 · 只读渲染'`,
		`if (view === 'help') await loadHelp({ render: false });`,
		`if (state.view === 'help') {`,
		`if (ok && state.help && state.help.image) showToast('帮助卡片已重新渲染。', 'good', 2200);`,
		`帮助卡片已降级为文本兜底。`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("help view missing %q", want)
		}
	}
	for _, order := range []string{`data-view="overview"`, `data-view="plugins"`, `data-view="help"`, `data-view="system"`, `data-view="logs"`} {
		if !strings.Contains(js, order) {
			t.Fatalf("help navigation missing %q", order)
		}
	}
	appAsset, ok := AssetByName("app.js")
	if !ok {
		t.Fatal("app.js missing")
	}
	appJS := string(appAsset.Body)
	navViews := []string{`data-view="overview"`, `data-view="plugins"`, `data-view="help"`, `data-view="system"`, `data-view="logs"`}
	lastNav := -1
	for _, marker := range navViews {
		at := strings.Index(appJS, marker)
		if at <= lastNav {
			t.Fatalf("navigation order must be overview → plugins → help → system → logs, %q is out of order", marker)
		}
		lastNav = at
	}
	if !strings.Contains(js, `} from './app-view-logs.js';`) {
		t.Fatal("help view must coexist with the restored runtime log module")
	}

	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)
	for _, want := range []string{
		`.help-view {`,
		`.help-toolbar {`,
		`.help-stage {`,
		`.help-stage__frame {`,
		`.help-image {`,
		`.help-fallback {`,
		`.help-fallback__text {`,
		`.help-image-error {`,
		`.is-hidden {`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("app.css missing help rule %q", want)
		}
	}
	fallback := cssRuleBody(t, css, ".help-fallback")
	for _, want := range []string{
		`backdrop-filter: blur(var(--blur-panel))`,
		`-webkit-backdrop-filter: blur(var(--blur-panel))`,
		`box-shadow: var(--panel-shadow)`,
		`var(--panel-sheen)`,
		`var(--text-shadow-panel)`,
	} {
		if !strings.Contains(fallback, want) {
			t.Fatalf("help fallback glass missing %q", want)
		}
	}
}

func TestRuntimeLogsViewContract(t *testing.T) {
	js := allJavaScript(t)
	for _, want := range []string{
		`const LOGS_PATH = '/api/logs'`,
		`const LOG_POLL_INTERVAL = 3000`,
		`params.set('level'`,
		`params.set('since'`,
		`data-action="log-level"`,
		`data-action="log-pause"`,
		`data-action="log-refresh"`,
		`data-action="log-clear"`,
		`data-action="log-restore"`,
		`data-action="log-copy"`,
		`id="log-search"`,
		`id="log-follow"`,
		`logsState.clearSeq`,
		`document.visibilityState === 'visible'`,
		`navigator.clipboard.writeText`,
		`data-view="logs"`,
		`运行日志`,
		`进程内存运行日志（已脱敏 · 只读）`,
		`仅告警+错误 (WARN+)`,
		`仅错误 (ERROR)`,
		`已捕获`,
		`log.level`,
		`logs: { title: '运行日志'`,
		`if (previous === 'logs' && view !== 'logs') stopLogsPolling();`,
		`if (state.view === 'logs') {`,
		`if (document.visibilityState !== 'visible') {`,
		`// 会话失效时日志轮询也必须停：不允许在登录页继续打 /api/logs。`,
		`stopLogsPolling();`,
		`resetLogsState();`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("runtime log view missing %q", want)
		}
	}

	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)
	for _, want := range []string{
		`.logs__toolbar {`,
		`.logs__summary {`,
		`.logs__stream {`,
		`.log-row {`,
		`.log-row--warn {`,
		`.log-row--error {`,
		`.log-badge {`,
		`.log-badge--warn {`,
		`.log-badge--error {`,
		`.log-attr {`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("app.css missing runtime log rule %q", want)
		}
	}
}

func TestMobileNavigationShowsFiveItems(t *testing.T) {
	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)
	start := strings.Index(css, "@media (max-width: 560px)")
	if start < 0 {
		t.Fatal("mobile navigation breakpoint missing")
	}
	block := css[start:]
	for _, want := range []string{
		`grid-template-columns: repeat(5, minmax(0, 1fr));`,
		`overflow: visible;`,
		`flex-direction: column;`,
		`font-size: 10.5px;`,
	} {
		if !strings.Contains(block, want) {
			t.Fatalf("mobile five-item navigation missing %q", want)
		}
	}
}

func TestSidebarCollapseContract(t *testing.T) {
	js := allJavaScript(t)
	for _, want := range []string{
		`const SIDEBAR_KEY = 'otonashi.control.sidebar'`,
		`function readSidebar(`,
		`function applySidebar(`,
		`function toggleSidebar(`,
		`document.documentElement.dataset.sidebar`,
		`data-action="sidebar-toggle"`,
		`aria-expanded`,
		`data-action="theme-cycle"`,
		`data-action="atmosphere-cycle"`,
		`class="sidebar__compact"`,
		`class="nav__text"`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("sidebar collapse missing %q", want)
		}
	}

	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)
	for _, want := range []string{
		`.sidebar__brand-row {`,
		`.sidebar__toggle {`,
		`.sidebar__compact {`,
		`.sidebar__hairline {`,
		`html[data-sidebar="collapsed"] .shell {`,
		`html[data-sidebar="collapsed"] .sidebar {`,
		`html[data-sidebar="collapsed"] .sidebar__compact {`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("app.css missing sidebar collapse rule %q", want)
		}
	}

	// 桌面端必须是可连续插值的固定定位胶囊，而不是 sticky <-> fixed 的瞬移。
	desktop := cssRuleBody(t, css, `.sidebar`)
	if !strings.Contains(css, `position: fixed;`) || !strings.Contains(css, `transform: translateY(-50%);`) {
		t.Fatal("desktop sidebar must use a fixed, vertically centred positioning strategy")
	}
	for _, want := range []string{
		`left: 10px;`,
		`width: 56px;`,
		`height: 380px;`,
		`border-radius: 999px;`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("collapsed capsule geometry missing %q", want)
		}
	}
	for _, want := range []string{
		`@media (min-width: 901px) and (max-height: 424px)`,
		`height: max(350px, calc(100vh - 44px));`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("collapsed capsule short-window fallback missing %q", want)
		}
	}
	if !strings.Contains(css, `padding-left: 296px;`) || !strings.Contains(css, `padding-left: 84px;`) {
		t.Fatal("workspace must yield space through an interpolatable padding-left")
	}
	if !strings.Contains(css, `@media (min-width: 1561px)`) || !strings.Contains(css, `left: calc(50vw - 758px);`) {
		t.Fatal("wide screens must pin the expanded sidebar to the container inner edge with a pure calc()")
	}
	_ = desktop

	// 折叠态必须只在桌面生效：移动端不能因为 localStorage 里的旧值而收窄。
	collapsedAt := strings.Index(css, `html[data-sidebar="collapsed"] .shell {`)
	if collapsedAt < 0 {
		t.Fatal("collapsed shell rule missing")
	}
	desktopStart := strings.LastIndex(css[:collapsedAt], "@media (min-width: 901px) {")
	if desktopStart < 0 {
		t.Fatal("collapsed rules must live inside a desktop-only media query")
	}
	if mobile := strings.Index(css[desktopStart:collapsedAt], "@media (max-width"); mobile >= 0 {
		t.Fatalf("collapsed rules must not sit behind a mobile media query (offset %d)", mobile)
	}

	// 阶段 P：统一动效变量 + 编排式显隐（折叠态不得再用 display: none 一刀切）。
	for _, want := range []string{
		`--ease-fluid: cubic-bezier(0.22, 1, 0.36, 1);`,
		`--ease-spring: cubic-bezier(0.2, 0.9, 0.22, 1.04);`,
		`--dur-morph: 400ms;`,
		`--dur-micro: 190ms;`,
		`html[data-sidebar-morphing="1"] .sidebar {`,
		`contain: layout style;`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("app.css missing fluid-motion rule %q", want)
		}
	}
	stagedAt := strings.Index(css, `html[data-sidebar="collapsed"] .brand,`)
	if stagedAt < 0 {
		t.Fatal("collapsed staged rule missing")
	}
	stagedEnd := strings.Index(css[stagedAt:], "\n  }")
	if stagedEnd < 0 {
		t.Fatal("collapsed staged rule is unterminated")
	}
	staged := css[stagedAt : stagedAt+stagedEnd]
	if strings.Contains(staged, "display: none") {
		t.Fatal("collapsed content must fade out through opacity/visibility staging, not display: none at frame 0")
	}
	for _, want := range []string{"opacity: 0;", "visibility: hidden;", "max-height: 0;", "pointer-events: none;"} {
		if !strings.Contains(staged, want) {
			t.Fatalf("collapsed staged rule missing %q", want)
		}
	}
	collapsedNavItem := cssRuleBody(t, css, `html[data-sidebar="collapsed"] .nav__item`)
	if strings.Contains(collapsedNavItem, "justify-content: center") {
		t.Fatal("collapsed nav items must keep the anchored flex-start baseline so icons do not jump horizontally")
	}

	// 热修：折叠态角标必须回到按钮右上角，不能沿用展开态的 top: 50% + translateY(-50%)。
	collapsedCount := cssRuleBody(t, css, `html[data-sidebar="collapsed"] .nav__count`)
	for _, want := range []string{"top: 2px;", "right: 4px;", "transform: none;", "pointer-events: none;"} {
		if !strings.Contains(collapsedCount, want) {
			t.Fatalf("collapsed nav count missing %q", want)
		}
	}

	// 热修：折叠隐藏块必须连盒模型一起清零，否则 padding / margin / border / min-height
	// 会在 56×380 胶囊里留下隐形空白，把顶部展开按钮挤到圆弧壁上。
	for _, want := range []string{"min-height: 0;", "padding: 0;", "margin: 0;", "border-width: 0;", "flex: 0 0 0;"} {
		if !strings.Contains(staged, want) {
			t.Fatalf("collapsed staged rule missing box-model reset %q", want)
		}
	}
	// 盒模型残余必须与 max-height / visibility 同拍（110ms 收紧）归零，不能在第 0 帧就塌掉。
	for _, want := range []string{
		"margin 0s linear 110ms",
		"padding 0s linear 110ms",
		"min-height 0s linear 110ms",
		"border-width 0s linear 110ms",
		"flex 0s linear 110ms",
	} {
		if !strings.Contains(staged, want) {
			t.Fatalf("collapsed staged rule must zero %q on the 110ms tightening beat", want)
		}
	}
	collapsedBrandRow := cssRuleBody(t, css, `html[data-sidebar="collapsed"] .sidebar__brand-row`)
	for _, want := range []string{"gap: 0;", "justify-content: center;"} {
		if !strings.Contains(collapsedBrandRow, want) {
			t.Fatalf("collapsed brand row missing %q", want)
		}
	}
	collapsedBrand := cssRuleBody(t, css, `html[data-sidebar="collapsed"] .sidebar__brand-row .brand`)
	for _, want := range []string{"flex: 0 0 0;", "max-width: 0;", "padding: 0;", "margin: 0;", "border-width: 0;"} {
		if !strings.Contains(collapsedBrand, want) {
			t.Fatalf("collapsed brand missing %q", want)
		}
	}
	collapsedToggle := cssRuleBody(t, css, `html[data-sidebar="collapsed"] .sidebar__toggle`)
	if !strings.Contains(collapsedToggle, "margin: 0 auto;") {
		t.Fatal("collapsed toggle must centre itself with margin: 0 auto")
	}
	collapsedSidebar := cssRuleBody(t, css, `html[data-sidebar="collapsed"] .sidebar`)
	if !strings.Contains(collapsedSidebar, "justify-content: center;") {
		t.Fatal("collapsed capsule must centre its icon cluster vertically")
	}

	// 展开态把发丝线与主题按钮的盒模型清零了，折叠态必须显式还原 flex 基准，
	// 否则胶囊里的分隔线与主题图标会被压成 0 高。
	for _, selector := range []string{
		`html[data-sidebar="collapsed"] .sidebar__hairline`,
		`html[data-sidebar="collapsed"] .sidebar__compact`,
	} {
		if body := cssRuleBody(t, css, selector); !strings.Contains(body, "flex: 0 0 auto;") {
			t.Fatalf("%s must restore a non-zero flex basis", selector)
		}
	}

	// 基础规则把发丝线设成 display: none，桌面块必须显式恢复，否则胶囊里两条分隔线不会渲染。
	desktopHairlineOK := false
	for at := 0; ; {
		idx := strings.Index(css[at:], ".sidebar__hairline {")
		if idx < 0 {
			break
		}
		at += idx
		if end := strings.Index(css[at:], "}"); end > 0 && strings.Contains(css[at:at+end], "display: block;") {
			desktopHairlineOK = true
			break
		}
		at += len(".sidebar__hairline {")
	}
	if !desktopHairlineOK {
		t.Fatal("a desktop .sidebar__hairline rule must restore display: block so the collapsed capsule keeps its separators")
	}

	// 平滑：收起方向弹性间隔不得在 110ms 那一帧把余量一次性放掉，否则图标簇会整体跳位；
	// 展开方向必须立刻恢复吸收，避免内容先居中、再被落位的内容顶回。
	collapsedSpacer := cssRuleBody(t, css, `html[data-sidebar="collapsed"] .sidebar__spacer`)
	if !strings.Contains(collapsedSpacer, "flex-grow var(--dur-morph)") {
		t.Fatal("collapsed spacer must decay flex-grow over --dur-morph so the icon cluster glides to the capsule centre")
	}
	if strings.Contains(collapsedSpacer, "max-height: 0;") {
		t.Fatal("collapsed spacer must not clamp max-height to 0, otherwise the free space is released in a single frame")
	}
	expandedSpacer := cssRuleBody(t, css, `.sidebar .sidebar__spacer`)
	if !strings.Contains(expandedSpacer, "flex-grow 0s linear 0ms") {
		t.Fatal("expanded spacer must reclaim the free space immediately so the content does not bounce while expanding")
	}

	if !strings.Contains(css, `data-sidebar-morphing`) {
		t.Fatal("sidebar morph window state must exist")
	}
	for _, want := range []string{
		`function markSidebarMorphing(`,
		`dataset.sidebarMorphing = '1'`,
		`if (event.target !== sidebar) return;`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("sidebar morph wiring missing %q", want)
		}
	}

	// 阶段 U：收放窗口必须保留静止态毛玻璃，不得再用近不透明补偿色制造黑屏跳变。
	for _, stale := range []string{
		`--morph-sidebar-bg`,
		`--morph-panel-bg`,
		`--morph-card-bg`,
		`background: var(--morph-`,
		`backdrop-filter: none;`,
		`html[data-sidebar-morphing="1"] .pulse-card {`,
	} {
		if strings.Contains(css, stale) {
			t.Fatalf("sidebar morph window retained visual override %q", stale)
		}
	}
	for _, want := range []string{
		`will-change: left, width, height, border-radius, backdrop-filter;`,
		`html[data-sidebar-morphing="1"] .panel,`,
		`html[data-sidebar-morphing="1"] .system-group`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("sidebar morph glass continuity rule missing %q", want)
		}
	}
	for _, want := range []string{
		`function clearSidebarMorphing(`,
		`sidebarMorphEnd.sidebar.removeEventListener('transitionend', sidebarMorphEnd.handler);`,
		`window.matchMedia('(prefers-reduced-motion: reduce)').matches`,
		`windowMs + 80`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("sidebar morph teardown missing %q", want)
		}
	}
}

func TestOverviewBoardContract(t *testing.T) {
	js := allJavaScript(t)

	// 阶段 1：总览默认文案口语化（系统配置页分组标题不受影响）。
	for _, want := range []string{
		`traffic: Object.freeze({ title: '事件总数', altTitle: '消息总数' })`,
		`render: Object.freeze({ title: '渲染延迟' })`,
		`stats: Object.freeze({ title: '指令统计'`,
		`summary: Object.freeze({ title: '运行概览'`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("overview default copy missing %q", want)
		}
	}
	for _, stale := range []string{"分发器吞吐", "Render 探活", "触发脉冲", "title: '运行边界'"} {
		if strings.Contains(js, stale) {
			t.Fatalf("overview retained backend jargon %q", stale)
		}
	}
	if !strings.Contains(js, `'基础与运行边界'`) {
		t.Fatal("system config group title must stay untouched")
	}

	// 阶段 2：真实消息口径 + 看板编辑契约。
	for _, want := range []string{
		`const BOARD_KEY = 'otonashi.control.overview_board'`,
		`const BOARD_VERSION = 1`,
		`const BOARD_TITLE_MAX = 24`,
		`dispatcher.messages_total`,
		`全部事件 ${fmtInt(dispatcher.delivered_total)}`,
		`data-action="board-edit"`,
		`data-action="board-done"`,
		`data-action="board-reset"`,
		`data-action="board-hide"`,
		`data-action="board-show"`,
		`data-action="board-move"`,
		`data-action="board-metric"`,
		`data-action="board-show-all"`,
		`data-board-title=`,
		`data-board-card=`,
		`draggable="true"`,
		`function sanitizeBoard(`,
		`function loadBoard(`,
		`function saveBoard(`,
		`window.localStorage.setItem(BOARD_KEY`,
		`if (boardState.editing || boardHasFocus()) return;`,
		`所有${label}已隐藏`,
		// 阶段 P：FLIP 助手与口径刷新补间。
		`function flipOverviewChange(`,
		`function prefersReducedMotion(`,
		`el.animate(`,
		"transform: `translate(${dx}px, ${dy}px)`",
		`opacity: 0.45, transform: 'translateY(4px)'`,
		`root.classList.add('is-board-enter')`,
		// 阶段 Q：第 10 张卡（主机资源）与独立刷新。
		`const HOST_CARD_ID = 'host'`,
		`const HOST_POSITIONS = Object.freeze(['top', 'bottom'])`,
		`const HOST_DEFAULT_POSITION = 'bottom'`,
		`host: Object.freeze({ title: '主机资源' })`,
		`hostPosition: HOST_DEFAULT_POSITION`,
		`const hostPosition = HOST_POSITIONS.includes(raw.hostPosition) ? raw.hostPosition : HOST_DEFAULT_POSITION;`,
		`data-action="host-refresh"`,
		`api('/api/host')`,
		`data-heat=`,
		`function hostCardHTML(`,
		`function patchHostCard(`,
		`function refreshHost(`,
		`function hostHeatLevel(`,
		`function fmtHostBytes(`,
		`data-board-group="host"`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("overview board contract missing %q", want)
		}
	}

	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)
	for _, want := range []string{
		`.board-hidden-bar {`,
		`.board-tools {`,
		`.board-title-input {`,
		`.board-metric {`,
		`.board-guard {`,
		`.board-card.is-drag-over {`,
		`.pulse-grid[data-cols="2"] {`,
		`.split-grid[data-cols="1"] {`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("app.css missing overview board rule %q", want)
		}
	}
	// 列数自适应必须只在桌面生效，避免覆盖移动端单列布局。
	colsAt := strings.Index(css, `.pulse-grid[data-cols="2"] {`)
	if colsAt < 0 {
		t.Fatal("pulse grid column rule missing")
	}
	desktopStart := strings.LastIndex(css[:colsAt], "@media (min-width: 901px) {")
	if desktopStart < 0 {
		t.Fatal("pulse grid column rules must live inside a desktop-only media query")
	}
}

func TestHostResourceCardContract(t *testing.T) {
	js := allJavaScript(t)
	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)

	// 看板扩到 10 张：4 状态卡 + 5 主体卡 + 1 主机资源卡。
	for _, want := range []string{
		`const PULSE_IDS = Object.freeze(['onebot', 'traffic', 'render', 'triggers'])`,
		`const PANEL_IDS = Object.freeze(['stats', 'plugins', 'accounts', 'system', 'summary'])`,
		`const HOST_CARD_ID = 'host'`,
		`host: Object.freeze({ title: '主机资源' })`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("host resource card contract missing %q", want)
		}
	}

	// 三栏内容与 SVG 属性写法：宽度只写属性，填色只走 CSS。
	for _, want := range []string{
		`CPU 使用率`,
		`内存使用`,
		`运行进程`,
		`工作集 (RSS)`,
		`Go 堆内存`,
		`协程 · GC`,
		`<svg class="host-bar" viewBox="0 0 100 6"`,
		`class="host-bar__fill"`,
		`class="host-bar__proc"`,
		`class="host-bar__other"`,
		`class="host-core"`,
		`data-heat="${hostHeatLevel(percent)}"`,
		`音无进程`,
		`其他已用`,
		`空闲`,
		`总内存`,
		`活跃核心`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("host resource card markup missing %q", want)
		}
	}

	// 热力配色必须双主题各有一套，高负载反白。
	for _, want := range []string{
		`.host-cell {`,
		`.host-bar__track {`,
		`.host-bar__fill {`,
		`.host-bar__proc {`,
		`.host-bar__other {`,
		`.host-cores {`,
		`.host-core[data-heat="0"]`,
		`.host-core[data-heat="5"]`,
		`--heat-ink:`,
		`--host-bar-other:`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("app.css missing host resource rule %q", want)
		}
	}
	if strings.Count(css, "--heat-0:") < 2 {
		t.Fatal("host heat colours must exist for both mist and midnight")
	}
	hostGrid := cssRuleBody(t, css, ".host-card__grid")
	if !strings.Contains(hostGrid, "repeat(3, minmax(0, 1fr))") {
		t.Fatal("host card must use a three column desktop grid")
	}

	// 独立刷新：只打 /api/host，按受控节拍轮询，切页即停。
	for _, want := range []string{
		`const HOST_POLL_INTERVAL = 4500;`,
		`function startHostPolling()`,
		`function stopHostPolling()`,
		`if (action === 'host-refresh') { refreshHost(); return; }`,
		`if (view !== 'overview') stopHostPolling();`,
		`if (boardEditing() || boardHasFocus()) return;`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("host polling contract missing %q", want)
		}
	}
}

func TestConsoleMotionContract(t *testing.T) {
	js := allJavaScript(t)
	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)

	for _, want := range []string{
		`#view-root.is-entering {`,
		`@keyframes viewEnter`,
		`@keyframes overlayEnter`,
		`@keyframes sheetEnter`,
		`@keyframes sheetExit`,
		`@keyframes confirmPop`,
		`.overlay.is-closing {`,
		`.config-sheet.is-closing {`,
		`.confirm-layer.is-closing {`,
		`.confirm-card.is-closing {`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("app.css missing motion rule %q", want)
		}
	}
	if !strings.Contains(css, "@media (prefers-reduced-motion: reduce)") {
		t.Fatal("reduced-motion protection must stay in place")
	}

	for _, want := range []string{
		`function playViewEnter(`,
		`classList.add('is-entering')`,
		`overlay.dataset.closing = '1'`,
		`layer.classList.add('is-closing')`,
		`window.setTimeout(done, 220)`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("motion wiring missing %q", want)
		}
	}
	// 退场收尾必须幂等：不能出现第二次无条件 remove 覆盖新节点。
	if !strings.Contains(js, `if (settled) return;`) {
		t.Fatal("exit teardown must be idempotent")
	}
	if !strings.Contains(js, `ROOT.querySelectorAll('#config-overlay').forEach((node) => node.remove());`) {
		t.Fatal("a new mount must clear overlays that are still exiting")
	}
	if !strings.Contains(js, `state.sidebar === 'collapsed' && event.target.closest('.sidebar')`) {
		t.Fatal("clicking the capsule shell must expand the sidebar")
	}

	// 阶段 P：animationend 冒泡守卫 + 120ms 延迟 loading + 套件 FLIP。
	for _, want := range []string{
		`if (event.target !== root) return;`,
		`if (event.target !== layer) return;`,
		`if (event.target !== overlay) return;`,
		`let navSeq = 0;`,
		`navTimer = window.setTimeout(() => {`,
		`}, 120);`,
		`function flipPluginList(`,
		`children.classList.add('is-just-expanded')`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("fluid motion wiring missing %q", want)
		}
	}
	for _, want := range []string{
		`#view-root.is-board-enter .board-hidden-bar {`,
		`@keyframes boardBarEnter`,
		`@keyframes boardToolsEnter`,
		`@keyframes metricRefresh`,
		`@keyframes suiteChildrenEnter`,
		`.plugin-suite__children.is-just-expanded {`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("app.css missing fluid motion rule %q", want)
		}
	}
	// 切页必须走 navSeq + 延迟阈值，不得同步清空页面画 loading 占位。
	if !strings.Contains(js, `const seq = ++navSeq;`) {
		t.Fatal("switchView must guard against out-of-order navigation with navSeq")
	}
}

func TestBuiltinConfirmDialogContract(t *testing.T) {
	js := allJavaScript(t)
	if strings.Contains(js, "window.confirm") {
		t.Fatal("the console must not fall back to the native window.confirm dialog")
	}
	for _, want := range []string{
		`function confirmDialog(`,
		`layer.className = 'confirm-layer'`,
		`data-confirm="ok"`,
		`data-confirm="cancel"`,
		`layer.setAttribute('role', 'alertdialog')`,
		`layer.setAttribute('aria-modal', 'true')`,
		`document.addEventListener('keydown', onKey, true)`,
		`未保存的修改，切换后会丢弃`,
		`丢弃并切换`,
		`丢弃并关闭`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("built-in confirm dialog missing %q", want)
		}
	}

	cssAsset, ok := AssetByName("app.css")
	if !ok {
		t.Fatal("app.css missing")
	}
	css := string(cssAsset.Body)
	for _, want := range []string{`.confirm-layer {`, `.confirm-card {`, `.confirm-card__actions {`} {
		if !strings.Contains(css, want) {
			t.Fatalf("app.css missing confirm dialog rule %q", want)
		}
	}
	if !strings.Contains(css, "z-index: 60;") {
		t.Fatal("confirm layer must stack above the config overlay")
	}
}

func TestConfigOptimisticLockAndGroupPatchesFrontendContract(t *testing.T) {
	js := allJavaScript(t)
	for _, want := range []string{
		"group_patches: { [config.groupSelector]: cleaned }",
		"expected_revision: config.data.revision",
		"promote_user_to_defaults: true, expected_revision: config.data.revision",
		"error.code === 'revision_conflict'",
		"配置版本冲突",
		"加载最新版本",
		"保留草稿",
		"await loadPlugins();",
		"await reloadConfig();",
		"配置已在其他页面更新，请加载最新版本后重试。",
		"获取服务端当前配置内容",
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("config conflict contract missing %q", want)
		}
	}
	if strings.Contains(js, "revision 与 layers") {
		t.Fatal("config conflict dialog still exposes internal revision/layers field names")
	}
	if strings.Contains(js, "const groups = deepClone(config.data.layers.groups || {});") {
		t.Fatal("saveConfig still sends the whole groups table instead of a group_patches patch")
	}
	// The conflict dialog must be the built-in confirmDialog, never a native dialog.
	if strings.Contains(js, "window.confirm") || strings.Contains(js, ".style") || strings.Contains(js, "style=\"") {
		t.Fatal("console red line violated by the conflict handling")
	}
	if !strings.Contains(js, "confirmLabel: '加载最新版本',") || !strings.Contains(js, "cancelLabel: '保留草稿',") {
		t.Fatal("revision conflict confirmDialog must offer reload / keep draft choices")
	}
	// The working copy for the selected group still comes from the selector only.
	if !strings.Contains(js, "deepClone((layers.groups || {})[selector] || {})") {
		t.Fatal("layerWorkingCopy lost the selected selector working copy")
	}
}

func TestDiagnosticsPanelContract(t *testing.T) {
	asset, ok := AssetByName("app-view-diagnostics.js")
	if !ok {
		t.Fatal("missing diagnostics module")
	}
	js := string(asset.Body)
	for _, want := range []string{"api('/api/diagnostics')", "textContent", "replaceChildren", "diagnosticCard", "check.suggestion", "data.checked_at", "重新体检", "复制脱敏诊断报告", "navigator.clipboard.writeText(report.plain_summary)", "aria-busy", "banner.isConnected"} {
		if !strings.Contains(js, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, unsafe := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "localStorage", "https://", "http://"} {
		if strings.Contains(js, unsafe) {
			t.Errorf("unsafe diagnostics module construct %q", unsafe)
		}
	}
	entry, _ := AssetByName("app.js")
	if !strings.Contains(string(entry.Body), `data-view="diagnostics"`) || !strings.Contains(string(entry.Body), "renderDiagnosticsView()") {
		t.Fatal("missing diagnostics navigation")
	}
	css, _ := AssetByName("app.css")
	for _, selector := range []string{".diag-grid", ".diag-warn", ".diag-error", ".diag-advice"} {
		if !strings.Contains(string(css.Body), selector) {
			t.Errorf("missing %s", selector)
		}
	}
}
