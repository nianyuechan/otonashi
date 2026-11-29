package api

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Webpage mode values accepted by POST /v1/webpage.
const (
	ModeExtract    = "extract"
	ModeScreenshot = "screenshot"
	ModeBoth       = "both"
)

const (
	CodeWebpageDisabled = "webpage_disabled"
	CodeWebpageBlocked  = "webpage_blocked"
	CodeWebpageTooLarge = "webpage_too_large"

	defaultWebpageTimeoutMS = 15000
	defaultWebpageWidth     = 1280
	defaultWebpageHeight    = 900
	maxWebpageViewportSide  = 4096
	maxWebpageTextRunes     = 20000
	defaultWebpageTextRunes = 6000
	maxWebpageDomainCount   = 64
	maxWebpageDomainLength  = 253
)

// WebpageRequest describes one externally fetched page. It is deliberately
// separate from Request: the local-card endpoint must never gain page-egress
// capability through this type.
type WebpageRequest struct {
	URL     string         `json:"url"`
	Mode    string         `json:"mode,omitempty"`
	Options WebpageOptions `json:"options"`
}

type WebpageOptions struct {
	Width             int     `json:"width,omitempty"`
	Height            int     `json:"height,omitempty"`
	DeviceScaleFactor float64 `json:"device_scale_factor,omitempty"`
	TimeoutMS         int     `json:"timeout_ms,omitempty"`
	WaitUntil         string  `json:"wait_until,omitempty"`
	MaxTextRunes      int     `json:"max_text_runes,omitempty"`
	// ImageFormat selects the screenshot encoding. Empty means png; jpeg keeps
	// the same viewport raster with a much smaller photographic payload.
	ImageFormat string `json:"image_format,omitempty"`
	// ImageQuality is the JPEG quality (0..100). Zero uses the 85 default and
	// is ignored for PNG.
	ImageQuality int `json:"image_quality,omitempty"`
	// AllowedDomains, when non-empty, restricts the main-frame document and
	// every redirect hop to an exact domain or one of its dot-prefixed
	// subdomains. Empty means no domain allowlist. Static subresources are not
	// filtered by this list so CDN assets can keep the screenshot layout intact.
	AllowedDomains []string `json:"allowed_domains,omitempty"`
	// BlockedDomains always wins over the allowlist and over a master bypass.
	BlockedDomains []string `json:"blocked_domains,omitempty"`
}

// WebpageResponse is the JSON body returned by POST /v1/webpage. Screenshot is
// encoded as base64 by encoding/json and is omitted for extract mode.
type WebpageResponse struct {
	URL           string   `json:"url"`
	FinalURL      string   `json:"final_url"`
	Title         string   `json:"title,omitempty"`
	Description   string   `json:"description,omitempty"`
	Keywords      string   `json:"keywords,omitempty"`
	Text          string   `json:"text,omitempty"`
	TextTruncated bool     `json:"text_truncated,omitempty"`
	StatusCode    int      `json:"status_code,omitempty"`
	Redirects     []string `json:"redirects,omitempty"`
	ContentType   string   `json:"content_type,omitempty"`
	Screenshot    []byte   `json:"screenshot,omitempty"`
}

// WebpageLimits carries the deployment-level bounds a request must respect.
type WebpageLimits struct {
	MaxTimeout   time.Duration
	AllowedPorts map[int]bool
}

// DefaultWebpageLimits is used by tests and callers that need the documented
// safe defaults (80/443 only).
func DefaultWebpageLimits(maxTimeout time.Duration) WebpageLimits {
	return WebpageLimits{MaxTimeout: maxTimeout, AllowedPorts: map[int]bool{80: true, 443: true}}
}

// Validate normalizes defaults and rejects unsafe or unsupported inputs. It
// does not perform DNS resolution: that is the renderer's job because the set
// of blocked addresses depends on the actual deployment policy.
func (r *WebpageRequest) Validate(limits WebpageLimits) *Error {
	if len(r.URL) > 2048 {
		return invalidWebpage("url must not exceed 2048 bytes")
	}
	parsed, err := url.Parse(strings.TrimSpace(r.URL))
	if err != nil || parsed.Scheme == "" {
		return invalidWebpage("url must be an absolute http:// or https:// URL with a host")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return invalidWebpage("url scheme must be http or https")
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return invalidWebpage("url must be an absolute http:// or https:// URL with a host")
	}
	if parsed.User != nil {
		return invalidWebpage("url must not contain userinfo credentials")
	}
	port, err := webpagePort(parsed)
	if err != nil {
		return invalidWebpage(err.Error())
	}
	if len(limits.AllowedPorts) > 0 && !limits.AllowedPorts[port] {
		return invalidWebpage("url port is not in the allowed port list")
	}
	allowedDomains, message := normalizeWebpageDomains("allowed_domains", r.Options.AllowedDomains)
	if message != "" {
		return invalidWebpage(message)
	}
	blockedDomains, message := normalizeWebpageDomains("blocked_domains", r.Options.BlockedDomains)
	if message != "" {
		return invalidWebpage(message)
	}
	r.Options.AllowedDomains = allowedDomains
	r.Options.BlockedDomains = blockedDomains

	switch r.Mode {
	case "":
		r.Mode = ModeExtract
	case ModeExtract, ModeScreenshot, ModeBoth:
	default:
		return invalidWebpage("mode must be extract, screenshot, or both")
	}
	if r.Options.Width < 0 || r.Options.Width > maxWebpageViewportSide {
		return invalidWebpage("width must be between 1 and 4096")
	}
	if r.Options.Height < 0 || r.Options.Height > maxWebpageViewportSide {
		return invalidWebpage("height must be between 1 and 4096")
	}
	if r.Options.Width == 0 {
		r.Options.Width = defaultWebpageWidth
	}
	if r.Options.Height == 0 {
		r.Options.Height = defaultWebpageHeight
	}
	if r.Options.DeviceScaleFactor < 0 || r.Options.DeviceScaleFactor > maxDeviceScaleFactor {
		return invalidWebpage("device_scale_factor must be between 0.1 and 4")
	}
	if r.Options.DeviceScaleFactor == 0 {
		r.Options.DeviceScaleFactor = 1
	} else if r.Options.DeviceScaleFactor < 0.1 {
		return invalidWebpage("device_scale_factor must be between 0.1 and 4")
	}
	if r.Options.TimeoutMS < 0 {
		return invalidWebpage("timeout_ms must not be negative")
	}
	if r.Options.TimeoutMS == 0 {
		r.Options.TimeoutMS = defaultWebpageTimeoutMS
	}
	if limits.MaxTimeout > 0 && time.Duration(r.Options.TimeoutMS)*time.Millisecond > limits.MaxTimeout {
		return invalidWebpage(fmt.Sprintf("timeout_ms must not exceed %d", limits.MaxTimeout.Milliseconds()))
	}
	if r.Options.WaitUntil == "" {
		r.Options.WaitUntil = WaitLoad
	}
	switch r.Options.WaitUntil {
	case WaitLoad, WaitDOMContentLoaded, WaitNetworkIdle:
	default:
		return invalidWebpage("wait_until must be load, dom_content_loaded, or network_idle")
	}
	if r.Options.MaxTextRunes < 0 {
		return invalidWebpage("max_text_runes must not be negative")
	}
	if r.Options.MaxTextRunes == 0 {
		r.Options.MaxTextRunes = defaultWebpageTextRunes
	}
	if r.Options.MaxTextRunes > maxWebpageTextRunes {
		return invalidWebpage("max_text_runes must not exceed 20000")
	}
	switch strings.ToLower(strings.TrimSpace(r.Options.ImageFormat)) {
	case "":
		r.Options.ImageFormat = "png"
	case "png", "jpeg":
		r.Options.ImageFormat = strings.ToLower(strings.TrimSpace(r.Options.ImageFormat))
	default:
		return invalidWebpage("image_format must be png or jpeg")
	}
	if r.Options.ImageQuality < 0 || r.Options.ImageQuality > 100 {
		return invalidWebpage("image_quality must be between 0 and 100")
	}
	r.URL = parsed.String()
	return nil
}

func webpagePort(parsed *url.URL) (int, error) {
	port := parsed.Port()
	if port == "" {
		if strings.EqualFold(parsed.Scheme, "https") {
			return 443, nil
		}
		return 80, nil
	}
	number, err := strconv.Atoi(port)
	if err != nil || number <= 0 || number > 65535 {
		return 0, fmt.Errorf("url port must be an integer between 1 and 65535")
	}
	return number, nil
}

func normalizeWebpageDomains(field string, patterns []string) ([]string, string) {
	if len(patterns) > maxWebpageDomainCount {
		return nil, fmt.Sprintf("%s must not contain more than %d entries", field, maxWebpageDomainCount)
	}
	normalized := make([]string, 0, len(patterns))
	seen := make(map[string]struct{}, len(patterns))
	for _, raw := range patterns {
		domain, err := normalizeWebpageDomain(raw)
		if err != nil {
			return nil, fmt.Sprintf("%s: %s", field, err)
		}
		if _, duplicate := seen[domain]; duplicate {
			continue
		}
		seen[domain] = struct{}{}
		normalized = append(normalized, domain)
	}
	return normalized, ""
}

func normalizeWebpageDomain(raw string) (string, error) {
	value := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if value == "" {
		return "", fmt.Errorf("domain must not be empty")
	}
	if len(value) > maxWebpageDomainLength {
		return "", fmt.Errorf("domain must not exceed %d bytes", maxWebpageDomainLength)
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

func invalidWebpage(message string) *Error {
	return &Error{Code: CodeInvalidArgument, Message: message}
}
