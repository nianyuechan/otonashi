package xianxin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

// postCategory describes one Miyoushe image forum. listGids and searchGids
// differ on purpose: upstream listed 大别野 with gids=2 but searched it with
// gids=5.
type postCategory struct {
	key        string
	forumID    string
	listGids   string
	searchGids string
}

var (
	categoryCosYS  = postCategory{key: "ys", forumID: "49", listGids: "2", searchGids: "2"}
	categoryCosDBY = postCategory{key: "dby", forumID: "47", listGids: "2", searchGids: "5"}
	categoryAcgn   = postCategory{key: "acgn", forumID: "29", listGids: "2", searchGids: "2"}
)

const (
	hotForumID   = "26"
	hotGids      = "2"
	hotPages     = 3
	postPageSize = "20"

	wikiBoard     = "ys_obc"
	strategyBoard = "ys_strategy"

	postPagePrefix = "https://www.miyoushe.com/ys/article/"
)

func postURL(postID string) string {
	if postID == "" {
		return ""
	}
	return postPagePrefix + postID
}

type imagePost struct {
	PostID  string
	Title   string
	Author  string
	LikeNum int64
	Images  []string
	URL     string
}

type hotPost struct {
	Title     string
	URL       string
	CreatedAt int64
	ReplyNum  int64
}

type wikiEntry struct {
	Title     string
	URL       string
	Tags      []string
	ContentID string
	PostID    string
	Icon      string
	Summary   string
}

// getJSON performs one bounded Miyoushe API GET through getJSONWithOptions
// using the API signature headers and the shared 2 MiB response limit.
func (p *plugin) getJSON(ctx context.Context, base *url.URL, endpoint string, query url.Values) (map[string]any, error) {
	return p.getJSONWithOptions(ctx, base, endpoint, query, true, "")
}

// getJSONWithOptions is the single bounded GET path for every Miyoushe detail
// endpoint. The caller's base was validated by parseMiyousheBase against the
// official host whitelist; redirects stay guarded by the shared HTTP client.
// api controls the DS/identity headers, referer overrides the default Referer
// only for endpoints that require a specific official page.
func (p *plugin) getJSONWithOptions(ctx context.Context, base *url.URL, endpoint string, query url.Values, api bool, referer string) (map[string]any, error) {
	if base == nil {
		return nil, errors.New("xianxin: API base is unavailable")
	}
	target := *base
	target.Path = strings.TrimRight(base.Path, "/") + endpoint
	if query != nil {
		target.RawQuery = query.Encode()
	} else {
		target.RawQuery = ""
	}
	target.Fragment = ""
	requestCtx, cancel := context.WithTimeout(ctx, pluginkit.MiyousheAPITimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, errors.New("xianxin: build Miyoushe request")
	}
	if err := pluginkit.SetMiyousheHeaders(request, "application/json", api, p.now()); err != nil {
		return nil, err
	}
	if referer != "" {
		request.Header.Set("Referer", referer)
	}
	response, err := p.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("xianxin: Miyoushe request failed: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("xianxin: Miyoushe status %d", response.StatusCode)
	}
	if response.ContentLength > pluginkit.MiyousheAPIResponseLimit {
		return nil, errors.New("xianxin: Miyoushe response exceeds 2 MiB")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, pluginkit.MiyousheAPIResponseLimit+1))
	if err != nil {
		return nil, errors.New("xianxin: Miyoushe response read failed")
	}
	if len(body) > pluginkit.MiyousheAPIResponseLimit {
		return nil, errors.New("xianxin: Miyoushe response exceeds 2 MiB")
	}
	root, err := decodeMiyousheJSON(body)
	if err != nil {
		return nil, err
	}
	if retcode := anyInt(root["retcode"]); retcode != 0 {
		return nil, fmt.Errorf("xianxin: Miyoushe retcode %d", retcode)
	}
	return root, nil
}

func (p *plugin) listImagePosts(ctx context.Context, cat postCategory) ([]imagePost, error) {
	query := url.Values{}
	query.Set("forum_id", cat.forumID)
	query.Set("gids", cat.listGids)
	query.Set("page_size", postPageSize)
	query.Set("type", "1")
	root, err := p.getJSON(ctx, p.apiBase, "/post/wapi/getImagePostList", query)
	if err != nil {
		return nil, err
	}
	list := anyMapList(anyMap(root["data"])["list"])
	posts := make([]imagePost, 0, len(list))
	for _, item := range list {
		if post, ok := buildImagePost(item); ok {
			posts = append(posts, post)
		}
	}
	return posts, nil
}

func (p *plugin) searchPosts(ctx context.Context, cat postCategory, keyword string, lastID int) ([]imagePost, error) {
	query := url.Values{}
	query.Set("forum_id", cat.forumID)
	query.Set("gids", cat.searchGids)
	query.Set("keyword", keyword)
	query.Set("last_id", strconv.Itoa(lastID))
	query.Set("size", postPageSize)
	root, err := p.getJSON(ctx, p.apiBase, "/post/wapi/searchPosts", query)
	if err != nil {
		return nil, err
	}
	list := anyMapList(anyMap(root["data"])["posts"])
	posts := make([]imagePost, 0, len(list))
	for _, item := range list {
		if post, ok := buildImagePost(item); ok {
			posts = append(posts, post)
		}
	}
	return posts, nil
}

func (p *plugin) hotPosts(ctx context.Context) ([]hotPost, error) {
	merged := make([]hotPost, 0, hotPages*20)
	for page := 1; page <= hotPages; page++ {
		query := url.Values{}
		query.Set("forum_id", hotForumID)
		query.Set("gids", hotGids)
		query.Set("is_good", "false")
		query.Set("is_hot", "true")
		query.Set("page_size", postPageSize)
		query.Set("sort_type", "2")
		query.Set("last_id", strconv.Itoa(page))
		root, err := p.getJSON(ctx, p.apiBase, "/post/wapi/getForumPostList", query)
		if err != nil {
			return nil, err
		}
		for _, item := range anyMapList(anyMap(root["data"])["list"]) {
			post := anyMap(item["post"])
			if post == nil {
				continue
			}
			title := pluginkit.CleanMiyousheText(anyString(post["subject"]))
			postID := anyString(post["post_id"])
			if title == "" || postID == "" {
				continue
			}
			stat := anyMap(item["stat"])
			merged = append(merged, hotPost{
				Title:     title,
				URL:       postURL(postID),
				CreatedAt: anyInt64(post["created_at"]),
				ReplyNum:  anyInt64(stat["reply_num"]),
			})
		}
	}
	return merged, nil
}

func (p *plugin) searchWikiContent(ctx context.Context, kind, keyword string) ([]wikiEntry, error) {
	board := wikiBoard
	if kind == commandStrategy {
		board = strategyBoard
	}
	query := url.Values{}
	query.Set("app_sn", board)
	query.Set("keyword", keyword)
	query.Set("page", "1")
	root, err := p.getJSON(ctx, p.takumiBase, "/common/blackboard/"+board+"/v1/search/content", query)
	if err != nil {
		return nil, err
	}
	list := anyMapList(anyMap(root["data"])["list"])
	entries := make([]wikiEntry, 0, len(list))
	for _, item := range list {
		title := pluginkit.CleanMiyousheText(anyString(item["title"]))
		href := strings.TrimSpace(anyString(item["bbs_url"]))
		if title == "" && href == "" {
			continue
		}
		entry := wikiEntry{
			Title:     title,
			URL:       href,
			ContentID: anyString(item["content_id"]),
			PostID:    anyString(item["post_id"]),
			Icon:      anyString(item["icon"]),
			Summary:   pluginkit.CleanMiyousheText(anyString(item["summary"])),
		}
		if entry.ContentID == "" {
			entry.ContentID = anyString(item["id"])
		}
		for _, channel := range anyMapList(item["channels"]) {
			if name := pluginkit.CleanMiyousheText(anyString(channel["name"])); name != "" {
				entry.Tags = append(entry.Tags, name)
			}
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func buildImagePost(item map[string]any) (imagePost, bool) {
	post := anyMap(item["post"])
	if post == nil {
		return imagePost{}, false
	}
	postID := anyString(post["post_id"])
	if postID == "" {
		return imagePost{}, false
	}
	title := pluginkit.CleanMiyousheText(anyString(post["subject"]))
	if title == "" {
		title = "米游社帖子"
	}
	author := pluginkit.CleanMiyousheText(anyString(anyMap(item["user"])["nickname"]))
	if author == "" {
		author = "米游社用户"
	}
	stat := anyMap(item["stat"])
	return imagePost{
		PostID:  postID,
		Title:   title,
		Author:  author,
		LikeNum: anyInt64(stat["like_num"]),
		Images:  anyStringList(post["images"]),
		URL:     postURL(postID),
	}, true
}

func decodeMiyousheJSON(payload []byte) (map[string]any, error) {
	var document any
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.UseNumber()
	if err := decoder.Decode(&document); err != nil {
		return nil, errors.New("xianxin: Miyoushe JSON is invalid")
	}
	object, ok := document.(map[string]any)
	if !ok {
		return nil, errors.New("xianxin: Miyoushe JSON is not an object")
	}
	return object, nil
}

func anyMap(value any) map[string]any {
	object, _ := value.(map[string]any)
	return object
}

func anyMapList(value any) []map[string]any {
	items, _ := value.([]any)
	result := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if object, ok := item.(map[string]any); ok {
			result = append(result, object)
		}
	}
	return result
}

func anyString(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case json.Number:
		return typed.String()
	case float64:
		return strconv.FormatInt(int64(typed), 10)
	case int64:
		return strconv.FormatInt(typed, 10)
	case int:
		return strconv.Itoa(typed)
	default:
		return ""
	}
}

func anyInt64(value any) int64 {
	switch typed := value.(type) {
	case json.Number:
		if result, err := typed.Int64(); err == nil {
			return result
		}
		if number, err := typed.Float64(); err == nil {
			return int64(number)
		}
		return 0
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

func anyInt(value any) int64 {
	return anyInt64(value)
}

func anyStringList(value any) []string {
	items, ok := value.([]any)
	if !ok {
		if single, isString := value.(string); isString && strings.TrimSpace(single) != "" {
			return []string{strings.TrimSpace(single)}
		}
		return nil
	}
	result := make([]string, 0, len(items))
	for _, item := range items {
		switch typed := item.(type) {
		case string:
			if text := strings.TrimSpace(typed); text != "" {
				result = append(result, text)
			}
		case map[string]any:
			if text := strings.TrimSpace(anyString(typed["url"])); text != "" {
				result = append(result, text)
			}
		}
	}
	return result
}

func sameLocalDate(unix int64, day time.Time) bool {
	if unix <= 0 {
		return false
	}
	local := time.Unix(unix, 0).In(day.Location())
	return local.Year() == day.Year() && local.YearDay() == day.YearDay()
}
