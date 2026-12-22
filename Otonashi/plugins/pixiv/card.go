package pixiv

import (
	"context"
	_ "embed"
	"fmt"
	"html"
	"html/template"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// Placeholders shared with the crystal-glass media-card family; the fragments
// are injected at init so the card inherits the shared shell, footer and
// motif, including the opt-in cover ambient glow keyed on .has-ambient.
const (
	mediaCardBaseCSSPlaceholder   = "/*__OTONASHI_MEDIA_CARD_BASE_CSS__*/"
	mediaCardFooterCSSPlaceholder = "/*__OTONASHI_MEDIA_CARD_FOOTER_CSS__*/"
	mediaCardMotifPlaceholder     = "<!--__OTONASHI_MEDIA_CARD_MOTIF__-->"

	coverCardMaxWidth   = 640
	maxDisplayTags      = 8
	maxDescriptionRunes = 140
	cardRenderTimeout   = 10 * time.Second
	cardViewportHeight  = 1600
)

//go:embed card.html
var cardHTMLRaw string

var cardHTML = injectMediaCardShared(cardHTMLRaw)

var cardTemplate, cardTemplateErr = sdk.ParseHTMLTemplate("pixiv.card", cardHTML)

func injectMediaCardShared(raw string) string {
	replacer := strings.NewReplacer(
		mediaCardBaseCSSPlaceholder, string(pluginkit.MediaCardBaseCSS()),
		mediaCardFooterCSSPlaceholder, string(pluginkit.MediaCardFooterCSS()),
		mediaCardMotifPlaceholder, string(pluginkit.MediaCardMotifSVG()),
	)
	return replacer.Replace(raw)
}

type cardStat struct {
	Label string
	Value string
}

// cardData feeds card.html. It is intentionally flat so html/template escapes
// every untrusted artwork field with contextual auto-escaping.
type cardData struct {
	Title       string
	Author      string
	PID         string
	PubDate     string
	Tags        []string
	Desc        string
	HasDesc     bool
	Stats       []cardStat
	HasCover    bool
	Cover       template.URL
	IsPortrait  bool
	AIGenerated bool
	PageBadge   string
}

func buildCardData(detail illustBody, pid, coverURI string) cardData {
	title := cleanText(detail.IllustTitle)
	if title == "" {
		title = cleanText(detail.Title)
	}
	if title == "" {
		title = "Pixiv 作品"
	}
	data := cardData{
		Title:   title,
		Author:  cleanText(detail.UserName),
		PID:     pid,
		PubDate: formatPixivDate(detail.CreateDate),
		Tags:    displayTags(detail.Tags.Tags, maxDisplayTags),
		Stats: []cardStat{
			{Label: "浏览", Value: formatCount(detail.ViewCount)},
			{Label: "点赞", Value: formatCount(detail.LikeCount)},
			{Label: "收藏", Value: formatCount(detail.BookmarkCount)},
			{Label: "评论", Value: formatCount(detail.CommentCount)},
		},
		AIGenerated: detail.AIType == 2,
	}
	if desc := cleanDescription(detail.IllustComment, detail.Description); desc != "" {
		data.Desc = desc
		data.HasDesc = true
	}
	if detail.PageCount > 1 {
		data.PageBadge = fmt.Sprintf("1 / %d P", detail.PageCount)
	}
	if coverURI != "" {
		data.Cover = template.URL(coverURI)
		data.HasCover = true
		data.IsPortrait = detail.Height > detail.Width
	}
	return data
}

var htmlTagPattern = regexp.MustCompile(`(?s)<[^>]*>`)

// cleanText collapses control characters and whitespace into one line.
func cleanText(value string) string {
	value = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case r < 0x20 || r == 0x7f:
			return -1
		default:
			return r
		}
	}, value)
	return strings.Join(strings.Fields(value), " ")
}

// cleanDescription strips HTML tags and entities from the Pixiv comment and
// truncates the result to a readable single paragraph.
func cleanDescription(comment, description string) string {
	raw := strings.TrimSpace(comment)
	if raw == "" {
		raw = strings.TrimSpace(description)
	}
	if raw == "" {
		return ""
	}
	plain := htmlTagPattern.ReplaceAllString(raw, " ")
	plain = html.UnescapeString(plain)
	plain = cleanText(plain)
	if plain == "" {
		return ""
	}
	runes := []rune(plain)
	if len(runes) > maxDescriptionRunes {
		plain = string(runes[:maxDescriptionRunes]) + "…"
	}
	return plain
}

// displayTags picks up to limit clean tag names. The translated label is
// preferred in this order: translated_tag_name, translation["zh"],
// translation["zh_tw"], translation["en"], then the original tag.
func displayTags(tags []illustTag, limit int) []string {
	if limit <= 0 {
		return nil
	}
	result := make([]string, 0, limit)
	seen := make(map[string]struct{}, limit)
	for _, tag := range tags {
		name := cleanText(tag.TranslatedTagName)
		if name == "" {
			for _, language := range []string{"zh", "zh_tw", "en"} {
				if translated := cleanText(tag.Translation[language]); translated != "" {
					name = translated
					break
				}
			}
		}
		if name == "" {
			name = cleanText(tag.Tag)
		}
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, name)
		if len(result) >= limit {
			break
		}
	}
	return result
}

func formatPixivDate(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		return parsed.Format("2006.01.02")
	}
	if len(raw) >= 10 {
		return strings.ReplaceAll(raw[:10], "-", ".")
	}
	return raw
}

func formatCount(n int) string {
	if n <= 0 {
		return "0"
	}
	if n >= 10000 {
		return strconv.FormatFloat(float64(n)/10000, 'f', 1, 64) + "万"
	}
	return strconv.Itoa(n)
}

// artworkText is the plain-text summary used when rendering is unavailable or
// fails, and as the human-readable fallback for the card.
func artworkText(detail illustBody, pid string) string {
	var builder strings.Builder
	title := cleanText(detail.IllustTitle)
	if title == "" {
		title = cleanText(detail.Title)
	}
	if title == "" {
		title = "Pixiv 作品"
	}
	fmt.Fprintf(&builder, "Pixiv 作品 #%s：%s", pid, title)
	if author := cleanText(detail.UserName); author != "" {
		fmt.Fprintf(&builder, "\n画师：%s", author)
	}
	if date := formatPixivDate(detail.CreateDate); date != "" {
		fmt.Fprintf(&builder, "\n发布：%s", date)
	}
	pageCount := detail.PageCount
	if pageCount < 1 {
		pageCount = 1
	}
	fmt.Fprintf(&builder, "\n页数：%d · 浏览 %s · 点赞 %s · 收藏 %s · 评论 %s",
		pageCount, formatCount(detail.ViewCount), formatCount(detail.LikeCount),
		formatCount(detail.BookmarkCount), formatCount(detail.CommentCount))
	if tags := displayTags(detail.Tags.Tags, maxDisplayTags); len(tags) > 0 {
		fmt.Fprintf(&builder, "\n标签：%s", strings.Join(tags, " / "))
	}
	if desc := cleanDescription(detail.IllustComment, detail.Description); desc != "" {
		fmt.Fprintf(&builder, "\n简介：%s", desc)
	}
	fmt.Fprintf(&builder, "\n链接：https://www.pixiv.net/artworks/%s", pid)
	return builder.String()
}

// sendCard renders the crystal-glass card (capturing .oto-card so the card
// height follows the content) and falls back to the plain text summary when
// rendering is unavailable, fails, or the image exceeds the send budget.
func (p *plugin) sendCard(ctx context.Context, c *sdk.Context, detail illustBody, pid, coverURI string) (bool, error) {
	fallback := artworkText(detail, pid)
	renderer := c.Render
	if renderer == nil {
		renderer = p.renderer
	}
	if renderer == nil || cardTemplate == nil || cardTemplateErr != nil {
		_, err := pluginkit.ReplyText(ctx, c, fallback)
		return false, err
	}
	markup, err := cardTemplate.Render(buildCardData(detail, pid, coverURI))
	if err != nil {
		_, err = pluginkit.ReplyText(ctx, c, fallback)
		return false, err
	}
	renderCtx, cancel := context.WithTimeout(ctx, cardRenderTimeout)
	defer cancel()
	outcome := renderer.RenderWithFallback(renderCtx, sdk.RenderRequest{
		HTML: markup,
		Options: sdk.RenderOptions{
			Width:             pluginkit.PosterGlassWidth,
			Height:            cardViewportHeight,
			DeviceScaleFactor: 2,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			CaptureSelector:   ".oto-card",
			OmitBackground:    true,
		},
	})
	if outcome.Err != nil || outcome.Image == nil || len(outcome.Image.Data) == 0 || len(outcome.Image.Data) > sdk.MaxRenderImageBytes {
		_, err = pluginkit.ReplyText(ctx, c, fallback)
		return false, err
	}
	segment, err := pluginkit.CompressCardTo(outcome.Image.Data, pluginkit.MaxCardBytes)
	if err != nil {
		_, err = pluginkit.ReplyText(ctx, c, fallback)
		return false, err
	}
	if _, err := c.Reply(ctx, segment); err != nil {
		return false, err
	}
	return true, nil
}
