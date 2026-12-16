// Package pluginkit contains shared, transport-neutral building blocks for Go
// plugin rewrites: a pooled HTTP client, a KV-backed singleflight loader,
// cover-image downscaling, and a four-stage card renderer (template -> render ->
// 256 KiB cap -> text fallback). It deliberately does not import plugin policy,
// storage implementations, or the OneBot adapter.
package pluginkit

import (
	"errors"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	// DefaultMaxRedirects bounds a normal HTTP request. The short-link resolver
	// in a plugin may use a stricter no-follow client of its own.
	DefaultMaxRedirects = 5
	// DefaultHTTPTimeout is intentionally zero: API calls rely on the caller's
	// context deadline, while large video downloads need more than a fixed
	// whole-request timeout. Dial, TLS and response-header timeouts still apply.
	DefaultHTTPTimeout = 0
)

var sharedHTTPClient = NewHTTPClient(DefaultMaxRedirects)

// HTTPClient returns the process-wide pooled client. Callers must not mutate
// its Transport or CheckRedirect; use NewHTTPClient for a private variant.
func HTTPClient() *http.Client {
	return sharedHTTPClient
}

// NewHTTPClient builds a client with bounded redirects, bounded connection
// reuse, and no implicit whole-request timeout. Zero or a negative
// maxRedirects rejects every redirect; pass DefaultMaxRedirects explicitly to
// get the shared policy.
func NewHTTPClient(maxRedirects int) *http.Client {
	if maxRedirects < 0 {
		maxRedirects = 0
	}
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &http.Client{
		Transport:     transport,
		CheckRedirect: RedirectPolicy(maxRedirects),
	}
}

// RedirectPolicy is the shared redirect guard for any plugin-owned HTTP client:
// at most maxRedirects hops (zero rejects every redirect), http/https only, no
// credentials in the target URL, and Authorization/Cookie/Proxy-Authorization
// stripped when the host changes. Referer is preserved because public CDNs
// commonly require it. Use it when a client needs its own Transport (timeouts,
// proxy, connection pool) but must not lose the redirect hardening.
func RedirectPolicy(maxRedirects int) func(*http.Request, []*http.Request) error {
	if maxRedirects < 0 {
		maxRedirects = 0
	}
	return func(request *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errors.New("pluginkit: redirect limit reached")
		}
		if request.URL.Scheme != "http" && request.URL.Scheme != "https" {
			return errors.New("pluginkit: redirect must stay on http or https")
		}
		if request.URL.User != nil {
			return errors.New("pluginkit: redirect must not carry credentials")
		}
		if len(via) > 0 && !sameHost(via[len(via)-1].URL.Host, request.URL.Host) {
			// Go copies the original headers onto redirect requests. Strip
			// credentials when the destination host changes; Referer stays
			// because public CDNs commonly require it.
			request.Header.Del("Authorization")
			request.Header.Del("Cookie")
			request.Header.Del("Proxy-Authorization")
		}
		return nil
	}
}

func sameHost(left, right string) bool {
	return equalFoldHost(left) == equalFoldHost(right)
}

func equalFoldHost(host string) string {
	if host == "" {
		return ""
	}
	host = strings.ToLower(host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return host
}
