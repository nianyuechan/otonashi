package speech

// card_export_test.go is a development harness: it writes card pages to a
// directory so a human (or a script) can capture them with a real Chromium.
// It never runs in the normal suite; set SPEECH_CARD_EXPORT_DIR to enable it.
// SPEECH_CARD_EXPORT_SET=nohero additionally exports illustration-free cards.

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"html/template"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// exportHero paints a picture with a bright sky, a dark band and saturated
// blobs, so a real capture shows whether text stays readable over both a light
// and a dark region of the illustration.
func exportHero() string {
	const width, height = 760, 1100
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			ratio := float64(y) / height
			base := color.RGBA{
				R: uint8(96 + 150*ratio),
				G: uint8(168 + 60*(1-ratio)),
				B: uint8(232 - 40*ratio),
				A: 255,
			}
			// A dark diagonal band across the middle: the hardest case for text.
			if band := float64(x)/width + float64(y)/height; band > 1.05 && band < 1.35 {
				base = color.RGBA{R: 26, G: 34, B: 62, A: 255}
			}
			// Two saturated blobs to test colour bleed behind the glass.
			dx, dy := float64(x-180), float64(y-320)
			if dx*dx+dy*dy < 120*120 {
				base = color.RGBA{R: 236, G: 92, B: 148, A: 255}
			}
			dx, dy = float64(x-590), float64(y-820)
			if dx*dx+dy*dy < 150*150 {
				base = color.RGBA{R: 58, G: 200, B: 176, A: 255}
			}
			canvas.SetRGBA(x, y, base)
		}
	}
	var buffer bytes.Buffer
	_ = png.Encode(&buffer, canvas)
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buffer.Bytes())
}

func exportAvatarURI(index int) template.URL {
	const size = 72
	canvas := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			ratio := float64(x+y) / (2 * size)
			canvas.SetRGBA(x, y, color.RGBA{
				R: uint8(90 + (index*37)%120 + int(50*ratio)),
				G: uint8(120 + (index*23)%100),
				B: uint8(200 - int(45*ratio)),
				A: 255,
			})
		}
	}
	var buffer bytes.Buffer
	_ = png.Encode(&buffer, canvas)
	return template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(buffer.Bytes()))
}

// exportBrightHero paints a bright anime-like sample: a pale blue sky gradient,
// a soft pink-white face, a light blue dress transition, a few white highlights
// and fine dark hair lines. It is the "bright pastel artwork" comparison case
// for the crystal-glass tuning.
func exportBrightHero() string {
	const width, height = 760, 1100
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			ratio := float64(y) / height
			base := color.RGBA{
				R: uint8(214 - 34*ratio),
				G: uint8(232 - 18*ratio),
				B: uint8(252 - 14*ratio),
				A: 255,
			}
			// Pale blue dress sweeping through the lower half.
			if ratio > 0.52 {
				dress := (ratio - 0.52) / 0.48
				base = color.RGBA{
					R: uint8(198 - 46*dress),
					G: uint8(216 - 34*dress),
					B: uint8(248 - 18*dress),
					A: 255,
				}
			}
			// Soft pink-white face around the upper-centre, gently shaded.
			if dx, dy := (float64(x)-300)/172, (float64(y)-420)/206; dx*dx+dy*dy < 1 {
				shade := 1 - (dx*dx + dy*dy)
				base = color.RGBA{
					R: uint8(247 + 8*shade),
					G: uint8(228 + 10*shade),
					B: uint8(224 + 8*shade),
					A: 255,
				}
			}
			// Pale blue eyes with a bright catchlight.
			if dx, dy := (float64(x)-248)/16, (float64(y)-408)/22; dx*dx+dy*dy < 1 {
				base = color.RGBA{R: 96, G: 140, B: 226, A: 255}
			}
			if dx, dy := (float64(x)-352)/16, (float64(y)-408)/22; dx*dx+dy*dy < 1 {
				base = color.RGBA{R: 96, G: 140, B: 226, A: 255}
			}
			if dx, dy := float64(x-244), float64(y-402); dx*dx+dy*dy < 20 {
				base = color.RGBA{R: 255, G: 255, B: 255, A: 255}
			}
			if dx, dy := float64(x-348), float64(y-402); dx*dx+dy*dy < 20 {
				base = color.RGBA{R: 255, G: 255, B: 255, A: 255}
			}
			// Fine dark hair lines framing the face.
			if stroke := math.Abs((float64(x)-130)/1.0 - (float64(y) - 150)); stroke < 2.4 && y > 200 && y < 700 {
				base = color.RGBA{R: 74, G: 86, B: 116, A: 255}
			}
			if stroke := math.Abs((float64(x)-480)/1.0 + (float64(y) - 150)); stroke < 2.4 && y > 200 && y < 700 {
				base = color.RGBA{R: 74, G: 86, B: 116, A: 255}
			}
			// Two near-white sky highlights: the punch of a bright illustration.
			if dx, dy := float64(x-610), float64(y-190); dx*dx+dy*dy < 90*90 {
				base = color.RGBA{R: 255, G: 253, B: 250, A: 255}
			}
			if dx, dy := float64(x-90), float64(y-820); dx*dx+dy*dy < 110*110 {
				base = color.RGBA{R: 246, G: 250, B: 255, A: 255}
			}
			canvas.SetRGBA(x, y, base)
		}
	}
	var buffer bytes.Buffer
	_ = png.Encode(&buffer, canvas)
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buffer.Bytes())
}

// exportPaleHero paints the hardest case for light text: a cream and pale sky
// scene whose every channel sits in 225..255, with a few near-white highlights.
func exportPaleHero() string {
	const width, height = 760, 1100
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			ratio := float64(y) / height
			value := color.RGBA{
				R: uint8(238 + 14*(1-ratio)),
				G: uint8(232 + 18*ratio),
				B: uint8(228 + 22*(1-ratio)),
				A: 255,
			}
			// Near-white highlights: the worst possible backdrop for white text.
			if dx, dy := float64(x-220), float64(y-260); dx*dx+dy*dy < 130*130 {
				value = color.RGBA{R: 255, G: 253, B: 248, A: 255}
			}
			if dx, dy := float64(x-560), float64(y-760); dx*dx+dy*dy < 150*150 {
				value = color.RGBA{R: 250, G: 250, B: 255, A: 255}
			}
			canvas.SetRGBA(x, y, value)
		}
	}
	var buffer bytes.Buffer
	_ = png.Encode(&buffer, canvas)
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buffer.Bytes())
}

// exportGroupSample is one synthetic group row for the export set.
type exportGroupSample struct {
	Name    string
	Mask    string
	Value   string
	Members int
	Avatar  int
}

// exportGroupLines turns samples into rows: every third sample keeps the initial
// placeholder so both avatar paths render.
func exportGroupLines(samples []exportGroupSample) []cardGroupLine {
	lines := make([]cardGroupLine, 0, len(samples))
	for index, sample := range samples {
		value := sample.Value
		if value == "" {
			value = fmt.Sprintf("%d 位成员", sample.Members)
		}
		line := cardGroupLine{Value: value}
		if sample.Name != "" {
			line.Meta = sample.Mask
		}
		if sample.Name != "" {
			line.Name = sample.Name
			line.Initial = initialOf(sample.Name)
		} else {
			line.Name = "群 " + sample.Mask
		}
		if sample.Avatar > 0 || (sample.Name != "" && index%3 == 1) {
			line.Avatar = exportAvatarURI(index + 3)
		}
		lines = append(lines, line)
	}
	return lines
}

func TestExportCardPages(t *testing.T) {
	dir := strings.TrimSpace(os.Getenv("SPEECH_CARD_EXPORT_DIR"))
	if dir == "" {
		t.Skip("set SPEECH_CARD_EXPORT_DIR to export the card pages")
	}
	plugin := newTestPlugin(t, Options{})
	hero := exportHero()
	switch strings.ToLower(strings.TrimSpace(os.Getenv("SPEECH_CARD_EXPORT_SET"))) {
	case "nohero":
		hero = ""
	case "pale":
		// The cream/sky stress case for white text over a bright illustration.
		hero = exportPaleHero()
	case "bright":
		// A bright pastel artwork: the case the crystal-glass tuning targets.
		hero = exportBrightHero()
	}
	style := plugin.cardStyle()

	writeRaw := func(name string, tmpl *sdk.HTMLTemplate, data any) {
		t.Helper()
		if tmpl == nil {
			t.Fatalf("%s: template missing", name)
		}
		html, err := tmpl.Render(data)
		if err != nil {
			t.Fatalf("%s render: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".html"), []byte(html), 0o644); err != nil {
			t.Fatalf("%s write: %v", name, err)
		}
	}

	write := func(name string, tmpl *sdk.HTMLTemplate, model cardModel) {
		t.Helper()
		html, err := tmpl.Render(model)
		if err != nil {
			t.Fatalf("%s render: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".html"), []byte(html), 0o644); err != nil {
			t.Fatalf("%s write: %v", name, err)
		}
	}

	metas := []string{
		"累计 6,204 条 · 活跃 312 天",
		"累计 3,180 条 · 活跃 208 天",
		"累计 1,760 条 · 活跃 164 天",
		"累计 1,204 条 · 活跃 68 天",
		"累计 980 条 · 活跃 121 天",
		"累计 760 条 · 活跃 54 天",
		"累计 612 条 · 活跃 39 天",
		"累计 508 条 · 活跃 88 天",
		"累计 402 条 · 活跃 27 天",
		"累计 318 条 · 活跃 19 天",
		"累计 244 条 · 活跃 12 天",
		"累计 156 条 · 活跃 8 天",
	}
	names := []string{"青岚", "白鹭", "夜见", "言叶", "小满", "秋刀", "空木", "水月", "南风", "远山", "子规", "铃"}
	rows := make([]boardRow, 0, len(names))
	for index, name := range names {
		count := uint64(920 - index*61)
		row := boardRow{
			Rank:    index + 1,
			Name:    name,
			Initial: initialOf(name),
			Meta:    metas[index],
			Count:   formatCount(count) + " 条",
			Words:   formatCount(count*17) + " 字",
			Level:   levelOf(count, 920),
			Top:     index < 3,
			Self:    index == 3,
		}
		// Every third row keeps the initial placeholder so both paths render.
		if index%3 != 2 {
			row.Avatar = exportAvatarURI(index)
		}
		rows = append(rows, row)
	}
	boardBase := newCardBase(style, "Speech Ranking", "群发言排行 · 本周", "本周",
		"共 27 位成员上榜 · 数据截至 21:40", "群 12*****89", boardCardHeight(len(rows)))
	boardBase.BackgroundURI = hero
	boardBase.GroupAvatar = exportAvatarURI(11)
	boardBase.GroupInitial = "音"
	write("board", plugin.cards.board, &boardCardData{cardBase: boardBase, Rows: rows})

	reportBase := newCardBase(style, "Speech Report", "个人统计 · 青岚", "6 个群",
		"最近统计 2026-12-14 · 仅统计本账号已覆盖的群聊", "数据来自水群统计", reportCardHeight(6))
	reportBase.BackgroundURI = hero
	write("report", plugin.cards.report, &reportCardData{
		cardBase: reportBase,
		Cells: []cardCell{
			{Label: "总发言", Value: "12,480", Unit: "条"},
			{Label: "总字数", Value: "268,913", Unit: "字"},
			{Label: "活跃天数", Value: "184", Unit: "天"},
			{Label: "覆盖群聊", Value: "6", Unit: "个"},
		},
		Groups: exportGroupLines([]exportGroupSample{
			{Name: "音无观测站", Mask: "12*****89", Value: "6,204 条 · 128,400 字", Avatar: 0},
			{Name: "夜航船与旧灯塔", Mask: "34*****21", Value: "3,180 条 · 70,220 字", Avatar: 1},
			{Name: "水群归档处", Mask: "56*****43", Value: "1,760 条 · 41,315 字"},
			{Name: "一个相当长相当长的群名用于截断验证", Mask: "78*****65", Value: "860 条 · 18,220 字", Avatar: 2},
			{Name: "", Mask: "90*****87", Value: "320 条 · 7,010 字"},
			{Name: "子规的角落", Mask: "11*****33", Value: "156 条 · 3,748 字"},
		}),
	})

	wallBase := newCardBase(style, "Speech Achievement", "水群成就 · 青岚", "7 / 19",
		"已解锁 7 项，共 19 项 · 群 12*****89", "发送 #水群成就详情 <名称> 查看条件", achievementCardHeight(19))
	wallBase.BackgroundURI = hero
	items := make([]achievementItem, 0, 19)
	for index, def := range plugin.achievements {
		items = append(items, achievementItem{
			Name:     def.Name,
			Desc:     def.Desc,
			Tier:     string(def.Tier),
			TierText: tierLabel(def.Tier),
			Locked:   index >= 7,
		})
	}
	write("achievements", plugin.cards.achievements, &achievementCardData{cardBase: wallBase, Items: items})

	globalBase := newCardBase(style, "Speech Global", "全局水群统计", "全局",
		"自 2026-03-08 起累计 · 跨群全量聚合", "账号 10***01", globalCardHeight(5))
	globalBase.BackgroundURI = hero
	write("global", plugin.cards.global, &globalCardData{
		cardBase: globalBase,
		Cells: []cardCell{
			{Label: "统计群聊", Value: "9", Unit: "个"},
			{Label: "覆盖成员", Value: "1,284", Unit: "人"},
			{Label: "累计发言", Value: "12,345,678", Unit: "条"},
			{Label: "累计字数", Value: "99,999,999", Unit: "字"},
		},
		Groups: exportGroupLines([]exportGroupSample{
			{Name: "音无观测站", Mask: "12*****89", Value: "8,432,150 条 · 312 人", Avatar: 0},
			{Name: "夜航船与旧灯塔", Mask: "34*****21", Value: "2,104,320 条 · 248 人", Avatar: 1},
			{Name: "水群归档处", Mask: "56*****43", Value: "1,204,560 条 · 196 人"},
			{Name: "这是一个非常非常长的群名称用于验证单行截断效果", Mask: "78*****65", Value: "480,712 条 · 154 人", Avatar: 2},
			{Name: "", Mask: "90*****87", Value: "123,456 条 · 88 人"},
		}),
	})

	// A degraded summary: the subtitle says the scan was truncated and the
	// partially scanned group falls back to its exact index member count.
	partialBase := newCardBase(style, "Speech Global", "全局水群统计", "全局",
		"自 2026-03-08 起累计 · 成员超限，部分群仅按索引计数", "账号 10***01", globalCardHeight(3))
	partialBase.BackgroundURI = hero
	write("global-partial", plugin.cards.global, &globalCardData{
		cardBase: partialBase,
		Cells: []cardCell{
			{Label: "统计群聊", Value: "42", Unit: "个"},
			{Label: "覆盖成员", Value: "20,000", Unit: "人"},
			{Label: "累计发言", Value: "3,456,789", Unit: "条"},
			{Label: "累计字数", Value: "56,789,012", Unit: "字"},
		},
		Groups: exportGroupLines([]exportGroupSample{
			{Name: "音无观测站", Mask: "12*****89", Value: "1,204,560 条 · 312 人", Avatar: 0},
			{Name: "夜航船与旧灯塔", Mask: "34*****21", Value: "860,200 条 · 248 人"},
			{Name: "超限的大群示例", Mask: "56*****43", Value: "3,072 位成员（未扫全）", Avatar: 1},
		}),
	})

	// The group-stats card shares the global template but carries a head avatar,
	// four overview cells over the illustration's upper body and three metric
	// rows: the case the crystal-glass tuning is judged on.
	groupBase := newCardBase(style, "Speech Overview", "本群水群统计", "本群",
		"数据截至 2026-12-14 21:40 · 群 12*****89", "群 12*****89", reportCardHeight(3))
	groupBase.BackgroundURI = hero
	groupBase.GroupAvatar = exportAvatarURI(12)
	groupBase.GroupInitial = "音"
	write("group", plugin.cards.global, &globalCardData{
		cardBase: groupBase,
		Cells: []cardCell{
			{Label: "成员数", Value: "57", Unit: "人"},
			{Label: "今日发言", Value: "1,208", Unit: "条"},
			{Label: "累计发言", Value: "96,420", Unit: "条"},
			{Label: "累计字数", Value: "2,184,600", Unit: "字"},
		},
		Groups: []cardGroupLine{
			{Name: "今日活跃成员", Value: "31 人"},
			{Name: "今日字数", Value: "24,680 字"},
			{Name: "人均发言", Value: "1,691 条"},
		},
	})

	// A single-row board and a 20-row achievement wall check the extremes of the
	// height model without needing a second export directory.
	singleBase := newCardBase(style, "Speech Ranking", "群发言排行 · 今日", "今日",
		"共 1 位成员上榜 · 数据截至 09:12", "群 12*****89", boardCardHeight(1))
	singleBase.BackgroundURI = hero
	write("board-single", plugin.cards.board, &boardCardData{cardBase: singleBase, Rows: rows[:1]})

	wide := make([]achievementItem, 0, 20)
	for index := 0; index < 20; index++ {
		wide = append(wide, achievementItem{
			Name: "成就 " + formatCount(uint64(index+1)), Desc: "第二十项用于验证 5 行栅格",
			Tier: "common", TierText: "普通", Locked: index >= 19,
		})
	}
	wideBase := newCardBase(style, "Speech Achievement", "水群成就 · 二十项", "0 / 20",
		"已解锁 0 项，共 20 项 · 群 12*****89", "发送 #水群成就详情 <名称> 查看条件", achievementCardHeight(20))
	wideBase.BackgroundURI = hero
	write("achievements-20", plugin.cards.achievements, &achievementCardData{cardBase: wideBase, Items: wide})

	// The help poster shares the 700 px glass chrome; it has no .card root, so
	// its own node tree is what a capture sees.
	help := newHelpCardData(nil)
	help.HeroURI = hero
	writeRaw("help", plugin.cards.help, help)
}
