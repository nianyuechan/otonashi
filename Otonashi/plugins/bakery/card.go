package bakery

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// The constants below mirror assets/card.css exactly. Every list row has a
// fixed 56 px height and the record/help blocks use fixed heights so the Go
// model, the DOM .card box and the 2x PNG share one pixel height.
const (
	cardWidth  = 760
	cardScale  = 2
	cardMargin = 24

	glassBorderTotal = 2 // 1 px per side
	glassPadTop      = 22
	glassPadBottom   = 18
	headHeight       = 56
	summaryHeight    = 48 // 16 margin-top + 20 line + 12 margin-bottom
	footerHeight     = 32 // 16 margin-top + 16 line

	rowHeight   = 56
	rowGap      = 6
	emptyHeight = 114

	helpRowCount = 4

	recordStatsHeight     = 104
	recordNoticeMarginTop = 12
	recordNoticeHeight    = 66
)

//go:embed assets/card.css assets/record.html assets/board.html
var cardAssets embed.FS

var bakeryStyle, bakeryTemplates, bakeryTemplateErr = loadBakeryCards()

func loadBakeryCards() (string, map[string]*sdk.HTMLTemplate, error) {
	style, err := cardAssets.ReadFile("assets/card.css")
	if err != nil {
		return "", nil, fmt.Errorf("bakery: read card style: %w", err)
	}
	templates := map[string]*sdk.HTMLTemplate{}
	for _, kind := range []string{"record", "board"} {
		page, err := cardAssets.ReadFile("assets/" + kind + ".html")
		if err != nil {
			return string(style), nil, fmt.Errorf("bakery: read %s template: %w", kind, err)
		}
		parsed, err := sdk.ParseHTMLTemplate("bakery."+kind, string(page))
		if err != nil {
			return string(style), nil, fmt.Errorf("bakery: parse %s template: %w", kind, err)
		}
		templates[kind] = parsed
	}
	help, parseErr := sdk.ParseHTMLTemplate("bakery.help", pluginkit.GlassHelpHTML)
	if parseErr != nil {
		return string(style), nil, fmt.Errorf("bakery: parse help template: %w", parseErr)
	}
	templates["help"] = help
	return string(style), templates, nil
}

type bakeryChrome struct {
	Style         template.CSS
	BackgroundURI string
	Height        int
	Kicker        string
	Title         string
	Badge         string
	Summary       string
	FooterLeft    string
	FooterRight   string
}

func (v bakeryChrome) HasHero() bool {
	return validDataURI(strings.TrimSpace(v.BackgroundURI))
}

func (v bakeryChrome) HeroCSS() template.CSS {
	uri := strings.TrimSpace(v.BackgroundURI)
	if !validDataURI(uri) {
		return template.CSS(".hero-bg { background-image: none; }")
	}
	return template.CSS(".hero-bg { background-image: url(\"" + uri + "\"); }")
}

type bakeryCardView interface {
	chrome() *bakeryChrome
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

func sanitizeBackground(background BackgroundImage) BackgroundImage {
	if !validDataURI(strings.TrimSpace(background.URI)) {
		return BackgroundImage{}
	}
	return background
}

func cardFixedHeight() int {
	return 2*cardMargin + glassBorderTotal + glassPadTop + glassPadBottom + headHeight + summaryHeight + footerHeight
}

func stackHeight(count, item, gap int) int {
	if count <= 0 {
		return 0
	}
	return count*item + (count-1)*gap
}

// --- Help card -------------------------------------------------------------

type helpCardRow struct {
	Tag   string
	Title string
	Desc  string
}

type helpCardView struct {
	bakeryChrome
	Rows []helpCardRow
}

func (v *helpCardView) chrome() *bakeryChrome { return &v.bakeryChrome }

func helpCardHeight() int {
	return cardFixedHeight() + stackHeight(helpRowCount, rowHeight, rowGap)
}

func buildHelpCardView() *helpCardView {
	rows := []helpCardRow{
		{Tag: "买", Title: "#买面包", Desc: "随机获得 1–10 个，30 秒后可再买；保持纯文本快回"},
		{Tag: "吃", Title: "#啃面包 / #吃面包", Desc: "随机吃掉 1–5 个，发送 #面包记录 查看累计"},
		{Tag: "记", Title: "#面包记录", Desc: "查看当前持有、累计吃掉、本群排名与下次购买冷却"},
		{Tag: "榜", Title: "#面包排行", Desc: "查看本群排行（最多展示 10 名，高亮自己，群聊）"},
	}
	return &helpCardView{
		bakeryChrome: bakeryChrome{
			Height:      helpCardHeight(),
			Kicker:      "BREAD SHOP",
			Title:       "面包商店",
			Badge:       "帮助",
			Summary:     "回复卡片发送 #查看原图 · use_picture 关闭或渲染失败时自动回退纯文本",
			FooterLeft:  "OTONASHI · 音无",
			FooterRight: "BAKERY · 群里面包店",
		},
		Rows: rows,
	}
}

// --- Record card -----------------------------------------------------------

type recordStat struct {
	Label string
	Value string
}

type recordCardView struct {
	bakeryChrome
	Stats   []recordStat
	Notice1 string
	Notice2 string
}

func (v *recordCardView) chrome() *bakeryChrome { return &v.bakeryChrome }

func recordCardHeight() int {
	return cardFixedHeight() + recordStatsHeight + recordNoticeMarginTop + recordNoticeHeight
}

func boardRank(b board, user int64) (rank, total int) {
	total = len(b)
	if _, ok := b[user]; !ok {
		return 0, total
	}
	for index, id := range sortedBoardIDs(b) {
		if id == user {
			return index + 1, total
		}
	}
	return 0, total
}

func buildRecordCardView(x inventory, b board, user, nowUnix int64) *recordCardView {
	rank, total := boardRank(b, user)
	rankText := "未上榜"
	if rank > 0 && total > 0 {
		rankText = fmt.Sprintf("第 %d / %d", rank, total)
	}
	cooldown := "下次购买：现在可以购买"
	if x.Next > nowUnix {
		cooldown = fmt.Sprintf("下次购买：%d 秒后（面包还在烤）", x.Next-nowUnix)
	}
	return &recordCardView{
		bakeryChrome: bakeryChrome{
			Height:      recordCardHeight(),
			Kicker:      "BREAD LOG",
			Title:       "我的面包",
			Badge:       "面包记录",
			Summary:     "面包只在本群有效 · 回复卡片发送 #查看原图",
			FooterLeft:  "OTONASHI · 音无",
			FooterRight: "BAKERY · 个人面包记录",
		},
		Stats: []recordStat{
			{Label: "当前持有", Value: fmt.Sprintf("%d 个", x.Owned)},
			{Label: "累计吃掉", Value: fmt.Sprintf("%d 个", x.Eaten)},
			{Label: "本群排名", Value: rankText},
		},
		Notice1: cooldown,
		Notice2: "发送 #买面包 领一份，或 #啃面包 吃掉几个。",
	}
}

// --- Board card ------------------------------------------------------------

type boardEntry struct {
	ID    int64
	Rank  int
	Owned int
	Self  bool
}

// boardSelection returns the top boardTopN entries plus the current user's own
// row when they are ranked below the cut. Only these IDs are read for nickname
// snapshots.
func boardSelection(b board, user int64) []boardEntry {
	ids := sortedBoardIDs(b)
	if len(ids) == 0 {
		return nil
	}
	limit := boardTopN
	if len(ids) < limit {
		limit = len(ids)
	}
	entries := make([]boardEntry, 0, limit+1)
	selfIncluded := false
	for index, id := range ids[:limit] {
		self := id == user
		if self {
			selfIncluded = true
		}
		entries = append(entries, boardEntry{ID: id, Rank: index + 1, Owned: b[id], Self: self})
	}
	if !selfIncluded {
		for index, id := range ids {
			if id == user {
				entries = append(entries, boardEntry{ID: id, Rank: index + 1, Owned: b[id], Self: true})
				break
			}
		}
	}
	return entries
}

func boardCardRowFromEntry(entry boardEntry, names map[int64]string) boardCardRow {
	name := sanitizeName(names[entry.ID])
	if name == "" {
		name = fmt.Sprintf("群友 #%d", entry.Rank)
	}
	detail := ""
	if entry.Self {
		detail = "这是你"
	}
	return boardCardRow{
		Rank:   entry.Rank,
		Name:   name,
		Detail: detail,
		Value:  fmt.Sprintf("%d 个", entry.Owned),
		Top:    entry.Rank <= 3,
		Self:   entry.Self,
	}
}

type boardCardRow struct {
	Rank   int
	Name   string
	Detail string
	Value  string
	Top    bool
	Self   bool
}

type boardCardView struct {
	bakeryChrome
	Rows      []boardCardRow
	Empty     bool
	EmptyText string
}

func (v *boardCardView) chrome() *bakeryChrome { return &v.bakeryChrome }

func boardCardHeight(rowCount int) int {
	if rowCount <= 0 {
		return cardFixedHeight() + emptyHeight
	}
	return cardFixedHeight() + stackHeight(rowCount, rowHeight, rowGap)
}

func buildBoardCardView(b board, user int64, names map[int64]string) *boardCardView {
	entries := boardSelection(b, user)
	rows := make([]boardCardRow, 0, len(entries))
	for _, entry := range entries {
		rows = append(rows, boardCardRowFromEntry(entry, names))
	}
	empty := len(b) == 0
	summary := "本群面包架还是空的"
	if !empty {
		limit := boardTopN
		if len(b) < limit {
			limit = len(b)
		}
		summary = fmt.Sprintf("共 %d 位参与者 · 展示前 %d 名", len(b), limit)
		if len(rows) > limit {
			summary += " · 含你的名次"
		}
	}
	return &boardCardView{
		bakeryChrome: bakeryChrome{
			Height:      boardCardHeight(len(rows)),
			Kicker:      "BREAD BOARD",
			Title:       "本群面包排行",
			Badge:       "群排行",
			Summary:     summary,
			FooterLeft:  "OTONASHI · 音无",
			FooterRight: "BAKERY · 群里面包榜",
		},
		Rows:      rows,
		Empty:     empty,
		EmptyText: "本群还没有面包，发送 #买面包 领一份吧。",
	}
}

// boardNames reads nickname snapshots only for the displayed board entries.
func (p plugin) boardNames(ctx context.Context, c *sdk.Context, account, group int64, entries []boardEntry) map[int64]string {
	names := map[int64]string{}
	if c == nil || c.Store == nil {
		return names
	}
	for _, entry := range entries {
		raw, _, err := loadBag(ctx, c.Store, bagKey(account, group, entry.ID))
		if err != nil || len(raw) == 0 {
			continue
		}
		var x inventory
		if json.Unmarshal(raw, &x) != nil {
			continue
		}
		if name := sanitizeName(x.Name); name != "" {
			names[entry.ID] = name
		}
	}
	return names
}

// --- Rendering -------------------------------------------------------------

func (p plugin) renderHelpCard(ctx context.Context, c *sdk.Context, cfg Config, fallback string) (sdk.Result, error) {
	return p.renderCard(ctx, c, cfg, "help", buildHelpCardView(), fallback)
}

func (p plugin) renderRecordCard(ctx context.Context, c *sdk.Context, cfg Config, x inventory, b board, nowUnix int64, fallback string) (sdk.Result, error) {
	user := c.Event.UserID
	return p.renderCard(ctx, c, cfg, "record", buildRecordCardView(x, b, user, nowUnix), fallback)
}

func (p plugin) renderBoardCard(ctx context.Context, c *sdk.Context, cfg Config, b board, user int64, fallback string) (sdk.Result, error) {
	account := c.Runtime.AccountID
	if account <= 0 {
		account = c.Event.SelfID
	}
	entries := boardSelection(b, user)
	names := p.boardNames(ctx, c, account, c.Event.GroupID, entries)
	return p.renderCard(ctx, c, cfg, "board", buildBoardCardView(b, user, names), fallback)
}

func (p plugin) renderCard(ctx context.Context, c *sdk.Context, cfg Config, kind string, view any, fallback string) (sdk.Result, error) {
	if !cfg.UsePicture || c == nil || c.Render == nil || bakeryTemplates == nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	pageTemplate := bakeryTemplates[kind]
	cv, ok := view.(bakeryCardView)
	if pageTemplate == nil || !ok {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	chrome := cv.chrome()
	if chrome == nil || chrome.Height <= 0 {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	background := p.backgroundFor(ctx, c)
	chrome.Style = template.CSS(bakeryStyle)
	chrome.BackgroundURI = background.URI
	page, err := pageTemplate.Render(view)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: page,
		Options: sdk.RenderOptions{
			Width:             cardWidth,
			Height:            chrome.Height,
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
