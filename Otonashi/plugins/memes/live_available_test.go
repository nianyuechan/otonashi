package memes

// Live verification of the availability filter against the real generator:
// unsupported keywords stop matching and the list card shows the real counts.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

// TestLiveAvailableIndexAndCard proves 撅 no longer matches and the list card
// reports the generator's actual available template count.
func TestLiveAvailableIndexAndCard(t *testing.T) {
	base := os.Getenv("MEMES_LIVE_BASE_URL")
	if base == "" {
		t.Skip("set MEMES_LIVE_BASE_URL to verify availability filtering")
	}
	p := New(Options{BaseURL: base}).(*plugin)
	if err := p.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if entry, _ := p.currentIndex().Match("撅"); entry != nil {
		t.Fatal("do should be filtered out of matching")
	}
	if entry, _ := p.currentIndex().Match("摸摸"); entry == nil {
		t.Fatal("petpet should remain available")
	}
	card := p.listCard("")
	available, err := p.client.availableKeys(context.Background())
	if err != nil {
		t.Fatalf("availableKeys: %v", err)
	}
	if card.TotalEntries != len(available) {
		t.Fatalf("TotalEntries = %d, want the generator's %d available templates", card.TotalEntries, len(available))
	}
	t.Logf("available index: %d templates / %d keywords / %d business groups", card.TotalEntries, card.TotalKeywords, card.GroupCount)
	for _, group := range p.currentIndex().Groups() {
		t.Logf("group %s: %d templates", group.Name, len(group.Entries))
	}

	output := os.Getenv("MEMES_LIVE_CAPTURE_REQUESTS")
	if output == "" {
		return
	}
	var backgroundURI string
	if backgroundPath := os.Getenv("MEMES_LIVE_BACKGROUND_FILE"); backgroundPath != "" {
		raw, err := os.ReadFile(backgroundPath)
		if err != nil {
			t.Fatalf("read background fixture: %v", err)
		}
		backgroundURI, err = pluginkit.ImageDataURI(raw, memeCardWidth)
		if err != nil {
			t.Fatalf("encode background fixture: %v", err)
		}
	}
	cases := make([]memeSmokeCase, 0, 3)
	for _, item := range []struct {
		name     string
		argument string
	}{
		{"memes-summary", ""},
		{"memes-filter-keyword", "打棒球"},
		{"memes-filter-group", "动漫游戏"},
	} {
		data := p.listCard(item.argument)
		data.BackgroundURI = backgroundURI
		html, err := renderMemeListCard(data)
		if err != nil {
			t.Fatalf("%s render: %v", item.name, err)
		}
		testCase := memeSmokeCase{Name: item.name}
		testCase.Request.HTML = html
		testCase.Request.Options = memeSmokeOptions{
			Width: memeCardWidth, Height: data.height, DeviceScaleFactor: 2,
			TimeoutMS: 15000, WaitUntil: "document_stable", WaitSelector: "#ready", OmitBackground: true,
		}
		cases = append(cases, testCase)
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
	t.Logf("captured available list cards at %s", output)
}
