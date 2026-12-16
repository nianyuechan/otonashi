package logier

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"math"
	"math/rand"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// SignPluginID is the stable identifier of the daily check-in plugin.
	SignPluginID = "logier.sign"
	// SignVersion is the plugin version reported by Descriptor.
	SignVersion = "0.1.0"
	// SignPriority runs after logier.jrys (31) and before bench (50).
	SignPriority = 32

	signDateLayout        = "2006-01-02"
	signDisplayDateLayout = "2006/01/02"

	signUnavailableText   = "签到记录暂时不可用，请稍后重试。"
	signRepeatStatus      = "今日已签到"
	signCompactQuoteRunes = 72

	// The poster uses the full 700 px paper. The JPEG is encoded at the same
	// width; portrait material covers the sheet and wide material keeps a
	// complete feathered foreground over a blurred copy.
	signCardWidth         = 700
	signIllustrationWidth = 700

	// signImageTargetBytes and signImageMaxBytes deliberately coincide: the
	// outbound card must never exceed 256 KiB of decoded bytes. The OneBot
	// array segment wraps that in base64, so the wire payload stays near 341 KiB.
	signImageTargetBytes = 256 << 10
	signImageMaxBytes    = 256 << 10
	// The 700 px sheet is already crisp on a phone. Rendering at 1x keeps the
	// Chromium capture under the 200 ms card budget while the JPEG path keeps
	// the send payload well below 256 KiB.
	signImageScale = 1.0
)

// QuoteProvider supplies the daily closing line. A provider that returns an
// error or a blank string is ignored and the built-in offline pool is used,
// so a remote quote service can never block a check-in.
type QuoteProvider interface {
	Quote(ctx context.Context) (string, error)
}

// SignOptions injects the clock, the gain randomness, and the optional quote
// source. Zero values use time.Now, the concurrency-safe math/rand global
// source, and the built-in offline pool. Illustration and Avatar may be called
// concurrently for one check-in; providers must support concurrent calls and
// return promptly when their context is cancelled.
type SignOptions struct {
	Now func() time.Time
	// RandIntn returns a value in [0, n). Out-of-range values are normalised
	// instead of trusted. Default rand.Intn.
	RandIntn func(n int) int
	Quote    QuoteProvider
	// Illustration supplies the card picture. A nil provider, an error, or a
	// failed lookup leaves the hero image empty; the card keeps its theme
	// gradient and journal frame instead of drawing a substitute picture.
	Illustration IllustrationProvider
	// Avatar optionally supplies validated QQ avatar bytes. A nil provider or a
	// failed lookup keeps the deterministic first-character placeholder.
	Avatar AvatarProvider
	// Logger records fixed render/send measurements; a nil logger discards them.
	Logger *slog.Logger
}

// builtinQuotes is the offline fallback pool. It has more than eight entries
// and contains no network reference, so a deployment without a quote provider
// still gets a varied daily line.
func builtinQuotes() []string {
	return []string{
		"把今天该做的事做完，就是最好的运气。",
		"慢慢来，比较快；稳住节奏的人才走得远。",
		"你不需要每天都很好，只要别停在原地。",
		"早起一点，世界就多给你一段安静的时间。",
		"认真吃饭，好好睡觉，是成年人最实在的自律。",
		"今天的努力也许没人看见，但明天的你会感谢它。",
		"允许自己休息，也允许自己重新开始。",
		"把注意力放回手上这件事，焦虑就会小一点。",
		"走得慢没关系，方向对就好。",
		"愿你今天遇到的难题，都比昨天小一点。",
		"多喝一杯水，多走一段路，日子会慢慢变好。",
	}
}

// NewSign creates the check-in plugin.
func NewSign(opts SignOptions) sdk.Plugin {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	random := opts.RandIntn
	if random == nil {
		random = rand.Intn
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &signPlugin{now: now, randomIntn: random, quote: opts.Quote, quotes: builtinQuotes(), illustration: opts.Illustration, avatar: opts.Avatar, card: signCardHTML(), logger: logger}
}

type signPlugin struct {
	now          func() time.Time
	randomIntn   func(n int) int
	quote        QuoteProvider
	quotes       []string
	illustration IllustrationProvider
	avatar       AvatarProvider
	card         *sdk.HTMLTemplate
	logger       *slog.Logger
}

// Descriptor identifies the check-in plugin and limits it to message events.
func (p *signPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           SignPluginID,
		Version:      SignVersion,
		Priority:     SignPriority,
		Description:  "每日签到与打卡",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage, sdk.CapabilityRender},
	}
}

// Register installs the single check-in rule.
func (p *signPlugin) Register(router sdk.Router) error {
	if err := router.Rule(sdk.Rule{ID: "logier.sign.daily", Event: "message", Pattern: `^#?(今日)?(签到|打卡)$`, Description: "每日签到，生成运势卡片"}, p.handle); err != nil {
		return err
	}
	return router.Rule(sdk.Rule{
		ID:          "logier.sign.origin",
		Event:       "message",
		Pattern:     originPattern,
		Description: "查看引用签到卡片使用的背景原图",
	}, p.handleOrigin)
}

// handleOrigin is the tail of the two-plugin command chain: jrys yields on a
// miss, and sign either serves its own receipt or gives the definitive missing
// message.
func (p *signPlugin) handleOrigin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	enabled := c != nil && signEnabled(c.Config)
	return handleCardOriginCommand(ctx, c, enabled)
}

func (p *signPlugin) Start(context.Context) error { return nil }

func (p *signPlugin) Stop(context.Context) error { return nil }

// signRecord is the per account+user state. LastGain is kept so a repeat
// check-in can still show what today was worth.
type signRecord struct {
	Favor    int    `json:"favor"`
	Days     int    `json:"days"`
	LastDate string `json:"last_date"`
	LastGain int    `json:"last_gain"`
}

// signBoard is the per account+group ranking. JSON object keys must be strings,
// so member ids are stored as decimal text and parsed back for sorting.
type signBoard struct {
	Favor map[string]int `json:"favor"`
}

func signUserKey(accountID, userID int64) string {
	return fmt.Sprintf("sign:user:%d:%d", accountID, userID)
}

func signGroupKey(accountID, groupID int64) string {
	return fmt.Sprintf("sign:group:%d:%d", accountID, groupID)
}

const (
	// signCASAttempts bounds the optimistic retry loop. A lost race re-reads the
	// latest state and retries; exhaustion degrades the board to "rank
	// unavailable" (or fails the personal write) instead of spin-locking a
	// dispatcher partition forever.
	signCASAttempts = 32
	// signCASRetryBase is the first backoff step; later failures back off
	// linearly capped at signCASRetryMax.
	signCASRetryBase = 200 * time.Microsecond
	signCASRetryMax  = 2 * time.Millisecond
)

var errSignConflict = errors.New("sign state changed too often")

// sleepSignCAS backs off after a lost compare-and-swap. It yields immediately
// for the first few attempts, then sleeps briefly to break thundering herds of
// same-group check-ins, while staying cancellable by the event context.
func sleepSignCAS(ctx context.Context, attempt int) {
	if attempt < 3 {
		runtime.Gosched()
		return
	}
	delay := time.Duration(attempt-2) * signCASRetryBase
	if delay > signCASRetryMax {
		delay = signCASRetryMax
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

func (p *signPlugin) handle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !signEnabled(c.Config) {
		return sdk.Next, nil
	}
	if c.Store == nil {
		return p.replyText(ctx, c, signUnavailableText)
	}
	now := p.now()
	today := now.Format(signDateLayout)
	inGroup := c.Event.GroupID > 0

	state, err := p.apply(ctx, c, today, inGroup)
	if err != nil {
		return p.replyText(ctx, c, signUnavailableText)
	}
	quote := p.quoteText(ctx)
	poster, avatar := p.resolveCardImages(ctx, IllustrationRequest{
		Kind: "sign", AccountID: c.Runtime.AccountID, GroupID: c.Event.GroupID, UserID: c.Event.UserID, Store: c.Store,
	}, AvatarRequest{
		AccountID: c.Runtime.AccountID, GroupID: c.Event.GroupID, UserID: c.Event.UserID, Store: c.Store,
	})
	data := signCardData{
		Name:        signDisplayName(c.Event),
		Greeting:    signGreeting(now.Hour()),
		Date:        now.Format(signDisplayDateLayout),
		Status:      state.status,
		GainText:    state.gainText,
		GainStat:    fmt.Sprintf("+%d 好感", state.gain),
		SignLine:    state.gainText,
		Favor:       state.favor,
		Days:        state.days,
		Rank:        state.rank,
		ShowRank:    inGroup && state.rank > 0,
		RankText:    state.rankText,
		Quote:       quote,
		LongQuote:   len([]rune(strings.TrimSpace(quote))) > signCompactQuoteRunes,
		AvatarImage: avatar,
		// The picture is chosen outside the state lock, like the quote.
		Poster:      poster,
		ThemeClass:  pluginkit.CardThemeClass(pluginkit.ThemeWarmLight),
		DesignCSS:   template.CSS(pluginkit.CardDesignCSS(pluginkit.ThemeWarmLight)),
		Corners:     template.HTML(pluginkit.JournalCornersHTML()),
		BrandFooter: template.HTML(pluginkit.BrandWatermarkHTML()),
	}
	return p.replyCard(ctx, c, data)
}

// resolveCardImages overlaps the independent picture and avatar lookups after
// the quote has been chosen. It joins the avatar lookup before returning, even
// when the picture provider panics.
func (p *signPlugin) resolveCardImages(ctx context.Context, pictureRequest IllustrationRequest, avatarRequest AvatarRequest) (CardPoster, template.URL) {
	if p.avatar == nil {
		return IllustrationJPEGPoster(ctx, p.illustration, pictureRequest, signIllustrationWidth), ""
	}

	workCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	var avatar template.URL
	var avatarPanic any
	go func() {
		defer close(done)
		defer func() {
			if recovered := recover(); recovered != nil {
				avatarPanic = recovered
				cancel()
			}
		}()
		resolved, err := p.avatar.Avatar(workCtx, avatarRequest)
		if err == nil && len(resolved.Data) > 0 {
			avatar = template.URL(resolved.DataURI())
		}
	}()
	defer func() {
		cancel()
		<-done
	}()

	poster := IllustrationJPEGPoster(workCtx, p.illustration, pictureRequest, signIllustrationWidth)
	<-done
	if avatarPanic != nil {
		// Keep the existing dispatcher panic boundary on the handler goroutine.
		panic(avatarPanic)
	}
	return poster, avatar
}

type signState struct {
	status   string
	gainText string
	gain     int
	favor    int
	days     int
	rank     int
	rankText string
}

// apply records today's check-in and refreshes the group board with optimistic
// compare-and-swap loops. No process-local lock is involved: a second instance
// sharing Redis can only win one swap for the same snapshot, the loser re-reads
// and retries, so a personal gain or a board member is never silently lost.
// Rendering and the quote lookup happen after both writes.
func (p *signPlugin) apply(ctx context.Context, c *sdk.Context, today string, inGroup bool) (signState, error) {
	accountID := c.Runtime.AccountID
	userID := c.Event.UserID
	key := signUserKey(accountID, userID)

	record, firstToday, err := p.claimSignRecord(ctx, c.Store, key, today)
	if err != nil {
		return signState{}, err
	}

	state := signState{favor: record.Favor, days: record.Days, gain: record.LastGain}
	if firstToday {
		state.status = "签到成功"
		state.gainText = fmt.Sprintf("好感度+%d", record.LastGain)
	} else {
		state.status = signRepeatStatus
		state.gainText = fmt.Sprintf("今日已签到，今日已获得 +%d 好感", record.LastGain)
	}

	if !inGroup {
		state.rankText = "私聊签到"
		return state, nil
	}

	board, err := p.updateSignBoard(ctx, c.Store, accountID, c.Event.GroupID, userID, record.Favor)
	if err != nil {
		// The personal record is already durable; losing the board only hides
		// the rank, so the check-in still succeeds.
		state.rankText = "群排名暂不可用"
		return state, nil
	}
	state.rank = rankOf(board, userID)
	state.rankText = signRankText(state.rank)
	return state, nil
}

// claimSignRecord adds today's gain exactly once across all instances. The gain
// is sampled lazily and reused across retries; a loser whose retry observes
// another instance's successful write returns a repeat state instead of adding
// a second gain.
func (p *signPlugin) claimSignRecord(ctx context.Context, store sdk.KVStore, key, today string) (signRecord, bool, error) {
	var pendingGain int
	gainReady := false
	for attempt := 0; attempt < signCASAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return signRecord{}, false, err
		}
		raw, record, err := p.loadRecordRaw(ctx, store, key)
		if err != nil {
			return signRecord{}, false, err
		}
		if record.LastDate == today {
			return record, false, nil
		}
		if !gainReady {
			pendingGain = p.gain()
			gainReady = true
		}
		next := record
		next.Favor += pendingGain
		next.Days++
		next.LastDate = today
		next.LastGain = pendingGain
		nextRaw, err := json.Marshal(next)
		if err != nil {
			return signRecord{}, false, err
		}
		swapped, err := store.CompareAndSwap(ctx, key, raw, nextRaw, 0)
		if err != nil {
			return signRecord{}, false, err
		}
		if swapped {
			return next, true, nil
		}
		sleepSignCAS(ctx, attempt)
	}
	return signRecord{}, false, errSignConflict
}

// updateSignBoard rewrites only the caller's member entry. A same-day repeat
// whose entry already carries the durable favor performs no write at all. On a
// lost race the whole board is re-read so concurrent members are preserved.
func (p *signPlugin) updateSignBoard(ctx context.Context, store sdk.KVStore, accountID, groupID, userID int64, favor int) (signBoard, error) {
	key := signGroupKey(accountID, groupID)
	member := strconv.FormatInt(userID, 10)
	for attempt := 0; attempt < signCASAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return signBoard{}, err
		}
		raw, board, err := p.loadBoardRaw(ctx, store, key)
		if err != nil {
			return signBoard{}, err
		}
		current, present := board.Favor[member]
		if present && current == favor {
			return board, nil
		}
		board.Favor[member] = favor
		nextRaw, err := json.Marshal(board)
		if err != nil {
			return signBoard{}, err
		}
		swapped, err := store.CompareAndSwap(ctx, key, raw, nextRaw, 0)
		if err != nil {
			return signBoard{}, err
		}
		if swapped {
			return board, nil
		}
		sleepSignCAS(ctx, attempt)
	}
	return signBoard{}, errSignConflict
}

func (p *signPlugin) gain() int {
	raw := p.randomIntn(10)
	raw %= 10
	if raw < 0 {
		raw += 10
	}
	return raw + 1
}

func (p *signPlugin) loadRecord(ctx context.Context, store sdk.KVStore, key string) (signRecord, error) {
	_, record, err := p.loadRecordRaw(ctx, store, key)
	return record, err
}

// loadRecordRaw also returns the exact stored bytes so the caller can pass them
// back as the compare-and-swap expectation. A missing key yields nil raw; a
// corrupt or negative record yields its raw bytes plus a zero record, so the
// next swap repairs it atomically instead of silently overwriting a concurrent
// valid write.
func (p *signPlugin) loadRecordRaw(ctx context.Context, store sdk.KVStore, key string) ([]byte, signRecord, error) {
	raw, err := store.Get(ctx, key)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return nil, signRecord{}, nil
	}
	if err != nil {
		return nil, signRecord{}, err
	}
	var record signRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return raw, signRecord{}, nil
	}
	if record.Favor < 0 || record.Days < 0 {
		return raw, signRecord{}, nil
	}
	return raw, record, nil
}

func (p *signPlugin) saveRecord(ctx context.Context, store sdk.KVStore, key string, record signRecord) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return store.Set(ctx, key, raw, 0)
}

func (p *signPlugin) loadBoard(ctx context.Context, store sdk.KVStore, key string) (signBoard, error) {
	_, board, err := p.loadBoardRaw(ctx, store, key)
	return board, err
}

// loadBoardRaw returns the exact stored board bytes for compare-and-swap. A
// missing key yields nil raw; malformed JSON yields its bytes plus an empty
// board so a retry replaces the corruption instead of merging into garbage.
func (p *signPlugin) loadBoardRaw(ctx context.Context, store sdk.KVStore, key string) ([]byte, signBoard, error) {
	raw, err := store.Get(ctx, key)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return nil, signBoard{Favor: map[string]int{}}, nil
	}
	if err != nil {
		return nil, signBoard{}, err
	}
	var board signBoard
	if err := json.Unmarshal(raw, &board); err != nil || board.Favor == nil {
		return raw, signBoard{Favor: map[string]int{}}, nil
	}
	return raw, board, nil
}

func (p *signPlugin) saveBoard(ctx context.Context, store sdk.KVStore, key string, board signBoard) error {
	raw, err := json.Marshal(board)
	if err != nil {
		return err
	}
	return store.Set(ctx, key, raw, 0)
}

// rankOf counts members ahead of one user in a single pass: a higher favor, or
// the same favor with a smaller member id, ranks earlier. This keeps the old
// deterministic order without allocating or sorting the whole board while the
// state lock is held.
func rankOf(board signBoard, userID int64) int {
	favor, ok := board.Favor[strconv.FormatInt(userID, 10)]
	if !ok {
		return 0
	}
	rank := 1
	for raw, other := range board.Favor {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id == userID {
			continue
		}
		if other > favor || (other == favor && id < userID) {
			rank++
		}
	}
	return rank
}

func signRankText(rank int) string {
	if rank <= 0 {
		return "群排名暂不可用"
	}
	return fmt.Sprintf("群内第 %d 名", rank)
}

// signDisplayName follows the original Sign.js precedence: the group nickname
// first, then the group card, then the QQ number. jrys deliberately uses the
// card first, so this stays local to the sign card instead of changing another
// plugin's copy.
func signDisplayName(evt *sdk.Event) string {
	if evt == nil {
		return ""
	}
	if name := strings.TrimSpace(evt.Sender.Nickname); name != "" {
		return name
	}
	if name := strings.TrimSpace(evt.Sender.Card); name != "" {
		return name
	}
	return strconv.FormatInt(evt.UserID, 10)
}

// The card is a 700 px poster: the clear band has a 458 px floor and the
// frosted panel packs its real content height. Short quotes keep the 1020 px
// poster and let the band grow towards 640 px; a panel above the 520 px base
// budget grows the card while the band stays at its floor.
const (
	signCardBaseHeight   = 1020
	signPosterTopHeight  = 458
	signCardBottomMargin = 14
	signCardOuterInset   = 28
	signPanelBaseBudget  = signCardBaseHeight - signCardOuterInset - signPosterTopHeight - signCardBottomMargin
	// signCardGrowMargin absorbs font-metric rounding once the card has to grow.
	signCardGrowMargin = 8

	signPanelPadding = 40
	// signProfileHeight is the measured border-box height of .profile-row with
	// one name line: a 58 px avatar, 25 px name line, 7 px gap, 18.84 px sign
	// line, an 8 px gap and 28.39 px meta pills. The old 78 px min-height was
	// only a floor and left the required height 9.23 px short.
	signProfileHeight  = 87.25
	signNameLineHeight = 26
	// The name shares the row with the greeting; 430 px is a conservative
	// content width after the greeting and its gap.
	signNameLineWidth = 430
	signNameRuneWidth = 18
	// ASCII text is measured at a full em. Wide Latin glyphs approach 1em in the
	// PingFang/Microsoft YaHei stack, so the boundary is intentionally safe.
	signNameASCIIWidth = 18

	signStatsTopGap     = 16
	signStatsHeight     = 72
	signNoteTopGap      = 16
	signNoteBlockHeight = 30
	// signFooterHeight is the measured footer box: a 16 px top margin, a 45 px
	// footer, and no extra row gap. The previous 62 px over-counted by 1 px.
	signFooterHeight  = 61
	signNoteLineWidth = 560

	signQuoteShortLineHeight = 24.75
	signQuoteLongLineHeight  = 20.15
	signQuoteShortRuneWidth  = 15
	signQuoteShortASCIIWidth = 15
	signQuoteLongRuneWidth   = 13
	signQuoteLongASCIIWidth  = 13
)

// signCardLayout is everything that decides the render viewport height. The
// clear band is elastic above its floor, so a very tall picture cannot push the
// footer out while a short quote exposes more of the picture.
type signCardLayout struct {
	Name      string
	Quote     string
	LongQuote bool
}

// signCardHeight keeps the 1020 px poster baseline while the clear band flexes
// into the leftover space. A panel above the 520 px base budget grows the card,
// with the band held at its 458 px floor and the grow margin absorbing rounding.
func signCardHeight(layout signCardLayout) int {
	required := signCardRequiredHeight(layout)
	if required <= float64(signCardBaseHeight) {
		return signCardBaseHeight
	}
	return int(math.Ceil(required)) + signCardGrowMargin
}

// signCardRequiredHeight measures the 458 px clear-band floor plus the panel's
// compact content height at one em for CJK/ASCII text.
func signCardRequiredHeight(layout signCardLayout) float64 {
	return signCardOuterInset +
		signPosterTopHeight +
		signPanelRequiredHeight(layout) +
		signCardBottomMargin
}

func signPanelRequiredHeight(layout signCardLayout) float64 {
	profile := float64(signProfileHeight)
	if lines := signTextLines(layout.Name, signNameLineWidth, signNameRuneWidth, signNameASCIIWidth); lines > 1 {
		profile += float64(lines-1) * signNameLineHeight
	}

	fontSize := float64(signQuoteShortRuneWidth)
	asciiWidth := float64(signQuoteShortASCIIWidth)
	lineHeight := float64(signQuoteShortLineHeight)
	if layout.LongQuote {
		fontSize, asciiWidth, lineHeight = float64(signQuoteLongRuneWidth), float64(signQuoteLongASCIIWidth), float64(signQuoteLongLineHeight)
	}
	quoteLines := signTextLines(layout.Quote, signNoteLineWidth, fontSize, asciiWidth)
	note := float64(signNoteBlockHeight) + float64(quoteLines)*lineHeight

	return float64(signPanelPadding) +
		profile +
		signStatsTopGap + signStatsHeight +
		signNoteTopGap + note +
		signFooterHeight
}

// signTextLines estimates how many lines a run of text needs in a block that
// breaks anywhere (word-break: break-all). It reserves one character per line
// for rounding and kerning, so the estimate errs towards a taller card.
func signTextLines(text string, width, runeWidth, asciiWidth float64) int {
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

func signGreeting(hour int) string {
	switch {
	case hour >= 5 && hour < 9:
		return "清晨好"
	case hour >= 9 && hour < 12:
		return "上午好"
	case hour >= 12 && hour < 14:
		return "中午好"
	case hour >= 14 && hour < 18:
		return "下午好"
	default:
		return "晚上好"
	}
}

// quoteText prefers the injected provider and falls back to the offline pool on
// an error or a blank answer. The provider is called outside the state lock.
func (p *signPlugin) quoteText(ctx context.Context) string {
	if p.quote != nil {
		if text, err := p.quote.Quote(ctx); err == nil {
			if trimmed := strings.TrimSpace(text); trimmed != "" {
				return trimmed
			}
		}
	}
	if len(p.quotes) == 0 {
		return ""
	}
	index := p.randomIntn(len(p.quotes))
	index %= len(p.quotes)
	if index < 0 {
		index += len(p.quotes)
	}
	return p.quotes[index]
}

type signCardData struct {
	Name      string
	Greeting  string
	Date      string
	Status    string
	GainText  string
	GainStat  string
	SignLine  string
	Favor     int
	Days      int
	Rank      int
	ShowRank  bool
	RankText  string
	Quote     string
	LongQuote bool
	// AvatarImage is empty for the offline placeholder or an inline data URI for
	// an explicitly enabled, validated QQ avatar.
	AvatarImage template.URL
	// Poster carries the full-paper JPEG and the portrait/wide class. Empty
	// fields mean no picture and the template keeps its warm gradient.
	Poster CardPoster

	ThemeClass  string
	DesignCSS   template.CSS
	Corners     template.HTML
	BrandFooter template.HTML
}

func (p *signPlugin) replyCard(ctx context.Context, c *sdk.Context, data signCardData) (sdk.Result, error) {
	html, err := p.card.Render(data)
	if err != nil {
		return p.replyText(ctx, c, signText(data, ""))
	}
	renderStart := time.Now()
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: html,
		Options: sdk.RenderOptions{
			Width:             signCardWidth,
			Height:            signCardHeight(signCardLayout{Name: data.Name, Quote: data.Quote, LongQuote: data.LongQuote}),
			DeviceScaleFactor: signImageScale, WaitUntil: sdk.WaitDocumentStable, WaitSelector: "#ready",
		},
	})
	renderMS := time.Since(renderStart).Milliseconds()
	if outcome.Image != nil {
		renderBytes := len(outcome.Image.Data)
		segment, err := signImageSegment(outcome.Image.Data)
		if err != nil {
			p.logger.Warn("sign card compression failed", "render_ms", renderMS, "render_bytes", renderBytes, "error", err)
			return p.replyText(ctx, c, signText(data, outcome.Text))
		}
		outboundBytes, format := signSegmentSize(segment)
		sendStart := time.Now()
		result, sendErr := c.Reply(ctx, cardSegments(c.Event, segment)...)
		if sendErr == nil && result.MessageID != 0 {
			storeCardOrigin(ctx, c, "sign", result.MessageID, data.Poster)
		}
		p.logger.Info("sign card reply",
			"render_ms", renderMS,
			"render_bytes", renderBytes,
			"outbound_bytes", outboundBytes,
			"outbound_format", format,
			"send_ms", time.Since(sendStart).Milliseconds(),
			"error", sendErr,
		)
		return sdk.Stop, sendErr
	}
	return p.replyText(ctx, c, signText(data, outcome.Text))
}

// signSegmentSize reports the decoded payload and format without logging any
// image content. The base64 decode is bounded by the segment budget and only
// runs once on the send path.
func signSegmentSize(segment sdk.Segment) (int, string) {
	file, _ := segment.Data["file"].(string)
	payload, _ := strings.CutPrefix(file, "base64://")
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return len(payload), "unknown"
	}
	format := "png"
	if len(raw) >= 2 && raw[0] == 0xff && raw[1] == 0xd8 {
		format = "jpeg"
	}
	return len(raw), format
}

// signImageSegment delegates to the shared card compressor. Small PNG/JPEG
// captures are kept byte-for-byte; larger photographs are transcoded to JPEG
// and, if necessary, proportionally reduced. The 256 KiB ceiling is shared with
// every card renderer so no single card can regress the outbound send frame.
func signImageSegment(data []byte) (sdk.Segment, error) {
	return pluginkit.CompressCardTo(data, signImageMaxBytes)
}

func (p *signPlugin) replyText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	_, err := c.Reply(ctx, cardSegments(c.Event, sdk.Text(text))...)
	return sdk.Stop, err
}

func signText(data signCardData, note string) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "【每日签到】%s\n", data.Name)
	fmt.Fprintf(&builder, "%s！%s\n", data.Greeting, data.Status)
	fmt.Fprintf(&builder, "日期：%s\n", data.Date)
	fmt.Fprintf(&builder, "今日好感：%s\n", data.GainText)
	fmt.Fprintf(&builder, "累计好感：%d\n", data.Favor)
	fmt.Fprintf(&builder, "累计天数：%d 天\n", data.Days)
	fmt.Fprintf(&builder, "%s\n", data.RankText)
	fmt.Fprintf(&builder, "寄语：%s", data.Quote)
	if trimmed := strings.TrimSpace(note); trimmed != "" {
		fmt.Fprintf(&builder, "\n（%s）", trimmed)
	}
	return builder.String()
}

func signEnabled(view sdk.ConfigView) bool {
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
