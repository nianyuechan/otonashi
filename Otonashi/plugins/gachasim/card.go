package gachasim

import (
	"context"
	_ "embed"
	"fmt"
	"hash/fnv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// Geometry constants mirrored by assets/card.html. Every block uses a fixed
// height so the viewport handed to go-render equals the laid-out card.
const (
	cardWidth  = 760
	cardScale  = 2
	cardMargin = 24

	glassBorderTotal = 2
	glassPadTop      = 24
	glassPadBottom   = 20
	headHeight       = 98
	sectionGap       = 16
	progressGap      = 14
	progressHeight   = 140
	poolCardHeight   = 112
	poolGap          = 10
	poolCount        = 3
	summaryHeight    = 118
	footerGap        = 14
	footerHeight     = 16
	cardSafety       = 8

	resultRowHeight = 84
	resultRowGap    = 10
	resultColumns   = 2
	tenRows         = 5
	singleHeight    = 170
)

const (
	maxBarWidth     = 200
	cardFooterLeft  = "OTONASHI · 音无"
	cardFooterRight = "GACHA SIM · 模拟抽卡"
	cardKicker      = "GACHA SIM"
)

//go:embed assets/card.html
var cardHTML string

var cardTemplate, cardTemplateErr = sdk.ParseHTMLTemplate("gachasim.card", cardHTML)

type resultView struct {
	Name      string
	KindLabel string
	Rarity    int
	Stars     []int
	Accent    int
	Badge     string
	PityLabel string
}

type poolPanelView struct {
	Name       string
	Up         string
	Guarantee  string
	Pity5Label string
	Pity4Label string
	Bar5       int
	Bar4       int
}

type cardView struct {
	Mode        string // "ten", "single" or "status"
	Height      int
	ModeLabel   string
	Title       string
	Subtitle    string
	Results     []resultView
	PoolLabel   string
	Guarantee   string
	FateLabel   string
	Pity5Label  string
	Pity4Label  string
	Bar5        int
	Bar4        int
	Pools       []poolPanelView
	TodayLine   string
	WeekLine    string
	WalletLine  string
	FooterLeft  string
	FooterRight string
}

func tenGridHeight() int {
	return tenRows*resultRowHeight + (tenRows-1)*resultRowGap
}

func cardBaseHeight() int {
	return 2*cardMargin + glassBorderTotal + glassPadTop + glassPadBottom
}

func tenCardHeight() int {
	return cardBaseHeight() + headHeight + sectionGap + tenGridHeight() + progressGap + progressHeight +
		footerGap + footerHeight + cardSafety
}

func singleCardHeight() int {
	return cardBaseHeight() + headHeight + sectionGap + singleHeight + progressGap + progressHeight +
		footerGap + footerHeight + cardSafety
}

func poolListHeight() int {
	return poolCount*poolCardHeight + (poolCount-1)*poolGap
}

func statusCardHeight() int {
	return cardBaseHeight() + headHeight + sectionGap + poolListHeight() + progressGap + summaryHeight +
		footerGap + footerHeight + cardSafety
}

func accentFor(name string) int {
	hasher := fnv.New32a()
	_, _ = hasher.Write([]byte(name))
	return int(hasher.Sum32() % 7)
}

func barWidth(value, maxValue int) int {
	if value <= 0 || maxValue <= 0 {
		return 0
	}
	if value > maxValue {
		value = maxValue
	}
	width := value * maxBarWidth / maxValue
	if width < 0 {
		return 0
	}
	if width > maxBarWidth {
		return maxBarWidth
	}
	return width
}

func joinNames(names []string) string {
	if len(names) == 0 {
		return "未配置"
	}
	return strings.Join(names, "、")
}

func poolSubtitle(pool poolID, cfg Config) string {
	switch pool {
	case poolRole1:
		return fmt.Sprintf("UP 五星：%s ｜ UP 四星：%s", joinNames(cfg.Up5RoleBanner1), joinNames(cfg.Up4Role))
	case poolRole2:
		return fmt.Sprintf("UP 五星：%s ｜ UP 四星：%s", joinNames(cfg.Up5RoleBanner2), joinNames(cfg.Up4Role))
	case poolWeapon:
		return fmt.Sprintf("UP 五星：%s ｜ UP 四星：%s", joinNames(cfg.Up5Weapon), joinNames(cfg.Up4Weapon))
	case poolStandard:
		return "常驻五星角色与五星武器等概率获取"
	default:
		return ""
	}
}

func guaranteeLabel(ps poolState, pool poolID) string {
	if pool == poolStandard {
		return "常驻池无 UP 保底"
	}
	five := "五星小保底"
	if ps.Guarantee5 {
		five = "五星大保底"
	}
	four := "四星小保底"
	if ps.Guarantee4 {
		four = "四星大保底"
	}
	return five + " · " + four
}

func weaponTargetName(ps poolState, cfg Config) string {
	if ps.EpitomizedTarget >= 1 && ps.EpitomizedTarget <= len(cfg.Up5Weapon) {
		return cfg.Up5Weapon[ps.EpitomizedTarget-1]
	}
	return "未定轨"
}

func fateLabel(ps poolState, cfg Config) string {
	return fmt.Sprintf("定轨：%s · 命定值 %d/%d", weaponTargetName(ps, cfg), ps.FatePoints, maxFatePoints)
}

func formatFiveStars(records []fiveStarRecord) string {
	if len(records) == 0 {
		return "暂无五星"
	}
	parts := make([]string, 0, len(records))
	for _, record := range records {
		label := fmt.Sprintf("%s（%d抽", record.Name, record.Pity)
		if record.IsUp {
			label += "·UP"
		}
		if record.IsBigGuarantee {
			label += "·大保底"
		}
		if record.IsEpitomized {
			label += "·定轨"
		}
		label += "）"
		parts = append(parts, label)
	}
	return strings.Join(parts, "、")
}

func todayLine(state userState) string {
	return fmt.Sprintf("今日 %d 抽 · 五星 %d 个：%s", state.Today.Pulls, state.Today.FiveCount, formatFiveStars(state.Today.FiveStars))
}

func weekLine(state userState) string {
	return fmt.Sprintf("本周 %d 抽 · 五星 %d 个：%s", state.Week.Pulls, state.Week.FiveCount, formatFiveStars(state.Week.FiveStars))
}

func walletLine(state userState) string {
	return fmt.Sprintf("纠缠之缘（粉球）%d · 相遇之缘（蓝球）%d", state.Pink, state.Blue)
}

func buildResultView(record drawRecord) resultView {
	stars := make([]int, record.Rarity)
	for index := range stars {
		stars[index] = index + 1
	}
	kindLabel := "武器"
	if record.Kind == "character" {
		kindLabel = "角色"
	}
	badges := make([]string, 0, 3)
	if record.IsUp {
		badges = append(badges, "UP")
	}
	if record.IsBigGuarantee {
		badges = append(badges, "大保底")
	}
	if record.IsEpitomized {
		badges = append(badges, "定轨")
	}
	pityLabel := ""
	if record.Rarity == 5 || record.Rarity == 4 {
		pityLabel = fmt.Sprintf("第 %d 抽", record.Pity)
	}
	return resultView{
		Name: record.Name, KindLabel: kindLabel, Rarity: record.Rarity, Stars: stars,
		Accent: accentFor(record.Name), Badge: strings.Join(badges, " · "), PityLabel: pityLabel,
	}
}

func buildDrawView(pool poolID, cfg Config, records []drawRecord, state userState) cardView {
	ps := poolStateFor(&state, pool)
	mode, modeLabel, height := "single", "单抽", singleCardHeight()
	if len(records) > 1 {
		mode, modeLabel, height = "ten", "十连", tenCardHeight()
	}
	results := make([]resultView, 0, len(records))
	five, four := 0, 0
	for _, record := range records {
		results = append(results, buildResultView(record))
		switch record.Rarity {
		case 5:
			five++
		case 4:
			four++
		}
	}
	view := cardView{
		Mode: mode, Height: height, ModeLabel: modeLabel,
		Title: poolDisplayName(pool), Subtitle: poolSubtitle(pool, cfg),
		Results:    results,
		PoolLabel:  fmt.Sprintf("%s · 本次五星 %d / 四星 %d", poolShortName(pool), five, four),
		Guarantee:  guaranteeLabel(*ps, pool),
		Pity5Label: fmt.Sprintf("五星垫抽 %d / %d", ps.Pity5, poolFiveHardPity(pool)),
		Pity4Label: fmt.Sprintf("四星垫抽 %d / %d", ps.Pity4, fourStarHardPity),
		Bar5:       barWidth(ps.Pity5, poolFiveHardPity(pool)),
		Bar4:       barWidth(ps.Pity4, fourStarHardPity),
		TodayLine:  todayLine(state), WeekLine: weekLine(state), WalletLine: walletLine(state),
		FooterLeft: cardFooterLeft, FooterRight: cardFooterRight,
	}
	if pool == poolWeapon {
		view.FateLabel = fateLabel(*ps, cfg)
	}
	return view
}

func buildStatusView(cfg Config, state userState) cardView {
	pools := []poolPanelView{
		{
			Name:       "角色活动祈愿（1/2 期共享保底）",
			Up:         fmt.Sprintf("1 期 UP：%s ｜ 2 期 UP：%s", joinNames(cfg.Up5RoleBanner1), joinNames(cfg.Up5RoleBanner2)),
			Guarantee:  guaranteeLabel(state.Role, poolRole1),
			Pity5Label: fmt.Sprintf("五星 %d / %d", state.Role.Pity5, roleFiveHardPity),
			Pity4Label: fmt.Sprintf("四星 %d / %d", state.Role.Pity4, fourStarHardPity),
			Bar5:       barWidth(state.Role.Pity5, roleFiveHardPity),
			Bar4:       barWidth(state.Role.Pity4, fourStarHardPity),
		},
		{
			Name: "武器活动祈愿",
			Up: fmt.Sprintf("UP 五星：%s ｜ 定轨：%s ｜ 命定值 %d/%d",
				joinNames(cfg.Up5Weapon), weaponTargetName(state.Weapon, cfg), state.Weapon.FatePoints, maxFatePoints),
			Guarantee:  guaranteeLabel(state.Weapon, poolWeapon),
			Pity5Label: fmt.Sprintf("五星 %d / %d", state.Weapon.Pity5, weaponFiveHardPity),
			Pity4Label: fmt.Sprintf("四星 %d / %d", state.Weapon.Pity4, fourStarHardPity),
			Bar5:       barWidth(state.Weapon.Pity5, weaponFiveHardPity),
			Bar4:       barWidth(state.Weapon.Pity4, fourStarHardPity),
		},
		{
			Name:       "常驻祈愿",
			Up:         "常驻五星角色与五星武器等概率获取",
			Guarantee:  guaranteeLabel(state.Standard, poolStandard),
			Pity5Label: fmt.Sprintf("五星 %d / %d", state.Standard.Pity5, roleFiveHardPity),
			Pity4Label: fmt.Sprintf("四星 %d / %d", state.Standard.Pity4, fourStarHardPity),
			Bar5:       barWidth(state.Standard.Pity5, roleFiveHardPity),
			Bar4:       barWidth(state.Standard.Pity4, fourStarHardPity),
		},
	}
	return cardView{
		Mode: "status", Height: statusCardHeight(), ModeLabel: "保底",
		Title:     "抽卡保底一览",
		Subtitle:  "各池垫抽、大小保底状态、命定值与今日/本周统计（凌晨 4 点日切）",
		Pools:     pools,
		TodayLine: todayLine(state), WeekLine: weekLine(state), WalletLine: walletLine(state),
		FooterLeft: cardFooterLeft, FooterRight: cardFooterRight,
	}
}

func drawFallbackText(pool poolID, cfg Config, records []drawRecord, state userState) string {
	ps := poolStateFor(&state, pool)
	mode := "单抽"
	if len(records) > 1 {
		mode = "十连"
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "【%s · %s】\n", mode, poolDisplayName(pool))
	builder.WriteString(poolSubtitle(pool, cfg))
	builder.WriteByte('\n')
	five, four := 0, 0
	for index, record := range records {
		entry := buildResultView(record)
		fmt.Fprintf(&builder, "%d. %s %s（%s）", index+1, strings.Repeat("★", record.Rarity), record.Name, entry.KindLabel)
		if entry.Badge != "" {
			fmt.Fprintf(&builder, " [%s]", entry.Badge)
		}
		if entry.PityLabel != "" {
			fmt.Fprintf(&builder, " %s", entry.PityLabel)
		}
		builder.WriteByte('\n')
		switch record.Rarity {
		case 5:
			five++
		case 4:
			four++
		}
	}
	fmt.Fprintf(&builder, "本次结果：五星 %d · 四星 %d · 三星 %d\n", five, four, len(records)-five-four)
	builder.WriteString(guaranteeLabel(*ps, pool))
	if pool == poolWeapon {
		builder.WriteByte('\n')
		builder.WriteString(fateLabel(*ps, cfg))
	}
	fmt.Fprintf(&builder, "\n五星垫抽 %d / %d ｜ 四星垫抽 %d / %d\n",
		ps.Pity5, poolFiveHardPity(pool), ps.Pity4, fourStarHardPity)
	builder.WriteString(todayLine(state))
	builder.WriteByte('\n')
	builder.WriteString(weekLine(state))
	builder.WriteByte('\n')
	builder.WriteString(walletLine(state))
	return builder.String()
}

func statusFallbackText(cfg Config, state userState) string {
	view := buildStatusView(cfg, state)
	var builder strings.Builder
	builder.WriteString("【抽卡保底一览】\n")
	for _, panel := range view.Pools {
		fmt.Fprintf(&builder, "· %s：%s\n  %s\n", panel.Name, panel.Pity5Label, panel.Up)
		fmt.Fprintf(&builder, "  %s ｜ %s\n", panel.Guarantee, panel.Pity4Label)
	}
	builder.WriteString(view.TodayLine)
	builder.WriteByte('\n')
	builder.WriteString(view.WeekLine)
	builder.WriteByte('\n')
	builder.WriteString(view.WalletLine)
	return builder.String()
}

func (p plugin) sendCard(ctx context.Context, c *sdk.Context, view cardView, fallback string) (sdk.Result, error) {
	if cardTemplateErr != nil || cardTemplate == nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	page, err := cardTemplate.Render(view)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: page,
		Options: sdk.RenderOptions{
			Width:             cardWidth,
			Height:            view.Height,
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
	if _, err := c.Reply(ctx, segment); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}
