package party

import (
	"encoding/json"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// Config is the per-event snapshot of party settings. Every switch defaults to
// true; malformed JSON follows the default, matching helpAvailability.
type Config struct {
	Enabled       bool
	UsePicture    bool
	DiceEnabled   bool
	GuessEnabled  bool
	TriviaEnabled bool
	StoryEnabled  bool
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
		Enabled:       readBool(view, "enabled"),
		UsePicture:    readBool(view, "use_picture"),
		DiceEnabled:   readBool(view, "dice_enabled"),
		GuessEnabled:  readBool(view, "guess_enabled"),
		TriviaEnabled: readBool(view, "trivia_enabled"),
		StoryEnabled:  readBool(view, "story_enabled"),
	}
}

func gameEnabled(cfg Config, kind string) bool {
	if !cfg.Enabled {
		return false
	}
	switch kind {
	case "dice":
		return cfg.DiceEnabled
	case "guess":
		return cfg.GuessEnabled
	case "trivia":
		return cfg.TriviaEnabled
	case "story":
		return cfg.StoryEnabled
	default:
		return true
	}
}

func configSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "群聊派对小游戏：大话骰、你说我猜、一站到底、故事接龙；全部离线运行，群聊状态按账号与群隔离保存",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用", Description: "关闭后该插件不再响应，下一次消息即生效"},
			{Key: "use_picture", Kind: sdk.ConfigFieldBool, Default: true, Title: "图片卡片", Description: "关闭或渲染不可用时自动退回纯文本，下一次消息即生效"},
			{Key: "dice_enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "大话骰开关", Description: "关闭后大话骰指令不再响应，下一次消息即生效"},
			{Key: "guess_enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "你说我猜开关", Description: "关闭后你说我猜指令不再响应，下一次消息即生效"},
			{Key: "trivia_enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "一站到底开关", Description: "关闭后一站到底指令不再响应，下一次消息即生效"},
			{Key: "story_enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "故事接龙开关", Description: "关闭后故事接龙指令不再响应，下一次消息即生效"},
		},
	}
}
