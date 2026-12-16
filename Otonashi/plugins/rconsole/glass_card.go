package rconsole

import (
	"math"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

// glass_card.go holds the geometry of the Douyin media card that still renders
// as an Otonashi dark glass poster. The Bilibili card moved to the standalone
// crystal-glass layout measured in bili_card.go. Every constant here mirrors
// one declaration in pluginkit.PosterGlassCSS, so a card height computed here
// is the height Chromium actually lays out:
//
//	body padding 24 + container padding 20 vertical / 24 horizontal + cover
//	band (2 px border + image) + header + stats + optional description + footer
//	46 + container padding 20 vertical + body padding 24.
//
// The cover is a bounded band above the data, never a backdrop behind it: a
// video cover carries its own title art and saturated blocks, so text on top
// of it always competes with the numbers. The footer keeps a fixed 14 px gap;
// the card height is exact, so no spare space can push it out of the capture.
const (
	glassBodyPadding       = 24.0
	glassContainerPaddingY = 20.0
	glassContainerPaddingX = 24.0
	glassHeaderBorder      = 2.0
	glassHeaderPaddingY    = 20.0
	glassHeaderPaddingX    = 11.0
	glassTitleFontSize     = 26.0
	glassTitleLineHeight   = 32.0
	glassTitleMaxLines     = 2
	glassSubtitleGap       = 3.0
	glassSubtitleLine      = 17.0
	glassStatsMarginTop    = 18.0
	glassStatHeight        = 69.0
	glassStatGap           = 12.0
	glassFooterHeight      = 46.0
	// glassFooterGap keeps the last block and the footer from touching: the card
	// height is exact, so the footer's margin-top:auto has no free space to use.
	glassFooterGap = 14.0
	// Cover band: its own rounded frame above the header, sized from the real
	// cover aspect ratio and clamped so neither a very wide nor a portrait
	// cover can stretch the card.
	glassCoverBandGap     = 14.0
	glassCoverBandBorder  = 2.0
	glassCoverBandMin     = 180.0
	glassCoverBandMax     = 320.0
	glassCoverBandDefault = 240.0
	// Description block: .usage padding 6 + border 2, one <p> per line at
	// 12px/22px, clamped to two lines by the card template.
	glassDescMarginTop  = 14.0
	glassDescPaddingY   = 12.0
	glassDescBorder     = 2.0
	glassDescFontSize   = 12.0
	glassDescLineHeight = 22.0
	glassDescMaxLines   = 2
	// douyinGlassRenderBudgetMS bounds one 2x glass render in the opt-in live
	// tests. The old scrim cards were 1x and budgeted 200 ms; a 2x capture
	// rasterizes four times the pixels. Measured median is 340-560 ms on this
	// machine, so 800 ms leaves headroom without hiding a real regression.
	douyinGlassRenderBudgetMS = 800
)

// glassContentWidth is the container text column; the header and description
// blocks subtract their own padding and border from it.
var glassContentWidth = float64(pluginkit.PosterGlassWidth) -
	2*glassBodyPadding - 2*glassContainerPaddingX

var glassTextWidth = glassContentWidth - 2*glassHeaderPaddingX - glassHeaderBorder

var glassDescTextWidth = glassContentWidth - 2*glassHeaderPaddingX - glassDescBorder

// glassLayout is one card's measured content. Zero CoverBand or DescLines means
// the block is absent, not zero-height.
type glassLayout struct {
	TitleLines  int
	HasSubtitle bool
	StatRows    int
	CoverBand   int
	DescLines   int
}

// Height returns the viewport height for one glass media card.
func (layout glassLayout) Height() int {
	height := 2*glassBodyPadding + 2*glassContainerPaddingY
	if layout.CoverBand > 0 {
		height += glassCoverBandBorder + float64(layout.CoverBand) + glassCoverBandGap
	}
	height += glassHeaderHeight(layout.TitleLines, layout.HasSubtitle)
	height += glassStatsMarginTop + glassStatsHeight(layout.StatRows)
	if layout.DescLines > 0 {
		height += glassDescMarginTop + glassDescBlockHeight(layout.DescLines)
	}
	height += glassFooterGap + glassFooterHeight
	return int(math.Ceil(height))
}

func glassHeaderHeight(titleLines int, hasSubtitle bool) float64 {
	if titleLines < 1 {
		titleLines = 1
	}
	height := glassHeaderBorder + glassHeaderPaddingY + float64(titleLines)*glassTitleLineHeight
	if hasSubtitle {
		height += glassSubtitleGap + glassSubtitleLine
	}
	return height
}

func glassStatsHeight(rows int) float64 {
	if rows < 1 {
		rows = 1
	}
	return float64(rows)*glassStatHeight + float64(rows-1)*glassStatGap
}

func glassDescBlockHeight(lines int) float64 {
	if lines < 1 {
		lines = 1
	}
	return glassDescBorder + glassDescPaddingY + float64(lines)*glassDescLineHeight
}

// glassTitleLines counts the wrapped title lines inside the header column.
func glassTitleLines(title string) int {
	return biliWrappedLines(title, glassTitleFontSize, glassTextWidth, glassTitleMaxLines)
}

// glassDescLines counts the wrapped description lines inside the usage block.
func glassDescLines(desc string) int {
	return biliWrappedLines(desc, glassDescFontSize, glassDescTextWidth, glassDescMaxLines)
}

// glassCoverBandHeight maps a real cover to the band height: the full container
// width at the cover's own aspect ratio, clamped to the band range. Unknown
// dimensions fall back to the default band.
func glassCoverBandHeight(imgW, imgH int) int {
	if imgW <= 0 || imgH <= 0 {
		return int(glassCoverBandDefault)
	}
	height := glassContentWidth * float64(imgH) / float64(imgW)
	if height < glassCoverBandMin {
		return int(glassCoverBandMin)
	}
	if height > glassCoverBandMax {
		return int(glassCoverBandMax)
	}
	return int(math.Round(height))
}
