package speech

// commands.go owns the query surface: the group ranking, the personal report,
// the per-group and global overviews. Every handler parses its own arguments
// from the message text, because SDK handlers never receive capture groups.

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	cmdRank           = "#水群排行"
	cmdRankTotal      = "#水群总榜"
	cmdQuery          = "#水群查询"
	cmdQueryGroups    = "#水群查询群列表"
	cmdGroupStats     = "#水群群统计"
	cmdGlobalStats    = "#水群全局统计"
	cmdAchievements   = "#水群成就"
	cmdAchievementOne = "#水群成就详情"
	cmdCustom         = "#水群专属成就"
	cmdCustomOne      = "#水群专属成就详情"
	cmdInfo           = "#水群信息"
	cmdSettings       = "#水群设置"
	cmdSettingsReset  = "#水群设置重置"
	cmdClear          = "#水群清除统计"
	cmdClearConfirm   = "#确认清除统计"
	cmdHelp           = "#水群帮助"

	confirmWindow = 30 * time.Second
	maxReportRows = 8
)

// registerRules installs the command surface. Exact rules precede wildcards so
// #水群查询群列表 is never parsed as a query and #水群专属成就详情 wins over
// #水群专属成就.
func (p *speechPlugin) registerRules(router sdk.Router) error {
	rules := []struct {
		id          string
		pattern     string
		description string
		permission  sdk.Permission
		handler     sdk.HandlerFunc
	}{
		{"speech.rank", `^\s*#水群排行(?:\s*(日|周|月|年|总))?\s*$`, "查看本群发言排行，可加 日/周/月/年/总", sdk.PermissionAll, p.handleRank},
		{"speech.rank.total", `^\s*#水群总榜\s*$`, "查看本群累计发言排行", sdk.PermissionAll, p.handleRankTotal},
		{"speech.query.groups", `^\s*#水群查询群列表\s*$`, "查看本账号已统计的群", sdk.PermissionAll, p.handleGroupList},
		{"speech.query.self", `^\s*#水群查询\s*$`, "查看自己的水群统计，可 @成员", sdk.PermissionAll, p.handleQuery},
		{"speech.query", `^\s*#水群查询\s*\d{5,12}\s*$`, "查看个人统计，可 @成员 或填写 QQ 号", sdk.PermissionAll, p.handleQuery},
		{"speech.group.stats", `^\s*#水群群统计\s*$`, "查看本群整体统计", sdk.PermissionAll, p.handleGroupStats},
		{"speech.global.stats", `^\s*#水群全局统计\s*$`, "查看全部已统计群的总览", sdk.PermissionAll, p.handleGlobalStats},
		{"speech.achievement.detail", `^\s*#水群成就详情\s*\S.*$`, "查看单个内置成就的解锁条件", sdk.PermissionAll, p.handleAchievementDetail},
		{"speech.achievement", `^\s*#水群成就\s*$`, "查看自己的水群成就墙", sdk.PermissionAll, p.handleAchievements},
		{"speech.custom.detail", `^\s*#水群专属成就详情\s*\S.*$`, "查看单个群专属成就", sdk.PermissionAll, p.handleCustomDetail},
		{"speech.custom", `^\s*#水群专属成就\s*$`, "查看本群的专属成就", sdk.PermissionAll, p.handleCustomAchievements},
		{"speech.info", `^\s*#水群信息\s*$`, "查看水群统计插件信息", sdk.PermissionAll, p.handleInfo},
		{"speech.settings.reset", `^\s*#水群设置重置\s*$`, "清除当前账号的运行时设置覆盖", sdk.PermissionMaster, p.handleSettingsReset},
		{"speech.settings.set", `^\s*#水群设置\s*(显示人数|字数|成就|通知|仅稀有通知|榜单转发|图片)\s*(开|关|\d{1,3})\s*$`, "修改当前账号的水群统计设置（作用于本账号全部群），例如 #水群设置 显示人数 15", sdk.PermissionMaster, p.handleSettingsSet},
		{"speech.settings.show", `^\s*#水群设置\s*$`, "查看当前账号生效的水群统计设置", sdk.PermissionAll, p.handleSettingsShow},
		{"speech.clear", `^\s*#水群清除统计\s*$`, "清除本群统计，需要 30 秒内确认", sdk.PermissionMaster, p.handleClear},
		{"speech.clear.confirm", `^\s*#确认清除统计\s*$`, "确认清除本群统计", sdk.PermissionMaster, p.handleClearConfirm},
		{"speech.help", `^\s*#水群帮助\s*$`, "查看水群统计的全部命令", sdk.PermissionAll, p.handleHelp},
		{"speech.origin", pluginkit.OriginPattern, "查看所引用卡片的原图", sdk.PermissionAll, p.handleOrigin},
	}
	for _, rule := range rules {
		// Read-only and administrative commands are not rate limited; the image
		// cards are, so a burst of #水群排行 cannot flood go-render.
		cooldown := RuleCooldown
		switch rule.id {
		case "speech.settings.set", "speech.settings.reset", "speech.clear", "speech.clear.confirm", "speech.info":
			// Only the image commands and the help poster are rate limited.
			cooldown = 0
		}
		if err := router.Rule(sdk.Rule{
			ID:          rule.id,
			Event:       "message",
			Pattern:     rule.pattern,
			Cooldown:    cooldown,
			Permission:  rule.permission,
			Description: rule.description,
		}, rule.handler); err != nil {
			return err
		}
	}
	return nil
}

// eventConfig resolves the effective settings for this event.
func (p *speechPlugin) eventConfig(ctx context.Context, c *sdk.Context) (speechConfig, bool) {
	if c == nil || c.Event == nil {
		return speechConfig{}, false
	}
	cfg := p.configFor(ctx, c, accountID(c))
	return cfg, cfg.Enabled
}

// commandText is the trimmed text of this event. It never leaves this package.
func commandText(event *sdk.Event) string { return strings.TrimSpace(eventText(event)) }

// trimPrefixArgument returns the text after one exact command prefix.
func trimPrefixArgument(text, prefix string) string {
	if !strings.HasPrefix(text, prefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(text, prefix))
}

// handleRank renders the group board for the requested period.
func (p *speechPlugin) handleRank(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.eventConfig(ctx, c)
	if !ok {
		return sdk.Next, nil
	}
	if c.Event.GroupID <= 0 {
		return p.replyText(ctx, c, cfg, "发言排行只能在群聊里使用。")
	}
	period := parseRankPeriod(trimPrefixArgument(commandText(c.Event), cmdRank))
	return p.replyBoard(ctx, c, cfg, period)
}

func (p *speechPlugin) handleRankTotal(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.eventConfig(ctx, c)
	if !ok {
		return sdk.Next, nil
	}
	if c.Event.GroupID <= 0 {
		return p.replyText(ctx, c, cfg, "发言排行只能在群聊里使用。")
	}
	return p.replyBoard(ctx, c, cfg, rankPeriod{Key: "总", Label: "累计"})
}

type rankPeriod struct {
	Key   string
	Label string
}

func parseRankPeriod(argument string) rankPeriod {
	switch strings.TrimSpace(argument) {
	case "日":
		return rankPeriod{Key: "日", Label: "今日"}
	case "月":
		return rankPeriod{Key: "月", Label: "本月"}
	case "年":
		return rankPeriod{Key: "年", Label: "今年"}
	case "总":
		return rankPeriod{Key: "总", Label: "累计"}
	default:
		return rankPeriod{Key: "周", Label: "本周"}
	}
}

// valueOf extracts one period's counters from a record.
func (p rankPeriod) valueOf(stats UserStats, now time.Time) (uint64, uint64) {
	switch p.Key {
	case "日":
		bucket := stats.Daily[now.Format("2006-01-02")]
		return bucket.Count, bucket.Words
	case "月":
		bucket := stats.Monthly[now.Format("2006-01")]
		return bucket.Count, bucket.Words
	case "年":
		bucket := stats.Yearly[now.Format("2006")]
		return bucket.Count, bucket.Words
	case "总":
		return stats.Total, stats.TotalWords
	default:
		bucket := stats.Weekly[isoWeekKey(now)]
		return bucket.Count, bucket.Words
	}
}

type rankEntry struct {
	UserID int64
	Stats  UserStats
	Count  uint64
	Words  uint64
}

// groupScanNotice turns the structured single-group scan state into the
// honest coverage/error line appended to cards and plain text. Normal groups
// (no read error, not truncated, below the index cap) return "".
func groupScanNotice(scan groupUsersScan) string {
	switch {
	case scan.ReadError:
		return "部分数据读取失败，结果可能不完整"
	case scan.Truncated:
		if scan.TimedOut {
			return "读取超时，仅统计部分成员"
		}
		return fmt.Sprintf("仅统计前 %s/%s 位已索引成员", formatCount(uint64(scan.Scanned)), formatCount(uint64(scan.IndexedTotal)))
	case scan.AtIndexCap:
		return fmt.Sprintf("已达 %s 人索引上限（超出成员不入榜）", formatCount(uint64(groupMemberLimit)))
	default:
		return ""
	}
}

// userScanNotice is the cross-group equivalent for #水群查询.
func userScanNotice(scan userGroupsScan) string {
	switch {
	case scan.ReadError:
		return "部分群读取失败，汇总可能不完整"
	case scan.Truncated:
		if scan.TimedOut {
			return "读取超时，仅扫描部分群聊"
		}
		return fmt.Sprintf("仅扫描前 %s/%s 个已索引群聊", formatCount(uint64(scan.Limit)), formatCount(uint64(scan.IndexedTotal)))
	case scan.AtAccountCap:
		return fmt.Sprintf("已达 %s 群索引上限", formatCount(uint64(accountGroupLimit)))
	default:
		return ""
	}
}

// buildRank scans the group's indexed members once and sorts by the period.
func (p *speechPlugin) buildRank(ctx context.Context, c *sdk.Context, account, group int64, period rankPeriod, now time.Time) ([]rankEntry, groupUsersScan) {
	scan := p.store.loadGroupUsers(ctx, c, account, group, 0)
	entries := make([]rankEntry, 0, len(scan.Users))
	for _, stats := range scan.Users {
		count, words := period.valueOf(stats, now)
		if count == 0 {
			continue
		}
		entries = append(entries, rankEntry{UserID: stats.UserID, Stats: stats, Count: count, Words: words})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Count != entries[j].Count {
			return entries[i].Count > entries[j].Count
		}
		if entries[i].Words != entries[j].Words {
			return entries[i].Words > entries[j].Words
		}
		return entries[i].UserID < entries[j].UserID
	})
	return entries, scan
}

func (p *speechPlugin) replyBoard(ctx context.Context, c *sdk.Context, cfg speechConfig, period rankPeriod) (sdk.Result, error) {
	account := accountID(c)
	group := c.Event.GroupID
	now := p.localNow()
	entries, scan := p.buildRank(ctx, c, account, group, period, now)
	notice := groupScanNotice(scan)
	shown := cfg.DisplayCount
	if shown > len(entries) {
		shown = len(entries)
	}
	text := boardText(period, group, entries, shown, c.Event.UserID, notice)
	if len(entries) == 0 {
		return p.replyText(ctx, c, cfg, text)
	}
	rows := p.boardRows(ctx, c, entries, shown, c.Event.UserID)
	display := p.groupDisplay(ctx, c, account, group, true)
	subtitle := fmt.Sprintf("共 %d 位成员上榜 · 数据截至 %s", len(entries), p.localTime(now).Format("15:04"))
	if notice != "" {
		subtitle += " · " + notice
	}
	base := newCardBase(p.cardStyle(), "Speech Ranking", "群发言排行 · "+period.Label, period.Label,
		subtitle, display.label(), boardCardHeight(len(rows)))
	base.GroupAvatar = display.Avatar
	base.GroupInitial = display.Initial
	data := boardCardData{cardBase: base, Rows: rows}
	return p.renderCard(ctx, c, cfg, "speech.board", p.template("board"), &data, text)
}

// boardRows renders the visible slice, fetching at most six avatars.
func (p *speechPlugin) boardRows(ctx context.Context, c *sdk.Context, entries []rankEntry, shown int, selfID int64) []boardRow {
	rows := make([]boardRow, 0, shown)
	if shown <= 0 || len(entries) == 0 {
		return rows
	}
	max := entries[0].Count
	avatarBudget := 6
	for index := 0; index < shown && index < len(entries); index++ {
		entry := entries[index]
		name := displayNameOfStats(entry.Stats)
		row := boardRow{
			Rank:    index + 1,
			Name:    name,
			Initial: initialOf(name),
			Count:   formatCount(entry.Count) + " 条",
			Words:   formatCount(entry.Words) + " 字",
			Level:   levelOf(entry.Count, max),
			Top:     index < 3,
			Self:    entry.UserID == selfID,
		}
		if avatarBudget > 0 {
			avatarBudget--
			row.Avatar = avatarURI(p.memberAvatar(ctx, c, entry.UserID))
		}
		row.Meta = fmt.Sprintf("累计 %s 条 · 活跃 %d 天", formatCount(entry.Stats.Total), entry.Stats.ActiveDays)
		rows = append(rows, row)
	}
	return rows
}

func displayNameOfStats(stats UserStats) string {
	if name := strings.TrimSpace(stats.Nickname); name != "" {
		return name
	}
	return "匿名成员"
}

func boardText(period rankPeriod, group int64, entries []rankEntry, shown int, selfID int64, notice string) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "群发言排行 · %s\n群 %s · 共 %d 位成员上榜\n", period.Label, maskGroupID(group), len(entries))
	if notice != "" {
		fmt.Fprintf(&builder, "提示：%s\n", notice)
	}
	if len(entries) == 0 {
		builder.WriteString("本群还没有可展示的统计数据，先聊几句吧。")
		return builder.String()
	}
	for index := 0; index < shown && index < len(entries); index++ {
		entry := entries[index]
		mark := ""
		if entry.UserID == selfID {
			mark = "（你）"
		}
		fmt.Fprintf(&builder, "%d. %s%s %s 条 · %s 字\n", index+1, displayNameOfStats(entry.Stats), mark,
			formatCount(entry.Count), formatCount(entry.Words))
	}
	if shown < len(entries) {
		fmt.Fprintf(&builder, "……其余 %d 位成员已省略。", len(entries)-shown)
	}
	return builder.String()
}

// handleQuery reports one member across every group this account has indexed.
func (p *speechPlugin) handleQuery(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.eventConfig(ctx, c)
	if !ok {
		return sdk.Next, nil
	}
	account := accountID(c)
	target := queryTarget(c)
	if target <= 0 {
		target = c.Event.UserID
	}
	now := p.localNow()
	maxGroups := p.store.reportGroupMax
	if maxGroups <= 0 {
		maxGroups = reportGroupMaxDefault
	}
	scan := loadUserAcrossGroups(ctx, c, account, target, maxGroups)
	records := scan.Records
	var totalCount, totalWords, activeDays uint64
	covered := 0
	best := make([]groupRecord, 0, len(records))
	for _, record := range records {
		if !record.Found {
			continue
		}
		covered++
		totalCount += record.Stats.Total
		totalWords += record.Stats.TotalWords
		activeDays += record.Stats.ActiveDays
		best = append(best, record)
	}
	if covered == 0 {
		if scan.ReadError {
			return p.replyText(ctx, c, cfg, "水群统计读取失败，请稍后再试。")
		}
		if target == c.Event.UserID {
			return p.replyText(ctx, c, cfg, "本账号还没有你的统计数据，先在群里聊几句吧。")
		}
		return p.replyText(ctx, c, cfg, "本账号没有找到该成员的水群统计。")
	}
	notice := userScanNotice(scan)
	sort.SliceStable(best, func(i, j int) bool { return best[i].Stats.Total > best[j].Stats.Total })
	name := displayNameOfStats(best[0].Stats)
	cells := []cardCell{
		{Label: "总发言", Value: formatCount(totalCount), Unit: "条"},
		{Label: "总字数", Value: formatCount(totalWords), Unit: "字"},
		{Label: "活跃天数", Value: formatCount(activeDays), Unit: "天"},
		{Label: "覆盖群聊", Value: formatCount(uint64(covered)), Unit: "个"},
	}
	shown := best
	if len(shown) > maxReportRows {
		shown = shown[:maxReportRows]
	}
	groupIDs := make([]int64, 0, len(shown))
	for _, record := range shown {
		groupIDs = append(groupIDs, record.GroupID)
	}
	displays := p.resolveGroupDisplays(ctx, c, account, groupIDs, true)
	lines := make([]cardGroupLine, 0, len(shown))
	for _, record := range shown {
		display, ok := displays[record.GroupID]
		if !ok {
			display = groupDisplay{GroupID: record.GroupID, Masked: maskGroupID(record.GroupID)}
		}
		lines = append(lines, display.line(fmt.Sprintf("%s 条 · %s 字",
			formatCount(record.Stats.Total), formatCount(record.Stats.TotalWords))))
	}
	text := reportTextWithNames(records, totalCount, totalWords, activeDays, covered, displays, notice)
	subtitle := fmt.Sprintf("最近统计 %s · 仅统计本账号已覆盖的群聊", p.localTime(now).Format("2006-01-02"))
	if notice != "" {
		subtitle += " · " + notice
	}
	base := newCardBase(p.cardStyle(), "Speech Report", "个人统计 · "+name, fmt.Sprintf("%d 个群", covered),
		subtitle, "数据来自水群统计", reportCardHeight(len(lines)))
	data := reportCardData{cardBase: base, Cells: cells, Groups: lines}
	return p.renderCard(ctx, c, cfg, "speech.report", p.template("report"), &data, text)
}

// queryTarget resolves the member a query is about. An explicit @ wins over the
// sender, but a mention of this bot (or @全体成员) is never a target: a phone
// client that pre-fills "@bot " before the command must still report the sender.
func queryTarget(c *sdk.Context) int64 {
	if c == nil || c.Event == nil {
		return 0
	}
	bot := accountID(c)
	for _, segment := range c.Event.Message {
		if segment.Type != "at" {
			continue
		}
		if id := parseQQTarget(segment.Data["qq"]); id > 0 && id != bot {
			return id
		}
	}
	// A trailing number still wins over the sender, even the bot's own: that is
	// the documented way to ask for the bot's statistics.
	if id, err := strconv.ParseInt(trimPrefixArgument(commandText(c.Event), cmdQuery), 10, 64); err == nil && id > 0 {
		return id
	}
	return 0
}

// parseQQTarget reads one @ segment's qq value across the decoder shapes and
// rejects the @全体成员 sentinel.
func parseQQTarget(value any) int64 {
	switch typed := value.(type) {
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" || strings.EqualFold(trimmed, "all") {
			return 0
		}
		if id, err := strconv.ParseInt(trimmed, 10, 64); err == nil && id > 0 {
			return id
		}
	case float64:
		if id := int64(typed); id > 0 {
			return id
		}
	case int64:
		if typed > 0 {
			return typed
		}
	case int:
		if typed > 0 {
			return int64(typed)
		}
	case json.Number:
		if id, err := typed.Int64(); err == nil && id > 0 {
			return id
		}
	}
	return 0
}

func reportTextWithNames(records []groupRecord, totalCount, totalWords, activeDays uint64, covered int, displays map[int64]groupDisplay, notice string) string {
	var builder strings.Builder
	builder.WriteString("个人水群统计\n")
	if notice != "" {
		fmt.Fprintf(&builder, "说明：%s。\n", notice)
	}
	fmt.Fprintf(&builder, "覆盖群聊：%d 个\n", covered)
	fmt.Fprintf(&builder, "总发言：%s 条\n总字数：%s 字\n累计活跃：%d 天\n", formatCount(totalCount), formatCount(totalWords), activeDays)
	if covered == 0 {
		return builder.String()
	}
	sorted := append([]groupRecord(nil), records...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Stats.Total > sorted[j].Stats.Total })
	builder.WriteString("\n分群明细：\n")
	shown := 0
	for _, record := range sorted {
		if !record.Found || shown >= maxReportRows {
			if shown >= maxReportRows {
				break
			}
			continue
		}
		label := "群 " + maskGroupID(record.GroupID)
		if display, ok := displays[record.GroupID]; ok && display.Name != "" {
			label = display.Name + "（群 " + maskGroupID(record.GroupID) + "）"
		}
		fmt.Fprintf(&builder, "· %s：%s 条 · %s 字\n", label,
			formatCount(record.Stats.Total), formatCount(record.Stats.TotalWords))
		shown++
	}
	return builder.String()
}

// handleGroupStats summarises one group without rendering a member ranking.
func (p *speechPlugin) handleGroupStats(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.eventConfig(ctx, c)
	if !ok {
		return sdk.Next, nil
	}
	if c.Event.GroupID <= 0 {
		return p.replyText(ctx, c, cfg, "群统计只能在群聊里使用。")
	}
	account := accountID(c)
	group := c.Event.GroupID
	now := p.localNow()
	scan := p.store.loadGroupUsers(ctx, c, account, group, 0)
	users := scan.Users
	notice := groupScanNotice(scan)
	today := now.Format("2006-01-02")
	var totalCount, totalWords, todayCount, todayWords uint64
	activeToday := 0
	for _, stats := range users {
		totalCount += stats.Total
		totalWords += stats.TotalWords
		bucket := stats.Daily[today]
		todayCount += bucket.Count
		todayWords += bucket.Words
		if bucket.Count > 0 {
			activeToday++
		}
	}
	text := groupStatsText(group, len(users), activeToday, totalCount, totalWords, todayCount, todayWords, notice)
	cells := []cardCell{
		{Label: "成员数", Value: formatCount(uint64(len(users))), Unit: "人"},
		{Label: "今日发言", Value: formatCount(todayCount), Unit: "条"},
		{Label: "累计发言", Value: formatCount(totalCount), Unit: "条"},
		{Label: "累计字数", Value: formatCount(totalWords), Unit: "字"},
	}
	lines := []cardGroupLine{
		{Name: "今日活跃成员", Value: fmt.Sprintf("%d 人", activeToday)},
		{Name: "今日字数", Value: formatCount(todayWords) + " 字"},
	}
	if len(users) > 0 {
		lines = append(lines, cardGroupLine{Name: "人均发言", Value: formatCount(totalCount/uint64(len(users))) + " 条"})
	}
	display := p.groupDisplay(ctx, c, account, group, true)
	subtitle := "数据截至 " + p.localTime(now).Format("2006-01-02 15:04") + " · " + display.label()
	if notice != "" {
		subtitle += " · " + notice
	}
	base := newCardBase(p.cardStyle(), "Speech Overview", "本群水群统计", "本群",
		subtitle, display.label(), reportCardHeight(len(lines)))
	base.GroupAvatar = display.Avatar
	base.GroupInitial = display.Initial
	data := globalCardData{cardBase: base, Cells: cells, Groups: lines}
	return p.renderCard(ctx, c, cfg, "speech.group", p.template("global"), &data, text)
}

func groupStatsText(group int64, members, activeToday int, totalCount, totalWords, todayCount, todayWords uint64, notice string) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "本群水群统计\n群 %s\n", maskGroupID(group))
	if notice != "" {
		fmt.Fprintf(&builder, "提示：%s\n", notice)
	}
	fmt.Fprintf(&builder, "成员数：%d 人（今日活跃 %d 人）\n", members, activeToday)
	fmt.Fprintf(&builder, "今日发言：%s 条 · %s 字\n", formatCount(todayCount), formatCount(todayWords))
	fmt.Fprintf(&builder, "累计发言：%s 条 · %s 字\n", formatCount(totalCount), formatCount(totalWords))
	return builder.String()
}

// groupListEntry is one lightweight index-only row of #水群查询群列表.
type groupListEntry struct {
	GroupID int64
	Members int
}

// handleGroupList lists the account's indexed groups with member counts. It
// stays index-only (no member-record scan) on purpose.
func (p *speechPlugin) handleGroupList(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.eventConfig(ctx, c)
	if !ok {
		return sdk.Next, nil
	}
	account := accountID(c)
	index := accountGroups(ctx, c, account)
	entries := make([]groupListEntry, 0, len(index.Groups))
	for _, group := range index.Groups {
		entries = append(entries, groupListEntry{GroupID: group, Members: len(groupMembers(ctx, c, account, group))})
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Members > entries[j].Members })
	visible := entries
	if len(visible) > cfg.GlobalStatsDisplayCount {
		visible = visible[:cfg.GlobalStatsDisplayCount]
	}
	groupIDs := make([]int64, 0, len(visible))
	for _, item := range visible {
		groupIDs = append(groupIDs, item.GroupID)
	}
	displays := p.resolveGroupDisplays(ctx, c, account, groupIDs, false)
	var builder strings.Builder
	fmt.Fprintf(&builder, "已统计群聊：%d 个\n", len(entries))
	for position, item := range entries {
		if position >= cfg.GlobalStatsDisplayCount {
			fmt.Fprintf(&builder, "……其余 %d 个群已省略。\n", len(entries)-position)
			break
		}
		label := "群 " + maskGroupID(item.GroupID)
		if display, ok := displays[item.GroupID]; ok && display.Name != "" {
			label = display.Name + "（群 " + maskGroupID(item.GroupID) + "）"
		}
		fmt.Fprintf(&builder, "· %s：%d 位成员\n", label, item.Members)
	}
	if len(entries) == 0 {
		builder.WriteString("本账号还没有记录任何群聊。")
	}
	return p.replyText(ctx, c, cfg, builder.String())
}

// globalGroupValue renders the right-hand value of one group row on the card:
// messages plus the exact member count for complete groups, and an honest
// fallback for a group whose members were only partially scanned.
func globalGroupValue(item groupGlobalSummary) string {
	if item.Partial {
		return fmt.Sprintf("%d 位成员（未扫全）", item.Members)
	}
	return fmt.Sprintf("%s 条 · %d 人", formatCount(item.Messages), item.Members)
}

// globalTextValue is the plain-text fallback variant: it also shows words.
func globalTextValue(item groupGlobalSummary) string {
	if item.Partial {
		return fmt.Sprintf("%d 位成员（未扫全）", item.Members)
	}
	return fmt.Sprintf("%s 条 · %s 字 · %d 位成员", formatCount(item.Messages), formatCount(item.Words), item.Members)
}

// handleGlobalStats aggregates every indexed group's member totals within the
// store's bounded cross-group scan (ADR 0030 §4) and renders the overview.
func (p *speechPlugin) handleGlobalStats(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.eventConfig(ctx, c)
	if !ok {
		return sdk.Next, nil
	}
	account := accountID(c)
	summary := p.store.globalSummary(ctx, c, account)
	if summary.HasError {
		p.warn("global_summary", account, errStatsStore)
	}
	since := "—"
	if summary.EarliestUnix > 0 {
		since = p.localTime(time.Unix(summary.EarliestUnix, 0)).Format("2006-01-02")
	}
	visible := summary.Groups
	if len(visible) > cfg.GlobalStatsDisplayCount {
		visible = visible[:cfg.GlobalStatsDisplayCount]
	}
	groupIDs := make([]int64, 0, len(visible))
	for _, item := range visible {
		groupIDs = append(groupIDs, item.GroupID)
	}
	displays := p.resolveGroupDisplays(ctx, c, account, groupIDs, true)
	lines := make([]cardGroupLine, 0, len(visible))
	textLines := make([]cardGroupLine, 0, len(visible))
	for _, item := range visible {
		display, ok := displays[item.GroupID]
		if !ok {
			display = groupDisplay{GroupID: item.GroupID, Masked: maskGroupID(item.GroupID), Initial: "群"}
		}
		lines = append(lines, display.line(globalGroupValue(item)))
		textLines = append(textLines, display.line(globalTextValue(item)))
	}
	if len(lines) == 0 {
		if summary.HasError {
			lines = append(lines, cardGroupLine{Name: "统计读取失败", Value: "请稍后再试"})
			textLines = append(textLines, cardGroupLine{Name: "统计读取失败", Value: "请稍后再试"})
		} else {
			lines = append(lines, cardGroupLine{Name: "暂无统计群聊", Value: "—"})
			textLines = append(textLines, cardGroupLine{Name: "暂无统计群聊", Value: "—"})
		}
	}
	text := globalStatsText(summary, since, textLines)
	cells := []cardCell{
		{Label: "统计群聊", Value: formatCount(uint64(len(summary.Groups))), Unit: "个"},
		{Label: "覆盖成员", Value: formatCount(uint64(summary.MemberTotal)), Unit: "人"},
		{Label: "累计发言", Value: formatCount(summary.TotalMsgs), Unit: "条"},
		{Label: "累计字数", Value: formatCount(summary.TotalWords), Unit: "字"},
	}
	subtitle := "自 " + since + " 起累计 · 跨群全量聚合"
	switch {
	case summary.HasError:
		subtitle = "自 " + since + " 起累计 · 部分统计读取失败，结果可能不完整"
	case summary.BudgetExpired && !summary.CapReached:
		subtitle = "自 " + since + " 起累计 · 读取超时，仅统计已扫描部分"
	case summary.Truncated:
		subtitle = "自 " + since + " 起累计 · 成员超限，部分群仅按索引计数"
	}
	base := newCardBase(p.cardStyle(), "Speech Global", "全局水群统计", "全局",
		subtitle, "账号 "+maskGroupID(account), globalCardHeight(len(lines)))
	data := globalCardData{cardBase: base, Cells: cells, Groups: lines}
	return p.renderCard(ctx, c, cfg, "speech.global", p.template("global"), &data, text)
}

// globalStatsText is the plain-text fallback: same totals and ordering as the
// card, keeping the long-standing "统计群聊：X 个" / "覆盖成员：Y 人" wording.
func globalStatsText(summary accountGlobalSummary, since string, lines []cardGroupLine) string {
	var builder strings.Builder
	builder.WriteString("全局水群统计\n")
	// The incomplete/error notice is global and stays at the top even when the
	// list below only prints the first five groups.
	if summary.HasError {
		builder.WriteString("说明：部分存储读取失败，以下统计结果可能不完整。\n")
	} else if summary.BudgetExpired && !summary.CapReached {
		builder.WriteString("说明：读取超时，以下仅统计已扫描部分群聊。\n")
	} else if summary.Truncated {
		builder.WriteString("说明：已达扫描上限，部分群仅按索引计数（未扫全）。\n")
	}
	fmt.Fprintf(&builder, "统计群聊：%s 个\n覆盖成员：%s 人\n",
		formatCount(uint64(len(summary.Groups))), formatCount(uint64(summary.MemberTotal)))
	fmt.Fprintf(&builder, "累计发言：%s 条\n累计字数：%s 字\n",
		formatCount(summary.TotalMsgs), formatCount(summary.TotalWords))
	fmt.Fprintf(&builder, "开始统计：%s\n", since)
	if len(lines) > 0 {
		builder.WriteString("\n发言最多的群：\n")
		for position, line := range lines {
			if position >= 5 {
				break
			}
			fmt.Fprintf(&builder, "· %s：%s\n", line.Name, line.Value)
		}
	}
	return builder.String()
}
