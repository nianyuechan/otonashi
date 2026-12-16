package rhythmsign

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
		Description: "节奏练习每日签：按本地自然日稳定生成 0–100 评分与一宜一忌，支持清亮冰晶玻璃卡片与纯文本回退",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用", Description: "关闭后该插件不再响应，下一次消息即生效"},
			{Key: "use_picture", Kind: sdk.ConfigFieldBool, Default: true, Title: "图片卡片", Description: "关闭或渲染不可用时自动退回等价纯文本，下一次消息即生效"},
		},
	}
}
