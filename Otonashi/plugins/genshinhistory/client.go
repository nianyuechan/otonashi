package genshinhistory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

const (
	searchPath = "/common/blackboard/ys_obc/v1/search/content"
	infoPath   = "/common/blackboard/ys_obc/v1/content/info"

	defaultSearchBase = "https://api-takumi.mihoyo.com"
	defaultInfoBase   = "https://api-static.mihoyo.com"
	obcLinkBase       = "https://bbs.mihoyo.com/ys/obc/content/"

	obcTimeout            = 8 * time.Second
	maxAPIResponseBytes   = 2 << 20
	maxIconBytes          = 2 << 20
	defaultMaxRedirects   = 3
	maxURLBytes           = 8192
	obcReferer            = "https://bbs.mihoyo.com/"
	defaultIconMaxWidthPx = 160
)

var (
	errHostBlocked      = errors.New("genshinhistory: host is not allowed")
	errInvalidTarget    = errors.New("genshinhistory: target url is invalid")
	errResponseTooLarge = errors.New("genshinhistory: response exceeds size limit")
	errUpstream         = errors.New("genshinhistory: upstream unavailable")
	errNotFound         = errors.New("genshinhistory: entry not found")
	errEmptyContent     = errors.New("genshinhistory: entry has no readable content")
	errBadPayload       = errors.New("genshinhistory: malformed upstream payload")
)

// hostPolicy is the plugin-local egress gate: only official miHoYo/Miyoushe
// hosts on the standard web ports, validated again for every redirect hop.
type hostPolicy struct {
	suffixes []string
	ports    map[int]bool
}

var officialHostSuffixes = []string{"mihoyo.com", "miyoushe.com"}

func newHostPolicy(extraSuffixes []string, allowedPorts []int) hostPolicy {
	suffixes := make([]string, 0, len(officialHostSuffixes)+len(extraSuffixes))
	for _, suffix := range append(append([]string(nil), officialHostSuffixes...), extraSuffixes...) {
		normalized := strings.Trim(strings.ToLower(strings.TrimSpace(suffix)), ".")
		if normalized == "" {
			continue
		}
		suffixes = append(suffixes, normalized)
	}
	ports := make(map[int]bool, 2)
	if len(allowedPorts) == 0 {
		ports[80] = true
		ports[443] = true
	} else {
		for _, port := range allowedPorts {
			if port > 0 && port <= 65535 {
				ports[port] = true
			}
		}
		if len(ports) == 0 {
			ports[80] = true
			ports[443] = true
		}
	}
	return hostPolicy{suffixes: suffixes, ports: ports}
}

func (p hostPolicy) allowsHost(host string) bool {
	host = strings.Trim(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" {
		return false
	}
	for _, suffix := range p.suffixes {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

// validateURL accepts only http/https URLs on an allowed host and port with no
// credentials in the authority section.
func (p hostPolicy) validateURL(raw string) (*url.URL, error) {
	if raw == "" || len(raw) > maxURLBytes || strings.ContainsAny(raw, " \t\r\n") {
		return nil, errInvalidTarget
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" {
		return nil, errInvalidTarget
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, errInvalidTarget
	}
	if parsed.User != nil {
		return nil, errInvalidTarget
	}
	if !p.allowsHost(parsed.Hostname()) {
		return nil, fmt.Errorf("%w: %s", errHostBlocked, parsed.Hostname())
	}
	port := 80
	if scheme == "https" {
		port = 443
	}
	if rawPort := parsed.Port(); rawPort != "" {
		value, convErr := strconv.Atoi(rawPort)
		if convErr != nil || value <= 0 || value > 65535 {
			return nil, errInvalidTarget
		}
		port = value
	}
	if !p.ports[port] {
		return nil, fmt.Errorf("%w: port %d", errHostBlocked, port)
	}
	parsed.Scheme = scheme
	return parsed, nil
}

// redirectPolicy re-validates every redirect hop against the same host and
// port whitelist, so a 30x can never leave the official domains.
func (p hostPolicy) redirectPolicy(maxRedirects int) func(*http.Request, []*http.Request) error {
	if maxRedirects < 0 {
		maxRedirects = 0
	}
	return func(request *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errors.New("genshinhistory: redirect limit reached")
		}
		if request == nil || request.URL == nil {
			return errInvalidTarget
		}
		if _, err := p.validateURL(request.URL.String()); err != nil {
			return err
		}
		return nil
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
		ip = v4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		if len(v4) != 4 {
			return true
		}
		switch {
		case v4[0] == 0:
			return true
		case v4[0] == 10:
			return true
		case v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127:
			return true
		case v4[0] == 127:
			return true
		case v4[0] == 169 && v4[1] == 254:
			return true
		case v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31:
			return true
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 0:
			return true
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 2:
			return true
		case v4[0] == 192 && v4[1] == 88 && v4[2] == 99:
			return true
		case v4[0] == 192 && v4[1] == 168:
			return true
		case v4[0] == 198 && (v4[1] == 18 || v4[1] == 19):
			return true
		case v4[0] == 198 && v4[1] == 51 && v4[2] == 100:
			return true
		case v4[0] == 203 && v4[1] == 0 && v4[2] == 113:
			return true
		case v4[0] >= 240:
			return true
		}
		return false
	}
	// IPv6: ULA, link-local and multicast are already rejected above; also
	// reject the documentation prefix.
	if len(ip) >= 4 && ip[0] == 0x20 && ip[1] == 0x01 && ip[2] == 0x0d && ip[3] == 0xb8 {
		return true
	}
	return false
}

// publicDialContext resolves the target host and dials only verified public
// addresses. The Control hook repeats the address check on the socket that is
// actually about to connect, guarding against DNS rebinding between lookup and
// dial. Proxy is always nil so no environment proxy can bypass the check.
func publicDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	var ips []net.IP
	if parsed := net.ParseIP(host); parsed != nil {
		if isBlockedIP(parsed) {
			return nil, fmt.Errorf("%w: address %s", errHostBlocked, parsed)
		}
		ips = []net.IP{parsed}
	} else {
		addresses, lookupErr := net.DefaultResolver.LookupIPAddr(ctx, host)
		if lookupErr != nil {
			return nil, lookupErr
		}
		if len(addresses) == 0 {
			return nil, fmt.Errorf("genshinhistory: resolve %s: no addresses", host)
		}
		for _, entry := range addresses {
			if isBlockedIP(entry.IP) {
				return nil, fmt.Errorf("%w: address %s", errHostBlocked, entry.IP)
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
				return fmt.Errorf("%w: address %s", errHostBlocked, ip)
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
		lastErr = errors.New("genshinhistory: no usable address")
	}
	return nil, fmt.Errorf("dial %s: %w", host, lastErr)
}

func newSafeHTTPClient(policy hostPolicy) *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           publicDialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 8 * time.Second,
	}
	return &http.Client{
		Transport:     transport,
		CheckRedirect: policy.redirectPolicy(defaultMaxRedirects),
	}
}

type searchItem struct {
	ContentID string
	Title     string
	Icon      string
	Template  string
	Category  string
	Summary   string
}

type detailInfo struct {
	ContentID   string
	Title       string
	Icon        string
	Template    string
	Category    string
	ContentHTML string
}

type obcClient struct {
	http       *http.Client
	searchBase string
	infoBase   string
	policy     hostPolicy
}

func newOBCClient(options Options, policy hostPolicy) *obcClient {
	searchBase := strings.TrimRight(strings.TrimSpace(options.SearchBaseURL), "/")
	if searchBase == "" {
		searchBase = defaultSearchBase
	}
	infoBase := strings.TrimRight(strings.TrimSpace(options.InfoBaseURL), "/")
	if infoBase == "" {
		infoBase = defaultInfoBase
	}
	client := options.HTTPClient
	if client == nil {
		client = newSafeHTTPClient(policy)
	}
	return &obcClient{http: client, searchBase: searchBase, infoBase: infoBase, policy: policy}
}

func buildSearchURL(base, keyword string) string {
	return strings.TrimRight(base, "/") + searchPath + "?app_sn=ys_obc&keyword=" + url.QueryEscape(keyword) + "&page=1"
}

func buildInfoURL(base, contentID string) string {
	return strings.TrimRight(base, "/") + infoPath + "?app_sn=ys_obc&content_id=" + url.QueryEscape(contentID)
}

func obcContentLink(contentID string) string {
	if contentID == "" {
		return ""
	}
	return obcLinkBase + url.PathEscape(contentID) + "/detail?bbs_presentation_style=no_header"
}

func (c *obcClient) get(ctx context.Context, rawURL string, limit int64, accept string) ([]byte, error) {
	if _, err := c.policy.validateURL(rawURL); err != nil {
		return nil, err
	}
	requestCtx, cancel := context.WithTimeout(ctx, obcTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errInvalidTarget
	}
	// The official CDN rejects non-browser agents, so every OBC request uses
	// the shared browser User-Agent and the bbs Referer.
	request.Header.Set("User-Agent", pluginkit.MiyousheUserAgent)
	request.Header.Set("Referer", obcReferer)
	request.Header.Set("Accept", accept)
	response, err := c.http.Do(request)
	if err != nil {
		// Deliberately wrap without echoing the full URL in the message.
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return nil, fmt.Errorf("%w: %v", errUpstream, err)
		}
		return nil, fmt.Errorf("%w: request failed", errUpstream)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, fmt.Errorf("%w: status %d", errUpstream, response.StatusCode)
	}
	if response.ContentLength > limit {
		return nil, errResponseTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read failed", errUpstream)
	}
	if int64(len(data)) > limit {
		return nil, errResponseTooLarge
	}
	return data, nil
}

func (c *obcClient) search(ctx context.Context, keyword string) (searchItem, error) {
	rawURL := buildSearchURL(c.searchBase, keyword)
	data, err := c.get(ctx, rawURL, maxAPIResponseBytes, "application/json")
	if err != nil {
		return searchItem{}, err
	}
	return parseSearchResponse(data, keyword)
}

func (c *obcClient) detail(ctx context.Context, fallback searchItem) (detailInfo, error) {
	rawURL := buildInfoURL(c.infoBase, fallback.ContentID)
	data, err := c.get(ctx, rawURL, maxAPIResponseBytes, "application/json")
	if err != nil {
		return detailInfo{}, err
	}
	return parseDetailResponse(data, fallback)
}

func (c *obcClient) downloadIcon(ctx context.Context, rawURL string) (string, error) {
	if rawURL == "" {
		return "", errInvalidTarget
	}
	if strings.HasPrefix(rawURL, "//") {
		rawURL = "https:" + rawURL
	}
	data, err := c.get(ctx, rawURL, maxIconBytes, "image/jpeg,image/png,image/webp,image/gif;q=0.9,*/*;q=0.1")
	if err != nil {
		return "", err
	}
	uri, err := imageDataURI(data, defaultIconMaxWidthPx)
	if err != nil {
		return "", err
	}
	return uri, nil
}

// flexibleString decodes a JSON field that may be either a string or a number.
func flexibleString(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strings.TrimSpace(text)
	}
	var number json.Number
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&number) == nil {
		return number.String()
	}
	return ""
}

func checkRetcode(raw json.RawMessage) error {
	code := strings.TrimSpace(flexibleString(raw))
	if code == "" || code == "0" {
		return nil
	}
	return fmt.Errorf("%w: retcode %s", errUpstream, code)
}

func parseSearchResponse(data []byte, keyword string) (searchItem, error) {
	var envelope struct {
		Retcode json.RawMessage `json:"retcode"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return searchItem{}, errBadPayload
	}
	if err := checkRetcode(envelope.Retcode); err != nil {
		return searchItem{}, err
	}
	items := extractSearchItems(envelope.Data, 0)
	if len(items) == 0 {
		return searchItem{}, errNotFound
	}
	wanted := normalizeKeyword(keyword)
	for _, item := range items {
		if normalizeKeyword(item.Title) == wanted {
			return item, nil
		}
	}
	return items[0], nil
}

func extractSearchItems(raw json.RawMessage, depth int) []searchItem {
	if depth > 4 {
		return nil
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	switch raw[0] {
	case '[':
		var list []map[string]json.RawMessage
		if json.Unmarshal(raw, &list) == nil {
			items := make([]searchItem, 0, len(list))
			for _, fields := range list {
				if item, ok := mapToSearchItem(fields); ok {
					items = append(items, item)
				}
			}
			return items
		}
	case '{':
		var object map[string]json.RawMessage
		if json.Unmarshal(raw, &object) != nil {
			return nil
		}
		if item, ok := mapToSearchItem(object); ok {
			return []searchItem{item}
		}
		for _, key := range []string{"list", "items", "results", "content_list", "data", "result"} {
			if child, ok := object[key]; ok {
				if items := extractSearchItems(child, depth+1); len(items) > 0 {
					return items
				}
			}
		}
	}
	return nil
}

func mapToSearchItem(fields map[string]json.RawMessage) (searchItem, bool) {
	if len(fields) == 0 {
		return searchItem{}, false
	}
	contentID := firstNonEmpty(flexibleString(fields["content_id"]), flexibleString(fields["id"]))
	if contentID == "" {
		return searchItem{}, false
	}
	return searchItem{
		ContentID: contentID,
		Title:     flexibleString(fields["title"]),
		Icon:      flexibleString(fields["icon"]),
		Template:  flexibleString(fields["template"]),
		Category:  firstNonEmpty(flexibleString(fields["category"]), flexibleString(fields["type_name"]), flexibleString(fields["sub_type_name"])),
		Summary:   flexibleString(fields["summary"]),
	}, true
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func parseDetailResponse(data []byte, fallback searchItem) (detailInfo, error) {
	var envelope struct {
		Retcode json.RawMessage `json:"retcode"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return detailInfo{}, errBadPayload
	}
	if err := checkRetcode(envelope.Retcode); err != nil {
		return detailInfo{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(envelope.Data))
	decoder.UseNumber()
	var payload any
	if err := decoder.Decode(&payload); err != nil {
		return detailInfo{}, errBadPayload
	}
	info := detailInfo{
		ContentID: fallback.ContentID,
		Title:     fallback.Title,
		Icon:      fallback.Icon,
		Template:  fallback.Template,
		Category:  fallback.Category,
	}
	target := payload
	if object, ok := payload.(map[string]any); ok {
		if content, ok := object["content"].(map[string]any); ok {
			target = content
		} else if html, ok := object["content"].(string); ok && strings.TrimSpace(html) != "" {
			info.ContentHTML = html
		}
	}
	if object, ok := target.(map[string]any); ok {
		if value := anyString(object["content_id"]); value != "" {
			info.ContentID = value
		}
		if value := anyString(object["title"]); value != "" {
			info.Title = value
		}
		if value := anyString(object["icon"]); value != "" {
			info.Icon = value
		}
		if value := anyString(object["template"]); value != "" {
			info.Template = value
		}
		if value := firstNonEmpty(anyString(object["category"]), anyString(object["type_name"]), anyString(object["sub_type_name"])); value != "" {
			info.Category = value
		}
		if info.ContentHTML == "" {
			info.ContentHTML = contentFromSections(object["contents"])
		}
		if info.ContentHTML == "" {
			for _, key := range []string{"content", "content_html", "html", "text", "body"} {
				if value := anyString(object[key]); strings.TrimSpace(value) != "" {
					info.ContentHTML = value
					break
				}
			}
		}
	}
	if info.ContentHTML == "" {
		info.ContentHTML = findHTMLString(payload, 0)
	}
	if strings.TrimSpace(info.ContentHTML) == "" {
		return info, errEmptyContent
	}
	return info, nil
}

// contentFromSections flattens the OBC data.content.contents array into HTML:
// each entry contributes an <h2> heading from its name followed by its text
// when a name exists, otherwise just its text.
func contentFromSections(raw any) string {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return ""
	}
	var builder strings.Builder
	for _, item := range items {
		switch typed := item.(type) {
		case map[string]any:
			text := strings.TrimSpace(anyString(typed["text"]))
			if text == "" {
				continue
			}
			if name := strings.TrimSpace(anyString(typed["name"])); name != "" {
				builder.WriteString("<h2>")
				builder.WriteString(html.EscapeString(name))
				builder.WriteString("</h2>")
			}
			builder.WriteString(text)
		case string:
			if text := strings.TrimSpace(typed); text != "" {
				builder.WriteString(text)
			}
		}
	}
	return strings.TrimSpace(builder.String())
}

func anyString(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case json.Number:
		return typed.String()
	case float64:
		if typed == float64(int64(typed)) {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		return ""
	}
}

func findHTMLString(value any, depth int) string {
	if depth > 6 {
		return ""
	}
	switch typed := value.(type) {
	case map[string]any:
		for _, key := range []string{"content", "content_html", "html", "text"} {
			if text, ok := typed[key].(string); ok && strings.TrimSpace(text) != "" && (strings.Contains(text, "<") || len(text) > 16) {
				return text
			}
		}
		for _, child := range typed {
			if found := findHTMLString(child, depth+1); found != "" {
				return found
			}
		}
	case []any:
		for _, child := range typed {
			if found := findHTMLString(child, depth+1); found != "" {
				return found
			}
		}
	}
	return ""
}

func normalizeKeyword(keyword string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(keyword)), " "))
}
