package logier

// illustration_fetch.go owns the only outbound HTTP path in the logier plugin.
// It is deliberately narrow: one GET, no proxy, TLS verification left at the
// stdlib default, a bounded redirect chain, and a dialer that rejects loopback,
// private, link-local and other non-public addresses unless the operator
// explicitly opts in for a local source. Every failure degrades to the next
// source or to the local gallery; nothing here can block a card reply beyond
// the fixed timeout.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"time"
)

var (
	// errIllustrationStatus marks a non-2xx response.
	errIllustrationStatus = errors.New("logier.illustration: unexpected status")
	// errIllustrationBody marks a body read failure.
	errIllustrationBody = errors.New("logier.illustration: unreadable body")
)

type illustrationAllowPrivateKey struct{}

// illustrationBrowserUserAgent mirrors the browser header several random-image
// endpoints expect. It changes no policy: redirect, peer and size checks still
// run on the hardened client.
const illustrationBrowserUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"

// httpDoer is the thin wrapper around the hardened clients so tests can replace
// it without touching the dial policy in production code.
//
// There are two clients, one per network policy, and therefore two connection
// pools. The 2026-11-18 review found a single shared Transport handing an
// account that did not allow private hosts a warm loopback connection opened by
// an account that did: the request never dialled, so the address check never
// ran. Pooling is now scoped by policy, exactly like the single-flight merges
// and the cached bytes. Within one policy the keep-alive pool is unchanged.
type httpDoer struct {
	public  *http.Client
	private *http.Client
}

func newIllustrationClient() *httpDoer {
	return &httpDoer{
		public:  newIllustrationHTTPClient(),
		private: newIllustrationHTTPClient(),
	}
}

func newIllustrationHTTPClient() *http.Client {
	transport := &http.Transport{
		// Never inherit an environment proxy: a proxy would resolve the target
		// itself and bypass the address check below.
		Proxy:                 nil,
		DialContext:           illustrationDial,
		TLSHandshakeTimeout:   illustrationConnTimeout,
		ResponseHeaderTimeout: 3 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConns:          8,
		MaxIdleConnsPerHost:   4,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       illustrationFetchTimeout,
		CheckRedirect: illustrationRedirectPolicy,
	}
}

func (d *httpDoer) client(allowPrivate bool) *http.Client {
	if allowPrivate {
		return d.private
	}
	return d.public
}

// get validates the source again and delegates to the hardened client. The
// caller has already established that the entry is an http(s) URL. Legacy
// sources keep the original 1 MiB inline budget; illustration_urls uses the
// larger original budget through download directly.
func (d *httpDoer) get(ctx context.Context, source string, allowPrivate bool) (Illustration, error) {
	parsed, err := illustrationURL(source)
	if err != nil {
		return Illustration{}, err
	}
	data, privateOnly, err := d.download(ctx, source, allowPrivate, illustrationMaxInlineBytes, false, true)
	if err != nil {
		return Illustration{}, err
	}
	image, err := illustrationValidate(data)
	if err != nil {
		return Illustration{}, err
	}
	image.Source = parsed.Hostname()
	image.privateOnly = privateOnly
	return image, nil
}

// download is the single hardened GET used by both illustration modes. It
// records every redirect hop's peer address, rejects non-public peers unless
// the account opted in, bounds the body before reading and applies the same
// redirect policy to both modes. requireImageType is reserved for legacy
// sources; illustration_urls deliberately trusts the decoded bytes because some
// random-image endpoints return image/octet-stream.
func (d *httpDoer) download(ctx context.Context, source string, allowPrivate bool, maxBytes int64, acceptWebP, requireImageType bool) ([]byte, bool, error) {
	parsed, err := illustrationURL(source)
	if err != nil {
		return nil, false, err
	}
	if maxBytes <= 0 {
		maxBytes = illustrationMaxInlineBytes
	}
	// The peer address is recorded for the cache: a picture downloaded over a
	// non-public address may only be served to an account that allowed it,
	// even when the connection itself was warm and no dial happened.
	//
	// A redirect chain opens one connection per hop. Recording only the last
	// peer loses the private origin of a "private origin -> public final" chain,
	// and a public-only account would then reuse those bytes. Every hop's peer
	// is kept; any non-public peer (or no peer at all) marks the whole download
	// path as private.
	var peerMu sync.Mutex
	var peers []net.IP
	trace := &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			if address, ok := info.Conn.RemoteAddr().(*net.TCPAddr); ok {
				peerMu.Lock()
				peers = append(peers, address.IP)
				peerMu.Unlock()
			}
		},
	}
	ctx = context.WithValue(ctx, illustrationAllowPrivateKey{}, allowPrivate)
	ctx = httptrace.WithClientTrace(ctx, trace)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, false, fmt.Errorf("%w: build request", errIllustrationUnsupportedSource)
	}
	if acceptWebP {
		request.Header.Set("Accept", "image/jpeg,image/png,image/webp,image/gif;q=0.9")
		request.Header.Set("User-Agent", illustrationBrowserUserAgent)
	} else {
		request.Header.Set("Accept", "image/jpeg, image/png, image/gif")
		request.Header.Set("User-Agent", "Otonashi-logier/illustration")
	}
	if illustrationBilibiliHost(parsed.Hostname()) {
		request.Header.Set("Referer", "https://www.bilibili.com/")
	}
	response, err := d.client(allowPrivate).Do(request)
	if err != nil {
		return nil, false, err
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, false, fmt.Errorf("%w: status %d", errIllustrationStatus, response.StatusCode)
	}
	if requireImageType {
		contentType := response.Header.Get("Content-Type")
		mediaType, _, err := mime.ParseMediaType(contentType)
		if err != nil || !illustrationContentTypeAllowed(mediaType) {
			return nil, false, fmt.Errorf("%w: %q", errIllustrationUnsupportedType, illustrationSafeMediaType(mediaType))
		}
	}
	if response.ContentLength > maxBytes {
		return nil, false, errIllustrationTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if err != nil {
		return nil, false, fmt.Errorf("%w: %v", errIllustrationBody, illustrationErrorReason(err))
	}
	if len(data) == 0 || int64(len(data)) > maxBytes {
		return nil, false, errIllustrationTooLarge
	}
	// A successful response always had at least one connection; treating an
	// empty trace as private keeps the cache conservative if a future transport
	// stops reporting peers. Any hop that used a non-public peer taints the
	// whole chain, including one that later redirected to a public host.
	peerMu.Lock()
	observed := append([]net.IP(nil), peers...)
	peerMu.Unlock()
	return data, illustrationDownloadPrivate(observed), nil
}

func illustrationDownloadPrivate(peers []net.IP) bool {
	if len(peers) == 0 {
		return true
	}
	for _, peer := range peers {
		if !illustrationAddressAllowed(peer, false) {
			return true
		}
	}
	return false
}

func illustrationBilibiliHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == "hdslb.com" || strings.HasSuffix(host, ".hdslb.com") ||
		host == "bilibili.com" || strings.HasSuffix(host, ".bilibili.com")
}

func illustrationURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: malformed URL", errIllustrationUnsupportedSource)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("%w: scheme", errIllustrationUnsupportedSource)
	}
	if parsed.Hostname() == "" {
		return nil, fmt.Errorf("%w: missing host", errIllustrationUnsupportedSource)
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("%w: credentials in URL", errIllustrationUnsupportedSource)
	}
	return parsed, nil
}

func illustrationRedirectPolicy(request *http.Request, via []*http.Request) error {
	if len(via) > illustrationRedirectLimit {
		return errIllustrationTooManyRedirects
	}
	if request.URL.Scheme != "http" && request.URL.Scheme != "https" {
		return fmt.Errorf("%w: redirect scheme", errIllustrationUnsupportedSource)
	}
	if request.URL.User != nil {
		return fmt.Errorf("%w: redirect credentials", errIllustrationUnsupportedSource)
	}
	return nil
}

func illustrationContentTypeAllowed(mediaType string) bool {
	switch strings.ToLower(mediaType) {
	case "image/jpeg", "image/jpg", "image/png", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

// illustrationSafeMediaType keeps an attacker-supplied content type out of logs
// and user-visible text by truncating it and stripping control characters.
func illustrationSafeMediaType(mediaType string) string {
	trimmed := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, mediaType)
	if len(trimmed) > 64 {
		return trimmed[:64]
	}
	return trimmed
}

// illustrationDial resolves the host itself, checks every candidate address and
// only dials a checked IP. Dialing by IP also defends against DNS rebinding
// between the check and the connection.
func illustrationDial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("%w: malformed dial address", errIllustrationBlockedAddress)
	}
	allowPrivate, _ := ctx.Value(illustrationAllowPrivateKey{}).(bool)
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: illustrationConnTimeout, KeepAlive: 30 * time.Second}
	var lastErr error
	for _, candidate := range addresses {
		if !illustrationAddressAllowed(candidate.IP, allowPrivate) {
			lastErr = errIllustrationBlockedAddress
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.IP.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errIllustrationBlockedAddress
	}
	return nil, lastErr
}

var illustrationBlockedNets = func() []*net.IPNet {
	cidrs := []string{
		"100.64.0.0/10",   // carrier-grade NAT
		"192.0.0.0/24",    // IETF protocol assignments
		"198.18.0.0/15",   // benchmarking
		"192.0.2.0/24",    // documentation
		"198.51.100.0/24", // documentation
		"203.0.113.0/24",  // documentation
		"240.0.0.0/4",     // reserved
	}
	nets := make([]*net.IPNet, 0, len(cidrs))
	for _, cidr := range cidrs {
		if _, block, err := net.ParseCIDR(cidr); err == nil {
			nets = append(nets, block)
		}
	}
	return nets
}()

func illustrationAddressAllowed(ip net.IP, allowPrivate bool) bool {
	if ip == nil {
		return false
	}
	if allowPrivate {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, block := range illustrationBlockedNets {
		if block.Contains(ip) {
			return false
		}
	}
	return true
}
