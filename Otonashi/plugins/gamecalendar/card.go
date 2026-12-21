package gamecalendar

import (
	"context"
	_ "embed"
	"fmt"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	cardWidth  = 760
	cardScale  = 2
	footerLeft = "Otonashi · 公共活动日历"
)

//go:embed assets/card.html
var cardHTML string

var cardTemplate, cardTemplateErr = sdk.ParseHTMLTemplate("gamecalendar.card", cardHTML)

type cardEventRow struct {
	Title         string
	StatusLabel   string
	StatusClass   string
	DateRange     string
	RemainingText string
	Progress      int
	Tag           string
}

type cardGameSection struct {
	GameLabel  string
	BadgeClass string
	Banners    []cardEventRow
	Events     []cardEventRow
	Degraded   bool
	ErrReason  string
	Empty      bool
}

type cardView struct {
	Height      int
	IsAggregate bool
	Title       string
	BadgeText   string
	BadgeClass  string
	DateText    string
	BannerCount int
	EventCount  int
	EndingSoon  int
	Sections    []cardGameSection
	FooterLeft  string
}

func toEventRows(items []CalendarEvent) []cardEventRow {
	rows := make([]cardEventRow, 0, len(items))
	for _, item := range items {
		rows = append(rows, cardEventRow{
			Title:         item.Title,
			StatusLabel:   item.Status.Label(),
			StatusClass:   item.Status.CSSClass(),
			DateRange:     item.DateRange,
			RemainingText: item.RemainingText,
			Progress:      item.Progress,
			Tag:           item.Tag,
		})
	}
	return rows
}

func toGameSection(cal GameCalendar) cardGameSection {
	banners := toEventRows(cal.Banners)
	events := toEventRows(cal.Events)
	return cardGameSection{
		GameLabel:  cal.Game.Label(),
		BadgeClass: cal.Game.BadgeClass(),
		Banners:    banners,
		Events:     events,
		Degraded:   cal.Degraded,
		ErrReason:  cal.ErrReason,
		Empty:      !cal.Degraded && len(banners) == 0 && len(events) == 0,
	}
}

func estimateCardHeight(sections []cardGameSection, isAggregate bool) int {
	// Outer padding + glass border + header + stat row + footer + safety buffer.
	height := 48 + 2 + 52 + 76 + 38 + 36 + 32
	for _, sec := range sections {
		if isAggregate {
			height += 38
		}
		if sec.Degraded || sec.Empty {
			height += 54
			continue
		}
		if len(sec.Banners) > 0 {
			height += 28 + len(sec.Banners)*64
		}
		if len(sec.Events) > 0 {
			height += 28 + len(sec.Events)*64
		}
		height += 14
	}
	if height < 300 {
		height = 300
	}
	if height > 2400 {
		height = 2400
	}
	return height
}

func buildSingleCardView(cal GameCalendar, now time.Time) cardView {
	sections := []cardGameSection{toGameSection(cal)}
	return cardView{
		Height:      estimateCardHeight(sections, false),
		IsAggregate: false,
		Title:       cal.Game.Label() + " · 活动日历",
		BadgeText:   cal.Game.ShortLabel(),
		BadgeClass:  cal.Game.BadgeClass(),
		DateText:    now.In(shanghaiZone).Format("2006-01-02 15:04") + " UTC+8",
		BannerCount: cal.BannerCount,
		EventCount:  cal.EventCount,
		EndingSoon:  cal.EndingSoon,
		Sections:    sections,
		FooterLeft:  footerLeft,
	}
}

func buildAggregateCardView(agg AggregateCalendar) cardView {
	sections := make([]cardGameSection, 0, len(agg.Games))
	for _, cal := range agg.Games {
		sections = append(sections, toGameSection(cal))
	}
	return cardView{
		Height:      estimateCardHeight(sections, true),
		IsAggregate: true,
		Title:       "二游公共活动日历",
		BadgeText:   "三游总览",
		BadgeClass:  "aggregate",
		DateText:    agg.GeneratedAt.In(shanghaiZone).Format("2006-01-02 15:04") + " UTC+8",
		BannerCount: agg.BannerCount,
		EventCount:  agg.EventCount,
		EndingSoon:  agg.EndingSoon,
		Sections:    sections,
		FooterLeft:  footerLeft,
	}
}

func formatEventLines(builder *strings.Builder, label string, items []CalendarEvent) {
	if len(items) == 0 {
		return
	}
	builder.WriteString(label + "\n")
	for _, item := range items {
		builder.WriteString(fmt.Sprintf("· [%s] %s (%s · %s)\n",
			item.Status.Label(), item.Title, item.DateRange, item.RemainingText))
	}
}

func formatSingleFallback(cal GameCalendar, now time.Time) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("【%s 活动日历】(%s UTC+8)\n", cal.Game.Label(), now.In(shanghaiZone).Format("01-02 15:04")))
	if cal.Degraded {
		b.WriteString("暂时无法获取公告数据，请稍后再试。")
		return b.String()
	}
	b.WriteString(fmt.Sprintf("卡池 %d · 活动 %d · 即将结束 %d\n", cal.BannerCount, cal.EventCount, cal.EndingSoon))
	if len(cal.Banners) == 0 && len(cal.Events) == 0 {
		b.WriteString("当前暂无符合条件的卡池或限时活动。")
		return b.String()
	}
	formatEventLines(&b, "▸ 卡池", cal.Banners)
	formatEventLines(&b, "▸ 活动", cal.Events)
	return strings.TrimSpace(b.String())
}

func formatAggregateFallback(agg AggregateCalendar) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("【二游公共活动日历】(%s UTC+8)\n", agg.GeneratedAt.In(shanghaiZone).Format("01-02 15:04")))
	b.WriteString(fmt.Sprintf("合计：卡池 %d · 活动 %d · 即将结束 %d\n", agg.BannerCount, agg.EventCount, agg.EndingSoon))
	for _, cal := range agg.Games {
		b.WriteString(fmt.Sprintf("\n── %s ──\n", cal.Game.Label()))
		if cal.Degraded {
			b.WriteString("暂时无法获取该游戏公告。\n")
			continue
		}
		if len(cal.Banners) == 0 && len(cal.Events) == 0 {
			b.WriteString("当前暂无进行中或预告条目。\n")
			continue
		}
		formatEventLines(&b, "▸ 卡池", cal.Banners)
		formatEventLines(&b, "▸ 活动", cal.Events)
	}
	return strings.TrimSpace(b.String())
}

func (p *plugin) sendCard(ctx context.Context, c *sdk.Context, view cardView, fallback string) (sdk.Result, error) {
	if cardTemplateErr != nil || cardTemplate == nil || c == nil || c.Render == nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	page, err := cardTemplate.Render(view)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	return sendGlass(ctx, c, page, view.Height, fallback, "")
}

func sendGlass(ctx context.Context, c *sdk.Context, page string, height int, fallback, copyText string) (sdk.Result, error) {
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: page,
		Options: sdk.RenderOptions{
			Width:             cardWidth,
			Height:            height,
			DeviceScaleFactor: cardScale,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			OmitBackground:    true,
			CaptureSelector:   ".card",
		},
	})
	if outcome.Image == nil || len(outcome.Image.Data) == 0 {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	segment, err := pluginkit.CompressCardTo(outcome.Image.Data, pluginkit.MaxCardBytes)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	segments := []sdk.Segment{segment}
	if copyText != "" {
		segments = append(segments, sdk.Text("\n"+copyText))
	}
	if _, err := c.Reply(ctx, segments...); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}
