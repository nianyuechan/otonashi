package xianxin

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

const (
	emoticonCacheTTL   = 30 * time.Minute
	emoticonFetchLimit = 2 * time.Second
	emoticonMaxEntries = 4096
)

// emoticonCache keeps the official emoticon set table in memory. The map is
// replaced as a whole and never mutated after publication, so readers get an
// immutable snapshot without copying. Only one fetch is in flight at a time.
type emoticonCache struct {
	mu      sync.Mutex
	labels  map[string]string
	expires time.Time
	loading chan struct{}
}

func newEmoticonCache() *emoticonCache { return &emoticonCache{} }

func (p *plugin) emoticonLabels(ctx context.Context) map[string]string {
	if p == nil || p.emoticons == nil {
		return nil
	}
	cache := p.emoticons
	now := p.now()
	for {
		cache.mu.Lock()
		if cache.labels != nil && now.Before(cache.expires) {
			labels := cache.labels
			cache.mu.Unlock()
			return labels
		}
		if cache.loading != nil {
			wait := cache.loading
			cache.mu.Unlock()
			select {
			case <-wait:
				cache.mu.Lock()
				labels := cache.labels
				valid := labels != nil && p.now().Before(cache.expires)
				cache.mu.Unlock()
				if valid {
					return labels
				}
				return nil
			case <-ctx.Done():
				return nil
			}
		}
		wait := make(chan struct{})
		cache.loading = wait
		cache.mu.Unlock()

		labels, err := p.fetchEmoticonLabels(ctx)

		cache.mu.Lock()
		if err == nil {
			cache.labels = labels
			cache.expires = p.now().Add(emoticonCacheTTL)
		}
		result := cache.labels
		cache.loading = nil
		close(wait)
		cache.mu.Unlock()
		if err != nil {
			return nil
		}
		return result
	}
}

func (p *plugin) fetchEmoticonLabels(ctx context.Context) (map[string]string, error) {
	fetchCtx, cancel := context.WithTimeout(ctx, emoticonFetchLimit)
	defer cancel()
	root, err := p.getJSONWithOptions(fetchCtx, p.bbsStaticBase, "/misc/api/emoticon_set", nil, false, "")
	if err != nil {
		return nil, err
	}
	labels := make(map[string]string)
	collectEmoticonLabels(root["data"], labels, 0)
	return labels, nil
}

func collectEmoticonLabels(value any, labels map[string]string, depth int) {
	if depth > 8 || len(labels) >= emoticonMaxEntries {
		return
	}
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			collectEmoticonLabels(item, labels, depth+1)
			if len(labels) >= emoticonMaxEntries {
				return
			}
		}
	case map[string]any:
		name := firstNonEmpty(anyString(typed["name"]), anyString(typed["text"]), anyString(typed["desc"]))
		icon := firstNonEmpty(anyString(typed["icon"]), anyString(typed["url"]), anyString(typed["image"]))
		id := firstNonEmpty(anyString(typed["id"]), anyString(typed["emoticon_id"]))
		if name != "" && (icon != "" || id != "") {
			if id != "" {
				addEmoticonLabel(labels, "id:"+id, name)
			}
			if icon != "" {
				if normalized := pluginkit.NormalizeMiyousheMediaURL(icon); normalized != "" {
					addEmoticonLabel(labels, "url:"+normalized, name)
				}
			}
			addEmoticonLabel(labels, "name:"+strings.ToLower(name), name)
		}
		for _, child := range typed {
			collectEmoticonLabels(child, labels, depth+1)
			if len(labels) >= emoticonMaxEntries {
				return
			}
		}
	}
}

func addEmoticonLabel(labels map[string]string, key, label string) {
	if key == "" || label == "" || len(labels) >= emoticonMaxEntries {
		return
	}
	if _, exists := labels[key]; !exists {
		labels[key] = label
	}
}

// emoticonName maps an inline emoticon image to its table name so the card can
// show text instead of fetching another network resource.
func emoticonName(labels map[string]string, attrs, src string) string {
	if len(labels) == 0 {
		return ""
	}
	if normalized := pluginkit.NormalizeMiyousheMediaURL(src); normalized != "" {
		if name, ok := labels["url:"+normalized]; ok {
			return name
		}
	}
	id := firstNonEmpty(attrValue(attrs, "data-id"), attrValue(attrs, "data-emoticon-id"), attrValue(attrs, "emoticon-id"))
	if id != "" {
		if name, ok := labels["id:"+id]; ok {
			return name
		}
	}
	alt := strings.TrimSpace(attrValue(attrs, "alt"))
	if alt != "" {
		if name, ok := labels["name:"+strings.ToLower(alt)]; ok {
			return name
		}
	}
	if strings.Contains(strings.ToLower(attrs), "emoticon") {
		if alt != "" {
			return alt
		}
		if title := strings.TrimSpace(attrValue(attrs, "title")); title != "" {
			return title
		}
	}
	return ""
}
