package rconsole

import (
	"encoding/json"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	maxCardPayloadBytes = 64 << 10
	maxCardJSONDepth    = 16
	maxCardJSONNodes    = 1024
)

var (
	shortLinkPattern   = regexp.MustCompile(`(?i)\b(?:https?://)?(?:www\.)?(?:b23\.tv|bili2233\.cn)/[A-Za-z0-9]+`)
	directVideoPattern = regexp.MustCompile(`(?i)\b(?:https?://)?(?:www\.|m\.)?bilibili\.com/video/(?:BV[0-9A-Za-z]{10}|av[0-9]+)`)
	bvPattern          = regexp.MustCompile(`\bBV[0-9A-Za-z]{10}\b`)
	avPattern          = regexp.MustCompile(`(?i)\bav[0-9]{1,12}\b`)
	idInURLPattern     = regexp.MustCompile(`(?i)(BV[0-9A-Za-z]{10}|av[0-9]+)`)

	xhhURLPattern  = regexp.MustCompile(`(?i)(?:^|[^0-9A-Za-z._/@-])((?:https?://)?(?:www\.|api\.)?(?:xiaoheihe\.cn|heybox\.cn)/[^\s<>"'，。！？；：、）】》]*)`)
	xhhPathPattern = regexp.MustCompile(`(?i)/bbs/link/([A-Za-z0-9]{1,64})`)
	xhhIDPattern   = regexp.MustCompile(`^[A-Za-z0-9]{1,64}$`)
)

// xhhRef is one Heybox post target. ID is the value accepted by
// /bbs/app/link/tree; URL is the canonical page shown to users.
type xhhRef struct {
	ID  string
	URL string
}

func (r xhhRef) key() string { return "xhh:" + r.ID }

func canonicalXhhURL(id string) string {
	if id == "" {
		return ""
	}
	return "https://www.xiaoheihe.cn/app/bbs/link/" + id
}

// parseXiaoheiheRefs finds Heybox post links in message text. Only official
// page hosts are considered; forged lookalikes such as evilxiaoheihe.cn never
// match because the regex requires a word boundary before the official host.
func parseXiaoheiheRefs(text string) []xhhRef {
	if text == "" {
		return nil
	}
	matches := make([]matchSpanXhh, 0, 4)
	for _, index := range xhhURLPattern.FindAllStringSubmatchIndex(text, -1) {
		if len(index) < 4 || index[2] < 0 || index[3] <= index[2] {
			continue
		}
		candidate := trimXhhURL(text[index[2]:index[3]])
		ref, ok := parseXiaoheiheURL(candidate)
		if !ok {
			continue
		}
		matches = append(matches, matchSpanXhh{start: index[2], end: index[3], ref: ref})
	}
	if len(matches) == 0 {
		return nil
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].start < matches[j].start })
	result := make([]xhhRef, 0, len(matches))
	seen := make(map[string]struct{}, len(matches))
	lastEnd := -1
	for _, match := range matches {
		if match.start < lastEnd {
			continue
		}
		if _, duplicate := seen[match.ref.key()]; duplicate {
			continue
		}
		seen[match.ref.key()] = struct{}{}
		result = append(result, match.ref)
		lastEnd = match.end
	}
	return result
}

type matchSpanXhh struct {
	start int
	end   int
	ref   xhhRef
}

func parseXiaoheiheRefsFromSegments(segments []sdk.Segment) []xhhRef {
	var result []xhhRef
	seen := make(map[string]struct{})
	appendRefs := func(refs []xhhRef) {
		for _, ref := range refs {
			if _, duplicate := seen[ref.key()]; duplicate {
				continue
			}
			seen[ref.key()] = struct{}{}
			result = append(result, ref)
		}
	}
	for _, segment := range segments {
		switch strings.ToLower(strings.TrimSpace(segment.Type)) {
		case "text":
			text, _ := segment.Data["text"].(string)
			appendRefs(parseXiaoheiheRefs(text))
		case "json":
			appendRefs(parseXiaoheiheCardRefs(segment.Data))
		}
	}
	return result
}

// parseXiaoheiheCardRefs reads only URL-bearing fields from a QQ share card,
// then applies the same official-host gate as text messages. Titles, bodies,
// and arbitrary nested strings are never treated as links.
func parseXiaoheiheCardRefs(data map[string]any) []xhhRef {
	if data == nil {
		return nil
	}
	candidates := make([]cardURLCandidate, 0, 4)
	budget := maxCardJSONNodes
	for _, payload := range cardJSONPayloads(data) {
		collectCardURLCandidates(payload, "", 0, &candidates, &budget)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].priority == candidates[j].priority {
			return candidates[i].path < candidates[j].path
		}
		return candidates[i].priority < candidates[j].priority
	})
	var result []xhhRef
	seen := make(map[string]struct{})
	for _, candidate := range candidates {
		if !isAllowedXhhPageURL(candidate.raw) {
			continue
		}
		ref, ok := parseXiaoheiheURL(candidate.raw)
		if !ok {
			continue
		}
		if _, duplicate := seen[ref.key()]; duplicate {
			continue
		}
		seen[ref.key()] = struct{}{}
		result = append(result, ref)
	}
	return result
}

func parseXiaoheiheURL(raw string) (xhhRef, bool) {
	parsed, err := parsePossibleURL(trimXhhURL(raw))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return xhhRef{}, false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return xhhRef{}, false
	}
	if !isXhhPageHost(parsed.Hostname()) {
		return xhhRef{}, false
	}
	id := ""
	if match := xhhPathPattern.FindStringSubmatch(parsed.Path); len(match) == 2 {
		id = match[1]
	}
	if id == "" {
		for _, key := range []string{"link_id", "linkId", "linkid"} {
			if value := parsed.Query().Get(key); value != "" {
				id = value
				break
			}
		}
	}
	if !xhhIDPattern.MatchString(id) {
		return xhhRef{}, false
	}
	return xhhRef{ID: id, URL: canonicalXhhURL(id)}, true
}

func trimXhhURL(raw string) string {
	raw = strings.ReplaceAll(raw, `\/`, "/")
	raw = html.UnescapeString(raw)
	raw = strings.TrimSpace(raw)
	return strings.TrimRight(raw, `.,;:!?)]}"'，。！？；：、）】》`)
}

// isXhhPageHost is an exact allowlist. Suffix matching would accept
// evilxiaoheihe.cn, so only the four official page hosts are listed.
func isXhhPageHost(host string) bool {
	switch strings.ToLower(strings.TrimSuffix(host, ".")) {
	case "xiaoheihe.cn", "www.xiaoheihe.cn", "api.xiaoheihe.cn", "heybox.cn", "www.heybox.cn":
		return true
	default:
		return false
	}
}

func isAllowedXhhPageURL(raw string) bool {
	parsed, err := parsePossibleURL(trimXhhURL(raw))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	return isXhhPageHost(parsed.Hostname())
}

// isXhhImageHost covers the official Heybox media CDN observed in link/tree
// payloads. It is exact-host matching for the same reason as the page gate.
func isXhhImageHost(host string) bool {
	switch strings.ToLower(strings.TrimSuffix(host, ".")) {
	case "max-c.com", "imgheybox.max-c.com", "imgheybox1.max-c.com", "cdn.max-c.com":
		return true
	default:
		return false
	}
}

func isAllowedXhhImageURL(raw string) bool {
	parsed, err := parsePossibleURL(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	if len(raw) > 16384 || strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	return isXhhImageHost(parsed.Hostname())
}

// normalizeXhhImageURL turns protocol-relative links into https, drops the
// fragment, and returns an empty string for any non-official host.
func normalizeXhhImageURL(raw string) string {
	raw = strings.ReplaceAll(raw, `\/`, "/")
	raw = html.UnescapeString(strings.TrimSpace(raw))
	if raw == "" {
		return ""
	}
	parsed, err := parsePossibleURL(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return ""
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ""
	}
	if !isXhhImageHost(parsed.Hostname()) {
		return ""
	}
	parsed.Scheme = "https"
	parsed.Fragment = ""
	return parsed.String()
}

type videoRef struct {
	// ID is a canonical BV or av identifier. It is empty until a short link
	// has been resolved.
	ID string
	// URL is either the canonical video URL or the normalized short URL.
	URL string
	// Page is the requested part number from a direct URL. Zero means the
	// caller did not ask for a specific part.
	Page int
}

func (r videoRef) isShort() bool {
	return r.ID == "" && r.URL != ""
}

func (r videoRef) key() string {
	if r.ID != "" {
		return r.ID
	}
	return "short:" + r.URL
}

type matchSpan struct {
	start int
	end   int
	ref   videoRef
}

// parseVideoRefs finds Bilibili identifiers and links in message text. It
// returns unique targets in textual order; a direct URL and the BV inside it
// collapse to one target. A message with several distinct videos is bounded
// by the handler to one card so one message cannot fan out into a video
// download storm.
func parseVideoRefs(text string) []videoRef {
	if text == "" {
		return nil
	}
	matches := make([]matchSpan, 0, 6)
	add := func(start, end int, ref videoRef) {
		if ref.ID == "" && ref.URL == "" {
			return
		}
		matches = append(matches, matchSpan{start: start, end: end, ref: ref})
	}
	for _, index := range directVideoPattern.FindAllStringIndex(text, -1) {
		if id := extractVideoID(text[index[0]:index[1]]); id != "" {
			page := pageFromURLSuffix(text, index[1])
			add(index[0], index[1], videoRef{ID: id, URL: videoURLForPage(id, page), Page: page})
		}
	}
	for _, index := range shortLinkPattern.FindAllStringIndex(text, -1) {
		if normalized := normalizeShortURL(text[index[0]:index[1]]); normalized != "" {
			add(index[0], index[1], videoRef{URL: normalized})
		}
	}
	for _, index := range bvPattern.FindAllStringIndex(text, -1) {
		add(index[0], index[1], videoRef{ID: text[index[0]:index[1]], URL: canonicalVideoURL(text[index[0]:index[1]])})
	}
	for _, index := range avPattern.FindAllStringIndex(text, -1) {
		id := "av" + strings.ToLower(text[index[0]+2:index[1]])
		add(index[0], index[1], videoRef{ID: id, URL: canonicalVideoURL(id)})
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].start == matches[j].start {
			return matches[i].end > matches[j].end
		}
		return matches[i].start < matches[j].start
	})
	result := make([]videoRef, 0, len(matches))
	seen := make(map[string]struct{}, len(matches))
	lastEnd := -1
	for _, match := range matches {
		if match.start < lastEnd {
			continue
		}
		key := match.ref.key()
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, match.ref)
		lastEnd = match.end
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func parseVideoRefsFromSegments(segments []sdk.Segment) []videoRef {
	var result []videoRef
	seen := make(map[string]struct{})
	appendRefs := func(refs []videoRef) {
		for _, ref := range refs {
			key := ref.key()
			if _, duplicate := seen[key]; duplicate {
				continue
			}
			seen[key] = struct{}{}
			result = append(result, ref)
		}
	}
	for _, segment := range segments {
		switch strings.ToLower(strings.TrimSpace(segment.Type)) {
		case "text":
			text, _ := segment.Data["text"].(string)
			appendRefs(parseVideoRefs(text))
		case "json":
			appendRefs(parseCardSegmentRefs(segment.Data))
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

type cardURLCandidate struct {
	priority int
	path     string
	raw      string
}

// parseCardSegmentRefs extracts official Bilibili links from a OneBot json
// segment. Only the url-bearing card fields are inspected: never the title,
// description, or arbitrary nested strings. A candidate must itself point at
// one of the four official hosts before it can reach the short-link resolver,
// so a forged qqdocurl/jumpUrl cannot become an SSRF hop.
func parseCardSegmentRefs(data map[string]any) []videoRef {
	if data == nil {
		return nil
	}
	candidates := make([]cardURLCandidate, 0, 4)
	budget := maxCardJSONNodes
	for _, payload := range cardJSONPayloads(data) {
		collectCardURLCandidates(payload, "", 0, &candidates, &budget)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].priority == candidates[j].priority {
			return candidates[i].path < candidates[j].path
		}
		return candidates[i].priority < candidates[j].priority
	})
	var result []videoRef
	seen := make(map[string]struct{})
	for _, candidate := range candidates {
		if !isAllowedCardURL(candidate.raw) {
			continue
		}
		for _, ref := range parseVideoRefs(candidate.raw) {
			if !isAllowedCardURL(ref.URL) {
				continue
			}
			key := ref.key()
			if _, duplicate := seen[key]; duplicate {
				continue
			}
			seen[key] = struct{}{}
			result = append(result, ref)
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func cardJSONPayloads(data map[string]any) []any {
	values := []any{data}
	for _, key := range []string{"data", "content", "json"} {
		raw, ok := data[key]
		if !ok {
			continue
		}
		switch typed := raw.(type) {
		case string:
			if decoded, ok := decodeCardJSON(typed); ok {
				values = append(values, decoded)
			}
		case map[string]any, []any:
			values = append(values, typed)
		}
	}
	return values
}

func decodeCardJSON(raw string) (any, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxCardPayloadBytes {
		return nil, false
	}
	// Some protocol implementations HTML-escape quotes and commas inside the
	// CQ payload; undo that before handing the bytes to the JSON parser. The
	// replacement also covers the common "\/" JSON escaping.
	payload := strings.ReplaceAll(html.UnescapeString(raw), `\/`, "/")
	var value any
	if err := json.Unmarshal([]byte(payload), &value); err == nil {
		return value, true
	}
	// A few clients percent-encode the entire data parameter. Retry only after
	// the direct parse failed, so a literal % in a title is left untouched.
	unescaped, err := url.QueryUnescape(payload)
	if err != nil || unescaped == payload {
		return nil, false
	}
	if err := json.Unmarshal([]byte(unescaped), &value); err == nil {
		return value, true
	}
	return nil, false
}

func collectCardURLCandidates(value any, path string, depth int, out *[]cardURLCandidate, budget *int) {
	if depth > maxCardJSONDepth || *budget <= 0 {
		return
	}
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if *budget <= 0 {
				return
			}
			*budget--
			lowerKey := strings.ToLower(strings.TrimSpace(key))
			childPath := path + "." + lowerKey
			if priority, ok := cardURLPriority(lowerKey); ok {
				if text, ok := child.(string); ok {
					if decoded := decodeCardScalar(text); decoded != "" {
						*out = append(*out, cardURLCandidate{priority: priority, path: childPath, raw: decoded})
					}
				}
			}
			collectCardURLCandidates(child, childPath, depth+1, out, budget)
		}
	case []any:
		for index, child := range typed {
			if *budget <= 0 {
				return
			}
			*budget--
			collectCardURLCandidates(child, path+"["+strconv.Itoa(index)+"]", depth+1, out, budget)
		}
	}
}

func cardURLPriority(key string) (int, bool) {
	switch key {
	case "qqdocurl":
		return 0, true
	case "jumpurl":
		return 1, true
	case "url":
		return 2, true
	default:
		return 0, false
	}
}

func decodeCardScalar(value string) string {
	value = strings.ReplaceAll(value, `\/`, "/")
	value = html.UnescapeString(value)
	return strings.TrimSpace(value)
}

// isAllowedCardURL is deliberately stricter than the text-message host check:
// QQ card fields are untrusted input and may only name the four official hosts
// used by Bilibili's own share cards. Credentials, explicit ports, and every
// other host are rejected before any network request is made.
func isAllowedCardURL(raw string) bool {
	parsed, err := parsePossibleURL(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return false
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "bilibili.com", "www.bilibili.com", "m.bilibili.com", "b23.tv":
		return parsed.Scheme == "http" || parsed.Scheme == "https"
	default:
		return false
	}
}

func extractVideoID(raw string) string {
	parsed, err := parsePossibleURL(raw)
	if err != nil {
		return ""
	}
	if queryID := idInURLPattern.FindString(parsed.Query().Get("bvid")); queryID != "" {
		return normalizeVideoID(queryID)
	}
	if parsed.Query().Get("aid") != "" {
		return "av" + parsed.Query().Get("aid")
	}
	if id := idInURLPattern.FindString(parsed.Path); id != "" {
		return normalizeVideoID(id)
	}
	return ""
}

func normalizeVideoID(id string) string {
	if strings.HasPrefix(strings.ToLower(id), "av") {
		return "av" + id[2:]
	}
	return id
}

func canonicalVideoURL(id string) string {
	return "https://www.bilibili.com/video/" + id
}

func videoURLForPage(id string, page int) string {
	if page > 1 {
		return canonicalVideoURL(id) + "?p=" + strconv.Itoa(page)
	}
	return canonicalVideoURL(id)
}

func pageFromURLSuffix(text string, end int) int {
	if end >= len(text) {
		return 0
	}
	tail := text[end:]
	if !strings.HasPrefix(tail, "?") {
		return 0
	}
	if cut := strings.IndexAny(tail, " \t\r\n，。！？；：、）】》,"); cut >= 0 {
		tail = tail[:cut]
	}
	parsed, err := url.Parse(tail)
	if err != nil {
		return 0
	}
	value, err := strconv.Atoi(parsed.Query().Get("p"))
	if err != nil || value < 1 || value > 10000 {
		return 0
	}
	return value
}

func parsePossibleURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + strings.TrimPrefix(trimmed, "//")
	}
	return url.Parse(trimmed)
}

func normalizeShortURL(raw string) string {
	parsed, err := parsePossibleURL(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || !isShortHost(parsed.Host) {
		return ""
	}
	parsed.Scheme = "https"
	parsed.Fragment = ""
	return parsed.String()
}

func isShortHost(host string) bool {
	host = strings.ToLower(host)
	switch host {
	case "b23.tv", "www.b23.tv", "bili2233.cn", "www.bili2233.cn":
		return true
	default:
		return false
	}
}

func isBilibiliHost(host string) bool {
	host = strings.ToLower(host)
	if isShortHost(host) {
		return true
	}
	return host == "bilibili.com" || strings.HasSuffix(host, ".bilibili.com")
}

func isCoverHost(host string) bool {
	host = strings.ToLower(host)
	return host == "hdslb.com" || strings.HasSuffix(host, ".hdslb.com") ||
		host == "bilibili.com" || strings.HasSuffix(host, ".bilibili.com")
}

// normalizeCoverURL turns protocol-relative Bilibili covers into https URLs,
// drops the CDN's "@672w_378h_1c.webp" derivative suffix, and rejects any host
// that is not Bilibili's image/storage domain.
func normalizeCoverURL(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	parsed, err := parsePossibleURL(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || !isCoverHost(parsed.Host) {
		return ""
	}
	parsed.Scheme = "https"
	if index := strings.Index(parsed.Path, "@"); index >= 0 {
		parsed.Path = parsed.Path[:index]
	}
	if strings.HasSuffix(strings.ToLower(parsed.Path), ".webp") {
		parsed.Path = parsed.Path[:len(parsed.Path)-len(".webp")] + ".jpg"
	}
	parsed.Fragment = ""
	return parsed.String()
}

// douyinTextURLPattern deliberately only consumes URL-safe bytes after the
// host. A share口令 often has Chinese text immediately after the URL, and a
// broad "anything but whitespace" expression would swallow that text and make
// the extracted target unusable. The leading byte class is a host boundary;
// hyphens are excluded so a malicious "evil-douyin.com" substring is not
// mistaken for the official douyin.com host.
var douyinTextURLPattern = regexp.MustCompile(`(?i)(?:^|[^0-9A-Za-z._/@-])((?:https?://)?(?:(?:v|www|m)\.douyin\.com|douyin\.com|(?:www\.|m\.)?iesdouyin\.com)/[A-Za-z0-9._~:/?#\[\]@!$&'()*+,;=%-]*)`)

var douyinPathPattern = regexp.MustCompile(`(?i)/(?:share/)?(video|note|slides)/([0-9]{10,})`)

var douyinShortCodePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{2,64}$`)

var douyinDigitsPattern = regexp.MustCompile(`[0-9]{10,}`)

// douyinRef is one Douyin work target. ID is empty only while the v.douyin.com
// short link is still waiting for its redirect to be validated.
type douyinRef struct {
	ID        string
	URL       string
	MediaHint string
}

func (r douyinRef) isShort() bool { return r.ID == "" && r.URL != "" }

func (r douyinRef) key() string {
	if r.ID != "" {
		return "douyin:" + r.ID
	}
	return "short:" + r.URL
}

func canonicalDouyinURL(id, mediaType string) string {
	if id == "" {
		return ""
	}
	kind := "video"
	if mediaType == "note" {
		kind = "note"
	}
	return "https://www.douyin.com/" + kind + "/" + id
}

func trimDouyinURL(raw string) string {
	raw = strings.ReplaceAll(raw, `\/`, "/")
	raw = html.UnescapeString(strings.TrimSpace(raw))
	raw = strings.TrimRight(raw, `.,;:!?)]}"'，。！？；：、）】》`)
	return strings.TrimSpace(raw)
}

// normalizeDouyinCardURL undoes the two encodings QQ card implementations
// commonly apply. It only decodes when the whole value looks encoded, so a
// literal percent escape inside an otherwise valid query is preserved.
func normalizeDouyinCardURL(raw string) string {
	raw = decodeCardScalar(raw)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "http%3a") || strings.HasPrefix(lower, "https%3a") || strings.HasPrefix(lower, "%2f%2f") {
		for attempt := 0; attempt < 2; attempt++ {
			decoded, err := url.QueryUnescape(raw)
			if err != nil || decoded == raw {
				break
			}
			raw = decoded
		}
	}
	return trimDouyinURL(raw)
}

func parseDouyinRef(raw string) (douyinRef, bool) {
	raw = normalizeDouyinCardURL(raw)
	parsed, err := parsePossibleURL(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return douyinRef{}, false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return douyinRef{}, false
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if !isDouyinPageHost(host) {
		return douyinRef{}, false
	}

	mediaHint := ""
	id := ""
	if match := douyinPathPattern.FindStringSubmatch(parsed.Path); len(match) == 3 {
		kind := strings.ToLower(match[1])
		if kind == "note" || kind == "slides" {
			mediaHint = "note"
		} else {
			mediaHint = "video"
		}
		id = match[2]
	}
	if id == "" {
		for _, key := range []string{"modal_id", "aweme_id", "item_ids"} {
			value := strings.TrimSpace(parsed.Query().Get(key))
			if digits := douyinDigitsPattern.FindString(value); digits != "" {
				id = digits
				break
			}
		}
	}
	if id != "" {
		canonical := canonicalDouyinURL(id, mediaHint)
		return douyinRef{ID: id, URL: canonical, MediaHint: mediaHint}, true
	}
	if host != "v.douyin.com" {
		return douyinRef{}, false
	}
	code := strings.Trim(strings.TrimSpace(parsed.Path), "/")
	if !douyinShortCodePattern.MatchString(code) {
		return douyinRef{}, false
	}
	parsed.Scheme = "https"
	parsed.Fragment = ""
	parsed.RawQuery = ""
	parsed.Path = "/" + code + "/"
	return douyinRef{URL: parsed.String()}, true
}

func isDouyinPageHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	switch host {
	case "v.douyin.com", "www.douyin.com", "m.douyin.com", "douyin.com",
		"iesdouyin.com", "www.iesdouyin.com", "m.iesdouyin.com":
		return true
	default:
		return strings.HasSuffix(host, ".iesdouyin.com")
	}
}

func isDouyinMediaHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if isDouyinPageHost(host) {
		return true
	}
	for _, suffix := range []string{".douyinpic.com", ".byteimg.com", ".snssdk.com", ".douyinvod.com", ".zjcdn.com"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	switch host {
	case "douyinpic.com", "byteimg.com", "snssdk.com", "douyinvod.com", "zjcdn.com":
		return true
	default:
		return false
	}
}

// isAllowedDouyinURL is the single SSRF gate for entry links, redirect hops,
// cover pages and direct media. It rejects credentials, explicit ports,
// lookalike suffixes and every non-official CDN before a request is constructed.
func isAllowedDouyinURL(raw string) bool {
	if len(raw) == 0 || len(raw) > 16384 || strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	return isDouyinMediaHost(parsed.Hostname())
}

func isAllowedDouyinPageURL(raw string) bool {
	parsed, err := parsePossibleURL(trimDouyinURL(raw))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	return isDouyinPageHost(parsed.Hostname())
}

func normalizeDouyinMediaURL(raw string) string {
	raw = strings.ReplaceAll(raw, `\/`, "/")
	raw = html.UnescapeString(strings.TrimSpace(raw))
	if raw == "" {
		return ""
	}
	parsed, err := parsePossibleURL(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return ""
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ""
	}
	if !isDouyinMediaHost(parsed.Hostname()) {
		return ""
	}
	parsed.Scheme = "https"
	parsed.Fragment = ""
	return parsed.String()
}

func parseDouyinRefs(text string) []douyinRef {
	if text == "" {
		return nil
	}
	type span struct {
		start int
		end   int
		ref   douyinRef
	}
	matches := make([]span, 0, 4)
	for _, index := range douyinTextURLPattern.FindAllStringSubmatchIndex(text, -1) {
		if len(index) < 4 || index[2] < 0 || index[3] <= index[2] {
			continue
		}
		ref, ok := parseDouyinRef(text[index[2]:index[3]])
		if !ok {
			continue
		}
		matches = append(matches, span{start: index[2], end: index[3], ref: ref})
	}
	if len(matches) == 0 {
		return nil
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].start < matches[j].start })
	result := make([]douyinRef, 0, len(matches))
	seen := make(map[string]struct{}, len(matches))
	lastEnd := -1
	for _, match := range matches {
		if match.start < lastEnd {
			continue
		}
		if _, duplicate := seen[match.ref.key()]; duplicate {
			continue
		}
		seen[match.ref.key()] = struct{}{}
		result = append(result, match.ref)
		lastEnd = match.end
	}
	return result
}

func parseDouyinRefsFromSegments(segments []sdk.Segment) []douyinRef {
	var result []douyinRef
	seen := make(map[string]struct{})
	appendRefs := func(refs []douyinRef) {
		for _, ref := range refs {
			if _, duplicate := seen[ref.key()]; duplicate {
				continue
			}
			seen[ref.key()] = struct{}{}
			result = append(result, ref)
		}
	}
	for _, segment := range segments {
		switch strings.ToLower(strings.TrimSpace(segment.Type)) {
		case "text":
			text, _ := segment.Data["text"].(string)
			appendRefs(parseDouyinRefs(text))
		case "json":
			appendRefs(parseDouyinCardRefs(segment.Data))
		}
	}
	return result
}

// parseDouyinCardRefs applies the same URL-field-only policy as the Bilibili
// and Heybox card parsers. Titles and arbitrary nested strings never become
// network targets.
func parseDouyinCardRefs(data map[string]any) []douyinRef {
	if data == nil {
		return nil
	}
	candidates := make([]cardURLCandidate, 0, 4)
	budget := maxCardJSONNodes
	for _, payload := range cardJSONPayloads(data) {
		collectCardURLCandidates(payload, "", 0, &candidates, &budget)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].priority == candidates[j].priority {
			return candidates[i].path < candidates[j].path
		}
		return candidates[i].priority < candidates[j].priority
	})
	var result []douyinRef
	seen := make(map[string]struct{})
	for _, candidate := range candidates {
		if !isAllowedDouyinPageURL(candidate.raw) {
			continue
		}
		ref, ok := parseDouyinRef(candidate.raw)
		if !ok {
			continue
		}
		if _, duplicate := seen[ref.key()]; duplicate {
			continue
		}
		seen[ref.key()] = struct{}{}
		result = append(result, ref)
	}
	return result
}

// miyousheTextURLPattern matches official Miyoushe page links. The leading byte
// class is a host boundary: it rejects ASCII letters, digits, '.', '-', '_', '/'
// and '@', so evilmiyoushe.com or user@miyoushe.com can never match while a
// Chinese punctuation mark or space before the URL still does. The URL tail
// excludes CQ punctuation so a shared sentence after the link is not swallowed.
var miyousheTextURLPattern = regexp.MustCompile(`(?i)(?:^|[^0-9A-Za-z._/@-])((?:https?://)?(?:(?:www|m)\.)?(?:miyoushe\.com|bbs\.mihoyo\.com)/[A-Za-z0-9._~:/?#\[\]@!$&'()*+,;=%-]*)`)

// miyousheArticlePathPattern captures an optional game prefix and the numeric
// post id from the whole Web path, e.g. /ys/article/58931234. Anchoring the
// pattern is what rejects /ys/foo/article/1, where the id is not the article
// path itself.
var miyousheArticlePathPattern = regexp.MustCompile(`(?i)^(?:/([a-z0-9]{2,4}))?/article/([0-9]{1,20})(?:/)?$`)

// miyousheArticleFragmentPattern is the H5/App hash route: m.miyoushe.com/ys/#/article/58931234.
var miyousheArticleFragmentPattern = regexp.MustCompile(`(?i)/article/([0-9]{1,20})`)

// miyousheGameNames maps the URL prefix and the numeric game_id to the same
// display name. Both paths are kept in one table so a URL-derived hint and an
// API-derived id can never disagree about a game.
var miyousheGameNames = map[string]string{
	"ys": "原神", "sr": "崩坏：星穹铁道", "zzz": "绝区零",
	"bh3": "崩坏3", "bh2": "崩坏学园2", "wd": "未定事件簿", "dby": "大别野",
}

// miyousheRef is one Miyoushe post target. GameHint is the URL prefix (ys/sr/...)
// and may be empty when the link did not carry one.
type miyousheRef struct {
	PostID   string
	URL      string
	GameHint string
}

func (r miyousheRef) key() string { return "mys:" + r.PostID }

func canonicalMiyousheURL(game, postID string) string {
	if postID == "" {
		return ""
	}
	game = strings.ToLower(strings.TrimSpace(game))
	if _, ok := miyousheGameNames[game]; !ok {
		game = "ys"
	}
	return "https://www.miyoushe.com/" + game + "/article/" + postID
}

func trimMiyousheURL(raw string) string {
	raw = strings.ReplaceAll(raw, `\/`, "/")
	raw = html.UnescapeString(strings.TrimSpace(raw))
	raw = strings.TrimRight(raw, `.,;:!?)]}"'，。！？；：、）】》`)
	return strings.TrimSpace(raw)
}

func normalizeMiyousheCardURL(raw string) string {
	raw = decodeCardScalar(raw)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "http%3a") || strings.HasPrefix(lower, "https%3a") || strings.HasPrefix(lower, "%2f%2f") {
		for attempt := 0; attempt < 2; attempt++ {
			decoded, err := url.QueryUnescape(raw)
			if err != nil || decoded == raw {
				break
			}
			raw = decoded
		}
	}
	return trimMiyousheURL(raw)
}

// isMiyoushePageHost is an exact allowlist. A suffix check would accept
// evilmiyoushe.com, so only the five official page hosts are listed.
func isMiyoushePageHost(host string) bool {
	switch strings.ToLower(strings.TrimSuffix(host, ".")) {
	case "miyoushe.com", "www.miyoushe.com", "m.miyoushe.com",
		"bbs.mihoyo.com", "www.bbs.mihoyo.com":
		return true
	default:
		return false
	}
}

func isAllowedMiyoushePageURL(raw string) bool {
	parsed, err := parsePossibleURL(trimMiyousheURL(raw))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	return isMiyoushePageHost(parsed.Hostname())
}

// parseMiyousheRef accepts only the official page hosts. Userinfo, explicit
// ports, non-HTTP schemes and oversized malformed links are rejected before
// any network request is constructed.
func parseMiyousheRef(raw string) (miyousheRef, bool) {
	raw = normalizeMiyousheCardURL(raw)
	if raw == "" || len(raw) > 16384 {
		return miyousheRef{}, false
	}
	parsed, err := parsePossibleURL(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return miyousheRef{}, false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return miyousheRef{}, false
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if !isMiyoushePageHost(host) {
		return miyousheRef{}, false
	}

	gameHint := ""
	postID := ""
	if match := miyousheArticlePathPattern.FindStringSubmatch(parsed.Path); len(match) == 3 {
		gameHint = strings.ToLower(match[1])
		postID = match[2]
	}
	// The Web path is checked first because some share links carry both a path
	// and a Hash route. Only when it has no article id do we inspect the
	// Fragment, which is the mobile/App form /ys/#/article/<id>.
	if postID == "" {
		if match := miyousheArticleFragmentPattern.FindStringSubmatch(parsed.Fragment); len(match) == 2 {
			postID = match[1]
		}
	}
	if postID == "" {
		return miyousheRef{}, false
	}
	if _, ok := miyousheGameNames[gameHint]; !ok && gameHint != "" {
		gameHint = ""
	}
	if gameHint == "" {
		// A hash route keeps the game in the normal path (/ys/#/article/1).
		segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		for _, segment := range segments {
			candidate := strings.ToLower(segment)
			if _, ok := miyousheGameNames[candidate]; ok {
				gameHint = candidate
				break
			}
		}
	}
	return miyousheRef{PostID: postID, URL: canonicalMiyousheURL(gameHint, postID), GameHint: gameHint}, true
}

type matchSpanMiyoushe struct {
	start int
	end   int
	ref   miyousheRef
}

func miyousheTextBoundaryOK(text string, start int) bool {
	if start <= 0 {
		return true
	}
	previous, _ := utf8.DecodeLastRuneInString(text[:start])
	switch {
	case previous == '@', previous == '.', previous == '-', previous == '_', previous == '/':
		return false
	case previous >= '0' && previous <= '9':
		return false
	case previous >= 'a' && previous <= 'z':
		return false
	case previous >= 'A' && previous <= 'Z':
		return false
	default:
		return true
	}
}

func parseMiyousheRefs(text string) []miyousheRef {
	if text == "" {
		return nil
	}
	matches := make([]matchSpanMiyoushe, 0, 4)
	for _, index := range miyousheTextURLPattern.FindAllStringSubmatchIndex(text, -1) {
		if len(index) < 4 || index[2] < 0 || index[3] <= index[2] {
			continue
		}
		// RE2 has no lookbehind, so the preceding byte is checked explicitly.
		// This is what rejects user@www.miyoushe.com and evil.miyoushe.com even
		// though the latter's host suffix would otherwise look official.
		if !miyousheTextBoundaryOK(text, index[2]) {
			continue
		}
		ref, ok := parseMiyousheRef(text[index[2]:index[3]])
		if !ok {
			continue
		}
		matches = append(matches, matchSpanMiyoushe{start: index[2], end: index[3], ref: ref})
	}
	if len(matches) == 0 {
		return nil
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].start < matches[j].start })
	result := make([]miyousheRef, 0, len(matches))
	seen := make(map[string]struct{}, len(matches))
	lastEnd := -1
	for _, match := range matches {
		if match.start < lastEnd {
			continue
		}
		if _, duplicate := seen[match.ref.key()]; duplicate {
			continue
		}
		seen[match.ref.key()] = struct{}{}
		result = append(result, match.ref)
		lastEnd = match.end
	}
	return result
}

func parseMiyousheRefsFromSegments(segments []sdk.Segment) []miyousheRef {
	var result []miyousheRef
	seen := make(map[string]struct{})
	appendRefs := func(refs []miyousheRef) {
		for _, ref := range refs {
			if _, duplicate := seen[ref.key()]; duplicate {
				continue
			}
			seen[ref.key()] = struct{}{}
			result = append(result, ref)
		}
	}
	for _, segment := range segments {
		switch strings.ToLower(strings.TrimSpace(segment.Type)) {
		case "text":
			text, _ := segment.Data["text"].(string)
			appendRefs(parseMiyousheRefs(text))
		case "json":
			appendRefs(parseMiyousheCardRefs(segment.Data))
		}
	}
	return result
}

// parseMiyousheCardRefs reads only URL-bearing fields through the shared card
// walker and then applies the official page host gate. Titles and arbitrary
// nested strings are never treated as network targets.
func parseMiyousheCardRefs(data map[string]any) []miyousheRef {
	if data == nil {
		return nil
	}
	candidates := make([]cardURLCandidate, 0, 4)
	budget := maxCardJSONNodes
	for _, payload := range cardJSONPayloads(data) {
		collectCardURLCandidates(payload, "", 0, &candidates, &budget)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].priority == candidates[j].priority {
			return candidates[i].path < candidates[j].path
		}
		return candidates[i].priority < candidates[j].priority
	})
	var result []miyousheRef
	seen := make(map[string]struct{})
	for _, candidate := range candidates {
		if !isAllowedMiyoushePageURL(candidate.raw) {
			continue
		}
		ref, ok := parseMiyousheRef(candidate.raw)
		if !ok {
			continue
		}
		if _, duplicate := seen[ref.key()]; duplicate {
			continue
		}
		seen[ref.key()] = struct{}{}
		result = append(result, ref)
	}
	return result
}
