package speech

// card_hero_test.go is the regression for the value-copy bug: every card flow
// must hand the template the same cardBase the illustration was written into.
// Each case triggers a real handler with a provider attached and no preset
// BackgroundURI, so only the renderCard path can put the picture on the page.

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func heroProvider() func(context.Context, BackgroundImageRequest) BackgroundImage {
	return func(context.Context, BackgroundImageRequest) BackgroundImage {
		return BackgroundImage{URI: testPNGDataURI(), Original: []byte("origin-payload"), OriginalMIME: "image/png"}
	}
}

// TestEveryCardFlowInjectsTheIllustration walks all five render paths.
func TestEveryCardFlowInjectsTheIllustration(t *testing.T) {
	store := newMemStore()
	sender := &fakeSender{}
	renderer := &fakeRenderer{data: mustPNG(t)}
	plugin := pluginAt(t, testNow, Options{BackgroundImageWithOrigin: heroProvider()})
	week := isoWeekKey(testNow)
	day := testNow.Format("2006-01-02")
	seedGroupRaw(t, store, 10001, 20002, []UserStats{
		{UserID: 30003, Nickname: "甲", Total: 40, TotalWords: 400, ActiveDays: 4,
			Weekly: map[string]CountWords{week: {Count: 12, Words: 120}},
			Daily:  map[string]CountWords{day: {Count: 3, Words: 30}}},
	})
	// The personal report reads another indexed group too.
	store.seed(t, userKey(10001, 20003, 30003), UserStats{UserID: 30003, Nickname: "甲", Total: 7, TotalWords: 70})
	store.seed(t, accountKey(10001), accountIndex{Groups: []int64{20002, 20003}, EarliestUnix: testNow.Unix()})

	cases := []struct {
		name    string
		command string
		handle  func(context.Context, *sdk.Context) (sdk.Result, error)
	}{
		{"board", "#水群排行", plugin.handleRank},
		{"report", "#水群查询", plugin.handleQuery},
		{"group", "#水群群统计", plugin.handleGroupStats},
		{"global", "#水群全局统计", plugin.handleGlobalStats},
		{"achievements", "#水群成就", plugin.handleAchievements},
		{"help", "#水群帮助", plugin.handleHelp},
	}
	for _, testCase := range cases {
		ctx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent(testCase.command)}))
		ctx.Render = renderer
		before := len(sender.messages())
		if _, err := testCase.handle(context.Background(), ctx); err != nil {
			t.Fatalf("%s: %v", testCase.name, err)
		}
		request, ok := renderer.lastRequest()
		if !ok {
			t.Fatalf("%s: no render request", testCase.name)
		}
		if testCase.name == "help" {
			// The help poster paints .backdrop instead of a .card root.
			if !strings.Contains(request.HTML, `class="backdrop"`) {
				t.Fatalf("help: poster has no backdrop layer")
			}
			if request.Options.Width != 760 || request.Options.CaptureSelector != "" {
				t.Fatalf("help: viewport = %dx%d selector=%q, want 760 wide and no capture selector",
					request.Options.Width, request.Options.Height, request.Options.CaptureSelector)
			}
		} else if !strings.Contains(request.HTML, `class="card has-hero" id="card"`) {
			t.Fatalf("%s: card element has no has-hero class", testCase.name)
		}
		if !strings.Contains(request.HTML, "data:image/png;base64,") {
			t.Fatalf("%s: illustration rule was not injected", testCase.name)
		}
		// The shared #查看原图 receipt must still be written for the card.
		sent := sender.messages()
		if len(sent) != before+1 {
			t.Fatalf("%s: sent %d messages, want 1", testCase.name, len(sent)-before)
		}
		if _, ok := firstImage(sent[len(sent)-1].Message); !ok {
			t.Fatalf("%s: reply carries no image", testCase.name)
		}
	}

	// Every message got its own origin receipt, so #查看原图 keeps working.
	keys := map[string]bool{}
	for _, key := range store.keys() {
		keys[key] = true
	}
	for id := int64(1); id <= int64(len(sender.messages())); id++ {
		originKey := fmt.Sprintf("origin:msg:%d:%d", 10001, id)
		if !keys[originKey] {
			t.Fatalf("missing origin receipt %q (have %v)", originKey, store.keys())
		}
	}
}

// TestRenderCardWritesThroughThePointer guards the signature itself: a card
// whose base is only reachable through the interface must come back with the
// illustration already stored on the same struct the template reads.
func TestRenderCardWritesThroughThePointer(t *testing.T) {
	plugin := pluginAt(t, testNow, Options{BackgroundImageWithOrigin: heroProvider()})
	store := newMemStore()
	ctx := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("#水群成就")}))
	renderer := &fakeRenderer{data: mustPNG(t)}
	ctx.Render = renderer

	base := newCardBase(plugin.cardStyle(), "Speech", "标题", "徽章", "摘要", "页脚", boardCardHeight(1))
	data := &boardCardData{cardBase: base, Rows: []boardRow{{Rank: 1, Name: "甲", Initial: "甲", Count: "1 条", Words: "1 字"}}}
	if _, err := plugin.renderCard(context.Background(), ctx, defaultConfig(), "speech.board", plugin.cards.board, data, "兜底"); err != nil {
		t.Fatalf("renderCard: %v", err)
	}
	if !data.HasHero() {
		t.Fatal("renderCard did not write the illustration into the model it rendered")
	}
	request, ok := renderer.lastRequest()
	if !ok {
		t.Fatal("no render request")
	}
	if !strings.Contains(request.HTML, "hero-bg") || !strings.Contains(request.HTML, "data:image/png;base64,") {
		t.Fatal("the rendered HTML does not carry the illustration")
	}
}
