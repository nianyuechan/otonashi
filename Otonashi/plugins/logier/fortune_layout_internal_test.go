package logier

import (
	"math"
	"strings"
	"testing"
)

func TestFortuneCardHeightKeepsPosterBaseline(t *testing.T) {
	data := fortuneCardData{
		Name:   "群名片",
		Status: "今日运势已测算",
		Good:   "开卷、远行、把拖延已久的事收尾",
		Bad:    "替人担保、深夜翻旧账",
		Verse:  "云开月出，所行皆坦途；今日宜把心事说给信得过的人听。",
	}
	if got := fortuneCardHeight(data); got != fortuneCardBaseHeight {
		t.Fatalf("normal fortune height = %d, want %d", got, fortuneCardBaseHeight)
	}
	if got := fortuneCardHeight(fortuneCardData{Name: "   "}); got != fortuneCardBaseHeight {
		t.Fatalf("blank nickname height = %d, want %d", got, fortuneCardBaseHeight)
	}
}

func TestFortuneCardHeightGrowsForWrappedPanelContent(t *testing.T) {
	longName := strings.Repeat("超", fortuneMaxNameLines*fortuneNameRunesPerLine)
	nameHeight := fortuneCardHeight(fortuneCardData{Name: longName})
	if nameHeight <= fortuneCardBaseHeight {
		t.Fatalf("max wrapped name height = %d, want growth above %d", nameHeight, fortuneCardBaseHeight)
	}
	if required := fortunePanelRequiredHeight(fortuneCardData{Name: longName}); float64(nameHeight) < float64(fortuneCardOuterInset+fortunePosterTopHeight+fortuneCardBottomMargin)+required {
		t.Fatalf("name height %d is below required %.2f", nameHeight, required)
	}

	longVerse := strings.Repeat("长签文需要自然换行，并且不能把页脚挤出海报。", 8)
	verseData := fortuneCardData{Name: "群名片", Verse: longVerse}
	verseHeight := fortuneCardHeight(verseData)
	if verseHeight <= fortuneCardBaseHeight {
		t.Fatalf("long verse height = %d, want growth above %d", verseHeight, fortuneCardBaseHeight)
	}
	if required := fortunePanelRequiredHeight(verseData); float64(verseHeight) < float64(fortuneCardOuterInset+fortunePosterTopHeight+fortuneCardBottomMargin)+required {
		t.Fatalf("verse height %d is below required %.2f", verseHeight, required)
	}
}

func TestFortuneCardHeightAlwaysCoversRequirement(t *testing.T) {
	for runes := 0; runes <= 180; runes += 9 {
		for verseRunes := 0; verseRunes <= 400; verseRunes += 37 {
			for goodRunes := 0; goodRunes <= 80; goodRunes += 17 {
				data := fortuneCardData{
					Name:  strings.Repeat("名", runes),
					Good:  strings.Repeat("宜", goodRunes),
					Bad:   strings.Repeat("忌", goodRunes),
					Verse: strings.Repeat("签", verseRunes),
				}
				height := fortuneCardHeight(data)
				required := float64(fortuneCardOuterInset+fortunePosterTopHeight+fortuneCardBottomMargin) + fortunePanelRequiredHeight(data)
				if fortunePanelRequiredHeight(data) < fortunePanelMinHeight {
					required = fortuneCardBaseHeight
				}
				if float64(height)+0.5 < math.Ceil(required) {
					t.Fatalf("name=%d verse=%d good=%d: height %d < required %.2f", runes, verseRunes, goodRunes, height, required)
				}
			}
		}
	}
}
