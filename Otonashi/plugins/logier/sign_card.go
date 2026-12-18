package logier

// signCardTemplate is the full-bleed check-in poster. The paper carries the
// illustration from edge to edge; the upper clear band shows the subject and
// the lower frosted ice-porcelain panel carries the profile, three equal stat
// cells, the daily quote and the single watermark footer. A wide picture is
// reused through one CSS custom property for its blurred backing and complete
// feathered foreground, so the encoded bytes appear only once in the HTML.
// The ice-blue palette is scoped to this poster. All assets are inline.

import (
	"strings"
)

const signCardTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<style>
{{.DesignCSS}}
{{.Poster.CSS}}
body{--page-bg:#F5F9FF;--page-decor:linear-gradient(158deg,#F5F9FF 0%,#EBF3FF 52%,#E5EEFF 100%);--shadow:0 16px 42px rgba(58,111,216,.14)}
.paper{display:flex;flex-direction:column;padding:0;overflow:hidden;
--ink:#1E2C4C;--muted:#475E85;--accent:#3A6FD8;--accent-2:#5A8BFF;--accent-ink:#2759B8;
--accent-soft:rgba(90,139,255,.14);--accent-line:rgba(91,143,227,.36);--line:rgba(92,138,211,.25);
--brand-title:#37588E;--brand-sub:#526C93;
background-color:#F5F9FF;background-image:
radial-gradient(circle at 70% 30%,rgba(255,255,255,.98) 0 1.6px,transparent 3px),
radial-gradient(circle at 78% 22%,rgba(112,165,238,.75) 0 1.2px,transparent 2.4px),
radial-gradient(circle at 62% 40%,rgba(255,255,255,.88) 0 1.3px,transparent 2.6px),
radial-gradient(circle at 84% 42%,rgba(150,219,255,.82) 0 1.4px,transparent 2.8px),
radial-gradient(circle at 56% 20%,rgba(112,165,238,.55) 0 1px,transparent 2px),
radial-gradient(circle at 72% 32%,transparent 0 86px,rgba(112,165,238,.20) 87px 88px,transparent 89px),
radial-gradient(circle at 72% 32%,rgba(182,218,255,.18),transparent 36%),
radial-gradient(ellipse at 10% 0%,rgba(182,218,255,.62),transparent 48%),
radial-gradient(ellipse at 94% 12%,rgba(150,219,255,.48),transparent 42%),
linear-gradient(158deg,#F5F9FF 0%,#EBF3FF 52%,#E5EEFF 100%);
background-repeat:no-repeat;background-size:cover;background-position:center;
backdrop-filter:none;-webkit-backdrop-filter:none}
.paper::before{display:none}
.poster-bg,.poster-fg,.poster-veil{position:absolute;pointer-events:none}
.poster-bg{inset:0;z-index:0;background-image:var(--poster);background-repeat:no-repeat;
background-size:cover;background-position:center top;filter:saturate(.98) brightness(1.02)}
.poster--portrait .poster-bg{transform:scale(1.01)}
.poster--wide .poster-bg{filter:blur(24px) saturate(.90) brightness(1.06);transform:scale(1.12);opacity:.80}
.poster-fg{display:none}
.poster--wide .poster-fg{display:block;left:0;right:0;top:0;z-index:1;
background-image:var(--poster);background-repeat:no-repeat;background-size:contain;background-position:center top;
-webkit-mask-image:linear-gradient(180deg,#000 0%,#000 72%,rgba(0,0,0,.62) 88%,transparent 100%);
mask-image:linear-gradient(180deg,#000 0%,#000 72%,rgba(0,0,0,.62) 88%,transparent 100%)}
.poster-veil{inset:0;z-index:2;background:linear-gradient(180deg,
rgba(244,249,255,0) 0%,rgba(244,249,255,0) 62%,rgba(244,249,255,.03) 70%,rgba(244,249,255,.10) 82%,rgba(244,249,255,.26) 94%,rgba(244,249,255,.40) 100%)}
.poster-head{position:absolute;left:0;right:0;top:0;z-index:6;display:flex;align-items:center;justify-content:space-between;
gap:12px;padding:18px 50px 26px;background:linear-gradient(180deg,rgba(244,249,255,.88) 0%,rgba(244,249,255,.40) 58%,rgba(244,249,255,0) 100%)}
.poster-head .source-badge{background:rgba(244,249,255,.72);border-color:rgba(132,178,246,.52);color:var(--accent-ink);
box-shadow:0 8px 20px rgba(53,99,166,.13),inset 0 1px 0 #FFF;
-webkit-backdrop-filter:blur(10px);backdrop-filter:blur(10px)}
.poster-head .source-badge .dot{background:#3A6FD8;box-shadow:0 0 0 3px rgba(90,139,255,.16),0 0 9px #8FD3FF}
.date-text{font-size:11px;letter-spacing:.10em;color:#243F6C;white-space:nowrap;text-shadow:0 1px 8px rgba(255,255,255,.75)}
.poster-stage{flex:1 1 auto;min-height:458px;position:relative;z-index:3}
.poster-panel{position:relative;z-index:4;flex:0 0 auto;display:flex;flex-direction:column;
margin:0 14px 14px;padding:24px 20px 14px;border-radius:26px;overflow:visible;
border:1px solid rgba(255,255,255,.72);
background:linear-gradient(165deg,rgba(244,249,255,.52),rgba(232,243,255,.64));
-webkit-backdrop-filter:blur(20px) saturate(1.28);backdrop-filter:blur(20px) saturate(1.28);
box-shadow:0 20px 46px rgba(44,83,151,.22),inset 0 1px 0 rgba(255,255,255,.96)}
.poster-status{position:absolute;top:-15px;left:20px;z-index:5;display:inline-flex;align-items:center;
padding:6px 14px;border-radius:999px;background:rgba(245,250,255,.92);border:1px solid var(--accent-line);
color:var(--accent-ink);font-size:11.5px;line-height:1.45;letter-spacing:.04em;white-space:nowrap;
box-shadow:0 8px 20px rgba(51,106,186,.16),inset 0 1px 0 #FFF}
#content{display:flex;flex-direction:column;flex:0 0 auto;min-height:0}
.profile-row{display:flex;align-items:center;gap:14px;min-height:78px}
.avatar{width:58px;height:58px;border-radius:50%;flex:0 0 58px;display:flex;align-items:center;justify-content:center;
background:linear-gradient(135deg,var(--accent),var(--accent-2));color:#fff;font-size:23px;font-weight:700;
box-shadow:0 0 0 3px var(--accent-soft),0 8px 18px rgba(46,97,179,.16)}
img.avatar{display:block;object-fit:cover;box-shadow:0 0 0 3px var(--accent-soft)}
.user-info{flex:1;min-width:0}
.user-name-line{display:flex;align-items:baseline;flex-wrap:wrap;gap:8px}
.user-name-line .greeting{font-size:20px;line-height:1.25;font-weight:700;color:var(--accent-ink)}
.user-name-line .name{font-size:18px;line-height:1.25;font-weight:700;color:var(--ink);word-break:break-all;overflow-wrap:anywhere}
.sign-line{display:block;margin-top:7px;font-size:13px;line-height:1.45;color:var(--muted);word-break:break-all}
.profile-meta{display:flex;align-items:center;gap:7px;margin-top:8px;flex-wrap:wrap}
.profile-meta .pill{background:rgba(255,255,255,.52);border-color:var(--line);color:var(--ink)}
.profile-meta .pill--accent{background:var(--accent-soft);border-color:var(--accent-line);color:var(--accent-ink)}
.stats{margin-top:16px;grid-template-columns:repeat(3,minmax(0,1fr));gap:10px}
.stats .stat-card{min-height:72px;padding:13px 12px;text-align:center;background:rgba(255,255,255,.48);border-color:var(--line);box-shadow:inset 0 1px 0 rgba(255,255,255,.84)}
.stats .stat-card:first-child .stat-value{color:var(--accent-ink)}
/* Allow font ascenders and descenders to clear the ellipsis clip without changing row height. */
.stat-card .stat-value{font-size:20px;line-height:1.42;margin-block:-3px;text-align:center}
.stat-card .stat-label{text-align:center}
.note{margin-top:16px;display:block;padding:14px 18px 14px 20px;
background:rgba(255,255,255,.48);border-color:var(--line)}
.quote{font-size:15px;line-height:1.65;color:var(--ink);word-break:break-all;overflow-wrap:anywhere}
.quote-long{font-size:13px;line-height:1.55}
.card-footer{flex:0 0 auto;margin-top:16px;padding:12px 2px 0;border-top:1px solid var(--line)}
#ready{}
</style>
</head>
<body>
<main id="ready" class="card {{.ThemeClass}}">
  <section class="paper poster {{.Poster.Class}}">
    {{if .Poster.URL}}
    <div class="poster-bg" aria-hidden="true"></div>
    <div class="poster-fg" style="height:{{.Poster.ArtHeight}}px" aria-hidden="true"></div>
    <div class="poster-veil" aria-hidden="true"></div>
    {{end}}
    <header class="poster-head">
      <span class="source-badge"><span class="dot"></span>每日签到 · LOGIER</span>
      <div class="date-text">{{.Date}}</div>
    </header>
    <div class="poster-stage" aria-hidden="true"></div>
    <section class="poster-panel">
      <span class="poster-status">{{.Status}}</span>
      <div id="content">
        <div class="profile-row">
          {{if .AvatarImage}}<img class="avatar" src="{{.AvatarImage}}" alt="">{{else}}<div class="avatar">{{.Avatar}}</div>{{end}}
          <div class="user-info">
            <div class="user-name-line"><span class="greeting">{{.Greeting}}！</span><span class="name">{{.Name}}</span></div>
            <div class="sign-line">{{.SignLine}}</div>
            <div class="profile-meta"><span class="pill pill--accent">好感度 {{.Favor}}</span>{{if .ShowRank}}<span class="pill">群排名 · 第 {{.Rank}} 位</span>{{end}}</div>
          </div>
        </div>
        <div class="stat-grid stats">
          <div class="stat-card"><span class="stat-value">{{.GainStat}}</span><span class="stat-label">今日收获</span></div>
          <div class="stat-card"><span class="stat-value">{{.Favor}}</span><span class="stat-label">累计好感</span></div>
          <div class="stat-card"><span class="stat-value">{{.Days}} 天</span><span class="stat-label">签到天数</span></div>
        </div>
        <section class="note-box note">
          <span class="note-mark">“</span>
          {{if .LongQuote}}<div class="quote quote-long">{{.Quote}}</div>{{else}}<div class="quote">{{.Quote}}</div>{{end}}
        </section>
      </div>
      <footer class="card-footer">
        {{.BrandFooter}}
      </footer>
    </section>
  </section>
</main>
</body>
</html>`

// Avatar returns a deterministic local placeholder when no validated remote
// avatar is enabled or available. The browser never receives a remote avatar
// URL, so go-render's default egress policy remains unchanged.
func (data signCardData) Avatar() string {
	name := strings.TrimSpace(data.Name)
	if name == "" {
		return "音"
	}
	for _, r := range name {
		return strings.ToUpper(string(r))
	}
	return "音"
}
