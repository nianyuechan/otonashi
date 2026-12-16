package rconsole

import "github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"

// ConfigSchema describes the settings rconsole reads on every command
// (plugins.settings["rconsole"]). It is metadata for the control plane; the
// plugin remains the only decider of defaults and fallbacks.
func (p *plugin) ConfigSchema() sdk.ConfigSchema {
	min := float64(1)
	max := float64(512)
	return sdk.ConfigSchema{
		Description: "控制台风格命令（帮助、状态、插件列表等）",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用"},
			{
				Key: "send_video", Kind: sdk.ConfigFieldBool, Default: true, Title: "发送视频",
				Description: "关闭后 #视频 只返回链接，不下载上传",
			},
			{
				Key: "max_video_mb", Kind: sdk.ConfigFieldInt, Default: defaultMaxVideoMB,
				Min: &min, Max: &max, Title: "视频大小上限（MB）",
			},
		},
	}
}
