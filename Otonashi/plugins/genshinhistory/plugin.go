// Package genshinhistory implements the 原史 (Genshin lore) lookup slice: a
// keyword is searched through the official Miyoushe Obsidian (观测枢) blackboard
// API and the detail HTML is cleaned into a compact crystal-glass card, with a
// plain-text fallback carrying the title, summary and observation link.
package genshinhistory

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// PluginID is the stable descriptor id and config namespace.
	PluginID = "genshinhistory"
	// Version is the plugin version reported by Descriptor.
	Version = "0.1.0"
	// Priority keeps the explicit command in its own slot after the extension
	// plugins (40–49) and before the benchmark-only slices (50/60).
	Priority = 55

	lookupPattern        = `^#?原史\s*(.*)$`
	maxKeywordRunes      = 64
	fallbackSummaryRunes = 120
)

var (
	lookupRegexp = regexp.MustCompile(lookupPattern)
	usageHint    = "用法：#原史 关键词\n例如：#原史 钟离、#原史 雾切之回光（支持角色、武器、圣遗物、书籍、地名等原神词条）"
)

// Options injects the clock, upstream bases and test-only network overrides.
// The zero value talks only to the official miHoYo/Miyoushe endpoints through
// the plugin's public-IP validating HTTP client.
type Options struct {
	Now func() time.Time
	// SearchBaseURL and InfoBaseURL override the API origins for tests.
	SearchBaseURL string
	InfoBaseURL   string
	// HTTPClient is a test-only override. Production leaves it nil so every
	// request still goes through the plugin's host whitelist and public-IP
	// dialing policy.
	HTTPClient *http.Client
	// ExtraAllowedHosts appends test hosts to the official suffix whitelist.
	ExtraAllowedHosts []string
	// AllowedPorts overrides the default 80/443 port allowlist when non-empty.
	AllowedPorts []int
	// CacheEntries and CacheBytes bound the in-memory result cache.
	CacheEntries int
	CacheBytes   int
}

type plugin struct {
	client   *obcClient
	now      func() time.Time
	cache    *resultCache
	cooldown *cooldownTracker
	policy   hostPolicy
}

// New builds the plugin with the given options; the zero value uses
// production defaults.
func New(options Options) sdk.Plugin { return NewWithOptions(options) }

// NewWithOptions builds the plugin with injected clock and network overrides.
func NewWithOptions(options Options) sdk.Plugin {
	now := options.Now
	if now == nil {
		now = time.Now
	}
	policy := newHostPolicy(options.ExtraAllowedHosts, options.AllowedPorts)
	return &plugin{
		client:   newOBCClient(options, policy),
		now:      now,
		cache:    newResultCache(now, options.CacheEntries, options.CacheBytes),
		cooldown: newCooldownTracker(),
		policy:   policy,
	}
}

func (p *plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      Version,
		Priority:     Priority,
		Description:  "原史：查询米游社观测枢原神百科词条",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender},
	}
}

func (p *plugin) ConfigSchema() sdk.ConfigSchema { return configSchema() }

func (p *plugin) Start(context.Context) error { return nil }
func (p *plugin) Stop(context.Context) error  { return nil }

func (p *plugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{
		ID:          "genshinhistory.lookup",
		Event:       "message",
		Pattern:     lookupPattern,
		Permission:  sdk.PermissionAll,
		Description: "查询原神百科词条（原史），例如“#原史 钟离”",
	}, p.handleLookup)
}

func (p *plugin) handleLookup(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil || c.Sender == nil {
		return sdk.Next, nil
	}
	cfg := configFor(c.Config)
	if !cfg.Enabled {
		return sdk.Next, nil
	}
	if c.Event.SelfID != 0 && c.Event.UserID == c.Event.SelfID {
		return sdk.Next, nil
	}
	if c.Event.GroupID > 0 && !cfg.GroupEnabled {
		return sdk.Next, nil
	}
	text := pluginkit.CommandText(c.Event)
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.Next, nil
	}
	keyword, matched := parseKeyword(text)
	if !matched {
		return sdk.Next, nil
	}
	if keyword == "" {
		return pluginkit.ReplyText(ctx, c, usageHint)
	}
	if len([]rune(keyword)) > maxKeywordRunes {
		return pluginkit.ReplyText(ctx, c, fmt.Sprintf("关键词太长了，请控制在 %d 个字符以内，例如「#原史 钟离」。", maxKeywordRunes))
	}
	if !p.cooldown.allow(cooldownKey(c), p.currentTime(), cfg.Cooldown) {
		return sdk.Stop, nil
	}
	item, err := p.lookup(ctx, keyword, cfg)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, userErrorText(keyword, err))
	}
	fallback := fallbackText(item)
	if !cfg.UsePicture || c.Render == nil {
		return pluginkit.ReplyText(ctx, c, fallback)
	}
	return p.replyCard(ctx, c, item, fallback)
}

func (p *plugin) lookup(ctx context.Context, keyword string, cfg Config) (*entry, error) {
	cacheKey := normalizeKeyword(keyword)
	if cfg.CacheTTL > 0 {
		if cached, ok := p.cache.Get(cacheKey); ok {
			return cached, nil
		}
	}
	item, err := p.client.search(ctx, keyword)
	if err != nil {
		return nil, err
	}
	detail, err := p.client.detail(ctx, item)
	if err != nil {
		return nil, err
	}
	blocks, firstImage := extractContent(detail.ContentHTML)
	sections, truncated := buildSections(blocks)
	if len(sections) == 0 {
		return nil, errEmptyContent
	}
	iconCandidate := strings.TrimSpace(detail.Icon)
	if iconCandidate == "" {
		iconCandidate = strings.TrimSpace(firstImage)
	}
	iconURI := ""
	if iconCandidate != "" {
		if uri, iconErr := p.client.downloadIcon(ctx, iconCandidate); iconErr == nil {
			iconURI = uri
		}
	}
	contentID := firstNonEmpty(strings.TrimSpace(detail.ContentID), strings.TrimSpace(item.ContentID))
	title := firstNonEmpty(strings.TrimSpace(detail.Title), strings.TrimSpace(item.Title), keyword)
	category := categoryLabel(firstNonEmpty(detail.Template, item.Template), firstNonEmpty(detail.Category, item.Category))
	resolved := &entry{
		Keyword:    keyword,
		ContentID:  contentID,
		Title:      title,
		Category:   category,
		IconURI:    iconURI,
		Sections:   sections,
		Truncated:  truncated,
		Link:       obcContentLink(contentID),
		SearchIcon: iconCandidate,
	}
	if cfg.CacheTTL > 0 {
		p.cache.Put(cacheKey, resolved, cfg.CacheTTL)
	}
	return resolved, nil
}

func (p *plugin) currentTime() time.Time {
	now := p.now
	if now == nil {
		now = time.Now
	}
	return now()
}

func parseKeyword(text string) (string, bool) {
	trimmed := strings.TrimSpace(text)
	match := lookupRegexp.FindStringSubmatch(trimmed)
	if len(match) < 2 {
		return "", false
	}
	return strings.TrimSpace(match[1]), true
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

func userIDOf(c *sdk.Context) int64 {
	if c == nil {
		return 0
	}
	if c.Runtime.UserID > 0 {
		return c.Runtime.UserID
	}
	if c.Event != nil {
		return c.Event.UserID
	}
	return 0
}

func cooldownKey(c *sdk.Context) string {
	return fmt.Sprintf("%d:%d", accountIDOf(c), userIDOf(c))
}

func userErrorText(keyword string, err error) string {
	switch {
	case errors.Is(err, errNotFound):
		return fmt.Sprintf("没有找到「%s」相关的原史词条，试试更简洁的角色名或武器名，例如「钟离」「雾切之回光」。", truncateRunes(keyword, 20))
	case errors.Is(err, errEmptyContent):
		return fmt.Sprintf("「%s」词条暂时没有可展示的资料，完整内容请前往米游社观测枢查看。", truncateRunes(keyword, 20))
	default:
		return "米游社观测枢暂时无法访问，请稍后再试。"
	}
}

func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if limit <= 0 || len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
