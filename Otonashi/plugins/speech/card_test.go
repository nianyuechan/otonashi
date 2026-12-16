package speech

// card_test.go pins the template invariants the render service depends on: an
// offline page, a ready node, no inline style and no external resource.

import (
	"strings"
	"testing"
)

func TestCardTemplatesAreOfflineAndReady(t *testing.T) {
	plugin := newTestPlugin(t, Options{})
	style := plugin.cardStyle()
	if style == "" {
		t.Fatal("card style is empty")
	}
	base := newCardBase(style, "Speech", "标题", "徽章", "摘要", "页脚", boardCardHeight(2))
	base.BackgroundURI = testPNGDataURI()

	board := boardCardData{cardBase: base, Rows: []boardRow{
		{Rank: 1, Name: "甲", Initial: "甲", Meta: "累计 4 条", Count: "4 条", Words: "40 字", Level: 5, Top: true},
		{Rank: 2, Name: "乙", Initial: "乙", Meta: "累计 1 条", Count: "1 条", Words: "10 字", Level: 1, Self: true},
	}}
	html, err := plugin.cards.board.Render(&board)
	if err != nil {
		t.Fatalf("board render: %v", err)
	}
	assertCardInvariants(t, "board", html)
	for _, needle := range []string{"甲", "乙", "bar lv5", "row self", "Otonashi", "card has-hero", "class=\"glass\"", "class=\"hero-bg\"", "class=\"hero-veil\""} {
		if !strings.Contains(html, needle) {
			t.Fatalf("board HTML misses %q", needle)
		}
	}
	if !strings.Contains(html, "background-image: url(&#34;data:image/png;base64,") && !strings.Contains(html, "background-image: url(\"data:image/png;base64,") {
		t.Fatalf("board HTML did not inject the illustration: %s", firstLine(html))
	}

	report := reportCardData{cardBase: base, Cells: []cardCell{{Label: "总发言", Value: "10", Unit: "条"}}, Groups: []cardGroupLine{{Name: "群 12****89", Value: "10 条"}}}
	reportHTML, err := plugin.cards.report.Render(&report)
	if err != nil {
		t.Fatalf("report render: %v", err)
	}
	assertCardInvariants(t, "report", reportHTML)
	if !strings.Contains(reportHTML, "总发言") {
		t.Fatal("report HTML misses a cell")
	}

	wall := achievementCardData{cardBase: base, Items: []achievementItem{
		{Name: "水群之神", Desc: "本群累计发言达到 50000 条", Tier: "legendary", TierText: "传说"},
		{Name: "初次开口", Desc: "在群里说出第一句话", Tier: "common", TierText: "普通", Locked: true},
	}}
	wallHTML, err := plugin.cards.achievements.Render(&wall)
	if err != nil {
		t.Fatalf("achievements render: %v", err)
	}
	assertCardInvariants(t, "achievements", wallHTML)
	for _, needle := range []string{"tier tier-legendary", "tier tier-common", "ach locked"} {
		if !strings.Contains(wallHTML, needle) {
			t.Fatalf("achievement HTML misses %q", needle)
		}
	}

	brand := globalCardData{cardBase: base, Cells: []cardCell{
		{Label: "统计群聊", Value: "3", Unit: "个"},
		{Label: "覆盖成员", Value: "12", Unit: "人"},
		{Label: "累计发言", Value: "120", Unit: "条"},
		{Label: "累计字数", Value: "1,200", Unit: "字"},
	}, Groups: []cardGroupLine{{Name: "群 12****89", Value: "80 条 · 4 人"}}}
	globalHTML, err := plugin.cards.global.Render(&brand)
	if err != nil {
		t.Fatalf("global render: %v", err)
	}
	assertCardInvariants(t, "global", globalHTML)
	if got := strings.Count(globalHTML, `class="cell"`); got != 4 {
		t.Fatalf("global cells = %d, want 4", got)
	}
	for _, needle := range []string{"累计发言", "累计字数", "120", "1,200"} {
		if !strings.Contains(globalHTML, needle) {
			t.Fatalf("global HTML misses %q", needle)
		}
	}
}

// TestCardWithoutIllustrationKeepsTheGradientBase proves the empty background
// path stays a pure gradient page with no has-hero class and no url() rule.
func TestCardWithoutIllustrationKeepsTheGradientBase(t *testing.T) {
	plugin := newTestPlugin(t, Options{})
	base := newCardBase(plugin.cardStyle(), "Speech", "标题", "徽章", "摘要", "页脚", boardCardHeight(1))
	data := boardCardData{cardBase: base, Rows: []boardRow{{Rank: 1, Name: "甲", Initial: "甲", Count: "1 条", Words: "1 字"}}}
	html, err := plugin.cards.board.Render(&data)
	if err != nil {
		t.Fatalf("board render: %v", err)
	}
	assertCardInvariants(t, "board-nohero", html)
	if !strings.Contains(html, `class="card" id="card"`) {
		t.Fatal("the card element lost its plain class")
	}
	if strings.Contains(html, `class="card has-hero"`) {
		t.Fatal("a card without an illustration claimed the has-hero class")
	}
	if !strings.Contains(html, "background-image: none") {
		t.Fatal("the gradient base lost its explicit none rule")
	}
	if strings.Contains(html, "url(\"data:image") {
		t.Fatal("a card without an illustration injected a url() rule")
	}
}

func firstLine(text string) string {
	if index := strings.IndexByte(text, '\n'); index > 0 {
		return text[:index]
	}
	return text
}

func assertCardInvariants(t *testing.T, name, html string) {
	t.Helper()
	if !strings.Contains(html, `id="ready"`) {
		t.Fatalf("%s card lost its ready node", name)
	}
	for _, forbidden := range []string{"http://", "https://", "file://", "url(file:", "url(/", "style=\""} {
		if strings.Contains(html, forbidden) {
			t.Fatalf("%s card contains %q", name, forbidden)
		}
	}
	if strings.Contains(html, "<script") {
		t.Fatalf("%s card contains a script", name)
	}
}

// TestHelpPosterIsOfflineAndMeasured pins the help poster: an offline page with
// no external resource, the gradient backdrop when there is no picture, and the
// exact content height measured on a real Chromium at 700 px / DPR 2.
func TestHelpPosterIsOfflineAndMeasured(t *testing.T) {
	plugin := newTestPlugin(t, Options{})
	if plugin.cards.help == nil {
		t.Fatal("help template was not parsed at registration")
	}
	data := newHelpCardData(nil)
	if data.Height != 1345 {
		t.Fatalf("help height = %d, want 1345 (re-measure with Chromium)", data.Height)
	}
	if len(data.Groups) != 4 {
		t.Fatalf("help groups = %d, want 4", len(data.Groups))
	}
	commands := 0
	for _, group := range data.Groups {
		commands += len(group.Items)
	}
	if commands != 15 {
		t.Fatalf("help commands = %d, want 15", commands)
	}
	plain, err := plugin.cards.help.Render(data)
	if err != nil {
		t.Fatalf("help render: %v", err)
	}
	assertCardInvariants(t, "help", plain)
	if !strings.Contains(plain, "background-image:linear-gradient(160deg,rgba(22,28,64,.14)") || !strings.Contains(plain, ",none,linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%)}") {
		t.Fatal("the help poster lost its gradient-only backdrop")
	}
	if strings.Contains(plain, "url(\"data:image") {
		t.Fatal("a help poster without a picture injected a url() rule")
	}
	data.HeroURI = testPNGDataURI()
	hero, err := plugin.cards.help.Render(data)
	if err != nil {
		t.Fatalf("help render with picture: %v", err)
	}
	assertCardInvariants(t, "help-hero", hero)
	if !strings.Contains(hero, `url("data:image/png;base64,`) {
		t.Fatal("the help poster did not inject the illustration")
	}
	// A hostile value must not reach the stylesheet.
	data.HeroURI = "javascript:alert(1)"
	hostile, err := plugin.cards.help.Render(data)
	if err != nil {
		t.Fatalf("help render with a hostile uri: %v", err)
	}
	if strings.Contains(hostile, "javascript") {
		t.Fatal("a hostile hero uri reached the help stylesheet")
	}
}

func TestValidDataURIRejectsForeignSchemes(t *testing.T) {
	good := testPNGDataURI()
	cases := map[string]bool{
		good:                         true,
		"":                           false,
		"javascript:alert(1)":        false,
		"http://example.com/a.png":   false,
		"data:image/svg+xml;base64,": false,
		"data:image/png;base64,AA\"": false,
		"data:image/png;base64,AA}":  false,
		"data:image/png;base64,":     false,
	}
	for uri, want := range cases {
		if got := validDataURI(uri); got != want {
			t.Fatalf("validDataURI(%q) = %v want %v", uri, got, want)
		}
	}
	// The injected rule keeps a hostile value out of the page.
	base := cardBase{BackgroundURI: "javascript:alert(1)"}
	if got := string(base.HeroCSS()); strings.Contains(got, "javascript") {
		t.Fatalf("hero CSS kept a hostile value: %q", got)
	}
	base.BackgroundURI = good
	if got := string(base.HeroCSS()); !strings.Contains(got, "background-image: url(") {
		t.Fatalf("hero CSS = %q", got)
	}
}

// TestCardHeightMatchesChromium pins the values measured from a real Chromium
// capture (DPR 2, so pixel height / 2). Changing the CSS without re-measuring
// these breaks here instead of in production.
func TestCardHeightMatchesChromium(t *testing.T) {
	cases := []struct {
		name string
		got  int
		want int
	}{
		{"board 12 rows", boardCardHeight(12), 962},
		{"board 1 row", boardCardHeight(1), 280},
		{"board 0 rows", boardCardHeight(0), 224},
		{"report 6 groups", reportCardHeight(6), 612},
		{"global 5 groups", globalCardHeight(5), 564},
		{"achievements 19", achievementCardHeight(19), 840},
		{"achievements 20", achievementCardHeight(20), 840},
		{"achievements 0", achievementCardHeight(0), 338},
	}
	for _, testCase := range cases {
		if testCase.got != testCase.want {
			t.Fatalf("%s height = %d, want %d (re-measure with Chromium)", testCase.name, testCase.got, testCase.want)
		}
	}
}

func TestCardHeightModelIsMonotone(t *testing.T) {
	if boardCardHeight(0) >= boardCardHeight(3) {
		t.Fatal("board height does not grow with rows")
	}
	if reportCardHeight(1) != reportCardHeight(1) || reportCardHeight(1) >= reportCardHeight(4) {
		t.Fatal("report height does not grow with rows")
	}
	if achievementCardHeight(4) >= achievementCardHeight(5) {
		t.Fatal("achievement height does not grow on a new grid row")
	}
	if globalCardHeight(2) <= 0 {
		t.Fatal("global height is not positive")
	}
	if boardCardHeight(20) > 2600 {
		t.Fatalf("board height %d risks a clipped capture", boardCardHeight(20))
	}
}

func TestAvatarURIKeepsOnlyInlineImages(t *testing.T) {
	if got := avatarURI(AvatarImage{}); got != "" {
		t.Fatalf("empty avatar = %q", got)
	}
	uri := avatarURI(AvatarImage{Data: tinyPNG(), MIME: "image/png"})
	if !strings.HasPrefix(string(uri), "data:image/png;base64,") {
		t.Fatalf("avatar = %q", uri)
	}
	if uri := avatarURI(AvatarImage{Data: tinyPNG(), MIME: "text/html"}); !strings.HasPrefix(string(uri), "data:image/png;base64,") {
		t.Fatalf("hostile MIME survived: %q", uri)
	}
}
