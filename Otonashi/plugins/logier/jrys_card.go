package logier

// fortuneCardTemplate is the full-bleed fortune poster used by logier.jrys.
// The illustration is the paper itself: the upper clear band keeps the subject
// visible, while a frosted midnight panel carries every text field. A wide
// picture is repeated only through one CSS custom property, so the blurred
// backing and the complete feathered foreground share the same encoded bytes.
// go-render blocks every non data:/about:/blob: subrequest; no external font,
// image or script is allowed. All fields are bound through html/template.
const fortuneCardTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<style>
{{.DesignCSS}}
{{.Poster.CSS}}
.paper{display:flex;flex-direction:column;padding:0;overflow:hidden;
background-color:#13162B;background-image:
radial-gradient(circle at 64% 28%,rgba(238,241,255,.90) 0 1.4px,transparent 2.8px),
radial-gradient(circle at 30% 34%,rgba(238,241,255,.55) 0 1.1px,transparent 2.2px),
radial-gradient(circle at 82% 22%,rgba(196,184,250,.70) 0 1.4px,transparent 2.8px),
radial-gradient(circle at 24% 50%,rgba(148,166,255,.60) 0 1.2px,transparent 2.4px),
radial-gradient(circle at 74% 46%,rgba(238,241,255,.46) 0 1px,transparent 2px),
radial-gradient(circle at 48% 16%,rgba(238,241,255,.42) 0 1px,transparent 2px),
radial-gradient(circle at 64% 28%,transparent 0 105px,rgba(196,184,250,.16) 106px 107px,transparent 108px),
radial-gradient(circle at 64% 28%,rgba(148,166,255,.13),transparent 36%),
radial-gradient(ellipse at 12% 92%,rgba(196,184,250,.18),transparent 48%),
linear-gradient(158deg,#13162B 0%,#1A1E3A 54%,#20254A 100%);
background-repeat:no-repeat;background-size:cover;background-position:center;
backdrop-filter:none;-webkit-backdrop-filter:none}
.paper::before{display:none}
.poster-bg,.poster-fg,.poster-veil{position:absolute;pointer-events:none}
.poster-bg{inset:0;z-index:0;background-image:var(--poster);background-repeat:no-repeat;
background-size:cover;background-position:center top;filter:saturate(.96) brightness(.92)}
.poster--portrait .poster-bg{transform:scale(1.01)}
.poster--wide .poster-bg{filter:blur(24px) saturate(.90) brightness(.72);transform:scale(1.12);opacity:.82}
.poster-fg{display:none}
.poster--wide .poster-fg{display:block;left:0;right:0;top:0;z-index:1;
background-image:var(--poster);background-repeat:no-repeat;background-size:contain;background-position:center top;
-webkit-mask-image:linear-gradient(180deg,#000 0%,#000 72%,rgba(0,0,0,.62) 88%,transparent 100%);
mask-image:linear-gradient(180deg,#000 0%,#000 72%,rgba(0,0,0,.62) 88%,transparent 100%)}
.poster-veil{inset:0;z-index:2;background:linear-gradient(180deg,
rgba(8,10,24,0) 0%,rgba(8,10,24,0) 56%,rgba(8,10,24,.02) 66%,rgba(8,10,24,.16) 78%,rgba(8,10,24,.52) 90%,rgba(8,10,24,.72) 100%)}
.journal-corner{z-index:7;opacity:.76;filter:drop-shadow(0 1px 4px rgba(0,0,0,.45))}
.poster-head{position:absolute;left:0;right:0;top:0;z-index:6;display:flex;align-items:center;justify-content:space-between;
gap:12px;padding:18px 50px 26px;background:linear-gradient(180deg,rgba(6,8,20,.74) 0%,rgba(6,8,20,.34) 58%,rgba(6,8,20,0) 100%)}
.poster-head .source-badge{background:rgba(12,15,34,.62);border-color:rgba(204,214,255,.34);color:#EEF1FF;
box-shadow:0 8px 20px rgba(0,0,0,.28);backdrop-filter:none;-webkit-backdrop-filter:none}
.date{font-size:11px;letter-spacing:.10em;color:#E9ECFF;white-space:nowrap;text-shadow:0 1px 8px rgba(0,0,0,.62)}
.poster-stage{flex:1 1 auto;min-height:458px;position:relative;z-index:3}
.poster-panel{position:relative;z-index:4;flex:0 0 auto;display:flex;flex-direction:column;
margin:0 14px 14px;padding:20px 20px 14px;border-radius:26px;overflow:hidden;
border:1px solid rgba(148,166,255,.34);
background:linear-gradient(180deg,rgba(30,35,66,.90) 0%,rgba(19,23,48,.93) 54%,rgba(14,17,36,.95) 100%);
box-shadow:0 24px 54px rgba(0,0,0,.46),inset 0 1px 0 rgba(255,255,255,.10),inset 0 0 0 1px rgba(255,255,255,.018)}
.identity{display:grid;grid-template-columns:minmax(0,1fr) auto;align-items:center;gap:12px;min-height:42px}
.name{flex:1;min-width:0;font-size:26px;line-height:1.22;font-weight:760;color:var(--ink);
word-break:break-all;overflow-wrap:anywhere;text-shadow:0 1px 10px rgba(0,0,0,.24)}
.status{flex:0 0 auto;max-width:250px;padding:7px 12px;border-radius:999px;background:rgba(148,166,255,.14);
border:1px solid rgba(148,166,255,.40);color:#DCE2FF;font-size:11.5px;line-height:1.45;text-align:center;word-break:break-all}
.fortune-stats{margin-top:18px;grid-template-columns:1fr 1fr;gap:12px}
.fortune-stats .stat-card{min-height:84px;padding:15px 16px;display:flex;flex-direction:column;justify-content:space-between;
background:rgba(255,255,255,.065);border-color:rgba(148,166,255,.24)}
.fortune-stats .stat-card:first-child{justify-content:center}
.fortune-stats .stat-card:last-child{justify-content:center}
.level{font-size:34px;line-height:1.05;font-weight:780;letter-spacing:.08em;color:var(--accent-ink);white-space:nowrap}
.stars{font-size:22px;line-height:1.25;letter-spacing:.12em;color:var(--accent);white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.luck-row{display:grid;grid-template-columns:1fr 1fr;gap:12px;margin-top:14px}
.luck-pill{display:flex;align-items:center;gap:8px;min-height:48px;padding:9px 14px;white-space:normal;
border-radius:15px;background:rgba(255,255,255,.055);border:1px solid rgba(148,166,255,.24)}
.luck-pill .tag{flex:0 0 28px;width:28px;height:28px;border-radius:50%;display:flex;align-items:center;justify-content:center;
background:rgba(148,166,255,.16);color:var(--accent-ink);font-size:12px;font-weight:700;border:1px solid rgba(148,166,255,.40)}
.luck-pill .value{flex:1;min-width:0;font-size:12.5px;line-height:1.55;color:var(--ink);word-break:break-all}
.verse-note{margin-top:16px;padding:14px 18px 14px 20px;
background:rgba(255,255,255,.045);border-color:rgba(148,166,255,.24)}
.verse{font-size:15px;line-height:1.85;color:var(--ink);word-break:break-all;overflow-wrap:anywhere}
.verse-caption{margin-top:10px;font-size:10px;letter-spacing:.16em;color:var(--muted)}
.card-footer{flex:0 0 auto;margin-top:16px;padding:12px 2px 0;border-top:1px solid var(--line)}
#ready{}
</style>
</head>
<body>
<main id="ready" class="card {{.ThemeClass}}">
  <section class="paper poster {{.Poster.Class}}">
    {{.Corners}}
    {{if .Poster.URL}}
    <div class="poster-bg" aria-hidden="true"></div>
    <div class="poster-fg" style="height:{{.Poster.ArtHeight}}px" aria-hidden="true"></div>
    <div class="poster-veil" aria-hidden="true"></div>
    {{end}}
    <header class="poster-head">
      <span class="source-badge"><span class="dot"></span>今日运势 · LOGIER</span>
      <div class="date">{{.Date}}</div>
    </header>
    <div class="poster-stage" aria-hidden="true"></div>
    <section class="poster-panel">
      <div class="identity">
        <div class="name">{{.Name}}</div>
        <div class="status">{{.Status}}</div>
      </div>
      <div class="stat-grid fortune-stats">
        <div class="stat-card"><div class="level">{{.Level}}</div></div>
        <div class="stat-card"><div class="stars">{{.Stars}}</div><span class="stat-label">幸运星级</span></div>
      </div>
      <div class="luck-row">
        <div class="luck-pill"><span class="tag">宜</span><span class="value">{{.Good}}</span></div>
        <div class="luck-pill"><span class="tag">忌</span><span class="value">{{.Bad}}</span></div>
      </div>
      <section class="note-box verse-note">
        <span class="note-mark">“</span>
        <div class="verse">{{.Verse}}</div>
        <div class="verse-caption">诚则灵 · 仅供娱乐</div>
      </section>
      <footer class="card-footer">
        {{.BrandFooter}}
      </footer>
    </section>
  </section>
</main>
</body>
</html>`
