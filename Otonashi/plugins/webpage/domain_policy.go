package webpage

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	maxDomainPatternCount  = 64
	maxDomainPatternLength = 253
)

// configStringArrayOnly accepts an absent key, an empty JSON array, or an array
// containing only strings. null, a scalar, an object, or an array with a
// non-string item is a configuration error rather than an empty policy.
func configStringArrayOnly(view sdk.ConfigView, key string) ([]string, error) {
	if view == nil {
		return nil, nil
	}
	raw, ok := view.Get(key)
	if !ok {
		return nil, nil
	}
	if strings.TrimSpace(string(raw)) == "null" {
		return nil, fmt.Errorf("%s must be an array of strings", key)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("%s must be an array of strings", key)
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		var value string
		if err := json.Unmarshal(item, &value); err != nil {
			return nil, fmt.Errorf("%s must contain only strings", key)
		}
		values = append(values, value)
	}
	return values, nil
}

func configBoolOnly(view sdk.ConfigView, key string, fallback bool) (bool, error) {
	if view == nil {
		return fallback, nil
	}
	raw, ok := view.Get(key)
	if !ok {
		return fallback, nil
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return fallback, fmt.Errorf("%s must be a boolean", key)
	}
	return value, nil
}

func normalizeDomainPatterns(field string, patterns []string) ([]string, error) {
	if len(patterns) > maxDomainPatternCount {
		return nil, fmt.Errorf("%s must not contain more than %d entries", field, maxDomainPatternCount)
	}
	normalized := make([]string, 0, len(patterns))
	seen := make(map[string]struct{}, len(patterns))
	for _, raw := range patterns {
		domain, err := normalizeDomainPattern(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", field, err)
		}
		if _, duplicate := seen[domain]; duplicate {
			continue
		}
		seen[domain] = struct{}{}
		normalized = append(normalized, domain)
	}
	return normalized, nil
}

func normalizeDomainPattern(raw string) (string, error) {
	value := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if value == "" {
		return "", fmt.Errorf("domain must not be empty")
	}
	if len(value) > maxDomainPatternLength {
		return "", fmt.Errorf("domain must not exceed %d bytes", maxDomainPatternLength)
	}
	if strings.HasPrefix(value, ".") {
		return "", fmt.Errorf("domain must not start with a dot")
	}
	if strings.Contains(value, "..") {
		return "", fmt.Errorf("domain must not contain empty labels")
	}
	if strings.ContainsAny(value, "*/") {
		return "", fmt.Errorf("domain must not contain wildcard or path characters")
	}
	if strings.IndexFunc(value, unicode.IsSpace) >= 0 {
		return "", fmt.Errorf("domain must not contain whitespace")
	}
	for _, label := range strings.Split(value, ".") {
		if label == "" || len(label) > 63 {
			return "", fmt.Errorf("domain labels must be between 1 and 63 bytes")
		}
		if strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return "", fmt.Errorf("domain labels must not start or end with a hyphen")
		}
		for _, character := range label {
			if (character >= 'a' && character <= 'z') ||
				(character >= '0' && character <= '9') ||
				character == '-' || character == '_' {
				continue
			}
			return "", fmt.Errorf("domain contains unsupported characters")
		}
	}
	return value, nil
}

func matchDomainPolicy(host, domain string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	if host == "" || domain == "" {
		return false
	}
	return host == domain || strings.HasSuffix(host, "."+domain)
}

// domainDenied applies a blocked-first policy. An empty allowlist means no
// allowlist, while any non-empty allowlist requires an exact domain or a
// dot-prefixed subdomain match.
func domainDenied(host string, allowed, blocked []string) bool {
	for _, domain := range blocked {
		if matchDomainPolicy(host, domain) {
			return true
		}
	}
	if len(allowed) == 0 {
		return false
	}
	for _, domain := range allowed {
		if matchDomainPolicy(host, domain) {
			return false
		}
	}
	return true
}
