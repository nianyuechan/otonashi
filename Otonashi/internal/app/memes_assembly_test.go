package app

// This slice reproduces the production report "#土块表情列表 没有回复" through
// the real default assembly (config.Load + New + fake OneBot), rather than only
// calling the handler directly. It proves the management rules survive the full
// accept/rule chain of every built-in plugin.

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
)

func TestMemesCommandsThroughDefaultAssembly(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	fixtures := newDefaultAssemblyFixtures(t)
	harness := newAssemblyHarness(t, ctx, defaultAssemblyToken, assemblyRenderPNG(t))
	configPath := writeDefaultAssemblyConfig(t, harness, filepath.Join(t.TempDir(), "memes-assembly.sqlite"), fixtures)
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("config.Load() error = %v", err)
	}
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
	for _, want := range []string{"土块表情", "768", "1090", "米哈游", `id="ready"`} {
		if !strings.Contains(renders[0], want) {
			t.Fatalf("summary render HTML misses %q", want)
		}
	}
	if !strings.Contains(renders[1], "打棒球") {
		t.Fatal("filtered render HTML lost the 打棒球 keyword")
	}

	// The toggle persists and answers with the legacy text.
	want = append(want, expectedGroupBareText(600, "表情功能已关闭"))
	harness.step(t, application, assemblyGroupEvent(10, 600, 20, "#土块表情关闭"), want)
	want = append(want, expectedGroupBareText(600, "表情功能已开启"))
	harness.step(t, application, assemblyGroupEvent(10, 600, 20, "#土块表情开启"), want)
}
