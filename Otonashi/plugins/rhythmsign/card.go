package rhythmsign

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// The constants below mirror assets/card.css exactly: outer padding, glass
// border/padding, fixed head/footer and the three fixed-height card blocks.
const (
	cardWidth  = 760
	cardScale  = 2
	cardMargin = 24

	glassBorderTotal = 2 // 1 px per side
	glassPadTop      = 22
	glassPadBottom   = 18
	headHeight       = 56
	footerHeight     = 32 // 16 margin-top + 16 line

	scoreMarginTop = 16
	scoreHeight    = 168
	fatesMarginTop = 12
	fatesHeight    = 88
	noteMarginTop  = 12
	noteHeight     = 46
)

//go:embed assets/card.css assets/sign.html
var cardAssets embed.FS

var signStyle, signTemplate, signTemplateErr = loadSignCard()

func loadSignCard() (string, *sdk.HTMLTemplate, error) {
	style, err := cardAssets.ReadFile("assets/card.css")
	if err != nil {
		return "", nil, fmt.Errorf("rhythmsign: read card style: %w", err)
	}
	page, err := cardAssets.ReadFile("assets/sign.html")
	if err != nil {
		return string(style), nil, fmt.Errorf("rhythmsign: read sign template: %w", err)
	}
	parsed, err := sdk.ParseHTMLTemplate("rhythmsign.sign", string(page))
	if err != nil {
		return string(style), nil, fmt.Errorf("rhythmsign: parse sign template: %w", err)
	}
	return string(style), parsed, nil
}

type signData struct {
	Date  string
	Score int
	Grade string
	Level int
	Good  string
	Avoid string
	Note  string
	Text  string
}

func buildSignData(now time.Time, account, user int64) signData {
	day, score, goodText, avoidText := signParts(now, account, user)
	return signData{
		Date:  day,
		Score: score,
		Grade: gradeFor(score),
		Level: levelFor(score),
		Good:  goodText,
		Avoid: avoidText,
		Note:  signNote,
		Text:  daily(now, account, user),
	}
}

type signCardView struct {
	Style         template.CSS
	BackgroundURI string
	Height        int
	Kicker        string
	Title         string
	Date          string
	Score         int
	Grade         string
	Level         int
	Good          string
	Avoid         string
	Note          string
	FooterLeft    string
	FooterRight   string
}

// HasHero reports a usable inline illustration; it uses the same whitelist as
// HeroCSS so the has-hero class and the injected rule never disagree.
func (v signCardView) HasHero() bool {
	return validDataURI(strings.TrimSpace(v.BackgroundURI))
}

// HeroCSS is the only dynamic rule injected into the template. The URI is
// re-validated so a provider bug can never inject CSS.
func (v signCardView) HeroCSS() template.CSS {
	uri := strings.TrimSpace(v.BackgroundURI)
	if !validDataURI(uri) {
		return template.CSS(".hero-bg { background-image: none; }")
	}
	return template.CSS(".hero-bg { background-image: url(\"" + uri + "\"); }")
}

func validDataURI(uri string) bool {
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

func signCardHeight() int {
	return 2*cardMargin + glassBorderTotal + glassPadTop + glassPadBottom + headHeight + footerHeight +
		scoreMarginTop + scoreHeight + fatesMarginTop + fatesHeight + noteMarginTop + noteHeight
}

func buildSignCardView(data signData, backgroundURI, style string) signCardView {
	return signCardView{
		Style:         template.CSS(style),
		BackgroundURI: backgroundURI,
		Height:        signCardHeight(),
		Kicker:        "RHYTHM FORTUNE",
		Title:         "节奏练习签",
		Date:          data.Date,
		Score:         data.Score,
		Grade:         data.Grade,
		Level:         data.Level,
		Good:          data.Good,
		Avoid:         data.Avoid,
		Note:          data.Note,
		FooterLeft:    "OTONASHI · 音无",
		FooterRight:   "RHYTHMSIGN · 每日节奏签",
	}
}

func (p plugin) renderSignCard(ctx context.Context, c *sdk.Context, cfg Config, data signData, fallback string) (sdk.Result, error) {
	if !cfg.UsePicture || c == nil || c.Render == nil || signTemplate == nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	background := p.backgroundFor(ctx, c)
	view := buildSignCardView(data, background.URI, signStyle)
	page, err := signTemplate.Render(view)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: page,
		Options: sdk.RenderOptions{
			Width:             cardWidth,
			Height:            view.Height,
			DeviceScaleFactor: cardScale,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			OmitBackground:    true,
			CaptureSelector:   ".card",
		},
	})
	if outcome.Image == nil || len(outcome.Image.Data) == 0 {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	segment, err := pluginkit.CompressCardTo(outcome.Image.Data, pluginkit.MaxCardBytes)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	result, err := c.Reply(ctx, segment)
	if err != nil {
		return sdk.Stop, err
	}
	pluginkit.StoreCardOrigin(ctx, c, PluginID, result.MessageID, background.Original, background.OriginalMIME, background.URI != "")
	return sdk.Stop, nil
}
