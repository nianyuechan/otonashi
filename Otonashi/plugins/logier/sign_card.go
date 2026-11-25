package logier

// signCardTemplate is the journal-style check-in card. The paper sheet is
// 700 px wide; the illustration is the hero, followed by the greeting, favor
// capsule, check-in metrics, a handwritten quote box and a watermark footer.
// All colors come from pluginkit's theme variables and every asset is inline.

import (
	"strings"
)

const signCardTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<style>
{{.DesignCSS}}
#content{}
.hero-banner{margin-top:14px;height:{{.IllustrationHeight}}px}
.hero-banner img{height:100%}
.profile-row{display:flex;align-items:center;gap:14px;margin-top:16px;min-height:78px}
.avatar{width:58px;height:58px;border-radius:50%;flex:0 0 58px;display:flex;align-items:center;justify-content:center;
background:linear-gradient(135deg,var(--accent),var(--accent-2));color:#fff;font-size:23px;font-weight:700;
box-shadow:0 0 0 3px var(--accent-soft),0 8px 18px rgba(120,86,52,.16)}
img.avatar{display:block;object-fit:cover;box-shadow:0 0 0 3px var(--accent-soft)}
.user-info{flex:1;min-width:0}
.user-name-line{display:flex;align-items:baseline;flex-wrap:wrap;gap:8px}
.user-name-line .greeting{font-size:20px;line-height:1.25;font-weight:700;color:var(--accent-ink)}
.user-name-line .name{font-size:18px;line-height:1.25;font-weight:700;color:var(--ink);word-break:break-all;overflow-wrap:anywhere}
.sign-line{display:block;margin-top:7px;font-size:13px;line-height:1.45;color:var(--muted);word-break:break-all}
.profile-meta{display:flex;align-items:center;gap:7px;margin-top:8px;flex-wrap:wrap}
.date-text{font-size:11px;letter-spacing:.1em;color:var(--muted);white-space:nowrap}
.stats{margin-top:12px;grid-template-columns:repeat(3,minmax(0,1fr))}
.stat-card .stat-value{font-size:19px}
.note{margin-top:14px}
.quote{font-size:15px;line-height:1.65;color:var(--ink);word-break:break-all;overflow-wrap:anywhere}
.quote-long{font-size:13px;line-height:1.55}
.footer-copy{font-size:10.5px;line-height:1.45;text-align:right;word-break:break-all}
.footer-copy .highlight{font-weight:700;color:var(--accent-ink)}
#ready{}
</style>
</head>
<body>
<main id="ready" class="card {{.ThemeClass}}">
  <section class="paper">
    {{.Corners}}
    <header class="card-header">
      <span class="source-badge"><span class="dot"></span>每日签到 · LOGIER</span>
      <div class="date-text">{{.Date}}</div>
    </header>
    <div id="content">
      <section class="hero-banner">
        {{if .Illustration}}<img src="{{.Illustration}}" alt="">{{end}}
        <div class="hero-tint"></div>
        <div class="hero-caption"><span class="pill">{{.Status}}</span></div>
      </section>
      <div class="profile-row">
        {{if .AvatarImage}}<img class="avatar" src="{{.AvatarImage}}" alt="">{{else}}<div class="avatar">{{.Avatar}}</div>{{end}}
        <div class="user-info">
          <div class="user-name-line"><span class="greeting">{{.Greeting}}！</span><span class="name">{{.Name}}</span></div>
          <div class="sign-line">{{.SignLine}}</div>
          <div class="profile-meta"><span class="pill pill--accent">好感度 {{.Favor}}</span></div>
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
      <span class="watermark">OTONASHI · CHECK-IN</span>
      <span class="footer-copy">当前好感度：<span class="highlight">{{.Favor}}</span>{{if .ShowRank}}，当前群排名：<span class="highlight">第{{.Rank}}位</span>{{end}}</span>
    </footer>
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
