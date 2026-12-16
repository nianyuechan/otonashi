package speech

// config.go owns the effective settings of one event. Layers, highest first:
// the QQ-group override written by a master (cfg:<account>), then the
// control-plane / YAML ConfigView, then the defaults below.

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// PluginID is the stable identifier of the speech statistics slice.
	PluginID = "speech"
	// Version is reported by Descriptor.
	Version = "0.1.0"
	// Priority runs after builtin.system (20) and before logier (30+) and
	// memes.core (38): the meme generator uses an Accept hook and returns
	// AcceptReturn on a keyword hit, so statistics must run first to see every
	// real group message.
	Priority = 29
	// RuleCooldown gates the image commands so a burst cannot flood go-render.
	RuleCooldown = 3 * time.Second
)

const (
	defaultDisplayCount       = 20
	defaultGlobalDisplayCount = 10
	maxDisplayCount           = 50
	maxGlobalDisplayCount     = 30
)

type speechConfig struct {
	Enabled                 bool
	RecordMessage           bool
	EnableWordCount         bool
	OnlyTextMessages        bool
	CountBotMessages        bool
	DisplayCount            int
	GlobalStatsDisplayCount int
	UsePicture              bool
	UseForward              bool
	AchievementsEnabled     bool
	UnlockNotify            bool
	OnlyNotifyRare          bool
	CustomAchievementsJSON  string
}

func defaultConfig() speechConfig {
	return speechConfig{
		Enabled:                 true,
		RecordMessage:           true,
		EnableWordCount:         true,
		DisplayCount:            defaultDisplayCount,
		GlobalStatsDisplayCount: defaultGlobalDisplayCount,
		UsePicture:              true,
		AchievementsEnabled:     true,
		UnlockNotify:            true,
		OnlyNotifyRare:          true,
	}
}

// override is the JSON shape stored under cfg:<account>. Pointer fields keep
// "not written here" distinct from "explicitly false/0".
type configOverride struct {
	DisplayCount            *int    `json:"display_count,omitempty"`
	GlobalStatsDisplayCount *int    `json:"global_stats_display_count,omitempty"`
	RecordMessage           *bool   `json:"record_message,omitempty"`
	UseForward              *bool   `json:"use_forward,omitempty"`
	UsePicture              *bool   `json:"use_picture,omitempty"`
	UnlockNotify            *bool   `json:"unlock_notify,omitempty"`
	OnlyNotifyRare          *bool   `json:"only_notify_rare,omitempty"`
	AchievementsEnabled     *bool   `json:"achievements_enabled,omitempty"`
	CountBotMessages        *bool   `json:"count_bot_messages,omitempty"`
	OnlyTextMessages        *bool   `json:"only_text_messages,omitempty"`
	EnableWordCount         *bool   `json:"enable_word_count,omitempty"`
	CustomAchievementsJSON  *string `json:"custom_achievements_json,omitempty"`
}

func (o configOverride) apply(cfg *speechConfig) {
	if o.DisplayCount != nil {
		cfg.DisplayCount = *o.DisplayCount
	}
	if o.GlobalStatsDisplayCount != nil {
		cfg.GlobalStatsDisplayCount = *o.GlobalStatsDisplayCount
	}
	if o.RecordMessage != nil {
		cfg.RecordMessage = *o.RecordMessage
	}
	if o.UseForward != nil {
		cfg.UseForward = *o.UseForward
	}
	if o.UsePicture != nil {
		cfg.UsePicture = *o.UsePicture
	}
	if o.UnlockNotify != nil {
		cfg.UnlockNotify = *o.UnlockNotify
	}
	if o.OnlyNotifyRare != nil {
		cfg.OnlyNotifyRare = *o.OnlyNotifyRare
	}
	if o.AchievementsEnabled != nil {
		cfg.AchievementsEnabled = *o.AchievementsEnabled
	}
	if o.CountBotMessages != nil {
		cfg.CountBotMessages = *o.CountBotMessages
	}
	if o.OnlyTextMessages != nil {
		cfg.OnlyTextMessages = *o.OnlyTextMessages
	}
	if o.EnableWordCount != nil {
		cfg.EnableWordCount = *o.EnableWordCount
	}
	if o.CustomAchievementsJSON != nil {
		cfg.CustomAchievementsJSON = *o.CustomAchievementsJSON
	}
}

func loadConfig(ctx overrideReader, view sdk.ConfigView) speechConfig {
	cfg := defaultConfig()
	cfg.Enabled = readBool(view, "enabled", cfg.Enabled)
	cfg.RecordMessage = readBool(view, "record_message", cfg.RecordMessage)
	cfg.EnableWordCount = readBool(view, "enable_word_count", cfg.EnableWordCount)
	cfg.OnlyTextMessages = readBool(view, "only_text_messages", cfg.OnlyTextMessages)
	cfg.CountBotMessages = readBool(view, "count_bot_messages", cfg.CountBotMessages)
	cfg.DisplayCount = readInt(view, "display_count", cfg.DisplayCount)
	cfg.GlobalStatsDisplayCount = readInt(view, "global_stats_display_count", cfg.GlobalStatsDisplayCount)
	cfg.UsePicture = readBool(view, "use_picture", cfg.UsePicture)
	cfg.UseForward = readBool(view, "use_forward", cfg.UseForward)
	cfg.AchievementsEnabled = readBool(view, "achievements_enabled", cfg.AchievementsEnabled)
	cfg.UnlockNotify = readBool(view, "unlock_notify", cfg.UnlockNotify)
	cfg.OnlyNotifyRare = readBool(view, "only_notify_rare", cfg.OnlyNotifyRare)
	cfg.CustomAchievementsJSON = readString(view, "custom_achievements_json", cfg.CustomAchievementsJSON)
	if ctx != nil {
		if raw, err := ctx.overrideJSON(); err == nil && len(raw) > 0 {
			var override configOverride
			if json.Unmarshal(raw, &override) == nil {
				override.apply(&cfg)
			}
		}
	}
	return clampConfig(cfg)
}

// overrideReader is the tiny seam that keeps loadConfig testable without a
// KVStore.
type overrideReader interface {
	overrideJSON() ([]byte, error)
}

func clampConfig(cfg speechConfig) speechConfig {
	if cfg.DisplayCount < 1 {
		cfg.DisplayCount = 1
	}
	if cfg.DisplayCount > maxDisplayCount {
		cfg.DisplayCount = maxDisplayCount
	}
	if cfg.GlobalStatsDisplayCount < 3 {
		cfg.GlobalStatsDisplayCount = 3
	}
	if cfg.GlobalStatsDisplayCount > maxGlobalDisplayCount {
		cfg.GlobalStatsDisplayCount = maxGlobalDisplayCount
	}
	cfg.CustomAchievementsJSON = strings.TrimSpace(cfg.CustomAchievementsJSON)
	if len(cfg.CustomAchievementsJSON) > customAchievementsLimit {
		cfg.CustomAchievementsJSON = ""
	}
	return cfg
}

func readRaw(view sdk.ConfigView, key string) (json.RawMessage, bool) {
	if view == nil {
		return nil, false
	}
	return view.Get(key)
}

func readBool(view sdk.ConfigView, key string, fallback bool) bool {
	raw, ok := readRaw(view, key)
	if !ok {
		return fallback
	}
	var value bool
	if json.Unmarshal(raw, &value) != nil {
		return fallback
	}
	return value
}

func readInt(view sdk.ConfigView, key string, fallback int) int {
	raw, ok := readRaw(view, key)
	if !ok {
		return fallback
	}
	var value int
	if json.Unmarshal(raw, &value) != nil {
		return fallback
	}
	return value
}

func readString(view sdk.ConfigView, key string, fallback string) string {
	raw, ok := readRaw(view, key)
	if !ok {
		return fallback
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return fallback
	}
	return value
}

func readInt64List(view sdk.ConfigView, key string) []int64 {
	raw, ok := readRaw(view, key)
	if !ok {
		return nil
	}
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	values := make([]int64, 0, len(entries))
	for _, entry := range entries {
		var number int64
		if json.Unmarshal(entry, &number) == nil && number > 0 {
			values = append(values, number)
			continue
		}
		var text string
		if json.Unmarshal(entry, &text) == nil {
			if parsed, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64); err == nil && parsed > 0 {
				values = append(values, parsed)
			}
		}
	}
	return values
}

func configSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "水群统计：群聊发言排行、个人统计与分级成就系统",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用水群统计"},
			{Key: "record_message", Kind: sdk.ConfigFieldBool, Default: true, Title: "记录群发言数据"},
			{Key: "enable_word_count", Kind: sdk.ConfigFieldBool, Default: true, Title: "统计消息字数"},
			{Key: "only_text_messages", Kind: sdk.ConfigFieldBool, Default: false, Title: "仅统计纯文本消息"},
			{Key: "count_bot_messages", Kind: sdk.ConfigFieldBool, Default: false, Title: "计入机器人自身消息"},
			{Key: "display_count", Kind: sdk.ConfigFieldInt, Default: defaultDisplayCount, Min: bound(1), Max: bound(maxDisplayCount), Title: "排行榜显示人数"},
			{Key: "global_stats_display_count", Kind: sdk.ConfigFieldInt, Default: defaultGlobalDisplayCount, Min: bound(3), Max: bound(maxGlobalDisplayCount), Title: "全局统计每页群数"},
			{Key: "use_picture", Kind: sdk.ConfigFieldBool, Default: true, Title: "卡片图片输出"},
			{Key: "use_forward", Kind: sdk.ConfigFieldBool, Default: false, Title: "文本模式使用合并转发"},
			{Key: "achievements_enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用水群成就系统"},
			{Key: "unlock_notify", Kind: sdk.ConfigFieldBool, Default: true, Title: "成就解锁群内通知"},
			{Key: "only_notify_rare", Kind: sdk.ConfigFieldBool, Default: true, Title: "仅通知史诗/传说/特殊成就"},
			{Key: "custom_achievements_json", Kind: sdk.ConfigFieldString, Default: "", Title: "群专属成就定义 JSON（分群覆写用）", Description: "数组，单群最多 32 条；pattern 使用 RE2，整段不超过 32 KiB"},
		},
	}
}

func bound(value float64) *float64 { return &value }
