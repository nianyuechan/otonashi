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
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	_ "golang.org/x/image/webp"
)

const (
	douyinPageTimeout     = 3500 * time.Millisecond
	douyinPrimaryTimeout  = 2 * time.Second
	douyinRaceTimeout     = 3500 * time.Millisecond
	douyinHedgeDelay      = 350 * time.Millisecond
	douyinShellRetryDelay = 120 * time.Millisecond
	douyinCoverTimeout    = 2500 * time.Millisecond
	douyinVideoTimeout    = 5 * time.Minute
	douyinMaxRedirects    = 8
	douyinMetadataTimeout = 20 * time.Second
	douyinMetadataTTL     = 30 * time.Minute
	douyinPageBytes       = 2 << 20
	douyinImageBytes      = 5 << 20
	douyinVideoBytes      = 50 << 20
	douyinGalleryMax      = 9
	douyinGalleryWorkers  = 3
	douyinCardWidth       = pluginkit.PosterGlassWidth
)

const douyinReferer = "https://www.douyin.com/"

var (
	errDouyinVideoTooLarge = errors.New("douyin: video exceeds 50 MiB")
	errDouyinVideoNoURL    = errors.New("douyin: watermark-free video URL is unavailable")
	douyinRouterPattern    = regexp.MustCompile(`(?s)window\._ROUTER_DATA\s*=\s*(\{.*?\})\s*</script>`)
	douyinUserAgent        = "Mozilla/5.0 (Linux; Android 13; Pixel 7) AppleWebKit/537.36 " +
		"(KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36"
)

type douyinStats struct {
	Likes     int64 `json:"likes"`
	Comments  int64 `json:"comments"`
	Favorites int64 `json:"favorites"`
	Shares    int64 `json:"shares"`
}

type douyinMeta struct {
	AwemeID     string      `json:"aweme_id"`
	MediaType   string      `json:"media_type"`
	Title       string      `json:"title"`
	Desc        string      `json:"desc"`
	Author      string      `json:"author"`
	AuthorID    string      `json:"author_id,omitempty"`
	MusicTitle  string      `json:"music_title,omitempty"`
	DurationSec int64       `json:"duration_sec,omitempty"`
	ImageCount  int         `json:"image_count,omitempty"`
	PublishTime string      `json:"publish_time,omitempty"`
	PublishUnix int64       `json:"publish_unix,omitempty"`
	CoverURL    string      `json:"cover_url,omitempty"`
	VideoURL    string      `json:"video_url,omitempty"`
	Images      []string    `json:"images,omitempty"`
	Stats       douyinStats `json:"stats"`
	URL         string      `json:"url"`
	Endpoint    string      `json:"endpoint,omitempty"`
}

// DurationLabel is the unified metadata pill value for both work kinds.
func (m douyinMeta) DurationLabel() string {
	if m.MediaType == "note" {
		count := m.ImageCount
		if count <= 0 {
			count = len(m.Images)
		}
		return fmt.Sprintf("图文 · %d张", count)
	}
	return formatDuration(m.DurationSec)
}

// errDouyinRouteItemAbsent marks the share page's anti-bot shell: the route
// JSON is valid and contains the requested item id, but videoInfoRes/item_list
// is omitted until the anonymous ttwid cookie is warmed. It is intentionally
// retryable; other parse errors must not trigger a second upstream request.
var errDouyinRouteItemAbsent = errors.New("rconsole: Douyin work was not found in route data")

type douyinClient struct {
	http     *http.Client
	pageBase *url.URL
	now      func() time.Time
	testMode bool

	// pageTargets is a test seam for the hedged request. Production derives the
	// target list from pageBase and the official fallback host.
	pageTargets []douyinPageTarget

	cacheOnce sync.Once
	cache     *pluginkit.Loader
}

type douyinPageTarget struct {
	URL      string
	Endpoint string
}

func newDouyinClient(base *http.Client, pageBase string, now func() time.Time) (*douyinClient, error) {
	if now == nil {
		now = time.Now
	}
	if strings.TrimSpace(pageBase) == "" {
		pageBase = "https://m.douyin.com"
	}
	parsedBase, err := url.Parse(strings.TrimRight(strings.TrimSpace(pageBase), "/"))
	if err != nil || parsedBase.Host == "" || parsedBase.User != nil {
		return nil, errors.New("rconsole: invalid Douyin page base")
	}
	if parsedBase.Scheme != "http" && parsedBase.Scheme != "https" {
		return nil, errors.New("rconsole: Douyin page base must be http or https")
	}

	testMode := base != nil
	if testMode {
		clientCopy := *base
		if clientCopy.Jar == nil {
			clientCopy.Jar, _ = cookiejar.New(nil)
		}
		base = &clientCopy
	} else {
		base = douyinSharedHTTPClient
		if parsedBase.Port() != "" {
			return nil, errors.New("rconsole: Douyin page base must not use an explicit port")
		}
		if !isDouyinPageHost(parsedBase.Hostname()) {
			return nil, errors.New("rconsole: Douyin page base host is not allowlisted")
		}
	}
	return &douyinClient{http: base, pageBase: parsedBase, now: now, testMode: testMode}, nil
}

// douyinSharedHTTPClient is the package-level pool for every production Douyin
// client. The cookie jar and redirect policy are immutable after init, so
// concurrent short-link, share-page, cover and media requests can reuse the
// same HTTP/2 connections safely.
var douyinSharedHTTPClient = newDouyinHTTPClient()

func newDouyinHTTPClient() *http.Client {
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
		CheckRedirect: douyinCheckRedirect,
	}
}

func (d *douyinClient) bindStore(store sdk.KVStore) {
	if d == nil {
		return
	}
	d.cacheOnce.Do(func() {
		d.cache = pluginkit.NewLoader(store, douyinMetadataTTL)
	})
}

// douyinCheckRedirect validates every redirect hop, not just the final URL.
// It is intentionally stricter than pluginkit's generic redirect policy.
func douyinCheckRedirect(request *http.Request, via []*http.Request) error {
	if len(via) >= douyinMaxRedirects {
		return errors.New("rconsole: Douyin redirect limit reached")
	}
	if request == nil || request.URL == nil {
		return errors.New("rconsole: Douyin redirect has no URL")
	}
	if !douyinRedirectAllowed(request.URL) {
		return errors.New("rconsole: Douyin redirect target rejected")
	}
	request.Header.Del("Authorization")
	request.Header.Del("Proxy-Authorization")
	return nil
}

func douyinRedirectAllowed(target *url.URL) bool {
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
	return isDouyinPageHost(host) || isDouyinMediaHost(host)
}

func (d *douyinClient) request(ctx context.Context, method, rawURL string, accept string) (*http.Response, error) {
	if d == nil || d.http == nil {
		return nil, errors.New("rconsole: Douyin client is unavailable")
	}
	if !d.testMode && !isAllowedDouyinURL(rawURL) {
		return nil, errors.New("rconsole: Douyin URL rejected by host policy")
	}
	request, err := http.NewRequestWithContext(ctx, method, rawURL, nil)
	if err != nil {
		return nil, errors.New("rconsole: build Douyin request")
	}
	request.Header.Set("Accept", accept)
	request.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.5")
	request.Header.Set("User-Agent", douyinUserAgent)
	request.Header.Set("Referer", douyinReferer)
	return d.http.Do(request)
}

func (d *douyinClient) resolveShort(ctx context.Context, ref douyinRef) (douyinRef, error) {
	if !ref.isShort() {
		return ref, nil
	}
	requestCtx, cancel := context.WithTimeout(ctx, douyinPageTimeout)
	defer cancel()
	response, err := d.request(requestCtx, http.MethodGet, ref.URL, "text/html,*/*;q=0.8")
	if err != nil {
		return douyinRef{}, err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
	if response.StatusCode < 200 || response.StatusCode >= 400 {
		return douyinRef{}, fmt.Errorf("rconsole: Douyin short link status %d", response.StatusCode)
	}
	finalURL := ref.URL
	if response.Request != nil && response.Request.URL != nil {
		finalURL = response.Request.URL.String()
	}
	resolved, ok := parseDouyinRef(finalURL)
	if !ok || resolved.ID == "" {
		return douyinRef{}, errors.New("rconsole: Douyin short link did not resolve to a work")
	}
	return resolved, nil
}

func (d *douyinClient) metadata(ctx context.Context, account int64, ref douyinRef) (douyinMeta, bool, error) {
	if d == nil || d.cache == nil {
		return douyinMeta{}, false, errors.New("rconsole: Douyin storage is not bound")
	}
	if ref.AwemeID() == "" {
		return douyinMeta{}, false, errors.New("rconsole: Douyin work id is empty")
	}
	key := fmt.Sprintf("rconsole:douyin:meta:v3:%d:%s", account, ref.ID)
	fetched := atomic.Bool{}
	raw, err := d.cache.LoadWithCachePolicy(ctx, key, func(loadCtx context.Context) ([]byte, error) {
		meta, fetchErr := d.fetchMetadata(loadCtx, ref)
		if fetchErr != nil {
			return nil, fetchErr
		}
		fetched.Store(true)
		return json.Marshal(meta)
	}, func(payload []byte) bool {
		var meta douyinMeta
		return json.Unmarshal(payload, &meta) == nil && meta.AwemeID == ref.ID && meta.Title != ""
	})
	if err != nil {
		return douyinMeta{}, false, err
	}
	var meta douyinMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return douyinMeta{}, false, errors.New("rconsole: Douyin metadata cache is corrupt")
	}
	if meta.AwemeID != ref.ID {
		return douyinMeta{}, false, errors.New("rconsole: Douyin metadata id mismatch")
	}
	return meta, !fetched.Load(), nil
}

// AwemeID is a tiny accessor kept next to metadata so callers cannot mistake a
// short-link ref for a parsed work.
func (r douyinRef) AwemeID() string { return r.ID }

func (d *douyinClient) fetchMetadata(ctx context.Context, ref douyinRef) (douyinMeta, error) {
	meta, err := d.fetchMetadataOnce(ctx, ref)
	if err == nil || !errors.Is(err, errDouyinRouteItemAbsent) {
		return meta, err
	}

	// First visit to a share page can return the anti-bot shell but still sets
	// the anonymous ttwid cookie. Re-issue the same public page once so the
	// cookie-backed SSR payload can be parsed; the retry is bounded to one
	// extra round and never applies to parse errors other than this shell.
	timer := time.NewTimer(douyinShellRetryDelay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		return douyinMeta{}, ctx.Err()
	}
	meta, retryErr := d.fetchMetadataOnce(ctx, ref)
	if retryErr == nil {
		return meta, nil
	}
	if errors.Is(retryErr, errDouyinRouteItemAbsent) {
		return douyinMeta{}, fmt.Errorf("rconsole: Douyin share page returned no work data after cookie warm-up retry: %w", retryErr)
	}
	return douyinMeta{}, retryErr
}

func (d *douyinClient) fetchMetadataOnce(ctx context.Context, ref douyinRef) (douyinMeta, error) {
	if ref.ID == "" {
		return douyinMeta{}, errors.New("rconsole: Douyin work id is required")
	}
	targets, err := d.pageCandidates(ref)
	if err != nil {
		return douyinMeta{}, err
	}
	if len(targets) == 1 {
		meta, pageErr := d.fetchMetadataPage(ctx, ref, targets[0], douyinPrimaryTimeout)
		if pageErr == nil {
			meta.Endpoint = targets[0].Endpoint
		}
		return meta, pageErr
	}

	// Hedged request: start the lightweight mobile share endpoint immediately.
	// If it has not succeeded within 350 ms, start the fallback in parallel. The
	// first valid item wins and cancellation releases the loser; a slow primary
	// can therefore never consume its full timeout before the fallback starts.
	raceCtx, cancel := context.WithTimeout(ctx, douyinRaceTimeout)
	defer cancel()
	results := make(chan douyinPageResult, len(targets))
	startTarget := func(target douyinPageTarget) {
		go func() {
			meta, pageErr := d.fetchMetadataPage(raceCtx, ref, target, douyinPrimaryTimeout)
			if pageErr == nil {
				meta.Endpoint = target.Endpoint
			}
			results <- douyinPageResult{meta: meta, endpoint: target.Endpoint, err: pageErr}
		}()
	}
	startTarget(targets[0])
	fallbackStarted := false
	startFallback := func() {
		if fallbackStarted {
			return
		}
		fallbackStarted = true
		startTarget(targets[1])
	}
	hedgeTimer := time.NewTimer(douyinHedgeDelay)
	defer hedgeTimer.Stop()

	var lastErr error
	completed := 0
	for completed < len(targets) {
		select {
		case result := <-results:
			completed++
			if result.err == nil {
				cancel()
				return result.meta, nil
			}
			lastErr = result.err
			if result.endpoint == targets[0].Endpoint {
				startFallback()
			}
		case <-hedgeTimer.C:
			startFallback()
		case <-ctx.Done():
			cancel()
			return douyinMeta{}, ctx.Err()
		}
	}
	if lastErr == nil {
		lastErr = errors.New("rconsole: Douyin page did not yield a work")
	}
	return douyinMeta{}, lastErr
}

type douyinPageResult struct {
	meta     douyinMeta
	endpoint string
	err      error
}

func (d *douyinClient) fetchMetadataPage(ctx context.Context, ref douyinRef, target douyinPageTarget, timeout time.Duration) (douyinMeta, error) {
	if timeout <= 0 {
		timeout = douyinPrimaryTimeout
	}
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	response, err := d.request(requestCtx, http.MethodGet, target.URL, "text/html,application/xhtml+xml")
	if err != nil {
		return douyinMeta{}, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 400 {
		return douyinMeta{}, fmt.Errorf("rconsole: Douyin page status %d", response.StatusCode)
	}
	if response.ContentLength > douyinPageBytes {
		return douyinMeta{}, errors.New("rconsole: Douyin page exceeds 2 MiB")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, douyinPageBytes+1))
	if err != nil {
		return douyinMeta{}, errors.New("rconsole: Douyin page read failed")
	}
	if len(body) > douyinPageBytes {
		return douyinMeta{}, errors.New("rconsole: Douyin page exceeds 2 MiB")
	}
	item, err := parseDouyinPage(body)
	if err != nil {
		return douyinMeta{}, err
	}
	return buildDouyinMeta(item, ref)
}

func (d *douyinClient) pageCandidates(ref douyinRef) ([]douyinPageTarget, error) {
	if len(d.pageTargets) > 0 {
		targets := make([]douyinPageTarget, len(d.pageTargets))
		copy(targets, d.pageTargets)
		return targets, nil
	}
	mobile, err := d.pageURL(ref)
	if err != nil {
		return nil, err
	}
	if d.testMode {
		return []douyinPageTarget{{URL: mobile, Endpoint: "mobile_share"}}, nil
	}
	kind := "video"
	if ref.MediaHint == "note" {
		kind = "note"
	}
	// Prefer the lightweight www.iesdouyin share page: it usually returns the
	// SSR item directly, while m.douyin.com can serve a challenge shell that
	// only resolves after extra cookie traffic. Keep the mobile page as the
	// hedged fallback rather than a serial second attempt.
	official := "https://www.iesdouyin.com/share/" + kind + "/" + url.PathEscape(ref.ID) + "/"
	return []douyinPageTarget{
		{URL: official, Endpoint: "mobile_share"},
		{URL: mobile, Endpoint: "fallback"},
	}, nil
}

func (d *douyinClient) pageURL(ref douyinRef) (string, error) {
	if d == nil || d.pageBase == nil {
		return "", errors.New("rconsole: Douyin page base is unavailable")
	}
	kind := "video"
	if ref.MediaHint == "note" {
		kind = "note"
	}
	base := *d.pageBase
	base.Path = strings.TrimRight(d.pageBase.Path, "/") + "/share/" + kind + "/" + ref.ID
	base.RawQuery = ""
	base.Fragment = ""
	return base.String(), nil
}

func parseDouyinPage(body []byte) (map[string]any, error) {
	if len(body) == 0 {
		return nil, errors.New("rconsole: empty Douyin page")
	}
	trimmed := strings.TrimSpace(string(body))
	if strings.HasPrefix(trimmed, "{") {
		if item, err := decodeDouyinObject([]byte(trimmed)); err == nil {
			return item, nil
		} else if errors.Is(err, errDouyinRouteItemAbsent) {
			return nil, err
		}
	}
	match := douyinRouterPattern.FindSubmatch(body)
	if len(match) != 2 {
		return nil, errors.New("rconsole: Douyin share data is unavailable")
	}
	return decodeDouyinObject(match[1])
}

func decodeDouyinObject(payload []byte) (map[string]any, error) {
	var document any
	decoder := json.NewDecoder(strings.NewReader(string(payload)))
	decoder.UseNumber()
	if err := decoder.Decode(&document); err != nil {
		return nil, errors.New("rconsole: Douyin route JSON is invalid")
	}
	item := findDouyinItem(document, 0)
	if item == nil {
		return nil, errDouyinRouteItemAbsent
	}
	return item, nil
}

func findDouyinItem(value any, depth int) map[string]any {
	if depth > 12 {
		return nil
	}
	switch typed := value.(type) {
	case map[string]any:
		if info, ok := typed["videoInfoRes"].(map[string]any); ok {
			if item := firstDouyinItem(info["item_list"]); item != nil {
				return item
			}
		}
		if item := firstDouyinItem(typed["item_list"]); item != nil {
			return item
		}
		if detail, ok := typed["aweme_detail"].(map[string]any); ok {
			if id := douyinString(detail, "aweme_id"); id != "" {
				return detail
			}
		}
		for _, child := range typed {
			if item := findDouyinItem(child, depth+1); item != nil {
				return item
			}
		}
	case []any:
		for _, child := range typed {
			if item := findDouyinItem(child, depth+1); item != nil {
				return item
			}
		}
	}
	return nil
}

func firstDouyinItem(value any) map[string]any {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	for _, candidate := range items {
		item, ok := candidate.(map[string]any)
		if !ok {
			continue
		}
		if douyinString(item, "aweme_id") != "" {
			return item
		}
	}
	return nil
}

func buildDouyinMeta(item map[string]any, ref douyinRef) (douyinMeta, error) {
	if item == nil {
		return douyinMeta{}, errors.New("rconsole: empty Douyin item")
	}
	id := firstNonEmpty(douyinString(item, "aweme_id"), douyinString(item, "group_id_str"), ref.ID)
	if id == "" {
		return douyinMeta{}, errors.New("rconsole: Douyin item has no work id")
	}
	if ref.ID != "" && id != ref.ID {
		return douyinMeta{}, errors.New("rconsole: Douyin page id mismatch")
	}

	desc := cleanDouyinText(douyinString(item, "desc"))
	if desc == "" {
		desc = cleanDouyinText(douyinString(item, "preview_title"))
	}
	if desc == "" {
		desc = "抖音作品"
	}
	author := mapValue(item, "author")
	nickname := cleanDouyinText(douyinString(author, "nickname"))
	authorID := cleanDouyinText(douyinString(author, "unique_id"))
	music := mapValue(item, "music")
	musicTitle := cleanDouyinText(douyinString(music, "title"))

	images := douyinImageURLs(item)
	if len(images) > 30 {
		images = images[:30]
	}
	video := mapValue(item, "video")
	durationMS := douyinInt64(video, "duration")
	durationSec := durationMS / 1000
	mediaType := "video"
	if len(images) > 0 {
		mediaType = "note"
	}

	createTime := douyinInt64(item, "create_time")
	published := ""
	if createTime > 0 {
		published = time.Unix(createTime, 0).In(time.Local).Format("2006.01.02")
	}
	cover := douyinCoverURL(item, video, images)
	videoURL := ""
	if mediaType == "video" {
		videoURL = douyinNoWatermarkURL(video)
	}
	stats := mapValue(item, "statistics")
	meta := douyinMeta{
		AwemeID: id, MediaType: mediaType, Title: desc, Desc: desc,
		Author: nickname, AuthorID: authorID, MusicTitle: musicTitle,
		DurationSec: durationSec, ImageCount: len(images), PublishTime: published,
		PublishUnix: createTime, CoverURL: cover, VideoURL: videoURL,
		Images: images,
		Stats: douyinStats{
			Likes: douyinInt64(stats, "digg_count"), Comments: douyinInt64(stats, "comment_count"),
			Favorites: douyinInt64(stats, "collect_count"), Shares: douyinInt64(stats, "share_count"),
		},
		URL: canonicalDouyinURL(id, mediaType),
	}
	return meta, nil
}

func douyinImageURLs(item map[string]any) []string {
	images := make([]string, 0, 12)
	keys := make([]string, 0, 12)
	appendList := func(value any) {
		list, ok := value.([]any)
		if !ok {
			return
		}
		for _, child := range list {
			image, ok := child.(map[string]any)
			if !ok {
				continue
			}
			key := cleanDouyinText(douyinString(image, "uri"))
			for _, candidate := range []string{"url_list", "download_url_list"} {
				if normalized := firstDouyinURL(image[candidate]); normalized != "" {
					if key == "" {
						key = normalized
					}
					images = append(images, normalized)
					keys = append(keys, key)
					break
				}
			}
		}
	}
	appendList(item["images"])
	if len(images) == 0 {
		appendList(item["image_infos"])
	}
	unique := make([]string, 0, len(images))
	seen := make(map[string]struct{}, len(keys))
	for index, image := range images {
		key := keys[index]
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, image)
	}
	return unique
}

func douyinCoverURL(item, video map[string]any, images []string) string {
	if len(images) > 0 {
		return images[0]
	}
	// Prefer the platform-composed video cover, then the original cover, and
	// only then the dynamic cover. Within each list prefer a static non-HEIC URL.
	for _, key := range []string{"cover", "origin_cover", "dynamic_cover"} {
		if normalized := firstDouyinCoverURL(mapValue(video, key)["url_list"]); normalized != "" {
			return normalized
		}
	}
	if normalized := firstDouyinCoverURL(item["cover"]); normalized != "" {
		return normalized
	}
	return ""
}

func firstDouyinCoverURL(value any) string {
	heicFallback := ""
	for _, raw := range stringList(value) {
		normalized := normalizeDouyinMediaURL(raw)
		if normalized == "" {
			continue
		}
		if isHEICDouyinURL(normalized) {
			if heicFallback == "" {
				heicFallback = normalized
			}
			continue
		}
		return normalized
	}
	return heicFallback
}

func isHEICDouyinURL(raw string) bool {
	path := strings.ToLower(raw)
	if index := strings.IndexAny(path, "?#"); index >= 0 {
		path = path[:index]
	}
	if strings.HasSuffix(path, ".heic") || strings.HasSuffix(path, ".heif") {
		return true
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	format := strings.ToLower(parsed.Query().Get("format"))
	return format == "heic" || format == "heif"
}

func douyinNoWatermarkURL(video map[string]any) string {
	play := mapValue(video, "play_addr")
	videoID := cleanDouyinText(douyinString(play, "uri"))
	if videoID == "" {
		for _, raw := range stringList(play["url_list"]) {
			parsed, err := url.Parse(raw)
			if err == nil {
				videoID = strings.TrimSpace(parsed.Query().Get("video_id"))
				if videoID != "" {
					break
				}
			}
		}
	}
	if videoID == "" || strings.Contains(videoID, "://") {
		return ""
	}
	return "https://aweme.snssdk.com/aweme/v1/play/?video_id=" + url.QueryEscape(videoID) + "&ratio=1080p&line=0"
}

func firstDouyinURL(value any) string {
	for _, raw := range stringList(value) {
		if normalized := normalizeDouyinMediaURL(raw); normalized != "" {
			return normalized
		}
	}
	return ""
}

func mapValue(value map[string]any, key string) map[string]any {
	if value == nil {
		return nil
	}
	child, _ := value[key].(map[string]any)
	return child
}

func douyinString(value map[string]any, key string) string {
	if value == nil {
		return ""
	}
	raw, _ := value[key].(string)
	return raw
}

func douyinInt64(value map[string]any, key string) int64 {
	if value == nil {
		return 0
	}
	switch typed := value[key].(type) {
	case json.Number:
		result, _ := typed.Int64()
		return result
	case float64:
		return int64(typed)
	case int64:
		return typed
	case int:
		return int64(typed)
	case string:
		var result int64
		_, _ = fmt.Sscan(strings.TrimSpace(typed), &result)
		return result
	default:
		return 0
	}
}

func stringList(value any) []string {
	list, ok := value.([]any)
	if !ok {
		return nil
	}
	result := make([]string, 0, len(list))
	for _, child := range list {
		if text, ok := child.(string); ok {
			result = append(result, text)
		}
	}
	return result
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func cleanDouyinText(value string) string {
	value = strings.ReplaceAll(value, `\/`, "/")
	value = html.UnescapeString(value)
	value = strings.Map(func(r rune) rune {
		if r == '\u200b' || r == '\ufeff' || (unicode.IsControl(r) && r != '\n' && r != '\t') {
			return -1
		}
		return r
	}, value)
	value = strings.Join(strings.Fields(value), " ")
	if utf8.RuneCountInString(value) > 600 {
		value = string([]rune(value)[:600]) + "…"
	}
	return strings.TrimSpace(value)
}

type douyinCardStat struct {
	Value string
	Label string
}

// douyinCardData feeds the crystal-glass media card (douyin_card.html): the
// title leads, the meta row carries the author pill plus the optional music
// and publish-time items, the four counters become the single-row stats strip
// and a portrait cover gets a blurred backdrop with a contained foreground.
type douyinCardData struct {
	Title string
	// Subtitle keeps the legacy single-line summary of the old dark poster for
	// callers that still inspect it; the crystal-glass template renders the
	// split fields below instead.
	Subtitle      string
	Author        string
	MusicTitle    string
	PublishTime   string
	DurationLabel string
	IsPortrait    bool
	Stats         []douyinCardStat
	Cover         template.URL
	HasCover      bool
}

func buildDouyinCardData(meta douyinMeta) douyinCardData {
	title := strings.TrimSpace(meta.Title)
	if title == "" {
		title = "抖音作品"
	}
	author := strings.TrimSpace(meta.Author)
	if author == "" {
		author = "抖音创作者"
	}
	music := strings.TrimSpace(meta.MusicTitle)
	publishTime := strings.TrimSpace(meta.PublishTime)
	parts := []string{author, meta.DurationLabel()}
	if music != "" {
		parts = append(parts, "♪ "+music)
	}
	if publishTime != "" {
		parts = append(parts, publishTime+" 发布")
	}
	return douyinCardData{
		Title:         title,
		Subtitle:      strings.Join(parts, " · "),
		Author:        author,
		MusicTitle:    music,
		PublishTime:   publishTime,
		DurationLabel: meta.DurationLabel(),
		Stats: []douyinCardStat{
			{Value: formatCount(meta.Stats.Likes), Label: "点赞"},
			{Value: formatCount(meta.Stats.Comments), Label: "评论"},
			{Value: formatCount(meta.Stats.Favorites), Label: "收藏"},
			{Value: formatCount(meta.Stats.Shares), Label: "分享"},
		},
		Cover:    template.URL(meta.CoverURL),
		HasCover: strings.TrimSpace(meta.CoverURL) != "",
	}
}

// douyin_card geometry: douyin_card.html mirrors card.html's crystal-glass
// layout (fixed 760 px canvas, 16:8.2 cover frame, three-line clamped title,
// wrapping meta row, single-row stats strip and unframed footer), so the
// height model reuses bili_card.go's measured helpers and constants.
const (
	douyinTitleMaxLines = 3
	// douyinMetaTextLine is the Chromium line box of one 13 px meta text run
	// inside the Douyin card: the "normal" line-height of Microsoft YaHei
	// measures 19 px, 2 px taller than the Bilibili model's meta line. It only
	// changes the height when the meta row wraps onto a text-only line.
	douyinMetaTextLine = 19.0
	// douyinMetaTagText is the short label inside the author pill: two CJK
	// glyphs at the 10 px bold tag size replace the Bilibili "UP" tag.
	douyinMetaTagText = "作者"
)

// douyinCardLayout is the measured content of one Douyin card. MetaHeight is
// zero when the meta row is not rendered; HasMeta distinguishes an absent row
// from a degenerate one.
type douyinCardLayout struct {
	TitleLines int
	HasMeta    bool
	MetaHeight float64
	HasStats   bool
	HasCover   bool
}

// Height returns the viewport height for one Douyin card.
func (layout douyinCardLayout) Height() int {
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
	if layout.HasStats {
		body += biliCardStatsStripHeight()
		children++
	}
	body += biliCardFooterHeight()
	children++ // footer
	body += float64(children-1) * biliCardStackGap
	height += biliCardBodyPadTop + body + biliCardBodyPadBot
	return int(math.Ceil(height))
}

// douyinCardTitleLines counts the wrapped title lines, clamped to the
// template's three-line box.
func douyinCardTitleLines(title string) int {
	normalized := strings.Join(strings.Fields(title), " ")
	if normalized == "" {
		return 1
	}
	lines := biliWrappedLines(normalized, biliTitleFontSize, biliCardContentWidth, douyinTitleMaxLines)
	if lines < 1 {
		return 1
	}
	return lines
}

func douyinCardPillHeight() float64 {
	authorLine := biliMetaTextLine
	tagLine := 13.0 + 2*biliMetaTagPadY
	return 2*biliMetaPillBorder + 2*biliMetaPillPadY + math.Max(authorLine, tagLine)
}

// douyinMetaTextWidth estimates the advance width of Douyin meta text in
// Chromium. The bold author pill and wider ASCII glyphs such as '@',
// upper-case letters and tabular digits need a Douyin-specific calibration.
func douyinMetaTextWidth(text string, fontSize, trackingEm float64) float64 {
	width := 0.0
	for _, character := range text {
		switch {
		case character == ' ' || character == '\t' || character == '\n':
			width += 0.24 * fontSize
		case character == '@' || character == '%' || character == 'W' || character == 'M':
			width += 0.95 * fontSize
		case character >= 'A' && character <= 'Z':
			width += 0.68 * fontSize
		case character >= '0' && character <= '9':
			width += 0.60 * fontSize
		case character < 128:
			width += 0.55 * fontSize
		default:
			width += 1.0 * fontSize
		}
	}
	if trackingEm > 0 {
		width += float64(utf8.RuneCountInString(text)) * fontSize * trackingEm
	}
	return width
}

func douyinCardPillWidth(author string) float64 {
	tagText := douyinMetaTextWidth(douyinMetaTagText, biliMetaTagFontSize, 0.04)
	tagWidth := tagText + 2*biliMetaTagPadX
	contentWidth := tagWidth + biliMetaPillTagGap + douyinMetaTextWidth(author, biliMetaFontSize, 0)*1.05
	return contentWidth + biliMetaPillPadLeft + biliMetaPillPadRight + 2*biliMetaPillBorder
}

// douyinCardMetaRowHeight simulates the flex-wrap meta row: the author pill,
// the optional ♪ music title and the optional publish time joined by the
// middle dot.
func douyinCardMetaRowHeight(data douyinCardData) (float64, bool) {
	items := make([]biliCardMetaItem, 0, 5)
	author := strings.TrimSpace(data.Author)
	music := strings.TrimSpace(data.MusicTitle)
	publish := strings.TrimSpace(data.PublishTime)
	if author != "" {
		items = append(items, biliCardMetaItem{width: douyinCardPillWidth(author), height: douyinCardPillHeight()})
	}
	if music != "" {
		if author != "" {
			items = append(items, biliCardMetaItem{width: biliMetaSepWidth, height: douyinMetaTextLine})
		}
		items = append(items, biliCardMetaItem{width: douyinMetaTextWidth("♪ "+music, biliMetaFontSize, 0.01), height: douyinMetaTextLine})
	}
	if publish != "" {
		if author != "" || music != "" {
			items = append(items, biliCardMetaItem{width: biliMetaSepWidth, height: douyinMetaTextLine})
		}
		items = append(items, biliCardMetaItem{width: douyinMetaTextWidth(publish+" 发布", biliMetaFontSize, 0.01), height: douyinMetaTextLine})
	}
	return biliMetaRowHeight(items)
}

func douyinCardLayoutFromData(data douyinCardData) douyinCardLayout {
	layout := douyinCardLayout{
		TitleLines: douyinCardTitleLines(data.Title),
		HasStats:   len(data.Stats) > 0,
		HasCover:   data.HasCover,
	}
	if metaHeight, ok := douyinCardMetaRowHeight(data); ok {
		layout.HasMeta = true
		layout.MetaHeight = metaHeight
	}
	return layout
}

func douyinCardHeight(data douyinCardData) int {
	return douyinCardLayoutFromData(data).Height()
}

func (p *plugin) douyinCardRenderer(renderer sdk.Renderer, height int) (*pluginkit.CardRenderer, error) {
	if renderer == nil {
		return nil, sdk.ErrRenderUnavailable
	}
	if height <= 0 {
		height = douyinCardHeight(douyinCardData{})
	}
	return pluginkit.NewCardRendererFromTemplate(renderer, p.douyinTemplate, pluginkit.CardOptions{
		Width: douyinCardWidth, Height: height, DeviceScaleFactor: 2,
		Timeout: 12 * time.Second, WaitUntil: sdk.WaitDocumentStable, WaitSelector: "#ready",
	})
}

func (p *plugin) renderDouyinCard(ctx context.Context, store sdk.KVStore, renderer sdk.Renderer, account int64, meta douyinMeta, fallback string) (pluginkit.CardResult, cardPayloadMeta, bool) {
	if renderer == nil {
		return pluginkit.CardResult{Text: fallback, Err: sdk.ErrRenderUnavailable}, cardPayloadMeta{}, false
	}
	data := buildDouyinCardData(meta)
	p.bindCardCache(store)
	key := fmt.Sprintf("rconsole:douyin:card:v15:%d:%s", account, meta.AwemeID)
	coverFailed := false
	var rendered atomic.Bool
	payload, err := p.cardCache.LoadWithCachePolicy(ctx, key, func(loadCtx context.Context) ([]byte, error) {
		rendered.Store(true)
		if data.HasCover {
			coverCtx, cancel := context.WithTimeout(loadCtx, douyinCoverTimeout)
			uri, imageWidth, imageHeight, coverErr := p.douyinCoverDataURI(coverCtx, string(data.Cover), douyinCardWidth)
			cancel()
			if coverErr != nil {
				coverFailed = true
				data.HasCover = false
				data.Cover = ""
				p.logger.Warn("rconsole Douyin cover failed", "account", account, "aweme", meta.AwemeID, "error", coverErr)
			} else {
				data.Cover = template.URL(uri)
				data.IsPortrait = imageHeight > imageWidth
			}
		}
		card, cardErr := p.douyinCardRenderer(renderer, douyinCardHeight(data))
		if cardErr != nil {
			return nil, cardErr
		}
		payload, renderErr := p.renderDouyinCardPayload(loadCtx, card, data, fallback)
		if renderErr == nil {
			cacheRenderedCard(loadCtx, store, key, payload, !coverFailed)
		}
		return payload, renderErr
	}, func([]byte) bool { return !coverFailed })
	if err != nil {
		return pluginkit.CardResult{Text: fallback, Err: err}, cardPayloadMeta{}, false
	}
	result, metaInfo := decodeCardPayloadWithMeta(payload, fallback)
	return result, metaInfo, !rendered.Load()
}

func (p *plugin) renderDouyinCardPayload(ctx context.Context, card *pluginkit.CardRenderer, data douyinCardData, fallback string) ([]byte, error) {
	result := card.Render(ctx, data, fallback)
	if !result.Image {
		if result.Err != nil {
			return nil, result.Err
		}
		return nil, errors.New("rconsole: Douyin card renderer returned text")
	}
	decoded, format, err := pluginkit.DecodeCardBytes(result.Segment)
	if err != nil {
		return nil, err
	}
	if len(decoded) > pluginkit.MaxCardBytes {
		return nil, errors.New("rconsole: rendered Douyin card exceeds the OneBot image budget")
	}
	return json.Marshal(cachedCard{Format: format, Data: decoded})
}

func (p *plugin) douyinImageDataURI(ctx context.Context, rawURL string, maxWidth int) (string, error) {
	bytes, err := p.douyinImageBytes(ctx, rawURL)
	if err != nil {
		return "", err
	}
	return pluginkit.ImageDataURI(bytes, maxWidth)
}

// douyinCoverDataURI keeps the source dimensions so the card can size the
// cover to the real aspect ratio instead of cropping 4:3 and square images.
func (p *plugin) douyinCoverDataURI(ctx context.Context, rawURL string, maxWidth int) (string, int, int, error) {
	data, err := p.douyinImageBytes(ctx, rawURL)
	if err != nil {
		return "", 0, 0, err
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", 0, 0, errors.New("rconsole: Douyin cover dimensions are unavailable")
	}
	uri, err := pluginkit.ImageDataURI(data, maxWidth)
	return uri, config.Width, config.Height, err
}

func (p *plugin) douyinImageBytes(ctx context.Context, rawURL string) ([]byte, error) {
	if p == nil || p.douyin == nil {
		return nil, errors.New("rconsole: Douyin client is unavailable")
	}
	requestCtx, cancel := context.WithTimeout(ctx, douyinPageTimeout)
	defer cancel()
	response, err := p.douyin.request(requestCtx, http.MethodGet, rawURL, "image/jpeg,image/png,image/webp,image/gif;q=0.9")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("rconsole: Douyin image status %d", response.StatusCode)
	}
	if response.ContentLength > douyinImageBytes {
		return nil, errors.New("rconsole: Douyin image exceeds 5 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, douyinImageBytes+1))
	if err != nil {
		return nil, errors.New("rconsole: Douyin image read failed")
	}
	if len(data) > douyinImageBytes {
		return nil, errors.New("rconsole: Douyin image exceeds 5 MiB")
	}
	return data, nil
}

func (p *plugin) downloadDouyinVideo(ctx context.Context, rawURL string) (path string, size int64, err error) {
	if p == nil || p.douyin == nil {
		return "", 0, errors.New("rconsole: Douyin client is unavailable")
	}
	requestCtx, cancel := context.WithTimeout(ctx, douyinVideoTimeout)
	defer cancel()
	response, err := p.douyin.request(requestCtx, http.MethodGet, rawURL, "video/mp4,video/*;q=0.8")
	if err != nil {
		return "", 0, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("rconsole: Douyin video status %d", response.StatusCode)
	}
	if response.ContentLength > douyinVideoBytes {
		return "", 0, errDouyinVideoTooLarge
	}
	if err := os.MkdirAll(p.tempDir, 0o755); err != nil {
		return "", 0, errors.New("rconsole: create Douyin temp directory")
	}
	file, err := os.CreateTemp(p.tempDir, "otonashi-dy-*.mp4")
	if err != nil {
		return "", 0, errors.New("rconsole: create Douyin temp file")
	}
	path = file.Name()
	cleanup := func() {
		_ = file.Close()
		_ = os.Remove(path)
	}
	written, copyErr := io.Copy(file, io.LimitReader(response.Body, douyinVideoBytes+1))
	if copyErr != nil || written > douyinVideoBytes {
		cleanup()
		if written > douyinVideoBytes {
			return "", 0, errDouyinVideoTooLarge
		}
		return "", 0, errors.New("rconsole: Douyin video download failed")
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return "", 0, errors.New("rconsole: close Douyin video temp file")
	}
	return path, written, nil
}

func (p *plugin) deliverDouyin(parent context.Context, job douyinJob) {
	if parent == nil || parent.Err() != nil {
		if job.prefetch != nil {
			job.prefetch.abort()
		}
		return
	}
	if job.meta.MediaType == "note" && len(job.meta.Images) > 1 {
		if job.prefetch != nil {
			result, err := job.prefetch.wait(parent)
			if err != nil {
				job.prefetch.abort()
				p.logDouyinTiming(job, "gallery", err)
				return
			}
			if !p.waitDouyinCard(parent, job, true) {
				p.logDouyinTiming(job, "gallery", parent.Err())
				return
			}
			p.deliverDouyinGalleryImages(parent, job, result.images)
			p.logDouyinTiming(job, "gallery", nil)
			return
		}
		p.deliverDouyinGallery(parent, job)
		return
	}
	if job.meta.MediaType == "video" {
		if job.prefetch != nil {
			result, err := job.prefetch.wait(parent)
			if err != nil {
				job.prefetch.abort()
				p.logDouyinTiming(job, "video", err)
				return
			}
			if result.err != nil {
				p.douyinVideoFailure(parent, job, result.videoSize, result.err)
				p.logDouyinTiming(job, "video", result.err)
				return
			}
			if !p.waitDouyinCard(parent, job, true) {
				p.logDouyinTiming(job, "video", parent.Err())
				return
			}
			p.deliverDouyinVideoFile(parent, job, result.videoPath, result.videoSize)
			p.logDouyinTiming(job, "video", nil)
			return
		}
		if strings.TrimSpace(job.meta.VideoURL) == "" {
			p.douyinNotice(parent, job, "未取得无水印直链，已保留简介卡。")
			return
		}
		p.deliverDouyinVideo(parent, job)
	}
}

func (p *plugin) waitDouyinCard(ctx context.Context, job douyinJob, cleanupOnCancel bool) bool {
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

// douyinMediaResult is published by the prefetch goroutine and consumed only
// after done is closed, so images and the temp path need no extra locking.
type douyinMediaResult struct {
	images    [][]byte
	videoPath string
	videoSize int64
	err       error
}

type douyinPrefetch struct {
	done        chan struct{}
	cancel      context.CancelFunc
	cleanupOnce sync.Once
	result      douyinMediaResult
}

// startDouyinPrefetch begins branch B before the card is rendered. It deliberately
// derives from the plugin context, not the event handler context: the handler
// returns as soon as the card is sent, while media must keep downloading.
func (p *plugin) startDouyinPrefetch(parent context.Context, meta douyinMeta) *douyinPrefetch {
	base, gen := p.prefetchGeneration(parent)
	prefetchCtx, cancel := context.WithTimeout(base, douyinVideoTimeout)
	prefetch := &douyinPrefetch{done: make(chan struct{}), cancel: cancel}
	go func() {
		if gen != nil {
			defer gen.wg.Done()
		}
		defer cancel()
		defer close(prefetch.done)
		if p.douyin == nil {
			prefetch.result.err = errors.New("rconsole: Douyin client is unavailable")
			return
		}
		if meta.MediaType == "note" {
			urls := meta.Images
			if len(urls) > douyinGalleryMax {
				urls = urls[:douyinGalleryMax]
			}
			prefetch.result.images = p.douyinGalleryImages(prefetchCtx, urls)
			return
		}
		if strings.TrimSpace(meta.VideoURL) == "" {
			prefetch.result.err = errDouyinVideoNoURL
			return
		}
		path, size, err := p.downloadDouyinVideo(prefetchCtx, meta.VideoURL)
		prefetch.result.videoPath = path
		prefetch.result.videoSize = size
		prefetch.result.err = err
	}()
	return prefetch
}

func (p *douyinPrefetch) wait(ctx context.Context) (douyinMediaResult, error) {
	if p == nil {
		return douyinMediaResult{}, errors.New("rconsole: Douyin prefetch is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-p.done:
		return p.result, nil
	case <-ctx.Done():
		return douyinMediaResult{}, ctx.Err()
	}
}

func (p *douyinPrefetch) abort() {
	if p == nil {
		return
	}
	p.cancel()
	<-p.done
	p.cleanup()
}

func (p *douyinPrefetch) cleanup() {
	if p == nil {
		return
	}
	p.cleanupOnce.Do(func() {
		if p.result.videoPath != "" {
			_ = os.Remove(p.result.videoPath)
		}
	})
}

func (p *plugin) deliverDouyinGallery(ctx context.Context, job douyinJob) {
	urls := job.meta.Images
	if len(urls) > douyinGalleryMax {
		urls = urls[:douyinGalleryMax]
	}
	p.deliverDouyinGalleryImages(ctx, job, p.douyinGalleryImages(ctx, urls))
}

func (p *plugin) deliverDouyinGalleryImages(ctx context.Context, job douyinJob, images [][]byte) {
	forwarder, ok := job.sender.(sdk.ForwardSender)
	if !ok {
		p.logger.Warn("rconsole Douyin gallery sender lacks forward support", "account", job.outgoing.AccountID, "aweme", job.meta.AwemeID)
		return
	}
	if len(images) == 0 {
		p.logger.Warn("rconsole Douyin gallery has no downloadable images", "account", job.outgoing.AccountID, "aweme", job.meta.AwemeID)
		return
	}
	nodes := make([]sdk.ForwardNode, 0, len(images)+1)
	intro := fmt.Sprintf("【抖音图文】%s\n共 %d 张配图", job.meta.Title, len(images))
	nodes = append(nodes, sdk.ForwardNode{
		Name: "抖音图文", UserID: job.selfID,
		Content: []sdk.Segment{sdk.Text(intro)},
	})
	for _, image := range images {
		nodes = append(nodes, sdk.ForwardNode{Name: "DOUYIN · RCONSOLE", UserID: job.selfID, Content: []sdk.Segment{sdk.ImageJPEG(image)}})
	}
	outgoing := job.outgoing
	outgoing.Message = []sdk.Segment{sdk.Forward(nodes...)}
	if _, err := forwarder.SendForwardMessage(ctx, outgoing); err != nil {
		p.logger.Warn("rconsole Douyin gallery forward failed", "account", job.outgoing.AccountID, "aweme", job.meta.AwemeID, "error", err)
	}
}

func (p *plugin) douyinGalleryImages(ctx context.Context, urls []string) [][]byte {
	if len(urls) == 0 {
		return nil
	}
	results := make([][]byte, len(urls))
	sem := make(chan struct{}, douyinGalleryWorkers)
	var wait sync.WaitGroup
	for index, rawURL := range urls {
		wait.Add(1)
		go func(index int, rawURL string) {
			defer wait.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			imageCtx, cancel := context.WithTimeout(ctx, douyinPageTimeout)
			uri, err := p.douyinImageDataURI(imageCtx, rawURL, pluginkit.DefaultCoverMaxWidth)
			cancel()
			if err != nil {
				p.logger.Warn("rconsole Douyin gallery image failed", "index", index, "error", err)
				return
			}
			encoded, err := decodeDouyinJPEGURI(uri)
			if err == nil {
				results[index] = encoded
			}
		}(index, rawURL)
	}
	wait.Wait()
	images := make([][]byte, 0, len(results))
	for _, image := range results {
		if len(image) > 0 {
			images = append(images, image)
		}
	}
	return images
}

func decodeDouyinJPEGURI(uri string) ([]byte, error) {
	payload, ok := strings.CutPrefix(uri, "data:image/jpeg;base64,")
	if !ok {
		return nil, errors.New("rconsole: Douyin image is not a JPEG data URI")
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil || len(data) == 0 {
		return nil, errors.New("rconsole: Douyin image data URI is invalid")
	}
	return data, nil
}

func (p *plugin) deliverDouyinVideo(ctx context.Context, job douyinJob) {
	path, size, err := p.downloadDouyinVideo(ctx, strings.TrimSpace(job.meta.VideoURL))
	if err != nil {
		p.douyinVideoFailure(ctx, job, size, err)
		return
	}
	p.deliverDouyinVideoFile(ctx, job, path, size)
}

func (p *plugin) douyinVideoFailure(ctx context.Context, job douyinJob, size int64, err error) {
	switch {
	case errors.Is(err, errDouyinVideoNoURL):
		p.douyinNotice(ctx, job, "未取得无水印直链，已保留简介卡。")
	case errors.Is(err, errDouyinVideoTooLarge):
		p.douyinNotice(ctx, job, "视频超过 50 MiB，已保留简介卡与原链接。")
	default:
		p.douyinNotice(ctx, job, "视频下载失败，已保留简介卡。")
	}
	p.logger.Warn("rconsole Douyin video download failed", "account", job.outgoing.AccountID, "aweme", job.meta.AwemeID, "bytes", size, "error", err)
}

func (p *plugin) deliverDouyinVideoFile(ctx context.Context, job douyinJob, path string, size int64) {
	// The file is owned by this short-lived delivery scope. Removing it here
	// guarantees cleanup after success, protocol failure and context cancellation.
	defer os.Remove(path)
	segment, err := sdk.VideoFile(path)
	if err != nil {
		p.douyinNotice(ctx, job, "视频文件校验失败，已保留简介卡。")
		return
	}
	outgoing := job.outgoing
	outgoing.Message = []sdk.Segment{segment}
	if _, err := job.sender.SendMessage(ctx, outgoing); err != nil {
		p.douyinNotice(ctx, job, "视频发送失败，已保留简介卡。")
		p.logger.Warn("rconsole Douyin video send failed", "account", job.outgoing.AccountID, "aweme", job.meta.AwemeID, "error", err)
	}
}

func (p *plugin) douyinNotice(ctx context.Context, job douyinJob, text string) {
	if ctx == nil || ctx.Err() != nil {
		return
	}
	outgoing := job.outgoing
	outgoing.Message = []sdk.Segment{sdk.Text("【抖音】" + text)}
	if _, err := job.sender.SendMessage(ctx, outgoing); err != nil {
		p.logger.Warn("rconsole Douyin notice failed", "account", job.outgoing.AccountID, "aweme", job.meta.AwemeID, "error", err)
	}
}

func douyinFallback(meta douyinMeta) string {
	kind := "视频"
	if meta.MediaType == "note" {
		kind = "图文"
	}
	lines := []string{
		"【抖音" + kind + "】" + meta.Title,
		"作者：" + firstNonEmpty(meta.Author, "抖音创作者") + " · " + meta.DurationLabel(),
	}
	if meta.MusicTitle != "" {
		lines = append(lines, "音乐："+meta.MusicTitle)
	}
	if meta.PublishTime != "" {
		lines = append(lines, "发布："+meta.PublishTime)
	}
	lines = append(lines, fmt.Sprintf("点赞 %s · 评论 %s · 收藏 %s · 分享 %s",
		formatCount(meta.Stats.Likes), formatCount(meta.Stats.Comments),
		formatCount(meta.Stats.Favorites), formatCount(meta.Stats.Shares)))
	lines = append(lines, "链接："+meta.URL)
	return strings.Join(lines, "\n")
}
