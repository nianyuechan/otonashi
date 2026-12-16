package speech

// card.go owns the four card templates, their data models, the height model and
// the single render path shared by every command. Every card also has a完整
// plain-text fallback that is derived from the same data, so a render failure
// never drops the interaction.

import (
	"context"
	"embed"
	"encoding/base64"
	"fmt"
	"html/template"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// The constants below mirror assets/card.css exactly. They are the card's outer
// padding, the glass panel's padding, its three static blocks (head, summary,
// footer) and the height of one repeated row.
const (
	cardWidth = 760
	cardScale = 2

	cardOuterPad    = 24
	cardGlassPad    = 22
	cardGlassFoot   = 18
	cardGlassBorder = 2
	cardHeadH       = 55
	cardSummaryH    = 47
	cardFooterH     = 32

	cardRowHeight   = 56
	cardRowGap      = 6
	cardCellHeight  = 92
	cardGridGap     = 16
	cardGroupHeight = 40
	cardGroupGap    = 8
	cardAchieveRow  = 112
	cardAchieveGap  = 14
	cardEmptyH      = 114
)

//go:embed assets/*.html assets/card.css
var cardAssets embed.FS

type cardSet struct {
	style        string
	board        *sdk.HTMLTemplate
	report       *sdk.HTMLTemplate
	achievements *sdk.HTMLTemplate
	global       *sdk.HTMLTemplate
	help         *sdk.HTMLTemplate
}

// parseCards parses every template once at registration. A malformed template
// fails the plugin instead of producing a broken card on the first command.
func parseCards() (*cardSet, error) {
	style, err := cardAssets.ReadFile("assets/card.css")
	if err != nil {
		return nil, fmt.Errorf("speech: read card style: %w", err)
	}
	set := &cardSet{style: string(style)}
	for _, entry := range []struct {
		name     string
		file     string
		template **sdk.HTMLTemplate
	}{
		{"speech.board", "assets/board.html", &set.board},
		{"speech.report", "assets/report.html", &set.report},
		{"speech.achievements", "assets/achievements.html", &set.achievements},
		{"speech.global", "assets/global.html", &set.global},
	} {
		raw, readErr := cardAssets.ReadFile(entry.file)
		if readErr != nil {
			return nil, fmt.Errorf("speech: read %s: %w", entry.file, readErr)
		}
		parsed, parseErr := sdk.ParseHTMLTemplate(entry.name, string(raw))
		if parseErr != nil {
			return nil, fmt.Errorf("speech: parse %s: %w", entry.file, parseErr)
		}
		*entry.template = parsed
	}
	help, parseErr := sdk.ParseHTMLTemplate("speech.help", pluginkit.PosterCommandHelpHTML)
	if parseErr != nil {
		return nil, fmt.Errorf("speech: parse help template: %w", parseErr)
	}
	set.help = help
	return set, nil
}

// cardStyle returns the shared CSS, or an empty string before Register ran.
func (p *speechPlugin) cardStyle() string {
	if p.cards == nil {
		return ""
	}
	return p.cards.style
}

// template returns one parsed card template, or nil before Register ran so a
// handler still degrades to its text form instead of panicking.
func (p *speechPlugin) template(kind string) *sdk.HTMLTemplate {
	if p.cards == nil {
		return nil
	}
	switch kind {
	case "board":
		return p.cards.board
	case "report":
		return p.cards.report
	case "achievements":
		return p.cards.achievements
	case "help":
		return p.cards.help
	default:
		return p.cards.global
	}
}

// cardModel is the only thing renderCard accepts. Because basePtr has a pointer
// receiver, a value copy cannot satisfy it: a caller that forgets &data fails to
// compile instead of silently rendering a card without its illustration.
type cardModel interface {
	basePtr() *cardBase
}

// cardBase carries the fields every card shares. BackgroundURI is only ever an
// inline data URI produced by the injected provider.
type cardBase struct {
	BackgroundURI string
	Style         template.CSS
	Kicker        string
	Title         string
	Badge         string
	Summary       string
	Footer        string
	Height        int
	Empty         bool
	EmptyText     string
	// GroupAvatar and GroupInitial are only set on single-group cards; every
	// other card renders exactly as before.
	GroupAvatar  template.URL
	GroupInitial string
}

func newCardBase(style, kicker, title, badge, summary, footer string, height int) cardBase {
	return cardBase{
		Style:   template.CSS(style),
		Kicker:  kicker,
		Title:   title,
		Badge:   badge,
		Summary: summary,
		Footer:  footer,
		Height:  height,
	}
}

// HasHero reports a usable inline illustration. It reuses the same whitelist as
// HeroCSS, so the .has-hero class and the injected rule can never disagree.
func (b cardBase) HasHero() bool {
	return validDataURI(strings.TrimSpace(b.BackgroundURI))
}

// HeroCSS is the only dynamic rule injected into a template. The URI is
// re-validated here so a provider bug can never inject CSS.
func (b cardBase) HeroCSS() template.CSS {
	uri := strings.TrimSpace(b.BackgroundURI)
	if !validDataURI(uri) {
		return template.CSS(".hero-bg { background-image: none; }")
	}
	return template.CSS(".hero-bg { background-image: url(\"" + uri + "\"); }")
}

// validDataURI accepts only inline base64 images. The media type is checked
// against a whitelist and the payload against the base64 alphabet, so no
// character that could escape url() or the surrounding rule survives.
func validDataURI(uri string) bool {
	if len(uri) == 0 || len(uri) > 12<<20 {
		return false
	}
	const marker = ";base64,"
	index := strings.Index(uri, marker)
	if index < 0 {
		return false
	}
	switch uri[:index] {
	case "data:image/png", "data:image/jpeg", "data:image/gif", "data:image/webp":
	default:
		return false
	}
	payload := uri[index+len(marker):]
	if payload == "" {
		return false
	}
	for _, r := range payload {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case r == '+', r == '/', r == '=':
		default:
			return false
		}
	}
	return true
}

type boardRow struct {
	Rank    int
	Name    string
	Avatar  template.URL
	Initial string
	Meta    string
	Count   string
	Words   string
	Level   int
	Top     bool
	Self    bool
}

type boardCardData struct {
	cardBase
	Rows []boardRow
}

func (d *boardCardData) basePtr() *cardBase { return &d.cardBase }

type cardCell struct {
	Label string
	Value string
	Unit  string
}

// cardGroupLine is one row of a group list. Avatar and Initial are empty for a
// metric row, so the template never renders an empty avatar box; Meta carries the
// masked group id next to the name.
type cardGroupLine struct {
	Name    string
	Value   string
	Meta    string
	Avatar  template.URL
	Initial string
}

type reportCardData struct {
	cardBase
	Cells  []cardCell
	Groups []cardGroupLine
}

func (d *reportCardData) basePtr() *cardBase { return &d.cardBase }

type achievementItem struct {
	Name     string
	Desc     string
	Tier     string
	TierText string
	Locked   bool
}

type achievementCardData struct {
	cardBase
	Items []achievementItem
}

func (d *achievementCardData) basePtr() *cardBase { return &d.cardBase }

type globalCardData struct {
	cardBase
	Cells  []cardCell
	Groups []cardGroupLine
}

func (d *globalCardData) basePtr() *cardBase { return &d.cardBase }

// cardFixedHeight is everything that does not depend on the repeated content.
func cardFixedHeight() int {
	return 2*cardOuterPad + cardGlassBorder + cardGlassPad + cardGlassFoot + cardHeadH + cardSummaryH + cardFooterH
}

func stackHeight(count, item, gap int) int {
	if count <= 0 {
		return 0
	}
	return count*item + (count-1)*gap
}

func boardCardHeight(rows int) int {
	return cardFixedHeight() + stackHeight(rows, cardRowHeight, cardRowGap)
}

func reportCardHeight(groups int) int {
	return cardFixedHeight() + cardCellHeight + cardGridGap + stackHeight(groups, cardGroupHeight, cardGroupGap)
}

func achievementCardHeight(count int) int {
	if count <= 0 {
		return cardFixedHeight() + cardEmptyH
	}
	rows := (count + 3) / 4
	return cardFixedHeight() + stackHeight(rows, cardAchieveRow, cardAchieveGap)
}

func globalCardHeight(rows int) int {
	return reportCardHeight(rows)
}

// avatarURI embeds one avatar as a data URI and falls back to an empty value so
// the template paints the nickname initial instead.
func avatarURI(image AvatarImage) template.URL {
	if len(image.Data) == 0 {
		return ""
	}
	mime := strings.TrimSpace(image.MIME)
	if !strings.HasPrefix(mime, "image/") {
		mime = "image/png"
	}
	return template.URL("data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(image.Data))
}

// initialOf keeps one printable rune for the avatar placeholder.
func initialOf(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "·"
	}
	for _, r := range trimmed {
		return string(r)
	}
	return "·"
}

// levelOf maps a value onto one of the six discrete bar widths.
func levelOf(value, max uint64) int {
	if max == 0 || value == 0 {
		return 0
	}
	level := int(value * 5 / max)
	if level > 5 {
		level = 5
	}
	return level
}

// formatCount renders an integer with thousands separators.
func formatCount(value uint64) string {
	digits := fmt.Sprintf("%d", value)
	if len(digits) <= 3 {
		return digits
	}
	var builder strings.Builder
	lead := len(digits) % 3
	if lead > 0 {
		builder.WriteString(digits[:lead])
	}
	for index := lead; index < len(digits); index += 3 {
		if builder.Len() > 0 {
			builder.WriteString(",")
		}
		builder.WriteString(digits[index : index+3])
	}
	return builder.String()
}

// renderCard renders one card with the shared options and stores the origin
// receipt for #查看原图. Every failure path replies with the text fallback.
func (p *speechPlugin) renderCard(ctx context.Context, c *sdk.Context, cfg speechConfig, kind string, tmpl *sdk.HTMLTemplate, model cardModel, text string) (sdk.Result, error) {
	if !cfg.UsePicture || c.Render == nil || tmpl == nil || model == nil {
		return p.replyText(ctx, c, cfg, text)
	}
	background := p.cardBackground(ctx, c)
	// The pointer written here is the same value the template receives, which is
	// exactly what the previous value-copy signature broke.
	base := model.basePtr()
	base.BackgroundURI = background.URI
	html, err := tmpl.Render(model)
	if err != nil {
		return p.replyText(ctx, c, cfg, text)
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: html,
		Options: sdk.RenderOptions{
			Width:             cardWidth,
			Height:            base.Height,
			DeviceScaleFactor: cardScale,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			OmitBackground:    true,
			CaptureSelector:   ".card",
		},
	})
	if outcome.Image == nil || len(outcome.Image.Data) == 0 {
		return p.replyText(ctx, c, cfg, text)
	}
	segment, err := pluginkit.CompressCardTo(outcome.Image.Data, pluginkit.MaxCardBytes)
	if err != nil {
		return p.replyText(ctx, c, cfg, text)
	}
	result, err := c.Reply(ctx, segment)
	if err != nil {
		return sdk.Stop, err
	}
	// The receipt keeps the illustration's own bytes, never the screenshot.
	pluginkit.StoreCardOrigin(ctx, c, kind, result.MessageID, background.Original, background.OriginalMIME, background.URI != "")
	return sdk.Stop, nil
}

// replyText sends the fallback text, optionally as a merged forward.
func (p *speechPlugin) replyText(ctx context.Context, c *sdk.Context, cfg speechConfig, text string) (sdk.Result, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		text = "暂时没有可展示的统计数据。"
	}
	if cfg.UseForward {
		if result, err := p.replyForward(ctx, c, text); err == nil {
			return result, nil
		}
	}
	_, err := c.Reply(ctx, sdk.Text(text))
	return sdk.Stop, err
}

// replyForward sends a long text as a merged forward, bounded to five nodes.
func (p *speechPlugin) replyForward(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	chunks := splitText(text, 900, 5)
	if len(chunks) <= 1 {
		return sdk.Stop, errNotForwarded
	}
	nodes := make([]sdk.ForwardNode, 0, len(chunks))
	for _, chunk := range chunks {
		nodes = append(nodes, sdk.ForwardNode{
			Name:    "水群统计",
			UserID:  accountID(c),
			Content: []sdk.Segment{sdk.Text(chunk)},
		})
	}
	if _, err := c.SendForward(ctx, nodes...); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}

var errNotForwarded = fmt.Errorf("speech: nothing to forward")

// splitText cuts on rune boundaries, never inside a line it can avoid.
func splitText(text string, limit, maxParts int) []string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) == 0 {
		return nil
	}
	parts := make([]string, 0, maxParts)
	for len(runes) > 0 && len(parts) < maxParts {
		take := limit
		if take > len(runes) {
			take = len(runes)
		}
		chunk := string(runes[:take])
		if take < len(runes) {
			if index := strings.LastIndex(string(runes[:take]), "\n"); index > limit/3 {
				chunk = string(runes[:index])
				take = len([]rune(chunk))
			}
		}
		parts = append(parts, chunk)
		runes = runes[take:]
	}
	return parts
}
