package xianxin

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

const (
	detailRequestBudget     = 10 * time.Second
	detailMaxSections       = 4
	detailMaxRunes          = 900
	detailSummaryRunes      = 120
	detailMaxImages         = 2
	detailImageMaxWidth     = 640
	detailMaxImageCandidate = 8
	detailMaxImageURIBytes  = 300 << 10
)

var (
	errDetailEmpty  = errors.New("xianxin: detail has no readable content")
	errDetailTooBig = errors.New("xianxin: detail image exceeds limit")
	errDetailNoID   = errors.New("xianxin: detail id is unavailable")
)

type detailBlock struct {
	heading bool
	text    string
}

type detailSection struct {
	Heading    string
	Paragraphs []string
}

type detailPage struct {
	Kind            string
	Title           string
	Author          string
	Category        string
	Source          string
	Link            string
	Tags            []string
	Published       string
	Sections        []detailSection
	Summary         string
	OverLimit       bool
	ImageCandidates []string
	ImageURIs       []string
}

type rawDetail struct {
	title           string
	author          string
	source          string
	category        string
	link            string
	tags            []string
	published       string
	htmlText        string
	plainText       string
	imageCandidates []string
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func entryText(entry wikiEntry) string {
	title := strings.TrimSpace(entry.Title)
	if title == "" {
		title = "未命名条目"
	}
	return "标题：" + title + "\n标签：" + strings.Join(entry.Tags, "，") + "\n链接：" + strings.TrimSpace(entry.URL)
}

func detailFallbackText(entry wikiEntry, detail *detailPage) string {
	title := strings.TrimSpace(entry.Title)
	tags := entry.Tags
	link := strings.TrimSpace(entry.URL)
	if detail != nil {
		if title == "" {
			title = strings.TrimSpace(detail.Title)
		}
		if link == "" {
			link = strings.TrimSpace(detail.Link)
		}
		if len(tags) == 0 {
			tags = detail.Tags
		}
	}
	if title == "" {
		title = "未命名条目"
	}
	text := "标题：" + title + "\n标签：" + strings.Join(tags, "，") + "\n链接：" + link
	if detail != nil && strings.TrimSpace(detail.Summary) != "" {
		text += "\n摘要：" + detail.Summary
	}
	return text
}

func (p *plugin) fetchDetail(ctx context.Context, kind string, entry wikiEntry) (*detailPage, error) {
	var raw rawDetail
	var err error
	switch kind {
	case commandWiki:
		raw, err = p.fetchWikiDetail(ctx, entry)
	case commandStrategy:
		raw, err = p.fetchStrategyDetail(ctx, entry)
	default:
		return nil, errors.New("xianxin: unsupported detail kind")
	}
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw.htmlText) == "" && strings.TrimSpace(raw.plainText) == "" {
		return nil, errDetailEmpty
	}
	emoticons := p.emoticonLabels(ctx)
	blocks, htmlImages, overLimit := extractDetailBlocks(raw.htmlText, emoticons)
	if len(blocks) == 0 && strings.TrimSpace(raw.plainText) != "" {
		if strings.Contains(raw.plainText, "<") {
			plainBlocks, plainImages, plainOver := extractDetailBlocks(raw.plainText, emoticons)
			blocks, overLimit = plainBlocks, overLimit || plainOver
			htmlImages = append(htmlImages, plainImages...)
		} else {
			plainBlocks, plainOver := splitPlainBlocks(raw.plainText)
			blocks, overLimit = plainBlocks, overLimit || plainOver
		}
	}
	if len(blocks) == 0 {
		return nil, errDetailEmpty
	}
	defaultHeading := "词条资料"
	if kind == commandStrategy {
		defaultHeading = "攻略正文"
	}
	sections, sectionSummary, sectionOver := buildDetailSections(blocks, defaultHeading)
	overLimit = overLimit || sectionOver
	if len(sections) == 0 {
		return nil, errDetailEmpty
	}
	summary := sectionSummary
	if summary == "" {
		summary = detailSummaryFromBlocks(blocks)
	}
	candidates := normalizeDetailImages(append(htmlImages, raw.imageCandidates...))
	title := firstNonEmpty(strings.TrimSpace(raw.title), strings.TrimSpace(entry.Title), "未命名条目")
	link := firstNonEmpty(strings.TrimSpace(entry.URL), strings.TrimSpace(raw.link))
	source := strings.TrimSpace(raw.source)
	if source == "" {
		if kind == commandWiki {
			source = "米游社观测枢"
		} else {
			source = "米游社攻略"
		}
	}
	category := strings.TrimSpace(raw.category)
	if category == "" {
		if kind == commandWiki {
			category = "观测枢"
		} else {
			category = "攻略"
		}
	}
	tags := entry.Tags
	if len(tags) == 0 {
		tags = raw.tags
	}
	return &detailPage{
		Kind:            kind,
		Title:           title,
		Author:          strings.TrimSpace(raw.author),
		Category:        category,
		Source:          source,
		Link:            link,
		Tags:            tags,
		Published:       strings.TrimSpace(raw.published),
		Sections:        sections,
		Summary:         summary,
		OverLimit:       overLimit,
		ImageCandidates: candidates,
	}, nil
}

func (p *plugin) fetchWikiDetail(ctx context.Context, entry wikiEntry) (rawDetail, error) {
	id := firstNonEmpty(strings.TrimSpace(entry.ContentID), strings.TrimSpace(entry.PostID), extractNumericID(entry.URL))
	if id == "" {
		return rawDetail{}, errDetailNoID
	}
	query := url.Values{}
	query.Set("app_sn", "ys_obc")
	query.Set("content_id", id)
	root, err := p.getJSONWithOptions(ctx, p.staticBase, "/common/blackboard/ys_obc/v1/content/info", query, false, "")
	if err != nil {
		return rawDetail{}, err
	}
	data := anyMap(root["data"])
	target := data
	if content := anyMap(data["content"]); content != nil {
		target = content
	}
	if target == nil {
		return rawDetail{}, errDetailEmpty
	}
	title := pluginkit.CleanMiyousheText(anyString(target["title"]))
	htmlText := detailContentFromSections(target["contents"])
	if strings.TrimSpace(htmlText) == "" {
		for _, key := range []string{"content", "content_html", "html", "text", "body"} {
			if value := anyString(target[key]); strings.TrimSpace(value) != "" {
				htmlText = value
				break
			}
		}
	}
	if strings.TrimSpace(htmlText) == "" {
		htmlText = findDetailHTML(target, 0)
	}
	category := firstNonEmpty(
		pluginkit.CleanMiyousheText(anyString(target["category"])),
		pluginkit.CleanMiyousheText(anyString(target["type_name"])),
		pluginkit.CleanMiyousheText(anyString(target["sub_type_name"])),
	)
	icon := strings.TrimSpace(anyString(target["icon"]))
	link := strings.TrimSpace(entry.URL)
	if link == "" {
		link = "https://bbs.mihoyo.com/ys/obc/content/" + url.PathEscape(id) + "/detail?bbs_presentation_style=no_header"
	}
	return rawDetail{
		title:           title,
		source:          "米游社观测枢",
		category:        category,
		link:            link,
		tags:            entry.Tags,
		htmlText:        htmlText,
		imageCandidates: []string{icon},
	}, nil
}

func (p *plugin) fetchStrategyDetail(ctx context.Context, entry wikiEntry) (rawDetail, error) {
	id := firstNonEmpty(strings.TrimSpace(entry.PostID), strings.TrimSpace(entry.ContentID), extractNumericID(entry.URL))
	if id == "" {
		return rawDetail{}, errDetailNoID
	}
	query := url.Values{}
	query.Set("post_id", id)
	root, err := p.getJSONWithOptions(ctx, p.postBase, "/post/wapi/getPostFull", query, true, "")
	if err != nil {
		return rawDetail{}, err
	}
	data := anyMap(root["data"])
	container := anyMap(data["post"])
	if container == nil {
		return rawDetail{}, errDetailEmpty
	}
	post := anyMap(container["post"])
	if post == nil {
		return rawDetail{}, errDetailEmpty
	}
	title := pluginkit.CleanMiyousheText(anyString(post["subject"]))
	author := pluginkit.CleanMiyousheText(anyString(anyMap(container["user"])["nickname"]))
	forumName := pluginkit.CleanMiyousheText(anyString(anyMap(container["forum"])["name"]))
	topic := ""
	for _, item := range anyMapList(container["topics"]) {
		if name := pluginkit.CleanMiyousheText(anyString(item["name"])); name != "" {
			topic = name
			break
		}
	}
	htmlText, plainText, contentImages := extractStrategyContent(post)
	structuredText, structuredImages := extractStructuredContent(post["structured_content"])
	contentImages = append(contentImages, structuredImages...)
	if strings.TrimSpace(htmlText) == "" && strings.TrimSpace(plainText) == "" {
		plainText = structuredText
	}
	images := make([]string, 0, 16)
	images = append(images, contentImages...)
	images = append(images, anyStringList(post["images"])...)
	images = append(images, anyStringList(container["image_list"])...)
	if cover := anyString(post["cover"]); cover != "" {
		images = append(images, cover)
	}
	published := ""
	if unix := anyInt64(post["created_at"]); unix > 0 {
		published = time.Unix(unix, 0).In(time.Local).Format("2006.01.02")
	}
	link := strings.TrimSpace(entry.URL)
	if link == "" {
		link = postURL(id)
	}
	category := firstNonEmpty(topic, forumName, "攻略")
	return rawDetail{
		title:           title,
		author:          author,
		source:          firstNonEmpty(forumName, "米游社攻略"),
		category:        category,
		link:            link,
		tags:            entry.Tags,
		published:       published,
		htmlText:        htmlText,
		plainText:       plainText,
		imageCandidates: images,
	}, nil
}

func detailContentFromSections(raw any) string {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return ""
	}
	var builder strings.Builder
	for _, item := range items {
		switch typed := item.(type) {
		case map[string]any:
			text := strings.TrimSpace(anyString(typed["text"]))
			if text == "" {
				continue
			}
			if name := strings.TrimSpace(anyString(typed["name"])); name != "" {
				builder.WriteString("<h2>")
				builder.WriteString(html.EscapeString(name))
				builder.WriteString("</h2>")
			}
			builder.WriteString(text)
		case string:
			if text := strings.TrimSpace(typed); text != "" {
				builder.WriteString(text)
			}
		}
	}
	return strings.TrimSpace(builder.String())
}

func findDetailHTML(value any, depth int) string {
	if depth > 5 {
		return ""
	}
	switch typed := value.(type) {
	case map[string]any:
		for _, key := range []string{"content", "content_html", "html", "text"} {
			if text, ok := typed[key].(string); ok && strings.TrimSpace(text) != "" &&
				(strings.Contains(text, "<") || len([]rune(text)) > 16) {
				return text
			}
		}
		for _, child := range typed {
			if found := findDetailHTML(child, depth+1); found != "" {
				return found
			}
		}
	case []any:
		for _, child := range typed {
			if found := findDetailHTML(child, depth+1); found != "" {
				return found
			}
		}
	}
	return ""
}

func extractStrategyContent(post map[string]any) (htmlText, plainText string, images []string) {
	raw, ok := post["content"]
	if !ok {
		return "", "", nil
	}
	switch typed := raw.(type) {
	case map[string]any:
		plainText = strings.TrimSpace(anyString(typed["describe"]))
		images = append(images, anyStringList(typed["imgs"])...)
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return "", "", nil
		}
		if strings.HasPrefix(trimmed, "{") {
			if object, err := decodeMiyousheJSON([]byte(trimmed)); err == nil {
				plainText = strings.TrimSpace(anyString(object["describe"]))
				images = append(images, anyStringList(object["imgs"])...)
				return "", plainText, images
			}
		}
		htmlText = typed
	}
	return htmlText, plainText, images
}

func extractStructuredContent(raw any) (string, []string) {
	var operations []any
	switch typed := raw.(type) {
	case []any:
		operations = typed
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return "", nil
		}
		decoder := json.NewDecoder(strings.NewReader(trimmed))
		decoder.UseNumber()
		if err := decoder.Decode(&operations); err != nil {
			return "", nil
		}
	default:
		return "", nil
	}
	var builder strings.Builder
	images := make([]string, 0, 8)
	for _, operation := range operations {
		item := anyMap(operation)
		if item == nil {
			continue
		}
		insert, ok := item["insert"]
		if !ok {
			continue
		}
		switch value := insert.(type) {
		case string:
			builder.WriteString(value)
		case map[string]any:
			if imageURL := anyString(value["image"]); imageURL != "" {
				images = append(images, imageURL)
			}
		}
	}
	return strings.TrimSpace(builder.String()), images
}

func extractNumericID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	candidates := []string{trimmed}
	if parsed, err := url.Parse(trimmed); err == nil {
		if parsed.Path != "" {
			candidates = append(candidates, parsed.Path)
		}
		if parsed.Fragment != "" {
			candidates = append(candidates, parsed.Fragment)
		}
	}
	for _, candidate := range candidates {
		parts := strings.FieldsFunc(candidate, func(r rune) bool {
			return r == '/' || r == '#' || r == '?' || r == '&' || r == '=' || r == '-'
		})
		for index := len(parts) - 1; index >= 0; index-- {
			part := strings.TrimSpace(parts[index])
			if part == "" {
				continue
			}
			allDigits := true
			for _, r := range part {
				if r < '0' || r > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				return part
			}
		}
	}
	return ""
}

func normalizeDetailImages(candidates []string) []string {
	result := make([]string, 0, detailMaxImageCandidate)
	seen := make(map[string]struct{}, detailMaxImageCandidate)
	for _, raw := range candidates {
		normalized := pluginkit.NormalizeMiyousheMediaURL(raw)
		if normalized == "" {
			continue
		}
		if _, duplicate := seen[normalized]; duplicate {
			continue
		}
		seen[normalized] = struct{}{}
		result = append(result, normalized)
		if len(result) >= detailMaxImageCandidate {
			break
		}
	}
	return result
}

func (p *plugin) attachDetailImages(ctx context.Context, detail *detailPage) {
	if detail == nil || len(detail.ImageCandidates) == 0 {
		return
	}
	limit := detailMaxImages
	if len(detail.ImageCandidates) < limit {
		limit = len(detail.ImageCandidates)
	}
	for index := 0; index < limit; index++ {
		if ctx.Err() != nil {
			return
		}
		uri, err := p.fetchDetailImageURI(ctx, detail.ImageCandidates[index])
		if err != nil {
			if p.logger != nil {
				p.logger.Debug("xianxin detail image skipped", "stage", "detail_image", "error", err)
			}
			continue
		}
		detail.ImageURIs = append(detail.ImageURIs, uri)
	}
}

func (p *plugin) fetchDetailImageURI(ctx context.Context, rawURL string) (string, error) {
	normalized := pluginkit.NormalizeMiyousheMediaURL(rawURL)
	if normalized == "" {
		return "", errors.New("xianxin: image host is not allowlisted")
	}
	imageCtx, cancel := context.WithTimeout(ctx, pluginkit.MiyousheRequestTimeout)
	defer cancel()
	var data []byte
	var err error
	if p.options.ImageFetcher != nil {
		data, err = p.options.ImageFetcher(imageCtx, normalized)
	} else {
		data, err = pluginkit.DownloadMiyousheImage(imageCtx, p.http, normalized)
	}
	if err != nil {
		return "", err
	}
	if len(data) == 0 || len(data) > pluginkit.MiyousheImageLimit {
		return "", errDetailTooBig
	}
	uri, err := pluginkit.ImageDataURI(data, detailImageMaxWidth)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(uri, "data:image/jpeg;base64,") || len(uri) > detailMaxImageURIBytes {
		return "", errDetailTooBig
	}
	return uri, nil
}

var (
	detailVoidTags = map[string]bool{
		"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true,
		"img": true, "input": true, "link": true, "meta": true, "param": true,
		"source": true, "track": true, "wbr": true,
	}
	detailSkipTags = map[string]bool{
		"script": true, "style": true, "svg": true, "noscript": true, "iframe": true,
		"video": true, "audio": true, "canvas": true, "template": true, "object": true,
		"embed": true, "map": true, "head": true, "form": true, "button": true,
		"select": true, "textarea": true, "frame": true, "frameset": true, "applet": true,
	}
	detailBlockTags = map[string]bool{
		"address": true, "article": true, "aside": true, "blockquote": true, "dd": true,
		"div": true, "dl": true, "dt": true, "figcaption": true, "figure": true,
		"footer": true, "header": true, "li": true, "main": true, "nav": true,
		"ol": true, "p": true, "pre": true, "section": true, "table": true,
		"tbody": true, "thead": true, "tr": true, "ul": true,
	}
	detailHeadingTags = map[string]bool{
		"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	}
	detailBoilerplate = map[string]bool{
		"展开": true, "折叠": true, "收起": true, "展开全部": true, "收起全部": true, "展开更多": true,
	}
)

// extractDetailBlocks is a pure-Go HTML fragment cleaner. It strips scripts,
// dangerous/embedded tags and wiki-map-card blocks, unwraps headings and block
// elements into ordered plain-text blocks, maps known emoticon images to their
// names, and collects allowlisted official CDN image candidates. It never emits
// raw HTML or attributes.
func extractDetailBlocks(raw string, emoticons map[string]string) ([]detailBlock, []string, bool) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil, false
	}
	var blocks []detailBlock
	var text strings.Builder
	var headingText strings.Builder
	inHeading := false
	headingTag := ""
	skipTag := ""
	skipDepth := 0
	totalRunes := 0
	overLimit := false
	images := make([]string, 0, detailMaxImageCandidate)
	seenImages := make(map[string]struct{}, detailMaxImageCandidate)

	writeChunk := func(chunk string) {
		decoded := html.UnescapeString(chunk)
		if inHeading {
			headingText.WriteString(decoded)
		} else {
			text.WriteString(decoded)
		}
	}
	appendBlock := func(heading bool, value string) bool {
		cleaned := cleanDetailText(value)
		if cleaned == "" || detailBoilerplate[cleaned] {
			return true
		}
		count := utf8.RuneCountInString(cleaned)
		if totalRunes+count > detailMaxRunes {
			if len(blocks) == 0 {
				blocks = append(blocks, detailBlock{heading: heading, text: truncateRunes(cleaned, detailSummaryRunes)})
			}
			overLimit = true
			return false
		}
		if overLimit {
			return false
		}
		totalRunes += count
		blocks = append(blocks, detailBlock{heading: heading, text: cleaned})
		return true
	}
	flushText := func() bool {
		value := text.String()
		text.Reset()
		return appendBlock(false, value)
	}
	flushHeading := func() bool {
		value := headingText.String()
		headingText.Reset()
		return appendBlock(true, value)
	}
	flushAny := func() bool {
		if inHeading {
			inHeading = false
			headingTag = ""
			if !flushHeading() {
				return false
			}
		}
		return flushText()
	}

	for i := 0; i < len(raw); {
		if overLimit {
			break
		}
		if raw[i] != '<' {
			next := strings.IndexByte(raw[i:], '<')
			end := len(raw)
			if next >= 0 {
				end = i + next
			}
			if skipTag == "" {
				writeChunk(raw[i:end])
			}
			i = end
			continue
		}
		if strings.HasPrefix(raw[i:], "<!--") {
			end := strings.Index(raw[i+4:], "-->")
			if end < 0 {
				break
			}
			i += 4 + end + 3
			continue
		}
		if strings.HasPrefix(raw[i:], "<!") || strings.HasPrefix(raw[i:], "<?") {
			end := strings.IndexByte(raw[i:], '>')
			if end < 0 {
				break
			}
			i += end + 1
			continue
		}
		tagEnd := detailTagEnd(raw, i+1)
		if tagEnd < 0 {
			if skipTag == "" {
				writeChunk(raw[i:])
			}
			break
		}
		tagBody := raw[i+1 : tagEnd]
		i = tagEnd + 1
		if strings.TrimSpace(tagBody) == "" {
			continue
		}
		closing := false
		if tagBody[0] == '/' {
			closing = true
			tagBody = tagBody[1:]
		}
		tagBody = strings.TrimSpace(tagBody)
		nameEnd := strings.IndexAny(tagBody, " \t\r\n/")
		name := tagBody
		attrs := ""
		if nameEnd >= 0 {
			name = tagBody[:nameEnd]
			attrs = tagBody[nameEnd:]
		}
		name = strings.ToLower(name)
		if name == "" {
			continue
		}
		selfClosing := strings.HasSuffix(strings.TrimSpace(tagBody), "/")
		if skipTag != "" {
			if name == skipTag {
				if closing {
					if skipDepth <= 1 {
						skipTag = ""
						skipDepth = 0
					} else {
						skipDepth--
					}
				} else if !selfClosing && !detailVoidTags[name] {
					skipDepth++
				}
			}
			continue
		}
		if !closing {
			if detailSkipTags[name] {
				if selfClosing || detailVoidTags[name] {
					continue
				}
				skipTag = name
				skipDepth = 1
				continue
			}
			attrsLower := strings.ToLower(attrs)
			if strings.Contains(attrsLower, "wiki-map-card") {
				if !selfClosing && !detailVoidTags[name] {
					skipTag = name
					skipDepth = 1
				}
				continue
			}
			if name == "img" {
				src := attrValue(attrs, "src")
				if src != "" {
					if label := emoticonName(emoticons, attrs, src); label != "" {
						writeChunk("[" + label + "]")
					} else if !strings.HasPrefix(strings.ToLower(src), "data:") {
						if normalized := pluginkit.NormalizeMiyousheMediaURL(src); normalized != "" {
							if _, duplicate := seenImages[normalized]; !duplicate && len(images) < detailMaxImageCandidate {
								seenImages[normalized] = struct{}{}
								images = append(images, normalized)
							}
						}
					}
				}
				continue
			}
			if detailHeadingTags[name] {
				if inHeading {
					if !flushHeading() {
						break
					}
				} else if !flushText() {
					break
				}
				inHeading = true
				headingTag = name
				continue
			}
			if detailBlockTags[name] || name == "td" || name == "th" || name == "br" || name == "hr" {
				if !flushAny() {
					break
				}
				continue
			}
			if detailVoidTags[name] {
				continue
			}
			continue
		}
		if detailHeadingTags[name] && inHeading && name == headingTag {
			inHeading = false
			headingTag = ""
			if !flushHeading() {
				break
			}
			continue
		}
		if detailBlockTags[name] || name == "td" || name == "th" {
			if !flushAny() {
				break
			}
		}
	}
	if skipTag == "" && !overLimit {
		_ = flushAny()
	}
	return blocks, images, overLimit
}

func splitPlainBlocks(raw string) ([]detailBlock, bool) {
	text := strings.ReplaceAll(raw, `\/`, "/")
	text = html.UnescapeString(text)
	lines := strings.Split(text, "\n")
	blocks := make([]detailBlock, 0, len(lines))
	totalRunes := 0
	overLimit := false
	for _, line := range lines {
		cleaned := cleanDetailText(line)
		if cleaned == "" || detailBoilerplate[cleaned] {
			continue
		}
		count := utf8.RuneCountInString(cleaned)
		if totalRunes+count > detailMaxRunes {
			if len(blocks) == 0 {
				blocks = append(blocks, detailBlock{text: truncateRunes(cleaned, detailSummaryRunes)})
			}
			overLimit = true
			break
		}
		totalRunes += count
		blocks = append(blocks, detailBlock{text: cleaned})
	}
	return blocks, overLimit
}

func buildDetailSections(blocks []detailBlock, defaultHeading string) ([]detailSection, string, bool) {
	sections := make([]detailSection, 0, detailMaxSections)
	var current *detailSection
	totalRunes := 0
	overLimit := false
	summary := ""
	addSection := func(section detailSection) bool {
		if strings.TrimSpace(section.Heading) == "" && len(section.Paragraphs) == 0 {
			return true
		}
		if len(sections) >= detailMaxSections {
			return false
		}
		if strings.TrimSpace(section.Heading) == "" {
			section.Heading = defaultHeading
		}
		sections = append(sections, section)
		return true
	}
	for _, block := range blocks {
		text := strings.TrimSpace(block.text)
		if text == "" {
			continue
		}
		if summary == "" && !block.heading {
			summary = truncateRunes(text, detailSummaryRunes)
		}
		count := utf8.RuneCountInString(text)
		if totalRunes+count > detailMaxRunes {
			overLimit = true
			break
		}
		if block.heading {
			if current != nil {
				if !addSection(*current) {
					overLimit = true
					current = nil
					break
				}
				current = nil
			}
			if len(sections) >= detailMaxSections {
				overLimit = true
				break
			}
			current = &detailSection{Heading: text}
			totalRunes += count
			continue
		}
		if current == nil {
			current = &detailSection{}
		}
		current.Paragraphs = append(current.Paragraphs, text)
		totalRunes += count
	}
	if current != nil && !overLimit {
		if !addSection(*current) {
			overLimit = true
		}
	}
	for index := range sections {
		if strings.TrimSpace(sections[index].Heading) == "" {
			sections[index].Heading = defaultHeading
		}
	}
	if summary == "" {
		summary = detailSummaryFromBlocks(blocks)
	}
	return sections, summary, overLimit
}

func detailSummaryFromBlocks(blocks []detailBlock) string {
	for _, block := range blocks {
		if text := strings.TrimSpace(block.text); text != "" {
			return truncateRunes(text, detailSummaryRunes)
		}
	}
	return ""
}

func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if limit <= 0 || len(runes) <= limit {
		return text
	}
	if limit == 1 {
		return "…"
	}
	return string(runes[:limit-1]) + "…"
}

func detailTagEnd(raw string, start int) int {
	var quote byte
	for i := start; i < len(raw); i++ {
		ch := raw[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '"', '\'':
			quote = ch
		case '>':
			return i
		}
	}
	return -1
}

func attrValue(attrs, name string) string {
	lower := strings.ToLower(attrs)
	needle := strings.ToLower(name)
	for index := 0; index < len(lower); {
		pos := strings.Index(lower[index:], needle)
		if pos < 0 {
			return ""
		}
		pos += index
		beforeOK := pos == 0 || unicode.IsSpace(rune(attrs[pos-1])) || attrs[pos-1] == '/'
		after := pos + len(needle)
		if beforeOK && after < len(attrs) {
			rest := strings.TrimLeft(attrs[after:], " \t\r\n")
			if strings.HasPrefix(rest, "=") {
				value := strings.TrimLeft(rest[1:], " \t\r\n")
				if value == "" {
					return ""
				}
				if value[0] == '"' || value[0] == '\'' {
					quote := value[0]
					if end := strings.IndexByte(value[1:], quote); end >= 0 {
						return strings.TrimSpace(html.UnescapeString(value[1 : 1+end]))
					}
					return ""
				}
				end := strings.IndexAny(value, " \t\r\n>")
				if end < 0 {
					end = len(value)
				}
				return strings.TrimSpace(html.UnescapeString(value[:end]))
			}
		}
		index = after
	}
	return ""
}

func cleanDetailText(text string) string {
	if text == "" {
		return ""
	}
	text = strings.NewReplacer(
		"\u00a0", " ",
		"\u200b", "",
		"\u200c", "",
		"\u200d", "",
		"\ufeff", "",
		"\u3000", " ",
	).Replace(text)
	var builder strings.Builder
	builder.Grow(len(text))
	spacePending := false
	for _, r := range text {
		if unicode.IsSpace(r) {
			spacePending = builder.Len() > 0
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		if spacePending {
			builder.WriteByte(' ')
			spacePending = false
		}
		builder.WriteRune(r)
	}
	return strings.TrimSpace(builder.String())
}
