package pixiv

// ranking.go implements the phase-2 Pixiv illust ranking client
// (GET /ranking.php?mode=<daily|weekly|monthly>&content=illust&p=1&format=json)
// and the 760 px crystal-glass ranking card with its plain text fallback.

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	rankingMaxEntries     = 10
	rankingThumbMaxWidth  = 120
	rankingRenderTimeout  = 10 * time.Second
	rankingViewportHeight = 1600
)

type rankingMode struct {
	query string
	label string
}

var rankingModes = map[string]rankingMode{
	"日榜": {query: "daily", label: "日榜"},
	"周榜": {query: "weekly", label: "周榜"},
	"月榜": {query: "monthly", label: "月榜"},
}

//go:embed ranking_card.html
var rankingCardHTMLRaw string

var rankingCardHTML = injectMediaCardShared(rankingCardHTMLRaw)

var rankingCardTemplate, rankingCardTemplateErr = sdk.ParseHTMLTemplate("pixiv.ranking", rankingCardHTML)

type rankingItem struct {
	IllustID        flexString      `json:"illust_id"`
	Title           string          `json:"title"`
	IllustTitle     string          `json:"illust_title"`
	UserName        string          `json:"user_name"`
	IllustPageCount flexInt         `json:"illust_page_count"`
	URL             string          `json:"url"`
	Rank            flexInt         `json:"rank"`
	XRestrict       flexInt         `json:"x_restrict"`
	Tags            json.RawMessage `json:"tags"`
}

type rankingEnvelope struct {
	Contents []rankingItem `json:"contents"`
}

// rankingEntry is one filtered ranking row handed to the card and the text
// fallback.
type rankingEntry struct {
	Rank      int
	ID        string
	Title     string
	Author    string
	PageCount int
	ThumbURL  string
}

// fetchRanking fetches one ranking page and returns at most the first 10
// entries. Restricted items (xRestrict > 0 or an R-18 tag) are filtered out
// unless allow_r18 is enabled.
func (c *pixivClient) fetchRanking(ctx context.Context, cfg Config, mode string) ([]rankingEntry, error) {
	endpoint := c.apiBase + "/ranking.php?mode=" + mode + "&content=illust&p=1&format=json"
	data, err := c.getJSON(ctx, cfg, endpoint)
	if err != nil {
		return nil, err
	}
	var envelope rankingEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, errInvalidJSON
	}
	entries := make([]rankingEntry, 0, rankingMaxEntries)
	for index, item := range envelope.Contents {
		restricted := int(item.XRestrict) > 0 || tagListRestricted(decodeTagList(item.Tags))
		if restricted && !cfg.AllowR18 {
			continue
		}
		title := cleanText(item.IllustTitle)
		if title == "" {
			title = cleanText(item.Title)
		}
		if title == "" {
			title = "未命名作品"
		}
		rank := int(item.Rank)
		if rank <= 0 {
			rank = index + 1
		}
		entries = append(entries, rankingEntry{
			Rank:      rank,
			ID:        strings.TrimSpace(string(item.IllustID)),
			Title:     title,
			Author:    cleanText(item.UserName),
			PageCount: int(item.IllustPageCount),
			ThumbURL:  strings.TrimSpace(item.URL),
		})
		if len(entries) >= rankingMaxEntries {
			break
		}
	}
	return entries, nil
}

type rankingRow struct {
	Rank     string
	Title    string
	Author   string
	PID      string
	HasThumb bool
	Thumb    template.URL
}

// rankingCardData feeds ranking_card.html.
type rankingCardData struct {
	Title    string
	Subtitle string
	Rows     []rankingRow
	Hint     string
	HasCover bool
	Cover    template.URL
}

// rankingText is the plain text ranking used when rendering is unavailable or
// fails.
func rankingText(label string, entries []rankingEntry) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "【Pixiv 插画%s Top %d】", label, len(entries))
	for _, entry := range entries {
		fmt.Fprintf(&builder, "\n%02d. %s", entry.Rank, entry.Title)
		parts := make([]string, 0, 2)
		if entry.Author != "" {
			parts = append(parts, entry.Author)
		}
		if entry.ID != "" {
			parts = append(parts, "PID "+entry.ID)
		}
		if len(parts) > 0 {
			fmt.Fprintf(&builder, " · %s", strings.Join(parts, " · "))
		}
	}
	builder.WriteString("\n发送 #pid <ID> 查看作品详情。")
	return builder.String()
}

// resolveRanking handles #pixiv日榜 / #pixiv周榜 / #pixiv月榜 (and the #p站
// aliases).
func (p *plugin) resolveRanking(ctx context.Context, c *sdk.Context, cfg Config, label string) (sdk.Result, error) {
	selected, ok := rankingModes[label]
	if !ok {
		return sdk.Next, nil
	}
	timeout := time.Duration(cfg.TimeoutMS) * time.Millisecond
	listCtx, cancel := context.WithTimeout(ctx, timeout)
	entries, err := p.client.fetchRanking(listCtx, cfg, selected.query)
	cancel()
	if err != nil {
		return pluginkit.ReplyText(ctx, c, friendlyError(err))
	}
	if len(entries) == 0 {
		return pluginkit.ReplyText(ctx, c, "榜单暂无可展示的作品，请稍后再试。")
	}

	// Thumbnails: a failed download leaves an empty Thumb so the template
	// paints a placeholder block instead of blocking the card.
	thumbs := make([]template.URL, len(entries))
	for index, entry := range entries {
		if entry.ThumbURL == "" {
			continue
		}
		thumbCtx, thumbCancel := context.WithTimeout(ctx, timeout)
		data, fetchErr := p.client.fetchImage(thumbCtx, cfg, entry.ThumbURL, coverMaxBytes)
		thumbCancel()
		if fetchErr != nil {
			continue
		}
		if uri, convErr := pluginkit.ImageDataURI(data, rankingThumbMaxWidth); convErr == nil {
			thumbs[index] = template.URL(uri)
		}
	}

	rows := make([]rankingRow, 0, len(entries))
	hasCover := false
	cover := template.URL("")
	for index, entry := range entries {
		row := rankingRow{
			Rank:   fmt.Sprintf("%02d", entry.Rank),
			Title:  entry.Title,
			Author: entry.Author,
			PID:    entry.ID,
		}
		if thumbs[index] != "" {
			row.HasThumb = true
			row.Thumb = thumbs[index]
			if !hasCover {
				hasCover = true
				cover = thumbs[index]
			}
		}
		rows = append(rows, row)
	}
	data := rankingCardData{
		Title:    fmt.Sprintf("Pixiv 插画%s", selected.label),
		Subtitle: fmt.Sprintf("PIXIV RANKING · %s · 前 %d 名", selected.label, len(rows)),
		Rows:     rows,
		Hint:     "发送 #pid <ID> 查看作品详情。",
		HasCover: hasCover,
		Cover:    cover,
	}
	fallback := rankingText(selected.label, entries)

	renderer := c.Render
	if renderer == nil {
		renderer = p.renderer
	}
	if renderer == nil || rankingCardTemplate == nil || rankingCardTemplateErr != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	markup, err := rankingCardTemplate.Render(data)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	renderCtx, renderCancel := context.WithTimeout(ctx, rankingRenderTimeout)
	defer renderCancel()
	outcome := renderer.RenderWithFallback(renderCtx, sdk.RenderRequest{
		HTML: markup,
		Options: sdk.RenderOptions{
			Width:             pluginkit.PosterGlassWidth,
			Height:            rankingViewportHeight,
			DeviceScaleFactor: 2,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			CaptureSelector:   ".oto-card",
			OmitBackground:    true,
		},
	})
	if outcome.Err != nil || outcome.Image == nil || len(outcome.Image.Data) == 0 || len(outcome.Image.Data) > sdk.MaxRenderImageBytes {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	segment, err := pluginkit.CompressCardTo(outcome.Image.Data, pluginkit.MaxCardBytes)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	if _, err := c.Reply(ctx, segment); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}
