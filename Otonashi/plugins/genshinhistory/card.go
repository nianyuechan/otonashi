package genshinhistory

import (
	"context"
	_ "embed"
	"fmt"
	"html/template"
	"math"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// Geometry constants mirror assets/card.html exactly. Every vertical size is
// derived from the content so the viewport height never clips a paragraph or
// leaves a large blank gap below the footer.
const (
	cardWidth  = 760
	cardScale  = 2
	cardMargin = 24

	glassBorderTotal = 2 // 1 px per side
	glassPadTop      = 26
	glassPadBottom   = 22
	glassPadX        = 30
	glassContentW    = cardWidth - 2*cardMargin - glassBorderTotal - 2*glassPadX // 650

	headKickerHeight = 24
	headKickerGap    = 10 // .title margin-top
	headTitleLine    = 36 // 28 px font, 36 px line-height
	headTitleSize    = 28.0
	headTitleMetaGap = 8
	headMetaHeight   = 18
	headIconSize     = 88
	headIconGap      = 16
	headGap          = 18 // .sections margin-top

	sectionPadTop     = 16
	sectionPadBottom  = 16
	sectionPadX       = 20
	sectionBorderTot  = 2
	sectionContentW   = glassContentW - 2*sectionPadX - sectionBorderTot // 608
	sectionHeadingLn  = 24
	sectionHeadingFnt = 16.0
	sectionHeadingGap = 8 // heading margin-bottom and paragraph gap
	sectionParaLine   = 25
	sectionParaFont   = 14.0
	sectionParaGap    = 8
	sectionGap        = 12

	excerptGap       = 14
	excerptPadTop    = 10
	excerptPadBottom = 10
	excerptBorderTot = 2
	excerptLine      = 22

	sourceGap  = 16
	sourceLine = 18

	footerGap  = 16
	footerLine = 18

	cardSafetyMargin = 8
)

const (
	cardKicker     = "MIYOUSHE · OBC"
	cardMeta       = "原神 · 观测枢词条"
	cardSource     = "资料来源 · 米游社观测枢"
	cardFooterLeft = "OTONASHI · 音无"
	cardFooterRgt  = "GENSHIN · LORE"
	cardExcerpt    = "节选，完整词条见米游社观测枢"
)

//go:embed assets/card.html
var cardHTML string

var cardTemplate, cardTemplateErr = sdk.ParseHTMLTemplate("genshinhistory.card", cardHTML)

type cardSectionView struct {
	Heading    string
	Paragraphs []string
}

type cardView struct {
	Category    string
	Title       string
	Meta        string
	IconURI     template.URL
	HasIcon     bool
	Sections    []cardSectionView
	Truncated   bool
	SourceLabel string
	SourceMeta  string
	FooterLeft  string
	FooterRight string

	TitleLines int
	Height     int
}

func imageDataURI(data []byte, maxWidth int) (string, error) {
	return pluginkit.ImageDataURI(data, maxWidth)
}

// validDataURI accepts only strict base64 image data URIs; the template then
// receives it as template.URL so html/template keeps an inline icon intact.
func validDataURI(uri string) bool {
	if len(uri) == 0 || len(uri) > 2<<20 {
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

// displayUnits estimates rendered text width in em units: ASCII glyphs count as
// roughly half width, CJK and full-width characters as one.
func displayUnits(text string) float64 {
	units := 0.0
	for _, r := range text {
		switch {
		case r <= 0x20:
			units += 0.32
		case r < 0x7f:
			units += 0.56
		default:
			units += 1.0
		}
	}
	return units
}

func estimateLines(text string, fontSize, width float64) int {
	units := displayUnits(strings.TrimSpace(text))
	if units <= 0 {
		return 1
	}
	capacity := width / fontSize
	if capacity <= 0 {
		return 1
	}
	return int(math.Ceil(units / capacity))
}

func titleLinesFor(title string, hasIcon bool) int {
	width := float64(glassContentW)
	if hasIcon {
		width -= headIconGap + headIconSize
	}
	lines := estimateLines(title, headTitleSize, width)
	if lines < 1 {
		lines = 1
	}
	if lines > 2 {
		lines = 2
	}
	return lines
}

func buildCardView(item *entry) cardView {
	title := strings.TrimSpace(item.Title)
	if title == "" {
		title = strings.TrimSpace(item.Keyword)
	}
	if title == "" {
		title = "原史词条"
	}
	category := strings.TrimSpace(item.Category)
	if category == "" {
		category = "词条"
	}
	iconURI := strings.TrimSpace(item.IconURI)
	hasIcon := validDataURI(iconURI)

	sections := make([]cardSectionView, 0, len(item.Sections))
	for _, part := range item.Sections {
		paragraphs := make([]string, 0, len(part.Paragraphs))
		for _, paragraph := range part.Paragraphs {
			if trimmed := strings.TrimSpace(paragraph); trimmed != "" {
				paragraphs = append(paragraphs, trimmed)
			}
		}
		if len(paragraphs) == 0 {
			continue
		}
		sections = append(sections, cardSectionView{Heading: strings.TrimSpace(part.Heading), Paragraphs: paragraphs})
	}

	sourceMeta := "OBC"
	if id := strings.TrimSpace(item.ContentID); id != "" {
		sourceMeta = "OBC · #" + id
	}
	view := cardView{
		Category:    category,
		Title:       title,
		Meta:        cardMeta,
		HasIcon:     hasIcon,
		Sections:    sections,
		Truncated:   item.Truncated,
		SourceLabel: cardSource,
		SourceMeta:  sourceMeta,
		FooterLeft:  cardFooterLeft,
		FooterRight: cardFooterRgt,
	}
	if hasIcon {
		view.IconURI = template.URL(iconURI)
	}
	view.TitleLines = titleLinesFor(title, hasIcon)
	view.Height = cardHeight(view)
	return view
}

func cardHeight(view cardView) int {
	headerText := headKickerHeight + headKickerGap + view.TitleLines*headTitleLine + headTitleMetaGap + headMetaHeight
	header := headerText
	if view.HasIcon && headIconSize > header {
		header = headIconSize
	}

	sectionsHeight := 0
	for index, part := range view.Sections {
		if index > 0 {
			sectionsHeight += sectionGap
		}
		height := sectionPadTop + sectionPadBottom + sectionBorderTot
		if part.Heading != "" {
			height += estimateLines(part.Heading, sectionHeadingFnt, sectionContentW)*sectionHeadingLn + sectionHeadingGap
		}
		for paragraphIndex, paragraph := range part.Paragraphs {
			if paragraphIndex > 0 {
				height += sectionParaGap
			}
			height += estimateLines(paragraph, sectionParaFont, sectionContentW) * sectionParaLine
		}
		sectionsHeight += height
	}

	total := 2*cardMargin + glassBorderTotal + glassPadTop + glassPadBottom +
		header + headGap + sectionsHeight
	if view.Truncated {
		total += excerptGap + excerptPadTop + excerptPadBottom + excerptBorderTot + excerptLine
	}
	total += sourceGap + sourceLine + footerGap + footerLine + cardSafetyMargin
	return total
}

func fallbackText(item *entry) string {
	title := strings.TrimSpace(item.Title)
	if title == "" {
		title = strings.TrimSpace(item.Keyword)
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "【原史 · %s】\n", title)
	if summary := item.summary(fallbackSummaryRunes); summary != "" {
		builder.WriteString(summary)
		builder.WriteByte('\n')
	}
	if item.Truncated {
		builder.WriteString("节选，完整词条见米游社观测枢。\n")
	}
	builder.WriteString("来源：米游社观测枢\n")
	if item.Link != "" {
		builder.WriteString("完整词条：" + item.Link)
	} else {
		builder.WriteString("完整词条：bbs.mihoyo.com/ys/obc")
	}
	return strings.TrimRight(builder.String(), "\n")
}

func (p *plugin) replyCard(ctx context.Context, c *sdk.Context, item *entry, fallback string) (sdk.Result, error) {
	if cardTemplateErr != nil || cardTemplate == nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	view := buildCardView(item)
	page, err := cardTemplate.Render(view)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: page,
		Options: sdk.RenderOptions{
			Width:             cardWidth,
			Height:            view.Height,
			DeviceScaleFactor: cardScale,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			OmitBackground:    true,
			CaptureSelector:   ".card",
		},
	})
	if outcome.Image == nil || len(outcome.Image.Data) == 0 {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	segment, err := pluginkit.CompressCardTo(outcome.Image.Data, pluginkit.MaxCardBytes)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	if _, err := c.Reply(ctx, segment); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}
