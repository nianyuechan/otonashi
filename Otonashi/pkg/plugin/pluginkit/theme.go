package pluginkit

import (
	"fmt"
	"strings"
)

// CardTheme is the visual scene a card belongs to. Themes only own CSS custom
// properties; layout components below are shared and keep one geometry.
type CardTheme string

const (
	// ThemeMediaLight is the airy sky-and-sakura scene for video, anime and
	// music-request cards.
	ThemeMediaLight CardTheme = "theme-media-light"
	// ThemeWarmLight is the morning cream-and-gold scene for check-in and
	// greeting cards.
	ThemeWarmLight CardTheme = "theme-warm-light"
	// ThemeMysticDark is the deep indigo-and-champagne scene for fortune,
	// tarot and divination cards.
	ThemeMysticDark CardTheme = "theme-mystic-dark"
	// ThemeFreshLight is the mint-and-sea-salt scene reserved for rankings and
	// utility cards.
	ThemeFreshLight CardTheme = "theme-fresh-light"
)

// CardThemeClass returns the class name a card root should carry.
func CardThemeClass(theme CardTheme) string {
	switch theme {
	case ThemeWarmLight, ThemeMysticDark, ThemeFreshLight, ThemeMediaLight:
		return string(theme)
	default:
		return string(ThemeMediaLight)
	}
}

// CardDesignCSS returns the selected theme variables followed by the shared
// 700 px journal layout and all public component classes. Every card embeds
// this string in one <style> block; there are no remote fonts or images.
func CardDesignCSS(theme CardTheme) string {
	return fmt.Sprintf(":root{%s}\n%s\n%s", cardThemeVariables(theme), CardBaseCSS, CardComponentsCSS)
}

// CardBaseCSS is the outer sheet: 700 px width, soft paper backdrop, optional
// frosted inner leaf, hairline border and four journal corner marks.
const CardBaseCSS = `*{box-sizing:border-box;margin:0;padding:0}
html,body{margin:0;padding:0}
body{width:700px;min-height:100vh;font-family:"HarmonyOS Sans SC","MiSans","Sarasa UI SC","PingFang SC","Noto Sans CJK SC","Microsoft YaHei",sans-serif;color:var(--ink);
background-color:var(--page-bg);background-image:var(--page-decor);background-repeat:no-repeat;background-size:cover;color-scheme:var(--scheme)}
.card{position:relative;width:700px;min-height:100vh;padding:14px;overflow:hidden}
.paper{position:relative;min-height:calc(100vh - 28px);padding:22px;overflow:hidden;
border-radius:18px;border:1px solid var(--line);background:var(--paper);backdrop-filter:var(--paper-filter,none);
-webkit-backdrop-filter:var(--paper-filter,none);box-shadow:var(--shadow)}
.paper::before{content:"";position:absolute;inset:0;pointer-events:none;background:var(--paper-glow)}
.paper>*{position:relative;z-index:1}
.journal-corner{position:absolute;width:30px;height:30px;color:var(--corner);opacity:.62;pointer-events:none;z-index:0}
.journal-corner--tl{left:3px;top:3px}
.journal-corner--tr{right:3px;top:3px;transform:scaleX(-1)}
.journal-corner--bl{left:3px;bottom:3px;transform:scaleY(-1)}
.journal-corner--br{right:3px;bottom:3px;transform:scale(-1,-1)}`

// CardComponentsCSS is the shared component layer. A card only supplies its
// content-specific sizing on top; class names, radii, badges and typography
// stay identical across all themes.
const CardComponentsCSS = `.card-header{display:flex;align-items:center;justify-content:space-between;gap:12px;min-height:30px}
.source-badge{display:inline-flex;align-items:center;gap:8px;min-height:30px;padding:0 14px;border-radius:999px;
background:var(--chip-bg);border:1px solid var(--chip-border);color:var(--chip-ink);font-size:12px;font-weight:700;letter-spacing:.14em;white-space:nowrap}
.source-badge .dot{width:6px;height:6px;border-radius:50%;background:var(--accent);box-shadow:0 0 0 3px var(--dot-glow)}
.time-label{font-size:11px;letter-spacing:.1em;color:var(--muted);white-space:nowrap}
.pill{display:inline-flex;align-items:center;gap:6px;padding:6px 12px;border-radius:999px;
background:var(--chip-bg);border:1px solid var(--chip-border);color:var(--chip-ink);font-size:12px;line-height:1.2;white-space:nowrap}
.pill--accent{background:var(--accent-soft);border-color:var(--accent-line);color:var(--accent-ink)}
.hero-banner{position:relative;width:100%;border-radius:14px;overflow:hidden;background:var(--hero-bg);border:1px solid var(--line-strong);box-shadow:var(--hero-shadow)}
.hero-banner img{display:block;width:100%;height:100%;object-fit:cover;object-position:center top}
.hero-banner .placeholder{display:flex;align-items:center;justify-content:center;width:100%;height:100%;font-size:26px;font-weight:700;letter-spacing:.24em;color:var(--accent-ink)}
.hero-banner .hero-tint{position:absolute;inset:0;pointer-events:none;background:var(--hero-tint)}
.hero-banner .hero-caption{position:absolute;left:16px;bottom:14px;display:flex;align-items:center;gap:8px}
.stat-grid{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:10px}
.stat-card{min-width:0;padding:11px 12px;border-radius:14px;background:var(--stat-bg);border:1px solid var(--line)}
.stat-card .stat-value{display:block;font-size:20px;line-height:1.12;font-weight:760;letter-spacing:.01em;color:var(--ink);white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.stat-card .stat-label{margin-top:5px;display:block;font-size:10px;line-height:1.2;letter-spacing:.12em;color:var(--muted)}
.note-box{position:relative;padding:16px 18px 16px 20px;border-radius:14px;background:var(--note-bg);border:1px solid var(--line);overflow:hidden}
.note-box::before{content:"";position:absolute;left:0;top:14px;bottom:14px;width:3px;border-radius:3px;background:linear-gradient(180deg,var(--accent),var(--accent-2))}
.note-box .note-mark{position:absolute;right:14px;top:8px;font-size:30px;line-height:1;color:var(--accent);opacity:.28}
.card-footer{display:flex;align-items:center;justify-content:space-between;gap:16px;margin-top:16px;padding-top:12px;
border-top:1px solid var(--line);font-size:10.5px;letter-spacing:.08em;color:var(--muted)}
.card-footer .watermark{font-weight:700;letter-spacing:.18em;color:var(--accent-ink)}
.stat-panel{position:relative;display:grid;border-radius:16px;overflow:hidden;
background:linear-gradient(180deg,rgba(255,255,255,.92) 0%,rgba(247,250,255,.84) 100%);
border:1px solid rgba(196,211,236,.58);
box-shadow:0 6px 20px rgba(86,115,168,.08),inset 0 1px 0 rgba(255,255,255,.96)}
.stat-panel--2x2{grid-template-columns:repeat(2,minmax(0,1fr))}
.stat-panel--3x2,.stat-panel--3x1{grid-template-columns:repeat(3,minmax(0,1fr))}
.stat-panel--2x2::before{content:"";position:absolute;left:50%;top:14px;bottom:14px;width:1px;pointer-events:none;z-index:1;
background:linear-gradient(180deg,rgba(198,210,232,0) 0%,rgba(198,210,232,.74) 14%,rgba(198,210,232,.74) 86%,rgba(198,210,232,0) 100%)}
.stat-panel--2x2::after,.stat-panel--3x2::after{content:"";position:absolute;top:50%;left:16px;right:16px;height:1px;pointer-events:none;z-index:1;
background:linear-gradient(90deg,rgba(198,210,232,0) 0%,rgba(198,210,232,.74) 10%,rgba(198,210,232,.74) 90%,rgba(198,210,232,0) 100%)}
.stat-panel--3x2::before,.stat-panel--3x1::before{content:"";position:absolute;left:0;right:0;top:14px;bottom:14px;pointer-events:none;z-index:1;
background-image:linear-gradient(180deg,rgba(198,210,232,0) 0%,rgba(198,210,232,.74) 14%,rgba(198,210,232,.74) 86%,rgba(198,210,232,0) 100%),
linear-gradient(180deg,rgba(198,210,232,0) 0%,rgba(198,210,232,.74) 14%,rgba(198,210,232,.74) 86%,rgba(198,210,232,0) 100%);
background-repeat:no-repeat;background-size:1px 100%;background-position:33.333% 0,66.667% 0}
.stat-cell{position:relative;z-index:2;display:flex;align-items:center;min-width:0;min-height:72px;gap:14px;padding:14px 20px 14px 26px}
.stat-panel--3x2 .stat-cell,.stat-panel--3x1 .stat-cell{gap:11px;padding:13px 12px 13px 16px}
.stat-panel--3x2 .stat-cell{min-height:68px}
.stat-panel--3x1 .stat-cell{min-height:70px}
.stat-body{display:flex;flex-direction:column;min-width:0}
.stat-num{font-size:22px;line-height:1.15;font-weight:800;color:#28324b;font-variant-numeric:tabular-nums;letter-spacing:.01em;
white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.stat-panel--3x2 .stat-num,.stat-panel--3x1 .stat-num{font-size:20px}
.stat-caption{margin-top:2px;font-size:12px;line-height:1.25;font-weight:600;color:#8c96ad;letter-spacing:.04em;white-space:nowrap}
.stat-badge{flex:0 0 auto;display:flex;align-items:center;justify-content:center;width:44px;height:44px;border-radius:999px}
.stat-badge svg{display:block;width:22px;height:22px}
.stat-panel--3x2 .stat-badge,.stat-panel--3x1 .stat-badge{width:40px;height:40px}
.stat-panel--3x2 .stat-badge svg,.stat-panel--3x1 .stat-badge svg{width:20px;height:20px}
.stat-badge--like{background:linear-gradient(145deg,#FFF1F8 0%,#F7E0EF 100%)}
.stat-badge--comment{background:linear-gradient(145deg,#EDF2FF 0%,#DFE6FF 100%)}
.stat-badge--collect{background:linear-gradient(145deg,#F4F0FF 0%,#E8DFFF 100%)}
.stat-badge--share{background:linear-gradient(145deg,#EEF4FF 0%,#E0E9FF 100%)}
.stat-badge--share svg{transform:rotate(-12deg)}
.stat-badge--play{background:linear-gradient(145deg,#eef2ff 0%,#e0e7ff 100%)}
.stat-badge--coin{background:linear-gradient(145deg,#f4edff 0%,#eadcff 100%)}` + "\n" + BrandWatermarkCSS

// BrandWatermarkCSS is the shared footer lockup. Theme variables provide the
// light/dark palette, while standalone templates that do not embed DesignCSS
// can include this constant directly.
const BrandWatermarkCSS = `.brand-mark{display:inline-flex;align-items:center;gap:10px;min-width:0;text-align:left}
.brand-star{width:32px;height:32px;flex:0 0 32px;display:block;filter:var(--brand-star-filter,none)}
.brand-copy{display:inline-flex;flex-direction:column;justify-content:center;gap:2px;min-width:0}
.brand-title{font-size:14px;line-height:1.05;font-weight:800;letter-spacing:.22em;color:var(--brand-title,#7b82ae);white-space:nowrap}
.brand-sub{font-size:10px;line-height:1.15;font-weight:600;letter-spacing:.12em;color:var(--brand-sub,#949bc0);white-space:nowrap;text-transform:none}`

// CoverScrimCSS is the shared full-bleed cover sheet used by the redesigned
// Bilibili and Douyin cards. It intentionally owns a separate class family
// (.scrim-*) so the existing .stat-panel and ThemeMediaLight contracts stay
// untouched. It contains no remote URL and no live backdrop-filter: the blur
// is a static, pre-sized cover layer plus a linear milky scrim.
func CoverScrimCSS() string {
	return `:root{--scrim-ink:#282E4A;--scrim-muted:rgba(50,58,96,.66);--scrim-line:rgba(70,84,140,.08);--brand-title:#7680a6;--brand-sub:#919ab9;--brand-star-filter:none}
*{box-sizing:border-box;margin:0;padding:0}
html,body{margin:0;padding:0}
body{width:700px;min-height:100vh;font-family:"HarmonyOS Sans SC","MiSans","Sarasa UI SC","PingFang SC","Noto Sans CJK SC","Microsoft YaHei",sans-serif;color:var(--scrim-ink);background:#F3F5FF}
.scrim-card{position:relative;width:700px;min-height:100vh;padding:11px;background:#F3F5FF}
.scrim-frame{position:relative;min-height:calc(100vh - 22px);overflow:hidden;border-radius:20px;
border:1px solid rgba(255,255,255,.78);background:#F8FAFF;
box-shadow:0 24px 54px rgba(48,58,120,.16),0 2px 8px rgba(44,52,104,.06)}
.scrim-bg{position:absolute;inset:0;width:100%;height:100%;object-fit:cover;
filter:blur(22px) saturate(0.92) brightness(1.16) contrast(0.88);
transform:scale(1.12);opacity:.72;pointer-events:none;z-index:0}
.scrim-bg--paper{background:radial-gradient(ellipse at 18% 4%,rgba(214,222,255,.78),transparent 52%),
radial-gradient(ellipse at 92% 12%,rgba(228,220,252,.55),transparent 46%),
linear-gradient(160deg,#FBFBFF 0%,#F3F6FF 48%,#F8F2FF 100%)}
.scrim-hero{position:absolute;left:0;top:0;width:100%;overflow:hidden;z-index:1;
-webkit-mask-image:linear-gradient(180deg,#000 0%,#000 76%,rgba(0,0,0,.55) 91%,transparent 100%);
mask-image:linear-gradient(180deg,#000 0%,#000 76%,rgba(0,0,0,.55) 91%,transparent 100%)}
.scrim-hero img{display:block;width:100%;height:100%;object-fit:cover;object-position:center top}
.scrim-hero--portrait .scrim-feather-x{position:absolute;top:0;left:50%;height:100%;width:max-content;max-width:100%;
transform:translateX(-50%);overflow:hidden;
-webkit-mask-image:linear-gradient(90deg,transparent 0%,#000 8%,#000 92%,transparent 100%);
mask-image:linear-gradient(90deg,transparent 0%,#000 8%,#000 92%,transparent 100%)}
.scrim-hero--portrait .scrim-feather-x img{display:block;height:100%;width:auto;max-width:100%;object-fit:contain;object-position:center top}
.scrim-scrim{position:absolute;inset:0;z-index:2;pointer-events:none;
background:linear-gradient(180deg,
rgba(251,252,255,0) 0%,
rgba(251,252,255,0) calc(var(--hero-h,381px) * 0.72),
rgba(251,252,255,.52) calc(var(--hero-h,381px) - 34px),
rgba(252,253,255,.88) calc(var(--hero-h,381px) + 10px),
rgba(253,254,255,.97) calc(var(--hero-h,381px) + 52px),
rgba(253,254,255,.98) 100%)}
.scrim-content{position:relative;z-index:3;padding:0 34px 24px}
.scrim-content--plain{padding-top:44px}
.scrim-title{margin:0;font-size:22.5px;line-height:1.32;font-weight:780;color:var(--scrim-ink);
letter-spacing:.01em;text-shadow:0 1px 8px rgba(255,255,255,.72);
display:-webkit-box;-webkit-box-orient:vertical;-webkit-line-clamp:2;overflow:hidden;word-break:break-word}
.scrim-content--plain .scrim-title{-webkit-line-clamp:3}
.scrim-meta{display:flex;flex-wrap:wrap;align-items:center;column-gap:8px;row-gap:3px;margin-top:9px;
font-size:12px;line-height:1.55;color:var(--scrim-muted)}
.scrim-meta-item{display:inline-block;min-width:0;max-width:100%;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.scrim-dot{flex:0 0 auto;color:rgba(70,80,130,.38)}
.scrim-online{display:inline-flex;align-items:center;gap:6px;min-width:0}
.scrim-online-dot{width:5px;height:5px;flex:0 0 5px;border-radius:50%;background:#2fb36d;box-shadow:0 0 0 3px rgba(47,179,109,.12)}
.scrim-desc{margin-top:9px;font-size:12.5px;line-height:1.5;color:rgba(52,58,100,.66);
display:-webkit-box;-webkit-box-orient:vertical;-webkit-line-clamp:2;overflow:hidden}
.scrim-stats{display:grid;background:rgba(255,255,255,.48);border:1px solid var(--scrim-line);
border-radius:14px;overflow:hidden;position:relative;margin-top:22px}
.scrim-stats--3x2{grid-template-columns:repeat(3,minmax(0,1fr));grid-auto-rows:58px}
.scrim-stats--4x1{grid-template-columns:repeat(4,minmax(0,1fr));grid-auto-rows:54px}
.scrim-stat{display:flex;align-items:center;gap:9px;min-width:0;padding:0 16px}
.scrim-stats--3x2 .scrim-stat:nth-child(3n+2),.scrim-stats--3x2 .scrim-stat:nth-child(3n+3),
.scrim-stats--4x1 .scrim-stat:nth-child(n+2){border-left:1px solid var(--scrim-line)}
.scrim-stats--3x2 .scrim-stat:nth-child(n+4){border-top:1px solid var(--scrim-line)}
.scrim-stat-icon{display:inline-flex;align-items:center;justify-content:center;width:15px;height:15px;flex:0 0 15px;color:#6E779E;opacity:.76}
.scrim-stat-icon svg{display:block;width:15px;height:15px}
.scrim-stat-body{display:flex;flex-direction:column;min-width:0;gap:1px}
.scrim-stat-value{font-size:17px;line-height:1.12;font-weight:700;color:#282E4A;font-variant-numeric:tabular-nums;letter-spacing:.01em;
white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.scrim-stat-label{font-size:11px;line-height:1.2;color:rgba(70,78,120,.58);white-space:nowrap}
.scrim-footer{display:flex;align-items:center;justify-content:flex-start;min-height:34px;margin-top:30px;padding:0}
` + BrandWatermarkCSS
}

// BrandWatermarkHTML is the compact inline crystal-star lockup used by every
// rendered card footer. It has no external reference, gradient url() or id:
// eight solid translucent facets build the gem, then a soft ice-blue glow and a
// sharp white four-point star sit at the centre. The OTONASHI / 音无 copy
// aligns the shared lockup with the rest of Otonashi's cards.
func BrandWatermarkHTML() string {
	return `<span class="brand-mark"><svg class="brand-star" viewBox="0 0 36 36" aria-hidden="true">` +
		`<path d="M18 2L22 14L34 18L22 22L18 34L14 22L2 18L14 14Z" fill="none" stroke="rgba(152,160,210,.45)" stroke-width=".9"/>` +
		`<path d="M18 2L14 14L18 18Z" fill="#b5bcf0"/>` +
		`<path d="M18 2L22 14L18 18Z" fill="#a6aee6"/>` +
		`<path d="M34 18L22 14L18 18Z" fill="#8e96cf"/>` +
		`<path d="M34 18L22 22L18 18Z" fill="#838bc4"/>` +
		`<path d="M18 34L22 22L18 18Z" fill="#737bb5"/>` +
		`<path d="M18 34L14 22L18 18Z" fill="#6a72ac"/>` +
		`<path d="M2 18L14 22L18 18Z" fill="#8e96cf"/>` +
		`<path d="M2 18L14 14L18 18Z" fill="#a6aee6"/>` +
		`<path d="M18 9.6L19.8 16.2L26.4 18L19.8 19.8L18 26.4L16.2 19.8L9.6 18L16.2 16.2Z" fill="#EEF2FF" fill-opacity=".7"/>` +
		`<path d="M18 12.8L18.9 17.1L23.2 18L18.9 18.9L18 23.2L17.1 18.9L12.8 18L17.1 17.1Z" fill="#ffffff"/>` +
		`</svg><span class="brand-copy"><span class="brand-title">OTONASHI</span><span class="brand-sub">音无</span></span></span>`
}

func cardThemeVariables(theme CardTheme) string {
	switch theme {
	case ThemeWarmLight:
		return `--scheme:light;--ink:#2E3350;--muted:#787FA0;--accent:#8E9BF5;--accent-2:#D9C7F2;--accent-ink:#4F5EC7;
--accent-soft:rgba(142,155,245,.20);--accent-line:rgba(120,134,230,.30);
--page-bg:#F6F5FF;--page-decor:radial-gradient(ellipse at 10% 0%,rgba(214,206,255,.48),transparent 48%),
radial-gradient(ellipse at 94% 12%,rgba(240,214,236,.38),transparent 42%),
linear-gradient(158deg,#FBFAFF 0%,#F4F2FF 52%,#FBF1F7 100%);
--paper:rgba(255,254,255,.80);--paper-glow:radial-gradient(circle at 86% 4%,rgba(226,214,255,.30),transparent 38%),
linear-gradient(135deg,rgba(255,255,255,.22),rgba(255,255,255,0));
--line:rgba(120,110,160,.16);--line-strong:rgba(120,110,160,.26);--corner:#B3A7E6;
--chip-bg:rgba(255,253,255,.74);--chip-border:rgba(160,146,220,.26);--chip-ink:#5A62B8;
--hero-bg:linear-gradient(135deg,#EBE5FF,#F6E6F3);--hero-tint:linear-gradient(180deg,rgba(46,51,80,.02),rgba(46,51,80,.12));
--hero-shadow:0 12px 26px rgba(110,100,180,.15);--stat-bg:rgba(255,255,255,.58);--note-bg:rgba(252,250,255,.64);
--dot-glow:rgba(142,155,245,.26);--shadow:0 18px 44px rgba(100,96,160,.12);
--brand-title:#7b82ae;--brand-sub:#949bc0;--brand-star-filter:none`
	case ThemeMysticDark:
		return `--scheme:dark;--paper-filter:blur(18px) saturate(1.12);--ink:#EEF1FF;--muted:#A9B0D8;--accent:#94A6FF;--accent-2:#D2CBFF;--accent-ink:#DCE2FF;
--accent-soft:rgba(148,166,255,.14);--accent-line:rgba(148,166,255,.40);
--page-bg:#13162B;--page-decor:radial-gradient(ellipse at 78% 2%,rgba(148,166,255,.20),transparent 42%),
radial-gradient(ellipse at 12% 92%,rgba(196,184,250,.20),transparent 48%),
radial-gradient(circle at 18% 18%,rgba(255,255,255,.08) 0 1px,transparent 2px),
linear-gradient(158deg,#13162B 0%,#1A1E3A 54%,#20254A 100%);
--paper:rgba(24,28,54,.76);--paper-glow:linear-gradient(138deg,rgba(255,255,255,.06),rgba(255,255,255,0) 44%);
--line:rgba(148,166,255,.20);--line-strong:rgba(148,166,255,.36);--corner:#A9B6FF;
--chip-bg:rgba(148,166,255,.12);--chip-border:rgba(148,166,255,.32);--chip-ink:#DCE2FF;
--hero-bg:linear-gradient(145deg,#1C2142,#2A3160);--hero-tint:linear-gradient(180deg,rgba(10,12,26,0),rgba(10,12,26,.38));
--hero-shadow:0 16px 34px rgba(0,0,0,.34);--stat-bg:rgba(255,255,255,.06);--note-bg:rgba(255,255,255,.05);
--dot-glow:rgba(148,166,255,.20);--shadow:0 22px 50px rgba(0,0,0,.38);
--brand-title:#d3daf8;--brand-sub:#9da5cf;--brand-star-filter:brightness(1.14) drop-shadow(0 0 6px rgba(181,188,240,.28))`
	case ThemeFreshLight:
		return `--scheme:light;--ink:#282E4A;--muted:#6E779E;--accent:#7D8FF7;--accent-2:#B8B3FB;--accent-ink:#4F5EC7;
--accent-soft:rgba(125,143,247,.16);--accent-line:rgba(99,116,231,.30);
--page-bg:#F3F5FF;--page-decor:radial-gradient(ellipse at 8% 4%,rgba(142,162,255,.34),transparent 46%),
radial-gradient(ellipse at 92% 10%,rgba(196,184,250,.32),transparent 44%),
linear-gradient(160deg,#FAFBFF 0%,#F2F4FF 52%,#F6F1FF 100%);
--paper:rgba(255,255,255,.82);--paper-glow:radial-gradient(circle at 88% 2%,rgba(174,186,255,.24),transparent 38%),
linear-gradient(135deg,rgba(255,255,255,.24),rgba(255,255,255,0));
--line:rgba(86,98,160,.16);--line-strong:rgba(86,98,160,.26);--corner:#A9B4F2;
--chip-bg:rgba(255,255,255,.72);--chip-border:rgba(125,143,247,.26);--chip-ink:#4F5EC7;
--hero-bg:linear-gradient(135deg,#E7EBFF,#EFE9FF);--hero-tint:linear-gradient(180deg,rgba(40,46,74,.01),rgba(40,46,74,.10));
--hero-shadow:0 12px 26px rgba(79,94,199,.14);--stat-bg:rgba(255,255,255,.60);--note-bg:rgba(248,249,255,.66);
--dot-glow:rgba(125,143,247,.24);--shadow:0 18px 44px rgba(60,72,140,.12);
--brand-title:#7b82ae;--brand-sub:#949bc0;--brand-star-filter:none`
	default:
		return `--scheme:light;--paper-filter:blur(18px) saturate(1.12);--ink:#282E4A;--muted:#6E779E;--accent:#7D8FF7;--accent-2:#C9C2FF;--accent-ink:#4F5EC7;
--accent-soft:rgba(146,160,255,.18);--accent-line:rgba(112,129,240,.30);
--page-bg:#F6F7FF;--page-decor:radial-gradient(ellipse at 8% 2%,rgba(160,178,255,.38),transparent 42%),
radial-gradient(ellipse at 92% 8%,rgba(206,190,252,.34),transparent 42%),
linear-gradient(160deg,#FBFBFF 0%,#F2F5FF 54%,#F7F1FF 100%);
--paper:rgba(255,255,255,.80);--paper-glow:radial-gradient(circle at 88% 3%,rgba(199,206,255,.28),transparent 38%),
linear-gradient(135deg,rgba(255,255,255,.22),rgba(255,255,255,0));
--line:rgba(90,104,165,.16);--line-strong:rgba(90,104,165,.26);--corner:#A3AEF0;
--chip-bg:rgba(255,255,255,.72);--chip-border:rgba(126,145,240,.24);--chip-ink:#4F5EC7;
--hero-bg:linear-gradient(135deg,#E3E9FF,#F0E7FF);--hero-tint:linear-gradient(180deg,rgba(40,46,74,.01),rgba(40,46,74,.12));
--hero-shadow:0 12px 28px rgba(70,84,160,.16);--stat-bg:rgba(255,255,255,.62);--note-bg:rgba(250,251,255,.62);
--dot-glow:rgba(125,143,247,.25);--shadow:0 18px 46px rgba(66,80,150,.12);
--brand-title:#7b82ae;--brand-sub:#949bc0;--brand-star-filter:none`
	}
}

// JournalCornersHTML is the only decorative vector used by cards: four inline
// corner marks carrying a soft four-petal hairclip flower and a tiny four-point
// spark. The SVG has a transparent background, no text and no external
// reference, so it adds bytes but no render subrequest.
func JournalCornersHTML() string {
	const mark = `<svg class="journal-corner journal-corner--%s" viewBox="0 0 48 48" aria-hidden="true">` +
		`<path d="M6 22V12a6 6 0 0 1 6-6h10" fill="none" stroke="currentColor" stroke-width="1.15" stroke-linecap="round"/>` +
		`<path d="M27 16.6c-1.7-1.7-1.7-4.4 0-6.1 1.7 1.7 1.7 4.4 0 6.1z" fill="none" stroke="currentColor" stroke-width=".95"/>` +
		`<path d="M27 16.6c1.7-1.7 4.4-1.7 6.1 0-1.7 1.7-4.4 1.7-6.1 0z" fill="none" stroke="currentColor" stroke-width=".95"/>` +
		`<path d="M27 16.6c1.7 1.7 1.7 4.4 0 6.1-1.7-1.7-1.7-4.4 0-6.1z" fill="none" stroke="currentColor" stroke-width=".95"/>` +
		`<path d="M27 16.6c-1.7 1.7-4.4 1.7-6.1 0 1.7-1.7 4.4-1.7 6.1 0z" fill="none" stroke="currentColor" stroke-width=".95"/>` +
		`<circle cx="27" cy="16.6" r="1.15" fill="currentColor"/>` +
		`<path d="M10 29.6l1.05 2.75 2.75 1.05-2.75 1.05L10 37.2l-1.05-2.75L6.2 33.4l2.75-1.05z" fill="none" stroke="currentColor" stroke-width=".95"/></svg>`
	var builder strings.Builder
	for _, corner := range []string{"tl", "tr", "bl", "br"} {
		builder.WriteString(strings.Replace(mark, "%s", corner, 1))
	}
	return builder.String()
}
