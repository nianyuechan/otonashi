// Package gamecalendar fetches cookie-free public CN announcements and preview codes for
// Genshin Impact, Honkai: Star Rail, and Zenless Zone Zero, filters noise,
// classifies gacha banners vs. timed events, and replies with a 760 px
// crystal-light glass card or a clean plain-text fallback.
package gamecalendar

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// PluginID is the stable descriptor id and settings namespace.
	PluginID = "gamecalendar"
	// Version is the plugin version reported by Descriptor.
	Version = "0.1.0"
	// Priority sits in the extension band (40-49).
	Priority = 47
)

const (
	aggregatePattern = `(?i)^[#/]?(?:活动日历|二游日历)\s*$`
	genshinPattern   = `(?i)^[#/]?(?:原神日历|原神活动)\s*$`
	starRailPattern  = `(?i)^[#/]?(?:星铁日历|星铁活动)\s*$`
	zzzPattern       = `(?i)^[#/]?(?:绝区零日历|绝区零活动|zzz日历)\s*$`
	helpPattern      = `(?i)^[#/]?(?:日历帮助|活动日历帮助)\s*$`
)

const helpText = `【二游公共活动日历】
#活动日历 / #二游日历：原神 + 星铁 + 绝区零总览
#原神日历 / #原神活动：原神当前卡池与限时活动
#星铁日历 / #星铁活动：崩坏：星穹铁道当前跃迁与活动
#绝区零日历 / #绝区零活动 / #zzz日历：绝区零当前频段与活动
#前瞻兑换码 / #二游兑换码 / #兑换码：三游国服前瞻兑换码
#原神兑换码 / #星铁兑换码 / #绝区零兑换码 / #zzz兑换码：单游查询，也可用「游戏名+前瞻兑换码」
#日历帮助 / #活动日历帮助：查看本说明
数据来源：米哈游国服公开公告与米游社前瞻直播（免 Cookie）。`

var (
	aggregateRe = regexp.MustCompile(aggregatePattern)
	genshinRe   = regexp.MustCompile(genshinPattern)
	starRailRe  = regexp.MustCompile(starRailPattern)
	zzzRe       = regexp.MustCompile(zzzPattern)
	helpRe      = regexp.MustCompile(helpPattern)
)

// Options injects test seams (clock, HTTP client, custom endpoints, logger, timeout).
// Production callers use New().
type Options struct {
	Now           func() time.Time
	HTTPClient    *http.Client
	Endpoints     map[Game]string
	CodeEndpoints *CodeEndpoints
	Logger        *slog.Logger
	Timeout       time.Duration
}

type plugin struct {
	nowFn  func() time.Time
	client *annClient
	codes  *codeClient
	logger *slog.Logger
}

// New builds the production plugin with strict official-host HTTPS transport.
func New() sdk.Plugin { return NewWithOptions(Options{}) }

// NewWithOptions builds the plugin with optional test seams.
func NewWithOptions(options Options) sdk.Plugin {
	now := options.Now
	if now == nil {
		now = time.Now
	}
	logger := options.Logger
	if logger == nil {
		logger = slog.Default()
	}
	client := newAnnClient(options, logger, now)
	return &plugin{
		nowFn:  now,
		client: client,
		codes:  newCodeClient(client, options),
		logger: logger,
	}
}

func (p *plugin) now() time.Time {
	if p != nil && p.nowFn != nil {
		return p.nowFn()
	}
	return time.Now()
}

func (*plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      Version,
		Priority:     Priority,
		Description:  "二游活动日历与前瞻兑换码：原神 / 星铁 / 绝区零免 Cookie 卡池、活动倒计时与国服直播奖励",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender},
	}
}

func (*plugin) ConfigSchema() sdk.ConfigSchema { return configSchema() }

func (*plugin) Start(context.Context) error { return nil }

func (p *plugin) Stop(context.Context) error {
	if p == nil || p.client == nil {
		return nil
	}
	p.client.clearCache()
	p.codes.clear()
	p.client.closeIdle()
	return nil
}

func (p *plugin) Register(router sdk.Router) error {
	if router == nil {
		return errors.New("gamecalendar: router is required")
	}
	if cardTemplateErr != nil {
		return cardTemplateErr
	}
	if codeTemplateErr != nil {
		return codeTemplateErr
	}
	for _, r := range codeRules {
		if err := router.Rule(sdk.Rule{ID: "gamecalendar.codes." + r.id, Event: "message", Pattern: r.pattern.String(), Permission: sdk.PermissionAll, Description: r.desc}, p.handleMessage); err != nil {
			return err
		}
	}
	rules := []struct {
		id      string
		pattern string
		desc    string
	}{
		{"gamecalendar.help", helpPattern, "查看二游公共活动日历帮助"},
		{"gamecalendar.aggregate", aggregatePattern, "查询原神 / 星铁 / 绝区零公共活动总览"},
		{"gamecalendar.genshin", genshinPattern, "查询原神公共活动日历"},
		{"gamecalendar.starrail", starRailPattern, "查询星铁公共活动日历"},
		{"gamecalendar.zzz", zzzPattern, "查询绝区零公共活动日历"},
	}
	for _, r := range rules {
		if err := router.Rule(sdk.Rule{
			ID:          r.id,
			Event:       "message",
			Pattern:     r.pattern,
			Permission:  sdk.PermissionAll,
			Description: r.desc,
		}, p.handleMessage); err != nil {
			return err
		}
	}
	return nil
}

func messageEligible(c *sdk.Context) bool {
	if c == nil || c.Event == nil || c.Sender == nil {
		return false
	}
	event := c.Event
	if event.PostType != "" && event.PostType != "message" {
		return false
	}
	if event.MessageType != "" && event.MessageType != "group" && event.MessageType != "private" {
		return false
	}
	if event.SelfID != 0 && event.UserID == event.SelfID {
		return false
	}
	if event.MessageType == "group" && event.GroupID <= 0 {
		return false
	}
	if event.MessageType == "private" && event.UserID <= 0 {
		return false
	}
	return true
}

func (p *plugin) handleMessage(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !messageEligible(c) {
		return sdk.Next, nil
	}
	cfg := configFor(c.Config)
	if !cfg.Enabled {
		return sdk.Next, nil
	}
	text := strings.TrimSpace(pluginkit.CommandText(c.Event))
	if text == "" {
		return sdk.Next, nil
	}
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.Next, nil
	}
	for _, r := range codeRules {
		if r.pattern.MatchString(text) {
			return p.replyCodes(ctx, c, p.codes.fetch(ctx, r.games))
		}
	}
	switch {
	case helpRe.MatchString(text):
		return pluginkit.ReplyText(ctx, c, helpText)
	case aggregateRe.MatchString(text):
		agg := p.client.fetchAll(ctx, cfg)
		view := buildAggregateCardView(agg)
		fallback := formatAggregateFallback(agg)
		return p.sendCard(ctx, c, view, fallback)
	case genshinRe.MatchString(text):
		cal := p.client.fetchGame(ctx, GameGenshin, cfg)
		view := buildSingleCardView(cal, p.now())
		return p.sendCard(ctx, c, view, formatSingleFallback(cal, p.now()))
	case starRailRe.MatchString(text):
		cal := p.client.fetchGame(ctx, GameStarRail, cfg)
		view := buildSingleCardView(cal, p.now())
		return p.sendCard(ctx, c, view, formatSingleFallback(cal, p.now()))
	case zzzRe.MatchString(text):
		cal := p.client.fetchGame(ctx, GameZZZ, cfg)
		view := buildSingleCardView(cal, p.now())
		return p.sendCard(ctx, c, view, formatSingleFallback(cal, p.now()))
	default:
		return sdk.Next, nil
	}
}
