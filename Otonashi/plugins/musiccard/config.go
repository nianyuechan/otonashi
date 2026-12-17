package musiccard

import (
	"encoding/json"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	defaultCooldownSeconds = 30
	minCooldownSeconds     = 0
	maxCooldownSeconds     = 600
	defaultCacheMinutes    = 30
	minCacheMinutes        = 0
	maxCacheMinutes        = 180
)

// Config is the per-event snapshot of musiccard settings.
type Config struct {
	Enabled         bool
	ShowLyric       bool
	CooldownSeconds int
	CacheMinutes    int
}

func configFor(view sdk.ConfigView) Config {
	cfg := Config{
		Enabled:         true,
		ShowLyric:       true,
		CooldownSeconds: defaultCooldownSeconds,
		CacheMinutes:    defaultCacheMinutes,
	}
	if view == nil {
		return cfg
	}
	if value, ok := configBool(view, "enabled"); ok {
		cfg.Enabled = value
	}
	if value, ok := configBool(view, "show_lyric"); ok {
		cfg.ShowLyric = value
	}
	if value, ok := configInt(view, "cooldown_seconds"); ok {
		cfg.CooldownSeconds = clampInt(value, minCooldownSeconds, maxCooldownSeconds)
	}
	if value, ok := configInt(view, "cache_minutes"); ok {
		cfg.CacheMinutes = clampInt(value, minCacheMinutes, maxCacheMinutes)
	}
	return cfg
}

func configBool(view sdk.ConfigView, key string) (bool, bool) {
	raw, ok := view.Get(key)
	if !ok {
		return false, false
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return false, false
	}
	return value, true
}

func configInt(view sdk.ConfigView, key string) (int, bool) {
	raw, ok := view.Get(key)
	if !ok {
		return 0, false
	}
	var value int
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, false
	}
	return value, true
}

func clampInt(value, low, high int) int {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

func schemaNumber(value float64) *float64 { return &value }

func configSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "音乐卡片自动解析：网易云音乐与 QQ 音乐分享链接、2~4 行精选歌词与 760px 晶透浅色玻璃卡",
		Fields: []sdk.ConfigField{
			{
				Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true,
				Title: "启用", Description: "关闭后不再自动解析音乐链接与分享卡片，下一次消息即生效",
			},
			{
				Key: "show_lyric", Kind: sdk.ConfigFieldBool, Default: true,
				Title: "显示歌词", Description: "关闭后不请求也不展示精选歌词行，下一次消息即生效",
			},
			{
				Key: "cooldown_seconds", Kind: sdk.ConfigFieldInt, Default: defaultCooldownSeconds,
				Min: schemaNumber(minCooldownSeconds), Max: schemaNumber(maxCooldownSeconds),
				Title: "冷却秒数", Description: "同一会话内同平台同曲目的去重冷却秒数，0 表示关闭冷却",
			},
			{
				Key: "cache_minutes", Kind: sdk.ConfigFieldInt, Default: defaultCacheMinutes,
				Min: schemaNumber(minCacheMinutes), Max: schemaNumber(maxCacheMinutes),
				Title: "缓存分钟数", Description: "曲目元数据与封面内存缓存时间，0 表示不缓存",
			},
		},
	}
}
