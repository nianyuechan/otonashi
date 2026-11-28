package webpage

import (
	"html"
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	titlePattern     = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	metaPattern      = regexp.MustCompile(`(?is)<meta\s+([^>]*?)\s*/?>`)
	attributePattern = regexp.MustCompile(`(?is)([a-z_:][-a-z0-9_:.]*)\s*=\s*("([^"]*)"|'([^']*)'|([^\s"'>]+))`)
	scriptPattern    = regexp.MustCompile(`(?is)<script[^>]*>.*?</script>`)
	stylePattern     = regexp.MustCompile(`(?is)<style[^>]*>.*?</style>`)
	noscriptPattern  = regexp.MustCompile(`(?is)<noscript[^>]*>.*?</noscript>`)
	templatePattern  = regexp.MustCompile(`(?is)<template[^>]*>.*?</template>`)
	svgPattern       = regexp.MustCompile(`(?is)<svg[^>]*>.*?</svg>`)
	commentPattern   = regexp.MustCompile(`(?s)<!--.*?-->`)
	blockBreak       = regexp.MustCompile(`(?is)<(?:br|/p|/div|/li|/h[1-6]|/tr|/section|/article|/blockquote)\b[^>]*>`)
	tagPattern       = regexp.MustCompile(`(?s)<[^>]+>`)
	spacePattern     = regexp.MustCompile(`[ \t\f\v]+`)
	blankPattern     = regexp.MustCompile(`\n[ \t\n]*\n+`)
)

type extractedPage struct {
	Title       string
	Description string
	Keywords    string
	Text        string
	Truncated   bool
	SPAHint     bool
}

func extractHTML(body []byte, maxTextRunes int) extractedPage {
	document := string(body)
	result := extractedPage{}
	if match := titlePattern.FindStringSubmatch(document); len(match) > 1 {
		result.Title = cleanInline(match[1])
	}
	for _, match := range metaPattern.FindAllStringSubmatch(document, -1) {
		if len(match) < 2 {
			continue
		}
		attributes := parseAttributes(match[1])
		name := strings.ToLower(strings.TrimSpace(attributes["name"]))
		property := strings.ToLower(strings.TrimSpace(attributes["property"]))
		content := cleanInline(attributes["content"])
		switch {
		case result.Description == "" && (name == "description" || property == "og:description"):
			result.Description = content
		case result.Keywords == "" && name == "keywords":
			result.Keywords = content
		}
	}
	result.Text = visibleText(document)
	result.SPAHint = looksLikeShell(document, result.Text)
	result.Text, result.Truncated = truncateRunes(result.Text, maxTextRunes)
	if result.Description != "" {
		result.Description, _ = truncateRunes(result.Description, 500)
	}
	if result.Keywords != "" {
		result.Keywords, _ = truncateRunes(result.Keywords, 300)
	}
	return result
}

func parseAttributes(fragment string) map[string]string {
	attributes := make(map[string]string)
	for _, match := range attributePattern.FindAllStringSubmatch(fragment, -1) {
		if len(match) < 6 {
			continue
		}
		value := match[3]
		if value == "" {
			value = match[4]
		}
		if value == "" {
			value = match[5]
		}
		attributes[strings.ToLower(match[1])] = html.UnescapeString(value)
	}
	return attributes
}

func visibleText(document string) string {
	document = commentPattern.ReplaceAllString(document, " ")
	for _, pattern := range []*regexp.Regexp{scriptPattern, stylePattern, noscriptPattern, templatePattern, svgPattern} {
		document = pattern.ReplaceAllString(document, " ")
	}
	document = blockBreak.ReplaceAllString(document, "\n")
	document = tagPattern.ReplaceAllString(document, " ")
	document = html.UnescapeString(document)
	document = strings.ReplaceAll(document, "\r", "")
	document = spacePattern.ReplaceAllString(document, " ")
	document = blankPattern.ReplaceAllString(document, "\n\n")
	return strings.TrimSpace(document)
}

func cleanInline(value string) string {
	value = commentPattern.ReplaceAllString(value, " ")
	value = tagPattern.ReplaceAllString(value, " ")
	value = html.UnescapeString(value)
	value = spacePattern.ReplaceAllString(value, " ")
	return strings.TrimSpace(value)
}

func looksLikeShell(document, text string) bool {
	if utf8.RuneCountInString(text) >= 120 {
		return false
	}
	lower := strings.ToLower(document)
	for _, marker := range []string{"__next_data__", "__nuxt__", "ng-version", "data-reactroot", `id="app"`, `id='app'`, `id="root"`, `id='root'`} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func truncateRunes(value string, limit int) (string, bool) {
	if limit <= 0 {
		return "", value != ""
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value, false
	}
	return string(runes[:limit]), true
}
