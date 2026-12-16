package bakery

import (
	"encoding/json"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type Config struct {
	Enabled    bool
	UsePicture bool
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
		Enabled:    readBool(view, "enabled"),
		UsePicture: readBool(view, "use_picture"),
	}
}

func configSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "面包商店与群内排行：买面包、啃面包保持纯文本快回，帮助/记录/排行可渲染清亮冰晶玻璃卡片",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用", Description: "关闭后该插件不再响应，下一次消息即生效"},
			{Key: "use_picture", Kind: sdk.ConfigFieldBool, Default: true, Title: "图片卡片", Description: "关闭或渲染不可用时自动退回等价纯文本，下一次消息即生效"},
		},
	}
}
