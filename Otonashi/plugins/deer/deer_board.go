package deer

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"sort"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// deerBoardLimit is the number of rows shown on the card and in the text
// fallback. It is a deliberate Go-side difference from the Node original, which
// returned every member; the response always states the full participant count
// and the displayed range instead of calling the top twenty the whole board.
const deerBoardLimit = 20

type deerBoardEntry struct {
	UserID int64
	Name   string
	Total  int64
}

type deerBoardRow struct {
	Rank  int
	Name  string
	Total int64
	Long  bool
	Top   int
}

type deerBoardData struct {
	Title         string
	Month         string
	Label         string
	Asc           bool
	Height        int
	Rows          []deerBoardRow
	Total         int
	Range         string
	BackgroundURI string
}

func deerBoardHeight(rows int) int {
	if rows < 1 {
		rows = 1
	}
	return 344 + rows*47
}

func deerBoardTitle(month string, asc bool) string {
	if asc {
		return month + " 戒鹿榜"
	}
	return month + " 鹿榜"
}

func deerBoardDataOf(month string, asc bool, entries []deerBoardEntry, participants int) deerBoardData {
	rows := make([]deerBoardRow, 0, len(entries))
	for index, entry := range entries {
		name, long := deerBoardName(entry.Name)
		top := 0
		if index < 3 {
			top = index + 1
		}
		rows = append(rows, deerBoardRow{Rank: index + 1, Name: name, Total: entry.Total, Long: long, Top: top})
	}
	rangeText := fmt.Sprintf("共 %d 人参与", participants)
	if participants > deerBoardLimit && len(entries) > 0 {
		rangeText = fmt.Sprintf("显示第 1–%d 名 · 共 %d 人参与", len(entries), participants)
	}
	return deerBoardData{
		Title:  deerBoardTitle(month, asc),
		Month:  month,
		Label:  boardLabel(asc),
		Asc:    asc,
		Height: deerBoardHeight(len(rows)),
		Rows:   rows,
		Total:  participants,
		Range:  rangeText,
	}
}

func (deerBoardData) PosterCSS() template.CSS { return template.CSS(pluginkit.PosterGlassCSS) }

func (data deerBoardData) BackgroundCSS() template.CSS {
	return deerBackgroundCSS(data.BackgroundURI)
}

func boardLabel(asc bool) string {
	if asc {
		return "戒 鹿 榜"
	}
	return "鹿 榜"
}

// deerBoardName truncates only the rendered row. Names beyond 32 runes get the
// compact style and an ellipsis so a hostile group card cannot escape the row.
func deerBoardName(name string) (string, bool) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "未知用户", false
	}
	runes := []rune(trimmed)
	if len(runes) > 32 {
		return string(runes[:31]) + "…", true
	}
	return trimmed, len(runes) > 12
}

func (p *deerPlugin) handleLeaderboard(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !p.ready(c) {
		return sdk.Next, nil
	}
	if c.Store == nil {
		return p.replyText(ctx, c, deerUnavailableText)
	}
	if c.Event.GroupID <= 0 {
		return p.replyText(ctx, c, "鹿榜需要在群聊中使用。")
	}
	asc := strings.HasPrefix(deerEventText(c.Event), "戒")
	now := p.snapshotNow()
	key := deerMonthKey(c.Runtime.AccountID, now.Month)
	record, _, _, err := deerLoadMonth(ctx, c.Store, key, now.Month)
	if err != nil {
		return p.replyText(ctx, c, deerReadErrorText(err))
	}

	if c.Query == nil {
		return p.replyText(ctx, c, "群成员列表暂时不可用，无法生成排行榜。")
	}
	lister, ok := c.Query.(sdk.GroupMemberLister)
	if !ok {
		return p.replyText(ctx, c, "当前部署不支持群成员列表，无法生成排行榜。")
	}
	members, err := lister.GetGroupMemberList(ctx, c.Event.GroupID)
	if err != nil {
		if errors.Is(err, sdk.ErrQueryUnavailable) {
			return p.replyText(ctx, c, "群成员列表暂时不可用，无法生成排行榜。")
		}
		return p.replyText(ctx, c, "群成员列表查询失败，请稍后重试。")
	}
	if len(members) == 0 {
		return p.replyText(ctx, c, "本群没有可统计的成员。")
	}

	entries := make([]deerBoardEntry, 0, len(members))
	for _, member := range deerDedupeMembers(members) {
		user, ok := record.Users[deerUserKey(member.UserID)]
		if !ok {
			continue
		}
		total, err := deerUserTotal(user.Days)
		if err != nil {
			return p.replyText(ctx, c, "排行榜数据超出可表示范围，暂时无法展示。")
		}
		entries = append(entries, deerBoardEntry{UserID: member.UserID, Name: deerMemberName(member, member.UserID), Total: total})
	}
	if len(entries) == 0 {
		return p.replyText(ctx, c, "本群本月还没有鹿记录。")
	}

	sort.SliceStable(entries, func(left, right int) bool {
		if entries[left].Total != entries[right].Total {
			if asc {
				return entries[left].Total < entries[right].Total
			}
			return entries[left].Total > entries[right].Total
		}
		return entries[left].UserID < entries[right].UserID
	})
	total := len(entries)
	top := entries
	if total > deerBoardLimit {
		top = entries[:deerBoardLimit]
	}
	data := deerBoardDataOf(now.Month, asc, top, total)
	return p.replyBoard(ctx, c, data)
}

// deerDedupeMembers keeps one row per valid user id and prefers the copy that
// carries a group card over one that only has a nickname.
func deerDedupeMembers(members []sdk.GroupMemberInfo) []sdk.GroupMemberInfo {
	out := make([]sdk.GroupMemberInfo, 0, len(members))
	index := map[int64]int{}
	for _, member := range members {
		if member.UserID <= 0 {
			continue
		}
		position, ok := index[member.UserID]
		if !ok {
			index[member.UserID] = len(out)
			out = append(out, member)
			continue
		}
		if deerNameQuality(out[position]) < deerNameQuality(member) {
			out[position] = member
		}
	}
	return out
}

func deerNameQuality(member sdk.GroupMemberInfo) int {
	if strings.TrimSpace(member.Card) != "" {
		return 2
	}
	if strings.TrimSpace(member.Nickname) != "" {
		return 1
	}
	return 0
}

const deerBoardTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<style>
{{.PosterCSS}}
.backdrop{background-image:linear-gradient(160deg,rgba(22,28,64,.14) 0%,rgba(255,255,255,.04) 55%,rgba(22,28,64,.10) 100%),{{.BackgroundCSS}},linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%)}
.backdrop.fallback{background-color:#242e64;background-image:linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%)}
.container{height:calc(100vh - 48px)}
.columns{display:grid;grid-template-columns:52px minmax(0,1fr) 92px;gap:10px;margin:0 var(--grid-pad) 8px;padding-bottom:6px;border-bottom:1px solid var(--glass-edge);font-size:10px;line-height:16px;letter-spacing:.12em;color:#D0C8F0}
.rows{flex:0 0 auto;display:flex;flex-direction:column;gap:3px;min-height:0}
.row{display:grid;grid-template-columns:52px minmax(0,1fr) 92px;gap:10px;height:44px;min-width:0;background:rgba(18,22,46,.11)}
.rank{width:30px;height:30px;line-height:28px;border-radius:50%;border:1px solid var(--glass-edge);justify-self:start;text-align:center;font-size:13px;font-weight:750;color:#E6EAFB;background:rgba(18,22,46,.16);box-shadow:0 1px 3px rgba(0,0,0,.20)}
.rank.top1{background:linear-gradient(135deg,#F6C9D9,#D9AE68);border-color:rgba(255,227,243,.72);color:#4B3650;box-shadow:0 0 12px rgba(246,201,217,.30)}
.rank.top2{background:linear-gradient(135deg,#E4E7F3,#AEB8D3);border-color:rgba(238,241,255,.68);color:#3F4661;box-shadow:0 0 10px rgba(228,231,243,.24)}
.rank.top3{background:linear-gradient(135deg,#D9C6F2,#9B82C8);border-color:rgba(217,198,242,.64);color:#403553;box-shadow:0 0 10px rgba(155,130,200,.28)}
.name{font-size:14px;color:#F3E9FF}
.name.long{font-size:11px;color:#DDD5F2}
.total{font-size:14px;font-weight:700;line-height:18px;color:#FFE3F3;text-align:right;white-space:nowrap;font-variant-numeric:tabular-nums}
.usage{margin-top:14px;font-size:12px;line-height:22px;color:#DBE1F5}
.footer{margin-top:14px}
</style>
</head>
<body>
<div class="backdrop{{if not .BackgroundURI}} fallback{{end}}" aria-hidden="true"></div>
<div class="container">
<div class="header">
<div class="title">{{.Title}}</div>
<div class="subtitle">{{.Month}} · {{if .Asc}}次数升序{{else}}次数降序{{end}}</div>
</div>
<div class="section-title">{{.Range}}</div>
<div class="columns"><span>名次</span><span>成员</span><span>本月次数</span></div>
<div class="rows">
{{range .Rows}}<div class="row"><div class="rank{{if .Top}} top{{.Top}}{{end}}">{{.Rank}}</div><div class="name{{if .Long}} long{{end}}">{{.Name}}</div><div class="total">{{.Total}} 次</div></div>{{end}}
</div>
<div class="usage">同次数按用户 ID 升序 · 最多展示前 20 名</div>
<div class="footer" id="ready"><span>OTONASHI · 音无</span><span>{{.Label}}</span></div>
</div>
</body>
</html>`

func (p *deerPlugin) replyBoard(ctx context.Context, c *sdk.Context, data deerBoardData) (sdk.Result, error) {
	if c.Render == nil {
		return p.replyText(ctx, c, deerBoardText(data, ""))
	}
	background := p.cardBackground(ctx, c)
	data.BackgroundURI = background.URI
	html, err := sdk.RenderHTMLTemplate("deer.leaderboard.card", deerBoardTemplate, data)
	if err != nil {
		return p.replyText(ctx, c, deerBoardText(data, ""))
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: html,
		Options: sdk.RenderOptions{
			Width:             pluginkit.PosterGlassWidth,
			Height:            data.Height,
			DeviceScaleFactor: 2,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			OmitBackground:    true,
		},
	})
	if outcome.Image != nil {
		result, err := c.Reply(ctx, deerReplySegments(c.Event, sdk.ImagePNG(outcome.Image.Data))...)
		if err != nil {
			return sdk.Stop, err
		}
		pluginkit.StoreCardOrigin(ctx, c, PluginID, result.MessageID, background.Original, background.OriginalMIME, background.URI != "")
		return sdk.Stop, nil
	}
	return p.replyText(ctx, c, deerBoardText(data, outcome.Text))
}

func deerBoardText(data deerBoardData, note string) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "【%s】%s\n", deerBoardHeading(data.Asc), data.Month)
	builder.WriteString(data.Range)
	if strings.HasPrefix(data.Range, "显示") {
		builder.WriteString("（不是完整榜）")
	}
	builder.WriteString("\n同次数按用户 ID 升序\n")
	for _, row := range data.Rows {
		fmt.Fprintf(&builder, "%d. %s %d 次\n", row.Rank, row.Name, row.Total)
	}
	if trimmed := strings.TrimSpace(note); trimmed != "" {
		fmt.Fprintf(&builder, "（%s）", trimmed)
	}
	return strings.TrimRight(builder.String(), "\n")
}

func deerBoardHeading(asc bool) string {
	if asc {
		return "戒鹿榜"
	}
	return "鹿榜"
}
