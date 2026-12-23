// Package pixiv implements a clean-room Pixiv artwork parser and crystal
// glass card (phase 1). It depends only on the Go standard library, the
// public plugin SDK and pluginkit.
package pixiv

import (
	"encoding/json"
	"net"
	"net/url"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// Plugin identity and dispatch slot. Priority 51 sits just above the
// established extension band so the Pixiv link matcher never shadows a
// higher-priority owner that already handled the same text.
const (
	PluginID = "pixiv"
	Version  = "1.0.0"
	Priority = 51
)

const (
	defaultMaxImages = 3
	minMaxImages     = 1
	maxMaxImages     = 10

	defaultMaxNovelSegments = 3
	minMaxNovelSegments     = 1
	maxMaxNovelSegments     = 10

	defaultTimeoutMS = 12000
	minTimeoutMS     = 2000
	maxTimeoutMS     = 30000
)

// Config is the resolved per-event snapshot of the pixiv plugin settings.
type Config struct {
	Enabled          bool
	Cookie           string
	ProxyURL         string
	PximgMirror      string
	AutoParseLinks   bool
	SendImages       bool
	MaxImages        int
	SendNovelContent bool
	MaxNovelSegments int
	AllowR18         bool
	TimeoutMS        int
}

func defaultConfig() Config {
	return Config{
		Enabled:          true,
		AutoParseLinks:   true,
		SendImages:       true,
		MaxImages:        defaultMaxImages,
		SendNovelContent: true,
		MaxNovelSegments: defaultMaxNovelSegments,
		TimeoutMS:        defaultTimeoutMS,
	}
}

func parseConfig(view sdk.ConfigView) Config {
	cfg := defaultConfig()
	if view == nil {
		return cfg
	}
	cfg.Enabled = readConfigBool(view, "enabled", cfg.Enabled)
	cfg.Cookie = strings.TrimSpace(readConfigString(view, "cookie", ""))
	cfg.ProxyURL = normalizeProxyURL(readConfigString(view, "proxy_url", ""))
	cfg.PximgMirror = normalizePximgMirror(readConfigString(view, "pximg_mirror", ""))
	cfg.AutoParseLinks = readConfigBool(view, "auto_parse_links", cfg.AutoParseLinks)
	cfg.SendImages = readConfigBool(view, "send_images", cfg.SendImages)
	if maxImages, ok := readConfigInt(view, "max_images"); ok {
		cfg.MaxImages = clampInt(maxImages, minMaxImages, maxMaxImages)
	}
	cfg.SendNovelContent = readConfigBool(view, "send_novel_content", cfg.SendNovelContent)
	if maxSegments, ok := readConfigInt(view, "max_novel_segments"); ok {
		cfg.MaxNovelSegments = clampInt(maxSegments, minMaxNovelSegments, maxMaxNovelSegments)
	}
	cfg.AllowR18 = readConfigBool(view, "allow_r18", cfg.AllowR18)
	if timeoutMS, ok := readConfigInt(view, "timeout_ms"); ok {
		cfg.TimeoutMS = clampInt(timeoutMS, minTimeoutMS, maxTimeoutMS)
	}
	return cfg
}

// normalizeProxyURL keeps a well-formed http(s) proxy endpoint and drops
// anything else so a malformed value falls back to a direct connection.
func normalizeProxyURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 512 || strings.ContainsAny(raw, " \t\r\n") {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	parsed.Scheme = scheme
	return parsed.String()
}

// normalizePximgMirror validates an operator-provided i.pximg.net mirror. Only
// a bare lowercase hostname with at least one dot is accepted: no scheme,
// port, path, credentials or IP literal, so a malformed value can never point
// the image fetcher at an arbitrary endpoint.
func normalizePximgMirror(raw string) string {
	host := strings.ToLower(strings.TrimSpace(raw))
	if host == "" || len(host) > 253 {
		return ""
	}
	if strings.ContainsAny(host, " \t\r\n/\\@:?#[]") {
		return ""
	}
	if net.ParseIP(host) != nil || !strings.Contains(host, ".") {
		return ""
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ""
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return ""
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				return ""
			}
		}
	}
	return host
}

func readConfigString(view sdk.ConfigView, key, fallback string) string {
	raw, ok := view.Get(key)
	if !ok || strings.TrimSpace(string(raw)) == "null" {
		return fallback
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return fallback
	}
	return value
}

func readConfigBool(view sdk.ConfigView, key string, fallback bool) bool {
	raw, ok := view.Get(key)
	if !ok || strings.TrimSpace(string(raw)) == "null" {
		return fallback
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return fallback
	}
	return value
}

func readConfigInt(view sdk.ConfigView, key string) (int, bool) {
	raw, ok := view.Get(key)
	if !ok || strings.TrimSpace(string(raw)) == "null" {
		return 0, false
	}
	var value int
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, false
	}
	return value, true
}

func clampInt(value, minValue, maxValue int) int {
	if value < minValue {
		return minValue
	}
	if value > maxValue {
		return maxValue
	}
	return value
}

// ConfigSchema declares the operator-facing settings for the control plane.
func (*plugin) ConfigSchema() sdk.ConfigSchema {
	minImages := float64(minMaxImages)
	maxImages := float64(maxMaxImages)
	minNovelSegments := float64(minMaxNovelSegments)
	maxNovelSegments := float64(maxMaxNovelSegments)
	minTimeout := float64(minTimeoutMS)
	maxTimeout := float64(maxTimeoutMS)
	return sdk.ConfigSchema{
		Description: "Pixiv 插画/漫画/小说解析与晶透卡片：#pixiv帮助、#pid、#pnid、#pns、作品链接自动解析与插画排行榜。",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用 Pixiv 解析", Description: "关闭后停止响应 #pixiv帮助、#pid、#pnid、#pns、排行榜与 pixiv.net 作品/小说链接。"},
			{Key: "cookie", Kind: sdk.ConfigFieldString, Secret: true, Title: "Pixiv Cookie（可选）", Description: "可填写 PHPSESSID 或完整 Cookie 字符串，仅用于访问受限作品，不会写入日志或回显。"},
			{Key: "proxy_url", Kind: sdk.ConfigFieldString, Default: "", Title: "HTTP/HTTPS 代理（可选）", Description: "例如 http://127.0.0.1:7890；留空时自动跟随环境变量代理（HTTPS_PROXY / HTTP_PROXY），无环境代理时直连 Pixiv。"},
			{Key: "pximg_mirror", Kind: sdk.ConfigFieldString, Default: "", Title: "pximg 镜像域名（可选）", Description: "例如 i.pixiv.re；仅接受合法域名，留空时使用 i.pximg.net。"},
			{Key: "auto_parse_links", Kind: sdk.ConfigFieldBool, Default: true, Title: "自动解析作品链接", Description: "开启后自动识别消息中的 pixiv.net/artworks、pixiv.net/novel 作品与系列链接。"},
			{Key: "send_images", Kind: sdk.ConfigFieldBool, Default: true, Title: "发送作品图片", Description: "开启后在信息卡片之后发送作品图片，最多发送 max_images 张。"},
			{Key: "max_images", Kind: sdk.ConfigFieldInt, Default: defaultMaxImages, Min: &minImages, Max: &maxImages, Title: "最多发送图片数", Description: "多页插画或漫画最多发送的图片张数，范围 1–10。"},
			{Key: "send_novel_content", Kind: sdk.ConfigFieldBool, Default: true, Title: "发送小说正文节选", Description: "开启后在小说卡片之后发送正文节选；关闭后仅发送小说信息卡片。"},
			{Key: "max_novel_segments", Kind: sdk.ConfigFieldInt, Default: defaultMaxNovelSegments, Min: &minNovelSegments, Max: &maxNovelSegments, Title: "小说正文最多分段数", Description: "单篇小说最多发送的正文分段数，每段最多 1000 字符，范围 1–10。"},
			{Key: "allow_r18", Kind: sdk.ConfigFieldBool, Default: false, Title: "允许 R-18 作品", Description: "默认拦截 R-18 / R-18G 作品（插画与小说）；开启后放行。"},
			{Key: "timeout_ms", Kind: sdk.ConfigFieldInt, Default: defaultTimeoutMS, Min: &minTimeout, Max: &maxTimeout, Title: "请求超时（毫秒）", Description: "Pixiv API 与图片下载的超时时间，范围 2000–30000 毫秒。"},
		},
	}
}
