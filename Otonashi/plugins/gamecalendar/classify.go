package gamecalendar

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

const (
	endingSoonThreshold   = 48 * time.Hour
	maxAnnouncementWindow = 180 * 24 * time.Hour
)

// shanghaiZone uses a fixed UTC+8 zone so parsing never depends on OS tzdata.
var shanghaiZone = time.FixedZone("Asia/Shanghai", 8*3600)

var noiseKeywords = []string{
	"停服维护",
	"停机维护",
	"更新维护",
	"维护公告",
	"维护通知",
	"维护说明",
	"预下载",
	"问卷调查",
	"问卷",
	"调研",
	"防沉迷",
	"修复说明",
	"问题修复",
	"已知问题",
	"故障说明",
	"补偿说明",
	"常驻玩法",
	"常驻说明",
	"玩法说明",
	"协议更新",
	"隐私政策",
	"适龄提示",
	"违规处理",
	"封禁说明",
	"账号安全",
	"意见征集",
	"公平运营",
	"概率公示",
	"更新说明",
	"更新公告",
	"优化说明",
	"礼包",
	"商城",
	"商店",
	"纪行",
	"无名勋礼",
	"城募",
	"创作赛",
	"创作者",
	"激励计划",
	"展示页",
	"纪念站",
	"米游社",
	"周边",
	"新品情报",
}

// excludedBannerKeywords name informational or permanent announcements that
// contain words like "跃迁"/"祈愿" but are not current limited banners.
var excludedBannerKeywords = []string{
	"常驻祈愿",
	"新手自选",
	"跃迁记录统计",
	"联动跃迁说明",
}

var bannerKeywords = []string{
	"祈愿",
	"神铸赋形",
	"活动跃迁",
	"流光定影",
	"角色跃迁",
	"光锥跃迁",
	"跃迁",
	"独家频段",
	"音擎频段",
	"变奏频段",
	"限定频段",
	"频段",
	"调频",
	"集录祈愿",
	"频率校准",
	"卡池",
}

var eventCategoryKeywords = []string{
	"活动",
	"祈愿",
	"跃迁",
	"频段",
	"扭蛋",
	"调频",
	"限定",
	"限时",
	"卡池",
}

var eventTitleKeywords = []string{
	"活动",
	"限时",
	"双倍",
	"奖励",
	"祈愿",
	"跃迁",
	"频段",
	"扭蛋",
	"调频",
	"卡池",
	"赛季",
}

var noiseCategoryKeywords = []string{
	"停服",
	"维护",
	"修复",
	"问题",
	"调查",
	"问卷",
	"系统公告",
	"重要公告",
}

var timeLayouts = []string{
	"2006-01-02 15:04:05",
	"2006-01-02 15:04",
	"2006-01-02",
}

func parseShanghaiTime(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return parsed.In(shanghaiZone), true
	}
	for _, layout := range timeLayouts {
		if parsed, err := time.ParseInLocation(layout, trimmed, shanghaiZone); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

func cleanText(raw string) string {
	return pluginkit.CleanMiyousheText(raw)
}

func isNoiseAnnouncement(title, categoryLabel, tagLabel string) bool {
	combined := title + " " + tagLabel
	for _, kw := range noiseKeywords {
		if strings.Contains(combined, kw) {
			return true
		}
	}
	for _, kw := range excludedBannerKeywords {
		if strings.Contains(combined, kw) {
			return true
		}
	}
	for _, kw := range noiseCategoryKeywords {
		if strings.Contains(categoryLabel, kw) || strings.Contains(tagLabel, kw) {
			return true
		}
	}
	return false
}

func isBannerAnnouncement(title, categoryLabel, tagLabel string) bool {
	for _, kw := range excludedBannerKeywords {
		if strings.Contains(title, kw) || strings.Contains(tagLabel, kw) {
			return false
		}
	}
	for _, kw := range bannerKeywords {
		if strings.Contains(title, kw) || strings.Contains(tagLabel, kw) {
			return true
		}
	}
	for _, kw := range []string{"祈愿", "跃迁", "频段", "扭蛋", "调频", "卡池"} {
		if strings.Contains(categoryLabel, kw) {
			return true
		}
	}
	return false
}

func isEventCategory(categoryLabel, tagLabel string) bool {
	if categoryLabel == "" && tagLabel == "" {
		return true
	}
	for _, kw := range eventCategoryKeywords {
		if strings.Contains(categoryLabel, kw) || strings.Contains(tagLabel, kw) {
			return true
		}
	}
	return false
}

// isEventAnnouncement accepts normal event categories, event-like titles in
// generic announcement buckets (Star Rail's "公告"/"重要"), and featured
// picture-list entries (data.pic_list[].type_list[] with pic_type=2) after
// noise/duration filtering. Featured entries include some event announcements
// whose titles do not contain the literal word "活动".
func isEventAnnouncement(title, categoryLabel, tagLabel string, featured bool) bool {
	if isEventCategory(categoryLabel, tagLabel) {
		return true
	}
	for _, kw := range eventTitleKeywords {
		if strings.Contains(title, kw) {
			return true
		}
	}
	return featured
}

func evaluateStatus(start, end, now time.Time) EventStatus {
	if !now.Before(end) {
		return StatusEnded
	}
	if now.Before(start) {
		return StatusUpcoming
	}
	if end.Sub(now) <= endingSoonThreshold {
		return StatusEndingSoon
	}
	return StatusActive
}

func computeProgress(start, end, now time.Time) int {
	if !now.After(start) {
		return 0
	}
	if !now.Before(end) {
		return 100
	}
	total := end.Sub(start)
	if total <= 0 {
		return 0
	}
	elapsed := now.Sub(start)
	pct := int((elapsed * 100) / total)
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

func formatRemaining(status EventStatus, start, end, now time.Time) string {
	switch status {
	case StatusUpcoming:
		diff := start.Sub(now)
		days := int(diff / (24 * time.Hour))
		hours := int((diff % (24 * time.Hour)) / time.Hour)
		switch {
		case days > 0 && hours > 0:
			return fmt.Sprintf("%d 天 %d 小时后开启", days, hours)
		case days > 0:
			return fmt.Sprintf("%d 天后开启", days)
		case hours > 0:
			return fmt.Sprintf("%d 小时后开启", hours)
		default:
			minutes := int(diff / time.Minute)
			if minutes < 1 {
				minutes = 1
			}
			return fmt.Sprintf("%d 分钟后开启", minutes)
		}
	case StatusEndingSoon:
		diff := end.Sub(now)
		hours := int(diff / time.Hour)
		if hours >= 1 {
			return fmt.Sprintf("仅剩 %d 小时", hours)
		}
		minutes := int(diff / time.Minute)
		if minutes < 1 {
			minutes = 1
		}
		return fmt.Sprintf("仅剩 %d 分钟", minutes)
	case StatusActive:
		diff := end.Sub(now)
		days := int(diff / (24 * time.Hour))
		hours := int((diff % (24 * time.Hour)) / time.Hour)
		if days > 0 && hours > 0 {
			return fmt.Sprintf("剩 %d 天 %d 小时", days, hours)
		}
		if days > 0 {
			return fmt.Sprintf("剩 %d 天", days)
		}
		if hours > 0 {
			return fmt.Sprintf("仅剩 %d 小时", hours)
		}
		return "仅剩不足 1 小时"
	default:
		return "已结束"
	}
}

func formatDateRange(start, end time.Time) string {
	return fmt.Sprintf("%s - %s", start.In(shanghaiZone).Format("01/02"), end.In(shanghaiZone).Format("01/02"))
}

func statusSortRank(status EventStatus) int {
	switch status {
	case StatusEndingSoon:
		return 0
	case StatusActive:
		return 1
	case StatusUpcoming:
		return 2
	default:
		return 3
	}
}

func sortCalendarEvents(events []CalendarEvent) {
	sort.SliceStable(events, func(i, j int) bool {
		a, b := events[i], events[j]
		if a.Kind != b.Kind {
			return a.Kind == KindBanner
		}
		ra, rb := statusSortRank(a.Status), statusSortRank(b.Status)
		if ra != rb {
			return ra < rb
		}
		if a.Status == StatusUpcoming {
			if !a.StartTime.Equal(b.StartTime) {
				return a.StartTime.Before(b.StartTime)
			}
		} else if !a.EndTime.Equal(b.EndTime) {
			return a.EndTime.Before(b.EndTime)
		}
		return a.Title < b.Title
	})
}

// buildGameCalendar classifies raw announcement items relative to now and applies
// config filters (show_upcoming, max_items_per_game).
func buildGameCalendar(game Game, raw []annItemWithCategory, now time.Time, cfg Config) GameCalendar {
	now = now.In(shanghaiZone)
	seen := make(map[string]struct{}, len(raw))
	banners := make([]CalendarEvent, 0, 4)
	events := make([]CalendarEvent, 0, 8)

	for _, entry := range raw {
		item := entry.item
		title := cleanText(item.Title)
		if title == "" {
			continue
		}
		catLabel := cleanText(item.TypeLabel)
		if catLabel == "" {
			catLabel = cleanText(entry.categoryLabel)
		}
		tagLabel := cleanText(item.TagLabel)

		if isNoiseAnnouncement(title, catLabel, tagLabel) {
			continue
		}

		isBanner := isBannerAnnouncement(title, catLabel, tagLabel)
		if !isBanner && !isEventAnnouncement(title, catLabel, tagLabel, entry.featured) {
			continue
		}

		start, okStart := parseShanghaiTime(item.StartTime)
		end, okEnd := parseShanghaiTime(item.EndTime)
		if !okStart || !okEnd || !end.After(start) {
			continue
		}
		// Drop long-running permanent/placeholder notices such as 10-year
		// "跃迁记录统计" notes, permanent newbie-select banners, and evergreen
		// season notices. Real limited banners/events normally run <= 180 days
		// in total and leave <= 180 days remaining at any point.
		if end.Sub(start) > maxAnnouncementWindow || end.Sub(now) > maxAnnouncementWindow {
			continue
		}

		status := evaluateStatus(start, end, now)
		if status == StatusEnded {
			continue
		}
		if status == StatusUpcoming && !cfg.ShowUpcoming {
			continue
		}

		dedupKey := fmt.Sprintf("%d|%s", item.AnnID, title)
		if item.AnnID == 0 {
			dedupKey = fmt.Sprintf("%s|%s|%s", title, start.Format(time.RFC3339), end.Format(time.RFC3339))
		}
		if _, dup := seen[dedupKey]; dup {
			continue
		}
		seen[dedupKey] = struct{}{}

		kind := KindEvent
		if isBanner {
			kind = KindBanner
		}

		ev := CalendarEvent{
			ID:            item.AnnID,
			Game:          game,
			Kind:          kind,
			Status:        status,
			Title:         title,
			Subtitle:      cleanText(item.Subtitle),
			Tag:           tagLabel,
			StartTime:     start,
			EndTime:       end,
			DateRange:     formatDateRange(start, end),
			RemainingText: formatRemaining(status, start, end, now),
			Progress:      computeProgress(start, end, now),
		}
		if kind == KindBanner {
			banners = append(banners, ev)
		} else {
			events = append(events, ev)
		}
	}

	sortCalendarEvents(banners)
	sortCalendarEvents(events)

	// Cap total items per game, always prioritizing banners first.
	limit := cfg.MaxItemsPerGame
	if limit <= 0 {
		limit = defaultMaxItemsPerGame
	}
	if len(banners) > limit {
		banners = banners[:limit]
		events = nil
	} else if remaining := limit - len(banners); len(events) > remaining {
		events = events[:remaining]
	}

	endingSoon := 0
	for _, b := range banners {
		if b.Status == StatusEndingSoon {
			endingSoon++
		}
	}
	for _, e := range events {
		if e.Status == StatusEndingSoon {
			endingSoon++
		}
	}

	return GameCalendar{
		Game:        game,
		Banners:     banners,
		Events:      events,
		BannerCount: len(banners),
		EventCount:  len(events),
		EndingSoon:  endingSoon,
	}
}

type annItemWithCategory struct {
	categoryLabel string
	item          annItem
	featured      bool
}

func flattenAnnouncements(resp annListResponse) []annItemWithCategory {
	out := make([]annItemWithCategory, 0, 32)
	for _, cat := range resp.Data.List {
		for _, item := range cat.List {
			out = append(out, annItemWithCategory{
				categoryLabel: cat.TypeLabel,
				item:          item,
			})
		}
	}
	for _, group := range resp.Data.PicList {
		for _, subgroup := range group.TypeList {
			for _, item := range subgroup.List {
				if strings.TrimSpace(item.Title) == "" {
					continue
				}
				out = append(out, annItemWithCategory{
					categoryLabel: group.TypeLabel,
					item:          item,
					featured:      subgroup.PicType == 2 || item.PicType == 2,
				})
			}
		}
	}
	return out
}
