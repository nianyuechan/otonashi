package rconsole

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	douyinPageTimeout     = 8 * time.Second
	douyinMetadataTimeout = 20 * time.Second
	douyinMetadataTTL     = 30 * time.Minute
	douyinPageBytes       = 2 << 20
	douyinImageBytes      = 5 << 20
	douyinVideoBytes      = 50 << 20
	douyinGalleryMax      = 9
	douyinGalleryWorkers  = 3
	douyinCardWidth       = pluginkit.DefaultCardWidth
	douyinCardBase        = 324
	douyinCoverExtra      = 298
	douyinTitleLineHeight = 33
)

const douyinReferer = "https://www.douyin.com/"

var (
	errDouyinVideoTooLarge = errors.New("douyin: video exceeds 50 MiB")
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

type douyinClient struct {
	http     *http.Client
	pageBase *url.URL
	now      func() time.Time
	testMode bool

	cacheOnce sync.Once
	cache     *pluginkit.Loader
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
		base = pluginkit.NewHTTPClient(pluginkit.DefaultMaxRedirects)
		jar, _ := cookiejar.New(nil)
		base.Jar = jar
		base.CheckRedirect = douyinCheckRedirect
		if parsedBase.Port() != "" {
			return nil, errors.New("rconsole: Douyin page base must not use an explicit port")
		}
		if !isDouyinPageHost(parsedBase.Hostname()) {
			return nil, errors.New("rconsole: Douyin page base host is not allowlisted")
		}
	}
	return &douyinClient{http: base, pageBase: parsedBase, now: now, testMode: testMode}, nil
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
	if len(via) >= pluginkit.DefaultMaxRedirects {
		return errors.New("rconsole: Douyin redirect limit reached")
	}
	if request == nil || request.URL == nil {
		return errors.New("rconsole: Douyin redirect has no URL")
	}
	if !isAllowedDouyinURL(request.URL.String()) {
		return errors.New("rconsole: Douyin redirect host rejected")
	}
	request.Header.Del("Authorization")
	request.Header.Del("Proxy-Authorization")
	return nil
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

func (d *douyinClient) metadata(ctx context.Context, account int64, ref douyinRef) (douyinMeta, error) {
	if d == nil || d.cache == nil {
		return douyinMeta{}, errors.New("rconsole: Douyin storage is not bound")
	}
	if ref.AwemeID() == "" {
		return douyinMeta{}, errors.New("rconsole: Douyin work id is empty")
	}
	key := fmt.Sprintf("rconsole:douyin:meta:v1:%d:%s", account, ref.ID)
	raw, err := d.cache.LoadWithCachePolicy(ctx, key, func(loadCtx context.Context) ([]byte, error) {
		meta, fetchErr := d.fetchMetadata(loadCtx, ref)
		if fetchErr != nil {
			return nil, fetchErr
		}
		return json.Marshal(meta)
	}, func(payload []byte) bool {
		var meta douyinMeta
		return json.Unmarshal(payload, &meta) == nil && meta.AwemeID == ref.ID && meta.Title != ""
	})
	if err != nil {
		return douyinMeta{}, err
	}
	var meta douyinMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return douyinMeta{}, errors.New("rconsole: Douyin metadata cache is corrupt")
	}
	if meta.AwemeID != ref.ID {
		return douyinMeta{}, errors.New("rconsole: Douyin metadata id mismatch")
	}
	return meta, nil
}

// AwemeID is a tiny accessor kept next to metadata so callers cannot mistake a
// short-link ref for a parsed work.
func (r douyinRef) AwemeID() string { return r.ID }

func (d *douyinClient) fetchMetadata(ctx context.Context, ref douyinRef) (douyinMeta, error) {
	if ref.ID == "" {
		return douyinMeta{}, errors.New("rconsole: Douyin work id is required")
	}
	pages, err := d.pageCandidates(ref)
	if err != nil {
		return douyinMeta{}, err
	}
	var lastErr error
	for pageIndex, pageURL := range pages {
		attempts := 2
		if pageIndex > 0 {
			attempts = 3
		}
		for attempt := 0; attempt < attempts; attempt++ {
			requestCtx, cancel := context.WithTimeout(ctx, douyinPageTimeout)
			response, requestErr := d.request(requestCtx, http.MethodGet, pageURL, "text/html,application/xhtml+xml")
			if requestErr != nil {
				cancel()
				lastErr = requestErr
				continue
			}
			if response.ContentLength > douyinPageBytes {
				response.Body.Close()
				cancel()
				lastErr = errors.New("rconsole: Douyin page exceeds 2 MiB")
				continue
			}
			body, readErr := io.ReadAll(io.LimitReader(response.Body, douyinPageBytes+1))
			response.Body.Close()
			cancel()
			if readErr != nil {
				lastErr = errors.New("rconsole: Douyin page read failed")
				continue
			}
			if len(body) > douyinPageBytes {
				lastErr = errors.New("rconsole: Douyin page exceeds 2 MiB")
				continue
			}
			statusCode := response.StatusCode
			if statusCode < 200 || statusCode >= 400 {
				lastErr = fmt.Errorf("rconsole: Douyin page status %d", statusCode)
				continue
			}
			item, parseErr := parseDouyinPage(body)
			if parseErr != nil {
				lastErr = parseErr
				continue
			}
			return buildDouyinMeta(item, ref)
		}
	}
	if lastErr == nil {
		lastErr = errors.New("rconsole: Douyin page did not yield a work")
	}
	return douyinMeta{}, lastErr
}

func (d *douyinClient) pageCandidates(ref douyinRef) ([]string, error) {
	primary, err := d.pageURL(ref)
	if err != nil {
		return nil, err
	}
	pages := []string{primary}
	if d.testMode {
		return pages, nil
	}
	// The mobile share page occasionally serves a challenge shell for video
	// works while the www.iesdouyin share page serves the SSR item after the
	// ttwid cookie is established. Keep both official hosts in the fallback.
	if ref.MediaHint == "note" {
		pages = append(pages, "https://www.iesdouyin.com/share/note/"+url.PathEscape(ref.ID)+"/")
	} else {
		pages = append(pages, "https://www.iesdouyin.com/share/video/"+url.PathEscape(ref.ID)+"/")
	}
	return pages, nil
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
		return nil, errors.New("rconsole: Douyin work was not found in route data")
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
	for _, key := range []string{"origin_cover", "cover", "dynamic_cover"} {
		if normalized := firstDouyinURL(mapValue(video, key)["url_list"]); normalized != "" {
			return normalized
		}
	}
	if normalized := firstDouyinURL(item["cover"]); normalized != "" {
		return normalized
	}
	return ""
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

type douyinCardData struct {
	Title      string
	Author     string
	Media      string
	Music      string
	Published  string
	Cover      template.URL
	Likes      string
	Comments   string
	Favorites  string
	Shares     string
	ThemeClass string
	DesignCSS  template.CSS
	HasCover   bool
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
	published := ""
	if meta.PublishTime != "" {
		published = meta.PublishTime + " 发布"
	}
	return douyinCardData{
		Title: title, Author: author, Media: meta.DurationLabel(), Music: meta.MusicTitle,
		Published: published, Cover: template.URL(meta.CoverURL), HasCover: meta.CoverURL != "",
		Likes: formatCount(meta.Stats.Likes), Comments: formatCount(meta.Stats.Comments),
		Favorites: formatCount(meta.Stats.Favorites), Shares: formatCount(meta.Stats.Shares),
		ThemeClass: pluginkit.CardThemeClass(pluginkit.ThemeMediaLight),
		DesignCSS:  template.CSS(pluginkit.CardDesignCSS(pluginkit.ThemeMediaLight)),
	}
}

func douyinCardHeight(data douyinCardData, cover bool) int {
	lines := xhhEstimatedLines(data.Title, 24, 3)
	if lines < 1 {
		lines = 1
	}
	if cover && lines > 2 {
		lines = 2
	}
	height := douyinCardBase + (lines-1)*douyinTitleLineHeight
	if cover {
		height += douyinCoverExtra
	}
	return height
}

func (p *plugin) douyinCardRenderer(renderer sdk.Renderer, height int) (*pluginkit.CardRenderer, error) {
	if renderer == nil {
		return nil, sdk.ErrRenderUnavailable
	}
	if height <= 0 {
		height = douyinCardBase
	}
	return pluginkit.NewCardRendererFromTemplate(renderer, p.douyinTemplate, pluginkit.CardOptions{
		Width: douyinCardWidth, Height: height,
		Timeout: 12 * time.Second, WaitUntil: "load", WaitSelector: "#ready",
	})
}

func (p *plugin) renderDouyinCard(ctx context.Context, store sdk.KVStore, renderer sdk.Renderer, account int64, meta douyinMeta, fallback string) pluginkit.CardResult {
	if renderer == nil {
		return pluginkit.CardResult{Text: fallback, Err: sdk.ErrRenderUnavailable}
	}
	data := buildDouyinCardData(meta)
	p.bindCardCache(store)
	key := fmt.Sprintf("rconsole:douyin:card:v1:%d:%s", account, meta.AwemeID)
	coverFailed := false
	payload, err := p.cardCache.LoadWithCachePolicy(ctx, key, func(loadCtx context.Context) ([]byte, error) {
		hasCover := data.HasCover
		if hasCover {
			coverCtx, cancel := context.WithTimeout(loadCtx, coverTimeout)
			uri, coverErr := p.douyinImageDataURI(coverCtx, string(data.Cover), pluginkit.DefaultCoverMaxWidth)
			cancel()
			if coverErr != nil {
				coverFailed = true
				hasCover = false
				data.HasCover = false
				data.Cover = ""
				p.logger.Warn("rconsole Douyin cover failed", "account", account, "aweme", meta.AwemeID, "error", coverErr)
			} else {
				data.Cover = template.URL(uri)
			}
		}
		card, cardErr := p.douyinCardRenderer(renderer, douyinCardHeight(data, hasCover))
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
		return pluginkit.CardResult{Text: fallback, Err: err}
	}
	return decodeCardPayload(payload, fallback)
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
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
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
	file, err := os.CreateTemp(p.tempDir, "rconsole-douyin-*.mp4")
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
		return
	}
	if job.meta.MediaType == "note" && len(job.meta.Images) > 1 {
		p.deliverDouyinGallery(parent, job)
	}
	if job.meta.MediaType == "video" {
		if strings.TrimSpace(job.meta.VideoURL) == "" {
			p.douyinNotice(parent, job, "未取得无水印直链，已保留简介卡。")
			return
		}
		p.deliverDouyinVideo(parent, job)
	}
}

func (p *plugin) deliverDouyinGallery(ctx context.Context, job douyinJob) {
	forwarder, ok := job.sender.(sdk.ForwardSender)
	if !ok {
		p.logger.Warn("rconsole Douyin gallery sender lacks forward support", "account", job.outgoing.AccountID, "aweme", job.meta.AwemeID)
		return
	}
	urls := job.meta.Images
	if len(urls) > douyinGalleryMax {
		urls = urls[:douyinGalleryMax]
	}
	images := p.douyinGalleryImages(ctx, urls)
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
	rawURL := strings.TrimSpace(job.meta.VideoURL)
	if rawURL == "" {
		p.douyinNotice(ctx, job, "未取得无水印直链，已保留简介卡。")
		return
	}
	path, size, err := p.downloadDouyinVideo(ctx, rawURL)
	if err != nil {
		switch {
		case errors.Is(err, errDouyinVideoTooLarge):
			p.douyinNotice(ctx, job, "视频超过 50 MiB，已保留简介卡与原链接。")
		default:
			p.douyinNotice(ctx, job, "视频下载失败，已保留简介卡。")
		}
		p.logger.Warn("rconsole Douyin video download failed", "account", job.outgoing.AccountID, "aweme", job.meta.AwemeID, "bytes", size, "error", err)
		return
	}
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
