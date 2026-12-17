package rconsole

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"image"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	xhhAPIResponseLimit = 2 << 10 << 10
	xhhImageLimit       = 5 << 10 << 10
	xhhAPITimeout       = 8 * time.Second
	xhhImageTimeout     = 8 * time.Second
	xhhMetadataCacheTTL = 10 * time.Minute
	xhhSummaryLimit     = 160
	xhhCoverMaxWidth    = 640
	xhhGalleryMaxWidth  = 1280
	xhhGalleryMaxImages = 9
	xhhGalleryWorkers   = 3

	xhhUserAgent = "Mozilla/5.0 (Linux; Android 13; Pixel 7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36"
	xhhSalt      = "AB45STUVWZEFGJ6CH01D237IXYPQRKLMN89"
)

var (
	xhhImageTagPattern = regexp.MustCompile(`(?is)<img\b[^>]*\b(?:data-original|data-src|src)\s*=\s*(?:"([^"]+)"|'([^']+)')`)
	xhhBreakPattern    = regexp.MustCompile(`(?i)<br\s*/?>`)
	xhhBlockEndPattern = regexp.MustCompile(`(?i)</(p|div|li|h[1-6]|tr|section|article)>`)
	xhhAnyTagPattern   = regexp.MustCompile(`(?s)<[^>]*>`)
)

// XHHImageFetcher is an optional test seam. Production uses the validated
// APIClient downloader; tests can serve tiny local images without weakening the
// host allowlist for real traffic.
type XHHImageFetcher func(context.Context, string) ([]byte, error)

type xhhStats struct {
	Likes     int64 `json:"likes"`
	Comments  int64 `json:"comments"`
	Favorites int64 `json:"favorites"`
}

type xhhMeta struct {
	LinkID      string            `json:"link_id"`
	Title       string            `json:"title"`
	Author      string            `json:"author"`
	Topic       string            `json:"topic,omitempty"`
	GameName    string            `json:"game_name,omitempty"`
	PublishTime string            `json:"publish_time"`
	Summary     string            `json:"summary"`
	URL         string            `json:"url"`
	Cover       string            `json:"cover,omitempty"`
	Images      []string          `json:"images,omitempty"`
	EmojiMap    map[string]string `json:"emoji_map,omitempty"`
	Stats       xhhStats          `json:"stats"`
}

type xhhClient struct {
	http    *http.Client
	apiBase *url.URL
	now     func() time.Time

	storeOnce       sync.Once
	metadataCache   *pluginkit.Loader
	emojiCache      *pluginkit.Loader
	emojiCatalogURL string
}

type xhhTreeEnvelope struct {
	Status string         `json:"status"`
	Msg    string         `json:"msg"`
	Result map[string]any `json:"result"`
	Link   map[string]any `json:"link"`
}

func newXhhClient(client *http.Client, apiBase string, now func() time.Time) (*xhhClient, error) {
	if client == nil {
		client = pluginkit.HTTPClient()
	}
	if now == nil {
		now = time.Now
	}
	parsed, err := url.Parse(apiBase)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, errors.New("rconsole: invalid Heybox API base")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return &xhhClient{http: client, apiBase: parsed, now: now}, nil
}

func (x *xhhClient) bindStore(store sdk.KVStore) {
	x.storeOnce.Do(func() {
		x.metadataCache = pluginkit.NewLoader(store, xhhMetadataCacheTTL)
		x.emojiCache = pluginkit.NewLoader(store, xhhEmojiCatalogTTL)
	})
}

func (x *xhhClient) metadata(ctx context.Context, accountID int64, ref xhhRef) (xhhMeta, error) {
	if ref.ID == "" {
		return xhhMeta{}, errors.New("rconsole: Heybox link id is required")
	}
	if x.metadataCache == nil {
		return xhhMeta{}, errors.New("rconsole: Heybox cache is not bound to storage")
	}
	key := fmt.Sprintf("rconsole:xhh:meta:v2:%d:%s", accountID, ref.ID)
	raw, err := x.metadataCache.LoadWithCachePolicy(ctx, key, func(loadCtx context.Context) ([]byte, error) {
		meta, err := x.fetchTree(loadCtx, ref)
		if err != nil {
			return nil, err
		}
		return json.Marshal(meta)
	}, func([]byte) bool { return true })
	if err != nil {
		return xhhMeta{}, err
	}
	var meta xhhMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return xhhMeta{}, errors.New("rconsole: cached Heybox metadata is malformed")
	}
	if meta.LinkID != ref.ID || meta.URL == "" {
		meta.LinkID = ref.ID
		meta.URL = ref.URL
	}
	return meta, nil
}

func (x *xhhClient) fetchTree(ctx context.Context, ref xhhRef) (xhhMeta, error) {
	requestURL := *x.apiBase
	requestURL.Path = strings.TrimRight(x.apiBase.Path, "/") + "/bbs/app/link/tree"
	requestURL.RawQuery = xhhQuery(ref.ID, x.now())
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL.String(), nil)
	if err != nil {
		return xhhMeta{}, errors.New("rconsole: build Heybox request")
	}
	request.Header.Set("Accept", "application/json, text/plain, */*")
	request.Header.Set("User-Agent", xhhUserAgent)
	request.Header.Set("Referer", "https://www.xiaoheihe.cn/")
	response, err := x.http.Do(request)
	if err != nil {
		return xhhMeta{}, fmt.Errorf("rconsole: Heybox request failed: %s", requestFailureReason(err))
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return xhhMeta{}, fmt.Errorf("rconsole: Heybox http status %d", response.StatusCode)
	}
	if response.ContentLength > xhhAPIResponseLimit {
		return xhhMeta{}, errors.New("rconsole: Heybox response exceeds limit")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, xhhAPIResponseLimit+1))
	if err != nil {
		return xhhMeta{}, errors.New("rconsole: Heybox read failed")
	}
	if len(data) > xhhAPIResponseLimit {
		return xhhMeta{}, errors.New("rconsole: Heybox response exceeds limit")
	}
	var envelope xhhTreeEnvelope
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&envelope); err != nil {
		return xhhMeta{}, errors.New("rconsole: Heybox response is malformed")
	}
	if envelope.Status != "ok" {
		return xhhMeta{}, errors.New("rconsole: Heybox api returned a non-ok status")
	}
	link := envelope.Link
	if envelope.Result != nil {
		if candidate, ok := envelope.Result["link"].(map[string]any); ok {
			link = candidate
		}
	}
	if link == nil {
		return xhhMeta{}, errors.New("rconsole: Heybox link is missing")
	}
	return buildXhhMeta(ref, link, envelope.Result), nil
}

func buildXhhMeta(ref xhhRef, link map[string]any, roots ...map[string]any) xhhMeta {
	rawText := xhhString(link, "text")
	textSummary, textImages := parseXhhRichText(rawText)
	rawDescription := xhhString(link, "description")
	summary := textSummary
	if summary == "" {
		summary = cleanXhhText(rawDescription)
	}
	summary = truncateXhhText(summary, xhhSummaryLimit)
	title := cleanXhhText(xhhString(link, "title"))
	if title == "" {
		title = "小黑盒帖子"
	}
	author := cleanXhhText(xhhStringMap(link, "user", "username"))
	if author == "" {
		author = "匿名盒友"
	}
	topic := firstXhhTagName(link, "topics")
	if topic == "" {
		topic = firstXhhTagName(link, "hashtags")
	}
	gameName := firstXhhTagName(link, "content_tags")
	if topic == "" {
		topic = gameName
	}
	published := "日期未公开"
	if created := xhhInt(link, "create_at", "created_at"); created > 0 {
		published = time.Unix(created, 0).In(time.Local).Format("2006.01.02")
	}
	images := xhhImages(link, textImages)
	cover := normalizeXhhImageURL(xhhString(link, "thumb", "video_thumb", "cover", "image"))
	if cover == "" && len(images) > 0 {
		cover = images[0]
	}
	emojiMap := xhhPostEmojiMap(summary, link, roots, rawText, rawDescription)
	return xhhMeta{
		LinkID: ref.ID, Title: title, Author: author, Topic: topic, GameName: gameName,
		PublishTime: published, Summary: summary, URL: ref.URL,
		Cover: cover, Images: images, EmojiMap: emojiMap,
		Stats: xhhStats{
			Likes:     xhhPositiveInt(link, "link_award_num", "award_num", "like_num", "up_num", "up", "like_count", "likes"),
			Comments:  xhhInt(link, "comment_num", "comment_count", "comments"),
			Favorites: xhhInt(link, "favour_count", "fav_num", "favorite_num", "collect_num", "favorites"),
		},
	}
}

func xhhQuery(linkID string, now time.Time) string {
	timestamp := now.Unix()
	nonce := xhhNonce()
	values := url.Values{
		"link_id":       {linkID},
		"limit":         {"20"},
		"is_first":      {"1"},
		"page":          {"1"},
		"index":         {"1"},
		"owner_only":    {"0"},
		"version":       {"999.0.4"},
		"_time":         {strconv.FormatInt(timestamp, 10)},
		"nonce":         {nonce},
		"hkey":          {xhhHkey("/bbs/app/link/tree", timestamp, nonce)},
		"os_type":       {"web"},
		"app":           {"heybox"},
		"client_type":   {"web"},
		"web_version":   {"2.5"},
		"x_client_type": {"web"},
		"x_app":         {"heybox_website"},
		"x_os_type":     {"Windows"},
		"device_info":   {"Chrome"},
	}
	encoded := values.Encode()
	// link/tree expects a bare h_src marker immediately before link_id.
	return strings.Replace(encoded, "&link_id=", "&h_src&link_id=", 1)
}

func xhhNonce() string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return strings.ToUpper(hex.EncodeToString([]byte(strconv.FormatInt(time.Now().UnixNano(), 10))))
	}
	return strings.ToUpper(hex.EncodeToString(buffer))
}

func xhhHkey(path string, timestamp int64, nonce string) string {
	normalizedPath := xhhNormalizePath(path)
	stem := xhhInterleave([]string{
		xhhProject(strconv.FormatInt(timestamp+1, 10), xhhSalt[:len(xhhSalt)-2]),
		xhhProject(normalizedPath, xhhSalt),
		xhhProject(nonce, xhhSalt),
	})
	if len(stem) > 20 {
		stem = stem[:20]
	}
	hash := md5Hex(stem)
	tail := []int{int(hash[len(hash)-6]), int(hash[len(hash)-5]), int(hash[len(hash)-4]), int(hash[len(hash)-3]), int(hash[len(hash)-2]), int(hash[len(hash)-1])}
	mixed := xhhMixColumns(tail[0], tail[1], tail[2], tail[3])
	checksum := (mixed[0] + mixed[1] + mixed[2] + mixed[3] + tail[4] + tail[5]) % 100
	return xhhProject(hash[:5], xhhSalt[:len(xhhSalt)-4]) + fmt.Sprintf("%02d", checksum)
}

func xhhNormalizePath(path string) string {
	segments := strings.Split(path, "/")
	parts := make([]string, 0, len(segments))
	for _, segment := range segments {
		if segment != "" {
			parts = append(parts, segment)
		}
	}
	return "/" + strings.Join(parts, "/") + "/"
}

func xhhProject(value, table string) string {
	var builder strings.Builder
	for index := 0; index < len(value); index++ {
		builder.WriteByte(table[int(value[index])%len(table)])
	}
	return builder.String()
}

func xhhInterleave(parts []string) string {
	maxLength := 0
	for _, part := range parts {
		if len(part) > maxLength {
			maxLength = len(part)
		}
	}
	var builder strings.Builder
	for index := 0; index < maxLength; index++ {
		for _, part := range parts {
			if index < len(part) {
				builder.WriteByte(part[index])
			}
		}
	}
	return builder.String()
}

func md5Hex(value string) string {
	sum := md5.Sum([]byte(value))
	return hex.EncodeToString(sum[:])
}

func xhhXtime(value int) int {
	if value&0x80 != 0 {
		return ((value << 1) ^ 0x1b) & 0xff
	}
	return (value << 1) & 0xff
}

func xhhQ(value int) int { return xhhXtime(value) ^ value }

func xhhR(value int) int { return xhhQ(xhhXtime(value)) }

func xhhY(value int) int { return xhhR(xhhQ(xhhXtime(value))) }

func xhhG(value int) int { return xhhY(value) ^ xhhR(value) ^ xhhQ(value) }

func xhhMixColumns(a, b, c, d int) [4]int {
	return [4]int{
		xhhG(a) ^ xhhY(b) ^ xhhR(c) ^ xhhQ(d),
		xhhQ(a) ^ xhhG(b) ^ xhhY(c) ^ xhhR(d),
		xhhR(a) ^ xhhQ(b) ^ xhhG(c) ^ xhhY(d),
		xhhY(a) ^ xhhR(b) ^ xhhQ(c) ^ xhhG(d),
	}
}

// parseXhhRichText flattens Heybox's JSON segment array or raw HTML into a
// plain-text summary plus verified image URLs. The JSON format is
// [{type:"html",text:"<p>..."},{type:"img",url:"..."}].
func parseXhhRichText(raw string) (string, []string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	var images []string
	var parts []string
	if strings.HasPrefix(raw, "[") {
		var segments []map[string]any
		if err := json.Unmarshal([]byte(raw), &segments); err == nil {
			for _, segment := range segments {
				kind, _ := segment["type"].(string)
				if kind == "img" {
					if imageURL, ok := segment["url"].(string); ok {
						if normalized := normalizeXhhImageURL(imageURL); normalized != "" {
							images = append(images, normalized)
						}
					}
					continue
				}
				text, _ := segment["text"].(string)
				if text == "" {
					continue
				}
				if cleaned := cleanXhhText(text); cleaned != "" {
					parts = append(parts, cleaned)
				}
				images = append(images, xhhContentImageURLs(text)...)
			}
			return cleanXhhText(strings.Join(parts, " ")), dedupeXhhImages(images)
		}
	}
	text := cleanXhhText(raw)
	images = append(images, xhhContentImageURLs(raw)...)
	return text, dedupeXhhImages(images)
}

func xhhHTMLImageURLs(raw string) []string {
	matches := xhhImageTagPattern.FindAllStringSubmatch(raw, -1)
	images := make([]string, 0, len(matches))
	for _, match := range matches {
		candidate := match[1]
		if candidate == "" {
			candidate = match[2]
		}
		if normalized := normalizeXhhImageURL(candidate); normalized != "" {
			images = append(images, normalized)
		}
	}
	return images
}

func cleanXhhText(raw string) string {
	raw = strings.ReplaceAll(raw, `\/`, "/")
	raw = xhhEmojiText(raw)
	raw = xhhBreakPattern.ReplaceAllString(raw, " ")
	raw = xhhBlockEndPattern.ReplaceAllString(raw, " ")
	raw = xhhAnyTagPattern.ReplaceAllString(raw, "")
	raw = html.UnescapeString(raw)
	raw = strings.ReplaceAll(raw, "\u00a0", " ")
	raw = strings.ReplaceAll(raw, "\u200b", "")
	var builder strings.Builder
	pendingSpace := false
	for _, character := range raw {
		if unicode.IsSpace(character) {
			pendingSpace = true
			continue
		}
		if pendingSpace && builder.Len() > 0 {
			builder.WriteByte(' ')
		}
		builder.WriteRune(character)
		pendingSpace = false
	}
	return strings.TrimSpace(builder.String())
}

// truncateXhhText applies a token-aware budget: every complete Heybox emoji
// placeholder such as [cube_笑cry] consumes one visual character and is never
// split between '[' and ']'. Ordinary text still truncates by rune.
func truncateXhhText(value string, limit int) string {
	if limit <= 0 {
		return value
	}
	tokens := xhhTokenizeEmojiText(value)
	total := 0
	for _, token := range tokens {
		if token.Emoji {
			total++
		} else {
			total += utf8.RuneCountInString(token.Text)
		}
	}
	if total <= limit {
		return value
	}
	var builder strings.Builder
	remaining := limit
	for _, token := range tokens {
		if token.Emoji {
			if remaining < 1 {
				break
			}
			builder.WriteString(token.Label)
			remaining--
			continue
		}
		runes := []rune(token.Text)
		if len(runes) <= remaining {
			builder.WriteString(token.Text)
			remaining -= len(runes)
			continue
		}
		builder.WriteString(string(runes[:remaining]))
		remaining = 0
		break
	}
	return strings.TrimSpace(builder.String()) + "…"
}

func xhhImages(link map[string]any, extra []string) []string {
	images := make([]string, 0, len(extra)+8)
	for _, key := range []string{"imgs", "images"} {
		for _, entry := range xhhSlice(link, key) {
			value, ok := entry.(string)
			if !ok {
				if object, objectOK := entry.(map[string]any); objectOK {
					value, _ = object["url"].(string)
				}
			}
			if normalized := normalizeXhhImageURL(value); normalized != "" {
				images = append(images, normalized)
			}
		}
	}
	images = append(images, extra...)
	return dedupeXhhImages(images)
}

func dedupeXhhImages(images []string) []string {
	if len(images) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(images))
	result := make([]string, 0, len(images))
	for _, image := range images {
		if image == "" {
			continue
		}
		if _, duplicate := seen[image]; duplicate {
			continue
		}
		seen[image] = struct{}{}
		result = append(result, image)
	}
	return result
}

func xhhString(object map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := object[key].(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func xhhStringMap(object map[string]any, key, field string) string {
	nested, ok := object[key].(map[string]any)
	if !ok {
		return ""
	}
	value, _ := nested[field].(string)
	return value
}

func xhhInt(object map[string]any, keys ...string) int64 {
	for _, key := range keys {
		value, exists := object[key]
		if !exists {
			continue
		}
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
			if parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64); err == nil {
				return max(parsed, 0)
			}
		}
	}
	return 0
}

// xhhPositiveInt follows the same parsing rules as xhhInt but skips keys whose
// value is zero or unparseable. Heybox exposes several overlapping counters
// (link_award_num, award_num, up, ...); an empty legacy field must not hide the
// real count in a later key.
func xhhPositiveInt(object map[string]any, keys ...string) int64 {
	for _, key := range keys {
		if value := xhhInt(object, key); value > 0 {
			return value
		}
	}
	return 0
}

func xhhSlice(object map[string]any, key string) []any {
	value, ok := object[key].([]any)
	if !ok {
		return nil
	}
	return value
}

func firstXhhTagName(object map[string]any, key string) string {
	for _, entry := range xhhSlice(object, key) {
		switch typed := entry.(type) {
		case string:
			if name := cleanXhhText(typed); name != "" {
				return name
			}
		case map[string]any:
			name, _ := typed["name"].(string)
			if name == "" {
				name, _ = typed["text"].(string)
			}
			if cleaned := cleanXhhText(name); cleaned != "" {
				return cleaned
			}
		}
	}
	return ""
}

// xhhImage downloads one official image with a hard 5 MiB body cap. The host
// allowlist is checked before any request is built; the shared pluginkit
// decoder then enforces format and pixel limits.
func (p *plugin) xhhImage(ctx context.Context, rawURL string) ([]byte, error) {
	if p.options.XHHImageFetcher != nil {
		return p.options.XHHImageFetcher(ctx, rawURL)
	}
	if !isAllowedXhhImageURL(rawURL) {
		return nil, errors.New("rconsole: Heybox image host is not allowed")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New("rconsole: build Heybox image request")
	}
	request.Header.Set("Accept", "image/jpeg,image/png,image/webp,image/gif;q=0.9")
	request.Header.Set("User-Agent", xhhUserAgent)
	request.Header.Set("Referer", "https://www.xiaoheihe.cn/")
	response, err := p.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("rconsole: Heybox image request failed: %s", requestFailureReason(err))
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("rconsole: Heybox image http status %d", response.StatusCode)
	}
	if response.ContentLength > xhhImageLimit {
		return nil, errors.New("rconsole: Heybox image content length exceeds limit")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, xhhImageLimit+1))
	if err != nil {
		return nil, errors.New("rconsole: Heybox image read failed")
	}
	if len(data) > xhhImageLimit {
		return nil, errors.New("rconsole: Heybox image exceeds limit")
	}
	if len(data) == 0 {
		return nil, errors.New("rconsole: Heybox image is empty")
	}
	return data, nil
}

func (p *plugin) xhhCoverDataURI(ctx context.Context, rawURL string) (string, error) {
	uri, _, _, err := p.xhhCoverDataURIWithSize(ctx, rawURL)
	return uri, err
}

// xhhCoverDataURIWithSize mirrors xhhCoverDataURI and also reports the decoded
// source dimensions so the template can switch portrait covers to the blurred
// backdrop + contained foreground layout.
func (p *plugin) xhhCoverDataURIWithSize(ctx context.Context, rawURL string) (string, int, int, error) {
	if strings.HasPrefix(rawURL, "data:image/") {
		if len(rawURL) > xhhImageLimit {
			return "", 0, 0, errors.New("rconsole: inline cover exceeds limit")
		}
		return rawURL, 0, 0, nil
	}
	data, err := p.xhhImage(ctx, rawURL)
	if err != nil {
		return "", 0, 0, err
	}
	width, height := 0, 0
	if config, _, decodeErr := image.DecodeConfig(bytes.NewReader(data)); decodeErr == nil {
		width, height = config.Width, config.Height
	}
	uri, err := pluginkit.ImageDataURI(data, xhhCoverMaxWidth)
	if err != nil {
		return "", 0, 0, err
	}
	return uri, width, height, nil
}

func (p *plugin) xhhGalleryFrame(ctx context.Context, rawURL string) ([]byte, error) {
	data, err := p.xhhImage(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	uri, err := pluginkit.ImageDataURI(data, xhhGalleryMaxWidth)
	if err != nil {
		return nil, err
	}
	const prefix = "data:image/jpeg;base64,"
	if !strings.HasPrefix(uri, prefix) {
		return nil, errors.New("rconsole: Heybox image is not JPEG")
	}
	frame, err := base64.StdEncoding.DecodeString(uri[len(prefix):])
	if err != nil {
		return nil, errors.New("rconsole: Heybox image base64 is malformed")
	}
	if len(frame) == 0 {
		return nil, errors.New("rconsole: Heybox image frame is empty")
	}
	return frame, nil
}

// buildXhhGalleryNodes creates one intro node followed by one image node per
// successfully downloaded frame. Keeping each image in its own node avoids
// exceeding adapter element limits inside a single card.
func buildXhhGalleryNodes(title string, frames [][]byte, selfID int64, now time.Time) []sdk.ForwardNode {
	if len(frames) == 0 {
		return nil
	}
	if selfID <= 0 {
		selfID = 1
	}
	displayTitle := cleanXhhText(title)
	if displayTitle == "" {
		displayTitle = "小黑盒图集"
	}
	nodes := make([]sdk.ForwardNode, 0, len(frames)+1)
	nodes = append(nodes, sdk.ForwardNode{
		Name: "OTONASHI", UserID: selfID, Time: now.Unix(),
		Content: []sdk.Segment{sdk.Text(fmt.Sprintf("【小黑盒图集】%s\n共 %d 张", displayTitle, len(frames)))},
	})
	for _, frame := range frames {
		nodes = append(nodes, sdk.ForwardNode{
			Name: "HEYBOX · RCONSOLE", UserID: selfID, Time: now.Unix(),
			Content: []sdk.Segment{sdk.ImageJPEG(frame)},
		})
	}
	return nodes
}

// deliverGallery downloads at most nine images with three workers. A partial
// download failure only drops that frame; an unsupported adapter or forward
// send error is logged and never touches the already-sent main card.
func (p *plugin) deliverGallery(parent context.Context, job galleryJob) {
	if len(job.urls) == 0 {
		return
	}
	frames := make([][]byte, len(job.urls))
	semaphore := make(chan struct{}, xhhGalleryWorkers)
	var wait sync.WaitGroup
	for index, rawURL := range job.urls {
		wait.Add(1)
		go func(index int, rawURL string) {
			defer wait.Done()
			select {
			case semaphore <- struct{}{}:
				defer func() { <-semaphore }()
			case <-parent.Done():
				return
			}
			imageCtx, cancel := context.WithTimeout(parent, xhhImageTimeout)
			frame, err := p.xhhGalleryFrame(imageCtx, rawURL)
			cancel()
			if err != nil {
				p.logger.Warn("rconsole Heybox gallery image failed", "account", job.outgoing.AccountID, "link", job.linkID, "error", err)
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
	if len(validFrames) == 0 {
		p.logger.Warn("rconsole Heybox gallery has no valid images", "account", job.outgoing.AccountID, "link", job.linkID)
		return
	}
	if len(validFrames) < len(job.urls) {
		p.logger.Warn("rconsole Heybox gallery partially downloaded", "account", job.outgoing.AccountID, "link", job.linkID,
			"valid", len(validFrames), "requested", len(job.urls))
	}
	sender, ok := job.sender.(sdk.ForwardSender)
	if !ok {
		p.logger.Warn("rconsole Heybox gallery forward unsupported", "account", job.outgoing.AccountID, "link", job.linkID)
		return
	}
	outgoing := job.outgoing
	outgoing.Message = []sdk.Segment{sdk.Forward(buildXhhGalleryNodes(job.title, validFrames, job.selfID, p.now())...)}
	if _, err := sender.SendForwardMessage(parent, outgoing); err != nil {
		p.logger.Warn("rconsole Heybox gallery forward failed", "account", job.outgoing.AccountID, "link", job.linkID, "error", err)
	}
}

// xiaoheihe_card geometry: xiaoheihe_card.html mirrors card.html's 760 px
// crystal-glass layout (fixed 16:8.2 cover frame, three-line clamped title,
// wrapping meta row, four-line frosted text block, single-row three-column
// stats strip and unframed footer). Every constant below mirrors one CSS
// declaration so the viewport handed to go-render matches the laid-out card.
const (
	xhhCardBorder       = 1.0
	xhhCoverWrapPadding = 14.0
	xhhCoverAspectW     = 16.0
	xhhCoverAspectH     = 8.2
	xhhBodyPadTop       = 20.0
	xhhBodyPadBot       = 18.0
	xhhBodyPadX         = 24.0
	xhhBodyGap          = 14.0
	xhhHeaderGap        = 9.0
	xhhTitleFontSize    = 26.0
	xhhTitleMaxLines    = 3

	xhhMetaFontSize   = 13.0
	xhhMetaLineBox    = 18.0
	xhhMetaPillHeight = 26.0
	xhhMetaPillPadX   = 10.0
	xhhMetaPillBorder = 1.0
	xhhMetaSepWidth   = 4.5

	xhhSummaryFontSize = 15.0
	xhhSummaryPadX     = 16.0
	xhhSummaryPadY     = 13.0
	xhhSummaryBorder   = 1.0
	xhhSummaryMaxLines = 4
	xhhEmojiAdvanceW   = 1.25*15.0 + 2.0

	xhhStatsBorder  = 1.0
	xhhStatCellPadY = 10.0
	xhhStatValLine  = 20.0
	xhhStatGap      = 3.0
	xhhStatHeadLine = 15.0
	xhhStatIconSize = 12.0

	xhhFooterBorderTop = 1.0
	xhhFooterPadTop    = 11.0
	xhhFooterLine      = 15.0
	xhhFooterIconSize  = 14.0
)

var (
	xhhCardInnerWidth   = float64(760) - 2*xhhCardBorder
	xhhCardContentWidth = xhhCardInnerWidth - 2*xhhBodyPadX
	xhhCoverFrameWidth  = xhhCardInnerWidth - 2*xhhCoverWrapPadding
	xhhSummaryTextWidth = xhhCardContentWidth - 2*(xhhSummaryBorder+xhhSummaryPadX)
)

// xhhCardLayout is the measured content of one Heybox card.
type xhhCardLayout struct {
	TitleLines   int
	HasMeta      bool
	MetaHeight   float64
	HasSummary   bool
	SummaryLines int
	HasStats     bool
	HasCover     bool
}

// Height returns the viewport height for one Heybox card.
func (layout xhhCardLayout) Height() int {
	height := 2 * xhhCardBorder
	if layout.HasCover {
		height += xhhCoverWrapHeight()
	}
	header := float64(layout.TitleLines) * xhhTitleLineHeight
	if layout.HasMeta {
		header += xhhHeaderGap + layout.MetaHeight
	}
	children := 1 // header-block
	body := header
	if layout.HasSummary {
		body += xhhSummaryBlockHeight(layout.SummaryLines)
		children++
	}
	if layout.HasStats {
		body += xhhStatsStripHeight()
		children++
	}
	body += xhhFooterHeight()
	children++
	body += float64(children-1) * xhhBodyGap
	height += xhhBodyPadTop + body + xhhBodyPadBot
	return int(math.Ceil(height))
}

func xhhCoverWrapHeight() float64 {
	return xhhCoverWrapPadding + xhhCoverFrameWidth*xhhCoverAspectH/xhhCoverAspectW
}

func xhhSummaryBlockHeight(lines int) float64 {
	if lines < 0 {
		lines = 0
	}
	return 2*xhhSummaryBorder + 2*xhhSummaryPadY + float64(lines)*xhhSummaryLineHeight
}

func xhhStatsStripHeight() float64 {
	head := math.Max(xhhStatHeadLine, xhhStatIconSize)
	cell := 2*xhhStatCellPadY + xhhStatValLine + xhhStatGap + head
	return 2*xhhStatsBorder + cell
}

func xhhFooterHeight() float64 {
	return xhhFooterBorderTop + xhhFooterPadTop + math.Max(xhhFooterLine, xhhFooterIconSize)
}

func xhhCardTitleLines(title string) int {
	normalized := strings.Join(strings.Fields(title), " ")
	if normalized == "" {
		return 1
	}
	lines := biliWrappedLines(normalized, xhhTitleFontSize, xhhCardContentWidth, xhhTitleMaxLines)
	if lines < 1 {
		return 1
	}
	return lines
}

// xhhCardTextWidth estimates one meta text run. It mirrors biliTextWidth but
// measures the middle dot as the narrow separator Chromium lays out.
func xhhCardTextWidth(text string, fontSize float64) float64 {
	width := 0.0
	for _, character := range text {
		switch {
		case character == '·':
			width += xhhMetaSepWidth
		case character == ' ' || character == '\t' || character == '\n':
			width += fontSize * 0.24
		case character < 128:
			width += fontSize * 0.55
		default:
			width += fontSize
		}
	}
	return width
}

func xhhCardMetaRowHeight(data xhhCardData) (float64, bool) {
	items := make([]biliCardMetaItem, 0, 5)
	if author := strings.TrimSpace(data.Author); author != "" {
		width := xhhCardTextWidth("作者 · "+author, xhhMetaFontSize) + 2*xhhMetaPillPadX + 2*xhhMetaPillBorder
		items = append(items, biliCardMetaItem{width: width, height: xhhMetaPillHeight})
	}
	if topic := strings.TrimSpace(data.Topic); topic != "" {
		if strings.TrimSpace(data.Author) != "" {
			items = append(items, biliCardMetaItem{width: xhhMetaSepWidth, height: xhhMetaLineBox})
		}
		items = append(items, biliCardMetaItem{width: xhhCardTextWidth(topic, xhhMetaFontSize), height: xhhMetaLineBox})
	}
	if published := strings.TrimSpace(data.Published); published != "" {
		if strings.TrimSpace(data.Author) != "" || strings.TrimSpace(data.Topic) != "" {
			items = append(items, biliCardMetaItem{width: xhhMetaSepWidth, height: xhhMetaLineBox})
		}
		items = append(items, biliCardMetaItem{width: xhhCardTextWidth(published, xhhMetaFontSize), height: xhhMetaLineBox})
	}
	if len(items) == 0 {
		return 0, false
	}
	return biliMetaRowHeight(items)
}

// xhhSummaryLineCount greedily wraps the rendered summary tokens (inline emoji
// count as one 1.25em glyph plus its two-pixel margins) and clamps to four
// lines, mirroring the template's -webkit-line-clamp:4 box.
func xhhSummaryLineCount(tokens []xhhSummaryToken) int {
	if len(tokens) == 0 {
		return 0
	}
	lines := 1
	used := 0.0
	advance := func(width float64) {
		if used > 0 && used+width > xhhSummaryTextWidth {
			lines++
			used = 0
			if lines >= xhhSummaryMaxLines {
				return
			}
		}
		used += width
	}
	for _, token := range tokens {
		if token.Emoji != nil {
			if lines >= xhhSummaryMaxLines {
				break
			}
			advance(xhhEmojiAdvanceW)
			continue
		}
		for _, character := range token.Text {
			if lines >= xhhSummaryMaxLines {
				break
			}
			switch {
			case character == ' ' || character == '\t' || character == '\n':
				advance(xhhSummaryFontSize * 0.24)
			case character < 128:
				advance(xhhSummaryFontSize * 0.55)
			default:
				advance(xhhSummaryFontSize)
			}
		}
	}
	if lines > xhhSummaryMaxLines {
		lines = xhhSummaryMaxLines
	}
	if lines < 1 {
		lines = 1
	}
	return lines
}

func xhhCardHasStats(data xhhCardData) bool {
	for _, value := range []string{data.Likes, data.Favorites, data.Comments} {
		if strings.TrimSpace(value) != "" && strings.TrimSpace(value) != "0" {
			return true
		}
	}
	return false
}

func xhhCardLayoutFromData(data xhhCardData, cover bool) xhhCardLayout {
	layout := xhhCardLayout{
		TitleLines: xhhCardTitleLines(data.Title),
		HasSummary: len(data.SummaryTokens) > 0,
		HasStats:   xhhCardHasStats(data),
		HasCover:   cover || strings.TrimSpace(string(data.Cover)) != "",
	}
	if layout.HasSummary {
		layout.SummaryLines = xhhSummaryLineCount(data.SummaryTokens)
	}
	if metaHeight, ok := xhhCardMetaRowHeight(data); ok {
		layout.HasMeta = true
		layout.MetaHeight = metaHeight
	}
	return layout
}
