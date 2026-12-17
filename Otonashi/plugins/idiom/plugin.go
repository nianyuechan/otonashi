// Package idiom hosts the emoji idiom guessing game: a multi-round 60-second
// streak session with direct four-character answers, cumulative leaderboard
// and crystal-glass cards, all driven by explicit commands or an active
// session in the current conversation.
package idiom

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	PluginID = "idiom"
	Version  = "2.0.0"
	Priority = 43
)

const playPattern = `^[#/](?:表情猜成语|猜成语(?:\s*\p{Han}{4})?|成语答案|跳过成语|结束猜成语|成语排行榜)$`

const (
	commandStart     = "start"
	commandAnswer    = "answer"
	commandReveal    = "reveal"
	commandSkip      = "skip"
	commandEnd       = "end"
	commandBoard     = "board"
	defaultStartNote = "发送四字成语即可抢答，答对自动进入下一轮"
)

// Random is the minimal deterministic RNG surface used to pick puzzles.
type Random interface {
	Intn(n int) int
}

// Options injects the clock and RNG factory for tests and offline callers.
type Options struct {
	Now    func() time.Time
	Random func() Random
}

type plugin struct {
	now    func() time.Time
	random func() Random
}

type globalRandom struct{}

func (globalRandom) Intn(n int) int {
	if n <= 1 {
		return 0
	}
	return rand.IntN(n)
}

// New builds the plugin with production defaults.
func New() sdk.Plugin { return NewWithOptions(Options{}) }

// NewWithOptions builds the plugin with an injected clock and RNG factory.
func NewWithOptions(options Options) sdk.Plugin {
	now := options.Now
	if now == nil {
		now = time.Now
	}
	random := options.Random
	if random == nil {
		random = func() Random { return globalRandom{} }
	}
	return plugin{now: now, random: random}
}

func (plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      Version,
		Priority:     Priority,
		Description:  "表情猜成语：60 秒连答与排行榜",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage, sdk.CapabilityRender},
	}
}

func (plugin) ConfigSchema() sdk.ConfigSchema { return configSchema() }

func (plugin) Start(context.Context) error { return nil }
func (plugin) Stop(context.Context) error  { return nil }

func (p plugin) Register(router sdk.Router) error {
	if cardTemplateErr != nil {
		return cardTemplateErr
	}
	if err := router.Rule(sdk.Rule{
		ID: "idiom.play", Event: "message", Pattern: playPattern,
		Permission:  sdk.PermissionAll,
		Description: "发起表情猜成语或抢答（#猜成语 / #成语答案 / #跳过成语 / #结束猜成语 / #成语排行榜）",
	}, p.play); err != nil {
		return err
	}
	// Direct four-character answers are handled by an accept hook rather than
	// a broad regex rule: a catch-all rule would enter the command arbiter and
	// make unrelated four-character commands yield to this plugin.
	return router.Accept(p.acceptDirectAnswer)
}

func (p plugin) currentTime() time.Time {
	now := p.now
	if now == nil {
		now = time.Now
	}
	return now()
}

func (p plugin) newRandom() Random {
	if p.random == nil {
		return globalRandom{}
	}
	source := p.random()
	if source == nil {
		return globalRandom{}
	}
	return source
}

func (p plugin) eligible(c *sdk.Context, cfg Config) (string, bool) {
	if c == nil || c.Event == nil || c.Sender == nil {
		return "", false
	}
	if !cfg.Enabled {
		return "", false
	}
	if c.Event.SelfID != 0 && c.Event.UserID == c.Event.SelfID {
		return "", false
	}
	text := pluginkit.CommandText(c.Event)
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return "", false
	}
	return text, true
}

func parsePlayCommand(text string) (string, string) {
	raw := strings.TrimLeft(strings.TrimSpace(text), "#/")
	switch raw {
	case "表情猜成语":
		return commandStart, ""
	case "成语答案":
		return commandReveal, ""
	case "跳过成语":
		return commandSkip, ""
	case "结束猜成语":
		return commandEnd, ""
	case "成语排行榜":
		return commandBoard, ""
	}
	if strings.HasPrefix(raw, "猜成语") {
		rest := strings.TrimSpace(strings.TrimPrefix(raw, "猜成语"))
		if rest == "" {
			return commandStart, ""
		}
		return commandAnswer, rest
	}
	return "", ""
}

func (p plugin) play(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg := configFor(configViewOf(c))
	text, ok := p.eligible(c, cfg)
	if !ok {
		return sdk.Next, nil
	}
	command, arg := parsePlayCommand(text)
	switch command {
	case commandStart:
		return p.startSession(ctx, c, cfg)
	case commandAnswer:
		return p.answer(ctx, c, cfg, arg, false)
	case commandReveal:
		return p.reveal(ctx, c, cfg)
	case commandSkip:
		return p.skip(ctx, c, cfg)
	case commandEnd:
		return p.end(ctx, c, cfg)
	case commandBoard:
		return p.leaderboard(ctx, c, cfg)
	default:
		return sdk.Next, nil
	}
}

func (p plugin) acceptDirectAnswer(ctx context.Context, c *sdk.Context) (sdk.AcceptDecision, error) {
	if c == nil || c.Event == nil || c.Sender == nil || c.Store == nil {
		return sdk.AcceptNextPlugin, nil
	}
	cfg := configFor(configViewOf(c))
	if !cfg.Enabled {
		return sdk.AcceptNextPlugin, nil
	}
	if c.Event.SelfID != 0 && c.Event.UserID == c.Event.SelfID {
		return sdk.AcceptNextPlugin, nil
	}
	if accountIDOf(c) <= 0 || userIDOf(c) <= 0 {
		return sdk.AcceptNextPlugin, nil
	}
	text := pluginkit.CommandText(c.Event)
	if !isFourHan(text) {
		return sdk.AcceptNextPlugin, nil
	}
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.AcceptNextPlugin, nil
	}
	result, err := p.answer(ctx, c, cfg, text, true)
	if err != nil {
		return sdk.AcceptReturn, err
	}
	if result == sdk.Stop {
		return sdk.AcceptReturn, nil
	}
	return sdk.AcceptNextPlugin, nil
}

func configViewOf(c *sdk.Context) sdk.ConfigView {
	if c == nil {
		return nil
	}
	return c.Config
}

func replyText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	return pluginkit.ReplyText(ctx, c, text)
}

func noActiveSessionText(game session, exists bool) string {
	if exists && game.Closed {
		return "本局已结束，发送 #猜成语 开启新一局。"
	}
	return "当前没有进行中的猜成语局，发送 #猜成语 开启一局。"
}

func (p plugin) startSession(ctx context.Context, c *sdk.Context, cfg Config) (sdk.Result, error) {
	if c.Store == nil {
		return replyText(ctx, c, "猜成语存储暂不可用，请稍后再试。")
	}
	account, group, user := accountIDOf(c), groupIDOf(c), userIDOf(c)
	if account <= 0 || user <= 0 {
		return sdk.Next, nil
	}
	now := p.currentTime()
	key := sessionKey(account, group, user)
	round := time.Duration(cfg.RoundSeconds) * time.Second
	rng := p.newRandom()
	for attempt := 0; attempt < maxCASAttempts; attempt++ {
		raw, game, exists, err := loadSession(ctx, c.Store, key)
		if err != nil {
			if errors.Is(err, errSessionCorrupt) {
				return replyText(ctx, c, "这道题暂时读不到，稍后再试吧。")
			}
			return sdk.Stop, err
		}
		if sessionActive(game, exists, now) {
			text := fmt.Sprintf("【表情猜成语】本局正在进行中（第 %d 轮，剩余 %d 秒）。\n%s\n发送四字成语即可抢答。",
				game.Round, remainingSeconds(now, game.Deadline), puzzles[game.Puzzle].clue)
			return replyText(ctx, c, text)
		}
		index, used := choosePuzzle(rng, nil)
		next := session{
			Version: sessionVersion, Host: user, Puzzle: index, Used: used, Round: 1,
			Deadline: now.Add(round).UnixMilli(), StartedAt: now.UnixMilli(),
			Scores: map[string]int{},
		}
		ok, err := commitSession(ctx, c.Store, key, raw, next)
		if err != nil {
			return sdk.Stop, err
		}
		if !ok {
			continue
		}
		return p.replyRound(ctx, c, cfg, next, user, defaultStartNote, now)
	}
	return replyText(ctx, c, "开局的人太多了，请稍后再试。")
}

func (p plugin) answer(ctx context.Context, c *sdk.Context, cfg Config, submitted string, direct bool) (sdk.Result, error) {
	if c.Store == nil {
		if direct {
			return sdk.Next, nil
		}
		return replyText(ctx, c, "猜成语存储暂不可用，请稍后再试。")
	}
	account, group, user := accountIDOf(c), groupIDOf(c), userIDOf(c)
	if account <= 0 || user <= 0 {
		return sdk.Next, nil
	}
	submitted = strings.TrimSpace(submitted)
	now := p.currentTime()
	key := sessionKey(account, group, user)
	round := time.Duration(cfg.RoundSeconds) * time.Second
	rng := p.newRandom()
	seenRound := -1
	for attempt := 0; attempt < maxCASAttempts; attempt++ {
		raw, game, exists, err := loadSession(ctx, c.Store, key)
		if err != nil {
			if errors.Is(err, errSessionCorrupt) {
				if direct {
					return sdk.Next, nil
				}
				return replyText(ctx, c, "这道题暂时读不到，稍后再试吧。")
			}
			return sdk.Stop, err
		}
		if !sessionActive(game, exists, now) {
			if direct {
				return sdk.Next, nil
			}
			return replyText(ctx, c, noActiveSessionText(game, exists))
		}
		if seenRound >= 0 && game.Round != seenRound {
			// The round moved on while this answer was retrying a CAS, so the
			// round was already resolved by another message; never score twice.
			if direct {
				return sdk.Next, nil
			}
			if game.LastAnswer == submitted && game.LastRound == seenRound {
				return replyText(ctx, c, "这一轮已经被抢答啦，新的一轮已经开始。\n"+puzzles[game.Puzzle].clue)
			}
			return replyText(ctx, c, "这道题已经更新啦，新的一题：\n"+puzzles[game.Puzzle].clue)
		}
		seenRound = game.Round
		current := puzzles[game.Puzzle]
		if submitted != current.answer {
			if direct {
				return sdk.Next, nil
			}
			return replyText(ctx, c, "还差一点，再看看这组表情吧。\n"+current.clue)
		}
		next := game
		next.Scores = cloneScores(game.Scores)
		next.Scores[strconv.FormatInt(user, 10)]++
		next.CorrectTotal++
		next.LastAnswer = current.answer
		next.LastRound = game.Round
		next.LastWinner = user
		next.Round = game.Round + 1
		next.Puzzle, next.Used = choosePuzzle(rng, game.Used)
		next.Deadline = now.Add(round).UnixMilli()
		ok, err := commitSession(ctx, c.Store, key, raw, next)
		if err != nil {
			return sdk.Stop, err
		}
		if !ok {
			continue
		}
		if err := addLeaderboardPoint(ctx, c.Store, boardKey(account, group, user), user, now); err != nil {
			return sdk.Stop, err
		}
		notice := fmt.Sprintf("答对啦！「%s」+1 分，进入第 %d 轮", current.answer, next.Round)
		return p.replyRound(ctx, c, cfg, next, user, notice, now)
	}
	if direct {
		return sdk.Next, nil
	}
	return replyText(ctx, c, "抢答的人太多了，请稍后再试。")
}

func (p plugin) reveal(ctx context.Context, c *sdk.Context, cfg Config) (sdk.Result, error) {
	if c.Store == nil {
		return replyText(ctx, c, "猜成语存储暂不可用，请稍后再试。")
	}
	account, group, user := accountIDOf(c), groupIDOf(c), userIDOf(c)
	if account <= 0 || user <= 0 {
		return sdk.Next, nil
	}
	now := p.currentTime()
	_, game, exists, err := loadSession(ctx, c.Store, sessionKey(account, group, user))
	if err != nil {
		if errors.Is(err, errSessionCorrupt) {
			return replyText(ctx, c, "这道题暂时读不到，稍后再试吧。")
		}
		return sdk.Stop, err
	}
	if !sessionActive(game, exists, now) {
		return replyText(ctx, c, noActiveSessionText(game, exists))
	}
	q := puzzles[game.Puzzle]
	text := fmt.Sprintf("【表情猜成语 · 成语答案】\n第 %d 轮答案：「%s」\n线索：%s\n释义：%s\n剩余 %d 秒，仍可继续抢答；发送 #跳过成语 可进入下一题。",
		game.Round, q.answer, q.clue, q.hint, remainingSeconds(now, game.Deadline))
	return replyText(ctx, c, text)
}

func (p plugin) skip(ctx context.Context, c *sdk.Context, cfg Config) (sdk.Result, error) {
	if c.Store == nil {
		return replyText(ctx, c, "猜成语存储暂不可用，请稍后再试。")
	}
	account, group, user := accountIDOf(c), groupIDOf(c), userIDOf(c)
	if account <= 0 || user <= 0 {
		return sdk.Next, nil
	}
	now := p.currentTime()
	key := sessionKey(account, group, user)
	round := time.Duration(cfg.RoundSeconds) * time.Second
	rng := p.newRandom()
	seenRound := -1
	for attempt := 0; attempt < maxCASAttempts; attempt++ {
		raw, game, exists, err := loadSession(ctx, c.Store, key)
		if err != nil {
			if errors.Is(err, errSessionCorrupt) {
				return replyText(ctx, c, "这道题暂时读不到，稍后再试吧。")
			}
			return sdk.Stop, err
		}
		if !sessionActive(game, exists, now) {
			return replyText(ctx, c, noActiveSessionText(game, exists))
		}
		if seenRound >= 0 && game.Round != seenRound {
			return p.replyRound(ctx, c, cfg, game, user, "这一题已被抢先完成，继续当前新题", now)
		}
		seenRound = game.Round
		current := puzzles[game.Puzzle]
		next := game
		next.Skipped++
		next.LastAnswer = current.answer
		next.LastRound = game.Round
		next.LastWinner = 0
		next.Round = game.Round + 1
		next.Puzzle, next.Used = choosePuzzle(rng, game.Used)
		next.Deadline = now.Add(round).UnixMilli()
		ok, err := commitSession(ctx, c.Store, key, raw, next)
		if err != nil {
			return sdk.Stop, err
		}
		if !ok {
			continue
		}
		notice := fmt.Sprintf("已跳过：答案「%s」（%s）· 进入第 %d 轮", current.answer, current.hint, next.Round)
		return p.replyRound(ctx, c, cfg, next, user, notice, now)
	}
	return replyText(ctx, c, "操作的人太多了，请稍后再试。")
}

func (p plugin) end(ctx context.Context, c *sdk.Context, cfg Config) (sdk.Result, error) {
	if c.Store == nil {
		return replyText(ctx, c, "猜成语存储暂不可用，请稍后再试。")
	}
	account, group, user := accountIDOf(c), groupIDOf(c), userIDOf(c)
	if account <= 0 || user <= 0 {
		return sdk.Next, nil
	}
	now := p.currentTime()
	key := sessionKey(account, group, user)
	for attempt := 0; attempt < maxCASAttempts; attempt++ {
		raw, game, exists, err := loadSession(ctx, c.Store, key)
		if err != nil {
			if errors.Is(err, errSessionCorrupt) {
				return replyText(ctx, c, "这道题暂时读不到，稍后再试吧。")
			}
			return sdk.Stop, err
		}
		if !exists {
			return replyText(ctx, c, "当前没有进行中的猜成语局。")
		}
		if game.Closed {
			return p.replySettlement(ctx, c, cfg, game, now)
		}
		next := game
		next.Closed = true
		ok, err := commitSession(ctx, c.Store, key, raw, next)
		if err != nil {
			return sdk.Stop, err
		}
		if !ok {
			continue
		}
		return p.replySettlement(ctx, c, cfg, next, now)
	}
	return replyText(ctx, c, "结束失败，请稍后再试。")
}

func (p plugin) leaderboard(ctx context.Context, c *sdk.Context, cfg Config) (sdk.Result, error) {
	if c.Store == nil {
		return replyText(ctx, c, "猜成语存储暂不可用，请稍后再试。")
	}
	account, group, user := accountIDOf(c), groupIDOf(c), userIDOf(c)
	if account <= 0 || user <= 0 {
		return sdk.Next, nil
	}
	_, board, err := loadLeaderboard(ctx, c.Store, boardKey(account, group, user))
	if err != nil {
		if errors.Is(err, errBoardCorrupt) {
			return replyText(ctx, c, "排行榜数据暂时读不到，稍后再试吧。")
		}
		return sdk.Stop, err
	}
	scopeText := "本群"
	if group <= 0 {
		scopeText = "私聊"
	}
	entries := sortedScores(board.Counts, maxBoardRows, rankBarMaxWidth)
	view := buildBoardView(entries, scopeText)
	fallback := boardFallback(view)
	if !cfg.UsePicture || c.Render == nil || cardTemplate == nil {
		return replyText(ctx, c, fallback)
	}
	return p.sendCard(ctx, c, view, fallback)
}

func (p plugin) replyRound(ctx context.Context, c *sdk.Context, cfg Config, game session, user int64, notice string, now time.Time) (sdk.Result, error) {
	view := buildRoundView(cfg, game, user, notice, now)
	fallback := roundFallback(view)
	if !cfg.UsePicture || c.Render == nil || cardTemplate == nil {
		return replyText(ctx, c, fallback)
	}
	return p.sendCard(ctx, c, view, fallback)
}

func (p plugin) replySettlement(ctx context.Context, c *sdk.Context, cfg Config, game session, now time.Time) (sdk.Result, error) {
	view := buildSettlementView(game, now)
	fallback := settlementFallback(view)
	if !cfg.UsePicture || c.Render == nil || cardTemplate == nil {
		return replyText(ctx, c, fallback)
	}
	return p.sendCard(ctx, c, view, fallback)
}
