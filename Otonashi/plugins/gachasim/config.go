package gachasim

import (
	"encoding/json"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	defaultDailyPink   = 10
	defaultDailyBlue   = 10
	maxDailyQuota      = 100000
	maxConfiguredNames = 200
	maxNameRunes       = 48
)

var (
	defaultUp5RoleBanner1  = []string{"芙宁娜"}
	defaultUp5RoleBanner2  = []string{"闲云"}
	defaultUp4Role         = []string{"夏沃蕾", "嘉明", "伊安珊"}
	defaultUp5Weapon       = []string{"静水流涌之辉", "鹤鸣余音"}
	defaultUp4Weapon       = []string{"钟剑", "西风猎弓", "匣里灭辰"}
	defaultStandard5Role   = []string{"刻晴", "莫娜", "七七", "迪卢克", "琴"}
	defaultStandard5Weapon = []string{"天空之翼", "阿莫斯之弓", "风鹰剑", "狼的末路"}
	defaultStandard4Role   = []string{"香菱", "行秋", "班尼特", "菲谢尔", "砂糖"}
	defaultStandard4Weapon = []string{"祭礼剑", "祭礼弓", "笛剑", "雨裁"}
	defaultStandard3Weapon = []string{"冷刃", "黎明神剑", "黑缨枪", "讨龙英杰谭"}
)

// Config is the resolved per-event snapshot of the plugin settings. Every list
// is a plain text name list; no image, font or remote resource is referenced.
type Config struct {
	Enabled               bool
	UsePicture            bool
	Up5RoleBanner1        []string
	Up5RoleBanner2        []string
	Up4Role               []string
	Up5Weapon             []string
	Up4Weapon             []string
	Standard5Role         []string
	Standard5Weapon       []string
	Standard4Role         []string
	Standard4Weapon       []string
	Standard3Weapon       []string
	DailyPink             int
	DailyBlue             int
	WeeklySecondFiveBonus bool
}

func cloneStrings(values []string) []string {
	return append([]string(nil), values...)
}

func defaultConfig() Config {
	return Config{
		Enabled:               true,
		UsePicture:            true,
		Up5RoleBanner1:        cloneStrings(defaultUp5RoleBanner1),
		Up5RoleBanner2:        cloneStrings(defaultUp5RoleBanner2),
		Up4Role:               cloneStrings(defaultUp4Role),
		Up5Weapon:             cloneStrings(defaultUp5Weapon),
		Up4Weapon:             cloneStrings(defaultUp4Weapon),
		Standard5Role:         cloneStrings(defaultStandard5Role),
		Standard5Weapon:       cloneStrings(defaultStandard5Weapon),
		Standard4Role:         cloneStrings(defaultStandard4Role),
		Standard4Weapon:       cloneStrings(defaultStandard4Weapon),
		Standard3Weapon:       cloneStrings(defaultStandard3Weapon),
		DailyPink:             defaultDailyPink,
		DailyBlue:             defaultDailyBlue,
		WeeklySecondFiveBonus: true,
	}
}

func configFor(view sdk.ConfigView) Config {
	cfg := defaultConfig()
	if view == nil {
		return cfg
	}
	cfg.Enabled = readConfigBool(view, "enabled", true)
	cfg.UsePicture = readConfigBool(view, "use_picture", true)
	cfg.WeeklySecondFiveBonus = readConfigBool(view, "weekly_second_five_bonus", true)
	cfg.DailyPink = clampInt(readConfigInt(view, "daily_pink", defaultDailyPink), 0, maxDailyQuota)
	cfg.DailyBlue = clampInt(readConfigInt(view, "daily_blue", defaultDailyBlue), 0, maxDailyQuota)
	cfg.Up5RoleBanner1 = readConfigList(view, "up5_role_banner1", defaultUp5RoleBanner1)
	cfg.Up5RoleBanner2 = readConfigList(view, "up5_role_banner2", defaultUp5RoleBanner2)
	cfg.Up4Role = readConfigList(view, "up4_role", defaultUp4Role)
	cfg.Up5Weapon = readConfigList(view, "up5_weapon", defaultUp5Weapon)
	cfg.Up4Weapon = readConfigList(view, "up4_weapon", defaultUp4Weapon)
	cfg.Standard5Role = readConfigList(view, "standard5_role", defaultStandard5Role)
	cfg.Standard5Weapon = readConfigList(view, "standard5_weapon", defaultStandard5Weapon)
	cfg.Standard4Role = readConfigList(view, "standard4_role", defaultStandard4Role)
	cfg.Standard4Weapon = readConfigList(view, "standard4_weapon", defaultStandard4Weapon)
	cfg.Standard3Weapon = readConfigList(view, "standard3_weapon", defaultStandard3Weapon)
	return cfg
}

func readConfigBool(view sdk.ConfigView, key string, fallback bool) bool {
	raw, ok := view.Get(key)
	if !ok {
		return fallback
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return fallback
	}
	return value
}

func readConfigInt(view sdk.ConfigView, key string, fallback int) int {
	raw, ok := view.Get(key)
	if !ok {
		return fallback
	}
	var value int
	if err := json.Unmarshal(raw, &value); err != nil {
		return fallback
	}
	return value
}

func readConfigList(view sdk.ConfigView, key string, fallback []string) []string {
	raw, ok := view.Get(key)
	if !ok {
		return cloneStrings(fallback)
	}
	var values []string
	if err := json.Unmarshal(raw, &values); err != nil {
		return cloneStrings(fallback)
	}
	normalized := normalizeNameList(values)
	if len(normalized) == 0 {
		return cloneStrings(fallback)
	}
	return normalized
}

func normalizeNameList(values []string) []string {
	result := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		name := strings.TrimSpace(value)
		name = strings.Join(strings.Fields(name), " ")
		if name == "" {
			continue
		}
		runes := []rune(name)
		if len(runes) > maxNameRunes {
			name = string(runes[:maxNameRunes])
		}
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		result = append(result, name)
		if len(result) >= maxConfiguredNames {
			break
		}
	}
	return result
}

func clampInt(value, low, high int) int {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

func schemaFloat(value float64) *float64 { return &value }

func configSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "纯 Go 净室三池抽卡模拟器：角色活动祈愿（1/2 期）、武器活动祈愿与常驻祈愿；支持保底、50/50、定轨命定值、每日蓝粉球与 760px 晶透浅色玻璃卡，全部素材自绘",
		Fields: []sdk.ConfigField{
			{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用", Description: "关闭后插件不再响应任何指令，下一次消息即生效"},
			{Key: "use_picture", Kind: sdk.ConfigFieldBool, Default: true, Title: "图片卡片", Description: "关闭或渲染不可用时自动回退为等价纯文本，下一次消息即生效"},
			{Key: "up5_role_banner1", Kind: sdk.ConfigFieldList, Default: cloneStrings(defaultUp5RoleBanner1), Title: "UP 五星角色（角色池 1 期）", Description: "纯文本名称列表，留空回退默认名单"},
			{Key: "up5_role_banner2", Kind: sdk.ConfigFieldList, Default: cloneStrings(defaultUp5RoleBanner2), Title: "UP 五星角色（角色池 2 期）", Description: "纯文本名称列表，留空回退默认名单"},
			{Key: "up4_role", Kind: sdk.ConfigFieldList, Default: cloneStrings(defaultUp4Role), Title: "UP 四星角色", Description: "角色池 UP 四星纯文本名称列表，留空回退默认名单"},
			{Key: "up5_weapon", Kind: sdk.ConfigFieldList, Default: cloneStrings(defaultUp5Weapon), Title: "UP 五星武器", Description: "武器池 UP 五星纯文本名称列表，前两项用于定轨 1/2，留空回退默认名单"},
			{Key: "up4_weapon", Kind: sdk.ConfigFieldList, Default: cloneStrings(defaultUp4Weapon), Title: "UP 四星武器", Description: "武器池 UP 四星纯文本名称列表，留空回退默认名单"},
			{Key: "standard5_role", Kind: sdk.ConfigFieldList, Default: cloneStrings(defaultStandard5Role), Title: "常驻五星角色", Description: "常驻与歪 50/50 时使用的五星角色纯文本名称列表"},
			{Key: "standard5_weapon", Kind: sdk.ConfigFieldList, Default: cloneStrings(defaultStandard5Weapon), Title: "常驻五星武器", Description: "常驻与歪 50/50 时使用的五星武器纯文本名称列表"},
			{Key: "standard4_role", Kind: sdk.ConfigFieldList, Default: cloneStrings(defaultStandard4Role), Title: "常驻四星角色", Description: "四星常驻角色纯文本名称列表"},
			{Key: "standard4_weapon", Kind: sdk.ConfigFieldList, Default: cloneStrings(defaultStandard4Weapon), Title: "常驻四星武器", Description: "四星常驻武器纯文本名称列表"},
			{Key: "standard3_weapon", Kind: sdk.ConfigFieldList, Default: cloneStrings(defaultStandard3Weapon), Title: "常驻三星武器", Description: "三星武器纯文本名称列表"},
			{Key: "daily_pink", Kind: sdk.ConfigFieldInt, Default: defaultDailyPink, Min: schemaFloat(0), Max: schemaFloat(maxDailyQuota), Title: "每日纠缠之缘（粉球）配额", Description: "每日凌晨 4 点日切后自动发放的粉球数量，用于角色池与武器池"},
			{Key: "daily_blue", Kind: sdk.ConfigFieldInt, Default: defaultDailyBlue, Min: schemaFloat(0), Max: schemaFloat(maxDailyQuota), Title: "每日相遇之缘（蓝球）配额", Description: "每日凌晨 4 点日切后自动发放的蓝球数量，用于常驻池"},
			{Key: "weekly_second_five_bonus", Kind: sdk.ConfigFieldBool, Default: true, Title: "周第二金加成", Description: "开启后，每周第二个五星会触发概率加成（角色/常驻 ×2，武器 ×3）"},
		},
	}
}
