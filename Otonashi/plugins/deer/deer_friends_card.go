package deer

// deerFriendsTemplate is the offline friend-list card. It shares no remote
// asset with the Node original: only inline CSS and system fonts, bound through
// html/template so a group card cannot inject markup.
const deerFriendsTemplate = `<!DOCTYPE html>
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
.subtitle{margin-top:3px;font-size:11px;color:#6E779E}
.range{margin-top:4px;font-size:12px;color:#7D86AC}
.columns{display:grid;grid-template-columns:1fr 128px;gap:10px;margin-top:10px;
font-size:10px;letter-spacing:.12em;color:#9AA1C0;padding-bottom:4px;border-bottom:1px solid #DFE2F4}
.rows{flex:1;display:flex;flex-direction:column;gap:3px;margin-top:4px;min-height:0}
.row{display:grid;grid-template-columns:1fr 128px;gap:10px;align-items:center;
height:42px;padding:0 10px;border:1px solid #E1E4F5;border-radius:8px;background:#FEFEFF;min-width:0}
.name{font-size:14px;color:#3E4668;overflow:hidden;overflow-wrap:anywhere;word-break:break-all;
display:-webkit-box;-webkit-box-orient:vertical;-webkit-line-clamp:2;line-clamp:2;line-height:1.25}
.name.long{font-size:11px;color:#5B6490}
.id{font-size:12px;color:#6E779E;text-align:right;white-space:nowrap;font-variant-numeric:tabular-nums}
.note{margin-top:6px;font-size:10px;color:#9AA1C0}
.footer{margin-top:4px;text-align:left;font-size:10px;letter-spacing:.14em;color:#9AA1C0}
</style>
</head>
<body>
<div class="card" id="ready">
<div class="header"><span>鹿 友 名 册</span><span>OTONASHI</span></div>
<div class="title">{{.Title}}</div>
<div class="subtitle">{{.Subtitle}}</div>
<div class="range">{{.Range}}</div>
<div class="columns"><span>鹿友</span><span>用户 ID</span></div>
<div class="rows">
{{range .Rows}}<div class="row"><div class="name{{if .Long}} long{{end}}">{{.Name}}</div><div class="id">{{.ID}}</div></div>{{end}}
</div>
{{if .Note}}<div class="note">{{.Note}}</div>{{end}}
<div class="footer">{{.BrandFooter}}</div>
</div>
</body>
</html>`
