// Package party implements four fully offline group chat party games:
// liar's dice, describe-and-guess, trivia elimination and story chain.
package party

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	PluginID = "party"
	Version  = "1.0.0"
	Priority = 49
)

// BackgroundImageRequest identifies the event asking for a card backdrop.
type BackgroundImageRequest struct {
	AccountID int64
	GroupID   int64
	UserID    int64
	Store     sdk.KVStore
}

// BackgroundImage carries the inline card URI plus the unscaled bytes kept for
// the #查看原图 receipt.
type BackgroundImage struct {
	URI          string
	Original     []byte
	OriginalMIME string
}

// Options injects the clock, time zone, shared illustration and deterministic
// random source. The zero value is a fully offline plugin.
type Options struct {
	Now                       func() time.Time
	Location                  *time.Location
	BackgroundImageWithOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
	Rand                      func(int) int
}

type plugin struct {
	nowFn            func() time.Time
	loc              *time.Location
	randFn           func(int) int
	backgroundOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
	cards            *cardSet
	guessBank        []string
	triviaBank       []triviaQuestion
	storyKeywords    []string
	storyOpenings    []string
	// notifyTimeout overrides the notification-phase budget; zero falls back to
	// defaultNotifyTimeout. Tests shorten it to exercise budget exhaustion.
	notifyTimeout time.Duration
	// itemBudget, fallbackTimeout and rollbackReserve override the matching
	// per-item timeout budgets in tests; zero keeps the production constants.
	itemBudget      time.Duration
	fallbackTimeout time.Duration
	rollbackReserve time.Duration
}

func New() sdk.Plugin { return NewWithOptions(Options{}) }

func NewWithOptions(opts Options) sdk.Plugin {
	return &plugin{
		nowFn:            opts.Now,
		loc:              opts.Location,
		randFn:           opts.Rand,
		backgroundOrigin: opts.BackgroundImageWithOrigin,
		guessBank:        append([]string(nil), guessWords...),
		triviaBank:       append([]triviaQuestion(nil), triviaQuestions...),
		storyKeywords:    append([]string(nil), storyKeywords...),
		storyOpenings:    append([]string(nil), storyOpenings...),
	}
}

func (p *plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      Version,
		Priority:     Priority,
		Description:  "群聊派对：大话骰、你说我猜、一站到底、故事接龙",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender, sdk.CapabilityStorage},
	}
}

func (p *plugin) ConfigSchema() sdk.ConfigSchema { return configSchema() }

func (p *plugin) Start(context.Context) error { return nil }
func (p *plugin) Stop(context.Context) error  { return nil }

func (p *plugin) Register(r sdk.Router) error {
	if r == nil {
		return errors.New("party: router is required")
	}
	cards, err := parsePartyCards()
	if err != nil {
		return err
	}
	p.cards = cards
	rules := []struct {
		id, pattern, description string
		handler                  sdk.HandlerFunc
	}{
		{"party.help", `^[#/]派对帮助$`, "查看群聊派对玩法与指令", p.handleHelp},
		{"party.origin", pluginkit.OriginPattern, "查看所引用派对卡片的原图", p.handleOrigin},

		{"party.dice.lobby", `^[#/](?:发起大话骰|大话骰)$`, "发起大话骰大厅", p.handleDiceLobby},
		{"party.dice.join", `^[#/]加入大话骰$`, "加入大话骰大厅", p.handleDiceJoin},
		{"party.dice.begin", `^[#/]开始大话骰$`, "开始大话骰并私聊发手骰", p.handleDiceBegin},
		{"party.dice.look", `^[#/]看骰子$`, "私聊查看自己的大话骰手骰", p.handleDiceLook},
		{"party.dice.bid", `^[#/](?:叫骰|叫)\s*(\d+)\s*个\s*([1-6])(?:\s*(斋|飞))?$`, "轮到自己时叫骰", p.handleDiceBid},
		{"party.dice.open", `^[#/]开蛊$`, "开蛊核对全场点数", p.handleDiceOpen},
		{"party.dice.abort", `^[#/]结束大话骰$`, "提前结束大话骰", p.handleDiceAbort},
		{"party.dice.rules", `^[#/]大话骰规则$`, "查看大话骰规则", p.handleDiceRules},

		{"party.guess.lobby", `^[#/](?:发起你说我猜|你说我猜)$`, "发起你说我猜大厅", p.handleGuessLobby},
		{"party.guess.join", `^[#/]加入你说我猜$`, "加入你说我猜大厅", p.handleGuessJoin},
		{"party.guess.begin", `^[#/]开始你说我猜$`, "开始你说我猜并私聊发词", p.handleGuessBegin},
		{"party.guess.peek", `^[#/]看题目$`, "私聊查看自己的出题词", p.handleGuessPeek},
		{"party.guess.swap", `^[#/]换词$`, "出题人更换本轮题目", p.handleGuessSwap},
		{"party.guess.answer", guessAnswerPattern.String(), "抢答你说我猜", p.handleGuessAnswer},
		{"party.guess.skip", `^[#/]跳过本词$`, "跳过当前题目", p.handleGuessSkip},
		{"party.guess.abort", `^[#/]结束你说我猜$`, "提前结束你说我猜", p.handleGuessAbort},

		{"party.trivia.lobby", `^[#/](?:发起一站到底|一站到底)$`, "发起一站到底大厅", p.handleTriviaLobby},
		{"party.trivia.join", `^[#/]加入一站到底$`, "加入一站到底大厅", p.handleTriviaJoin},
		{"party.trivia.begin", `^[#/]开始一站到底$`, "开始一站到底并出题", p.handleTriviaBegin},
		{"party.trivia.answer", `^[#/]答\s*([a-dA-D]|[^\s]+)$`, "作答一站到底", p.handleTriviaAnswer},
		{"party.trivia.abort", `^[#/]结束一站到底$`, "提前结束一站到底", p.handleTriviaAbort},

		{"party.story.lobby", `^[#/](?:发起故事接龙|故事接龙)$`, "发起故事接龙大厅", p.handleStoryLobby},
		{"party.story.join", `^[#/]加入故事接龙$`, "加入故事接龙大厅", p.handleStoryJoin},
		{"party.story.begin", `^[#/]开始故事接龙$`, "开始故事接龙并给出开篇", p.handleStoryBegin},
		{"party.story.write", `^[#/](?:续写|讲述)\s*(.+)$`, "轮到自己在故事接龙中续写一段", p.handleStoryWrite},
		{"party.story.abort", `^[#/]结束故事接龙$`, "提前结束故事接龙并合集", p.handleStoryAbort},
	}
	for _, rule := range rules {
		if err := r.Rule(sdk.Rule{ID: rule.id, Event: "message", Pattern: rule.pattern, Permission: sdk.PermissionAll, Description: rule.description}, rule.handler); err != nil {
			return err
		}
	}
	return r.Task(sdk.Task{ID: "party.timers", Every: 5 * time.Second}, p.tickTimers)
}

func (p *plugin) now() time.Time {
	if p != nil && p.nowFn != nil {
		return p.nowFn()
	}
	return time.Now()
}

func (p *plugin) location() *time.Location {
	if p != nil && p.loc != nil {
		return p.loc
	}
	return time.Local
}

func (p *plugin) localNow() time.Time { return p.now().In(p.location()) }

func (p *plugin) notifyBudget() time.Duration {
	if p != nil && p.notifyTimeout > 0 {
		return p.notifyTimeout
	}
	return defaultNotifyTimeout
}

func (p *plugin) fallbackBudget() time.Duration {
	if p != nil && p.fallbackTimeout > 0 {
		return p.fallbackTimeout
	}
	return defaultFallbackTimeout
}

func (p *plugin) rollbackReserveBudget() time.Duration {
	if p != nil && p.rollbackReserve > 0 {
		return p.rollbackReserve
	}
	return timerBudget
}

func (p *plugin) itemBudgetLimit() time.Duration {
	if p != nil && p.itemBudget > 0 {
		return p.itemBudget
	}
	return timeoutItemBudget
}

// notifyLimits returns the deadline limits inside a per-item context: final
// leaves the rollback reserve free, pre additionally leaves the fallback
// reserve free for a later plain-text or secondary-channel attempt.
func (p *plugin) notifyLimits(parent context.Context, withFallback bool) (pre, final time.Time) {
	itemDeadline, ok := parent.Deadline()
	if !ok {
		return time.Time{}, time.Time{}
	}
	final = itemDeadline.Add(-p.rollbackReserveBudget())
	pre = final
	if withFallback {
		pre = final.Add(-p.fallbackBudget())
	}
	return pre, final
}

// contextWithDeadline derives a notification context deadline from the
// injected clock (production time.Now) and clamps it to limit when set.
func (p *plugin) contextWithDeadline(parent context.Context, budget time.Duration, limit time.Time) (context.Context, context.CancelFunc) {
	deadline := p.now().Add(budget)
	if !limit.IsZero() && deadline.After(limit) {
		deadline = limit
	}
	return context.WithDeadline(parent, deadline)
}

func (p *plugin) randInt(n int) int {
	if n <= 0 {
		return 0
	}
	if p != nil && p.randFn != nil {
		v := p.randFn(n)
		if v < 0 {
			v = -v
		}
		return v % n
	}
	return rand.IntN(n)
}

func (p *plugin) newRoundID() string {
	var buf [6]byte
	if _, err := cryptorand.Read(buf[:]); err != nil {
		return fmt.Sprintf("%x-%x", time.Now().UnixNano(), p.randInt(1<<20))
	}
	return hex.EncodeToString(buf[:])
}

func shuffleStrings(source []string, randInt func(int) int) []string {
	deck := append([]string(nil), source...)
	for index := len(deck) - 1; index > 0; index-- {
		other := randInt(index + 1)
		deck[index], deck[other] = deck[other], deck[index]
	}
	return deck
}

func shuffleInts(count int, randInt func(int) int) []int {
	deck := make([]int, count)
	for index := range deck {
		deck[index] = index
	}
	for index := count - 1; index > 0; index-- {
		other := randInt(index + 1)
		deck[index], deck[other] = deck[other], deck[index]
	}
	return deck
}

func accountIDOf(c *sdk.Context) int64 {
	if c == nil {
		return 0
	}
	if c.Runtime.AccountID > 0 {
		return c.Runtime.AccountID
	}
	if c.Event != nil && c.Event.SelfID > 0 {
		return c.Event.SelfID
	}
	return 0
}

func groupIDOf(c *sdk.Context) int64 {
	if c == nil {
		return 0
	}
	if c.Runtime.GroupID > 0 {
		return c.Runtime.GroupID
	}
	if c.Event != nil {
		return c.Event.GroupID
	}
	return 0
}

// eventIsGroup treats explicit message types as authoritative and otherwise
// falls back to the resolved group id.
func eventIsGroup(c *sdk.Context) bool {
	if c == nil || c.Event == nil {
		return false
	}
	if c.Event.MessageType == "group" {
		return true
	}
	if c.Event.MessageType == "private" {
		return false
	}
	return groupIDOf(c) > 0
}

func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	if limit <= 1 {
		return "…"
	}
	return string(runes[:limit-1]) + "…"
}

func sanitizeDisplayName(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var builder strings.Builder
	previousSpace := false
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Bidi_Control, r) {
			continue
		}
		if unicode.IsSpace(r) {
			if previousSpace {
				continue
			}
			builder.WriteRune(' ')
			previousSpace = true
			continue
		}
		previousSpace = false
		builder.WriteRune(r)
	}
	return truncateRunes(strings.TrimSpace(builder.String()), 16)
}

func playerDisplayName(event *sdk.Event, slot int) string {
	if event != nil {
		if name := sanitizeDisplayName(event.Sender.Card); name != "" {
			return name
		}
		if name := sanitizeDisplayName(event.Sender.Nickname); name != "" {
			return name
		}
	}
	return fmt.Sprintf("玩家%d", slot+1)
}

// sanitizeStoryText collapses whitespace, rejects control/bidi runes and
// enforces the 4..160 rune story segment bounds.
func sanitizeStoryText(raw string) (string, bool) {
	if !utf8.ValidString(raw) {
		return "", false
	}
	var builder strings.Builder
	previousSpace := false
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Bidi_Control, r) {
			return "", false
		}
		if unicode.IsSpace(r) {
			if previousSpace {
				continue
			}
			builder.WriteRune(' ')
			previousSpace = true
			continue
		}
		previousSpace = false
		builder.WriteRune(r)
	}
	text := strings.TrimSpace(builder.String())
	count := utf8.RuneCountInString(text)
	if count < 4 || count > 160 {
		return "", false
	}
	return text, true
}

func (p *plugin) ready(c *sdk.Context, kind string) (Config, bool) {
	if c == nil || c.Event == nil {
		return Config{}, false
	}
	cfg := configFor(c.Config)
	if !gameEnabled(cfg, kind) {
		return cfg, false
	}
	if text := pluginkit.CommandText(c.Event); c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return cfg, false
	}
	return cfg, true
}

func (p *plugin) rejectGroupOnly(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return pluginkit.ReplyText(ctx, c, "请到群里发送对应命令和大家一起游玩。")
}

func (p *plugin) rejectPrivateOnly(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return pluginkit.ReplyText(ctx, c, "为防泄密，请私聊我发送该指令查看。")
}

func (p *plugin) replyGameError(ctx context.Context, c *sdk.Context, err error) (sdk.Result, error) {
	switch {
	case errors.Is(err, errGameConflict):
		return pluginkit.ReplyText(ctx, c, "对局刚刚有变化，请再试一次。")
	case errors.Is(err, errGameCorrupt):
		return pluginkit.ReplyText(ctx, c, "对局记录暂时无法读取，请稍后再试。")
	default:
		return sdk.Stop, err
	}
}

func (p *plugin) sendPrivate(ctx context.Context, sender sdk.Sender, account, user int64, text string) error {
	if sender == nil || account <= 0 || user <= 0 {
		return errors.New("party: private sender unavailable")
	}
	_, err := sender.SendMessage(ctx, sdk.Outgoing{
		AccountID: account, MessageType: "private", UserID: user,
		Message: []sdk.Segment{sdk.Text(text)},
	})
	return err
}

func (p *plugin) sendGroupSegments(ctx context.Context, sender sdk.Sender, account, group int64, segments ...sdk.Segment) error {
	if sender == nil || account <= 0 || group <= 0 {
		return errors.New("party: group sender unavailable")
	}
	_, err := sender.SendMessage(ctx, sdk.Outgoing{
		AccountID: account, MessageType: "group", GroupID: group,
		Message: segments,
	})
	return err
}

func (p *plugin) originEnabled(c *sdk.Context) bool {
	if p == nil || p.backgroundOrigin == nil || c == nil {
		return false
	}
	return configFor(c.Config).Enabled
}

// handleOrigin deliberately skips ClaimsHigherPriority: pluginkit walks the
// plugin priority chain itself.
func (p *plugin) handleOrigin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	return pluginkit.HandleCardOriginCommand(ctx, c, p.originEnabled(c))
}

func (p *plugin) handleHelp(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.ready(c, "help")
	if !ok {
		return sdk.Next, nil
	}
	view := buildHelpCardView(cfg)
	return p.sendCard(ctx, c, cfg, "help", view, helpText(cfg))
}

func (p *plugin) backgroundFor(ctx context.Context, account, group, user int64, store sdk.KVStore) BackgroundImage {
	if p == nil || p.backgroundOrigin == nil {
		return BackgroundImage{}
	}
	return p.backgroundOrigin(ctx, BackgroundImageRequest{
		AccountID: account,
		GroupID:   group,
		UserID:    user,
		Store:     store,
	})
}

func (p *plugin) cardBackground(ctx context.Context, c *sdk.Context) BackgroundImage {
	if p == nil || p.backgroundOrigin == nil || c == nil || c.Event == nil {
		return BackgroundImage{}
	}
	return p.backgroundFor(ctx, accountIDOf(c), groupIDOf(c), c.Event.UserID, c.Store)
}

func (p *plugin) warn(stage, kind string, err error) {
	if err == nil {
		return
	}
	// Only sanitized classification fields: no account, group, user or message
	// identifiers and no raw error text.
	slogWarn("party background task degraded", stage, kind)
}
