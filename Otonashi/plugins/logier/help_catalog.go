package logier

import (
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// helpFeatures is the static copy of the Go slices only. Every entry names the
// plugin whose live running/enabled state gates it. Unmigrated legacy entries
// (weather, scheduled images, saving emoji, ...) are deliberately absent.
// GroupOnly marks an entry whose real handler refuses private chat, so the
// catalogue and the handler cannot advertise different scenes.
var helpFeatures = []helpGroup{
	{
		Name: "今日系列",
		Items: []helpItem{
			{Title: "#今日运势 / #运势", Desc: "抽取今日运势；悔签每天限一次", PluginID: FortunePluginID, Icon: 8},
			{Title: "#签到 / #打卡", Desc: "每日签到，累计好感与群内排名", PluginID: SignPluginID, Icon: 7},
			{Title: "marry / 今日老婆", Desc: "在群里抽取今日老婆（仅群聊）", PluginID: MarryPluginID, Icon: 11, GroupOnly: true},
			{Title: "#算一卦 / #算卦", Desc: "带着问题算一卦；悔卦每天限一次", PluginID: SuanGuaPluginID, Icon: 9},
			{Title: "早上好 / 晚安", Desc: "早安、午安、晚安等离线问候；不调用 GPT", PluginID: HelloPluginID, Icon: 21},
			{Title: "今日CP", Desc: "群里随机抽一位今日CP；同一天保持不变（仅群聊）", PluginID: CPMakerPluginID, Icon: 12, GroupOnly: true},
		},
	},
	{
		Name: "表情包",
		Items: []helpItem{
			{Title: "#表情包 / 分类别名", Desc: "随机发送内置分类；默认构建无真实素材，只返回说明", PluginID: EmojiHubPluginID, Icon: 1},
			{Title: "戳一戳", Desc: "戳机器人时回复离线占位表情；未接入真实 GPT 或图源", PluginID: PluginID, Icon: 2},
			// The entry is listed only when the custom command slice is running,
			// enabled in this scene and has at least one usable command; the app's
			// availability provider answers that from the shared parse.
			{Title: "#图片指令", Desc: "列出可用图片指令；素材仅来自本地图库", PluginID: CustomAPIPluginID, Icon: 83},
		},
	},
	{
		Name: "鹿",
		Items: []helpItem{
			{Title: "鹿 / 补鹿N / 戒鹿N / 看鹿", Desc: "记录每日鹿次数，补录、戒除并查看个人月历", PluginID: "deer.core", Icon: 24},
			{Title: "鹿榜 / 戒鹿榜", Desc: "查看当前群的本月鹿榜", PluginID: "deer.core", Icon: 68, GroupOnly: true},
			{Title: "添加鹿友 / 绝交鹿友 / 我的鹿友", Desc: "管理鹿友授权与名单：B 可帮 A", PluginID: "deer.core", Icon: 78},
			{Title: "帮鹿", Desc: "为已授权鹿友当天 +1；群聊会确认目标在本群", PluginID: "deer.core", Icon: 71},
		},
	},
	{
		Name: "塔罗",
		Items: []helpItem{
			{Title: "#塔罗牌 / #塔罗", Desc: "离线抽一张牌，正逆位与完整静态释义", PluginID: TarotPluginID, Icon: 13},
			{Title: "#占卜", Desc: "无放回抽三张不同牌，分页展示完整释义", PluginID: TarotPluginID, Icon: 14},
			{Title: "#彩虹塔罗牌", Desc: "从 0–21 大阿尔卡那抽一张原创彩色卡", PluginID: TarotPluginID, Icon: 15},
		},
	},
	{
		Name: "进退群通知",
		Items: []helpItem{
			{Title: "新成员入群", Desc: "发送内置欢迎语，At 新成员；每账号/群 30 秒一次", PluginID: WelcomePluginID, Icon: 20, GroupOnly: true},
			{Title: "成员退群", Desc: "发送纯文本退群通知；不查询已退成员，不附头像", PluginID: ExitPluginID, Icon: 22, GroupOnly: true},
		},
	},
	{
		Name: "群聊游艺",
		Items: []helpItem{
			{Title: "#五子棋 / #落子 H8 / #棋盘 / #弃子", Desc: "两人在群里轮流落子，3 分钟未落子自动结束", PluginID: "gomoku", Icon: 7, GroupOnly: true},
			{Title: "#猜成语 / #表情猜成语 / #成语答案", Desc: "看表情抢答四字成语，每轮两分钟", PluginID: "idiom", Icon: 2, GroupOnly: true},
			{Title: "#小游戏帮助 / #猜拳 / #21点 / #给我点颜色看看", Desc: "猜拳、记忆训练、单/多人 21 点与色差找不同", PluginID: "minigames", Icon: 2},
			{Title: "#买面包 / #啃面包 / #面包记录 / #面包排行", Desc: "群里面包领取、食用与排行", PluginID: "bakery", Icon: 7, GroupOnly: true},
			{Title: "#pgr今日人品 / /phi jrrp", Desc: "每日节奏练习分数与一宜一忌", PluginID: "rhythmsign", Icon: 7},
			{Title: "#派对帮助 / #大话骰 / #你说我猜 / #一站到底 / #故事接龙", Desc: "群聊派对：大话骰、你说我猜、一站到底与故事接龙", PluginID: "party", Icon: 7, GroupOnly: true},
			{Title: "520卡池 / 咱俩试试？", Desc: "每年 5 月 20 日开放，按真实权重公示概率并抽取", PluginID: "p520", Icon: 7},
		},
	},
	{
		Name: "实用扩展",
		Items: []helpItem{
			{Title: "#N后提醒 正文 / #我的提醒 / #取消提醒", Desc: "在当前会话设置、查看或取消定时提醒", PluginID: "reminder", Icon: 68},
			{Title: "#进制转换 / #URL编码 / #Unicode编码 / #文字工具", Desc: "进制转换与 URL、Unicode、ASCII、HEX 离线编解码", PluginID: "texttools", Icon: 14},
			{Title: "#今日番剧 / #番剧", Desc: "查看今天的放送安排与评分", PluginID: "anime", Icon: 4},
			{Title: "#md <正文>", Desc: "主人专用：离线排版标题、列表和引用", PluginID: "notecard", Icon: 14, MasterOnly: true},
		},
	},
}

// copyHelpGroups returns a deep-enough copy of a catalogue: group and item
// slices are new, but the immutable string fields are shared. The source table
// is never mutated, so one process can build every variant.
func copyHelpGroups(source []HelpGroup) []HelpGroup {
	groups := make([]HelpGroup, len(source))
	for index, group := range source {
		items := make([]helpItem, len(group.Items))
		copy(items, group.Items)
		groups[index] = helpGroup{Name: group.Name, Items: items}
	}
	return groups
}

// helpFeaturesWithLibrary returns a copy of the default catalogue whose emoji
// descriptions describe the loaded library instead of the no-material default.
// The source table is never mutated, so one process can build both variants.
func helpFeaturesWithLibrary() []HelpGroup {
	groups := copyHelpGroups(helpFeatures)
	for groupIndex := range groups {
		for itemIndex := range groups[groupIndex].Items {
			switch groups[groupIndex].Items[itemIndex].PluginID {
			case EmojiHubPluginID:
				groups[groupIndex].Items[itemIndex].Desc = "随机发送本地图库分类；缺素材时明确说明"
			case PluginID:
				groups[groupIndex].Items[itemIndex].Desc = "从本地图库取表情；缺素材时回退文字"
			}
		}
	}
	return groups
}

// helpFeaturesWithoutAccountMaterial returns a copy of the default catalogue for
// an account-mapped deployment whose current account has no material. The emoji
// entries describe that account's text-only behavior: no placeholder image is
// sent and the whole build is not claimed to be material-free.
func helpFeaturesWithoutAccountMaterial() []HelpGroup {
	groups := copyHelpGroups(helpFeatures)
	for groupIndex := range groups {
		for itemIndex := range groups[groupIndex].Items {
			switch groups[groupIndex].Items[itemIndex].PluginID {
			case EmojiHubPluginID:
				groups[groupIndex].Items[itemIndex].Desc = "当前账号没有可用素材；命令只返回文字说明"
			case PluginID:
				groups[groupIndex].Items[itemIndex].Desc = "当前账号没有可用素材；戳一戳只回复文字说明"
			}
		}
	}
	return groups
}

// helpScopeIDs returns the runtime-preferred account/group pair used by both the
// catalogue filter and the main-directory gating.
func helpScopeIDs(c *sdk.Context) (int64, int64) {
	return helpAccountID(c), helpGroupID(c)
}

// helpGroupID is the same precedence the visibility filter uses: the runtime
// group when present, otherwise the raw event GroupID.
func helpGroupID(c *sdk.Context) int64 {
	if c == nil {
		return 0
	}
	if c.Runtime.GroupID > 0 {
		return c.Runtime.GroupID
	}
	if c.Event != nil {
		return c.Event.GroupID
	}
	return 0
}

// helpAccountID is the same precedence the visibility filter uses: the runtime
// identity when present, otherwise the raw event SelfID.
func helpAccountID(c *sdk.Context) int64 {
	if c == nil {
		return 0
	}
	if c.Runtime.AccountID > 0 {
		return c.Runtime.AccountID
	}
	if c.Event != nil {
		return c.Event.SelfID
	}
	return 0
}

// filterHelpGroups applies master-only visibility, the current scene (a
// group-only entry is hidden in private chat), and the live availability
// provider. It also caps the output so a future catalog cannot produce an
// unbounded card or text reply.
func filterHelpGroups(groups []helpGroup, c *sdk.Context, active HelpAvailability) []helpGroup {
	accountID, groupID := helpScopeIDs(c)
	filtered := make([]helpGroup, 0, len(groups))
	total := 0
	for _, group := range groups {
		if len(filtered) >= maxHelpGroups || total >= maxHelpItems {
			break
		}
		items := make([]helpItem, 0, len(group.Items))
		for _, item := range group.Items {
			if len(items) >= maxHelpItemsPerRoom || total >= maxHelpItems {
				break
			}
			if item.MasterOnly && (c == nil || !c.Permissions.IsMaster) {
				continue
			}
			if item.GroupOnly && groupID <= 0 {
				continue
			}
			if active == nil || !active.Active(item.PluginID, accountID, groupID) {
				continue
			}
			items = append(items, item)
			total++
		}
		if len(items) > 0 {
			filtered = append(filtered, helpGroup{Name: group.Name, Items: items})
		}
	}
	return filtered
}

func truncateHelpRunes(text string, limit int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= limit {
		return string(runes)
	}
	if limit <= 1 {
		return "…"
	}
	return string(runes[:limit-1]) + "…"
}
