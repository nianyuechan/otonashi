package webpage

import (
	"html"
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	attributePattern    = regexp.MustCompile(`(?is)([a-z_:][-a-z0-9_:.]*)\s*=\s*("([^"]*)"|'([^']*)'|([^\s"'>]+))`)
	commentPattern      = regexp.MustCompile(`(?s)<!--.*?-->`)
	tagPattern          = regexp.MustCompile(`(?s)<[^>]+>`)
	spacePattern        = regexp.MustCompile(`[ \t\f\v]+`)
	blankLinePattern    = regexp.MustCompile(`\n[ \t\n]*\n+`)
	embeddedContentTags = map[string]bool{"script": true, "style": true, "noscript": true, "template": true, "svg": true, "textarea": true}
	noiseContainerTags  = map[string]bool{"head": true, "header": true, "nav": true, "footer": true, "aside": true, "form": true, "menu": true, "dialog": true, "canvas": true}
	rawCleanSkipTags    = map[string]bool{"head": true, "title": true, "script": true, "style": true, "noscript": true, "template": true, "svg": true, "textarea": true}
	noiseRoleTokens     = map[string]bool{"navigation": true, "banner": true, "contentinfo": true, "search": true, "menu": true, "menubar": true, "complementary": true}
	voidElementTags     = map[string]bool{"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true, "img": true, "input": true, "link": true, "meta": true, "param": true, "source": true, "track": true, "wbr": true}
	blockElementTags    = map[string]bool{"br": true, "p": true, "div": true, "li": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "tr": true, "section": true, "article": true, "blockquote": true, "pre": true, "dt": true, "dd": true}
	articleMinimumRunes = 80
	mainMinimumRunes    = 40
)

type extractedPage struct {
	Title       string
	Description string
	Keywords    string
	ImageURL    string
	Text        string
	Truncated   bool
	SPAHint     bool
}

func extractHTML(body []byte, maxTextRunes int) extractedPage {
	scan := newHTMLTextScan(string(body))
	scan.run()

	result := extractedPage{
		Title:       scan.title,
		Description: scan.description,
		Keywords:    scan.keywords,
		ImageURL:    scan.imageURL,
	}
	articleText := scan.longestArticleText()
	mainText := normalizedText(scan.main.String())
	bodyText := normalizedText(scan.body.String())
	documentText := ""
	if !scan.hasBody {
		documentText = normalizedText(scan.documentBuf.String())
	}
	rawText := normalizedText(scan.raw.String())

	structuredText := ""
	switch {
	case utf8.RuneCountInString(articleText) >= articleMinimumRunes:
		structuredText = articleText
	case utf8.RuneCountInString(mainText) >= mainMinimumRunes:
		structuredText = mainText
	case utf8.RuneCountInString(bodyText) >= mainMinimumRunes:
		structuredText = bodyText
	case utf8.RuneCountInString(documentText) >= mainMinimumRunes:
		structuredText = documentText
	}
	result.Text = structuredText
	if result.Text == "" {
		result.Text = rawText
	}

	// The shell check intentionally considers both the selected text and the
	// best structured candidate. When a page is only a navigation shell, the
	// raw fallback can be longer than 120 runes while the structured content is
	// empty; the structured candidate still carries the correct shell signal.
	result.SPAHint = looksLikeShell(string(body), result.Text) || looksLikeShell(string(body), structuredText)
	result.Text, result.Truncated = truncateRunes(result.Text, maxTextRunes)
	if result.Description != "" {
		result.Description, _ = truncateRunes(result.Description, 500)
	}
	if result.Keywords != "" {
		result.Keywords, _ = truncateRunes(result.Keywords, 300)
	}
	return result
}

type htmlFrame struct {
	tag     string
	noise   bool
	rawSkip bool
	inBody  bool
	inMain  bool
	article *strings.Builder
}

type htmlTextScan struct {
	document      string
	lowerDocument string
	stack         []htmlFrame

	title       string
	titleSeen   bool
	description string
	keywords    string
	imageURL    string

	hasBody      bool
	bodyDepth    int
	mainDepth    int
	noiseDepth   int
	rawSkipDepth int

	body        strings.Builder
	main        strings.Builder
	documentBuf strings.Builder
	raw         strings.Builder
	articles    []*strings.Builder
}

func newHTMLTextScan(document string) *htmlTextScan {
	return &htmlTextScan{document: document, lowerDocument: asciiLower(document)}
}

func (s *htmlTextScan) run() {
	for index := 0; index < len(s.document); {
		if s.document[index] != '<' {
			next := strings.IndexByte(s.document[index:], '<')
			if next < 0 {
				next = len(s.document) - index
			}
			s.emitText(s.document[index : index+next])
			index += next
			continue
		}
		if strings.HasPrefix(s.document[index:], "<!--") {
			end := strings.Index(s.document[index+4:], "-->")
			if end < 0 {
				return
			}
			index += 4 + end + 3
			continue
		}
		if index+1 >= len(s.document) {
			s.emitText(s.document[index:])
			return
		}
		switch next := s.document[index+1]; {
		case next == '!':
			index = skipDeclaration(s.document, index+2)
			continue
		case next == '/':
			index = s.closeElement(index)
			continue
		case isASCIILetter(next):
			index = s.openElement(index)
			continue
		default:
			s.emitText(s.document[index : index+1])
			index++
			continue
		}
	}
}

func (s *htmlTextScan) openElement(index int) int {
	tag, attributes, selfClosing, end, ok := parseStartTag(s.document, index)
	if !ok {
		s.emitText(s.document[index : index+1])
		return index + 1
	}
	contentStart := end + 1
	if tag == "title" {
		s.emitText(" ")
		title, next := rawElementContent(s.document, s.lowerDocument, contentStart, "title")
		if !s.titleSeen {
			s.titleSeen = true
			s.title = cleanInline(title)
		}
		s.emitText(" ")
		return next
	}
	if embeddedContentTags[tag] {
		s.emitText(" ")
		_, next := rawElementContent(s.document, s.lowerDocument, contentStart, tag)
		s.emitText(" ")
		return next
	}
	attrs := parseAttributes(attributes)
	if tag == "meta" {
		s.captureMeta(attrs)
		return contentStart
	}
	if tag == "br" {
		s.emitBreak()
		return contentStart
	}
	if voidElementTags[tag] {
		return contentStart
	}
	if selfClosing {
		if tag == "body" {
			s.hasBody = true
		}
		return contentStart
	}

	frame := htmlFrame{
		tag:     tag,
		noise:   isNoiseElement(tag, attrs, attributes),
		rawSkip: rawCleanSkipTags[tag],
		inBody:  tag == "body",
		inMain:  tag == "main",
	}
	if tag == "article" && !s.hasOpenArticle() {
		article := &strings.Builder{}
		s.articles = append(s.articles, article)
		frame.article = article
	}
	if tag == "body" {
		s.hasBody = true
	}
	if frame.noise {
		s.emitText(" ")
		s.noiseDepth++
	}
	if frame.rawSkip {
		s.rawSkipDepth++
	}
	if frame.inBody {
		s.bodyDepth++
	}
	if frame.inMain {
		s.mainDepth++
	}
	s.stack = append(s.stack, frame)
	return contentStart
}

func (s *htmlTextScan) closeElement(index int) int {
	tag, end, ok := parseCloseTag(s.document, index)
	if !ok {
		s.emitText(s.document[index : index+1])
		return index + 1
	}
	match := -1
	for position := len(s.stack) - 1; position >= 0; position-- {
		if s.stack[position].tag == tag {
			match = position
			break
		}
	}
	if match < 0 {
		return end + 1
	}
	for position := len(s.stack) - 1; position >= match; position-- {
		s.popFrame(s.stack[position])
	}
	s.stack = s.stack[:match]
	if blockElementTags[tag] {
		s.emitBreak()
	}
	return end + 1
}

func (s *htmlTextScan) popFrame(frame htmlFrame) {
	if frame.noise {
		s.noiseDepth--
	}
	if frame.rawSkip {
		s.rawSkipDepth--
	}
	if frame.inBody {
		s.bodyDepth--
	}
	if frame.inMain {
		s.mainDepth--
	}
	if frame.noise {
		s.emitText(" ")
	}
}

func (s *htmlTextScan) hasOpenArticle() bool {
	for position := len(s.stack) - 1; position >= 0; position-- {
		if s.stack[position].tag == "article" {
			return true
		}
	}
	return false
}

func (s *htmlTextScan) currentArticle() *strings.Builder {
	for position := len(s.stack) - 1; position >= 0; position-- {
		if s.stack[position].article != nil {
			return s.stack[position].article
		}
	}
	return nil
}

func (s *htmlTextScan) emitText(text string) {
	if text == "" {
		return
	}
	if s.rawSkipDepth == 0 {
		s.raw.WriteString(text)
	}
	if s.noiseDepth > 0 {
		return
	}
	s.documentBuf.WriteString(text)
	if s.bodyDepth > 0 {
		s.body.WriteString(text)
	}
	if s.mainDepth > 0 {
		s.main.WriteString(text)
	}
	if article := s.currentArticle(); article != nil {
		article.WriteString(text)
	}
}

func (s *htmlTextScan) emitBreak() {
	if s.rawSkipDepth == 0 {
		s.raw.WriteByte('\n')
	}
	if s.noiseDepth > 0 {
		return
	}
	s.documentBuf.WriteByte('\n')
	if s.bodyDepth > 0 {
		s.body.WriteByte('\n')
	}
	if s.mainDepth > 0 {
		s.main.WriteByte('\n')
	}
	if article := s.currentArticle(); article != nil {
		article.WriteByte('\n')
	}
}

func (s *htmlTextScan) captureMeta(attributes map[string]string) {
	name := strings.ToLower(strings.TrimSpace(attributes["name"]))
	property := strings.ToLower(strings.TrimSpace(attributes["property"]))
	content := cleanInline(attributes["content"])
	switch {
	case s.description == "" && (name == "description" || property == "og:description"):
		s.description = content
	case s.keywords == "" && name == "keywords":
		s.keywords = content
	case s.imageURL == "" && (property == "og:image" || property == "og:image:url" ||
		name == "twitter:image" || name == "twitter:image:src"):
		s.imageURL = content
	}
}

func (s *htmlTextScan) longestArticleText() string {
	longest := ""
	longestRunes := 0
	for _, article := range s.articles {
		text := normalizedText(article.String())
		runes := utf8.RuneCountInString(text)
		if runes > longestRunes {
			longest = text
			longestRunes = runes
		}
	}
	return longest
}

func parseStartTag(document string, start int) (tag, attributes string, selfClosing bool, end int, ok bool) {
	position := start + 1
	if position >= len(document) || !isASCIILetter(document[position]) {
		return "", "", false, 0, false
	}
	nameStart := position
	for position < len(document) && isTagNameByte(document[position]) {
		position++
	}
	end = findTagEnd(document, position)
	if end < 0 {
		return "", "", false, 0, false
	}
	tag = strings.ToLower(document[nameStart:position])
	attributes = document[position:end]
	trimmed := strings.TrimRight(attributes, " \t\r\n")
	if strings.HasSuffix(trimmed, "/") {
		selfClosing = true
		attributes = trimmed[:len(trimmed)-1]
	}
	return tag, attributes, selfClosing, end, true
}

func parseCloseTag(document string, start int) (tag string, end int, ok bool) {
	position := start + 2
	for position < len(document) && (document[position] == ' ' || document[position] == '\t' || document[position] == '\r' || document[position] == '\n') {
		position++
	}
	nameStart := position
	for position < len(document) && isTagNameByte(document[position]) {
		position++
	}
	if nameStart == position {
		return "", 0, false
	}
	end = findTagEnd(document, position)
	if end < 0 {
		return "", 0, false
	}
	return strings.ToLower(document[nameStart:position]), end, true
}

func findTagEnd(document string, start int) int {
	var quote byte
	for position := start; position < len(document); position++ {
		switch character := document[position]; {
		case quote != 0:
			if character == quote {
				quote = 0
			}
		case character == '"' || character == '\'':
			quote = character
		case character == '>':
			return position
		}
	}
	return -1
}

func skipDeclaration(document string, start int) int {
	if strings.HasPrefix(document[start:], "[CDATA[") {
		if end := strings.Index(document[start:], "]]>"); end >= 0 {
			return start + end + 3
		}
		return len(document)
	}
	if end := findTagEnd(document, start); end >= 0 {
		return end + 1
	}
	return len(document)
}

func rawElementContent(document, lower string, start int, tag string) (string, int) {
	needle := "</" + tag
	search := start
	for {
		offset := strings.Index(lower[search:], needle)
		if offset < 0 {
			return document[start:], len(document)
		}
		closeStart := search + offset
		afterName := closeStart + len(needle)
		if afterName < len(document) && isTagNameByte(document[afterName]) {
			search = afterName
			continue
		}
		closeEnd := findTagEnd(document, afterName)
		if closeEnd < 0 {
			return document[start:], len(document)
		}
		return document[start:closeStart], closeEnd + 1
	}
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

func isNoiseElement(tag string, attributes map[string]string, rawAttributes string) bool {
	if noiseContainerTags[tag] {
		return true
	}
	if hasHiddenAttribute(rawAttributes) || strings.EqualFold(strings.TrimSpace(attributes["aria-hidden"]), "true") {
		return true
	}
	for _, token := range strings.Fields(strings.ToLower(attributes["role"])) {
		if noiseRoleTokens[token] {
			return true
		}
	}
	for _, token := range strings.Fields(strings.ToLower(attributes["class"])) {
		if token == "sr-only" || token == "visually-hidden" {
			return true
		}
	}
	return false
}

func hasHiddenAttribute(fragment string) bool {
	for position := 0; position < len(fragment); {
		for position < len(fragment) && isHTMLSpace(fragment[position]) {
			position++
		}
		if position >= len(fragment) {
			break
		}
		if fragment[position] == '/' || fragment[position] == '>' {
			position++
			continue
		}
		nameStart := position
		for position < len(fragment) && !isHTMLSpace(fragment[position]) && fragment[position] != '=' && fragment[position] != '/' {
			position++
		}
		name := fragment[nameStart:position]
		for position < len(fragment) && isHTMLSpace(fragment[position]) {
			position++
		}
		if position < len(fragment) && fragment[position] == '=' {
			position++
			for position < len(fragment) && isHTMLSpace(fragment[position]) {
				position++
			}
			if position < len(fragment) && (fragment[position] == '"' || fragment[position] == '\'') {
				quote := fragment[position]
				position++
				for position < len(fragment) && fragment[position] != quote {
					position++
				}
				if position < len(fragment) {
					position++
				}
			} else {
				for position < len(fragment) && !isHTMLSpace(fragment[position]) {
					position++
				}
			}
		}
		if strings.EqualFold(name, "hidden") {
			return true
		}
	}
	return false
}

func isHTMLSpace(value byte) bool {
	return value == ' ' || value == '\t' || value == '\r' || value == '\n' || value == '\f'
}

func isASCIILetter(value byte) bool {
	return (value >= 'a' && value <= 'z') || (value >= 'A' && value <= 'Z')
}

// asciiLower preserves byte offsets so raw-element closing tags can be located
// in the original document without Unicode case-folding changing its length.
func asciiLower(value string) string {
	data := []byte(value)
	for index, character := range data {
		if character >= 'A' && character <= 'Z' {
			data[index] = character + ('a' - 'A')
		}
	}
	return string(data)
}

func isTagNameByte(value byte) bool {
	return isASCIILetter(value) || (value >= '0' && value <= '9') || value == '-' || value == ':' || value == '_' || value == '.'
}

func normalizedText(value string) string {
	value = html.UnescapeString(value)
	value = strings.ReplaceAll(value, "\u00a0", " ")
	value = strings.ReplaceAll(value, "\r", "")
	value = spacePattern.ReplaceAllString(value, " ")
	value = blankLinePattern.ReplaceAllString(value, "\n\n")
	return strings.TrimSpace(value)
}

// visibleText preserves the package's historical raw-text helper. The main
// extraction path now selects article/main/body candidates, while this wrapper
// keeps the same broad fallback behavior for package-level callers and tests.
func visibleText(document string) string {
	scan := newHTMLTextScan(document)
	scan.run()
	return normalizedText(scan.raw.String())
}

func cleanInline(value string) string {
	value = commentPattern.ReplaceAllString(value, " ")
	value = tagPattern.ReplaceAllString(value, " ")
	value = html.UnescapeString(value)
	value = strings.ReplaceAll(value, "\u00a0", " ")
	value = strings.ReplaceAll(value, "\r", "")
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
