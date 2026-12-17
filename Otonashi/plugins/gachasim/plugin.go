// Package gachasim is a clean-room, pure Go gacha simulator plugin. It models
// three wish pools (two character banners, a weapon banner and the standard
// banner) with deterministic-RNG-injectable pity rules, daily currency quotas
// and a self-drawn 760 px crystal-glass card. It never reaches the network and
// never bundles official artwork, icons or font files.
package gachasim

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// PluginID is the stable descriptor id and KV/config namespace.
	PluginID = "gachasim"
	// Version is the plugin version reported by Descriptor.
	Version = "0.1.0"
	// Priority places the explicit commands after the extension plugins and
	// before benchmark-only slices.
	Priority = 52

	singlePullCost = 1
	tenPullCount   = 10
)

const (
	singlePattern     = `^#单抽(?:\s*(武器池|常驻|2))?$`
	tenPattern        = `^#十连(?:\s*(武器池|常驻|2))?$`
	epitomizedPattern = `^#定轨(?:\s*(1|2|取消))?$`
	statusPattern     = `^#(?:抽卡保底|我的抽卡)$`
	coinPattern       = `^#(?:我的|领取)纠缠之缘$`
)

// Options injects the clock, time zone and RNG factory. The zero value uses
// the local time zone and the concurrency-safe global math/rand source.
type Options struct {
	Now      func() time.Time
	Location *time.Location
	Random   func() Random
}

type plugin struct {
	now    func() time.Time
	loc    *time.Location
	random func() Random
}

// New builds the plugin with production defaults.
func New() sdk.Plugin { return NewWithOptions(Options{}) }

// NewWithOptions builds the plugin with an injected clock and RNG factory.
func NewWithOptions(options Options) sdk.Plugin {
	now := options.Now
	if now == nil {
		now = time.Now
	}
	loc := options.Location
	if loc == nil {
		loc = time.Local
	}
	random := options.Random
	if random == nil {
		random = func() Random { return globalRandom{} }
	}
	return plugin{now: now, loc: loc, random: random}
}

type globalRandom struct{}

func (globalRandom) Intn(n int) int {
	if n <= 1 {
		return 0
	}
	return rand.Intn(n)
}

func (p plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      Version,
		Priority:     Priority,
		Description:  "抽卡模拟器：三池保底、定轨命定值、每日蓝粉球与晶透玻璃卡",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender, sdk.CapabilityStorage},
	}
}

func (plugin) ConfigSchema() sdk.ConfigSchema { return configSchema() }

func (plugin) Start(context.Context) error { return nil }
func (plugin) Stop(context.Context) error  { return nil }

func (p plugin) Register(router sdk.Router) error {
	if cardTemplateErr != nil {
		return cardTemplateErr
	}
	rules := []struct {
		rule    sdk.Rule
		handler sdk.HandlerFunc
	}{
		{
			rule: sdk.Rule{
				ID: "gachasim.single", Event: "message", Pattern: singlePattern,
				Permission: sdk.PermissionAll, Description: "单抽一次： #单抽 [武器池|常驻|2]",
			},
			handler: p.handleSingle,
		},
		{
			rule: sdk.Rule{
				ID: "gachasim.ten", Event: "message", Pattern: tenPattern,
				Permission: sdk.PermissionAll, Description: "十连抽： #十连 [武器池|常驻|2]",
			},
			handler: p.handleTen,
		},
		{
			rule: sdk.Rule{
				ID: "gachasim.epitomized", Event: "message", Pattern: epitomizedPattern,
				Permission: sdk.PermissionAll, Description: "武器定轨： #定轨 [1|2|取消]",
			},
			handler: p.handleEpitomized,
		},
		{
			rule: sdk.Rule{
				ID: "gachasim.status", Event: "message", Pattern: statusPattern,
				Permission: sdk.PermissionAll, Description: "查看各池保底与今日/本周抽卡统计",
			},
			handler: p.handleStatus,
		},
		{
			rule: sdk.Rule{
				ID: "gachasim.coin", Event: "message", Pattern: coinPattern,
				Permission: sdk.PermissionAll, Description: "查询并自动领取每日蓝粉球",
			},
			handler: p.handleCoin,
		},
	}
	for _, entry := range rules {
		if err := router.Rule(entry.rule, entry.handler); err != nil {
			return err
		}
	}
	return nil
}

func (p plugin) currentTime() time.Time {
	now := p.now
	if now == nil {
		now = time.Now
	}
	return now()
}

func (p plugin) location() *time.Location {
	if p.loc == nil {
		return time.Local
	}
	return p.loc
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

func eligible(c *sdk.Context, cfg Config) (string, bool) {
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

func (p plugin) handleSingle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return p.handleDraw(ctx, c, "#单抽", singlePullCost)
}

func (p plugin) handleTen(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return p.handleDraw(ctx, c, "#十连", tenPullCount)
}

func drawPoolFromText(text, prefix string) poolID {
	rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), prefix))
	switch rest {
	case "武器池":
		return poolWeapon
	case "常驻":
		return poolStandard
	case "2":
		return poolRole2
	default:
		return poolRole1
	}
}

func (p plugin) handleDraw(ctx context.Context, c *sdk.Context, prefix string, count int) (sdk.Result, error) {
	cfg := configFor(configViewOf(c))
	text, ok := eligible(c, cfg)
	if !ok {
		return sdk.Next, nil
	}
	pool := drawPoolFromText(text, prefix)
	if c.Store == nil {
		return pluginkit.ReplyText(ctx, c, "抽卡存储暂不可用，请稍后再试。")
	}
	key := stateKeyForContext(c)
	rng := p.newRandom()
	now := p.currentTime()
	var records []drawRecord
	var snapshot userState
	reply, err := updateUserState(ctx, c.Store, key, func(state *userState) (string, bool, error) {
		normalizeState(state, now, p.location(), cfg)
		cost := count
		if poolUsesPink(pool) {
			if state.Pink < cost {
				return fmt.Sprintf("纠缠之缘不足：本次需要 %d 个，当前剩余 %d 个。发送 #领取纠缠之缘 可领取今日蓝粉球。", cost, state.Pink), true, nil
			}
			state.Pink -= cost
		} else {
			if state.Blue < cost {
				return fmt.Sprintf("相遇之缘不足：本次需要 %d 个，当前剩余 %d 个。发送 #领取纠缠之缘 可领取今日蓝粉球。", cost, state.Blue), true, nil
			}
			state.Blue -= cost
		}
		records = drawBatch(pool, state, count, cfg, rng)
		snapshot = cloneUserState(*state)
		return "", true, nil
	})
	if err != nil {
		return pluginkit.ReplyText(ctx, c, friendlyStateError(err))
	}
	if reply != "" {
		return pluginkit.ReplyText(ctx, c, reply)
	}
	fallback := drawFallbackText(pool, cfg, records, snapshot)
	if !cfg.UsePicture || c.Render == nil || cardTemplate == nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	return p.sendCard(ctx, c, buildDrawView(pool, cfg, records, snapshot), fallback)
}

func (p plugin) handleEpitomized(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg := configFor(configViewOf(c))
	text, ok := eligible(c, cfg)
	if !ok {
		return sdk.Next, nil
	}
	if c.Store == nil {
		return pluginkit.ReplyText(ctx, c, "抽卡存储暂不可用，请稍后再试。")
	}
	arg := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "#定轨"))
	key := stateKeyForContext(c)
	now := p.currentTime()
	reply, err := updateUserState(ctx, c.Store, key, func(state *userState) (string, bool, error) {
		normalizeState(state, now, p.location(), cfg)
		return epitomizedReply(state, cfg, arg), true, nil
	})
	if err != nil {
		return pluginkit.ReplyText(ctx, c, friendlyStateError(err))
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

func epitomizedReply(state *userState, cfg Config, arg string) string {
	up := cfg.Up5Weapon
	targetName := func() string {
		if state.Weapon.EpitomizedTarget >= 1 && state.Weapon.EpitomizedTarget <= len(up) {
			return up[state.Weapon.EpitomizedTarget-1]
		}
		return "未定轨"
	}
	switch arg {
	case "":
		lines := []string{fmt.Sprintf("当前武器池定轨：%s（命定值 %d/%d）", targetName(), state.Weapon.FatePoints, maxFatePoints)}
		for index, name := range up {
			if index >= 2 {
				break
			}
			mark := "[  ]"
			if state.Weapon.EpitomizedTarget == index+1 {
				mark = "[√]"
			}
			lines = append(lines, fmt.Sprintf("%s %d. %s", mark, index+1, name))
		}
		lines = append(lines, "用法：#定轨 1 / #定轨 2 / #定轨 取消")
		return strings.Join(lines, "\n")
	case "取消":
		if state.Weapon.EpitomizedTarget == 0 {
			state.Weapon.FatePoints = 0
			return "当前未定轨，命定值已为 0。"
		}
		state.Weapon.EpitomizedTarget = 0
		state.Weapon.FatePoints = 0
		return "已取消武器定轨，命定值已清空。"
	case "1", "2":
		index := int(arg[0] - '0')
		if index < 1 || index > len(up) || index > 2 {
			return fmt.Sprintf("当前只配置了 %d 把可用于定轨的 UP 五星武器，无法选择第 %d 把。", minInt(len(up), 2), index)
		}
		if state.Weapon.EpitomizedTarget == index {
			return fmt.Sprintf("当前已定轨：%s（命定值保持 %d/%d）。", up[index-1], state.Weapon.FatePoints, maxFatePoints)
		}
		state.Weapon.EpitomizedTarget = index
		state.Weapon.FatePoints = 0
		return fmt.Sprintf("已定轨：%s，命定值已重置为 0/%d。", up[index-1], maxFatePoints)
	default:
		return "用法：#定轨 1 / #定轨 2 / #定轨 取消"
	}
}

func minInt(left, right int) int {
	if left < right {
		return left
	}
	return right
}

func (p plugin) handleStatus(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg := configFor(configViewOf(c))
	_, ok := eligible(c, cfg)
	if !ok {
		return sdk.Next, nil
	}
	if c.Store == nil {
		return pluginkit.ReplyText(ctx, c, "抽卡存储暂不可用，请稍后再试。")
	}
	key := stateKeyForContext(c)
	now := p.currentTime()
	var snapshot userState
	_, err := updateUserState(ctx, c.Store, key, func(state *userState) (string, bool, error) {
		normalizeState(state, now, p.location(), cfg)
		snapshot = cloneUserState(*state)
		return "", true, nil
	})
	if err != nil {
		return pluginkit.ReplyText(ctx, c, friendlyStateError(err))
	}
	fallback := statusFallbackText(cfg, snapshot)
	if !cfg.UsePicture || c.Render == nil || cardTemplate == nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	return p.sendCard(ctx, c, buildStatusView(cfg, snapshot), fallback)
}

func (p plugin) handleCoin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg := configFor(configViewOf(c))
	_, ok := eligible(c, cfg)
	if !ok {
		return sdk.Next, nil
	}
	if c.Store == nil {
		return pluginkit.ReplyText(ctx, c, "抽卡存储暂不可用，请稍后再试。")
	}
	key := stateKeyForContext(c)
	now := p.currentTime()
	var reply string
	_, err := updateUserState(ctx, c.Store, key, func(state *userState) (string, bool, error) {
		granted := normalizeState(state, now, p.location(), cfg)
		if granted {
			reply = fmt.Sprintf("今日已自动领取：纠缠之缘（粉球）%d 个，相遇之缘（蓝球）%d 个。", state.Pink, state.Blue)
		} else {
			reply = fmt.Sprintf("今日纠缠之缘（粉球）剩余 %d 个，相遇之缘（蓝球）剩余 %d 个。", state.Pink, state.Blue)
		}
		return reply, true, nil
	})
	if err != nil {
		return pluginkit.ReplyText(ctx, c, friendlyStateError(err))
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

func configViewOf(c *sdk.Context) sdk.ConfigView {
	if c == nil {
		return nil
	}
	return c.Config
}

func friendlyStateError(err error) string {
	switch {
	case errors.Is(err, errStateCorrupt):
		return "抽卡记录已损坏，无法读取；请管理员检查存储。"
	case errors.Is(err, errStateConflict):
		return "抽卡记录更新繁忙，请稍后重试。"
	case errors.Is(err, sdk.ErrStoreUnavailable), errors.Is(err, sdk.ErrStoreClosed):
		return "抽卡存储暂不可用，请稍后再试。"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "抽卡操作超时，请稍后重试。"
	default:
		return "抽卡操作失败，请稍后再试。"
	}
}
