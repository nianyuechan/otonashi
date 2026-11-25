package logier

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func tarotTestFile(t *testing.T) tarotFile {
	t.Helper()
	var file tarotFile
	if err := json.Unmarshal(tarotData, &file); err != nil {
		t.Fatalf("decode embedded tarot data: %v", err)
	}
	return file
}

func tarotTestRecord(t *testing.T, file tarotFile, id int) tarotRecord {
	t.Helper()
	record, ok := file.Cards[strconv.Itoa(id)]
	if !ok {
		t.Fatalf("embedded tarot data has no card %d", id)
	}
	return record
}

// TestTarotDeckLoadsAllCards proves the embedded table is the complete, sorted
// 78-card deck with the expected major/minor split, not merely a row count.
func TestTarotDeckLoadsAllCards(t *testing.T) {
	if len(tarotDeck) != tarotCardCount {
		t.Fatalf("deck length = %d, want %d", len(tarotDeck), tarotCardCount)
	}
	for id, card := range tarotDeck {
		if card.ID != id {
			t.Fatalf("deck slot %d holds card %d", id, card.ID)
		}
		if strings.TrimSpace(card.NameCN) == "" || strings.TrimSpace(card.NameEN) == "" {
			t.Fatalf("card %d lost a name: %+v", id, card)
		}
		if strings.TrimSpace(card.Pic) == "" {
			t.Fatalf("card %d lost its upstream image reference", id)
		}
		if strings.TrimSpace(card.UpMeaning) == "" || strings.TrimSpace(card.DownMeaning) == "" ||
			strings.TrimSpace(card.UpDescription) == "" || strings.TrimSpace(card.DownDescription) == "" {
			t.Fatalf("card %d lost an orientation field", id)
		}
		if id < tarotMajorArcanaCount {
			if card.Suit != "MajorArcana" {
				t.Fatalf("card %d suit = %q, want MajorArcana", id, card.Suit)
			}
		} else if !tarotAllowedSuits[card.Suit] {
			t.Fatalf("card %d suit = %q, want a minor suit", id, card.Suit)
		}
	}
	if tarotDeck[0].NameCN != "愚者" || tarotDeck[21].NameCN != "世界" {
		t.Fatalf("major arcana endpoints = %q/%q, want 愚者/世界", tarotDeck[0].NameCN, tarotDeck[21].NameCN)
	}
}

// TestTarotDeckRejectsIncompleteData feeds corrupted copies through the same
// loader used by the embedded deck.
func TestTarotDeckRejectsIncompleteData(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*tarotFile)
	}{
		{"missing card", func(f *tarotFile) { delete(f.Cards, "77") }},
		{"empty chinese name", func(f *tarotFile) {
			record := f.Cards["0"]
			record.NameCN = " "
			f.Cards["0"] = record
		}},
		{"empty english name", func(f *tarotFile) {
			record := f.Cards["0"]
			record.NameEN = ""
			f.Cards["0"] = record
		}},
		{"empty upright meaning", func(f *tarotFile) {
			record := f.Cards["0"]
			record.Meaning.Up = ""
			f.Cards["0"] = record
		}},
		{"empty reversed meaning", func(f *tarotFile) {
			record := f.Cards["0"]
			record.Meaning.Down = ""
			f.Cards["0"] = record
		}},
		{"empty upright description", func(f *tarotFile) {
			record := f.Cards["0"]
			record.Info.Description = ""
			f.Cards["0"] = record
		}},
		{"empty reversed description", func(f *tarotFile) {
			record := f.Cards["0"]
			record.Info.ReverseDescription = ""
			f.Cards["0"] = record
		}},
		{"major card with minor suit", func(f *tarotFile) {
			record := f.Cards["0"]
			record.Type = "Cups"
			f.Cards["0"] = record
		}},
		{"minor card with major suit", func(f *tarotFile) {
			record := f.Cards["22"]
			record.Type = "MajorArcana"
			f.Cards["22"] = record
		}},
		{"unknown suit", func(f *tarotFile) {
			record := f.Cards["22"]
			record.Type = "Coins"
			f.Cards["22"] = record
		}},
		{"wrong data version", func(f *tarotFile) { f.Version = 2.0 }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			file := tarotTestFile(t)
			test.mutate(&file)
			raw, err := json.Marshal(file)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := loadTarotDeck(raw); err == nil {
				t.Fatalf("loadTarotDeck accepted corrupted data")
			}
		})
	}

	if _, err := loadTarotDeck([]byte(`{`)); err == nil {
		t.Fatalf("loadTarotDeck accepted malformed JSON")
	}
	file := tarotTestFile(t)
	raw, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loadTarotDeck(raw); err != nil {
		t.Fatalf("a valid re-marshalled copy was rejected: %v", err)
	}
}

// TestTarotBoundedIndexNeverUsesAbs covers negative, minimum-int and
// maximum-int injected random values. abs(math.MinInt) would overflow to
// itself, so this test fails if the implementation ever calls abs.
// minIntMod computes the expected positive remainder independently of
// tarotBoundedIndex. The exact value depends on int width, so a 32-bit build
// gets its own correct expectation instead of a hard-coded 64-bit one.
func minIntMod(n, value int) int {
	remainder := int(int64(value) % int64(n))
	if remainder < 0 {
		remainder += n
	}
	return remainder
}

func TestTarotBoundedIndexNeverUsesAbs(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	minInt := -maxInt - 1
	cases := []struct {
		n, value, want int
	}{
		{78, 0, 0},
		{78, 77, 77},
		{78, 78, 0},
		{78, 12345, 12345 % 78},
		{78, -1, 77},
		{78, -78, 0},
		{78, minInt, minIntMod(78, minInt)},
		{2, minInt, 0},
		{2, -1, 1},
		{0, 5, 0},
		{-3, 5, 0},
		{1, maxInt, 0},
	}
	for _, test := range cases {
		if got := tarotBoundedIndex(test.n, test.value); got != test.want {
			t.Fatalf("tarotBoundedIndex(%d, %d) = %d, want %d", test.n, test.value, got, test.want)
		}
	}
	if got := tarotBoundedIndex(maxInt, maxInt); got != 0 {
		t.Fatalf("dedicated max-int check = %d", got)
	}
}

func TestTarotDrawOneUsesIndependentRandomSteps(t *testing.T) {
	p := &tarotPlugin{deck: tarotDeck, random: func(n int) int { return 0 }}
	draw, ok := p.drawOne(tarotCardCount)
	if !ok || draw.Card.ID != 0 || !draw.Up {
		t.Fatalf("drawOne(0,0) = card %d up=%v ok=%v", draw.Card.ID, draw.Up, ok)
	}

	p.random = func(n int) int { return 1 }
	draw, ok = p.drawOne(tarotCardCount)
	if !ok || draw.Card.ID != 1 || draw.Up {
		t.Fatalf("drawOne(1,1) = card %d up=%v ok=%v", draw.Card.ID, draw.Up, ok)
	}

	minInt := -int(^uint(0)>>1) - 1
	wantMin := minIntMod(tarotCardCount, minInt)
	p.random = func(n int) int { return minInt }
	draw, ok = p.drawOne(tarotCardCount)
	if !ok || draw.Card.ID != wantMin || !draw.Up {
		t.Fatalf("drawOne(minInt,minInt) = card %d up=%v ok=%v, want card %d", draw.Card.ID, draw.Up, ok, wantMin)
	}

	calls := 0
	p.random = func(n int) int {
		calls++
		if calls == 1 {
			return 0
		}
		return 1
	}
	draw, ok = p.drawOne(tarotCardCount)
	if !ok || draw.Card.ID != 0 || draw.Up || calls != 2 {
		t.Fatalf("independent orientation draw = card %d up=%v calls=%d", draw.Card.ID, draw.Up, calls)
	}

	// The rainbow limit must confine the draw to the 22 major arcana even
	// when the injected value is larger than that limit.
	p.random = func(n int) int { return tarotMajorArcanaCount }
	draw, ok = p.drawOne(tarotMajorArcanaCount)
	if !ok || draw.Card.ID != 0 {
		t.Fatalf("rainbow limit draw = card %d ok=%v", draw.Card.ID, ok)
	}

	p.deck = nil
	if _, ok := p.drawOne(tarotCardCount); ok {
		t.Fatalf("empty deck produced a draw")
	}
}

// TestTarotThreeDrawIsDistinctAndIndependent proves the three-card draw uses
// partial Fisher-Yates without replacement: three different ids, three
// orientation rolls after the selection, and a fixed six-call budget even when
// every injected selection value is zero (so a duplicate can never retry
// forever).
func TestTarotThreeDrawIsDistinctAndIndependent(t *testing.T) {
	calls := 0
	p := &tarotPlugin{deck: tarotDeck, random: func(n int) int { calls++; return 0 }}
	draws, ok := p.drawThree()
	if !ok || len(draws) != tarotThreeCount {
		t.Fatalf("drawThree() = %d draws ok=%v", len(draws), ok)
	}
	if calls != 6 {
		t.Fatalf("drawThree random calls = %d, want 6", calls)
	}
	for index, draw := range draws {
		if draw.Card.ID != index {
			t.Fatalf("draw %d = card %d, want %d", index, draw.Card.ID, index)
		}
		if !draw.Up {
			t.Fatalf("draw %d orientation = down, want up for a zero roll", index)
		}
	}

	// Selection rolls 0,0,0 pick cards 0,1,2; orientation rolls up,down,up
	// must consume the next three calls instead of being folded into selection.
	sequence := []int{0, 0, 0, 0, 1, 0}
	calls = 0
	p.random = func(n int) int {
		value := sequence[calls]
		calls++
		return value
	}
	draws, ok = p.drawThree()
	if !ok || len(draws) != 3 {
		t.Fatalf("sequenced drawThree() = %d draws ok=%v", len(draws), ok)
	}
	if draws[0].Card.ID != 0 || draws[1].Card.ID != 1 || draws[2].Card.ID != 2 {
		t.Fatalf("sequenced ids = %d,%d,%d", draws[0].Card.ID, draws[1].Card.ID, draws[2].Card.ID)
	}
	if !draws[0].Up || draws[1].Up || !draws[2].Up {
		t.Fatalf("sequenced orientations = %v,%v,%v, want up,down,up", draws[0].Up, draws[1].Up, draws[2].Up)
	}
	if calls != 6 {
		t.Fatalf("sequenced calls = %d, want 6", calls)
	}

	// Large and negative values must still yield three distinct cards.
	p.random = func(n int) int { return -1 }
	draws, ok = p.drawThree()
	if !ok {
		t.Fatal("negative sequence produced no draw")
	}
	seen := map[int]bool{}
	for _, draw := range draws {
		if seen[draw.Card.ID] {
			t.Fatalf("duplicate card %d in three-card draw", draw.Card.ID)
		}
		seen[draw.Card.ID] = true
	}
	if len(seen) != tarotThreeCount {
		t.Fatalf("distinct cards = %d, want %d", len(seen), tarotThreeCount)
	}
}

// orientations against the source record: badge, meaning and description must
// come from the same side and must not leak the other side.
func TestTarotCardDataPairsAllOrientations(t *testing.T) {
	file := tarotTestFile(t)
	visited := 0
	for id, card := range tarotDeck {
		record := tarotTestRecord(t, file, id)
		for _, up := range []bool{true, false} {
			data := tarotCardDataOf(&sdk.Event{}, card, up)
			visited++
			if data.Number != strconv.Itoa(id) || data.NameCN != card.NameCN || data.NameEN != card.NameEN {
				t.Fatalf("card %d identity = %+v", id, data)
			}
			if data.Notice != tarotOfflineNotice {
				t.Fatalf("card %d lost the offline notice", id)
			}
			if data.Height < tarotMinHeight || data.Height > tarotMaxHeight {
				t.Fatalf("card %d height = %d outside [%d,%d]", id, data.Height, tarotMinHeight, tarotMaxHeight)
			}
			if up {
				if data.Orientation != "正位" {
					t.Fatalf("card %d up badge = %q", id, data.Orientation)
				}
				if data.Meaning != tarotNormalizeText(record.Meaning.Up) ||
					data.Description != tarotNormalizeText(record.Info.Description) {
					t.Fatalf("card %d upright fields do not match the source record", id)
				}
				if data.Meaning == tarotNormalizeText(record.Meaning.Down) &&
					tarotNormalizeText(record.Meaning.Up) != tarotNormalizeText(record.Meaning.Down) {
					t.Fatalf("card %d upright meaning is the reversed text", id)
				}
			} else {
				if data.Orientation != "逆位" {
					t.Fatalf("card %d down badge = %q", id, data.Orientation)
				}
				if data.Meaning != tarotNormalizeText(record.Meaning.Down) ||
					data.Description != tarotNormalizeText(record.Info.ReverseDescription) {
					t.Fatalf("card %d reversed fields do not match the source record", id)
				}
				if data.Meaning == tarotNormalizeText(record.Meaning.Up) &&
					tarotNormalizeText(record.Meaning.Up) != tarotNormalizeText(record.Meaning.Down) {
					t.Fatalf("card %d reversed meaning is the upright text", id)
				}
			}
		}
	}
	if visited != tarotCardCount*2 {
		t.Fatalf("visited %d card/orientation pairs, want %d", visited, tarotCardCount*2)
	}
}

// TestTarotPageHeightNeverClamps proves the estimate for every card, both
// orientations, the longest possible question and the three-card reading note
// stays below the cap, so the clamp can never hide a truncated description.
func TestTarotPageHeightNeverClamps(t *testing.T) {
	longQuestion := strings.Repeat("问", tarotMaxQuestionRunes) + "…"
	noteHeight := tarotNoteHeight + tarotParagraphLines(tarotReadingNote, 24)*18
	highestSingle := 0
	highestThree := 0
	for id, card := range tarotDeck {
		for _, up := range []bool{true, false} {
			description := card.description(up)
			singleUnclamped := tarotHeightBase + tarotParagraphLines(description, tarotDescChars)*tarotHeightPerRow +
				50 + tarotParagraphLines(longQuestion, tarotQuestionChars)*20
			if singleUnclamped > tarotMaxHeight {
				t.Fatalf("card %d orientation up=%v needs %d px, above the %d cap", id, up, singleUnclamped, tarotMaxHeight)
			}
			height := tarotPageHeight(description, longQuestion, false)
			if height != singleUnclamped && singleUnclamped >= tarotMinHeight {
				t.Fatalf("card %d height clamped %d to %d", id, singleUnclamped, height)
			}
			if height > highestSingle {
				highestSingle = height
			}

			threeUnclamped := singleUnclamped + noteHeight
			if threeUnclamped > tarotMaxHeight {
				t.Fatalf("three-card page card %d up=%v needs %d px, above the %d cap", id, up, threeUnclamped, tarotMaxHeight)
			}
			threeHeight := tarotPageHeight(description, longQuestion, true)
			if threeHeight != threeUnclamped && threeUnclamped >= tarotMinHeight {
				t.Fatalf("three-card page card %d clamped %d to %d", id, threeUnclamped, threeHeight)
			}
			if threeHeight > highestThree {
				highestThree = threeHeight
			}
		}
	}
	if highestSingle < tarotMinHeight || highestSingle > tarotMaxHeight {
		t.Fatalf("tallest single card = %d, outside [%d,%d]", highestSingle, tarotMinHeight, tarotMaxHeight)
	}
	if highestThree < tarotMinHeight || highestThree > tarotMaxHeight {
		t.Fatalf("tallest three-card page = %d, outside [%d,%d]", highestThree, tarotMinHeight, tarotMaxHeight)
	}
}

func TestTarotQuestionSummaryIsBoundedAndFlattened(t *testing.T) {
	long := strings.Repeat("长", tarotMaxQuestionRunes+10)
	evt := &sdk.Event{Message: []sdk.Segment{
		{Type: "text", Data: map[string]any{"text": "#塔罗牌 今天\n\n  的工作\t怎么样"}},
		{Type: "image", Data: map[string]any{"file": "ignored"}},
	}}
	if got := tarotQuestion(evt); got != "今天 的工作 怎么样" {
		t.Fatalf("question summary = %q", got)
	}

	evt.Message = []sdk.Segment{{Type: "text", Data: map[string]any{"text": "塔罗牌 " + long}}}
	got := tarotQuestion(evt)
	if len([]rune(got)) != tarotMaxQuestionRunes+1 || !strings.HasSuffix(got, "…") {
		t.Fatalf("long question summary = %q (%d runes)", got, len([]rune(got)))
	}
	if strings.Contains(got, "长"+strings.Repeat("长", tarotMaxQuestionRunes+1)) {
		t.Fatalf("long question was not truncated: %q", got)
	}

	if got := tarotQuestion(&sdk.Event{Message: []sdk.Segment{{Type: "text", Data: map[string]any{"text": "塔罗"}}}}); got != "" {
		t.Fatalf("bare command produced a question %q", got)
	}
}

func TestTarotSinglePatternNewlineSemantics(t *testing.T) {
	pattern := regexp.MustCompile(tarotSinglePattern)
	for _, text := range []string{"塔罗", "#塔罗", "塔罗牌", "#塔罗牌", "塔罗牌 今天", "塔罗牌牌", "塔罗会"} {
		if !pattern.MatchString(text) {
			t.Fatalf("pattern missed %q", text)
		}
	}
	for _, text := range []string{"我塔罗", "Tarot", "##塔罗", " 塔罗", "塔罗\n", "塔罗牌\n"} {
		if pattern.MatchString(text) {
			t.Fatalf("pattern unexpectedly matched %q", text)
		}
	}
	// JavaScript's `$` also matches before a single trailing newline, so the
	// original rule matched "塔罗\n"; Go's `$` does not. This is recorded instead
	// of silently adding a second pattern.
	if pattern.MatchString("塔罗\n") {
		t.Fatalf("Go pattern changed its documented trailing-newline behaviour")
	}
}

func TestTarotThreeAndRainbowPatterns(t *testing.T) {
	three := regexp.MustCompile(tarotThreePattern)
	for _, text := range []string{"占卜", "#占卜", "占卜 工作", "占卜工作"} {
		if !three.MatchString(text) {
			t.Fatalf("three-card pattern missed %q", text)
		}
	}
	for _, text := range []string{"塔罗", "我占卜", "##占卜", " 占卜", "占卜\n"} {
		if three.MatchString(text) {
			t.Fatalf("three-card pattern unexpectedly matched %q", text)
		}
	}

	rainbow := regexp.MustCompile(tarotRainbowPattern)
	for _, text := range []string{"彩虹塔罗牌", "#彩虹塔罗牌", "彩虹塔罗牌 工作"} {
		if !rainbow.MatchString(text) {
			t.Fatalf("rainbow pattern missed %q", text)
		}
	}
	for _, text := range []string{"塔罗", "塔罗牌", "彩虹塔罗", "##彩虹塔罗牌", " 彩虹塔罗牌", "彩虹塔罗牌\n"} {
		if rainbow.MatchString(text) {
			t.Fatalf("rainbow pattern unexpectedly matched %q", text)
		}
	}

	// The summary strips the longest prefix first, so 彩虹塔罗牌 does not
	// leave a stray 牌 behind and 塔罗牌 does not lose a character.
	cases := map[string]string{
		"彩虹塔罗牌 工作": "工作",
		"#彩虹塔罗牌工作": "工作",
		"塔罗牌 工作":   "工作",
		"塔罗工作":     "工作",
		"占卜 工作":    "工作",
	}
	for text, want := range cases {
		evt := &sdk.Event{Message: []sdk.Segment{{Type: "text", Data: map[string]any{"text": text}}}}
		if got := tarotQuestion(evt); got != want {
			t.Fatalf("tarotQuestion(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestTarotSuitLabels(t *testing.T) {
	cases := map[string]string{
		"MajorArcana": "大阿尔卡那", "Swords": "宝剑", "Wands": "权杖",
		"Cups": "圣杯", "Pentacles": "星币", "Other": "Other",
	}
	for suit, want := range cases {
		if got := tarotSuitLabel(suit); got != want {
			t.Fatalf("tarotSuitLabel(%q) = %q, want %q", suit, got, want)
		}
	}
}

func TestTarotNormalizeText(t *testing.T) {
	if got := tarotNormalizeText("第一段\r\r第二段\r\n第三段"); got != "第一段\n\n第二段\n第三段" {
		t.Fatalf("normalized text = %q", got)
	}
	if got := tarotNormalizeText("  "); got != "" {
		t.Fatalf("blank text = %q", got)
	}
}

func TestTarotSingleTextCarriesEveryField(t *testing.T) {
	card := tarotDeck[0]
	text := tarotTextFor(tarotModeSingle, []tarotDraw{{Card: card, Up: false}}, "工作", "渲染服务不可用")
	for _, want := range []string{
		"【塔罗牌】离线单牌", "第0位 愚者（The Fool）", "朝向：逆位",
		"牌义：", card.DownMeaning, "描述：", card.DownDescription,
		"问题摘要：“工作”", tarotOfflineNotice, "渲染服务不可用",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("text fallback missing %q: %s", want, text)
		}
	}
	if strings.Contains(text, "朝向：正位") {
		t.Fatalf("reversed text fallback leaked the upright badge")
	}
}

func TestTarotThreeTextCarriesAllThreeCardsAndNote(t *testing.T) {
	draws := []tarotDraw{
		{Card: tarotDeck[0], Up: true},
		{Card: tarotDeck[22], Up: false},
		{Card: tarotDeck[43], Up: true},
	}
	text := tarotTextFor(tarotModeThree, draws, "工作", "渲染服务不可用")
	for _, want := range []string{
		"【塔罗牌】三牌占卜（共 3 张）", "第1张 第0位 愚者（The Fool）",
		"第2张 第22位", "第3张 第43位", "朝向：逆位", "朝向：正位",
		"问题摘要：“工作”", tarotReadingNote, "渲染服务不可用", tarotOfflineNotice,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("three-card text missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "过去：") || strings.Contains(text, "现在：") || strings.Contains(text, "未来：") {
		t.Fatalf("three-card text invented a past/present/future formation:\n%s", text)
	}

	// Rendering every page before sending means a partial three-card image set
	// must never be delivered. The text path is the whole fallback, not one page.
	text = tarotTextFor(tarotModeThree, draws, "", "")
	for index, draw := range draws {
		if !strings.Contains(text, fmt.Sprintf("第%d张", index+1)) || !strings.Contains(text, draw.Card.NameCN) {
			t.Fatalf("three-card fallback lost card %d: %s", index+1, text)
		}
	}
}

func TestTarotRainbowTextOnlyMajorArcana(t *testing.T) {
	text := tarotTextFor(tarotModeRainbow, []tarotDraw{{Card: tarotDeck[7], Up: true}}, "", "")
	for _, want := range []string{"【塔罗牌】彩虹塔罗（大阿尔卡那 0–21）", "第7位", tarotDeck[7].NameCN, "朝向：正位", tarotOfflineNotice} {
		if !strings.Contains(text, want) {
			t.Fatalf("rainbow text missing %q:\n%s", want, text)
		}
	}
}

func TestTarotPageDataLabelsModes(t *testing.T) {
	single := tarotPageData(tarotModeSingle, tarotDraw{Card: tarotDeck[0], Up: true}, "工作", 0, 1)
	if single.Header != "离线塔罗" || single.HeaderRight != "OFFLINE TAROT" || single.PageLabel != "单牌" ||
		single.ReadingNote != "" || single.Rainbow || single.Hue != 0 {
		t.Fatalf("single page = %+v", single)
	}
	if !single.HasQuestion || single.Question != "工作" {
		t.Fatalf("single question = %+v", single)
	}

	three := tarotPageData(tarotModeThree, tarotDraw{Card: tarotDeck[22], Up: false}, "", 1, 3)
	if three.Header != "三牌占卜" || three.HeaderRight != "THREE CARD · 2/3" ||
		three.PageLabel != "第 2/3 张" || three.ReadingNote != tarotReadingNote {
		t.Fatalf("three page 2 = %+v", three)
	}
	if three.HasQuestion || three.Question != "" {
		t.Fatalf("three page 2 repeated the question: %+v", three)
	}

	rainbow := tarotPageData(tarotModeRainbow, tarotDraw{Card: tarotDeck[21], Up: true}, "", 0, 1)
	if rainbow.Header != "彩虹塔罗" || rainbow.HeaderRight != "RAINBOW · 0–21" ||
		rainbow.PageLabel != "彩虹牌" || !rainbow.Rainbow || rainbow.Hue != tarotRainbowHue(21) {
		t.Fatalf("rainbow page = %+v", rainbow)
	}
	if rainbow.Hue < 0 || rainbow.Hue >= 360 {
		t.Fatalf("rainbow hue = %d, want [0,360)", rainbow.Hue)
	}
	for id := 0; id < tarotMajorArcanaCount; id++ {
		hue := tarotRainbowHue(id)
		if hue < 0 || hue >= 360 {
			t.Fatalf("rainbow hue for card %d = %d", id, hue)
		}
	}
}
