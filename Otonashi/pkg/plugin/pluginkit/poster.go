package pluginkit

import (
	"html/template"
	"strings"
)

// poster.go is the shared full-bleed 760 px crystal-glass poster used by the
// media, help and menu cards. The card hands its validated background to
// .backdrop; the body itself stays transparent and nothing fetches a network
// subresource.
//
// The layer stack mirrors the 760 px crystal-glass card family: an indigo
// gradient backdrop (or the validated illustration), a low-blur translucent
// glass sheet (.container), and lightly frosted blocks. Vertical metrics match
// the height models used by the host plugins so card heights stay exact.

// PosterGlassCSS is the component stylesheet shared by the menu/poster cards.
// Templates inject it as a trusted CSS value and only add their own row or
// notice rules. It contains no url() reference of its own: a card that has no
// picture keeps the gradient backdrop instead of a broken subresource.
const PosterGlassCSS = `*{margin:0;padding:0;box-sizing:border-box}
html,body{background:transparent}
body{position:relative;width:760px;min-height:100vh;padding:24px;font-family:"HarmonyOS Sans SC","MiSans","Sarasa UI SC","PingFang SC","Noto Sans CJK SC","Microsoft YaHei",sans-serif;color:#F6F7FF;text-shadow:0 0 2px rgba(8,12,34,.85),0 1px 3px rgba(8,12,34,.62)}
.backdrop{position:absolute;inset:24px;overflow:hidden;border-radius:22px;z-index:0;pointer-events:none;background-color:#242e64;background-image:radial-gradient(circle at 82% 8%,rgba(156,140,255,.24),transparent 40%),linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%);background-size:cover;background-position:center top;background-repeat:no-repeat}
.backdrop::after{content:"";position:absolute;inset:0;pointer-events:none;background:linear-gradient(160deg,rgba(18,24,60,.34) 0%,rgba(22,30,72,.18) 55%,rgba(18,24,60,.30) 100%)}
.container{--grid-pad:12px;--glass-edge:rgba(226,232,255,.30);position:relative;z-index:1;width:100%;min-height:calc(100vh - 48px);display:flex;flex-direction:column;overflow:hidden;border-radius:22px;padding:20px 24px;background:linear-gradient(168deg,rgba(255,255,255,.10) 0%,rgba(255,255,255,.06) 46%,rgba(24,32,70,.10) 100%);box-shadow:inset 0 0 0 1px rgba(226,232,255,.34),inset 0 1px 0 rgba(255,255,255,.30),inset 0 0 28px rgba(255,255,255,.05);backdrop-filter:blur(2px) saturate(1.12);-webkit-backdrop-filter:blur(2px) saturate(1.12)}
.header{border:1px solid var(--glass-edge);border-radius:16px;padding:10px calc(var(--grid-pad) - 1px);background:rgba(255,255,255,.07);backdrop-filter:blur(2px) saturate(1.08);-webkit-backdrop-filter:blur(2px) saturate(1.08)}
.title{font-size:26px;line-height:32px;font-weight:750;color:#FFFFFF;letter-spacing:.03em;text-shadow:0 0 2px rgba(8,12,34,.85),0 1px 3px rgba(8,12,34,.62)}
.subtitle{margin-top:3px;font-size:12px;line-height:17px;color:#E4EAFF;letter-spacing:.04em;text-shadow:0 1px 2px rgba(8,12,34,.55)}
.stats{display:flex;gap:12px;margin-top:18px}
.stat{flex:1;border:1px solid var(--glass-edge);background:linear-gradient(168deg,rgba(255,255,255,.12) 0%,rgba(255,255,255,.05) 100%);border-radius:14px;padding:10px calc(var(--grid-pad) - 1px);backdrop-filter:blur(2px) saturate(1.08);-webkit-backdrop-filter:blur(2px) saturate(1.08)}
.stat b{display:block;font-size:24px;line-height:30px;color:#F5F7FF;text-shadow:0 0 2px rgba(8,12,34,.7)}
.stat span{display:block;font-size:12px;line-height:17px;color:#DCE5FF}
.section-title{margin:14px 0 10px;padding:0 var(--grid-pad);font-size:13px;line-height:20px;font-weight:700;color:#E2E8FF;letter-spacing:.16em;text-shadow:0 1px 3px rgba(8,12,34,.55)}
.row{display:flex;align-items:center;gap:10px;padding:7px calc(var(--grid-pad) - 1px);border:1px solid var(--glass-edge);border-radius:10px;background:rgba(255,255,255,.07);backdrop-filter:blur(2px);-webkit-backdrop-filter:blur(2px)}
.row .icon{width:32px;height:32px;flex:0 0 32px;display:block;border-radius:8px;background-repeat:no-repeat;background-size:320px auto;box-shadow:0 1px 2px rgba(0,0,0,.24)}
.row .icon-img{width:32px;height:32px;flex:0 0 32px;display:block;border-radius:8px;object-fit:contain;background:rgba(255,255,255,.92);box-shadow:0 1px 2px rgba(0,0,0,.24)}
.row .copy{flex:1;min-width:0;display:block}
.row .head{display:flex;align-items:center;gap:10px;min-width:0}
.row .name{display:block;font-size:14px;line-height:18px;font-weight:700;color:#F7F9FF;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.row .pill{flex:0 0 auto;display:inline-flex;align-items:center;padding:0 8px;border-radius:999px;background:rgba(210,203,255,.18);border:1px solid rgba(210,203,255,.40);color:#EEEBFF;font-size:12px;line-height:16px;white-space:nowrap}
.row .desc{display:block;margin-top:2px;font-size:12px;line-height:16px;color:#DCE5FF;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.row .meta{flex:0 0 auto;margin-left:auto;font-size:11px;line-height:16px;color:#DCE5FF;text-align:right;white-space:nowrap}
.rows{display:flex;flex-direction:column}
.usage{padding:6px calc(var(--grid-pad) - 1px);border:1px solid var(--glass-edge);border-radius:12px;background:rgba(255,255,255,.06);backdrop-filter:blur(2px);-webkit-backdrop-filter:blur(2px)}
.footer{margin-top:auto;padding:8px calc(var(--grid-pad) - 1px) 11.625px;min-height:46px;display:flex;align-items:flex-end;justify-content:space-between;border:1px solid var(--glass-edge);border-radius:16px;background:rgba(255,255,255,.05);font-size:12px;line-height:18px;color:#E2E8FF;letter-spacing:.08em;backdrop-filter:blur(2px);-webkit-backdrop-filter:blur(2px)}
.footer span{transform:translateY(.5px)}`

// PosterBackgroundCSS validates an inline picture data URI and returns the
// trusted CSS url() value used by glass card backdrops. Empty or invalid values
// fall back to none so the template keeps its gradient-only backdrop.
func PosterBackgroundCSS(uri string) template.CSS {
	uri = strings.TrimSpace(uri)
	if !validPosterBackgroundURI(uri) {
		return template.CSS("none")
	}
	return template.CSS("url(\"" + uri + "\")")
}

func validPosterBackgroundURI(uri string) bool {
	if len(uri) == 0 || len(uri) > 12<<20 {
		return false
	}
	const marker = ";base64,"
	index := strings.Index(uri, marker)
	if index < 0 {
		return false
	}
	switch uri[:index] {
	case "data:image/png", "data:image/jpeg", "data:image/gif", "data:image/webp":
	default:
		return false
	}
	payload := uri[index+len(marker):]
	if payload == "" {
		return false
	}
	for _, r := range payload {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case r == '+', r == '/', r == '=':
		default:
			return false
		}
	}
	return true
}

// PosterCommandHelpHTML is the shared 33-line 760 px glass command-help card
// template used by the speech and yenai help commands.
const PosterCommandHelpHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<style>
{{.PosterCSS}}
.backdrop{background-image:linear-gradient(160deg,rgba(22,28,64,.14) 0%,rgba(255,255,255,.04) 55%,rgba(22,28,64,.10) 100%),{{.BackgroundCSS}},linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%)}
.section-title{display:flex;align-items:center;justify-content:space-between;gap:12px}
.section-title .count{flex:0 0 auto;font-size:11px;line-height:20px;font-weight:600;letter-spacing:.06em;color:#BFCAF2}
.row.command-row{min-height:52px;align-items:flex-start;padding-top:6px;padding-bottom:6px}
.row .copy{display:flex;flex-direction:column;gap:2px}
.cmd{display:block;font-family:"JetBrains Mono","Cascadia Mono","Sarasa Mono SC","Consolas","HarmonyOS Sans SC","Microsoft YaHei",monospace;font-size:13px;line-height:18px;font-weight:700;color:#F3E9FF;white-space:normal;overflow-wrap:anywhere}
.desc{display:block;font-size:12px;line-height:17px;color:#DCE1F5;white-space:normal;overflow-wrap:anywhere}
.usage{margin-top:8px;padding:9px calc(var(--grid-pad) - 1px)}
.usage p{font-size:12px;line-height:22px;color:#DBE1F5;overflow-wrap:anywhere}
.footer .index{display:inline-flex;align-items:center;gap:8px}
.footer .index b{color:#E6EAFB;font-weight:700;font-variant-numeric:tabular-nums}
</style>
</head>
<body>
<div class="backdrop" aria-hidden="true"></div>
<div class="container">
<div class="header">
<div class="title">{{.Title}}</div>
<div class="subtitle">{{.Subtitle}} · v{{.Version}}</div>
</div>
<div class="stats">{{range .Stats}}<div class="stat"><b>{{.Value}}</b><span>{{.Label}}</span></div>{{end}}</div>
{{range .Groups}}<div class="section-title"><span>{{.Name}}</span><span class="count">{{len .Items}} 项</span></div><div class="rows">{{range .Items}}<div class="row command-row"><span class="copy"><span class="cmd">{{.Command}}</span><span class="desc">{{.Desc}}</span></span></div>{{end}}</div>{{end}}
<div class="usage">{{range .Usage}}<p>{{.}}</p>{{end}}</div>
<div class="footer" id="ready"><span>{{.Footer}}</span><span class="index">{{.FooterIndex}} · v{{.Version}}<b>{{.PageLabel}}</b></span></div>
</div>
</body>
</html>
`

// GlassHelpHTML is the shared 40-line glass help card template used by bakery,
// party and minigames. Its <title> follows the card model's Title field.
const GlassHelpHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<title>{{.Title}}</title>
<style>
{{.Style}}
{{.HeroCSS}}
</style>
</head>
<body>
<div class="card{{if .HasHero}} has-hero{{end}}" id="card">
  <div class="hero-bg"></div>
  <div class="hero-veil"></div>
  <div class="glass">
    <div class="head">
      <div class="head-main">
        <div class="kicker">{{.Kicker}}</div>
        <div class="title">{{.Title}}</div>
      </div>
      <div class="badge">{{.Badge}}</div>
    </div>
    <div class="summary">{{.Summary}}</div>
    <div class="rows">
      {{range .Rows}}
      <div class="row">
        <div class="tag">{{.Tag}}</div>
        <div class="who">
          <div class="name">{{.Title}}</div>
          <div class="meta">{{.Desc}}</div>
        </div>
      </div>
      {{end}}
    </div>
    <div class="footer"><span class="brand">{{.FooterLeft}}</span><span>{{.FooterRight}}</span></div>
  </div>
  <div id="ready"></div>
</div>
</body>
</html>
`
