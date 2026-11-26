package logier

// marryCardTemplate is the self-contained daily wife card. Like the fortune
// and sign cards it uses only inline CSS and system fonts: go-render blocks
// every non data:/about:/blob: subrequest by default, so a remote avatar, font,
// or stylesheet would turn every card into a failed render. All values are
// bound through html/template, which escapes member and requester names.
const marryCardTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<style>
{{.BrandCSS}}
*{margin:0;padding:0;box-sizing:border-box}
body{width:480px;height:640px;padding:24px;font-family:"Microsoft YaHei","PingFang SC","Noto Sans CJK SC",sans-serif;
background:linear-gradient(160deg,#2a1220 0%,#4a1e33 55%,#63304a 100%);color:#fff2e6}
.card{height:100%;display:flex;flex-direction:column;position:relative;border:1px solid rgba(246,196,214,.45);
border-radius:22px;padding:24px;background:radial-gradient(circle at 82% 8%,rgba(246,196,214,.2),transparent 55%);
box-shadow:0 18px 40px rgba(0,0,0,.35);overflow:hidden;
--brand-title:#f2dce8;--brand-sub:rgba(242,220,232,.72);--brand-star-filter:brightness(1.12)}
.card::after{content:"";position:absolute;right:-42px;top:-42px;width:150px;height:150px;border-radius:50%;
border:1px solid rgba(246,196,214,.25)}
.header{display:flex;justify-content:space-between;align-items:baseline;font-size:12px;letter-spacing:.16em;color:#e0b6c6}
.requester{margin-top:16px;font-size:13px;letter-spacing:.06em;color:#d8b3c2}
.name{margin-top:10px;font-size:30px;font-weight:700;line-height:1.25;color:#fff6f0;
word-break:break-all;overflow-wrap:anywhere}
.name-long{font-size:18px}
.name-xlong{font-size:14px}
.identity{margin-top:10px;font-size:13px;letter-spacing:.05em;color:#f2c9d8}
.date{margin-top:6px;font-size:12px;letter-spacing:.08em;color:#bfa0b0}
.status{display:inline-block;align-self:flex-start;margin-top:13px;padding:5px 12px;border-radius:999px;font-size:12px;
background:rgba(246,196,214,.14);border:1px solid rgba(246,196,214,.34);color:#ffdbe8}
.divider{height:1px;margin:18px 0;background:linear-gradient(90deg,rgba(246,196,214,.65),rgba(246,196,214,.05))}
.verse{padding:14px 16px;border-left:3px solid rgba(246,196,214,.75);background:rgba(255,255,255,.05);
border-radius:0 12px 12px 0;font-size:15px;line-height:1.85;color:#ffe9df}
.spacer{flex:1}
.footer{font-size:11px;letter-spacing:.12em;color:#a98a9c;text-align:left}
</style>
</head>
<body>
<div class="card">
<div class="header"><span>今 日 老 婆</span></div>
<div class="requester">{{.Requester}} 的今日老婆</div>
<div class="name{{if .NameClass}} {{.NameClass}}{{end}}">{{.Name}}</div>
<div class="identity">QQ：{{.MemberID}}</div>
<div class="date">{{.Date}}</div>
<div class="status">{{.Status}}</div>
<div class="divider"></div>
<div class="verse">{{.Verse}}</div>
<div class="spacer"></div>
<div class="footer" id="ready">{{.BrandFooter}}</div>
</div>
</body>
</html>`
