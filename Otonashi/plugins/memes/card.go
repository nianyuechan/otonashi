package memes

// card.go turns the local meme index into a self-contained HTML card rendered
// by go-render. The template uses only inline CSS and text: no external fonts,
// images or URLs, so the offline render contract (document_stable + #ready)
// holds and the complete text index remains available as the fallback.

import (
	"bytes"
	"fmt"
	"html/template"
	"sort"
	"strings"
)

const (
	memeCardWidth = 700

	// Height model calibrated against the real Edge geometry harness
	// (browser_memes_geometry_test.go): a .entry row measures 53.5 px and the
	// document needs 24 px of body padding below the container. The model stays
	// slightly generous so the footer never gets clipped out of the viewport.
	memeCardBaseHeight      = 280
	memeCardStatsHeight     = 52
	memeCardGroupRowHeight  = 40
	memeCardEntryRowHeight  = 54
	memeCardUsageRowHeight  = 30
	memeCardSectionGap      = 20
	memeCardMaxExampleRunes = 40
	memeCardMaxKeywordRunes = 80
)

// memeListCardGroup is one tag row on the summary card.
type memeListCardGroup struct {
	Name     string
	Count    int
	Examples string
}

// memeListCardEntry is one template row on the filtered card.
type memeListCardEntry struct {
	Key      string
	Keywords string
}

// memeListCard carries both the render model and the plain-text fallback.
type memeListCard struct {
	Title         string
	Subtitle      string
	Footer        string
	Stats         bool
	TotalEntries  int
	TotalKeywords int
	GroupCount    int
	Groups        []memeListCardGroup
	Entries       []memeListCardEntry
	More          int
	Usage         []string

	fallback string
	height   int
}

// listCard builds the summary card for an empty argument and the filtered card
// otherwise. The fallback text is always the complete index answer.
func (p *plugin) listCard(argument string) memeListCard {
	if argument == "" {
		return p.summaryCard()
	}
	return p.filterCard(argument)
}

func (p *plugin) summaryCard() memeListCard {
	tags := p.index.TagSummary()
	card := memeListCard{
		Title:         "土块表情",
		Subtitle:      "MEME INDEX · 表情合成索引",
		Footer:        "OTONASHI · 音无",
		Stats:         true,
		TotalEntries:  len(p.index.entries),
		TotalKeywords: p.index.keywordCount,
		GroupCount:    len(tags),
		Usage: []string{
			"消息以触发词开头即可生成对应表情",
			"@人 使用对方头像与昵称；回复图片可用作素材",
			"触发词后追加文字参数，如「5000兆 我去 洛天依」",
			"#土块表情列表 标签或关键词 —— 查看明细",
			"#土块表情开启 / #土块表情关闭 —— 按群开关",
		},
	}

	byTag := p.entriesByTag()
	limit := len(tags)
	if limit > memeListTagLimit {
		limit = memeListTagLimit
	}
	var fallbackTags strings.Builder
	for i := 0; i < limit; i++ {
		tag := tags[i]
		card.Groups = append(card.Groups, memeListCardGroup{
			Name:     tag.Name,
			Count:    tag.Count,
			Examples: memeTagExamples(byTag[tag.Name], 2),
		})
		if i > 0 {
			fallbackTags.WriteString("、")
		}
		fmt.Fprintf(&fallbackTags, "%s×%d", tag.Name, tag.Count)
	}
	card.fallback = fmt.Sprintf(
		"土块表情索引：%d 个模板 / %d 个触发词\n用法：消息以触发词开头即可生成，可 @人、回复图片或追加文字参数。\n主要分组（模板数）：%s\n输入「#土块表情列表 标签或关键词」查看明细。",
		card.TotalEntries, card.TotalKeywords, fallbackTags.String())
	card.height = memeCardBaseHeight + memeCardStatsHeight + memeCardSectionGap +
		len(card.Groups)*memeCardGroupRowHeight + memeCardSectionGap + len(card.Usage)*memeCardUsageRowHeight
	return card
}

func (p *plugin) filterCard(argument string) memeListCard {
	matches := p.filterEntries(argument)
	card := memeListCard{
		Title:    "土块表情",
		Subtitle: fmt.Sprintf("与「%s」相关的模板", argument),
		Footer:   "OTONASHI · 音无",
		Usage:    []string{"返回 #土块表情列表 查看完整索引"},
	}
	var fallback strings.Builder
	if len(matches) == 0 {
		card.Usage = []string{"换个标签或关键词试试，或返回 #土块表情列表 查看完整索引"}
		fmt.Fprintf(&fallback, "没有找到与「%s」相关的土块表情模板。", argument)
	} else {
		fmt.Fprintf(&fallback, "与「%s」相关的土块表情模板（前 %d 条）：", argument, memeListFilterLimit)
		for i, entry := range matches {
			if i >= memeListFilterLimit {
				card.More = len(matches) - memeListFilterLimit
				fmt.Fprintf(&fallback, "\n……另有 %d 个模板未列出", card.More)
				break
			}
			keywords := strings.Join(entry.Keywords, " / ")
			card.Entries = append(card.Entries, memeListCardEntry{
				Key:      entry.Key,
				Keywords: memeTruncateRunes(keywords, memeCardMaxKeywordRunes),
			})
			fmt.Fprintf(&fallback, "\n%s：%s", entry.Key, keywords)
		}
	}
	card.fallback = fallback.String()
	card.height = memeCardBaseHeight + len(card.Entries)*memeCardEntryRowHeight + memeCardSectionGap + len(card.Usage)*memeCardUsageRowHeight
	if card.More > 0 {
		card.height += memeCardUsageRowHeight
	}
	return card
}

// entriesByTag groups templates by tag with deterministic key order, so the
// example keywords on the summary card never shuffle between calls.
func (p *plugin) entriesByTag() map[string][]*memeEntry {
	byTag := make(map[string][]*memeEntry)
	for _, entry := range p.index.entries {
		for _, tag := range entry.Tags {
			byTag[tag] = append(byTag[tag], entry)
		}
	}
	for _, entries := range byTag {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Key < entries[j].Key })
	}
	return byTag
}

// memeTagExamples picks the first keyword of up to n templates.
func memeTagExamples(entries []*memeEntry, n int) string {
	var examples []string
	for _, entry := range entries {
		if len(examples) >= n {
			break
		}
		if len(entry.Keywords) > 0 {
			examples = append(examples, entry.Keywords[0])
		}
	}
	return memeTruncateRunes(strings.Join(examples, " · "), memeCardMaxExampleRunes)
}

func memeTruncateRunes(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max]) + "…"
}

// renderMemeListCard executes the offline template.
func renderMemeListCard(card memeListCard) (string, error) {
	var buffer bytes.Buffer
	if err := memeListTemplate.Execute(&buffer, card); err != nil {
		return "", err
	}
	return buffer.String(), nil
}

var memeListTemplate = template.Must(template.New("meme-list").Parse(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<style>
*{margin:0;padding:0;box-sizing:border-box}
body{position:relative;width:700px;min-height:100vh;padding:24px;font-family:"Microsoft YaHei","PingFang SC",sans-serif;background:linear-gradient(160deg,#1B1F3B 0%,#262B52 55%,#2F3464 100%);color:#EEF1FF}
body::after{content:"";position:absolute;inset:0;z-index:20;pointer-events:none;box-shadow:inset 0 0 0 8px #FFFFFF}
.container{position:relative;width:100%;min-height:calc(100vh - 48px);border:1px solid rgba(184,179,251,.42);border-radius:22px;padding:24px;background:radial-gradient(circle at 82% 8%,rgba(235,185,219,.16),transparent 55%);box-shadow:0 18px 40px rgba(0,0,0,.35)}
.title{font-size:30px;font-weight:700;color:#F6F7FF;letter-spacing:3px}
.subtitle{margin-top:6px;font-size:13px;color:#B3B8DC;letter-spacing:1px}
.stats{display:flex;gap:12px;margin-top:18px}
.stat{flex:1;border:1px solid rgba(235,185,219,.32);background:rgba(235,185,219,.12);border-radius:14px;padding:10px 14px}
.stat b{display:block;font-size:24px;color:#FFE3F3}
.stat span{font-size:12px;color:#B3B8DC}
.section-title{margin:18px 0 8px;font-size:14px;color:#B9AFE0;letter-spacing:2px}
.group{display:flex;align-items:center;gap:10px;padding:7px 0;border-bottom:1px dashed rgba(184,179,251,.18)}
.group .name{min-width:132px;font-size:15px;color:#F3E9FF}
.group .count{font-size:12px;color:#FFE3F3;background:rgba(235,185,219,.14);border:1px solid rgba(235,185,219,.32);border-radius:999px;padding:2px 8px;white-space:nowrap}
.group .examples{flex:1;text-align:right;font-size:12px;color:#9AA1C6}
.entry{padding:7px 0;border-bottom:1px dashed rgba(184,179,251,.18)}
.entry .key{font-size:12px;color:#9AA1C6;font-family:Consolas,monospace}
.entry .keywords{font-size:15px;color:#F3E9FF;margin-top:2px;line-height:1.5}
.usage li{list-style:none;font-size:13px;color:#B3B8DC;line-height:1.9}
.more{margin-top:10px;font-size:12px;color:#9AA1C6}
.footer{margin-top:22px;padding-top:12px;border-top:1px solid rgba(184,179,251,.22);display:flex;justify-content:space-between;font-size:11px;color:#9AA1C6;letter-spacing:2px}
</style>
</head>
<body>
<div class="container">
<div class="title">{{.Title}}</div>
<div class="subtitle">{{.Subtitle}}</div>
{{if .Stats}}
<div class="stats">
<div class="stat"><b>{{.TotalEntries}}</b><span>表情模板</span></div>
<div class="stat"><b>{{.TotalKeywords}}</b><span>触发词</span></div>
<div class="stat"><b>{{.GroupCount}}</b><span>标签分组</span></div>
</div>
{{end}}
{{if .Groups}}
<div class="section-title">主要分组</div>
{{range .Groups}}
<div class="group"><span class="name">{{.Name}}</span><span class="count">×{{.Count}}</span><span class="examples">{{.Examples}}</span></div>
{{end}}
{{end}}
{{if .Entries}}
<div class="section-title">模板与触发词</div>
{{range .Entries}}
<div class="entry"><div class="key">{{.Key}}</div><div class="keywords">{{.Keywords}}</div></div>
{{end}}
{{end}}
{{if .More}}<div class="more">……另有 {{.More}} 个模板未列出，请用更精确的关键词过滤。</div>{{end}}
{{if .Usage}}
<div class="section-title">用法</div>
<ul class="usage">{{range .Usage}}<li>{{.}}</li>{{end}}</ul>
{{end}}
<div class="footer"><span>{{.Footer}}</span><span id="ready">MEME INDEX</span></div>
</div>
</body>
</html>`))
