// Package rhythmsign gives the same player the same practice suggestions
// throughout a local calendar day, without maintaining a daily database.
package rhythmsign

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const PluginID = "rhythmsign"
const pattern = `(?i)^[#/](?:pgr|phi)\s*(?:今日人品|jrrp)$`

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

// Options injects the clock, time zone and optional shared illustration. The
// zero value runs fully offline with the gradient card.
type Options struct {
	Now                       func() time.Time
	Location                  *time.Location
	BackgroundImageWithOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
}

type plugin struct {
	now              func() time.Time
	loc              *time.Location
	backgroundOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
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
	return plugin{now: now, loc: loc, backgroundOrigin: opts.BackgroundImageWithOrigin}
}

func (plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID: PluginID, Version: "1.0.0", Priority: 45, Description: "节奏练习每日签",
		Events: []string{"message"},
		Capabilities: []sdk.Capability{
			sdk.CapabilityMessages, sdk.CapabilityRender, sdk.CapabilityStorage,
		},
	}
}

func (plugin) ConfigSchema() sdk.ConfigSchema { return configSchema() }

func (plugin) Start(context.Context) error { return nil }
func (plugin) Stop(context.Context) error  { return nil }

func (p plugin) Register(r sdk.Router) error {
	// Register origin first so single-handler test recorders still observe the
	// daily handler last; the two patterns never overlap.
	if err := r.Rule(sdk.Rule{
		ID: "rhythmsign.origin", Event: "message", Pattern: pluginkit.OriginPattern,
		Permission: sdk.PermissionAll, Description: "查看所引用节奏练习签卡片的原图",
	}, p.handleOrigin); err != nil {
		return err
	}
	return r.Rule(sdk.Rule{
		ID: "rhythmsign.daily", Event: "message", Pattern: pattern,
		Permission: sdk.PermissionAll, Description: "查看今天的节奏练习签",
	}, p.handleDaily)
}

// handleOrigin deliberately skips ClaimsHigherPriority: pluginkit walks the
// plugin priority chain itself.
func (p plugin) handleOrigin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	return pluginkit.HandleCardOriginCommand(ctx, c, configFor(c.Config).Enabled && p.backgroundOrigin != nil)
}

func (p plugin) handleDaily(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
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
	now := p.localNow()
	account := accountIDOf(c)
	data := buildSignData(now, account, c.Event.UserID)
	if !cfg.UsePicture || c.Render == nil {
		return pluginkit.ReplyText(ctx, c, data.Text)
	}
	return p.renderSignCard(ctx, c, cfg, data, data.Text)
}

func (p plugin) location() *time.Location {
	if p.loc != nil {
		return p.loc
	}
	return time.Local
}

func (p plugin) localNow() time.Time {
	now := p.now
	if now == nil {
		now = time.Now
	}
	return now().In(p.location())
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

func (p plugin) backgroundFor(ctx context.Context, c *sdk.Context) BackgroundImage {
	if p.backgroundOrigin == nil || c == nil || c.Event == nil {
		return BackgroundImage{}
	}
	background := p.backgroundOrigin(ctx, BackgroundImageRequest{
		AccountID: accountIDOf(c),
		GroupID:   c.Event.GroupID,
		UserID:    c.Event.UserID,
		Store:     c.Store,
	})
	return sanitizeBackground(background)
}

func sanitizeBackground(background BackgroundImage) BackgroundImage {
	if !validDataURI(strings.TrimSpace(background.URI)) {
		return BackgroundImage{}
	}
	return background
}

var good = []string{"先听一遍鼓点，找准第一拍", "挑一首熟悉的曲子热手", "单独练习最容易断连的四小节", "跟着低音轻轻打拍子", "放慢一点，试着稳住连击", "选一首没听过的新曲子", "把喜欢的旋律分享给朋友", "回看一次谱面，找出变化的节拍"}
var avoid = []string{"只盯着分数，错过了旋律", "一上来就挑战最高难度", "急着重开，忘了听尾奏", "跟着上一首的速度抢拍", "整晚只刷同一张谱面", "没热手就追求全连", "每打一局就改一次流速", "把一次失误带到下一首"}

const signNote = "一曲结束，记得让双手休息一下。"

func signParts(now time.Time, account, user int64) (day string, score int, goodText, avoidText string) {
	day = now.Format("2006-01-02")
	seed := sha256.Sum256([]byte(fmt.Sprintf("rhythm/v1/%s/%d/%d", day, account, user)))
	// A cubic curve keeps the playful bias towards high scores.
	x := 1 - float64(seed[0])/255
	score = int(100*(1-x*x*x) + 0.5)
	goodText = good[int(seed[1])%len(good)]
	avoidText = avoid[int(seed[2])%len(avoid)]
	return day, score, goodText, avoidText
}

func daily(now time.Time, account, user int64) string {
	day, score, goodText, avoidText := signParts(now, account, user)
	return fmt.Sprintf("【节奏练习签】%s\n今日人品 %d / 100\n宜 · %s\n忌 · %s\n%s", day, score, goodText, avoidText, signNote)
}

func gradeFor(score int) string {
	switch {
	case score >= 95:
		return "天选节拍"
	case score >= 85:
		return "手感火热"
	case score >= 70:
		return "状态在线"
	case score >= 55:
		return "稳步发挥"
	case score >= 40:
		return "需要热身"
	case score >= 20:
		return "慢慢找拍"
	default:
		return "先歇一会"
	}
}

func levelFor(score int) int {
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	level := (score + 5) / 10
	if level > 10 {
		level = 10
	}
	return level
}
