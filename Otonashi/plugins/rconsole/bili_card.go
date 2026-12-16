package rconsole

import (
	"math"
	"strings"
	"unicode/utf8"
)

// bili_card.go owns the measured geometry of the Bilibili crystal-glass video
// card rendered by card.html. The card uses a fixed 760 px canvas, a 16:8.2
// cover frame, an auto-wrapping title, a wrapping meta row, an optional
// four-line description card, an optional single-row stats strip and an
// unframed footer. Every constant mirrors one declaration in card.html, so
// the viewport handed to go-render matches the laid-out card and neither clips
// the footer nor leaves a transparent strip that turns dark after JPEG
// compression.
const (
	biliCardBorder       = 1.0
	biliCoverWrapPadding = 14.0
	biliCoverAspectW     = 16.0
	biliCoverAspectH     = 8.2
	biliCardBodyPadTop   = 20.0
	biliCardBodyPadBot   = 18.0
	biliCardBodyPadX     = 24.0
	biliCardStackGap     = 14.0
	biliHeaderBlockGap   = 9.0

	biliTitleFontSize = 26.0
	// Chromium snaps the 26px * 1.32 line box to its 1/64 px layout unit.
	biliTitleLineHeight = 34.3125

	biliMetaFontSize     = 13.0
	biliMetaTextLine     = 17.0
	biliMetaRowGap       = 6.0
	biliMetaColumnGap    = 9.0
	biliMetaPillPadY     = 3.0
	biliMetaPillPadLeft  = 5.0
	biliMetaPillPadRight = 10.0
	biliMetaPillBorder   = 1.0
	biliMetaPillTagGap   = 6.0
	biliMetaTagFontSize  = 10.0
	biliMetaTagPadX      = 6.0
	biliMetaTagPadY      = 1.0
	biliMetaSepWidth     = 4.5

	biliDescBorder      = 1.0
	biliDescLeftBorder  = 3.5
	biliDescPadX        = 16.0
	biliDescPadY        = 13.0
	biliDescGap         = 5.0
	biliDescFontSize    = 15.0
	biliDescLineHeight  = 24.0
	biliDescMaxLines    = 4
	biliDescLabelHeight = 15.0

	biliStatsBorder     = 1.0
	biliStatCellPadY    = 10.0
	biliStatValFontSize = 16.0
	biliStatValLine     = 20.0
	biliStatGap         = 3.0
	biliStatHeadSize    = 11.0
	biliStatHeadLine    = 15.0
	biliStatIconSize    = 12.0

	biliFooterBorderTop = 1.0
	biliFooterPadTop    = 11.0
	biliFooterFontSize  = 11.5
	biliFooterLine      = 15.0
	biliFooterIconSize  = 14.0
)

var (
	biliCardInnerWidth   = float64(760) - 2*biliCardBorder
	biliCardContentWidth = biliCardInnerWidth - 2*biliCardBodyPadX
	biliCoverFrameWidth  = biliCardInnerWidth - 2*biliCoverWrapPadding
	biliDescTextWidth    = biliCardContentWidth - (biliDescLeftBorder + biliDescBorder) - 2*biliDescPadX
)

// biliCardLayout is the measured content of one Bilibili card. MetaHeight is
// zero when the meta row is not rendered; HasMeta distinguishes an absent row
// from a degenerate one.
type biliCardLayout struct {
	TitleLines int
	HasMeta    bool
	MetaHeight float64
	HasDesc    bool
	DescLines  int
	HasStats   bool
	HasCover   bool
}

// Height returns the viewport height for one Bilibili card.
func (layout biliCardLayout) Height() int {
	height := 2 * biliCardBorder
	if layout.HasCover {
		height += biliCardCoverWrapHeight()
	}
	header := float64(layout.TitleLines) * biliTitleLineHeight
	if layout.HasMeta {
		header += biliHeaderBlockGap + layout.MetaHeight
	}
	children := 1 // header-block
	body := header
	if layout.HasDesc {
		body += biliCardDescCardHeight(layout.DescLines)
		children++
	}
	if layout.HasStats {
		body += biliCardStatsStripHeight()
		children++
	}
	body += biliCardFooterHeight()
	children++ // footer
	body += float64(children-1) * biliCardStackGap
	height += biliCardBodyPadTop + body + biliCardBodyPadBot
	return int(math.Ceil(height))
}

func biliCardCoverFrameHeight() float64 {
	return biliCoverFrameWidth * biliCoverAspectH / biliCoverAspectW
}

func biliCardCoverWrapHeight() float64 {
	return biliCoverWrapPadding + biliCardCoverFrameHeight()
}

func biliCardPillHeight() float64 {
	authorLine := biliMetaTextLine
	tagLine := 13.0 + 2*biliMetaTagPadY
	return 2*biliMetaPillBorder + 2*biliMetaPillPadY + math.Max(authorLine, tagLine)
}

func biliCardPillWidth(author string) float64 {
	// The bold 10px "UP" badge advances about 0.72em per glyph including its
	// 0.04em tracking; measured Chromium pill width for four CJK owner glyphs
	// is 102.14 px.
	tagText := 2 * biliMetaTagFontSize * (0.72 + 0.04)
	tagWidth := tagText + 2*biliMetaTagPadX
	contentWidth := tagWidth + biliMetaPillTagGap + biliCardMetaTextWidth(author, biliMetaFontSize, 0)
	return contentWidth + biliMetaPillPadLeft + biliMetaPillPadRight + 2*biliMetaPillBorder
}

func biliCardMetaTextWidth(text string, fontSize, trackingEm float64) float64 {
	width := biliTextWidth(text, fontSize)
	if trackingEm > 0 {
		width += float64(utf8.RuneCountInString(text)) * fontSize * trackingEm
	}
	return width
}

type biliCardMetaItem struct {
	width  float64
	height float64
}

// biliCardMetaRowHeight simulates the flex-wrap meta row with its 9 px
// column gap and 6 px row gap. It returns false when no meta item renders.
func biliCardMetaRowHeight(data cardData) (float64, bool) {
	items := make([]biliCardMetaItem, 0, 6)
	if author := strings.TrimSpace(data.Author); author != "" {
		items = append(items, biliCardMetaItem{width: biliCardPillWidth(author), height: biliCardPillHeight()})
	}
	if bvid := strings.TrimSpace(data.BVID); bvid != "" {
		items = append(items, biliCardMetaItem{width: biliCardMetaTextWidth(bvid, biliMetaFontSize, 0.01), height: biliMetaTextLine})
	}
	pubDate := strings.TrimSpace(data.PubDate)
	if pubDate != "" {
		if strings.TrimSpace(data.BVID) != "" {
			items = append(items, biliCardMetaItem{width: biliMetaSepWidth, height: biliMetaTextLine})
		}
		items = append(items, biliCardMetaItem{width: biliCardMetaTextWidth(pubDate, biliMetaFontSize, 0.01), height: biliMetaTextLine})
	}
	webOnline := strings.TrimSpace(data.WebOnline)
	if webOnline != "" {
		if strings.TrimSpace(data.BVID) != "" || pubDate != "" {
			items = append(items, biliCardMetaItem{width: biliMetaSepWidth, height: biliMetaTextLine})
		}
		items = append(items, biliCardMetaItem{width: biliCardMetaTextWidth(webOnline, biliMetaFontSize, 0.01), height: biliMetaTextLine})
	}
	if len(items) == 0 {
		return 0, false
	}
	return biliMetaRowHeight(items)
}

// biliMetaRowHeight simulates one flex-wrap meta row with its 9 px column gap
// and 6 px row gap. Bilibili and Douyin cards share the crystal-glass meta
// layout, so both measure their row through this helper.
func biliMetaRowHeight(items []biliCardMetaItem) (float64, bool) {
	if len(items) == 0 {
		return 0, false
	}
	total := 0.0
	used := 0.0
	lineMax := 0.0
	started := false
	for _, item := range items {
		if started && used+biliMetaColumnGap+item.width > biliCardContentWidth {
			total += lineMax + biliMetaRowGap
			used = item.width
			lineMax = item.height
			continue
		}
		if started {
			used += biliMetaColumnGap + item.width
		} else {
			used = item.width
			started = true
		}
		if item.height > lineMax {
			lineMax = item.height
		}
	}
	total += lineMax
	return total, true
}

func biliCardDescCardHeight(lines int) float64 {
	if lines < 0 {
		lines = 0
	}
	return 2*biliDescBorder + 2*biliDescPadY + biliDescGap + biliDescLabelHeight + float64(lines)*biliDescLineHeight
}

func biliCardStatsStripHeight() float64 {
	headLine := math.Max(biliStatHeadLine, biliStatIconSize)
	cell := 2*biliStatCellPadY + biliStatValLine + biliStatGap + headLine
	return 2*biliStatsBorder + cell
}

func biliCardFooterHeight() float64 {
	return biliFooterBorderTop + biliFooterPadTop + math.Max(biliFooterLine, biliFooterIconSize)
}

// biliCardTitleLines counts the wrapped title lines. The title has no line
// clamp, and normal white-space collapses newlines into spaces.
func biliCardTitleLines(title string) int {
	normalized := strings.Join(strings.Fields(title), " ")
	if normalized == "" {
		return 1
	}
	lines := biliWrappedLines(normalized, biliTitleFontSize, biliCardContentWidth, 64)
	if lines < 1 {
		return 1
	}
	return lines
}

// biliCardDescLines counts the rendered description lines clamped to four.
func biliCardDescLines(desc string) int {
	normalized := strings.Join(strings.Fields(desc), " ")
	if normalized == "" {
		return 0
	}
	lines := biliWrappedLines(normalized, biliDescFontSize, biliDescTextWidth, biliDescMaxLines)
	if lines < 1 {
		return 1
	}
	return lines
}

func biliCardLayoutFromData(data cardData) biliCardLayout {
	layout := biliCardLayout{
		TitleLines: biliCardTitleLines(data.Title),
		HasDesc:    data.HasDesc,
		HasStats:   len(data.Stats) > 0,
		HasCover:   data.HasCover,
	}
	if layout.HasDesc {
		layout.DescLines = biliCardDescLines(data.Desc)
	}
	if metaHeight, ok := biliCardMetaRowHeight(data); ok {
		layout.HasMeta = true
		layout.MetaHeight = metaHeight
	}
	return layout
}

// biliCardHeight measures the crystal-glass video card viewport. The card
// border, fixed-ratio cover, wrapped title, wrapped meta row, optional
// description card, optional stats strip, footer and every flex gap are part
// of the sum so the screenshot contains the whole card with no spare strip.
func biliCardHeight(data cardData) int {
	return biliCardLayoutFromData(data).Height()
}
