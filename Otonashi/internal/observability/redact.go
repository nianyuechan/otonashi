package observability

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxLogTextRunes bounds one sanitized message or attribute value. A single
// Python traceback or taskkill dump must never be able to fill the ring or the
// HTTP response body.
const MaxLogTextRunes = 320

const (
	// maskedSecret replaces every credential-shaped value. It matches the
	// control plane's existing secret mask so operators read one vocabulary.
	maskedSecret = "***"
	// pathPrefix marks a value whose directory structure was stripped.
	pathPrefix = "[path]/"
)

// credentialKeyFragments are matched case-insensitively against the whole
// attribute key. They are deliberately substring matches so composed keys such
// as "onebot.access_token" or "render_auth_token" are covered, while ordinary
// business keys stay untouched: "key" (the memes template name), "method"
// (whose value is the literal "token"/"code") and platform content ids such as
// "post_id" are NOT in this list.
var credentialKeyFragments = []string{
	"token",
	"secret",
	"password",
	"passwd",
	"authorization",
	"cookie",
	"login_code",
	"credential",
	"api_key",
	"apikey",
	"access_key",
}

// accountKeys carry a real QQ number, group number or user id. Platform content
// ids (post_id, note_id, aweme_id, link, song ...) are intentionally absent:
// they identify a post, not a person, and masking them would only destroy
// diagnostic value.
var accountKeys = map[string]bool{
	"account":    true,
	"account_id": true,
	"self_id":    true,
	"selfid":     true,
	"user_id":    true,
	"userid":     true,
	"group_id":   true,
	"groupid":    true,
	"qq":         true,
	// OneBot self-check reconciliation values are account numbers too.
	"expected": true,
	"got":      true,
}

// pathKeys are reduced to their last path segment even when the value is a
// relative path that the text rules would not catch.
var pathKeys = map[string]bool{
	"path":    true,
	"file":    true,
	"dir":     true,
	"workdir": true,
	"script":  true,
	"config":  true,
	"python":  true,
}

// urlKeyFragments force URL sanitizing even when the value itself does not
// contain a scheme (for example "endpoint" carrying a bare host:port).
var urlKeyFragments = []string{"url", "endpoint", "proxy"}

var (
	bearerPattern = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._\-+/=]+`)
	// kvSecretPattern masks "token=<value>" shaped text. Longer alternatives
	// come first so "access_token=" is not matched as "token=".
	kvSecretPattern = regexp.MustCompile(`(?i)\b(access_token|auth_token|login_code|api_key|apikey|credential|password|passwd|secret|token|code)=([^\s&"'` + "`" + `<>]+)`)
	urlPattern      = regexp.MustCompile(`(?i)\b(?:https?|wss?)://[^\s"'` + "`" + `<>]+`)
	// Both path patterns require a boundary in front of the path so a scheme
	// such as "http://host/a/b" is never mistaken for a Windows drive path and
	// an API route inside a sanitized URL is never rewritten.
	windowsPathPattern = regexp.MustCompile(`(^|[\s"'` + "`" + `=(\[<,;])([A-Za-z]:[\\/][^\s"'` + "`" + `<>|*?)]*)`)
	unixPathPattern    = regexp.MustCompile(`(^|[\s"'` + "`" + `=(\[<,;])((?:/[A-Za-z0-9._\-]+){2,}[A-Za-z0-9._\-/]*)`)
)

// MaskAccountText masks a numeric account identifier, keeping the first two and
// the last two digits. It is the single source of truth for the control plane's
// MaskAccountID.
func MaskAccountText(text string) string {
	if len(text) <= 4 {
		return maskedSecret
	}
	return text[:2] + strings.Repeat("*", len(text)-4) + text[len(text)-2:]
}

// MaskAccountID masks a numeric account id.
func MaskAccountID(id int64) string {
	return MaskAccountText(strconv.FormatInt(id, 10))
}

// SanitizeMessage sanitizes a log message.
func SanitizeMessage(message string) string {
	return truncateRunes(sanitizeText(message), MaxLogTextRunes)
}

// SanitizeAttr sanitizes one structured attribute. The key decides the strategy
// (credential mask, account mask, URL, path) and the value is additionally run
// through the generic text rules.
func SanitizeAttr(key, value string) string {
	if value == "" {
		return ""
	}
	lower := strings.ToLower(strings.TrimSpace(key))
	// A grouped attribute arrives as "request.account"; the strategy is decided
	// by the leaf name, while credential fragments are matched against the whole
	// key so "onebot.access_token" stays covered.
	leaf := lower
	if idx := strings.LastIndex(lower, "."); idx >= 0 {
		leaf = lower[idx+1:]
	}
	switch {
	case isCredentialKey(lower):
		return maskedSecret
	case accountKeys[leaf] && isDigits(value):
		return MaskAccountText(value)
	}
	sanitized := value
	if containsAny(lower, urlKeyFragments) {
		sanitized = sanitizeURLText(sanitized)
	}
	if pathKeys[leaf] {
		sanitized = reduceToBaseName(sanitized)
	}
	return truncateRunes(sanitizeText(sanitized), MaxLogTextRunes)
}

// SanitizeKey keeps attribute keys readable while removing anything that looks
// like an embedded credential or path.
func SanitizeKey(key string) string {
	sanitized := sanitizeText(strings.TrimSpace(key))
	return truncateRunes(sanitized, MaxLogTextRunes)
}

func isCredentialKey(lowerKey string) bool {
	for _, fragment := range credentialKeyFragments {
		if strings.Contains(lowerKey, fragment) {
			return true
		}
	}
	return false
}

func containsAny(lowerKey string, fragments []string) bool {
	for _, fragment := range fragments {
		if strings.Contains(lowerKey, fragment) {
			return true
		}
	}
	return false
}

func isDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// sanitizeText applies the value-level rules: credential-shaped "k=v" text,
// Bearer credentials, URL userinfo/query stripping and local path stripping.
func sanitizeText(text string) string {
	if text == "" {
		return ""
	}
	text = bearerPattern.ReplaceAllString(text, "Bearer "+maskedSecret)
	text = kvSecretPattern.ReplaceAllString(text, "${1}="+maskedSecret)
	text = sanitizeURLText(text)
	return stripPaths(text)
}

func sanitizeURLText(text string) string {
	if !strings.Contains(text, "://") {
		return text
	}
	return urlPattern.ReplaceAllStringFunc(text, func(match string) string {
		trimmed := strings.TrimRight(match, ".,;:!?)]}")
		suffix := match[len(trimmed):]
		parsed, err := url.Parse(trimmed)
		if err != nil || parsed.Host == "" {
			return maskedSecret + suffix
		}
		hadUserinfo := parsed.User != nil
		// Query and fragment can carry codes, tokens and one-time login links.
		parsed.User = nil
		parsed.RawQuery = ""
		parsed.ForceQuery = false
		parsed.Fragment = ""
		parsed.RawFragment = ""
		rendered := parsed.String()
		if hadUserinfo {
			// url.User escapes the mask into %2A%2A%2A; rebuild the userinfo
			// by hand so operators read the same "***" used everywhere else.
			if idx := strings.Index(rendered, "://"); idx >= 0 {
				rendered = rendered[:idx+3] + maskedSecret + "@" + rendered[idx+3:]
			}
		}
		return rendered + suffix
	})
}

func stripPaths(text string) string {
	if !strings.ContainsAny(text, `/\`) {
		return text
	}
	text = windowsPathPattern.ReplaceAllStringFunc(text, func(match string) string {
		groups := windowsPathPattern.FindStringSubmatch(match)
		if len(groups) < 3 {
			return match
		}
		return groups[1] + pathPrefix + baseName(groups[2])
	})
	return unixPathPattern.ReplaceAllStringFunc(text, func(match string) string {
		groups := unixPathPattern.FindStringSubmatch(match)
		if len(groups) < 3 {
			return match
		}
		return groups[1] + pathPrefix + baseName(groups[2])
	})
}

// reduceToBaseName keeps only the last segment of a path-shaped value. A value
// without any separator is returned unchanged.
func reduceToBaseName(value string) string {
	if !strings.ContainsAny(value, `/\`) {
		return value
	}
	return pathPrefix + baseName(value)
}

func baseName(path string) string {
	trimmed := strings.TrimRight(path, `/\`)
	if idx := strings.LastIndexAny(trimmed, `/\`); idx >= 0 {
		trimmed = trimmed[idx+1:]
	}
	if trimmed == "" {
		return maskedSecret
	}
	return trimmed
}

func truncateRunes(text string, max int) string {
	if max <= 0 || utf8.RuneCountInString(text) <= max {
		return text
	}
	runes := []rune(text)
	return string(runes[:max]) + "…"
}
