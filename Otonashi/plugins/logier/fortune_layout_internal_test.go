package logier

import (
	"strings"
	"testing"
)

func TestFortuneCardHeightTracksWrappedNicknameLines(t *testing.T) {
	cases := []struct {
		name string
		want int
	}{
		{name: "群名片", want: 807},
		{name: strings.Repeat("超", fortuneNameRunesPerLine), want: 807},
		{name: strings.Repeat("超", fortuneNameRunesPerLine+1), want: 836},
		{name: strings.Repeat("超长昵称", 12), want: 865},
		{name: strings.Repeat("超", fortuneNameRunesPerLine*fortuneMaxNameLines+1), want: 894},
	}
	for _, tc := range cases {
		if got := fortuneCardHeight(fortuneCardData{Name: tc.name}); got != tc.want {
			t.Fatalf("fortuneCardHeight(%d runes) = %d, want %d", len([]rune(tc.name)), got, tc.want)
		}
	}
	if got := fortuneCardHeight(fortuneCardData{Name: "   "}); got != fortuneCardBaseHeight {
		t.Fatalf("blank nickname height = %d, want %d", got, fortuneCardBaseHeight)
	}
}
