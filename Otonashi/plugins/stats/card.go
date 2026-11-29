package stats

import (
	"fmt"
	"html/template"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

const (
	// cardWidth is the shared journal-sheet width.
	cardWidth = 700
	// cardBaseHeight covers the header, title, stat grid and footer. It was
	// measured on a real render: below this the footer and the last row are
	// clipped even with zero rows.
	cardBaseHeight = 448
	// cardRowHeight is one ranking row including its bar. It is calibrated on a
	// real Chromium render at the shipped font stack (57px undercounted the
	// two-line row and clipped the last entry at top_n=20).
	cardRowHeight = 62
	// cardMaxHeight leaves room for the maximum top_n (20 rows) so a legal
	// configuration never produces a clipped card.
	cardMaxHeight = 1780
	// cardMinHeight keeps an almost empty card from looking clipped.
	cardMinHeight = 560
	// maxInspectRows bounds the secondary list on a detail card.
	maxInspectRows = 6
)

type cardStat struct {
	Value string
	Label string
}

type cardRow struct {
	Rank    int
	Name    string
	Plugin  string
	Count   string
	Percent int
	Top     bool
}

// cardData is the single template payload for the ranking, global and detail
// views. The template branches on Detail so one file owns the whole visual
// language.
type cardData struct {
	DesignCSS   template.CSS
	Corners     template.HTML
	BrandFooter template.HTML
	ThemeClass  string
	Badge       string
	Date        string
	Title       string
	Subtitle    string
	Stats       []cardStat
	Rows        []cardRow
	RowsTitle   string
	Empty       bool
	EmptyHint   string
	Footnote    string
	Height      int

	Detail      bool
	DetailName  string
	DetailMeta  string
	DetailCount string
	DetailShare string
	DetailNote  string
}

func newCardData() cardData {
	return cardData{
		DesignCSS:   template.CSS(pluginkit.CardDesignCSS(pluginkit.ThemeFreshLight)),
		Corners:     template.HTML(pluginkit.JournalCornersHTML()),
		BrandFooter: template.HTML(pluginkit.BrandWatermarkHTML()),
		ThemeClass:  pluginkit.CardThemeClass(pluginkit.ThemeFreshLight),
		Date:        time.Now().Format("2006-01-02 15:04"),
	}
}

func buildRows(entries []Entry, max uint64) []cardRow {
	rows := make([]cardRow, 0, len(entries))
	for index, entry := range entries {
		rows = append(rows, cardRow{
			Rank: index + 1, Name: entry.DisplayName(), Plugin: entry.DisplayPlugin(),
			Count: formatCount(entry.Count), Percent: barPercent(entry.Count, max), Top: index < 3,
		})
	}
	return rows
}

func barPercent(count, max uint64) int {
	if max == 0 {
		return 0
	}
	percent := int(count * 100 / max)
	if percent < 4 {
		percent = 4
	}
	if percent > 100 {
		percent = 100
	}
	return percent
}

func cardHeight(rows int) int {
	height := cardBaseHeight + rows*cardRowHeight
	if height < cardMinHeight {
		height = cardMinHeight
	}
	if height > cardMaxHeight {
		height = cardMaxHeight
	}
	return height
}

func buildRankCard(window Window, snapshot Snapshot, rows []Entry, settings settings) cardData {
	data := newCardData()
	data.Badge = "触发统计 · STATS"
	data.Title = "本群指令排行"
	data.Subtitle = fmt.Sprintf("%s · 前 %d 名 · 仅统计本群", window.Label(), settings.topN)
	if window == WindowTotal {
		// The cumulative window would otherwise repeat its own total in slot 2.
		data.Stats = []cardStat{
			{Value: formatCount(snapshot.Total), Label: "累计触发"},
			{Value: fmt.Sprintf("%d", snapshot.ActiveRules()), Label: "活跃指令"},
			{Value: fmt.Sprintf("%d", snapshot.ActivePlugins()), Label: "活跃插件"},
			{Value: formatCount(snapshot.Max), Label: "单条最高"},
		}
	} else {
		data.Stats = []cardStat{
			{Value: formatCount(snapshot.Total), Label: "累计触发"},
			{Value: formatCount(snapshot.WindowCount), Label: window.Label() + "触发"},
			{Value: fmt.Sprintf("%d", snapshot.ActiveRules()), Label: "活跃指令"},
			{Value: fmt.Sprintf("%d", snapshot.ActivePlugins()), Label: "活跃插件"},
		}
	}
	data.Rows = buildRows(rows, snapshot.Max)
	data.RowsTitle = window.Label() + "榜单"
	if len(rows) == 0 {
		data.Empty = true
		data.EmptyHint = "本群还没有可统计的触发，先发几条指令暖暖场吧。"
	}
	if settings.showFootnotes {
		data.Footnote = "调度中心实时采集 · 仅记录计数，不保存消息内容"
	}
	data.Height = cardHeight(len(data.Rows))
	return data
}

func buildGlobalCard(day, month, total Snapshot, rows []Entry, overview Overview, settings settings) cardData {
	data := newCardData()
	data.Badge = "触发统计 · 全局"
	data.Title = "全局指令统计"
	data.Subtitle = "全账号合并 · 仅主人可见"
	anomalies := overview.Failed + overview.Denied + overview.Cooldown
	data.Stats = []cardStat{
		{Value: formatCount(total.Total), Label: "累计触发"},
		{Value: formatCount(day.WindowCount), Label: "今日触发"},
		{Value: formatCount(month.WindowCount), Label: "本月触发"},
		{Value: formatCount(anomalies), Label: "拦截与异常"},
	}
	data.Rows = buildRows(rows, day.Max)
	data.RowsTitle = "今日榜单"
	if len(rows) == 0 {
		data.Empty = true
		data.EmptyHint = "今天还没有任何触发记录。"
	}
	if settings.showFootnotes {
		data.Footnote = fmt.Sprintf("失败 %d · 拒绝 %d · 冷却 %d（本进程）",
			overview.Failed, overview.Denied, overview.Cooldown)
	}
	data.Height = cardHeight(len(data.Rows))
	return data
}

func buildInspectCard(query string, window Window, snapshot Snapshot, matches []Entry, settings settings) cardData {
	data := newCardData()
	primary := matches[0]
	data.Badge = "触发统计 · 明细"
	data.Detail = true
	data.Title = "指令统计"
	data.Subtitle = fmt.Sprintf("关键词「%s」· %s · 命中 %d 条", query, window.Label(), len(matches))
	data.DetailName = primary.DisplayName()
	data.DetailMeta = fmt.Sprintf("插件 %s（%s）· %s", primary.DisplayPlugin(), primary.PluginID, stageLabel(primary.Stage))
	data.DetailCount = formatCount(primary.Count)
	share := 0
	if snapshot.WindowCount > 0 {
		share = int(primary.Count * 100 / snapshot.WindowCount)
	}
	data.DetailShare = fmt.Sprintf("占本窗口 %.1f%%", float64(share))
	data.DetailNote = fmt.Sprintf("本窗口共 %d 条指令、%d 个插件；累计 %s 次触发",
		snapshot.ActiveRules(), snapshot.ActivePlugins(), formatCount(snapshot.Total))
	if len(matches) > 1 {
		rest := matches[1:]
		if len(rest) > maxInspectRows {
			rest = rest[:maxInspectRows]
		}
		data.RowsTitle = "其他相关条目"
		data.Rows = buildRows(rest, snapshot.Max)
	}
	if settings.showFootnotes {
		data.Footnote = "调度中心实时采集 · 仅记录计数，不保存消息内容"
	}
	data.Height = cardHeight(len(data.Rows) + 2)
	return data
}

func stageLabel(stage Stage) string {
	switch stage {
	case StageAccept:
		return "接管阶段"
	case StageSession:
		return "会话阶段"
	default:
		return "规则阶段"
	}
}

// rankFallback is the text reply used when rendering is unavailable. It stays
// under a screenful so a text-only deployment is still useful.
func rankFallback(window Window, snapshot Snapshot, rows []Entry) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "【本群指令排行 · %s】\n", window.Label())
	if len(rows) == 0 {
		builder.WriteString("本群还没有可统计的触发。\n")
		return builder.String()
	}
	for index, entry := range rows {
		fmt.Fprintf(&builder, "%d. %s（%s） %s\n", index+1, entry.DisplayName(), entry.DisplayPlugin(), formatCount(entry.Count))
	}
	fmt.Fprintf(&builder, "累计 %s 次 · %d 条指令 · %d 个插件",
		formatCount(snapshot.Total), snapshot.ActiveRules(), snapshot.ActivePlugins())
	return builder.String()
}

func globalFallback(day, month, total Snapshot, rows []Entry, overview Overview) string {
	var builder strings.Builder
	builder.WriteString("【全局指令统计】\n")
	fmt.Fprintf(&builder, "累计 %s · 今日 %s · 本月 %s\n",
		formatCount(total.Total), formatCount(day.WindowCount), formatCount(month.WindowCount))
	fmt.Fprintf(&builder, "拦截与异常：失败 %d · 拒绝 %d · 冷却 %d\n",
		overview.Failed, overview.Denied, overview.Cooldown)
	if len(rows) == 0 {
		builder.WriteString("今天还没有任何触发记录。")
		return builder.String()
	}
	builder.WriteString("今日榜单：\n")
	for index, entry := range rows {
		fmt.Fprintf(&builder, "%d. %s（%s） %s\n", index+1, entry.DisplayName(), entry.DisplayPlugin(), formatCount(entry.Count))
	}
	return strings.TrimRight(builder.String(), "\n")
}

func inspectFallback(query string, window Window, snapshot Snapshot, matches []Entry) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "【指令统计 · %s · %s】\n", query, window.Label())
	for index, entry := range matches {
		if index >= 6 {
			fmt.Fprintf(&builder, "……另有 %d 条\n", len(matches)-index)
			break
		}
		fmt.Fprintf(&builder, "- %s（%s / %s） %s 次\n",
			entry.DisplayName(), entry.PluginID, stageLabel(entry.Stage), formatCount(entry.Count))
	}
	fmt.Fprintf(&builder, "本窗口共 %d 条指令 · %d 个插件", snapshot.ActiveRules(), snapshot.ActivePlugins())
	return builder.String()
}
