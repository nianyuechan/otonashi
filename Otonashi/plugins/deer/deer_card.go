package deer

import (
	"context"
	"html/template"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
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
{{.PosterCSS}}
.backdrop{background-image:linear-gradient(160deg,rgba(22,28,64,.14) 0%,rgba(255,255,255,.04) 55%,rgba(22,28,64,.10) 100%),{{.BackgroundCSS}},linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%)}
.backdrop.fallback{background-color:#242e64;background-image:linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%)}
.container{height:calc(100vh - 48px)}
.name{margin-top:3px;font-size:14px;line-height:18px;color:#D5DAF2;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.name.name-long{font-size:12px;line-height:16px;color:#C9C2E8}
.status{display:inline-block;margin-top:6px;padding:1px 9px;border:1px solid rgba(235,185,219,.36);border-radius:999px;background:rgba(235,185,219,.14);color:#FFE3F3;font-size:11px;line-height:16px;white-space:nowrap;max-width:100%;overflow:hidden;text-overflow:ellipsis}
.weekdays{display:grid;grid-template-columns:repeat(7,1fr);gap:5px;margin:16px 0 8px;padding:0 2px;font-size:11px;line-height:18px;letter-spacing:.14em;color:#E3E7FA;text-align:center}
.weeks{flex:1;display:flex;flex-direction:column;gap:5px;min-height:0}
.week{flex:1;display:grid;grid-template-columns:repeat(7,1fr);gap:5px;min-height:0}
.cell{border:1px solid var(--glass-edge);border-radius:10px;background:rgba(18,22,46,.22);backdrop-filter:blur(3px);-webkit-backdrop-filter:blur(3px);padding:5px 6px;display:flex;flex-direction:column;justify-content:space-between;min-width:0;overflow:hidden}
.cell.empty{border-color:transparent;background:transparent;backdrop-filter:none;-webkit-backdrop-filter:none}
.cell.today{border-color:rgba(197,184,255,.72);background:rgba(168,151,226,.20);box-shadow:0 0 12px rgba(180,157,236,.30),inset 0 0 0 1px rgba(197,184,255,.20)}
.day{font-size:11px;line-height:15px;color:#E8ECFA;font-variant-numeric:tabular-nums}
.count{align-self:flex-end;padding:1px 6px;border:1px solid rgba(235,185,219,.30);border-radius:999px;background:rgba(235,185,219,.18);color:#FFE3F3;box-shadow:0 0 12px rgba(235,185,219,.26);font-size:13px;font-weight:700;line-height:17px;white-space:nowrap}
.count.one{background:rgba(197,184,255,.20);border-color:rgba(197,184,255,.38);color:#E4DCFF;font-size:14px}
.summary{margin-top:14px;display:flex;justify-content:space-between;align-items:center;gap:12px;padding:6px calc(var(--grid-pad) - 1px);border:1px solid var(--glass-edge);border-radius:12px;background:rgba(15,19,40,.15);backdrop-filter:blur(9px);-webkit-backdrop-filter:blur(9px);font-size:12px;line-height:18px;color:#DBE1F5}
.footer{margin-top:14px}
</style>
</head>
<body>
<div class="backdrop{{if not .BackgroundURI}} fallback{{end}}" aria-hidden="true"></div>
<div class="container">
<div class="header">
<div class="title">{{.Title}}</div>
<div class="name{{if .NameLong}} name-long{{end}}">{{.Name}}</div>
<div class="status">{{.Status}}</div>
</div>
<div class="stats">
<div class="stat"><b>{{.Total}}</b><span>本月次数</span></div>
<div class="stat"><b>{{.Counted}}</b><span>有记录天数</span></div>
<div class="stat"><b>{{.Month}}</b><span>鹿月历</span></div>
</div>
<div class="weekdays"><span>一</span><span>二</span><span>三</span><span>四</span><span>五</span><span>六</span><span>日</span></div>
<div class="weeks">
{{range .Weeks}}<div class="week">{{range .Cells}}{{if .Empty}}<div class="cell empty"></div>{{else}}<div class="cell{{if .Today}} today{{end}}"><div class="day">{{.Label}}</div>{{if .Counted}}<div class="count{{if eq .Display "✓"}} one{{end}}">{{.Display}}</div>{{end}}</div>{{end}}{{end}}</div>{{end}}
</div>
<div class="summary"><span>{{.Summary}}</span><span>{{.Month}}</span></div>
<div class="footer" id="ready"><span>OTONASHI · 音无</span><span>DEER CALENDAR</span></div>
</div>
</body>
</html>`

func (deerCalendarData) PosterCSS() template.CSS { return template.CSS(pluginkit.PosterGlassCSS) }

func (data deerCalendarData) BackgroundCSS() template.CSS {
	return deerBackgroundCSS(data.BackgroundURI)
}

func deerBackgroundCSS(uri string) template.CSS {
	if uri == "" {
		return "none"
	}
	return template.CSS(`url("` + uri + `")`)
}

// cardBackground resolves the optional shared illustration. A missing provider
// or an empty result leaves the deep-indigo gradient in place.
func (p *deerPlugin) cardBackground(ctx context.Context, c *sdk.Context) BackgroundImage {
	if p.backgroundOrigin == nil || c == nil || c.Event == nil {
		return BackgroundImage{}
	}
	accountID := c.Runtime.AccountID
	if accountID == 0 {
		accountID = c.Event.SelfID
	}
	groupID := c.Runtime.GroupID
	if groupID == 0 {
		groupID = c.Event.GroupID
	}
	return p.backgroundOrigin(ctx, BackgroundImageRequest{
		AccountID: accountID, GroupID: groupID, UserID: c.Event.UserID, Store: c.Store,
	})
}

func (p *deerPlugin) replyCalendar(ctx context.Context, c *sdk.Context, view deerView, status string) (sdk.Result, error) {
	data := deerCalendarDataOf(view, status)
	if c.Render == nil {
		return p.replyText(ctx, c, deerCalendarText(data, ""))
	}
	background := p.cardBackground(ctx, c)
	data.BackgroundURI = background.URI
	html, err := sdk.RenderHTMLTemplate("deer.calendar.card", deerCalendarTemplate, data)
	if err != nil {
		return p.replyText(ctx, c, deerCalendarText(data, ""))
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
