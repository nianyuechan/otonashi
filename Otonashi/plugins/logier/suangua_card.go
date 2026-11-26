package logier

// suanGuaCardTemplate is the self-contained hexagram card. Like the fortune,
// sign, and wife cards it uses only inline CSS and system fonts: go-render
// blocks every non data:/about:/blob: subrequest by default, so a remote font
// or image would turn every card into a failed render. All user-controlled
// fields are bound through html/template, which escapes nickname and question
// text before it reaches the page.
const suanGuaCardTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<style>
{{.BrandCSS}}
*{margin:0;padding:0;box-sizing:border-box}
body{width:560px;height:900px;padding:26px;font-family:"Microsoft YaHei","PingFang SC","Noto Sans CJK SC",sans-serif;
background:linear-gradient(155deg,#14161c 0%,#1f232b 52%,#2c2622 100%);color:#ece6da}
.card{height:100%;display:flex;flex-direction:column;position:relative;border:1px solid rgba(214,186,124,.42);
border-radius:18px;padding:24px 26px 20px;background:radial-gradient(circle at 86% 6%,rgba(214,186,124,.16),transparent 58%);
box-shadow:0 18px 44px rgba(0,0,0,.42);overflow:hidden;
--brand-title:#d8d5ea;--brand-sub:rgba(216,213,234,.72);--brand-star-filter:brightness(1.12)}
.card::before{content:"";position:absolute;left:-36px;bottom:-52px;width:168px;height:168px;border-radius:50%;
border:1px solid rgba(214,186,124,.22)}
.card::after{content:"卦";position:absolute;right:18px;top:64px;width:64px;height:64px;border:1px solid rgba(178,72,64,.55);
border-radius:8px;color:rgba(214,120,105,.9);font-size:30px;line-height:62px;text-align:center;transform:rotate(6deg)}
.header{display:flex;justify-content:space-between;align-items:baseline;font-size:12px;letter-spacing:.22em;color:#c9b78f}
.requester{margin-top:16px;padding-right:84px;font-size:13px;letter-spacing:.08em;color:#bfb3a0}
.requester strong{color:#f2e8d5;font-weight:600}
.question{margin-top:10px;padding:10px 14px;padding-right:84px;border-left:3px solid rgba(214,186,124,.68);background:rgba(255,255,255,.045);
border-radius:0 10px 10px 0;font-size:15px;line-height:1.7;color:#e7dcc6;word-break:break-word;overflow-wrap:anywhere}
.question-medium{font-size:14px}
.question-long{font-size:13px;line-height:1.6}
.quiet{margin-top:10px;font-size:13px;letter-spacing:.08em;color:#9d9484}
.divider{height:1px;margin:16px 0 14px;background:linear-gradient(90deg,rgba(214,186,124,.62),rgba(214,186,124,.04))}
.gua-head{display:flex;align-items:baseline;gap:12px}
.guachi{font-size:13px;letter-spacing:.12em;color:#d6ba7c}
.guaname{margin-top:6px;font-size:24px;font-weight:700;line-height:1.35;color:#fbf3e2;word-break:break-word;overflow-wrap:anywhere}
.yao{margin-top:14px;padding:12px 16px;background:rgba(10,11,14,.5);border:1px solid rgba(214,186,124,.22);
border-radius:10px;font-family:"Cascadia Mono","Consolas","Microsoft YaHei",monospace;font-size:13px;line-height:1.55;
letter-spacing:.06em;white-space:pre;color:#d9c79b;overflow:hidden}
.poetry{margin-top:12px;font-size:15px;line-height:1.8;white-space:pre-wrap;color:#e3d7bf;text-align:center}
.poetry-label{margin-top:12px;font-size:11px;letter-spacing:.28em;color:#a89877}
.description{margin-top:12px;font-size:13.5px;line-height:1.7;color:#c9c0b0;text-align:justify;word-break:break-word;overflow-wrap:anywhere}
.spacer{flex:1;min-height:8px}
.footer{display:flex;justify-content:space-between;align-items:center;margin-top:10px;font-size:11px;letter-spacing:.1em;
color:#9b907d}
.status{padding:4px 10px;border-radius:999px;border:1px solid rgba(214,186,124,.34);background:rgba(214,186,124,.1);
color:#e9d9b4}
.brand-footer{display:flex;justify-content:flex-start;align-items:center;margin-top:10px}
</style>
</head>
<body>
<div class="card">
<div class="header"><span>六 十 四 卦 · 算 一 卦</span><span>OTONASHI</span></div>
<div class="requester"><strong>{{.Requester}}</strong> 心中所念</div>
{{if .HasQuestion}}<div class="question{{if .QuestionClass}} {{.QuestionClass}}{{end}}">“{{.Question}}”</div>{{else}}<div class="quiet">未言明所问，以心起卦</div>{{end}}
<div class="divider"></div>
<div class="gua-head"><span class="guachi">{{.GuaChi}}</span></div>
<div class="guaname">{{.GuaName}}</div>
<pre class="yao">{{.GuaYao}}</pre>
<div class="poetry-label">卦 辞</div>
<pre class="poetry">{{.Poetry}}</pre>
<div class="description">{{.Description}}</div>
<div class="spacer"></div>
<div class="footer"><span class="date">{{.Date}}</span><span class="status">{{.Status}}</span></div>
<div class="brand-footer" id="ready">{{.BrandFooter}}</div>
</div>
</body>
</html>`
