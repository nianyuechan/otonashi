// Package stats publishes plugin activity rankings from the core-collected
// trigger counters. It imports only the public SDK and pluginkit: the core
// injects a read-only Provider, so this package never reaches into internal/*.
//
// Counting happens in the dispatch chain (see ADR 0014); this plugin only reads
// merged snapshots and renders them. It deliberately declares no storage
// capability because it never writes plugin state of its own.
package stats

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// PluginID is the stable descriptor id and the KV/config namespace stem.
const PluginID = "stats"

// Priority keeps the slice in the explicit-command band: after the built-in
// text commands (logier/webpage sit at 34–37) and before bench (50) and the
// passive link slices (rconsole 4500, webpage.github 4600, webpage.auto 5100).
// Without this, "#指令统计 <关键词里带链接>" could be claimed by webpage.auto.
const Priority = 38

//go:embed stats_card.html
var statsCardHTML string

var statsCardTemplate = mustParseCardTemplate(statsCardHTML)

func mustParseCardTemplate(source string) *sdk.HTMLTemplate {
	parsed, err := sdk.ParseHTMLTemplate("stats.card", source)
	if err != nil {
		panic(fmt.Sprintf("stats: %v", err))
	}
	return parsed
}

// Options wires the read-only data source. Provider is required: without it the
// plugin registers but every query answers with a diagnostic text.
type Options struct {
	Provider Provider
}

type plugin struct {
	provider Provider

	mu        sync.Mutex
	lastFired map[string]time.Time
	now       func() time.Time
}

// New builds the plugin. It is intentionally side-effect free so bench and unit
// assemblies can construct it without storage or network.
func New(options Options) sdk.Plugin {
	return &plugin{provider: options.Provider, lastFired: make(map[string]time.Time), now: time.Now}
}

func (p *plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID: PluginID, Version: "1.0.0", Priority: Priority,
		Description:  "插件与指令触发统计",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender},
	}
}

func (p *plugin) Register(router sdk.Router) error {
	rules := []struct {
		rule    sdk.Rule
		handler sdk.HandlerFunc
	}{
		{
			rule: sdk.Rule{
				ID: "stats.rank", Event: "message",
				Pattern:     `^[#/](?:今日|本月|累计)?(?:指令排行|触发排行|功能排行)(?:\s+(.+))?$`,
				Description: "本群指令排行（今日/本月/累计）", Permission: sdk.PermissionAll,
			},
			handler: p.handleRank,
		},
		{
			rule: sdk.Rule{
				ID: "stats.global", Event: "message", Pattern: `^[#/]全局指令统计(?:\s+(.+))?$`,
				Description: "全局触发统计（主人）", Permission: sdk.PermissionMaster,
			},
			handler: p.handleGlobal,
		},
		{
			rule: sdk.Rule{
				ID: "stats.inspect", Event: "message", Pattern: `^[#/]指令统计\s+(.+)$`,
				Description: "单插件或指令统计（主人）", Permission: sdk.PermissionMaster,
			},
			handler: p.handleInspect,
		},
	}
	for _, entry := range rules {
		if err := router.Rule(entry.rule, entry.handler); err != nil {
			return err
		}
	}
	return nil
}

func (p *plugin) Start(context.Context) error { return nil }
func (p *plugin) Stop(context.Context) error  { return nil }

// settings is the resolved per-event configuration view. Group overrides come
// from the same layered registry every other plugin uses.
type settings struct {
	enabled       bool
	masterOnly    bool
	topN          int
	window        Window
	cooldown      time.Duration
	showFootnotes bool
}

func loadSettings(view sdk.ConfigView) settings {
	resolved := settings{
		enabled: true, topN: 10, window: WindowDay, cooldown: 3 * time.Second, showFootnotes: true,
	}
	if view == nil {
		return resolved
	}
	if value, ok := configBool(view, "enabled"); ok {
		resolved.enabled = value
	}
	if value, ok := configBool(view, "master_only"); ok {
		resolved.masterOnly = value
	}
	if value, ok := configInt(view, "top_n"); ok {
		if value < 3 {
			value = 3
		}
		if value > 20 {
			value = 20
		}
		resolved.topN = value
	}
	if value, ok := configString(view, "window"); ok {
		if window, valid := ParseWindow(value); valid {
			resolved.window = window
		}
	}
	if value, ok := configInt(view, "cooldown_seconds"); ok {
		if value < 0 {
			value = 0
		}
		resolved.cooldown = time.Duration(value) * time.Second
	}
	if value, ok := configBool(view, "show_footnotes"); ok {
		resolved.showFootnotes = value
	}
	return resolved
}

func configBool(view sdk.ConfigView, key string) (bool, bool) {
	raw, ok := view.Get(key)
	if !ok {
		return false, false
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return false, false
	}
	return value, true
}

func configInt(view sdk.ConfigView, key string) (int, bool) {
	raw, ok := view.Get(key)
	if !ok {
		return 0, false
	}
	var number int
	if err := json.Unmarshal(raw, &number); err != nil {
		return 0, false
	}
	return number, true
}

func configString(view sdk.ConfigView, key string) (string, bool) {
	raw, ok := view.Get(key)
	if !ok {
		return "", false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

func (p *plugin) handleRank(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	settings := loadSettings(c.Config)
	if !settings.enabled {
		return sdk.Next, nil
	}
	if settings.masterOnly && !c.Permissions.IsMaster {
		return p.replyText(ctx, c, "暂无权限：本群统计已限制为仅主人可用。")
	}
	if c.Event == nil || c.Event.GroupID == 0 {
		return p.replyText(ctx, c, "请在群聊中使用「#指令排行」；主人可在任意会话使用「#全局指令统计」。")
	}
	key := cooldownKey("stats.rank", c.Event)
	if p.cooling(key, settings.cooldown) {
		return sdk.Next, nil
	}
	window, hasAlias, argument := splitRankCommand(eventText(c.Event))
	if !hasAlias {
		window = settings.window
	}
	if argument != "" {
		if parsed, ok := ParseWindow(argument); ok {
			window = parsed
		}
	}
	snapshot, err := p.snapshot(ctx, window, Scope{AccountID: c.Event.SelfID, GroupID: c.Event.GroupID})
	if err != nil {
		return p.replyText(ctx, c, "统计暂时不可用，请稍后再试。")
	}
	// An all-zero scope has nothing to draw; a short text beats a 700px blank
	// sheet and keeps the reply cheap on first use.
	if snapshot.Total == 0 && snapshot.WindowCount == 0 {
		result, replyErr := p.replyText(ctx, c, emptyRankText(window))
		if replyErr == nil {
			p.markFired(key, settings.cooldown)
		}
		return result, replyErr
	}
	rows := trimEntries(snapshot.Entries, settings.topN)
	data := buildRankCard(window, snapshot, rows, settings)
	result, replyErr := p.replyCard(ctx, c, data, rankFallback(window, snapshot, rows))
	if replyErr == nil {
		p.markFired(key, settings.cooldown)
	}
	return result, replyErr
}

func (p *plugin) handleGlobal(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	settings := loadSettings(c.Config)
	if !settings.enabled {
		return sdk.Next, nil
	}
	if c.Event == nil {
		return p.replyText(ctx, c, "统计暂时不可用，请稍后再试。")
	}
	key := cooldownKey("stats.global", c.Event)
	if p.cooling(key, settings.cooldown) {
		return sdk.Next, nil
	}
	selected := WindowDay
	if argument := globalArgument(eventText(c.Event)); argument != "" {
		if parsed, ok := ParseWindow(argument); ok {
			selected = parsed
		}
	}
	day, err := p.snapshot(ctx, WindowDay, Scope{})
	if err != nil {
		return p.replyText(ctx, c, "统计暂时不可用，请稍后再试。")
	}
	month, err := p.snapshot(ctx, WindowMonth, Scope{})
	if err != nil {
		return p.replyText(ctx, c, "统计暂时不可用，请稍后再试。")
	}
	total, err := p.snapshot(ctx, WindowTotal, Scope{})
	if err != nil {
		return p.replyText(ctx, c, "统计暂时不可用，请稍后再试。")
	}
	if total.Total == 0 && day.WindowCount == 0 && month.WindowCount == 0 {
		result, replyErr := p.replyText(ctx, c, "【全局指令统计】\n还没有任何触发记录，先让机器人跑几条指令吧。")
		if replyErr == nil {
			p.markFired(key, settings.cooldown)
		}
		return result, replyErr
	}
	rows := trimEntries(entriesForWindow(selected, day, month, total), settings.topN)
	overview := p.overview()
	data := buildGlobalCard(selected, day, month, total, rows, overview, settings)
	result, replyErr := p.replyCard(ctx, c, data, globalFallback(selected, day, month, total, rows, overview))
	if replyErr == nil {
		p.markFired(key, settings.cooldown)
	}
	return result, replyErr
}

func (p *plugin) handleInspect(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	settings := loadSettings(c.Config)
	if !settings.enabled {
		return sdk.Next, nil
	}
	if c.Event == nil {
		return p.replyText(ctx, c, "统计暂时不可用，请稍后再试。")
	}
	key := cooldownKey("stats.inspect", c.Event)
	if p.cooling(key, settings.cooldown) {
		return sdk.Next, nil
	}
	argument := inspectArgument(eventText(c.Event))
	if argument == "" {
		return p.replyText(ctx, c, "用法：#指令统计 <插件名或指令关键词>")
	}
	scope := Scope{AccountID: c.Event.SelfID, GroupID: c.Event.GroupID}
	window := settings.window
	snapshot, err := p.snapshot(ctx, window, scope)
	if err != nil {
		return p.replyText(ctx, c, "统计暂时不可用，请稍后再试。")
	}
	matches := matchEntries(snapshot.Entries, argument)
	if len(matches) == 0 {
		return p.replyText(ctx, c, fmt.Sprintf("没有找到与「%s」匹配的统计条目。", argument))
	}
	data := buildInspectCard(argument, window, snapshot, matches, settings)
	result, replyErr := p.replyCard(ctx, c, data, inspectFallback(argument, window, snapshot, matches))
	if replyErr == nil {
		p.markFired(key, settings.cooldown)
	}
	return result, replyErr
}

// cooldownKey scopes the in-plugin rate limit to one rule and conversation, so
// two groups never throttle each other.
func cooldownKey(ruleID string, evt *sdk.Event) string {
	if evt == nil {
		return ruleID
	}
	return ruleID + ":" + strconv.FormatInt(evt.SelfID, 10) + ":" + strconv.FormatInt(evt.GroupID, 10)
}

// cooling reports whether the same rule fired inside the window. A hit is a
// silent sdk.Next, matching how webpage.auto treats its own cooldown; the window
// is only consumed by a successful reply, so a failed query stays retryable.
func (p *plugin) cooling(key string, window time.Duration) bool {
	if window <= 0 {
		return false
	}
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if last, ok := p.lastFired[key]; ok && now.Sub(last) < window {
		return true
	}
	return false
}

func (p *plugin) markFired(key string, window time.Duration) {
	if window <= 0 {
		return
	}
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.lastFired) > 2048 {
		for candidate, stamp := range p.lastFired {
			if now.Sub(stamp) >= window {
				delete(p.lastFired, candidate)
			}
		}
	}
	p.lastFired[key] = now
}

func (p *plugin) snapshot(ctx context.Context, window Window, scope Scope) (Snapshot, error) {
	if p.provider == nil {
		return Snapshot{}, fmt.Errorf("stats provider is not configured")
	}
	return p.provider.Snapshot(ctx, window, scope)
}

func (p *plugin) overview() Overview {
	if p.provider == nil {
		return Overview{}
	}
	return p.provider.Overview()
}

func (p *plugin) replyText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	if _, err := c.Reply(ctx, sdk.Text(text)); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}

func (p *plugin) replyCard(ctx context.Context, c *sdk.Context, data cardData, fallback string) (sdk.Result, error) {
	if c.Render == nil {
		return p.replyText(ctx, c, fallback)
	}
	renderer, err := pluginkit.NewCardRendererFromTemplate(c.Render, statsCardTemplate, pluginkit.CardOptions{
		Width: cardWidth, Height: data.Height,
		Timeout: 12 * time.Second, WaitUntil: "load", WaitSelector: "#ready",
	})
	if err != nil {
		return p.replyText(ctx, c, fallback)
	}
	result := renderer.Render(ctx, data, fallback)
	if result.Image {
		if _, err := c.Reply(ctx, result.Segment); err != nil {
			return sdk.Stop, err
		}
		return sdk.Stop, nil
	}
	return p.replyText(ctx, c, result.Text)
}

// eventText concatenates the text segments of one event. The dispatcher never
// hands plugins raw regex captures, so arguments are re-parsed here.
func eventText(evt *sdk.Event) string {
	if evt == nil {
		return ""
	}
	var builder strings.Builder
	for _, segment := range evt.Message {
		if segment.Type != "text" {
			continue
		}
		if text, ok := segment.Data["text"].(string); ok {
			builder.WriteString(text)
		}
	}
	return builder.String()
}

// rankWindowAliases are the typed prefixes that pin a window on the command
// itself, e.g. "#今日指令排行" or "#本月触发排行".
var rankWindowAliases = []struct {
	word   string
	window Window
}{
	{"今日", WindowDay},
	{"本月", WindowMonth},
	{"累计", WindowTotal},
}

// rankCommandWords are the accepted stems; they all share one rule id so the
// counters and the help text stay stable.
var rankCommandWords = []string{"指令排行", "触发排行", "功能排行"}

// splitRankCommand extracts an optional window alias and the free-form argument
// from "#指令排行 …", "#今日指令排行", "#触发排行 累计" and "/" variants. The
// second result reports whether the command itself fixed a window.
func splitRankCommand(text string) (Window, bool, string) {
	rest := strings.TrimLeft(strings.TrimSpace(text), "#/")
	rest = strings.TrimSpace(rest)
	for _, alias := range rankWindowAliases {
		if !strings.HasPrefix(rest, alias.word) {
			continue
		}
		if argument, ok := trimRankCommandWord(rest[len(alias.word):]); ok {
			return alias.window, true, argument
		}
	}
	if argument, ok := trimRankCommandWord(rest); ok {
		return "", false, argument
	}
	return "", false, ""
}

func trimRankCommandWord(text string) (string, bool) {
	for _, word := range rankCommandWords {
		if strings.HasPrefix(text, word) {
			return strings.TrimSpace(text[len(word):]), true
		}
	}
	return "", false
}

func globalArgument(text string) string {
	trimmed := strings.TrimSpace(text)
	index := strings.Index(trimmed, "全局指令统计")
	if index < 0 {
		return ""
	}
	return strings.TrimSpace(trimmed[index+len("全局指令统计"):])
}

func entriesForWindow(window Window, day, month, total Snapshot) []Entry {
	switch window {
	case WindowMonth:
		return month.Entries
	case WindowTotal:
		return total.Entries
	default:
		return day.Entries
	}
}

func emptyRankText(window Window) string {
	return fmt.Sprintf("【本群指令排行 · %s】\n本群还没有触发记录，先发几条指令再试试。\n只统计成功处理的指令，让行、去重与冷却不计入。", window.Label())
}

func inspectArgument(text string) string {
	trimmed := strings.TrimSpace(text)
	index := strings.Index(trimmed, "指令统计")
	if index < 0 {
		return ""
	}
	return strings.TrimSpace(trimmed[index+len("指令统计"):])
}

func trimEntries(entries []Entry, limit int) []Entry {
	if limit <= 0 || len(entries) <= limit {
		return entries
	}
	return entries[:limit]
}

// matchEntries resolves a query against the rule name, the plugin id and the
// plugin display name, preferring exact plugin id matches.
func matchEntries(entries []Entry, query string) []Entry {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil
	}
	matched := make([]Entry, 0, 4)
	for _, entry := range entries {
		haystack := strings.ToLower(strings.Join([]string{
			entry.RuleID, entry.Description, entry.PluginID, entry.PluginName, entry.DisplayName(),
		}, "\x00"))
		if strings.Contains(haystack, needle) {
			matched = append(matched, entry)
		}
	}
	return matched
}

func formatCount(value uint64) string {
	if value < 10000 {
		return strconv.FormatUint(value, 10)
	}
	if value < 100000000 {
		return strconv.FormatFloat(float64(value)/10000, 'f', 1, 64) + " 万"
	}
	return strconv.FormatFloat(float64(value)/100000000, 'f', 2, 64) + " 亿"
}
