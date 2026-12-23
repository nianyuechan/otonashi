package pixiv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	defaultAPIBase = "https://www.pixiv.net"
	pixivReferer   = "https://www.pixiv.net/"
	pximgHost      = "i.pximg.net"
	browserUA      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

	maxJSONBytes  = 2 << 20
	coverMaxBytes = 8 << 20
	imageMaxBytes = 15 << 20
)

var (
	errNotFound      = errors.New("pixiv: artwork not found")
	errAccessDenied  = errors.New("pixiv: access denied")
	errHostBlocked   = errors.New("pixiv: image host is not allowed")
	errImageTooLarge = errors.New("pixiv: image exceeds size limit")
	errBlockedIP     = errors.New("pixiv: address is private or loopback")
	errNotImage      = errors.New("pixiv: response is not an image")
	errInvalidJSON   = errors.New("pixiv: invalid json response")
)

const r18BlockedText = "该作品为 R-18 / 限制级内容，当前配置已拦截。"

// illustTag is one tag entry of the illust detail payload. Pixiv exposes the
// translated name either as translated_tag_name or inside the translation map
// keyed by language code.
type illustTag struct {
	Tag               string            `json:"tag"`
	TranslatedTagName string            `json:"translated_tag_name"`
	Translation       map[string]string `json:"translation"`
}

// illustURLs mirrors the per-page URL object of the illust Ajax payload.
type illustURLs struct {
	Original string `json:"original"`
	Regular  string `json:"regular"`
	Small    string `json:"small"`
	Thumb    string `json:"thumb"`
	Mini     string `json:"mini"`
}

// illustBody is the body of GET /ajax/illust/<pid>.
type illustBody struct {
	IllustID      string `json:"illustId"`
	ID            string `json:"id"`
	IllustTitle   string `json:"illustTitle"`
	Title         string `json:"title"`
	UserName      string `json:"userName"`
	UserID        string `json:"userId"`
	CreateDate    string `json:"createDate"`
	PageCount     int    `json:"pageCount"`
	XRestrict     int    `json:"xRestrict"`
	AIType        int    `json:"aiType"`
	IllustComment string `json:"illustComment"`
	Description   string `json:"description"`
	Width         int    `json:"width"`
	Height        int    `json:"height"`
	ViewCount     int    `json:"viewCount"`
	LikeCount     int    `json:"likeCount"`
	BookmarkCount int    `json:"bookmarkCount"`
	CommentCount  int    `json:"commentCount"`
	Tags          struct {
		Tags []illustTag `json:"tags"`
	} `json:"tags"`
	URLs illustURLs `json:"urls"`
}

// pid returns the canonical artwork id, preferring illustId and falling back
// to the legacy id field or the requested id.
func (b illustBody) pid(fallback string) string {
	if id := strings.TrimSpace(b.IllustID); id != "" {
		return id
	}
	if id := strings.TrimSpace(b.ID); id != "" {
		return id
	}
	return strings.TrimSpace(fallback)
}

// restricted reports whether the artwork is R-18 / R-18G either by the
// xRestrict flag or by a tag (original, translated name or translation map)
// whose text carries "R-18" (case-insensitive, which covers R-18 and R-18G).
func (b illustBody) restricted() bool {
	if b.XRestrict > 0 {
		return true
	}
	return tagListRestricted(b.Tags.Tags)
}

// illustPage is one entry of GET /ajax/illust/<pid>/pages.
type illustPage struct {
	URLs   illustURLs `json:"urls"`
	Width  int        `json:"width"`
	Height int        `json:"height"`
}

type illustEnvelope struct {
	Error   bool            `json:"error"`
	Message string          `json:"message"`
	Body    json.RawMessage `json:"body"`
}

type pagesEnvelope struct {
	Error   bool            `json:"error"`
	Message string          `json:"message"`
	Body    json.RawMessage `json:"body"`
}

type pixivClient struct {
	apiBase  string
	injected *http.Client
	mu       sync.Mutex
	clients  map[string]*http.Client
}

func newPixivClient(options Options) *pixivClient {
	base := strings.TrimRight(strings.TrimSpace(options.APIBase), "/")
	if base == "" {
		base = defaultAPIBase
	}
	return &pixivClient{apiBase: base, injected: options.HTTPClient, clients: map[string]*http.Client{}}
}

// clientFor returns the HTTP client for one resolved configuration. An
// injected test client is honoured as-is; otherwise an explicit proxy_url wins,
// falling back to live environment proxy variables when unset (respecting
// NO_PROXY/no_proxy). Without any effective proxy the transport blocks
// private/loopback addresses; with a proxy the request-level host allowlist
// still limits every image request to the Pixiv hosts.
func (c *pixivClient) clientFor(cfg Config) *http.Client {
	if c.injected != nil {
		return c.injected
	}
	var proxy *url.URL
	if raw := strings.TrimSpace(cfg.ProxyURL); raw != "" {
		if parsed, err := url.Parse(raw); err == nil {
			proxy = parsed
		}
	}
	if proxy == nil {
		proxy = resolveEnvProxy(c.apiBase)
	}
	key := ""
	if proxy != nil {
		key = proxy.String()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if client, ok := c.clients[key]; ok {
		return client
	}
	client := newSafeHTTPClient(proxy)
	c.clients[key] = client
	return client
}

// resolveEnvProxy reads proxy environment variables live (avoiding
// http.ProxyFromEnvironment's process-wide sync.Once cache) for rawTarget,
// honouring NO_PROXY and no_proxy. Invalid candidates are skipped.
func resolveEnvProxy(rawTarget string) *url.URL {
	targetRaw := strings.TrimSpace(rawTarget)
	if targetRaw == "" {
		targetRaw = defaultAPIBase
	}
	target, err := url.Parse(targetRaw)
	if err != nil {
		return nil
	}
	host := target.Hostname()
	if host == "" {
		return nil
	}
	if hostMatchesNoProxy(host, os.Getenv("NO_PROXY")) || hostMatchesNoProxy(host, os.Getenv("no_proxy")) {
		return nil
	}
	var candidates []string
	if strings.EqualFold(target.Scheme, "http") {
		candidates = []string{"HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"}
	} else {
		candidates = []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"}
	}
	for _, name := range candidates {
		if parsed := parseEnvProxyURL(os.Getenv(name)); parsed != nil {
			return parsed
		}
	}
	return nil
}

// hostMatchesNoProxy reports whether host matches any comma-separated entry in
// rawNoProxy. It handles "*", CIDR ranges, optional :port suffixes without
// breaking IPv6 literals, and leading-dot domain suffixes.
func hostMatchesNoProxy(host, rawNoProxy string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	host = strings.TrimSuffix(host, ".")
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	host = strings.TrimSuffix(host, ".")
	if host == "" || strings.TrimSpace(rawNoProxy) == "" {
		return false
	}
	targetIP := net.ParseIP(host)
	for _, part := range strings.Split(rawNoProxy, ",") {
		entry := strings.ToLower(strings.TrimSpace(part))
		if entry == "" {
			continue
		}
		if entry == "*" {
			return true
		}
		if _, cidr, err := net.ParseCIDR(entry); err == nil {
			if targetIP != nil && cidr.Contains(targetIP) {
				return true
			}
			continue
		}
		if h, _, err := net.SplitHostPort(entry); err == nil {
			entry = h
		}
		if strings.HasPrefix(entry, "[") && strings.HasSuffix(entry, "]") {
			entry = entry[1 : len(entry)-1]
		}
		entry = strings.TrimSuffix(entry, ".")
		pattern := strings.TrimPrefix(entry, ".")
		if pattern == "" {
			continue
		}
		if host == pattern || strings.HasSuffix(host, "."+pattern) {
			return true
		}
	}
	return false
}

// parseEnvProxyURL validates one environment proxy value and returns a parsed
// URL for allowed schemes (http, https, socks5, socks5h), prepending "http://"
// when no scheme is present.
func parseEnvProxyURL(raw string) *url.URL {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 512 || strings.ContainsAny(raw, " \t\r\n") {
		return nil
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" {
		return nil
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "http", "https", "socks5", "socks5h":
		parsed.Scheme = scheme
		return parsed
	default:
		return nil
	}
}

func (c *pixivClient) close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, client := range c.clients {
		if transport, ok := client.Transport.(*http.Transport); ok {
			transport.CloseIdleConnections()
		}
	}
	c.clients = map[string]*http.Client{}
}

// newSafeHTTPClient builds the production transport. Without a proxy the
// dialer resolves the host and connects only to verified public unicast
// addresses, blocking SSRF towards loopback, private and link-local networks
// even if a whitelisted name resolves to one. Redirects are not followed so a
// 30x can never leave the allowlisted host.
func newSafeHTTPClient(proxy *url.URL) *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           guardedDialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          8,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 12 * time.Second,
	}
	if proxy != nil {
		transport.Proxy = http.ProxyURL(proxy)
		transport.DialContext = (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// isBlockedIP reports whether ip is not a normal public unicast address. It
// rejects loopback, private, link-local, CGNAT, documentation, benchmarking,
// multicast and reserved ranges for both address families.
func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		if v4.IsLoopback() || v4.IsPrivate() || v4.IsLinkLocalUnicast() || v4.IsLinkLocalMulticast() ||
			v4.IsMulticast() || v4.IsUnspecified() || v4.IsInterfaceLocalMulticast() {
			return true
		}
		switch {
		case v4[0] == 0, v4[0] >= 240:
			return true
		case v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127:
			return true
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 0:
			return true
		case v4[0] == 198 && (v4[1] == 18 || v4[1] == 19):
			return true
		case v4[0] == 198 && v4[1] == 51 && v4[2] == 100:
			return true
		case v4[0] == 203 && v4[1] == 0 && v4[2] == 113:
			return true
		}
		return false
	}
	if len(ip) >= 4 && ip[0] == 0x20 && ip[1] == 0x01 && ip[2] == 0x0d && ip[3] == 0xb8 {
		return true
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast()
}

// guardedDialContext resolves the target host and dials only verified public
// addresses. The Control hook repeats the address check on the socket that is
// actually about to connect, guarding against DNS rebinding between lookup
// and dial. Proxy is always nil on this path so no environment proxy can
// bypass the check.
func guardedDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	var ips []net.IP
	if parsed := net.ParseIP(host); parsed != nil {
		if isBlockedIP(parsed) {
			return nil, fmt.Errorf("%w: %s", errBlockedIP, parsed)
		}
		ips = []net.IP{parsed}
	} else {
		addresses, lookupErr := net.DefaultResolver.LookupIPAddr(ctx, host)
		if lookupErr != nil {
			return nil, lookupErr
		}
		if len(addresses) == 0 {
			return nil, fmt.Errorf("pixiv: resolve %s: no addresses", host)
		}
		for _, entry := range addresses {
			if isBlockedIP(entry.IP) {
				return nil, fmt.Errorf("%w: %s", errBlockedIP, entry.IP)
			}
			ips = append(ips, entry.IP)
		}
	}
	dialer := &net.Dialer{
		Timeout:   4 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, target string, _ syscall.RawConn) error {
			targetHost, _, splitErr := net.SplitHostPort(target)
			if splitErr != nil {
				return splitErr
			}
			if ip := net.ParseIP(targetHost); ip != nil && isBlockedIP(ip) {
				return fmt.Errorf("%w: %s", errBlockedIP, ip)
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
		lastErr = errors.New("pixiv: no usable address")
	}
	return nil, fmt.Errorf("dial %s: %w", host, lastErr)
}

// cookieHeaderValue normalises the operator cookie: a bare PHPSESSID value
// gets the "PHPSESSID=" prefix, anything already containing "=" is sent
// verbatim as the Cookie header. The cookie is only ever attached to metadata
// requests against the Pixiv API host (getJSON); image downloads to i.pximg.net
// or a pximg_mirror never carry it. The value never reaches logs or replies.
func cookieHeaderValue(cookie string) string {
	cookie = strings.TrimSpace(cookie)
	if cookie == "" {
		return ""
	}
	if strings.Contains(cookie, "=") {
		return cookie
	}
	return "PHPSESSID=" + cookie
}

func (c *pixivClient) getJSON(ctx context.Context, cfg Config, endpoint string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Referer", pixivReferer)
	request.Header.Set("User-Agent", browserUA)
	request.Header.Set("Accept", "application/json")
	if cookie := cookieHeaderValue(cfg.Cookie); cookie != "" {
		request.Header.Set("Cookie", cookie)
	}
	response, err := c.clientFor(cfg).Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, errNotFound
	case http.StatusForbidden, http.StatusTooManyRequests:
		return nil, errAccessDenied
	default:
		return nil, fmt.Errorf("pixiv: http status %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxJSONBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxJSONBytes {
		return nil, errInvalidJSON
	}
	return data, nil
}

func (c *pixivClient) fetchIllust(ctx context.Context, cfg Config, pid string) (illustBody, error) {
	data, err := c.getJSON(ctx, cfg, c.apiBase+"/ajax/illust/"+pid)
	if err != nil {
		return illustBody{}, err
	}
	var envelope illustEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return illustBody{}, errInvalidJSON
	}
	if envelope.Error {
		return illustBody{}, errNotFound
	}
	var body illustBody
	if err := json.Unmarshal(envelope.Body, &body); err != nil {
		return illustBody{}, errInvalidJSON
	}
	if strings.TrimSpace(body.IllustID) == "" && strings.TrimSpace(body.ID) == "" &&
		strings.TrimSpace(body.IllustTitle) == "" && strings.TrimSpace(body.Title) == "" {
		return illustBody{}, errNotFound
	}
	return body, nil
}

func (c *pixivClient) fetchPages(ctx context.Context, cfg Config, pid string) ([]illustPage, error) {
	data, err := c.getJSON(ctx, cfg, c.apiBase+"/ajax/illust/"+pid+"/pages")
	if err != nil {
		return nil, err
	}
	var envelope pagesEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, errInvalidJSON
	}
	if envelope.Error {
		return nil, errNotFound
	}
	var pages []illustPage
	if err := json.Unmarshal(envelope.Body, &pages); err != nil {
		return nil, errInvalidJSON
	}
	return pages, nil
}

// imageTarget validates one image URL against the host allowlist and applies
// the configured mirror host. Only https URLs on i.pximg.net or the configured
// mirror are accepted; credentials and non-default ports are rejected.
func (c *pixivClient) imageTarget(cfg Config, raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return nil, errHostBlocked
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" {
		return nil, errHostBlocked
	}
	if !strings.EqualFold(parsed.Scheme, "https") || parsed.User != nil {
		return nil, errHostBlocked
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return nil, errHostBlocked
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if host == pximgHost {
		if cfg.PximgMirror != "" {
			parsed.Host = cfg.PximgMirror
		}
		return parsed, nil
	}
	if cfg.PximgMirror != "" && host == cfg.PximgMirror {
		return parsed, nil
	}
	return nil, fmt.Errorf("%w: %s", errHostBlocked, host)
}

func (c *pixivClient) fetchImage(ctx context.Context, cfg Config, rawURL string, maxBytes int) ([]byte, error) {
	target, err := c.imageTarget(cfg, rawURL)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Referer", pixivReferer)
	request.Header.Set("User-Agent", browserUA)
	request.Header.Set("Accept", "image/jpeg,image/png,image/webp,image/gif;q=0.9")
	// The operator cookie must stay on the API host: image requests go to
	// i.pximg.net or a third-party pximg_mirror and never receive it.
	response, err := c.clientFor(cfg).Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, errNotFound
	case http.StatusForbidden, http.StatusTooManyRequests:
		return nil, errAccessDenied
	default:
		return nil, fmt.Errorf("pixiv: image http status %d", response.StatusCode)
	}
	if maxBytes <= 0 {
		maxBytes = imageMaxBytes
	}
	if response.ContentLength > int64(maxBytes) {
		return nil, errImageTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, int64(maxBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBytes {
		return nil, errImageTooLarge
	}
	if len(data) == 0 || !strings.HasPrefix(http.DetectContentType(data), "image/") {
		return nil, errNotImage
	}
	return data, nil
}

// friendlyError maps client errors to operator-friendly Chinese messages.
func friendlyError(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return "请求 Pixiv 超时，请检查 proxy_url 代理配置后重试。"
	case errors.Is(err, errNotFound):
		return "作品不存在或已被设为私密（404）。"
	case errors.Is(err, errAccessDenied):
		return "访问受限（HTTP 403/429），请检查 proxy_url 代理或 cookie 配置。"
	case errors.Is(err, errImageTooLarge):
		return "作品图片超过大小限制，已放弃发送。"
	case errors.Is(err, errHostBlocked), errors.Is(err, errBlockedIP):
		return "作品图片域名未通过白名单校验，已拒绝下载。"
	case errors.Is(err, errInvalidJSON):
		return "Pixiv 返回了无法解析的数据，请稍后重试。"
	case errors.Is(err, errNotImage):
		return "作品图片数据无效，已放弃发送。"
	}
	return "网络不可达或请求超时，请检查 proxy_url 代理配置后重试。"
}
