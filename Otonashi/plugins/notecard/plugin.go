// Package notecard renders a small, text-only Markdown subset for the owner.
// Inputs are never opened as files, fetched, or interpreted as HTML.
package notecard

import (
	"context"
	_ "embed"
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const PluginID = "notecard"
const example = "【文字手账】仅主人可用\n发送 #md 加正文，支持标题、列表、引用和普通段落。\n示例：#md # 周末计划\n- 整理书桌\n- 去公园散步"

//go:embed note.html
var source string
var layout, parseErr = sdk.ParseHTMLTemplate("notecard.note", strings.Replace(source, "/* theme */", pluginkit.CardDesignCSS(pluginkit.ThemeWarmLight), 1))

var command = regexp.MustCompile(`(?is)^[#/]md(?:\s+(.*))?$`)

type plugin struct{}

func New() sdk.Plugin { return plugin{} }
func (plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{ID: PluginID, Version: "1.0.0", Priority: 47, Description: "主人离线文字排版", Events: []string{"message"}, Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender}}
}
func (plugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "主人离线文字排版",
		Fields: []sdk.ConfigField{{
			Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true,
			Title: "启用", Description: "关闭后该插件不再响应，下一次消息即生效",
		}},
	}
}
func (plugin) Start(context.Context) error { return nil }
func (plugin) Stop(context.Context) error  { return nil }
func (plugin) Register(r sdk.Router) error {
	if parseErr != nil {
		return parseErr
	}
	return r.Rule(sdk.Rule{ID: "notecard.render", Event: "message", Pattern: `(?is)^[#/]md(?:\s+.*)?$`, Permission: sdk.PermissionMaster, Description: "将短 Markdown 排版为手账卡片"}, handle)
}

func enabled(view sdk.ConfigView) bool {
	if view == nil {
		return true
	}
	raw, ok := view.Get("enabled")
	if !ok {
		return true
	}
	var on bool
	if err := json.Unmarshal(raw, &on); err != nil {
		return true
	}
	return on
}

type line struct{ Kind, Text string }

// The card is 700 CSS px wide: .card padding 14 px, .paper border 1 px and
// padding 22 px leave a 626 px content column. These constants mirror the
// measured Chromium line boxes (heading 44 px, normal/bullet 34 px per line,
// quote adds 20 px padding, 18 px collapsed gap under the header) and are
// pinned by the real-browser extension geometry evidence.
const (
	noteContentWidth = 626.0
	// Header + card/paper chrome is 122 px; the first block's 12 px margin
	// collapses into the header's 18 px margin-bottom, so the base is 110 px.
	noteBaseHeight   = 110
	noteBottomSafety = 16
	noteMarginTop    = 12
	noteNormalLine   = 34
	noteHeadingLine  = 44
	noteQuoteExtra   = 20
	noteBulletIndent = 27
	noteQuoteIndent  = 36
)

// wrapCount estimates how many CSS lines a break-all paragraph occupies. CJK
// and full-width runes occupy one em; ASCII occupies roughly 0.56 em, matching
// the measured mixed Chinese/English wrapping in Chromium.
func wrapCount(text string, fontSize, letterSpacing, available float64) int {
	width := 0.0
	lines := 1
	for _, r := range text {
		glyph := fontSize * 0.56
		if r >= 0x2e80 {
			glyph = fontSize
		}
		glyph += letterSpacing
		if width > 0 && width+glyph > available {
			lines++
			width = 0
		}
		width += glyph
	}
	return lines
}

func compose(body string) ([]line, int, bool) {
	if len(body) > 2400 || utf8.RuneCountInString(body) > 600 || !utf8.ValidString(body) {
		return nil, 0, false
	}
	var lines []line
	height := noteBaseHeight + noteBottomSafety
	for _, s := range strings.Split(body, "\n") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) }) >= 0 {
			return nil, 0, false
		}
		kind := "normal"
		switch {
		case strings.HasPrefix(s, "# "), strings.HasPrefix(s, "## "):
			kind = "heading"
			s = strings.TrimLeft(s, "# ")
		case strings.HasPrefix(s, "- "), strings.HasPrefix(s, "* "):
			kind = "bullet"
			s = strings.TrimSpace(s[2:])
		case strings.HasPrefix(s, "> "):
			kind = "quote"
			s = strings.TrimSpace(s[2:])
		}
		if s == "" {
			continue
		}
		var rows int
		switch kind {
		case "heading":
			rows = wrapCount(s, 31, 31*0.025, noteContentWidth)
			height += noteMarginTop + rows*noteHeadingLine
		case "bullet":
			rows = wrapCount(s, 22, 0, noteContentWidth-noteBulletIndent)
			height += noteMarginTop + rows*noteNormalLine
		case "quote":
			rows = wrapCount(s, 22, 0, noteContentWidth-noteQuoteIndent)
			height += noteMarginTop + rows*noteNormalLine + noteQuoteExtra
		default:
			rows = wrapCount(s, 22, 0, noteContentWidth)
			height += noteMarginTop + rows*noteNormalLine
		}
		if height > 1460 || len(lines) >= 18 {
			return nil, 0, false
		}
		lines = append(lines, line{kind, s})
	}
	return lines, height, len(lines) > 0
}
func handle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !enabled(c.Config) {
		return sdk.Next, nil
	}
	text := pluginkit.CommandText(c.Event)
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.Next, nil
	}
	match := command.FindStringSubmatch(text)
	if match == nil {
		return sdk.Next, nil
	}
	body := strings.TrimSpace(match[1])
	if body == "" {
		return pluginkit.ReplyText(ctx, c, example)
	}
	lines, height, ok := compose(body)
	if !ok {
		return pluginkit.ReplyText(ctx, c, "这页内容放不下，请拆成几条短文字，每页最多 18 段、600 字。")
	}
	const budget = 2 * time.Second
	card, err := pluginkit.NewCardRendererFromTemplate(c.Render, layout, pluginkit.CardOptions{
		Width:             700,
		Height:            height,
		DeviceScaleFactor: 2,
		WaitUntil:         sdk.WaitDocumentStable,
		WaitSelector:      "#ready",
		Timeout:           budget,
	})
	if err == nil {
		renderCtx, cancel := context.WithTimeout(ctx, budget)
		defer cancel()
		result := card.Render(renderCtx, lines, body)
		if result.Image {
			_, err = c.Reply(ctx, result.Segment)
			return sdk.Stop, err
		}
	}
	return pluginkit.ReplyText(ctx, c, "【文字手账】\n"+body)
}
