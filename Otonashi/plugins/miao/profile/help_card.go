package profile

import (
	"context"
	"html/template"
	"regexp"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	profileHelpHeight = 967 + nativeUsageToFooterGap
	// profileHelpCardVersion must be bumped whenever the help template or layout
	// changes shape, so a cached PNG from the old template cannot be served.
	profileHelpCardVersion = "1"
	profileHelpPNGEntries  = 4
	profileHelpPNGBytes    = 16 << 20
	profileHelpPNGTTL      = 30 * time.Minute
)

var profileHelpRulePattern = regexp.MustCompile(`(?i)^#(?:面板|miao)(?:帮助|菜单)$`)

type profileHelpStat struct {
	Value string
	Label string
}

type profileHelpRow struct {
	Name string
	Pill string
	Desc string
}

type profileHelpSection struct {
	Name string
	Rows []profileHelpRow
}

type profileHelpCardData struct {
	Stats    []profileHelpStat
	Sections []profileHelpSection
	Usage    []string
	HeroURI  string
}

func (profileHelpCardData) PosterCSS() template.CSS {
	return template.CSS(pluginkit.PosterGlassCSS)
}

func (data profileHelpCardData) BackgroundCSS() template.CSS {
	return nativeIllustrationBackgroundCSS(data.HeroURI)
}

var parseProfileHelpTemplate = sync.OnceValues(func() (*sdk.HTMLTemplate, error) {
	return sdk.ParseHTMLTemplate("miao.profile.help", profileHelpTemplateText)
})

func profileHelpData() profileHelpCardData {
	return profileHelpCardData{
		Stats: []profileHelpStat{{Value: "2", Label: "游戏分区"}, {Value: "3", Label: "面板模式"}, {Value: "UID", Label: "多账号管理"}},
		Sections: []profileHelpSection{
			{Name: "面板与伤害", Rows: []profileHelpRow{
				{Name: "角色面板", Pill: "#<角色>面板", Desc: "核心属性、天赋、武器、圣遗物简评与伤害摘要"},
				{Name: "伤害计算", Pill: "#<角色>伤害[N]", Desc: "完整伤害列表；可选编号 N 高亮对应计算项"},
			}},
			{Name: "圣遗物与角色列表", Rows: []profileHelpRow{
				{Name: "圣遗物评分", Pill: "#<角色>圣遗物", Desc: "总分、评级、套装与每件主副词条；星铁可用 #<角色>遗器"},
				{Name: "面板列表", Pill: "#面板列表 / #更新面板", Desc: "查看累计角色列表，或从公开数据源刷新当前 UID"},
			}},
			{Name: "绑定与 UID 管理", Rows: []profileHelpRow{
				{Name: "绑定 UID", Pill: "#绑定<UID>", Desc: "绑定原神 UID；星铁使用 #星铁绑定<UID>"},
				{Name: "UID 列表", Pill: "#uid", Desc: "查看原神与星穹铁道的已绑定账号"},
				{Name: "切换 UID", Pill: "#uid+序号", Desc: "切换当前游戏的主 UID；星铁使用 *uid+序号"},
				{Name: "删除与解绑", Pill: "#删除uid+序号 / #解绑", Desc: "删除一个 UID，或清空当前游戏的绑定"},
			}},
		},
		Usage: []string{"角色名后可附 UID，例如 #雷电将军面板100000001", "返回 #音无帮助 查看全部功能", "数据来自公开面板服务，缓存会在 #更新面板 后失效"},
	}
}

const profileHelpText = `#面板帮助
【面板与伤害】
#<角色>面板[UID]：属性、天赋、武器、圣遗物简评与伤害摘要
#<角色>伤害[N][UID]：完整伤害计算，N 为可选编号
【圣遗物与列表】
#<角色>圣遗物[UID]（星铁也可用 #<角色>遗器）：逐件评分与主副词条
#面板列表[UID]：查看累计角色列表
#更新面板[UID]：刷新公开面板数据
【绑定与 UID 管理】
#绑定<UID> / #星铁绑定<UID>：绑定账号
#uid：查看绑定；#uid+序号：切换；#删除uid+序号：删除；#解绑：清空当前游戏绑定
返回 #音无帮助 查看全部功能`

var profileHelpTemplateText = `<!DOCTYPE html>
<html lang="zh-CN"><head><meta charset="utf-8"><style>
{{.PosterCSS}}
.backdrop{background-image:linear-gradient(160deg,rgba(22,28,64,.14) 0%,rgba(255,255,255,.04) 55%,rgba(22,28,64,.10) 100%),{{.BackgroundCSS}},linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%);background-size:cover}
.command-rows{display:flex;flex-direction:column;gap:6px}
.command-row{min-height:52px}
.usage{margin-top:14px}
.usage p{font-size:12px;line-height:22px;color:#E2E6F7;overflow-wrap:anywhere}
.footer{margin-top:14px}.footer .index{color:#F2DDF3}
</style></head><body>
<div class="backdrop" aria-hidden="true"></div>
<div class="container">
<div class="header"><div class="title">#面板帮助</div><div class="subtitle">MIAO PROFILE · 原神 / 星穹铁道角色面板</div></div>
<div class="stats">{{range .Stats}}<div class="stat"><b>{{.Value}}</b><span>{{.Label}}</span></div>{{end}}</div>
{{range .Sections}}<div class="section-title">{{.Name}}</div><div class="command-rows">{{range .Rows}}<div class="row command-row"><span class="copy"><span class="head"><strong class="name">{{.Name}}</strong><span class="pill">{{.Pill}}</span></span><span class="desc">{{.Desc}}</span></span></div>{{end}}</div>{{end}}
<div class="usage">{{range .Usage}}<p>{{.}}</p>{{end}}</div>
<div class="footer" id="ready"><span>OTONASHI · 音无</span><span class="index">PROFILE MENU</span></div>
</div></body></html>`

func (p *plugin) handleHelp(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if p.provider == nil || c == nil || c.Event == nil || c.Sender == nil {
		return sdk.Next, nil
	}
	text := profileEventText(c.Event)
	if !profileHelpRulePattern.MatchString(text) {
		return sdk.Next, nil
	}
	if profileYieldsToHigherPriority(c, text) {
		return sdk.Next, nil
	}
	if c.Render == nil {
		return p.replyProfileHelpText(ctx, c)
	}
	background := p.helpHero(ctx, c)
	cacheKey := pluginkit.CardPNGKey("miao.profile.help", profileHelpCardVersion, background.URI)
	if cached, ok := p.helpPNG.Get(cacheKey); ok {
		return p.replyProfileHelpImage(ctx, c, cached, background)
	}
	parsed, err := parseProfileHelpTemplate()
	if err != nil {
		return p.replyProfileHelpText(ctx, c)
	}
	data := profileHelpData()
	data.HeroURI = background.URI
	document, err := parsed.Render(data)
	if err != nil {
		return p.replyProfileHelpText(ctx, c)
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{HTML: document, Options: sdk.RenderOptions{
		Width: pluginkit.PosterGlassWidth, Height: profileHelpHeight, DeviceScaleFactor: 2, Timeout: 20 * time.Second,
		WaitUntil: sdk.WaitDocumentStable, WaitSelector: "#ready", OmitBackground: true, ImageFormat: "png",
	}})
	if outcome.Image == nil {
		p.logWarn("miao help card render fell back to text", "render_bytes", len(document), "error", outcome.Err)
		return p.replyProfileHelpText(ctx, c)
	}
	p.helpPNG.Put(cacheKey, outcome.Image.Data)
	return p.replyProfileHelpImage(ctx, c, outcome.Image.Data, background)
}

// replyProfileHelpImage sends one finished menu PNG and records the pinned
// hero for #查看原图. Hitting the PNG cache still goes through this path, so the
// origin receipt is never dropped just because Chromium was skipped.
func (p *plugin) replyProfileHelpImage(ctx context.Context, c *sdk.Context, image []byte, background BackgroundImage) (sdk.Result, error) {
	result, err := c.Reply(ctx, sdk.ImagePNG(image))
	if err != nil {
		return sdk.Stop, err
	}
	if result.MessageID != 0 && (len(background.Original) > 0 || background.URI != "") {
		pluginkit.StoreCardOrigin(ctx, c, PluginID, result.MessageID, background.Original, background.OriginalMIME, background.URI != "")
	}
	return sdk.Stop, nil
}

func (p *plugin) replyProfileHelpText(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, err := c.Reply(ctx, sdk.Text(profileHelpText))
	return sdk.Stop, err
}
