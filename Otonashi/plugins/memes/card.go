package memes

// card.go turns the local meme index into a self-contained HTML card rendered
// by go-render. CSS, text and validated illustration data URIs are inline: the
// browser needs no external fonts, images or URLs, so the offline render contract
// (document_stable + #ready) holds and the complete text index remains available
// as the fallback.

import (
	"bytes"
	"fmt"
	"html/template"
	"strings"
)

const (
	memeCardWidth = 700

	// Height model calibrated against the real Edge geometry harness
	// (browser_memes_geometry_test.go): a .entry row measures 53.5 px and the
	// document needs 24 px of body padding below the container. The model stays
	// slightly generous so the footer never gets clipped out of the viewport.
	memeCardBaseHeight      = 278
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
	BackgroundURI string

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
	groups := p.currentIndex().Groups()
	card := memeListCard{
		Title:         "土块表情",
		Subtitle:      "MEME INDEX · 表情合成索引",
		Footer:        "OTONASHI · 音无",
		Stats:         true,
		TotalEntries:  len(p.currentIndex().entries),
		TotalKeywords: p.currentIndex().keywordCount,
		GroupCount:    len(groups),
		Usage: []string{
			"消息以触发词开头即可生成对应表情",
			"@人 使用对方头像与昵称；回复图片可用作素材",
			"触发词后追加文字参数，如「5000兆 我去 洛天依」",
			"#土块表情列表 分组 / 标签 / 关键词 —— 查看明细",
			"#土块表情开启 / #土块表情关闭 —— 按群开关",
		},
	}

	limit := len(groups)
	if limit > memeListTagLimit {
		limit = memeListTagLimit
	}
	var fallbackTags strings.Builder
	for i := 0; i < limit; i++ {
		group := groups[i]
		card.Groups = append(card.Groups, memeListCardGroup{
			Name:     group.Name,
			Count:    len(group.Entries),
			Examples: memeTagExamples(group.Entries, 2),
		})
		if i > 0 {
			fallbackTags.WriteString("、")
		}
		fmt.Fprintf(&fallbackTags, "%s×%d", group.Name, len(group.Entries))
	}
	card.fallback = fmt.Sprintf(
		"土块表情索引：%d 个模板 / %d 个触发词\n用法：消息以触发词开头即可生成，可 @人、回复图片或追加文字参数。\n模板分组（模板数）：%s\n输入「#土块表情列表 分组、标签或关键词」查看明细。",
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

// BackgroundCSS embeds only the provider's validated inline image. An empty
// URI keeps the gradient-only fallback without a broken subresource.
func (card memeListCard) BackgroundCSS() template.CSS {
	if card.BackgroundURI == "" {
		return "none"
	}
	return template.CSS(`url("` + card.BackgroundURI + `")`)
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
html,body{background:transparent}
body{position:relative;width:700px;min-height:100vh;padding:24px;font-family:"Microsoft YaHei","PingFang SC",sans-serif;color:#EEF1FF;text-shadow:0 1px 5px rgba(0,0,0,.32)}
.backdrop{position:absolute;inset:24px;overflow:hidden;border-radius:22px;z-index:0;pointer-events:none;background-color:rgba(27,31,59,.16);background-image:linear-gradient(160deg,rgba(27,31,59,.44) 0%,rgba(38,43,82,.36) 55%,rgba(47,52,100,.30) 100%),{{.BackgroundCSS}};background-size:cover;background-position:center;background-repeat:no-repeat}
.container{--grid-pad:12px;--glass-edge:rgba(184,179,251,.30);position:relative;z-index:1;width:100%;min-height:calc(100vh - 48px);display:flex;flex-direction:column;overflow:hidden;border-radius:22px;padding:20px 24px;background:rgba(20,23,50,.16);backdrop-filter:blur(4px) saturate(1.15);-webkit-backdrop-filter:blur(4px) saturate(1.15)}
.header{border:1px solid var(--glass-edge);border-radius:16px;padding:10px calc(var(--grid-pad) - 1px);background:rgba(20,23,50,.18);backdrop-filter:blur(10px);-webkit-backdrop-filter:blur(10px)}
.title{font-size:26px;line-height:32px;font-weight:750;color:#F6F7FF;letter-spacing:.03em;text-shadow:0 2px 8px rgba(0,0,0,.38)}
.subtitle{margin-top:3px;font-size:12px;line-height:17px;color:#C3C9E6;letter-spacing:.04em}
.stats{display:flex;gap:12px;margin-top:18px}
.stat{flex:1;border:1px solid var(--glass-edge);background:rgba(235,185,219,.14);border-radius:14px;padding:10px calc(var(--grid-pad) - 1px);backdrop-filter:blur(12px) saturate(1.12);-webkit-backdrop-filter:blur(12px) saturate(1.12)}
.stat b{display:block;font-size:24px;color:#FFE3F3}
.stat span{font-size:12px;color:#C3C9E6}
.section-title{margin:14px 0 10px;padding:0 var(--grid-pad);font-size:13px;line-height:20px;font-weight:700;color:#D0C8F0;letter-spacing:.16em;text-shadow:0 1px 6px rgba(0,0,0,.40)}
.group{display:flex;align-items:center;gap:10px;padding:7px calc(var(--grid-pad) - 1px);border:1px solid var(--glass-edge);border-radius:10px;background:rgba(18,22,46,.20);backdrop-filter:blur(6px);-webkit-backdrop-filter:blur(6px)}
.group .name{min-width:132px;font-size:14px;line-height:18px;font-weight:700;color:#F3E9FF}
.group .count{font-size:12px;color:#FFE3F3;background:rgba(235,185,219,.20);border:1px solid rgba(235,185,219,.36);border-radius:999px;padding:2px 8px;white-space:nowrap;backdrop-filter:blur(4px);-webkit-backdrop-filter:blur(4px)}
.group .examples{flex:1;text-align:right;font-size:12px;color:#C4CAE6}
.entry{padding:7px calc(var(--grid-pad) - 1px);border:1px solid var(--glass-edge);border-radius:10px;background:rgba(18,22,46,.20);backdrop-filter:blur(6px);-webkit-backdrop-filter:blur(6px)}
.entry .key{font-size:12px;color:#C4CAE6;font-family:Consolas,monospace}
.entry .keywords{font-size:14px;line-height:18px;color:#F3E9FF;margin-top:2px}
.usage{padding:6px calc(var(--grid-pad) - 1px);border:1px solid var(--glass-edge);border-radius:12px;background:rgba(15,19,40,.28);backdrop-filter:blur(18px);-webkit-backdrop-filter:blur(18px)}
.usage li{list-style:none;font-size:12px;line-height:22px;color:#C1C8E5}
.more{margin-top:10px;padding:0 var(--grid-pad);font-size:12px;color:#C4CAE6}
.footer{margin-top:auto;padding:8px calc(var(--grid-pad) - 1px) 11.625px;min-height:46px;display:flex;align-items:flex-end;justify-content:space-between;border:1px solid var(--glass-edge);border-radius:16px;background:rgba(15,19,40,.18);font-size:12px;line-height:18px;color:#C4CAE6;letter-spacing:.08em;backdrop-filter:blur(8px);-webkit-backdrop-filter:blur(8px)}
.footer span{transform:translateY(.5px)}
</style>
</head>
<body>
<div class="backdrop" aria-hidden="true"></div>
<div class="container">
<div class="header">
<div class="title">{{.Title}}</div>
<div class="subtitle">{{.Subtitle}}</div>
</div>
{{if .Stats}}
<div class="stats">
<div class="stat"><b>{{.TotalEntries}}</b><span>表情模板</span></div>
<div class="stat"><b>{{.TotalKeywords}}</b><span>触发词</span></div>
<div class="stat"><b>{{.GroupCount}}</b><span>模板分组</span></div>
</div>
{{end}}
{{if .Groups}}
<div class="section-title">全部分组 · 输入组名查看明细</div>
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
