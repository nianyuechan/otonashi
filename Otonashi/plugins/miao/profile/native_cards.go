package profile

import (
	"context"
	"fmt"
	"html/template"
	"math"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const maxNativeCardHTMLBytes = 3_500_000

func nativeCardRenderOptions(height int) sdk.RenderOptions {
	return sdk.RenderOptions{
		Width: pluginkit.PosterGlassWidth, Height: height, DeviceScaleFactor: 2, Timeout: 20 * time.Second,
		WaitUntil: sdk.WaitDocumentStable, WaitSelector: "#ready", OmitBackground: true, ImageFormat: "png",
	}
}

const nativeGlassCSS = `
body{text-shadow:0 1px 3px rgba(0,0,0,.82),0 0 8px rgba(0,0,0,.46)}
.backdrop{background-color:#242e64;background-image:radial-gradient(circle at 82% 8%,rgba(156,140,255,.24),transparent 40%),linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%);background-position:center top}
.container{background:linear-gradient(168deg,rgba(255,255,255,.10) 0%,rgba(255,255,255,.06) 46%,rgba(24,32,70,.10) 100%);backdrop-filter:blur(2px) saturate(1.12);-webkit-backdrop-filter:blur(2px) saturate(1.12)}
.header,.stat,.weapon-strip,.attr-tile,.talent-item,.artifact-summary-box,.artifact-mini,.artifact-card,.character-card,.uid-row,.empty-binding{background:rgba(16,20,44,.16);border-color:rgba(199,195,255,.36)}
.native-card .header,.native-card .stat,.native-card .weapon-strip,.native-card .attr-tile,.native-card .talent-item,.native-card .artifact-summary-box,.native-card .artifact-mini,.native-card .artifact-card{background:rgba(16,20,44,.22)}
.section-title{color:#E1DBFA}
.native-section{margin:14px 0 10px;padding:0 var(--grid-pad);font-size:13px;line-height:20px;font-weight:700;letter-spacing:.12em;color:#E1DBFA}
.pill{display:inline-flex;align-items:center;justify-content:center;padding:0 8px;border-radius:999px;background:rgba(235,185,219,.22);border:1px solid rgba(235,185,219,.42);color:#FFE8F6;font-size:11px;line-height:17px;white-space:nowrap}
.weapon-strip{margin-top:12px;height:56px;display:flex;align-items:center;gap:10px;padding:7px 11px;border:1px solid;border-radius:13px}
.weapon-icon{width:40px;height:40px;flex:0 0 40px;object-fit:contain;border-radius:10px;background:rgba(255,255,255,.10)}
.weapon-copy{min-width:0;flex:1}.weapon-name{font-size:13px;line-height:18px;font-weight:700;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}.weapon-meta{margin-top:2px;font-size:11px;line-height:16px;color:#DDE4F8}
.weapon-source{text-align:right;font-size:10px;line-height:15px;color:#D8DEF3;white-space:nowrap}
.attr-grid{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:8px}.attr-tile{height:62px;padding:7px 9px;border:1px solid;border-radius:12px}.attr-tile span{display:block;font-size:11px;line-height:16px;color:#DDE4F7}.attr-tile b{display:block;margin-top:3px;font-size:18px;line-height:24px;color:#F8F5FF;font-variant-numeric:tabular-nums;white-space:nowrap}.attr-tile.emphasis b{color:#FFE0F2}
.talent-strip{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:8px}.talent-strip>.empty-binding,.artifact-grid>.empty-binding,.character-grid>.empty-binding{grid-column:1/-1}.talent-item{height:48px;display:flex;align-items:center;justify-content:space-between;gap:6px;padding:7px 10px;border:1px solid;border-radius:12px;font-size:12px}.talent-item b{font-size:17px;color:#FFE3F3;white-space:nowrap}
.artifact-summary-box{height:82px;display:flex;align-items:center;gap:14px;padding:10px 12px;border:1px solid;border-radius:13px}.artifact-score{flex:0 0 116px}.artifact-score b{display:block;font-size:25px;line-height:30px;color:#FFE1F2}.artifact-score span{font-size:11px;line-height:16px}.artifact-sets{flex:1;min-width:0}.artifact-set{display:flex;align-items:center;gap:7px;font-size:12px;line-height:20px}.artifact-set img{width:28px;height:28px;object-fit:contain}.artifact-set span{overflow-wrap:anywhere}
.artifact-mini-grid{display:grid;grid-template-columns:repeat(6,minmax(0,1fr));gap:6px;margin-top:8px}.artifact-mini{height:52px;padding:5px 4px;border:1px solid;border-radius:10px;text-align:center}.artifact-mini span{display:block;font-size:10px;line-height:15px;color:#DDE4F7;white-space:nowrap}.artifact-mini b{display:block;font-size:13px;line-height:18px;color:#FFE3F3}.artifact-mini em{display:block;font-size:9px;line-height:12px;font-style:normal;color:#DDE4F7}
.damage-list{display:flex;flex-direction:column;gap:6px}.damage-row{min-height:46px;display:grid;grid-template-columns:30px minmax(0,1fr) 94px 94px;align-items:center;gap:8px;padding:6px 10px;border:1px solid rgba(199,195,255,.32);border-radius:11px;background:rgba(16,20,44,.22)}.damage-row.active{border-color:rgba(255,209,237,.88);background:rgba(116,72,128,.36);box-shadow:inset 0 0 0 1px rgba(255,227,243,.18)}.damage-row-text{grid-template-columns:30px minmax(0,1fr) 140px;min-height:38px}.damage-index{font-size:11px;color:#D7DEF4}.damage-title{font-size:12px;line-height:18px;overflow-wrap:anywhere}.damage-number{text-align:right}.damage-number span{display:block;font-size:9px;line-height:12px;color:#DDE4F7}.damage-number b{display:block;font-size:14px;line-height:18px;color:#FFF0F8;font-variant-numeric:tabular-nums;white-space:nowrap}.damage-text{text-align:right;font-size:13px;line-height:18px;font-weight:700;color:#FFF0F8;font-variant-numeric:tabular-nums;white-space:nowrap}.damage-notes{margin-top:8px}.damage-note{font-size:11px;line-height:18px;color:#E0E5F7;overflow-wrap:anywhere}
.damage-matrix{margin:0 var(--grid-pad);padding:10px 12px;border:1px solid rgba(199,195,255,.32);border-radius:13px;background:rgba(16,20,44,.22)}.matrix-basic{height:34px;display:flex;align-items:center;gap:10px;padding:0 2px}.matrix-basic span{min-width:0;flex:1;font-size:12px;line-height:17px;font-weight:700;overflow-wrap:anywhere}.matrix-basic b{font-size:15px;line-height:20px;color:#FFF0F8;font-variant-numeric:tabular-nums;white-space:nowrap}.matrix-basic em{font-style:normal;font-size:11px;line-height:16px;color:#DDE4F7;white-space:nowrap}.matrix-table{margin-top:8px;border-top:1px solid rgba(199,195,255,.22)}.matrix-row{height:34px;display:flex;align-items:center;gap:5px;border-bottom:1px solid rgba(199,195,255,.14)}.matrix-row:last-child{border-bottom:0}.matrix-head{height:38px;color:#E1DBFA}.matrix-label{flex:0 0 82px;min-width:0;font-size:10px;line-height:14px;color:#DDE4F7;overflow-wrap:anywhere}.matrix-head .matrix-label{font-size:11px;line-height:15px;font-weight:700;color:#E1DBFA}.matrix-cell{flex:1;min-width:0;text-align:center}.matrix-cell b{display:block;font-size:12px;line-height:16px;font-variant-numeric:tabular-nums;white-space:nowrap}.matrix-cell em{display:block;font-style:normal;font-size:9px;line-height:12px;color:#DDE4F7;font-variant-numeric:tabular-nums;white-space:nowrap}.matrix-head-cell{flex:1;min-width:0;text-align:center}.matrix-head-cell b{display:block;font-size:10px;line-height:14px;white-space:nowrap}.matrix-head-cell em{display:block;font-style:normal;font-size:9px;line-height:12px;color:#DDE4F7;white-space:nowrap}.matrix-cell.up b{color:#8CF0C0}.matrix-cell.down b{color:#FF9FB1}.matrix-cell.same b{color:#F3E9FF}.matrix-cell.na b{color:#AEB6D2}
.damage-list.compact{gap:3px}.damage-list.compact .damage-row{min-height:32px;padding:3px 8px;grid-template-columns:26px minmax(0,1fr) 88px 88px;gap:6px}.damage-list.compact .damage-row.damage-row-text{min-height:28px;grid-template-columns:26px minmax(0,1fr) 120px}.damage-list.compact .damage-index{font-size:10px}.damage-list.compact .damage-title{font-size:11px;line-height:15px}.damage-list.compact .damage-number span{font-size:8px;line-height:10px}.damage-list.compact .damage-number b{font-size:12px;line-height:15px}.damage-list.compact .damage-text{font-size:12px;line-height:16px}
.artifact-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:10px}.artifact-card{height:218px;padding:10px;border:1px solid;border-radius:14px}.artifact-head{height:20px;display:flex;align-items:center;justify-content:space-between;gap:8px}.artifact-position{font-size:12px;font-weight:700}.artifact-mark{font-size:12px;color:#FFE3F3;white-space:nowrap}.artifact-equip{margin-top:8px;height:44px;display:flex;align-items:center;gap:9px}.artifact-equip img{width:42px;height:42px;flex:0 0 42px;object-fit:contain}.artifact-equip-name{min-width:0}.artifact-equip-name b{display:block;font-size:12px;line-height:17px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}.artifact-equip-name span{display:block;margin-top:2px;font-size:10px;line-height:15px;color:#DDE4F7;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}.artifact-main{margin-top:8px;height:30px;display:flex;align-items:center;justify-content:space-between;padding:4px 8px;border-radius:8px;background:rgba(235,185,219,.18);font-size:12px}.artifact-main b{color:#FFF0F8}.artifact-lines{margin-top:6px}.artifact-line{height:20px;display:flex;align-items:center;justify-content:space-between;font-size:11px;line-height:20px}.artifact-line span{color:#DDE4F7}.artifact-line b{font-weight:600;color:#F7F4FF;font-variant-numeric:tabular-nums}.rule-note{margin-top:12px;font-size:11px;line-height:18px;color:#E0E5F7;overflow-wrap:anywhere}
.character-grid{display:grid;grid-template-columns:repeat(5,minmax(0,1fr));gap:10px}.character-card{position:relative;height:110px;padding:8px;border:1px solid;border-radius:13px;text-align:center}.character-card.five{border-color:rgba(255,215,155,.52)}.character-card.four{border-color:rgba(205,184,255,.42)}.character-face{width:36px;height:36px;object-fit:contain;border-radius:10px;background:rgba(255,255,255,.10)}.character-name{height:32px;margin-top:4px;display:flex;align-items:center;justify-content:center;font-size:12px;line-height:16px;font-weight:700;overflow-wrap:anywhere}.character-meta{margin-top:3px;height:16px;font-size:10px;line-height:16px;color:#E1E6F7;white-space:nowrap}.character-new{position:absolute;top:5px;right:5px;padding:0 4px;border-radius:999px;background:rgba(255,220,238,.90);color:#3D294B;font-size:8px;line-height:13px;font-weight:700;text-shadow:none}
.uid-section{margin-bottom:0}.uid-rows{display:flex;flex-direction:column;gap:8px}.uid-row{height:64px;display:flex;align-items:center;gap:10px;padding:8px 11px;border:1px solid;border-radius:12px}.uid-face{width:42px;height:42px;flex:0 0 42px;object-fit:contain;border-radius:11px;background:rgba(255,255,255,.10)}.uid-copy{flex:1;min-width:0}.uid-name{font-size:13px;line-height:18px;font-weight:700;overflow-wrap:anywhere}.uid-meta{margin-top:3px;font-size:11px;line-height:16px;color:#DDE4F7}.empty-binding{height:64px;display:flex;align-items:center;justify-content:center;padding:8px 12px;border:1px dashed;border-radius:12px;font-size:12px;line-height:18px;text-align:center;color:#E0E5F7}
.usage{margin-top:14px}.usage p{font-size:12px;line-height:22px;color:#E3E7F8;overflow-wrap:anywhere}.footer{margin-top:14px}.footer .index{color:#F2DDF3;font-size:11px}
.plan-switch{margin:8px var(--grid-pad) 0;height:32px;display:flex;flex-wrap:nowrap;align-items:center;gap:6px;padding:0 10px;border:1px solid rgba(199,195,255,.32);border-radius:11px;background:rgba(16,20,44,.22)}
.plan-switch-label{flex:0 0 auto;font-size:11px;line-height:15px;font-weight:700;color:#E1DBFA;white-space:nowrap}
.plan-chip{flex:0 0 auto;min-width:26px;height:20px;padding:0 6px;display:inline-flex;align-items:center;justify-content:center;border-radius:999px;border:1px solid rgba(199,195,255,.42);background:rgba(16,20,44,.30);font-size:10px;line-height:14px;color:#DDE4F8;font-variant-numeric:tabular-nums;white-space:nowrap}
.plan-chip.active{border-color:rgba(255,209,237,.88);background:rgba(116,72,128,.46);color:#FFF0F8}
.plan-chip.text{border-style:dashed}
.plan-chip.more{border-style:dotted;color:#AEB6D2}
.plan-switch-current{flex:1 1 auto;min-width:0;font-size:11px;line-height:15px;color:#E3E7F8;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.plan-switch-command{flex:0 0 auto;font-size:10px;line-height:14px;color:#D8DEF3;white-space:nowrap}
`

var parseNativeProfileTemplate = sync.OnceValues(func() (*sdk.HTMLTemplate, error) {
	return sdk.ParseHTMLTemplate("miao.profile.native.detail", nativeProfileTemplateText)
})
var parseNativeProfileListTemplate = sync.OnceValues(func() (*sdk.HTMLTemplate, error) {
	return sdk.ParseHTMLTemplate("miao.profile.native.list", nativeProfileListTemplateText)
})
var parseNativeUIDListTemplate = sync.OnceValues(func() (*sdk.HTMLTemplate, error) {
	return sdk.ParseHTMLTemplate("miao.profile.native.uid", nativeUIDListTemplateText)
})

func (nativeProfileView) PosterCSS() template.CSS {
	return template.CSS(pluginkit.PosterGlassCSS + nativeGlassCSS)
}
func (nativeProfileListView) PosterCSS() template.CSS {
	return template.CSS(pluginkit.PosterGlassCSS + nativeGlassCSS)
}
func (nativeUIDListView) PosterCSS() template.CSS {
	return template.CSS(pluginkit.PosterGlassCSS + nativeGlassCSS)
}

func nativeIllustrationBackgroundCSS(uri string) template.CSS {
	if uri == "" {
		return "none"
	}
	return template.CSS(`url("` + uri + `")`)
}

func (view nativeProfileListView) BackgroundCSS() template.CSS {
	return nativeIllustrationBackgroundCSS(view.HeroURI)
}

func (view nativeUIDListView) BackgroundCSS() template.CSS {
	return nativeIllustrationBackgroundCSS(view.HeroURI)
}

func (view nativeProfileView) BackgroundCSS() template.CSS {
	if view.SplashURI == "" {
		return "none"
	}
	return template.CSS(`url("` + string(view.SplashURI) + `")`)
}

func nativeJoinLabels(parts ...string) string {
	labels := make([]string, 0, len(parts))
	for _, part := range parts {
		if label := strings.TrimSpace(part); label != "" {
			labels = append(labels, label)
		}
	}
	return strings.Join(labels, " · ")
}

func (view nativeProfileView) Subtitle() string {
	uid := ""
	if view.UID != "" {
		uid = "UID " + view.UID
	}
	return nativeJoinLabels(view.ElemLabel, fmt.Sprintf("Lv.%d", view.Level), view.ConsLabel(), view.GameName(), uid)
}

func (view nativeArtisView) ClassLabel() string {
	return nativeJoinLabels(view.MarkClass, view.ClassTitle)
}

func (view nativeProfileView) GameName() string {
	if view.Game == "sr" {
		return "星穹铁道"
	}
	return "原神"
}

func (view nativeProfileView) ConsLabel() string {
	if view.Game == "sr" {
		return fmt.Sprintf("%d魂", view.Cons)
	}
	return fmt.Sprintf("%d命", view.Cons)
}

func (view nativeProfileView) WeaponRefineLabel() string {
	if view.Game == "sr" {
		return fmt.Sprintf("叠%d", view.Weapon.Affix)
	}
	return fmt.Sprintf("精%d", view.Weapon.Affix)
}

func (view nativeProfileListView) GameName() string {
	if view.Game == "sr" {
		return "星穹铁道"
	}
	return "原神"
}

func (view nativeProfileListView) Total() int { return len(view.Characters) }

func (character nativeProfileListCharacter) StarClass() string {
	if character.Star == 5 {
		return "five"
	}
	return "four"
}

func (view nativeUIDListView) EmptyText(game string) string {
	if game == "sr" {
		return "暂无绑定，发送 #星铁绑定<UID> 添加星铁账号"
	}
	return "暂无绑定，发送 #绑定<UID> 添加原神账号"
}

func (p *plugin) cardBackground(ctx context.Context, c *sdk.Context) BackgroundImage {
	if p.backgroundOrigin == nil || c == nil || c.Event == nil {
		return BackgroundImage{}
	}
	return p.backgroundOrigin(ctx, BackgroundImageRequest{
		AccountID: profileBindingAccountID(c), GroupID: c.Event.GroupID, UserID: c.Event.UserID, Store: c.Store,
	})
}

func (p *plugin) nativeURI(ref string) template.URL {
	if ref == "" || p.nativeAssets == nil {
		return ""
	}
	uri, err := p.nativeAssets.URI(p.resourceRoot, ref)
	if err != nil {
		return ""
	}
	return template.URL(uri)
}

func (p *plugin) renderNativeProfileDocument(view nativeProfileView) (string, int, error) {
	view.SplashURI = p.nativeURI(view.Splash)
	if view.SplashURI == "" && view.FallbackSplash != "" && view.FallbackSplash != view.Splash {
		view.Splash = view.FallbackSplash
		view.SplashURI = p.nativeURI(view.Splash)
	}
	view.FaceURI = p.nativeURI(view.Face)
	view.Weapon.IconURI = p.nativeURI(view.Weapon.Img)
	for index := range view.Artis.Sets {
		view.Artis.Sets[index].IconURI = p.nativeURI(view.Artis.Sets[index].Img)
	}
	for index := range view.Artis.Pieces {
		view.Artis.Pieces[index].IconURI = p.nativeURI(view.Artis.Pieces[index].Img)
	}
	parsed, err := parseNativeProfileTemplate()
	if err != nil {
		return "", 0, err
	}
	document, err := parsed.Render(view)
	if err != nil {
		return "", 0, err
	}
	if len(document) >= maxNativeCardHTMLBytes {
		return "", 0, fmt.Errorf("native profile HTML exceeds %d bytes", maxNativeCardHTMLBytes)
	}
	return document, nativeProfileCardHeight(view), nil
}

func (p *plugin) renderNativeProfileListDocument(view nativeProfileListView) (string, int, error) {
	for index := range view.Characters {
		view.Characters[index].FaceURI = p.nativeURI(view.Characters[index].Face)
	}
	parsed, err := parseNativeProfileListTemplate()
	if err != nil {
		return "", 0, err
	}
	document, err := parsed.Render(view)
	if err != nil {
		return "", 0, err
	}
	if len(document) >= maxNativeCardHTMLBytes {
		return "", 0, fmt.Errorf("native profile list HTML exceeds %d bytes", maxNativeCardHTMLBytes)
	}
	return document, nativeProfileListCardHeight(view), nil
}

func (p *plugin) renderNativeUIDListDocument(view nativeUIDListView) (string, int, error) {
	for gameIndex := range view.Games {
		for entryIndex := range view.Games[gameIndex].Entries {
			view.Games[gameIndex].Entries[entryIndex].FaceURI = p.nativeURI(view.Games[gameIndex].Entries[entryIndex].Face)
		}
	}
	parsed, err := parseNativeUIDListTemplate()
	if err != nil {
		return "", 0, err
	}
	document, err := parsed.Render(view)
	if err != nil {
		return "", 0, err
	}
	if len(document) >= maxNativeCardHTMLBytes {
		return "", 0, fmt.Errorf("native UID list HTML exceeds %d bytes", maxNativeCardHTMLBytes)
	}
	return document, nativeUIDListCardHeight(view), nil
}

const (
	nativeOuterHeight      = 88 // body 48 + container vertical padding 40
	nativeHeaderHeight     = 74
	nativeStatsHeight      = 87
	nativeSectionHeight    = 44
	nativeWeaponHeight     = 68
	nativeFooterHeight     = 46
	nativeUsageOneHeight   = 50
	nativeUsageTwoHeight   = 72
	nativeUsageThreeHeight = 94
	nativeArtifactSummaryH = 82
	nativeArtifactMiniH    = 60
	nativeArtifactCardH    = 218
	nativeCharacterCardH   = 110
	nativeUIDRowHeight     = 64
	nativeUsageToFooterGap = 14
	// nativeDamagePlanSwitchHeight is the measured plan-switcher block: 8px
	// top margin plus the 32px border-box row (real Chromium, ADR 0022).
	nativeDamagePlanSwitchHeight = 40
)

func nativeGridRows(count, columns int) int {
	if count <= 0 {
		return 0
	}
	return (count + columns - 1) / columns
}

func nativeGridHeight(count, columns, itemHeight, gap int) int {
	rows := nativeGridRows(count, columns)
	if rows == 0 {
		return 0
	}
	return rows*itemHeight + (rows-1)*gap
}

func nativeDamageMatrixHeight(rows int) int {
	if rows <= 0 {
		return 0
	}
	return 20 + 34 + 8 + 38 + rows*34 + 3
}

func nativeDamageListHeight(view nativeProfileView, count int) int {
	if count <= 0 {
		return 0
	}
	gap, rowHeight := 6, 46
	if view.Mode == "dmg" {
		// Real Chromium rows are 33 CSS px: 15px line + 6px padding + 2px border,
		// with min-height 32 only as a floor.
		gap, rowHeight = 3, 33
	}
	height := 0
	for index := 0; index < count && index < len(view.Damage); index++ {
		itemHeight := rowHeight
		if view.Mode == "dmg" && view.Damage[index].Type == "text" {
			itemHeight = 28
		}
		if index > 0 {
			height += gap
		}
		height += itemHeight
	}
	return height
}

func nativeProfileCardHeight(view nativeProfileView) int {
	height := nativeOuterHeight + nativeHeaderHeight
	if view.Mode == "artis" {
		height += nativeStatsHeight
		height += nativeSectionHeight + nativeArtifactSummaryH
		artifactHeight := nativeGridHeight(len(view.Artis.Pieces), 2, nativeArtifactCardH, 10)
		if len(view.Artis.Pieces) == 0 {
			artifactHeight = nativeUIDRowHeight
		}
		height += nativeSectionHeight + artifactHeight
		height += 30 // scoring rule margin + one 18px line
		return height + nativeUsageOneHeight + nativeUsageToFooterGap + nativeFooterHeight
	}
	if view.Weapon.Present {
		height += nativeWeaponHeight
	}
	height += nativeSectionHeight + nativeGridHeight(len(view.Attributes), 4, 62, 8)
	talentHeight := nativeGridHeight(len(view.Talents), 3, 48, 8)
	if len(view.Talents) == 0 {
		talentHeight = nativeUIDRowHeight
	}
	height += nativeSectionHeight + talentHeight
	height += nativeSectionHeight + nativeArtifactSummaryH
	if view.Mode == "profile" && len(view.Artis.Pieces) > 0 {
		height += nativeArtifactMiniH
	}
	damageCount := len(view.Damage)
	if view.Mode == "profile" && damageCount > 3 {
		damageCount = 3
	}
	damageHeight := nativeDamageListHeight(view, damageCount)
	if damageCount == 0 {
		damageHeight = nativeUIDRowHeight
	}
	height += nativeSectionHeight + damageHeight
	if view.Mode == "dmg" && len(view.DamagePlans) > 0 {
		height += nativeDamagePlanSwitchHeight
	}
	if view.Mode == "dmg" && len(view.DamageMatrix) > 0 {
		height += nativeSectionHeight + nativeDamageMatrixHeight(len(view.DamageMatrix))
	}
	if len(view.DamageNotes) > 0 {
		height += 8
		units := 106
		if view.Mode == "dmg" {
			// 108 half-width units matches the 652px, 11px note column measured in
			// Chromium; 106 over-counts Hutao's long CN/ASCII mixed notes by two lines.
			units = 108
		}
		for _, note := range view.DamageNotes {
			height += nativeWrappedLines(note, units) * 18
		}
	}
	return height + nativeUsageOneHeight + nativeUsageToFooterGap + nativeFooterHeight
}

func nativeProfileListCardHeight(view nativeProfileListView) int {
	characterHeight := nativeGridHeight(len(view.Characters), 5, nativeCharacterCardH, 10)
	if len(view.Characters) == 0 {
		characterHeight = nativeUIDRowHeight
	}
	return nativeOuterHeight + nativeHeaderHeight + nativeStatsHeight +
		nativeSectionHeight + characterHeight + nativeUsageThreeHeight + nativeUsageToFooterGap + nativeFooterHeight
}

func nativeUIDListCardHeight(view nativeUIDListView) int {
	height := nativeOuterHeight + nativeHeaderHeight + nativeStatsHeight
	for _, game := range view.Games {
		height += nativeSectionHeight
		count := len(game.Entries)
		if count == 0 {
			height += nativeUIDRowHeight
		} else {
			height += nativeGridHeight(count, 1, nativeUIDRowHeight, 8)
		}
	}
	return height + nativeUsageTwoHeight + nativeUsageToFooterGap + nativeFooterHeight
}

// nativeWrappedLines uses terminal-style units: full-width CJK runes count two,
// ASCII count one. The templates wrap anywhere at the corresponding CSS width.
func nativeWrappedLines(text string, units int) int {
	if text == "" {
		return 1
	}
	lines, current := 1, 0
	for _, r := range text {
		width := 1
		if r > 0xFF || utf8.RuneLen(r) > 1 {
			width = 2
		}
		if current > 0 && current+width > units {
			lines++
			current = 0
		}
		current += width
	}
	return int(math.Max(1, float64(lines)))
}

func nativeProfileText(view nativeProfileView) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "%s · %s · UID %s\n", view.Name, view.GameName(), view.UID)
	fmt.Fprintf(&builder, "Lv.%d · %s · %s", view.Level, view.ConsLabel(), view.ElemLabel)
	if view.DataSource != "" || view.UpdateTime != "" {
		fmt.Fprintf(&builder, "\n数据源 %s · 更新 %s", view.DataSource, view.UpdateTime)
	}
	if view.Weapon.Present {
		fmt.Fprintf(&builder, "\n武器 %s · Lv.%d · %s", view.Weapon.Name, view.Weapon.Level, view.WeaponRefineLabel())
	}
	if len(view.Attributes) > 0 {
		builder.WriteString("\n【核心属性】")
		for _, attr := range view.Attributes {
			fmt.Fprintf(&builder, "\n%s %s", attr.Label, attr.Value)
		}
	}
	if len(view.Talents) > 0 {
		builder.WriteString("\n【天赋】")
		for _, talent := range view.Talents {
			fmt.Fprintf(&builder, " %s Lv.%d；", talent.Label, talent.Level)
		}
	}
	if view.Artis.Mark != "" || len(view.Artis.Pieces) > 0 {
		fmt.Fprintf(&builder, "\n圣遗物总分 %s（%s）", view.Artis.Mark, view.Artis.MarkClass)
		for _, piece := range view.Artis.Pieces {
			fmt.Fprintf(&builder, "\n%s %s +%d：%s分/%s；主词条 %s %s", piece.PositionName, piece.Name, piece.Level, piece.Mark, piece.MarkClass, piece.Main.Label, piece.Main.Value)
			for _, line := range piece.Lines {
				fmt.Fprintf(&builder, "；%s %s", line.Label, line.Value)
			}
		}
	}
	if len(view.Damage) > 0 {
		builder.WriteString("\n【伤害计算】")
		for _, row := range view.Damage {
			if row.Type == "text" {
				value := row.Damage
				if value == "" {
					value = row.Average
				}
				fmt.Fprintf(&builder, "\n%s：%s", row.Title, value)
				continue
			}
			fmt.Fprintf(&builder, "\n%s：暴击 %s / 期望 %s", row.Title, row.Damage, row.Average)
		}
		if view.Mode == "dmg" && len(view.DamagePlans) > 0 {
			if view.DamagePlanActive != "" {
				fmt.Fprintf(&builder, "\n【方案切换】当前 %s；发送 %s 切换", view.DamagePlanActive, view.DamagePlanCommand)
			} else {
				fmt.Fprintf(&builder, "\n【方案切换】发送 %s 切换", view.DamagePlanCommand)
			}
		}
	}
	return builder.String()
}

func nativeProfileListText(view nativeProfileListView) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "#面板列表 · UID %s · %s · %s\n共 %d 名角色，本次更新 %d 名", view.UID, view.ServiceName, view.GameName(), len(view.Characters), view.Updated)
	for _, character := range view.Characters {
		cons := "命"
		if view.Game == "sr" {
			cons = "魂"
		}
		fmt.Fprintf(&builder, "\n%s Lv.%d · %d星 · %d%s", character.Name, character.Level, character.Star, character.Cons, cons)
		if character.IsNew {
			builder.WriteString(" · 本次更新")
		}
	}
	return builder.String()
}

var nativeProfileTemplateText = `<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8"><style>{{.PosterCSS}}</style></head><body>
<div class="backdrop" aria-hidden="true" {{if .SplashURI}}style="background-image:linear-gradient(180deg,rgba(10,14,34,.20) 0%,rgba(10,14,34,.38) 52%,rgba(10,14,34,.58) 100%),{{.BackgroundCSS}}"{{end}}></div>
<div class="container native-card">
<div class="header"><div class="title">{{.Name}}</div><div class="subtitle">{{.Subtitle}}</div></div>
{{if eq .Mode "artis"}}
<div class="stats"><div class="stat"><b>{{.Artis.Mark}}</b><span>总评分</span></div><div class="stat"><b>{{.Artis.MarkClass}}</b><span>总评级</span></div><div class="stat"><b>{{len .Artis.Sets}}</b><span>激活套装</span></div></div>
<div class="native-section">套装效果</div><div class="artifact-summary-box"><div class="artifact-score"><b>{{.Artis.MarkClass}}</b><span>{{.Artis.ClassTitle}}</span></div><div class="artifact-sets">{{range .Artis.Sets}}<div class="artifact-set">{{if .IconURI}}<img src="{{.IconURI}}" alt="">{{end}}<span>{{.Name}} · {{.Count}} 件</span></div>{{else}}<div class="artifact-set"><span>未激活套装效果</span></div>{{end}}</div></div>
<div class="native-section">逐件评分与词条</div><div class="artifact-grid">{{range .Artis.Pieces}}<div class="artifact-card"><div class="artifact-head"><span class="artifact-position">{{.PositionName}}</span><span class="artifact-mark">{{.Mark}} · {{.MarkClass}}</span></div><div class="artifact-equip">{{if .IconURI}}<img src="{{.IconURI}}" alt="">{{end}}<div class="artifact-equip-name"><b>{{.Name}}</b><span>{{.Set}} · +{{.Level}}</span></div></div><div class="artifact-main"><span>{{.Main.Label}}</span><b>{{.Main.Value}}</b></div><div class="artifact-lines">{{range .Lines}}<div class="artifact-line"><span>{{.Label}}</span><b>{{.Value}}</b></div>{{end}}</div></div>{{else}}<div class="empty-binding">暂无可展示的圣遗物或遗器</div>{{end}}</div>
<div class="rule-note">评分规则：{{if .Artis.ClassTitle}}{{.Artis.ClassTitle}} · {{end}}仅用于当前角色配装参考</div>
<div class="usage"><p>发送 #&lt;角色&gt;面板 查看属性，#&lt;角色&gt;伤害 查看伤害计算</p></div><div class="footer" id="ready"><span>OTONASHI · 音无</span><span class="index">ARTIFACTS · 圣遗物评分</span></div>
{{else}}
{{if .Weapon.Present}}<div class="weapon-strip">{{if .Weapon.IconURI}}<img class="weapon-icon" src="{{.Weapon.IconURI}}" alt="">{{end}}<div class="weapon-copy"><div class="weapon-name">{{.Weapon.Name}}</div><div class="weapon-meta">Lv.{{.Weapon.Level}} · {{.WeaponRefineLabel}}</div></div><div class="weapon-source">{{.DataSource}}<br>{{.UpdateTime}}</div></div>{{end}}
<div class="native-section">核心属性</div><div class="attr-grid">{{range .Attributes}}<div class="attr-tile{{if .Emphasis}} emphasis{{end}}"><span>{{.Label}}</span><b>{{.Value}}</b></div>{{end}}</div>
<div class="native-section">天赋等级</div><div class="talent-strip">{{range .Talents}}<div class="talent-item"><span>{{.Label}}</span><b>Lv.{{.Level}}</b></div>{{else}}<div class="empty-binding">暂无天赋数据</div>{{end}}</div>
<div class="native-section">圣遗物简评</div><div class="artifact-summary-box"><div class="artifact-score"><b>{{.Artis.Mark}}</b><span>{{.Artis.ClassLabel}}</span></div><div class="artifact-sets">{{range .Artis.Sets}}<div class="artifact-set">{{if .IconURI}}<img src="{{.IconURI}}" alt="">{{end}}<span>{{.Name}} · {{.Count}} 件</span></div>{{else}}<div class="artifact-set"><span>未激活套装效果</span></div>{{end}}</div></div>
{{if and (eq .Mode "profile") (.Artis.Pieces)}}<div class="artifact-mini-grid">{{range .Artis.Pieces}}<div class="artifact-mini"><span>{{.PositionName}}</span><b>{{.Mark}}</b><em>{{.MarkClass}}</em></div>{{end}}</div>{{end}}
<div class="native-section">{{if eq .Mode "dmg"}}伤害计算列表{{else}}核心伤害{{end}}</div><div class="damage-list{{if eq .Mode "dmg"}} compact{{end}}">{{range $index, $row := .Damage}}{{if or (ne $.Mode "profile") (lt $index 3)}}<div class="damage-row{{if $row.Active}} active{{end}}{{if eq $row.Type "text"}} damage-row-text{{end}}"><span class="damage-index">#{{$row.Index}}</span><span class="damage-title">{{$row.Title}}</span>{{if eq $row.Type "text"}}<span class="damage-text">{{if $row.Damage}}{{$row.Damage}}{{else}}{{$row.Average}}{{end}}</span>{{else}}<span class="damage-number"><span>暴击</span><b>{{$row.Damage}}</b></span><span class="damage-number"><span>期望</span><b>{{$row.Average}}</b></span>{{end}}</div>{{end}}{{else}}<div class="empty-binding">当前角色暂无伤害计算规则</div>{{end}}</div>
{{if and (eq .Mode "dmg") .DamagePlans}}<div class="plan-switch"><span class="plan-switch-label">方案切换</span>{{range .DamagePlans}}<span class="plan-chip{{if .Active}} active{{end}}{{if .Text}} text{{end}}">#{{.Index}}</span>{{end}}{{if .DamagePlanOverflow}}<span class="plan-chip more">+{{.DamagePlanOverflow}}</span>{{end}}{{if .DamagePlanActive}}<span class="plan-switch-current">{{.DamagePlanActive}}</span>{{end}}<span class="plan-switch-command">{{.DamagePlanCommand}}</span></div>{{end}}
{{if and (eq .Mode "dmg") .DamageMatrix}}<div class="native-section">圣遗物词条收益</div><div class="damage-matrix"><div class="matrix-basic"><span>{{.DamageCfg.Title}}{{if and .DamageCfg.BasicTitle (ne .DamageCfg.BasicTitle .DamageCfg.Title)}} · {{.DamageCfg.BasicTitle}}{{end}}</span><b>{{.DamageCfg.BasicDamage}}</b><em>期望 {{.DamageCfg.BasicAverage}}</em></div><div class="matrix-table"><div class="matrix-row matrix-head"><span class="matrix-label">基准</span>{{range .DamageCfg.Attrs}}<span class="matrix-head-cell"><b>{{.Title}}</b><em>{{.Step}}</em></span>{{end}}</div>{{range .DamageMatrix}}<div class="matrix-row"><span class="matrix-label">{{.Label}}</span>{{range .Cells}}<span class="matrix-cell {{.Tone}}">{{if eq .Type "na"}}<b>-</b>{{else}}<b>{{.Value}}</b><em>{{.Damage}} / {{.Average}}</em>{{end}}</span>{{end}}</div>{{end}}</div></div>{{end}}
{{if .DamageNotes}}<div class="damage-notes">{{range .DamageNotes}}<p class="damage-note">{{.}}</p>{{end}}</div>{{end}}
<div class="usage"><p>{{if eq .Mode "dmg"}}发送 #&lt;角色&gt;伤害N 可指定计算项；#&lt;角色&gt;圣遗物 查看逐件评分{{else}}发送 #&lt;角色&gt;伤害 查看完整计算，#&lt;角色&gt;圣遗物 查看逐件评分{{end}}</p></div><div class="footer" id="ready"><span>OTONASHI · 音无</span><span class="index">{{if eq .Mode "dmg"}}DAMAGE CALC{{else}}PROFILE DETAIL{{end}}</span></div>
{{end}}
</div></body></html>`

var nativeProfileListTemplateText = `<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8"><style>{{.PosterCSS}}.backdrop{background-color:#242e64;background-image:linear-gradient(160deg,rgba(22,28,64,.14) 0%,rgba(255,255,255,.04) 55%,rgba(22,28,64,.10) 100%),{{.BackgroundCSS}},linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%);background-size:cover}</style></head><body><div class="backdrop" aria-hidden="true"></div><div class="container">
<div class="header"><div class="title">#面板列表</div><div class="subtitle">UID {{.UID}} · {{.ServiceName}} · {{.GameName}}</div></div>
<div class="stats"><div class="stat"><b>{{.Total}}</b><span>总角色数</span></div><div class="stat"><b>{{.Updated}}</b><span>本次更新数</span></div><div class="stat"><b>{{.GameName}}</b><span>游戏分区</span></div></div>
<div class="native-section">已收录角色</div><div class="character-grid">{{range .Characters}}<div class="character-card {{.StarClass}}">{{if .IsNew}}<span class="character-new">NEW</span>{{end}}{{if .FaceURI}}<img class="character-face" src="{{.FaceURI}}" alt="">{{end}}<div class="character-name">{{.Name}}</div><div class="character-meta">Lv.{{.Level}} · {{.Cons}}{{if eq $.Game "sr"}}魂{{else}}命{{end}}</div></div>{{else}}<div class="empty-binding">暂无角色，请先发送 #更新面板</div>{{end}}</div>
<div class="usage"><p>#&lt;角色&gt;面板：属性与配装简评</p><p>#&lt;角色&gt;伤害：完整伤害计算</p><p>#&lt;角色&gt;圣遗物：逐件评分（星铁可用“遗器”）</p></div><div class="footer" id="ready"><span>OTONASHI · 音无</span><span class="index">PROFILE LIST</span></div></div></body></html>`

var nativeUIDListTemplateText = `<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8"><style>{{.PosterCSS}}.backdrop{background-color:#242e64;background-image:linear-gradient(160deg,rgba(22,28,64,.14) 0%,rgba(255,255,255,.04) 55%,rgba(22,28,64,.10) 100%),{{.BackgroundCSS}},linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%);background-size:cover}</style></head><body><div class="backdrop" aria-hidden="true"></div><div class="container">
<div class="header"><div class="title">#uid 绑定列表</div><div class="subtitle">GENSHIN / STAR RAIL · 当前账号 UID 管理</div></div>
<div class="stats"><div class="stat"><b>{{.GSCount}}</b><span>原神已绑数</span></div><div class="stat"><b>{{.SRCount}}</b><span>星铁已绑数</span></div><div class="stat"><b>{{.Total}}</b><span>总绑定数</span></div></div>
{{range .Games}}<div class="native-section uid-section">{{.Name}}</div><div class="uid-rows">{{range .Entries}}<div class="uid-row">{{if .FaceURI}}<img class="uid-face" src="{{.FaceURI}}" alt="">{{end}}<div class="uid-copy"><div class="uid-name">{{if .Name}}{{.Name}}{{else}}未刷新玩家信息{{end}}</div><div class="uid-meta">UID {{.UID}} · Lv.{{.Level}}</div></div>{{if .Current}}<span class="pill">当前使用</span>{{end}}</div>{{else}}<div class="empty-binding">{{$.EmptyText .Key}}</div>{{end}}</div>{{end}}
<div class="usage"><p>#uid+序号 切换 · #删除uid+序号 删除 · #解绑 清空当前游戏</p><p>星铁使用 *uid / *绑定；返回 #面板帮助 查看完整说明</p></div><div class="footer" id="ready"><span>OTONASHI · 音无</span><span class="index">UID BINDINGS</span></div></div></body></html>`
