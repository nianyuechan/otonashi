package profile

import "github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"

// ConfigSchema is intentionally empty: this slice is driven by the
// OTONASHI_MIAO_RESOURCE_ROOT environment variable rather than plugins.settings,
// so the control plane reports it as read-only.
func (p *plugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "喵喵面板（资源目录由 OTONASHI_MIAO_RESOURCE_ROOT 环境变量控制，无可编辑设置）",
		Fields:      []sdk.ConfigField{},
	}
}
