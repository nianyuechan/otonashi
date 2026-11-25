package rconsole

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	stddraw "image/draw"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	xhhEmojiLimit          = 512 << 10
	xhhEmojiTimeout        = 3 * time.Second
	xhhEmojiWorkers        = 4
	xhhEmojiMaxPerSummary  = 8
	xhhEmojiRenderSize     = 36
	xhhEmojiMaxPixels      = 4_000_000
	xhhEmojiCatalogTTL     = 24 * time.Hour
	xhhEmojiCatalogTimeout = 5 * time.Second
	xhhEmojiCatalogLimit   = 1 << 20
)

var (
	xhhEmojiTokenPattern  = regexp.MustCompile(`\[[^\[\]\r\n]{1,64}\]`)
	xhhEmojiSpanPattern   = regexp.MustCompile(`(?is)<span\b[^>]*\bdata-emoji\s*=\s*["']([^"']+)["'][^>]*>(.*?)</span>`)
	xhhEmojiImgTagPattern = regexp.MustCompile(`(?is)<img\b[^>]*>`)
)

// xhhToken is one lexical piece of a Heybox summary. Emoji placeholders are
// kept whole so truncation and line wrapping never see a half-open tag.
type xhhToken struct {
	Text  string
	Label string
	Emoji bool
}

func xhhTokenizeEmojiText(value string) []xhhToken {
	indexes := xhhEmojiTokenPattern.FindAllStringIndex(value, -1)
	if len(indexes) == 0 {
		return []xhhToken{{Text: value}}
	}
	tokens := make([]xhhToken, 0, len(indexes)*2+1)
	cursor := 0
	for _, index := range indexes {
		if index[0] > cursor {
			tokens = append(tokens, xhhToken{Text: value[cursor:index[0]]})
		}
		tokens = append(tokens, xhhToken{Label: value[index[0]:index[1]], Emoji: true})
		cursor = index[1]
	}
	if cursor < len(value) {
		tokens = append(tokens, xhhToken{Text: value[cursor:]})
	}
	return tokens
}

func xhhEmojiLabels(value string) []string {
	seen := make(map[string]struct{})
	labels := make([]string, 0, xhhEmojiMaxPerSummary)
	for _, token := range xhhTokenizeEmojiText(value) {
		if !token.Emoji {
			continue
		}
		if _, duplicate := seen[token.Label]; duplicate {
			continue
		}
		seen[token.Label] = struct{}{}
		labels = append(labels, token.Label)
	}
	return labels
}

// xhhPostEmojiMap combines mappings embedded in the post JSON/HTML with the
// official catalog's fallback for the emoji actually present in the truncated
// summary. Only the first eight distinct placeholders are retained.
func xhhPostEmojiMap(summary string, link map[string]any, roots []map[string]any, rawTexts ...string) map[string]string {
	mappings := make(map[string]string)
	for _, raw := range rawTexts {
		mergeXhhEmojiMappings(mappings, xhhEmojiMapFromHTML(raw))
	}
	mergeXhhEmojiMappings(mappings, xhhEmojiMapFromObject(link))
	for _, root := range roots {
		if root != nil {
			mergeXhhEmojiMappings(mappings, xhhEmojiMapFromObject(root))
		}
	}
	labels := xhhEmojiLabels(summary)
	if len(labels) > xhhEmojiMaxPerSummary {
		labels = labels[:xhhEmojiMaxPerSummary]
	}
	result := make(map[string]string, len(labels))
	for _, label := range labels {
		if url := mappings[label]; url != "" {
			result[label] = url
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func mergeXhhEmojiMappings(dst, src map[string]string) {
	for label, url := range src {
		if _, exists := dst[label]; !exists {
			dst[label] = url
		}
	}
}

func xhhEmojiContainerKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "emoji", "emojis", "emoji_list", "emoji_list_v2", "memes", "meme", "meme_list",
		"stickers", "sticker", "expressions", "expression", "emoticons", "emoticon":
		return true
	default:
		return false
	}
}

func xhhEmojiMapFromObject(object map[string]any) map[string]string {
	result := make(map[string]string)
	if object == nil {
		return result
	}
	xhhWalkEmojiValue(object, result, false, 0)
	return result
}

func xhhWalkEmojiValue(value any, result map[string]string, inEmoji bool, depth int) {
	if depth > 10 || len(result) > 512 {
		return
	}
	switch typed := value.(type) {
	case map[string]any:
		if inEmoji {
			xhhParseEmojiEntry(typed, result)
			for key, child := range typed {
				label := xhhNormalizeEmojiLabel(key, "")
				if !xhhEmojiKnownLabel(label) {
					continue
				}
				if value, ok := child.(string); ok {
					if normalized := normalizeXhhImageURL(value); normalized != "" {
						result[label] = normalized
					}
				}
			}
		}
		for key, child := range typed {
			isEmoji := inEmoji || xhhEmojiContainerKey(key)
			xhhWalkEmojiValue(child, result, isEmoji, depth+1)
		}
	case []any:
		for _, child := range typed {
			xhhWalkEmojiValue(child, result, inEmoji, depth+1)
		}
	}
}

func xhhParseEmojiEntry(entry map[string]any, result map[string]string) {
	label := ""
	kind := ""
	for _, key := range []string{"type", "kind", "group", "pack", "series", "category"} {
		if value, ok := entry[key].(string); ok && strings.TrimSpace(value) != "" {
			kind = strings.TrimSpace(value)
			break
		}
	}
	for _, key := range []string{"label", "name", "text", "tag", "alt", "emoji"} {
		if value, ok := entry[key].(string); ok && strings.TrimSpace(value) != "" {
			label = xhhNormalizeEmojiLabel(value, kind)
			if label != "" {
				break
			}
		}
	}
	url := ""
	for _, key := range []string{"url", "img", "image", "icon", "src", "img_url", "image_url", "thumb", "path"} {
		if value, ok := entry[key].(string); ok {
			if normalized := normalizeXhhImageURL(value); normalized != "" {
				url = normalized
				break
			}
		}
	}
	if label == "" {
		return
	}
	if url == "" {
		if kind == "" {
			kind = xhhEmojiLabelKind(label)
		}
		id := xhhEmojiID(entry)
		if id != "" && (kind == "cube" || kind == "heygirl") {
			url = xhhEmojiURL(kind, id)
		}
	}
	if url != "" {
		result[label] = url
	}
}

func xhhEmojiID(entry map[string]any) string {
	for _, key := range []string{"id", "emoji_id", "emojiid"} {
		switch typed := entry[key].(type) {
		case string:
			if value := strings.TrimSpace(typed); value != "" {
				return value
			}
		case json.Number:
			return typed.String()
		case float64:
			return fmt.Sprintf("%.0f", typed)
		}
	}
	return ""
}

func xhhEmojiMapFromHTML(raw string) map[string]string {
	result := make(map[string]string)
	raw = strings.ReplaceAll(raw, `\/`, "/")
	raw = strings.ReplaceAll(raw, `\"`, `"`)
	for _, match := range xhhEmojiSpanPattern.FindAllStringSubmatch(raw, -1) {
		label := xhhNormalizeEmojiLabel(match[1], "")
		if label == "" {
			continue
		}
		content := match[2]
		if url := xhhFirstEmojiImageURL(content); url != "" {
			result[label] = url
		}
	}
	for _, match := range xhhEmojiImgTagPattern.FindAllStringSubmatch(raw, -1) {
		tag := match[0]
		label := xhhEmojiImgLabel(tag)
		if label == "" {
			continue
		}
		if url := xhhTagAttrURL(tag); url != "" {
			result[label] = url
		}
	}
	return result
}

func xhhFirstEmojiImageURL(raw string) string {
	for _, match := range xhhEmojiImgTagPattern.FindAllStringSubmatch(raw, -1) {
		if url := xhhTagAttrURL(match[0]); url != "" {
			return url
		}
	}
	return ""
}

func xhhEmojiImgLabel(tag string) string {
	if value := xhhTagAttr(tag, "data-emoji"); value != "" {
		if label := xhhNormalizeEmojiLabel(value, ""); label != "" {
			return label
		}
	}
	if value := xhhTagAttr(tag, "alt"); value != "" {
		if label := xhhNormalizeEmojiLabel(value, ""); label != "" && xhhEmojiKnownLabel(label) {
			return label
		}
	}
	return ""
}

func xhhTagAttr(tag, name string) string {
	pattern := regexp.MustCompile(`(?is)\b` + regexp.QuoteMeta(name) + `\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	match := pattern.FindStringSubmatch(tag)
	if len(match) == 0 {
		return ""
	}
	if match[1] != "" {
		return html.UnescapeString(match[1])
	}
	return html.UnescapeString(match[2])
}

func xhhTagAttrURL(tag string) string {
	for _, name := range []string{"data-original", "data-src", "src"} {
		if value := xhhTagAttr(tag, name); value != "" {
			if normalized := normalizeXhhImageURL(value); normalized != "" {
				return normalized
			}
		}
	}
	return ""
}

func xhhNormalizeEmojiLabel(raw, kind string) string {
	raw = html.UnescapeString(strings.TrimSpace(raw))
	if raw == "" || len([]rune(raw)) > 66 {
		return ""
	}
	if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		raw = strings.TrimSpace(raw[1 : len(raw)-1])
	}
	if raw == "" || strings.ContainsAny(raw, "[]\r\n") {
		return ""
	}
	if kind != "" && !strings.Contains(raw, "_") {
		raw = kind + "_" + raw
	}
	return "[" + raw + "]"
}

func xhhEmojiLabelKind(label string) string {
	inner := strings.TrimSuffix(strings.TrimPrefix(label, "["), "]")
	if index := strings.IndexByte(inner, '_'); index > 0 {
		return inner[:index]
	}
	return ""
}

func xhhEmojiKnownLabel(label string) bool {
	kind := xhhEmojiLabelKind(label)
	return kind == "cube" || kind == "heygirl"
}

// xhhEmojiText converts Heybox emoji DOM nodes into stable text placeholders
// before generic tag stripping. This preserves emoji even when no usable image
// mapping exists.
func xhhEmojiText(raw string) string {
	raw = xhhEmojiSpanPattern.ReplaceAllStringFunc(raw, func(span string) string {
		match := xhhEmojiSpanPattern.FindStringSubmatch(span)
		if len(match) < 2 {
			return " "
		}
		label := xhhNormalizeEmojiLabel(match[1], "")
		if label == "" {
			return " "
		}
		return label
	})
	return xhhEmojiImgTagPattern.ReplaceAllStringFunc(raw, func(tag string) string {
		if label := xhhEmojiImgLabel(tag); label != "" {
			return label
		}
		return tag
	})
}

func xhhContentImageURLs(raw string) []string {
	raw = xhhEmojiSpanPattern.ReplaceAllString(raw, " ")
	raw = xhhEmojiImgTagPattern.ReplaceAllStringFunc(raw, func(tag string) string {
		if xhhEmojiImgLabel(tag) != "" {
			return " "
		}
		return tag
	})
	return xhhHTMLImageURLs(raw)
}

func xhhEmojiURL(kind, id string) string {
	return "https://imgheybox.max-c.com/heybox/emoji/" + kind + "_" + id + ".png"
}

func xhhBuiltinEmojiCatalog() map[string]string {
	result := make(map[string]string, len(xhhCubeEmojiIDs)+len(xhhHeygirlEmojiIDs))
	add := func(kind string, ids map[string]string) {
		for name, id := range ids {
			result["["+kind+"_"+name+"]"] = xhhEmojiURL(kind, id)
		}
	}
	add("cube", xhhCubeEmojiIDs)
	add("heygirl", xhhHeygirlEmojiIDs)
	return result
}

// xhhEmojiCatalog returns the official public emoji pack catalog. The built-in
// table mirrors the names/IDs shipped by the official web client, so cards do
// not depend on an undocumented JSON endpoint. When XHHEmojiCatalogURL is set,
// a successful JSON response is merged in; both the successful merged result
// and failures follow the 24-hour KV policy (failures are never written).
func (x *xhhClient) emojiCatalog(ctx context.Context, accountID int64) (map[string]string, error) {
	fallback := xhhBuiltinEmojiCatalog()
	if x.emojiCache == nil {
		return fallback, nil
	}
	key := fmt.Sprintf("rconsole:xhh:emoji:v2:%d:catalog", accountID)
	raw, err := x.emojiCache.LoadWithCachePolicy(ctx, key, func(loadCtx context.Context) ([]byte, error) {
		catalog := xhhBuiltinEmojiCatalog()
		if strings.TrimSpace(x.emojiCatalogURL) != "" {
			remote, fetchErr := x.fetchEmojiCatalog(loadCtx)
			if fetchErr != nil {
				return nil, fetchErr
			}
			mergeXhhEmojiMappings(catalog, remote)
		}
		return json.Marshal(catalog)
	}, func(raw []byte) bool {
		var catalog map[string]string
		return json.Unmarshal(raw, &catalog) == nil && len(catalog) > 0
	})
	if err != nil {
		return fallback, err
	}
	var catalog map[string]string
	if err := json.Unmarshal(raw, &catalog); err != nil || len(catalog) == 0 {
		return fallback, errors.New("rconsole: Heybox emoji catalog is malformed")
	}
	return catalog, nil
}

func (x *xhhClient) fetchEmojiCatalog(ctx context.Context) (map[string]string, error) {
	fetchCtx, cancel := context.WithTimeout(ctx, xhhEmojiCatalogTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, x.emojiCatalogURL, nil)
	if err != nil {
		return nil, errors.New("rconsole: build Heybox emoji catalog request")
	}
	request.Header.Set("Accept", "application/json, text/plain, */*")
	request.Header.Set("User-Agent", xhhUserAgent)
	request.Header.Set("Referer", "https://www.xiaoheihe.cn/")
	response, err := x.http.Do(request)
	if err != nil {
		return nil, errors.New("rconsole: Heybox emoji catalog request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("rconsole: Heybox emoji catalog http status %d", response.StatusCode)
	}
	if response.ContentLength > xhhEmojiCatalogLimit {
		return nil, errors.New("rconsole: Heybox emoji catalog exceeds limit")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, xhhEmojiCatalogLimit+1))
	if err != nil {
		return nil, errors.New("rconsole: Heybox emoji catalog read failed")
	}
	if len(data) > xhhEmojiCatalogLimit {
		return nil, errors.New("rconsole: Heybox emoji catalog exceeds limit")
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, errors.New("rconsole: Heybox emoji catalog is malformed")
	}
	extra := make(map[string]string)
	switch typed := value.(type) {
	case map[string]any:
		mergeXhhEmojiMappings(extra, xhhEmojiMapFromObject(typed))
		// Some catalog variants are a simple "[cube_name]": "url" map.
		for label, candidate := range typed {
			if !xhhEmojiKnownLabel(label) {
				continue
			}
			if value, ok := candidate.(string); ok {
				if normalized := normalizeXhhImageURL(value); normalized != "" {
					extra[label] = normalized
				}
			}
		}
	case []any:
		xhhWalkEmojiValue(typed, extra, true, 0)
	}
	if len(extra) == 0 {
		return nil, errors.New("rconsole: Heybox emoji catalog has no usable mappings")
	}
	return extra, nil
}

// xhhEmojiDataURIs resolves only the first eight distinct emoji in the summary.
// At most four downloads run concurrently, each with a 3 s timeout and a
// 512 KiB body cap. Any failure leaves that label as plain text.
func (p *plugin) xhhEmojiDataURIs(ctx context.Context, accountID int64, summary string, dynamic map[string]string) map[string]string {
	labels := xhhEmojiLabels(summary)
	if len(labels) == 0 {
		return nil
	}
	if len(labels) > xhhEmojiMaxPerSummary {
		labels = labels[:xhhEmojiMaxPerSummary]
	}
	if ctx == nil {
		ctx = context.Background()
	}
	catalog, err := p.xhh.emojiCatalog(ctx, accountID)
	if err != nil {
		p.logger.Warn("rconsole Heybox emoji catalog failed", "account", accountID, "error", err)
		catalog = xhhBuiltinEmojiCatalog()
	}
	candidates := make(map[string]string, len(labels))
	for _, label := range labels {
		url := dynamic[label]
		if url == "" {
			url = catalog[label]
		}
		if url != "" && isAllowedXhhImageURL(url) {
			candidates[label] = url
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	result := make(map[string]string, len(candidates))
	var resultMu sync.Mutex
	var wait sync.WaitGroup
	semaphore := make(chan struct{}, xhhEmojiWorkers)
	for label, url := range candidates {
		wait.Add(1)
		go func(label, url string) {
			defer wait.Done()
			select {
			case semaphore <- struct{}{}:
				defer func() { <-semaphore }()
			case <-ctx.Done():
				return
			}
			data, fetchErr := p.xhhEmojiImage(ctx, url)
			if fetchErr != nil {
				p.logger.Debug("rconsole Heybox emoji image failed", "account", accountID, "emoji", label, "error", fetchErr)
				return
			}
			uri, encodeErr := xhhEmojiDataURI(data)
			if encodeErr != nil {
				p.logger.Debug("rconsole Heybox emoji encode failed", "account", accountID, "emoji", label, "error", encodeErr)
				return
			}
			resultMu.Lock()
			result[label] = uri
			resultMu.Unlock()
		}(label, url)
	}
	wait.Wait()
	if len(result) == 0 {
		return nil
	}
	return result
}

func (p *plugin) xhhEmojiImage(ctx context.Context, rawURL string) ([]byte, error) {
	if !isAllowedXhhImageURL(rawURL) {
		return nil, errors.New("rconsole: Heybox emoji host is not allowed")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	fetchCtx, cancel := context.WithTimeout(ctx, xhhEmojiTimeout)
	defer cancel()
	var data []byte
	var err error
	if p.options.XHHEmojiFetcher != nil {
		data, err = p.options.XHHEmojiFetcher(fetchCtx, rawURL)
	} else {
		request, requestErr := http.NewRequestWithContext(fetchCtx, http.MethodGet, rawURL, nil)
		if requestErr != nil {
			return nil, errors.New("rconsole: build Heybox emoji request")
		}
		request.Header.Set("Accept", "image/png,image/jpeg,image/webp,image/gif;q=0.9")
		request.Header.Set("User-Agent", xhhUserAgent)
		request.Header.Set("Referer", "https://www.xiaoheihe.cn/")
		response, requestErr := p.http.Do(request)
		if requestErr != nil {
			return nil, errors.New("rconsole: Heybox emoji request failed")
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("rconsole: Heybox emoji http status %d", response.StatusCode)
		}
		if response.ContentLength > xhhEmojiLimit {
			return nil, errors.New("rconsole: Heybox emoji exceeds limit")
		}
		data, err = io.ReadAll(io.LimitReader(response.Body, xhhEmojiLimit+1))
	}
	if err != nil {
		return nil, err
	}
	if len(data) > xhhEmojiLimit {
		return nil, errors.New("rconsole: Heybox emoji exceeds limit")
	}
	if len(data) == 0 {
		return nil, errors.New("rconsole: Heybox emoji is empty")
	}
	return data, nil
}

func xhhEmojiDataURI(data []byte) (string, error) {
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		return "", errors.New("rconsole: Heybox emoji is not an image")
	}
	if config.Width > 2048 || config.Height > 2048 || int64(config.Width)*int64(config.Height) > xhhEmojiMaxPixels {
		return "", errors.New("rconsole: Heybox emoji dimensions are too large")
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", errors.New("rconsole: Heybox emoji decode failed")
	}
	target := image.NewNRGBA(image.Rect(0, 0, xhhEmojiRenderSize, xhhEmojiRenderSize))
	sourceBounds := source.Bounds()
	sourceWidth := float64(sourceBounds.Dx())
	sourceHeight := float64(sourceBounds.Dy())
	scale := math.Min(float64(xhhEmojiRenderSize)/sourceWidth, float64(xhhEmojiRenderSize)/sourceHeight)
	scaledWidth := int(math.Max(1, math.Round(sourceWidth*scale)))
	scaledHeight := int(math.Max(1, math.Round(sourceHeight*scale)))
	scaled := image.NewNRGBA(image.Rect(0, 0, scaledWidth, scaledHeight))
	xdraw.CatmullRom.Scale(scaled, scaled.Bounds(), source, sourceBounds, xdraw.Over, nil)
	offsetX := (xhhEmojiRenderSize - scaledWidth) / 2
	offsetY := (xhhEmojiRenderSize - scaledHeight) / 2
	stddraw.Draw(target, image.Rect(offsetX, offsetY, offsetX+scaledWidth, offsetY+scaledHeight), scaled, image.Point{}, stddraw.Over)
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, target); err != nil {
		return "", errors.New("rconsole: Heybox emoji encode failed")
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buffer.Bytes()), nil
}

// Keep the official client's emoji IDs local, not downloaded on every card.
// The list is public UI data and only names/numbers are retained.
var xhhCubeEmojiIDs = map[string]string{
	"哭泣":    "11",
	"酷":     "12",
	"doge":  "13",
	"喜欢":    "14",
	"黑人问号":  "15",
	"惊讶":    "16",
	"开心":    "21",
	"捂脸哭":   "22",
	"晕":     "23",
	"感动":    "24",
	"委屈":    "25",
	"并不简单":  "26",
	"乖":     "31",
	"笑cry":  "32",
	"怒":     "33",
	"滑稽":    "34",
	"沧桑":    "35",
	"凄凉":    "36",
	"赞":     "41",
	"学习":    "42",
	"叹气":    "43",
	"加油":    "44",
	"摊手":    "45",
	"喷水":    "46",
	"打脸":    "51",
	"H币":    "52",
	"生气":    "53",
	"困":     "54",
	"闭嘴":    "55",
	"吐":     "56",
	"咕咕":    "61",
	"微笑":    "62",
	"哇":     "63",
	"汗":     "64",
	"吓":     "65",
	"睡觉":    "66",
	"2023":  "71",
	"圣诞树":   "72",
	"庆祝":    "73",
	"庆祝-圣诞": "74",
	"你懂我":   "75",
	"我懂你":   "76",
	"阳":     "81",
	"比心":    "82",
	"wota":  "83",
	"鹅":     "84",
	"握草":    "85",
	"这是什么鸟": "86",
	"上学-乐":  "91",
	"上学-丧":  "92",
	"打咩":    "93",
	"超人":    "94",
	"僵尸":    "95",
	"小鸡":    "96",
	"窝囊":    "101",
	"摸摸头":   "102",
	"电牛":    "103",
	"摘墨镜":   "104",
	"悟空":    "105",
	"2024":  "106",
	"良民":    "111",
	"嬉水女王":  "112",
	"2025":  "113",
	"浪人砍一刀": "114",
	"吃鸡啦":   "115",
	"鸡毙你":   "116",
	"机智":    "121",
	"石化":    "122",
	"吹口哨":   "123",
	"思考":    "124",
	"太酷啦":   "125",
	"蛋糕":    "126",
	"毁灭战士":  "131",
	"P的谎言":  "132",
	"剑星伊芙":  "133",
	"欧润吉":   "134",
	"剑星渡鸦":  "135",
	"猛男微笑":  "136",
	"时间旅者":  "141",
	"来财":    "142",
	"我方了":   "143",
	"喜+1":   "144",
	"2026":  "145",
	"害羞":    "146",
	"吃瓜":    "151",
	"菜doge": "152",
	"柠檬":    "153",
	"比耶":    "154",
	"爱心":    "155",
	"玫瑰":    "156",
	"+1":    "161",
	"-1":    "162",
	"点赞":    "163",
	"盒十":    "164",
	"耶":     "165",
	"鼓掌":    "166",
	"碰拳":    "171",
	"马年吉祥":  "172",
	"红包":    "173",
	"炒菜":    "174",
	"山姆无奈":  "175",
	"洛的点赞":  "176",
	"灵光一闪":  "181",
	"露莉亚":   "182",
	"傲娇助手":  "183",
	"认真记录":  "184",
	"鳄鱼":    "185",
	"星乐蒂":   "186",
	"抱拳":    "191",
	"预言":    "192",
	"鬼斩客":   "193",
}

var xhhHeygirlEmojiIDs = map[string]string{
	"诶嘿":   "11",
	"哭":    "12",
	"白嫖怪":  "13",
	"疑问":   "14",
	"痴":    "15",
	"喜欢":   "16",
	"捏脸":   "21",
	"害羞":   "22",
	"苦酒入喉": "23",
	"秃":    "24",
	"rua!": "25",
	"吃瓜":   "26",
	"茄化":   "31",
	"无语":   "32",
	"这…":   "33",
	"敲开心":  "34",
	"开可乐":  "35",
	"哈哈":   "36",
	"滑稽":   "41",
	"偷看":   "42",
	"喝奶茶":  "43",
	"惊":    "44",
	"记下来":  "45",
	"挨刀":   "46",
}
