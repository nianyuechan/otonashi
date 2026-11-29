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
	Title       string
	Month       string
	Label       string
	Asc         bool
	Height      int
	Rows        []deerBoardRow
	Total       int
	Range       string
	Summary     string
	BrandCSS    template.CSS
	BrandFooter template.HTML
}

func deerBoardHeight(rows int) int {
	if rows < 1 {
		rows = 1
	}
	return 250 + rows*48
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
		Title:       deerBoardTitle(month, asc),
		Month:       month,
		Label:       boardLabel(asc),
		Asc:         asc,
		Height:      deerBoardHeight(len(rows)),
		Rows:        rows,
		Total:       participants,
		Range:       rangeText,
		Summary:     rangeText,
		BrandCSS:    template.CSS(pluginkit.BrandWatermarkCSS),
		BrandFooter: template.HTML(pluginkit.BrandWatermarkHTML()),
	}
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
	record, _, err := deerLoadMonth(ctx, c.Store, key, now.Month)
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
{{.BrandCSS}}
*{margin:0;padding:0;box-sizing:border-box}
body{width:700px;font-family:"Microsoft YaHei","PingFang SC","Noto Sans CJK SC",sans-serif;
background:#F4F5FF;color:#282E4A}
.card{width:700px;height:{{.Height}}px;padding:22px 24px;display:flex;flex-direction:column;
background:linear-gradient(165deg,#FCFCFF 0%,#F3F4FF 100%);
border:1px solid #D9DDF5;box-shadow:0 10px 26px rgba(80,88,150,.14);
--brand-title:#7b82ae;--brand-sub:#949bc0;--brand-star-filter:none}
.header{display:flex;justify-content:space-between;align-items:baseline;font-size:11px;
letter-spacing:.2em;color:#8F97B8}
.title{margin-top:6px;font-size:26px;font-weight:700;color:#282E4A}
.range{margin-top:3px;font-size:12px;color:#6E779E}
.columns{display:grid;grid-template-columns:52px 1fr 92px;gap:10px;margin-top:12px;
font-size:10px;letter-spacing:.12em;color:#9AA1C0;padding-bottom:4px;border-bottom:1px solid #DFE2F4}
.rows{flex:1;display:flex;flex-direction:column;gap:3px;margin-top:4px;min-height:0}
.row{display:grid;grid-template-columns:52px 1fr 92px;gap:10px;align-items:center;
height:44px;padding:0 10px;border:1px solid #E1E4F5;border-radius:8px;background:#FEFEFF;min-width:0}
.rank{font-size:14px;font-weight:700;color:#6E779E;text-align:center;
width:28px;height:28px;line-height:26px;border-radius:50%;border:1px solid #D9DDF0;justify-self:start}
.rank.top1{background:#B9A7E8;color:#FFFFFF;border-color:#B9A7E8}
.rank.top2{background:#ABB4DA;color:#FFFFFF;border-color:#ABB4DA}
.rank.top3{background:#8890B4;color:#FFFFFF;border-color:#8890B4}
.name{font-size:14px;color:#3E4668;overflow:hidden;overflow-wrap:anywhere;word-break:break-all;
display:-webkit-box;-webkit-box-orient:vertical;-webkit-line-clamp:2;line-clamp:2;line-height:1.25}
.name.long{font-size:11px;color:#5B6490}
.total{font-size:14px;font-weight:700;color:#4F5EC7;text-align:right;white-space:nowrap}
.footer{margin-top:8px;text-align:left;font-size:10px;letter-spacing:.14em;color:#9AA1C0}
</style>
</head>
<body>
<div class="card" id="ready">
<div class="header"><span>{{.Label}}</span><span>OTONASHI</span></div>
<div class="title">{{.Title}}</div>
<div class="range">{{.Range}}（同次数按用户 ID 升序）</div>
<div class="columns"><span>名次</span><span>成员</span><span>本月次数</span></div>
<div class="rows">
{{range .Rows}}<div class="row"><div class="rank{{if .Top}} top{{.Top}}{{end}}">{{.Rank}}</div><div class="name{{if .Long}} long{{end}}">{{.Name}}</div><div class="total">{{.Total}} 次</div></div>{{end}}
</div>
<div class="footer">{{.BrandFooter}}</div>
</div>
</body>
</html>`

func (p *deerPlugin) replyBoard(ctx context.Context, c *sdk.Context, data deerBoardData) (sdk.Result, error) {
	html, err := sdk.RenderHTMLTemplate("deer.leaderboard.card", deerBoardTemplate, data)
	if err != nil {
		return p.replyText(ctx, c, deerBoardText(data, ""))
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: html,
		Options: sdk.RenderOptions{
			Width:             700,
			Height:            data.Height,
			DeviceScaleFactor: 2,
			WaitUntil:         "network_idle",
			WaitSelector:      "#ready",
		},
	})
	if outcome.Image != nil {
		_, err := c.Reply(ctx, deerReplySegments(c.Event, sdk.ImagePNG(outcome.Image.Data))...)
		return sdk.Stop, err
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
