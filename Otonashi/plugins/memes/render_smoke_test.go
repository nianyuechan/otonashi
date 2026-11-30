package memes

// This file exports the exact render requests produced by the list handler so
// the go-render browser smoke harness can replay them against a real Edge
// process. The JSON schema mirrors go-render/pkg/render/api without importing
// it: the two modules must stay physically isolated.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type memeSmokeOptions struct {
	Width             int     `json:"width,omitempty"`
	Height            int     `json:"height,omitempty"`
	DeviceScaleFactor float64 `json:"device_scale_factor,omitempty"`
	TimeoutMS         int     `json:"timeout_ms,omitempty"`
	WaitUntil         string  `json:"wait_until,omitempty"`
	WaitSelector      string  `json:"wait_selector,omitempty"`
	OmitBackground    bool    `json:"omit_background,omitempty"`
}

type memeSmokeCase struct {
	Name    string `json:"name"`
	Request struct {
		HTML    string           `json:"html"`
		Options memeSmokeOptions `json:"options"`
	} `json:"request"`
}

// TestCaptureMemeListRenderRequests writes the summary, keyword-filtered and
// group-filtered cards. Enable with MEMES_RENDER_SMOKE_REQUESTS=<output.json>.
func TestCaptureMemeListRenderRequests(t *testing.T) {
	output := os.Getenv("MEMES_RENDER_SMOKE_REQUESTS")
	if output == "" {
		t.Skip("set MEMES_RENDER_SMOKE_REQUESTS to export meme list render requests")
	}
	f := newMemeFixture(t)
	cases := make([]memeSmokeCase, 0, 3)
	for _, item := range []struct {
		name     string
		argument string
		contains []string
	}{
		{"memes-summary", "", []string{"土块表情", "768", "1090", "动漫游戏"}},
		{"memes-filter-keyword", "打棒球", []string{"打棒球", "play_baseball"}},
		{"memes-filter-group", "动漫游戏", []string{"动漫游戏", "bronya_holdsign"}},
	} {
		card := f.plugin.listCard(item.argument)
		html, err := renderMemeListCard(card)
		if err != nil {
			t.Fatalf("%s render: %v", item.name, err)
		}
		for _, want := range item.contains {
			if !strings.Contains(html, want) {
				t.Fatalf("%s HTML misses %q", item.name, want)
			}
		}
		if !strings.Contains(html, `id="ready"`) {
			t.Fatalf("%s lost the ready node", item.name)
		}
		for _, forbidden := range []string{"http://", "https://", "url(file:", "url(../", "url(/"} {
			if strings.Contains(html, forbidden) {
				t.Fatalf("%s contains external resource %q", item.name, forbidden)
			}
		}
		testCase := memeSmokeCase{Name: item.name}
		testCase.Request.HTML = html
		testCase.Request.Options = memeSmokeOptions{
			Width:             memeCardWidth,
			Height:            card.height,
			DeviceScaleFactor: 2,
			TimeoutMS:         int((15 * time.Second).Milliseconds()),
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			OmitBackground:    true,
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
	t.Logf("captured %d meme list render requests at %s", len(cases), output)
}
