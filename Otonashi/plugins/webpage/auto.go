package webpage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	msgBadAutoCfg       = "网页自动解析配置无效，已拒绝本次请求。"
	msgAutoNotHTML      = "目标不是 HTML 页面，无法自动解析。"
	msgAutoGenericError = "网页自动解析失败，请稍后重试。"
)

var autoURLPattern = regexp.MustCompile(`(?i)https?://`)

// defaultAutoBlockedDomains are pages that require a QQ login or only expose a
// client-side SPA shell to the headless renderer. Automatic link/card
// processing skips them by default instead of replying with a blank or
// "loading" skeleton screenshot; explicit #网页截图 commands are unaffected.
var defaultAutoBlockedDomains = []string{
	"pd.qq.com", "qun.qq.com",
	"music.163.com", "y.music.163.com", "163cn.tv", "y.qq.com", "c6.y.qq.com",
}

type autoSettings struct {
	settings
	Mode              sdk.WebpageMode
	Dedup             time.Duration
	ReplyErrors       bool
	IncludeText       bool
	ScreenshotFormat  string
	ScreenshotQuality int
	ModeErr           error
	ScreenshotErr     error
}

func loadAutoSettings(view sdk.ConfigView) autoSettings {
	result := autoSettings{
		settings:          loadSettingsWith(view, 15*time.Second),
		Mode:              sdk.WebpageModeExtract,
		Dedup:             60 * time.Second,
		ScreenshotFormat:  "jpeg",
		ScreenshotQuality: 85,
	}
	if view == nil {
		if result.DomainPolicyErr == nil {
			result.settings.BlockedDomains = mergeDefaultAutoBlockedDomains(result.settings.BlockedDomains)
		}
		return result
	}
	if raw, ok := view.Get("mode"); ok {
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			result.ModeErr = errors.New("webpage.auto mode must be a string")
		} else {
			switch mode := sdk.WebpageMode(value); mode {
			case sdk.WebpageModeExtract, sdk.WebpageModeScreenshot, sdk.WebpageModeBoth:
				result.Mode = mode
			default:
				result.ModeErr = fmt.Errorf("webpage.auto mode %q is invalid", value)
			}
		}
	}
	if raw, err := configStringOnly(view, "screenshot_format"); err != nil {
		result.ScreenshotErr = err
	} else if raw != "" {
		switch format := strings.ToLower(strings.TrimSpace(raw)); format {
		case "jpeg", "png":
			result.ScreenshotFormat = format
		default:
			result.ScreenshotErr = fmt.Errorf("webpage.auto screenshot_format %q is invalid", raw)
		}
	}
	if _, ok := view.Get("screenshot_quality"); ok {
		quality := configInt(view, "screenshot_quality", 85)
		if quality < 1 || quality > 100 {
			result.ScreenshotErr = fmt.Errorf("webpage.auto screenshot_quality %d is outside 1..100", quality)
		} else {
			result.ScreenshotQuality = quality
		}
	}
	if seconds := configInt(view, "dedup_seconds", 60); seconds >= 0 {
		if seconds > 600 {
			seconds = 600
		}
		result.Dedup = time.Duration(seconds) * time.Second
	}
	result.ReplyErrors = configBool(view, "reply_errors", false)
	result.IncludeText = configBool(view, "include_text", false)
	if result.DomainPolicyErr == nil {
		result.settings.BlockedDomains = mergeDefaultAutoBlockedDomains(result.settings.BlockedDomains)
	}
	return result
}

func mergeDefaultAutoBlockedDomains(blocked []string) []string {
	result := append([]string(nil), blocked...)
	seen := make(map[string]struct{}, len(result)+len(defaultAutoBlockedDomains))
	for _, domain := range result {
		seen[domain] = struct{}{}
	}
	for _, domain := range defaultAutoBlockedDomains {
		if _, exists := seen[domain]; exists {
			continue
		}
		seen[domain] = struct{}{}
		result = append(result, domain)
	}
	return result
}

type autoPlugin struct {
	core    pageCore
	limiter *rateLimiter
}

// NewAuto returns the passive bare-link slice. It reuses the same policy, static
// fetch, browser inspect, formatting and size validation as webpage.New, but
// keeps its own lifecycle, cooldown and deduplication state.
func NewAuto(options Options) sdk.Plugin {
	return &autoPlugin{core: newPageCore(options), limiter: newRateLimiter()}
}

func (p *autoPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           AutoPluginID,
		Version:      Version,
		Priority:     AutoPriority,
		Description:  "自动解析消息中的网页链接",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityWebpage},
	}
}

func (p *autoPlugin) Register(router sdk.Router) error {
	if err := router.Rule(sdk.Rule{
		ID: "webpage.auto.url", Event: "message", Pattern: `(?i)https?://\S+`,
		Description: "自动解析公网网页链接（在显式指令与平台卡片之后触发）",
	}, p.handleMessage); err != nil {
		return err
	}
	return router.Accept(p.acceptJSONCard)
}

func (p *autoPlugin) Start(context.Context) error { return nil }

func (p *autoPlugin) Stop(context.Context) error {
	p.core.close()
	return nil
}

func (p *autoPlugin) handleMessage(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil {
		return sdk.Next, nil
	}
	config := loadAutoSettings(c.Config)
	if !p.core.ready(c, config.settings) {
		return sdk.Next, nil
	}
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(eventText(c.Event)) {
		return sdk.Next, nil
	}
	if config.DomainPolicyErr != nil || config.ModeErr != nil || config.ScreenshotErr != nil || config.ProxyConfigErr != nil {
		return p.configFailure(ctx, c, config)
	}
	raw := extractFirstHTTPURL(c.Event)
	if raw == "" {
		return sdk.Next, nil
	}
	policy := p.core.targetPolicy(c, config.settings)
	parsed, err := policy.validate(raw)
	if err != nil {
		return p.failure(ctx, c, config, targetErrorText(err))
	}
	return p.processURL(ctx, c, config, parsed)
}

func (p *autoPlugin) acceptJSONCard(ctx context.Context, c *sdk.Context) (sdk.AcceptDecision, error) {
	if c == nil || c.Event == nil {
		return sdk.AcceptNextPlugin, nil
	}
	if !hasJSONSegment(c.Event) {
		return sdk.AcceptNextPlugin, nil
	}
	if text := strings.TrimSpace(eventText(c.Event)); text != "" && c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.AcceptNextPlugin, nil
	}
	config := loadAutoSettings(c.Config)
	if !p.core.ready(c, config.settings) {
		return sdk.AcceptNextPlugin, nil
	}
	if config.DomainPolicyErr != nil || config.ModeErr != nil || config.ScreenshotErr != nil || config.ProxyConfigErr != nil {
		result, err := p.configFailure(ctx, c, config)
		return acceptDecision(result, err)
	}
	policy := p.core.targetPolicy(c, config.settings)
	for _, candidate := range pluginkit.ExtractJSONCardURLs(c.Event.Message) {
		if c.Commands != nil && c.Commands.ClaimsHigherPriority(candidate.URL) {
			continue
		}
		parsed, err := policy.validate(candidate.URL)
		if err != nil {
			// A rejected candidate never reaches the renderer. Continue scanning
			// so a card with several fields can still yield one safe public URL.
			continue
		}
		result, processErr := p.processURL(ctx, c, config, parsed)
		return acceptDecision(result, processErr)
	}
	return sdk.AcceptNextPlugin, nil
}

func (p *autoPlugin) configFailure(ctx context.Context, c *sdk.Context, config autoSettings) (sdk.Result, error) {
	if config.ReplyErrors || config.ProxyConfigErr != nil {
		return p.replyText(ctx, c, msgBadAutoCfg)
	}
	return sdk.Next, nil
}

func (p *autoPlugin) processURL(ctx context.Context, c *sdk.Context, config autoSettings, parsed *url.URL) (sdk.Result, error) {
	canonical := canonicalURL(parsed)
	now := p.core.now()
	cooldown := rateEntry{key: "cooldown:" + autoCooldownKey(c), window: config.Cooldown}
	dedup := rateEntry{key: "dedup:" + autoDedupKey(c, canonical), window: config.Dedup}
	if !p.limiter.check(now, cooldown, dedup) {
		return sdk.Next, nil
	}
	// The user cooldown is consumed before execution to prevent retry storms;
	// the group URL deduplication is only recorded after a successful reply so a
	// timeout or 503 cannot suppress the next useful attempt for 60 seconds.
	p.limiter.record(now, cooldown)
	segments, err := p.execute(ctx, c, config, parsed.String())
	if err != nil {
		return p.failure(ctx, c, config, autoErrorText(err))
	}
	if len(segments) == 0 {
		return sdk.Next, nil
	}
	result, replyErr := p.reply(ctx, c, segments...)
	if replyErr == nil {
		p.limiter.record(p.core.now(), dedup)
	}
	return result, replyErr
}

func (p *autoPlugin) execute(ctx context.Context, c *sdk.Context, config autoSettings, raw string) ([]sdk.Segment, error) {
	switch config.Mode {
	case sdk.WebpageModeExtract:
		result, err := p.core.extract(ctx, c, config.settings, raw, config.AlwaysBrowserOnParse)
		if err != nil {
			return nil, err
		}
		if result.StatusCode >= 400 {
			return nil, &webpageStatusError{statusCode: result.StatusCode}
		}
		return []sdk.Segment{sdk.Text(formatParse(result, config.MaxTextRunes))}, nil
	case sdk.WebpageModeScreenshot:
		result, err := p.core.inspect(ctx, c, config.settings, raw, sdk.WebpageModeScreenshot, config.ScreenshotFormat, config.ScreenshotQuality)
		if err != nil {
			return nil, err
		}
		if result.StatusCode >= 400 {
			return nil, &webpageStatusError{statusCode: result.StatusCode}
		}
		if result.ContentType != "" && !isHTMLContentType(result.ContentType) {
			return nil, &contentTypeError{contentType: result.ContentType}
		}
		width, height, format, err := screenshotDimensions(result.Screenshot)
		if err != nil {
			return nil, err
		}
		imageSegment := screenshotSegment(result.Screenshot, format)
		if config.IncludeText {
			return []sdk.Segment{sdk.Text(formatScreenshot(result, width, height)), imageSegment}, nil
		}
		return []sdk.Segment{imageSegment}, nil
	case sdk.WebpageModeBoth:
		result, err := p.core.inspect(ctx, c, config.settings, raw, sdk.WebpageModeBoth, config.ScreenshotFormat, config.ScreenshotQuality)
		if err != nil {
			return nil, err
		}
		if result.StatusCode >= 400 {
			return nil, &webpageStatusError{statusCode: result.StatusCode}
		}
		summary := formatParse(result, config.MaxTextRunes)
		_, _, format, screenshotErr := screenshotDimensions(result.Screenshot)
		if screenshotErr == nil {
			return []sdk.Segment{sdk.Text(summary), screenshotSegment(result.Screenshot, format)}, nil
		}
		// A missing, broken or oversized screenshot still leaves a useful text
		// result; only an unexpected empty summary is a hard failure.
		if strings.TrimSpace(summary) != "" {
			return []sdk.Segment{sdk.Text(summary)}, nil
		}
		return nil, screenshotErr
	default:
		return nil, errors.New("webpage.auto mode is invalid")
	}
}

func (p *autoPlugin) failure(ctx context.Context, c *sdk.Context, config autoSettings, text string) (sdk.Result, error) {
	if !config.ReplyErrors || strings.TrimSpace(text) == "" {
		return sdk.Next, nil
	}
	return p.replyText(ctx, c, text)
}

func (p *autoPlugin) replyText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	return p.reply(ctx, c, sdk.Text(text))
}

func (p *autoPlugin) reply(ctx context.Context, c *sdk.Context, segments ...sdk.Segment) (sdk.Result, error) {
	_, err := c.Reply(ctx, segments...)
	return sdk.Stop, err
}

type webpageStatusError struct {
	statusCode int
}

func (e *webpageStatusError) Error() string {
	return fmt.Sprintf("webpage returned HTTP %d", e.statusCode)
}

func autoErrorText(err error) string {
	var statusErr *webpageStatusError
	switch {
	case errors.As(err, &statusErr):
		return fmt.Sprintf("网页返回 HTTP %d %s，未自动解析。", statusErr.statusCode, http.StatusText(statusErr.statusCode))
	case errors.Is(err, errTargetNotHTML):
		return msgAutoNotHTML
	case errors.Is(err, errTargetDomainBlocked), errors.Is(err, errTargetBlocked), errors.Is(err, errTargetInvalid):
		return targetErrorText(err)
	case errors.Is(err, sdk.ErrWebpageBlocked):
		return msgBlocked
	case errors.Is(err, errTargetTooLarge), errors.Is(err, errScreenshotEmpty), errors.Is(err, errScreenshotBroken),
		errors.Is(err, errScreenshotBlank),
		errors.Is(err, sdk.ErrWebpageDisabled), errors.Is(err, sdk.ErrWebpageUnavailable),
		errors.Is(err, sdk.ErrWebpageTooLarge), errors.Is(err, sdk.ErrCapabilityRequired):
		// Default-on quiet mode: size/screenshot/service-unavailable failures do
		// not justify a group reply even when reply_errors is explicitly enabled.
		return ""
	default:
		return msgAutoGenericError
	}
}

func autoCooldownKey(c *sdk.Context) string {
	return fmt.Sprintf("%d:%d:%d", c.Event.SelfID, c.Event.GroupID, c.Event.UserID)
}

func autoDedupKey(c *sdk.Context, canonical string) string {
	if c.Event.GroupID != 0 {
		return fmt.Sprintf("%d:%d:0:%s", c.Event.SelfID, c.Event.GroupID, canonical)
	}
	return fmt.Sprintf("%d:0:%d:%s", c.Event.SelfID, c.Event.UserID, canonical)
}

func canonicalURL(parsed *url.URL) string {
	copyURL := *parsed
	copyURL.Scheme = strings.ToLower(copyURL.Scheme)
	copyURL.Host = strings.ToLower(copyURL.Host)
	copyURL.Fragment = ""
	copyURL.RawFragment = ""
	return copyURL.String()
}

func extractFirstHTTPURL(event *sdk.Event) string {
	text := eventText(event)
	if text == "" {
		return ""
	}
	location := autoURLPattern.FindStringIndex(text)
	if location == nil {
		return ""
	}
	end := len(text)
	for index := location[0]; index < len(text); {
		r, size := utf8.DecodeRuneInString(text[index:])
		if unicode.IsSpace(r) || isURLBoundary(r) {
			end = index
			break
		}
		index += size
	}
	return trimURLTail(text[location[0]:end])
}

func isURLBoundary(r rune) bool {
	switch r {
	case '<', '>', '"', '\'', '`':
		return true
	}
	return strings.ContainsRune("，。！？；：、（）【】《》“”‘’…「」『』", r)
}

func trimURLTail(raw string) string {
	raw = strings.TrimSpace(raw)
	for {
		trimmed := strings.TrimRight(raw, ",.!?;:'\"")
		if trimmed != raw {
			raw = trimmed
			continue
		}
		if raw == "" {
			return ""
		}
		closing := raw[len(raw)-1]
		var opening byte
		switch closing {
		case ')':
			opening = '('
		case ']':
			opening = '['
		case '}':
			opening = '{'
		default:
			return raw
		}
		if strings.Count(raw, string(closing)) > strings.Count(raw, string(opening)) {
			raw = raw[:len(raw)-1]
			continue
		}
		return raw
	}
}
