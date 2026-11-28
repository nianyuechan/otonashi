// Package logier's tarot plugin migrates the original Tarot.js draws as an
// offline slice. The upstream 78-card table is embedded verbatim; card choice,
// orientation and question summary are decided locally, and every card is an
// inline-CSS/HTML template rendered by the shared SDK renderer. The original
// fetched card art from Gitee, screenshotted with Puppeteer, loaded a remote
// HarmonyOS font and optionally asked GPT for a personalised reading; this Go
// slice deliberately does none of that.
package logier

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"math/rand"
	"regexp"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// TarotPluginID is the stable identifier of the offline tarot plugin.
	TarotPluginID = "logier.tarot"
	// TarotVersion is the plugin version reported by Descriptor.
	TarotVersion = "0.1.0"
	// TarotPriority keeps the original Tarot.js priority.
	TarotPriority = 5000

	tarotDataVersion      = 1.2
	tarotCardCount        = 78
	tarotMajorArcanaCount = 22
	tarotThreeCount       = 3

	// tarotMaxQuestionRunes bounds the question summary shown on every card
	// and in the text fallback. The question is display data only: it is
	// flattened to one line, never persisted and never sent to a network
	// service.
	tarotMaxQuestionRunes = 60

	// tarotOfflineNotice is printed on every card and in every text fallback so
	// no reading can be mistaken for a GPT/personalised interpretation. It is
	// user-facing copy: the migration boundaries (formations, upstream file
	// names, GPT/network) stay in the source comparison and the README.
	tarotOfflineNotice = "离线静态牌义，仅供参考娱乐，不构成个性化解读。"
	// tarotReadingNote is the plain-language note on every three-card page. It
	// must not claim a spread (过去/现在/未来) the upstream Tarot.js never used,
	// but that compatibility boundary belongs in the docs, not on the card.
	tarotReadingNote = "本次抽取三张不同的牌，每张分别解读。"

	tarotModeSingle  = "single"
	tarotModeThree   = "three"
	tarotModeRainbow = "rainbow"

	tarotCardWidth    = 640
	tarotHeightBase   = 621
	tarotHeightPerRow = 26
	tarotMinHeight    = 801
	tarotMaxHeight    = 1200
	tarotDescChars    = 32
	// tarotQuestionChars is the conservative characters-per-line estimate for
	// the wider question box. The question is already flattened to one line.
	tarotQuestionChars = 26
	tarotNoteHeight    = 46
)

// tarotSinglePattern, tarotThreePattern and tarotRainbowPattern are the three
// original Tarot.js rules, verbatim: one optional '#', no case folding and an
// arbitrary suffix. Go's '$' does not match before a trailing newline, so a
// command followed by '\n' does not trigger (the JavaScript rules did).
var (
	tarotSinglePattern  = `^#?(塔罗牌|塔罗)(.*)$`
	tarotThreePattern   = `^#?(占卜)(.*)$`
	tarotRainbowPattern = `^#?(彩虹塔罗牌)(.*)$`

	// tarotCommandPattern strips any of the four prefixes from the user text
	// when building the question summary. The longest prefix comes first so
	// 彩虹塔罗牌 is not read as 塔罗.
	tarotCommandPattern = regexp.MustCompile(`^#?(彩虹塔罗牌|塔罗牌|塔罗|占卜)`)
)

// TarotOptions injects randomness. Nil uses the concurrency-safe math/rand
// global source. The tarot draws have no date or daily state, so no clock is
// needed.
type TarotOptions struct {
	// Rand returns a value in [0, n). Out-of-range values are normalised
	// without taking an absolute value (abs(math.MinInt) overflows).
	Rand func(n int) int
}

// tarotCard is the sorted, validated view of one embedded card.
type tarotCard struct {
	ID              int
	NameCN          string
	NameEN          string
	Suit            string
	Pic             string
	UpMeaning       string
	DownMeaning     string
	UpDescription   string
	DownDescription string
}

func (c tarotCard) orientation(up bool) string {
	if up {
		return "正位"
	}
	return "逆位"
}

func (c tarotCard) meaning(up bool) string {
	if up {
		return c.UpMeaning
	}
	return c.DownMeaning
}

func (c tarotCard) description(up bool) string {
	if up {
		return c.UpDescription
	}
	return c.DownDescription
}

// tarotDraw is one picked card together with its orientation.
type tarotDraw struct {
	Card tarotCard
	Up   bool
}

// tarotFile is the on-disk shape of the embedded upstream table. Only the
// fields the slice needs are decoded; formations, Brand_Link and the image
// references stay upstream metadata and are not migrated.
type tarotFile struct {
	Version float64                `json:"version"`
	Cards   map[string]tarotRecord `json:"cards"`
}

type tarotRecord struct {
	NameCN  string `json:"name_cn"`
	NameEN  string `json:"name_en"`
	Type    string `json:"type"`
	Meaning struct {
		Up   string `json:"up"`
		Down string `json:"down"`
	} `json:"meaning"`
	Pic       string `json:"pic"`
	BrandLink string `json:"Brand_Link"`
	Info      struct {
		Description        string `json:"description"`
		ReverseDescription string `json:"reverseDescription"`
	} `json:"info"`
}

// tarotData is the upstream data/tarot.json copied byte-for-byte (SHA-256 in
// assets/tarot.NOTICE.md). Meanings and descriptions are upstream static text,
// not original Go content.
//
//go:embed assets/tarot.json
var tarotData []byte

// tarotAllowedSuits is the closed set of minor-arcana type names in the
// embedded table.
var tarotAllowedSuits = map[string]bool{
	"Swords": true, "Wands": true, "Cups": true, "Pentacles": true,
}

// loadTarotDeck decodes and validates the complete table. It is a pure
// function so tests can feed corrupted copies; the embedded deck is guarded by
// a startup panic instead of silently drawing from an incomplete table.
func loadTarotDeck(raw []byte) ([]tarotCard, error) {
	var file tarotFile
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&file); err != nil {
		return nil, fmt.Errorf("decode tarot data: %w", err)
	}
	if file.Version != tarotDataVersion {
		return nil, fmt.Errorf("tarot data version = %v, want %v", file.Version, tarotDataVersion)
	}
	if len(file.Cards) != tarotCardCount {
		return nil, fmt.Errorf("tarot data has %d cards, want %d", len(file.Cards), tarotCardCount)
	}
	deck := make([]tarotCard, tarotCardCount)
	seen := make(map[int]bool, tarotCardCount)
	for key, record := range file.Cards {
		id, err := strconv.Atoi(key)
		if err != nil {
			return nil, fmt.Errorf("tarot card key %q is not an integer", key)
		}
		if id < 0 || id >= tarotCardCount {
			return nil, fmt.Errorf("tarot card id %d is outside 0..%d", id, tarotCardCount-1)
		}
		if seen[id] {
			return nil, fmt.Errorf("tarot card id %d appears twice", id)
		}
		if strings.TrimSpace(record.NameCN) == "" || strings.TrimSpace(record.NameEN) == "" {
			return nil, fmt.Errorf("tarot card %d is missing its name", id)
		}
		if strings.TrimSpace(record.Type) == "" || strings.TrimSpace(record.Pic) == "" {
			return nil, fmt.Errorf("tarot card %d is missing its type or image reference", id)
		}
		if strings.TrimSpace(record.Meaning.Up) == "" || strings.TrimSpace(record.Meaning.Down) == "" {
			return nil, fmt.Errorf("tarot card %d is missing an upright or reversed meaning", id)
		}
		if strings.TrimSpace(record.Info.Description) == "" || strings.TrimSpace(record.Info.ReverseDescription) == "" {
			return nil, fmt.Errorf("tarot card %d is missing an upright or reversed description", id)
		}
		if id < tarotMajorArcanaCount {
			if record.Type != "MajorArcana" {
				return nil, fmt.Errorf("tarot card %d type = %q, want MajorArcana", id, record.Type)
			}
		} else if !tarotAllowedSuits[record.Type] {
			return nil, fmt.Errorf("tarot card %d type = %q is not a known minor suit", id, record.Type)
		}
		seen[id] = true
		deck[id] = tarotCard{
			ID:              id,
			NameCN:          record.NameCN,
			NameEN:          record.NameEN,
			Suit:            record.Type,
			Pic:             record.Pic,
			UpMeaning:       tarotNormalizeText(record.Meaning.Up),
			DownMeaning:     tarotNormalizeText(record.Meaning.Down),
			UpDescription:   tarotNormalizeText(record.Info.Description),
			DownDescription: tarotNormalizeText(record.Info.ReverseDescription),
		}
	}
	if len(seen) != tarotCardCount {
		return nil, fmt.Errorf("tarot data has %d distinct ids, want %d", len(seen), tarotCardCount)
	}
	for id, card := range deck {
		if card.ID != id || card.NameCN == "" {
			return nil, fmt.Errorf("tarot deck slot %d is not the expected card", id)
		}
	}
	return deck, nil
}

func mustLoadTarotDeck() []tarotCard {
	deck, err := loadTarotDeck(tarotData)
	if err != nil {
		panic(fmt.Sprintf("logier.tarot: %v", err))
	}
	return deck
}

var tarotDeck = mustLoadTarotDeck()

type tarotPlugin struct {
	random func(n int) int
	deck   []tarotCard
	card   *sdk.HTMLTemplate
}

// NewTarot creates the offline tarot plugin.
func NewTarot(opts TarotOptions) sdk.Plugin {
	random := opts.Rand
	if random == nil {
		random = rand.Intn
	}
	return &tarotPlugin{random: random, deck: tarotDeck, card: tarotCardHTML()}
}

func (p *tarotPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           TarotPluginID,
		Version:      TarotVersion,
		Priority:     TarotPriority,
		Description:  "塔罗牌占卜",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender},
	}
}

func (p *tarotPlugin) Register(router sdk.Router) error {
	for _, rule := range []struct {
		id          string
		pattern     string
		description string
		mode        string
	}{
		{"logier.tarot.single", tarotSinglePattern, "单张塔罗牌", tarotModeSingle},
		{"logier.tarot.three", tarotThreePattern, "三张塔罗牌阵", tarotModeThree},
		{"logier.tarot.rainbow", tarotRainbowPattern, "彩虹塔罗牌", tarotModeRainbow},
	} {
		mode := rule.mode
		if err := router.Rule(sdk.Rule{ID: rule.id, Event: "message", Pattern: rule.pattern, Description: rule.description},
			func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
				return p.handle(ctx, c, mode)
			}); err != nil {
			return err
		}
	}
	return nil
}

func (p *tarotPlugin) Start(context.Context) error { return nil }

func (p *tarotPlugin) Stop(context.Context) error { return nil }

func (p *tarotPlugin) handle(ctx context.Context, c *sdk.Context, mode string) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !tarotEnabled(c.Config) {
		return sdk.Next, nil
	}
	if !tarotMessageAllowed(c.Event) {
		return sdk.Next, nil
	}

	question := tarotQuestion(c.Event)
	var draws []tarotDraw
	switch mode {
	case tarotModeThree:
		three, ok := p.drawThree()
		if !ok {
			return sdk.Next, nil
		}
		draws = three
	case tarotModeRainbow:
		draw, ok := p.drawOne(tarotMajorArcanaCount)
		if !ok {
			return sdk.Next, nil
		}
		draws = []tarotDraw{draw}
	default:
		draw, ok := p.drawOne(len(p.deck))
		if !ok {
			return sdk.Next, nil
		}
		draws = []tarotDraw{draw}
	}

	pages := make([]tarotCardData, 0, len(draws))
	for index, draw := range draws {
		pageQuestion := ""
		if index == 0 {
			pageQuestion = question
		}
		pages = append(pages, tarotPageData(mode, draw, pageQuestion, index, len(draws)))
	}
	return p.replyPages(ctx, c, pages, tarotTextFor(mode, draws, question, ""))
}

// tarotMessageAllowed accept only a real group/private message from another
// user. The pattern already requires a message post type; this guard keeps the
// group id and self-message rules identical to the other offline slices.
func tarotMessageAllowed(evt *sdk.Event) bool {
	if evt == nil || evt.PostType != "message" {
		return false
	}
	if evt.MessageType != "group" && evt.MessageType != "private" {
		return false
	}
	if evt.UserID <= 0 || evt.SelfID <= 0 || evt.UserID == evt.SelfID {
		return false
	}
	if evt.MessageType == "group" && evt.GroupID <= 0 {
		return false
	}
	return true
}

// drawOne picks a card from the first limit entries of the sorted deck, then
// decides the orientation with an independent random step. Rainbow uses
// limit 22, single uses 78.
func (p *tarotPlugin) drawOne(limit int) (tarotDraw, bool) {
	if len(p.deck) == 0 || limit <= 0 || limit > len(p.deck) {
		return tarotDraw{}, false
	}
	card := p.deck[tarotBoundedIndex(limit, p.random(limit))]
	return tarotDraw{Card: card, Up: tarotBoundedIndex(2, p.random(2)) == 0}, true
}

// drawThree samples three distinct cards without replacement using a partial
// Fisher-Yates shuffle, then decides each orientation independently. The
// selection never retries on a duplicate, so an injected zero cannot loop
// forever; it simply walks 0,1,2.
func (p *tarotPlugin) drawThree() ([]tarotDraw, bool) {
	if len(p.deck) < tarotThreeCount {
		return nil, false
	}
	indices := make([]int, len(p.deck))
	for index := range indices {
		indices[index] = index
	}
	for step := 0; step < tarotThreeCount; step++ {
		remaining := len(indices) - step
		swap := step + tarotBoundedIndex(remaining, p.random(remaining))
		indices[step], indices[swap] = indices[swap], indices[step]
	}
	draws := make([]tarotDraw, tarotThreeCount)
	for index := 0; index < tarotThreeCount; index++ {
		draws[index] = tarotDraw{
			Card: p.deck[indices[index]],
			Up:   tarotBoundedIndex(2, p.random(2)) == 0,
		}
	}
	return draws, true
}

// tarotBoundedIndex maps an injected value into [0, n). It never calls abs:
// on a two's-complement int, abs(math.MinInt) overflows to itself, so the
// conversion to int64 and a correcting modulo is the only safe path.
func tarotBoundedIndex(n, value int) int {
	if n <= 0 {
		return 0
	}
	remainder := int(int64(value) % int64(n))
	if remainder < 0 {
		remainder += n
	}
	return remainder
}

type tarotCardData struct {
	Mode        string
	Header      string
	HeaderRight string
	PageLabel   string
	Number      string
	NameCN      string
	NameEN      string
	Suit        string
	Orientation string
	Meaning     string
	Description string
	Question    string
	HasQuestion bool
	ReadingNote string
	Notice      string
	Height      int
	Hue         int
	Rainbow     bool
	BrandCSS    template.CSS
	BrandFooter template.HTML
}

// tarotCardDataOf builds the single-card page used by the unit tests and the
// normal single draw. Meaning and description are selected from the same `up`
// flag so an upright badge can never be paired with reversed text.
func tarotCardDataOf(evt *sdk.Event, card tarotCard, up bool) tarotCardData {
	return tarotPageData(tarotModeSingle, tarotDraw{Card: card, Up: up}, tarotQuestion(evt), 0, 1)
}

// tarotPageData binds one draw to one page. `page`/`pages` label the three-card
// pages; the question appears on page one only. Height is a conservative upper
// bound and is checked against every card and orientation in tests.
func tarotPageData(mode string, draw tarotDraw, question string, page, pages int) tarotCardData {
	data := tarotCardData{
		Mode:        mode,
		Number:      strconv.Itoa(draw.Card.ID),
		NameCN:      draw.Card.NameCN,
		NameEN:      draw.Card.NameEN,
		Suit:        tarotSuitLabel(draw.Card.Suit),
		Orientation: draw.Card.orientation(draw.Up),
		Meaning:     draw.Card.meaning(draw.Up),
		Description: draw.Card.description(draw.Up),
		Question:    question,
		HasQuestion: question != "",
		Notice:      tarotOfflineNotice,
		Height:      tarotPageHeight(draw.Card.description(draw.Up), question, false),
		BrandCSS:    template.CSS(pluginkit.BrandWatermarkCSS),
		BrandFooter: template.HTML(pluginkit.BrandWatermarkHTML()),
	}
	switch mode {
	case tarotModeThree:
		data.Header = "三牌占卜"
		data.HeaderRight = fmt.Sprintf("THREE CARD · %d/%d", page+1, pages)
		data.PageLabel = fmt.Sprintf("第 %d/%d 张", page+1, pages)
		data.ReadingNote = tarotReadingNote
		data.Height = tarotPageHeight(draw.Card.description(draw.Up), question, true)
	case tarotModeRainbow:
		data.Header = "彩虹塔罗"
		data.HeaderRight = "RAINBOW · 0–21"
		// The eyebrow already prints the suit, so repeating 大阿尔卡那 here
		// would read "大阿尔卡那 · 大阿尔卡那". 彩虹牌 names the mode instead.
		data.PageLabel = "彩虹牌"
		data.Rainbow = true
		data.Hue = tarotRainbowHue(draw.Card.ID)
		data.Height = tarotPageHeight(draw.Card.description(draw.Up), question, false)
	default:
		data.Header = "离线塔罗"
		data.HeaderRight = "OFFLINE TAROT"
		data.PageLabel = "单牌"
	}
	return data
}

func tarotSuitLabel(suit string) string {
	switch suit {
	case "MajorArcana":
		return "大阿尔卡那"
	case "Swords":
		return "宝剑"
	case "Wands":
		return "权杖"
	case "Cups":
		return "圣杯"
	case "Pentacles":
		return "星币"
	default:
		return suit
	}
}

// tarotRainbowHue spaces the 22 major arcana across the hue circle. The value
// is numeric and flows into inline CSS only.
func tarotRainbowHue(id int) int {
	return (id*16 + 8) % 360
}

// tarotQuestion joins text segments, removes any tarot command prefix, flattens
// all whitespace to one line and truncates to tarotMaxQuestionRunes. A
// truncated summary ends with an explicit ellipsis; it is never persisted or
// sent to a network service.
func tarotQuestion(evt *sdk.Event) string {
	if evt == nil {
		return ""
	}
	var builder strings.Builder
	for _, segment := range evt.Message {
		if segment.Type != "text" {
			continue
		}
		if value, ok := segment.Data["text"].(string); ok {
			builder.WriteString(value)
		}
	}
	text := strings.TrimSpace(builder.String())
	if loc := tarotCommandPattern.FindStringIndex(text); loc != nil && loc[0] == 0 {
		text = strings.TrimSpace(text[loc[1]:])
	}
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) > tarotMaxQuestionRunes {
		return string(runes[:tarotMaxQuestionRunes]) + "…"
	}
	return text
}

// tarotPageHeight is a conservative upper bound: base chrome plus one row per
// estimated wrapped line plus the three-card reading note. Tests prove no
// embedded card reaches the cap, so the clamp can never hide a description.
func tarotPageHeight(description, question string, readingNote bool) int {
	height := tarotHeightBase + tarotParagraphLines(description, tarotDescChars)*tarotHeightPerRow
	if question != "" {
		height += 50 + tarotParagraphLines(question, tarotQuestionChars)*20
	}
	if readingNote {
		height += tarotNoteHeight + tarotParagraphLines(tarotReadingNote, 24)*18
	}
	if height < tarotMinHeight {
		height = tarotMinHeight
	}
	if height > tarotMaxHeight {
		height = tarotMaxHeight
	}
	return height
}

// tarotParagraphLines estimates the wrapped rows of normalized text. The
// estimate is deliberately pessimistic (32 CJK runes per row at 13px on a
// 576px inner width), so a card that passes the geometry check has real slack
// instead of a line clamp.
func tarotParagraphLines(text string, charsPerLine int) int {
	text = tarotNormalizeText(text)
	if text == "" {
		return 1
	}
	lines := 0
	for _, paragraph := range strings.Split(text, "\n") {
		runes := len([]rune(paragraph))
		if runes == 0 {
			lines++
			continue
		}
		lines += (runes + charsPerLine - 1) / charsPerLine
	}
	if lines == 0 {
		return 1
	}
	return lines
}

// tarotNormalizeText converts the upstream \r\r paragraph markers into real
// newlines for pre-wrap rendering. The embedded file stays byte-identical; only
// the display copy is normalized.
func tarotNormalizeText(raw string) string {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.TrimSpace(text)
}

// replyPages renders every page before sending the first one. A failure on any
// page falls back to one complete text result instead of leaving a partial
// reading already delivered. Groups get one At on the first page only.
func (p *tarotPlugin) replyPages(ctx context.Context, c *sdk.Context, pages []tarotCardData, fallback string) (sdk.Result, error) {
	if len(pages) == 0 || c.Render == nil {
		return p.replyText(ctx, c, fallback)
	}
	images := make([][]byte, 0, len(pages))
	for _, data := range pages {
		html, err := p.card.Render(data)
		if err != nil {
			return p.replyText(ctx, c, fallback)
		}
		outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
			HTML: html,
			Options: sdk.RenderOptions{
				Width: tarotCardWidth, Height: data.Height, DeviceScaleFactor: 2,
				WaitUntil: sdk.WaitDocumentStable, WaitSelector: "#ready",
			},
		})
		if outcome.Image == nil {
			return p.replyText(ctx, c, tarotAppendNote(fallback, outcome.Text))
		}
		images = append(images, outcome.Image.Data)
	}
	for index, image := range images {
		segments := []sdk.Segment{sdk.ImagePNG(image)}
		if index == 0 {
			segments = cardSegments(c.Event, sdk.ImagePNG(image))
		}
		if _, err := c.Reply(ctx, segments...); err != nil {
			return sdk.Stop, err
		}
	}
	return sdk.Stop, nil
}

func (p *tarotPlugin) replyText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	_, err := c.Reply(ctx, cardSegments(c.Event, sdk.Text(text))...)
	return sdk.Stop, err
}

// tarotAppendNote adds the SDK render note to an already complete text result.
func tarotAppendNote(text, note string) string {
	trimmed := strings.TrimSpace(note)
	if trimmed == "" {
		return text
	}
	return text + "\n（" + trimmed + "）"
}

// tarotTextFor is the complete readable result used when rendering is
// unavailable or over budget. It repeats every card field shown on the images.
func tarotTextFor(mode string, draws []tarotDraw, question string, note string) string {
	var builder strings.Builder
	switch mode {
	case tarotModeThree:
		fmt.Fprintf(&builder, "【塔罗牌】三牌占卜（共 %d 张）\n", len(draws))
	case tarotModeRainbow:
		builder.WriteString("【塔罗牌】彩虹塔罗（大阿尔卡那 0–21）\n")
	default:
		builder.WriteString("【塔罗牌】离线单牌\n")
	}
	if question != "" {
		fmt.Fprintf(&builder, "问题摘要：“%s”\n", question)
	}
	for index, draw := range draws {
		label := fmt.Sprintf("第%s位", strconv.Itoa(draw.Card.ID))
		if mode == tarotModeThree {
			label = fmt.Sprintf("第%d张 %s", index+1, label)
		}
		fmt.Fprintf(&builder, "%s %s（%s）\n朝向：%s\n牌义：%s\n描述：%s\n",
			label, draw.Card.NameCN, draw.Card.NameEN, draw.Card.orientation(draw.Up),
			draw.Card.meaning(draw.Up), draw.Card.description(draw.Up))
	}
	if mode == tarotModeThree {
		fmt.Fprintf(&builder, "%s\n", tarotReadingNote)
	}
	builder.WriteString(tarotOfflineNotice)
	if trimmed := strings.TrimSpace(note); trimmed != "" {
		fmt.Fprintf(&builder, "\n（%s）", trimmed)
	}
	return builder.String()
}

func tarotEnabled(view sdk.ConfigView) bool {
	if view == nil {
		return true
	}
	raw, ok := view.Get("enabled")
	if !ok {
		return true
	}
	var enabled bool
	if err := json.Unmarshal(raw, &enabled); err != nil {
		return true
	}
	return enabled
}
