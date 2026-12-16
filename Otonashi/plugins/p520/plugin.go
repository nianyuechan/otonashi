// Package p520 implements an offline annual 520 limited prize pool.
package p520

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// PluginID is the stable plugin identifier used by the host assembly,
// settings layers and help directory.
const PluginID = "p520"

// Priority shares the last slot of the extension command band with party;
// the two plugins claim disjoint commands.
const Priority = 49

const (
	drawPattern = `^[#/]?咱俩试试[？?]?$`
	infoPattern = `^[#/]?520卡池$`
)

// shanghai is a fixed UTC+8 zone: Shanghai has observed no daylight saving
// time since 1991, and a fixed zone keeps the annual window deterministic
// without depending on the host tzdata database.
var shanghai = time.FixedZone("Asia/Shanghai", 8*60*60)

type prize struct {
	Name   string
	Weight int
	Star   string
}

// pool keeps the upstream draw weights verbatim (14 outcomes, total weight
// 101). The upstream notice also advertised a "？？？ 3%" N row that was absent
// from the draw pool; it is deliberately omitted so every advertised row is
// actually drawable and all displayed odds derive from these same weights.
var pool = [...]prize{
	{Name: "铸币吧滚出去", Weight: 7, Star: "R"},
	{Name: "我一直把你当好朋友", Weight: 7, Star: "R"},
	{Name: "你是个好人", Weight: 6, Star: "R"},
	{Name: "我不要小南梁", Weight: 6, Star: "R"},
	{Name: "以后不要在跟我扯上关系", Weight: 6, Star: "R"},
	{Name: "你还在做梦?", Weight: 6, Star: "R"},
	{Name: "你的癔症又犯了?", Weight: 6, Star: "R"},
	{Name: "拉黑你了", Weight: 6, Star: "R"},
	{Name: "你是?", Weight: 25, Star: "N"},
	{Name: "好呀宝宝", Weight: 1, Star: "SSR"},
	{Name: "咱俩不本来就是吗？", Weight: 2, Star: "SR"},
	{Name: "还是洗洗睡吧", Weight: 10, Star: "R"},
	{Name: "我不要同", Weight: 10, Star: "R"},
	{Name: "我同意", Weight: 3, Star: "SR"},
}

const totalWeight = 101

// Options injects the clock and bounded random source. The zero value runs
// fully offline against the host clock and math/rand/v2.
type Options struct {
	Now  func() time.Time
	Rand func(n int) int
}

type plugin struct {
	now  func() time.Time
	rand func(n int) int
	mu   sync.Mutex
}

// New returns the zero-dependency plugin used by the default assembly.
func New() sdk.Plugin { return NewWithOptions(Options{}) }

// NewWithOptions builds the plugin with injectable clock and roll source.
func NewWithOptions(opts Options) sdk.Plugin {
	p := &plugin{now: opts.Now, rand: opts.Rand}
	if p.now == nil {
		p.now = time.Now
	}
	if p.rand == nil {
		p.rand = rand.IntN
	}
	return p
}

func (*plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      "1.0.0",
		Priority:     Priority,
		Description:  "每年 5 月 20 日开放的 520 限定卡池",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages},
	}
}

func (*plugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "离线 520 限定卡池",
		Fields: []sdk.ConfigField{{
			Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true,
			Title: "启用", Description: "关闭后该插件不再响应，下一次消息即生效",
		}},
	}
}

func (*plugin) Start(context.Context) error { return nil }
func (*plugin) Stop(context.Context) error  { return nil }

func (p *plugin) Register(r sdk.Router) error {
	if err := r.Rule(sdk.Rule{
		ID: "p520.draw", Event: "message", Pattern: drawPattern,
		Permission: sdk.PermissionAll, Description: "抽取 520 限定卡池",
	}, p.handleDraw); err != nil {
		return err
	}
	return r.Rule(sdk.Rule{
		ID: "p520.info", Event: "message", Pattern: infoPattern,
		Permission: sdk.PermissionAll, Description: "查看 520 限定卡池开放时间与概率",
	}, p.handleInfo)
}

func (p *plugin) handleDraw(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !p.ready(c) {
		return sdk.Next, nil
	}
	now := p.currentTime()
	if !inWindow(now) {
		return pluginkit.ReplyText(ctx, c, fmt.Sprintf(
			"520限定卡池仅在每年 5 月 20 日 00:00–24:00（上海时间）开放，下次开放：%s。",
			nextOpening(now).Format("2006-01-02")))
	}
	return pluginkit.ReplyText(ctx, c, prizeAt(p.intn(totalWeight)).Name)
}

func (p *plugin) handleInfo(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !p.ready(c) {
		return sdk.Next, nil
	}
	return pluginkit.ReplyText(ctx, c, infoText(p.currentTime()))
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
	var on bool
	if json.Unmarshal(raw, &on) != nil {
		return true
	}
	return on
}

func (p *plugin) currentTime() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

func (p *plugin) intn(n int) int {
	if n <= 0 {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	rollFn := p.rand
	if rollFn == nil {
		rollFn = rand.IntN
	}
	roll := rollFn(n)
	if roll < 0 {
		return 0
	}
	if roll >= n {
		return n - 1
	}
	return roll
}

// inWindow reports whether now falls inside the annual May 20 window (00:00
// inclusive to May 21 00:00 exclusive) in Shanghai time.
func inWindow(now time.Time) bool {
	local := now.In(shanghai)
	return local.Month() == time.May && local.Day() == 20
}

// nextOpening returns the start of the next annual window strictly after now.
func nextOpening(now time.Time) time.Time {
	local := now.In(shanghai)
	year := local.Year()
	if inWindow(now) || local.Month() > time.May || (local.Month() == time.May && local.Day() > 20) {
		year++
	}
	return time.Date(year, time.May, 20, 0, 0, 0, 0, shanghai)
}

// prizeAt maps a zero-based roll in [0, totalWeight) onto the weighted pool.
func prizeAt(roll int) prize {
	if roll < 0 {
		roll = 0
	}
	if roll >= totalWeight {
		roll = totalWeight - 1
	}
	for _, item := range pool {
		if roll < item.Weight {
			return item
		}
		roll -= item.Weight
	}
	return pool[len(pool)-1]
}

func probability(weight int) float64 {
	return float64(weight) * 100 / float64(totalWeight)
}

func infoText(now time.Time) string {
	var b strings.Builder
	b.WriteString("【520限定卡池】\n")
	b.WriteString("开放时间：每年 5 月 20 日 00:00–24:00（上海时间）\n")
	if inWindow(now) {
		b.WriteString("当前状态：开放中，发送「咱俩试试？」即可抽取一次\n")
	} else {
		b.WriteString("当前状态：未开放，下次开放：" + nextOpening(now).Format("2006-01-02") + "\n")
	}
	fmt.Fprintf(&b, "概率公示（按抽取池权重，总权重 %d）：\n", totalWeight)
	for _, item := range pool {
		fmt.Fprintf(&b, "%s %s %d/%d（%.2f%%）\n", item.Star, item.Name, item.Weight, totalWeight, probability(item.Weight))
	}
	b.WriteString("概率按权重四舍五入展示，精确概率以权重分数为准。")
	return b.String()
}
