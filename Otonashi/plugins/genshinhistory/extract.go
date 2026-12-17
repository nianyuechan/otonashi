package genshinhistory

import (
	"html"
	"strings"
	"unicode"
)

const (
	maxSections    = 4
	maxTotalRunes  = 900
	defaultSection = "词条资料"
)

type rawBlock struct {
	heading bool
	text    string
}

var voidTags = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true,
	"img": true, "input": true, "link": true, "meta": true, "param": true,
	"source": true, "track": true, "wbr": true,
}

var skipTags = map[string]bool{
	"script": true, "style": true, "svg": true, "noscript": true, "iframe": true,
	"video": true, "audio": true, "canvas": true, "template": true,
}

var blockTags = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true, "dd": true,
	"div": true, "dl": true, "dt": true, "figcaption": true, "figure": true,
	"footer": true, "header": true, "li": true, "main": true, "nav": true,
	"ol": true, "p": true, "pre": true, "section": true, "table": true,
	"tbody": true, "thead": true, "tr": true, "ul": true,
}

var headingTags = map[string]bool{
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
}

var boilerplateText = map[string]bool{
	"展开": true, "折叠": true, "收起": true, "展开全部": true, "收起全部": true, "展开更多": true,
}

// extractContent cleans one mihoyo wiki HTML fragment into ordered heading and
// paragraph blocks. It deliberately ignores scripts, styles, embedded maps
// (wiki-map-card) and UI chrome, unescapes HTML entities once and normalizes
// whitespace. It also returns the first <img src> candidate for the icon slot.
func extractContent(raw string) ([]rawBlock, string) {
	var blocks []rawBlock
	var text strings.Builder
	var headingText strings.Builder
	inHeading := false
	var headingTag string
	var skipTag string
	skipDepth := 0
	firstImage := ""

	flushText := func() {
		cleaned := cleanText(text.String())
		text.Reset()
		if cleaned == "" || boilerplateText[cleaned] {
			return
		}
		blocks = append(blocks, rawBlock{text: cleaned})
	}
	flushHeading := func() {
		cleaned := cleanText(headingText.String())
		headingText.Reset()
		if cleaned == "" || boilerplateText[cleaned] {
			return
		}
		if len([]rune(cleaned)) > 40 {
			blocks = append(blocks, rawBlock{text: cleaned})
			return
		}
		blocks = append(blocks, rawBlock{heading: true, text: cleaned})
	}
	flushAny := func() {
		if inHeading {
			flushHeading()
			inHeading = false
			headingTag = ""
		}
		flushText()
	}

	i := 0
	for i < len(raw) {
		if raw[i] != '<' {
			next := strings.IndexByte(raw[i:], '<')
			end := len(raw)
			if next >= 0 {
				end = i + next
			}
			chunk := raw[i:end]
			if skipTag == "" {
				if inHeading {
					headingText.WriteString(html.UnescapeString(chunk))
				} else {
					text.WriteString(html.UnescapeString(chunk))
				}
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
		tagEnd := findTagEnd(raw, i+1)
		if tagEnd < 0 {
			if skipTag == "" {
				text.WriteString(html.UnescapeString(raw[i:]))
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
				} else if !selfClosing && !voidTags[name] {
					skipDepth++
				}
			}
			continue
		}
		if !closing {
			if skipTags[name] {
				skipTag = name
				skipDepth = 1
				continue
			}
			attrsLower := strings.ToLower(attrs)
			if strings.Contains(attrsLower, "wiki-map-card") {
				if !selfClosing && !voidTags[name] {
					skipTag = name
					skipDepth = 1
				}
				continue
			}
			if name == "img" {
				if firstImage == "" {
					if src := attrValue(attrs, "src"); src != "" && !strings.HasPrefix(strings.ToLower(src), "data:") {
						firstImage = src
					}
				}
				continue
			}
			if headingTags[name] {
				flushText()
				inHeading = true
				headingTag = name
				continue
			}
			if blockTags[name] || name == "br" || name == "hr" || name == "td" || name == "th" {
				flushAny()
				if name == "td" || name == "th" {
					if !inHeading {
						text.WriteString(" ")
					}
				}
				continue
			}
			if voidTags[name] {
				continue
			}
			continue
		}
		// Closing tag.
		if headingTags[name] && inHeading && name == headingTag {
			flushHeading()
			inHeading = false
			headingTag = ""
			continue
		}
		if blockTags[name] || name == "td" || name == "th" {
			flushAny()
			continue
		}
	}
	if skipTag == "" {
		flushAny()
	}
	return blocks, firstImage
}

// findTagEnd returns the index of the '>' ending the tag that begins at start,
// skipping quoted attribute values. Returns -1 when no closing bracket exists.
func findTagEnd(raw string, start int) int {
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

func cleanText(text string) string {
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
		if spacePending {
			builder.WriteByte(' ')
			spacePending = false
		}
		builder.WriteRune(r)
	}
	return strings.TrimSpace(builder.String())
}

// buildSections groups blocks into at most maxSections sections within a hard
// rune budget. When anything is dropped or shortened, truncated is true.
func buildSections(blocks []rawBlock) ([]section, bool) {
	if len(blocks) == 0 {
		return nil, false
	}
	sections := make([]section, 0, maxSections)
	var current *section
	remaining := maxTotalRunes
	truncated := false
	index := 0

	for ; index < len(blocks); index++ {
		block := blocks[index]
		if block.text == "" {
			continue
		}
		if block.heading {
			if len(sections) >= maxSections {
				truncated = true
				break
			}
			if current != nil && len(current.Paragraphs) == 0 && current.Heading == "" {
				current.Heading = block.text
				continue
			}
			sections = append(sections, section{Heading: block.text})
			current = &sections[len(sections)-1]
			continue
		}
		if remaining <= 0 {
			truncated = true
			break
		}
		runes := []rune(block.text)
		if len(runes) > remaining {
			cut := remaining
			if cut > 1 {
				cut--
				block.text = string(runes[:cut]) + "…"
			} else {
				block.text = string(runes[:1])
			}
			truncated = true
		}
		if current == nil {
			sections = append(sections, section{Heading: defaultSection})
			current = &sections[len(sections)-1]
		}
		current.Paragraphs = append(current.Paragraphs, block.text)
		remaining -= len([]rune(block.text))
		if truncated {
			index++
			break
		}
	}
	if truncated && index < len(blocks) {
		// Already marked truncated when we broke early; nothing else to do.
	}
	// Drop any section that ended up without paragraphs (for example a trailing
	// heading whose body was cut off by the budget).
	filtered := sections[:0]
	for _, part := range sections {
		if len(part.Paragraphs) > 0 {
			filtered = append(filtered, part)
		}
	}
	if len(sections) > maxSections {
		filtered = filtered[:maxSections]
	}
	return filtered, truncated
}

// summaryFromBlocks builds the short fallback summary when a card is not used.
func summaryFromSections(sections []section, limit int) string {
	for _, part := range sections {
		for _, paragraph := range part.Paragraphs {
			runes := []rune(paragraph)
			if len(runes) == 0 {
				continue
			}
			if limit > 0 && len(runes) > limit {
				return string(runes[:limit]) + "…"
			}
			return paragraph
		}
	}
	return ""
}

func categoryLabel(template, category string) string {
	if value := strings.TrimSpace(category); value != "" {
		if !isASCII(value) {
			return value
		}
		if mapped, ok := categoryNames[strings.ToLower(value)]; ok {
			return mapped
		}
		return value
	}
	key := strings.ToLower(strings.TrimSpace(template))
	if mapped, ok := categoryNames[key]; ok {
		return mapped
	}
	if key != "" {
		if !isASCII(key) {
			return key
		}
		return key
	}
	return "词条"
}

func isASCII(value string) bool {
	for _, r := range value {
		if r > unicode.MaxASCII {
			return false
		}
	}
	return true
}

var categoryNames = map[string]string{
	"character": "角色",
	"char":      "角色",
	"role":      "角色",
	"weapon":    "武器",
	"artifact":  "圣遗物",
	"relic":     "圣遗物",
	"book":      "书籍",
	"books":     "书籍",
	"region":    "地名",
	"area":      "地名",
	"map":       "地名",
	"material":  "材料",
	"item":      "物品",
	"food":      "食物",
	"enemy":     "敌人",
	"monster":   "敌人",
	"animal":    "生物",
	"archive":   "词条",
	"entry":     "词条",
	"wiki":      "词条",
}
