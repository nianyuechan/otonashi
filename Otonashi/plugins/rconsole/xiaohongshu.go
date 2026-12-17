package rconsole

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	_ "golang.org/x/image/webp"
)

// Xiaohongshu (XHS) limits mirror the ticket's hard safety budget. Page HTML
// and the embedded __INITIAL_STATE__ JSON share one 2 MiB read cap, one image
// is capped at 5 MiB before pluginkit decodes it, and one video download is
// capped at 50 MiB.
const (
	xhsPageLimit        = 2 << 10 << 10
	xhsImageLimit       = 5 << 10 << 10
	xhsVideoLimit       = 50 << 10 << 10
	xhsRequestTimeout   = 8 * time.Second
	xhsCoverTimeout     = 2500 * time.Millisecond
	xhsImageTimeout     = 8 * time.Second
	xhsVideoTimeout     = 5 * time.Minute
	xhsMetadataCacheTTL = 10 * time.Minute
	xhsSummaryLimit     = 160
	xhsCoverMaxWidth    = 640
	xhsGalleryMaxWidth  = 1280
	xhsGalleryMaxImages = 9
	xhsGalleryWorkers   = 3
	xhsRedirectLimit    = 5
	xhsMaxURLLength     = 16384

	xhsUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	xhsReferer   = "https://www.xiaohongshu.com/"
)

var (
	// The leading byte class is a host boundary. It excludes ASCII letters,
	// digits, '.', '-', '_', '/' and '@', so evilxiaohongshu.com,
	// evil-xiaohongshu.com and user@xiaohongshu.com never match, while a space
	// or Chinese punctuation before the URL still does.
	xhsTextURLPattern = regexp.MustCompile(`(?i)(?:^|[^0-9A-Za-z._/@-])((?:https?://)?(?:(?:www|m)\.)?(?:xhslink\.com|xiaohongshu\.com)/[A-Za-z0-9._~:/?#\[\]@!$&'()*+,;=%-]*)`)

	// XHS note identifiers are Mongo-style hexadecimal ObjectIds. The bound
	// keeps a malformed path from becoming a network target even though the
	// host gate already rejects non-official domains.
	xhsNotePathPattern = regexp.MustCompile(`(?i)/(?:explore|discovery/item)/([0-9A-Za-z]{8,32})`)

	xhsShortPathPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+(?:/[A-Za-z0-9_-]+){0,2}$`)

	// XHS renders topics as #话题[话题]#. The whole token is atomic during
	// truncation so a budget stop can never split the [话题] marker.
	xhsTopicTokenPattern = regexp.MustCompile(`#[^#\s\[\]]{1,40}\[话题\]#`)

	xhsSpacePattern = regexp.MustCompile(`[ \t\r\n\f\v]+`)

	xhsInitialStatePattern = regexp.MustCompile(`window\.__INITIAL_STATE__\s*=`)
)

var errXhsBlocked = errors.New("rconsole: Xiaohongshu note requires login verification")

type xhsStats struct {
	Likes     int64 `json:"likes"`
	Favorites int64 `json:"favorites"`
	Comments  int64 `json:"comments"`
	Shares    int64 `json:"shares"`
}

// xhsMeta is the cacheable, render-ready shape of one Xiaohongshu note. Desc
// is already cleaned and token-safely truncated; Images and VideoURL are
// normalized official-CDN links only.
type xhsMeta struct {
	NoteID        string   `json:"note_id"`
	NoteType      string   `json:"note_type"`
	Title         string   `json:"title"`
	Desc          string   `json:"desc"`
	Author        string   `json:"author"`
	PublishTime   string   `json:"publish_time"`
	Cover         string   `json:"cover,omitempty"`
	Images        []string `json:"images,omitempty"`
	VideoURL      string   `json:"video_url,omitempty"`
	VideoDuration int64    `json:"video_duration,omitempty"`
	Stats         xhsStats `json:"stats"`
	URL           string   `json:"url"`
}

// xhsRef is one Xiaohongshu target. ID is empty only while an xhslink short
// link is still waiting for its redirect to be validated.
type xhsRef struct {
	ID         string
	URL        string
	XSecToken  string
	XSecSource string
}

func (r xhsRef) isShort() bool { return r.ID == "" && r.URL != "" }

func (r xhsRef) key() string {
	if r.ID != "" {
		return "xhs:" + r.ID
	}
	return "short:" + r.URL
}

func canonicalXhsURL(id, token, source string) string {
	if id == "" {
		return ""
	}
	values := url.Values{}
	if token != "" {
		values.Set("xsec_token", token)
	}
	if source != "" {
		values.Set("xsec_source", source)
	}
	raw := "https://www.xiaohongshu.com/explore/" + id
	if encoded := values.Encode(); encoded != "" {
		raw += "?" + encoded
	}
	return raw
}

func trimXhsURL(raw string) string {
	raw = strings.ReplaceAll(raw, `\/`, "/")
	raw = html.UnescapeString(strings.TrimSpace(raw))
	raw = strings.TrimRight(raw, `.,;:!?)]}"'，。！？；：、）】》`)
	return strings.TrimSpace(raw)
}

func normalizeXhsCardURL(raw string) string {
	raw = decodeCardScalar(raw)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "http%3a") || strings.HasPrefix(lower, "https%3a") || strings.HasPrefix(lower, "%2f%2f") {
		for attempt := 0; attempt < 2; attempt++ {
			decoded, err := url.QueryUnescape(raw)
			if err != nil || decoded == raw {
				break
			}
			raw = decoded
		}
	}
	return trimXhsURL(raw)
}

// parseXhsRef accepts only official page and short-link hosts. Userinfo,
// explicit ports, non-HTTP schemes and forged lookalikes are rejected before
// any network request is built.
func parseXhsRef(raw string) (xhsRef, bool) {
	raw = normalizeXhsCardURL(raw)
	parsed, err := parsePossibleURL(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return xhsRef{}, false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return xhsRef{}, false
	}
	if len(raw) > xhsMaxURLLength {
		return xhsRef{}, false
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if host == "xhslink.com" {
		code := strings.Trim(parsed.Path, "/")
		if !xhsShortPathPattern.MatchString(code) {
			return xhsRef{}, false
		}
		return xhsRef{URL: "https://xhslink.com/" + code}, true
	}
	if !isXhsPageHost(host) {
		return xhsRef{}, false
	}
	id := ""
	if match := xhsNotePathPattern.FindStringSubmatch(parsed.Path); len(match) == 2 {
		id = match[1]
	}
	if id == "" {
		for _, key := range []string{"noteId", "note_id"} {
			if value := strings.TrimSpace(parsed.Query().Get(key)); value != "" {
				id = value
				break
			}
		}
	}
	if !isXhsNoteID(id) {
		return xhsRef{}, false
	}
	token := strings.TrimSpace(parsed.Query().Get("xsec_token"))
	source := strings.TrimSpace(parsed.Query().Get("xsec_source"))
	return xhsRef{ID: id, URL: canonicalXhsURL(id, token, source), XSecToken: token, XSecSource: source}, true
}

func isXhsNoteID(value string) bool {
	if len(value) < 8 || len(value) > 32 {
		return false
	}
	for _, character := range value {
		switch {
		case character >= '0' && character <= '9':
		case character >= 'a' && character <= 'z':
		case character >= 'A' && character <= 'Z':
		default:
			return false
		}
	}
	return true
}

type xhsMatchSpan struct {
	start int
	end   int
	ref   xhsRef
}

func parseXhsRefs(text string) []xhsRef {
	if text == "" {
		return nil
	}
	matches := make([]xhsMatchSpan, 0, 4)
	for _, index := range xhsTextURLPattern.FindAllStringSubmatchIndex(text, -1) {
		if len(index) < 4 || index[2] < 0 || index[3] <= index[2] {
			continue
		}
		ref, ok := parseXhsRef(text[index[2]:index[3]])
		if !ok {
			continue
		}
		matches = append(matches, xhsMatchSpan{start: index[2], end: index[3], ref: ref})
	}
	if len(matches) == 0 {
		return nil
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].start < matches[j].start })
	result := make([]xhsRef, 0, len(matches))
	seen := make(map[string]struct{}, len(matches))
	lastEnd := -1
	for _, match := range matches {
		if match.start < lastEnd {
			continue
		}
		if _, duplicate := seen[match.ref.key()]; duplicate {
			continue
		}
		seen[match.ref.key()] = struct{}{}
		result = append(result, match.ref)
		lastEnd = match.end
	}
	return result
}

func parseXhsRefsFromSegments(segments []sdk.Segment) []xhsRef {
	var result []xhsRef
	seen := make(map[string]struct{})
	appendRefs := func(refs []xhsRef) {
		for _, ref := range refs {
			if _, duplicate := seen[ref.key()]; duplicate {
				continue
			}
			seen[ref.key()] = struct{}{}
			result = append(result, ref)
		}
	}
	for _, segment := range segments {
		switch strings.ToLower(strings.TrimSpace(segment.Type)) {
		case "text":
			text, _ := segment.Data["text"].(string)
			appendRefs(parseXhsRefs(text))
			appendRefs(parseXhsCQJSONRefs(text))
		case "json":
			appendRefs(parseXhsCardRefs(segment.Data))
		}
	}
	return result
}

// parseXhsCQJSONRefs handles adapters that hand over a raw [CQ:json,data=...]
// string instead of a decoded json segment. CQ escapes bracket/comma entities,
// so the payload is restored before handing it to the public bounded extractor;
// malformed payloads are silently ignored.
func parseXhsCQJSONRefs(text string) []xhsRef {
	const prefix = "[CQ:json,data="
	var result []xhsRef
	rest := text
	for {
		start := strings.Index(rest, prefix)
		if start < 0 {
			break
		}
		rest = rest[start+len(prefix):]
		end := strings.Index(rest, "]")
		if end < 0 {
			break
		}
		payload := rest[:end]
		rest = rest[end+1:]
		payload = strings.NewReplacer("&#44;", ",", "&#91;", "[", "&#93;", "]", "&#39;", "'").Replace(payload)
		payload = html.UnescapeString(payload)
		candidates := []string{payload}
		if decoded, err := url.QueryUnescape(payload); err == nil && decoded != payload {
			candidates = append(candidates, decoded)
		}
		for _, candidate := range candidates {
			refs := parseXhsCardRefs(map[string]any{"data": candidate})
			if len(refs) > 0 {
				result = append(result, refs...)
				break
			}
		}
	}
	return result
}

// parseXhsCardRefs applies the official-host gate to URLs produced by the
// public qqdocurl > jumpUrl > url extractor.
func parseXhsCardRefs(data map[string]any) []xhsRef {
	return xhsRefsFromCardCandidates(pluginkit.ExtractCardURLsFromData(data))
}

func xhsRefsFromCardCandidates(candidates []pluginkit.CardURLCandidate) []xhsRef {
	var result []xhsRef
	seen := make(map[string]struct{})
	for _, candidate := range candidates {
		if !isAllowedXhsEntryURL(candidate.URL) {
			continue
		}
		ref, ok := parseXhsRef(candidate.URL)
		if !ok {
			continue
		}
		if _, duplicate := seen[ref.key()]; duplicate {
			continue
		}
		seen[ref.key()] = struct{}{}
		result = append(result, ref)
	}
	return result
}

func isXhsPageHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	switch host {
	case "xiaohongshu.com", "www.xiaohongshu.com", "m.xiaohongshu.com":
		return true
	default:
		return strings.HasSuffix(host, ".xiaohongshu.com")
	}
}

// isAllowedXhsHost is the single SSRF gate for entry links, every redirect
// hop and direct media. It accepts exactly the hosts named by the ticket and
// rejects credentials, explicit ports, lookalike suffixes and non-HTTP
// schemes before a request exists.
func isAllowedXhsHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "xhslink.com" {
		return true
	}
	if isXhsPageHost(host) {
		return true
	}
	return strings.HasSuffix(host, ".xhscdn.com")
}

func isAllowedXhsURL(raw string) bool {
	if len(raw) == 0 || len(raw) > xhsMaxURLLength || strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	return isAllowedXhsHost(parsed.Hostname())
}

// isAllowedXhsEntryURL is the narrower gate for user-supplied links: only the
// short-link host and official page hosts may be resolved or fetched.
func isAllowedXhsEntryURL(raw string) bool {
	parsed, err := parsePossibleURL(trimXhsURL(raw))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	return host == "xhslink.com" || isXhsPageHost(host)
}

func isAllowedXhsPageURL(raw string) bool {
	parsed, err := parsePossibleURL(trimXhsURL(raw))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	return isXhsPageHost(parsed.Hostname())
}

// normalizeXhsMediaURL turns protocol-relative links into https and rejects
// every non-official CDN. The signed query string is preserved because XHS
// image and video URLs carry short-lived tokens in the query.
func normalizeXhsMediaURL(raw string) string {
	raw = strings.ReplaceAll(raw, `\/`, "/")
	raw = html.UnescapeString(strings.TrimSpace(raw))
	if raw == "" {
		return ""
	}
	parsed, err := parsePossibleURL(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return ""
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if !isAllowedXhsHost(host) {
		return ""
	}
	parsed.Scheme = "https"
	parsed.Fragment = ""
	return parsed.String()
}

func dedupeXhsURLs(urls []string) []string {
	if len(urls) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(urls))
	result := make([]string, 0, len(urls))
	for _, raw := range urls {
		if raw == "" {
			continue
		}
		if _, duplicate := seen[raw]; duplicate {
			continue
		}
		seen[raw] = struct{}{}
		result = append(result, raw)
	}
	return result
}

// XHSImageFetcher is an optional test seam. Production uses the validated
// 5 MiB-capped downloader; tests may serve tiny local images without
// weakening the host allowlist for real traffic.
type XHSImageFetcher func(context.Context, string) ([]byte, error)

// XHSVideoOpener is the transport seam for video downloads. Production
// validates the host and streams the response body; tests may return an
// in-memory body so the size cap, temp file and cleanup path stay real.
type XHSVideoOpener func(context.Context, string) (io.ReadCloser, int64, error)

type xhsClient struct {
	http         *http.Client
	pageBase     *url.URL
	now          func() time.Time
	testMode     bool
	imageFetcher XHSImageFetcher
	videoOpener  XHSVideoOpener

	storeOnce     sync.Once
	metadataCache *pluginkit.Loader
}

// xhsSharedHTTPClient is the package-level HTTP/2 pool shared by every
// production Xiaohongshu client (short-link resolution, explore pages, covers,
// gallery images and videos).
var xhsSharedHTTPClient = newXhsHTTPClient()

func newXhsHTTPClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   10 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          64,
			MaxIdleConnsPerHost:   16,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		},
		Jar:           jar,
		CheckRedirect: xhsCheckRedirect,
	}
}

func newXhsClient(client *http.Client, base string, now func() time.Time) (*xhsClient, error) {
	if now == nil {
		now = time.Now
	}
	if strings.TrimSpace(base) == "" {
		base = "https://www.xiaohongshu.com"
	}
	parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(base), "/"))
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return nil, errors.New("rconsole: invalid Xiaohongshu page base")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, errors.New("rconsole: invalid Xiaohongshu page base")
	}

	testMode := client != nil
	if testMode {
		client = xhsHTTPClient(client)
	} else {
		client = xhsSharedHTTPClient
		if parsed.Port() != "" {
			return nil, errors.New("rconsole: Xiaohongshu page base must not use an explicit port")
		}
		if !isXhsPageHost(parsed.Hostname()) {
			return nil, errors.New("rconsole: Xiaohongshu page base host is not allowlisted")
		}
	}
	return &xhsClient{http: client, pageBase: parsed, now: now, testMode: testMode}, nil
}

// xhsHTTPClient installs the redirect gate on a shallow clone, preserving any
// transport and cookie jar already configured by the process while never
// mutating the shared client.
func xhsHTTPClient(base *http.Client) *http.Client {
	if base == nil {
		return xhsSharedHTTPClient
	}
	clone := *base
	if clone.Jar == nil {
		clone.Jar, _ = cookiejar.New(nil)
	}
	previous := clone.CheckRedirect
	clone.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if previous != nil {
			if err := previous(request, via); err != nil {
				return err
			}
		}
		return xhsCheckRedirect(request, via)
	}
	return &clone
}

// xhsCheckRedirect validates every hop of an xhslink resolution. At most five
// redirects are followed; the sixth hop (via length six) is rejected. A forged
// target such as evilxiaohongshu.com or an unrelated domain stops here before
// the request is sent.
func xhsCheckRedirect(request *http.Request, via []*http.Request) error {
	if len(via) > xhsRedirectLimit {
		return fmt.Errorf("rconsole: Xiaohongshu redirect exceeds %d hops", xhsRedirectLimit)
	}
	if request == nil || request.URL == nil {
		return errors.New("rconsole: Xiaohongshu redirect target is missing")
	}
	if !xhsRedirectAllowed(request.URL) {
		return errors.New("rconsole: Xiaohongshu redirect target is not allowed")
	}
	if request.Header != nil {
		request.Header.Del("Authorization")
		request.Header.Del("Proxy-Authorization")
	}
	return nil
}

func xhsRedirectAllowed(target *url.URL) bool {
	if target == nil || target.Host == "" || target.User != nil {
		return false
	}
	if target.Scheme != "http" && target.Scheme != "https" {
		return false
	}
	if port := target.Port(); port != "" && port != "80" && port != "443" {
		return false
	}
	return isAllowedXhsHost(target.Hostname())
}

func (x *xhsClient) bindStore(store sdk.KVStore) {
	x.storeOnce.Do(func() {
		x.metadataCache = pluginkit.NewLoader(store, xhsMetadataCacheTTL)
	})
}

func (x *xhsClient) metadata(ctx context.Context, accountID int64, ref xhsRef) (xhsMeta, bool, error) {
	if ref.ID == "" {
		return xhsMeta{}, false, errors.New("rconsole: Xiaohongshu note id is required")
	}
	if x.metadataCache == nil {
		return xhsMeta{}, false, errors.New("rconsole: Xiaohongshu cache is not bound to storage")
	}
	key := fmt.Sprintf("rconsole:xhs:meta:v2:%d:%s", accountID, ref.ID)
	fetched := atomic.Bool{}
	raw, err := x.metadataCache.LoadWithCachePolicy(ctx, key, func(loadCtx context.Context) ([]byte, error) {
		meta, fetchErr := x.fetchNote(loadCtx, ref)
		if fetchErr != nil {
			return nil, fetchErr
		}
		fetched.Store(true)
		return json.Marshal(meta)
	}, func(payload []byte) bool {
		var meta xhsMeta
		return json.Unmarshal(payload, &meta) == nil && meta.NoteID == ref.ID && meta.Title != ""
	})
	if err != nil {
		return xhsMeta{}, false, err
	}
	var meta xhsMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return xhsMeta{}, false, errors.New("rconsole: cached Xiaohongshu metadata is malformed")
	}
	if meta.NoteID != ref.ID || meta.URL == "" {
		meta.NoteID = ref.ID
		meta.URL = canonicalXhsURL(ref.ID, ref.XSecToken, ref.XSecSource)
	}
	return meta, !fetched.Load(), nil
}

func (x *xhsClient) pageURL(ref xhsRef) string {
	pageURL := *x.pageBase
	pageURL.Path = strings.TrimRight(x.pageBase.Path, "/") + "/explore/" + ref.ID
	values := url.Values{}
	token := strings.TrimSpace(ref.XSecToken)
	source := strings.TrimSpace(ref.XSecSource)
	if token != "" {
		values.Set("xsec_token", token)
		values.Set("xsec_source", firstNonEmptyXhs(source, "pc_share"))
	}
	pageURL.RawQuery = values.Encode()
	pageURL.Fragment = ""
	return pageURL.String()
}

func (x *xhsClient) pageHostAllowed(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if x.pageBase != nil && strings.EqualFold(host, strings.TrimSuffix(x.pageBase.Hostname(), ".")) {
		return true
	}
	return isXhsPageHost(host)
}

func (x *xhsClient) fetchNote(ctx context.Context, ref xhsRef) (xhsMeta, error) {
	requestURL := x.pageURL(ref)
	if !x.pageHostAllowed(requestURL) {
		return xhsMeta{}, errors.New("rconsole: Xiaohongshu page host is not allowed")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return xhsMeta{}, errors.New("rconsole: build Xiaohongshu request")
	}
	request.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	request.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	request.Header.Set("User-Agent", xhsUserAgent)
	request.Header.Set("Referer", xhsReferer)
	response, err := x.http.Do(request)
	if err != nil {
		return xhsMeta{}, errors.New("rconsole: Xiaohongshu request failed")
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden, 461, 471:
		return xhsMeta{}, errXhsBlocked
	default:
		return xhsMeta{}, fmt.Errorf("rconsole: Xiaohongshu http status %d", response.StatusCode)
	}
	if response.ContentLength > xhsPageLimit {
		return xhsMeta{}, errors.New("rconsole: Xiaohongshu page exceeds limit")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, xhsPageLimit+1))
	if err != nil {
		return xhsMeta{}, errors.New("rconsole: Xiaohongshu read failed")
	}
	if len(body) > xhsPageLimit {
		return xhsMeta{}, errors.New("rconsole: Xiaohongshu page exceeds limit")
	}
	state, ok := decodeXhsInitialState(string(body))
	if !ok {
		// A captcha page, login wall or consent interstitial has no initial
		// state. It is a verification block, not a parse bug, and must never
		// be cached as a successful note.
		return xhsMeta{}, errXhsBlocked
	}
	note, ok := xhsNoteFromState(state, ref.ID)
	if !ok {
		return xhsMeta{}, errXhsBlocked
	}
	return buildXhsMeta(ref, note), nil
}

// decodeXhsInitialState extracts the JSON assigned to window.
// __INITIAL_STATE__. XHS emits JavaScript with bare `undefined` values, so the
// payload is normalized to `null` before the strict JSON decoder runs.
func decodeXhsInitialState(body string) (any, bool) {
	location := xhsInitialStatePattern.FindStringIndex(body)
	if location == nil {
		return nil, false
	}
	rest := body[location[1]:]
	end := strings.Index(rest, "</script>")
	if end < 0 {
		return nil, false
	}
	raw := strings.TrimSpace(rest[:end])
	if raw == "" {
		return nil, false
	}
	raw = strings.ReplaceAll(raw, "undefined", "null")
	var state any
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&state); err != nil {
		return nil, false
	}
	return state, true
}

func xhsNoteFromState(state any, noteID string) (map[string]any, bool) {
	noteRoot := xhsMapAt(state, "note")
	detailMap := xhsMapAt(noteRoot, "noteDetailMap")
	if detailMap == nil {
		return nil, false
	}
	if entry := xhsMapAt(detailMap, noteID); entry != nil {
		if note := xhsMapAt(entry, "note"); note != nil {
			return note, true
		}
	}
	// Some responses key the detail map by a retry id or omit the key entirely
	// for a single-note page. Only a unique entry is accepted; a multi-entry
	// map must match the requested id.
	keys := make([]string, 0, len(detailMap))
	for key := range detailMap {
		keys = append(keys, key)
	}
	if len(keys) != 1 {
		return nil, false
	}
	entry := xhsMapAt(detailMap, keys[0])
	note := xhsMapAt(entry, "note")
	if note == nil {
		return nil, false
	}
	return note, true
}

func buildXhsMeta(ref xhsRef, note map[string]any) xhsMeta {
	desc := cleanXhsText(xhsStringAt(note, "desc"))
	title := cleanXhsText(xhsStringAt(note, "title"))
	if title == "" {
		title = xhsTitleFromDesc(desc)
	}
	if title == "" {
		title = "小红书笔记"
	}
	desc = truncateXhsText(desc, xhsSummaryLimit)
	author := cleanXhsText(xhsStringAt(xhsMapAt(note, "user"), "nickname", "nickName", "nick_name", "name"))
	if author == "" {
		author = "小红书用户"
	}
	published := ""
	if milliseconds := xhsTimestamp(note); milliseconds > 0 {
		if milliseconds > 1_000_000_000_000 {
			milliseconds /= 1000
		}
		published = time.Unix(milliseconds, 0).In(time.Local).Format("2006.01.02")
	}
	images := xhsNoteImages(note)
	cover := ""
	if len(images) > 0 {
		cover = images[0]
	}
	if cover == "" {
		cover = normalizeXhsMediaURL(xhsStringAt(xhsMapAt(note, "cover"), "urlDefault", "urlPre", "url"))
	}
	videoURL := xhsNoteVideoURL(note)
	noteType := "normal"
	if strings.EqualFold(strings.TrimSpace(xhsStringAt(note, "type")), "video") || videoURL != "" {
		noteType = "video"
	}
	duration := xhsNoteDuration(note)
	stats := xhsNoteStats(note)
	return xhsMeta{
		NoteID: ref.ID, NoteType: noteType, Title: title, Desc: desc, Author: author,
		PublishTime: published, Cover: cover, Images: images,
		VideoURL: videoURL, VideoDuration: duration, Stats: stats,
		URL: canonicalXhsURL(ref.ID, ref.XSecToken, ref.XSecSource),
	}
}

func xhsNoteImages(note map[string]any) []string {
	images := make([]string, 0, 12)
	for _, entry := range xhsArrayAt(note, "imageList") {
		item := xhsMapAt(entry)
		if item == nil {
			continue
		}
		candidates := make([]string, 0, 6)
		for _, key := range []string{"urlDefault", "urlPre", "url", "urlDefaultWebp"} {
			if value := xhsStringAt(item, key); value != "" {
				candidates = append(candidates, value)
			}
		}
		for _, info := range xhsArrayAt(item, "infoList") {
			infoMap := xhsMapAt(info)
			if infoMap == nil {
				continue
			}
			value := xhsStringAt(infoMap, "url")
			if value == "" {
				continue
			}
			scene := strings.ToUpper(strings.TrimSpace(xhsStringAt(infoMap, "imageScene")))
			if scene == "WB_DFT" || scene == "CRD_WB_PS_PERSISTANT" {
				candidates = append([]string{value}, candidates...)
				continue
			}
			candidates = append(candidates, value)
		}
		for _, raw := range candidates {
			if normalized := normalizeXhsMediaURL(raw); normalized != "" {
				images = append(images, normalized)
				break
			}
		}
	}
	return dedupeXhsURLs(images)
}

func xhsNoteVideoURL(note map[string]any) string {
	video := xhsMapAt(note, "video")
	if video == nil {
		return ""
	}
	media := xhsMapAt(video, "media")
	stream := xhsMapAt(media, "stream")
	for _, codec := range []string{"h264", "h265", "h266", "av1"} {
		for _, entry := range xhsArrayAt(stream, codec) {
			item := xhsMapAt(entry)
			if item == nil {
				continue
			}
			for _, key := range []string{"masterUrl", "url"} {
				if normalized := normalizeXhsMediaURL(xhsStringAt(item, key)); normalized != "" {
					return normalized
				}
			}
			for _, backup := range xhsArrayAt(item, "backupUrls") {
				if value, ok := backup.(string); ok {
					if normalized := normalizeXhsMediaURL(value); normalized != "" {
						return normalized
					}
				}
			}
		}
	}
	if normalized := normalizeXhsMediaURL(xhsStringAt(video, "url")); normalized != "" {
		return normalized
	}
	consumer := xhsMapAt(video, "consumer")
	if key := strings.TrimSpace(xhsStringAt(consumer, "originVideoKey")); key != "" {
		if normalized := normalizeXhsMediaURL("https://sns-video-bd.xhscdn.com/" + strings.TrimLeft(key, "/")); normalized != "" {
			return normalized
		}
	}
	return ""
}

func xhsNoteDuration(note map[string]any) int64 {
	video := xhsMapAt(note, "video")
	if video == nil {
		return 0
	}
	if duration := xhsIntAt(xhsMapAt(video, "capa"), "duration"); duration > 0 {
		return duration
	}
	if duration := xhsIntAt(xhsMapAt(xhsMapAt(video, "media"), "video"), "duration"); duration > 0 {
		if duration > 10_000 {
			return duration / 1000
		}
		return duration
	}
	return 0
}

func xhsNoteStats(note map[string]any) xhsStats {
	interact := xhsMapAt(note, "interactInfo")
	if interact == nil {
		interact = note
	}
	return xhsStats{
		Likes:     xhsCountValue(interact["likedCount"]),
		Favorites: xhsCountValue(interact["collectedCount"]),
		Comments:  xhsCountValue(interact["commentCount"]),
		Shares:    xhsCountValue(interact["sharedCount"]),
	}
}

func xhsTimestamp(note map[string]any) int64 {
	for _, key := range []string{"time", "createTime", "publishTime"} {
		switch typed := note[key].(type) {
		case json.Number:
			if value, err := typed.Int64(); err == nil && value > 0 {
				return value
			}
			if value, err := typed.Float64(); err == nil && value > 0 {
				return int64(value)
			}
		case float64:
			if typed > 0 {
				return int64(typed)
			}
		case string:
			if value, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64); err == nil && value > 0 {
				return value
			}
		}
	}
	return 0
}

func xhsCountValue(value any) int64 {
	switch typed := value.(type) {
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return max(parsed, 0)
		}
		if parsed, err := typed.Float64(); err == nil {
			return int64(max(parsed, 0))
		}
	case float64:
		return int64(max(typed, 0))
	case int64:
		return max(typed, 0)
	case int:
		return int64(max(typed, 0))
	case string:
		return parseXhsCountString(typed)
	default:
		return 0
	}
	return 0
}

// parseXhsCountString understands the compact counters XHS returns in
// interactInfo: plain digits, "1.2万", "3千", "4.5w" and "6k".
func parseXhsCountString(raw string) int64 {
	value := strings.TrimSpace(strings.ReplaceAll(raw, ",", ""))
	value = strings.TrimRight(value, "+")
	if value == "" {
		return 0
	}
	multiplier := 1.0
	for _, suffix := range []struct {
		marker string
		scale  float64
	}{
		{"亿", 100_000_000}, {"万", 10_000}, {"千", 1_000},
		{"w", 10_000}, {"W", 10_000}, {"k", 1_000}, {"K", 1_000},
	} {
		if index := strings.Index(value, suffix.marker); index >= 0 {
			if index != len(value)-len(suffix.marker) {
				return 0
			}
			multiplier = suffix.scale
			value = value[:index]
			break
		}
	}
	parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil {
		return 0
	}
	if parsed < 0 {
		return 0
	}
	return int64(math.Round(parsed * multiplier))
}

func cleanXhsText(raw string) string {
	raw = strings.ReplaceAll(raw, `\/`, "/")
	raw = html.UnescapeString(raw)
	raw = strings.ReplaceAll(raw, "\u00a0", " ")
	raw = strings.ReplaceAll(raw, "\u200b", "")
	raw = xhsSpacePattern.ReplaceAllString(raw, " ")
	return strings.TrimSpace(raw)
}

type xhsTextToken struct {
	text string
}

func isXhsASCIIWordRune(character rune) bool {
	return character >= '0' && character <= '9' ||
		character >= 'a' && character <= 'z' ||
		character >= 'A' && character <= 'Z'
}

// xhsTokenizeText treats complete #话题[话题]# markers and ASCII words as
// atomic tokens. CJK text stays per-rune, matching how the card wraps.
func xhsTokenizeText(value string) []xhsTextToken {
	tokens := make([]xhsTextToken, 0, len(value))
	for index := 0; index < len(value); {
		if location := xhsTopicTokenPattern.FindStringIndex(value[index:]); location != nil && location[0] == 0 {
			tokens = append(tokens, xhsTextToken{text: value[index : index+location[1]]})
			index += location[1]
			continue
		}
		character, size := utf8.DecodeRuneInString(value[index:])
		if character < 128 && isXhsASCIIWordRune(character) {
			end := index + size
			for end < len(value) {
				next, nextSize := utf8.DecodeRuneInString(value[end:])
				if next >= 128 || !isXhsASCIIWordRune(next) {
					break
				}
				end += nextSize
			}
			tokens = append(tokens, xhsTextToken{text: value[index:end]})
			index = end
			continue
		}
		tokens = append(tokens, xhsTextToken{text: value[index : index+size]})
		index += size
	}
	return tokens
}

// truncateXhsText stops only on token boundaries. A topic marker is never
// split, so a four-line card clamp never shows half a [话题] tag.
func truncateXhsText(value string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(value) <= limit {
		return value
	}
	tokens := xhsTokenizeText(value)
	var builder strings.Builder
	count := 0
	for _, token := range tokens {
		length := utf8.RuneCountInString(token.text)
		if count+length > limit {
			return strings.TrimSpace(builder.String()) + "…"
		}
		builder.WriteString(token.text)
		count += length
	}
	return value
}

func xhsTitleFromDesc(desc string) string {
	desc = strings.TrimSpace(desc)
	if desc == "" {
		return ""
	}
	line := desc
	if index := strings.IndexAny(line, "\r\n"); index >= 0 {
		line = line[:index]
	}
	if index := strings.IndexAny(line, "。！？!?"); index >= 0 {
		line = line[:index]
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return ""
	}
	if utf8.RuneCountInString(line) > 40 {
		line = string([]rune(line)[:40]) + "…"
	}
	return line
}

func xhsMapAt(value any, keys ...string) map[string]any {
	object, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	for _, key := range keys {
		next, ok := object[key].(map[string]any)
		if !ok {
			return nil
		}
		object = next
	}
	return object
}

func xhsArrayAt(value any, keys ...string) []any {
	object, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	for _, key := range keys[:len(keys)-1] {
		next, ok := object[key].(map[string]any)
		if !ok {
			return nil
		}
		object = next
	}
	array, _ := object[keys[len(keys)-1]].([]any)
	return array
}

func xhsStringAt(object map[string]any, keys ...string) string {
	if object == nil {
		return ""
	}
	for _, key := range keys {
		if value, ok := object[key].(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func xhsIntAt(object map[string]any, keys ...string) int64 {
	if object == nil {
		return 0
	}
	for _, key := range keys {
		if value := xhsCountValue(object[key]); value > 0 {
			return value
		}
	}
	return 0
}

func firstNonEmptyXhs(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// resolveShort follows an xhslink.com link through the redirect-gated client.
// The final URL is re-validated by the same host allowlist; a captcha
// interstitial is unwrapped through its redirectPath so the note id survives.
func (x *xhsClient) resolveShort(ctx context.Context, ref xhsRef) (xhsRef, error) {
	if ref.URL == "" || !isAllowedXhsEntryURL(ref.URL) {
		return xhsRef{}, errors.New("rconsole: Xiaohongshu short link is not allowed")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, ref.URL, nil)
	if err != nil {
		return xhsRef{}, errors.New("rconsole: build Xiaohongshu short link request")
	}
	request.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	request.Header.Set("User-Agent", xhsUserAgent)
	request.Header.Set("Referer", xhsReferer)
	response, err := x.http.Do(request)
	if err != nil {
		return xhsRef{}, errors.New("rconsole: Xiaohongshu short link failed")
	}
	defer response.Body.Close()
	if response.StatusCode >= 400 {
		return xhsRef{}, errors.New("rconsole: Xiaohongshu short link failed")
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, xhsPageLimit+1))
	if response.Request == nil || response.Request.URL == nil {
		return xhsRef{}, errors.New("rconsole: Xiaohongshu short link has no target")
	}
	finalURL := response.Request.URL
	if finalURL.Hostname() == "" || (!x.pageHostAllowed(finalURL.String()) && !isXhsPageHost(finalURL.Hostname())) {
		return xhsRef{}, errors.New("rconsole: Xiaohongshu short link target is not allowed")
	}
	if strings.Contains(strings.ToLower(finalURL.Path), "website-login/captcha") {
		if redirectPath := finalURL.Query().Get("redirectPath"); redirectPath != "" {
			if decoded, decodeErr := url.QueryUnescape(redirectPath); decodeErr == nil {
				if parsed, ok := parseXhsRef(decoded); ok && parsed.ID != "" && x.pageHostAllowed(parsed.URL) {
					return parsed, nil
				}
			}
		}
		return xhsRef{}, errXhsBlocked
	}
	parsed, ok := parseXhsRef(finalURL.String())
	if !ok || parsed.ID == "" {
		return xhsRef{}, errors.New("rconsole: Xiaohongshu short link did not reach a note")
	}
	return parsed, nil
}

func (x *xhsClient) downloadImage(ctx context.Context, rawURL string) ([]byte, error) {
	if x.imageFetcher != nil {
		return x.imageFetcher(ctx, rawURL)
	}
	if !isAllowedXhsURL(rawURL) {
		return nil, errors.New("rconsole: Xiaohongshu image host is not allowed")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New("rconsole: build Xiaohongshu image request")
	}
	request.Header.Set("Accept", "image/jpeg,image/png,image/webp,image/gif;q=0.9")
	request.Header.Set("User-Agent", xhsUserAgent)
	request.Header.Set("Referer", xhsReferer)
	response, err := x.http.Do(request)
	if err != nil {
		return nil, errors.New("rconsole: Xiaohongshu image request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("rconsole: Xiaohongshu image http status %d", response.StatusCode)
	}
	if response.ContentLength > xhsImageLimit {
		return nil, errors.New("rconsole: Xiaohongshu image content length exceeds limit")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, xhsImageLimit+1))
	if err != nil {
		return nil, errors.New("rconsole: Xiaohongshu image read failed")
	}
	if len(data) > xhsImageLimit {
		return nil, errors.New("rconsole: Xiaohongshu image exceeds limit")
	}
	if len(data) == 0 {
		return nil, errors.New("rconsole: Xiaohongshu image is empty")
	}
	return data, nil
}

// openVideo is the production video transport. The caller owns the returned
// body and must close it. Content-Length is advisory; the download loop re-
// enforces the 50 MiB cap while streaming.
func (x *xhsClient) openVideo(ctx context.Context, rawURL string) (io.ReadCloser, int64, error) {
	if !isAllowedXhsURL(rawURL) {
		return nil, 0, errors.New("rconsole: Xiaohongshu video host is not allowed")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, errors.New("rconsole: build Xiaohongshu video request")
	}
	request.Header.Set("Accept", "video/mp4,video/*;q=0.9,*/*;q=0.8")
	request.Header.Set("User-Agent", xhsUserAgent)
	request.Header.Set("Referer", xhsReferer)
	response, err := x.http.Do(request)
	if err != nil {
		return nil, 0, errors.New("rconsole: Xiaohongshu video request failed")
	}
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
		response.Body.Close()
		return nil, 0, fmt.Errorf("rconsole: Xiaohongshu video http status %d", response.StatusCode)
	}
	return response.Body, response.ContentLength, nil
}

func (p *plugin) xhsImage(ctx context.Context, rawURL string) ([]byte, error) {
	return p.xhs.downloadImage(ctx, rawURL)
}

func (p *plugin) xhsCoverDataURI(ctx context.Context, rawURL string) (string, int, int, error) {
	if strings.HasPrefix(rawURL, "data:image/") {
		if len(rawURL) > xhsImageLimit {
			return "", 0, 0, errors.New("rconsole: inline Xiaohongshu cover exceeds limit")
		}
		width, height := decodeDataURIImageSize(rawURL)
		return rawURL, width, height, nil
	}
	data, err := p.xhsImage(ctx, rawURL)
	if err != nil {
		return "", 0, 0, err
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", 0, 0, errors.New("rconsole: Xiaohongshu cover dimensions are unavailable")
	}
	uri, err := pluginkit.ImageDataURI(data, xhsCoverMaxWidth)
	return uri, config.Width, config.Height, err
}

func decodeDataURIImageSize(rawURI string) (int, int) {
	comma := strings.IndexByte(rawURI, ',')
	if comma < 0 {
		return 0, 0
	}
	header := strings.ToLower(rawURI[:comma])
	if !strings.Contains(header, ";base64") {
		return 0, 0
	}
	data, err := base64.StdEncoding.DecodeString(rawURI[comma+1:])
	if err != nil || len(data) == 0 {
		return 0, 0
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0
	}
	return config.Width, config.Height
}

func (p *plugin) xhsGalleryFrame(ctx context.Context, rawURL string) ([]byte, error) {
	data, err := p.xhsImage(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	uri, err := pluginkit.ImageDataURI(data, xhsGalleryMaxWidth)
	if err != nil {
		return nil, err
	}
	const prefix = "data:image/jpeg;base64,"
	if !strings.HasPrefix(uri, prefix) {
		return nil, errors.New("rconsole: Xiaohongshu image is not JPEG")
	}
	frame, err := base64.StdEncoding.DecodeString(uri[len(prefix):])
	if err != nil {
		return nil, errors.New("rconsole: Xiaohongshu image base64 is malformed")
	}
	if len(frame) == 0 {
		return nil, errors.New("rconsole: Xiaohongshu image frame is empty")
	}
	return frame, nil
}

// downloadXhsVideoStream is the whole temp-file lifecycle for one video: a
// unique file under tempDir, a hard byte cap, MP4 validation and removal on
// every failure path. The caller removes the returned path after sending.
func downloadXhsVideoStream(ctx context.Context, opener XHSVideoOpener, tempDir, rawURL string, limit int64) (string, int64, error) {
	if opener == nil {
		return "", 0, errors.New("rconsole: Xiaohongshu video opener is missing")
	}
	if limit <= 0 {
		limit = xhsVideoLimit
	}
	body, contentLength, err := opener(ctx, rawURL)
	if err != nil {
		return "", 0, err
	}
	if body == nil {
		return "", 0, errors.New("rconsole: Xiaohongshu video body is empty")
	}
	defer body.Close()
	if contentLength > limit {
		return "", 0, errors.New("rconsole: Xiaohongshu video content length exceeds limit")
	}
	file, err := os.CreateTemp(tempDir, "rconsole-xhs-*.mp4")
	if err != nil {
		return "", 0, errors.New("rconsole: create Xiaohongshu temp video")
	}
	name := file.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = file.Close()
			_ = os.Remove(name)
		}
	}()
	written, err := io.Copy(file, io.LimitReader(body, limit+1))
	if err != nil {
		return "", 0, errors.New("rconsole: Xiaohongshu video copy failed")
	}
	if written > limit {
		return "", 0, errors.New("rconsole: Xiaohongshu video exceeds limit")
	}
	if written == 0 {
		return "", 0, errors.New("rconsole: Xiaohongshu video is empty")
	}
	if err := file.Close(); err != nil {
		return "", 0, errors.New("rconsole: close Xiaohongshu temp video")
	}
	if err := validateMP4(name); err != nil {
		return "", 0, err
	}
	cleanup = false
	return name, written, nil
}

func (p *plugin) xhsDownloadVideo(ctx context.Context, rawURL string, limit int64) (string, int64, error) {
	opener := p.options.XHSVideoOpener
	if opener == nil && p.xhs != nil {
		opener = p.xhs.openVideo
	}
	return downloadXhsVideoStream(ctx, opener, p.tempDir, rawURL, limit)
}

type xhsGalleryJob struct {
	sender   sdk.Sender
	outgoing sdk.Outgoing
	title    string
	urls     []string
	selfID   int64
	noteID   string
}

type xhsVideoJob struct {
	sender   sdk.Sender
	outgoing sdk.Outgoing
	meta     xhsMeta
	maxBytes int64
}

type xhsTiming struct {
	started    time.Time
	redirectMS int64
	metaMS     int64
	renderMS   int64
	sendMS     int64
	mediaStart time.Time
	cacheHit   string
	cardBytes  int
	cardFmt    string
}

type xhsJob struct {
	sender   sdk.Sender
	outgoing sdk.Outgoing
	meta     xhsMeta
	selfID   int64
	maxBytes int64
	prefetch *xhsPrefetch
	timing   xhsTiming
	cardSent <-chan struct{}
}

func (p *plugin) logXhsTiming(job xhsJob, media string, mediaErr error) {
	if job.timing.started.IsZero() {
		return
	}
	mediaMS := int64(0)
	if !job.timing.mediaStart.IsZero() {
		mediaMS = time.Since(job.timing.mediaStart).Milliseconds()
	}
	cacheHit := job.timing.cacheHit
	if cacheHit == "" {
		cacheHit = "none"
	}
	args := []any{
		"account", job.outgoing.AccountID,
		"note_id", job.meta.NoteID,
		"note_type", job.meta.NoteType,
		"cache_hit", cacheHit,
		"redirect_ms", job.timing.redirectMS,
		"meta_ms", job.timing.metaMS,
		"render_ms", job.timing.renderMS,
		"send_ms", job.timing.sendMS,
		"media_ms", mediaMS,
		"total_ms", time.Since(job.timing.started).Milliseconds(),
		"card_bytes", job.timing.cardBytes,
		"card_fmt", job.timing.cardFmt,
		"media", media,
	}
	if mediaErr != nil {
		p.logger.Warn("rconsole Xiaohongshu timing", append(args, "error", mediaErr)...)
		return
	}
	p.logger.Info("rconsole Xiaohongshu timing", args...)
}

// xhsMediaResult is published by the prefetch goroutine and consumed only after
// done is closed, so images and the temp path need no extra locking.
type xhsMediaResult struct {
	images    [][]byte
	videoPath string
	videoSize int64
	err       error
}

type xhsPrefetch struct {
	done        chan struct{}
	cancel      context.CancelFunc
	cleanupOnce sync.Once
	result      xhsMediaResult
}

// startXhsPrefetch begins media download concurrently while the card is being
// rendered and sent. It derives from the plugin context so returning from the
// event handler never cancels the background transfer.
func (p *plugin) startXhsPrefetch(parent context.Context, meta xhsMeta, maxBytes int64) *xhsPrefetch {
	base, gen := p.prefetchGeneration(parent)
	prefetchCtx, cancel := context.WithTimeout(base, xhsVideoTimeout)
	prefetch := &xhsPrefetch{done: make(chan struct{}), cancel: cancel}
	go func() {
		if gen != nil {
			defer gen.wg.Done()
		}
		defer cancel()
		defer close(prefetch.done)
		if p.xhs == nil {
			prefetch.result.err = errors.New("rconsole: Xiaohongshu client is unavailable")
			return
		}
		if meta.NoteType != "video" {
			urls := meta.Images
			if len(urls) > xhsGalleryMaxImages {
				urls = urls[:xhsGalleryMaxImages]
			}
			prefetch.result.images = p.xhsGalleryImages(prefetchCtx, urls, 0, meta.NoteID)
			return
		}
		if strings.TrimSpace(meta.VideoURL) == "" {
			prefetch.result.err = errors.New("rconsole: Xiaohongshu video URL is missing")
			return
		}
		limit := maxBytes
		if limit <= 0 || limit > xhsVideoLimit {
			limit = xhsVideoLimit
		}
		path, size, err := p.xhsDownloadVideo(prefetchCtx, meta.VideoURL, limit)
		prefetch.result.videoPath = path
		prefetch.result.videoSize = size
		prefetch.result.err = err
	}()
	return prefetch
}

func (p *xhsPrefetch) wait(ctx context.Context) (xhsMediaResult, error) {
	if p == nil {
		return xhsMediaResult{}, errors.New("rconsole: Xiaohongshu prefetch is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-p.done:
		return p.result, nil
	case <-ctx.Done():
		return xhsMediaResult{}, ctx.Err()
	}
}

func (p *xhsPrefetch) abort() {
	if p == nil {
		return
	}
	p.cancel()
	<-p.done
	p.cleanup()
}

func (p *xhsPrefetch) cleanup() {
	if p == nil {
		return
	}
	p.cleanupOnce.Do(func() {
		if p.result.videoPath != "" {
			_ = os.Remove(p.result.videoPath)
		}
	})
}

// buildXhsGalleryNodes creates one intro card followed by one image card per
// downloaded frame, mirroring the Heybox gallery shape on the same OneBot
// forward pipeline.
func buildXhsGalleryNodes(title string, frames [][]byte, selfID int64, now time.Time) []sdk.ForwardNode {
	if len(frames) == 0 {
		return nil
	}
	if selfID <= 0 {
		selfID = 1
	}
	displayTitle := cleanXhsText(title)
	if displayTitle == "" {
		displayTitle = "小红书图集"
	}
	nodes := make([]sdk.ForwardNode, 0, len(frames)+1)
	nodes = append(nodes, sdk.ForwardNode{
		Name: "OTONASHI", UserID: selfID, Time: now.Unix(),
		Content: []sdk.Segment{sdk.Text(fmt.Sprintf("【小红书图集】%s\n共 %d 张", displayTitle, len(frames)))},
	})
	for _, frame := range frames {
		nodes = append(nodes, sdk.ForwardNode{
			Name: "XIAOHONGSHU · RCONSOLE", UserID: selfID, Time: now.Unix(),
			Content: []sdk.Segment{sdk.ImageJPEG(frame)},
		})
	}
	return nodes
}

func (p *plugin) enqueueXhs(job xhsJob) bool {
	gen := p.activeGeneration()
	if gen == nil {
		return false
	}
	select {
	case gen.xhsJobs <- job:
		return true
	case <-gen.ctx.Done():
		return false
	default:
		return false
	}
}

func (p *plugin) waitXhsCard(ctx context.Context, job xhsJob, cleanupOnCancel bool) bool {
	if job.cardSent == nil {
		return true
	}
	select {
	case <-job.cardSent:
		return true
	case <-ctx.Done():
		if cleanupOnCancel && job.prefetch != nil {
			job.prefetch.abort()
		}
		return false
	}
}

func (p *plugin) deliverXhs(parent context.Context, job xhsJob) {
	if parent == nil || parent.Err() != nil {
		if job.prefetch != nil {
			job.prefetch.abort()
		}
		return
	}
	if job.meta.NoteType != "video" && len(job.meta.Images) > 1 {
		if job.prefetch != nil {
			result, err := job.prefetch.wait(parent)
			if err != nil {
				job.prefetch.abort()
				p.logXhsTiming(job, "gallery", err)
				return
			}
			if !p.waitXhsCard(parent, job, true) {
				p.logXhsTiming(job, "gallery", parent.Err())
				return
			}
			sendErr := p.deliverXhsGalleryImages(parent, job.sender, job.outgoing, job.meta.Title, result.images, job.selfID, job.meta.NoteID)
			p.logXhsTiming(job, "gallery", sendErr)
			return
		}
		urls := job.meta.Images
		if len(urls) > xhsGalleryMaxImages {
			urls = urls[:xhsGalleryMaxImages]
		}
		p.deliverXhsGallery(parent, xhsGalleryJob{
			sender: job.sender, outgoing: job.outgoing,
			title: job.meta.Title, urls: urls, selfID: job.selfID, noteID: job.meta.NoteID,
		})
		return
	}
	if job.meta.NoteType == "video" && job.meta.VideoURL != "" {
		if job.prefetch != nil {
			result, err := job.prefetch.wait(parent)
			if err != nil {
				job.prefetch.abort()
				p.logXhsTiming(job, "video", err)
				return
			}
			if !p.waitXhsCard(parent, job, true) {
				p.logXhsTiming(job, "video", parent.Err())
				return
			}
			if result.err != nil {
				if parent.Err() == nil {
					p.logger.Warn("rconsole Xiaohongshu video download failed", "account", job.outgoing.AccountID, "note", job.meta.NoteID, "error", result.err)
				}
				p.sendXhsVideoLink(parent, xhsVideoJob{sender: job.sender, outgoing: job.outgoing, meta: job.meta}, "视频下载失败或超过 50 MB 安全上限，已保留原链接")
				p.logXhsTiming(job, "video", result.err)
				return
			}
			sendErr := p.deliverXhsVideoFile(parent, job.sender, job.outgoing, job.meta, result.videoPath, result.videoSize)
			p.logXhsTiming(job, "video", sendErr)
			return
		}
		p.deliverXhsVideo(parent, xhsVideoJob{
			sender: job.sender, outgoing: job.outgoing, meta: job.meta, maxBytes: job.maxBytes,
		})
	}
}

func (p *plugin) xhsGalleryImages(parent context.Context, urls []string, accountID int64, noteID string) [][]byte {
	if len(urls) == 0 {
		return nil
	}
	frames := make([][]byte, len(urls))
	semaphore := make(chan struct{}, xhsGalleryWorkers)
	var wait sync.WaitGroup
	for index, rawURL := range urls {
		wait.Add(1)
		go func(index int, rawURL string) {
			defer wait.Done()
			select {
			case semaphore <- struct{}{}:
				defer func() { <-semaphore }()
			case <-parent.Done():
				return
			}
			imageCtx, cancel := context.WithTimeout(parent, xhsImageTimeout)
			frame, err := p.xhsGalleryFrame(imageCtx, rawURL)
			cancel()
			if err != nil {
				p.logger.Warn("rconsole Xiaohongshu gallery image failed", "account", accountID, "note", noteID, "error", err)
				return
			}
			frames[index] = frame
		}(index, rawURL)
	}
	wait.Wait()
	validFrames := make([][]byte, 0, len(frames))
	for _, frame := range frames {
		if len(frame) > 0 {
			validFrames = append(validFrames, frame)
		}
	}
	return validFrames
}

func (p *plugin) deliverXhsGalleryImages(parent context.Context, sender sdk.Sender, outgoing sdk.Outgoing, title string, validFrames [][]byte, selfID int64, noteID string) error {
	if len(validFrames) == 0 {
		p.logger.Warn("rconsole Xiaohongshu gallery has no valid images", "account", outgoing.AccountID, "note", noteID)
		return errors.New("rconsole: Xiaohongshu gallery has no valid images")
	}
	forwarder, ok := sender.(sdk.ForwardSender)
	if !ok {
		p.logger.Warn("rconsole Xiaohongshu gallery forward unsupported", "account", outgoing.AccountID, "note", noteID)
		return errors.New("rconsole: Xiaohongshu gallery forward unsupported")
	}
	msg := outgoing
	msg.Message = []sdk.Segment{sdk.Forward(buildXhsGalleryNodes(title, validFrames, selfID, p.now())...)}
	if _, err := forwarder.SendForwardMessage(parent, msg); err != nil {
		p.logger.Warn("rconsole Xiaohongshu gallery forward failed", "account", outgoing.AccountID, "note", noteID, "error", err)
		return err
	}
	return nil
}

// deliverXhsGallery downloads at most nine images with three workers. A
// partial failure only drops that frame; an unsupported adapter or a failed
// forward send is logged and never touches the already-sent main card.
func (p *plugin) deliverXhsGallery(parent context.Context, job xhsGalleryJob) {
	if len(job.urls) == 0 {
		return
	}
	validFrames := p.xhsGalleryImages(parent, job.urls, job.outgoing.AccountID, job.noteID)
	if len(validFrames) > 0 && len(validFrames) < len(job.urls) {
		p.logger.Warn("rconsole Xiaohongshu gallery partially downloaded", "account", job.outgoing.AccountID, "note", job.noteID,
			"valid", len(validFrames), "requested", len(job.urls))
	}
	_ = p.deliverXhsGalleryImages(parent, job.sender, job.outgoing, job.title, validFrames, job.selfID, job.noteID)
}

// deliverXhsVideo streams one video to a unique temp file and sends it as an
// sdk.VideoFile segment. The deferred removal runs after every success or
// failure path, so the process never accumulates media files.
func (p *plugin) deliverXhsVideo(parent context.Context, job xhsVideoJob) {
	if job.sender == nil || job.meta.VideoURL == "" {
		return
	}
	limit := job.maxBytes
	if limit <= 0 || limit > xhsVideoLimit {
		limit = xhsVideoLimit
	}
	ctx, cancel := context.WithTimeout(parent, xhsVideoTimeout)
	defer cancel()
	path, size, err := p.xhsDownloadVideo(ctx, job.meta.VideoURL, limit)
	if err != nil {
		if ctx.Err() == nil {
			p.logger.Warn("rconsole Xiaohongshu video download failed", "account", job.outgoing.AccountID, "note", job.meta.NoteID, "error", err)
		}
		p.sendXhsVideoLink(parent, job, "视频下载失败或超过 50 MB 安全上限，已保留原链接")
		return
	}
	_ = p.deliverXhsVideoFile(ctx, job.sender, job.outgoing, job.meta, path, size)
}

func (p *plugin) deliverXhsVideoFile(ctx context.Context, sender sdk.Sender, outgoing sdk.Outgoing, meta xhsMeta, path string, size int64) error {
	defer os.Remove(path)
	if sender == nil {
		return errors.New("rconsole: Xiaohongshu video sender is missing")
	}
	segment, err := sdk.VideoFile(path)
	if err != nil {
		p.sendXhsVideoLink(ctx, xhsVideoJob{sender: sender, outgoing: outgoing, meta: meta}, "视频文件不可用，已保留原链接")
		return err
	}
	msg := outgoing
	msg.Message = []sdk.Segment{segment}
	if _, err := sender.SendMessage(ctx, msg); err != nil {
		if ctx.Err() == nil {
			p.logger.Warn("rconsole Xiaohongshu video send failed", "account", outgoing.AccountID, "note", meta.NoteID, "error", err)
		}
		p.sendXhsVideoLink(ctx, xhsVideoJob{sender: sender, outgoing: outgoing, meta: meta}, "视频发送失败，已保留原链接")
		return err
	}
	p.logger.Info("rconsole Xiaohongshu video sent", "account", outgoing.AccountID, "note", meta.NoteID, "bytes", size)
	return nil
}

func (p *plugin) sendXhsVideoLink(ctx context.Context, job xhsVideoJob, note string) {
	if job.sender == nil || ctx == nil || ctx.Err() != nil {
		return
	}
	outgoing := job.outgoing
	outgoing.Message = []sdk.Segment{sdk.Text(note + "\n" + job.meta.URL)}
	if _, err := job.sender.SendMessage(ctx, outgoing); err != nil && ctx.Err() == nil {
		p.logger.Warn("rconsole Xiaohongshu link fallback failed", "account", job.outgoing.AccountID, "note", job.meta.NoteID)
	}
}

// handleXiaohongshuMessage is the single entry for text links and QQ json
// cards. Metadata failures return a friendly link-preserving reply and never
// write a cache entry.
func (p *plugin) handleXiaohongshuMessage(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil || c.Sender == nil || p.xhs == nil {
		return sdk.Next, nil
	}
	event := c.Event
	if event.PostType != "message" || (event.MessageType != "group" && event.MessageType != "private") {
		return sdk.Next, nil
	}
	if event.UserID <= 0 || event.SelfID <= 0 || event.UserID == event.SelfID {
		return sdk.Next, nil
	}
	if event.MessageType == "group" && event.GroupID <= 0 {
		return sdk.Next, nil
	}
	config := readSettings(c.Config)
	if !config.Enabled {
		return sdk.Next, nil
	}
	refs := parseXhsRefsFromSegments(event.Message)
	if len(refs) == 0 {
		return sdk.Next, nil
	}
	if rconsoleYields(c, event) {
		return sdk.Next, nil
	}
	if !p.allowCooldown(cooldownKey(c) + ":xhs") {
		return sdk.Stop, nil
	}
	ref := refs[0]
	account := accountID(c)
	started := time.Now()
	timing := xhsTiming{started: started}
	job := xhsJob{
		sender: c.Sender, outgoing: outgoingFor(event, account, nil),
		meta: xhsMeta{NoteID: ref.ID}, selfID: event.SelfID, timing: timing,
	}
	p.xhs.bindStore(c.Store)
	if ref.isShort() {
		redirectStarted := time.Now()
		resolveCtx, resolveCancel := context.WithTimeout(ctx, xhsRequestTimeout)
		resolved, err := p.xhs.resolveShort(resolveCtx, ref)
		resolveCancel()
		timing.redirectMS = time.Since(redirectStarted).Milliseconds()
		job.timing = timing
		if err != nil {
			p.logXhsTiming(job, "none", err)
			p.logger.Warn("rconsole Xiaohongshu short link failed", "account", account, "error", err)
			if _, sendErr := c.Reply(ctx, sdk.Text("小红书短链解析失败，请直接发送笔记完整链接或分享卡片。")); sendErr != nil {
				return sdk.Stop, sendErr
			}
			return sdk.Stop, nil
		}
		ref = resolved
		job.meta.NoteID = ref.ID
	}
	metaStarted := time.Now()
	metadataCtx, cancel := context.WithTimeout(ctx, xhsRequestTimeout)
	meta, metaCacheHit, err := p.xhs.metadata(metadataCtx, account, ref)
	cancel()
	timing.metaMS = time.Since(metaStarted).Milliseconds()
	job.timing = timing
	if err != nil {
		p.logXhsTiming(job, "none", err)
		p.logger.Warn("rconsole Xiaohongshu metadata failed", "account", account, "note", ref.ID, "error", err)
		if _, sendErr := c.Reply(ctx, sdk.Text(xhsFailureText(ref, err))); sendErr != nil {
			return sdk.Stop, sendErr
		}
		return sdk.Stop, nil
	}
	if metaCacheHit {
		timing.cacheHit = "meta"
	}
	job.meta = meta
	fallback := xhsFallback(meta)

	isGallery := meta.NoteType != "video" && len(meta.Images) > 1
	isVideo := meta.NoteType == "video" && meta.VideoURL != "" && config.SendVideo
	needsMedia := isGallery || isVideo
	maxBytes := int64(xhsVideoLimit)
	if isVideo {
		if configured := config.MaxVideoMB << 20; configured > 0 && configured < maxBytes {
			maxBytes = configured
		}
	}
	var prefetch *xhsPrefetch
	cardSent := make(chan struct{})
	if needsMedia {
		timing.mediaStart = time.Now()
		prefetch = p.startXhsPrefetch(ctx, meta, maxBytes)
	}

	renderStarted := time.Now()
	result, cardMeta, cardCacheHit := p.renderXhsCardWithMeta(ctx, c.Store, c.Render, account, meta, fallback)
	timing.renderMS = time.Since(renderStarted).Milliseconds()
	timing.cardBytes = cardMeta.bytes
	timing.cardFmt = cardMeta.format
	if cardCacheHit {
		timing.cacheHit = "card"
	}

	var segments []sdk.Segment
	if result.Image {
		segments = append(segments, result.Segment)
	} else {
		text := result.Text
		if text == "" {
			text = fallback
		}
		segments = append(segments, sdk.Text(text))
	}
	sendStarted := time.Now()
	var replyErr error
	if _, err := c.Reply(ctx, segments...); err != nil {
		replyErr = fmt.Errorf("rconsole: send Xiaohongshu card: %w", err)
	}
	timing.sendMS = time.Since(sendStarted).Milliseconds()
	job.timing = timing
	job.maxBytes = maxBytes
	job.prefetch = prefetch
	job.cardSent = cardSent
	if replyErr != nil {
		if prefetch != nil {
			prefetch.abort()
		}
		p.logXhsTiming(job, "none", replyErr)
		return sdk.Stop, replyErr
	}
	close(cardSent)
	if needsMedia {
		if !p.enqueueXhs(job) {
			if prefetch != nil {
				prefetch.abort()
			}
			queueErr := errors.New("rconsole: Xiaohongshu media queue full or stopped")
			p.logXhsTiming(job, "queue_full", queueErr)
			p.logger.Warn("rconsole Xiaohongshu media queue full or stopped", "account", account, "note", meta.NoteID)
		}
		return sdk.Stop, nil
	}
	p.logXhsTiming(job, "none", nil)
	return sdk.Stop, nil
}

func xhsFailureText(ref xhsRef, err error) string {
	link := ref.URL
	if link == "" {
		link = canonicalXhsURL(ref.ID, ref.XSecToken, ref.XSecSource)
	}
	switch {
	case errors.Is(err, errXhsBlocked):
		return "小红书笔记触发了登录验证或风控，暂时无法解析，已保留原链接：\n" + link
	case errors.Is(err, context.DeadlineExceeded):
		return "小红书笔记解析超时，已保留原链接：\n" + link
	default:
		return "小红书笔记解析失败，已保留原链接：\n" + link
	}
}

func xhsTypeLabel(meta xhsMeta) string {
	if meta.NoteType == "video" {
		if meta.VideoDuration > 0 {
			return "视频 · " + formatDuration(meta.VideoDuration)
		}
		return "视频"
	}
	if len(meta.Images) > 0 {
		return fmt.Sprintf("图文 · %d张", len(meta.Images))
	}
	return "图文"
}

func xhsFallback(meta xhsMeta) string {
	return fmt.Sprintf("【小红书】%s\n作者：%s · %s\n点赞 %s · 收藏 %s · 评论 %s · 分享 %s\n%s\n链接：%s",
		meta.Title, meta.Author, xhsTypeLabel(meta),
		formatCount(meta.Stats.Likes), formatCount(meta.Stats.Favorites),
		formatCount(meta.Stats.Comments), formatCount(meta.Stats.Shares),
		meta.Desc, meta.URL)
}

// xiaohongshu_card.html mirrors card.html's crystal-glass layout on the shared
// 760 px canvas: a fixed 16:8.2 cover frame, a three-line clamped title, a
// wrapping author/published meta row, an optional four-line frosted summary
// block, a single-row four-column stats strip and an unframed footer. The
// geometry constants below and the helpers in bili_card.go are the single
// source for the viewport height handed to go-render.
const (
	xhsCardWidth         = pluginkit.PosterGlassWidth // 760
	xhsTitleMaxLines     = 3
	xhsMetaTextLine      = 17.0
	xhsMetaTagText       = "作者"
	xhsSummaryMaxLines   = 4
	xhsSummaryFontSize   = 14.0
	xhsSummaryLineHeight = 23.0
	xhsSummaryBorder     = 1.0
	xhsSummaryPadY       = 12.0
	xhsSummaryPadX       = 16.0
	xhsSummaryGap        = 5.0
	xhsSummaryLabelLine  = 15.0
	xhsFooterHeight      = 15.0
)

var xhsSummaryTextWidth = biliCardContentWidth - 2*xhsSummaryBorder - 2*xhsSummaryPadX

// xhsCardData feeds the crystal-glass Xiaohongshu card template.
type xhsCardData struct {
	Title      string
	Author     string
	TypeLabel  string
	Published  string
	Summary    string
	Cover      template.URL
	IsPortrait bool
	HasCover   bool
	Likes      string
	Favorites  string
	Comments   string
	Shares     string
}

func buildXhsCardData(meta xhsMeta) xhsCardData {
	title := cleanXhsText(meta.Title)
	if title == "" {
		title = "小红书笔记"
	}
	author := cleanXhsText(meta.Author)
	published := strings.TrimSpace(meta.PublishTime)
	summary := cleanXhsText(meta.Desc)
	cover := strings.TrimSpace(meta.Cover)
	return xhsCardData{
		Title: title, Author: author, TypeLabel: xhsTypeLabel(meta),
		Published: published, Summary: summary,
		Cover: template.URL(cover), HasCover: cover != "",
		Likes: formatCount(meta.Stats.Likes), Favorites: formatCount(meta.Stats.Favorites),
		Comments: formatCount(meta.Stats.Comments), Shares: formatCount(meta.Stats.Shares),
	}
}

// xhsCardLayout is the measured content of one Xiaohongshu card. MetaHeight
// is zero when the meta row is not rendered; HasMeta distinguishes an absent
// row from a degenerate one.
type xhsCardLayout struct {
	TitleLines   int
	HasMeta      bool
	MetaHeight   float64
	MetaRows     int
	HasSummary   bool
	SummaryLines int
	HasCover     bool
}

// Height returns the viewport height for one Xiaohongshu card. It reuses the
// Bilibili card's measured crystal-glass constants so both posters share one
// geometry contract.
func (layout xhsCardLayout) Height() int {
	height := 2 * biliCardBorder
	if layout.HasCover {
		height += biliCardCoverWrapHeight()
	}
	header := float64(layout.TitleLines) * biliTitleLineHeight
	if layout.HasMeta {
		header += biliHeaderBlockGap + layout.MetaHeight
	}
	children := 1 // header-block
	body := header
	if layout.HasSummary {
		body += xhsCardSummaryHeight(layout.SummaryLines)
		children++
	}
	body += biliCardStatsStripHeight()
	children++ // stats-strip
	body += xhsFooterHeight
	children++ // card-footer
	body += float64(children-1) * biliCardStackGap
	height += biliCardBodyPadTop + body + biliCardBodyPadBot
	return int(math.Ceil(height))
}

func xhsCardTitleLines(title string) int {
	normalized := strings.Join(strings.Fields(title), " ")
	if normalized == "" {
		return 1
	}
	lines := biliWrappedLines(normalized, biliTitleFontSize, biliCardContentWidth, xhsTitleMaxLines)
	if lines < 1 {
		return 1
	}
	return lines
}

func xhsCardPillHeight() float64 {
	authorLine := biliMetaTextLine
	tagLine := 13.0 + 2*biliMetaTagPadY
	return 2*biliMetaPillBorder + 2*biliMetaPillPadY + math.Max(authorLine, tagLine)
}

func xhsCardPillWidth(author string) float64 {
	tagText := biliCardMetaTextWidth(xhsMetaTagText, biliMetaTagFontSize, 0.04)
	tagWidth := tagText + 2*biliMetaTagPadX
	contentWidth := tagWidth + biliMetaPillTagGap + biliCardMetaTextWidth(author, biliMetaFontSize, 0)
	return contentWidth + biliMetaPillPadLeft + biliMetaPillPadRight + 2*biliMetaPillBorder
}

// xhsCardMetaRow simulates the flex-wrap meta row: the author pill and the
// optional published date joined by a middle dot.
func xhsCardMetaRow(data xhsCardData) (height float64, rows int, ok bool) {
	items := make([]biliCardMetaItem, 0, 3)
	author := strings.TrimSpace(data.Author)
	published := strings.TrimSpace(data.Published)
	if author != "" {
		width := xhsCardPillWidth(author)
		if width > biliCardContentWidth {
			width = biliCardContentWidth
		}
		items = append(items, biliCardMetaItem{width: width, height: xhsCardPillHeight()})
	}
	if published != "" {
		if author != "" {
			items = append(items, biliCardMetaItem{width: biliMetaSepWidth, height: xhsMetaTextLine})
		}
		items = append(items, biliCardMetaItem{
			width:  biliCardMetaTextWidth(published+" 发布", biliMetaFontSize, 0.01),
			height: xhsMetaTextLine,
		})
	}
	height, ok = biliMetaRowHeight(items)
	if !ok {
		return 0, 0, false
	}
	// Count wrapped rows with the same column/row gap contract as the shared
	// helper.
	used, started := 0.0, false
	rows = 1
	for _, item := range items {
		if started && used+biliMetaColumnGap+item.width > biliCardContentWidth {
			rows++
			used = item.width
			continue
		}
		if started {
			used += biliMetaColumnGap + item.width
		} else {
			used = item.width
			started = true
		}
	}
	return height, rows, true
}

func xhsMetaRowCount(data xhsCardData) int {
	_, rows, ok := xhsCardMetaRow(data)
	if !ok {
		return 0
	}
	return rows
}

func xhsCardSummaryLines(summary string) int {
	normalized := strings.Join(strings.Fields(summary), " ")
	if normalized == "" {
		return 0
	}
	lines := biliWrappedLines(normalized, xhsSummaryFontSize, xhsSummaryTextWidth, xhsSummaryMaxLines)
	if lines < 1 {
		return 1
	}
	return lines
}

func xhsCardSummaryHeight(lines int) float64 {
	if lines < 0 {
		lines = 0
	}
	return 2*xhsSummaryBorder + 2*xhsSummaryPadY + xhsSummaryGap + xhsSummaryLabelLine + float64(lines)*xhsSummaryLineHeight
}

func xhsCardLayoutFromData(data xhsCardData) xhsCardLayout {
	layout := xhsCardLayout{
		TitleLines: xhsCardTitleLines(data.Title),
		HasCover:   data.HasCover,
	}
	if metaHeight, rows, ok := xhsCardMetaRow(data); ok {
		layout.HasMeta = true
		layout.MetaHeight = metaHeight
		layout.MetaRows = rows
	}
	if strings.TrimSpace(data.Summary) != "" {
		layout.HasSummary = true
		layout.SummaryLines = xhsCardSummaryLines(data.Summary)
	}
	return layout
}

// xhsCardHeight measures the crystal-glass Xiaohongshu card viewport.
func xhsCardHeight(data xhsCardData) int {
	return xhsCardLayoutFromData(data).Height()
}

func (p *plugin) xhsCardRenderer(renderer sdk.Renderer, height int) (*pluginkit.CardRenderer, error) {
	if renderer == nil {
		return nil, sdk.ErrRenderUnavailable
	}
	if p.xhsTemplate == nil {
		return nil, errors.New("rconsole: Xiaohongshu card template is unavailable")
	}
	if height <= 0 {
		height = xhsCardLayout{TitleLines: 1}.Height()
	}
	return pluginkit.NewCardRendererFromTemplate(renderer, p.xhsTemplate, pluginkit.CardOptions{
		Width: xhsCardWidth, Height: height, DeviceScaleFactor: 2,
		Timeout: 12 * time.Second, WaitUntil: sdk.WaitDocumentStable, WaitSelector: "#ready",
	})
}

func (p *plugin) renderXhsCard(ctx context.Context, store sdk.KVStore, renderer sdk.Renderer, account int64, meta xhsMeta, fallback string) pluginkit.CardResult {
	result, _, _ := p.renderXhsCardWithMeta(ctx, store, renderer, account, meta, fallback)
	return result
}

func (p *plugin) renderXhsCardWithMeta(ctx context.Context, store sdk.KVStore, renderer sdk.Renderer, account int64, meta xhsMeta, fallback string) (pluginkit.CardResult, cardPayloadMeta, bool) {
	if renderer == nil {
		return pluginkit.CardResult{Text: fallback, Err: sdk.ErrRenderUnavailable}, cardPayloadMeta{}, false
	}
	data := buildXhsCardData(meta)
	p.bindCardCache(store)
	cacheKey := fmt.Sprintf("rconsole:xhs:card:v6:%d:%s", account, meta.NoteID)
	coverFailed := false
	var renderedFlag atomic.Bool
	payload, err := p.cardCache.LoadWithCachePolicy(ctx, cacheKey, func(loadCtx context.Context) ([]byte, error) {
		renderedFlag.Store(true)
		if data.HasCover {
			coverCtx, coverCancel := context.WithTimeout(loadCtx, xhsCoverTimeout)
			uri, imgW, imgH, coverErr := p.xhsCoverDataURI(coverCtx, string(data.Cover))
			coverCancel()
			if coverErr != nil {
				coverFailed = true
				data.HasCover = false
				data.IsPortrait = false
				data.Cover = ""
				p.logger.Warn("rconsole Xiaohongshu cover failed", "account", account, "note", meta.NoteID, "error", coverErr)
			} else {
				data.Cover = template.URL(uri)
				_, data.IsPortrait = mediaCoverLayout(imgW, imgH)
			}
		}
		data.Likes = formatCount(meta.Stats.Likes)
		data.Favorites = formatCount(meta.Stats.Favorites)
		data.Comments = formatCount(meta.Stats.Comments)
		data.Shares = formatCount(meta.Stats.Shares)
		card, cardErr := p.xhsCardRenderer(renderer, xhsCardHeight(data))
		if cardErr != nil {
			return nil, cardErr
		}
		rendered, renderErr := p.renderXhsCardPayload(loadCtx, card, data, fallback)
		if renderErr == nil {
			cacheRenderedCard(loadCtx, store, cacheKey, rendered, !coverFailed)
		}
		return rendered, renderErr
	}, func([]byte) bool {
		return !coverFailed
	})
	if err != nil {
		return pluginkit.CardResult{Text: fallback, Err: err}, cardPayloadMeta{}, false
	}
	result, metaInfo := decodeCardPayloadWithMeta(payload, fallback)
	return result, metaInfo, !renderedFlag.Load()
}

func (p *plugin) renderXhsCardPayload(ctx context.Context, card *pluginkit.CardRenderer, data xhsCardData, fallback string) ([]byte, error) {
	result := card.Render(ctx, data, fallback)
	if !result.Image {
		if result.Err != nil {
			return nil, result.Err
		}
		return nil, errors.New("rconsole: Xiaohongshu card renderer returned text")
	}
	decoded, format, err := pluginkit.DecodeCardBytes(result.Segment)
	if err != nil {
		return nil, err
	}
	if len(decoded) > pluginkit.MaxCardBytes {
		return nil, errors.New("rconsole: rendered Xiaohongshu card exceeds the OneBot image budget")
	}
	return json.Marshal(cachedCard{Format: format, Data: decoded})
}
