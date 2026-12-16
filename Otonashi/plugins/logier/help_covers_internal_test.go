package logier

import (
	"bytes"
	"context"
	"encoding/base64"
	"html/template"
	"image"
	"image/color"
	"image/png"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func helpTestPNG(t *testing.T, value color.NRGBA) []byte {
	t.Helper()
	picture := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			picture.SetNRGBA(x, y, value)
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func helpTestDataURI(data []byte) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
}

func helpTestPluginWithCovers(t *testing.T, covers map[string]string, logger *slog.Logger) *helpPlugin {
	t.Helper()
	previous := helpEmbeddedPluginCovers
	helpEmbeddedPluginCovers = covers
	t.Cleanup(func() { helpEmbeddedPluginCovers = previous })
	active := realMountedPluginSet()
	for _, direct := range helpDirectEntries {
		active[direct.PluginID] = true
	}
	plugin, ok := NewHelp(HelpOptions{Active: active, Logger: logger}).(*helpPlugin)
	if !ok {
		t.Fatal("NewHelp did not return *helpPlugin")
	}
	return plugin
}

func TestHelpEmbeddedCoversLoadByPluginID(t *testing.T) {
	pngBytes := helpTestPNG(t, color.NRGBA{R: 220, G: 30, B: 40, A: 255})
	fsys := fstest.MapFS{
		"assets/covers/rconsole.png":      {Data: pngBytes},
		"assets/covers/logier.jrys.png":   {Data: pngBytes},
		"assets/covers/README.md":         {Data: []byte("not a cover")},
		"assets/covers/broken.png":        {Data: []byte("not a png")},
		"assets/covers/unsupported.gif":   {Data: pngBytes},
		"assets/covers/deer.core.PNG":     {Data: pngBytes},
		"assets/covers/unknown-file.json": {Data: []byte("{}")},
	}
	covers := loadHelpEmbeddedCovers(fsys)
	for _, id := range []string{"rconsole", "logier.jrys", "deer.core"} {
		if !strings.HasPrefix(covers[id], "data:image/png;base64,") {
			t.Fatalf("embedded cover %q = %q, want a PNG data URI", id, covers[id])
		}
	}
	if _, ok := covers["broken"]; ok {
		t.Fatal("invalid embedded PNG was accepted")
	}
	if _, ok := covers["unsupported"]; ok {
		t.Fatal("unsupported embedded GIF was accepted")
	}
	if _, ok := covers["README"]; ok {
		t.Fatal("README was indexed as a cover")
	}
}

func TestHelpCoverOverridesParseConfigMap(t *testing.T) {
	view := newStaticConfigView(map[string]any{
		"plugin_covers": map[string]any{
			"rconsole":    " data/covers/rconsole.png ",
			" memes.core": "/tmp/memes.png",
			"empty":       " ",
			"not-string":  12,
		},
	})
	overrides := helpCoverOverrides(view)
	if overrides["rconsole"] != "data/covers/rconsole.png" {
		t.Fatalf("rconsole override = %q", overrides["rconsole"])
	}
	if overrides["memes.core"] != "/tmp/memes.png" {
		t.Fatalf("memes.core override = %q", overrides["memes.core"])
	}
	if _, ok := overrides["empty"]; ok {
		t.Fatal("empty override was not dropped")
	}
	if len(overrides) != 2 {
		t.Fatalf("overrides = %v, want 2 usable entries", overrides)
	}
	if got := helpCoverOverrides(newStaticConfigView(map[string]any{"plugin_covers": "not-a-map"})); got != nil {
		t.Fatalf("malformed overrides = %v, want nil", got)
	}
}

func TestHelpCoverOverridesParseConfigList(t *testing.T) {
	view := newStaticConfigView(map[string]any{
		"plugin_covers": []any{
			" rconsole = data/covers/rconsole.png ",
			"stats=/tmp/covers/a=b.png",
			" logier.jrys = assets/jrys.webp ",
			"missing-equals",
			"=empty-id",
			"empty-path=",
			"rconsole=/tmp/second.png",
			12,
		},
	})
	overrides := helpCoverOverrides(view)
	if overrides["rconsole"] != "/tmp/second.png" {
		t.Fatalf("duplicate list entry = %q, want the later path", overrides["rconsole"])
	}
	if overrides["stats"] != "/tmp/covers/a=b.png" {
		t.Fatalf("path containing = was truncated: %q", overrides["stats"])
	}
	if overrides["logier.jrys"] != "assets/jrys.webp" {
		t.Fatalf("trimmed list entry = %q", overrides["logier.jrys"])
	}
	if len(overrides) != 3 {
		t.Fatalf("list overrides = %v, want 3 usable entries", overrides)
	}
}

func TestHelpConfigSchemaDeclaresPluginCoversList(t *testing.T) {
	plugin := helpTestPluginWithCovers(t, map[string]string{}, nil)
	schema := plugin.ConfigSchema()
	if err := schema.Validate(); err != nil {
		t.Fatalf("help schema is invalid: %v", err)
	}
	for _, field := range schema.Fields {
		if field.Key != "plugin_covers" {
			continue
		}
		if field.Kind != sdk.ConfigFieldList {
			t.Fatalf("plugin_covers kind = %q, want list", field.Kind)
		}
		if field.Title == "" || field.Description == "" {
			t.Fatal("plugin_covers must be visible with a title and description")
		}
		return
	}
	t.Fatal("help ConfigSchema does not declare plugin_covers")
}

func TestHelpCoverFallsBackToSpriteWithoutSources(t *testing.T) {
	plugin := helpTestPluginWithCovers(t, map[string]string{}, nil)
	ctx := &sdk.Context{Event: &sdk.Event{GroupID: 100, UserID: 20}}
	entries := plugin.mainEntries(context.Background(), ctx, plugin.catalog)
	direct := 0
	for _, entry := range entries {
		if !entry.Direct {
			if entry.IconURI == "" {
				t.Fatalf("scope entry %q lost its own icon", entry.Name)
			}
			continue
		}
		direct++
		if entry.IconURI != "" {
			t.Fatalf("direct entry %q unexpectedly got a cover", entry.Name)
		}
		if entry.Icon <= 0 {
			t.Fatalf("direct entry %q lost its sprite fallback", entry.Name)
		}
	}
	if direct != len(helpDirectEntries) {
		t.Fatalf("direct entries = %d, want %d", direct, len(helpDirectEntries))
	}
}

func TestHelpCoverConfigOverridesEmbedded(t *testing.T) {
	red := helpTestPNG(t, color.NRGBA{R: 220, G: 30, B: 40, A: 255})
	blue := helpTestPNG(t, color.NRGBA{R: 30, G: 80, B: 220, A: 255})
	path := filepath.Join(t.TempDir(), "rconsole.png")
	if err := os.WriteFile(path, blue, 0o600); err != nil {
		t.Fatal(err)
	}
	plugin := helpTestPluginWithCovers(t, map[string]string{
		"rconsole":   helpTestDataURI(red),
		"memes.core": helpTestDataURI(red),
	}, nil)
	overrides := map[string]string{"rconsole": path}
	if got, want := plugin.coverURI(context.Background(), "rconsole", overrides), helpTestDataURI(blue); string(got) != want {
		t.Fatalf("config cover = %q, want %q", got, want)
	}
	if got, want := plugin.coverURI(context.Background(), "memes.core", overrides), helpTestDataURI(red); string(got) != want {
		t.Fatalf("embedded cover = %q, want %q", got, want)
	}
	if got := plugin.coverURI(context.Background(), "stats", overrides); got != "" {
		t.Fatalf("missing cover = %q, want the sprite fallback", got)
	}
}

func TestHelpCoverFailedOverrideFallsBackToEmbeddedThenSprite(t *testing.T) {
	red := helpTestPNG(t, color.NRGBA{R: 220, G: 30, B: 40, A: 255})
	plugin := helpTestPluginWithCovers(t, map[string]string{"rconsole": helpTestDataURI(red)}, nil)
	if got, want := plugin.coverURI(context.Background(), "rconsole", map[string]string{
		"rconsole": "https://example.com/rconsole.png",
	}), helpTestDataURI(red); string(got) != want {
		t.Fatalf("remote override = %q, want embedded fallback %q", got, want)
	}
	if got := plugin.coverURI(context.Background(), "stats", map[string]string{
		"stats": "https://example.com/stats.png",
	}); got != "" {
		t.Fatalf("remote override without embedded cover = %q, want sprite fallback", got)
	}
}

func TestHelpCoverRejectsInvalidLocalFiles(t *testing.T) {
	dir := t.TempDir()
	textPath := filepath.Join(dir, "rconsole.png")
	if err := os.WriteFile(textPath, []byte("not an image"), 0o600); err != nil {
		t.Fatal(err)
	}
	oversizePath := filepath.Join(dir, "stats.png")
	if err := os.WriteFile(oversizePath, bytes.Repeat([]byte{0x89}, helpCoverMaxBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	plugin := helpTestPluginWithCovers(t, map[string]string{}, nil)
	for _, id := range []string{"rconsole", "stats", "memes.core"} {
		if got := plugin.coverURI(context.Background(), id, map[string]string{id: textPath}); got != "" {
			t.Fatalf("%s invalid cover = %q, want sprite fallback", id, got)
		}
	}
	if got := plugin.coverURI(context.Background(), "stats", map[string]string{"stats": oversizePath}); got != "" {
		t.Fatalf("oversize cover = %q, want sprite fallback", got)
	}
}

func TestHelpCoverLogsReasonWithoutPath(t *testing.T) {
	var buffer bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buffer, &slog.HandlerOptions{Level: slog.LevelDebug}))
	plugin := helpTestPluginWithCovers(t, map[string]string{}, logger)
	missing := filepath.Join(t.TempDir(), "secret-cover.png")
	if got := plugin.coverURI(context.Background(), "rconsole", map[string]string{"rconsole": missing}); got != "" {
		t.Fatalf("missing cover = %q, want sprite fallback", got)
	}
	logged := buffer.String()
	if !strings.Contains(logged, "rconsole") || !strings.Contains(logged, "本地封面不存在") {
		t.Fatalf("cover diagnostic = %q, want plugin id and fixed reason", logged)
	}
	if strings.Contains(logged, missing) || strings.Contains(logged, "secret-cover") {
		t.Fatalf("cover diagnostic leaked a local path: %q", logged)
	}
}

func TestHelpCoverWarnIsDeduplicated(t *testing.T) {
	var buffer bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buffer, &slog.HandlerOptions{Level: slog.LevelDebug}))
	plugin := helpTestPluginWithCovers(t, map[string]string{}, logger)
	overrides := map[string]string{"rconsole": filepath.Join(t.TempDir(), "missing.png")}
	for i := 0; i < 3; i++ {
		plugin.coverURI(context.Background(), "rconsole", overrides)
	}
	if count := strings.Count(buffer.String(), "帮助卡封面已回落"); count != 1 {
		t.Fatalf("fallback warnings = %d, want 1: %s", count, buffer.String())
	}
}

func TestHelpCoverChangeInvalidatesRenderKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rconsole.png")
	red := helpTestPNG(t, color.NRGBA{R: 220, G: 30, B: 40, A: 255})
	blue := helpTestPNG(t, color.NRGBA{R: 30, G: 80, B: 220, A: 255})
	if err := os.WriteFile(path, red, 0o600); err != nil {
		t.Fatal(err)
	}
	resolver := newHelpCoverResolver(nil)
	overrides := map[string]string{"rconsole": path}
	first := resolver.resolve(context.Background(), "rconsole", overrides)
	if !strings.HasPrefix(string(first), "data:image/png;base64,") {
		t.Fatalf("first cover = %q", first)
	}
	if err := os.WriteFile(path, blue, 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	second := resolver.resolve(context.Background(), "rconsole", overrides)
	if string(first) == string(second) {
		t.Fatal("cover bytes changed but the resolver kept the old data URI")
	}
	render := func(uri string) string {
		data := helpCardData{
			Title: "帮助", Subtitle: "测试", Notice: "说明", Footer: "页脚", Version: "0.1.0",
			Groups: []helpCardGroup{{Name: "组", Items: []helpCardItem{{
				Title: "R插件", Desc: "解析", Icon: 4, IconURI: template.URL(uri),
			}}}},
			Height: 560,
		}
		html, err := sdk.RenderHTMLTemplate("test.help.cover", helpTemplate, data)
		if err != nil {
			t.Fatal(err)
		}
		return html
	}
	firstKey := helpImageKey(render(string(first)), sdk.RenderOptions{Width: 700, Height: 560, DeviceScaleFactor: 2})
	secondKey := helpImageKey(render(string(second)), sdk.RenderOptions{Width: 700, Height: 560, DeviceScaleFactor: 2})
	if firstKey == secondKey {
		t.Fatal("helpImageKey did not change after the cover bytes changed")
	}
}

func TestHelpCardPageCoversReachCatalogueItems(t *testing.T) {
	red := helpTestPNG(t, color.NRGBA{R: 220, G: 30, B: 40, A: 255})
	blue := helpTestPNG(t, color.NRGBA{R: 30, G: 80, B: 220, A: 255})
	plugin := helpTestPluginWithCovers(t, map[string]string{
		"logier.jrys": helpTestDataURI(red),
		"deer.core":   helpTestDataURI(blue),
	}, nil)
	ctx := &sdk.Context{Event: &sdk.Event{GroupID: 100, UserID: 20}}
	pages := helpCardPages(ctx, plugin.scopedCatalog(plugin.catalog, helpScopeLogier), plugin.active)
	plugin.applyCoverURIs(context.Background(), nil, pages)
	seen := map[string]string{}
	for _, page := range pages {
		for _, group := range page.Groups {
			for _, item := range group.Items {
				seen[item.PluginID] = string(item.IconURI)
			}
		}
	}
	if seen[FortunePluginID] != helpTestDataURI(red) {
		t.Fatalf("fortune cover = %q", seen[FortunePluginID])
	}
	if strings.TrimSpace(seen["logier.sign"]) != "" {
		t.Fatal("unexpected cover for logier.sign")
	}

	green := helpTestPNG(t, color.NRGBA{R: 30, G: 180, B: 90, A: 255})
	greenPath := filepath.Join(t.TempDir(), "fortune.png")
	if err := os.WriteFile(greenPath, green, 0o600); err != nil {
		t.Fatal(err)
	}
	overridden := helpCardPages(ctx, plugin.scopedCatalog(plugin.catalog, helpScopeLogier), plugin.active)
	plugin.applyCoverURIs(context.Background(), newStaticConfigView(map[string]any{
		"plugin_covers": map[string]any{FortunePluginID: greenPath},
	}), overridden)
	found := false
	for _, page := range overridden {
		for _, group := range page.Groups {
			for _, item := range group.Items {
				if item.PluginID == FortunePluginID {
					found = true
					if string(item.IconURI) != helpTestDataURI(green) {
						t.Fatalf("configured cover = %q, want green", item.IconURI)
					}
				}
			}
		}
	}
	if !found {
		t.Fatal("fortune item missing from overridden pages")
	}
}

func TestHelpCoverPluginIDCoverage(t *testing.T) {
	ids := map[string]bool{}
	for _, group := range helpFeatures {
		for _, item := range group.Items {
			ids[item.PluginID] = true
			if item.Icon < 1 || item.Icon > 100 {
				t.Fatalf("cover plugin %q sprite icon = %d, want 1..100", item.PluginID, item.Icon)
			}
		}
	}
	for _, direct := range helpDirectEntries {
		ids[direct.PluginID] = true
		if direct.Icon < 1 || direct.Icon > 100 {
			t.Fatalf("direct plugin %q sprite icon = %d, want 1..100", direct.PluginID, direct.Icon)
		}
	}
	if len(ids) != 30 {
		t.Fatalf("cover plugin ids = %d, want 30: %v", len(ids), ids)
	}
	for _, id := range []string{"rconsole", "memes.core", "miao.profile", "stats", "webpage", "speech", "gomoku", "texttools", "reminder", "idiom", "minigames", "rhythmsign", "anime", "notecard", "bakery", "party", "p520", "deer.core"} {
		if !ids[id] {
			t.Fatalf("cover plugin id %q missing", id)
		}
	}
	for _, removed := range []string{"echo", "atlas", "recruit"} {
		if ids[removed] {
			t.Fatalf("removed plugin %q still has a help entry", removed)
		}
	}
}

func TestHelpCardPagesCarryEveryCoverPluginID(t *testing.T) {
	plugin := helpTestPluginWithCovers(t, map[string]string{}, nil)
	ctx := &sdk.Context{Event: &sdk.Event{GroupID: 100, UserID: 20}, Permissions: sdk.Permissions{IsMaster: true}}
	seen := map[string]bool{}
	for _, scope := range []helpScope{helpScopeLogier, helpScopeDeer, helpScopeNotice, helpScopeGames, helpScopeTools} {
		pages := helpCardPages(ctx, plugin.scopedCatalog(plugin.catalog, scope), plugin.active)
		for _, page := range pages {
			for _, group := range page.Groups {
				for _, item := range group.Items {
					if item.PluginID != "" {
						seen[item.PluginID] = true
					}
				}
			}
		}
	}
	for _, direct := range helpDirectEntries {
		seen[direct.PluginID] = true
	}
	if len(seen) != 30 {
		t.Fatalf("card page plugin ids = %d, want 30: %v", len(seen), seen)
	}
}

func TestHelpCardCoverTemplateUsesIconSlot(t *testing.T) {
	render := func(item helpCardItem) string {
		data := helpCardData{
			Title: "帮助", Subtitle: "测试", Notice: "说明", Footer: "页脚", Version: "0.1.0",
			Groups: []helpCardGroup{{Name: "组", Items: []helpCardItem{item}}},
			Height: 560,
		}
		html, err := sdk.RenderHTMLTemplate("test.help.cover.row", helpTemplate, data)
		if err != nil {
			t.Fatal(err)
		}
		return html
	}
	withCover := render(helpCardItem{Title: "R插件", Desc: "解析", Icon: 4, IconURI: template.URL("data:image/png;base64,AAAA")})
	if !strings.Contains(withCover, `<img class="icon-img" src="data:image/png;base64,AAAA" alt="">`) {
		t.Fatalf("cover row missing image slot: %s", withCover)
	}
	withoutCover := render(helpCardItem{Title: "R插件", Desc: "解析", Icon: 4})
	if strings.Contains(withoutCover, `<img class="icon-img"`) {
		t.Fatalf("fallback row unexpectedly rendered an image: %s", withoutCover)
	}
	if !strings.Contains(withoutCover, `class="icon"`) {
		t.Fatalf("fallback row lost the sprite slot: %s", withoutCover)
	}
}
