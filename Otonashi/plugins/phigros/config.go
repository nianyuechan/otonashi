// Package phigros implements a clean-room Phigros rhythm-game helper plugin
// (phase 3): crystal-glass help card, RKS calculation and reverse target
// calculation, song lookup card, constant table, random chart picker, tips,
// TapTap cloud-save binding (#phi绑定/#phi解绑/#phi更新), the crystal-glass B30
// score card, the single-song personal score card and two mini games
// (猜曲绘 / 开字母). It depends only on the Go standard library, the public
// plugin SDK and pluginkit.
package phigros

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// Plugin identity and dispatch slot. Priority 53 sits right after gachasim
// (52) and pixiv (51) so narrow #phi / #phigros rules never shadow established
// plugins.
const (
	PluginID = "phigros"
	Version  = "1.2.0"
	Priority = 53
)

const (
	defaultCacheTTLMinutes = 60
	minCacheTTLMinutes     = 5
	maxCacheTTLMinutes     = 1440

	defaultMaxTableResults = 20
	minMaxTableResults     = 5
	maxMaxTableResults     = 50

	defaultTimeoutMS = 10000
	minTimeoutMS     = 2000
	maxTimeoutMS     = 30000

	fallbackCatalogNotice = "当前使用内置样例曲库（可在控制面配置 data_url）"
)

var (
	defaultLocalDataDirs    = []string{"data/phigros/info", "Otonashi/data/phigros/info"}
	defaultIllustrationDirs = []string{
		"data/phigros/ill",
		"Otonashi/data/phigros/ill",
		"data/phigros/illLow",
		"Otonashi/data/phigros/illLow",
	}
	// Low-resolution bands for the B30 grid are probed before the hi-res
	// directories so a 30-cover card stays small.
	defaultLowResIllustrationDirs = []string{
		"data/phigros/illLow",
		"Otonashi/data/phigros/illLow",
	}
)

// BackgroundImageRequest identifies the event asking for the help backdrop.
// Store is the plugin-scoped KVStore so the provider can reuse its cache.
type BackgroundImageRequest struct {
	AccountID int64
	GroupID   int64
	UserID    int64
	Store     sdk.KVStore
}

// BackgroundImage carries the inline card URI and the unscaled bytes kept for
// origin support, mirroring the shared card-background bridge without
// importing internal packages.
type BackgroundImage struct {
	URI          string
	Original     []byte
	OriginalMIME string
}

// Options injects optional test seams (HTTP client, renderer, clock) and the
// shared illustration backdrop provider for the help card. Production callers
// use New().
type Options struct {
	HTTPClient                *http.Client
	Renderer                  sdk.Renderer
	Now                       func() time.Time
	BackgroundImageWithOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
	// TapTapBaseURL overrides the TapTap/LeanCloud cloud-save API base URL;
	// tests point it at a local httptest server. Empty selects the public
	// endpoint.
	TapTapBaseURL string
	// RandIntn overrides the randomness used by the mini games (song picks and
	// artwork crop geometry); tests inject deterministic sequences. Nil uses
	// math/rand.Intn.
	RandIntn func(n int) int
}

// Config is the resolved per-event snapshot of the phigros plugin settings.
type Config struct {
	Enabled                 bool
	DataURL                 string
	LocalDataDir            string
	IllustrationDir         string
	IllustrationURLTemplate string
	CacheTTLMinutes         int
	MaxTableResults         int
	AllowPrivateURL         bool
	TimeoutMS               int
}

func defaultConfig() Config {
	return Config{
		Enabled:         true,
		CacheTTLMinutes: defaultCacheTTLMinutes,
		MaxTableResults: defaultMaxTableResults,
		TimeoutMS:       defaultTimeoutMS,
	}
}

func parseConfig(view sdk.ConfigView) Config {
	cfg := defaultConfig()
	if view == nil {
		return cfg
	}
	cfg.Enabled = readConfigBool(view, "enabled", cfg.Enabled)
	cfg.DataURL = strings.TrimSpace(readConfigString(view, "data_url", ""))
	cfg.LocalDataDir = strings.TrimSpace(readConfigString(view, "local_data_dir", ""))
	cfg.IllustrationDir = strings.TrimSpace(readConfigString(view, "illustration_dir", ""))
	cfg.IllustrationURLTemplate = strings.TrimSpace(readConfigString(view, "illustration_url_template", ""))
	if ttl, ok := readConfigInt(view, "cache_ttl_minutes"); ok {
		cfg.CacheTTLMinutes = clampInt(ttl, minCacheTTLMinutes, maxCacheTTLMinutes)
	}
	if limit, ok := readConfigInt(view, "max_table_results"); ok {
		cfg.MaxTableResults = clampInt(limit, minMaxTableResults, maxMaxTableResults)
	}
	cfg.AllowPrivateURL = readConfigBool(view, "allow_private_url", cfg.AllowPrivateURL)
	if timeoutMS, ok := readConfigInt(view, "timeout_ms"); ok {
		cfg.TimeoutMS = clampInt(timeoutMS, minTimeoutMS, maxTimeoutMS)
	}
	return cfg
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
	minTTL := float64(minCacheTTLMinutes)
	maxTTL := float64(maxCacheTTLMinutes)
	minTable := float64(minMaxTableResults)
	maxTable := float64(maxMaxTableResults)
	minTimeout := float64(minTimeoutMS)
	maxTimeout := float64(maxTimeoutMS)
	return sdk.ConfigSchema{
		Description: "Phigros 音游工具（阶段 3）：#phi帮助晶透卡片、RKS 算分/反推、查曲卡片、定数表、随机抽曲、TapTap 云存档绑定、晶透玻璃 B30 查分卡、单曲成绩卡与小游戏（猜曲绘 / 开字母）。",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用 Phigros 工具", Description: "关闭后停止响应 #phi帮助、算分、反推、查曲、定数表、随机与 Tips 指令。"},
			{Key: "data_url", Kind: sdk.ConfigFieldString, Default: "", Title: "外部曲库 JSON 地址（可选）", Description: "仅接受 http:// 或 https:// 地址，默认拒绝私有/回环地址；留空或拉取失败时回退到内置样例曲库。"},
			{Key: "local_data_dir", Kind: sdk.ConfigFieldString, Default: "", Title: "本地曲库目录（可选）", Description: "包含 info.csv、difficulty.csv 与可选 nicklist.yaml 的目录；留空时自动探测 data/phigros/info 与 Otonashi/data/phigros/info。"},
			{Key: "illustration_dir", Kind: sdk.ConfigFieldString, Default: "", Title: "本地曲绘目录（可选）", Description: "存放曲绘图片（png/jpg/jpeg/webp）的目录；本地读图上限 8 MiB。留空时自动探测 data/phigros/ill、Otonashi/data/phigros/ill（高清原图优先）与 data/phigros/illLow、Otonashi/data/phigros/illLow（回退）。"},
			{Key: "illustration_url_template", Kind: sdk.ConfigFieldString, Default: "", Title: "远程曲绘 URL 模板（可选）", Description: "含 {id} 占位符的 http(s) URL 模板；仅在本地曲绘未命中且显式配置时启用，复用 SSRF 防护与 4 MiB 上限。"},
			{Key: "cache_ttl_minutes", Kind: sdk.ConfigFieldInt, Default: defaultCacheTTLMinutes, Min: &minTTL, Max: &maxTTL, Title: "曲库缓存时长（分钟）", Description: "外部曲库 JSON 的内存缓存有效期，范围 5–1440 分钟。"},
			{Key: "max_table_results", Kind: sdk.ConfigFieldInt, Default: defaultMaxTableResults, Min: &minTable, Max: &maxTable, Title: "定数表最大返回条数", Description: "#phi定数 单次返回的最大谱面条目数，范围 5–50。"},
			{Key: "allow_private_url", Kind: sdk.ConfigFieldBool, Default: false, Title: "允许私有/回环 data_url", Description: "默认关闭以防止 SSRF；仅在自建内网曲库服务或本地测试时开启。"},
			{Key: "timeout_ms", Kind: sdk.ConfigFieldInt, Default: defaultTimeoutMS, Min: &minTimeout, Max: &maxTimeout, Title: "请求超时（毫秒）", Description: "拉取外部曲库 JSON 的 HTTP 超时时间，范围 2000–30000 毫秒。"},
		},
	}
}
