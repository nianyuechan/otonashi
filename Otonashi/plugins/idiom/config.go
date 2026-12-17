package idiom

import (
	"encoding/json"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	defaultRoundSeconds = 60
	minRoundSeconds     = 1
	maxRoundSeconds     = 600
)

// Config is the per-event snapshot of idiom game settings.
type Config struct {
	Enabled      bool
	UsePicture   bool
	RoundSeconds int
}

func configFor(view sdk.ConfigView) Config {
	cfg := Config{Enabled: true, UsePicture: true, RoundSeconds: defaultRoundSeconds}
	if view == nil {
		return cfg
	}
	if value, ok := configBool(view, "enabled"); ok {
		cfg.Enabled = value
	}
	if value, ok := configBool(view, "use_picture"); ok {
		cfg.UsePicture = value
	}
	if value, ok := configInt(view, "round_seconds"); ok {
		cfg.RoundSeconds = clampInt(value, minRoundSeconds, maxRoundSeconds)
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

func schemaFloat(value float64) *float64 { return &value }

func configSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "表情猜成语：60 秒多轮连答、本群累计排行榜与 760px 晶透浅色玻璃卡，纯离线下运行",
		Fields: []sdk.ConfigField{
			{
				Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true,
				Title: "启用", Description: "关闭后该插件不再响应，下一次消息即生效",
			},
			{
				Key: "use_picture", Kind: sdk.ConfigFieldBool, Default: true,
				Title: "图片卡片", Description: "关闭或渲染不可用时自动回退极速纯文本，下一次消息即生效",
			},
			{
				Key: "round_seconds", Kind: sdk.ConfigFieldInt, Default: defaultRoundSeconds,
				Min: schemaFloat(minRoundSeconds), Max: schemaFloat(maxRoundSeconds),
				Title: "每轮秒数", Description: "每轮倒计时秒数，默认 60；答对或跳过后刷新倒计时",
			},
		},
	}
}
