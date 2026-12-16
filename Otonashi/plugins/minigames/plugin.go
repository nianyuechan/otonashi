// Package minigames offers short, per-user chat games without moderation actions.
package minigames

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

const PluginID = "minigames"
const help = "【休闲小游戏】\n#猜拳 · 20 秒内出石头、剪刀或布\n#练习记忆力 · 记住数字的位置，10 秒后发 #记忆提问\n#21点 · 与庄家对战，#叫牌 / #停牌 / #结束21点 / #21点战绩\n#多人21点 · 群聊 2–6 人同桌，#加入21点 / #开始21点 / #结束多人21点\n#给我点颜色看看 · 找异色块，进行中直接发编号或 #块 <编号>，#结束找色 / #色榜\n每次只能进行一局，发送 #结束小游戏 退出。"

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

// Options injects the clock, time zone, deterministic random source and the
// optional shared illustration. The zero value runs fully offline.
type Options struct {
	Now                       func() time.Time
	Location                  *time.Location
	BackgroundImageWithOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
	Rand                      func(int) int
}

type plugin struct {
	now              func() time.Time
	loc              *time.Location
	backgroundOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
	randFn           func(int) int
	activeSC         *activeSC
	// Unexported timeout overrides used by tests; zero keeps the production
	// constants (20s item, 10s table notify, 4s table fallback, 4s reserve).
	itemBudget              time.Duration
	notifyOverride          time.Duration
	fallbackOverride        time.Duration
	rollbackReserveOverride time.Duration
}

func New() sdk.Plugin { return NewWithOptions(Options{}) }

func NewWithOptions(opts Options) sdk.Plugin {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	loc := opts.Location
	if loc == nil {
		loc = time.Local
	}
	return plugin{
		now:              now,
		loc:              loc,
		backgroundOrigin: opts.BackgroundImageWithOrigin,
		randFn:           opts.Rand,
		activeSC:         newActiveSC(),
	}
}

func (plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID: PluginID, Version: "1.0.0", Priority: 44, Description: "猜拳、记忆练习、21点与找色差小游戏",
		Events: []string{"message"},
		Capabilities: []sdk.Capability{
			sdk.CapabilityMessages, sdk.CapabilityRender, sdk.CapabilityStorage,
		},
	}
}

func (plugin) ConfigSchema() sdk.ConfigSchema { return configSchema() }

func (plugin) Start(context.Context) error { return nil }

func (p plugin) Stop(context.Context) error {
	if p.activeSC != nil {
		p.activeSC.clear()
	}
	return nil
}

func (p plugin) Register(r sdk.Router) error {
	if r == nil {
		return errors.New("minigames: router is required")
	}
	rules := []struct {
		id, pattern, description string
		handler                  sdk.HandlerFunc
	}{
		{"minigames.play", `^[#/](?:小游戏帮助|猜拳|练习记忆力|记忆提问|我猜\s*\d{3}|结束小游戏)$`, "开启猜拳、记忆训练与查看小游戏帮助", p.start},
		{"minigames.blackjack", `^[#/](?:(?:发起)?21点|多人21点|开桌21点|加入21点|开始21点|结束多人21点|叫牌|停牌|结束21点|21点战绩)$`, "单人/多人 21 点：开局、叫牌、停牌、结束与战绩", p.handleBlackjack},
		{"minigames.seecolor", `^[#/](?:给我点颜色(?:看看)?|找色差|块\s*\d+|结束找色|色榜)$`, "找色差闯关、作答、结束与色榜", p.handleSeeColor},
		{"minigames.origin", pluginkit.OriginPattern, "查看所引用小游戏卡片的原图", p.handleOrigin},
	}
	for _, rule := range rules {
		if err := r.Rule(sdk.Rule{
			ID: rule.id, Event: "message", Pattern: rule.pattern,
			Permission: sdk.PermissionAll, Description: rule.description,
		}, rule.handler); err != nil {
			return err
		}
	}
	if err := r.Accept(p.accept); err != nil {
		return err
	}
	return r.Task(sdk.Task{ID: "minigames.timers", Every: 5 * time.Second}, p.tickTimers)
}

func (p plugin) currentNow() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

func (p plugin) itemTimeoutBudget() time.Duration {
	if p.itemBudget > 0 {
		return p.itemBudget
	}
	return timeoutItemBudget
}

func (p plugin) tableNotifyBudget() time.Duration {
	if p.notifyOverride > 0 {
		return p.notifyOverride
	}
	return scNotifyTimeout
}

func (p plugin) tableFallbackBudget() time.Duration {
	if p.fallbackOverride > 0 {
		return p.fallbackOverride
	}
	return tableFallbackTimeout
}

func (p plugin) rollbackReserveBudget() time.Duration {
	if p.rollbackReserveOverride > 0 {
		return p.rollbackReserveOverride
	}
	return timerBudget
}

// notifyLimits returns the notification deadline limits inside a per-item
// context: final leaves the rollback/statistics reserve free, pre additionally
// leaves the plain-text fallback reserve free.
func (p plugin) notifyLimits(parent context.Context, withFallback bool) (pre, final time.Time) {
	itemDeadline, ok := parent.Deadline()
	if !ok {
		return time.Time{}, time.Time{}
	}
	final = itemDeadline.Add(-p.rollbackReserveBudget())
	pre = final
	if withFallback {
		pre = final.Add(-p.tableFallbackBudget())
	}
	return pre, final
}

// contextWithDeadline derives a notification deadline from the injected clock
// (production time.Now) and clamps it to limit when set.
func (p plugin) contextWithDeadline(parent context.Context, budget time.Duration, limit time.Time) (context.Context, context.CancelFunc) {
	deadline := p.currentNow().Add(budget)
	if !limit.IsZero() && deadline.After(limit) {
		deadline = limit
	}
	return context.WithDeadline(parent, deadline)
}

func (p plugin) location() *time.Location {
	if p.loc != nil {
		return p.loc
	}
	return time.Local
}

func (p plugin) localNow() time.Time {
	return p.currentNow().In(p.location())
}

func (p plugin) randInt(n int) int {
	if n <= 0 {
		return 0
	}
	if p.randFn != nil {
		value := p.randFn(n)
		if value < 0 {
			value = -value
		}
		return value % n
	}
	return rand.IntN(n)
}

func (p plugin) newRoundID() string {
	var buf [6]byte
	if _, err := cryptorand.Read(buf[:]); err != nil {
		return fmt.Sprintf("%x-%x", p.currentNow().UnixNano(), p.randInt(1<<20))
	}
	return hex.EncodeToString(buf[:])
}

func (p plugin) handleOrigin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	return pluginkit.HandleCardOriginCommand(ctx, c, configFor(c.Config).Enabled && p.backgroundOrigin != nil)
}

func (p plugin) ready(c *sdk.Context, kind string) (Config, bool) {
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

func (p plugin) replyKVError(ctx context.Context, c *sdk.Context, err error) (sdk.Result, error) {
	switch {
	case errors.Is(err, errKVConflict):
		return pluginkit.ReplyText(ctx, c, "对局刚刚有变化，请再试一次。")
	case errors.Is(err, errKVCorrupt):
		return pluginkit.ReplyText(ctx, c, "对局记录暂时无法读取，请稍后再试。")
	default:
		return sdk.Stop, err
	}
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

// sanitizeName filters control, format and bidi runes, collapses whitespace
// and caps the display snapshot at 16 runes.
func sanitizeName(raw string) string {
	if !utf8.ValidString(raw) {
		return ""
	}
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
			if previousSpace || builder.Len() == 0 {
				continue
			}
			builder.WriteRune(' ')
			previousSpace = true
			continue
		}
		previousSpace = false
		builder.WriteRune(r)
	}
	cleaned := strings.TrimSpace(builder.String())
	runes := []rune(cleaned)
	if len(runes) > 16 {
		runes = append(runes[:15], '…')
	}
	return string(runes)
}

func senderName(event *sdk.Event) string {
	if event == nil {
		return ""
	}
	if name := sanitizeName(event.Sender.Card); name != "" {
		return name
	}
	return sanitizeName(event.Sender.Nickname)
}

func (p plugin) backgroundFor(ctx context.Context, account, group, user int64, store sdk.KVStore) BackgroundImage {
	if p.backgroundOrigin == nil {
		return BackgroundImage{}
	}
	background := p.backgroundOrigin(ctx, BackgroundImageRequest{
		AccountID: account, GroupID: group, UserID: user, Store: store,
	})
	return sanitizeBackground(background)
}

func (p plugin) cardBackground(ctx context.Context, c *sdk.Context) BackgroundImage {
	if p.backgroundOrigin == nil || c == nil || c.Event == nil {
		return BackgroundImage{}
	}
	return p.backgroundFor(ctx, accountIDOf(c), groupIDOf(c), c.Event.UserID, c.Store)
}

func sanitizeBackground(background BackgroundImage) BackgroundImage {
	if !validDataURI(strings.TrimSpace(background.URI)) {
		return BackgroundImage{}
	}
	return background
}

func (p plugin) warn(stage, kind string, err error) {
	if err == nil {
		return
	}
	slogWarn("minigames background task degraded", stage, kind)
}

var hands = [3]string{"石头", "剪刀", "布"}

func outcome(player, bot int) string {
	return "我出" + hands[bot] + "，" + []string{"平局，再来一局吧。", "你赢啦！", "这局我赢了。"}[(bot-player+3)%3]
}

type game struct {
	until, askAfter        time.Time
	hand, position, answer int
}

func (p plugin) start(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	cfg := configFor(c.Config)
	if !cfg.Enabled {
		return sdk.Next, nil
	}
	text := pluginkit.CommandText(c.Event)
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.Next, nil
	}
	cmd := strings.TrimLeft(text, "#/")
	now := p.currentNow()
	var g game
	var prompt string
	switch cmd {
	case "小游戏帮助":
		return p.sendCard(ctx, c, cfg, "help", buildHelpCardView(cfg), help)
	case "猜拳":
		if !cfg.RPSEnabled || c.Session == nil {
			return sdk.Next, nil
		}
		g = game{hand: p.randInt(3), until: now.Add(20 * time.Second)}
		prompt = "【猜拳】我已出好拳，20 秒内回复 石头、剪刀 或 布。"
	case "练习记忆力":
		if !cfg.MemoryEnabled || c.Session == nil {
			return sdk.Next, nil
		}
		g = game{position: p.randInt(10) + 1, askAfter: now.Add(10 * time.Second), until: now.Add(time.Minute)}
		var b strings.Builder
		b.WriteString("【记忆练习】从左往右，记住这 10 个数。\n")
		for i := 1; i <= 10; i++ {
			n := 100 + p.randInt(900)
			if g.position == i {
				g.answer = n
			}
			fmt.Fprintf(&b, "%d", n)
			if i%5 == 0 {
				b.WriteByte('\n')
			} else {
				b.WriteString("　")
			}
		}
		b.WriteString("10 秒后发送 #记忆提问，1 分钟内作答。别回看哦。")
		prompt = b.String()
	default:
		return pluginkit.ReplyText(ctx, c, "当前没有进行中的小游戏，发送 #小游戏帮助 查看玩法。")
	}
	if err := c.Session.Set(g.until.Sub(now), p.continueGame(g)); err != nil {
		return sdk.Stop, err
	}
	result, err := pluginkit.ReplyText(ctx, c, prompt)
	if err != nil {
		c.Session.Clear()
	}
	return result, err
}

func (p plugin) continueGame(g game) sdk.HandlerFunc {
	return func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
		if c == nil || c.Event == nil {
			return sdk.Next, nil
		}
		cfg := configFor(c.Config)
		kind := "rps"
		if g.answer != 0 {
			kind = "memory"
		}
		if !gameEnabled(cfg, kind) {
			if c.Session != nil {
				c.Session.Clear()
			}
			return sdk.Next, nil
		}
		if c.Session == nil {
			return sdk.Next, nil
		}
		now := p.currentNow()
		if !now.Before(g.until) {
			return sdk.Next, nil
		}
		cmd := strings.TrimLeft(pluginkit.CommandText(c.Event), "#/")
		switch cmd {
		case "猜拳", "练习记忆力":
			return sdk.Next, nil
		case "结束小游戏":
			return pluginkit.ReplyText(ctx, c, "已结束本局。")
		}
		prompt := ""
		if g.answer == 0 {
			for i, v := range hands {
				if v == cmd {
					return pluginkit.ReplyText(ctx, c, outcome(i, g.hand))
				}
			}
		} else if cmd == "记忆提问" || strings.HasPrefix(cmd, "我猜") {
			// Before the ten-second wait both inputs only ask the player to
			// wait. Afterwards #记忆提问 prompts the question and #我猜 settles
			// the answer directly, even when the question was never prompted.
			switch {
			case now.Before(g.askAfter):
				prompt = "再看几秒，10 秒后发 #记忆提问。"
			case cmd == "记忆提问":
				g.askAfter = time.Time{}
				prompt = fmt.Sprintf("从左往右，第 %d 个数是什么？发送 #我猜 加三位数字。", g.position)
			case strings.TrimSpace(strings.TrimPrefix(cmd, "我猜")) == fmt.Sprint(g.answer):
				return pluginkit.ReplyText(ctx, c, "答对啦！再来一局 #练习记忆力 吧。")
			default:
				return pluginkit.ReplyText(ctx, c, fmt.Sprintf("第 %d 个数是 %d，再试一次吧。", g.position, g.answer))
			}
		}
		// Unrelated messages do not consume the turn or extend the deadline.
		if err := c.Session.Set(g.until.Sub(now), p.continueGame(g)); err != nil {
			return sdk.Stop, err
		}
		if prompt != "" {
			return pluginkit.ReplyText(ctx, c, prompt)
		}
		return sdk.Next, nil
	}
}
