package speech

// achievements_view.go owns the read-only achievement commands: the personal
// wall, one definition's conditions, and the per-group custom catalogue.

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// customDefinitions returns only the operator-supplied definitions.
func (p *speechPlugin) customDefinitions(cfg speechConfig) []achievement {
	builtin := make(map[string]struct{}, len(p.achievements))
	for _, def := range p.achievements {
		builtin[def.ID] = struct{}{}
	}
	all := p.definitionsFor(cfg)
	out := make([]achievement, 0, 4)
	for _, def := range all {
		if _, ok := builtin[def.ID]; ok {
			continue
		}
		out = append(out, def)
	}
	return out
}

func (p *speechPlugin) handleAchievements(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.eventConfig(ctx, c)
	if !ok {
		return sdk.Next, nil
	}
	if c.Event.GroupID <= 0 {
		return p.replyText(ctx, c, cfg, "水群成就请在群聊中查看。")
	}
	if !cfg.AchievementsEnabled {
		return p.replyText(ctx, c, cfg, "本群已关闭水群成就系统。")
	}
	account := accountID(c)
	group := c.Event.GroupID
	user := c.Event.UserID
	defs := p.definitionsFor(cfg)
	profile := profileOf(ctx, c, account, group, user)
	items := make([]achievementItem, 0, len(defs))
	unlocked := 0
	for _, def := range defs {
		_, done := profile.Unlocked[def.ID]
		if done {
			unlocked++
		}
		items = append(items, achievementItem{
			Name:     def.Name,
			Desc:     def.Desc,
			Tier:     string(def.Tier),
			TierText: tierLabel(def.Tier),
			Locked:   !done,
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Locked != items[j].Locked {
			return !items[i].Locked
		}
		return tierRank(achievementTier(items[i].Tier)) > tierRank(achievementTier(items[j].Tier))
	})
	text := achievementWallText(unlocked, defs, profile)
	name := displayName(c.Event)
	if name == "" {
		name = "我"
	}
	display := p.groupDisplay(ctx, c, account, group, true)
	base := newCardBase(p.cardStyle(), "Speech Achievement", "水群成就 · "+name,
		fmt.Sprintf("%d / %d", unlocked, len(defs)),
		fmt.Sprintf("已解锁 %d 项，共 %d 项 · %s", unlocked, len(defs), display.label()),
		"发送 #水群成就详情 <名称> 查看条件", achievementCardHeight(len(items)))
	base.GroupAvatar = display.Avatar
	base.GroupInitial = display.Initial
	data := achievementCardData{cardBase: base, Items: items}
	if len(items) == 0 {
		return p.replyText(ctx, c, cfg, text)
	}
	return p.renderCard(ctx, c, cfg, "speech.achievement", p.template("achievements"), &data, text)
}

func achievementWallText(unlocked int, defs []achievement, profile AchievementProfile) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "水群成就\n已解锁 %d / %d 项\n", unlocked, len(defs))
	if unlocked > 0 {
		builder.WriteString("\n已解锁：\n")
		shown := 0
		for _, def := range defs {
			if _, done := profile.Unlocked[def.ID]; !done {
				continue
			}
			if shown >= 10 {
				break
			}
			fmt.Fprintf(&builder, "· %s（%s）\n", def.Name, tierLabel(def.Tier))
			shown++
		}
	}
	builder.WriteString("\n未解锁条件可用 #水群成就详情 <名称> 查看。")
	return builder.String()
}

func (p *speechPlugin) handleAchievementDetail(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.eventConfig(ctx, c)
	if !ok {
		return sdk.Next, nil
	}
	if c.Event.GroupID <= 0 {
		return p.replyText(ctx, c, cfg, "水群成就请在群聊中查看。")
	}
	query := trimPrefixArgument(commandText(c.Event), cmdAchievementOne)
	def, found := findAchievement(p.definitionsFor(cfg), query)
	if !found {
		return p.replyText(ctx, c, cfg, "没有找到对应的成就，发送 #水群成就 查看全部名称。")
	}
	profile := profileOf(ctx, c, accountID(c), c.Event.GroupID, c.Event.UserID)
	return p.replyText(ctx, c, cfg, achievementDetailText(def, profile))
}

func (p *speechPlugin) handleCustomAchievements(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.eventConfig(ctx, c)
	if !ok {
		return sdk.Next, nil
	}
	if c.Event.GroupID <= 0 {
		return p.replyText(ctx, c, cfg, "群专属成就请在群聊中查看。")
	}
	defs := p.customDefinitions(cfg)
	if len(defs) == 0 {
		return p.replyText(ctx, c, cfg, "本群还没有配置专属成就。")
	}
	profile := profileOf(ctx, c, accountID(c), c.Event.GroupID, c.Event.UserID)
	var builder strings.Builder
	fmt.Fprintf(&builder, "本群专属成就（%d 项）\n", len(defs))
	for _, def := range defs {
		mark := "未解锁"
		if _, done := profile.Unlocked[def.ID]; done {
			mark = "已解锁"
		}
		fmt.Fprintf(&builder, "· %s（%s）%s\n", def.Name, tierLabel(def.Tier), mark)
	}
	builder.WriteString("\n用 #水群专属成就详情 <名称> 查看条件。")
	return p.replyText(ctx, c, cfg, builder.String())
}

func (p *speechPlugin) handleCustomDetail(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.eventConfig(ctx, c)
	if !ok {
		return sdk.Next, nil
	}
	if c.Event.GroupID <= 0 {
		return p.replyText(ctx, c, cfg, "群专属成就请在群聊中查看。")
	}
	defs := p.customDefinitions(cfg)
	if len(defs) == 0 {
		return p.replyText(ctx, c, cfg, "本群还没有配置专属成就。")
	}
	query := trimPrefixArgument(commandText(c.Event), cmdCustomOne)
	def, found := findAchievement(defs, query)
	if !found {
		return p.replyText(ctx, c, cfg, "本群没有找到该专属成就。")
	}
	profile := profileOf(ctx, c, accountID(c), c.Event.GroupID, c.Event.UserID)
	return p.replyText(ctx, c, cfg, achievementDetailText(def, profile))
}

// findAchievement matches an exact name or id first, then a substring.
func findAchievement(defs []achievement, query string) (achievement, bool) {
	query = strings.TrimSpace(query)
	if query == "" {
		return achievement{}, false
	}
	lower := strings.ToLower(query)
	for _, def := range defs {
		if def.Name == query || strings.EqualFold(def.ID, query) || strings.HasSuffix(strings.ToLower(def.ID), lower) {
			return def, true
		}
	}
	for _, def := range defs {
		if strings.Contains(def.Name, query) {
			return def, true
		}
	}
	return achievement{}, false
}

func achievementDetailText(def achievement, profile AchievementProfile) string {
	var builder strings.Builder
	builder.WriteString(def.Name)
	builder.WriteString("\n等级：")
	builder.WriteString(tierLabel(def.Tier))
	if def.Custom {
		builder.WriteString("（群专属）")
	}
	builder.WriteString("\n条件：")
	builder.WriteString(conditionText(def))
	status := "未解锁"
	if unlocked, done := profile.Unlocked[def.ID]; done {
		status = "已解锁"
		_ = unlocked
	}
	builder.WriteString("\n状态：")
	builder.WriteString(status)
	if progress, tracked := profile.Progress[def.ID]; tracked && def.Condition.Type == "text_contains_times" {
		fmt.Fprintf(&builder, "（进度 %d / %d）", progress, def.Condition.Times)
	}
	return builder.String()
}

// conditionText renders one condition as readable Chinese.
func conditionText(def achievement) string {
	condition := def.Condition
	switch condition.Type {
	case "first_message":
		return "在本群发出第一条被统计的消息"
	case "total_count":
		return fmt.Sprintf("本群累计发言达到 %d 条", condition.Value)
	case "total_words":
		return fmt.Sprintf("本群累计字数达到 %d", condition.Value)
	case "daily_count":
		return fmt.Sprintf("单日发言达到 %d 条", condition.Value)
	case "daily_words":
		return fmt.Sprintf("单日字数达到 %d", condition.Value)
	case "daily_streak":
		return fmt.Sprintf("连续 %d 天在群里发言", condition.Value)
	case "night_time":
		start, end := condition.StartHour, condition.EndHour
		if start == 0 && end == 0 {
			start, end = 23, 5
		}
		return fmt.Sprintf("在 %02d:00 至 %02d:00 之间发言", start, end)
	case "morning_time":
		start, end := condition.StartHour, condition.EndHour
		if start == 0 && end == 0 {
			start, end = 5, 8
		}
		return fmt.Sprintf("在 %02d:00 至 %02d:00 之间发言", start, end)
	case "text_contains":
		return "消息里出现 " + matcherText(def)
	case "text_contains_times":
		return fmt.Sprintf("累计 %d 次在消息里出现 %s", condition.Times, matcherText(def))
	default:
		return "未知条件"
	}
}

func matcherText(def achievement) string {
	parts := make([]string, 0, len(def.literals)+len(def.patterns))
	for _, literal := range def.literals {
		parts = append(parts, "「"+literal+"」")
	}
	for _, pattern := range def.patterns {
		parts = append(parts, "匹配 /"+pattern.String()+"/")
	}
	if len(parts) == 0 {
		return "指定内容"
	}
	return strings.Join(parts, "、")
}
