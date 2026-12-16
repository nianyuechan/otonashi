package logier

import "github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"

// Plugin configuration metadata (ADR 0025). Every built-in logier slice reads
// its settings from plugins.settings[<plugin id>] on each event, so the schema
// below is the control plane's form description, not a second source of truth.
// Fields that are structured command lists (logier.customapi commands and
// logier.emojihub blacklist) are intentionally not declared: the control plane
// preserves them as opaque stored keys, and they stay YAML-edited. The help
// plugin's plugin_covers mapping is declared as a list of pluginID=path entries
// so operators can edit it in the control plane; the parser still accepts the
// legacy YAML map form.

func enabledOnly(description string) sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: description,
		Fields: []sdk.ConfigField{{
			Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true,
			Title: "启用", Description: "关闭后该切片不再响应，下一次消息即生效",
		}},
	}
}

func floatBound(value float64) *float64 { return &value }

func (p *Plugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "戳一戳表情回应",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用"},
			{
				Key: "reply_mode", Kind: sdk.ConfigFieldString, Default: replyModeAuto,
				Title:       "回复模式",
				Description: "auto=有真实图库或自定义提供者时沿用原逻辑、无图库时用内置文案；text=文字；poke_back=反戳（失败回退文字）；emoji=表情",
			},
			{
				Key: "emoji_rate", Kind: sdk.ConfigFieldFloat, Default: defaultEmojiRate,
				Min: floatBound(0), Max: floatBound(1), Title: "表情概率",
				Description: "0 表示只发文字，1 表示只发表情",
			},
			{
				Key: "category", Kind: sdk.ConfigFieldString, Default: defaultCategory,
				Title: "表情分类", Description: "按内置表情目录选择分类，留空回退默认分类",
			},
		},
	}
}

func (p *signPlugin) ConfigSchema() sdk.ConfigSchema { return enabledOnly("每日签到卡片") }

func (p *fortunePlugin) ConfigSchema() sdk.ConfigSchema { return enabledOnly("今日运势") }

func (p *marryPlugin) ConfigSchema() sdk.ConfigSchema { return enabledOnly("今日老婆") }

func (p *suanGuaPlugin) ConfigSchema() sdk.ConfigSchema { return enabledOnly("算卦") }

func (p *tarotPlugin) ConfigSchema() sdk.ConfigSchema { return enabledOnly("塔罗牌") }

func (p *helpPlugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "帮助菜单",
		Fields: []sdk.ConfigField{
			{
				Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true,
				Title: "启用", Description: "关闭后该切片不再响应，下一次消息即生效",
			},
			{
				Key: "plugin_covers", Kind: sdk.ConfigFieldList,
				Title:       "插件封面映射",
				Description: "每项形如 pluginID=本地路径；兼容既有 YAML map 写法。支持 png/jpg/jpeg/webp，单文件 512 KiB、单边 2048 px。",
			},
		},
	}
}

func (p *cpMakerPlugin) ConfigSchema() sdk.ConfigSchema { return enabledOnly("今日 CP") }

func (p *welcomePlugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "进退群提醒",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用"},
			{
				Key: "avatar_enabled", Kind: sdk.ConfigFieldBool, Default: true,
				Title: "显示头像", Description: "关闭后退化为纯文字提醒",
			},
		},
	}
}

func (p *exitPlugin) ConfigSchema() sdk.ConfigSchema { return enabledOnly("退群播报") }

func (p *helloPlugin) ConfigSchema() sdk.ConfigSchema { return enabledOnly("问候语") }

func (p *emojiHubPlugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "表情包仓库（blacklist 结构化列表保留在 YAML 中）",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用"},
			{
				Key: "custom_rate", Kind: sdk.ConfigFieldFloat, Default: 0,
				Min: floatBound(0), Max: floatBound(1), Title: "自定义图概率",
				Description: "0 表示关闭自定义图分支，1 表示优先使用自定义图",
			},
		},
	}
}

func (p *customAPIPlugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "自定义命令（commands 结构化列表保留在 YAML 中，不在此处编辑）",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用"},
		},
	}
}

// IllustrationConfigSchema is the shared resource namespace used by sign,
// fortune, welcome and the other card providers. It is registered explicitly
// by the app (not through ConfigSchemaProvider) because it has no plugin
// instance. Only keys actually read by illustration.go are declared.
//
// illustration_dir, sources, illustration_urls and avatar_source are ordinary
// operator settings: a local directory or a source URL is meant to be read
// back, so they are not declared Secret. Real credentials stay expressed by
// Secret: true. When a URL accidentally embeds userinfo (user:pass@), the
// control plane masks that userinfo on read and restores it on write.
// There is deliberately no directory listing or file browser: operators type a
// value and the provider performs its own absolute-path and bounded-image
// validation.
func IllustrationConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "签到、运势、欢迎等卡片共用的图库、远程图源与头像配置（共享资源，无插件生命周期）",
		Fields: []sdk.ConfigField{
			{
				Key: "illustration_dir", Kind: sdk.ConfigFieldString,
				Title:       "本地图库目录",
				Description: "本地图片目录路径，默认 ./data/illustrations（不支持浏览目录）",
			},
			{
				Key: "sources", Kind: sdk.ConfigFieldList,
				Title:       "旧版图源列表",
				Description: "旧版图源列表，可混填本地路径与 http(s) URL",
			},
			{
				Key: "illustration_urls", Kind: sdk.ConfigFieldList,
				Title:       "远程图源 URL",
				Description: "远程图源 URL 列表，开启「启用远程图源」后生效",
			},
			{
				Key: "remote_illustration_enabled", Kind: sdk.ConfigFieldBool, Default: false,
				Title: "启用远程图源", Description: "关闭时只读本地图库；开启后仍需远程 URL 或 sources 中存在 http(s) 条目。",
			},
			{
				Key: "remote_enabled", Kind: sdk.ConfigFieldBool, Default: false,
				Title:       "旧版远程开关",
				Description: "兼容别名，仅在 remote_illustration_enabled 未设置时生效；新配置请使用上方规范键。",
			},
			{
				Key: "allow_private_hosts", Kind: sdk.ConfigFieldBool, Default: false,
				Title: "允许内网图源", Description: "默认拒绝回环、私网与链路本地地址；仅本机假服务或受控内网开启。",
			},
			{
				Key: "remote_batch_interval", Kind: sdk.ConfigFieldString, Default: "48h",
				Title:       "远程批次刷新间隔",
				Description: "Go duration（如 48h、90m）或秒数；非法值回退 48h。",
			},
			{
				Key: "avatar_enabled", Kind: sdk.ConfigFieldBool, Default: false,
				Title: "签到显示头像", Description: "开启后按账号拉取 QQ 头像；失败回退首字占位。",
			},
			{
				Key: "avatar_source", Kind: sdk.ConfigFieldString,
				Title:       "头像 URL 模板",
				Description: "头像 URL 模板，必须且只能包含一个 {user_id}",
			},
		},
	}
}
