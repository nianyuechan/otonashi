package yenai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type imageItem struct {
	URL     string
	Data    []byte
	Referer string
	Label   string
}

func (p *nsfwPlugin) replyImages(ctx context.Context, c *sdk.Context, caption string, items []imageItem) (sdk.Result, error) {
	cfg := loadNSFWConfig(c.Config)
	client := p.client(cfg)
	segments := []sdk.Segment{sdk.Text(caption)}
	ok := 0
	for _, item := range items {
		data := item.Data
		if len(data) == 0 && item.URL != "" {
			fetched, err := fetchImage(ctx, client, item.URL, item.Referer)
			if err != nil {
				continue
			}
			data = fetched
		}
		if len(data) == 0 {
			continue
		}
		format := mediaTypeImage(data)
		if format == "jpeg" || format == "jpg" {
			segments = append(segments, sdk.ImageJPEG(data))
		} else {
			segments = append(segments, sdk.ImagePNG(data))
		}
		ok++
	}
	if ok == 0 {
		return replyText(ctx, c, caption+"\n图片获取失败或未通过校验。")
	}
	_, err := c.Reply(ctx, segments...)
	return sdk.Stop, err
}

func (p *nsfwPlugin) replyPixivList(ctx context.Context, c *sdk.Context, caption string, items []pixivIllust) (sdk.Result, error) {
	cfg := loadNSFWConfig(c.Config)
	filtered := make([]pixivIllust, 0, len(items))
	for _, item := range items {
		if item.ID <= 0 {
			continue
		}
		if !cfg.R18 && item.XRestrict > 0 {
			continue
		}
		filtered = append(filtered, item)
		if len(filtered) >= cfg.MaxImages {
			break
		}
	}
	if len(filtered) == 0 {
		return replyText(ctx, c, caption+"\n没有可展示的作品（可能全部被 R18 过滤）。")
	}
	var b strings.Builder
	b.WriteString(caption)
	for _, item := range filtered {
		b.WriteString("\n")
		b.WriteString(pixivCaption(item))
	}
	images := make([]imageItem, 0, len(filtered))
	for _, item := range filtered {
		images = append(images, imageItem{URL: pixivImageURL(item), Referer: "https://www.pixiv.net/"})
	}
	return p.replyImages(ctx, c, b.String(), images)
}

func pixivCaption(item pixivIllust) string {
	artist := item.User.Name
	if artist == "" {
		artist = "未知画师"
	}
	tags := pixivTagsText(item)
	caption := fmt.Sprintf("标题：%s\n画师：%s\nPID：%d\nUID：%d\n点赞：%d", item.Title, artist, item.ID, item.User.ID, item.TotalBookmarks)
	if tags != "" {
		caption += "\nTag：" + tags
	}
	if item.XRestrict > 0 {
		caption += "\nR18：是"
	}
	caption += fmt.Sprintf("\n直链：https://pixiv.re/%d.jpg", item.ID)
	return caption
}

func pixivTagsText(item pixivIllust) string {
	tags := make([]string, 0, len(item.Tags))
	for _, tag := range item.Tags {
		name := tag.TranslatedName
		if name == "" {
			name = tag.Name
		}
		if name != "" {
			tags = append(tags, name)
		}
	}
	if len(tags) > 8 {
		tags = tags[:8]
	}
	return strings.Join(tags, "，")
}

func pixivImageURL(item pixivIllust) string {
	if item.ImageURLs.Large != "" {
		return item.ImageURLs.Large
	}
	if item.ImageURLs.Original != "" {
		return item.ImageURLs.Original
	}
	if item.MetaSinglePage.OriginalImageURL != "" {
		return item.MetaSinglePage.OriginalImageURL
	}
	for _, page := range item.MetaPages {
		if page.ImageURLs.Large != "" {
			return page.ImageURLs.Large
		}
		if page.ImageURLs.Original != "" {
			return page.ImageURLs.Original
		}
	}
	return ""
}

type pixivIllust struct {
	ID             int64  `json:"id"`
	Title          string `json:"title"`
	TotalBookmarks int    `json:"total_bookmarks"`
	TotalView      int    `json:"total_view"`
	XRestrict      int    `json:"x_restrict"`
	User           struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"user"`
	Tags []struct {
		Name           string `json:"name"`
		TranslatedName string `json:"translated_name"`
	} `json:"tags"`
	ImageURLs struct {
		Large    string `json:"large"`
		Original string `json:"original"`
	} `json:"image_urls"`
	MetaSinglePage struct {
		OriginalImageURL string `json:"original_image_url"`
	} `json:"meta_single_page"`
	MetaPages []struct {
		ImageURLs struct {
			Large    string `json:"large"`
			Original string `json:"original"`
		} `json:"image_urls"`
	} `json:"meta_pages"`
}

type pixivEnvelope struct {
	Illust  pixivIllust   `json:"illust"`
	Illusts []pixivIllust `json:"illusts"`
	Error   struct {
		Message     string `json:"message"`
		UserMessage string `json:"user_message"`
	} `json:"error"`
}

func (p *nsfwPlugin) pixivGet(ctx context.Context, cfg nsfwConfig, endpoint string, query url.Values, out any) error {
	if cfg.APIBase == "" {
		return fmt.Errorf("未配置 api_base")
	}
	target := cfg.APIBase + "/api/pixiv/" + endpoint
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	headers := map[string]string{}
	if cfg.PixivToken != "" {
		headers["Authorization"] = "Bearer " + cfg.PixivToken
	} else if cfg.APIToken != "" {
		headers["Authorization"] = "Bearer " + cfg.APIToken
	}
	return fetchJSON(ctx, p.client(cfg), "GET", target, headers, nil, out)
}

func (p *nsfwPlugin) pixivIllust(ctx context.Context, cfg nsfwConfig, pid int64) (pixivIllust, error) {
	var envelope pixivEnvelope
	if err := p.pixivGet(ctx, cfg, "illust", url.Values{"id": {strconv.FormatInt(pid, 10)}}, &envelope); err != nil {
		return pixivIllust{}, err
	}
	if envelope.Error.Message != "" || envelope.Error.UserMessage != "" {
		return pixivIllust{}, fmt.Errorf("%s%s", envelope.Error.Message, envelope.Error.UserMessage)
	}
	if envelope.Illust.ID > 0 {
		return envelope.Illust, nil
	}
	if len(envelope.Illusts) > 0 {
		return envelope.Illusts[0], nil
	}
	return pixivIllust{}, fmt.Errorf("没有找到作品")
}

func (p *nsfwPlugin) pixivRank(ctx context.Context, cfg nsfwConfig, mode string, page int) ([]pixivIllust, error) {
	apiMode := map[string]string{"日": "day", "周": "week", "月": "month"}[mode]
	if apiMode == "" {
		apiMode = "week"
	}
	var envelope pixivEnvelope
	query := url.Values{"mode": {apiMode}, "page": {strconv.Itoa(page)}}
	if err := p.pixivGet(ctx, cfg, "rank", query, &envelope); err != nil {
		return nil, err
	}
	if len(envelope.Illusts) == 0 {
		return nil, fmt.Errorf("榜单为空")
	}
	return envelope.Illusts, nil
}

func (p *nsfwPlugin) pixivSearch(ctx context.Context, cfg nsfwConfig, tag string, page int) ([]pixivIllust, error) {
	var envelope pixivEnvelope
	query := url.Values{"word": {tag}, "page": {strconv.Itoa(page)}, "order": {"popular_desc"}}
	if err := p.pixivGet(ctx, cfg, "search", query, &envelope); err != nil {
		return nil, err
	}
	if len(envelope.Illusts) == 0 {
		return nil, fmt.Errorf("没有搜索结果")
	}
	return envelope.Illusts, nil
}

func (p *nsfwPlugin) pixivUser(ctx context.Context, cfg nsfwConfig, uid int64, page int) ([]pixivIllust, error) {
	var envelope pixivEnvelope
	query := url.Values{"id": {strconv.FormatInt(uid, 10)}, "page": {strconv.Itoa(page)}}
	if err := p.pixivGet(ctx, cfg, "user_illust", query, &envelope); err != nil {
		return nil, err
	}
	if len(envelope.Illusts) == 0 {
		return nil, fmt.Errorf("画师没有作品")
	}
	return envelope.Illusts, nil
}

func (p *nsfwPlugin) pixivRelated(ctx context.Context, cfg nsfwConfig, pid int64) ([]pixivIllust, error) {
	var envelope pixivEnvelope
	if err := p.pixivGet(ctx, cfg, "related", url.Values{"id": {strconv.FormatInt(pid, 10)}}, &envelope); err != nil {
		return nil, err
	}
	if len(envelope.Illusts) == 0 {
		return nil, fmt.Errorf("没有相关作品")
	}
	return envelope.Illusts, nil
}

func (p *nsfwPlugin) pixivTags(ctx context.Context, cfg nsfwConfig) (string, error) {
	var payload struct {
		TrendTags []struct {
			Tag            string `json:"tag"`
			TranslatedName string `json:"translated_name"`
		} `json:"trend_tags"`
	}
	if cfg.APIBase == "" {
		return "", fmt.Errorf("未配置 api_base")
	}
	target := cfg.APIBase + "/api/pixiv/tags"
	headers := map[string]string{}
	if cfg.PixivToken != "" {
		headers["Authorization"] = "Bearer " + cfg.PixivToken
	} else if cfg.APIToken != "" {
		headers["Authorization"] = "Bearer " + cfg.APIToken
	}
	if err := fetchJSON(ctx, p.client(cfg), "GET", target, headers, nil, &payload); err != nil {
		return "", err
	}
	if len(payload.TrendTags) == 0 {
		return "", fmt.Errorf("没有热门 Tag")
	}
	var b strings.Builder
	b.WriteString("P站热门 Tag")
	for i, tag := range payload.TrendTags {
		if i >= 15 {
			break
		}
		name := tag.Tag
		if tag.TranslatedName != "" {
			name += "（" + tag.TranslatedName + "）"
		}
		b.WriteString("\n· " + name)
	}
	return b.String(), nil
}

type setuResponse struct {
	Error string `json:"error"`
	Data  []struct {
		PID    int64    `json:"pid"`
		Title  string   `json:"title"`
		Author string   `json:"author"`
		R18    bool     `json:"r18"`
		Tags   []string `json:"tags"`
		URLs   struct {
			Original string `json:"original"`
			Regular  string `json:"regular"`
		} `json:"urls"`
	} `json:"data"`
}

func (p *nsfwPlugin) setu(ctx context.Context, c *sdk.Context, cfg nsfwConfig, count int, tag string) ([]imageItem, error) {
	if cfg.SetuAPIBase == "" {
		return nil, fmt.Errorf("未配置 setu_api_base")
	}
	body := map[string]any{"r18": 0, "num": count, "size": []string{"original"}}
	if cfg.R18 {
		body["r18"] = 1
	}
	if tag != "" {
		body["tag"] = []string{tag}
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	var payload setuResponse
	if err := fetchJSON(ctx, p.client(cfg), "POST", cfg.SetuAPIBase, nil, encoded, &payload); err != nil {
		return nil, err
	}
	if payload.Error != "" {
		return nil, fmt.Errorf("%s", payload.Error)
	}
	items := make([]imageItem, 0, len(payload.Data))
	for _, item := range payload.Data {
		target := item.URLs.Original
		if target == "" {
			target = item.URLs.Regular
		}
		if target == "" {
			continue
		}
		items = append(items, imageItem{URL: target, Referer: "https://www.pixiv.net/", Label: item.Title})
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("没有返回图片")
	}
	return items, nil
}

type bikaComic struct {
	ID     string
	Title  string
	Author string
}

func walkComics(value any, out *[]bikaComic, seen map[string]bool) {
	switch node := value.(type) {
	case map[string]any:
		id := firstString(node, "id", "_id", "comic_id", "comicId")
		title := firstString(node, "title", "name", "comic_name")
		if id != "" && title != "" && !seen[id] {
			seen[id] = true
			*out = append(*out, bikaComic{ID: id, Title: title, Author: firstString(node, "author", "artist", "author_name")})
		}
		for _, child := range node {
			walkComics(child, out, seen)
		}
	case []any:
		for _, child := range node {
			walkComics(child, out, seen)
		}
	}
}

func firstString(node map[string]any, keys ...string) string {
	for _, key := range keys {
		switch value := node[key].(type) {
		case string:
			if strings.TrimSpace(value) != "" {
				return strings.TrimSpace(value)
			}
		case float64:
			return strconv.FormatInt(int64(value), 10)
		}
	}
	return ""
}

func (p *nsfwPlugin) bikaGet(ctx context.Context, cfg nsfwConfig, endpoint string, query url.Values, out any) error {
	if cfg.APIBase == "" {
		return fmt.Errorf("未配置 api_base")
	}
	target := cfg.APIBase + "/api/bika/" + endpoint
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	headers := map[string]string{"x-image-quality": cfg.BikaQuality}
	if cfg.APIToken != "" {
		headers["Authorization"] = "Bearer " + cfg.APIToken
	}
	return fetchJSON(ctx, p.client(cfg), "GET", target, headers, nil, out)
}

func (p *nsfwPlugin) bikaSearch(ctx context.Context, cfg nsfwConfig, keyword string) (string, error) {
	var payload any
	if err := p.bikaGet(ctx, cfg, "advanced_search", url.Values{"keyword": {keyword}, "page": {"1"}}, &payload); err != nil {
		return "", err
	}
	var comics []bikaComic
	walkComics(payload, &comics, map[string]bool{})
	if len(comics) == 0 {
		return "", fmt.Errorf("没有搜索结果")
	}
	var b strings.Builder
	b.WriteString("哔咔搜索：" + keyword)
	for i, comic := range comics {
		if i >= 10 {
			break
		}
		fmt.Fprintf(&b, "\n· %s（ID %s）", comic.Title, comic.ID)
		if comic.Author != "" {
			b.WriteString(" · " + comic.Author)
		}
	}
	b.WriteString("\n使用 #椰奶bika看 <ID> 查看。")
	return b.String(), nil
}

func (p *nsfwPlugin) bikaView(ctx context.Context, cfg nsfwConfig, comicID string, page int) (string, []imageItem, error) {
	var detail any
	if err := p.bikaGet(ctx, cfg, "comic_detail", url.Values{"id": {comicID}}, &detail); err != nil {
		return "", nil, err
	}
	var comics []bikaComic
	walkComics(detail, &comics, map[string]bool{})
	// Prefer the exact id match; only fall back to the first non-empty title
	// so an unrelated leading result cannot discard the real one.
	title := ""
	for _, comic := range comics {
		if comic.ID == comicID && comic.Title != "" {
			title = comic.Title
			break
		}
		if title == "" && comic.Title != "" {
			title = comic.Title
		}
	}
	if title == "" {
		title = fmt.Sprintf("哔咔漫画 %s", comicID)
	}
	var pagePayload any
	if err := p.bikaGet(ctx, cfg, "comic_page", url.Values{"id": {comicID}, "page": {strconv.Itoa(page)}}, &pagePayload); err != nil {
		return "", nil, err
	}
	imageURL := firstImageURL(pagePayload)
	if imageURL == "" {
		return "", nil, fmt.Errorf("没有找到可用的页面图片")
	}
	return fmt.Sprintf("哔咔：%s\n第 %d 页", title, page), []imageItem{{URL: imageURL}}, nil
}

func firstImageURL(value any) string {
	switch node := value.(type) {
	case map[string]any:
		for _, key := range []string{"url", "path", "image", "media", "image_url"} {
			if raw, ok := node[key].(string); ok {
				raw = strings.TrimSpace(raw)
				if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
					return raw
				}
			}
		}
		for _, child := range node {
			if found := firstImageURL(child); found != "" {
				return found
			}
		}
	case []any:
		for _, child := range node {
			if found := firstImageURL(child); found != "" {
				return found
			}
		}
	}
	return ""
}
