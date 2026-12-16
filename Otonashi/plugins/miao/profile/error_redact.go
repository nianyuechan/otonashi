package profile

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
)

// profileErrorDetail renders err for warn/info logs without leaking player
// identifiers, request URLs (which embed the UID), query strings/tokens or
// absolute local paths. It keeps the public source name and a coarse failure
// class (HTTP status, timeout, DNS/connection failure, cancellation) so the
// failover/cooldown decision stays diagnosable. secrets are extra literal
// values to remove, typically the request UID.
func profileErrorDetail(err error, secrets ...string) string {
	if err == nil {
		return ""
	}
	// errors.Join carries one branch per attempted source. Render each branch
	// through the classifier instead of flattening raw error text.
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		branches := multi.Unwrap()
		parts := make([]string, 0, len(branches))
		seen := make(map[string]struct{}, len(branches))
		for _, item := range branches {
			text := profileErrorDetail(item, secrets...)
			if text == "" {
				continue
			}
			if _, duplicate := seen[text]; duplicate {
				continue
			}
			seen[text] = struct{}{}
			parts = append(parts, text)
		}
		if len(parts) > 0 {
			return strings.Join(parts, "; ")
		}
		return "profile request failed"
	}
	var sourceErr *publicSourceError
	if errors.As(err, &sourceErr) {
		return redactProfileErrorText(sourceErr.detail(), secrets...)
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		kind := profileFailureKind(urlErr)
		if kind == "" {
			kind = "request failed"
		}
		return "profile request " + kind
	}
	return redactProfileErrorText(err.Error(), secrets...)
}

// profileRedactedError keeps the sanitized detail as the visible message while
// preserving the original chain for errors.Is / errors.As. Handler errors are
// logged verbatim by the dispatcher, so refresh paths must return this instead
// of the raw wrapped error.
type profileRedactedError struct {
	text  string
	cause error
}

func (e *profileRedactedError) Error() string { return e.text }

func (e *profileRedactedError) Unwrap() error { return e.cause }

func profileRedactedErrorOf(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	return &profileRedactedError{text: profileErrorDetail(err, secrets...), cause: err}
}

func (e *publicSourceError) detail() string {
	if e == nil {
		return ""
	}
	if e.status != 0 {
		return fmt.Sprintf("public profile source %s returned HTTP %d", e.source, e.status)
	}
	kind := profileFailureKind(e.err)
	if kind != "" {
		return fmt.Sprintf("public profile source %s %s", e.source, kind)
	}
	reason := ""
	if e.err != nil {
		reason = redactProfileErrorText(e.err.Error())
	}
	if reason != "" {
		return fmt.Sprintf("public profile source %s request failed: %s", e.source, reason)
	}
	return fmt.Sprintf("public profile source %s request failed", e.source)
}

func profileFailureKind(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timed out"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timed out"
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "dns failure"
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		if opErr.Op != "" {
			return "network failure (" + opErr.Op + ")"
		}
		return "network failure"
	}
	return ""
}

var (
	profileErrorURLPattern    = regexp.MustCompile(`(?i)\bhttps?://[^\s"'<>]+`)
	profileErrorPathPattern   = regexp.MustCompile(`(?i)\b[a-z]:[\\/][^\s"']*`)
	profileErrorTokenPattern  = regexp.MustCompile(`(?i)\b(token|access_token|key|secret|password)=[^\s&"'#]+`)
	profileErrorLongIDPattern = regexp.MustCompile(`\b\d{9,12}\b`)
)

const profileErrorTextLimit = 320

func redactProfileErrorText(text string, secrets ...string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	for _, secret := range secrets {
		secret = strings.TrimSpace(secret)
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "<redacted>")
		}
	}
	text = profileErrorURLPattern.ReplaceAllStringFunc(text, func(raw string) string {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			return "<url>"
		}
		// Keep only the host: paths and queries may carry the UID or a token.
		return parsed.Scheme + "://" + parsed.Host + "/<redacted>"
	})
	text = profileErrorPathPattern.ReplaceAllString(text, "<local-path>")
	text = profileErrorTokenPattern.ReplaceAllString(text, "$1=<redacted>")
	text = profileErrorLongIDPattern.ReplaceAllString(text, "<id>")
	if runes := []rune(text); len(runes) > profileErrorTextLimit {
		text = string(runes[:profileErrorTextLimit]) + "…"
	}
	return text
}
