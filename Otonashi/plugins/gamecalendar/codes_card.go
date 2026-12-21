package gamecalendar

import (
	"context"
	_ "embed"
	"fmt"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

//go:embed assets/codes.html
var codeHTML string

var codeTemplate, codeTemplateErr = sdk.ParseHTMLTemplate("gamecalendar.codes", codeHTML)

func (r codeResult) Hint() string {
	switch r.Status {
	case inactive:
		return "当前暂无进行中的前瞻活动"
	case unavailable:
		return "上游暂时不可用，请稍后再试"
	}
	if r.Start != "" {
		return "开播时间 " + r.Start + "（北京时间）"
	}
	if r.Status == pending {
		return "前瞻已预告，兑换码尚未公布"
	}
	return ""
}

type codeView struct {
	Games []codeResult
	Count int
}

func codeMessages(results []codeResult) (codeView, string, string) {
	view := codeView{Games: results}
	var full, copyList strings.Builder
	full.WriteString("【国服前瞻兑换码】")
	for _, r := range results {
		fmt.Fprintf(&full, "\n\n%s · %s", r.Game.Label(), r.Status)
		if r.Title != "" {
			full.WriteString("\n" + r.Title)
		}
		if hint := r.Hint(); hint != "" {
			full.WriteString("\n" + hint)
		}
		if len(r.Codes) == 0 {
			continue
		}
		view.Count += len(r.Codes)
		fmt.Fprintf(&copyList, "\n%s · 国服\n", r.Game.Label())
		for _, item := range r.Codes {
			line := strings.TrimSpace(item.Code + "  " + item.Title)
			full.WriteString("\n" + line)
			copyList.WriteString(line + "\n")
		}
	}
	if view.Count > 0 {
		full.WriteString("\n\n请尽快兑换，有效性以游戏内结果为准。")
	}
	return view, full.String(), strings.TrimSpace(copyList.String())
}

func (p *plugin) replyCodes(ctx context.Context, c *sdk.Context, results []codeResult) (sdk.Result, error) {
	view, fallback, list := codeMessages(results)
	if view.Count == 0 || c.Render == nil || codeTemplateErr != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	page, err := codeTemplate.Render(view)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	// Leave room for wrapped titles. The renderer crops to the card itself.
	return sendGlass(ctx, c, page, 240+len(results)*200+view.Count*100, fallback, list)
}
