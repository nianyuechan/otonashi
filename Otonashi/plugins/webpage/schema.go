package webpage

import "github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"

// Configuration metadata for the three webpage slices (ADR 0025). The fields
// mirror exactly what loadSettingsWith/loadAutoSettings/loadGitHubSettings read;
// the plugins stay the only source of runtime defaults and clamping.

func bound(value float64) *float64 { return &value }

func baseFields(cooldownSeconds int, maxTextRunes int) []sdk.ConfigField {
	return []sdk.ConfigField{
		{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: false, Title: "启用"},
		{
			Key: "master_only", Kind: sdk.ConfigFieldBool, Default: true, Title: "仅主人可用",
			Description: "关闭后所有成员都能触发，请同时检查域名策略",
		},
		{
			Key: "allow_private_hosts", Kind: sdk.ConfigFieldBool, Default: false, Title: "允许内网地址",
			Description: "默认拒绝回环、私网与链路本地目标",
		},
		{
			Key: "always_browser_on_parse", Kind: sdk.ConfigFieldBool, Default: false,
			Title: "解析时总用浏览器",
		},
		{
			Key: "cooldown_seconds", Kind: sdk.ConfigFieldInt, Default: cooldownSeconds,
			Min: bound(0), Max: bound(300), Title: "冷却秒数",
		},
		{
			Key: "screenshot_timeout_seconds", Kind: sdk.ConfigFieldInt, Default: defaultTimeoutSecond,
			Min: bound(1), Max: bound(float64(maxTimeoutSecond)), Title: "截图超时秒数",
		},
		{
			Key: "max_text_runes", Kind: sdk.ConfigFieldInt, Default: maxTextRunes,
			Min: bound(1), Max: bound(20000), Title: "正文最大字符数",
		},
		{
			Key: "proxy_url", Kind: sdk.ConfigFieldString, Default: "", Secret: true,
			Title: "出站代理", Description: "支持 http(s)/socks5，可含凭据；回显为掩码",
		},
		{Key: "allowed_domains", Kind: sdk.ConfigFieldList, Default: []string{}, Title: "域名白名单"},
		{Key: "blocked_domains", Kind: sdk.ConfigFieldList, Default: []string{}, Title: "域名黑名单"},
		{Key: "master_bypass_domains", Kind: sdk.ConfigFieldBool, Default: true, Title: "主人绕过域名策略"},
	}
}

func (p *plugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "网页解析（主动命令）",
		Fields:      baseFields(10, defaultTextRunes),
	}
}

func (p *autoPlugin) ConfigSchema() sdk.ConfigSchema {
	fields := append(baseFields(15, defaultTextRunes),
		sdk.ConfigField{
			Key: "mode", Kind: sdk.ConfigFieldEnum, Default: string(sdk.WebpageModeExtract),
			Enum:  []string{string(sdk.WebpageModeExtract), string(sdk.WebpageModeScreenshot), string(sdk.WebpageModeBoth)},
			Title: "输出模式",
		},
		sdk.ConfigField{
			Key: "dedup_seconds", Kind: sdk.ConfigFieldInt, Default: 60,
			Min: bound(0), Max: bound(600), Title: "去重秒数",
		},
		sdk.ConfigField{Key: "reply_errors", Kind: sdk.ConfigFieldBool, Default: false, Title: "回复错误提示"},
		sdk.ConfigField{Key: "include_text", Kind: sdk.ConfigFieldBool, Default: false, Title: "附带正文"},
		sdk.ConfigField{
			Key: "screenshot_format", Kind: sdk.ConfigFieldEnum, Default: "jpeg",
			Enum: []string{"jpeg", "png"}, Title: "截图格式",
		},
		sdk.ConfigField{
			Key: "screenshot_quality", Kind: sdk.ConfigFieldInt, Default: 85,
			Min: bound(1), Max: bound(100), Title: "截图质量",
		},
	)
	return sdk.ConfigSchema{Description: "网页自动解析（裸链接）", Fields: fields}
}

func (p *githubPlugin) ConfigSchema() sdk.ConfigSchema {
	fields := append(baseFields(15, githubDefaultRunes),
		sdk.ConfigField{
			Key: "dedup_seconds", Kind: sdk.ConfigFieldInt, Default: 60,
			Min: bound(0), Max: bound(600), Title: "去重秒数",
		},
		sdk.ConfigField{Key: "reply_errors", Kind: sdk.ConfigFieldBool, Default: false, Title: "回复错误提示"},
		sdk.ConfigField{Key: "include_url", Kind: sdk.ConfigFieldBool, Default: false, Title: "附带原始链接"},
	)
	return sdk.ConfigSchema{Description: "GitHub 仓库卡片", Fields: fields}
}
