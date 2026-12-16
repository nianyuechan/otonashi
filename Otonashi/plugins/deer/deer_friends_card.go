package deer

import (
	"html/template"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

func (deerFriendListData) PosterCSS() template.CSS { return template.CSS(pluginkit.PosterGlassCSS) }

func (data deerFriendListData) BackgroundCSS() template.CSS {
	return deerBackgroundCSS(data.BackgroundURI)
}

// deerFriendsTemplate is the offline glass friend-list card. All names remain
// template-bound and the only optional asset is the validated inline backdrop.
const deerFriendsTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<style>
{{.PosterCSS}}
.backdrop{background-image:linear-gradient(160deg,rgba(22,28,64,.14) 0%,rgba(255,255,255,.04) 55%,rgba(22,28,64,.10) 100%),{{.BackgroundCSS}},linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%)}
.backdrop.fallback{background-color:#242e64;background-image:linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%)}
.container{height:calc(100vh - 48px)}
.columns{display:grid;grid-template-columns:minmax(0,1fr) 128px;gap:10px;margin:0 var(--grid-pad) 8px;padding-bottom:6px;border-bottom:1px solid var(--glass-edge);font-size:10px;line-height:16px;letter-spacing:.12em;color:#D0C8F0}
.rows{flex:0 0 auto;display:flex;flex-direction:column;gap:3px;min-height:0}
.row{display:grid;grid-template-columns:minmax(0,1fr) 128px;gap:10px;height:42px;min-width:0}
.name{font-size:14px;color:#F3E9FF}
.name.long{font-size:11px;color:#DDD5F2}
.id{font-size:12px;line-height:18px;color:#DCE1F5;text-align:right;white-space:nowrap;font-variant-numeric:tabular-nums}
.usage{margin-top:14px;font-size:12px;line-height:22px;color:#DBE1F5;word-break:break-all}
.footer{margin-top:14px}
</style>
</head>
<body>
<div class="backdrop{{if not .BackgroundURI}} fallback{{end}}" aria-hidden="true"></div>
<div class="container">
<div class="header">
<div class="title">{{.Title}}</div>
<div class="subtitle">{{.Subtitle}}</div>
</div>
<div class="section-title">{{.Range}}</div>
<div class="columns"><span>鹿友</span><span>用户 ID</span></div>
<div class="rows">
{{range .Rows}}<div class="row"><div class="name{{if .Long}} long{{end}}">{{.Name}}</div><div class="id">{{.ID}}</div></div>{{end}}
</div>
{{if .Note}}<div class="usage">{{.Note}}</div>{{end}}
<div class="footer" id="ready"><span>OTONASHI · 音无</span><span>DEER FRIENDS</span></div>
</div>
</body>
</html>`
