package logier

import (
	"fmt"
	"html/template"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type helpCardData struct {
	Title       string
	Subtitle    string
	Notice      string
	Footer      string
	Version     string
	PageLabel   string
	EmptyText   string
	BackHint    string
	HeroURI     string
	FooterIndex string
	Main        bool
	Entries     []helpMainEntry
	Groups      []helpCardGroup
	Stats       []helpCardStat
	Usage       []string
	Empty       bool
	Height      int
}

// helpCardStat is one pink glass tile under the header.
type helpCardStat struct {
	Value string
	Label string
}

type helpCardGroup struct {
	Name  string
	Items []helpCardItem
}

type helpCardItem struct {
	Title    string
	Desc     string
	Icon     int
	IconURI  template.URL
	PluginID string
}

// BackgroundCSS and IconSpriteCSS expose local bytes as complete CSS url(...)
// values without allowing a public network subresource.
func (data helpCardData) BackgroundCSS() template.CSS {
	uri := data.HeroURI
	if uri == "" {
		uri = helpMainDataURI
	}
	return template.CSS(`url("` + uri + `")`)
}
func (helpCardData) IconSpriteCSS() template.CSS {
	return template.CSS(`url("` + helpIconSpriteDataURI + `")`)
}

// PosterCSS is the shared glass-poster stylesheet; the help card only adds its
// backdrop picture layer, usage paragraphs and empty state.
func (helpCardData) PosterCSS() template.CSS { return template.CSS(pluginkit.PosterGlassCSS) }

func (item helpCardItem) HasIcon() bool { return item.Icon > 0 }

// IconX/IconY reproduce the original ten-column sprite with each cell scaled
// to 32 CSS px and the sheet background scaled to 320 px.
func (item helpCardItem) IconX() int { return helpIconX(item.Icon) }

func (item helpCardItem) IconY() int { return helpIconY(item.Icon) }

func helpIconX(icon int) int {
	if icon <= 0 {
		return 0
	}
	return ((icon - 1) % 10) * 32
}

func helpIconY(icon int) int {
	if icon <= 0 {
		return 0
	}
	x := (icon - 1) % 10
	return ((icon - x - 1) / 10) * 32
}

// helpCardPages builds the visible catalog and splits it into bounded card
// pages. A page holds at most six groups, seventeen single-column command rows
// and a card no taller than 1500 CSS px, so every listed item stays inside the
// screenshot instead of overlapping the notice or being clipped. Groups are
// never split.
func helpCardPages(c *sdk.Context, catalog []HelpGroup, active HelpAvailability) []helpCardData {
	groups := filterHelpGroups(catalog, c, active)
	if len(groups) == 0 {
		return []helpCardData{{
			Title: helpTitle, Subtitle: helpSubtitle, Notice: helpNoticeText,
			Footer: helpFooter, Version: HelpVersion, PageLabel: helpVersionLabel(1, 1),
			EmptyText: helpEmptyText, Empty: true, Height: helpEmptyCardHeight,
			FooterIndex: "LOGIER DIRECTORY · 鸢尾花索引",
			Stats: []helpCardStat{
				{Value: "0", Label: "当前分组"},
				{Value: "0", Label: "可用指令"},
				{Value: helpVersionLabel(1, 1), Label: "页码"},
			},
		}}
	}
	split := paginateHelpGroups(groups)
	pages := make([]helpCardData, 0, len(split))
	for index, groupPage := range split {
		cardGroups := make([]helpCardGroup, 0, len(groupPage))
		items := 0
		for _, group := range groupPage {
			cardItems := make([]helpCardItem, 0, len(group.Items))
			for _, item := range group.Items {
				cardItems = append(cardItems, helpCardItem{
					Title:    truncateHelpRunes(item.Title, maxHelpTitleRunes),
					Desc:     truncateHelpRunes(item.Desc, maxHelpDescRunes),
					Icon:     item.Icon,
					PluginID: item.PluginID,
				})
			}
			items += len(cardItems)
			cardGroups = append(cardGroups, helpCardGroup{
				Name:  truncateHelpRunes(group.Name, maxHelpGroupRunes),
				Items: cardItems,
			})
		}
		pageLabel := helpVersionLabel(index+1, len(split))
		pages = append(pages, helpCardData{
			Title: helpTitle, Subtitle: helpSubtitle, Notice: helpNoticeText,
			Footer: helpFooter, Version: HelpVersion,
			PageLabel: pageLabel, FooterIndex: "LOGIER DIRECTORY · 鸢尾花索引",
			EmptyText: helpEmptyText,
			Groups:    cardGroups, Height: helpCardHeight(cardGroups),
			Stats: []helpCardStat{
				{Value: strconv.Itoa(len(cardGroups)), Label: "当前分组"},
				{Value: strconv.Itoa(items), Label: "可用指令"},
				{Value: pageLabel, Label: "页码"},
			},
		})
	}
	return pages
}

// paginateHelpGroups splits groups greedily under the page limits. The
// incremental height estimate is the same function used for the actual card, so
// the bound is enforced rather than guessed after rendering. A single group is
// always smaller than the page limits (ten items occupy ten fixed-height rows).
func paginateHelpGroups(groups []helpGroup) [][]helpGroup {
	pages := make([][]helpGroup, 0, len(groups))
	current := make([]helpGroup, 0, maxHelpPageGroups)
	rows := 0
	pageHeight := 0
	flush := func() {
		if len(current) == 0 {
			return
		}
		pages = append(pages, current)
		current = make([]helpGroup, 0, maxHelpPageGroups)
		rows = 0
		pageHeight = 0
	}
	for _, group := range groups {
		groupRows := len(group.Items)
		groupHeight := helpGroupCardHeight(group)
		added := groupHeight
		if len(current) > 0 {
			added += helpPanelMargin
			if len(current)+1 > maxHelpPageGroups ||
				rows+groupRows > maxHelpPageRows ||
				helpCardRenderFixedHeight+pageHeight+added > maxHelpCardHeight {
				flush()
				added = groupHeight
			}
		}
		pageHeight += added
		current = append(current, group)
		rows += groupRows
	}
	flush()
	return pages
}

// helpCardHeight mirrors the CSS structure: poster chrome, one chapter heading
// and one 52 px row per item, plus gaps only between groups. The footer uses any
// remaining flex space, and small menus shrink to the 375 px content floor.
func helpCardHeight(groups []helpCardGroup) int {
	height := helpCardRenderFixedHeight
	for index, group := range groups {
		if index > 0 {
			height += helpPanelMargin
		}
		height += helpGroupHeight(group)
	}
	if height < minHelpCardHeight {
		height = minHelpCardHeight
	}
	return height
}

// helpGroupCardHeight estimates a raw catalogue group after the same rune
// truncation the card will apply. Pagination therefore uses the rendered copy.
func helpGroupCardHeight(group helpGroup) int {
	items := make([]helpCardItem, 0, len(group.Items))
	for _, item := range group.Items {
		items = append(items, helpCardItem{
			Title: truncateHelpRunes(item.Title, maxHelpTitleRunes),
			Desc:  truncateHelpRunes(item.Desc, maxHelpDescRunes),
			Icon:  item.Icon,
		})
	}
	return helpGroupHeight(helpCardGroup{Items: items})
}

func helpGroupHeight(group helpCardGroup) int {
	return helpGroupHeaderHeight + len(group.Items)*helpCommandRowHeight
}

func helpVersionLabel(page, pages int) string {
	return fmt.Sprintf("%d/%d", page, pages)
}

// helpFullCardData merges every page back into one catalogue for the text
// fallback, which has no layout bounds and must list every visible entry.
func helpFullCardData(pages []helpCardData) helpCardData {
	if len(pages) == 0 {
		return helpCardData{
			Title: helpTitle, Subtitle: helpSubtitle, Notice: helpNoticeText,
			Footer: helpFooter, Version: HelpVersion, PageLabel: helpVersionLabel(1, 1),
			EmptyText: helpEmptyText, Empty: true,
		}
	}
	all := pages[0]
	all.Groups = nil
	for _, page := range pages {
		all.Groups = append(all.Groups, page.Groups...)
	}
	all.Empty = len(all.Groups) == 0
	all.Height = 0
	all.PageLabel = helpVersionLabel(1, 1)
	return all
}

func helpText(data helpCardData, reason string) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "【%s】\n%s\n", data.Title, data.Subtitle)
	if data.Main {
		for _, entry := range data.Entries {
			fmt.Fprintf(&builder, "· %s %s —— %s（%s）\n", entry.Name, entry.Command, entry.Desc, entry.CountLabel)
		}
	} else if data.Empty {
		builder.WriteString(helpEmptyText)
		builder.WriteString("\n")
	} else {
		for _, group := range data.Groups {
			fmt.Fprintf(&builder, "\n%s\n", group.Name)
			for _, item := range group.Items {
				fmt.Fprintf(&builder, "· %s —— %s\n", item.Title, item.Desc)
			}
		}
	}
	builder.WriteString("\n")
	if data.BackHint != "" {
		builder.WriteString(data.BackHint)
		builder.WriteString("\n\n")
	}
	notice := data.Notice
	if notice == "" && !data.Main {
		notice = helpNoticeText
	}
	if notice != "" {
		builder.WriteString(notice)
	}
	if strings.TrimSpace(reason) != "" {
		fmt.Fprintf(&builder, "\n渲染提示：%s", truncateHelpRunes(reason, maxHelpDescRunes))
	}
	return builder.String()
}

// helpTemplate is the shared glass-poster menu: a full-bleed illustration under
// a 22 px rounded backdrop, a barely tinted container, a milkier header and stat
// strip, one glass row per entry, a frosted usage strip and a footer that hosts
// the #ready anchor. Command icons stay embedded; filtering and pagination
// budgets are unchanged.
const helpTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<style>
{{.PosterCSS}}
.backdrop{background-image:linear-gradient(160deg,rgba(22,28,64,.14) 0%,rgba(255,255,255,.04) 55%,rgba(22,28,64,.10) 100%),{{.BackgroundCSS}},linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%)}
.usage{margin-top:14px}
.usage p{font-size:12px;line-height:22px;color:#DBE1F5;word-break:break-all}
.usage p.back{color:#C9D0EC}
.usage p.notice{color:#C3CBE6}
.empty{margin-top:14px;padding:34px calc(var(--grid-pad) - 1px);border:1px solid var(--glass-edge);border-radius:12px;background:rgba(15,19,40,.15);backdrop-filter:blur(9px);-webkit-backdrop-filter:blur(9px);text-align:center;font-size:15px;line-height:24px;color:#DBE1F5}
.footer .index{display:inline-flex;align-items:center;gap:8px}
.footer .index b{color:#E6EAFB;font-weight:700;font-variant-numeric:tabular-nums}
</style>
</head>
<body>
<div class="backdrop" aria-hidden="true"></div>
<div class="container">
<div class="header">
<div class="title">{{.Title}}</div>
<div class="subtitle">{{.Subtitle}} · v{{.Version}}</div>
</div>
{{if .Stats}}<div class="stats">{{range .Stats}}<div class="stat"><b>{{.Value}}</b><span>{{.Label}}</span></div>{{end}}</div>{{end}}
{{if .Main}}<div class="section-title">插件入口 · 发送命令查看明细</div><div class="rows">{{range .Entries}}<div class="row main-row">{{if .IconURI}}<img class="icon-img" src="{{.IconURI}}" alt="">{{else}}<span class="icon" style="background-image:{{$.IconSpriteCSS}};background-position:-{{.IconX}}px -{{.IconY}}px"></span>{{end}}<span class="copy"><span class="head"><strong class="name">{{.Name}}</strong><span class="pill">{{.Command}}</span><span class="meta">{{.CountLabel}}</span></span><span class="desc">{{.Desc}}</span></span></div>{{end}}</div>{{else}}{{if .Empty}}<div class="empty">{{.EmptyText}}</div>{{else}}{{range .Groups}}<div class="section-title">{{.Name}}</div><div class="rows">{{range .Items}}<div class="row command-row">{{if .IconURI}}<img class="icon-img" src="{{.IconURI}}" alt="">{{else}}<span class="icon" style="background-image:{{$.IconSpriteCSS}};background-position:-{{.IconX}}px -{{.IconY}}px"></span>{{end}}<span class="copy"><span class="name">{{.Title}}</span><span class="desc">{{.Desc}}</span></span></div>{{end}}</div>{{end}}{{end}}{{end}}
<div class="usage">{{range .Usage}}<p>{{.}}</p>{{end}}{{if .BackHint}}<p class="back">{{.BackHint}}</p>{{end}}{{if .Notice}}<p class="notice">{{.Notice}}</p>{{end}}</div>
<div class="footer" id="ready"><span>{{.Footer}}</span><span class="index">{{.FooterIndex}}<b>{{.PageLabel}}</b></span></div>
</div>
</body>
</html>`
