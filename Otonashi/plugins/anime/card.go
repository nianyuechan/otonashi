package anime

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// The constants below mirror assets/card.css exactly: the .card outer padding,
// the .glass border and padding, the fixed head/summary/footer blocks and one
// repeated row. Every row has a fixed 56 px height regardless of title length
// or subtitle presence, so the CSS height never exceeds the Go height model.
const (
	cardWidth  = 760
	cardScale  = 2
	cardMargin = 24

	cardGlassPadTop    = 22
	cardGlassPadBottom = 18
	cardGlassBorder    = 2
	cardHeadH          = 56
	cardSummaryH       = 48 // 16 margin-top + 20 line + 12 margin-bottom
	cardFooterH        = 32 // 16 margin-top + 16 line
	cardRowHeight      = 56
	cardRowGap         = 6
	cardEmptyH         = 114
)

//go:embed assets/calendar.html assets/card.css
var cardAssets embed.FS

var calendarStyle, calendarTemplate, templateErr = loadCalendarCard()

func loadCalendarCard() (string, *sdk.HTMLTemplate, error) {
	style, err := cardAssets.ReadFile("assets/card.css")
	if err != nil {
		return "", nil, fmt.Errorf("anime: read card style: %w", err)
	}
	page, err := cardAssets.ReadFile("assets/calendar.html")
	if err != nil {
		return string(style), nil, fmt.Errorf("anime: read calendar template: %w", err)
	}
	parsed, err := sdk.ParseHTMLTemplate("anime.calendar", string(page))
	if err != nil {
		return string(style), nil, fmt.Errorf("anime: parse calendar template: %w", err)
	}
	return string(style), parsed, nil
}

type calendarCardRow struct {
	Rank      int
	Title     string
	Subtitle  string
	ScoreText string
	Top       bool
	NoScore   bool
}

type calendarCardView struct {
	Style         template.CSS
	BackgroundURI string
	Kicker        string
	Title         string
	Badge         string
	Summary       string
	Rows          []calendarCardRow
	Empty         bool
	EmptyText     string
	Height        int
}

// HasHero reports a usable inline illustration. It reuses the same whitelist
// as HeroCSS so the .has-hero class and the injected rule never disagree.
func (v calendarCardView) HasHero() bool {
	return validDataURI(strings.TrimSpace(v.BackgroundURI))
}

// HeroCSS is the only dynamic rule injected into the template. The URI is
// re-validated here so a provider bug can never inject CSS.
func (v calendarCardView) HeroCSS() template.CSS {
	uri := strings.TrimSpace(v.BackgroundURI)
	if !validDataURI(uri) {
		return template.CSS(".hero-bg { background-image: none; }")
	}
	return template.CSS(".hero-bg { background-image: url(\"" + uri + "\"); }")
}

// validDataURI accepts only inline base64 images. The media type is checked
// against a whitelist and the payload against the base64 alphabet, so no
// character that could escape url() or the surrounding rule survives.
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

func cardFixedHeight() int {
	return 2*cardMargin + cardGlassBorder + cardGlassPadTop + cardGlassPadBottom + cardHeadH + cardSummaryH + cardFooterH
}

func stackHeight(count, item, gap int) int {
	if count <= 0 {
		return 0
	}
	return count*item + (count-1)*gap
}

func cardHeight(data calendarData) int {
	if data.Total == 0 || len(data.Entries) == 0 {
		return cardFixedHeight() + cardEmptyH
	}
	return cardFixedHeight() + stackHeight(len(data.Entries), cardRowHeight, cardRowGap)
}

func cardSummaryText(data calendarData) string {
	switch {
	case data.Total == 0:
		return fmt.Sprintf("%s · %s · 今日暂无更新", data.Date, data.FullWeekday)
	case data.Total > maxEntries:
		return fmt.Sprintf("%s · %s · 共 %d 部（展示前 %d 部）", data.Date, data.FullWeekday, data.Total, maxEntries)
	default:
		return fmt.Sprintf("%s · %s · 今日收录 %d 部", data.Date, data.FullWeekday, data.Total)
	}
}

func buildCalendarCardView(data calendarData, backgroundURI, style string) calendarCardView {
	view := calendarCardView{
		Style:         template.CSS(style),
		BackgroundURI: backgroundURI,
		Kicker:        "ANIME CALENDAR",
		Title:         "今日番剧",
		Badge:         data.Weekday,
		Summary:       cardSummaryText(data),
		Empty:         data.Total == 0 || len(data.Entries) == 0,
		EmptyText:     "今天暂时没有收录的番剧。",
		Height:        cardHeight(data),
	}
	for index, entry := range data.Entries {
		row := calendarCardRow{
			Rank:     index + 1,
			Title:    entry.Title,
			Subtitle: entry.Subtitle,
			Top:      index < 3,
		}
		if entry.Score > 0 {
			row.ScoreText = fmt.Sprintf("%.1f 分", entry.Score)
		} else {
			row.ScoreText = "暂无评分"
			row.NoScore = true
		}
		view.Rows = append(view.Rows, row)
	}
	return view
}

// renderCard renders the light glass list card and stores the origin receipt
// for #查看原图. Every failure path replies with the same plain-text calendar.
func (p *plugin) renderCard(ctx context.Context, c *sdk.Context, cfg animeConfig, data calendarData, fallbackText string) (sdk.Result, error) {
	if !cfg.UsePicture || c == nil || c.Render == nil || p.template == nil {
		return pluginkit.ReplyText(ctx, c, fallbackText)
	}
	background := p.cardBackground(ctx, c)
	view := buildCalendarCardView(data, background.URI, p.style)
	page, err := p.template.Render(view)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallbackText)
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
		return pluginkit.ReplyText(ctx, c, fallbackText)
	}
	segment, err := pluginkit.CompressCardTo(outcome.Image.Data, pluginkit.MaxCardBytes)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallbackText)
	}
	result, err := c.Reply(ctx, segment)
	if err != nil {
		return sdk.Stop, err
	}
	// The receipt keeps the illustration's own bytes, never the screenshot.
	pluginkit.StoreCardOrigin(ctx, c, PluginID, result.MessageID, background.Original, background.OriginalMIME, background.URI != "")
	return sdk.Stop, nil
}
