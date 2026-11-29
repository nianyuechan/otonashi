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
background:linear-gradient(160deg,#1B1F3B 0%,#262B52 55%,#2F3464 100%);color:#EEF1FF}
.card{height:100%;display:flex;flex-direction:column;position:relative;border:1px solid rgba(184,179,251,.42);
border-radius:22px;padding:24px;background:radial-gradient(circle at 82% 8%,rgba(235,185,219,.16),transparent 55%);
box-shadow:0 18px 40px rgba(0,0,0,.35);overflow:hidden;
--brand-title:#E4E7FF;--brand-sub:rgba(228,231,255,.72);--brand-star-filter:brightness(1.12)}
.card::after{content:"";position:absolute;right:-42px;top:-42px;width:150px;height:150px;border-radius:50%;
border:1px solid rgba(235,185,219,.22)}
.header{display:flex;justify-content:space-between;align-items:baseline;font-size:12px;letter-spacing:.16em;color:#B9AFE0}
.requester{margin-top:16px;font-size:13px;letter-spacing:.06em;color:#B3B8DC}
.name{margin-top:10px;font-size:30px;font-weight:700;line-height:1.25;color:#F6F7FF;
word-break:break-all;overflow-wrap:anywhere}
.name-long{font-size:18px}
.name-xlong{font-size:14px}
.identity{margin-top:10px;font-size:13px;letter-spacing:.05em;color:#D9CBF2}
.date{margin-top:6px;font-size:12px;letter-spacing:.08em;color:#9AA1C6}
.status{display:inline-block;align-self:flex-start;margin-top:13px;padding:5px 12px;border-radius:999px;font-size:12px;
background:rgba(235,185,219,.14);border:1px solid rgba(235,185,219,.32);color:#FFE3F3}
.divider{height:1px;margin:18px 0;background:linear-gradient(90deg,rgba(184,179,251,.55),rgba(184,179,251,.05))}
.verse{padding:14px 16px;border-left:3px solid rgba(235,185,219,.65);background:rgba(255,255,255,.05);
border-radius:0 12px 12px 0;font-size:15px;line-height:1.85;color:#F3E9FF}
.spacer{flex:1}
.footer{font-size:11px;letter-spacing:.12em;color:#8E95BC;text-align:left}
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
