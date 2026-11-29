package pluginkit

import (
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// These bounds mirror the historical rconsole card parser: one payload may
	// be at most 64 KiB, recursion stops at depth 16, and no walk may visit more
	// than 1024 nodes. They keep hostile nested JSON from becoming a CPU or
	// allocation amplifier before any rule or network path sees it.
	maxCardPayloadBytes  = 64 << 10
	maxCardJSONDepth     = 16
	maxCardJSONNodes     = 1024
	maxCardURLLength     = 2048
	maxCardURLCandidates = 32
)

var (
	cardHTTPURLPattern = regexp.MustCompile(`(?i)https?://`)
	cardPayloadKeys    = []string{"data", "content", "json"}
)

// CardURLCandidate is one HTTP(S) URL found in a QQ/OneBot json card. Priority
// is 0 for qqdocurl, 1 for jumpUrl/jumpurl, 2 for url, and 3 for a fallback
// scalar containing an HTTP(S) URL. Path is a deterministic field path used to
// break ties without relying on Go map iteration order.
type CardURLCandidate struct {
	URL      string
	Field    string
	Priority int
	Path     string
}

// ExtractJSONCardURLs extracts bounded, deduplicated HTTP(S) candidates from
// every top-level OneBot/NapCat json segment. Non-json segments are ignored.
func ExtractJSONCardURLs(segments []sdk.Segment) []CardURLCandidate {
	var candidates []rawCardURL
	for index, segment := range segments {
		if !strings.EqualFold(strings.TrimSpace(segment.Type), "json") {
			continue
		}
		for _, candidate := range extractCardURLsFromMap(segment.Data) {
			if candidate.path == "" {
				candidate.path = fmt.Sprintf("json[%d]", index)
			} else {
				candidate.path = fmt.Sprintf("json[%d].%s", index, candidate.path)
			}
			candidates = append(candidates, candidate)
		}
	}
	return normalizeCardURLCandidates(candidates)
}

// ExtractCardURLsFromData extracts bounded, deduplicated HTTP(S) candidates
// from a json segment's Data map. Keyed qqdocurl/jumpUrl/url fields win; the
// deterministic scalar fallback is used only when no keyed candidate is valid.
func ExtractCardURLsFromData(data map[string]any) []CardURLCandidate {
	return normalizeCardURLCandidates(extractCardURLsFromMap(data))
}

type rawCardURL struct {
	url      string
	field    string
	path     string
	priority int
}

type cardWalkRoot struct {
	value any
	path  string
}

type cardWalkState struct {
	keyed    []rawCardURL
	fallback []rawCardURL
	budget   int
}

func extractCardURLsFromMap(data map[string]any) []rawCardURL {
	if len(data) == 0 {
		return nil
	}
	state := &cardWalkState{budget: maxCardJSONNodes}
	roots := []cardWalkRoot{{value: data}}
	for _, key := range cardPayloadKeys {
		raw, ok := data[key]
		if !ok {
			continue
		}
		switch typed := raw.(type) {
		case string:
			if decoded := decodeCardJSONPayload(typed); decoded != nil {
				roots = append(roots, cardWalkRoot{value: decoded, path: key})
			}
		case map[string]any, []any:
			roots = append(roots, cardWalkRoot{value: typed, path: key})
		}
	}
	for _, root := range roots {
		state.walk(root.value, root.path, 0)
	}
	if len(state.keyed) > 0 {
		return state.keyed
	}
	return state.fallback
}

func (s *cardWalkState) walk(value any, path string, depth int) {
	if s == nil || depth > maxCardJSONDepth || s.budget <= 0 {
		return
	}
	switch typed := value.(type) {
	case map[string]any:
		s.budget--
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if s.budget <= 0 {
				return
			}
			s.budget--
			childPath := cardFieldPath(path, key)
			child := typed[key]
			keyedString := false
			if text, ok := child.(string); ok {
				lowerKey := strings.ToLower(strings.TrimSpace(key))
				if priority, keyed := cardURLFieldPriority(lowerKey); keyed {
					keyedString = true
					if parsed := extractCardKeyedHTTPURL(text); parsed != "" {
						s.keyed = append(s.keyed, rawCardURL{
							url: parsed, field: lowerKey, path: childPath, priority: priority,
						})
					}
				}
			}
			if !keyedString {
				s.walk(child, childPath, depth+1)
			}
		}
	case []any:
		s.budget--
		for index, child := range typed {
			if s.budget <= 0 {
				return
			}
			s.budget--
			s.walk(child, fmt.Sprintf("%s[%d]", path, index), depth+1)
		}
	case string:
		if len(typed) > maxCardPayloadBytes {
			return
		}
		if parsed := extractCardHTTPURL(typed); parsed != "" {
			s.fallback = append(s.fallback, rawCardURL{
				url: parsed, field: cardFieldFromPath(path), path: path, priority: 3,
			})
		}
	}
}

func cardFieldPath(parent, key string) string {
	key = strings.TrimSpace(key)
	if parent == "" {
		return key
	}
	if key == "" {
		return parent
	}
	return parent + "." + key
}

func cardFieldFromPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return "text"
	}
	if index := strings.LastIndex(path, "."); index >= 0 {
		path = path[index+1:]
	}
	path = strings.TrimPrefix(path, "[")
	if index := strings.Index(path, "]"); index >= 0 {
		path = path[:index]
	}
	if path == "" {
		return "text"
	}
	return strings.ToLower(path)
}

func cardURLFieldPriority(key string) (int, bool) {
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

func normalizeCardURLCandidates(candidates []rawCardURL) []CardURLCandidate {
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].priority != candidates[j].priority {
			return candidates[i].priority < candidates[j].priority
		}
		if candidates[i].path != candidates[j].path {
			return candidates[i].path < candidates[j].path
		}
		return candidates[i].field < candidates[j].field
	})
	result := make([]CardURLCandidate, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		urlValue, ok := canonicalCardHTTPURL(candidate.url)
		if !ok {
			continue
		}
		if _, duplicate := seen[urlValue]; duplicate {
			continue
		}
		seen[urlValue] = struct{}{}
		result = append(result, CardURLCandidate{
			URL: urlValue, Field: candidate.field, Priority: candidate.priority, Path: candidate.path,
		})
		if len(result) >= maxCardURLCandidates {
			break
		}
	}
	return result
}

func decodeCardJSONPayload(raw string) any {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxCardPayloadBytes {
		return nil
	}
	payload := strings.ReplaceAll(html.UnescapeString(raw), `\/`, "/")
	for attempt := 0; attempt < 3; attempt++ {
		var value any
		if err := json.Unmarshal([]byte(payload), &value); err == nil {
			if text, ok := value.(string); ok {
				text = strings.TrimSpace(text)
				if text == "" || len(text) > maxCardPayloadBytes {
					return nil
				}
				payload = strings.ReplaceAll(html.UnescapeString(text), `\/`, "/")
				continue
			}
			return value
		}
		if attempt == 0 {
			if decoded, err := url.QueryUnescape(payload); err == nil && decoded != payload {
				payload = strings.ReplaceAll(html.UnescapeString(decoded), `\/`, "/")
				continue
			}
		}
		break
	}
	return nil
}

func extractCardHTTPURL(raw string) string {
	text := strings.TrimSpace(html.UnescapeString(strings.ReplaceAll(raw, `\/`, "/")))
	if parsed := findCardHTTPURL(text); parsed != "" {
		return parsed
	}
	if strings.Contains(text, "%") {
		if decoded, err := url.QueryUnescape(text); err == nil && decoded != text {
			return findCardHTTPURL(strings.TrimSpace(html.UnescapeString(decoded)))
		}
	}
	return ""
}

func extractCardKeyedHTTPURL(raw string) string {
	if len(raw) > maxCardPayloadBytes {
		return ""
	}
	text := strings.TrimSpace(html.UnescapeString(strings.ReplaceAll(raw, `\/`, "/")))
	lower := strings.ToLower(text)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return ""
	}
	parsed, ok := canonicalCardHTTPURL(trimCardURLTail(text))
	if !ok {
		return ""
	}
	return parsed
}

func findCardHTTPURL(text string) string {
	location := cardHTTPURLPattern.FindStringIndex(text)
	if location == nil {
		return ""
	}
	start := location[0]
	if start > 0 {
		if strings.Contains(text[:start], "://") {
			return ""
		}
		previous, _ := utf8.DecodeLastRuneInString(text[:start])
		if isCardURLNameRune(previous) {
			return ""
		}
	}
	end := len(text)
	for index := start; index < len(text); {
		r, size := utf8.DecodeRuneInString(text[index:])
		if unicode.IsSpace(r) || isCardURLBoundary(r) {
			end = index
			break
		}
		index += size
	}
	return trimCardURLTail(text[start:end])
}

func isCardURLNameRune(r rune) bool {
	if r > unicode.MaxASCII {
		return false
	}
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
		r == '.' || r == '-' || r == '_' || r == '/' || r == '@'
}

func isCardURLBoundary(r rune) bool {
	switch r {
	case '<', '>', '"', '\'', '`':
		return true
	}
	return strings.ContainsRune("，。！？；：、（）【】《》“”‘’…「」『』", r)
}

func trimCardURLTail(raw string) string {
	raw = strings.TrimSpace(raw)
	for {
		trimmed := strings.TrimRight(raw, ",.!?;:'\"")
		if trimmed != raw {
			raw = trimmed
			continue
		}
		if raw == "" {
			return ""
		}
		closing := raw[len(raw)-1]
		var opening byte
		switch closing {
		case ')':
			opening = '('
		case ']':
			opening = '['
		case '}':
			opening = '{'
		default:
			return raw
		}
		if strings.Count(raw, string(closing)) > strings.Count(raw, string(opening)) {
			raw = raw[:len(raw)-1]
			continue
		}
		return raw
	}
}

func canonicalCardHTTPURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxCardURLLength {
		return "", false
	}
	if strings.IndexFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return "", false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed == nil || parsed.Opaque != "" || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return "", false
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return "", false
	}
	if strings.Contains(host, ":") {
		parsed.Host = "[" + host + "]"
	} else {
		parsed.Host = host
	}
	parsed.Fragment = ""
	parsed.RawFragment = ""
	return parsed.String(), true
}
