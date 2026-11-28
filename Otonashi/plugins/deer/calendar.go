package deer

import (
	"fmt"
	"html/template"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

const (
	// deerNameLimit bounds the rendered name so a very long group card cannot
	// push the footer or the border out of the fixed viewport. The stored state
	// and the text fallback keep the full name.
	deerNameLimit = 32
	// deerCalendarNameLong is the rune count above which the card switches to a
	// smaller name style.
	deerCalendarNameLong = 12
)

type deerCell struct {
	Day     int
	Label   string
	Count   int64
	Display string
	Counted bool
	Today   bool
	Empty   bool
}

type deerWeek struct {
	Cells []deerCell
}

type deerCalendarData struct {
	Title       string
	Month       string
	Name        string
	NameLong    bool
	Status      string
	Height      int
	Weeks       []deerWeek
	Total       int64
	Counted     int
	Summary     string
	BrandCSS    template.CSS
	BrandFooter template.HTML
}

// deerCalendarHeight reserves a fixed viewport per week row. The card lays the
// week rows out with flex:1, so a 4-week month gets taller cells than a 6-week
// month while every month keeps the same outer size formula.
func deerCalendarHeight(weeks int) int {
	if weeks < 4 {
		weeks = 4
	}
	if weeks > 6 {
		weeks = 6
	}
	return 250 + weeks*92
}

func deerCalendarDataOf(view deerView, status string) deerCalendarData {
	name, longName := deerDisplayName(view.Name)
	parsed, err := time.Parse(deerMonthLayout, view.Month)
	if err != nil {
		// The month string is validated before a view is built; a failure here
		// only affects presentation and falls back to a 30-day grid.
		parsed = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	year, month := parsed.Year(), int(parsed.Month())
	daysInMonth := time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC).Day()
	firstWeekday := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC).Weekday()
	offset := (int(firstWeekday) + 6) % 7 // Monday first: Sunday becomes 6.
	totalCells := offset + daysInMonth
	weekCount := (totalCells + 6) / 7
	if weekCount < 4 {
		weekCount = 4
	}

	weeks := make([]deerWeek, 0, weekCount)
	day := 1
	for week := 0; week < weekCount; week++ {
		cells := make([]deerCell, 7)
		for column := 0; column < 7; column++ {
			index := week*7 + column
			if index < offset || day > daysInMonth {
				cells[column] = deerCell{Empty: true}
				continue
			}
			count := view.Days[day]
			display, counted := deerCountLabel(count)
			cells[column] = deerCell{
				Day:     day,
				Label:   strconv.Itoa(day),
				Count:   count,
				Display: display,
				Counted: counted,
				Today:   day == view.Today,
			}
			day++
		}
		weeks = append(weeks, deerWeek{Cells: cells})
	}

	data := deerCalendarData{
		Title:       view.Month + " 鹿月历",
		Month:       view.Month,
		Name:        name,
		NameLong:    longName,
		Status:      status,
		Height:      deerCalendarHeight(len(weeks)),
		Weeks:       weeks,
		Total:       view.Total,
		Counted:     view.Counted,
		Summary:     fmt.Sprintf("本月合计 %d 次 · 有记录 %d 天", view.Total, view.Counted),
		BrandCSS:    template.CSS(pluginkit.BrandWatermarkCSS),
		BrandFooter: template.HTML(pluginkit.BrandWatermarkHTML()),
	}
	return data
}

// deerDisplayName prefers a group card over the account nickname and truncates
// only the rendered value. A name that needed truncation also uses the compact
// style.
func deerDisplayName(name string) (string, bool) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "未知用户", false
	}
	runes := []rune(trimmed)
	if len(runes) > deerNameLimit {
		return string(runes[:deerNameLimit-1]) + "…", true
	}
	return trimmed, len(runes) > deerCalendarNameLong
}

// deerCountLabel maps a stored count to the calendar glyph. Counts above 99
// keep their real stored value and only the label saturates.
func deerCountLabel(count int64) (string, bool) {
	switch {
	case count <= 0:
		return "", false
	case count == 1:
		return "✓", true
	case count > 99:
		return "x99+", true
	default:
		return "x" + strconv.FormatInt(count, 10), true
	}
}

func deerCalendarText(data deerCalendarData, note string) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "【鹿月历】%s · %s\n", data.Month, data.Name)
	fmt.Fprintf(&builder, "状态：%s\n", data.Status)
	fmt.Fprintf(&builder, "本月合计：%d 次（有记录 %d 天）\n", data.Total, data.Counted)
	builder.WriteString("记录：")
	first := true
	for _, week := range data.Weeks {
		for _, cell := range week.Cells {
			if cell.Empty || cell.Count <= 0 {
				continue
			}
			if !first {
				builder.WriteString("；")
			}
			first = false
			fmt.Fprintf(&builder, "%d 日 ×%d", cell.Day, cell.Count)
		}
	}
	if first {
		builder.WriteString("本月暂无有效次数")
	}
	if trimmed := strings.TrimSpace(note); trimmed != "" {
		fmt.Fprintf(&builder, "\n（%s）", trimmed)
	}
	return builder.String()
}
