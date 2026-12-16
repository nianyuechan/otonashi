package gomoku

import (
	"context"
	_ "embed"
	"fmt"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

//go:embed board.html
var templateSource string
var boardTemplate, templateErr = sdk.ParseHTMLTemplate("gomoku.board", strings.Replace(templateSource, "/* theme */", pluginkit.CardDesignCSS(pluginkit.ThemeFreshLight), 1))

type view struct {
	Status, Hint, Last string
	Moves              int
	Grid               []string
}

func display(b board, status string) (view, string) {
	v := view{Status: status, Hint: "#落子 H8 · #棋盘 · #弃子 · 3 分钟未落子自动结束", Moves: b.Moves, Last: "开局"}
	if b.Closed {
		v.Hint = "发送 #五子棋 再来一局"
	}
	if b.Moves > 0 {
		v.Last = fmt.Sprintf("上手 %c%d", 'A'+b.Last%side, b.Last/side+1)
	}
	var text strings.Builder
	fmt.Fprintf(&text, "【五子棋】%s · %s\n　ＡＢＣＤＥＦＧＨＩＪＫＬＭＮＯ", status, v.Last)
	v.Grid = append(v.Grid, "")
	for i := range side {
		v.Grid = append(v.Grid, string(rune('A'+i)))
	}
	for row := range side {
		fmt.Fprintf(&text, "\n%02d", row+1)
		v.Grid = append(v.Grid, fmt.Sprint(row+1))
		for col := range side {
			i := row*side + col
			kind, glyph := "empty", "＋"
			switch b.Cells[i] {
			case 1:
				kind, glyph = "black", "●"
			case 2:
				kind, glyph = "white", "○"
			}
			if i == b.Last {
				kind += " last"
			}
			v.Grid = append(v.Grid, kind)
			text.WriteString(glyph)
		}
	}
	return v, text.String() + "\n" + v.Hint
}
func show(ctx context.Context, c *sdk.Context, b board, status string) (sdk.Result, error) {
	v, fallback := display(b, status)
	const timeout = 2 * time.Second
	renderer, err := pluginkit.NewCardRendererFromTemplate(c.Render, boardTemplate, pluginkit.CardOptions{
		Width:             700,
		Height:            856,
		DeviceScaleFactor: 2,
		WaitUntil:         sdk.WaitDocumentStable,
		WaitSelector:      "#ready",
		Timeout:           timeout,
	})
	if err == nil {
		renderCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		result := renderer.Render(renderCtx, v, fallback)
		if result.Image {
			_, err = c.Reply(ctx, result.Segment)
			return sdk.Stop, err
		}
	}
	return pluginkit.ReplyText(ctx, c, fallback)
}
