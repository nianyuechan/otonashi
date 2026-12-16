package logier_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	renderclient "github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

func newHelpCatalogManager(t *testing.T, sender *captureSender, active logier.HelpAvailability, catalog []logier.HelpGroup, renderer sdk.Renderer, emojiLibrary ...bool) *pluginmanager.Manager {
	t.Helper()
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.HelpPluginID: {Defaults: map[string]any{"enabled": true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)),
		pluginmanager.Options{Config: registry, Render: renderer})
	if err := manager.Register(logier.NewHelp(logier.HelpOptions{
		Active: active, Catalog: catalog, EmojiLibrary: len(emojiLibrary) > 0 && emojiLibrary[0],
	})); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Stop(ctx); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
	})
	return manager
}

// newHelpAccountManager is the account-mapped twin of newHelpCatalogManager:
// the help plugin receives EmojiMaterialForAccount and resolves the copy per
// event instead of one build-wide flag.
func newHelpAccountManager(t *testing.T, sender *captureSender, active logier.HelpAvailability, renderer sdk.Renderer, material func(int64) bool) *pluginmanager.Manager {
	t.Helper()
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.HelpPluginID: {Defaults: map[string]any{"enabled": true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)),
		pluginmanager.Options{Config: registry, Render: renderer})
	if err := manager.Register(logier.NewHelp(logier.HelpOptions{
		Active: active, EmojiMaterialForAccount: material,
	})); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Stop(ctx); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
	})
	return manager
}

// TestCaptureAccountHelpRenderRequests exports every page of the representative
// account help states: two mapped accounts with a library, an explicitly empty
// account, an unmapped account with no default root, and an empty menu. Each
// case name carries <case>-<account>-<state>-p<page>, so the file cannot claim a
// complete menu while storing only page one.
func TestCaptureAccountHelpRenderRequests(t *testing.T) {
	output := os.Getenv("HELP_ACCOUNT_RENDER_SMOKE_REQUESTS")
	if output == "" {
		t.Skip("set HELP_ACCOUNT_RENDER_SMOKE_REQUESTS to export account help render requests")
	}
	cases := make([]logierRenderSmokeCase, 0, 7)

	capture := func(selfID int64, material func(int64) bool, active logier.HelpAvailability) []sdk.RenderRequest {
		t.Helper()
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager := newHelpAccountManager(t, &captureSender{}, active, renderer, material)
		event := helpGroupEvent("#logier帮助")
		event.SelfID = selfID
		if err := manager.HandleEvent(context.Background(), event); err != nil {
			t.Fatal(err)
		}
		requests := renderer.snapshot()
		if len(requests) == 0 {
			t.Fatalf("account %d produced no help page", selfID)
		}
		return requests
	}
	appendPages := func(prefix string, requests []sdk.RenderRequest) {
		t.Helper()
		for index, request := range requests {
			if request.Options.WaitSelector != "#ready" || !strings.Contains(request.HTML, `id="ready"`) {
				t.Fatalf("%s page %d wait selector %q has no matching ready node", prefix, index+1, request.Options.WaitSelector)
			}
			if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") ||
				strings.Contains(request.HTML, "url(file:") || strings.Contains(request.HTML, "url(../") ||
				strings.Contains(request.HTML, "url(/") {
				t.Fatalf("%s page %d HTML contains a public-network resource", prefix, index+1)
			}
			cases = append(cases, logierRenderSmokeCase{
				Name: fmt.Sprintf("%s-p%d", prefix, index+1),
				Request: renderclient.Request{
					HTML: request.HTML,
					Options: renderclient.RenderOptions{
						Width:             request.Options.Width,
						Height:            request.Options.Height,
						DeviceScaleFactor: request.Options.DeviceScaleFactor,
						TimeoutMS:         int(request.Options.Timeout / time.Millisecond),
						WaitUntil:         request.Options.WaitUntil,
						WaitSelector:      request.Options.WaitSelector,
					},
				},
			})
		}
	}
	assertPages := func(label string, requests []sdk.RenderRequest, notice string, forbidden ...string) {
		t.Helper()
		for index, request := range requests {
			if !strings.Contains(request.HTML, notice) {
				t.Fatalf("%s page %d does not carry the expected notice", label, index+1)
			}
			for _, stale := range forbidden {
				if strings.Contains(request.HTML, stale) {
					t.Fatalf("%s page %d kept stale copy %q", label, index+1, stale)
				}
			}
		}
	}

	libraryActive := allHelpFeatures()
	libraryActive[logier.CustomAPIPluginID] = true
	libraryMaterial := helpAccountMaterial(10, 11, 13)

	library10 := capture(10, libraryMaterial, &helpActive{enabled: libraryActive})
	assertPages("help-account-10-library", library10, helpLibraryNotice, helpAccountNoMaterialNotice, helpDefaultNotice)
	if len(library10) != 1 {
		t.Fatalf("account 10 library pages = %d, want 1", len(library10))
	}
	for _, want := range []string{helpLibraryDesc, "从本地图库取表情；缺素材时回退文字", "#图片指令"} {
		if !strings.Contains(library10[0].HTML, want) {
			t.Fatalf("account 10 page 1 misses %q", want)
		}
	}
	appendPages("help-account-10-library", library10)

	library11 := capture(11, libraryMaterial, &helpActive{enabled: libraryActive})
	assertPages("help-account-11-library", library11, helpLibraryNotice, helpAccountNoMaterialNotice, helpDefaultNotice)
	if len(library11) != 1 {
		t.Fatalf("account 11 library pages = %d, want 1", len(library11))
	}
	appendPages("help-account-11-library", library11)

	noCustomAPI := allHelpFeatures()
	noDefaultMaterial := helpAccountMaterial(10, 11)

	explicitEmpty := capture(12, noDefaultMaterial, &helpActive{enabled: noCustomAPI})
	assertPages("help-account-12-explicit-empty", explicitEmpty, helpAccountNoMaterialNotice,
		helpLibraryNotice, helpDefaultNotice, "默认构建无真实素材", "回复离线占位表情", "#图片指令")
	if !strings.Contains(explicitEmpty[0].HTML, helpAccountNoMaterialDesc) ||
		!strings.Contains(explicitEmpty[0].HTML, helpAccountNoMaterialPokeDesc) {
		t.Fatal("account 12 explicit-empty page does not describe the account state")
	}
	appendPages("help-account-12-explicit-empty", explicitEmpty)

	unmapped := capture(13, noDefaultMaterial, &helpActive{enabled: noCustomAPI})
	assertPages("help-account-13-nodefault-unmapped", unmapped, helpAccountNoMaterialNotice,
		helpLibraryNotice, helpDefaultNotice, "默认构建无真实素材", "回复离线占位表情", "#图片指令")
	appendPages("help-account-13-nodefault-unmapped", unmapped)

	emptyMenu := capture(12, noDefaultMaterial, &helpActive{missing: true})
	assertPages("help-account-12-empty-menu", emptyMenu, helpAccountNoMaterialNotice,
		helpLibraryNotice, helpDefaultNotice, "回复离线占位表情")
	if !strings.Contains(emptyMenu[0].HTML, "当前没有已运行且启用的功能") {
		t.Fatal("empty menu lost its empty message")
	}
	appendPages("help-account-12-empty-menu", emptyMenu)

	payload, err := json.MarshalIndent(cases, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, append(payload, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("captured %d account help render requests at %s", len(cases), output)
}

// TestCaptureHelpRenderRequests exports the exact requests produced by the
// real help handler for the normal, empty and long-entry cards. TestChromedpSmoke
// consumes this file with a real Edge process; no public network is used.
func TestCaptureHelpRenderRequests(t *testing.T) {
	output := os.Getenv("HELP_RENDER_SMOKE_REQUESTS")
	if output == "" {
		t.Skip("set HELP_RENDER_SMOKE_REQUESTS to export real help render requests")
	}
	cases := make([]logierRenderSmokeCase, 0, 3)
	appendCase := func(name string, request sdk.RenderRequest) {
		t.Helper()
		if strings.TrimSpace(request.HTML) == "" {
			t.Fatalf("%s produced empty HTML", name)
		}
		if request.Options.WaitSelector != "#ready" || !strings.Contains(request.HTML, `id="ready"`) {
			t.Fatalf("%s wait selector %q has no matching ready node", name, request.Options.WaitSelector)
		}
		if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") ||
			strings.Contains(request.HTML, "url(file:") || strings.Contains(request.HTML, "url(../") ||
			strings.Contains(request.HTML, "url(/") {
			t.Fatalf("%s HTML contains a public-network resource", name)
		}
		cases = append(cases, logierRenderSmokeCase{
			Name: name,
			Request: renderclient.Request{
				HTML: request.HTML,
				Options: renderclient.RenderOptions{
					Width:             request.Options.Width,
					Height:            request.Options.Height,
					DeviceScaleFactor: request.Options.DeviceScaleFactor,
					TimeoutMS:         int(request.Options.Timeout / time.Millisecond),
					WaitUntil:         request.Options.WaitUntil,
					WaitSelector:      request.Options.WaitSelector,
					OmitBackground:    request.Options.OmitBackground,
				},
			},
		})
	}

	// Normal group menu: all current Go slices are running and enabled.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager := newHelpCatalogManager(t, &captureSender{}, &helpActive{enabled: allHelpFeatures()}, nil, renderer)
		if err := manager.HandleEvent(context.Background(), helpGroupEvent("#logier帮助")); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		for _, want := range []string{"鸢尾花帮助", "今日系列", "表情包", "塔罗", "#塔罗牌 / #塔罗", "#占卜", "#彩虹塔罗牌", "返回 #音无帮助", "默认构建无真实素材"} {
			if !strings.Contains(request.HTML, want) {
				t.Fatalf("normal help card missing %q", want)
			}
		}
		appendCase("help-normal", request)
	}

	// Library-enabled menu: the startup fact switches the two emoji descriptions
	// and the notice, but the catalogue shape and fixed-height chrome stay the
	// same. This gives the optional copy real-browser layout evidence.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager := newHelpCatalogManager(t, &captureSender{}, &helpActive{enabled: allHelpFeatures()}, nil, renderer, true)
		if err := manager.HandleEvent(context.Background(), helpGroupEvent("#logier帮助")); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		for _, want := range []string{"随机发送本地图库分类；缺素材时明确说明", "从本地图库取表情；缺素材时回退文字", "表情素材仅来自本地图库只读快照"} {
			if !strings.Contains(request.HTML, want) {
				t.Fatalf("library help card missing %q", want)
			}
		}
		if strings.Contains(request.HTML, "默认构建不含真实表情素材") {
			t.Fatal("library help card still claims the build has no material")
		}
		if strings.Contains(request.HTML, "新成员入群") || strings.Contains(request.HTML, "鹿榜 / 戒鹿榜") {
			t.Fatal("logier help card leaked deer or notice entries")
		}
		appendCase("help-library-normal", request)
	}

	// Empty menu: the availability snapshot reports nothing running.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager := newHelpCatalogManager(t, &captureSender{}, &helpActive{missing: true}, nil, renderer)
		if err := manager.HandleEvent(context.Background(), helpGroupEvent("iris菜单")); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		if !strings.Contains(request.HTML, "当前没有已运行且启用的功能") {
			t.Fatalf("empty help card lost its message")
		}
		appendCase("help-empty", request)
	}

	// A single group with long entries: a 100+ rune command and description
	// exercise truncation while the card keeps its footer inside the page.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		longTitle := strings.Repeat("超长命令名称", 12)
		longDesc := strings.Repeat("很长的功能说明需要截断，不能撑破卡片底部。", 10)
		catalog := []logier.HelpGroup{{
			Name: strings.Repeat("超长分组名", 8),
			Items: []logier.HelpItem{
				{Title: longTitle, Desc: longDesc, PluginID: "stress.plugin"},
				{Title: "普通条目", Desc: "正常说明", PluginID: "stress.plugin"},
			},
		}}
		manager := newHelpCatalogManager(t, &captureSender{}, &helpActive{enabled: map[string]bool{"stress.plugin": true}}, catalog, renderer)
		if err := manager.HandleEvent(context.Background(), helpGroupEvent("#yuanwei指令")); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		if !strings.Contains(request.HTML, "…") {
			t.Fatalf("long entry was not truncated")
		}
		if strings.Contains(request.HTML, longTitle) {
			t.Fatalf("full long title leaked into the card")
		}
		if !strings.Contains(request.HTML, `id="ready"`) {
			t.Fatalf("long help card lost its ready footer")
		}
		appendCase("help-long", request)
	}

	// The largest catalogue the filters allow: six groups, 24 items and 15 grid
	// rows. It must paginate instead of producing one oversized card.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		counts := []int{5, 5, 4, 4, 4, 2}
		catalog := make([]logier.HelpGroup, 0, len(counts))
		for groupIndex, count := range counts {
			items := make([]logier.HelpItem, 0, count)
			for itemIndex := 0; itemIndex < count; itemIndex++ {
				items = append(items, logier.HelpItem{
					Title:    "分组" + string(rune('A'+groupIndex)) + "命令" + string(rune('0'+itemIndex)),
					Desc:     strings.Repeat("离线说明", 6),
					PluginID: "stress.plugin",
				})
			}
			catalog = append(catalog, logier.HelpGroup{Name: "分组" + string(rune('A'+groupIndex)), Items: items})
		}
		manager := newHelpCatalogManager(t, &captureSender{}, &helpActive{enabled: map[string]bool{"stress.plugin": true}}, catalog, renderer)
		if err := manager.HandleEvent(context.Background(), helpGroupEvent("#logier帮助")); err != nil {
			t.Fatal(err)
		}
		requests := renderer.snapshot()
		if len(requests) < 2 {
			t.Fatalf("max catalogue did not paginate: %d page(s)", len(requests))
		}
		for index, request := range requests {
			if request.Options.Height > 1500 {
				t.Fatalf("help-max page %d height = %d", index+1, request.Options.Height)
			}
			if !strings.Contains(request.HTML, "v0.1.0") ||
				!strings.Contains(request.HTML, fmt.Sprintf("%d/%d", index+1, len(requests))) {
				t.Fatalf("help-max page %d has no page label", index+1)
			}
			appendCase("help-max-"+strconv.Itoa(index+1), request)
		}
	}

	// Custom image commands: the startup library plus one usable command is the
	// only scene that advertises "#图片指令". The scoped logier directory has
	// twelve rows and fits one page; deer and notice entries stay out.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		active := allHelpFeatures()
		active[logier.CustomAPIPluginID] = true
		manager := newHelpCatalogManager(t, &captureSender{}, &helpActive{enabled: active}, nil, renderer, true)
		if err := manager.HandleEvent(context.Background(), helpGroupEvent("#logier帮助")); err != nil {
			t.Fatal(err)
		}
		requests := renderer.snapshot()
		if len(requests) != 1 {
			t.Fatalf("custom command menu produced %d page(s), want one", len(requests))
		}
		if !strings.Contains(requests[0].HTML, "#图片指令") ||
			!strings.Contains(requests[0].HTML, "列出可用图片指令；素材仅来自本地图库") {
			t.Fatalf("custom command menu lost its entry")
		}
		for index, request := range requests {
			if request.Options.Height > 1500 {
				t.Fatalf("help-customapi page %d height = %d", index+1, request.Options.Height)
			}
			if !strings.Contains(request.HTML, "v0.1.0") ||
				!strings.Contains(request.HTML, fmt.Sprintf("%d/%d", index+1, len(requests))) {
				t.Fatalf("help-customapi page %d has no page label", index+1)
			}
		}
		for index, request := range requests {
			appendCase("help-customapi-"+strconv.Itoa(index+1), request)
		}
	}

	// A library alone is not enough: without a usable command the entry must stay
	// hidden, so an operator who only dropped in images does not get a command the
	// bot cannot serve.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager := newHelpCatalogManager(t, &captureSender{}, &helpActive{enabled: allHelpFeatures()}, nil, renderer, true)
		if err := manager.HandleEvent(context.Background(), helpGroupEvent("#logier帮助")); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		if strings.Contains(request.HTML, "#图片指令") {
			t.Fatal("library-only menu advertised a custom command it cannot serve")
		}
	}

	payload, err := json.MarshalIndent(cases, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, append(payload, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("captured %d real help render requests at %s", len(cases), output)
}

// TestCapturePluginHelpRenderRequests exports the real main card and each of
// the three plugin directories through the ordinary message dispatcher. The
// landscape/no-illustration variants used by the evidence harness derive only
// from the captured main HTML, never from a second hand-written template.
func TestCapturePluginHelpRenderRequests(t *testing.T) {
	output := os.Getenv("PLUGIN_HELP_RENDER_SMOKE_REQUESTS")
	if output == "" {
		t.Skip("set PLUGIN_HELP_RENDER_SMOKE_REQUESTS to export main and plugin-directory help requests")
	}
	active := allHelpFeatures()
	active[logier.CustomAPIPluginID] = true
	for _, pluginID := range []string{"rconsole", "memes.core", "miao.profile", "stats", "webpage", "speech"} {
		active[pluginID] = true
	}
	cases := make([]logierRenderSmokeCase, 0, 4)
	capture := func(name, command string, height int) {
		t.Helper()
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager := newHelpCatalogManager(t, &captureSender{}, &helpActive{enabled: active}, nil, renderer, true)
		if err := manager.HandleEvent(context.Background(), helpGroupEvent(command)); err != nil {
			t.Fatal(err)
		}
		requests := renderer.snapshot()
		if len(requests) != 1 {
			t.Fatalf("%s produced %d pages, want one", command, len(requests))
		}
		request := requests[0]
		if request.Options.Width != 760 || request.Options.Height != height {
			t.Fatalf("%s viewport = %dx%d, want 760x%d", command, request.Options.Width, request.Options.Height, height)
		}
		if request.Options.WaitSelector != "#ready" || !strings.Contains(request.HTML, `id="ready"`) {
			t.Fatalf("%s lost its ready node", command)
		}
		if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") ||
			strings.Contains(request.HTML, "url(file:") || strings.Contains(request.HTML, "url(../") || strings.Contains(request.HTML, "url(/") {
			t.Fatalf("%s contains an external resource", command)
		}
		cases = append(cases, logierRenderSmokeCase{
			Name: name,
			Request: renderclient.Request{HTML: request.HTML, Options: renderclient.RenderOptions{
				Width: request.Options.Width, Height: request.Options.Height,
				DeviceScaleFactor: request.Options.DeviceScaleFactor,
				TimeoutMS:         int(request.Options.Timeout / time.Millisecond),
				WaitUntil:         request.Options.WaitUntil, WaitSelector: request.Options.WaitSelector,
				OmitBackground: request.Options.OmitBackground,
			}},
		})
	}
	capture("plugin-main", "#音无帮助", 923)
	capture("plugin-logier", "#鸢尾花帮助", 1145)
	capture("plugin-deer", "#鹿管帮助", 641)
	capture("plugin-notice", "#群管帮助", 537)
	payload, err := json.MarshalIndent(cases, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, append(payload, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("captured %d main/plugin-directory render requests at %s", len(cases), output)
}

// TestCaptureExtensionHelpRenderRequests exports the dynamic extension
// directories and the full 11-row main menu (all ten extension plugins
// mounted) for real Chromium rendering. Set EXT_HELP_RENDER_SMOKE_REQUESTS to
// the output JSON path.
func TestCaptureExtensionHelpRenderRequests(t *testing.T) {
	output := os.Getenv("EXT_HELP_RENDER_SMOKE_REQUESTS")
	if output == "" {
		t.Skip("set EXT_HELP_RENDER_SMOKE_REQUESTS to export extension help render requests")
	}
	active := allHelpFeatures()
	active[logier.CustomAPIPluginID] = true
	for _, pluginID := range []string{"rconsole", "memes.core", "miao.profile", "stats", "webpage", "speech"} {
		active[pluginID] = true
	}
	for _, pluginID := range []string{"gomoku", "texttools", "reminder", "idiom", "minigames", "rhythmsign", "anime", "notecard", "bakery", "party", "p520"} {
		active[pluginID] = true
	}
	cases := make([]logierRenderSmokeCase, 0, 3)
	capture := func(name, command string, wantHeight int) {
		t.Helper()
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
			logier.HelpPluginID: {Defaults: map[string]any{"enabled": true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		manager := pluginmanager.NewWithOptions(&captureSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)),
			pluginmanager.Options{
				Config: registry, Render: renderer,
				Policy: sdk.Policy{Masters: map[int64][]int64{10: {20}}},
			})
		if err := manager.Register(logier.NewHelp(logier.HelpOptions{Active: &helpActive{enabled: active}})); err != nil {
			t.Fatal(err)
		}
		if err := manager.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if err := manager.Stop(ctx); err != nil {
				t.Errorf("Stop() error = %v", err)
			}
		})
		if err := manager.HandleEvent(context.Background(), helpGroupEvent(command)); err != nil {
			t.Fatal(err)
		}
		requests := renderer.snapshot()
		if len(requests) != 1 {
			t.Fatalf("%s produced %d pages, want one", command, len(requests))
		}
		request := requests[0]
		if request.Options.Width != 760 || request.Options.Height != wantHeight {
			t.Fatalf("%s viewport = %dx%d, want 760x%d", command, request.Options.Width, request.Options.Height, wantHeight)
		}
		if request.Options.DeviceScaleFactor != 2 || request.Options.WaitUntil != sdk.WaitDocumentStable ||
			request.Options.WaitSelector != "#ready" || !strings.Contains(request.HTML, `id="ready"`) {
			t.Fatalf("%s lost its render options or ready node", command)
		}
		if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") ||
			strings.Contains(request.HTML, "url(file:") || strings.Contains(request.HTML, "url(../") || strings.Contains(request.HTML, "url(/") {
			t.Fatalf("%s contains an external resource", command)
		}
		cases = append(cases, logierRenderSmokeCase{
			Name: name,
			Request: renderclient.Request{HTML: request.HTML, Options: renderclient.RenderOptions{
				Width: request.Options.Width, Height: request.Options.Height,
				DeviceScaleFactor: request.Options.DeviceScaleFactor,
				TimeoutMS:         int(request.Options.Timeout / time.Millisecond),
				WaitUntil:         request.Options.WaitUntil, WaitSelector: request.Options.WaitSelector,
				OmitBackground: request.Options.OmitBackground,
			}},
		})
	}
	capture("ext-help-games", "#游艺帮助", 797)
	capture("ext-help-tools", "#工具帮助", 641)
	capture("ext-help-main", "#音无帮助", 1027)
	payload, err := json.MarshalIndent(cases, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, append(payload, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("captured %d extension help render requests at %s", len(cases), output)
}
