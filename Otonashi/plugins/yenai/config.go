package yenai

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// Group is the domain directory and descriptor prefix of this plugin group.
	Group = "yenai"
	// AssistantID covers notifications, assistant actions, request ledger,
	// member snapshots and the help entry.
	AssistantID = "yenai.assistant"
	// StateID is the standalone image status card.
	StateID = "yenai.state"
	// NSFWID is the default-off, explicitly-gated adult content slice.
	NSFWID = "yenai.nsfw"
	// Version is reported by every descriptor in this group.
	Version = "0.1.0"
	// Priority runs before logier's command slices so the literal "#椰奶"
	// family is never shadowed, while remaining below the core routers.
	Priority = 4900
)

const (
	defaultNotifyGroup        = int64(0)
	defaultCommentRunes       = 60
	defaultRequestRetention   = 30
	defaultRecallStoreSeconds = 600
	defaultStateTitle         = "音无 · 状态"
	defaultMaxNSFWImages      = 4
	defaultNSFWTimeoutSecond  = 20
	defaultNSFWAPIBase        = "https://hibiapi.dengfenglai.icu"
	defaultSetuAPIBase        = "https://api.lolicon.app/setu/v2"
)

type assistantConfig struct {
	Enabled               bool
	NotifyEnabled         bool
	NotifyGroup           int64
	RecallForwardGroup    bool
	RecallForwardPrivate  bool
	RecallStoreSeconds    int
	RecallForwardMasters  []int64
	RecallAvatar          bool
	QuotedRecall          bool
	QuotedRecallMemberBot bool
	OnRequest             bool
	OnMemberChange        bool
	OnBan                 bool
	OnAdminChange         bool
	OnFriendChange        bool
	OnPrivatePoke         bool
	MaxCommentRunes       int
	RequestRetentionDays  int
}

func defaultAssistantConfig() assistantConfig {
	return assistantConfig{
		Enabled:               true,
		NotifyEnabled:         true,
		RecallStoreSeconds:    defaultRecallStoreSeconds,
		RecallForwardMasters:  []int64{},
		RecallAvatar:          true,
		QuotedRecall:          true,
		QuotedRecallMemberBot: true,
		OnRequest:             true,
		OnMemberChange:        true,
		OnBan:                 true,
		OnAdminChange:         true,
		OnFriendChange:        true,
		OnPrivatePoke:         true,
		MaxCommentRunes:       defaultCommentRunes,
		RequestRetentionDays:  defaultRequestRetention,
	}
}

func loadAssistantConfig(view sdk.ConfigView) assistantConfig {
	cfg := defaultAssistantConfig()
	readBool(view, "enabled", &cfg.Enabled)
	readBool(view, "notify_enabled", &cfg.NotifyEnabled)
	readInt64(view, "notify_group", &cfg.NotifyGroup)
	readBool(view, "recall_forward_group", &cfg.RecallForwardGroup)
	readBool(view, "recall_forward_private", &cfg.RecallForwardPrivate)
	readInt(view, "recall_store_seconds", &cfg.RecallStoreSeconds)
	readInt64List(view, "recall_forward_masters", &cfg.RecallForwardMasters)
	readBool(view, "recall_avatar", &cfg.RecallAvatar)
	readBool(view, "quoted_recall", &cfg.QuotedRecall)
	readBool(view, "quoted_recall_member_bot", &cfg.QuotedRecallMemberBot)
	readBool(view, "on_request", &cfg.OnRequest)
	readBool(view, "on_member_change", &cfg.OnMemberChange)
	readBool(view, "on_ban", &cfg.OnBan)
	readBool(view, "on_admin_change", &cfg.OnAdminChange)
	readBool(view, "on_friend_change", &cfg.OnFriendChange)
	readBool(view, "on_private_poke", &cfg.OnPrivatePoke)
	readInt(view, "max_comment_runes", &cfg.MaxCommentRunes)
	readInt(view, "request_retention_days", &cfg.RequestRetentionDays)
	if cfg.MaxCommentRunes < 0 {
		cfg.MaxCommentRunes = 0
	}
	if cfg.MaxCommentRunes > 200 {
		cfg.MaxCommentRunes = 200
	}
	if cfg.RequestRetentionDays < 1 {
		cfg.RequestRetentionDays = 1
	}
	if cfg.RequestRetentionDays > 365 {
		cfg.RequestRetentionDays = 365
	}
	if cfg.NotifyGroup < 0 {
		cfg.NotifyGroup = 0
	}
	if cfg.RecallStoreSeconds < 60 {
		cfg.RecallStoreSeconds = 60
	}
	if cfg.RecallStoreSeconds > 86400 {
		cfg.RecallStoreSeconds = 86400
	}
	cfg.RecallForwardMasters = uniquePositiveIDs(cfg.RecallForwardMasters)
	return cfg
}

func uniquePositiveIDs(values []int64) []int64 {
	seen := make(map[int64]struct{}, len(values))
	result := make([]int64, 0, len(values))
	for _, value := range values {
		if value <= 0 {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

type stateConfig struct {
	Enabled bool
	Title   string
}

func defaultStateConfig() stateConfig {
	return stateConfig{Enabled: true, Title: defaultStateTitle}
}

func loadStateConfig(view sdk.ConfigView) stateConfig {
	cfg := defaultStateConfig()
	readBool(view, "enabled", &cfg.Enabled)
	readString(view, "title", &cfg.Title)
	cfg.Title = strings.TrimSpace(cfg.Title)
	if cfg.Title == "" {
		cfg.Title = defaultStateTitle
	}
	if len([]rune(cfg.Title)) > 40 {
		cfg.Title = string([]rune(cfg.Title)[:40])
	}
	return cfg
}

type nsfwConfig struct {
	Enabled        bool
	APIBase        string
	SetuAPIBase    string
	APIToken       string
	PixivToken     string
	BikaUsername   string
	BikaPassword   string
	AllowUsers     []int64
	AllowGroups    []int64
	R18            bool
	MaxImages      int
	TimeoutSeconds int
	BikaQuality    string
}

func defaultNSFWConfig() nsfwConfig {
	return nsfwConfig{
		APIBase:        defaultNSFWAPIBase,
		SetuAPIBase:    defaultSetuAPIBase,
		MaxImages:      defaultMaxNSFWImages,
		TimeoutSeconds: defaultNSFWTimeoutSecond,
		BikaQuality:    "medium",
	}
}

func loadNSFWConfig(view sdk.ConfigView) nsfwConfig {
	cfg := defaultNSFWConfig()
	readBool(view, "enabled", &cfg.Enabled)
	readString(view, "api_base", &cfg.APIBase)
	readString(view, "setu_api_base", &cfg.SetuAPIBase)
	// Secrets are only read here for outbound authentication. They are never
	// logged, returned, or written into replies.
	readString(view, "api_token", &cfg.APIToken)
	readString(view, "pixiv_token", &cfg.PixivToken)
	readString(view, "bika_username", &cfg.BikaUsername)
	readString(view, "bika_password", &cfg.BikaPassword)
	readInt64List(view, "allow_users", &cfg.AllowUsers)
	readInt64List(view, "allow_groups", &cfg.AllowGroups)
	readBool(view, "r18", &cfg.R18)
	readInt(view, "max_images", &cfg.MaxImages)
	readInt(view, "timeout_seconds", &cfg.TimeoutSeconds)
	readString(view, "bika_quality", &cfg.BikaQuality)
	cfg.APIBase = strings.TrimRight(strings.TrimSpace(cfg.APIBase), "/")
	cfg.SetuAPIBase = strings.TrimSpace(cfg.SetuAPIBase)
	if cfg.MaxImages < 1 {
		cfg.MaxImages = 1
	}
	if cfg.MaxImages > 10 {
		cfg.MaxImages = 10
	}
	if cfg.TimeoutSeconds < 3 {
		cfg.TimeoutSeconds = 3
	}
	if cfg.TimeoutSeconds > 60 {
		cfg.TimeoutSeconds = 60
	}
	switch cfg.BikaQuality {
	case "low", "medium", "high", "original":
	default:
		cfg.BikaQuality = "medium"
	}
	return cfg
}

func (c nsfwConfig) allowed(userID, groupID int64) bool {
	if containsID(c.AllowUsers, userID) {
		return true
	}
	return groupID > 0 && containsID(c.AllowGroups, groupID)
}

func containsID(ids []int64, want int64) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

func readRaw(view sdk.ConfigView, key string) (json.RawMessage, bool) {
	if view == nil {
		return nil, false
	}
	return view.Get(key)
}

func readBool(view sdk.ConfigView, key string, out *bool) {
	raw, ok := readRaw(view, key)
	if !ok || json.Unmarshal(raw, out) != nil {
		return
	}
}

func readString(view sdk.ConfigView, key string, out *string) {
	raw, ok := readRaw(view, key)
	if !ok || json.Unmarshal(raw, out) != nil {
		return
	}
}

func readInt(view sdk.ConfigView, key string, out *int) {
	raw, ok := readRaw(view, key)
	if !ok || json.Unmarshal(raw, out) != nil {
		return
	}
}

func readInt64(view sdk.ConfigView, key string, out *int64) {
	raw, ok := readRaw(view, key)
	if !ok || json.Unmarshal(raw, out) != nil {
		return
	}
}

func readInt64List(view sdk.ConfigView, key string, out *[]int64) {
	raw, ok := readRaw(view, key)
	if !ok {
		return
	}
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return
	}
	values := make([]int64, 0, len(entries))
	for _, entry := range entries {
		var number int64
		if json.Unmarshal(entry, &number) == nil {
			if number > 0 {
				values = append(values, number)
			}
			continue
		}
		var text string
		if json.Unmarshal(entry, &text) == nil {
			if number, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64); err == nil && number > 0 {
				values = append(values, number)
			}
		}
	}
	*out = values
}

func assistantSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "椰奶助手：事件通知、主动发送、申请登记与只读成员查询",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用助手"},
			{Key: "notify_enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "事件通知"},
			{Key: "notify_group", Kind: sdk.ConfigFieldInt, Default: int64(0), Min: bound(0), Title: "通知群号"},
			{Key: "recall_forward_group", Kind: sdk.ConfigFieldBool, Default: false, Title: "群撤回转发主人"},
			{Key: "recall_forward_private", Kind: sdk.ConfigFieldBool, Default: false, Title: "好友撤回转发主人"},
			{Key: "recall_store_seconds", Kind: sdk.ConfigFieldInt, Default: defaultRecallStoreSeconds, Min: bound(60), Max: bound(86400), Title: "撤回暂存秒数"},
			{Key: "recall_forward_masters", Kind: sdk.ConfigFieldList, Default: []string{}, Title: "撤回转发主人（可选覆写）", Description: "留空回落核心 plugins.masters；填写后只发给这里列出的 QQ"},
			{
				Key:         "recall_avatar",
				Kind:        sdk.ConfigFieldBool,
				Default:     true,
				Title:       "撤回通知附带头像",
				Description: "群或好友撤回转发主人时附带群头像或好友头像（获取或发送失败自动降级纯文本）",
			},
			{Key: "quoted_recall", Kind: sdk.ConfigFieldBool, Default: true, Title: "非主人引用撤回", Description: "允许非主人引用 #撤回：群管/群主撤回群消息，成员撤回机器人消息；主人始终走系统 #撤回"},
			{Key: "quoted_recall_member_bot", Kind: sdk.ConfigFieldBool, Default: true, Title: "允许群友撤回机器人消息", Description: "关闭后仅群管理/群主与主人可引用 #撤回"},
			{Key: "on_request", Kind: sdk.ConfigFieldBool, Default: true, Title: "播报申请"},
			{Key: "on_member_change", Kind: sdk.ConfigFieldBool, Default: true, Title: "播报进退群"},
			{Key: "on_ban", Kind: sdk.ConfigFieldBool, Default: true, Title: "播报禁言"},
			{Key: "on_admin_change", Kind: sdk.ConfigFieldBool, Default: true, Title: "播报管理变动"},
			{Key: "on_friend_change", Kind: sdk.ConfigFieldBool, Default: true, Title: "播报好友新增"},
			{Key: "on_private_poke", Kind: sdk.ConfigFieldBool, Default: true, Title: "播报好友戳一戳"},
			{Key: "max_comment_runes", Kind: sdk.ConfigFieldInt, Default: defaultCommentRunes, Min: bound(0), Max: bound(200), Title: "申请附言长度"},
			{Key: "request_retention_days", Kind: sdk.ConfigFieldInt, Default: defaultRequestRetention, Min: bound(1), Max: bound(365), Title: "申请保留天数"},
		},
	}
}

func stateSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "椰奶状态卡：账号、会话、宿主与运行态只读快照（#椰奶状态 / #椰奶状态pro）",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用状态卡"},
			{Key: "title", Kind: sdk.ConfigFieldString, Default: defaultStateTitle, Title: "卡片标题"},
		},
	}
}

func nsfwSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "椰奶 NSFW 子组（默认关闭，需白名单双重门禁）",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: false, Title: "启用 NSFW"},
			{Key: "api_base", Kind: sdk.ConfigFieldString, Default: defaultNSFWAPIBase, Title: "HibiAPI 地址"},
			{Key: "setu_api_base", Kind: sdk.ConfigFieldString, Default: defaultSetuAPIBase, Title: "Setu 接口地址"},
			{Key: "api_token", Kind: sdk.ConfigFieldString, Default: "", Secret: true, Title: "接口令牌"},
			{Key: "pixiv_token", Kind: sdk.ConfigFieldString, Default: "", Secret: true, Title: "Pixiv 令牌"},
			{Key: "bika_username", Kind: sdk.ConfigFieldString, Default: "", Secret: true, Title: "哔咔账号"},
			{Key: "bika_password", Kind: sdk.ConfigFieldString, Default: "", Secret: true, Title: "哔咔密码"},
			{Key: "allow_users", Kind: sdk.ConfigFieldList, Default: []string{}, Title: "允许用户"},
			{Key: "allow_groups", Kind: sdk.ConfigFieldList, Default: []string{}, Title: "允许群"},
			{Key: "r18", Kind: sdk.ConfigFieldBool, Default: false, Title: "允许 R18"},
			{Key: "max_images", Kind: sdk.ConfigFieldInt, Default: defaultMaxNSFWImages, Min: bound(1), Max: bound(10), Title: "单次图片数"},
			{Key: "timeout_seconds", Kind: sdk.ConfigFieldInt, Default: defaultNSFWTimeoutSecond, Min: bound(3), Max: bound(60), Title: "请求超时"},
			{Key: "bika_quality", Kind: sdk.ConfigFieldEnum, Default: "medium", Enum: []string{"low", "medium", "high", "original"}, Title: "哔咔画质"},
		},
	}
}

func bound(value float64) *float64 { return &value }
