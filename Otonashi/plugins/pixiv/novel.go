package pixiv

// novel.go implements the phase-2 Pixiv novel and novel-series support: the
// tolerant Ajax client for /ajax/novel/<nid>, /ajax/novel/series/<sid> and
// /ajax/novel/series_content/<sid>, Pixiv novel marker cleaning and
// segmentation, and the #PIXIV · NOVEL crystal-glass card with its plain text
// fallback.

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	novelSegmentRunes      = 1000
	novelMaxSeriesEntries  = 10
	novelCardRenderTimeout = 10 * time.Second
)

//go:embed novel_card.html
var novelCardHTMLRaw string

var novelCardHTML = injectMediaCardShared(novelCardHTMLRaw)

var novelCardTemplate, novelCardTemplateErr = sdk.ParseHTMLTemplate("pixiv.novel", novelCardHTML)

// ---------- tolerant JSON helpers ----------

// flexInt accepts a JSON number, a numeric string or null; anything unparsable
// becomes 0 so one odd upstream field never breaks a whole response.
type flexInt int

func (f *flexInt) UnmarshalJSON(data []byte) error {
	text := strings.TrimSpace(string(data))
	if text == "" || text == "null" {
		*f = 0
		return nil
	}
	if strings.HasPrefix(text, `"`) {
		var decoded string
		if err := json.Unmarshal(data, &decoded); err != nil {
			*f = 0
			return nil
		}
		text = strings.TrimSpace(decoded)
		if text == "" {
			*f = 0
			return nil
		}
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		*f = 0
		return nil
	}
	*f = flexInt(int(value))
	return nil
}

// flexString accepts a JSON string or number; null or anything else becomes "".
type flexString string

func (f *flexString) UnmarshalJSON(data []byte) error {
	text := strings.TrimSpace(string(data))
	if text == "" || text == "null" {
		*f = ""
		return nil
	}
	if strings.HasPrefix(text, `"`) {
		var decoded string
		if err := json.Unmarshal(data, &decoded); err != nil {
			*f = ""
			return nil
		}
		*f = flexString(decoded)
		return nil
	}
	*f = flexString(text)
	return nil
}

// flexReadingTime accepts the Pixiv readingTime field, which upstream exposes
// either as a number of minutes or as an already formatted string, and
// normalises it into a short display value.
type flexReadingTime string

func (f *flexReadingTime) UnmarshalJSON(data []byte) error {
	text := strings.TrimSpace(string(data))
	if text == "" || text == "null" {
		*f = ""
		return nil
	}
	if strings.HasPrefix(text, `"`) {
		var decoded string
		if err := json.Unmarshal(data, &decoded); err == nil {
			*f = flexReadingTime(cleanText(decoded))
		}
		return nil
	}
	var minutes flexInt
	if err := minutes.UnmarshalJSON(data); err == nil && minutes > 0 {
		*f = flexReadingTime(fmt.Sprintf("%d 分钟", int(minutes)))
	}
	return nil
}

// tagListRestricted reports whether any tag (original tag, translated name or
// translation map value) contains "R-18" case-insensitively, covering R-18 and
// R-18G.
func tagListRestricted(tags []illustTag) bool {
	for _, tag := range tags {
		for _, name := range []string{tag.Tag, tag.TranslatedTagName} {
			if strings.Contains(strings.ToLower(name), "r-18") {
				return true
			}
		}
		for _, translated := range tag.Translation {
			if strings.Contains(strings.ToLower(translated), "r-18") {
				return true
			}
		}
	}
	return false
}

// decodeTagList tolerates both {"tags":[...]} and plain [...] tag shapes, with
// either string entries or illustTag objects.
func decodeTagList(raw json.RawMessage) []illustTag {
	if len(raw) == 0 {
		return nil
	}
	if trimmed := strings.TrimSpace(string(raw)); trimmed == "null" || trimmed == "" {
		return nil
	}
	var object struct {
		Tags json.RawMessage `json:"tags"`
	}
	if err := json.Unmarshal(raw, &object); err == nil && len(object.Tags) > 0 {
		raw = object.Tags
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil
	}
	tags := make([]illustTag, 0, len(entries))
	for _, entry := range entries {
		var text string
		if err := json.Unmarshal(entry, &text); err == nil {
			if cleaned := strings.TrimSpace(text); cleaned != "" {
				tags = append(tags, illustTag{Tag: cleaned})
			}
			continue
		}
		var tag illustTag
		if err := json.Unmarshal(entry, &tag); err == nil && (tag.Tag != "" || tag.TranslatedTagName != "") {
			tags = append(tags, tag)
		}
	}
	return tags
}

// ---------- novel detail ----------

// novelBody is the body of GET /ajax/novel/<nid>.
type novelBody struct {
	ID             flexString      `json:"id"`
	Title          string          `json:"title"`
	Description    string          `json:"description"`
	Content        string          `json:"content"`
	UserName       string          `json:"userName"`
	UserID         flexString      `json:"userId"`
	CreateDate     string          `json:"createDate"`
	XRestrict      int             `json:"xRestrict"`
	AIType         int             `json:"aiType"`
	TextCount      flexInt         `json:"textCount"`
	CharacterCount flexInt         `json:"characterCount"`
	ReadingTime    flexReadingTime `json:"readingTime"`
	BookmarkCount  flexInt         `json:"bookmarkCount"`
	ViewCount      flexInt         `json:"viewCount"`
	CommentCount   flexInt         `json:"commentCount"`
	CoverURL       string          `json:"coverUrl"`
	Tags           struct {
		Tags []illustTag `json:"tags"`
	} `json:"tags"`
}

func (b novelBody) pid(fallback string) string {
	if id := strings.TrimSpace(string(b.ID)); id != "" {
		return id
	}
	return strings.TrimSpace(fallback)
}

// restricted mirrors the illust check: xRestrict > 0 or an R-18 / R-18G tag.
func (b novelBody) restricted() bool {
	if b.XRestrict > 0 {
		return true
	}
	return tagListRestricted(b.Tags.Tags)
}

// characterTotal prefers characterCount, then textCount, then the cleaned
// content length.
func (b novelBody) characterTotal() int {
	if count := int(b.CharacterCount); count > 0 {
		return count
	}
	if count := int(b.TextCount); count > 0 {
		return count
	}
	segments := cleanNovelContent(b.Content)
	total := 0
	for _, segment := range segments {
		total += utf8.RuneCountInString(segment)
	}
	return total
}

// readingLabel returns the upstream readingTime when present, otherwise a
// ~500-character-per-minute estimate.
func (b novelBody) readingLabel() string {
	if value := strings.TrimSpace(string(b.ReadingTime)); value != "" {
		return value
	}
	total := b.characterTotal()
	if total <= 0 {
		return "—"
	}
	minutes := (total + 499) / 500
	if minutes < 1 {
		minutes = 1
	}
	return fmt.Sprintf("约 %d 分钟", minutes)
}

type novelEnvelope struct {
	Error   bool            `json:"error"`
	Message string          `json:"message"`
	Body    json.RawMessage `json:"body"`
}

func (c *pixivClient) fetchNovel(ctx context.Context, cfg Config, nid string) (novelBody, error) {
	data, err := c.getJSON(ctx, cfg, c.apiBase+"/ajax/novel/"+nid)
	if err != nil {
		return novelBody{}, err
	}
	var envelope novelEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return novelBody{}, errInvalidJSON
	}
	if envelope.Error {
		return novelBody{}, errNotFound
	}
	var body novelBody
	if err := json.Unmarshal(envelope.Body, &body); err != nil {
		return novelBody{}, errInvalidJSON
	}
	if strings.TrimSpace(body.Title) == "" && strings.TrimSpace(body.Content) == "" && strings.TrimSpace(string(body.ID)) == "" {
		return novelBody{}, errNotFound
	}
	return body, nil
}

// ---------- novel series ----------

// novelSeriesBody is the body of GET /ajax/novel/series/<sid>.
type novelSeriesBody struct {
	ID                    flexString      `json:"id"`
	Title                 string          `json:"title"`
	Description           string          `json:"description"`
	UserName              string          `json:"userName"`
	UserID                flexString      `json:"userId"`
	XRestrict             int             `json:"xRestrict"`
	AIType                int             `json:"aiType"`
	Total                 flexInt         `json:"total"`
	PublishedContentCount flexInt         `json:"publishedContentCount"`
	FirstNovelID          flexString      `json:"firstNovelId"`
	LatestNovelID         flexString      `json:"latestNovelId"`
	Tags                  json.RawMessage `json:"tags"`
}

func (b novelSeriesBody) sid(fallback string) string {
	if id := strings.TrimSpace(string(b.ID)); id != "" {
		return id
	}
	return strings.TrimSpace(fallback)
}

func (b novelSeriesBody) restricted() bool {
	if b.XRestrict > 0 {
		return true
	}
	return tagListRestricted(decodeTagList(b.Tags))
}

// totalCount prefers the series total, falls back to the published count and
// never returns less than the catalogue entries already listed.
func (b novelSeriesBody) totalCount(listed int) int {
	total := int(b.Total)
	if total <= 0 {
		total = int(b.PublishedContentCount)
	}
	if total < listed {
		total = listed
	}
	return total
}

// novelSeriesContentItem is one entry of /ajax/novel/series_content/<sid>.
type novelSeriesContentItem struct {
	ID             flexString `json:"id"`
	Title          string     `json:"title"`
	Order          flexInt    `json:"order"`
	CharacterCount flexInt    `json:"characterCount"`
	TextCount      flexInt    `json:"textCount"`
}

func (item novelSeriesContentItem) characters() int {
	if count := int(item.CharacterCount); count > 0 {
		return count
	}
	return int(item.TextCount)
}

func (c *pixivClient) fetchNovelSeries(ctx context.Context, cfg Config, sid string) (novelSeriesBody, error) {
	data, err := c.getJSON(ctx, cfg, c.apiBase+"/ajax/novel/series/"+sid)
	if err != nil {
		return novelSeriesBody{}, err
	}
	var envelope novelEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return novelSeriesBody{}, errInvalidJSON
	}
	if envelope.Error {
		return novelSeriesBody{}, errNotFound
	}
	var body novelSeriesBody
	if err := json.Unmarshal(envelope.Body, &body); err != nil {
		return novelSeriesBody{}, errInvalidJSON
	}
	if strings.TrimSpace(body.Title) == "" && strings.TrimSpace(body.Description) == "" && strings.TrimSpace(string(body.ID)) == "" {
		return novelSeriesBody{}, errNotFound
	}
	return body, nil
}

func (c *pixivClient) fetchNovelSeriesContents(ctx context.Context, cfg Config, sid string) ([]novelSeriesContentItem, error) {
	endpoint := c.apiBase + "/ajax/novel/series_content/" + sid + "?limit=10&last_order=0&order_by=asc"
	data, err := c.getJSON(ctx, cfg, endpoint)
	if err != nil {
		return nil, err
	}
	var envelope novelEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, errInvalidJSON
	}
	if envelope.Error {
		return nil, errNotFound
	}
	var body struct {
		SeriesContents []novelSeriesContentItem `json:"seriesContents"`
		Novels         []novelSeriesContentItem `json:"novels"`
	}
	if err := json.Unmarshal(envelope.Body, &body); err != nil {
		return nil, errInvalidJSON
	}
	items := body.SeriesContents
	if len(items) == 0 {
		items = body.Novels
	}
	if len(items) > novelMaxSeriesEntries {
		items = items[:novelMaxSeriesEntries]
	}
	return items, nil
}

// ---------- novel content cleaning and segmentation ----------

var (
	novelRubyPattern    = regexp.MustCompile(`\[\[rb:\s*([^>\]]+?)\s*(?:>[^\]]*)?\]\]`)
	novelChapterPattern = regexp.MustCompile(`\[chapter:\s*([^\]]*)\]`)
	novelNewPagePattern = regexp.MustCompile(`\[newpage\]`)
)

// cleanNovelContent converts Pixiv novel markers into readable text and splits
// the body into segments of at most novelSegmentRunes runes:
//
//   - [newpage] starts a new segment;
//   - [chapter:标题] becomes a 【标题】 heading line;
//   - [[rb:汉字 > 读音]] keeps only the base text (汉字).
func cleanNovelContent(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	raw = novelRubyPattern.ReplaceAllString(raw, "$1")
	raw = novelChapterPattern.ReplaceAllStringFunc(raw, func(match string) string {
		groups := novelChapterPattern.FindStringSubmatch(match)
		if len(groups) < 2 {
			return "\n"
		}
		title := cleanText(groups[1])
		if title == "" {
			return "\n"
		}
		return "\n【" + title + "】\n"
	})
	pages := novelNewPagePattern.Split(raw, -1)
	segments := make([]string, 0, len(pages))
	for _, page := range pages {
		page = normalizeNovelPage(page)
		if page == "" {
			continue
		}
		segments = append(segments, splitNovelSegment(page)...)
	}
	return segments
}

// normalizeNovelPage trims trailing whitespace per line, collapses runs of
// blank lines into one and drops leading/trailing blank lines.
func normalizeNovelPage(page string) string {
	lines := strings.Split(page, "\n")
	cleaned := make([]string, 0, len(lines))
	blankRun := 0
	for _, line := range lines {
		line = strings.TrimRight(line, " \t\u3000")
		if strings.TrimSpace(line) == "" {
			blankRun++
			if blankRun > 1 || len(cleaned) == 0 {
				continue
			}
			cleaned = append(cleaned, "")
			continue
		}
		blankRun = 0
		cleaned = append(cleaned, line)
	}
	for len(cleaned) > 0 && cleaned[len(cleaned)-1] == "" {
		cleaned = cleaned[:len(cleaned)-1]
	}
	return strings.Join(cleaned, "\n")
}

// splitNovelSegment cuts one page into pieces of at most novelSegmentRunes
// runes, preferring a newline boundary inside the last 40% of the window.
func splitNovelSegment(segment string) []string {
	runes := []rune(segment)
	if len(runes) <= novelSegmentRunes {
		return []string{segment}
	}
	pieces := make([]string, 0, len(runes)/novelSegmentRunes+1)
	for len(runes) > 0 {
		if len(runes) <= novelSegmentRunes {
			if piece := strings.TrimSpace(string(runes)); piece != "" {
				pieces = append(pieces, piece)
			}
			break
		}
		cut := novelSegmentRunes
		for index := novelSegmentRunes - 1; index >= novelSegmentRunes*6/10; index-- {
			if runes[index] == '\n' {
				cut = index
				break
			}
		}
		if piece := strings.TrimSpace(string(runes[:cut])); piece != "" {
			pieces = append(pieces, piece)
		}
		runes = runes[cut:]
		for len(runes) > 0 && (runes[0] == '\n' || runes[0] == ' ' || runes[0] == '\t') {
			runes = runes[1:]
		}
	}
	return pieces
}

// ---------- novel card ----------

// novelCardData feeds novel_card.html.
type novelCardData struct {
	Title       string
	Author      string
	NID         string
	PubDate     string
	Tags        []string
	Desc        string
	HasDesc     bool
	Stats       []cardStat
	HasCover    bool
	Cover       template.URL
	IsPortrait  bool
	AIGenerated bool
}

func buildNovelCardData(novel novelBody, nid, coverURI string, portrait bool) novelCardData {
	title := cleanText(novel.Title)
	if title == "" {
		title = "Pixiv 小说"
	}
	data := novelCardData{
		Title:   title,
		Author:  cleanText(novel.UserName),
		NID:     nid,
		PubDate: formatPixivDate(novel.CreateDate),
		Tags:    displayTags(novel.Tags.Tags, maxDisplayTags),
		Stats: []cardStat{
			{Label: "字数", Value: formatCount(novel.characterTotal())},
			{Label: "阅读", Value: novel.readingLabel()},
			{Label: "浏览", Value: formatCount(int(novel.ViewCount))},
			{Label: "收藏", Value: formatCount(int(novel.BookmarkCount))},
		},
		AIGenerated: novel.AIType == 2,
	}
	if desc := cleanDescription(novel.Description, ""); desc != "" {
		data.Desc = desc
		data.HasDesc = true
	}
	if coverURI != "" {
		data.Cover = template.URL(coverURI)
		data.HasCover = true
		data.IsPortrait = portrait
	}
	return data
}

// novelText is the plain-text summary used when rendering is unavailable or
// fails.
func novelText(novel novelBody, nid string) string {
	var builder strings.Builder
	title := cleanText(novel.Title)
	if title == "" {
		title = "Pixiv 小说"
	}
	fmt.Fprintf(&builder, "Pixiv 小说 #%s：%s", nid, title)
	if author := cleanText(novel.UserName); author != "" {
		fmt.Fprintf(&builder, "\n画师：%s", author)
	}
	if date := formatPixivDate(novel.CreateDate); date != "" {
		fmt.Fprintf(&builder, "\n发布：%s", date)
	}
	fmt.Fprintf(&builder, "\n字数：%s · 阅读：%s · 浏览 %s · 收藏 %s",
		formatCount(novel.characterTotal()), novel.readingLabel(),
		formatCount(int(novel.ViewCount)), formatCount(int(novel.BookmarkCount)))
	if tags := displayTags(novel.Tags.Tags, maxDisplayTags); len(tags) > 0 {
		fmt.Fprintf(&builder, "\n标签：%s", strings.Join(tags, " / "))
	}
	if desc := cleanDescription(novel.Description, ""); desc != "" {
		fmt.Fprintf(&builder, "\n简介：%s", desc)
	}
	fmt.Fprintf(&builder, "\n链接：https://www.pixiv.net/novel/show.php?id=%s", nid)
	return builder.String()
}

// sendNovelCard renders the novel info card (capturing .oto-card) and falls
// back to the plain text summary on any renderer failure.
func (p *plugin) sendNovelCard(ctx context.Context, c *sdk.Context, novel novelBody, nid, coverURI string, portrait bool) (bool, error) {
	fallback := novelText(novel, nid)
	renderer := c.Render
	if renderer == nil {
		renderer = p.renderer
	}
	if renderer == nil || novelCardTemplate == nil || novelCardTemplateErr != nil {
		_, err := pluginkit.ReplyText(ctx, c, fallback)
		return false, err
	}
	markup, err := novelCardTemplate.Render(buildNovelCardData(novel, nid, coverURI, portrait))
	if err != nil {
		_, err = pluginkit.ReplyText(ctx, c, fallback)
		return false, err
	}
	renderCtx, cancel := context.WithTimeout(ctx, novelCardRenderTimeout)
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

// resolveNovel handles #pnid / #pixiv小说 and novel links.
func (p *plugin) resolveNovel(ctx context.Context, c *sdk.Context, cfg Config, nid string) (sdk.Result, error) {
	timeout := time.Duration(cfg.TimeoutMS) * time.Millisecond
	detailCtx, cancel := context.WithTimeout(ctx, timeout)
	novel, err := p.client.fetchNovel(detailCtx, cfg, nid)
	cancel()
	if err != nil {
		return pluginkit.ReplyText(ctx, c, friendlyError(err))
	}
	// R-18 check runs before the cover download or any content segment.
	if novel.restricted() && !cfg.AllowR18 {
		return pluginkit.ReplyText(ctx, c, r18BlockedText)
	}
	canonicalNID := novel.pid(nid)

	coverURI := ""
	portrait := false
	if coverURL := strings.TrimSpace(novel.CoverURL); coverURL != "" {
		coverCtx, coverCancel := context.WithTimeout(ctx, timeout)
		data, fetchErr := p.client.fetchImage(coverCtx, cfg, coverURL, coverMaxBytes)
		coverCancel()
		if fetchErr == nil {
			if config, _, decodeErr := image.DecodeConfig(bytes.NewReader(data)); decodeErr == nil {
				portrait = config.Height > config.Width
			}
			if uri, convErr := pluginkit.ImageDataURI(data, coverCardMaxWidth); convErr == nil {
				coverURI = uri
			}
		}
	}

	if _, err := p.sendNovelCard(ctx, c, novel, canonicalNID, coverURI, portrait); err != nil {
		return sdk.Stop, err
	}
	if cfg.SendNovelContent {
		if err := p.sendNovelContent(ctx, c, cfg, novel, canonicalNID); err != nil {
			return sdk.Stop, err
		}
	}
	return sdk.Stop, nil
}

// sendNovelContent sends up to max_novel_segments cleaned content segments,
// then a remaining-characters hint with the original link when truncated.
func (p *plugin) sendNovelContent(ctx context.Context, c *sdk.Context, cfg Config, novel novelBody, nid string) error {
	segments := cleanNovelContent(novel.Content)
	if len(segments) == 0 {
		return nil
	}
	total := len(segments)
	limit := cfg.MaxNovelSegments
	if limit > total {
		limit = total
	}
	totalRunes := 0
	for _, segment := range segments {
		totalRunes += utf8.RuneCountInString(segment)
	}
	sent := 0
	sentRunes := 0
	for index := 0; index < limit; index++ {
		if _, err := c.Reply(ctx, sdk.Text(segments[index])); err != nil {
			return err
		}
		sent++
		sentRunes += utf8.RuneCountInString(segments[index])
	}
	if remaining := total - sent; remaining > 0 {
		note := fmt.Sprintf("已发送前 %d / %d 段，剩余约 %d 字未展示；完整内容请访问原链：https://www.pixiv.net/novel/show.php?id=%s",
			sent, total, totalRunes-sentRunes, nid)
		if _, err := c.Reply(ctx, sdk.Text(note)); err != nil {
			return err
		}
	}
	return nil
}

// resolveNovelSeries handles #pns / #pixiv小说系列 and series links.
func (p *plugin) resolveNovelSeries(ctx context.Context, c *sdk.Context, cfg Config, sid string) (sdk.Result, error) {
	timeout := time.Duration(cfg.TimeoutMS) * time.Millisecond
	detailCtx, cancel := context.WithTimeout(ctx, timeout)
	series, err := p.client.fetchNovelSeries(detailCtx, cfg, sid)
	cancel()
	if err != nil {
		return pluginkit.ReplyText(ctx, c, friendlyError(err))
	}
	if series.restricted() && !cfg.AllowR18 {
		return pluginkit.ReplyText(ctx, c, r18BlockedText)
	}
	canonicalSID := series.sid(sid)
	contentsCtx, contentsCancel := context.WithTimeout(ctx, timeout)
	contents, err := p.client.fetchNovelSeriesContents(contentsCtx, cfg, canonicalSID)
	contentsCancel()
	if err != nil {
		return pluginkit.ReplyText(ctx, c, friendlyError(err))
	}
	return pluginkit.ReplyText(ctx, c, novelSeriesText(series, contents, canonicalSID))
}

// novelSeriesText renders the structured series catalogue.
func novelSeriesText(series novelSeriesBody, contents []novelSeriesContentItem, sid string) string {
	var builder strings.Builder
	title := cleanText(series.Title)
	if title == "" {
		title = "Pixiv 小说系列"
	}
	fmt.Fprintf(&builder, "【Pixiv 小说系列】%s", title)
	if author := cleanText(series.UserName); author != "" {
		fmt.Fprintf(&builder, "\n作者：%s", author)
	}
	fmt.Fprintf(&builder, "\n总篇数：%d 篇", series.totalCount(len(contents)))
	if desc := cleanDescription(series.Description, ""); desc != "" {
		fmt.Fprintf(&builder, "\n简介：%s", desc)
	}
	if len(contents) > 0 {
		fmt.Fprintf(&builder, "\n目录（前 %d 篇）：", len(contents))
		for index, item := range contents {
			order := int(item.Order)
			if order <= 0 {
				order = index + 1
			}
			entryTitle := cleanText(item.Title)
			if entryTitle == "" {
				entryTitle = "未命名章节"
			}
			entryID := strings.TrimSpace(string(item.ID))
			chars := item.characters()
			if chars > 0 {
				fmt.Fprintf(&builder, "\n%02d. %s（%s 字） #pnid %s", order, entryTitle, formatCount(chars), entryID)
			} else {
				fmt.Fprintf(&builder, "\n%02d. %s #pnid %s", order, entryTitle, entryID)
			}
		}
		builder.WriteString("\n发送 #pnid <ID> 可读取对应小说的卡片与正文节选。")
	} else {
		builder.WriteString("\n目录暂为空，请稍后再试。")
	}
	fmt.Fprintf(&builder, "\n链接：https://www.pixiv.net/novel/series/%s", sid)
	return builder.String()
}
