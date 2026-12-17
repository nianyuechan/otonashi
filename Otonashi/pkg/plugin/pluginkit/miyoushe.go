package pluginkit

import (
	"context"
	"crypto/md5"
	cryptorand "crypto/rand"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// Shared Miyoushe transport policy. The limits mirror the rconsole safety
// budget: one API response and one image download are capped, one image is
// capped at 5 MiB, one video stream at 50 MiB, and every redirect is bounded
// and host-gated.
const (
	MiyousheAPIBaseDefault   = "https://bbs-api.miyoushe.com"
	MiyousheAPITimeout       = 8 * time.Second
	MiyousheAPIResponseLimit = 2 << 20
	MiyousheImageLimit       = 5 << 20
	MiyousheVideoLimit       = 50 << 20
	MiyousheRedirectLimit    = 5
	MiyousheRequestTimeout   = 8 * time.Second
	MiyousheMaxURLLength     = 16384
	MiyousheDSSalt           = "ZSHlXeQUBis52qD1kEgKt5lUYed4b7Bb"
	MiyousheUserAgent        = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	MiyousheReferer          = "https://www.miyoushe.com/"

	miyousheDSAppVersion = "2.87.0"
	miyousheDSClientType = "4"
)

var (
	// ErrMiyousheUpstream reports a missing or negative Miyoushe API response.
	ErrMiyousheUpstream = errors.New("pluginkit: Miyoushe upstream is unavailable")
	// ErrMiyousheImageTooBig reports an image download beyond MiyousheImageLimit.
	ErrMiyousheImageTooBig = errors.New("pluginkit: Miyoushe image exceeds 5 MiB")

	miyousheHTMLTagPattern = regexp.MustCompile(`(?s)<[^>]*>`)
	miyousheSpacePattern   = regexp.MustCompile(`[ \t\r\n\f\v]+`)
)

func isMiyousheDomain(host, domain string) bool {
	return host == domain || strings.HasSuffix(host, "."+domain)
}

// IsMiyousheOfficialHost accepts the first-party web/API domains using label
// boundaries, so evilmiyoushe.com and evilmihoyo.com never pass.
func IsMiyousheOfficialHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return isMiyousheDomain(host, "miyoushe.com") || isMiyousheDomain(host, "mihoyo.com")
}

// IsMiyousheImageHost is the media gate for covers, avatars and inline images.
func IsMiyousheImageHost(host string) bool {
	return IsMiyousheOfficialHost(host)
}

// IsMiyousheVideoHost additionally allows the Tencent VOD hosts observed in
// Miyoushe vod_list payloads. Domain-label matching keeps evilmyqcloud.com out.
func IsMiyousheVideoHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return IsMiyousheOfficialHost(host) ||
		isMiyousheDomain(host, "vod2.myqcloud.com") ||
		isMiyousheDomain(host, "vod.myqcloud.com")
}

// MiyousheRedirectAllowed reports whether a redirect target stays on the
// official/allowlisted hosts without credentials or non-standard ports.
func MiyousheRedirectAllowed(target *url.URL) bool {
	if target == nil || target.Host == "" || target.User != nil {
		return false
	}
	if target.Scheme != "http" && target.Scheme != "https" {
		return false
	}
	if port := target.Port(); port != "" && port != "80" && port != "443" {
		return false
	}
	host := target.Hostname()
	return IsMiyousheOfficialHost(host) || IsMiyousheVideoHost(host)
}

// MiyousheCheckRedirect is the redirect guard for every Miyoushe HTTP client.
func MiyousheCheckRedirect(request *http.Request, via []*http.Request) error {
	if len(via) > MiyousheRedirectLimit {
		return fmt.Errorf("pluginkit: Miyoushe redirect exceeds %d hops", MiyousheRedirectLimit)
	}
	if request == nil || request.URL == nil {
		return errors.New("pluginkit: Miyoushe redirect target is missing")
	}
	if !MiyousheRedirectAllowed(request.URL) {
		return errors.New("pluginkit: Miyoushe redirect target rejected")
	}
	if request.Header != nil {
		request.Header.Del("Authorization")
		request.Header.Del("Proxy-Authorization")
	}
	return nil
}

func parsePossibleMiyousheURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + strings.TrimPrefix(trimmed, "//")
	}
	return url.Parse(trimmed)
}

// NormalizeMiyousheMediaURL turns protocol-relative links into HTTPS and drops
// every host outside the media allowlist. Signed query tokens are preserved.
func NormalizeMiyousheMediaURL(raw string) string {
	return normalizeMiyousheMediaURLWith(raw, IsMiyousheImageHost)
}

// NormalizeMiyousheVideoURL is NormalizeMiyousheMediaURL with the video CDN
// allowlist.
func NormalizeMiyousheVideoURL(raw string) string {
	return normalizeMiyousheMediaURLWith(raw, IsMiyousheVideoHost)
}

func normalizeMiyousheMediaURLWith(raw string, allowed func(string) bool) string {
	raw = strings.ReplaceAll(raw, `\/`, "/")
	raw = html.UnescapeString(strings.TrimSpace(raw))
	if raw == "" || len(raw) > MiyousheMaxURLLength || strings.ContainsAny(raw, " \t\r\n") {
		return ""
	}
	parsed, err := parsePossibleMiyousheURL(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return ""
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ""
	}
	if !allowed(parsed.Hostname()) {
		return ""
	}
	parsed.Scheme = "https"
	parsed.Fragment = ""
	return parsed.String()
}

// MiyoushePublicIP reports whether ip is a globally routable unicast address so
// an allowlisted hostname cannot resolve to loopback or private space.
func MiyoushePublicIP(ip net.IP) bool {
	if ip == nil || ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return false
	}
	return ip.IsGlobalUnicast()
}

// NewMiyousheHTTPClient builds the production Miyoushe pool: public-IP dialer,
// bounded redirects, cookie jar and the shared pool sizes. It rejects any DNS
// answer that maps an allowlisted hostname onto a non-public address.
func NewMiyousheHTTPClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return errors.New("pluginkit: Miyoushe dial address is malformed")
			}
			ip := net.ParseIP(host)
			if ip == nil {
				return errors.New("pluginkit: Miyoushe dial address is not an IP")
			}
			if !MiyoushePublicIP(ip) {
				return errors.New("pluginkit: Miyoushe dial target is not public")
			}
			return nil
		},
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           dialer.DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          64,
			MaxIdleConnsPerHost:   16,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		},
		Jar:           jar,
		CheckRedirect: MiyousheCheckRedirect,
	}
}

// MiyousheDS builds the standard Miyoushe dynamic signature. The upstream
// JavaScript helper declared its loop variable without initialising it, so the
// random suffix was always empty; this implementation always emits six
// alphanumeric characters.
func MiyousheDS(now time.Time) (string, error) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	if now.IsZero() {
		now = time.Now()
	}
	random := make([]byte, 6)
	if _, err := io.ReadFull(cryptorand.Reader, random); err != nil {
		return "", errors.New("pluginkit: Miyoushe DS randomness is unavailable")
	}
	var builder strings.Builder
	builder.Grow(len(random))
	for _, value := range random {
		builder.WriteByte(alphabet[int(value)%len(alphabet)])
	}
	r := builder.String()
	t := now.Unix()
	sum := md5.Sum([]byte(fmt.Sprintf("salt=%s&t=%d&r=%s", MiyousheDSSalt, t, r)))
	c := fmt.Sprintf("%x", sum)
	return fmt.Sprintf("%d,%s,%s", t, r, c), nil
}

// SetMiyousheHeaders applies the browser headers shared by Miyoushe API, image
// and video requests. When api is true it also attaches the x-rpc identity
// headers and a fresh DS signature; now defaults to time.Now.
func SetMiyousheHeaders(request *http.Request, accept string, api bool, now time.Time) error {
	if request == nil {
		return errors.New("pluginkit: nil Miyoushe request")
	}
	if accept != "" {
		request.Header.Set("Accept", accept)
	}
	request.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	request.Header.Set("User-Agent", MiyousheUserAgent)
	request.Header.Set("Referer", MiyousheReferer)
	if !api {
		return nil
	}
	request.Header.Set("x-rpc-app_version", miyousheDSAppVersion)
	request.Header.Set("x-rpc-client_type", miyousheDSClientType)
	ds, err := MiyousheDS(now)
	if err != nil {
		return err
	}
	request.Header.Set("DS", ds)
	return nil
}

// CleanMiyousheText strips HTML tags/entities, control characters and repeated
// whitespace. It never truncates; callers choose their own budget.
func CleanMiyousheText(value string) string {
	value = strings.ReplaceAll(value, `\/`, "/")
	value = html.UnescapeString(value)
	value = miyousheHTMLTagPattern.ReplaceAllString(value, " ")
	value = strings.Map(func(r rune) rune {
		if r == '\u200b' || r == '\ufeff' || (unicode.IsControl(r) && r != '\n' && r != '\t') {
			return -1
		}
		if unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, value)
	value = miyousheSpacePattern.ReplaceAllString(value, " ")
	return strings.TrimSpace(value)
}

// DownloadMiyousheImage downloads one allowlisted Miyoushe image with the
// shared headers, an 8s timeout and the 5 MiB hard cap. nil client uses the
// process-wide pooled HTTPClient.
func DownloadMiyousheImage(ctx context.Context, client *http.Client, rawURL string) ([]byte, error) {
	if NormalizeMiyousheMediaURL(rawURL) == "" {
		return nil, errors.New("pluginkit: Miyoushe image host is not allowlisted")
	}
	if client == nil {
		client = HTTPClient()
	}
	requestCtx, cancel := context.WithTimeout(ctx, MiyousheRequestTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New("pluginkit: build Miyoushe image request")
	}
	if err := SetMiyousheHeaders(request, "image/jpeg,image/png,image/webp,image/gif;q=0.9", false, time.Time{}); err != nil {
		return nil, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, errors.New("pluginkit: Miyoushe image request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("pluginkit: Miyoushe image status %d", response.StatusCode)
	}
	if response.ContentLength > MiyousheImageLimit {
		return nil, ErrMiyousheImageTooBig
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, MiyousheImageLimit+1))
	if err != nil {
		return nil, errors.New("pluginkit: Miyoushe image read failed")
	}
	if len(data) > MiyousheImageLimit {
		return nil, ErrMiyousheImageTooBig
	}
	return data, nil
}

// MiyousheGalleryOptions customises the merged-forward node labels. Empty
// fields fall back to the neutral Otonashi Miyoushe labels.
type MiyousheGalleryOptions struct {
	HeaderName  string
	NodeName    string
	TitlePrefix string
}

// BuildMiyousheGalleryNodes assembles an intro node plus one image node per
// JPEG frame for a merged-forward Miyoushe gallery.
func BuildMiyousheGalleryNodes(title string, frames [][]byte, selfID int64, now time.Time, opts MiyousheGalleryOptions) []sdk.ForwardNode {
	if len(frames) == 0 {
		return nil
	}
	if selfID <= 0 {
		selfID = 1
	}
	headerName := strings.TrimSpace(opts.HeaderName)
	if headerName == "" {
		headerName = "OTONASHI"
	}
	nodeName := strings.TrimSpace(opts.NodeName)
	if nodeName == "" {
		nodeName = "MIYOUSHE"
	}
	prefix := strings.TrimSpace(opts.TitlePrefix)
	if prefix == "" {
		prefix = "【米游社图集】"
	}
	displayTitle := CleanMiyousheText(title)
	if displayTitle == "" {
		displayTitle = "米游社图集"
	}
	nodes := make([]sdk.ForwardNode, 0, len(frames)+1)
	nodes = append(nodes, sdk.ForwardNode{
		Name: headerName, UserID: selfID, Time: now.Unix(),
		Content: []sdk.Segment{sdk.Text(fmt.Sprintf("%s%s\n共 %d 张", prefix, displayTitle, len(frames)))},
	})
	for _, frame := range frames {
		nodes = append(nodes, sdk.ForwardNode{
			Name: nodeName, UserID: selfID, Time: now.Unix(),
			Content: []sdk.Segment{sdk.ImageJPEG(frame)},
		})
	}
	return nodes
}
