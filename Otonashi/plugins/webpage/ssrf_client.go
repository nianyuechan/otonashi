package webpage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
)

var (
	errTargetInvalid       = errors.New("webpage target is invalid")
	errTargetBlocked       = errors.New("webpage target is blocked")
	errTargetDomainBlocked = errors.New("webpage target domain is blocked")
	errTargetTooLarge      = errors.New("webpage target response is too large")
)

// parseProxyURL applies the same fail-closed checks to the plugin-side
// upstream proxy. Empty means the original direct client path is used.
func parseProxyURL(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, nil
	}
	if strings.TrimSpace(raw) != raw {
		return nil, errors.New("proxy must not contain surrounding whitespace")
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return nil, errors.New("proxy must not contain control characters")
		}
	}
	parsed, err := url.Parse(raw)
	if err != nil || !parsed.IsAbs() || parsed.Host == "" {
		return nil, errors.New("proxy must be an absolute http or https URL with a host")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
	default:
		return nil, errors.New("proxy must use http or https")
	}
	if parsed.Hostname() == "" {
		return nil, errors.New("proxy must contain a hostname")
	}
	if port := parsed.Port(); port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return nil, errors.New("proxy port must be between 1 and 65535")
		}
	}
	if parsed.Fragment != "" {
		return nil, errors.New("proxy must not contain a fragment")
	}
	return parsed, nil
}

func isInternalHostName(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" {
		return false
	}
	for _, suffix := range []string{"localhost", "local", "internal", "localdomain"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

// targetPolicy is the plugin-side SSRF gate for the static HTTP path. The
// browser path repeats the same address policy inside go-render, independently.
type targetPolicy struct {
	allowedPorts  map[int]bool
	allowPrivate  bool
	allowedDomain []string
	blockedDomain []string
}

func newTargetPolicy(allowPrivate bool, allowedPorts []int) targetPolicy {
	ports := make(map[int]bool, len(allowedPorts))
	for _, port := range allowedPorts {
		if port > 0 && port <= 65535 {
			ports[port] = true
		}
	}
	if len(ports) == 0 {
		ports[80] = true
		ports[443] = true
	}
	return targetPolicy{allowedPorts: ports, allowPrivate: allowPrivate}
}

func (p targetPolicy) withDomains(allowed, blocked []string) targetPolicy {
	p.allowedDomain = append([]string(nil), allowed...)
	p.blockedDomain = append([]string(nil), blocked...)
	return p
}

func (p targetPolicy) validateResultDomains(finalURL string, redirects []string) error {
	for _, raw := range append([]string{finalURL}, redirects...) {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		parsed, err := url.Parse(raw)
		if err != nil {
			return fmt.Errorf("%w: browser result URL is invalid", errTargetInvalid)
		}
		if parsed.Hostname() != "" && domainDenied(parsed.Hostname(), p.allowedDomain, p.blockedDomain) {
			return fmt.Errorf("%w: redirected domain is not allowed", errTargetDomainBlocked)
		}
	}
	return nil
}

func (p targetPolicy) validate(raw string) (*url.URL, error) {
	if len(raw) > 2048 {
		return nil, fmt.Errorf("%w: url exceeds 2048 bytes", errTargetInvalid)
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme == "" {
		return nil, fmt.Errorf("%w: url must be absolute", errTargetInvalid)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: url must use http or https", errTargetInvalid)
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("%w: url must not contain userinfo", errTargetInvalid)
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return nil, fmt.Errorf("%w: url must contain a host", errTargetInvalid)
	}
	if domainDenied(parsed.Hostname(), p.allowedDomain, p.blockedDomain) {
		return nil, fmt.Errorf("%w: domain %s is not allowed", errTargetDomainBlocked, parsed.Hostname())
	}
	if !p.allowPrivate && isInternalHostName(parsed.Hostname()) {
		return nil, fmt.Errorf("%w: internal hostname %s is not allowed", errTargetBlocked, parsed.Hostname())
	}
	port := 80
	if scheme == "https" {
		port = 443
	}
	if value := parsed.Port(); value != "" {
		number, err := strconv.Atoi(value)
		if err != nil || number <= 0 || number > 65535 {
			return nil, fmt.Errorf("%w: invalid port", errTargetInvalid)
		}
		port = number
	}
	if !p.allowedPorts[port] {
		return nil, fmt.Errorf("%w: port %d is not allowed", errTargetBlocked, port)
	}
	if ip := net.ParseIP(parsed.Hostname()); ip != nil && p.isBlocked(ip) {
		return nil, fmt.Errorf("%w: address %s is not allowed", errTargetBlocked, ip)
	}
	parsed.Scheme = scheme
	return parsed, nil
}

func (p targetPolicy) isBlocked(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLoopback() || ip.IsPrivate() {
		return !p.allowPrivate
	}
	if ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		return blockedV4(v4, p.allowPrivate)
	}
	if ip[0] == 0xff {
		return true
	}
	if ip[0] == 0xfc || ip[0] == 0xfd {
		return !p.allowPrivate
	}
	return false
}

func blockedV4(ip net.IP, allowPrivate bool) bool {
	if len(ip) != 4 {
		return true
	}
	if ip[0] == 127 {
		return !allowPrivate
	}
	if ip[0] == 10 || (ip[0] == 172 && ip[1] >= 16 && ip[1] <= 31) || (ip[0] == 192 && ip[1] == 168) {
		return !allowPrivate
	}
	if ip[0] == 100 && ip[1] >= 64 && ip[1] <= 127 {
		return !allowPrivate
	}
	return ip[0] == 0 ||
		(ip[0] == 192 && ip[1] == 0 && ip[2] == 0) ||
		(ip[0] == 192 && ip[1] == 0 && ip[2] == 2) ||
		(ip[0] == 192 && ip[1] == 88 && ip[2] == 99) ||
		(ip[0] == 198 && (ip[1] == 18 || ip[1] == 19)) ||
		(ip[0] == 198 && ip[1] == 51 && ip[2] == 100) ||
		(ip[0] == 203 && ip[1] == 0 && ip[2] == 113) ||
		ip[0] >= 240
}

func (p targetPolicy) resolve(ctx context.Context, host string) ([]net.IP, error) {
	if !p.allowPrivate && isInternalHostName(host) {
		return nil, fmt.Errorf("%w: internal hostname %s is not allowed", errTargetBlocked, host)
	}
	if ip := net.ParseIP(host); ip != nil {
		if p.isBlocked(ip) {
			return nil, fmt.Errorf("%w: address %s is not allowed", errTargetBlocked, ip)
		}
		return []net.IP{ip}, nil
	}
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(addresses) == 0 {
		return nil, fmt.Errorf("resolve %s: no addresses", host)
	}
	ips := make([]net.IP, 0, len(addresses))
	for _, address := range addresses {
		if p.isBlocked(address.IP) {
			return nil, fmt.Errorf("%w: address %s is not allowed", errTargetBlocked, address.IP)
		}
		ips = append(ips, address.IP)
	}
	return ips, nil
}

func (p targetPolicy) dialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portText)
	if err != nil || !p.allowedPorts[port] {
		return nil, fmt.Errorf("%w: port %d is not allowed", errTargetBlocked, port)
	}
	ips, err := p.resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{
		Timeout:   4 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			targetHost, _, splitErr := net.SplitHostPort(address)
			if splitErr != nil {
				return splitErr
			}
			if target := net.ParseIP(targetHost); target != nil && p.isBlocked(target) {
				return fmt.Errorf("%w: address %s is not allowed", errTargetBlocked, target)
			}
			return nil
		},
	}
	var lastErr error
	for _, ip := range ips {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), portText))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	return nil, fmt.Errorf("dial %s: %w", host, lastErr)
}

func newSafeHTTPClient(policy targetPolicy) *http.Client {
	transport := &http.Transport{
		Proxy:               nil,
		DialContext:         policy.dialContext,
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     60 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// newProxyHTTPClient uses the deployment-trusted upstream proxy for target
// dialing. The plugin still validates every target and every redirect hop
// before this client is called; only the proxy address itself is dialed without
// the target policy.
func newProxyHTTPClient(proxyURL *url.URL) *http.Client {
	transport := &http.Transport{
		Proxy:               http.ProxyURL(proxyURL),
		DialContext:         (&net.Dialer{Timeout: 4 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     60 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type fetchedPage struct {
	Body        []byte
	ContentType string
	StatusCode  int
	FinalURL    string
	Redirects   []string
	Elapsed     time.Duration
}

// fetchPage follows at most five redirects manually and validates every hop
// before dialing it. It never delegates redirect handling to net/http, so a
// 30x to a private or non-whitelisted target cannot slip through.
func fetchPage(ctx context.Context, client *http.Client, policy targetPolicy, raw string, bodyLimit int64, readBody bool) (fetchedPage, error) {
	start := time.Now()
	current, err := policy.validate(raw)
	if err != nil {
		return fetchedPage{}, err
	}
	chain := []string{current.String()}
	for hop := 0; hop <= 5; hop++ {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, current.String(), nil)
		if err != nil {
			return fetchedPage{}, err
		}
		request.Header.Set("User-Agent", "Otonashi-Webpage/1.0 (+https://github.com/nianyuechan/otonashi)")
		request.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.1")
		response, err := client.Do(request)
		if err != nil {
			return fetchedPage{}, err
		}
		if response.StatusCode >= 300 && response.StatusCode < 400 {
			location := strings.TrimSpace(response.Header.Get("Location"))
			_ = response.Body.Close()
			if location == "" {
				return fetchedPage{StatusCode: response.StatusCode, FinalURL: current.String(), Redirects: chain, Elapsed: time.Since(start)}, nil
			}
			if hop == 5 {
				return fetchedPage{}, fmt.Errorf("%w: too many redirects", errTargetInvalid)
			}
			next, err := current.Parse(location)
			if err != nil {
				return fetchedPage{}, fmt.Errorf("%w: invalid redirect target", errTargetInvalid)
			}
			next, err = policy.validate(next.String())
			if err != nil {
				return fetchedPage{}, err
			}
			current = next
			chain = append(chain, current.String())
			continue
		}
		page := fetchedPage{
			ContentType: response.Header.Get("Content-Type"),
			StatusCode:  response.StatusCode,
			FinalURL:    current.String(),
			Redirects:   chain,
			Elapsed:     time.Since(start),
		}
		if readBody {
			data, readErr := io.ReadAll(io.LimitReader(response.Body, bodyLimit+1))
			_ = response.Body.Close()
			if readErr != nil {
				return fetchedPage{}, readErr
			}
			if int64(len(data)) > bodyLimit {
				return fetchedPage{}, fmt.Errorf("%w: response exceeds %d bytes", errTargetTooLarge, bodyLimit)
			}
			page.Body = data
		} else {
			_, _ = io.CopyN(io.Discard, response.Body, 32<<10)
			_ = response.Body.Close()
		}
		return page, nil
	}
	return fetchedPage{}, fmt.Errorf("%w: too many redirects", errTargetInvalid)
}
