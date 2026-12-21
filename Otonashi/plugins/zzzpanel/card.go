package zzzpanel

import (
	"context"
	_ "embed"
	"fmt"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"strings"
	"time"
)

//go:embed assets/card.html
var page string
var tmpl, templateErr = sdk.ParseHTMLTemplate("zzzpanel.card", page)

func (v panel) text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s · 绳网 Lv.%d · UID %s\nEnka 公开展柜 · %s 北京时间", v.Name, v.Level, v.UID, v.Updated)
	write := func(items []pair) {
		for i, x := range items {
			if i > 0 {
				b.WriteString(" / ")
			}
			b.WriteString(x.Label + " " + x.Value)
		}
	}
	for _, a := range v.Agents {
		if v.Detail != nil && a.ID != v.Detail.ID {
			continue
		}
		fmt.Fprintf(&b, "\n\n%s · %s / %s · Lv.%d M%d\n%s %s\n%s", a.Name, a.Element, a.Role, a.Level, a.Mind, a.Engine, a.EngineInfo, a.Sets)
		if v.Detail == nil {
			continue
		}
		fmt.Fprintf(&b, "\n核心技 %d · ", a.Core)
		write(a.Skills)
		b.WriteString("\n静态面板（约，不含条件效果）\n")
		write(a.Stats)
		if len(a.EngineStats) > 0 {
			b.WriteString("\n音擎属性（约） ")
			write(a.EngineStats)
		}
		for _, d := range a.Discs {
			fmt.Fprintf(&b, "\n%d 号位 ", d.Slot)
			if d.Name == "" {
				b.WriteString("未装备")
				continue
			}
			fmt.Fprintf(&b, "%s +%d · 主 ", d.Name, d.Level)
			write(d.Main)
			b.WriteString("\n副 ")
			write(d.Subs)
		}
	}
	return b.String()
}

func send(ctx context.Context, c *sdk.Context, v panel) (sdk.Result, error) {
	fallback := func() (sdk.Result, error) { return pluginkit.ReplyText(ctx, c, v.text()) }
	if c.Render == nil || templateErr != nil {
		return fallback()
	}
	html, err := tmpl.Render(v)
	if err != nil {
		return fallback()
	}
	render, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out := c.Render.RenderWithFallback(render, sdk.RenderRequest{HTML: html, Options: sdk.RenderOptions{
		Width: 760, Height: 1800, DeviceScaleFactor: 2, WaitUntil: sdk.WaitDocumentStable, WaitSelector: "#ready", CaptureSelector: ".card", OmitBackground: true,
	}})
	if out.Err != nil || out.Image == nil || len(out.Image.Data) == 0 || len(out.Image.Data) > sdk.MaxRenderImageBytes {
		return fallback()
	}
	seg, err := pluginkit.CompressCardTo(out.Image.Data, pluginkit.MaxCardBytes)
	if err != nil {
		return fallback()
	}
	_, err = c.Reply(ctx, seg)
	return sdk.Stop, err
}
