package wordcloud

import (
	"encoding/json"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type config struct {
	enabled                  bool
	minimum, limit, cooldown int
	extra                    map[string]bool
}

func (*plugin) ConfigSchema() sdk.ConfigSchema {
	number := func(x float64) *float64 { return &x }
	return sdk.ConfigSchema{Description: "按上海日期统计群聊词频与活跃时段，保留 14 天。", Fields: []sdk.ConfigField{
		{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用采集与查询", Description: "关闭后停止统计群聊词频与活跃时段，也不再响应词云和周报指令。"},
		{Key: "min_word_count", Kind: sdk.ConfigFieldInt, Default: 5, Min: number(1), Max: number(300), Title: "生成所需的不同词条数"},
		{Key: "max_words", Kind: sdk.ConfigFieldInt, Default: 60, Min: number(20), Max: number(100), Title: "词云最多展示词数"},
		{Key: "cooldown_seconds", Kind: sdk.ConfigFieldInt, Default: 15, Min: number(0), Max: number(3600), Title: "同群生成冷却秒数", Description: "设为 0 关闭。"},
		{Key: "extra_stopwords", Kind: sdk.ConfigFieldString, Default: "", Title: "额外停用词", Description: "用英文或中文逗号分隔，英文忽略大小写。"},
	}}
}

func configFor(v sdk.ConfigView) config {
	cfg := config{enabled: true, minimum: 5, limit: 60, cooldown: 15}
	if v == nil {
		return cfg
	}
	read := func(key string, dst any) {
		if raw, ok := v.Get(key); ok {
			_ = json.Unmarshal(raw, dst)
		}
	}
	read("enabled", &cfg.enabled)
	read("min_word_count", &cfg.minimum)
	read("max_words", &cfg.limit)
	read("cooldown_seconds", &cfg.cooldown)
	cfg.minimum = min(300, max(1, cfg.minimum))
	cfg.limit = min(100, max(20, cfg.limit))
	cfg.cooldown = min(3600, max(0, cfg.cooldown))
	var extra string
	read("extra_stopwords", &extra)
	if extra != "" {
		cfg.extra = map[string]bool{}
		for _, s := range strings.Split(strings.ReplaceAll(extra, "，", ","), ",") {
			if s = strings.TrimSpace(s); s != "" {
				cfg.extra[strings.ToLower(s)] = true
			}
		}
	}
	return cfg
}
