package daily

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	defaultFetchTimeout = 8 * time.Second
	maxRedirects        = 3
	bangumiMaxBodyBytes = 2 << 20
	userAgent           = "Otonashi/1.0 (daily; github.com/nianyuechan/otonashi)"
)

var (
	errURLNotAllowed = errors.New("daily: URL is not allowlisted")
	errURLInsecure   = errors.New("daily: URL must use https")
	errURLPrivate    = errors.New("daily: URL host is private or loopback")
	errTooManyHops   = errors.New("daily: too many redirects")
	errNonImage      = errors.New("daily: response is not an allowed image")
	errNotJSON       = errors.New("daily: response is not JSON")
	errBodyTooLarge  = errors.New("daily: response exceeds size limit")
	errHTTPStatus    = errors.New("daily: upstream returned non-200 status")
)

type imageResult struct {
	ContentType string
	Data        []byte
}

func (p *plugin) fetchTimeoutValue() time.Duration {
	if p != nil && p.fetchTimeout > 0 {
		return p.fetchTimeout
	}
	return defaultFetchTimeout
}

func (p *plugin) httpClient(allowed map[string]struct{}) *http.Client {
	transport := http.RoundTripper(nil)
	if p != nil {
		transport = p.transport
	}
	if transport == nil {
		transport = newSecureTransport()
	}
	return &http.Client{
		Transport:     transport,
		CheckRedirect: redirectPolicy(allowed, maxRedirects),
		Timeout:       p.fetchTimeoutValue(),
	}
}

func allowedHostsFor(sources []string) map[string]struct{} {
	allowed := make(map[string]struct{}, len(sources))
	for _, raw := range sources {
		parsed, err := url.Parse(strings.TrimSpace(raw))
		if err != nil {
			continue
		}
		if host := normalizeHost(parsed.Hostname()); host != "" {
			allowed[host] = struct{}{}
		}
	}
	return allowed
}

func normalizeHost(host string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
}

func validateRequestURL(rawURL string, allowed map[string]struct{}) (*url.URL, error) {
	if rawURL == "" || strings.ContainsAny(rawURL, " \t\r\n") {
		return nil, errURLNotAllowed
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" {
		return nil, errURLNotAllowed
	}
	if parsed.User != nil {
		return nil, errURLNotAllowed
	}
	if parsed.Scheme != "https" {
		return nil, errURLInsecure
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return nil, errURLNotAllowed
	}
	host := normalizeHost(parsed.Hostname())
	if _, ok := allowed[host]; !ok {
		return nil, errURLNotAllowed
	}
	if isPrivateOrLoopbackHost(host) {
		return nil, errURLPrivate
	}
	return parsed, nil
}

func isPrivateOrLoopbackHost(host string) bool {
	host = normalizeHost(host)
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return !isPublicIP(ip)
	}
	return false
}

func redirectPolicy(allowed map[string]struct{}, limit int) func(*http.Request, []*http.Request) error {
	return func(request *http.Request, via []*http.Request) error {
		if len(via) > limit {
			return errTooManyHops
		}
		if request == nil || request.URL == nil {
			return errURLNotAllowed
		}
		_, err := validateRequestURL(request.URL.String(), allowed)
		return err
	}
}

func (p *plugin) fetchImageURL(ctx context.Context, rawURL string, allowed map[string]struct{}, maxBytes int64) (imageResult, error) {
	parsed, err := validateRequestURL(rawURL, allowed)
	if err != nil {
		return imageResult{}, err
	}
	timeout := p.fetchTimeoutValue()
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return imageResult{}, err
	}
	request.Header.Set("Accept", "image/png,image/jpeg,image/webp,image/gif")
	request.Header.Set("User-Agent", userAgent)
	response, err := p.httpClient(allowed).Do(request)
	if err != nil {
		return imageResult{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return imageResult{}, errHTTPStatus
	}
	if response.ContentLength > maxBytes {
		return imageResult{}, errBodyTooLarge
	}
	headerMedia, _, parseErr := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if parseErr != nil || !allowedImageMedia(strings.ToLower(headerMedia)) {
		return imageResult{}, errNonImage
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if err != nil {
		return imageResult{}, err
	}
	if int64(len(body)) > maxBytes {
		return imageResult{}, errBodyTooLarge
	}
	media, err := validateImagePayload(response.Header.Get("Content-Type"), body)
	if err != nil {
		return imageResult{}, err
	}
	return imageResult{ContentType: media, Data: body}, nil
}

func (p *plugin) fetchJSONURL(ctx context.Context, rawURL string, allowed map[string]struct{}, maxBytes int64) ([]byte, error) {
	parsed, err := validateRequestURL(rawURL, allowed)
	if err != nil {
		return nil, err
	}
	timeout := p.fetchTimeoutValue()
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", userAgent)
	response, err := p.httpClient(allowed).Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errHTTPStatus
	}
	if response.ContentLength > maxBytes {
		return nil, errBodyTooLarge
	}
	media, _, parseErr := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if parseErr != nil || !strings.EqualFold(media, "application/json") {
		return nil, errNotJSON
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxBytes {
		return nil, errBodyTooLarge
	}
	return body, nil
}

func allowedImageMedia(media string) bool {
	switch media {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}

func validateImagePayload(contentType string, data []byte) (string, error) {
	media, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return "", errNonImage
	}
	media = strings.ToLower(strings.TrimSpace(media))
	if !allowedImageMedia(media) {
		return "", errNonImage
	}
	if sniffImageType(data) != media {
		return "", errNonImage
	}
	return media, nil
}

func sniffImageType(data []byte) string {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png"
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "image/jpeg"
	case len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a"):
		return "image/gif"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "image/webp"
	default:
		return ""
	}
}

func newSecureTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           safeDialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		MaxIdleConnsPerHost:   2,
		MaxConnsPerHost:       2,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 6 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

func safeDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	var ips []net.IP
	if parsed := net.ParseIP(host); parsed != nil {
		if !isPublicIP(parsed) {
			return nil, errURLPrivate
		}
		ips = []net.IP{parsed}
	} else {
		addresses, lookupErr := net.DefaultResolver.LookupIPAddr(ctx, host)
		if lookupErr != nil {
			return nil, lookupErr
		}
		if len(addresses) == 0 {
			return nil, errors.New("daily: host resolved to no addresses")
		}
		for _, entry := range addresses {
			if !isPublicIP(entry.IP) {
				return nil, errURLPrivate
			}
			ips = append(ips, entry.IP)
		}
	}
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, target string, _ syscall.RawConn) error {
			targetHost, _, splitErr := net.SplitHostPort(target)
			if splitErr != nil {
				return splitErr
			}
			ip := net.ParseIP(targetHost)
			if ip == nil || !isPublicIP(ip) {
				return errURLPrivate
			}
			return nil
		},
	}
	var lastErr error
	for _, ip := range ips {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	if lastErr == nil {
		lastErr = errors.New("daily: no usable public address")
	}
	return nil, lastErr
}

func isPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		switch {
		case v4[0] == 0:
			return false
		case v4[0] == 10:
			return false
		case v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127:
			return false
		case v4[0] == 127:
			return false
		case v4[0] == 169 && v4[1] == 254:
			return false
		case v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31:
			return false
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 0:
			return false
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 2:
			return false
		case v4[0] == 192 && v4[1] == 88 && v4[2] == 99:
			return false
		case v4[0] == 192 && v4[1] == 168:
			return false
		case v4[0] == 198 && (v4[1] == 18 || v4[1] == 19):
			return false
		case v4[0] == 198 && v4[1] == 51 && v4[2] == 100:
			return false
		case v4[0] == 203 && v4[1] == 0 && v4[2] == 113:
			return false
		case v4[0] >= 240:
			return false
		}
		return true
	}
	// IPv6: reject documentation prefix and IPv4-mapped special cases already
	// covered by To4 above; ULA/link-local/multicast were filtered above.
	if len(ip) >= 4 && ip[0] == 0x20 && ip[1] == 0x01 && ip[2] == 0x0d && ip[3] == 0xb8 {
		return false
	}
	return ip.IsGlobalUnicast()
}

func imageSegment(result imageResult) sdk.Segment {
	if result.ContentType == "image/png" {
		return sdk.ImagePNG(result.Data)
	}
	return sdk.ImageJPEG(result.Data)
}
