package logier

// sign_layout_internal_test.go pins the 700 px journal card geometry. The
// hero is clamped so a tall picture cannot push the quote behind the footer;
// the cases assert both the compact baselines and the "must fit" invariant that
// the real browser geometry test then confirms on the wire.

import (
	"math"
	"strings"
	"testing"
)

func TestSignCardHeightKeepsJournalDefaults(t *testing.T) {
	if height := signCardHeight(signCardLayout{Name: "签到员", Quote: "愿今天的风，替你把烦恼吹远。", IllustrationHeight: signIllustrationMinHeight}); height != 834 {
		t.Fatalf("default card height = %d, want 834", height)
	}
	longName := strings.Repeat("超长昵称", 10) // 40 runes
	if height := signCardHeight(signCardLayout{Name: longName, Quote: "愿今天的风，替你把烦恼吹远。", IllustrationHeight: signIllustrationMinHeight}); height != 848 {
		t.Fatalf("40-rune name height = %d, want 848", height)
	}
}

func TestSignCardHeightFollowsContent(t *testing.T) {
	longQuote := strings.Repeat("长寄语需要自然换行，并且不能挤掉底部信息。", 8)
	cases := []struct {
		name   string
		layout signCardLayout
		want   int
	}{
		{"tall illustration", signCardLayout{Name: "签到员", Quote: "愿今天的风，替你把烦恼吹远。", IllustrationHeight: 620}, 834},
		{"clamped hero", signCardLayout{Name: "签到员", Quote: "愿今天的风，替你把烦恼吹远。", IllustrationHeight: 500}, 834},
		{"long quote", signCardLayout{Name: "签到员", Quote: longQuote, LongQuote: true, IllustrationHeight: 428}, 890},
		{
			"clamped hero with long quote and wrapped name",
			signCardLayout{Name: strings.Repeat("超长昵称", 10), Quote: longQuote, LongQuote: true, IllustrationHeight: 620},
			916,
		},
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
}

func TestSignCardHeightAlwaysCoversRequirement(t *testing.T) {
	layout := signCardLayout{Name: "签到员", Quote: "", IllustrationHeight: signIllustrationMinHeight}
	for runes := 0; runes <= 240; runes += 7 {
		layout.Name = strings.Repeat("名", runes)
		for quoteRunes := 0; quoteRunes <= 400; quoteRunes += 23 {
			layout.Quote = strings.Repeat("寄", quoteRunes)
			layout.LongQuote = quoteRunes > signCompactQuoteRunes
			for _, picture := range []int{signIllustrationMinHeight, 520, signIllustrationMaxHeight} {
				layout.IllustrationHeight = picture
				height := signCardHeight(layout)
				if required := signCardRequiredHeight(layout); float64(height)+0.5 < math.Ceil(required) {
					t.Fatalf("name=%d quote=%d picture=%d: height %d < required %.2f",
						runes, quoteRunes, picture, height, required)
				}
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

// TestSignCardHeightCoversWideLatinQuote keeps the one-em ASCII pessimism. At
// 700 px the note column is 580 px, so 300 W needs seven 20.15 px lines; the
// card grows past the 834 px baseline instead of letting the last line sit
// behind the footer.
func TestSignCardHeightCoversWideLatinQuote(t *testing.T) {
	layout := signCardLayout{
		Name:               "签到员",
		Quote:              strings.Repeat("W", 300),
		LongQuote:          true,
		IllustrationHeight: signIllustrationMinHeight,
	}
	lines := signTextLines(layout.Quote, signQuoteLineWidth, signQuoteLongRuneWidth, signQuoteLongASCIIWidth)
	if lines != 7 {
		t.Fatalf("300 W lines = %d, want 7 at one em per ASCII rune", lines)
	}
	if height := signCardHeight(layout); height != 899 {
		t.Fatalf("300 W card height = %d, want 899", height)
	}
	if required := signCardRequiredHeight(layout); float64(signCardHeight(layout)) < required {
		t.Fatalf("300 W card height %d is below the required %.2f", signCardHeight(layout), required)
	}
	// Mixed Chinese and wide Latin uses the same one-em bound for both scripts.
	mixed := "今晚的风很大，" + strings.Repeat("WWW", 60) + "，记得早点休息。"
	if got, want := signTextLines(mixed, signQuoteLineWidth, signQuoteLongRuneWidth, signQuoteLongASCIIWidth), 5; got != want {
		t.Fatalf("mixed quote lines = %d, want %d", got, want)
	}
}
