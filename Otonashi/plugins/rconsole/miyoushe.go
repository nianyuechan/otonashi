package rconsole

import (
	"bytes"
	"context"
	"crypto/md5"
	cryptorand "crypto/rand"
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
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	_ "golang.org/x/image/webp"
)

// Miyoushe mirrors the safety budget of the Xiaohongshu pipeline: one API
// response and one cover download are capped, one image is capped at 5 MiB, and
// one video stream is capped at 50 MiB before it can reach a temp file.
const (
	miyousheAPIBaseDefault    = "https://bbs-api.miyoushe.com"
	miyousheAPITimeout        = 8 * time.Second
	miyousheAPIResponseLimit  = 2 << 20
	miyousheImageLimit        = 5 << 20
	miyousheVideoLimit        = 50 << 20
	miyousheRedirectLimit     = 5
	miyousheRequestTimeout    = 8 * time.Second
	miyousheCoverTimeout      = 2500 * time.Millisecond
	miyousheVideoTimeout      = 5 * time.Minute
	miyousheMetadataCacheTTL  = 10 * time.Minute
	miyousheCardCacheTTL      = 10 * time.Minute
	miyousheSummaryLimit      = 160
	miyousheCoverMaxWidth     = 640
	miyousheGalleryMaxWidth   = 1280
	miyousheGalleryMaxImages  = 9
	miyousheGalleryWorkers    = 3
	miyousheMaxURLLength      = 16384
	miyousheMinVideoSizeKnown = int64(0)
	miyousheDSSalt            = "ZSHlXeQUBis52qD1kEgKt5lUYed4b7Bb"
	miyousheUserAgent         = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	miyousheReferer           = "https://www.miyoushe.com/"
)

var (
	errMiyousheUpstream    = errors.New("rconsole: Miyoushe post is unavailable")
	errMiyousheVideoTooBig = errors.New("rconsole: Miyoushe video exceeds the size limit")
	errMiyousheVideoNoURL  = errors.New("rconsole: Miyoushe video direct URL is unavailable")

	miyousheHTMLTagPattern = regexp.MustCompile(`(?s)<[^>]*>`)
	miyousheSpacePattern   = regexp.MustCompile(`[ \t\r\n\f\v]+`)
)

// miyousheStats is the post interaction row shown in the 2x2 panel.
type miyousheStats struct {
	Views     int64 `json:"views"`
	Likes     int64 `json:"likes"`
	Replies   int64 `json:"replies"`
	Bookmarks int64 `json:"bookmarks"`
	Shares    int64 `json:"shares"`
}

// miyousheResolution is one direct video stream advertised by vod_list.
type miyousheResolution struct {
	URL        string `json:"url"`
	Definition int64  `json:"definition,omitempty"`
	Label      string `json:"label,omitempty"`
	Size       int64  `json:"size,omitempty"`
	Width      int64  `json:"width,omitempty"`
	Height     int64  `json:"height,omitempty"`
	Index      int    `json:"index,omitempty"`
}

// miyousheMeta is the cacheable, render-ready shape of one post. Summary is
// already cleaned and truncated; Images and Cover are normalized official-CDN
// HTTPS links only.
type miyousheMeta struct {
	PostID       string               `json:"post_id"`
	GameID       int64                `json:"game_id,omitempty"`
	Game         string               `json:"game,omitempty"`
	Forum        string               `json:"forum,omitempty"`
	Topic        string               `json:"topic,omitempty"`
	Source       string               `json:"source,omitempty"`
	Title        string               `json:"title"`
	Author       string               `json:"author"`
	Summary      string               `json:"summary"`
	Images       []string             `json:"images,omitempty"`
	Cover        string               `json:"cover,omitempty"`
	VODCover     string               `json:"vod_cover,omitempty"`
	HasVideo     bool                 `json:"has_video,omitempty"`
	VideoURL     string               `json:"video_url,omitempty"`
	VideoSize    int64                `json:"video_size,omitempty"`
	VideoSeconds int64                `json:"video_seconds,omitempty"`
	Resolutions  []miyousheResolution `json:"resolutions,omitempty"`
	PublishTime  string               `json:"publish_time,omitempty"`
	PublishUnix  int64                `json:"publish_unix,omitempty"`
	Stats        miyousheStats        `json:"stats"`
	URL          string               `json:"url"`
}

// MiyousheImageFetcher is the image transport seam used by tests. Production
// leaves it empty and uses the allowlisted 5 MiB-capped downloader.
type MiyousheImageFetcher func(context.Context, string) ([]byte, error)

// MiyousheVideoOpener is the video transport seam used by tests. Production
// leaves it empty and streams an allowlisted direct URL through the same
// temp-file and MP4 validation path.
type MiyousheVideoOpener func(context.Context, string) (io.ReadCloser, int64, error)

type miyousheClient struct {
	http         *http.Client
	apiBase      *url.URL
	now          func() time.Time
	testMode     bool
	imageFetcher MiyousheImageFetcher
	videoOpener  MiyousheVideoOpener

	cacheOnce sync.Once
	cache     *pluginkit.Loader
}

// miyousheSharedHTTPClient is the production pool shared by metadata, image and
// video requests. Its dialer rejects non-public addresses so a DNS answer
// cannot turn an allowlisted hostname into a loopback or RFC1918 connection.
var miyousheSharedHTTPClient = newMiyousheHTTPClient()

func newMiyousheHTTPClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return errors.New("rconsole: Miyoushe dial address is malformed")
			}
			ip := net.ParseIP(host)
			if ip == nil {
				return errors.New("rconsole: Miyoushe dial address is not an IP")
			}
			if !miyoushePublicIP(ip) {
				return errors.New("rconsole: Miyoushe dial target is not public")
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
		CheckRedirect: miyousheCheckRedirect,
	}
}

func miyoushePublicIP(ip net.IP) bool {
	if ip == nil || ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return false
	}
	return ip.IsGlobalUnicast()
}

func newMiyousheClient(client *http.Client, base string, now func() time.Time) (*miyousheClient, error) {
	if now == nil {
		now = time.Now
	}
	if strings.TrimSpace(base) == "" {
		base = miyousheAPIBaseDefault
	}
	parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(base), "/"))
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return nil, errors.New("rconsole: invalid Miyoushe API base")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, errors.New("rconsole: Miyoushe API base must be http or https")
	}

	testMode := client != nil
	if testMode {
		// Tests inject their own client and may point at a local httptest server.
		clone := *client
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
			return miyousheCheckRedirect(request, via)
		}
		client = &clone
	} else {
		client = miyousheSharedHTTPClient
		if parsed.Port() != "" {
			return nil, errors.New("rconsole: Miyoushe API base must not use an explicit port")
		}
		if !isMiyousheOfficialHost(parsed.Hostname()) {
			return nil, errors.New("rconsole: Miyoushe API base host is not allowlisted")
		}
	}
	return &miyousheClient{http: client, apiBase: parsed, now: now, testMode: testMode}, nil
}

func isMiyousheDomain(host, domain string) bool {
	return host == domain || strings.HasSuffix(host, "."+domain)
}

// isMiyousheOfficialHost accepts the first-party web/API domains using label
// boundaries, so evilmiyoushe.com and evilmihoyo.com never pass.
func isMiyousheOfficialHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return isMiyousheDomain(host, "miyoushe.com") || isMiyousheDomain(host, "mihoyo.com")
}

// isMiyousheImageHost is the media gate for covers, avatars and inline images.
func isMiyousheImageHost(host string) bool {
	return isMiyousheOfficialHost(host)
}

// isMiyousheVideoHost additionally allows the Tencent VOD hosts observed in
// Miyoushe vod_list payloads. Domain-label matching keeps evilmyqcloud.com out.
func isMiyousheVideoHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return isMiyousheOfficialHost(host) ||
		isMiyousheDomain(host, "vod2.myqcloud.com") ||
		isMiyousheDomain(host, "vod.myqcloud.com")
}

func miyousheCheckRedirect(request *http.Request, via []*http.Request) error {
	if len(via) > miyousheRedirectLimit {
		return fmt.Errorf("rconsole: Miyoushe redirect exceeds %d hops", miyousheRedirectLimit)
	}
	if request == nil || request.URL == nil {
		return errors.New("rconsole: Miyoushe redirect target is missing")
	}
	if !miyousheRedirectAllowed(request.URL) {
		return errors.New("rconsole: Miyoushe redirect target rejected")
	}
	if request.Header != nil {
		request.Header.Del("Authorization")
		request.Header.Del("Proxy-Authorization")
	}
	return nil
}

func miyousheRedirectAllowed(target *url.URL) bool {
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
	return isMiyousheOfficialHost(host) || isMiyousheVideoHost(host)
}

// normalizeMiyousheMediaURL turns protocol-relative links into HTTPS and drops
// every host outside the media allowlist. Signed query tokens are preserved.
func normalizeMiyousheMediaURL(raw string) string {
	return normalizeMiyousheMediaURLWith(raw, isMiyousheImageHost)
}

func normalizeMiyousheVideoURL(raw string) string {
	return normalizeMiyousheMediaURLWith(raw, isMiyousheVideoHost)
}

func normalizeMiyousheMediaURLWith(raw string, allowed func(string) bool) string {
	raw = strings.ReplaceAll(raw, `\/`, "/")
	raw = html.UnescapeString(strings.TrimSpace(raw))
	if raw == "" || len(raw) > miyousheMaxURLLength || strings.ContainsAny(raw, " \t\r\n") {
		return ""
	}
	parsed, err := parsePossibleURL(raw)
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

func (m *miyousheClient) bindStore(store sdk.KVStore) {
	if m == nil {
		return
	}
	m.cacheOnce.Do(func() {
		m.cache = pluginkit.NewLoader(store, miyousheMetadataCacheTTL)
	})
}

func (m *miyousheClient) metadata(ctx context.Context, account int64, ref miyousheRef) (miyousheMeta, bool, error) {
	if m == nil || m.cache == nil {
		return miyousheMeta{}, false, errors.New("rconsole: Miyoushe storage is not bound")
	}
	if ref.PostID == "" {
		return miyousheMeta{}, false, errors.New("rconsole: Miyoushe post id is empty")
	}
	key := fmt.Sprintf("rconsole:miyoushe:meta:v1:%d:%s", account, ref.PostID)
	fetched := atomic.Bool{}
	raw, err := m.cache.LoadWithCachePolicy(ctx, key, func(loadCtx context.Context) ([]byte, error) {
		meta, fetchErr := m.fetchPost(loadCtx, ref)
		if fetchErr != nil {
			return nil, fetchErr
		}
		fetched.Store(true)
		return json.Marshal(meta)
	}, func(payload []byte) bool {
		var meta miyousheMeta
		return json.Unmarshal(payload, &meta) == nil && meta.PostID == ref.PostID && meta.Title != ""
	})
	if err != nil {
		return miyousheMeta{}, false, err
	}
	var meta miyousheMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return miyousheMeta{}, false, errors.New("rconsole: Miyoushe metadata cache is corrupt")
	}
	if meta.PostID != ref.PostID {
		return miyousheMeta{}, false, errors.New("rconsole: Miyoushe metadata id mismatch")
	}
	return meta, !fetched.Load(), nil
}

func (m *miyousheClient) fetchPost(ctx context.Context, ref miyousheRef) (miyousheMeta, error) {
	if ref.PostID == "" {
		return miyousheMeta{}, errors.New("rconsole: Miyoushe post id is required")
	}
	target, err := m.postURL(ref.PostID)
	if err != nil {
		return miyousheMeta{}, err
	}
	requestCtx, cancel := context.WithTimeout(ctx, miyousheAPITimeout)
	defer cancel()
	response, err := m.request(requestCtx, http.MethodGet, target, "application/json", true)
	if err != nil {
		return miyousheMeta{}, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return miyousheMeta{}, errMiyousheUpstream
	}
	if response.ContentLength > miyousheAPIResponseLimit {
		return miyousheMeta{}, errors.New("rconsole: Miyoushe response exceeds 2 MiB")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, miyousheAPIResponseLimit+1))
	if err != nil {
		return miyousheMeta{}, errors.New("rconsole: Miyoushe response read failed")
	}
	if len(body) > miyousheAPIResponseLimit {
		return miyousheMeta{}, errors.New("rconsole: Miyoushe response exceeds 2 MiB")
	}
	root, err := decodeMiyousheObject(body)
	if err != nil {
		return miyousheMeta{}, errMiyousheUpstream
	}
	if miyousheAnyInt(root["retcode"]) != 0 {
		return miyousheMeta{}, errMiyousheUpstream
	}
	container := miyousheMap(miyousheMap(root, "data"), "post")
	if container == nil || miyousheMap(container, "post") == nil {
		return miyousheMeta{}, errMiyousheUpstream
	}
	return buildMiyousheMeta(ref, container)
}

func (m *miyousheClient) postURL(postID string) (string, error) {
	if m == nil || m.apiBase == nil {
		return "", errors.New("rconsole: Miyoushe API base is unavailable")
	}
	base := *m.apiBase
	base.Path = strings.TrimRight(m.apiBase.Path, "/") + "/post/wapi/getPostFull"
	query := base.Query()
	query.Set("post_id", postID)
	base.RawQuery = query.Encode()
	base.Fragment = ""
	return base.String(), nil
}

// request adds the browser headers and (for the API) the repaired DS signature.
// Production rejects any URL outside the official allowlist before a request
// object exists. The test seam keeps the same gates for production traffic only.
func (m *miyousheClient) request(ctx context.Context, method, rawURL, accept string, api bool) (*http.Response, error) {
	if m == nil || m.http == nil {
		return nil, errors.New("rconsole: Miyoushe client is unavailable")
	}
	if !m.testMode {
		parsed, err := url.Parse(rawURL)
		if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
			return nil, errors.New("rconsole: Miyoushe URL rejected by host policy")
		}
		if parsed.Scheme != "http" && parsed.Scheme != "https" {
			return nil, errors.New("rconsole: Miyoushe URL rejected by host policy")
		}
		if !isMiyousheVideoHost(parsed.Hostname()) {
			return nil, errors.New("rconsole: Miyoushe URL rejected by host policy")
		}
	}
	request, err := http.NewRequestWithContext(ctx, method, rawURL, nil)
	if err != nil {
		return nil, errors.New("rconsole: build Miyoushe request")
	}
	request.Header.Set("Accept", accept)
	request.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	request.Header.Set("User-Agent", miyousheUserAgent)
	request.Header.Set("Referer", miyousheReferer)
	if api {
		request.Header.Set("x-rpc-app_version", "2.87.0")
		request.Header.Set("x-rpc-client_type", "4")
		ds, err := miyousheDS(m.now())
		if err != nil {
			return nil, err
		}
		request.Header.Set("DS", ds)
	}
	return m.http.Do(request)
}

// miyousheDS builds the standard Miyoushe dynamic signature. The upstream
// JavaScript helper declared its loop variable without initialising it, so the
// random suffix was always empty; this implementation fixes that bug and always
// emits six alphanumeric characters.
func miyousheDS(now time.Time) (string, error) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	if now.IsZero() {
		now = time.Now()
	}
	random := make([]byte, 6)
	if _, err := io.ReadFull(cryptorand.Reader, random); err != nil {
		return "", errors.New("rconsole: Miyoushe DS randomness is unavailable")
	}
	var builder strings.Builder
	builder.Grow(len(random))
	for _, value := range random {
		builder.WriteByte(alphabet[int(value)%len(alphabet)])
	}
	r := builder.String()
	t := now.Unix()
	sum := md5.Sum([]byte(fmt.Sprintf("salt=%s&t=%d&r=%s", miyousheDSSalt, t, r)))
	c := fmt.Sprintf("%x", sum)
	return fmt.Sprintf("%d,%s,%s", t, r, c), nil
}

func decodeMiyousheObject(payload []byte) (map[string]any, error) {
	var document any
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.UseNumber()
	if err := decoder.Decode(&document); err != nil {
		return nil, errors.New("rconsole: Miyoushe JSON is invalid")
	}
	object, ok := document.(map[string]any)
	if !ok {
		return nil, errors.New("rconsole: Miyoushe JSON is not an object")
	}
	return object, nil
}

// buildMiyousheMeta maps the data.post envelope into the cached card shape.
func buildMiyousheMeta(ref miyousheRef, container map[string]any) (miyousheMeta, error) {
	if container == nil {
		return miyousheMeta{}, errMiyousheUpstream
	}
	post := miyousheMap(container, "post")
	if post == nil {
		return miyousheMeta{}, errMiyousheUpstream
	}
	postID := firstNonEmpty(miyousheString(post, "post_id"), ref.PostID)
	if postID == "" {
		return miyousheMeta{}, errMiyousheUpstream
	}
	title := cleanMiyousheText(miyousheString(post, "subject"))
	if title == "" {
		title = "米游社帖子"
	}
	user := miyousheMap(container, "user")
	author := cleanMiyousheText(miyousheString(user, "nickname"))
	if author == "" {
		author = "米游社用户"
	}
	forum := miyousheMap(container, "forum")
	forumName := cleanMiyousheText(miyousheString(forum, "name"))
	topic := ""
	if topics, ok := container["topics"].([]any); ok {
		for _, item := range topics {
			if name := cleanMiyousheText(miyousheString(miyousheMapFrom(item), "name")); name != "" {
				topic = name
				break
			}
		}
	}

	gameID := miyousheInt(post, "game_id")
	game := miyousheGameNameByID(gameID)
	if game == "" {
		game = miyousheGameNames[strings.ToLower(ref.GameHint)]
	}
	gameCode := miyousheGameCodeByID(gameID)
	if gameCode == "" {
		gameCode = strings.ToLower(ref.GameHint)
		if _, ok := miyousheGameNames[gameCode]; !ok {
			gameCode = "ys"
		}
	}
	source := miyousheSourceLabel(game, firstNonEmpty(forumName, topic))

	contentText, contentImages, contentIsJSON := miyousheContent(post)
	structuredText, structuredImages := miyousheStructuredContent(post)
	rawContent := miyousheString(post, "content")
	summary := firstNonEmpty(contentText, structuredText)
	if !contentIsJSON {
		summary = firstNonEmpty(summary, cleanMiyousheText(rawContent))
	}
	summary = truncateMiyousheText(summary, miyousheSummaryLimit)
	if summary == "" {
		summary = "（暂无正文摘要）"
	}

	imageList, vodCover, resolutions, hasVideo, videoSeconds := miyousheVODContainer(container)
	images := collectMiyousheImages(post, container, contentImages, structuredImages, imageList, vodCover)
	cover := normalizeMiyousheMediaURL(miyousheString(post, "cover"))
	if cover == "" && len(images) > 0 {
		cover = images[0]
	}
	if cover == "" {
		cover = vodCover
	}

	stat := miyousheMap(container, "stat")
	created := miyousheInt(post, "created_at")
	published := ""
	if created > 0 {
		published = time.Unix(created, 0).In(time.Local).Format("2006.01.02")
	}
	videoURL, videoSize, _ := selectMiyousheVideoURL(resolutions, miyousheVideoLimit)
	meta := miyousheMeta{
		PostID: postID, GameID: gameID, Game: game, Forum: forumName, Topic: topic, Source: source,
		Title: title, Author: author, Summary: summary,
		Images: images, Cover: cover, VODCover: vodCover,
		HasVideo: hasVideo, VideoURL: videoURL, VideoSize: videoSize, VideoSeconds: videoSeconds,
		Resolutions: resolutions, PublishTime: published, PublishUnix: created,
		Stats: miyousheStats{
			Views:     miyousheInt(stat, "view_num"),
			Likes:     miyousheInt(stat, "like_num"),
			Replies:   miyousheInt(stat, "reply_num"),
			Bookmarks: miyousheInt(stat, "bookmark_num"),
			Shares:    firstMiyousheInt(stat, "forward_num", "share_num"),
		},
		URL: canonicalMiyousheURL(gameCode, postID),
	}
	return meta, nil
}

func miyousheGameNameByID(id int64) string {
	switch id {
	case 1:
		return "崩坏3"
	case 2:
		return "原神"
	case 3:
		return "崩坏学园2"
	case 4:
		return "未定事件簿"
	case 5:
		return "大别野"
	case 6:
		return "崩坏：星穹铁道"
	case 8:
		return "绝区零"
	default:
		return ""
	}
}

func miyousheGameCodeByID(id int64) string {
	switch id {
	case 1:
		return "bh3"
	case 2:
		return "ys"
	case 3:
		return "bh2"
	case 4:
		return "wd"
	case 5:
		return "dby"
	case 6:
		return "sr"
	case 8:
		return "zzz"
	default:
		return ""
	}
}

func miyousheSourceLabel(game, forum string) string {
	game = cleanMiyousheText(game)
	forum = cleanMiyousheText(forum)
	switch {
	case game == "":
		return forum
	case forum == "" || forum == game:
		return game
	default:
		return game + " · " + forum
	}
}

// miyousheContent extracts the JSON-object content form: describe is the
// preferred summary and imgs is an inline image list. isJSON is true only when
// content was a valid JSON object, so callers never print raw JSON as prose.
func miyousheContent(post map[string]any) (string, []string, bool) {
	raw, ok := post["content"]
	if !ok {
		return "", nil, false
	}
	object, ok := raw.(map[string]any)
	if !ok {
		text, isString := raw.(string)
		if !isString {
			return "", nil, false
		}
		trimmed := strings.TrimSpace(text)
		if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
			return "", nil, false
		}
		if err := decodeMiyousheJSONInto(trimmed, &object); err != nil {
			return "", nil, false
		}
	}
	if object == nil {
		return "", nil, false
	}
	summary := cleanMiyousheText(miyousheString(object, "describe"))
	return summary, miyousheURLList(object["imgs"]), true
}

// miyousheStructuredContent parses the Quill Delta array. String inserts
// concatenate into the summary and image inserts feed the gallery.
func miyousheStructuredContent(post map[string]any) (string, []string) {
	raw, ok := post["structured_content"]
	if !ok {
		return "", nil
	}
	var operations []any
	switch typed := raw.(type) {
	case []any:
		operations = typed
	case string:
		if strings.TrimSpace(typed) == "" {
			return "", nil
		}
		if err := decodeMiyousheJSONInto(typed, &operations); err != nil {
			return "", nil
		}
	default:
		return "", nil
	}
	var builder strings.Builder
	images := make([]string, 0, 8)
	for _, operation := range operations {
		item := miyousheMapFrom(operation)
		if item == nil {
			continue
		}
		insert, ok := item["insert"]
		if !ok {
			continue
		}
		switch value := insert.(type) {
		case string:
			builder.WriteString(value)
		case map[string]any:
			if imageURL := miyousheString(value, "image"); imageURL != "" {
				images = append(images, imageURL)
			}
		}
	}
	return cleanMiyousheText(builder.String()), images
}

func decodeMiyousheJSONInto(raw string, target any) error {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	return decoder.Decode(target)
}

// miyousheVODContainer reads image_list and the first vod entry. Resolutions
// are filtered to allowlisted direct links here; size selection stays separate
// so the cached metadata does not depend on a per-message MB setting.
func miyousheVODContainer(container map[string]any) (imageList []string, vodCover string, resolutions []miyousheResolution, hasVideo bool, seconds int64) {
	if list, ok := container["image_list"].([]any); ok {
		for _, item := range list {
			switch typed := item.(type) {
			case string:
				imageList = append(imageList, typed)
			case map[string]any:
				imageList = append(imageList, miyousheString(typed, "url"))
			}
		}
	}
	list, ok := container["vod_list"].([]any)
	if !ok || len(list) == 0 {
		return imageList, "", nil, false, 0
	}
	hasVideo = true
	vod := miyousheMapFrom(list[0])
	if vod == nil {
		return imageList, "", nil, hasVideo, 0
	}
	vodCover = normalizeMiyousheMediaURL(miyousheString(vod, "cover"))
	seconds = miyousheDurationSeconds(miyousheInt(vod, "duration"))
	resolutionList, _ := vod["resolutions"].([]any)
	for index, item := range resolutionList {
		resolution := miyousheMapFrom(item)
		if resolution == nil {
			continue
		}
		rawURL := normalizeMiyousheVideoURL(miyousheString(resolution, "url"))
		if rawURL == "" || !miyousheDirectVideoURL(rawURL) {
			continue
		}
		resolutions = append(resolutions, miyousheResolution{
			URL: rawURL, Definition: miyousheInt(resolution, "definition"),
			Label: cleanMiyousheText(miyousheString(resolution, "label")),
			Size:  miyousheInt(resolution, "size"),
			Width: miyousheInt(resolution, "width"), Height: miyousheInt(resolution, "height"),
			Index: index,
		})
	}
	return imageList, vodCover, resolutions, hasVideo, seconds
}

func miyousheDurationSeconds(value int64) int64 {
	if value <= 0 {
		return 0
	}
	// Some payloads report milliseconds; a value above one day of seconds is
	// treated as milliseconds and converted back.
	if value > 86400 {
		return value / 1000
	}
	return value
}

func miyousheDirectVideoURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return false
	}
	if !isMiyousheVideoHost(parsed.Hostname()) {
		return false
	}
	path := strings.ToLower(parsed.Path)
	for _, suffix := range []string{".m3u8", ".m3u", ".ts", ".flv"} {
		if strings.HasSuffix(path, suffix) {
			return false
		}
	}
	for _, key := range []string{"format", "type"} {
		value := strings.ToLower(parsed.Query().Get(key))
		if strings.Contains(value, "m3u8") || strings.Contains(value, "m3u") {
			return false
		}
	}
	return true
}

// selectMiyousheVideoURL picks the highest direct stream within limit. Unknown
// sizes are admitted because the downloader enforces the hard byte cap itself.
// When every known stream is oversized, the caller gets errMiyousheVideoTooBig.
func selectMiyousheVideoURL(resolutions []miyousheResolution, limit int64) (string, int64, error) {
	if len(resolutions) == 0 {
		return "", 0, errMiyousheVideoNoURL
	}
	if limit <= 0 || limit > miyousheVideoLimit {
		limit = miyousheVideoLimit
	}
	candidates := make([]miyousheResolution, 0, len(resolutions))
	tooBig := false
	for _, resolution := range resolutions {
		if resolution.URL == "" || !miyousheDirectVideoURL(resolution.URL) {
			continue
		}
		if resolution.Size > 0 && resolution.Size > limit {
			tooBig = true
			continue
		}
		candidates = append(candidates, resolution)
	}
	if len(candidates) == 0 {
		if tooBig {
			return "", 0, errMiyousheVideoTooBig
		}
		return "", 0, errMiyousheVideoNoURL
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		left, right := candidates[i], candidates[j]
		if left.Height != right.Height {
			return left.Height > right.Height
		}
		if left.Width != right.Width {
			return left.Width > right.Width
		}
		if left.Size != right.Size {
			return left.Size > right.Size
		}
		return left.Index < right.Index
	})
	return candidates[0].URL, candidates[0].Size, nil
}

func collectMiyousheImages(post map[string]any, container map[string]any, contentImages, structuredImages, imageList []string, vodCover string) []string {
	sources := make([]string, 0, 32)
	sources = append(sources, miyousheURLList(post["images"])...)
	sources = append(sources, imageList...)
	sources = append(sources, contentImages...)
	sources = append(sources, structuredImages...)
	sources = append(sources, miyousheString(post, "cover"))
	sources = append(sources, vodCover)
	_ = container
	images := make([]string, 0, len(sources))
	seen := make(map[string]struct{}, len(sources))
	for _, raw := range sources {
		normalized := normalizeMiyousheMediaURL(raw)
		if normalized == "" {
			continue
		}
		if _, duplicate := seen[normalized]; duplicate {
			continue
		}
		seen[normalized] = struct{}{}
		images = append(images, normalized)
	}
	return images
}

func miyousheURLList(value any) []string {
	result := make([]string, 0, 12)
	switch typed := value.(type) {
	case string:
		result = append(result, typed)
	case map[string]any:
		result = append(result, miyousheString(typed, "url"))
	case []any:
		for _, child := range typed {
			switch item := child.(type) {
			case string:
				result = append(result, item)
			case map[string]any:
				result = append(result, miyousheString(item, "url"))
			}
		}
	}
	return result
}

func miyousheMap(value any, key string) map[string]any {
	object, _ := value.(map[string]any)
	if object == nil {
		return nil
	}
	child, _ := object[key].(map[string]any)
	return child
}

func miyousheMapFrom(value any) map[string]any {
	object, _ := value.(map[string]any)
	return object
}

func miyousheString(object map[string]any, key string) string {
	if object == nil {
		return ""
	}
	raw, _ := object[key].(string)
	return strings.TrimSpace(raw)
}

func miyousheInt(object map[string]any, key string) int64 {
	if object == nil {
		return 0
	}
	return miyousheAnyInt(object[key])
}

func firstMiyousheInt(object map[string]any, keys ...string) int64 {
	for _, key := range keys {
		if value := miyousheInt(object, key); value != 0 {
			return value
		}
	}
	return 0
}

func miyousheAnyInt(value any) int64 {
	switch typed := value.(type) {
	case json.Number:
		result, _ := typed.Int64()
		return result
	case float64:
		return int64(typed)
	case float32:
		return int64(typed)
	case int64:
		return typed
	case int:
		return int64(typed)
	case string:
		result, _ := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		return result
	default:
		return 0
	}
}

// cleanMiyousheText strips HTML tags/entities, control characters and repeated
// whitespace. It never truncates; callers choose their own budget.
func cleanMiyousheText(value string) string {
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

func truncateMiyousheText(value string, limit int) string {
	value = strings.TrimSpace(value)
	if limit <= 0 || utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	if limit == 1 {
		return "…"
	}
	return string(runes[:limit-1]) + "…"
}

func (m *miyousheClient) downloadImage(ctx context.Context, rawURL string) ([]byte, error) {
	if m == nil {
		return nil, errors.New("rconsole: Miyoushe client is unavailable")
	}
	if m.imageFetcher != nil {
		data, err := m.imageFetcher(ctx, rawURL)
		if err != nil {
			return nil, err
		}
		if len(data) > miyousheImageLimit {
			return nil, errors.New("rconsole: Miyoushe image exceeds 5 MiB")
		}
		return data, nil
	}
	if normalizeMiyousheMediaURL(rawURL) == "" {
		return nil, errors.New("rconsole: Miyoushe image host is not allowlisted")
	}
	requestCtx, cancel := context.WithTimeout(ctx, miyousheRequestTimeout)
	defer cancel()
	response, err := m.request(requestCtx, http.MethodGet, rawURL, "image/jpeg,image/png,image/webp,image/gif;q=0.9", false)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("rconsole: Miyoushe image status %d", response.StatusCode)
	}
	if response.ContentLength > miyousheImageLimit {
		return nil, errors.New("rconsole: Miyoushe image exceeds 5 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, miyousheImageLimit+1))
	if err != nil {
		return nil, errors.New("rconsole: Miyoushe image read failed")
	}
	if len(data) > miyousheImageLimit {
		return nil, errors.New("rconsole: Miyoushe image exceeds 5 MiB")
	}
	return data, nil
}

func (m *miyousheClient) openVideo(ctx context.Context, rawURL string) (io.ReadCloser, int64, error) {
	if m == nil {
		return nil, 0, errors.New("rconsole: Miyoushe client is unavailable")
	}
	if m.videoOpener != nil {
		return m.videoOpener(ctx, rawURL)
	}
	if normalizeMiyousheVideoURL(rawURL) == "" {
		return nil, 0, errors.New("rconsole: Miyoushe video host is not allowlisted")
	}
	response, err := m.request(ctx, http.MethodGet, rawURL, "video/mp4,video/*;q=0.8", false)
	if err != nil {
		return nil, 0, err
	}
	if response.StatusCode != http.StatusOK {
		_ = response.Body.Close()
		return nil, 0, fmt.Errorf("rconsole: Miyoushe video status %d", response.StatusCode)
	}
	return response.Body, response.ContentLength, nil
}

func (p *plugin) miyousheImage(ctx context.Context, rawURL string) ([]byte, error) {
	if p == nil || p.miyoushe == nil {
		return nil, errors.New("rconsole: Miyoushe client is unavailable")
	}
	return p.miyoushe.downloadImage(ctx, rawURL)
}

func (p *plugin) miyousheCoverDataURI(ctx context.Context, rawURL string) (string, int, int, error) {
	if strings.HasPrefix(rawURL, "data:image/") {
		if len(rawURL) > miyousheImageLimit {
			return "", 0, 0, errors.New("rconsole: inline Miyoushe cover exceeds limit")
		}
		width, height := decodeDataURIImageSize(rawURL)
		return rawURL, width, height, nil
	}
	data, err := p.miyousheImage(ctx, rawURL)
	if err != nil {
		return "", 0, 0, err
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", 0, 0, errors.New("rconsole: Miyoushe cover dimensions are unavailable")
	}
	uri, err := pluginkit.ImageDataURI(data, miyousheCoverMaxWidth)
	return uri, config.Width, config.Height, err
}

func (p *plugin) miyousheGalleryFrame(ctx context.Context, rawURL string) ([]byte, error) {
	data, err := p.miyousheImage(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	uri, err := pluginkit.ImageDataURI(data, miyousheGalleryMaxWidth)
	if err != nil {
		return nil, err
	}
	const prefix = "data:image/jpeg;base64,"
	if !strings.HasPrefix(uri, prefix) {
		return nil, errors.New("rconsole: Miyoushe image is not JPEG")
	}
	frame, err := base64.StdEncoding.DecodeString(uri[len(prefix):])
	if err != nil || len(frame) == 0 {
		return nil, errors.New("rconsole: Miyoushe image base64 is malformed")
	}
	return frame, nil
}

func downloadMiyousheVideoStream(ctx context.Context, opener MiyousheVideoOpener, tempDir, rawURL string, limit int64) (string, int64, error) {
	if opener == nil {
		return "", 0, errMiyousheVideoNoURL
	}
	if limit <= 0 || limit > miyousheVideoLimit {
		limit = miyousheVideoLimit
	}
	stream, reported, err := opener(ctx, rawURL)
	if err != nil {
		return "", 0, err
	}
	defer stream.Close()
	if reported > limit {
		return "", 0, errMiyousheVideoTooBig
	}
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		return "", 0, errors.New("rconsole: create Miyoushe temp directory")
	}
	file, err := os.CreateTemp(tempDir, "otonashi-mys-*.mp4")
	if err != nil {
		return "", 0, errors.New("rconsole: create Miyoushe temp file")
	}
	path := file.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = file.Close()
			_ = os.Remove(path)
		}
	}()
	written, copyErr := io.Copy(file, io.LimitReader(stream, limit+1))
	if copyErr != nil || written > limit {
		if written > limit {
			return "", 0, errMiyousheVideoTooBig
		}
		return "", 0, errors.New("rconsole: Miyoushe video download failed")
	}
	if written == 0 {
		return "", 0, errors.New("rconsole: Miyoushe video is empty")
	}
	if err := file.Close(); err != nil {
		return "", 0, errors.New("rconsole: close Miyoushe temp file")
	}
	if err := validateMP4(path); err != nil {
		return "", 0, err
	}
	cleanup = false
	return path, written, nil
}

func (p *plugin) miyousheDownloadVideo(ctx context.Context, rawURL string, limit int64) (string, int64, error) {
	var opener MiyousheVideoOpener
	if p.options.MiyousheVideoOpener != nil {
		opener = p.options.MiyousheVideoOpener
	} else if p.miyoushe != nil {
		opener = p.miyoushe.openVideo
	}
	return downloadMiyousheVideoStream(ctx, opener, p.tempDir, rawURL, limit)
}

// --- Card data and geometry -------------------------------------------------

const (
	mysCardPadding        = 14.0
	mysPaperPaddingX      = 22.0
	mysPaperPaddingTop    = 20.0
	mysPaperPaddingBottom = 20.0
	mysPaperBorder        = 2.0
	mysContentWidth       = 626.0
	mysHeroDefault        = float64(mediaCardCoverDefault)
	mysHeroMarginBottom   = 16.0
	mysTitleFontSize      = 25.0
	mysTitleLineHeight    = 33.0
	mysTitleMarginBottom  = 12.0
	mysMetaFontSize       = 12.0
	mysMetaPillHeight     = 28.0
	mysMetaPillPadding    = 24.0
	mysMetaPillMaxWidth   = mediaCardPillMaxWidth
	mysMetaGap            = 8.0
	mysMetaMarginBottom   = 13.0
	mysSummaryFontSize    = 13.5
	mysSummaryLineHeight  = 22.3
	mysSummaryMaxLines    = 4
	mysSummaryPaddingX    = 16.0
	mysSummaryPaddingY    = 30.0
	mysSummaryBorder      = 2.0
	mysStatsMarginTop     = 14.0
	mysStatsPanelHeight   = 146.0
	mysFooterMarginTop    = 16.0
	mysFooterHeight       = 34.0
)

type miyousheCardData struct {
	Title       string
	Author      string
	Source      string
	Media       string
	Published   string
	Summary     string
	Cover       template.URL
	CoverHeight int
	IsPortrait  bool
	HasCover    bool
	Likes       string
	Bookmarks   string
	Replies     string
	Views       string
	ThemeClass  string
	DesignCSS   template.CSS
	BrandFooter template.HTML
}

func buildMiyousheCardData(meta miyousheMeta) miyousheCardData {
	title := cleanMiyousheText(meta.Title)
	if title == "" {
		title = "米游社帖子"
	}
	author := cleanMiyousheText(meta.Author)
	if author == "" {
		author = "米游社用户"
	}
	summary := cleanMiyousheText(meta.Summary)
	if summary == "" {
		summary = "（暂无正文摘要）"
	}
	return miyousheCardData{
		Title: title, Author: author, Source: cleanMiyousheText(meta.Source),
		Media: miyousheMediaLabel(meta), Published: meta.PublishTime, Summary: summary,
		Cover: template.URL(meta.Cover), CoverHeight: mediaCardCoverDefault,
		HasCover: meta.Cover != "",
		Likes:    formatCount(meta.Stats.Likes), Bookmarks: formatCount(meta.Stats.Bookmarks),
		Replies: formatCount(meta.Stats.Replies), Views: formatCount(meta.Stats.Views),
		ThemeClass:  pluginkit.CardThemeClass(pluginkit.ThemeMediaLight),
		DesignCSS:   template.CSS(pluginkit.CardDesignCSS(pluginkit.ThemeMediaLight)),
		BrandFooter: template.HTML(pluginkit.BrandWatermarkHTML()),
	}
}

func miyousheMediaLabel(meta miyousheMeta) string {
	if meta.HasVideo {
		if meta.VideoSeconds > 0 {
			return "视频 · " + formatDuration(meta.VideoSeconds)
		}
		return "视频"
	}
	if count := len(meta.Images); count > 0 {
		return fmt.Sprintf("图文 · %d张", count)
	}
	return "文章"
}

// miyousheCardHeight measures the exact viewport. The formulas mirror the CSS
// below: adaptive cover, title clamp (2 lines with cover, 3 without), wrapped
// meta pills capped at 280 px, four summary lines, the 2x2 stat panel and a
// 34 px footer with symmetric 20 px paper padding.
func miyousheCardHeight(data miyousheCardData, hasCover bool) int {
	maxTitleLines := 3
	if hasCover {
		maxTitleLines = 2
	}
	titleLines := biliWrappedLines(data.Title, mysTitleFontSize, mysContentWidth, maxTitleLines)
	if titleLines <= 0 {
		titleLines = 1
	}
	summaryLines := biliWrappedLines(data.Summary, mysSummaryFontSize,
		mysContentWidth-2*mysSummaryPaddingX-mysSummaryBorder, mysSummaryMaxLines)
	if summaryLines <= 0 {
		summaryLines = 1
	}
	metaRows := miyousheMetaRowCount(data)
	height := 2*mysCardPadding + mysPaperPaddingTop + mysPaperPaddingBottom + mysPaperBorder
	if hasCover {
		coverHeight := float64(data.CoverHeight)
		if coverHeight <= 0 {
			coverHeight = mysHeroDefault
		}
		height += coverHeight + mysHeroMarginBottom
	}
	height += float64(titleLines)*mysTitleLineHeight + mysTitleMarginBottom
	height += float64(metaRows)*mysMetaPillHeight + float64(metaRows-1)*mysMetaGap + mysMetaMarginBottom
	height += float64(summaryLines)*mysSummaryLineHeight + mysSummaryPaddingY + mysSummaryBorder
	height += mysStatsMarginTop + mysStatsPanelHeight
	height += mysFooterMarginTop + mysFooterHeight
	return int(math.Ceil(height))
}

func miyousheMetaRowCount(data miyousheCardData) int {
	pills := []string{"作者 · " + data.Author}
	if data.Source != "" {
		pills = append(pills, data.Source)
	}
	if data.Media != "" {
		pills = append(pills, data.Media)
	}
	if data.Published != "" {
		pills = append(pills, data.Published+" 发布")
	}
	widths := mediaPillWidths(pills, mysMetaFontSize, mysMetaPillPadding, mysMetaPillMaxWidth)
	return mediaMetaRowCount(widths, mysContentWidth, mysMetaGap)
}

func (p *plugin) miyousheCardRenderer(renderer sdk.Renderer, height int) (*pluginkit.CardRenderer, error) {
	if renderer == nil {
		return nil, sdk.ErrRenderUnavailable
	}
	if p.miyousheTemplate == nil {
		return nil, errors.New("rconsole: Miyoushe card template is unavailable")
	}
	if height <= 0 {
		height = int(math.Ceil(2*mysCardPadding + mysPaperPaddingTop + mysPaperPaddingBottom + mysPaperBorder +
			float64(3)*mysTitleLineHeight + mysTitleMarginBottom +
			2*mysMetaPillHeight + mysMetaGap + mysMetaMarginBottom +
			float64(mysSummaryMaxLines)*mysSummaryLineHeight + mysSummaryPaddingY + mysSummaryBorder +
			mysStatsMarginTop + mysStatsPanelHeight + mysFooterMarginTop + mysFooterHeight))
	}
	return pluginkit.NewCardRendererFromTemplate(renderer, p.miyousheTemplate, pluginkit.CardOptions{
		Width: pluginkit.DefaultCardWidth, Height: height,
		Timeout: 12 * time.Second, WaitUntil: "load", WaitSelector: "#ready",
	})
}

func (p *plugin) renderMiyousheCard(ctx context.Context, store sdk.KVStore, renderer sdk.Renderer, account int64, meta miyousheMeta, fallback string) pluginkit.CardResult {
	result, _, _ := p.renderMiyousheCardWithMeta(ctx, store, renderer, account, meta, fallback)
	return result
}

func (p *plugin) renderMiyousheCardWithMeta(ctx context.Context, store sdk.KVStore, renderer sdk.Renderer, account int64, meta miyousheMeta, fallback string) (pluginkit.CardResult, cardPayloadMeta, bool) {
	if renderer == nil {
		return pluginkit.CardResult{Text: fallback, Err: sdk.ErrRenderUnavailable}, cardPayloadMeta{}, false
	}
	data := buildMiyousheCardData(meta)
	p.bindCardCache(store)
	cacheKey := fmt.Sprintf("rconsole:miyoushe:card:v2:%d:%s", account, meta.PostID)
	coverFailed := false
	var renderedFlag atomic.Bool
	payload, err := p.cardCache.LoadWithCachePolicy(ctx, cacheKey, func(loadCtx context.Context) ([]byte, error) {
		renderedFlag.Store(true)
		hasCover := data.HasCover
		if hasCover {
			coverCtx, coverCancel := context.WithTimeout(loadCtx, miyousheCoverTimeout)
			uri, imgW, imgH, coverErr := p.miyousheCoverDataURI(coverCtx, string(data.Cover))
			coverCancel()
			if coverErr != nil {
				coverFailed = true
				hasCover = false
				data.HasCover = false
				data.Cover = ""
				p.logger.Warn("rconsole Miyoushe cover failed", "account", account, "post", meta.PostID, "error", coverErr)
			} else {
				data.Cover = template.URL(uri)
				data.CoverHeight, data.IsPortrait = mediaCoverLayout(imgW, imgH)
			}
		}
		card, cardErr := p.miyousheCardRenderer(renderer, miyousheCardHeight(data, hasCover))
		if cardErr != nil {
			return nil, cardErr
		}
		rendered, renderErr := p.renderMiyousheCardPayload(loadCtx, card, data, fallback)
		if renderErr == nil {
			cacheRenderedCardWithTTL(loadCtx, store, cacheKey, rendered, !coverFailed, miyousheCardCacheTTL)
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

func (p *plugin) renderMiyousheCardPayload(ctx context.Context, card *pluginkit.CardRenderer, data miyousheCardData, fallback string) ([]byte, error) {
	result := card.Render(ctx, data, fallback)
	if !result.Image {
		if result.Err != nil {
			return nil, result.Err
		}
		return nil, errors.New("rconsole: Miyoushe card renderer returned text")
	}
	decoded, format, err := pluginkit.DecodeCardBytes(result.Segment)
	if err != nil {
		return nil, err
	}
	if len(decoded) > pluginkit.MaxCardBytes {
		return nil, errors.New("rconsole: rendered Miyoushe card exceeds the OneBot image budget")
	}
	return json.Marshal(cachedCard{Format: format, Data: decoded})
}

// --- Background media -------------------------------------------------------

type miyousheTiming struct {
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

type miyousheJob struct {
	sender   sdk.Sender
	outgoing sdk.Outgoing
	meta     miyousheMeta
	selfID   int64
	maxBytes int64
	prefetch *miyoushePrefetch
	timing   miyousheTiming
	cardSent <-chan struct{}
}

func (p *plugin) logMiyousheTiming(job miyousheJob, media string, mediaErr error) {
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
		"post_id", job.meta.PostID,
		"cache_hit", cacheHit,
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
		p.logger.Warn("rconsole Miyoushe timing", append(args, "error", mediaErr)...)
		return
	}
	p.logger.Info("rconsole Miyoushe timing", args...)
}

type miyousheMediaResult struct {
	images    [][]byte
	videoPath string
	videoSize int64
	err       error
}

type miyoushePrefetch struct {
	done        chan struct{}
	cancel      context.CancelFunc
	cleanupOnce sync.Once
	result      miyousheMediaResult
}

func (p *plugin) startMiyoushePrefetch(parent context.Context, meta miyousheMeta, maxBytes int64) *miyoushePrefetch {
	base := parent
	p.startMu.Lock()
	pluginCtx := p.ctx
	p.startMu.Unlock()
	if pluginCtx != nil {
		base = pluginCtx
	} else if parent != nil {
		base = context.WithoutCancel(parent)
	} else {
		base = context.Background()
	}
	prefetchCtx, cancel := context.WithTimeout(base, miyousheVideoTimeout)
	prefetch := &miyoushePrefetch{done: make(chan struct{}), cancel: cancel}
	p.workers.Add(1)
	go func() {
		defer p.workers.Done()
		defer cancel()
		defer close(prefetch.done)
		if p.miyoushe == nil {
			prefetch.result.err = errors.New("rconsole: Miyoushe client is unavailable")
			return
		}
		if meta.HasVideo {
			if strings.TrimSpace(meta.VideoURL) == "" {
				prefetch.result.err = errMiyousheVideoNoURL
				return
			}
			limit := maxBytes
			if limit <= 0 || limit > miyousheVideoLimit {
				limit = miyousheVideoLimit
			}
			path, size, err := p.miyousheDownloadVideo(prefetchCtx, meta.VideoURL, limit)
			prefetch.result.videoPath = path
			prefetch.result.videoSize = size
			prefetch.result.err = err
			return
		}
		urls := meta.Images
		if len(urls) > miyousheGalleryMaxImages {
			urls = urls[:miyousheGalleryMaxImages]
		}
		prefetch.result.images = p.miyousheGalleryImages(prefetchCtx, urls, 0, meta.PostID)
	}()
	return prefetch
}

func (p *miyoushePrefetch) wait(ctx context.Context) (miyousheMediaResult, error) {
	if p == nil {
		return miyousheMediaResult{}, errors.New("rconsole: Miyoushe prefetch is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-p.done:
		return p.result, nil
	case <-ctx.Done():
		return miyousheMediaResult{}, ctx.Err()
	}
}

func (p *miyoushePrefetch) abort() {
	if p == nil {
		return
	}
	p.cancel()
	<-p.done
	p.cleanup()
}

func (p *miyoushePrefetch) cleanup() {
	if p == nil {
		return
	}
	p.cleanupOnce.Do(func() {
		if p.result.videoPath != "" {
			_ = os.Remove(p.result.videoPath)
		}
	})
}

func buildMiyousheGalleryNodes(title string, frames [][]byte, selfID int64, now time.Time) []sdk.ForwardNode {
	if len(frames) == 0 {
		return nil
	}
	if selfID <= 0 {
		selfID = 1
	}
	displayTitle := cleanMiyousheText(title)
	if displayTitle == "" {
		displayTitle = "米游社图集"
	}
	nodes := make([]sdk.ForwardNode, 0, len(frames)+1)
	nodes = append(nodes, sdk.ForwardNode{
		Name: "OTONASHI", UserID: selfID, Time: now.Unix(),
		Content: []sdk.Segment{sdk.Text(fmt.Sprintf("【米游社图集】%s\n共 %d 张", displayTitle, len(frames)))},
	})
	for _, frame := range frames {
		nodes = append(nodes, sdk.ForwardNode{
			Name: "MIYOUSHE · RCONSOLE", UserID: selfID, Time: now.Unix(),
			Content: []sdk.Segment{sdk.ImageJPEG(frame)},
		})
	}
	return nodes
}

func (p *plugin) enqueueMiyoushe(job miyousheJob) bool {
	p.startMu.Lock()
	ctx := p.ctx
	p.startMu.Unlock()
	if ctx == nil || ctx.Err() != nil {
		return false
	}
	select {
	case p.miyousheJobs <- job:
		return true
	case <-ctx.Done():
		return false
	default:
		return false
	}
}

func (p *plugin) waitMiyousheCard(ctx context.Context, job miyousheJob, cleanupOnCancel bool) bool {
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

func (p *plugin) deliverMiyoushe(parent context.Context, job miyousheJob) {
	if parent == nil || parent.Err() != nil {
		if job.prefetch != nil {
			job.prefetch.abort()
		}
		return
	}
	if job.meta.HasVideo {
		if strings.TrimSpace(job.meta.VideoURL) == "" {
			p.miyousheNotice(parent, job, "未取得可用视频直链或视频超过体积上限，已保留简介卡与原链接。")
			p.logMiyousheTiming(job, "video", errMiyousheVideoNoURL)
			return
		}
		if job.prefetch != nil {
			result, err := job.prefetch.wait(parent)
			if err != nil {
				job.prefetch.abort()
				p.logMiyousheTiming(job, "video", err)
				return
			}
			if !p.waitMiyousheCard(parent, job, true) {
				p.logMiyousheTiming(job, "video", parent.Err())
				return
			}
			if result.err != nil {
				p.miyousheVideoFailure(parent, job, result.videoSize, result.err)
				p.logMiyousheTiming(job, "video", result.err)
				return
			}
			_ = p.deliverMiyousheVideoFile(parent, job, result.videoPath, result.videoSize)
			p.logMiyousheTiming(job, "video", nil)
			return
		}
		p.deliverMiyousheVideo(parent, job)
		return
	}
	if len(job.meta.Images) > 1 {
		if job.prefetch != nil {
			result, err := job.prefetch.wait(parent)
			if err != nil {
				job.prefetch.abort()
				p.logMiyousheTiming(job, "gallery", err)
				return
			}
			if !p.waitMiyousheCard(parent, job, true) {
				p.logMiyousheTiming(job, "gallery", parent.Err())
				return
			}
			sendErr := p.deliverMiyousheGalleryImages(parent, job.sender, job.outgoing, job.meta.Title, result.images, job.selfID, job.meta.PostID)
			p.logMiyousheTiming(job, "gallery", sendErr)
			return
		}
		urls := job.meta.Images
		if len(urls) > miyousheGalleryMaxImages {
			urls = urls[:miyousheGalleryMaxImages]
		}
		p.deliverMiyousheGallery(parent, job, urls)
	}
}

func (p *plugin) miyousheGalleryImages(parent context.Context, urls []string, accountID int64, postID string) [][]byte {
	if len(urls) == 0 {
		return nil
	}
	frames := make([][]byte, len(urls))
	semaphore := make(chan struct{}, miyousheGalleryWorkers)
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
			imageCtx, cancel := context.WithTimeout(parent, miyousheRequestTimeout)
			frame, err := p.miyousheGalleryFrame(imageCtx, rawURL)
			cancel()
			if err != nil {
				p.logger.Warn("rconsole Miyoushe gallery image failed", "account", accountID, "post", postID, "index", index, "error", err)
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

func (p *plugin) deliverMiyousheGallery(parent context.Context, job miyousheJob, urls []string) {
	if len(urls) == 0 {
		return
	}
	validFrames := p.miyousheGalleryImages(parent, urls, job.outgoing.AccountID, job.meta.PostID)
	if len(validFrames) > 0 && len(validFrames) < len(urls) {
		p.logger.Warn("rconsole Miyoushe gallery partially downloaded", "account", job.outgoing.AccountID, "post", job.meta.PostID,
			"valid", len(validFrames), "requested", len(urls))
	}
	_ = p.deliverMiyousheGalleryImages(parent, job.sender, job.outgoing, job.meta.Title, validFrames, job.selfID, job.meta.PostID)
}

func (p *plugin) deliverMiyousheGalleryImages(parent context.Context, sender sdk.Sender, outgoing sdk.Outgoing, title string, frames [][]byte, selfID int64, postID string) error {
	if len(frames) == 0 {
		p.logger.Warn("rconsole Miyoushe gallery has no valid images", "account", outgoing.AccountID, "post", postID)
		return errors.New("rconsole: Miyoushe gallery has no valid images")
	}
	forwarder, ok := sender.(sdk.ForwardSender)
	if !ok {
		p.logger.Warn("rconsole Miyoushe gallery forward unsupported", "account", outgoing.AccountID, "post", postID)
		return errors.New("rconsole: Miyoushe gallery forward unsupported")
	}
	msg := outgoing
	msg.Message = []sdk.Segment{sdk.Forward(buildMiyousheGalleryNodes(title, frames, selfID, p.now())...)}
	if _, err := forwarder.SendForwardMessage(parent, msg); err != nil {
		p.logger.Warn("rconsole Miyoushe gallery forward failed", "account", outgoing.AccountID, "post", postID, "error", err)
		return err
	}
	return nil
}

func (p *plugin) deliverMiyousheVideo(parent context.Context, job miyousheJob) {
	if job.sender == nil || strings.TrimSpace(job.meta.VideoURL) == "" {
		return
	}
	limit := job.maxBytes
	if limit <= 0 || limit > miyousheVideoLimit {
		limit = miyousheVideoLimit
	}
	ctx, cancel := context.WithTimeout(parent, miyousheVideoTimeout)
	defer cancel()
	path, size, err := p.miyousheDownloadVideo(ctx, job.meta.VideoURL, limit)
	if err != nil {
		if ctx.Err() == nil {
			p.miyousheVideoFailure(parent, job, size, err)
		}
		return
	}
	_ = p.deliverMiyousheVideoFile(ctx, job, path, size)
}

func (p *plugin) deliverMiyousheVideoFile(ctx context.Context, job miyousheJob, path string, size int64) error {
	defer os.Remove(path)
	if job.sender == nil {
		return errors.New("rconsole: Miyoushe video sender is missing")
	}
	segment, err := sdk.VideoFile(path)
	if err != nil {
		p.miyousheNotice(ctx, job, "视频文件校验失败，已保留简介卡与原链接。")
		return err
	}
	msg := job.outgoing
	msg.Message = []sdk.Segment{segment}
	if _, err := job.sender.SendMessage(ctx, msg); err != nil {
		if ctx.Err() == nil {
			p.logger.Warn("rconsole Miyoushe video send failed", "account", job.outgoing.AccountID, "post", job.meta.PostID, "error", err)
		}
		p.miyousheNotice(ctx, job, "视频发送失败，已保留简介卡与原链接。")
		return err
	}
	p.logger.Info("rconsole Miyoushe video sent", "account", job.outgoing.AccountID, "post", job.meta.PostID, "bytes", size)
	return nil
}

func (p *plugin) miyousheVideoFailure(ctx context.Context, job miyousheJob, size int64, err error) {
	switch {
	case errors.Is(err, errMiyousheVideoTooBig):
		p.miyousheNotice(ctx, job, "视频超过体积上限，已保留简介卡与原链接。")
	case errors.Is(err, errMiyousheVideoNoURL):
		p.miyousheNotice(ctx, job, "未取得可用视频直链，已保留简介卡与原链接。")
	default:
		p.miyousheNotice(ctx, job, "视频下载失败，已保留简介卡与原链接。")
	}
	p.logger.Warn("rconsole Miyoushe video download failed", "account", job.outgoing.AccountID, "post", job.meta.PostID, "bytes", size, "error", err)
}

func (p *plugin) miyousheNotice(ctx context.Context, job miyousheJob, text string) {
	if ctx == nil || ctx.Err() != nil {
		return
	}
	message := "【米游社】" + text
	if job.meta.URL != "" {
		message += "\n" + job.meta.URL
	}
	outgoing := job.outgoing
	outgoing.Message = []sdk.Segment{sdk.Text(message)}
	if _, err := job.sender.SendMessage(ctx, outgoing); err != nil {
		p.logger.Warn("rconsole Miyoushe notice failed", "account", job.outgoing.AccountID, "post", job.meta.PostID, "error", err)
	}
}

func miyousheFallback(meta miyousheMeta) string {
	source := strings.TrimSpace(meta.Source)
	if source == "" {
		source = "米游社"
	}
	lines := []string{
		"【米游社】" + meta.Title,
		"作者：" + firstNonEmpty(meta.Author, "米游社用户") + " · " + source + " · " + miyousheMediaLabel(meta),
	}
	if meta.PublishTime != "" {
		lines = append(lines, "发布："+meta.PublishTime)
	}
	lines = append(lines, fmt.Sprintf("点赞 %s · 收藏 %s · 评论 %s · 浏览 %s",
		formatCount(meta.Stats.Likes), formatCount(meta.Stats.Bookmarks),
		formatCount(meta.Stats.Replies), formatCount(meta.Stats.Views)))
	lines = append(lines, meta.Summary)
	lines = append(lines, "链接："+meta.URL)
	return strings.Join(lines, "\n")
}

func miyousheFailureText(ref miyousheRef, err error) string {
	link := ref.URL
	if link == "" {
		link = canonicalMiyousheURL(ref.GameHint, ref.PostID)
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "米游社帖子解析超时，已保留原链接：\n" + link
	default:
		return "米游社帖子解析失败，已保留原链接：\n" + link
	}
}

// handleMiyousheMessage is the single entry for text links and QQ json cards.
// It follows the Xiaohongshu pipeline: one metadata call, an inline card reply,
// then a background gallery or video job that never blocks the card.
func (p *plugin) handleMiyousheMessage(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil || c.Sender == nil || p.miyoushe == nil {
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
	refs := parseMiyousheRefsFromSegments(event.Message)
	if len(refs) == 0 {
		return sdk.Next, nil
	}
	if rconsoleYields(c, event) {
		return sdk.Next, nil
	}
	if !p.allowCooldown(cooldownKey(c) + ":mys") {
		return sdk.Stop, nil
	}
	ref := refs[0]
	account := accountID(c)
	started := time.Now()
	timing := miyousheTiming{started: started}
	job := miyousheJob{
		sender: c.Sender, outgoing: outgoingFor(event, account, nil),
		meta: miyousheMeta{PostID: ref.PostID, URL: ref.URL}, selfID: event.SelfID, timing: timing,
	}
	p.miyoushe.bindStore(c.Store)

	metaStarted := time.Now()
	metadataCtx, cancel := context.WithTimeout(ctx, miyousheAPITimeout)
	meta, metaCacheHit, err := p.miyoushe.metadata(metadataCtx, account, ref)
	cancel()
	timing.metaMS = time.Since(metaStarted).Milliseconds()
	job.timing = timing
	if err != nil {
		p.logMiyousheTiming(job, "none", err)
		p.logger.Warn("rconsole Miyoushe metadata failed", "account", account, "post", ref.PostID, "error", err)
		if _, sendErr := c.Reply(ctx, sdk.Text(miyousheFailureText(ref, err))); sendErr != nil {
			return sdk.Stop, sendErr
		}
		return sdk.Stop, nil
	}
	if metaCacheHit {
		timing.cacheHit = "meta"
	}
	job.meta = meta
	fallback := miyousheFallback(meta)

	maxBytes := int64(miyousheVideoLimit)
	if configured := config.MaxVideoMB << 20; configured > 0 && configured < maxBytes {
		maxBytes = configured
	}
	if meta.HasVideo {
		selectedURL, selectedSize, selectionErr := selectMiyousheVideoURL(meta.Resolutions, maxBytes)
		if selectionErr == nil {
			meta.VideoURL = selectedURL
			meta.VideoSize = selectedSize
		} else {
			meta.VideoURL = ""
			meta.VideoSize = 0
		}
		job.meta = meta
		fallback = miyousheFallback(meta)
	}
	isGallery := !meta.HasVideo && len(meta.Images) > 1
	isVideo := meta.HasVideo && config.SendVideo
	needsMedia := isGallery || isVideo

	var prefetch *miyoushePrefetch
	cardSent := make(chan struct{})
	if needsMedia && (isGallery || meta.VideoURL != "") {
		timing.mediaStart = time.Now()
		prefetch = p.startMiyoushePrefetch(ctx, meta, maxBytes)
	}

	renderStarted := time.Now()
	result, cardMeta, cardCacheHit := p.renderMiyousheCardWithMeta(ctx, c.Store, c.Render, account, meta, fallback)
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
		replyErr = fmt.Errorf("rconsole: send Miyoushe card: %w", err)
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
		p.logMiyousheTiming(job, "none", replyErr)
		return sdk.Stop, replyErr
	}
	close(cardSent)
	if needsMedia {
		if !p.enqueueMiyoushe(job) {
			if prefetch != nil {
				prefetch.abort()
			}
			queueErr := errors.New("rconsole: Miyoushe media queue full or stopped")
			p.logMiyousheTiming(job, "queue_full", queueErr)
			p.logger.Warn("rconsole Miyoushe media queue full or stopped", "account", account, "post", meta.PostID)
		}
		return sdk.Stop, nil
	}
	p.logMiyousheTiming(job, "none", nil)
	return sdk.Stop, nil
}
