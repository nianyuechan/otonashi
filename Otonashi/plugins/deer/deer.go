package deer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// PluginID is the stable identifier of the deer slice. One plugin carries
	// this round's commands so the personal calendar and the group board read
	// the same SDK storage namespace.
	PluginID = "deer.core"
	// Version is the plugin version reported by Descriptor.
	Version = "0.1.0"
	// Priority runs after logier.emojihub (35) and before bench (50).
	Priority = 36
)

const (
	deerUnavailableText   = "鹿记录暂时不可用，请稍后重试。"
	deerCorruptWriteText  = "本月记录损坏，已停止写入以免覆盖其他成员的数据。"
	deerCorruptReadText   = "本月记录损坏，暂时无法查看。"
	deerDayOverflowText   = "这一天的次数已达上限，本次操作已忽略。"
	deerMonthOverflowText = "本月合计将超出可表示范围，本次操作已忽略，未写入记录。"
)

var (
	errDeerDayZero    = errors.New("deer day zero")
	errDeerDayFuture  = errors.New("deer day future")
	errDeerDayInvalid = errors.New("deer day invalid")
)

// BackgroundImageRequest identifies the event asking for a card backdrop.
// Store is the plugin-scoped KVStore so the shared provider can reuse its cache.
type BackgroundImageRequest struct {
	AccountID int64
	GroupID   int64
	UserID    int64
	Store     sdk.KVStore
}

// BackgroundImage carries the inline card URI and the unscaled bytes kept for
// #查看原图.
type BackgroundImage struct {
	URI          string
	Original     []byte
	OriginalMIME string
}

// Options injects the clock and the optional shared illustration provider.
type Options struct {
	Now func() time.Time
	// BackgroundImageWithOrigin supplies a validated inline illustration and its
	// original bytes. Nil or an empty image keeps the gradient-only card.
	BackgroundImageWithOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
}

// New creates the deer plugin.
func New(opts Options) sdk.Plugin {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &deerPlugin{now: now, backgroundOrigin: opts.BackgroundImageWithOrigin}
}

type deerPlugin struct {
	now              func() time.Time
	backgroundOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
	locks            deerLockSet
}

func (p *deerPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      Version,
		Priority:     Priority,
		Description:  "鹿管打卡、好友与帮助",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage, sdk.CapabilityRender},
	}
}

// Register installs the personal commands, friend management and 帮鹿. The
// rules mirror the original 鹿/补/戒/看/添加/绝交/我的/帮 anchors.
func (p *deerPlugin) Register(router sdk.Router) error {
	rules := []struct {
		id          string
		pattern     string
		description string
		handler     sdk.HandlerFunc
	}{
		{"deer.core.today", `^(?:🦌|鹿)$`, "今日鹿管打卡", p.handleToday},
		{"deer.core.makeup", `^补(?:🦌|鹿)([0-9]+)$`, "补签指定日期，例如“补鹿5”", p.handleMakeup},
		{"deer.core.withdraw", `^戒(?:🦌|鹿)([0-9]*)$`, "戒鹿或撤销指定日期打卡", p.handleWithdraw},
		{"deer.core.view", `^看(?:🦌|鹿)$`, "查看本月鹿管日历", p.handleView},
		{"deer.core.board", `^(?:🦌|鹿|戒🦌|戒鹿)榜$`, "查看鹿管排行榜", p.handleLeaderboard},
		{"deer.core.friend.add", `^添加(?:🦌|鹿)友(.*)$`, "添加鹿友", p.handleAddFriend},
		{"deer.core.friend.remove", `^绝交(?:🦌|鹿)友(.*)$`, "解除鹿友关系", p.handleRemoveFriend},
		{"deer.core.friend.list", `^我的(?:🦌|鹿)友$`, "查看鹿友列表", p.handleFriendList},
		{"deer.core.help", `^帮(?:🦌|鹿)(.*)$`, "查看鹿管玩法帮助", p.handleHelp},
		{"deer.core.origin", pluginkit.OriginPattern, "查看引用鹿卡片使用的背景原图", p.handleOrigin},
	}
	for _, rule := range rules {
		if err := router.Rule(sdk.Rule{ID: rule.id, Event: "message", Pattern: rule.pattern, Description: rule.description}, rule.handler); err != nil {
			return err
		}
	}
	return nil
}

func (p *deerPlugin) Start(context.Context) error { return nil }

func (p *deerPlugin) Stop(context.Context) error { return nil }

// handleOrigin deliberately does not use ready: higher-priority sign/jrys
// origin rules participate in the shared pluginkit arbitration instead of
// making deer skip its own receipt lookup.
func (p *deerPlugin) handleOrigin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	return pluginkit.HandleCardOriginCommand(ctx, c, deerEnabled(c.Config))
}

func (p *deerPlugin) handleToday(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !p.ready(c) {
		return sdk.Next, nil
	}
	if c.Store == nil {
		return p.replyText(ctx, c, deerUnavailableText)
	}
	now := p.snapshotNow()
	result, err := p.mutateToday(ctx, c, now)
	if err != nil {
		return p.replyText(ctx, c, deerErrorText(err))
	}
	return p.replyMutation(ctx, c, result)
}

func (p *deerPlugin) handleMakeup(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !p.ready(c) {
		return sdk.Next, nil
	}
	if c.Store == nil {
		return p.replyText(ctx, c, deerUnavailableText)
	}
	now := p.snapshotNow()
	raw, ok := deerCommandArgument(deerEventText(c.Event), '补')
	if !ok {
		return p.replyText(ctx, c, "无法识别补签日期，本次操作已忽略。")
	}
	day, has, err := deerParseDayArgument(raw, now.Today)
	if err != nil {
		return p.replyText(ctx, c, deerDayErrorText(err, now.Today))
	}
	if !has {
		return p.replyText(ctx, c, "补签需要日期，例如“补鹿5”。")
	}
	result, err := p.mutateMakeup(ctx, c, day, now)
	if err != nil {
		return p.replyText(ctx, c, deerErrorText(err))
	}
	return p.replyMutation(ctx, c, result)
}

func (p *deerPlugin) handleWithdraw(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !p.ready(c) {
		return sdk.Next, nil
	}
	if c.Store == nil {
		return p.replyText(ctx, c, deerUnavailableText)
	}
	now := p.snapshotNow()
	raw, ok := deerCommandArgument(deerEventText(c.Event), '戒')
	if !ok {
		return p.replyText(ctx, c, "无法识别戒鹿命令，本次操作已忽略。")
	}
	day, has, err := deerParseDayArgument(raw, now.Today)
	if err != nil {
		return p.replyText(ctx, c, deerDayErrorText(err, now.Today))
	}
	if !has {
		day = now.Today
	}
	result, err := p.mutateWithdraw(ctx, c, day, has, now)
	if err != nil {
		return p.replyText(ctx, c, deerErrorText(err))
	}
	return p.replyMutation(ctx, c, result)
}

// handleView is read-only. It does not take the month write lock: KVStore Get
// returns a complete snapshot, and creating a record just by looking at it is
// explicitly forbidden. An explicit @ resolves through the public query
// interface; a private chat never pretends a group context exists.
func (p *deerPlugin) handleView(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !p.ready(c) {
		return sdk.Next, nil
	}
	if c.Store == nil {
		return p.replyText(ctx, c, deerUnavailableText)
	}
	target, refusal := p.resolveViewTarget(ctx, c)
	if refusal != "" {
		return p.replyText(ctx, c, refusal)
	}
	now := p.snapshotNow()
	key := deerMonthKey(c.Runtime.AccountID, now.Month)
	record, _, _, err := deerLoadMonth(ctx, c.Store, key, now.Month)
	if err != nil {
		return p.replyText(ctx, c, deerReadErrorText(err))
	}
	if _, ok := record.Users[deerUserKey(target.UserID)]; !ok {
		if target.UserID == c.Event.UserID {
			return p.replyText(ctx, c, "你本月还没有鹿记录。")
		}
		return p.replyText(ctx, c, "该成员本月还没有鹿记录。")
	}
	view, err := deerViewOf(record, target.UserID, target.Name, now.Today)
	if err != nil {
		return p.replyText(ctx, c, deerReadErrorText(err))
	}
	return p.replyCalendar(ctx, c, view, "查看本月记录")
}

func (p *deerPlugin) ready(c *sdk.Context) bool {
	if c == nil || c.Event == nil {
		return false
	}
	if !deerEnabled(c.Config) {
		return false
	}
	// The manager's standard arbitration view only reports rules that run
	// before this plugin. A command reserved by system/sign (or any other
	// higher-priority slice) therefore wins without an application-side
	// deer-specific callback; a later plugin cannot suppress deer's own text.
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(deerEventText(c.Event)) {
		return false
	}
	return true
}

func (p *deerPlugin) replyMutation(ctx context.Context, c *sdk.Context, result deerMutationResult) (sdk.Result, error) {
	view, err := deerViewOf(result.Record, c.Event.UserID, deerEventName(c.Event), result.Today)
	if err != nil {
		return p.replyText(ctx, c, deerErrorText(err))
	}
	return p.replyCalendar(ctx, c, view, result.Status)
}

func deerEnabled(view sdk.ConfigView) bool {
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

func deerEventText(evt *sdk.Event) string {
	if evt == nil {
		return ""
	}
	var builder strings.Builder
	for _, segment := range evt.Message {
		if segment.Type != "text" {
			continue
		}
		if value, ok := segment.Data["text"].(string); ok {
			builder.WriteString(value)
		}
	}
	return builder.String()
}

// deerCommandArgument strips the command leader and its 鹿/🦌 alias and
// returns the remaining argument text (digits or empty).
func deerCommandArgument(text string, leader rune) (string, bool) {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) < 2 || runes[0] != leader {
		return "", false
	}
	switch runes[1] {
	case '鹿', '🦌':
	default:
		return "", false
	}
	return string(runes[2:]), true
}

// deerCommandTail strips a multi-rune leader, the 鹿/🦌 alias and an optional
// literal suffix such as 友. It returns the raw target text for the shared
// resolver, which never parses a nickname as an id.
func deerCommandTail(text, leader, suffix string) (string, bool) {
	trimmed := []rune(strings.TrimSpace(text))
	prefix := []rune(leader)
	if len(trimmed) < len(prefix)+1 || string(trimmed[:len(prefix)]) != leader {
		return "", false
	}
	rest := trimmed[len(prefix):]
	switch rest[0] {
	case '鹿', '🦌':
	default:
		return "", false
	}
	rest = rest[1:]
	if suffix != "" {
		suffixRunes := []rune(suffix)
		if len(rest) < len(suffixRunes) || string(rest[:len(suffixRunes)]) != suffix {
			return "", false
		}
		rest = rest[len(suffixRunes):]
	}
	return string(rest), true
}

// deerParseDayArgument parses the optional numeric date. Empty means "no date
// given" and is only valid for 戒鹿. Zero, a future day and an unparsable
// number are rejected before any write.
func deerParseDayArgument(raw string, today int) (int, bool, error) {
	if raw == "" {
		return 0, false, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, true, errDeerDayInvalid
	}
	if value == 0 {
		return 0, true, errDeerDayZero
	}
	if value > int64(today) {
		return 0, true, errDeerDayFuture
	}
	return int(value), true, nil
}

func deerDayErrorText(err error, today int) string {
	switch {
	case errors.Is(err, errDeerDayZero):
		return "日期要从 1 开始，本次操作已忽略。"
	case errors.Is(err, errDeerDayFuture):
		return fmt.Sprintf("只能处理 1 到 %d 日，本次操作已忽略。", today)
	case errors.Is(err, errDeerDayInvalid):
		return "日期数字过大或无法识别，本次操作已忽略。"
	default:
		return "日期无法识别，本次操作已忽略。"
	}
}

func deerErrorText(err error) string {
	switch {
	case errors.Is(err, errDeerCorrupt):
		return deerCorruptWriteText
	case errors.Is(err, errDeerDayOverflow):
		return deerDayOverflowText
	case errors.Is(err, errDeerOverflow):
		return deerMonthOverflowText
	default:
		return deerUnavailableText
	}
}

func deerReadErrorText(err error) string {
	switch {
	case errors.Is(err, errDeerCorrupt):
		return deerCorruptReadText
	case errors.Is(err, errDeerOverflow):
		return "本月合计超出可表示范围，暂时无法展示。"
	default:
		return deerUnavailableText
	}
}

func deerEventName(evt *sdk.Event) string {
	if evt == nil {
		return ""
	}
	if card := strings.TrimSpace(evt.Sender.Card); card != "" {
		return card
	}
	if nickname := strings.TrimSpace(evt.Sender.Nickname); nickname != "" {
		return nickname
	}
	return strconv.FormatInt(evt.UserID, 10)
}
