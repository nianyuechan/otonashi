package app

// This slice reproduces the production report "#土块表情列表 没有回复" through
// the real default assembly (config.Load + New + fake OneBot), rather than only
// calling the handler directly. It proves the management rules survive the full
// accept/rule chain of every built-in plugin.

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestMemesCommandsThroughDefaultAssembly(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	fixtures := newDefaultAssemblyFixtures(t)
	harness := newAssemblyHarness(t, ctx, defaultAssemblyToken, assemblyRenderPNG(t))
	configPath := writeDefaultAssemblyConfig(t, harness, filepath.Join(sqliteTempDir(t), "memes-assembly.sqlite"), fixtures)
	illustration := fixtures.d["猫图"]
	illustrationDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(illustrationDir, "background.png"), illustration, 0o600); err != nil {
		t.Fatalf("write illustration fixture: %v", err)
	}
	configDocument, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read assembly config: %v", err)
	}
	extraConfig := fmt.Sprintf("\n    logier.illustration:\n      defaults:\n        illustration_dir: %q\n        sources: []\n        illustration_urls: []\n        remote_illustration_enabled: false\n", filepath.ToSlash(illustrationDir))
	if err := os.WriteFile(configPath, append(configDocument, extraConfig...), 0o600); err != nil {
		t.Fatalf("write illustrated assembly config: %v", err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("config.Load() error = %v", err)
	}
	// The list assertions count the bundled corpus, so the generator stays
	// enabled and only its base_url is redirected off the public host.
	withOfflineMemesEnabled(t, &cfg)
	application, err := New(cfg)
	if err != nil {
		t.Fatalf("New(config) error = %v", err)
	}
	t.Cleanup(func() { _ = application.Close() })
	harness.start(t, application)

	var want []expectedSend

	// The bare list command answers with an offline-rendered image card; the
	// render request itself must carry the full local corpus summary.
	want = append(want, expectedGroupBareImage(600, assemblyRenderPNG(t)))
	harness.step(t, application, assemblyGroupEvent(10, 600, 20, "#土块表情列表"), want)

	// The filtered form also renders, with the matching keywords in its HTML.
	want = append(want, expectedGroupBareImage(600, assemblyRenderPNG(t)))
	harness.step(t, application, assemblyGroupEvent(10, 600, 20, "#土块表情列表 打棒球"), want)

	renders := harness.renderBodies()
	if len(renders) != 2 {
		t.Fatalf("meme list render requests = %d, want 2", len(renders))
	}
	backgroundURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(illustration)
	for index, html := range renders {
		if !strings.Contains(html, backgroundURI) {
			t.Fatalf("render %d lost the full-card illustration background", index)
		}
	}
	for _, want := range []string{".backdrop{", "background-size:cover", "backdrop-filter:blur(2px) saturate(1.12)"} {
		if !strings.Contains(renders[0], want) {
			t.Fatalf("summary card misses full-card background layer %q", want)
		}
	}
	for _, want := range []string{"土块表情", "768", "1090", "动漫游戏", `id="ready"`} {
		if !strings.Contains(renders[0], want) {
			t.Fatalf("summary render HTML misses %q", want)
		}
	}
	if !strings.Contains(renders[1], "打棒球") {
		t.Fatal("filtered render HTML lost the 打棒球 keyword")
	}

	quoteOrigin := func(targetID int64) map[string]any {
		event := assemblyGroupEvent(10, 600, 20, "#查看原图")
		event["message_id"] = 9000 + targetID
		event["message"] = []map[string]any{
			{"type": "reply", "data": map[string]any{"id": fmt.Sprintf("%d", targetID)}},
			{"type": "text", "data": map[string]any{"text": " #查看原图"}},
		}
		return event
	}

	// The meme list card must retain and return its exact background original.
	want = append(want, expectedGroupImage(600, 20, illustration))
	harness.step(t, application, quoteOrigin(7001), want)

	// The toggle persists and answers with the legacy text.
	want = append(want, expectedGroupBareText(600, "表情功能已关闭"))
	harness.step(t, application, assemblyGroupEvent(10, 600, 20, "#土块表情关闭"), want)
	want = append(want, expectedGroupBareText(600, "表情功能已开启"))
	harness.step(t, application, assemblyGroupEvent(10, 600, 20, "#土块表情开启"), want)

	// The help card shares the same illustration provider and must expose its
	// original through the identical quoted command instead of a missing reply.
	want = append(want, expectedGroupImage(600, 20, assemblyRenderPNG(t)))
	harness.step(t, application, assemblyGroupEvent(10, 600, 20, "#帮助"), want)
	want = append(want, expectedGroupImage(600, 20, illustration))
	harness.step(t, application, quoteOrigin(7006), want)
}

func TestMemesTransparentRenderOptionBridge(t *testing.T) {
	var request sdk.RenderRequest
	source := reflect.ValueOf(&request.Options).Elem().FieldByName("OmitBackground")
	if !source.IsValid() {
		t.Fatal("sdk.RenderOptions does not expose OmitBackground")
	}
	source.SetBool(true)
	converted := toRenderRequest(request)
	target := reflect.ValueOf(converted.Options).FieldByName("OmitBackground")
	if !target.IsValid() || !target.Bool() {
		t.Fatal("render bridge dropped OmitBackground")
	}
}
