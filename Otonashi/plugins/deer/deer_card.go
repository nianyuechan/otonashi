package deer

import (
	"context"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// deerCalendarTemplate is the self-contained monthly calendar. It uses only
// inline CSS and system fonts: go-render denies every non data:/about:/blob:
// subrequest by default, so a remote font or image would break the card in a
// default deployment. Every user-controlled value is bound through
// html/template, which escapes the group card.
const deerCalendarTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<style>
{{.BrandCSS}}
*{margin:0;padding:0;box-sizing:border-box}
body{width:700px;font-family:"Microsoft YaHei","PingFang SC","Noto Sans CJK SC",sans-serif;
background:#F4F5FF;color:#282E4A}
.card{width:700px;padding:22px 24px;display:flex;flex-direction:column;
height:{{.Height}}px;background:linear-gradient(165deg,#FCFCFF 0%,#F3F4FF 100%);
border:1px solid #D9DDF5;box-shadow:0 10px 26px rgba(80,88,150,.14);
--brand-title:#7b82ae;--brand-sub:#949bc0;--brand-star-filter:none}
.header{display:flex;justify-content:space-between;align-items:baseline;font-size:11px;
letter-spacing:.2em;color:#8F97B8}
.title{margin-top:6px;font-size:26px;font-weight:700;color:#282E4A;letter-spacing:.02em}
.name{margin-top:2px;font-size:16px;color:#5B6490;line-height:1.4;word-break:break-all;overflow-wrap:anywhere}
.name.name-long{font-size:12px;line-height:1.3;max-height:34px;overflow:hidden}
.status{display:inline-block;align-self:flex-start;margin-top:8px;padding:3px 11px;border-radius:999px;
font-size:11px;background:#ECEAFF;color:#4F5EC7;border:1px solid #D5D1F5}
.weekdays{display:grid;grid-template-columns:repeat(7,1fr);gap:4px;margin-top:10px;
font-size:11px;letter-spacing:.14em;color:#9AA1C0;text-align:center}
.weeks{flex:1;display:flex;flex-direction:column;gap:4px;margin-top:4px;min-height:0}
.week{flex:1;display:grid;grid-template-columns:repeat(7,1fr);gap:4px;min-height:0}
.cell{border:1px solid #E1E4F5;border-radius:8px;background:#FEFEFF;padding:4px 6px;
display:flex;flex-direction:column;justify-content:space-between;min-width:0;overflow:hidden}
.cell.empty{border-color:transparent;background:transparent}
.cell.today{border-color:#7D8FF7;box-shadow:inset 0 0 0 1px #7D8FF7,0 0 10px rgba(125,143,247,.28)}
.day{font-size:11px;color:#8A91B2}
.count{align-self:flex-end;font-size:15px;font-weight:700;line-height:1.1;color:#4F5EC7;word-break:keep-all}
.count.one{color:#8A7BD8;font-size:16px}
.summary{display:flex;justify-content:space-between;align-items:baseline;margin-top:9px;
font-size:12px;color:#6E779E}
.footer{margin-top:5px;text-align:left;font-size:10px;letter-spacing:.14em;color:#9AA1C0}
</style>
</head>
<body>
<div class="card" id="ready">
<div class="header"><span>鹿 月 历</span><span>OTONASHI</span></div>
<div class="title">{{.Title}}</div>
<div class="name{{if .NameLong}} name-long{{end}}">{{.Name}}</div>
<div class="status">{{.Status}}</div>
<div class="weekdays"><span>一</span><span>二</span><span>三</span><span>四</span><span>五</span><span>六</span><span>日</span></div>
<div class="weeks">
{{range .Weeks}}<div class="week">{{range .Cells}}{{if .Empty}}<div class="cell empty"></div>{{else}}<div class="cell{{if .Today}} today{{end}}"><div class="day">{{.Label}}</div>{{if .Counted}}<div class="count{{if eq .Display "✓"}} one{{end}}">{{.Display}}</div>{{end}}</div>{{end}}{{end}}</div>{{end}}
</div>
<div class="summary"><span>{{.Summary}}</span><span>{{.Month}}</span></div>
<div class="footer">{{.BrandFooter}}</div>
</div>
</body>
</html>`

func (p *deerPlugin) replyCalendar(ctx context.Context, c *sdk.Context, view deerView, status string) (sdk.Result, error) {
	data := deerCalendarDataOf(view, status)
	html, err := sdk.RenderHTMLTemplate("deer.calendar.card", deerCalendarTemplate, data)
	if err != nil {
		return p.replyText(ctx, c, deerCalendarText(data, ""))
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
	return p.replyText(ctx, c, deerCalendarText(data, outcome.Text))
}

func (p *deerPlugin) replyText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	_, err := c.Reply(ctx, deerReplySegments(c.Event, sdk.Text(text))...)
	return sdk.Stop, err
}

func deerReplySegments(evt *sdk.Event, content sdk.Segment) []sdk.Segment {
	if evt != nil && evt.GroupID > 0 && evt.UserID > 0 {
		return []sdk.Segment{sdk.At(evt.UserID), content}
	}
	return []sdk.Segment{content}
}
