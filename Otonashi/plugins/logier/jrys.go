// Package logier implements the first non-system business slice for Otonashi:
// the notice.notify.poke reaction from the legacy logier plugin.
//
// Behaviour is deliberately small and injectable: deterministic RNG, an emoji
// provider, and an optional text provider. No real GPT or image download is
// wired by default, so tests and offline runs never touch the public network.
package logier

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// FortunePluginID is the stable identifier of the daily fortune plugin.
	FortunePluginID = "logier.jrys"
	// FortuneVersion is the plugin version reported by Descriptor.
	FortuneVersion = "0.1.0"
	// FortunePriority runs after logier.poke (30) and before bench (50).
	FortunePriority = 31

	fortuneDateLayout = "2006-01-02"

	// The poster is 700 px wide. The clear illustration band has a 458 px floor,
	// while the frosted panel now packs its real content height. Short text keeps
	// the 1020 px poster and lets the clear band grow to roughly 580 px; longer
	// names, luck lines and verses grow the panel instead of clipping the footer.
	fortuneCardBaseHeight    = 1020
	fortunePosterTopHeight   = 458
	fortuneCardBottomMargin  = 14
	fortuneCardOuterInset    = 28
	fortunePanelBaseBudget   = fortuneCardBaseHeight - fortuneCardOuterInset - fortunePosterTopHeight - fortuneCardBottomMargin
	fortunePanelPadding      = 36
	fortuneIdentityMinHeight = 42
	fortuneNameLineHeight    = 32
	fortuneNameRunesPerLine  = 18
	fortuneMaxNameLines      = 6
	fortuneStatsTopGap       = 18
	fortuneStatsBlockHeight  = 84
	fortuneLuckTopGap        = 14
	fortuneLuckPillMinHeight = 48
	fortuneLuckPadding       = 18
	fortuneLuckLineHeight    = 19.375
	// fortuneNoteBlockHeight is the measured border-box height of .verse-note
	// before its verse lines: 28 px vertical padding, a 10 px caption gap, an
	// 18 px caption, and the 2 px frame.
	fortuneNoteBlockHeight   = 54
	fortuneVerseLineHeight   = 27.75
	fortuneFooterBlockHeight = 62
	fortuneTextGap           = 16

	fortuneUnavailableText = "运势记录暂时不可用，请稍后重试。"
	fortuneRedrawnStatus   = "异象骤生，运势已改"
	fortuneExhaustedStatus = "今日已悔过签，签文保持不变"

	// fortuneCASAttempts bounds the compare-and-swap retries; a lost swap is a
	// normal race, the bound only prevents a livelock on a hammered key.
	fortuneCASAttempts = 16
)

var errFortuneConflict = errors.New("logier.jrys: record update conflict")

// FortuneOptions injects the two non-deterministic edges of the fortune
// plugin. Zero values use time.Now and the concurrency-safe math/rand global
// source, so production needs no wiring while tests can pin both.
type FortuneOptions struct {
	// Now returns the clock used for the "today" boundary. Default time.Now.
	Now func() time.Time
	// Rand returns a value in [0, n). Values outside that range are normalised
	// instead of trusted. Default rand.Intn.
	Rand func(n int) int
	// Illustration supplies the card backdrop. A nil provider, an error, or a
	// failed lookup leaves the hero empty; only the theme gradient remains.
	Illustration IllustrationProvider
}

// fortuneSign is one structured reading. Levels are ordered by luck, stars by
// intensity; Good and Bad are the "宜"/"忌" hints, Verse is the closing line.
type fortuneSign struct {
	Level string
	Stars int
	Good  string
	Bad   string
	Verse string
}

// builtinSigns is the offline sign pool. It has more than eight entries so a
// redraw can always differ from the first draw, and it references no external
// file, font, or network resource.
func builtinSigns() []fortuneSign {
	return []fortuneSign{
		{Level: "大吉", Stars: 5, Good: "开卷、远行、把拖延已久的事收尾", Bad: "替人担保、深夜翻旧账", Verse: "云开月出，所行皆坦途；今日宜把心事说给信得过的人听。"},
		{Level: "大吉", Stars: 5, Good: "面谈、投稿、把想法写成第一行", Bad: "犹豫、把决定推给明天", Verse: "风起于青萍之末，机会藏在一次主动的问候里。"},
		{Level: "中吉", Stars: 4, Good: "整理房间、复盘笔记、约一顿热饭", Bad: "空腹喝咖啡、与人争一时长短", Verse: "不求一步登高，但求步步踏实；慢一点，也是在往前走。"},
		{Level: "中吉", Stars: 4, Good: "修 bug、读书、给久未联系的人发条消息", Bad: "临时改方案、把话说满", Verse: "灯火可亲，案头可安；做完一件小事，也算今日有成。"},
		{Level: "中吉", Stars: 4, Good: "运动、早睡、把预算记清楚", Bad: "冲动消费、替情绪做决定", Verse: "身安则事安，先把呼吸调匀，再谈远方。"},
		{Level: "小吉", Stars: 3, Good: "散步、听歌、把桌面收拾干净", Bad: "熬夜、翻看别人的进度条", Verse: "小满胜万全；今天的好运，是没发生什么坏事。"},
		{Level: "小吉", Stars: 3, Good: "买菜做饭、给植物浇水、早点回家", Bad: "硬撑、把疲惫当成懒", Verse: "一蔬一饭皆是修行，烟火气里藏着最稳的运气。"},
		{Level: "小吉", Stars: 3, Good: "列清单、回一封邮件、练十分钟字", Bad: "同时开三件事、反复刷新消息", Verse: "心定则手稳；把注意力收回来，运势自然聚拢。"},
		{Level: "末吉", Stars: 2, Good: "守成、读书、把话说慢一点", Bad: "签约、远行、替人出头", Verse: "云低风缓，宜静不宜动；今日守住本分，便是上策。"},
		{Level: "末吉", Stars: 2, Good: "备份文件、检查账单、早睡", Bad: "赌气、借贷、临时起意", Verse: "未雨绸缪者不惧阴天；把伞带好，路照旧走。"},
		{Level: "平", Stars: 2, Good: "按部就班、把水喝够、少说两句", Bad: "熬夜、许愿、把希望全押在别人身上", Verse: "日子平平，正是养精蓄锐时；无事发生，也是一种福气。"},
	}
}

// NewFortune creates the daily fortune plugin.
func NewFortune(opts FortuneOptions) sdk.Plugin {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	random := opts.Rand
	if random == nil {
		random = rand.Intn
	}
	return &fortunePlugin{now: now, random: random, signs: builtinSigns(), illustration: opts.Illustration, card: fortuneCardHTML()}
}

type fortunePlugin struct {
	now          func() time.Time
	random       func(n int) int
	signs        []fortuneSign
	locks        fortuneLockSet
	illustration IllustrationProvider
	card         *sdk.HTMLTemplate
}

// fortuneLockSet serialises one account+user state transition without
// serialising unrelated users. Entries are reference counted and removed after
// the last waiter leaves, so the key set cannot grow for the process lifetime.
type fortuneLockSet struct {
	mu      sync.Mutex
	entries map[string]*fortuneLockEntry
}

type fortuneLockEntry struct {
	mu   sync.Mutex
	refs int
}

func (s *fortuneLockSet) lock(key string) func() {
	s.mu.Lock()
	if s.entries == nil {
		s.entries = make(map[string]*fortuneLockEntry)
	}
	entry := s.entries[key]
	if entry == nil {
		entry = &fortuneLockEntry{}
		s.entries[key] = entry
	}
	entry.refs++
	s.mu.Unlock()

	entry.mu.Lock()
	return func() {
		// Release the critical section before dropping our reference. A newcomer
		// may then either reuse this entry or create a fresh one, but can never
		// overlap a state transition that is still holding the old mutex.
		entry.mu.Unlock()
		s.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(s.entries, key)
		}
		s.mu.Unlock()
	}
}

// Descriptor identifies the fortune plugin and limits it to message events.
func (p *fortunePlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           FortunePluginID,
		Version:      FortuneVersion,
		Priority:     FortunePriority,
		Description:  "今日运势与悔签",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage, sdk.CapabilityRender},
	}
}

// Register installs the draw, redraw and origin rules.
func (p *fortunePlugin) Register(router sdk.Router) error {
	for _, rule := range []struct {
		id          string
		pattern     string
		description string
		redraw      bool
	}{
		{"logier.jrys.draw", `^#?(今日运势|运势)$`, "抽取今日运势", false},
		{"logier.jrys.redraw", `^#?(悔签|重新抽取运势)$`, "重抽今日运势（每日一次）", true},
	} {
		rule := rule
		if err := router.Rule(sdk.Rule{ID: rule.id, Event: "message", Pattern: rule.pattern, Description: rule.description}, func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
			return p.handle(ctx, c, rule.redraw)
		}); err != nil {
			return err
		}
	}
	return router.Rule(sdk.Rule{
		ID:          "logier.jrys.origin",
		Event:       "message",
		Pattern:     originPattern,
		Description: "查看引用运势卡片使用的背景原图",
	}, p.handleOrigin)
}

// handleOrigin answers only when this plugin has its own receipt. If the quoted
// card belongs to the later sign plugin, Next lets that plugin resolve its own
// store without either plugin reading the other's keys.
func (p *fortunePlugin) handleOrigin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	enabled := c != nil && fortuneEnabled(c.Config)
	return handleCardOriginCommand(ctx, c, enabled)
}

func (p *fortunePlugin) Start(context.Context) error { return nil }

func (p *fortunePlugin) Stop(context.Context) error { return nil }

// fortuneRecord is the persisted state of one account+user pair. Index points
// into the plugin's sign pool rather than storing the text, so a future pool
// edit cannot silently resurrect an outdated verse.
type fortuneRecord struct {
	Date    string `json:"date"`
	Index   int    `json:"index"`
	Redrawn bool   `json:"re_drawn"`
}

func fortuneKey(accountID, userID int64) string {
	return fmt.Sprintf("fortune:%d:%d", accountID, userID)
}

func (p *fortunePlugin) handle(ctx context.Context, c *sdk.Context, redraw bool) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !fortuneEnabled(c.Config) {
		return sdk.Next, nil
	}
	if c.Store == nil {
		return p.replyText(ctx, c, fortuneUnavailableText)
	}
	key := fortuneKey(c.Runtime.AccountID, c.Event.UserID)
	data, err := p.apply(ctx, c, key, redraw)
	if err != nil {
		return p.replyText(ctx, c, fortuneUnavailableText)
	}
	// The backdrop is chosen after the state transition, outside the per-user
	// lock, so a slow source never serialises a user's redraw decision.
	data.Poster = fortuneIllustration(ctx, p.illustration, c)
	return p.replyCard(ctx, c, data)
}

// fortuneIllustration resolves one picture as a full-paper poster. The URI is
// generated from validated bytes, never from user text, so template.URL/CSS are
// safe here.
func fortuneIllustration(ctx context.Context, provider IllustrationProvider, c *sdk.Context) CardPoster {
	return IllustrationJPEGPoster(ctx, provider, IllustrationRequest{
		Kind: "fortune", AccountID: c.Runtime.AccountID, GroupID: c.Event.GroupID,
	}, 700)
}

// apply protects the complete read-check-draw-save transition. It returns all
// card data before the caller renders or sends, keeping those slow operations
// outside the per-user lock. The write is a compare-and-swap on the raw value
// read in the same attempt, so two processes can never overwrite each other;
// a lost swap re-reads and re-decides instead of clobbering (AGENTS.md §2).
func (p *fortunePlugin) apply(ctx context.Context, c *sdk.Context, key string, redraw bool) (fortuneCardData, error) {
	unlock := p.locks.lock(key)
	defer unlock()

	today := p.now().Format(fortuneDateLayout)
	for attempt := 0; attempt < fortuneCASAttempts; attempt++ {
		record, raw, err := p.loadRecord(ctx, c.Store, key)
		if err != nil {
			return fortuneCardData{}, err
		}
		hasToday := record.Date == today

		status := ""
		next := record
		write := false
		switch {
		case redraw && hasToday && record.Redrawn:
			// The redraw budget is one per day: keep the current sign untouched.
			status = fortuneExhaustedStatus
		case redraw && hasToday:
			next.Index = p.pick(record.Index)
			next.Redrawn = true
			status = fortuneRedrawnStatus
			write = true
		case redraw:
			next = fortuneRecord{Date: today, Index: p.pick(-1)}
			status = "今日首签已测算"
			write = true
		case hasToday:
			status = "今日已测算，签文保持不变"
		default:
			next = fortuneRecord{Date: today, Index: p.pick(-1)}
			status = "今日运势已测算"
			write = true
		}
		if write {
			encoded, err := json.Marshal(next)
			if err != nil {
				return fortuneCardData{}, err
			}
			swapped, err := c.Store.CompareAndSwap(ctx, key, raw, encoded, 0)
			if err != nil {
				return fortuneCardData{}, err
			}
			if !swapped {
				// Re-read: another writer may have stored today's record; the next
				// iteration reuses it, including its redraw budget.
				continue
			}
			record = next
		}

		sign := p.signAt(record.Index)
		return fortuneCardData{
			Name:        fortuneName(c.Event),
			Date:        today,
			Status:      status,
			Level:       sign.Level,
			Stars:       starBar(sign.Stars),
			Good:        sign.Good,
			Bad:         sign.Bad,
			Verse:       sign.Verse,
			ThemeClass:  pluginkit.CardThemeClass(pluginkit.ThemeMysticDark),
			DesignCSS:   template.CSS(pluginkit.CardDesignCSS(pluginkit.ThemeMysticDark)),
			Corners:     template.HTML(pluginkit.JournalCornersHTML()),
			BrandFooter: template.HTML(pluginkit.BrandWatermarkHTML()),
		}, nil
	}
	return fortuneCardData{}, errFortuneConflict
}

// loadRecord returns the decoded record plus the raw bytes read from the store.
// The raw value is what a compare-and-swap must expect: nil when the key is
// absent ("must be absent"), the exact bytes when a record exists — including a
// corrupt one, which is treated as absent by the caller but still occupies the
// key (AGENTS.md §2). Any other storage failure is reported separately so the
// caller can answer with the friendly storage message.
func (p *fortunePlugin) loadRecord(ctx context.Context, store sdk.KVStore, key string) (fortuneRecord, []byte, error) {
	raw, err := store.Get(ctx, key)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return fortuneRecord{}, nil, nil
	}
	if err != nil {
		return fortuneRecord{}, nil, err
	}
	var record fortuneRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		// A corrupt record is treated as absent: the next write replaces it.
		return fortuneRecord{}, raw, nil
	}
	return record, raw, nil
}

// pick chooses a sign index, optionally avoiding exclude. The pool has more
// than one entry in practice; a single-entry pool still returns 0.
func (p *fortunePlugin) pick(exclude int) int {
	n := len(p.signs)
	if n <= 1 {
		return 0
	}
	limit := n
	if exclude >= 0 && exclude < n {
		limit = n - 1
	}
	index := p.random(limit)
	index %= limit
	if index < 0 {
		index += limit
	}
	if exclude >= 0 && exclude < n && index >= exclude {
		index++
	}
	return index
}

func (p *fortunePlugin) signAt(index int) fortuneSign {
	if index < 0 || index >= len(p.signs) {
		return p.signs[0]
	}
	return p.signs[index]
}

type fortuneCardData struct {
	Name   string
	Date   string
	Status string
	Level  string
	Stars  string
	Good   string
	Bad    string
	Verse  string
	// Poster carries the full-paper JPEG and the portrait/wide class. Empty
	// fields mean no picture and the template keeps its mystic gradient.
	Poster CardPoster

	ThemeClass  string
	DesignCSS   template.CSS
	Corners     template.HTML
	BrandFooter template.HTML
}

func (p *fortunePlugin) replyCard(ctx context.Context, c *sdk.Context, data fortuneCardData) (sdk.Result, error) {
	html, err := p.card.Render(data)
	if err != nil {
		return p.replyText(ctx, c, fortuneText(data, ""))
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: html,
		Options: sdk.RenderOptions{
			Width: 700, Height: fortuneCardHeight(data), DeviceScaleFactor: 1.0,
			WaitUntil: sdk.WaitDocumentStable, WaitSelector: "#ready",
		},
	})
	if outcome.Image != nil {
		segment, err := pluginkit.CompressCardTo(outcome.Image.Data, pluginkit.MaxCardBytes)
		if err != nil {
			return p.replyText(ctx, c, fortuneText(data, outcome.Text))
		}
		result, err := c.Reply(ctx, cardSegments(c.Event, segment)...)
		if err == nil && result.MessageID != 0 {
			storeCardOrigin(ctx, c, "fortune", result.MessageID, data.Poster)
		}
		return sdk.Stop, err
	}
	return p.replyText(ctx, c, fortuneText(data, outcome.Text))
}

// fortuneCardHeight keeps the 1020 px poster baseline while the panel packs its
// real content height. The clear band flexes into the leftover space, so a short
// verse shows more art; once the panel exceeds the 520 px base budget the card
// grows and the band stays at its 458 px floor.
func fortuneCardHeight(data fortuneCardData) int {
	required := float64(fortuneCardOuterInset+fortunePosterTopHeight+fortuneCardBottomMargin) + fortunePanelRequiredHeight(data)
	if required <= float64(fortuneCardBaseHeight) {
		return fortuneCardBaseHeight
	}
	return int(math.Ceil(required))
}

// fortunePanelRequiredHeight models the panel's CSS boxes at the 644 px panel
// width: 20+14 px padding plus the 1 px border, identity, 18+84 px stats,
// 14 px + the compact 48 px luck row, 16 px + the compact note, and the footer.
func fortunePanelRequiredHeight(data fortuneCardData) float64 {
	nameLines := fortuneNameLines(data.Name)
	identity := float64(fortuneIdentityMinHeight)
	if nameLines > 1 {
		identity += float64(nameLines-1) * fortuneNameLineHeight
	}

	luckLines := max(fortuneTextLines(data.Good, 230, 12.5, 7), fortuneTextLines(data.Bad, 230, 12.5, 7))
	luck := math.Max(float64(fortuneLuckPillMinHeight), float64(fortuneLuckPadding)+float64(luckLines)*fortuneLuckLineHeight)

	verseLines := fortuneTextLines(data.Verse, 560, 15, 8)
	note := float64(fortuneNoteBlockHeight) + float64(verseLines)*fortuneVerseLineHeight

	return float64(fortunePanelPadding) +
		identity +
		fortuneStatsTopGap + fortuneStatsBlockHeight +
		fortuneLuckTopGap + luck +
		fortuneTextGap + note +
		fortuneFooterBlockHeight
}

func fortuneNameLines(name string) int {
	lines := (utf8.RuneCountInString(strings.TrimSpace(name)) + fortuneNameRunesPerLine - 1) / fortuneNameRunesPerLine
	if lines < 1 {
		lines = 1
	}
	if lines > fortuneMaxNameLines {
		lines = fortuneMaxNameLines
	}
	return lines
}

// fortuneTextLines estimates wrapped lines with one em per wide glyph and a
// one-character reserve for kerning. It mirrors signTextLines but keeps this
// card's own widths independent from the check-in panel.
func fortuneTextLines(text string, width, runeWidth, asciiWidth float64) int {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 1
	}
	total := 0.0
	for _, r := range trimmed {
		if r < 0x80 {
			total += asciiWidth
			continue
		}
		total += runeWidth
	}
	effective := width - runeWidth
	if effective < width/2 {
		effective = width / 2
	}
	lines := int(math.Ceil(total / effective))
	if lines < 1 {
		return 1
	}
	return lines
}

func (p *fortunePlugin) replyText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	_, err := c.Reply(ctx, cardSegments(c.Event, sdk.Text(text))...)
	return sdk.Stop, err
}

// fortuneText renders the readable fallback. note is the render service's own
// explanation and is only appended when it exists, so a storage error message
// does not inherit a rendering apology.
func fortuneText(data fortuneCardData, note string) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "【今日运势】%s\n", data.Name)
	fmt.Fprintf(&builder, "日期：%s\n", data.Date)
	fmt.Fprintf(&builder, "状态：%s\n", data.Status)
	fmt.Fprintf(&builder, "%s %s\n", data.Level, data.Stars)
	fmt.Fprintf(&builder, "宜：%s\n", data.Good)
	fmt.Fprintf(&builder, "忌：%s\n", data.Bad)
	fmt.Fprintf(&builder, "签语：%s", data.Verse)
	if trimmed := strings.TrimSpace(note); trimmed != "" {
		fmt.Fprintf(&builder, "\n（%s）", trimmed)
	}
	return builder.String()
}

// cardSegments prefixes a group reply with an at-segment so a card in a busy
// group is attributable; private replies carry only the payload.
func cardSegments(evt *sdk.Event, content sdk.Segment) []sdk.Segment {
	if evt.GroupID > 0 && evt.UserID > 0 {
		return []sdk.Segment{sdk.At(evt.UserID), content}
	}
	return []sdk.Segment{content}
}

func fortuneName(evt *sdk.Event) string {
	if name := strings.TrimSpace(evt.Sender.Card); name != "" {
		return name
	}
	if name := strings.TrimSpace(evt.Sender.Nickname); name != "" {
		return name
	}
	return strconv.FormatInt(evt.UserID, 10)
}

func starBar(stars int) string {
	if stars < 0 {
		stars = 0
	}
	if stars > 5 {
		stars = 5
	}
	return strings.Repeat("★", stars) + strings.Repeat("☆", 5-stars)
}

func fortuneEnabled(view sdk.ConfigView) bool {
	if view == nil {
		return true
	}
	raw, ok := view.Get("enabled")
	if !ok {
		return true
	}
	var enabled bool
	if err := json.Unmarshal(raw, &enabled); err != nil {
		return true
	}
	return enabled
}
