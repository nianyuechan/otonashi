package renderer

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
)

var (
	errSSRFBlockedAddress = errors.New("target address is not allowed")
	errSSRFBlockedPort    = errors.New("target port is not allowed")
)

// ParseUpstreamProxy validates the deployment-provided upstream proxy. Empty
// means the original direct-egress path is used unchanged. A configured value
// must be an absolute http(s) URL without surrounding whitespace, control
// characters, or a fragment.
func ParseUpstreamProxy(raw string) (*url.URL, error) {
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

// NetworkPolicy is the single decision point for webpage egress. Production
// callers allow only public addresses on the configured ports; the private
// escape hatch exists for httptest fixtures and must never be wired to a
// deployment flag.
type NetworkPolicy struct {
	AllowedPorts     map[int]bool
	AllowPrivateHost bool
	// UpstreamProxy is optional. When set, Chromium still talks only to the
	// local ssrfProxy; that proxy validates every target first and then hands
	// HTTP requests/CONNECT tunnels to this deployment-trusted upstream proxy.
	UpstreamProxy *url.URL
}

// MatchDomainHost matches an exact host or a dot-prefixed subdomain. It never
// treats a bare suffix as a match, so "evilgithub.com" is not covered by
// "github.com".
func MatchDomainHost(host, pattern string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	pattern = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(pattern)), ".")
	if host == "" || pattern == "" {
		return false
	}
	return host == pattern || strings.HasSuffix(host, "."+pattern)
}

func (p NetworkPolicy) ValidateURL(raw string) (*url.URL, error) {
	if len(raw) > 2048 {
		return nil, errors.New("url is too long")
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme == "" {
		return nil, errors.New("url must be absolute with a host")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
	default:
		return nil, errors.New("url must use http or https")
	}
	if parsed.Host == "" {
		return nil, errors.New("url must be absolute with a host")
	}
	if parsed.User != nil {
		return nil, errors.New("url must not contain userinfo")
	}
	if err := p.validateHostPort(parsed.Hostname(), webpagePortOf(parsed, 80)); err != nil {
		return nil, err
	}
	return parsed, nil
}

func webpagePortOf(parsed *url.URL, fallback int) int {
	if port := parsed.Port(); port != "" {
		if value, err := strconv.Atoi(port); err == nil {
			return value
		}
		return 0
	}
	if strings.EqualFold(parsed.Scheme, "https") {
		return 443
	}
	return fallback
}

func (p NetworkPolicy) validateHostPort(host string, port int) error {
	host = strings.TrimSpace(host)
	if host == "" {
		return errors.New("host is required")
	}
	if port <= 0 || port > 65535 {
		return errors.New("port must be between 1 and 65535")
	}
	if len(p.AllowedPorts) > 0 && !p.AllowedPorts[port] {
		return fmt.Errorf("%w: port %d", errSSRFBlockedPort, port)
	}
	if !p.AllowPrivateHost && isInternalHostName(host) {
		return fmt.Errorf("%w: internal hostname %s", errSSRFBlockedAddress, host)
	}
	if ip := net.ParseIP(host); ip != nil {
		if p.blocked(ip) {
			return fmt.Errorf("%w: %s", errSSRFBlockedAddress, ip)
		}
	}
	return nil
}

// isInternalHostName blocks names that commonly resolve to the local machine
// or a private network. It is intentionally suffix-based and case-insensitive;
// a trailing dot is ignored so "LOCALHOST." cannot bypass the check.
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

func (p NetworkPolicy) blocked(ip net.IP) bool {
	if !p.AllowPrivateHost {
		return isBlockedIP(ip)
	}
	return isBlockedEvenForFixture(ip)
}

// isBlockedEvenForFixture keeps the test-only private escape hatch narrow:
// loopback/RFC1918/CGNAT/ULA are allowed for httptest fixtures, but cloud
// metadata link-local, unspecified, multicast and reserved ranges remain
// blocked so redirect tests can prove revalidation without touching real
// network targets.
func isBlockedEvenForFixture(ip net.IP) bool {
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		return blockedIPv4(v4)
	}
	return ip[0] == 0xff
}

// IsBlockedIP reports whether ip is loopback, private, link-local, CGNAT,
// ULA, multicast, unspecified, a reserved/documentation range, or an
// IPv4-mapped IPv6 form of any of those.
func IsBlockedIP(ip net.IP) bool { return isBlockedIP(ip) }

func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	// Unmap IPv4-mapped IPv6 before every check so ::ffff:127.0.0.1 cannot
	// bypass a v4-only rule.
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		return blockedIPv4(v4)
	}
	// IPv6 ranges not covered by net.IP helpers.
	if ip[0] == 0xfe && ip[1] >= 0x80 && ip[1] <= 0xbf { // fe80::/10
		return true
	}
	if ip[0] == 0xfc || ip[0] == 0xfd { // fc00::/7
		return true
	}
	if ip[0] == 0xff { // ff00::/8
		return true
	}
	return false
}

func blockedIPv4(ip net.IP) bool {
	if len(ip) != 4 {
		return false
	}
	return ip[0] == 0 || // 0.0.0.0/8
		(ip[0] == 100 && ip[1] >= 64 && ip[1] <= 127) || // 100.64.0.0/10 CGNAT
		(ip[0] == 192 && ip[1] == 0 && ip[2] == 0) || // 192.0.0.0/24
		(ip[0] == 192 && ip[1] == 0 && ip[2] == 2) || // 192.0.2.0/24 documentation
		(ip[0] == 192 && ip[1] == 88 && ip[2] == 99) || // 192.88.99.0/24 6to4 relay
		(ip[0] == 198 && (ip[1] == 18 || ip[1] == 19)) || // 198.18.0.0/15 benchmarking
		(ip[0] == 198 && ip[1] == 51 && ip[2] == 100) || // 198.51.100.0/24 documentation
		(ip[0] == 203 && ip[1] == 0 && ip[2] == 113) || // 203.0.113.0/24 documentation
		ip[0] >= 240 // 240.0.0.0/4 reserved, includes broadcast
}

// ResolveAndValidate resolves a hostname and rejects the whole answer set if
// any address is blocked. It returns the validated concrete addresses so the
// dialer can pin one and close the DNS-rebinding window.
func (p NetworkPolicy) ResolveAndValidate(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		if p.blocked(ip) {
			return nil, fmt.Errorf("%w: %s", errSSRFBlockedAddress, ip)
		}
		return []net.IP{ip}, nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", host, err)
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("resolve %s: no addresses", host)
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, addr := range addrs {
		if addr.IP == nil {
			return nil, fmt.Errorf("%w: empty address", errSSRFBlockedAddress)
		}
		if p.blocked(addr.IP) {
			return nil, fmt.Errorf("%w: %s", errSSRFBlockedAddress, addr.IP)
		}
		ips = append(ips, addr.IP)
	}
	return ips, nil
}

// DialContext resolves the target, validates every answer, then dials only the
// concrete validated IPs. Control repeats the address check at connect time as
// a defense-in-depth guard against a resolver or transport surprise.
func (p NetworkPolicy) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("dial target %q: %w", address, err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return nil, fmt.Errorf("dial target %q: invalid port", address)
	}
	if err := p.validateHostPort(host, port); err != nil {
		return nil, err
	}
	ips, err := p.ResolveAndValidate(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			_, portText, splitErr := net.SplitHostPort(address)
			if splitErr != nil {
				return splitErr
			}
			if port, parseErr := strconv.Atoi(portText); parseErr == nil {
				if len(p.AllowedPorts) > 0 && !p.AllowedPorts[port] {
					return fmt.Errorf("%w: port %d", errSSRFBlockedPort, port)
				}
			}
			targetHost, _, splitErr := net.SplitHostPort(address)
			if splitErr != nil {
				return splitErr
			}
			if target := net.ParseIP(targetHost); target != nil && p.blocked(target) {
				return fmt.Errorf("%w: %s", errSSRFBlockedAddress, target)
			}
			return nil
		},
	}
	var lastErr error
	for _, ip := range ips {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), portText))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	return nil, fmt.Errorf("dial %s: %w", host, lastErr)
}

// ssrfProxy is a local HTTP/CONNECT proxy that applies NetworkPolicy before
// every outbound socket. Chromium is launched with this proxy and with
// proxy-bypass-list=<-loopback>, so main-frame navigation, redirects and
// subresources all pass through it.
type ssrfProxy struct {
	listener net.Listener
	server   *http.Server
	policy   NetworkPolicy
	once     sync.Once
}

func newSSRFProxy(policy NetworkPolicy) (*ssrfProxy, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           policy.DialContext,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
	}
	if policy.UpstreamProxy != nil {
		transport.Proxy = http.ProxyURL(policy.UpstreamProxy)
		transport.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	proxy := &ssrfProxy{listener: listener, policy: policy}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			proxy.handleConnect(w, r)
			return
		}
		proxy.handleHTTP(w, r, transport)
	})
	proxy.server = &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = proxy.server.Serve(listener) }()
	return proxy, nil
}

func (p *ssrfProxy) proxyURL() string { return "http://" + p.listener.Addr().String() }

func (p *ssrfProxy) Close() error {
	var err error
	p.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err = p.server.Shutdown(ctx)
		_ = p.listener.Close()
	})
	return err
}

func (p *ssrfProxy) handleHTTP(w http.ResponseWriter, r *http.Request, transport *http.Transport) {
	if r.URL == nil || r.URL.Scheme == "" || r.URL.Host == "" {
		http.Error(w, "proxy requires an absolute URL", http.StatusBadRequest)
		return
	}
	if _, err := p.policy.ValidateURL(r.URL.String()); err != nil {
		w.Header().Set("X-Otonashi-SSRF-Blocked", "1")
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	outbound := r.Clone(r.Context())
	outbound.RequestURI = ""
	outbound.Header = r.Header.Clone()
	outbound.Header.Del("Proxy-Authorization")
	outbound.Header.Del("Proxy-Connection")
	outbound.Close = false
	response, err := transport.RoundTrip(outbound)
	if err != nil {
		if errors.Is(err, errSSRFBlockedAddress) || errors.Is(err, errSSRFBlockedPort) {
			w.Header().Set("X-Otonashi-SSRF-Blocked", "1")
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		http.Error(w, "upstream request failed", http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	for key, values := range response.Header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

func (p *ssrfProxy) handleConnect(w http.ResponseWriter, r *http.Request) {
	target := r.Host
	host, portText, err := net.SplitHostPort(target)
	if err != nil {
		http.Error(w, "CONNECT requires host:port", http.StatusBadRequest)
		return
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		http.Error(w, "CONNECT requires a numeric port", http.StatusBadRequest)
		return
	}
	if err := p.policy.validateHostPort(host, port); err != nil {
		w.Header().Set("X-Otonashi-SSRF-Blocked", "1")
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}

	var upstream net.Conn
	if p.policy.UpstreamProxy != nil {
		upstream, err = p.dialUpstreamProxy(r.Context(), target)
	} else {
		upstream, err = p.policy.DialContext(r.Context(), "tcp", target)
	}
	if err != nil {
		if errors.Is(err, errSSRFBlockedAddress) || errors.Is(err, errSSRFBlockedPort) {
			w.Header().Set("X-Otonashi-SSRF-Blocked", "1")
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		http.Error(w, "upstream connect failed", http.StatusBadGateway)
		return
	}

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		_ = upstream.Close()
		http.Error(w, "CONNECT is unsupported", http.StatusInternalServerError)
		return
	}
	client, _, err := hijacker.Hijack()
	if err != nil {
		_ = upstream.Close()
		http.Error(w, "hijack failed", http.StatusInternalServerError)
		return
	}
	_, _ = client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	go relay(client, upstream)
}

// dialUpstreamProxy establishes the CONNECT tunnel to the configured upstream
// proxy. The target has already passed validateHostPort. The upstream proxy is
// deployment-trusted and is responsible for remote DNS resolution.
func (p *ssrfProxy) dialUpstreamProxy(ctx context.Context, target string) (net.Conn, error) {
	proxyURL := p.policy.UpstreamProxy
	dialAddress := upstreamProxyAddress(proxyURL)
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	var conn net.Conn
	var err error
	if strings.EqualFold(proxyURL.Scheme, "https") {
		// tls.DialWithDialer has no context, so a canceled caller could keep
		// this handshake alive for the full dialer timeout. tls.Dialer dials
		// through the context-aware net.Dialer instead.
		tlsDialer := &tls.Dialer{
			NetDialer: dialer,
			Config: &tls.Config{
				ServerName: proxyURL.Hostname(),
				MinVersion: tls.VersionTLS12,
			},
		}
		conn, err = tlsDialer.DialContext(ctx, "tcp", dialAddress)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", dialAddress)
	}
	if err != nil {
		return nil, fmt.Errorf("dial upstream proxy: %w", err)
	}
	// Bound the CONNECT handshake: use the request deadline when present and a
	// fixed fallback otherwise, and interrupt the blocking read/write promptly
	// when the context is canceled without a deadline. The deadline is cleared
	// once the tunnel is established.
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	handshakeFailed := func(err error) (net.Conn, error) {
		if !stopCancel() && ctx.Err() != nil {
			_ = conn.Close()
			return nil, ctx.Err()
		}
		_ = conn.Close()
		return nil, err
	}

	var request strings.Builder
	request.WriteString("CONNECT ")
	request.WriteString(target)
	request.WriteString(" HTTP/1.1\r\nHost: ")
	request.WriteString(target)
	request.WriteString("\r\n")
	if proxyURL.User != nil {
		username := proxyURL.User.Username()
		password, _ := proxyURL.User.Password()
		credentials := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
		request.WriteString("Proxy-Authorization: Basic ")
		request.WriteString(credentials)
		request.WriteString("\r\n")
	}
	request.WriteString("\r\n")
	if _, err := conn.Write([]byte(request.String())); err != nil {
		return handshakeFailed(fmt.Errorf("write upstream CONNECT: %w", err))
	}

	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect, Host: target})
	if err != nil {
		return handshakeFailed(fmt.Errorf("read upstream CONNECT response: %w", err))
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		stopCancel()
		if response.Body != nil {
			_ = response.Body.Close()
		}
		_ = conn.Close()
		return nil, fmt.Errorf("upstream proxy CONNECT returned %d", response.StatusCode)
	}
	stopCancel()
	_ = conn.SetDeadline(time.Time{})
	if reader.Buffered() > 0 {
		return &bufferedConn{Conn: conn, reader: reader}, nil
	}
	return conn, nil
}

func upstreamProxyAddress(proxyURL *url.URL) string {
	if proxyURL.Port() != "" {
		return proxyURL.Host
	}
	if strings.EqualFold(proxyURL.Scheme, "https") {
		return net.JoinHostPort(proxyURL.Hostname(), "443")
	}
	return net.JoinHostPort(proxyURL.Hostname(), "80")
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func relay(left, right net.Conn) {
	defer left.Close()
	defer right.Close()
	done := make(chan struct{}, 2)
	go func() {
		_, _ = copyAll(right, left)
		done <- struct{}{}
	}()
	go func() {
		_, _ = copyAll(left, right)
		done <- struct{}{}
	}()
	<-done
}

func copyAll(dst net.Conn, src net.Conn) (int64, error) {
	buffer := make([]byte, 32<<10)
	var total int64
	for {
		n, err := src.Read(buffer)
		if n > 0 {
			if _, writeErr := dst.Write(buffer[:n]); writeErr != nil {
				return total, writeErr
			}
			total += int64(n)
		}
		if err != nil {
			return total, err
		}
	}
}
