package logier

// marryCardTemplate is the self-contained daily wife card. Like the night
// reading cards it uses only inline CSS and system fonts: go-render blocks
// every non data:/about:/blob: subrequest by default, so a remote avatar, font,
// or stylesheet would turn every card into a failed render. The nightReadingCSS
// block supplies the shared ice-blue crystal glass card surface. All values are
// bound through html/template, which escapes member and requester names.
const marryCardTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<style>
{{.BrandCSS}}
` + nightReadingCSS + `
*{margin:0;padding:0;box-sizing:border-box}
body{width:480px;height:640px;padding:24px;font-family:"Microsoft YaHei","PingFang SC","Noto Sans CJK SC",sans-serif;
background:linear-gradient(155deg,#0B132C 0%,#182D54 52%,#101A38 100%);color:#F2F7FF}
.card{height:100%;display:flex;flex-direction:column;position:relative;
border-radius:22px;padding:24px;overflow:hidden;--brand-star-filter:brightness(1.12)}
.card::before{content:"";position:absolute;right:-42px;top:-42px;width:150px;height:150px;border-radius:50%;
border:1px solid rgba(143,211,255,.22)}
.card::after{content:"";position:absolute;left:-36px;bottom:-52px;width:168px;height:168px;border-radius:50%;
border:1px solid rgba(182,218,255,.16)}
.header{display:flex;justify-content:space-between;align-items:baseline;font-size:12px;letter-spacing:.16em;color:#B8CBEB}
.requester{margin-top:16px;font-size:13px;letter-spacing:.06em;color:#B8CBEB}
.name{margin-top:10px;font-size:30px;font-weight:700;line-height:1.25;color:#F2F7FF;
word-break:break-all;overflow-wrap:anywhere;text-shadow:0 0 20px rgba(143,211,255,.28)}
.name-long{font-size:18px}
.name-xlong{font-size:14px}
.identity{margin-top:10px;font-size:13px;letter-spacing:.05em;color:#9EDCFF}
.date{margin-top:6px;font-size:12px;letter-spacing:.08em;color:#B8CBEB}
.status{display:inline-block;align-self:flex-start;margin-top:13px;padding:5px 12px;border-radius:999px;font-size:12px;
border:1px solid transparent}
.divider{height:1px;margin:18px 0;background:linear-gradient(90deg,#8FD3FF,rgba(140,168,255,.46) 44%,transparent)}
.verse{padding:14px 16px;border-left:3px solid transparent;border-radius:12px;font-size:15px;line-height:1.85;
color:#F2F7FF;word-break:break-word;overflow-wrap:anywhere;
background:linear-gradient(180deg,#8FD3FF,#8CA8FF) left center/3px calc(100% - 20px) no-repeat,rgba(214,234,255,.09);
box-shadow:inset 0 0 0 1px rgba(182,218,255,.24)}
.spacer{flex:1;min-height:12px}
.footer{font-size:11px;letter-spacing:.12em;color:#B8CBEB;text-align:left}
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
