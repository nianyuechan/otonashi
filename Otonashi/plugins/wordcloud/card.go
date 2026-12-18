package wordcloud

import (
	"context"
	_ "embed"
	"fmt"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

//go:embed assets/card.html
var cardHTML string
var cardTemplate, cardErr = sdk.ParseHTMLTemplate("wordcloud.card", cardHTML)

type rankRow struct {
	term
	Rank  string
	Width int
}
type bar struct {
	X, Y, Height int
	Peak         bool
}
type card struct {
	Title, Period, People, Peak, Tag string
	Messages, Distinct, PeakCount    int
	Digest, Personal                 bool
	Cloud                            []placement
	Rows                             []rankRow
	Bars                             []bar
}

func activity(hour int) string {
	switch {
	case hour < 6 || hour >= 23:
		return "深夜修仙群"
	case hour < 9:
		return "早起打卡团"
	case hour >= 12 && hour < 14:
		return "午休茶话会"
	case hour < 18:
		return "摸鱼主力时段"
	default:
		return "晚间畅聊局"
	}
}

func makeCard(data summary, title string, now time.Time, days int, digest, personal bool, limit int, seed int64) card {
	v := card{Title: title, Digest: digest, Personal: personal, Messages: data.Messages, People: fmt.Sprint(data.People),
		Period: now.Format("2006.01.02"), Distinct: len(data.Words)}
	if days > 1 {
		v.Period = now.AddDate(0, 0, 1-days).Format("2006.01.02") + " — " + v.Period
	}
	if data.Overflow {
		v.People += "+"
	}
	top := 5
	if digest {
		top = 8
		peak := 0
		for h, n := range data.Hours {
			if n > data.Hours[peak] {
				peak = h
			}
		}
		v.PeakCount = data.Hours[peak]
		v.Peak = fmt.Sprintf("%02d:00–%02d:00", peak, peak+1)
		v.Tag = activity(peak)
		for h, n := range data.Hours {
			height := 0
			if n > 0 {
				height = max(3, 88*n/max(1, v.PeakCount))
			}
			v.Bars = append(v.Bars, bar{h*27 + 5, 98 - height, height, h == peak})
		}
	}
	for i, w := range data.Words[:min(top, len(data.Words))] {
		v.Rows = append(v.Rows, rankRow{w, fmt.Sprintf("%02d", i+1), max(3, 348*w.Count/data.Words[0].Count)})
	}
	v.Cloud = layout(data.Words[:min(limit, len(data.Words))], seed)
	return v
}

func (v card) height() int {
	// Frame, masthead, metrics, cloud panel, ranking, footer and capture slack.
	h := 48 + 2 + 40 + 92 + 72 + 416 + 68 + len(v.Rows)*34 + 36 + 12
	if v.Digest {
		h += 220
	}
	return h
}

func (v card) fallback() string {
	var b strings.Builder
	fmt.Fprintf(&b, "【%s】%s\n消息 %d 条", v.Title, v.Period, v.Messages)
	if !v.Personal {
		fmt.Fprintf(&b, " · 参与 %s 人", v.People)
	}
	fmt.Fprintf(&b, " · %d 个词条", v.Distinct)
	if v.Digest {
		fmt.Fprintf(&b, "\n%s · %s 最热闹（%d 条）", v.Tag, v.Peak, v.PeakCount)
	}
	b.WriteString("\n热词榜")
	for _, row := range v.Rows {
		fmt.Fprintf(&b, "\n%s  %s  × %d", row.Rank, row.Text, row.Count)
	}
	return b.String()
}

func sendCard(ctx context.Context, c *sdk.Context, v card) (sdk.Result, error) {
	if c.Render == nil {
		return pluginkit.ReplyText(ctx, c, v.fallback())
	}
	page, err := cardTemplate.Render(v)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, v.fallback())
	}
	render, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	result := c.Render.RenderWithFallback(render, sdk.RenderRequest{HTML: page, Options: sdk.RenderOptions{
		Width: pluginkit.PosterGlassWidth, Height: v.height(), DeviceScaleFactor: 2,
		WaitUntil: sdk.WaitDocumentStable, WaitSelector: "#ready", CaptureSelector: ".card", OmitBackground: true,
	}})
	if result.Err != nil || result.Image == nil || len(result.Image.Data) > sdk.MaxRenderImageBytes {
		return pluginkit.ReplyText(ctx, c, v.fallback())
	}
	seg, err := pluginkit.CompressCardTo(result.Image.Data, pluginkit.MaxCardBytes)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, v.fallback())
	}
	_, err = c.Reply(ctx, seg)
	return sdk.Stop, err
}
