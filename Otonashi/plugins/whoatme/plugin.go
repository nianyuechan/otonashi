// Package whoatme records explicit group "@" mentions and answers the
// "谁艾特我" query with the caller's recent mention list.
package whoatme

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// PluginID is the stable plugin identifier used by the host assembly,
// settings layers and control-plane catalogue.
const PluginID = "whoatme"

// Priority shares slot 49 of the extension band with party and p520; the
// plugins claim disjoint commands.
const Priority = 49

const (
	defaultCount          = 10
	maxCount              = 20
	defaultCooldownSecond = 3
	maxCooldownSeconds    = 60
	cooldownMapLimit      = 1024

	queryPattern = `(?i)^[#/]?(?:谁艾特我|谁@我|whoatme)\s*(\d+)?\s*$`
	clearPattern = `^[#/]?(?:清空艾特记录|清空@记录)\s*$`

	clearReply        = "已清空你在本群的艾特记录。"
	clearFailureReply = "清空艾特记录失败，请稍后再试。"
	queryFailureReply = "查询艾特记录失败，请稍后再试。"
)

var queryRe = regexp.MustCompile(queryPattern)

// Options injects the clock. The zero value runs against the host clock.
type Options struct {
	Now func() time.Time
}

type cooldownKey struct {
	Account int64
	Group   int64
	User    int64
}

type plugin struct {
	now       func() time.Time
	mu        sync.Mutex
	cooldowns map[cooldownKey]time.Time
}

// New returns the zero-dependency plugin used by the default assembly.
func New() sdk.Plugin { return NewWithOptions(Options{}) }

// NewWithOptions builds the plugin with an injectable clock.
func NewWithOptions(opts Options) sdk.Plugin {
	p := &plugin{now: opts.Now}
	if p.now == nil {
		p.now = time.Now
	}
	return p
}

func (*plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      "1.0.0",
		Priority:     Priority,
		Description:  "记录群里谁艾特了你，发送「谁艾特我」查看最近 7 天的艾特记录",
		Events:       []string{"message.group"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage},
	}
}

func bound(value float64) *float64 { return &value }

func (*plugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "群聊艾特记录（谁艾特我）",
		Fields: []sdk.ConfigField{
			{
				Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true,
				Title: "启用", Description: "关闭后不再记录艾特也不再响应查询，下一次消息即生效",
			},
			{
				Key: "cooldown_seconds", Kind: sdk.ConfigFieldInt, Default: defaultCooldownSecond,
				Min: bound(0), Max: bound(maxCooldownSeconds),
				Title: "查询冷却（秒）", Description: "同一用户两次查询之间的最小间隔秒数，0 表示不限制",
			},
		},
	}
}

func (*plugin) Start(context.Context) error { return nil }
func (*plugin) Stop(context.Context) error  { return nil }

func (p *plugin) Register(r sdk.Router) error {
	if err := r.Accept(p.capture); err != nil {
		return err
	}
	if err := r.Rule(sdk.Rule{
		ID: "whoatme.query", Event: "message.group", Pattern: queryPattern,
		Permission: sdk.PermissionAll, Description: "查看最近 7 天谁艾特了你",
	}, p.handleQuery); err != nil {
		return err
	}
	return r.Rule(sdk.Rule{
		ID: "whoatme.clear", Event: "message.group", Pattern: clearPattern,
		Permission: sdk.PermissionAll, Description: "清空自己在当前群的艾特记录",
	}, p.handleClear)
}

// capture 是被动监听：只记录群消息里的显式 @，从不消费事件，其他插件照常
// 收到同一条消息。
func (p *plugin) capture(ctx context.Context, c *sdk.Context) (sdk.AcceptDecision, error) {
	if c == nil || c.Event == nil || c.Store == nil {
		return sdk.AcceptNextPlugin, nil
	}
	evt := c.Event
	if !enabled(c.Config) || evt.PostType != "message" || evt.MessageType != "group" || evt.GroupID <= 0 {
		return sdk.AcceptNextPlugin, nil
	}
	senderID := eventUserID(evt)
	if senderID <= 0 || (evt.SelfID > 0 && senderID == evt.SelfID) {
		return sdk.AcceptNextPlugin, nil
	}
	targets, atAll := mentionTargets(evt.Message, senderID)
	if len(targets) == 0 && !atAll {
		return sdk.AcceptNextPlugin, nil
	}
	now := p.currentTime()
	base := Record{
		SenderID:   senderID,
		SenderName: senderName(evt),
		MessageID:  evt.MessageID,
		Snippet:    extractSnippet(evt.Message),
		CreatedAt:  now.Unix(),
	}
	if atAll {
		allRecord := base
		allRecord.IsAtAll = true
		if err := appendRecord(ctx, c.Store, allKey(evt.GroupID), allRecord, allQueueLimit, now); err != nil {
			return sdk.AcceptNextPlugin, err
		}
	}
	for _, target := range targets {
		if err := appendRecord(ctx, c.Store, personalKey(evt.GroupID, target), base, personalQueueLimit, now); err != nil {
			return sdk.AcceptNextPlugin, err
		}
	}
	return sdk.AcceptNextPlugin, nil
}

func (p *plugin) handleQuery(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !p.ready(c) {
		return sdk.Next, nil
	}
	evt := c.Event
	userID := eventUserID(evt)
	groupID := evt.GroupID
	if userID <= 0 || groupID <= 0 || c.Store == nil {
		return sdk.Next, nil
	}
	if p.throttled(cooldownKey{Account: c.Runtime.AccountID, Group: groupID, User: userID}, p.cooldownWindow(c.Config)) {
		return sdk.Stop, nil
	}
	count := parseQueryCount(pluginkit.CommandText(evt))
	now := p.currentTime()
	records, err := collectRecords(ctx, c.Store, groupID, userID, now)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, queryFailureReply)
	}
	total := len(records)
	if total == 0 {
		return pluginkit.ReplyText(ctx, c, emptyReply)
	}
	if count < total {
		records = records[:count]
	}
	if len(records) <= plainTextLimit {
		return pluginkit.ReplyText(ctx, c, formatPlainText(records, total, now))
	}
	if _, err := c.SendForward(ctx, forwardNodes(records, now)...); err != nil {
		return pluginkit.ReplyText(ctx, c, formatPlainText(records, total, now))
	}
	return sdk.Stop, nil
}

func (p *plugin) handleClear(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !p.ready(c) {
		return sdk.Next, nil
	}
	evt := c.Event
	userID := eventUserID(evt)
	groupID := evt.GroupID
	if userID <= 0 || groupID <= 0 || c.Store == nil {
		return sdk.Next, nil
	}
	if err := clearPersonal(ctx, c.Store, groupID, userID); err != nil {
		return pluginkit.ReplyText(ctx, c, clearFailureReply)
	}
	return pluginkit.ReplyText(ctx, c, clearReply)
}

func (p *plugin) ready(c *sdk.Context) bool {
	if c == nil || c.Event == nil {
		return false
	}
	if !enabled(c.Config) {
		return false
	}
	text := pluginkit.CommandText(c.Event)
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return false
	}
	return true
}

func enabled(view sdk.ConfigView) bool {
	if view == nil {
		return true
	}
	raw, ok := view.Get("enabled")
	if !ok {
		return true
	}
	var on *bool
	if json.Unmarshal(raw, &on) != nil || on == nil {
		return true
	}
	return *on
}

func (p *plugin) cooldownWindow(view sdk.ConfigView) time.Duration {
	seconds := configInt(view, "cooldown_seconds", defaultCooldownSecond, 0, maxCooldownSeconds)
	return time.Duration(seconds) * time.Second
}

// configInt decodes an integral JSON number and clamps it to [minValue, maxValue].
// Missing, non-numeric, fractional or non-finite values fall back to the default.
func configInt(view sdk.ConfigView, key string, fallback, minValue, maxValue int) int {
	if view == nil {
		return fallback
	}
	raw, ok := view.Get(key)
	if !ok {
		return fallback
	}
	var decoded *float64
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded == nil {
		return fallback
	}
	number := *decoded
	if math.IsNaN(number) || math.IsInf(number, 0) || number != math.Trunc(number) {
		return fallback
	}
	if number < float64(minValue) {
		return minValue
	}
	if number > float64(maxValue) {
		return maxValue
	}
	return int(number)
}

// throttled reports whether key is still inside its cooldown window and records
// the current time otherwise. Only the query command is throttled.
func (p *plugin) throttled(key cooldownKey, window time.Duration) bool {
	if window <= 0 {
		return false
	}
	now := p.currentTime()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cooldowns == nil {
		p.cooldowns = make(map[cooldownKey]time.Time)
	}
	if last, ok := p.cooldowns[key]; ok {
		elapsed := now.Sub(last)
		if elapsed >= 0 && elapsed < window {
			return true
		}
	}
	if len(p.cooldowns) >= cooldownMapLimit {
		for existing, at := range p.cooldowns {
			if elapsed := now.Sub(at); elapsed < 0 || elapsed >= window {
				delete(p.cooldowns, existing)
			}
		}
		if len(p.cooldowns) >= cooldownMapLimit {
			clear(p.cooldowns)
		}
	}
	p.cooldowns[key] = now
	return false
}

// parseQueryCount extracts the optional trailing count from the query text.
// The default is 10; parsed values are clamped to [1, 20] and overflow maps to 20.
func parseQueryCount(text string) int {
	match := queryRe.FindStringSubmatch(strings.TrimSpace(text))
	if match == nil {
		return defaultCount
	}
	return clampCount(match[1])
}

func clampCount(raw string) int {
	if raw == "" {
		return defaultCount
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) {
			return maxCount
		}
		return defaultCount
	}
	if n < 1 {
		return 1
	}
	if n > maxCount {
		return maxCount
	}
	return n
}

func (p *plugin) currentTime() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}
