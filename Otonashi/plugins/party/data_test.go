package party

import (
	"regexp"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

var urlPattern = regexp.MustCompile(`(?i)https?://|www\.`)

var unhealthyWords = []string{
	"色情", "情色", "裸体", "裸露", "嫖娼", "卖淫", "性爱", "做爱", "约炮", "一夜情",
	"傻逼", "煞笔", "操你", "草泥马", "滚蛋", "去死", "弱智", "脑残", "废物", "垃圾人",
	"毒品", "吸毒", "赌博", "自杀", "自残", "血腥", "暴力", "强奸", "幼女", "萝莉控",
}

func assertHealthyText(t *testing.T, label, text string) {
	t.Helper()
	if !utf8.ValidString(text) {
		t.Fatalf("%s is not valid UTF-8", label)
	}
	if strings.TrimSpace(text) != text || text == "" {
		t.Fatalf("%s is empty or has outer whitespace: %q", label, text)
	}
	if urlPattern.MatchString(text) {
		t.Fatalf("%s contains a URL: %q", label, text)
	}
	for _, r := range text {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			t.Fatalf("%s contains a control or bidi rune: %q", label, text)
		}
	}
	lower := strings.ToLower(text)
	for _, word := range unhealthyWords {
		if strings.Contains(lower, word) {
			t.Fatalf("%s contains unhealthy word %q: %q", label, word, text)
		}
	}
}

func TestGuessBankHealthyAndUnique(t *testing.T) {
	if len(guessWords) < 150 {
		t.Fatalf("guess words = %d, want >= 150", len(guessWords))
	}
	seen := map[string]bool{}
	for index, word := range guessWords {
		assertHealthyText(t, "guess word", word)
		if utf8.RuneCountInString(word) > 16 {
			t.Fatalf("guess word %q is too long", word)
		}
		if seen[word] {
			t.Fatalf("duplicate guess word %q at %d", word, index)
		}
		seen[word] = true
	}
}

func TestStoryBanksHealthyAndUnique(t *testing.T) {
	if len(storyKeywords) < 60 {
		t.Fatalf("story keywords = %d, want >= 60", len(storyKeywords))
	}
	if len(storyOpenings) < 10 {
		t.Fatalf("story openings = %d, want >= 10", len(storyOpenings))
	}
	seen := map[string]bool{}
	normalized := map[string]bool{}
	for index, keyword := range storyKeywords {
		assertHealthyText(t, "story keyword", keyword)
		if seen[keyword] {
			t.Fatalf("duplicate story keyword %q at %d", keyword, index)
		}
		seen[keyword] = true
		if utf8.RuneCountInString(keyword) < 2 || utf8.RuneCountInString(keyword) > 16 {
			t.Fatalf("story keyword %q length out of range", keyword)
		}
	}
	for index, opening := range storyOpenings {
		assertHealthyText(t, "story opening", opening)
		key := strings.ToLower(opening)
		if normalized[key] {
			t.Fatalf("duplicate story opening at %d", index)
		}
		normalized[key] = true
		if count := utf8.RuneCountInString(opening); count < 10 || count > 120 {
			t.Fatalf("story opening %q length = %d", opening, count)
		}
	}
}

func TestTriviaBankStructureAndSpotChecks(t *testing.T) {
	if len(triviaQuestions) < 100 {
		t.Fatalf("trivia questions = %d, want >= 100", len(triviaQuestions))
	}
	seenPrompts := map[string]bool{}
	categories := map[string]int{
		"天文": 0, "地理": 0, "历史": 0, "文学": 0, "科技": 0, "生活": 0, "数学": 0, "百分": 0,
	}
	for index, question := range triviaQuestions {
		assertHealthyText(t, "trivia prompt", question.Prompt)
		if seenPrompts[question.Prompt] {
			t.Fatalf("duplicate trivia prompt %q at %d", question.Prompt, index)
		}
		seenPrompts[question.Prompt] = true
		if question.Answer < 0 || question.Answer > 3 {
			t.Fatalf("trivia %q answer index = %d", question.Prompt, question.Answer)
		}
		options := map[string]bool{}
		for optionIndex, option := range question.Options {
			assertHealthyText(t, "trivia option", option)
			if options[option] {
				t.Fatalf("trivia %q has duplicate option %q", question.Prompt, option)
			}
			options[option] = true
			if utf8.RuneCountInString(option) > 60 {
				t.Fatalf("trivia %q option %d is too long", question.Prompt, optionIndex)
			}
		}
		for category := range categories {
			if strings.Contains(question.Prompt, category) {
				categories[category]++
			}
		}
	}

	// Spot-check factual answers to catch accidental answer-index drift.
	checks := map[string]string{
		"太阳系中体积最大的行星是哪一颗？":    "木星",
		"地球唯一的天然卫星是？":         "月球",
		"在标准大气压下，水的沸点是多少摄氏度？": "100",
		"常被称为“红色星球”的是哪颗行星？":   "火星",
		"太阳系中离太阳最近的行星是？":      "水星",
	}
	found := map[string]bool{}
	for _, question := range triviaQuestions {
		if want, ok := checks[question.Prompt]; ok {
			found[question.Prompt] = true
			if question.Options[question.Answer] != want {
				t.Fatalf("trivia %q answer = %q, want %q", question.Prompt, question.Options[question.Answer], want)
			}
		}
	}
	for prompt := range checks {
		if !found[prompt] {
			t.Fatalf("spot-check prompt missing: %q", prompt)
		}
	}
}

func TestSanitizeStoryText(t *testing.T) {
	valid := []string{
		"从前有座山。",
		"Hello world",
		"abcd",
		"中英mixed句子1234",
		strings.Repeat("字", 160),
		"  多余的   空格  会被折叠  ",
		"English   and 中文",
	}
	for _, input := range valid {
		got, ok := sanitizeStoryText(input)
		if !ok {
			t.Fatalf("rejected valid input %q", input)
		}
		if utf8.RuneCountInString(got) < 4 || utf8.RuneCountInString(got) > 160 {
			t.Fatalf("sanitized %q length out of range", got)
		}
		if strings.Contains(got, "  ") {
			t.Fatalf("sanitized %q still has repeated spaces", got)
		}
	}
	if got, ok := sanitizeStoryText("  多余的   空格  会被折叠  "); !ok || got != "多余的 空格 会被折叠" {
		t.Fatalf("whitespace normalization = %q, %v", got, ok)
	}
	invalid := []string{
		"",
		"   ",
		"abc",
		"三个字",
		strings.Repeat("字", 161),
		"正常\n换行",
		"正常\x00空字节",
		"正常‮反向",
		"tab\there ok",
		"bad​​zero",
	}
	for _, input := range invalid {
		if got, ok := sanitizeStoryText(input); ok {
			t.Fatalf("accepted invalid input %q as %q", input, got)
		}
	}
	if _, ok := sanitizeStoryText(string([]byte{0xff, 0xfe, 0xfd})); ok {
		t.Fatal("accepted invalid UTF-8")
	}
}

func TestSanitizeDisplayNameAndPlayerDisplayName(t *testing.T) {
	long := strings.Repeat("名", 30)
	got := sanitizeDisplayName("  " + long)
	if utf8.RuneCountInString(got) != 16 || !strings.HasSuffix(got, "…") {
		t.Fatalf("long display name = %q (%d runes)", got, utf8.RuneCountInString(got))
	}
	if got := sanitizeDisplayName("甲‮\x00\t乙"); got != "甲乙" {
		t.Fatalf("control-stripped name = %q", got)
	}
	if got := sanitizeDisplayName("  多   空  格 "); got != "多 空 格" {
		t.Fatalf("space-collapsed name = %q", got)
	}
	if got := playerDisplayName(nil, 2); got != "玩家3" {
		t.Fatalf("fallback name = %q", got)
	}
	event := &sdk.Event{Sender: sdk.SenderInfo{Card: "卡片名", Nickname: "昵称"}}
	if got := playerDisplayName(event, 0); got != "卡片名" {
		t.Fatalf("card display name = %q", got)
	}
	fallbackEvent := &sdk.Event{Sender: sdk.SenderInfo{Card: " \x00 ", Nickname: "昵称"}}
	if got := playerDisplayName(fallbackEvent, 0); got != "昵称" {
		t.Fatalf("nickname fallback = %q", got)
	}
}

func TestShuffleAndRoundIDSanity(t *testing.T) {
	source := []string{"a", "b", "c", "d", "e"}
	for seed := 0; seed < 20; seed++ {
		state := seed
		randInt := func(n int) int {
			state = (state*7 + 3) % n
			return state
		}
		deck := shuffleStrings(source, randInt)
		if len(deck) != len(source) {
			t.Fatalf("shuffle length = %d", len(deck))
		}
		seen := map[string]bool{}
		for _, value := range deck {
			if seen[value] {
				t.Fatalf("shuffle duplicated %q", value)
			}
			seen[value] = true
		}
		deck2 := shuffleStrings(source, func(int) int { return 0 })
		if len(deck2) != len(source) {
			t.Fatalf("zero-rand shuffle length = %d", len(deck2))
		}
		idx := shuffleInts(10, func(n int) int { return n - 1 })
		for index, value := range idx {
			if value != index {
				t.Fatalf("reverse shuffle idx = %v", idx)
			}
		}
		if shuffleStrings(nil, func(int) int { return 0 }) == nil {
			// nil and empty are both acceptable; only length matters.
		}
	}
	h := newHarness(t)
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		id := h.p.newRoundID()
		if !validRoundID(id) || seen[id] {
			t.Fatalf("round id %q invalid or duplicated", id)
		}
		seen[id] = true
	}
	if validRoundID("short") || validRoundID(strings.Repeat("a", 65)) {
		t.Fatal("validRoundID accepted out-of-range length")
	}
}
