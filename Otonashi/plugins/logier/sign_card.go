package logier

// signCardTemplate is the full-bleed check-in poster. The paper carries the
// illustration from edge to edge; the upper clear band shows the subject and
// the lower frosted ice-porcelain panel carries the profile, three equal stat
// cells, the daily quote and the single watermark footer. A wide picture is
// reused through one CSS custom property for its blurred backing and complete
// feathered foreground, so the encoded bytes appear only once in the HTML.
// Every color comes from pluginkit's theme variables and every asset is inline.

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
.paper{display:flex;flex-direction:column;padding:0;overflow:hidden;
background-color:#F6F5FF;background-image:
radial-gradient(circle at 70% 30%,rgba(255,255,255,.98) 0 1.6px,transparent 3px),
radial-gradient(circle at 78% 22%,rgba(190,178,230,.75) 0 1.2px,transparent 2.4px),
radial-gradient(circle at 62% 40%,rgba(255,255,255,.88) 0 1.3px,transparent 2.6px),
radial-gradient(circle at 84% 42%,rgba(240,214,236,.82) 0 1.4px,transparent 2.8px),
radial-gradient(circle at 56% 20%,rgba(190,178,230,.55) 0 1px,transparent 2px),
radial-gradient(circle at 72% 32%,transparent 0 86px,rgba(190,178,230,.20) 87px 88px,transparent 89px),
radial-gradient(circle at 72% 32%,rgba(214,206,255,.18),transparent 36%),
radial-gradient(ellipse at 10% 0%,rgba(214,206,255,.62),transparent 48%),
radial-gradient(ellipse at 94% 12%,rgba(240,214,236,.48),transparent 42%),
linear-gradient(158deg,#FBFAFF 0%,#F4F2FF 52%,#FBF1F7 100%);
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
rgba(252,250,255,0) 0%,rgba(252,250,255,0) 38%,rgba(252,250,255,.10) 50%,rgba(252,250,255,.42) 65%,rgba(252,250,255,.72) 100%)}
.journal-corner{z-index:7;opacity:.78;filter:drop-shadow(0 0 3px rgba(255,255,255,.62)) drop-shadow(0 1px 2px rgba(65,50,110,.24))}
.poster-head{position:absolute;left:0;right:0;top:0;z-index:6;display:flex;align-items:center;justify-content:space-between;
gap:12px;padding:18px 50px 26px;background:linear-gradient(180deg,rgba(252,251,255,.88) 0%,rgba(252,251,255,.40) 58%,rgba(252,251,255,0) 100%)}
.poster-head .source-badge{background:rgba(255,253,255,.84);border-color:rgba(160,146,220,.34);color:#4F5EC7;
box-shadow:0 8px 20px rgba(90,74,130,.13);backdrop-filter:none;-webkit-backdrop-filter:none}
.date-text{font-size:11px;letter-spacing:.10em;color:#4B5075;white-space:nowrap;text-shadow:0 1px 8px rgba(255,255,255,.75)}
.poster-stage{flex:0 0 458px;min-height:458px;position:relative;z-index:3}
.poster-panel{position:relative;z-index:4;flex:1 1 520px;min-height:520px;display:flex;flex-direction:column;
margin:0 14px 14px;padding:24px 20px 14px;border-radius:26px;overflow:visible;
border:1px solid rgba(179,167,230,.46);
background:linear-gradient(180deg,rgba(255,253,255,.94) 0%,rgba(250,248,255,.955) 55%,rgba(247,244,255,.97) 100%);
box-shadow:0 24px 54px rgba(86,72,130,.22),inset 0 1px 0 rgba(255,255,255,.96),inset 0 0 0 1px rgba(255,255,255,.36)}
.poster-status{position:absolute;top:-15px;left:20px;z-index:5;display:inline-flex;align-items:center;
padding:6px 14px;border-radius:999px;background:rgba(255,253,255,.94);border:1px solid var(--accent-line);
color:var(--accent-ink);font-size:11.5px;line-height:1.45;letter-spacing:.04em;white-space:nowrap;
box-shadow:0 8px 20px rgba(96,78,142,.16)}
#content{display:flex;flex-direction:column;flex:1 1 auto;min-height:0}
.profile-row{display:flex;align-items:center;gap:14px;min-height:78px}
.avatar{width:58px;height:58px;border-radius:50%;flex:0 0 58px;display:flex;align-items:center;justify-content:center;
background:linear-gradient(135deg,var(--accent),var(--accent-2));color:#fff;font-size:23px;font-weight:700;
box-shadow:0 0 0 3px var(--accent-soft),0 8px 18px rgba(100,96,180,.16)}
img.avatar{display:block;object-fit:cover;box-shadow:0 0 0 3px var(--accent-soft)}
.user-info{flex:1;min-width:0}
.user-name-line{display:flex;align-items:baseline;flex-wrap:wrap;gap:8px}
.user-name-line .greeting{font-size:20px;line-height:1.25;font-weight:700;color:var(--accent-ink)}
.user-name-line .name{font-size:18px;line-height:1.25;font-weight:700;color:var(--ink);word-break:break-all;overflow-wrap:anywhere}
.sign-line{display:block;margin-top:7px;font-size:13px;line-height:1.45;color:var(--muted);word-break:break-all}
.profile-meta{display:flex;align-items:center;gap:7px;margin-top:8px;flex-wrap:wrap}
.stats{margin-top:16px;grid-template-columns:repeat(3,minmax(0,1fr));gap:10px}
.stats .stat-card{min-height:72px;padding:13px 12px;text-align:center;background:rgba(255,255,255,.58);border-color:rgba(160,146,220,.22)}
.stat-card .stat-value{font-size:20px;text-align:center}
.stat-card .stat-label{text-align:center}
.note{margin-top:16px;flex:1 1 auto;display:flex;flex-direction:column;justify-content:center;
background:rgba(252,250,255,.62);border-color:rgba(160,146,220,.22)}
.quote{font-size:15px;line-height:1.65;color:var(--ink);word-break:break-all;overflow-wrap:anywhere}
.quote-long{font-size:13px;line-height:1.55}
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
