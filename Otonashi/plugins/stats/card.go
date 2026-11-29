package stats

import (
	"fmt"
	"html/template"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

const (
	// cardWidth is the shared journal-sheet width.
	cardWidth = 700
	// cardBaseHeight covers the header, title, stat grid, section title and
	// footer. It is fitted on a real Chromium render with the flex sheet, so the
	// footer lands on the bottom edge instead of leaving a blank band.
	cardBaseHeight = 344
	// cardRowHeight is one ranking row including its bar, fitted from the 1/10/20
	// row renders (67.8px); rounding up keeps the last row unclipped.
	cardRowHeight = 68
	// cardEmptyHeight is measured separately: the empty box is a fixed block,
	// not a row grid, so base+rows does not describe it.
	cardEmptyHeight = 433
	// cardMaxHeight leaves room for the maximum top_n (20 rows) so a legal
	// configuration never produces a clipped card.
	cardMaxHeight = 1780
	// cardDetailBaseHeight covers a one-line detail name plus the secondary
	// section title and footer; cardDetailEmptyHeight is the same card without a
	// secondary list. Long names add one cardDetailLineHeight per extra line.
	cardDetailBaseHeight   = 455
	cardDetailEmptyHeight  = 414
	cardDetailLineHeight   = 27
	detailNameCharsPerLine = 29
	maxDetailNameLines     = 4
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
	if height > cardMaxHeight {
		height = cardMaxHeight
	}
	return height
}

// detailHeightFor adds the wrapped lines of the primary name: the detail panel
// is a flowing block, so a long command name pushes the footer down.
func detailHeightFor(rows, nameLines int) int {
	base := cardDetailEmptyHeight
	if rows > 0 {
		base = cardDetailBaseHeight
	}
	if nameLines < 1 {
		nameLines = 1
	}
	if nameLines > maxDetailNameLines {
		nameLines = maxDetailNameLines
	}
	height := base + (nameLines-1)*cardDetailLineHeight + rows*cardRowHeight
	if height > cardMaxHeight {
		height = cardMaxHeight
	}
	return height
}

func detailNameLines(name string) int {
	lines := (utf8.RuneCountInString(name) + detailNameCharsPerLine - 1) / detailNameCharsPerLine
	if lines < 1 {
		lines = 1
	}
	if lines > maxDetailNameLines {
		lines = maxDetailNameLines
	}
	return lines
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
	if data.Empty {
		data.Height = cardEmptyHeight
	} else {
		data.Height = cardHeight(len(data.Rows))
	}
	return data
}

func buildGlobalCard(selected Window, day, month, total Snapshot, rows []Entry, overview Overview, settings settings) cardData {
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
	selectedSnapshot := day
	switch selected {
	case WindowMonth:
		selectedSnapshot = month
	case WindowTotal:
		selectedSnapshot = total
	}
	data.Rows = buildRows(rows, selectedSnapshot.Max)
	data.RowsTitle = selected.Label() + "榜单"
	if len(rows) == 0 {
		data.Empty = true
		data.EmptyHint = selected.Label() + "窗口还没有任何触发记录。"
	}
	if settings.showFootnotes {
		data.Footnote = fmt.Sprintf("失败 %d · 拒绝 %d · 冷却 %d（本进程）",
			overview.Failed, overview.Denied, overview.Cooldown)
	}
	if data.Empty {
		data.Height = cardEmptyHeight
	} else {
		data.Height = cardHeight(len(data.Rows))
	}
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
	var share float64
	if snapshot.WindowCount > 0 {
		share = float64(primary.Count) * 100 / float64(snapshot.WindowCount)
	}
	data.DetailShare = fmt.Sprintf("占本窗口 %.1f%%", share)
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
	data.Height = detailHeightFor(len(data.Rows), detailNameLines(primary.DisplayName()))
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

func globalFallback(selected Window, day, month, total Snapshot, rows []Entry, overview Overview) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "【全局指令统计 · %s】\n", selected.Label())
	fmt.Fprintf(&builder, "累计 %s · 今日 %s · 本月 %s\n",
		formatCount(total.Total), formatCount(day.WindowCount), formatCount(month.WindowCount))
	fmt.Fprintf(&builder, "拦截与异常：失败 %d · 拒绝 %d · 冷却 %d\n",
		overview.Failed, overview.Denied, overview.Cooldown)
	if len(rows) == 0 {
		fmt.Fprintf(&builder, "%s窗口还没有任何触发记录。", selected.Label())
		return builder.String()
	}
	fmt.Fprintf(&builder, "%s榜单：\n", selected.Label())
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
