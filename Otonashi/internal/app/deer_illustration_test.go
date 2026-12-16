package app

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
)

func TestDeerIllustrationAndOriginThroughDefaultAssembly(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	fixtures := newDefaultAssemblyFixtures(t)
	renderPNG := assemblyRenderPNG(t)
	harness := newAssemblyHarness(t, ctx, defaultAssemblyToken, renderPNG)
	configPath := writeDefaultAssemblyConfig(t, harness, filepath.Join(sqliteTempDir(t), "deer-illustration.sqlite"), fixtures)
	illustration := fixtures.d["猫图"]
	illustrationDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(illustrationDir, "background.png"), illustration, 0o600); err != nil {
		t.Fatal(err)
	}
	document, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	extra := fmt.Sprintf("\n    logier.illustration:\n      defaults:\n        illustration_dir: %q\n        sources: []\n        illustration_urls: []\n        remote_illustration_enabled: false\n", filepath.ToSlash(illustrationDir))
	if err := os.WriteFile(configPath, append(document, extra...), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	withOfflineMemesEnabled(t, &cfg)
	application, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Close() })
	harness.start(t, application)

	// The first send returns -1, matching SnowLuma's signed message identifiers.
	harness.messageID.Store(-7002)
	want := []expectedSend{expectedGroupImage(600, 20, renderPNG)}
	harness.step(t, application, assemblyGroupEvent(10, 600, 20, "戒鹿"), want)
	bodies := harness.renderBodies()
	if len(bodies) != 1 {
		t.Fatalf("deer render requests = %d, want 1", len(bodies))
	}
	backgroundURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(illustration)
	if !strings.Contains(bodies[0], backgroundURI) {
		t.Fatal("default assembly did not inject the shared illustration into deer")
	}

	quoted := assemblyGroupEvent(10, 600, 20, "#查看原图")
	quoted["message_id"] = -100
	quoted["message"] = []map[string]any{
		{"type": "reply", "data": map[string]any{"id": "-1"}},
		{"type": "text", "data": map[string]any{"text": " #查看原图"}},
	}
	want = append(want, expectedGroupImage(600, 20, illustration))
	harness.step(t, application, quoted, want)
	harness.stop(t, cancel)
	if err := application.Close(); err != nil {
		t.Fatalf("application.Close() error = %v", err)
	}
}
