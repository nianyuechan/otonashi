package logier

// Shared by the two night readings. The optional rainbow palette stays independent.
const nightReadingCSS = `
.card:not(.rainbow){
  --brand-title:#E3F4FF;--brand-sub:#B8CBEB;
  background:
    radial-gradient(circle at 84% 10%,rgba(130,192,255,.18),transparent 39%),
    radial-gradient(ellipse at 8% 82%,rgba(148,166,255,.14),transparent 50%),
    linear-gradient(158deg,rgba(24,44,83,.78),rgba(11,19,44,.90));
  border:1px solid rgba(182,218,255,.38);
  box-shadow:0 18px 44px rgba(2,10,32,.38),inset 0 1px 0 rgba(236,247,255,.26);
  -webkit-backdrop-filter:blur(18px) saturate(1.22);backdrop-filter:blur(18px) saturate(1.22)
}
.card:not(.rainbow) .question,.card:not(.rainbow) .reading-note,.card .yao{
  background:linear-gradient(180deg,#8FD3FF,#8CA8FF) left center/3px calc(100% - 20px) no-repeat,rgba(214,234,255,.09);
  box-shadow:inset 0 0 0 1px rgba(182,218,255,.24);border-color:transparent;border-radius:12px
}
.card:not(.rainbow) .spacer{
  background:radial-gradient(circle at center,#DAEFFF 1px,rgba(143,211,255,.42) 2px,transparent 6px),
    linear-gradient(90deg,transparent,rgba(143,211,255,.4),transparent) center/42% 1px no-repeat
}
.card:not(.rainbow) .badge,.card .status{
  color:#E3F4FF;border-color:rgba(182,218,255,.32);background:rgba(214,234,255,.09);
  box-shadow:inset 0 1px 0 rgba(236,247,255,.20)
}
`

// tarotCardTemplate is a self-contained offline page: system fonts only,
// inline CSS only, no remote image/script/font, a fixed viewport height derived
// from each description, and #ready as the render gate. Descriptions use
// pre-wrap and are never clamped or clipped by the template itself. The same
// template serves single, three-card pages and the rainbow major-arcana card;
// only the header, hue and reading note differ.
const tarotCardTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=640, initial-scale=1">
<title>离线塔罗</title>
<style>
  {{.BrandCSS}}
  * { margin: 0; padding: 0; box-sizing: border-box; }
  html, body { width: 640px; }
  body {
    height: {{.Height}}px;
    padding: 22px;
    font-family: "Microsoft YaHei", "PingFang SC", "Noto Sans CJK SC", "Source Han Sans SC", sans-serif;
    background: #0E1124;
    color: #EBEEFF;
  }
  .card {
    position: relative;
    height: 100%;
    padding: 28px 32px 24px;
    display: flex;
    flex-direction: column;
    border: 1px solid transparent;
    border-radius: 18px;
    overflow: visible;
    box-shadow: 0 18px 48px rgba(0, 0, 0, .45);
    --brand-title:#d3daf8;--brand-sub:rgba(211,218,248,.74);--brand-star-filter:brightness(1.14) drop-shadow(0 0 6px rgba(181,188,240,.28));
  }
  .card::before {
    content: "";
    position: absolute;
    inset: 8px;
    border: 1px solid rgba(198, 206, 255, .14);
    border-radius: 12px;
    pointer-events: none;
  }
  .watermark {
    position: absolute;
    right: 20px;
    top: 12px;
    font-size: 144px;
    line-height: 1;
    font-weight: 700;
    color: rgba(198, 206, 255, .07);
    letter-spacing: -.04em;
    pointer-events: none;
    user-select: none;
  }
  .header {
    display: flex;
    justify-content: space-between;
    gap: 16px;
    flex-shrink: 0;
    font-size: 10px;
    letter-spacing: .22em;
    color: #9BA4CC;
  }
  .eyebrow {
    margin-top: 30px;
    flex-shrink: 0;
    font-size: 11px;
    letter-spacing: .24em;
    color: #C6CEFF;
  }
  .title {
    margin-top: 9px;
    flex-shrink: 0;
    font-size: 40px;
    line-height: 1.2;
    font-weight: 700;
    letter-spacing: .05em;
    color: #F4F6FF;
  }
  .name-en {
    margin-top: 5px;
    flex-shrink: 0;
    font-size: 12px;
    letter-spacing: .12em;
    color: #9AA1C8;
    text-transform: uppercase;
  }
  .badge-row {
    margin-top: 17px;
    flex-shrink: 0;
  }
  .badge {
    display: inline-block;
    padding: 5px 14px;
    border: 1px solid rgba(198, 206, 255, .52);
    border-radius: 999px;
    background: rgba(198, 206, 255, .12);
    font-size: 12px;
    letter-spacing: .2em;
    color: #DCE3FF;
  }
  .section {
    margin-top: 22px;
    flex-shrink: 0;
  }
  .label {
    font-size: 10px;
    letter-spacing: .28em;
    color: #C6CEFF;
  }
  .meaning {
    margin-top: 7px;
    font-size: 16px;
    line-height: 1.75;
    color: #E8EBFF;
    white-space: pre-wrap;
    word-break: break-word;
    overflow-wrap: anywhere;
  }
  .description {
    margin-top: 7px;
    font-size: 13px;
    line-height: 1.95;
    color: #C9D0EA;
    white-space: pre-wrap;
    word-break: break-word;
    overflow-wrap: anywhere;
  }
  .question {
    margin-top: 20px;
    padding: 13px 16px 12px;
    flex-shrink: 0;
    border-left: 2px solid rgba(198, 206, 255, .48);
    border-radius: 0 10px 10px 0;
    background: rgba(255, 255, 255, .045);
  }
  .question-text {
    margin-top: 7px;
    font-size: 12px;
    line-height: 1.7;
    color: #D5DBF2;
    white-space: pre-wrap;
    word-break: break-word;
    overflow-wrap: anywhere;
  }
  .question-note {
    margin-top: 6px;
    font-size: 10px;
    line-height: 1.6;
    color: #8F97BD;
  }
  .reading-note {
    margin-top: 18px;
    padding: 10px 12px;
    flex-shrink: 0;
    border: 1px dashed rgba(198, 206, 255, .26);
    border-radius: 8px;
    font-size: 10px;
    line-height: 1.75;
    color: #B3BBDB;
  }
  .spacer { flex: 1; min-height: 14px; }
  .notice {
    padding-top: 10px;
    flex-shrink: 0;
    border-top: 1px solid rgba(198, 206, 255, .16);
    font-size: 9.5px;
    line-height: 1.65;
    color: #8A92B8;
  }
  .footer {
    margin-top: 8px;
    flex-shrink: 0;
    display: flex;
    justify-content: flex-start;
    font-size: 9px;
    letter-spacing: .2em;
    color: #7C84A8;
  }
  ` + nightReadingCSS + `
  .card:not(.rainbow)::before { border-color:rgba(182,218,255,.14); }
  .card:not(.rainbow) .watermark { color:rgba(160,221,255,.12); }
  .card:not(.rainbow) .title { color:#F2F7FF; text-shadow:0 0 20px rgba(143,211,255,.28); }
  .card:not(.rainbow) .eyebrow, .card:not(.rainbow) .label { color:#9EDCFF; }
  .card:not(.rainbow) .header, .card:not(.rainbow) .name-en, .card:not(.rainbow) .notice,
  .card:not(.rainbow) .question-note { color:#B8CBEB; }
  .card:not(.rainbow) .description, .card:not(.rainbow) .reading-note { color:#D9E9FF; }
  .card:not(.rainbow) .meaning, .card:not(.rainbow) .question-text { color:#F2F7FF; }
  .card.rainbow {
    background: linear-gradient(158deg, hsl(var(--hue), 30%, 9%) 0%, hsl(var(--hue), 34%, 19%) 46%, hsl(var(--hue), 26%, 13%) 100%);
    border-color: hsla(var(--hue), 55%, 62%, .52);
  }
  .card.rainbow::before { border-color: hsla(var(--hue), 55%, 62%, .16); }
  .card.rainbow .watermark { color: hsla(var(--hue), 60%, 65%, .10); }
  .card.rainbow .header, .card.rainbow .footer { color: hsl(var(--hue), 18%, 72%); }
  .card.rainbow .eyebrow, .card.rainbow .label { color: hsl(var(--hue), 55%, 72%); }
  .card.rainbow .badge {
    border-color: hsla(var(--hue), 60%, 66%, .6);
    background: hsla(var(--hue), 60%, 66%, .13);
    color: hsl(var(--hue), 70%, 84%);
  }
  .card.rainbow .notice {
    border-top-color: hsla(var(--hue), 50%, 60%, .22);
    color: hsl(var(--hue), 16%, 66%);
  }
</style>
</head>
<body>
  <div class="card{{if .Rainbow}} rainbow{{end}}" id="ready"{{if .Rainbow}} style="--hue: {{.Hue}}"{{end}}>
    <span class="watermark">{{.Number}}</span>
    <div class="header"><span>{{.Header}}</span><span>{{.HeaderRight}}</span></div>
    <div class="eyebrow">第 {{.Number}} 位 · {{.Suit}} · {{.PageLabel}}</div>
    <div class="title">{{.NameCN}}</div>
    <div class="name-en">{{.NameEN}}</div>
    <div class="badge-row"><span class="badge">{{.Orientation}}</span></div>
    <div class="section">
      <div class="label">牌义</div>
      <div class="meaning">{{.Meaning}}</div>
    </div>
    <div class="section">
      <div class="label">解读</div>
      <div class="description">{{.Description}}</div>
    </div>
    {{if .HasQuestion}}<div class="question">
      <div class="label">问题摘要</div>
      <div class="question-text">“{{.Question}}”</div>
      <div class="question-note">仅作展示，不据此生成个性化解读。</div>
    </div>{{end}}
    {{if .ReadingNote}}<div class="reading-note">{{.ReadingNote}}</div>{{end}}
    <div class="spacer"></div>
    <div class="notice">{{.Notice}}</div>
    <div class="footer">{{.BrandFooter}}</div>
  </div>
</body>
</html>`
