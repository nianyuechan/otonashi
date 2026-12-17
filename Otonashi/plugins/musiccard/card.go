package musiccard

import (
	"context"
	_ "embed"
	"encoding/base64"
	"fmt"
	"html/template"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	cardWidth        = 760
	cardScale        = 2
	cardMargin       = 24
	glassBorder      = 2
	glassPadTop      = 24
	glassPadBottom   = 20
	coverSize        = 160
	mainGap          = 20
	titleLineHeight  = 36
	titleFontSize    = 26
	titleMaxWidth    = 470
	titleMaxLines    = 3
	lyricMarginTop   = 16
	lyricBorder      = 2
	lyricPadVertical = 28
	lyricLineHeight  = 24
	footerMarginTop  = 16
	footerHeight     = 16
	cardSafety       = 12

	cardFooterLeft = "Otonashi · 音乐卡片解析"
)

//go:embed assets/card.html
var cardHTML string

var cardTemplate, cardTemplateErr = sdk.ParseHTMLTemplate("musiccard.card", cardHTML)

// trackMeta is the immutable resolved metadata for one track. Cache and
// singleflight share the pointer; callers only read it.
type trackMeta struct {
	Platform     string
	ID           string
	Mid          string
	URL          string
	SourceDomain string
	Title        string
	Artist       string
	Album        string
	DurationMS   int64
	CoverURL     string
	CoverData    []byte
	CoverMIME    string
	Lyrics       []string
}

type cardView struct {
	Height        int
	Title         string
	TitleLines    int
	Artist        string
	Album         string
	DurationLabel string
	PlatformBadge string
	PlatformClass string
	CoverURI      template.URL
	Lyrics        []string
	SourceDomain  string
	FooterLeft    string
}

func displayText(raw string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
}

func titleLineCount(text string, fontSize, maxWidth float64, maxLines int) int {
	if maxLines < 1 {
		return 1
	}
	lines := 1
	width := 0.0
	for _, r := range text {
		if r == '\n' {
			lines++
			width = 0
			if lines >= maxLines {
				return maxLines
			}
			continue
		}
		glyph := fontSize
		switch {
		case r == ' ' || r == '\t':
			glyph = fontSize * 0.28
		case r < 128:
			glyph = fontSize * 0.56
		}
		if width > 0 && width+glyph > maxWidth {
			lines++
			width = 0
			if lines >= maxLines {
				return maxLines
			}
		}
		width += glyph
	}
	if lines > maxLines {
		return maxLines
	}
	if lines < 1 {
		return 1
	}
	return lines
}

func cardHeight(titleLines, lyricLines int) int {
	if titleLines < 1 {
		titleLines = 1
	}
	if titleLines > titleMaxLines {
		titleLines = titleMaxLines
	}
	if lyricLines < 0 {
		lyricLines = 0
	}
	if lyricLines > maxLyricLines {
		lyricLines = maxLyricLines
	}
	base := 2*cardMargin + glassBorder + glassPadTop + glassPadBottom
	infoHeight := 26 + 10 + titleLines*titleLineHeight + 8 + 22 + 4 + 20
	rowHeight := coverSize
	if infoHeight > rowHeight {
		rowHeight = infoHeight
	}
	lyricHeight := 0
	if lyricLines > 0 {
		lyricHeight = lyricMarginTop + lyricBorder + lyricPadVertical + lyricLines*lyricLineHeight
	}
	footerBlock := footerMarginTop + footerHeight
	return base + rowHeight + lyricHeight + footerBlock + cardSafety
}

func formatDuration(ms int64) string {
	if ms <= 0 {
		return "时长未知"
	}
	totalSeconds := ms / 1000
	hours := totalSeconds / 3600
	minutes := (totalSeconds % 3600) / 60
	seconds := totalSeconds % 60
	if hours > 0 {
		return fmt.Sprintf("时长 %d:%02d:%02d", hours, minutes, seconds)
	}
	return fmt.Sprintf("时长 %02d:%02d", minutes, seconds)
}

func coverDataURI(meta *trackMeta) template.URL {
	if meta == nil || len(meta.CoverData) == 0 {
		return ""
	}
	media := meta.CoverMIME
	if media != "image/png" && media != "image/jpeg" && media != "image/webp" {
		return ""
	}
	return template.URL("data:" + media + ";base64," + base64.StdEncoding.EncodeToString(meta.CoverData))
}

func buildCardView(meta *trackMeta, cfg Config) cardView {
	if meta == nil {
		meta = &trackMeta{}
	}
	title := displayText(meta.Title)
	if title == "" {
		title = "未知歌曲"
	}
	artist := displayText(meta.Artist)
	if artist == "" {
		artist = "未知歌手"
	}
	album := displayText(meta.Album)
	if album == "" {
		album = "未知专辑"
	}
	lyrics := make([]string, 0, maxLyricLines)
	if cfg.ShowLyric {
		for _, line := range meta.Lyrics {
			line = displayText(line)
			if line == "" {
				continue
			}
			lyrics = append(lyrics, line)
			if len(lyrics) >= maxLyricLines {
				break
			}
		}
	}
	lines := titleLineCount(title, titleFontSize, titleMaxWidth, titleMaxLines)
	platform := meta.Platform
	platformClass := "netease"
	if platform == PlatformQQ {
		platformClass = "qq"
	}
	sourceDomain := meta.SourceDomain
	if sourceDomain == "" {
		sourceDomain = platformSourceDomain(platform)
	}
	return cardView{
		Height:        cardHeight(lines, len(lyrics)),
		Title:         title,
		TitleLines:    lines,
		Artist:        artist,
		Album:         album,
		DurationLabel: formatDuration(meta.DurationMS),
		PlatformBadge: platformBadge(platform),
		PlatformClass: platformClass,
		CoverURI:      coverDataURI(meta),
		Lyrics:        lyrics,
		SourceDomain:  sourceDomain,
		FooterLeft:    cardFooterLeft,
	}
}

func fallbackText(meta *trackMeta, cfg Config) string {
	if meta == nil {
		meta = &trackMeta{}
	}
	title := displayText(meta.Title)
	if title == "" {
		title = "未知歌曲"
	}
	artist := displayText(meta.Artist)
	if artist == "" {
		artist = "未知歌手"
	}
	album := displayText(meta.Album)
	if album == "" {
		album = "未知专辑"
	}
	var builder strings.Builder
	builder.WriteString("【" + platformLabel(meta.Platform) + "】" + title + "\n")
	builder.WriteString("歌手：" + artist + "\n")
	builder.WriteString("专辑：" + album + " · " + formatDuration(meta.DurationMS))
	if cfg.ShowLyric && len(meta.Lyrics) > 0 {
		builder.WriteString("\n歌词：")
		count := 0
		for _, line := range meta.Lyrics {
			line = displayText(line)
			if line == "" {
				continue
			}
			builder.WriteString("\n「" + line + "」")
			count++
			if count >= maxLyricLines {
				break
			}
		}
	}
	if url := strings.TrimSpace(meta.URL); url != "" {
		builder.WriteString("\n链接：" + url)
	}
	return builder.String()
}

func (p *plugin) sendCard(ctx context.Context, c *sdk.Context, view cardView, fallback string) (sdk.Result, error) {
	if cardTemplateErr != nil || cardTemplate == nil || c == nil || c.Render == nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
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
