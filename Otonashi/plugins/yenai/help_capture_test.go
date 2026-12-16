package yenai

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// TestCaptureYenaiHelpRender exports the exact request produced by the real
// help handler. It is opt-in so normal tests never need a browser; the
// evidence harness feeds the HTML to an isolated go-render process.
func TestCaptureYenaiHelpRender(t *testing.T) {
	dir := os.Getenv("YENAI_HELP_CAPTURE_DIR")
	if dir == "" {
		t.Skip("set YENAI_HELP_CAPTURE_DIR to export the yenai help render request")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data := newHelpCardData(textEvent("#椰奶帮助"))
	tmpl := helpTemplate()
	if tmpl == nil {
		t.Fatal("help template did not parse")
	}
	capture := func(name, hero string) {
		card := data
		card.HeroURI = hero
		html, err := tmpl.Render(card)
		if err != nil {
			t.Fatal(err)
		}
		htmlName := name + ".html"
		jsonName := name + ".json"
		if err := os.WriteFile(filepath.Join(dir, htmlName), []byte(html), 0o644); err != nil {
			t.Fatal(err)
		}
		meta := struct {
			Name     string `json:"name"`
			Width    int    `json:"width"`
			Height   int    `json:"height"`
			DPR      int    `json:"device_scale_factor"`
			Wait     string `json:"wait_until"`
			Selector string `json:"wait_selector"`
			OmitBG   bool   `json:"omit_background"`
			HTML     string `json:"html"`
		}{
			Name: "yenai-help-group", Width: 760, Height: data.Height, DPR: 2,
			Wait: sdk.WaitDocumentStable, Selector: "#ready", OmitBG: true, HTML: htmlName,
		}
		raw, err := json.MarshalIndent(meta, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, jsonName), append(raw, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+"-fallback.txt"), []byte(helpText(card)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	capture("yenai-help", "")
	hero := os.Getenv("YENAI_HELP_CAPTURE_HERO")
	if heroFile := os.Getenv("YENAI_HELP_CAPTURE_HERO_FILE"); hero == "" && heroFile != "" {
		raw, err := os.ReadFile(heroFile)
		if err != nil {
			t.Fatal(err)
		}
		hero, _ = strings.CutSuffix(string(raw), "\n")
		hero = strings.TrimSpace(hero)
	}
	if hero != "" {
		capture("yenai-help-hero", hero)
	}
	t.Logf("captured yenai help render request at %s", dir)
}
