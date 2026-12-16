package minigames

import (
	"encoding/json"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type Config struct {
	Enabled          bool
	UsePicture       bool
	RPSEnabled       bool
	MemoryEnabled    bool
	BlackjackEnabled bool
	SeeColorEnabled  bool
}

func readBool(view sdk.ConfigView, key string) bool {
	if view == nil {
		return true
	}
	raw, ok := view.Get(key)
	if !ok {
		return true
	}
	var value bool
	if json.Unmarshal(raw, &value) != nil {
		return true
	}
	return value
}

func configFor(view sdk.ConfigView) Config {
	return Config{
		Enabled:          readBool(view, "enabled"),
		UsePicture:       readBool(view, "use_picture"),
		RPSEnabled:       readBool(view, "rps_enabled"),
		MemoryEnabled:    readBool(view, "memory_enabled"),
		BlackjackEnabled: readBool(view, "blackjack_enabled"),
		SeeColorEnabled:  readBool(view, "seecolor_enabled"),
	}
}

func gameEnabled(cfg Config, kind string) bool {
	if !cfg.Enabled {
		return false
	}
	switch kind {
	case "rps":
		return cfg.RPSEnabled
	case "memory":
		return cfg.MemoryEnabled
	case "blackjack":
		return cfg.BlackjackEnabled
	case "seecolor":
		return cfg.SeeColorEnabled
	default:
		return true
	}
}

func configSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "休闲小游戏：猜拳、记忆练习、单人 21 点与色差找不同；支持清亮冰晶玻璃卡片、分玩法开关与纯文本回退",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用", Description: "关闭后该插件不再响应，下一次消息即生效"},
			{Key: "use_picture", Kind: sdk.ConfigFieldBool, Default: true, Title: "图片卡片", Description: "关闭或渲染不可用时自动退回等价纯文本，下一次消息即生效"},
			{Key: "rps_enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "猜拳开关", Description: "关闭后猜拳指令不再响应，下一次消息即生效"},
			{Key: "memory_enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "记忆练习开关", Description: "关闭后记忆练习指令不再响应，下一次消息即生效"},
			{Key: "blackjack_enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "21点开关", Description: "关闭后 21 点指令不再响应，下一次消息即生效"},
			{Key: "seecolor_enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "找色差开关", Description: "关闭后找色差指令不再响应，下一次消息即生效"},
		},
	}
}
