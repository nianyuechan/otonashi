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
background:linear-gradient(155deg,#1B1F3B 0%,#2A2F58 52%,#3A2B5C 100%);color:#F2F1FF}
.card{height:100%;display:flex;flex-direction:column;position:relative;border:1px solid rgba(203,196,255,.40);
border-radius:22px;padding:24px;background:radial-gradient(circle at 18% 12%,rgba(235,185,219,.15),transparent 52%);
box-shadow:0 18px 40px rgba(0,0,0,.38);overflow:hidden;
--brand-title:#E4E7FF;--brand-sub:rgba(228,231,255,.72);--brand-star-filter:brightness(1.12)}
.card::after{content:"";position:absolute;left:-46px;bottom:-46px;width:150px;height:150px;border-radius:50%;
border:1px solid rgba(235,185,219,.20)}
.header{display:flex;justify-content:space-between;align-items:baseline;font-size:12px;letter-spacing:.16em;color:#B7AFE2}
.label{margin-top:18px;font-size:13px;letter-spacing:.06em;color:#B3B8DC}
.pair{display:flex;align-items:center;gap:12px;margin-top:12px}
.name{font-size:28px;font-weight:700;line-height:1.25;color:#F8F7FF;word-break:break-all;max-width:168px}
.cross{font-size:22px;color:#F0B9D8;flex:0 0 auto}
.identity{margin-top:10px;font-size:13px;letter-spacing:.05em;color:#DCD0F5}
.date{margin-top:6px;font-size:12px;letter-spacing:.08em;color:#9AA1C6}
.status{display:inline-block;align-self:flex-start;margin-top:13px;padding:5px 12px;border-radius:999px;font-size:12px;
background:rgba(203,196,255,.14);border:1px solid rgba(203,196,255,.32);color:#EAE4FF}
.divider{height:1px;margin:20px 0;background:linear-gradient(90deg,rgba(203,196,255,.55),rgba(203,196,255,.05))}
.note{padding:14px 16px;border-left:3px solid rgba(235,185,219,.62);background:rgba(255,255,255,.05);
border-radius:0 12px 12px 0;font-size:15px;line-height:1.85;color:#F1E9FF}
.heart{position:absolute;right:26px;bottom:52px;font-size:120px;line-height:1;color:rgba(235,185,219,.09);pointer-events:none}
.spacer{flex:1}
.footer{font-size:11px;letter-spacing:.12em;color:#8E95BC;text-align:left}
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
