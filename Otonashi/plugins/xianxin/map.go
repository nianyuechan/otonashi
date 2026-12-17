package xianxin

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	mapTreeCacheTTL = 30 * time.Minute
	mapMaxLabels    = 4096
	mapMaxMatches   = 8
	mapMaxHot       = 8
	officialMapURL  = "https://act.mihoyo.com/ys/app/interactive-map/index.html?mapId=2&lang=zh-cn"
	officialMapRef  = "https://bbs.mihoyo.com/"
)

type mapLabel struct {
	Name string
	Path string
}

type mapTreeCache struct {
	mu      sync.Mutex
	labels  []mapLabel
	hot     []string
	expires time.Time
	loading chan struct{}
}

func newMapTreeCache() *mapTreeCache { return &mapTreeCache{} }

func (p *plugin) mapTreeLabels(ctx context.Context) ([]mapLabel, []string, error) {
	if p == nil || p.mapTree == nil {
		return nil, nil, errors.New("xianxin: map cache is unavailable")
	}
	cache := p.mapTree
	now := p.now()
	for {
		cache.mu.Lock()
		if cache.labels != nil && now.Before(cache.expires) {
			labels, hot := cache.labels, cache.hot
			cache.mu.Unlock()
			return labels, hot, nil
		}
		if cache.loading != nil {
			wait := cache.loading
			cache.mu.Unlock()
			select {
			case <-wait:
				cache.mu.Lock()
				labels, hot := cache.labels, cache.hot
				valid := labels != nil && p.now().Before(cache.expires)
				cache.mu.Unlock()
				if valid {
					return labels, hot, nil
				}
				return nil, nil, errors.New("xianxin: map label tree is unavailable")
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
		}
		wait := make(chan struct{})
		cache.loading = wait
		cache.mu.Unlock()

		labels, hot, err := p.fetchMapTree(ctx)

		cache.mu.Lock()
		if err == nil {
			cache.labels = labels
			cache.hot = hot
			cache.expires = p.now().Add(mapTreeCacheTTL)
		}
		cache.loading = nil
		close(wait)
		cache.mu.Unlock()
		if err != nil {
			return nil, nil, err
		}
		return labels, hot, nil
	}
}

func (p *plugin) fetchMapTree(ctx context.Context) ([]mapLabel, []string, error) {
	query := url.Values{}
	query.Set("map_id", "2")
	query.Set("app_sn", "ys_obc")
	query.Set("lang", "zh-cn")
	root, err := p.getJSONWithOptions(ctx, p.mapBase, "/common/map_user/ys_obc/v1/map/label/tree", query, false, officialMapRef)
	if err != nil {
		return nil, nil, err
	}
	labels, hot := parseMapTree(root["data"])
	if len(labels) == 0 {
		return nil, nil, errors.New("xianxin: map label tree is empty")
	}
	return labels, hot, nil
}

func parseMapTree(payload any) ([]mapLabel, []string) {
	labels := make([]mapLabel, 0, 64)
	hot := make([]string, 0, mapMaxHot)
	seenHot := make(map[string]struct{}, mapMaxHot)
	addHot := func(name string) {
		if name == "" || len(hot) >= mapMaxHot {
			return
		}
		if _, exists := seenHot[name]; exists {
			return
		}
		seenHot[name] = struct{}{}
		hot = append(hot, name)
	}
	var walk func(value any, parent string, depth int)
	walk = func(value any, parent string, depth int) {
		if depth > 10 || len(labels) >= mapMaxLabels {
			return
		}
		switch typed := value.(type) {
		case []any:
			for _, item := range typed {
				walk(item, parent, depth+1)
				if len(labels) >= mapMaxLabels {
					return
				}
			}
		case map[string]any:
			name := firstNonEmpty(
				anyString(typed["name"]),
				anyString(typed["title"]),
				anyString(typed["label"]),
				anyString(typed["label_name"]),
				anyString(typed["category_name"]),
			)
			nextParent := parent
			if name != "" {
				path := name
				if parent != "" {
					path = parent + " / " + name
				}
				labels = append(labels, mapLabel{Name: name, Path: path})
				if parent == "" {
					addHot(name)
				}
				nextParent = path
			}
			if children := mapChildNodes(typed); children != nil {
				walk(children, nextParent, depth+1)
				return
			}
			if name == "" {
				for _, key := range []string{"tree", "label_list", "labels", "list", "items", "nodes", "data", "categories"} {
					if child, ok := typed[key]; ok {
						walk(child, nextParent, depth+1)
						return
					}
				}
			}
		}
	}
	walk(mapTreeNodes(payload), "", 0)
	return labels, hot
}

func mapTreeNodes(payload any) any {
	object := anyMap(payload)
	if object == nil {
		return payload
	}
	for _, key := range []string{"tree", "label_list", "labels", "list", "items", "nodes", "categories"} {
		if child, ok := object[key]; ok {
			return child
		}
	}
	return object
}

func mapChildNodes(object map[string]any) any {
	for _, key := range []string{"children", "child", "list", "labels", "label_list", "items", "nodes", "sub_labels"} {
		child, ok := object[key]
		if !ok {
			continue
		}
		switch child.(type) {
		case []any, map[string]any:
			return child
		}
	}
	return nil
}

func matchMapLabels(labels []mapLabel, keyword string) []mapLabel {
	needle := strings.ToLower(strings.TrimSpace(keyword))
	if needle == "" {
		return nil
	}
	exact := make([]mapLabel, 0, mapMaxMatches)
	contains := make([]mapLabel, 0, mapMaxMatches)
	seen := make(map[string]struct{}, mapMaxMatches*2)
	add := func(target *[]mapLabel, label mapLabel) {
		if len(*target) >= mapMaxMatches {
			return
		}
		if _, duplicate := seen[label.Path]; duplicate {
			return
		}
		seen[label.Path] = struct{}{}
		*target = append(*target, label)
	}
	for _, label := range labels {
		name := strings.ToLower(label.Name)
		if name == needle {
			add(&exact, label)
			continue
		}
		if strings.Contains(name, needle) || strings.Contains(strings.ToLower(label.Path), needle) {
			add(&contains, label)
		}
	}
	result := make([]mapLabel, 0, mapMaxMatches)
	added := make(map[string]struct{}, mapMaxMatches)
	appendResult := func(label mapLabel) {
		if len(result) >= mapMaxMatches {
			return
		}
		if _, duplicate := added[label.Path]; duplicate {
			return
		}
		added[label.Path] = struct{}{}
		result = append(result, label)
	}
	for _, label := range exact {
		appendResult(label)
	}
	for _, label := range contains {
		appendResult(label)
	}
	return result
}

func formatMapReply(labels []mapLabel, hot []string, keyword string) string {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		hotNames := make([]string, 0, mapMaxHot)
		for _, name := range hot {
			if name = strings.TrimSpace(name); name != "" && len(hotNames) < mapMaxHot {
				hotNames = append(hotNames, name)
			}
		}
		if len(hotNames) == 0 {
			hotNames = []string{"神瞳", "宝箱", "任务"}
		}
		return strings.Join([]string{
			"【原神官方互动地图】",
			"主入口：" + officialMapURL,
			"热门分类：" + strings.Join(hotNames, "、"),
			"用法：#大地图 关键词（例如 #大地图 神瞳、#大地图 宝箱）",
		}, "\n")
	}
	matches := matchMapLabels(labels, keyword)
	if len(matches) == 0 {
		return fmt.Sprintf("没有找到与「%s」匹配的大地图分类，换个关键词试试（例如：神瞳、宝箱、任务）。\n官方互动地图：%s", keyword, officialMapURL)
	}
	lines := []string{"【原神官方互动地图】", "匹配分类："}
	for _, match := range matches {
		lines = append(lines, "- "+match.Path)
	}
	lines = append(lines, "地图入口："+officialMapURL)
	return strings.Join(lines, "\n")
}

func (p *plugin) handleMap(ctx context.Context, c *sdk.Context, command parsedCommand) (sdk.Result, error) {
	labels, hot, err := p.mapTreeLabels(ctx)
	if err != nil {
		if p.logger != nil {
			p.logger.Warn("xianxin map label tree request failed", "error", err)
		}
		return pluginkit.ReplyText(ctx, c, "米游社大地图暂时不可用，请稍后再试～")
	}
	return pluginkit.ReplyText(ctx, c, formatMapReply(labels, hot, command.keyword))
}
