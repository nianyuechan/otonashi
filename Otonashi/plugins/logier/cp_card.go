package logier

// cpCardTemplate is the self-contained offline daily CP card. Like the other
// night cards it uses inline CSS, system fonts, and no image/network resource:
// go-render blocks non data:/blob: subrequests by default. The nightReadingCSS
// block supplies the shared ice-blue crystal glass card surface. All names are
// bound through html/template, so caller and member text is escaped.
const cpCardTemplate = `<!DOCTYPE html>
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
border:1px solid rgba(182,218,255,.18)}
.card::after{content:"";position:absolute;left:-46px;bottom:-46px;width:150px;height:150px;border-radius:50%;
border:1px solid rgba(143,211,255,.20)}
.header{display:flex;justify-content:space-between;align-items:baseline;font-size:12px;letter-spacing:.16em;color:#B8CBEB}
.label{margin-top:18px;font-size:13px;letter-spacing:.06em;color:#9EDCFF}
.pair{display:flex;align-items:center;gap:12px;margin-top:12px}
.name{font-size:28px;font-weight:700;line-height:1.25;color:#F2F7FF;word-break:break-all;max-width:168px;
text-shadow:0 0 20px rgba(143,211,255,.28)}
.cross{font-size:22px;color:#9EDCFF;flex:0 0 auto}
.identity{margin-top:10px;font-size:13px;letter-spacing:.05em;color:#9EDCFF}
.date{margin-top:6px;font-size:12px;letter-spacing:.08em;color:#B8CBEB}
.status{display:inline-block;align-self:flex-start;margin-top:13px;padding:5px 12px;border-radius:999px;font-size:12px;
border:1px solid transparent}
.divider{height:1px;margin:20px 0;background:linear-gradient(90deg,#8FD3FF,rgba(140,168,255,.46) 44%,transparent)}
.note{padding:14px 16px;border-left:3px solid transparent;border-radius:12px;font-size:15px;line-height:1.85;
color:#F2F7FF;word-break:break-word;overflow-wrap:anywhere;
background:linear-gradient(180deg,#8FD3FF,#8CA8FF) left center/3px calc(100% - 20px) no-repeat,rgba(214,234,255,.09);
box-shadow:inset 0 0 0 1px rgba(182,218,255,.24)}
.heart{position:absolute;right:26px;bottom:52px;font-size:120px;line-height:1;color:rgba(143,211,255,.09);pointer-events:none}
.spacer{flex:1;min-height:12px}
.footer{font-size:11px;letter-spacing:.12em;color:#B8CBEB;text-align:left}
</style>
</head>
<body>
<div class="card">
<div class="header"><span>今 日 C P</span></div>
<div class="label">今日配对结果</div>
<div class="pair"><span class="name">{{.Requester}}</span><span class="cross">×</span><span class="name">{{.Partner}}</span></div>
<div class="identity">对方 QQ：{{.PartnerID}}</div>
<div class="date">{{.Date}}</div>
<div class="status">{{.Status}}</div>
<div class="divider"></div>
<div class="note">今日份的缘分已送达。同一群里每天只抽一次，明天可以重新遇见。</div>
<div class="heart">♡</div>
<div class="spacer"></div>
<div class="footer" id="ready">{{.BrandFooter}}</div>
</div>
</body>
</html>`
