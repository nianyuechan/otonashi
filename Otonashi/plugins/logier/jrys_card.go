package logier

// fortuneCardTemplate is the journal-style fortune card used by logier.jrys.
// It is self-contained: inline CSS, system fonts, an inline corner SVG and one
// JPEG data URI for the starry hero. go-render blocks every non data:/about:/
// blob: subrequest, so no external font, image or script is allowed. All fields
// are bound through html/template, which escapes the sender name.
const fortuneCardTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<style>
{{.DesignCSS}}
.paper{display:flex;flex-direction:column}
.hero-banner{margin-top:14px;height:354px}
.hero-banner img{height:100%}
.hero-banner .hero-tint{background:
radial-gradient(circle at 12% 18%,rgba(220,227,255,.62) 0 1px,transparent 2px),
radial-gradient(circle at 26% 34%,rgba(220,227,255,.46) 0 1px,transparent 2px),
radial-gradient(circle at 82% 20%,rgba(220,227,255,.55) 0 1px,transparent 2px),
radial-gradient(circle at 92% 58%,rgba(220,227,255,.42) 0 1px,transparent 2px),
linear-gradient(180deg,rgba(10,12,26,.22) 0%,rgba(10,12,26,.48) 62%,rgba(10,12,26,.68) 100%)}
.hero-caption{position:relative;z-index:2}
.card-header{padding:0 14px}
.identity{display:flex;align-items:center;justify-content:space-between;gap:12px;margin-top:16px}
.name{flex:1;min-width:0;font-size:23px;line-height:1.25;font-weight:700;color:var(--ink);word-break:break-all;overflow-wrap:anywhere}
.status{flex:0 0 auto;max-width:280px;padding:6px 12px;border-radius:999px;background:var(--accent-soft);
border:1px solid var(--accent-line);color:var(--accent-ink);font-size:11.5px;line-height:1.45;text-align:center;word-break:break-all}
.fortune-stats{margin-top:14px;grid-template-columns:1fr 1fr}
.fortune-stats .stat-card{display:flex;flex-direction:column;justify-content:space-between}
.level{font-size:31px;line-height:1.1;font-weight:760;letter-spacing:.08em;color:var(--accent-ink);white-space:nowrap}
.stars{font-size:22px;line-height:1.2;letter-spacing:.12em;color:var(--accent);white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.luck-row{display:grid;grid-template-columns:1fr 1fr;gap:10px;margin-top:14px}
.luck-pill{display:flex;align-items:center;gap:8px;min-height:46px;padding:8px 13px;white-space:normal;
border-radius:14px;background:var(--stat-bg);border:1px solid var(--line)}
.luck-pill .tag{flex:0 0 26px;width:26px;height:26px;border-radius:50%;display:flex;align-items:center;justify-content:center;
background:var(--accent-soft);color:var(--accent-ink);font-size:12px;font-weight:700;border:1px solid var(--accent-line)}
.luck-pill .value{flex:1;min-width:0;font-size:12.5px;line-height:1.55;color:var(--ink);word-break:break-all}
.verse-note{margin-top:14px;padding-top:14px;padding-bottom:16px}
.verse{font-size:14.5px;line-height:1.8;color:var(--ink);word-break:break-all;overflow-wrap:anywhere}
.verse-caption{margin-top:8px;font-size:10px;letter-spacing:.16em;color:var(--muted)}
.date{font-size:11px;letter-spacing:.1em;color:var(--muted);white-space:nowrap}
.card-footer{margin-top:auto;padding-left:14px;padding-right:14px}
#ready{}
</style>
</head>
<body>
<main id="ready" class="card {{.ThemeClass}}">
  <section class="paper">
    {{.Corners}}
    <header class="card-header">
      <span class="source-badge"><span class="dot"></span>今日运势 · LOGIER</span>
      <div class="date">{{.Date}}</div>
    </header>
    <section class="hero-banner">
      {{if .Illustration}}<img src="{{.Illustration}}" alt="星夜主视觉">{{end}}
      <div class="hero-tint"></div>
      <div class="hero-caption"><span class="pill">星轨已展开 · 静候签文</span></div>
    </section>
    <div class="identity">
      <div class="name">{{.Name}}</div>
      <div class="status">{{.Status}}</div>
    </div>
    <div class="stat-grid fortune-stats">
      <div class="stat-card"><div class="level">{{.Level}}</div><span class="stat-label">今日运势</span></div>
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
</main>
</body>
</html>`
