package daily

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	defaultPushTime     = "09:00"
	defaultCacheMinutes = 30
	defaultMaxImageMB   = 5
	maxCacheMinutes     = 1440
	maxImageMBLimit     = 10
	minImageMB          = 1
)

type config struct {
	Enabled            bool
	MoyuEnabled        bool
	NewsEnabled        bool
	BangumiPushEnabled bool
	PushTime           string
	PushGroups         []int64
	CacheMinutes       int
	MaxImageMB         int
}

func defaultConfig() config {
	return config{
		Enabled:            true,
		MoyuEnabled:        true,
		NewsEnabled:        true,
		BangumiPushEnabled: true,
		PushTime:           defaultPushTime,
		PushGroups:         []int64{},
		CacheMinutes:       defaultCacheMinutes,
		MaxImageMB:         defaultMaxImageMB,
	}
}

func configSchema() sdk.ConfigSchema {
	minCache, maxCache := float64(0), float64(maxCacheMinutes)
	minImage, maxImage := float64(minImageMB), float64(maxImageMBLimit)
	return sdk.ConfigSchema{
		Description: "每日摸鱼日历、60s 日报与番剧简报：仅访问内置白名单 HTTPS 图源/接口，支持当日缓存与定时群推送",
		Fields: []sdk.ConfigField{
			{
				Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true,
				Title: "启用", Description: "关闭后插件不再响应手动指令与定时推送，下一次消息/任务即生效",
			},
			{
				Key: "moyu_enabled", Kind: sdk.ConfigFieldBool, Default: true,
				Title: "摸鱼日历", Description: "启用手动 #摸鱼日历/#摸鱼 与定时推送摸鱼日历图",
			},
			{
				Key: "news_enabled", Kind: sdk.ConfigFieldBool, Default: true,
				Title: "60s日报", Description: "启用手动 #60s日报/#今日新闻/#真寻日报 与定时推送日报图",
			},
			{
				Key: "bangumi_push_enabled", Kind: sdk.ConfigFieldBool, Default: true,
				Title: "今日番剧推送", Description: "启用定时推送今日番剧文字简报（只读访问公开日历接口）",
			},
			{
				Key: "push_time", Kind: sdk.ConfigFieldString, Default: defaultPushTime,
				Title: "推送时间", Description: "本地时间 HH:MM（24 小时制），到达该时间后的首轮任务开始推送，默认 09:00",
			},
			{
				Key: "push_groups", Kind: sdk.ConfigFieldList, Default: []string{},
				Title: "推送群列表", Description: "群 ID 字符串列表；留空表示不主动推送",
			},
			{
				Key: "cache_minutes", Kind: sdk.ConfigFieldInt, Default: defaultCacheMinutes,
				Min: &minCache, Max: &maxCache, Title: "缓存分钟数",
				Description: "当日图片内存/KV 缓存时长（分钟），0 表示不缓存，默认 30",
			},
			{
				Key: "max_image_mb", Kind: sdk.ConfigFieldInt, Default: defaultMaxImageMB,
				Min: &minImage, Max: &maxImage, Title: "图片大小上限（MB）",
				Description: "单张日报/摸鱼图片下载上限，默认 5，最大 10",
			},
		},
	}
}

func (p *plugin) ConfigSchema() sdk.ConfigSchema { return configSchema() }

func loadConfig(view sdk.ConfigView) config {
	cfg := defaultConfig()
	if view == nil {
		return cfg
	}
	readBool(view, "enabled", &cfg.Enabled)
	readBool(view, "moyu_enabled", &cfg.MoyuEnabled)
	readBool(view, "news_enabled", &cfg.NewsEnabled)
	readBool(view, "bangumi_push_enabled", &cfg.BangumiPushEnabled)
	var pushTime string
	if readString(view, "push_time", &pushTime) {
		cfg.PushTime = normalizePushTime(pushTime)
	}
	var groups []int64
	if readInt64List(view, "push_groups", &groups) {
		cfg.PushGroups = uniquePositiveIDs(groups)
	}
	var cacheMinutes int
	if readInt(view, "cache_minutes", &cacheMinutes) {
		if cacheMinutes < 0 {
			cacheMinutes = 0
		}
		if cacheMinutes > maxCacheMinutes {
			cacheMinutes = maxCacheMinutes
		}
		cfg.CacheMinutes = cacheMinutes
	}
	var maxImageMB int
	if readInt(view, "max_image_mb", &maxImageMB) {
		if maxImageMB < minImageMB {
			maxImageMB = minImageMB
		}
		if maxImageMB > maxImageMBLimit {
			maxImageMB = maxImageMBLimit
		}
		cfg.MaxImageMB = maxImageMB
	}
	return cfg
}

func normalizePushTime(raw string) string {
	raw = strings.TrimSpace(raw)
	parts := strings.Split(raw, ":")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return defaultPushTime
	}
	hour, errHour := strconv.Atoi(parts[0])
	minute, errMinute := strconv.Atoi(parts[1])
	if errHour != nil || errMinute != nil || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return defaultPushTime
	}
	return fmt.Sprintf("%02d:%02d", hour, minute)
}

func parsePushMinutes(value string) int {
	normalized := normalizePushTime(value)
	parts := strings.Split(normalized, ":")
	hour, _ := strconv.Atoi(parts[0])
	minute, _ := strconv.Atoi(parts[1])
	return hour*60 + minute
}

func uniquePositiveIDs(values []int64) []int64 {
	seen := make(map[int64]struct{}, len(values))
	result := make([]int64, 0, len(values))
	for _, value := range values {
		if value <= 0 {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func readBool(view sdk.ConfigView, key string, target *bool) bool {
	raw, ok := view.Get(key)
	if !ok {
		return false
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return false
	}
	*target = value
	return true
}

func readString(view sdk.ConfigView, key string, target *string) bool {
	raw, ok := view.Get(key)
	if !ok {
		return false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return false
	}
	*target = value
	return true
}

func readInt(view sdk.ConfigView, key string, target *int) bool {
	raw, ok := view.Get(key)
	if !ok {
		return false
	}
	var value int
	if err := json.Unmarshal(raw, &value); err != nil {
		return false
	}
	*target = value
	return true
}

// readInt64List accepts the control-plane canonical JSON array of strings as
// well as numeric JSON items for hand-written settings documents.
func readInt64List(view sdk.ConfigView, key string, target *[]int64) bool {
	raw, ok := view.Get(key)
	if !ok {
		return false
	}
	var items []any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&items); err != nil {
		return false
	}
	values := make([]int64, 0, len(items))
	for _, item := range items {
		switch typed := item.(type) {
		case string:
			parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
			if err != nil {
				continue
			}
			values = append(values, parsed)
		case json.Number:
			parsed, err := typed.Int64()
			if err != nil {
				continue
			}
			values = append(values, parsed)
		case float64:
			if typed != float64(int64(typed)) {
				continue
			}
			values = append(values, int64(typed))
		}
	}
	*target = values
	return true
}
