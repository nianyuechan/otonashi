package memes

import "github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"

// ConfigSchema mirrors the two keys memeConfigEnabled/BaseURLFromConfig read.
// base_url is an ordinary operator setting: the service root is meant to be
// visible, so it is not declared Secret. Real credentials stay expressed by
// Secret: true; when the URL accidentally embeds userinfo (user:pass@), the
// control plane masks that userinfo on read and restores it on write.
func (p *plugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "表情生成",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用"},
			{
				Key: "base_url", Kind: sdk.ConfigFieldString, Default: "",
				Title: "生成服务地址", Description: "meme-generator 服务根地址；留空使用内置默认",
			},
		},
	}
}
