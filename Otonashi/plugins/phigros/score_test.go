package phigros

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func newScoreCatalogWithInfo(t *testing.T) (staticConfig, *fakeCloudServer, *httptest.Server) {
	t.Helper()
	server, ts := newFakeCloudServer(t)
	server.sessionToken = testSessionToken
	server.setSave(datasetSaveA(t), buildTestSummaryBase64(2, 345, 2.8, "avatar.png"), "2026-12-20T12:00:00.000Z")
	cfg := newSaveTestCatalogConfig(t)
	// Add chapter/BPM metadata for the score-card assertions.
	var dir string
	if err := json.Unmarshal(cfg["local_data_dir"], &dir); err != nil {
		t.Fatal(err)
	}
	infoList := `{"t.alpha":{"bpm":"168","chapter":"第 1 章"}}`
	if err := os.WriteFile(filepath.Join(dir, "infolist.json"), []byte(infoList), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfg, server, ts
}

func TestScoreCardTemplateContract(t *testing.T) {
	raw := scoreCardHTMLRaw
	assertGlassCardTemplateContract(t, "score_card.html", raw)
	for _, required := range []string{
		"overflow: hidden;",
		"filter: blur(22px) saturate(1.12);",
		"transform: scale(1.08);",
		"rgba(14, 18, 42, .56) 0%, rgba(12, 16, 38, .62) 55%, rgba(14, 18, 42, .68) 100%",
		"aspect-ratio: 16 / 9;",
		`class="artwork-stage"`,
		`<img class="artwork-img" src="{{.CoverURI}}" alt="{{.Title}}" />`,
		"{{if .CoverURI}}",
		"{{else}}",
		`class="title-bar"`,
		`class="info-panel"`,
		"未游玩",
		"PHIGROS · SCORE",
		`class="footer" id="ready"`,
		".footer span { transform: none; }",
	} {
		if !strings.Contains(raw, required) {
			t.Fatalf("score_card.html missing %q", required)
		}
	}
	for _, banned := range []string{"<script", "<link", "http://", "https://", "ZgotmplZ", "oto-card"} {
		if strings.Contains(raw, banned) {
			t.Fatalf("score_card.html contains forbidden %q", banned)
		}
	}
}

func TestScoreCardRenderWithArtworkAndUnplayed(t *testing.T) {
	// Hi-res cover for t.alpha plus a distinct illLow fallback to prove the
	// score card keeps the hi-res ill/ priority of song_card.
	root := t.TempDir()
	hiDir := filepath.Join(root, "data", "phigros", "ill")
	lowDir := filepath.Join(root, "data", "phigros", "illLow")
	for _, dir := range []string{hiDir, lowDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	highPNG := makeTestPNG(t)
	if err := os.WriteFile(filepath.Join(hiDir, "t.alpha.png"), highPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lowDir, "t.alpha.png"), testPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	cfg, _, ts := newScoreCatalogWithInfo(t)
	renderer := newFakeRenderer(t)
	instance := NewWithOptions(Options{
		HTTPClient:    ts.Client(),
		TapTapBaseURL: ts.URL,
		Renderer:      renderer,
		Now:           func() time.Time { return fixedSaveNow },
	}).(*plugin)
	store := newMemoryKVStore()
	sender := &fakeSender{}

	// Bind first (text-only reply).
	if res, err := instance.handle(context.Background(), newSaveTestContext(sender, nil, cfg, store, "#phi绑定 "+testSessionToken)); err != nil || res != sdk.Stop {
		t.Fatalf("bind res=%v err=%v", res, err)
	}
	if renderer.callCount() != 0 || sender.imageCount() != 0 {
		t.Fatalf("bind should not render: calls=%d images=%d", renderer.callCount(), sender.imageCount())
	}

	sender.reset()
	if res, err := instance.handle(context.Background(), newSaveTestContext(sender, nil, cfg, store, "#phi单曲 Alpha Track")); err != nil || res != sdk.Stop {
		t.Fatalf("score res=%v err=%v", res, err)
	}
	if renderer.callCount() != 1 || sender.imageCount() != 1 || len(sender.texts()) != 0 {
		t.Fatalf("score render calls=%d images=%d texts=%v", renderer.callCount(), sender.imageCount(), sender.texts())
	}
	req := renderer.lastRequest()
	if req.Options.CaptureSelector != ".poster-frame" || req.Options.WaitSelector != "#ready" || !req.Options.OmitBackground || req.Options.Width != 760 || req.Options.DeviceScaleFactor != 2 {
		t.Fatalf("score render options = %+v", req.Options)
	}
	html := req.HTML
	for _, banned := range []string{"{{.PosterCSS}}", "{{.BackgroundCSS}}", "http://", "https://", "<link", "<script", "ZgotmplZ", "oto-card"} {
		if strings.Contains(html, banned) {
			t.Fatalf("score HTML contains forbidden %q", banned)
		}
	}
	wantTotal, _, _ := expectedB30(datasetAExpectedCharts())
	// t.alpha charts: EZ 5.0, HD 10.0, IN 15.0, AT 16.0; records: IN 100% FC, AT 99.0%.
	atRKS := 16.0 * ((99.0 - 55.0) / 45.0) * ((99.0 - 55.0) / 45.0)
	for _, want := range []string{
		"Alpha Track",
		"ID t.alpha",
		`class="artwork-stage"`,
		`<img class="artwork-img" src="data:image/png;base64,`,
		"第 1 章",
		"BPM 168",
		"Test Player",
		fmt.Sprintf("%.4f", wantTotal),
		"diff-badge diff-ez",
		"diff-badge diff-hd",
		"diff-badge diff-in",
		"diff-badge diff-at",
		`row-const">5.0<`,
		`row-const">10.0<`,
		`row-const">15.0<`,
		`row-const">16.0<`,
		"1000000",
		"100.00%",
		"15.0000",
		"990000",
		"99.00%",
		fmt.Sprintf("%.4f", atRKS),
		"grade-badge grade-phi",
		"grade-badge grade-v",
		"fc-tag",
		"未游玩",
		"PHIGROS · SCORE",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("score HTML missing %q", want)
		}
	}
	if strings.Count(html, "未游玩") != 2 {
		t.Fatalf("expected exactly two unplayed rows (EZ/HD), got %d", strings.Count(html, "未游玩"))
	}
	// The hi-res ill/ bytes are used, not the illLow fallback.
	if !strings.Contains(html, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(highPNG)) {
		t.Fatal("score card did not use the hi-res ill/ cover")
	}

	// English alias with a different keyword resolution.
	sender.reset()
	if res, err := instance.handle(context.Background(), newSaveTestContext(sender, nil, cfg, store, "/phi score t.alpha")); err != nil || res != sdk.Stop {
		t.Fatalf("score alias res=%v err=%v", res, err)
	}
	if renderer.callCount() != 2 || !strings.Contains(renderer.lastRequest().HTML, "Alpha Track") {
		t.Fatalf("alias score render calls=%d", renderer.callCount())
	}
}

func TestScoreCardWithoutCoverFallsBackToTitleBar(t *testing.T) {
	t.Chdir(t.TempDir()) // no local covers under this cwd
	cfg, _, ts := newScoreCatalogWithInfo(t)
	renderer := newFakeRenderer(t)
	instance := NewWithOptions(Options{
		HTTPClient:    ts.Client(),
		TapTapBaseURL: ts.URL,
		Renderer:      renderer,
		Now:           func() time.Time { return fixedSaveNow },
	}).(*plugin)
	store := newMemoryKVStore()
	if res, err := instance.handle(context.Background(), newSaveTestContext(&fakeSender{}, nil, cfg, store, "#phi绑定 "+testSessionToken)); err != nil || res != sdk.Stop {
		t.Fatalf("bind res=%v err=%v", res, err)
	}
	if res, err := instance.handle(context.Background(), newSaveTestContext(&fakeSender{}, nil, cfg, store, "#phi单曲 Alpha Track")); err != nil || res != sdk.Stop {
		t.Fatalf("score res=%v err=%v", res, err)
	}
	html := renderer.lastRequest().HTML
	if !strings.Contains(html, `class="title-bar"`) || strings.Contains(html, `class="artwork-stage"`) || strings.Contains(html, "data:image/") {
		t.Fatal("score card without cover must fall back to title-bar and not render artwork-stage")
	}
	if !strings.Contains(html, "Alpha Track") || !strings.Contains(html, "1000000") {
		t.Fatal("score card without cover missing title or score rows")
	}
}

func TestScoreCardPlainTextFallbackAndErrors(t *testing.T) {
	t.Chdir(t.TempDir())
	cfg, _, ts := newScoreCatalogWithInfo(t)

	// Renderer nil -> plain text summary.
	instance := NewWithOptions(Options{
		HTTPClient:    ts.Client(),
		TapTapBaseURL: ts.URL,
		Now:           func() time.Time { return fixedSaveNow },
	}).(*plugin)
	store := newMemoryKVStore()
	if res, err := instance.handle(context.Background(), newSaveTestContext(&fakeSender{}, nil, cfg, store, "#phi绑定 "+testSessionToken)); err != nil || res != sdk.Stop {
		t.Fatalf("bind res=%v err=%v", res, err)
	}
	wantTotal, _, _ := expectedB30(datasetAExpectedCharts())
	atRKS := 16.0 * ((99.0 - 55.0) / 45.0) * ((99.0 - 55.0) / 45.0)
	sender := &fakeSender{}
	if res, err := instance.handle(context.Background(), newSaveTestContext(sender, nil, cfg, store, "#phi单曲 Alpha Track")); err != nil || res != sdk.Stop {
		t.Fatalf("score fallback res=%v err=%v", res, err)
	}
	if sender.imageCount() != 0 || len(sender.texts()) != 1 {
		t.Fatalf("fallback images=%d texts=%v", sender.imageCount(), sender.texts())
	}
	plain := sender.texts()[0]
	for _, want := range []string{
		"Phigros 单曲成绩",
		"曲目：Alpha Track（ID：t.alpha）",
		fmt.Sprintf("玩家：Test Player · 总 RKS：%.4f", wantTotal),
		"EZ 5.0：未游玩",
		"HD 10.0：未游玩",
		"IN 15.0：1000000 · 100.00% · RKS 15.0000（φ/FC）",
		fmt.Sprintf("AT 16.0：990000 · 99.00%% · RKS %.4f（V）", atRKS),
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("fallback missing %q:\n%s", want, plain)
		}
	}

	// Render error also degrades to plain text.
	failRenderer := newFakeRenderer(t)
	failRenderer.err = errors.New("render boom")
	failInstance := NewWithOptions(Options{
		HTTPClient:    ts.Client(),
		TapTapBaseURL: ts.URL,
		Renderer:      failRenderer,
		Now:           func() time.Time { return fixedSaveNow },
	}).(*plugin)
	failSender := &fakeSender{}
	if res, err := failInstance.handle(context.Background(), newSaveTestContext(failSender, nil, cfg, store, "#phi单曲 Alpha Track")); err != nil || res != sdk.Stop {
		t.Fatalf("render-error res=%v err=%v", res, err)
	}
	if failSender.imageCount() != 0 || len(failSender.texts()) != 1 || !strings.Contains(failSender.texts()[0], "Phigros 单曲成绩") {
		t.Fatalf("render-error fallback images=%d texts=%v", failSender.imageCount(), failSender.texts())
	}

	// Unbound user gets a bind hint.
	emptyStore := newMemoryKVStore()
	unboundSender := &fakeSender{}
	if res, err := instance.handle(context.Background(), newSaveTestContext(unboundSender, nil, cfg, emptyStore, "#phi单曲 Alpha Track")); err != nil || res != sdk.Stop {
		t.Fatalf("unbound res=%v err=%v", res, err)
	}
	if !strings.Contains(unboundSender.texts()[0], "尚未绑定") {
		t.Fatalf("unbound reply = %q", unboundSender.texts()[0])
	}

	// Unknown song.
	missSender := &fakeSender{}
	if res, err := instance.handle(context.Background(), newSaveTestContext(missSender, nil, cfg, store, "#phi单曲 nonexistent-song-xyz")); err != nil || res != sdk.Stop {
		t.Fatalf("miss res=%v err=%v", res, err)
	}
	if !strings.Contains(missSender.texts()[0], "未找到匹配") {
		t.Fatalf("unknown song reply = %q", missSender.texts()[0])
	}

	// Missing store.
	noStoreSender := &fakeSender{}
	if res, err := instance.handle(context.Background(), newSaveTestContext(noStoreSender, nil, cfg, nil, "#phi单曲 Alpha Track")); err != nil || res != sdk.Stop {
		t.Fatalf("nil store res=%v err=%v", res, err)
	}
	if !strings.Contains(noStoreSender.texts()[0], "存储") {
		t.Fatalf("nil store reply = %q", noStoreSender.texts()[0])
	}
}
