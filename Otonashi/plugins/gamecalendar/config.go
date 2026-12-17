package gamecalendar

import (
	"encoding/json"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	defaultCacheMinutes    = 30
	minCacheMinutes        = 1
	maxCacheMinutes        = 180
	defaultMaxItemsPerGame = 10
	minMaxItemsPerGame     = 3
	maxMaxItemsPerGame     = 20
)

// Config is the per-event snapshot of gamecalendar settings.
type Config struct {
	Enabled         bool
	CacheMinutes    int
	ShowUpcoming    bool
	MaxItemsPerGame int
}

func configFor(view sdk.ConfigView) Config {
	cfg := Config{
		Enabled:         true,
		CacheMinutes:    defaultCacheMinutes,
		ShowUpcoming:    true,
		MaxItemsPerGame: defaultMaxItemsPerGame,
	}
	if view == nil {
		return cfg
	}
	if value, ok := configBool(view, "enabled"); ok {
		cfg.Enabled = value
	}
	if value, ok := configInt(view, "cache_minutes"); ok {
		cfg.CacheMinutes = clampInt(value, minCacheMinutes, maxCacheMinutes)
	}
	if value, ok := configBool(view, "show_upcoming"); ok {
		cfg.ShowUpcoming = value
	}
	if value, ok := configInt(view, "max_items_per_game"); ok {
		cfg.MaxItemsPerGame = clampInt(value, minMaxItemsPerGame, maxMaxItemsPerGame)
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
		Description: "二游公共活动日历：免 Cookie 拉取原神 / 星铁 / 绝区零国服公开公告，展示当前卡池、限时活动与倒计时玻璃卡",
		Fields: []sdk.ConfigField{
			{
				Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true,
				Title: "启用", Description: "关闭后不再响应活动日历查询指令，下一次消息即生效",
			},
			{
				Key: "cache_minutes", Kind: sdk.ConfigFieldInt, Default: defaultCacheMinutes,
				Min: schemaNumber(minCacheMinutes), Max: schemaNumber(maxCacheMinutes),
				Title: "缓存分钟数", Description: "每款游戏公告列表的内存缓存有效期（1~180 分钟）",
			},
			{
				Key: "show_upcoming", Kind: sdk.ConfigFieldBool, Default: true,
				Title: "显示预告活动", Description: "开启时展示尚未开始的活动预告，关闭时仅展示进行中与即将结束项",
			},
			{
				Key: "max_items_per_game", Kind: sdk.ConfigFieldInt, Default: defaultMaxItemsPerGame,
				Min: schemaNumber(minMaxItemsPerGame), Max: schemaNumber(maxMaxItemsPerGame),
				Title: "单游戏最多条数", Description: "单款游戏日历卡片最多展示的活动条目数（3~20，卡池优先保留）",
			},
		},
	}
}
