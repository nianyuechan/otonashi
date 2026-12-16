package deer

import "github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"

// ConfigSchema exposes the single switch deer reads per event. The rest of the
// command surface is static rules and needs no operator settings.
func (p *deerPlugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "鹿管/管道小游戏",
		Fields: []sdk.ConfigField{{
			Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用",
			Description: "关闭后不再响应鹿管相关指令",
		}},
	}
}
