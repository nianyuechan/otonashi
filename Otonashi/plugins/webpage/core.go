package webpage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const staticTimeout = 8 * time.Second

var (
	errTargetNotHTML    = errors.New("webpage target is not HTML")
	errTargetSPAHint    = errors.New("webpage target looks like a single-page application")
	errScreenshotEmpty  = errors.New("webpage screenshot is empty")
	errScreenshotBroken = errors.New("webpage screenshot is not a valid PNG/JPEG")
)

type contentTypeError struct {
	contentType string
}

func (e *contentTypeError) Error() string {
	return fmt.Sprintf("webpage target content type is %s", contentTypeLabel(e.contentType))
}

func (e *contentTypeError) Unwrap() error { return errTargetNotHTML }

// pageCore is the shared static HTTP, browser and policy core used by both the
// explicit webpage commands and the passive webpage.auto slice. Each plugin
// slice owns one instance so stopping or reloading one cannot affect the other.
type pageCore struct {
	now         func() time.Time
	allowed     []int
	clientOpen  *http.Client
	clientLocal *http.Client
	testClient  *http.Client

	proxyMu      sync.Mutex
	proxyClients map[string]*http.Client
}

func newPageCore(options Options) pageCore {
	now := options.Now
	if now == nil {
		now = time.Now
	}
	allowed := append([]int(nil), options.AllowedPorts...)
	return pageCore{
		now:          now,
		allowed:      allowed,
		clientOpen:   newSafeHTTPClient(newTargetPolicy(false, allowed)),
		clientLocal:  newSafeHTTPClient(newTargetPolicy(true, allowed)),
		testClient:   options.HTTPClient,
		proxyClients: make(map[string]*http.Client),
	}
}

func (p *pageCore) close() {
	if p.testClient != nil {
		p.testClient.CloseIdleConnections()
	}
	if p.clientOpen != nil {
		p.clientOpen.CloseIdleConnections()
	}
	if p.clientLocal != nil {
		p.clientLocal.CloseIdleConnections()
	}
	p.proxyMu.Lock()
	for _, client := range p.proxyClients {
		client.CloseIdleConnections()
	}
	p.proxyClients = nil
	p.proxyMu.Unlock()
}

func (p *pageCore) ready(c *sdk.Context, config settings) bool {
	return p.readyMessages(c, config) && c.Webpage != nil
}

// readyMessages is the narrow gate for slices that only need message sending.
// The GitHub preview never calls the browser, so it must remain usable when
// go-render or CapabilityWebpage is absent.
func (p *pageCore) readyMessages(c *sdk.Context, config settings) bool {
	if c == nil || c.Event == nil || c.Sender == nil {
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

func (p *pageCore) httpClient(config settings) *http.Client {
	if p.testClient != nil {
		return p.testClient
	}
	if config.ProxyURL != nil {
		return p.proxyClient(config.ProxyURL)
	}
	if config.AllowPrivateHosts {
		return p.clientLocal
	}
	return p.clientOpen
}

func (p *pageCore) proxyClient(proxyURL *url.URL) *http.Client {
	key := proxyURL.String()
	p.proxyMu.Lock()
	defer p.proxyMu.Unlock()
	if p.proxyClients == nil {
		p.proxyClients = make(map[string]*http.Client)
	}
	if client, ok := p.proxyClients[key]; ok {
		return client
	}
	client := newProxyHTTPClient(proxyURL)
	p.proxyClients[key] = client
	return client
}

func (p *pageCore) targetPolicy(c *sdk.Context, config settings) targetPolicy {
	allowed, blocked := effectiveDomainPolicy(c, config)
	return newTargetPolicy(config.AllowPrivateHosts, p.allowed).withDomains(allowed, blocked)
}

// inspect runs the browser path. Both entry validation and the final URL /
// redirect chain are checked against the plugin-side domain policy; go-render
// independently repeats the same policy for the main document.
func (p *pageCore) inspect(ctx context.Context, c *sdk.Context, config settings, raw string, mode sdk.WebpageMode, imageFormat string, imageQuality int) (sdk.WebpageResult, error) {
	policy := p.targetPolicy(c, config)
	parsed, err := policy.validate(raw)
	if err != nil {
		return sdk.WebpageResult{}, err
	}
	allowed, blocked := effectiveDomainPolicy(c, config)
	waitUntil := sdk.WebpageWaitLoad
	if mode == sdk.WebpageModeExtract {
		waitUntil = sdk.WebpageWaitDOMContentLoaded
	}
	result, err := c.Webpage.Inspect(ctx, sdk.WebpageRequest{
		URL: parsed.String(), Mode: mode,
		Options: sdk.WebpageOptions{
			Width: 1280, Height: 900, Timeout: config.ScreenshotTimeout,
			WaitUntil: waitUntil, MaxTextRunes: config.MaxTextRunes,
			ImageFormat: imageFormat, ImageQuality: imageQuality,
			AllowedDomains: allowed, BlockedDomains: blocked,
		},
	})
	if err != nil {
		return sdk.WebpageResult{}, err
	}
	if err := policy.validateResultDomains(result.FinalURL, result.Redirects); err != nil {
		return sdk.WebpageResult{}, err
	}
	return result, nil
}

// staticResult performs the static 2 MiB fetch, HTML extraction, SPA detection
// and per-hop redirect validation. Callers decide whether a non-2xx status is a
// failure; the result is returned intact so both slices can make that choice.
func (p *pageCore) staticResult(ctx context.Context, c *sdk.Context, config settings, raw string) (sdk.WebpageResult, error) {
	policy := p.targetPolicy(c, config)
	parsed, err := policy.validate(raw)
	if err != nil {
		return sdk.WebpageResult{}, err
	}
	page, err := fetchPage(ctx, p.httpClient(config), policy, parsed.String(), staticBodyLimit, true)
	if err != nil {
		return sdk.WebpageResult{}, err
	}
	result := sdk.WebpageResult{
		URL: parsed.String(), FinalURL: page.FinalURL, StatusCode: page.StatusCode,
	}
	if !isHTMLContentType(page.ContentType) {
		return result, &contentTypeError{contentType: page.ContentType}
	}
	extracted := extractHTML(page.Body, config.MaxTextRunes)
	result.Title = extracted.Title
	result.Description = extracted.Description
	result.Keywords = extracted.Keywords
	result.Text = extracted.Text
	result.TextTruncated = extracted.Truncated
	if extracted.SPAHint {
		return result, errTargetSPAHint
	}
	return result, nil
}

// extract is the shared "static first, browser fallback" text pipeline used by
// both #解析网页 and webpage.auto. It returns the static result intact (including
// non-2xx status) so each caller can choose its own reply policy.
func (p *pageCore) extract(ctx context.Context, c *sdk.Context, config settings, raw string, alwaysBrowser bool) (sdk.WebpageResult, error) {
	if !alwaysBrowser {
		staticCtx, cancel := context.WithTimeout(ctx, staticTimeout)
		result, err := p.staticResult(staticCtx, c, config, raw)
		cancel()
		if err == nil {
			return result, nil
		}
		if !browserFallback(err) {
			return result, err
		}
	}
	return p.inspect(ctx, c, config, raw, sdk.WebpageModeExtract, "", 0)
}

func browserFallback(err error) bool {
	switch {
	case errors.Is(err, errTargetSPAHint):
		return true
	case errors.Is(err, errTargetTooLarge), errors.Is(err, errTargetNotHTML),
		errors.Is(err, errTargetBlocked), errors.Is(err, errTargetInvalid),
		errors.Is(err, errTargetDomainBlocked):
		return false
	default:
		return true
	}
}

func screenshotDimensions(data []byte) (int, int, string, error) {
	if len(data) == 0 {
		return 0, 0, "", errScreenshotEmpty
	}
	if len(data) > sdk.MaxRenderImageBytes {
		return 0, 0, "", errTargetTooLarge
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0, "", errScreenshotBroken
	}
	if format != "png" && format != "jpeg" {
		return 0, 0, "", errScreenshotBroken
	}
	return config.Width, config.Height, format, nil
}

func screenshotSegment(data []byte, format string) sdk.Segment {
	if format == "jpeg" {
		return sdk.ImageJPEG(data)
	}
	return sdk.ImagePNG(data)
}

func formatScreenshot(result sdk.WebpageResult, width, height int) string {
	return fmt.Sprintf("网页截图：%s\n%s\nHTTP %d · %d×%d",
		pageTitle(result.Title, result.FinalURL, result.URL),
		pageLink(result.FinalURL, result.URL), result.StatusCode, width, height,
	)
}

func screenshotErrorText(err error) string {
	switch {
	case errors.Is(err, errScreenshotEmpty):
		return "网页截图返回为空，请稍后重试。"
	case errors.Is(err, errTargetTooLarge):
		return fmt.Sprintf("网页截图超过 %d MiB，已取消发送。", sdk.MaxRenderImageBytes>>20)
	case errors.Is(err, errScreenshotBroken):
		return "网页截图不是有效的 PNG/JPEG，已取消发送。"
	default:
		return "网页截图无效，已取消发送。"
	}
}
