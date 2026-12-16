package stats

import "github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"

func bound(value float64) *float64 { return &value }

// ConfigSchema mirrors loadSettings. Window keeps the stable English keys; the
// Chinese aliases remain available to chat commands, not to the form.
func (p *plugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "触发统计与排行",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用"},
			{Key: "master_only", Kind: sdk.ConfigFieldBool, Default: false, Title: "仅主人可用"},
			{
				Key: "top_n", Kind: sdk.ConfigFieldInt, Default: 10,
				Min: bound(3), Max: bound(20), Title: "榜单长度",
			},
			{
				Key: "window", Kind: sdk.ConfigFieldEnum, Default: string(WindowDay),
				Enum:  []string{string(WindowTotal), string(WindowMonth), string(WindowDay)},
				Title: "默认时间窗口",
			},
			{
				Key: "cooldown_seconds", Kind: sdk.ConfigFieldInt, Default: 3,
				Min: bound(0), Max: bound(600), Title: "冷却秒数",
			},
			{Key: "show_footnotes", Kind: sdk.ConfigFieldBool, Default: true, Title: "显示脚注"},
		},
	}
}
