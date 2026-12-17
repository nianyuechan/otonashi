package xianxin

import (
	"context"
	_ "embed"
	"html/template"
	"math"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	detailCardWidth  = 760
	detailCardScale  = 2
	detailCardMargin = 24

	detailRenderTimeout = 10 * time.Second

	detailGlassBorderTotal = 2
	detailGlassPadTop      = 26
	detailGlassPadBottom   = 22
	detailGlassPadX        = 30
	detailGlassContentW    = detailCardWidth - 2*detailCardMargin - detailGlassBorderTotal - 2*detailGlassPadX // 650

	detailHeadKickerHeight = 24
	detailHeadKickerGap    = 10
	detailHeadTitleLine    = 36
	detailHeadTitleFont    = 28.0
	detailHeadMetaGap      = 8
	detailHeadMetaHeight   = 18

	detailImageGapTop      = 16
	detailImageSingleH     = 200
	detailImageGridH       = 160
	detailSectionsGapTop   = 16
	detailSectionPadTop    = 16
	detailSectionPadBottom = 16
	detailSectionPadX      = 20
	detailSectionBorder    = 2
	detailSectionContentW  = detailGlassContentW - 2*detailSectionPadX - detailSectionBorder // 608
	detailSectionHeadingLn = 24
	detailSectionHeadFont  = 16.0
	detailSectionHeadGap   = 8
	detailSectionParaLine  = 25
	detailSectionParaFont  = 14.0
	detailSectionParaGap   = 8
	detailSectionGap       = 12

	detailSourceGap  = 16
	detailSourceLine = 18
	detailFooterGap  = 16
	detailFooterLine = 18
	detailSafety     = 10
)

//go:embed assets/card.html
var detailCardHTML string

var detailCardTemplate, detailCardTemplateErr = sdk.ParseHTMLTemplate("xianxin.detail.card", detailCardHTML)

type detailCardData struct {
	Kicker      string
	Category    string
	Title       string
	Meta        string
	SourceLabel string
	SourceMeta  string
	FooterLeft  string
	FooterRight string
	Images      []template.URL
	SingleImage bool
	Sections    []detailSection
	TitleLines  int
	Height      int
}

func buildDetailCardView(detail *detailPage) detailCardData {
	title := strings.TrimSpace(detail.Title)
	if title == "" {
		title = "未命名条目"
	}
	category := strings.TrimSpace(detail.Category)
	if category == "" {
		category = "米游社"
	}
	metaParts := make([]string, 0, 4)
	if author := strings.TrimSpace(detail.Author); author != "" {
		metaParts = append(metaParts, "作者："+author)
	}
	if source := strings.TrimSpace(detail.Source); source != "" {
		metaParts = append(metaParts, source)
	}
	if published := strings.TrimSpace(detail.Published); published != "" {
		metaParts = append(metaParts, published)
	}
	meta := strings.Join(metaParts, " · ")
	if meta == "" {
		meta = "米游社社区内容"
	}
	kicker := "MIYOUSHE · WIKI"
	sourceLabel := "资料来源 · 米游社观测枢"
	footerRight := "XIANXIN · WIKI"
	if detail.Kind == commandStrategy {
		kicker = "MIYOUSHE · GUIDE"
		sourceLabel = "资料来源 · 米游社攻略"
		footerRight = "XIANXIN · GUIDE"
	}
	images := make([]template.URL, 0, detailMaxImages)
	for _, uri := range detail.ImageURIs {
		if len(images) >= detailMaxImages {
			break
		}
		if validDetailCardURI(uri) {
			images = append(images, template.URL(uri))
		}
	}
	sections := make([]detailSection, 0, len(detail.Sections))
	for _, section := range detail.Sections {
		paragraphs := make([]string, 0, len(section.Paragraphs))
		for _, paragraph := range section.Paragraphs {
			if trimmed := strings.TrimSpace(paragraph); trimmed != "" {
				paragraphs = append(paragraphs, trimmed)
			}
		}
		heading := strings.TrimSpace(section.Heading)
		if heading == "" && len(paragraphs) == 0 {
			continue
		}
		sections = append(sections, detailSection{Heading: heading, Paragraphs: paragraphs})
	}
	sourceMeta := "miyoushe.com"
	if id := extractNumericID(detail.Link); id != "" {
		if detail.Kind == commandStrategy {
			sourceMeta = "攻略原文 · #" + id
		} else {
			sourceMeta = "观测枢 · #" + id
		}
	}
	view := detailCardData{
		Kicker:      kicker,
		Category:    category,
		Title:       title,
		Meta:        meta,
		SourceLabel: sourceLabel,
		SourceMeta:  sourceMeta,
		FooterLeft:  "OTONASHI · 音无",
		FooterRight: footerRight,
		Images:      images,
		SingleImage: len(images) == 1,
		Sections:    sections,
	}
	view.TitleLines = detailTitleLines(title)
	view.Height = detailCardHeight(view)
	return view
}

func validDetailCardURI(uri string) bool {
	const prefix = "data:image/jpeg;base64,"
	if !strings.HasPrefix(uri, prefix) || len(uri) > detailMaxImageURIBytes {
		return false
	}
	payload := uri[len(prefix):]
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

func detailDisplayUnits(text string) float64 {
	units := 0.0
	for _, r := range text {
		switch {
		case r <= 0x20:
			units += 0.32
		case r < 0x7f:
			units += 0.58
		default:
			units += 1.0
		}
	}
	return units
}

func detailEstimateLines(text string, fontSize, width float64) int {
	units := detailDisplayUnits(strings.TrimSpace(text))
	if units <= 0 {
		return 1
	}
	capacity := width / fontSize
	if capacity <= 0 {
		return 1
	}
	lines := int(math.Ceil(units / capacity))
	if lines < 1 {
		lines = 1
	}
	return lines
}

func detailTitleLines(title string) int {
	lines := detailEstimateLines(title, detailHeadTitleFont, detailGlassContentW)
	if lines > 2 {
		lines = 2
	}
	if lines < 1 {
		lines = 1
	}
	return lines
}

func detailCardHeight(view detailCardData) int {
	header := detailHeadKickerHeight + detailHeadKickerGap + view.TitleLines*detailHeadTitleLine
	if strings.TrimSpace(view.Meta) != "" {
		header += detailHeadMetaGap + detailHeadMetaHeight
	}
	imagesHeight := 0
	if len(view.Images) > 0 {
		height := detailImageSingleH
		if len(view.Images) > 1 {
			height = detailImageGridH
		}
		imagesHeight = detailImageGapTop + height
	}
	sectionsHeight := detailSectionsGapTop
	for index, section := range view.Sections {
		if index > 0 {
			sectionsHeight += detailSectionGap
		}
		height := detailSectionPadTop + detailSectionPadBottom + detailSectionBorder
		if heading := strings.TrimSpace(section.Heading); heading != "" {
			height += detailEstimateLines(heading, detailSectionHeadFont, detailSectionContentW)*detailSectionHeadingLn + detailSectionHeadGap
		}
		for paragraphIndex, paragraph := range section.Paragraphs {
			if paragraphIndex > 0 {
				height += detailSectionParaGap
			}
			height += detailEstimateLines(paragraph, detailSectionParaFont, detailSectionContentW) * detailSectionParaLine
		}
		sectionsHeight += height
	}
	total := 2*detailCardMargin + detailGlassBorderTotal + detailGlassPadTop + detailGlassPadBottom +
		header + imagesHeight + sectionsHeight +
		detailSourceGap + detailSourceLine + detailFooterGap + detailFooterLine + detailSafety
	return total
}

func (p *plugin) replyDetailCard(ctx context.Context, c *sdk.Context, kind string, detail *detailPage, fallback string) (sdk.Result, error) {
	if c == nil || c.Render == nil || detail == nil || detail.OverLimit || detailCardTemplateErr != nil || detailCardTemplate == nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	detail.Kind = kind
	view := buildDetailCardView(detail)
	page, err := detailCardTemplate.Render(view)
	if err != nil {
		if p != nil && p.logger != nil {
			p.logger.Debug("xianxin detail card template failed", "stage", "detail_card", "error", err)
		}
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	renderCtx, cancel := context.WithTimeout(ctx, detailRenderTimeout)
	defer cancel()
	outcome := c.Render.RenderWithFallback(renderCtx, sdk.RenderRequest{
		HTML: page,
		Options: sdk.RenderOptions{
			Width:             detailCardWidth,
			Height:            view.Height,
			DeviceScaleFactor: detailCardScale,
			Timeout:           detailRenderTimeout,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			OmitBackground:    true,
			CaptureSelector:   ".card",
		},
	})
	if outcome.Image == nil || len(outcome.Image.Data) == 0 {
		if p != nil && p.logger != nil {
			p.logger.Debug("xianxin detail card render failed, falling back to text", "stage", "detail_card", "error", outcome.Err)
		}
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	segment, err := pluginkit.CompressCardTo(outcome.Image.Data, pluginkit.MaxCardBytes)
	if err != nil {
		if p != nil && p.logger != nil {
			p.logger.Debug("xianxin detail card compression failed, falling back to text", "stage", "detail_card", "error", err)
		}
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	if _, err := c.Reply(ctx, segment); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}
