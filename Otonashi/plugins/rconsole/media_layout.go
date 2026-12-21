package rconsole

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"html/template"
	"image"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

// mediaCoverLayout computes the hero container height and portrait mode for
// media cards (Douyin and Xiaohongshu). Landscape and square covers scale
// proportionally across the 652 px reference width clamped to [260, 480], while
// portrait covers use a fixed 440 px blurred-background contain layout so the
// subject is never cropped.
func mediaCoverLayout(imgW, imgH int) (height int, portrait bool) {
	if imgW <= 0 || imgH <= 0 {
		return mediaCardCoverDefault, false
	}
	if imgH > imgW {
		return mediaCardCoverPortraitHeight, true
	}
	height = int(math.Round(float64(mediaCardCoverWidth) * float64(imgH) / float64(imgW)))
	if height < mediaCardCoverMinHeight {
		return mediaCardCoverMinHeight, false
	}
	if height > mediaCardCoverMaxHeight {
		return mediaCardCoverMaxHeight, false
	}
	return height, false
}

func mediaPillWidths(texts []string, fontSize, horizontalPadding, maxWidth float64) []float64 {
	widths := make([]float64, 0, len(texts))
	for _, text := range texts {
		width := biliTextWidth(text, fontSize) + horizontalPadding
		if maxWidth > 0 && width > maxWidth {
			width = maxWidth
		}
		widths = append(widths, width)
	}
	return widths
}

func mediaMetaRowCount(widths []float64, contentWidth, gap float64) int {
	if len(widths) == 0 {
		return 1
	}
	rows, used := 1, 0.0
	for _, width := range widths {
		if used > 0 && used+gap+width > contentWidth {
			rows++
			used = width
			continue
		}
		if used > 0 {
			used += gap
		}
		used += width
	}
	return rows
}

func biliPublishedLabel(published string) string {
	if published == "日期未公开" {
		return published
	}
	return published + " 发布"
}

// dataURICoverSize decodes only the image header of an inline base64 cover, so
// the real aspect ratio reaches the cover band without a second download or a
// pixel decode.
func dataURICoverSize(uri string) (int, int, bool) {
	if !strings.HasPrefix(uri, "data:image/") {
		return 0, 0, false
	}
	comma := strings.IndexByte(uri, ',')
	if comma < 0 || comma == len(uri)-1 {
		return 0, 0, false
	}
	payload, err := base64.StdEncoding.DecodeString(uri[comma+1:])
	if err != nil || len(payload) == 0 {
		return 0, 0, false
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(payload))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		return 0, 0, false
	}
	return config.Width, config.Height, true
}

// biliTextWidth approximates the rendered advance width of one text run. CJK
// glyphs occupy a full em, ASCII letters and digits about 0.55 em, and spaces
// about 0.24 em. The values were calibrated against real Chromium captures:
// seven CJK owner characters still fit one meta row, eight wrap.
func biliTextWidth(value string, fontSize float64) float64 {
	width := 0.0
	for _, character := range value {
		switch {
		case character == ' ' || character == '\t' || character == '\n':
			width += fontSize * 0.24
		case character < 128:
			width += fontSize * 0.55
		default:
			width += fontSize
		}
	}
	return width
}

// biliWrappedLines counts the wrapped lines of one block with a greedy word
// wrap: ASCII words stay together, CJK characters can break anywhere. The
// result is clamped to maxLines because the template line-clamps the title and
// description; anything longer simply uses the maximum height.
func biliWrappedLines(value string, fontSize, maxWidth float64, maxLines int) int {
	if value == "" || fontSize <= 0 || maxWidth <= 0 || maxLines <= 0 {
		return 1
	}
	lines, used := 1, 0.0
	for index := 0; index < len(value); {
		character, size := utf8.DecodeRuneInString(value[index:])
		if character == '\n' {
			lines++
			used = 0
			index += size
			if lines >= maxLines {
				return maxLines
			}
			continue
		}
		if character == ' ' || character == '\t' {
			if used > 0 {
				used += fontSize * 0.24
			}
			index += size
			continue
		}
		tokenWidth := 0.0
		if character < 128 {
			for index < len(value) {
				next, nextSize := utf8.DecodeRuneInString(value[index:])
				if next >= 128 || next == ' ' || next == '\t' || next == '\n' {
					break
				}
				tokenWidth += fontSize * 0.55
				index += nextSize
			}
		} else {
			tokenWidth = fontSize
			index += size
		}
		if used > 0 && used+tokenWidth > maxWidth {
			lines++
			used = 0
			if lines >= maxLines {
				return maxLines
			}
		}
		used += tokenWidth
	}
	return lines
}

type biliCardStat struct {
	Value string
	Label string
}

// cardData feeds the Bilibili crystal-glass video card. The old
// Title/Subtitle/Desc/Stats/Cover fields stay populated for compatibility,
// while the structured fields drive the redesigned hierarchy: cover badges,
// author/meta row, description card, dynamic stats strip and footer.
type cardData struct {
	Title       string
	Subtitle    string
	Desc        string
	HasDesc     bool
	Stats       []biliCardStat
	Cover       template.URL
	CoverHeight int
	HasCover    bool

	Platform      string
	Author        string
	BVID          string
	PubDate       string
	WebOnline     string
	PageLabel     string
	DurationLabel string
	WatchingText  string
	HasWatching   bool
}

func (cardData) PosterCSS() template.CSS {
	return template.CSS(pluginkit.PosterGlassCSS)
}

// PlatformName keeps the footer and platform badge on BILIBILI even when a
// caller renders a hand-built cardData without setting Platform.
func (data cardData) PlatformName() string {
	if name := strings.TrimSpace(data.Platform); name != "" {
		return name
	}
	return "BILIBILI"
}

type xhhCardData struct {
	Title         string
	Author        string
	Topic         string
	Published     string
	Summary       string
	SummaryTokens []xhhSummaryToken
	URL           string
	LinkID        string
	Cover         template.URL
	IsPortrait    bool
	Likes         string
	Comments      string
	Favorites     string

	ThemeClass  string
	DesignCSS   template.CSS
	BrandFooter template.HTML
}

type xhhSummaryToken struct {
	Text  string
	Emoji *xhhEmojiToken
}

type xhhEmojiToken struct {
	URL template.URL
	Alt string
}

// cachedCard keeps the already-compressed bytes, not the HTML or the render
// request, so concurrent groups share one screenshot and one JPEG conversion.
type cachedCard struct {
	Format string `json:"format"`
	Data   []byte `json:"data"`
}

type cardPayloadMeta struct {
	bytes  int
	format string
}

func buildCardData(meta videoMeta) cardData {
	pageLabel := "P1"
	if meta.Page > 1 {
		pageLabel = "P" + strconv.Itoa(meta.Page)
	}
	desc := strings.TrimSpace(meta.Desc)
	hasDesc := desc != ""
	published := "日期未公开"
	if meta.PubDate > 0 {
		published = time.Unix(meta.PubDate, 0).Format("2006.01.02")
	}
	parts := []string{"UP 主 " + strings.TrimSpace(meta.Owner), meta.BVID, pageLabel, formatDuration(meta.Duration), biliPublishedLabel(published)}
	if meta.Online != nil {
		online := "当前 " + formatCount(meta.Online.Total) + " 人在看"
		if count := formatCount(meta.Online.Count); count != "" && meta.Online.Count > 0 {
			online += "（网页端 " + count + " 人）"
		}
		parts = append(parts, online)
	}

	author := strings.TrimSpace(meta.Owner)
	videoID := strings.TrimSpace(meta.BVID)
	if videoID == "" && meta.AID > 0 {
		videoID = "av" + strconv.FormatInt(meta.AID, 10)
	}
	publishDate := ""
	if meta.PubDate > 0 {
		publishDate = biliPublishedLabel(time.Unix(meta.PubDate, 0).Format("2006.01.02"))
	}
	cardPage := ""
	if meta.Page > 0 {
		cardPage = "P" + strconv.Itoa(meta.Page)
	}
	cardDuration := ""
	if meta.Duration > 0 {
		cardDuration = formatDuration(meta.Duration)
	}
	webOnline := ""
	watchingText := ""
	hasWatching := false
	if meta.Online != nil {
		hasWatching = true
		watchingText = formatCount(meta.Online.Total) + " 人在看"
		if meta.Online.Count > 0 {
			webOnline = "网页端 " + formatCount(meta.Online.Count) + " 人"
		}
	}
	return cardData{
		Title:         meta.Title,
		Subtitle:      strings.Join(parts, " · "),
		Desc:          desc,
		HasDesc:       hasDesc,
		Stats:         biliCardStats(meta.Stats),
		Cover:         template.URL(meta.Cover),
		HasCover:      strings.TrimSpace(meta.Cover) != "",
		Platform:      "BILIBILI",
		Author:        author,
		BVID:          videoID,
		PubDate:       publishDate,
		WebOnline:     webOnline,
		PageLabel:     cardPage,
		DurationLabel: cardDuration,
		WatchingText:  watchingText,
		HasWatching:   hasWatching,
	}
}

// biliCardStats keeps only metrics that actually carry a value, so both the
// column count and the block's presence follow the data.
func biliCardStats(stats videoStat) []biliCardStat {
	candidates := []struct {
		value int64
		label string
	}{
		{stats.View, "播放"},
		{stats.Like, "点赞"},
		{stats.Coin, "投币"},
		{stats.Favorite, "收藏"},
		{stats.Share, "分享"},
		{stats.Reply, "评论"},
	}
	result := make([]biliCardStat, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.value <= 0 {
			continue
		}
		result = append(result, biliCardStat{Value: formatCount(candidate.value), Label: candidate.label})
	}
	return result
}

func buildXhhCardData(meta xhhMeta) xhhCardData {
	title := strings.TrimSpace(meta.Title)
	if title == "" {
		title = "小黑盒帖子"
	}
	summary := strings.TrimSpace(meta.Summary)
	var summaryTokens []xhhSummaryToken
	if summary != "" {
		summaryTokens = xhhSummaryTokens(summary, nil)
	}
	published := ""
	if meta.PublishTime != "" && meta.PublishTime != "日期未公开" {
		published = meta.PublishTime + " 发布"
	}
	return xhhCardData{
		Title: title, Author: meta.Author, Topic: meta.Topic, Published: published,
		Summary: summary, SummaryTokens: summaryTokens,
		URL: meta.URL, LinkID: meta.LinkID,
		Cover: template.URL(meta.Cover),
		Likes: formatCount(meta.Stats.Likes), Comments: formatCount(meta.Stats.Comments),
		Favorites:   formatCount(meta.Stats.Favorites),
		ThemeClass:  pluginkit.CardThemeClass(pluginkit.ThemeMediaLight),
		DesignCSS:   template.CSS(pluginkit.CardDesignCSS(pluginkit.ThemeMediaLight)),
		BrandFooter: template.HTML(pluginkit.BrandWatermarkHTML()),
	}
}

func xhhSummaryTokens(summary string, emojiURIs map[string]string) []xhhSummaryToken {
	lexical := xhhTokenizeEmojiText(summary)
	tokens := make([]xhhSummaryToken, 0, len(lexical))
	for _, token := range lexical {
		if token.Emoji {
			if uri := emojiURIs[token.Label]; uri != "" {
				tokens = append(tokens, xhhSummaryToken{Emoji: &xhhEmojiToken{
					URL: template.URL(uri), Alt: token.Label,
				}})
				continue
			}
			tokens = append(tokens, xhhSummaryToken{Text: token.Label})
			continue
		}
		tokens = append(tokens, xhhSummaryToken{Text: token.Text})
	}
	return tokens
}

func xhhCardHeight(data xhhCardData, cover bool) int {
	return xhhCardLayoutFromData(data, cover).Height()
}

func xhhEstimatedSummaryLines(tokens []xhhSummaryToken, unitsPerLine, maxLines int) int {
	if len(tokens) == 0 || unitsPerLine <= 0 || maxLines <= 0 {
		return 1
	}
	width := 0
	lines := 1
	for _, token := range tokens {
		if token.Emoji != nil {
			if width > 0 && width+100 > unitsPerLine*100 {
				lines++
				width = 0
				if lines >= maxLines {
					return maxLines
				}
			}
			width += 100
			continue
		}
		for _, character := range token.Text {
			unit := 100
			if character < 128 {
				unit = 55
			}
			if character == ' ' || character == '\n' || character == '\t' {
				unit = 25
			}
			if width > 0 && width+unit > unitsPerLine*100 {
				lines++
				width = 0
				if lines >= maxLines {
					return maxLines
				}
			}
			width += unit
		}
	}
	return lines
}

func xhhEstimatedLines(value string, unitsPerLine, maxLines int) int {
	if value == "" || unitsPerLine <= 0 || maxLines <= 0 {
		return 1
	}
	width := 0
	lines := 1
	for _, character := range value {
		unit := 100
		if character < 128 {
			unit = 55
		}
		if character == ' ' || character == '\n' || character == '\t' {
			unit = 25
		}
		if width > 0 && width+unit > unitsPerLine*100 {
			lines++
			width = 0
			if lines >= maxLines {
				return maxLines
			}
		}
		width += unit
	}
	return lines
}

func formatCount(value int64) string {
	if value < 0 {
		value = 0
	}
	switch {
	case value >= 100_000_000:
		return strconv.FormatFloat(float64(value)/100_000_000, 'f', 1, 64) + "亿"
	case value >= 10_000:
		return strconv.FormatFloat(float64(value)/10_000, 'f', 1, 64) + "万"
	default:
		return strconv.FormatInt(value, 10)
	}
}

func formatDuration(seconds int64) string {
	if seconds < 0 {
		seconds = 0
	}
	hours := seconds / 3600
	minutes := (seconds % 3600) / 60
	remaining := seconds % 60
	if hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hours, minutes, remaining)
	}
	return fmt.Sprintf("%02d:%02d", minutes, remaining)
}

func videoFallback(meta videoMeta) string {
	return fmt.Sprintf("【B站视频】%s\nUP主：%s\n播放 %s · 点赞 %s · 投币 %s · 收藏 %s · 分享 %s · 评论 %s\n链接：%s",
		meta.Title, meta.Owner, formatCount(meta.Stats.View), formatCount(meta.Stats.Like),
		formatCount(meta.Stats.Coin), formatCount(meta.Stats.Favorite),
		formatCount(meta.Stats.Share), formatCount(meta.Stats.Reply), meta.URL)
}

func xhhFallback(meta xhhMeta) string {
	topic := ""
	if strings.TrimSpace(meta.Topic) != "" {
		topic = "\n专区：" + meta.Topic
	}
	return fmt.Sprintf("【小黑盒】%s\n作者：%s%s\n点赞 %s · 评论 %s · 收藏 %s\n%s\n链接：%s",
		meta.Title, meta.Author, topic, formatCount(meta.Stats.Likes),
		formatCount(meta.Stats.Comments), formatCount(meta.Stats.Favorites), meta.Summary, meta.URL)
}
