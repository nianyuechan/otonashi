package speech

// settings.go owns the informational commands and the master-only runtime
// overrides. Every override is written to cfg:<account> with compare-and-swap
// and never touches the control-plane snapshot.

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const masterOnlyText = "只有机器人主人可以修改水群统计设置。"

func (p *speechPlugin) handleInfo(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.eventConfig(ctx, c)
	if !ok {
		return sdk.Next, nil
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "水群统计 v%s\n", Version)
	fmt.Fprintf(&builder, "插件 %s · 优先级 %d\n", PluginID, Priority)
	builder.WriteString("统计口径：群聊消息条数与字数，绝不保存聊天正文\n")
	builder.WriteString("存储：插件命名空间内的聚合计数（TTL 不过期）\n")
	builder.WriteString("命令：发送 #水群帮助 查看全部用法")
	return p.replyText(ctx, c, cfg, builder.String())
}

func (p *speechPlugin) handleSettingsShow(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.eventConfig(ctx, c)
	if !ok {
		return sdk.Next, nil
	}
	return p.replyText(ctx, c, cfg, settingsText(cfg, len(p.customDefinitions(cfg))))
}

func settingsText(cfg speechConfig, custom int) string {
	flag := func(value bool) string {
		if value {
			return "开"
		}
		return "关"
	}
	var builder strings.Builder
	builder.WriteString("当前账号水群统计设置（生效于本账号全部群；单群定制请在控制面使用分群覆写）\n")
	fmt.Fprintf(&builder, "启用：%s\n记录发言：%s\n字数统计：%s\n仅统计纯文本：%s\n计入机器人：%s\n",
		flag(cfg.Enabled), flag(cfg.RecordMessage), flag(cfg.EnableWordCount), flag(cfg.OnlyTextMessages), flag(cfg.CountBotMessages))
	fmt.Fprintf(&builder, "排行显示人数：%d\n全局统计群数：%d\n", cfg.DisplayCount, cfg.GlobalStatsDisplayCount)
	fmt.Fprintf(&builder, "卡片输出：%s\n合并转发：%s\n", flag(cfg.UsePicture), flag(cfg.UseForward))
	fmt.Fprintf(&builder, "成就系统：%s\n解锁通知：%s\n仅通知稀有：%s\n",
		flag(cfg.AchievementsEnabled), flag(cfg.UnlockNotify), flag(cfg.OnlyNotifyRare))
	fmt.Fprintf(&builder, "群专属成就：%d 条\n", custom)
	builder.WriteString("\n主人可用 #水群设置 <显示人数|字数|成就|通知|仅稀有通知|榜单转发|图片> <值> 修改（作用域：本账号全部群）。")
	return builder.String()
}

// handleSettingsSet applies one master override. The value is validated before
// the compare-and-swap so a rejected value never reaches the store.
func (p *speechPlugin) handleSettingsSet(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.eventConfig(ctx, c)
	if !ok {
		return sdk.Next, nil
	}
	if !c.Permissions.IsMaster {
		return p.replyText(ctx, c, cfg, masterOnlyText)
	}
	account := accountID(c)
	if account <= 0 || c.Store == nil {
		return p.replyText(ctx, c, cfg, "当前环境不支持保存账号设置。")
	}
	fields := strings.Fields(commandText(c.Event))
	if len(fields) < 3 {
		return p.replyText(ctx, c, cfg, "用法：#水群设置 显示人数 15")
	}
	key, value := fields[1], fields[2]
	if !knownSetting(key) {
		return p.replyText(ctx, c, cfg, settingsUsageText)
	}
	number := 0
	if digits, err := strconv.Atoi(value); err == nil {
		number = digits
	}
	on := value == "开"
	off := value == "关"
	if key == "显示人数" {
		if number < 1 || number > maxDisplayCount {
			return p.replyText(ctx, c, cfg, fmt.Sprintf("排行显示人数需要在 1 到 %d 之间。", maxDisplayCount))
		}
	} else if !on && !off {
		return p.replyText(ctx, c, cfg, "开关类设置只接受「开」或「关」。")
	}
	changed, err := p.store.mutateOverride(ctx, c, account, func(override *configOverride) bool {
		return applySetting(override, key, number, on)
	})
	if err != nil {
		p.warn("settings", account, err)
		return p.replyText(ctx, c, cfg, "保存设置失败，请稍后再试。")
	}
	if !changed {
		return p.replyText(ctx, c, cfg, "设置没有变化，未写入任何内容。")
	}
	return p.replyText(ctx, c, cfg, fmt.Sprintf("已更新当前账号设置：%s = %s。\n发送 #水群设置 核对（作用于本账号全部群）。", key, value))
}

const settingsUsageText = "用法：#水群设置 <显示人数|字数|成就|通知|仅稀有通知|榜单转发|图片> <值>"

// knownSetting lists the keys the command may write, so an unknown key is
// rejected before anything reaches the store.
func knownSetting(key string) bool {
	switch key {
	case "显示人数", "字数", "成就", "通知", "仅稀有通知", "榜单转发", "图片":
		return true
	default:
		return false
	}
}

// applySetting writes one already validated key into the override record and
// reports whether the stored value really changed, so an identical value is not
// announced as an update.
func applySetting(override *configOverride, key string, number int, on bool) bool {
	switch key {
	case "显示人数":
		if override.DisplayCount != nil && *override.DisplayCount == number {
			return false
		}
		override.DisplayCount = &number
	case "字数":
		return assignBool(&override.EnableWordCount, on)
	case "成就":
		return assignBool(&override.AchievementsEnabled, on)
	case "通知":
		return assignBool(&override.UnlockNotify, on)
	case "仅稀有通知":
		return assignBool(&override.OnlyNotifyRare, on)
	case "榜单转发":
		return assignBool(&override.UseForward, on)
	case "图片":
		return assignBool(&override.UsePicture, on)
	default:
		return false
	}
	return true
}

// assignBool stores a switch and reports whether it differs from what is stored.
func assignBool(field **bool, value bool) bool {
	if *field != nil && **field == value {
		return false
	}
	*field = &value
	return true
}

// isEmptyOverride reports an override that carries no value at all.
func isEmptyOverride(override configOverride) bool {
	return override == configOverride{}
}

// handleSettingsReset drops every stored override so the control-plane values
// apply again.
func (p *speechPlugin) handleSettingsReset(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.eventConfig(ctx, c)
	if !ok {
		return sdk.Next, nil
	}
	if !c.Permissions.IsMaster {
		return p.replyText(ctx, c, cfg, masterOnlyText)
	}
	account := accountID(c)
	if account <= 0 || c.Store == nil {
		return p.replyText(ctx, c, cfg, "当前环境不支持保存账号设置。")
	}
	changed, err := p.store.mutateOverride(ctx, c, account, func(override *configOverride) bool {
		if isEmptyOverride(*override) {
			return false
		}
		*override = configOverride{}
		return true
	})
	if err != nil {
		p.warn("settings_reset", account, err)
		return p.replyText(ctx, c, cfg, "重置设置失败，请稍后再试。")
	}
	if !changed {
		return p.replyText(ctx, c, cfg, "当前账号没有运行时设置覆盖，配置本来就来自控制面/分群设定。")
	}
	return p.replyText(ctx, c, cfg, "已清除当前账号的运行时设置覆盖，配置回到控制面/分群设定。")
}

// handleClear arms the 30 second confirmation window.
func (p *speechPlugin) handleClear(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.eventConfig(ctx, c)
	if !ok {
		return sdk.Next, nil
	}
	if !c.Permissions.IsMaster {
		return p.replyText(ctx, c, cfg, masterOnlyText)
	}
	if c.Event.GroupID <= 0 {
		return p.replyText(ctx, c, cfg, "清除统计只能在群聊里进行。")
	}
	if c.Session == nil {
		return p.replyText(ctx, c, cfg, "当前环境不支持确认会话，请检查插件装配。")
	}
	if err := c.Session.Set(confirmWindow, p.confirmClear); err != nil {
		return p.replyText(ctx, c, cfg, "无法开启确认窗口，请稍后再试。")
	}
	arm := "即将删除本群已索引成员（上限 5,000 位）的水群统计、成就记录与群索引，30 秒内发送 #确认清除统计 生效。"
	if members, err := loadGroupMembers(ctx, c, accountID(c), c.Event.GroupID); err == nil && len(members) >= groupMemberLimit {
		arm += "当前群已记录 5,000 位成员索引（达到上限），超出上限的未索引个体记录不在本次清除范围内。"
	}
	return p.replyText(ctx, c, cfg, arm)
}

// handleClearConfirm answers a confirmation that arrived without an armed
// window, because a still-pending window is consumed by confirmClear first.
func (p *speechPlugin) handleClearConfirm(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.eventConfig(ctx, c)
	if !ok {
		return sdk.Next, nil
	}
	if !c.Permissions.IsMaster {
		return p.replyText(ctx, c, cfg, masterOnlyText)
	}
	return p.replyText(ctx, c, cfg, "没有待确认的清除请求，请先发送 #水群清除统计。")
}

// confirmClear is the one-shot session handler.
func (p *speechPlugin) confirmClear(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if commandText(c.Event) != cmdClearConfirm {
		return sdk.Next, nil
	}
	cfg := p.configFor(ctx, c, accountID(c))
	if !c.Permissions.IsMaster {
		return p.replyText(ctx, c, cfg, masterOnlyText)
	}
	if c.Event.GroupID <= 0 {
		return p.replyText(ctx, c, cfg, "清除统计只能在群聊里进行。")
	}
	removed, err := p.store.clearGroup(ctx, c, accountID(c), c.Event.GroupID)
	if err != nil {
		p.warn("clear", accountID(c), err)
		return p.replyText(ctx, c, cfg, "清除失败，请稍后再试。")
	}
	reply := fmt.Sprintf("已清除本群 %d 位成员的水群统计与成就记录。", removed)
	if removed >= groupMemberLimit {
		reply += "\n注：当前群已达 5,000 人索引上限，未入索引成员的个体记录未被清除。"
	}
	return p.replyText(ctx, c, cfg, reply)
}

func (p *speechPlugin) handleHelp(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.eventConfig(ctx, c)
	if !ok {
		return sdk.Next, nil
	}
	return p.renderHelpCard(ctx, c, cfg)
}
