package genshinhistory

import (
	"encoding/json"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	defaultCooldownSeconds  = 5
	defaultCacheTTLMinutes  = 30
	maxCooldownSeconds      = 300
	maxCacheTTLMinutes      = 1440
	minCacheTTLMinutes      = 0
	defaultCooldownDuration = defaultCooldownSeconds * time.Second
	defaultCacheTTL         = defaultCacheTTLMinutes * time.Minute
)

// Config is the resolved per-event view of the genshinhistory settings block.
type Config struct {
	Enabled      bool
	UsePicture   bool
	GroupEnabled bool
	Cooldown     time.Duration
	CacheTTL     time.Duration
}

func configFor(view sdk.ConfigView) Config {
	cfg := Config{
		Enabled:      true,
		UsePicture:   true,
		GroupEnabled: true,
		Cooldown:     defaultCooldownDuration,
		CacheTTL:     defaultCacheTTL,
	}
	if view == nil {
		return cfg
	}
	if value, ok := configBool(view, "enabled"); ok {
		cfg.Enabled = value
	}
	if value, ok := configBool(view, "use_picture"); ok {
		cfg.UsePicture = value
	}
	if value, ok := configBool(view, "group_enabled"); ok {
		cfg.GroupEnabled = value
	}
	if value, ok := configInt(view, "cooldown_seconds"); ok {
		if value < 0 {
			value = 0
		}
		if value > maxCooldownSeconds {
			value = maxCooldownSeconds
		}
		cfg.Cooldown = time.Duration(value) * time.Second
	}
	if value, ok := configInt(view, "cache_ttl_minutes"); ok {
		if value < minCacheTTLMinutes {
			value = minCacheTTLMinutes
		}
		if value > maxCacheTTLMinutes {
			value = maxCacheTTLMinutes
		}
		cfg.CacheTTL = time.Duration(value) * time.Minute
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

func floatBound(value float64) *float64 {
	return &value
}

func configSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "原史：查询米游社观测枢原神百科词条（角色、武器、圣遗物、书籍、地名等），支持 760px 晶透浅色玻璃卡片与纯文本兜底",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用", Description: "关闭后该插件不再响应，下一次消息即生效"},
			{Key: "use_picture", Kind: sdk.ConfigFieldBool, Default: true, Title: "图片卡片", Description: "关闭或渲染不可用时自动退回标题、摘要与观测枢链接的纯文本回复"},
			{Key: "group_enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "群聊启用", Description: "关闭后仅在私聊响应，群聊中静默让行"},
			{Key: "cooldown_seconds", Kind: sdk.ConfigFieldInt, Default: defaultCooldownSeconds, Min: floatBound(0), Max: floatBound(maxCooldownSeconds), Title: "冷却秒数", Description: "同一账号同一用户的查询冷却，0 表示不限制"},
			{Key: "cache_ttl_minutes", Kind: sdk.ConfigFieldInt, Default: defaultCacheTTLMinutes, Min: floatBound(minCacheTTLMinutes), Max: floatBound(maxCacheTTLMinutes), Title: "缓存时长（分钟）", Description: "词条查询结果的进程内缓存时长，0 表示不缓存"},
		},
	}
}
