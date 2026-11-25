package renderer

import (
	"net/url"
	"strings"
)

// EgressPolicy decides whether a page subrequest is allowed to leave Chromium.
// The zero value blocks every network scheme, matching the production default:
// rendered HTML is treated as untrusted and may only use in-document data,
// about and blob URLs.
type EgressPolicy struct {
	// AllowNetwork permits http(s) and ws(s) requests. file, ftp and other
	// schemes remain blocked even when this is true, so rendered HTML cannot
	// read local files or reach non-HTTP services.
	AllowNetwork bool
}

// Allows reports whether the request URL may proceed. data:, about: and blob:
// are always allowed because they do not leave the browser; malformed URLs and
// all other schemes are denied by default.
func (p EgressPolicy) Allows(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme == "" {
		return false
	}
	switch strings.ToLower(parsed.Scheme) {
	case "data", "about", "blob":
		return true
	case "http", "https", "ws", "wss":
		return p.AllowNetwork
	default:
		return false
	}
}
