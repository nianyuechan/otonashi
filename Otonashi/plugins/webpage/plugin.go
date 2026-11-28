package webpage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// PluginID is the stable identifier of the webpage inspection slice.
	PluginID = "webpage"
	// Version is the plugin version reported by Descriptor.
	Version = "0.1.0"
	// Priority runs after deer.core and before the benchmark-only plugins.
	Priority = 37

	staticBodyLimit      = 2 << 20
	defaultTextRunes     = 1500
	defaultTimeoutSecond = 15
	maxTimeoutSecond     = 30
)

const (
	msgDisabled      = "网页检查未开启，请让管理员在 go-render 启动参数中加 -allow-webpage。"
	msgBlocked       = "该地址被网页访问策略阻止：请检查 SSRF、端口或域名策略。"
	msgDomainBlocked = "该域名不在允许列表，或已被域名黑名单拦截。"
	msgInvalidURL    = "链接无效：仅支持 http/https 公网地址，默认端口 80/443。"
	msgTooLarge      = "页面内容或截图超过大小上限，已停止处理。"
	msgUnavailable   = "网页检查服务暂不可用，请稍后重试。"
	msgGenericError  = "网页请求失败，请检查链接或稍后重试。"
	msgBadDomainCfg  = "网页域名策略配置无效，已拒绝本次请求。"
)

// Options injects the clock and the test-only port allowlist. Production
// callers use the zero value: 80/443 only.
type Options struct {
	Now          func() time.Time
	AllowedPorts []int
}

type plugin struct {
	now         func() time.Time
	allowed     []int
	clientOpen  *http.Client
	clientLocal *http.Client
	cooldownMu  sync.Mutex
	cooldowns   map[string]time.Time
}

func New(options Options) sdk.Plugin {
	now := options.Now
	if now == nil {
		now = time.Now
	}
	allowed := append([]int(nil), options.AllowedPorts...)
	return &plugin{
		now:         now,
		allowed:     allowed,
		clientOpen:  newSafeHTTPClient(newTargetPolicy(false, allowed)),
		clientLocal: newSafeHTTPClient(newTargetPolicy(true, allowed)),
		cooldowns:   make(map[string]time.Time),
	}
}

func (p *plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      Version,
		Priority:     Priority,
		Description:  "网页截图、正文解析与 HTTP 状态查询",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityWebpage},
	}
}

func (p *plugin) Register(router sdk.Router) error {
	rules := []struct {
		id          string
		pattern     string
		description string
		handler     sdk.HandlerFunc
	}{
		{"webpage.screenshot", `^#网页截图\s+(.+)$`, "网页截图，例如“#网页截图 https://example.com”", p.handleScreenshot},
		{"webpage.parse", `^#解析网页\s+(.+)$`, "解析网页标题、简介与正文", p.handleParse},
		{"webpage.status", `^#(?:http状态|http状态查询)\s+(.+)$`, "查询网页 HTTP 状态与跳转", p.handleStatus},
	}
	for _, rule := range rules {
		if err := router.Rule(sdk.Rule{ID: rule.id, Event: "message", Pattern: rule.pattern, Description: rule.description}, rule.handler); err != nil {
			return err
		}
	}
	return nil
}

func (p *plugin) Start(context.Context) error { return nil }

func (p *plugin) Stop(context.Context) error {
	p.clientOpen.CloseIdleConnections()
	p.clientLocal.CloseIdleConnections()
	return nil
}

type settings struct {
	Enabled              bool
	MasterOnly           bool
	Cooldown             time.Duration
	AllowPrivateHosts    bool
	AlwaysBrowserOnParse bool
	ScreenshotTimeout    time.Duration
	MaxTextRunes         int
	AllowedDomains       []string
	BlockedDomains       []string
	MasterBypassDomains  bool
	DomainPolicyErr      error
}

func loadSettings(view sdk.ConfigView) settings {
	result := settings{
		Enabled: false, MasterOnly: true, Cooldown: 10 * time.Second,
		AllowPrivateHosts: false, AlwaysBrowserOnParse: false,
		ScreenshotTimeout: defaultTimeoutSecond * time.Second, MaxTextRunes: defaultTextRunes,
		MasterBypassDomains: true,
	}
	if view == nil {
		return result
	}
	result.Enabled = configBool(view, "enabled", false)
	result.MasterOnly = configBool(view, "master_only", true)
	result.AllowPrivateHosts = configBool(view, "allow_private_hosts", false)
	result.AlwaysBrowserOnParse = configBool(view, "always_browser_on_parse", false)
	if seconds := configInt(view, "cooldown_seconds", 10); seconds >= 0 {
		if seconds > 300 {
			seconds = 300
		}
		result.Cooldown = time.Duration(seconds) * time.Second
	}
	if seconds := configInt(view, "screenshot_timeout_seconds", defaultTimeoutSecond); seconds > 0 {
		if seconds > maxTimeoutSecond {
			seconds = maxTimeoutSecond
		}
		result.ScreenshotTimeout = time.Duration(seconds) * time.Second
	}
	if runes := configInt(view, "max_text_runes", defaultTextRunes); runes > 0 {
		if runes > 20000 {
			runes = 20000
		}
		result.MaxTextRunes = runes
	}
	var domainPolicyErr error
	if raw, err := configStringArrayOnly(view, "allowed_domains"); err != nil {
		domainPolicyErr = err
	} else if allowed, err := normalizeDomainPatterns("allowed_domains", raw); err != nil {
		domainPolicyErr = err
	} else {
		result.AllowedDomains = allowed
	}
	if raw, err := configStringArrayOnly(view, "blocked_domains"); err != nil {
		if domainPolicyErr == nil {
			domainPolicyErr = err
		}
	} else if blocked, err := normalizeDomainPatterns("blocked_domains", raw); err != nil {
		if domainPolicyErr == nil {
			domainPolicyErr = err
		}
	} else {
		result.BlockedDomains = blocked
	}
	if bypass, err := configBoolOnly(view, "master_bypass_domains", true); err != nil {
		if domainPolicyErr == nil {
			domainPolicyErr = err
		}
	} else {
		result.MasterBypassDomains = bypass
	}
	result.DomainPolicyErr = domainPolicyErr
	return result
}

func configBool(view sdk.ConfigView, key string, fallback bool) bool {
	raw, ok := view.Get(key)
	if !ok {
		return fallback
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return fallback
	}
	return value
}

func configInt(view sdk.ConfigView, key string, fallback int) int {
	raw, ok := view.Get(key)
	if !ok {
		return fallback
	}
	var value float64
	if err := json.Unmarshal(raw, &value); err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) {
		return fallback
	}
	return int(value)
}

func (p *plugin) ready(c *sdk.Context, config settings) bool {
	if c == nil || c.Event == nil || c.Sender == nil || c.Webpage == nil {
		return false
	}
	if !config.Enabled {
		return false
	}
	if c.Event.UserID == c.Event.SelfID {
		return false
	}
	if config.MasterOnly && !c.Permissions.IsMaster {
		return false
	}
	return true
}

func (p *plugin) coolingDown(c *sdk.Context, config settings) bool {
	if config.Cooldown <= 0 || c == nil || c.Event == nil {
		return false
	}
	key := fmt.Sprintf("%d:%d:%d", c.Event.SelfID, c.Event.GroupID, c.Event.UserID)
	now := p.now()
	p.cooldownMu.Lock()
	defer p.cooldownMu.Unlock()
	if len(p.cooldowns) > 256 {
		for existing, expires := range p.cooldowns {
			if now.After(expires) {
				delete(p.cooldowns, existing)
			}
		}
	}
	if expires, ok := p.cooldowns[key]; ok && now.Before(expires) {
		return true
	}
	p.cooldowns[key] = now.Add(config.Cooldown)
	return false
}

func (p *plugin) handleScreenshot(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	config := loadSettings(c.Config)
	if !p.ready(c, config) {
		return sdk.Next, nil
	}
	if p.coolingDown(c, config) {
		return sdk.Next, nil
	}
	if config.DomainPolicyErr != nil {
		return p.replyText(ctx, c, msgBadDomainCfg)
	}
	raw := commandURL(c)
	allowed, blocked := effectiveDomainPolicy(c, config)
	policy := newTargetPolicy(config.AllowPrivateHosts, p.allowed).withDomains(allowed, blocked)
	parsed, err := policy.validate(raw)
	if err != nil {
		return p.replyText(ctx, c, targetErrorText(err))
	}
	result, err := c.Webpage.Inspect(ctx, sdk.WebpageRequest{
		URL: parsed.String(), Mode: sdk.WebpageModeScreenshot,
		Options: sdk.WebpageOptions{
			Width: 1280, Height: 900, Timeout: config.ScreenshotTimeout,
			WaitUntil: sdk.WebpageWaitLoad, MaxTextRunes: config.MaxTextRunes,
			AllowedDomains: allowed, BlockedDomains: blocked,
		},
	})
	if err != nil {
		return p.replyText(ctx, c, webpageErrorText(err))
	}
	if err := policy.validateResultDomains(result.FinalURL, result.Redirects); err != nil {
		return p.replyText(ctx, c, targetErrorText(err))
	}
	if len(result.Screenshot) == 0 {
		return p.replyText(ctx, c, "网页截图返回为空，请稍后重试。")
	}
	if len(result.Screenshot) > sdk.MaxRenderImageBytes {
		return p.replyText(ctx, c, fmt.Sprintf("网页截图超过 %d MiB，已取消发送。", sdk.MaxRenderImageBytes>>20))
	}
	configImage, err := png.DecodeConfig(bytes.NewReader(result.Screenshot))
	if err != nil {
		return p.replyText(ctx, c, "网页截图不是有效的 PNG，已取消发送。")
	}
	title := pageTitle(result.Title, result.FinalURL, result.URL)
	summary := fmt.Sprintf("网页截图：%s\n%s\nHTTP %d · %d×%d", title, pageLink(result.FinalURL, result.URL), result.StatusCode, configImage.Width, configImage.Height)
	return p.reply(ctx, c, sdk.Text(summary), sdk.ImagePNG(result.Screenshot))
}

func (p *plugin) handleParse(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	config := loadSettings(c.Config)
	if !p.ready(c, config) {
		return sdk.Next, nil
	}
	if p.coolingDown(c, config) {
		return sdk.Next, nil
	}
	if config.DomainPolicyErr != nil {
		return p.replyText(ctx, c, msgBadDomainCfg)
	}
	raw := commandURL(c)
	allowed, blocked := effectiveDomainPolicy(c, config)
	policy := newTargetPolicy(config.AllowPrivateHosts, p.allowed).withDomains(allowed, blocked)
	parsed, err := policy.validate(raw)
	if err != nil {
		return p.replyText(ctx, c, targetErrorText(err))
	}
	if config.AlwaysBrowserOnParse {
		return p.browserParse(ctx, c, config, parsed.String())
	}
	client := p.clientOpen
	if config.AllowPrivateHosts {
		client = p.clientLocal
	}
	page, err := fetchPage(ctx, client, policy, parsed.String(), staticBodyLimit, true)
	if err != nil {
		if errors.Is(err, errTargetTooLarge) {
			return p.replyText(ctx, c, msgTooLarge)
		}
		if errors.Is(err, errTargetBlocked) || errors.Is(err, errTargetInvalid) || errors.Is(err, errTargetDomainBlocked) {
			return p.replyText(ctx, c, targetErrorText(err))
		}
		// TLS handshakes, HTTP/2 quirks and compressed/JS-only responses can
		// fail on the static path while Chromium succeeds. Fall back unless the
		// administrator disabled the browser entirely.
		return p.browserParse(ctx, c, config, parsed.String())
	}
	if !isHTMLContentType(page.ContentType) {
		return p.replyText(ctx, c, fmt.Sprintf("目标不是 HTML 页面（Content-Type: %s），无法解析正文。", contentTypeLabel(page.ContentType)))
	}
	extracted := extractHTML(page.Body, config.MaxTextRunes)
	if extracted.SPAHint {
		return p.browserParse(ctx, c, config, parsed.String())
	}
	if page.StatusCode >= 400 {
		return p.replyText(ctx, c, fmt.Sprintf("网页解析：%s\n%s\nHTTP %d %s", pageTitle(extracted.Title, page.FinalURL, parsed.String()), pageLink(page.FinalURL, parsed.String()), page.StatusCode, http.StatusText(page.StatusCode)))
	}
	return p.replyText(ctx, c, formatParse(sdk.WebpageResult{
		URL: parsed.String(), FinalURL: page.FinalURL, Title: extracted.Title,
		Description: extracted.Description, Keywords: extracted.Keywords,
		Text: extracted.Text, TextTruncated: extracted.Truncated, StatusCode: page.StatusCode,
	}, config.MaxTextRunes))
}

func (p *plugin) browserParse(ctx context.Context, c *sdk.Context, config settings, raw string) (sdk.Result, error) {
	allowed, blocked := effectiveDomainPolicy(c, config)
	policy := newTargetPolicy(config.AllowPrivateHosts, p.allowed).withDomains(allowed, blocked)
	parsed, err := policy.validate(raw)
	if err != nil {
		return p.replyText(ctx, c, targetErrorText(err))
	}
	result, err := c.Webpage.Inspect(ctx, sdk.WebpageRequest{
		URL: parsed.String(), Mode: sdk.WebpageModeExtract,
		Options: sdk.WebpageOptions{
			Width: 1280, Height: 900, Timeout: config.ScreenshotTimeout,
			WaitUntil: sdk.WebpageWaitLoad, MaxTextRunes: config.MaxTextRunes,
			AllowedDomains: allowed, BlockedDomains: blocked,
		},
	})
	if err != nil {
		return p.replyText(ctx, c, webpageErrorText(err))
	}
	if err := policy.validateResultDomains(result.FinalURL, result.Redirects); err != nil {
		return p.replyText(ctx, c, targetErrorText(err))
	}
	return p.replyText(ctx, c, formatParse(result, config.MaxTextRunes))
}

func (p *plugin) handleStatus(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	config := loadSettings(c.Config)
	if !p.ready(c, config) {
		return sdk.Next, nil
	}
	if p.coolingDown(c, config) {
		return sdk.Next, nil
	}
	if config.DomainPolicyErr != nil {
		return p.replyText(ctx, c, msgBadDomainCfg)
	}
	raw := commandURL(c)
	allowed, blocked := effectiveDomainPolicy(c, config)
	policy := newTargetPolicy(config.AllowPrivateHosts, p.allowed).withDomains(allowed, blocked)
	parsed, err := policy.validate(raw)
	if err != nil {
		return p.replyText(ctx, c, targetErrorText(err))
	}
	client := p.clientOpen
	if config.AllowPrivateHosts {
		client = p.clientLocal
	}
	page, err := fetchPage(ctx, client, policy, parsed.String(), 0, false)
	if err != nil {
		return p.replyText(ctx, c, targetErrorText(err))
	}
	redirectText := "无"
	if len(page.Redirects) > 1 {
		redirectText = fmt.Sprintf("%d 次", len(page.Redirects)-1)
	}
	text := fmt.Sprintf("HTTP 状态\n%s\n状态：%d %s\n类型：%s\n跳转：%s\n耗时：%d ms",
		pageLink(page.FinalURL, parsed.String()), page.StatusCode, http.StatusText(page.StatusCode),
		contentTypeLabel(page.ContentType), redirectText, page.Elapsed.Milliseconds())
	return p.replyText(ctx, c, text)
}

func (p *plugin) replyText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	return p.reply(ctx, c, sdk.Text(text))
}

func (p *plugin) reply(ctx context.Context, c *sdk.Context, segments ...sdk.Segment) (sdk.Result, error) {
	_, err := c.Reply(ctx, segments...)
	return sdk.Stop, err
}

func commandURL(c *sdk.Context) string {
	text := eventText(c.Event)
	separator := strings.IndexAny(text, " \t\u3000")
	if separator < 0 {
		return ""
	}
	raw := strings.TrimSpace(text[separator:])
	raw = strings.TrimPrefix(raw, "<")
	raw = strings.TrimSuffix(raw, ">")
	return strings.TrimSpace(raw)
}

func eventText(event *sdk.Event) string {
	if event == nil {
		return ""
	}
	var builder strings.Builder
	for _, segment := range event.Message {
		if segment.Type == "text" {
			if text, ok := segment.Data["text"].(string); ok {
				builder.WriteString(text)
			}
		}
	}
	return builder.String()
}

func effectiveDomainPolicy(c *sdk.Context, config settings) (allowed, blocked []string) {
	allowed = append([]string(nil), config.AllowedDomains...)
	blocked = append([]string(nil), config.BlockedDomains...)
	if config.MasterBypassDomains && c != nil && c.Permissions.IsMaster {
		allowed = nil
	}
	return allowed, blocked
}

func targetErrorText(err error) string {
	switch {
	case errors.Is(err, errTargetDomainBlocked):
		return msgDomainBlocked
	case errors.Is(err, errTargetBlocked):
		return msgBlocked
	case errors.Is(err, errTargetInvalid):
		return msgInvalidURL
	case errors.Is(err, errTargetTooLarge):
		return msgTooLarge
	default:
		return msgGenericError
	}
}

func webpageErrorText(err error) string {
	switch {
	case errors.Is(err, sdk.ErrWebpageDisabled):
		return msgDisabled
	case errors.Is(err, sdk.ErrWebpageBlocked):
		return msgBlocked
	case errors.Is(err, sdk.ErrWebpageTooLarge):
		return msgTooLarge
	case errors.Is(err, sdk.ErrWebpageUnavailable):
		return msgUnavailable
	case errors.Is(err, sdk.ErrCapabilityRequired):
		return msgUnavailable
	default:
		return msgGenericError
	}
}

func formatParse(result sdk.WebpageResult, maxRunes int) string {
	title := pageTitle(result.Title, result.FinalURL, result.URL)
	var builder strings.Builder
	builder.WriteString("网页解析：")
	builder.WriteString(title)
	builder.WriteString("\n")
	builder.WriteString(pageLink(result.FinalURL, result.URL))
	builder.WriteString("\nHTTP ")
	builder.WriteString(fmt.Sprintf("%d", result.StatusCode))
	if result.Description != "" {
		builder.WriteString("\n简介：")
		builder.WriteString(result.Description)
	}
	if result.Keywords != "" {
		builder.WriteString("\n关键词：")
		builder.WriteString(result.Keywords)
	}
	if result.Text != "" {
		text, truncated := truncateRunes(result.Text, maxRunes)
		builder.WriteString("\n正文：\n")
		builder.WriteString(text)
		if truncated || result.TextTruncated {
			builder.WriteString("\n…（正文已截断）")
		}
	}
	return builder.String()
}

func pageTitle(title, finalURL, originalURL string) string {
	if strings.TrimSpace(title) != "" {
		return strings.TrimSpace(title)
	}
	if finalURL != "" {
		return finalURL
	}
	return originalURL
}

func pageLink(finalURL, originalURL string) string {
	if finalURL != "" {
		return "链接：" + finalURL
	}
	return "链接：" + originalURL
}

func isHTMLContentType(contentType string) bool {
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	return mediaType == "text/html" || mediaType == "application/xhtml+xml" || mediaType == "text/plain"
}

func contentTypeLabel(contentType string) string {
	contentType = strings.TrimSpace(contentType)
	if contentType == "" {
		return "未知"
	}
	if index := strings.Index(contentType, ";"); index >= 0 {
		contentType = contentType[:index]
	}
	return strings.TrimSpace(contentType)
}
