package webpage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// githubRulePattern is kept as a literal so the registered rule and the
	// package-level parser share the same conservative link boundary.
	githubRulePattern  = `(?i)(?:^|[\s(<"'“‘（【《]|https?://(?:www\.)?)github\.com/[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})?/[A-Za-z0-9._-]{1,100}`
	githubDefaultRunes = 260
	maxGitHubCardBytes = 4 << 20

	// cardImageBudget bounds the whole image phase (all candidates and
	// retries) so the text fallback still fits inside the handler timeout.
	cardImageBudget = 12 * time.Second
	// cardImageAttempts is the per-candidate attempt count. GitHub's card CDN
	// answers transient 429/5xx under load, and the repository card must stay an
	// image instead of degrading to a long README dump.
	cardImageAttempts   = 3
	cardImageRetryDelay = 300 * time.Millisecond
)

var (
	githubLinkPattern    = regexp.MustCompile(`(?i)(?:https?://(?:www\.)?)?github\.com/[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})?/[A-Za-z0-9._-]{1,100}`)
	githubOwnerPattern   = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})?$`)
	githubRepoPattern    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	githubImageHosts     = []string{"github.com", "githubassets.com", "githubusercontent.com"}
	githubReservedOwners = map[string]bool{
		"features": true, "topics": true, "trending": true, "explore": true,
		"marketplace": true, "sponsors": true, "collections": true, "events": true,
		"settings": true, "notifications": true, "pulls": true, "issues": true,
		"codespaces": true, "copilot": true, "enterprise": true, "pricing": true,
		"security": true, "solutions": true, "resources": true, "customer-stories": true,
		"about": true, "login": true, "signup": true, "join": true, "search": true,
		"orgs": true, "apps": true,
	}
)

var (
	msgBadGitHubCfg = "GitHub 预览配置无效，已拒绝本次请求。"
	msgGitHubImage  = "GitHub 预览图片无效。"
)

type githubSettings struct {
	settings
	Dedup       time.Duration
	ReplyErrors bool
	IncludeURL  bool
}

func loadGitHubSettings(view sdk.ConfigView) githubSettings {
	result := githubSettings{
		settings: loadSettingsWith(view, 15*time.Second),
		Dedup:    60 * time.Second,
	}
	// The explicit-slice default is 1500 runes, while a compact GitHub card
	// defaults to 260. A present zero is meaningful here: it suppresses the
	// long README section but keeps the repository name and description.
	result.MaxTextRunes = githubDefaultRunes
	if view != nil {
		if raw, ok := view.Get("max_text_runes"); ok {
			var value float64
			if err := json.Unmarshal(raw, &value); err == nil && value >= 0 && value == float64(int(value)) {
				runes := int(value)
				if runes > 20000 {
					runes = 20000
				}
				result.MaxTextRunes = runes
			}
		}
	}
	if seconds := configInt(view, "dedup_seconds", 60); seconds >= 0 {
		if seconds > 600 {
			seconds = 600
		}
		result.Dedup = time.Duration(seconds) * time.Second
	}
	result.ReplyErrors = configBool(view, "reply_errors", false)
	result.IncludeURL = configBool(view, "include_url", false)
	return result
}

type githubTarget struct {
	Owner         string
	Repo          string
	Kind          string // repo, issue or pull
	Number        string
	PageURL       *url.URL
	FallbackImage *url.URL
}

func (t githubTarget) Display() string {
	value := t.Owner + "/" + t.Repo
	if t.Number != "" {
		value += " #" + t.Number
	}
	return value
}

type githubPlugin struct {
	core    pageCore
	limiter *rateLimiter

	// imageBudget overrides cardImageBudget; zero uses the production value and
	// tests shorten it to exercise budget exhaustion without waiting 12s.
	imageBudget time.Duration
}

func NewGitHub(options Options) sdk.Plugin {
	return &githubPlugin{core: newPageCore(options), limiter: newRateLimiter()}
}

func (p *githubPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           GitHubPluginID,
		Version:      Version,
		Priority:     GitHubPriority,
		Description:  "自动解析 GitHub 仓库/Issue/PR 链接并发送预览卡片",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages},
	}
}

func (p *githubPlugin) Register(router sdk.Router) error {
	if err := router.Rule(sdk.Rule{
		ID: "webpage.github.link", Event: "message", Pattern: githubRulePattern,
		Description: "自动发送 GitHub 仓库 OpenGraph 预览卡片",
	}, p.handleMessage); err != nil {
		return err
	}
	// QQ share cards carry their URL in a json segment that the text-only rule
	// pattern cannot see. Accept runs before the rule stage and yields on any
	// explicit command or URL claimed by a higher-priority plugin.
	return router.Accept(p.acceptJSONCard)
}

func (p *githubPlugin) Start(context.Context) error { return nil }

func (p *githubPlugin) Stop(context.Context) error {
	p.core.close()
	return nil
}

func (p *githubPlugin) handleMessage(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil {
		return sdk.Next, nil
	}
	config := loadGitHubSettings(c.Config)
	if !p.core.readyMessages(c, config.settings) {
		return sdk.Next, nil
	}
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(eventText(c.Event)) {
		return sdk.Next, nil
	}
	if config.DomainPolicyErr != nil || config.ProxyConfigErr != nil {
		return p.configFailure(ctx, c, config)
	}
	target, ok := parseGitHubTarget(c.Event)
	if !ok {
		return sdk.Next, nil
	}
	return p.processTarget(ctx, c, config, target)
}

func (p *githubPlugin) acceptJSONCard(ctx context.Context, c *sdk.Context) (sdk.AcceptDecision, error) {
	if c == nil || c.Event == nil {
		return sdk.AcceptNextPlugin, nil
	}
	if !hasJSONSegment(c.Event) {
		return sdk.AcceptNextPlugin, nil
	}
	if text := strings.TrimSpace(eventText(c.Event)); text != "" && c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.AcceptNextPlugin, nil
	}
	config := loadGitHubSettings(c.Config)
	if !p.core.readyMessages(c, config.settings) {
		return sdk.AcceptNextPlugin, nil
	}
	if config.DomainPolicyErr != nil || config.ProxyConfigErr != nil {
		result, err := p.configFailure(ctx, c, config)
		return acceptDecision(result, err)
	}
	for _, candidate := range pluginkit.ExtractJSONCardURLs(c.Event.Message) {
		if c.Commands != nil && c.Commands.ClaimsHigherPriority(candidate.URL) {
			continue
		}
		target, ok := parseGitHubURL(candidate.URL)
		if !ok {
			continue
		}
		result, err := p.processTarget(ctx, c, config, target)
		return acceptDecision(result, err)
	}
	return sdk.AcceptNextPlugin, nil
}

func acceptDecision(result sdk.Result, err error) (sdk.AcceptDecision, error) {
	if err != nil {
		return sdk.AcceptNextPlugin, err
	}
	if result == sdk.Stop {
		return sdk.AcceptReturn, nil
	}
	return sdk.AcceptNextPlugin, nil
}

func (p *githubPlugin) configFailure(ctx context.Context, c *sdk.Context, config githubSettings) (sdk.Result, error) {
	if config.ProxyConfigErr != nil || config.ReplyErrors {
		return p.replyText(ctx, c, msgBadGitHubCfg)
	}
	return sdk.Next, nil
}

func (p *githubPlugin) processTarget(ctx context.Context, c *sdk.Context, config githubSettings, target githubTarget) (sdk.Result, error) {
	policy := p.core.targetPolicy(c, config.settings)
	parsed, err := policy.validate(target.PageURL.String())
	if err != nil {
		return p.failure(ctx, c, config, targetErrorText(err))
	}
	canonical := canonicalURL(parsed)
	now := p.core.now()
	cooldown := rateEntry{key: "cooldown:" + autoCooldownKey(c), window: config.Cooldown}
	dedup := rateEntry{key: "dedup:" + autoDedupKey(c, canonical), window: config.Dedup}
	if !p.limiter.check(now, cooldown, dedup) {
		return sdk.Next, nil
	}
	p.limiter.record(now, cooldown)
	segments, err := p.execute(ctx, c, config, target, parsed)
	if err != nil {
		return p.failure(ctx, c, config, githubErrorText(err))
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

func (p *githubPlugin) execute(ctx context.Context, c *sdk.Context, config githubSettings, target githubTarget, pageURL *url.URL) ([]sdk.Segment, error) {
	policy := p.core.targetPolicy(c, config.settings)
	pageCtx, cancel := context.WithTimeout(ctx, staticTimeout)
	page, err := fetchPage(pageCtx, p.core.httpClient(config.settings), policy, pageURL.String(), staticBodyLimit, true)
	cancel()
	if err != nil {
		return nil, err
	}
	if page.StatusCode >= 400 {
		return nil, &webpageStatusError{statusCode: page.StatusCode}
	}
	if !isHTMLContentType(page.ContentType) {
		return nil, &contentTypeError{contentType: page.ContentType}
	}
	extracted := extractHTML(page.Body, config.MaxTextRunes)

	if imageSegment, ok := p.cardImage(ctx, c, config, pageURL, target, extracted.ImageURL); ok {
		// The OpenGraph card already carries the repository identity and
		// description; a successful image is the whole reply.
		return []sdk.Segment{imageSegment}, nil
	}

	// Only the text fallback needs extraction formatting and the optional URL.
	summary := githubSummaryText(extracted.Text, extracted.Title, extracted.Description, config.MaxTextRunes)
	text := formatGitHubPreview(target, extracted.Description, summary, page.FinalURL, config.IncludeURL)
	return []sdk.Segment{sdk.Text(text)}, nil
}

// cardImage walks every trusted card image candidate until one downloads. The
// page OpenGraph image is preferred; the deterministic repository card is the
// second candidate even when a page-supplied image failed to download.
func (p *githubPlugin) cardImage(ctx context.Context, c *sdk.Context, config githubSettings, pageURL *url.URL, target githubTarget, raw string) (sdk.Segment, bool) {
	candidates := p.cardImageURLs(c, config, pageURL, target, raw)
	if len(candidates) == 0 {
		return sdk.Segment{}, false
	}
	budgetCtx, cancel := context.WithTimeout(ctx, p.cardImageTimeout())
	defer cancel()
	for _, candidate := range candidates {
		if segment, err := p.fetchCardImageWithRetry(budgetCtx, c, config, candidate); err == nil {
			return segment, true
		}
	}
	return sdk.Segment{}, false
}

// cardImageTimeout returns the image-phase budget: all candidates and retries
// share it so the text fallback still fits inside the handler timeout.
func (p *githubPlugin) cardImageTimeout() time.Duration {
	if p.imageBudget > 0 {
		return p.imageBudget
	}
	return cardImageBudget
}

func (p *githubPlugin) cardImageURLs(c *sdk.Context, config githubSettings, pageURL *url.URL, target githubTarget, raw string) []*url.URL {
	policy := p.imagePolicy(c, config)
	candidates := make([]*url.URL, 0, 2)
	if raw = strings.TrimSpace(raw); raw != "" {
		if candidate, err := pageURL.Parse(raw); err == nil {
			if _, validateErr := policy.validate(candidate.String()); validateErr == nil {
				candidates = append(candidates, candidate)
			}
		}
	}
	if target.FallbackImage != nil {
		duplicate := false
		for _, candidate := range candidates {
			if candidate.String() == target.FallbackImage.String() {
				duplicate = true
				break
			}
		}
		if !duplicate {
			candidates = append(candidates, target.FallbackImage)
		}
	}
	return candidates
}

func (p *githubPlugin) fetchCardImageWithRetry(ctx context.Context, c *sdk.Context, config githubSettings, imageURL *url.URL) (sdk.Segment, error) {
	var lastErr error
	for attempt := 0; attempt < cardImageAttempts; attempt++ {
		imageCtx, cancel := context.WithTimeout(ctx, staticTimeout)
		segment, err := p.fetchCardImage(imageCtx, c, config, imageURL)
		cancel()
		if err == nil {
			return segment, nil
		}
		lastErr = err
		if attempt == cardImageAttempts-1 || !retryableCardImageError(err) {
			break
		}
		if !sleepContext(ctx, cardImageRetryDelay<<attempt) {
			break
		}
	}
	return sdk.Segment{}, lastErr
}

// retryableCardImageError keeps policy and size rejections final while
// retrying the transient CDN and transport failures that otherwise turn the
// card into plain text.
func retryableCardImageError(err error) bool {
	var statusErr *webpageStatusError
	if errors.As(err, &statusErr) {
		return statusErr.statusCode == http.StatusTooManyRequests || statusErr.statusCode >= 500
	}
	switch {
	case errors.Is(err, errTargetTooLarge), errors.Is(err, errTargetNotHTML),
		errors.Is(err, errTargetBlocked), errors.Is(err, errTargetInvalid),
		errors.Is(err, errTargetDomainBlocked), errors.Is(err, sdk.ErrWebpageTooLarge),
		errors.Is(err, context.Canceled):
		return false
	}
	return true
}

func sleepContext(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (p *githubPlugin) imagePolicy(c *sdk.Context, config githubSettings) targetPolicy {
	_, blocked := effectiveDomainPolicy(c, config.settings)
	return newTargetPolicy(config.AllowPrivateHosts, p.core.allowed).withDomains(githubImageHosts, blocked)
}

func (p *githubPlugin) fetchCardImage(ctx context.Context, c *sdk.Context, config githubSettings, imageURL *url.URL) (sdk.Segment, error) {
	policy := p.imagePolicy(c, config)
	page, err := fetchPage(ctx, p.core.httpClient(config.settings), policy, imageURL.String(), maxGitHubCardBytes, true)
	if err != nil {
		return sdk.Segment{}, err
	}
	if page.StatusCode != http.StatusOK {
		return sdk.Segment{}, &webpageStatusError{statusCode: page.StatusCode}
	}
	if len(page.Body) == 0 {
		return sdk.Segment{}, errors.New("github preview image is empty")
	}
	return githubImageSegment(page.Body)
}

func (p *githubPlugin) failure(ctx context.Context, c *sdk.Context, config githubSettings, text string) (sdk.Result, error) {
	if !config.ReplyErrors || strings.TrimSpace(text) == "" {
		return sdk.Next, nil
	}
	return p.replyText(ctx, c, text)
}

func (p *githubPlugin) replyText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	return p.reply(ctx, c, sdk.Text(text))
}

func (p *githubPlugin) reply(ctx context.Context, c *sdk.Context, segments ...sdk.Segment) (sdk.Result, error) {
	_, err := c.Reply(ctx, segments...)
	return sdk.Stop, err
}

func parseGitHubTarget(event *sdk.Event) (githubTarget, bool) {
	text := eventText(event)
	if text == "" {
		return githubTarget{}, false
	}
	location := githubLinkPattern.FindStringIndex(text)
	if location == nil || !githubPrefixAllowed(text, location[0]) {
		return githubTarget{}, false
	}
	raw := githubTokenAt(text, location[0])
	if raw == "" {
		return githubTarget{}, false
	}
	return parseGitHubURL(raw)
}

func parseGitHubURL(raw string) (githubTarget, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return githubTarget{}, false
	}
	lowerRaw := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(lowerRaw, "github.com/"):
		raw = "https://" + raw
	case strings.HasPrefix(lowerRaw, "www.github.com/"):
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.User != nil || parsed.Hostname() == "" {
		return githubTarget{}, false
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
	default:
		return githubTarget{}, false
	}
	if parsed.Port() != "" {
		return githubTarget{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "www.github.com" {
		host = "github.com"
	}
	if host != "github.com" {
		return githubTarget{}, false
	}
	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(segments) < 2 {
		return githubTarget{}, false
	}
	owner := segments[0]
	repo := strings.TrimSuffix(segments[1], ".git")
	if githubReservedOwners[strings.ToLower(owner)] {
		return githubTarget{}, false
	}
	if !githubOwnerPattern.MatchString(owner) || !githubRepoPattern.MatchString(repo) || repo == "." || repo == ".." {
		return githubTarget{}, false
	}
	kind := "repo"
	number := ""
	if len(segments) >= 4 && (segments[2] == "issues" || segments[2] == "pull") && isGitHubNumber(segments[3]) {
		kind = segments[2]
		if kind == "issues" {
			kind = "issue"
		}
		number = segments[3]
	}
	pathSegments := append([]string(nil), segments...)
	pathSegments[1] = repo
	pagePath := "/" + strings.Join(pathSegments, "/")
	pageURL := *parsed
	pageURL.Host = "github.com"
	pageURL.Path = pagePath
	pageURL.RawPath = ""
	pageURL.Fragment = ""
	pageURL.RawFragment = ""
	fallback := githubOpenGraphURL(owner, repo, kind, number)
	return githubTarget{
		Owner: owner, Repo: repo, Kind: kind, Number: number,
		PageURL: &pageURL, FallbackImage: fallback,
	}, true
}

func githubOpenGraphURL(owner, repo, kind, number string) *url.URL {
	path := "/otonashi/" + owner + "/" + repo
	switch kind {
	case "issue":
		path += "/issues/" + number
	case "pull":
		path += "/pull/" + number
	}
	return &url.URL{Scheme: "https", Host: "opengraph.githubassets.com", Path: path}
}

func githubPrefixAllowed(text string, start int) bool {
	if start <= 0 {
		return true
	}
	lower := strings.ToLower(text[start:])
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(text[:start])
	return unicode.IsSpace(r) || strings.ContainsRune(`(<"'“‘（【《`, r)
}

func githubTokenAt(text string, start int) string {
	end := len(text)
	for index := start; index < len(text); {
		r, size := utf8.DecodeRuneInString(text[index:])
		if unicode.IsSpace(r) || isURLBoundary(r) {
			end = index
			break
		}
		index += size
	}
	return strings.TrimSpace(trimURLTail(text[start:end]))
}

func isGitHubNumber(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	number, err := strconv.Atoi(value)
	return err == nil && number > 0
}

func githubSummaryText(raw, title, description string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	text := strings.TrimSpace(raw)
	text = strings.ReplaceAll(text, "Skip to content", "")
	text = trimGitHubPrefix(text, title)
	text = trimGitHubPrefix(text, description)
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || githubNoiseLine(line) {
			continue
		}
		kept = append(kept, line)
	}
	text = strings.Join(kept, "\n")
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	truncated := false
	text, truncated = truncateRunes(text, maxRunes)
	if truncated {
		text += "…"
	}
	return text
}

func trimGitHubPrefix(text, prefix string) string {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return text
	}
	if strings.HasPrefix(strings.ToLower(text), strings.ToLower(prefix)) {
		return strings.TrimLeft(strings.TrimSpace(text[len(prefix):]), " :-")
	}
	return text
}

func githubNoiseLine(line string) bool {
	lower := strings.ToLower(strings.TrimSpace(line))
	for _, prefix := range []string{
		"skip to content", "navigation menu", "toggle navigation", "sign in", "sign up",
		"search or jump to", "provide feedback", "saved searches", "use saved searches",
		"you signed in with another tab or window", "reload to refresh your session",
		"you signed out in another tab or window", "you switched accounts",
		"dismiss alert", "footer", "terms", "privacy", "security", "status", "docs",
		"contact github", "pricing", "api", "training", "blog", "about",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func formatGitHubPreview(target githubTarget, description, summary, finalURL string, includeURL bool) string {
	var builder strings.Builder
	builder.WriteString("GitHub：")
	builder.WriteString(target.Display())
	if description = strings.TrimSpace(description); description != "" {
		builder.WriteString("\n简介：")
		builder.WriteString(description)
	}
	if summary = strings.TrimSpace(summary); summary != "" {
		builder.WriteString("\n摘要：\n")
		builder.WriteString(summary)
	}
	if includeURL {
		link := strings.TrimSpace(finalURL)
		if link == "" {
			link = target.PageURL.String()
		}
		builder.WriteString("\n链接：")
		builder.WriteString(link)
	}
	return builder.String()
}

func githubImageSegment(data []byte) (sdk.Segment, error) {
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		if err == nil {
			err = errors.New("github preview image has invalid dimensions")
		}
		return sdk.Segment{}, err
	}
	switch format {
	case "png", "gif":
		return sdk.ImagePNG(data), nil
	case "jpeg":
		return sdk.ImageJPEG(data), nil
	default:
		return sdk.Segment{}, fmt.Errorf("github preview image format %q is unsupported", format)
	}
}

func githubErrorText(err error) string {
	var statusErr *webpageStatusError
	var contentTypeErr *contentTypeError
	switch {
	case errors.As(err, &statusErr):
		return fmt.Sprintf("GitHub 返回 HTTP %d %s，未发送预览卡片。", statusErr.statusCode, http.StatusText(statusErr.statusCode))
	case errors.As(err, &contentTypeErr):
		return fmt.Sprintf("GitHub 返回的不是 HTML 页面（Content-Type: %s），未发送预览卡片。", contentTypeLabel(contentTypeErr.contentType))
	case errors.Is(err, errTargetDomainBlocked), errors.Is(err, errTargetBlocked), errors.Is(err, errTargetInvalid):
		return targetErrorText(err)
	case errors.Is(err, errTargetTooLarge), errors.Is(err, errTargetNotHTML):
		return msgGitHubImage
	default:
		return "GitHub 预览获取失败，请稍后重试。"
	}
}
