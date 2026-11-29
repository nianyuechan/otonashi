package sdk

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrWebpageUnavailable reports that the deployment has no webpage
	// inspector backend or the browser pool is down.
	ErrWebpageUnavailable = errors.New("webpage inspector is unavailable")
	// ErrWebpageDisabled reports that the administrator left webpage
	// inspection off. It is separate from unavailable so a plugin can say
	// "disabled" instead of "temporarily failed".
	ErrWebpageDisabled = errors.New("webpage inspection is disabled")
	// ErrWebpageBlocked reports an SSRF or policy refusal before any page
	// response is returned.
	ErrWebpageBlocked = errors.New("webpage target is blocked")
	// ErrWebpageTooLarge reports a screenshot or extracted payload over the
	// documented SDK cap.
	ErrWebpageTooLarge = errors.New("webpage result exceeds the size limit")
)

// WebpageMode selects extraction, screenshot, or both.
type WebpageMode string

const (
	WebpageModeExtract    WebpageMode = "extract"
	WebpageModeScreenshot WebpageMode = "screenshot"
	WebpageModeBoth       WebpageMode = "both"
)

// Webpage wait strategies. They mirror the independent POST /v1/webpage
// contract; card rendering's document_stable value is deliberately absent.
const (
	WebpageWaitLoad             = "load"
	WebpageWaitDOMContentLoaded = "dom_content_loaded"
	WebpageWaitNetworkIdle      = "network_idle"
)

// WebpageRequest asks the core to inspect a public http/https page.
type WebpageRequest struct {
	URL     string
	Mode    WebpageMode
	Options WebpageOptions
}

type WebpageOptions struct {
	Width          int
	Height         int
	Timeout        time.Duration
	WaitUntil      string
	MaxTextRunes   int
	ImageFormat    string
	ImageQuality   int
	AllowedDomains []string
	BlockedDomains []string
}

// WebpageResult is a detached copy owned by the plugin. Screenshot bytes are
// copied by the scoped facade before they reach plugin code.
type WebpageResult struct {
	URL           string
	FinalURL      string
	Title         string
	Description   string
	Keywords      string
	Text          string
	TextTruncated bool
	StatusCode    int
	Redirects     []string
	ContentType   string
	Screenshot    []byte
}

// WebpageInspector is the webpage extension. It is separate from Renderer so
// existing render implementations keep their exact interface.
type WebpageInspector interface {
	Inspect(context.Context, WebpageRequest) (WebpageResult, error)
}
