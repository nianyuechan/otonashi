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
background:#efe9db;color:#2f2a22}
.card{width:700px;height:{{.Height}}px;padding:22px 24px;display:flex;flex-direction:column;
background:linear-gradient(165deg,#fffdf7 0%,#f8f2e5 100%);
border:1px solid #d7c9ad;box-shadow:0 10px 26px rgba(88,70,40,.14);
--brand-title:#7b82ae;--brand-sub:#949bc0;--brand-star-filter:none}
.header{display:flex;justify-content:space-between;align-items:baseline;font-size:11px;
letter-spacing:.2em;color:#9a8766}
.title{margin-top:6px;font-size:26px;font-weight:700;color:#3e3323}
.subtitle{margin-top:3px;font-size:11px;color:#756446}
.range{margin-top:4px;font-size:12px;color:#8a7350}
.columns{display:grid;grid-template-columns:1fr 128px;gap:10px;margin-top:10px;
font-size:10px;letter-spacing:.12em;color:#a08e70;padding-bottom:4px;border-bottom:1px solid #ded0b7}
.rows{flex:1;display:flex;flex-direction:column;gap:3px;margin-top:4px;min-height:0}
.row{display:grid;grid-template-columns:1fr 128px;gap:10px;align-items:center;
height:42px;padding:0 10px;border:1px solid #e6dac2;border-radius:8px;background:#fffdf8;min-width:0}
.name{font-size:14px;color:#3d3325;overflow:hidden;overflow-wrap:anywhere;word-break:break-all;
display:-webkit-box;-webkit-box-orient:vertical;-webkit-line-clamp:2;line-clamp:2;line-height:1.25}
.name.long{font-size:11px;color:#5c4d37}
.id{font-size:12px;color:#7d6a4c;text-align:right;white-space:nowrap;font-variant-numeric:tabular-nums}
.note{margin-top:6px;font-size:10px;color:#a9987c}
.footer{margin-top:4px;text-align:left;font-size:10px;letter-spacing:.14em;color:#a9987c}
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
