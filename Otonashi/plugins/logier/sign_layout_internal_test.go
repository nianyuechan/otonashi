package logier

// sign_layout_internal_test.go pins the 700 px poster geometry. The upper
// illustration band has a 458 px floor and flexes into the leftover space, while
// the frosted panel packs its real content and grows the card only when the
// wrapped profile or quote exceeds the 520 px base budget.

import (
	"math"
	"strings"
	"testing"
)

func TestSignCardHeightKeepsPosterDefaults(t *testing.T) {
	if height := signCardHeight(signCardLayout{Name: "签到员", Quote: "愿今天的风，替你把烦恼吹远。"}); height != signCardBaseHeight {
		t.Fatalf("default card height = %d, want %d", height, signCardBaseHeight)
	}
	if panel := signPanelRequiredHeight(signCardLayout{Name: "签到员", Quote: "愿今天的风，替你把烦恼吹远。"}); panel >= float64(signPanelBaseBudget) {
		t.Fatalf("default panel height = %.2f, want a compact panel below %d", panel, signPanelBaseBudget)
	}
	longName := strings.Repeat("超长昵称", 10) // 40 runes
	if height := signCardHeight(signCardLayout{Name: longName, Quote: "愿今天的风，替你把烦恼吹远。"}); height != signCardBaseHeight {
		t.Fatalf("40-rune name height = %d, want the %d px poster baseline", height, signCardBaseHeight)
	}
}

func TestSignCardHeightFollowsContent(t *testing.T) {
	shortQuote := "愿今天的风，替你把烦恼吹远。"
	longQuote := strings.Repeat("长寄语需要自然换行，并且不能挤掉底部信息。", 8)
	veryLongQuote := strings.Repeat("长寄语需要自然换行，并且不能挤掉底部信息。", 30)
	cases := []struct {
		name   string
		layout signCardLayout
		want   int
	}{
		{"normal", signCardLayout{Name: "签到员", Quote: shortQuote}, signCardBaseHeight},
		{"wrapped name", signCardLayout{Name: strings.Repeat("超长昵称", 10), Quote: shortQuote}, signCardBaseHeight},
		{"long quote fits panel", signCardLayout{Name: "签到员", Quote: longQuote, LongQuote: true}, signCardBaseHeight},
	}
	for _, testCase := range cases {
		height := signCardHeight(testCase.layout)
		if height != testCase.want {
			t.Errorf("%s: height = %d, want %d", testCase.name, height, testCase.want)
		}
		if required := signCardRequiredHeight(testCase.layout); float64(height) < required {
			t.Errorf("%s: height %d is below the required %.2f", testCase.name, height, required)
		}
	}

	layout := signCardLayout{Name: strings.Repeat("超长昵称", 10), Quote: veryLongQuote, LongQuote: true}
	height := signCardHeight(layout)
	if height <= signCardBaseHeight {
		t.Fatalf("very long quote height = %d, want growth above %d", height, signCardBaseHeight)
	}
	if required := signCardRequiredHeight(layout); float64(height) < required {
		t.Fatalf("very long quote height %d is below the required %.2f", height, required)
	}
}

func TestSignCardHeightAlwaysCoversRequirement(t *testing.T) {
	layout := signCardLayout{Name: "签到员", Quote: ""}
	for runes := 0; runes <= 240; runes += 7 {
		layout.Name = strings.Repeat("名", runes)
		for quoteRunes := 0; quoteRunes <= 400; quoteRunes += 23 {
			layout.Quote = strings.Repeat("寄", quoteRunes)
			layout.LongQuote = quoteRunes > signCompactQuoteRunes
			height := signCardHeight(layout)
			required := signCardRequiredHeight(layout)
			want := signCardBaseHeight
			if required > float64(signCardBaseHeight) {
				want = int(math.Ceil(required)) + signCardGrowMargin
			}
			if height != want {
				t.Fatalf("name=%d quote=%d: height %d, want %d (required %.2f)",
					runes, quoteRunes, height, want, required)
			}
			if float64(height)+0.5 < math.Ceil(required) {
				t.Fatalf("name=%d quote=%d: height %d < required %.2f",
					runes, quoteRunes, height, required)
			}
		}
	}
}

func TestSignTextLinesReservesSpaceForWrapping(t *testing.T) {
	if lines := signTextLines("", 720, 16, 9.6); lines != 1 {
		t.Fatalf("empty quote lines = %d, want 1", lines)
	}
	if lines := signTextLines(strings.Repeat("签", 40), 720, 16, 9.6); lines != 1 {
		t.Fatalf("a 640 px quote must stay on one line, got %d", lines)
	}
	if lines := signTextLines(strings.Repeat("签", 41), 720, 16, 9.6); lines != 1 {
		t.Fatalf("a 656 px quote must stay on one line, got %d", lines)
	}
	if lines := signTextLines(strings.Repeat("签", 48), 720, 16, 9.6); lines != 2 {
		t.Fatalf("a 768 px quote needs two lines, got %d", lines)
	}
	if lines := signTextLines(strings.Repeat("a", 100), 720, 16, 9.6); lines != 2 {
		t.Fatalf("100 ASCII runes at 9.6 px need two lines, got %d", lines)
	}
}

// TestSignCardHeightCoversWideLatinQuote keeps the one-em ASCII pessimism. The
// note column is 560 px, so a long run of W must grow the poster rather than
// letting the last line sit behind the footer.
func TestSignCardHeightCoversWideLatinQuote(t *testing.T) {
	layout := signCardLayout{
		Name:      "签到员",
		Quote:     strings.Repeat("W", 500),
		LongQuote: true,
	}
	lines := signTextLines(layout.Quote, signNoteLineWidth, signQuoteLongRuneWidth, signQuoteLongASCIIWidth)
	if lines != 12 {
		t.Fatalf("500 W lines = %d, want 12 at one em per ASCII rune", lines)
	}
	if height := signCardHeight(layout); height <= signCardBaseHeight {
		t.Fatalf("500 W card height = %d, want growth above %d", height, signCardBaseHeight)
	}
	if required := signCardRequiredHeight(layout); float64(signCardHeight(layout)) < required {
		t.Fatalf("500 W card height %d is below the required %.2f", signCardHeight(layout), required)
	}
	// Mixed Chinese and wide Latin uses the same one-em bound for both scripts.
	mixed := "今晚的风很大，" + strings.Repeat("WWW", 60) + "，记得早点休息。"
	if got, want := signTextLines(mixed, signNoteLineWidth, signQuoteLongRuneWidth, signQuoteLongASCIIWidth), 5; got != want {
		t.Fatalf("mixed quote lines = %d, want %d", got, want)
	}
}
