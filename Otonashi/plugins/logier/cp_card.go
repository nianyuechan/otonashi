package logier

// cpCardTemplate is the self-contained offline daily CP card. Like the other
// business cards it uses inline CSS, system fonts, and no image/network
// resource: go-render blocks non data:/blob: subrequests by default. All names
// are bound through html/template, so caller and member text is escaped.
const cpCardTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<style>
{{.BrandCSS}}
*{margin:0;padding:0;box-sizing:border-box}
body{width:480px;height:640px;padding:24px;font-family:"Microsoft YaHei","PingFang SC","Noto Sans CJK SC",sans-serif;
background:linear-gradient(155deg,#2a1114 0%,#571e26 52%,#8a3240 100%);color:#fff1e9}
.card{height:100%;display:flex;flex-direction:column;position:relative;border:1px solid rgba(255,190,170,.42);
border-radius:22px;padding:24px;background:radial-gradient(circle at 18% 12%,rgba(255,190,170,.18),transparent 52%);
box-shadow:0 18px 40px rgba(0,0,0,.38);overflow:hidden;
--brand-title:#f2dce8;--brand-sub:rgba(242,220,232,.72);--brand-star-filter:brightness(1.12)}
.card::after{content:"";position:absolute;left:-46px;bottom:-46px;width:150px;height:150px;border-radius:50%;
border:1px solid rgba(255,190,170,.22)}
.header{display:flex;justify-content:space-between;align-items:baseline;font-size:12px;letter-spacing:.16em;color:#e8b6aa}
.label{margin-top:18px;font-size:13px;letter-spacing:.06em;color:#d9ada2}
.pair{display:flex;align-items:center;gap:12px;margin-top:12px}
.name{font-size:28px;font-weight:700;line-height:1.25;color:#fff7f1;word-break:break-all;max-width:168px}
.cross{font-size:22px;color:#ffc7b6;flex:0 0 auto}
.identity{margin-top:10px;font-size:13px;letter-spacing:.05em;color:#f0c1b5}
.date{margin-top:6px;font-size:12px;letter-spacing:.08em;color:#c79b90}
.status{display:inline-block;align-self:flex-start;margin-top:13px;padding:5px 12px;border-radius:999px;font-size:12px;
background:rgba(255,190,170,.14);border:1px solid rgba(255,190,170,.34);color:#ffd9cc}
.divider{height:1px;margin:20px 0;background:linear-gradient(90deg,rgba(255,190,170,.62),rgba(255,190,170,.05))}
.note{padding:14px 16px;border-left:3px solid rgba(255,190,170,.72);background:rgba(255,255,255,.05);
border-radius:0 12px 12px 0;font-size:15px;line-height:1.85;color:#ffe8df}
.heart{position:absolute;right:26px;bottom:52px;font-size:120px;line-height:1;color:rgba(255,190,170,.09);pointer-events:none}
.spacer{flex:1}
.footer{font-size:11px;letter-spacing:.12em;color:#b28a80;text-align:left}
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
