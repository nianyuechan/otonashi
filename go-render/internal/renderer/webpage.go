package renderer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	cdpage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

const maxWebpageScreenshotBytes = 8 << 20

var errWebpageServiceClosed = errors.New("webpage service is stopped")

// WebpageExecutor is the browser-level webpage inspection surface. The
// service owns queueing and lifecycle; tests inject a fake executor.
type WebpageExecutor interface {
	Inspect(ctx context.Context, req api.WebpageRequest) (api.WebpageResponse, error)
	Done() <-chan struct{}
	Close() error
}

type WebpageBrowserConfig struct {
	ChromiumPath string
	Policy       NetworkPolicy
	StartTimeout time.Duration
	AllowNetwork bool
}

type WebpageFactory func(ctx context.Context, cfg WebpageBrowserConfig) (WebpageExecutor, error)

// WebpageServiceConfig is the deployment-facing policy for the independent
// page pool. It deliberately has no "allow private hosts" switch: only tests
// may set AllowPrivateForTests.
type WebpageServiceConfig struct {
	ChromiumPath         string
	Concurrency          int
	QueueSize            int
	MaxTimeout           time.Duration
	StartTimeout         time.Duration
	AllowedPorts         []int
	AllowPrivateForTests bool
	UpstreamProxy        string
	// Logger receives panic diagnostics from the webpage workers. Nil falls
	// back to slog.Default().
	Logger *slog.Logger
}

type webpageJob struct {
	ctx  context.Context
	req  api.WebpageRequest
	done chan webpageResult
}

type webpageResult struct {
	response api.WebpageResponse
	err      error
}

// WebpageService is a bounded, independent worker pool. It never shares the
// card-render Service's browser, queue, or readiness signal.
type WebpageService struct {
	config  WebpageServiceConfig
	limits  api.WebpageLimits
	policy  NetworkPolicy
	factory WebpageFactory

	ctx    context.Context
	cancel context.CancelFunc

	startOnce sync.Once
	closeOnce sync.Once
	startErr  error
	configErr error
	ready     atomic.Bool
	closed    atomic.Bool
	jobs      chan webpageJob
	workers   sync.WaitGroup

	browserMu         sync.Mutex
	rebuildMu         sync.Mutex
	browser           WebpageExecutor
	browserGeneration uint64
	closeErr          error
}

func NewWebpageService(parent context.Context, config WebpageServiceConfig) *WebpageService {
	return newWebpageService(parent, config, nil)
}

func newWebpageService(parent context.Context, config WebpageServiceConfig, factory WebpageFactory) *WebpageService {
	if parent == nil {
		parent = context.Background()
	}
	if config.Concurrency <= 0 {
		config.Concurrency = 1
	}
	if config.QueueSize <= 0 {
		config.QueueSize = 8
	}
	if config.StartTimeout <= 0 {
		config.StartTimeout = 30 * time.Second
	}
	if config.Logger == nil {
		config.Logger = slog.Default()
	}
	allowed := make(map[int]bool, len(config.AllowedPorts))
	for _, port := range config.AllowedPorts {
		if port > 0 && port <= 65535 {
			allowed[port] = true
		}
	}
	if len(allowed) == 0 {
		allowed[80] = true
		allowed[443] = true
	}
	upstreamProxy, proxyErr := ParseUpstreamProxy(config.UpstreamProxy)
	ctx, cancel := context.WithCancel(parent)
	service := &WebpageService{
		config:    config,
		limits:    api.WebpageLimits{MaxTimeout: config.MaxTimeout, AllowedPorts: allowed},
		policy:    NetworkPolicy{AllowedPorts: allowed, AllowPrivateHost: config.AllowPrivateForTests, UpstreamProxy: upstreamProxy},
		ctx:       ctx,
		cancel:    cancel,
		jobs:      make(chan webpageJob, config.QueueSize),
		configErr: proxyErr,
	}
	service.factory = factory
	if service.factory == nil {
		service.factory = func(ctx context.Context, cfg WebpageBrowserConfig) (WebpageExecutor, error) {
			return newChromedpWebpageBrowser(ctx, cfg)
		}
	}
	return service
}

func (s *WebpageService) Start() error {
	s.startOnce.Do(func() {
		if s.configErr != nil {
			s.startErr = fmt.Errorf("invalid webpage upstream proxy: %w", s.configErr)
			return
		}
		if _, _, err := s.ensureBrowser(); err != nil {
			s.startErr = fmt.Errorf("start webpage browser: %w", err)
			return
		}
		for index := 0; index < s.config.Concurrency; index++ {
			s.workers.Add(1)
			go s.worker()
		}
		s.ready.Store(true)
	})
	return s.startErr
}

func (s *WebpageService) browserConfig() WebpageBrowserConfig {
	return WebpageBrowserConfig{
		ChromiumPath: s.config.ChromiumPath,
		Policy:       s.policy,
		StartTimeout: s.config.StartTimeout,
	}
}

// currentBrowser returns a live executor. A worker that observes a closed
// Done channel falls through to ensureBrowser, which serializes recovery.
func (s *WebpageService) currentBrowser() (WebpageExecutor, uint64, bool) {
	if s.closed.Load() {
		return nil, 0, false
	}
	s.browserMu.Lock()
	defer s.browserMu.Unlock()
	browser := s.browser
	if browser == nil || done(browser.Done()) {
		return nil, s.browserGeneration, false
	}
	return browser, s.browserGeneration, true
}

// ensureBrowser recreates the webpage Chromium only when the current instance
// is absent or has exited. Concurrent workers that see the same dead instance
// serialize on rebuildMu, so only the first one starts a replacement.
func (s *WebpageService) ensureBrowser() (WebpageExecutor, uint64, error) {
	if browser, generation, ok := s.currentBrowser(); ok {
		return browser, generation, nil
	}

	s.rebuildMu.Lock()
	defer s.rebuildMu.Unlock()

	// Another worker may have completed recovery while this one waited.
	if browser, generation, ok := s.currentBrowser(); ok {
		return browser, generation, nil
	}
	if s.closed.Load() {
		return nil, 0, errWebpageServiceClosed
	}

	s.browserMu.Lock()
	old := s.browser
	s.browser = nil
	s.browserMu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	if err := s.ctx.Err(); err != nil {
		return nil, 0, err
	}

	started, err := s.factory(s.ctx, s.browserConfig())
	if err != nil {
		return nil, 0, err
	}
	if s.closed.Load() {
		_ = started.Close()
		return nil, 0, errWebpageServiceClosed
	}

	s.browserMu.Lock()
	if s.closed.Load() {
		s.browserMu.Unlock()
		_ = started.Close()
		return nil, 0, errWebpageServiceClosed
	}
	s.browser = started
	s.browserGeneration++
	generation := s.browserGeneration
	s.browserMu.Unlock()
	return started, generation, nil
}

// invalidateBrowser discards the exact generation that failed, never a newer
// replacement that another worker may already have installed.
func (s *WebpageService) invalidateBrowser(generation uint64) {
	s.rebuildMu.Lock()
	defer s.rebuildMu.Unlock()

	s.browserMu.Lock()
	if generation != s.browserGeneration {
		s.browserMu.Unlock()
		return
	}
	old := s.browser
	s.browser = nil
	s.browserMu.Unlock()
	if old != nil {
		_ = old.Close()
	}
}

func (s *WebpageService) closeBrowser() error {
	s.rebuildMu.Lock()
	defer s.rebuildMu.Unlock()

	s.browserMu.Lock()
	browser := s.browser
	s.browser = nil
	s.browserMu.Unlock()
	if browser == nil {
		return nil
	}
	return browser.Close()
}

func (s *WebpageService) Done() <-chan struct{} { return s.ctx.Done() }

// WebpageReady samples the existing pool without launching a browser.
func (s *WebpageService) WebpageReady() bool {
	_, _, alive := s.currentBrowser()
	return s.ready.Load() && s.ctx.Err() == nil && alive
}

func (s *WebpageService) Inspect(ctx context.Context, request api.WebpageRequest) (api.WebpageResponse, error) {
	// A nil receiver happens when -allow-webpage is off: main passes a typed-nil
	// *WebpageService into the httpapi.WebpageRenderer interface, so the handler's
	// own nil check cannot see it. Report "disabled" instead of panicking on s.limits.
	if s == nil {
		return api.WebpageResponse{}, &api.Error{Code: api.CodeWebpageDisabled, Message: "webpage inspection is disabled; start go-render with -allow-webpage"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := request.Validate(s.limits); err != nil {
		return api.WebpageResponse{}, err
	}
	if webpageDomainDenied(request.URL, request.Options.AllowedDomains, request.Options.BlockedDomains) {
		return api.WebpageResponse{}, webpageDomainBlockedError()
	}
	if _, err := s.policy.ValidateURL(request.URL); err != nil {
		if errors.Is(err, errSSRFBlockedAddress) || errors.Is(err, errSSRFBlockedPort) {
			return api.WebpageResponse{}, &api.Error{Code: api.CodeWebpageBlocked, Message: "webpage target is blocked by the SSRF policy"}
		}
		return api.WebpageResponse{}, &api.Error{Code: api.CodeInvalidArgument, Message: "webpage target is invalid"}
	}
	if !s.ready.Load() || s.ctx.Err() != nil {
		return api.WebpageResponse{}, webpageServiceError(errors.New("webpage service is not started"))
	}
	job := webpageJob{ctx: ctx, req: request, done: make(chan webpageResult, 1)}
	select {
	case s.jobs <- job:
	case <-ctx.Done():
		return api.WebpageResponse{}, webpageServiceError(ctx.Err())
	case <-s.ctx.Done():
		return api.WebpageResponse{}, webpageServiceError(errors.New("webpage service is stopped"))
	default:
		return api.WebpageResponse{}, &api.Error{Code: api.CodeQueueFull, Message: "webpage queue is full"}
	}
	select {
	case result := <-job.done:
		return result.response, result.err
	case <-ctx.Done():
		return api.WebpageResponse{}, webpageServiceError(ctx.Err())
	case <-s.ctx.Done():
		return api.WebpageResponse{}, webpageServiceError(errors.New("webpage service is stopped"))
	}
}

func (s *WebpageService) worker() {
	defer s.workers.Done()
	for {
		select {
		case <-s.ctx.Done():
			return
		case job := <-s.jobs:
			if job.ctx.Err() != nil {
				job.done <- webpageResult{err: webpageServiceError(job.ctx.Err())}
				continue
			}
			browser, generation, err := s.ensureBrowser()
			if err != nil {
				job.done <- webpageResult{err: webpageServiceError(err)}
				continue
			}
			if job.ctx.Err() != nil {
				job.done <- webpageResult{err: webpageServiceError(job.ctx.Err())}
				continue
			}
			timeout := time.Duration(job.req.Options.TimeoutMS) * time.Millisecond
			jobCtx, cancelJob := context.WithCancel(job.ctx)
			stopOnServiceClose := context.AfterFunc(s.ctx, cancelJob)
			runCtx, cancel := context.WithTimeout(jobCtx, timeout)
			response, err := inspectWebpageSafe(s.config.Logger, browser, runCtx, job.req)
			cancel()
			stopOnServiceClose()
			cancelJob()
			if done(browser.Done()) {
				s.invalidateBrowser(generation)
			}
			if err == nil && len(response.Screenshot) > maxWebpageScreenshotBytes {
				err = &api.Error{Code: api.CodeWebpageTooLarge, Message: "screenshot exceeds 8 MiB"}
				response.Screenshot = nil
			}
			var apiErr *api.Error
			if err != nil && !errors.As(err, &apiErr) {
				err = webpageServiceError(err)
			}
			job.done <- webpageResult{response: response, err: err}
		}
	}
}

// inspectWebpageSafe runs one browser inspection with a recover guard: a
// panic inside the shared executor must fail that single request instead of
// tearing down the whole go-render process. The log carries the stack; the
// returned api.Error stays generic for the HTTP layer to log and sanitize.
func inspectWebpageSafe(logger *slog.Logger, browser WebpageExecutor, ctx context.Context, req api.WebpageRequest) (response api.WebpageResponse, err error) {
	defer func() {
		if r := recover(); r != nil {
			if logger != nil {
				logger.Error("webpage inspection panicked", "panic", r, "stack", string(debug.Stack()))
			}
			response = api.WebpageResponse{}
			err = &api.Error{Code: api.CodeInternal, Message: fmt.Sprintf("webpage inspection panicked: %v", r)}
		}
	}()
	return browser.Inspect(ctx, req)
}

// CloseContext stops accepting work, cancels in-flight inspections and waits
// for workers up to ctx. If workers do not finish before ctx expires it force
// closes the browser and returns ctx.Err() instead of blocking forever
// (ADR 0013 §3.3).
func (s *WebpageService) CloseContext(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
	}
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		s.ready.Store(false)
		s.cancel()
		workersDone := make(chan struct{})
		go func() {
			s.workers.Wait()
			close(workersDone)
		}()
		select {
		case <-workersDone:
			s.closeErr = s.closeBrowser()
		default:
			select {
			case <-workersDone:
				s.closeErr = s.closeBrowser()
			case <-ctx.Done():
				_ = s.closeBrowser()
				s.closeErr = ctx.Err()
			}
		}
	})
	return s.closeErr
}

// Close keeps the historical signature and applies a bounded 10 second budget.
func (s *WebpageService) Close() error {
	if s == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.CloseContext(ctx)
}

func webpageServiceError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &api.Error{Code: api.CodeTimeout, Message: "webpage request timed out"}
	}
	if errors.Is(err, context.Canceled) {
		return &api.Error{Code: api.CodeUnavailable, Message: "webpage request was canceled"}
	}
	return &api.Error{Code: api.CodeUnavailable, Message: err.Error()}
}

type webpageBrowser struct {
	ctx         context.Context
	allocCancel context.CancelFunc
	proxy       *ssrfProxy
	policy      NetworkPolicy
}

func newChromedpWebpageBrowser(parent context.Context, config WebpageBrowserConfig) (WebpageExecutor, error) {
	proxy, err := newSSRFProxy(config.Policy)
	if err != nil {
		return nil, fmt.Errorf("start webpage ssrf proxy: %w", err)
	}
	opts := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	opts = append(opts,
		chromedp.ExecPath(config.ChromiumPath),
		chromedp.DisableGPU,
		chromedp.ProxyServer(proxy.proxyURL()),
		chromedp.Flag("proxy-bypass-list", "<-loopback>"),
	)
	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), opts...)
	browserCtx, browserCancel := chromedp.NewContext(allocCtx)
	startCtx, startCancel := context.WithTimeout(parent, config.StartTimeout)
	defer startCancel()
	if err := initializeTarget(startCtx, browserCtx); err != nil {
		browserCancel()
		allocCancel()
		_ = proxy.Close()
		return nil, err
	}
	return &webpageBrowser{ctx: browserCtx, allocCancel: allocCancel, proxy: proxy, policy: config.Policy}, nil
}

func (b *webpageBrowser) Done() <-chan struct{} { return b.ctx.Done() }

func (b *webpageBrowser) Close() error {
	if b == nil {
		return nil
	}
	var err error
	if b.ctx != nil && b.ctx.Err() == nil {
		// Cancel must be driven from the browser's own context; a detached
		// context cannot resolve the *chromedp.Context and always fails with
		// chromedp.ErrInvalidContext (ADR 0013 §3.3).
		ctx, cancel := context.WithTimeout(b.ctx, 5*time.Second)
		err = chromedp.Cancel(ctx)
		cancel()
	}
	if b.allocCancel != nil {
		b.allocCancel()
	}
	if b.proxy != nil {
		if proxyErr := b.proxy.Close(); err == nil {
			err = proxyErr
		}
	}
	return err
}

type webpagePageInfo struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Keywords    string `json:"keywords"`
	Text        string `json:"text"`
	Truncated   bool   `json:"truncated"`
}

const webpageExtractExpression = `(() => {
  const trim = (value) => (value || '').replace(/\s+/g, ' ').trim();
  const meta = (name) => {
    const target = (name || '').toLowerCase();
    for (const element of document.querySelectorAll('meta')) {
      const key = (element.getAttribute('name') || element.getAttribute('property') || '').toLowerCase();
      if (key !== target) continue;
      const content = element.getAttribute('content');
      if (content) return trim(content);
    }
    return '';
  };
  const rawTags = new Set(['SCRIPT', 'STYLE', 'NOSCRIPT', 'TEMPLATE', 'SVG', 'TEXTAREA', 'CANVAS', 'HEAD']);
  const chromeTags = new Set(['HEADER', 'NAV', 'FOOTER', 'ASIDE', 'FORM', 'MENU', 'DIALOG']);
  const chromeRoles = new Set(['navigation', 'banner', 'contentinfo', 'search', 'menu', 'menubar', 'complementary']);
  const blockTags = new Set(['P', 'DIV', 'LI', 'H1', 'H2', 'H3', 'H4', 'H5', 'H6', 'TR', 'SECTION', 'ARTICLE', 'BLOCKQUOTE', 'PRE', 'DT', 'DD']);
  const normalize = (value) => (value || '').replace(/\r/g, '').replace(/\u00a0/g, ' ').replace(/[ \t\f\v]+/g, ' ').replace(/\n[ \t\n]*\n+/g, '\n\n').trim();
  const shouldSkip = (element, skipChrome) => {
    if (!element || element.nodeType !== 1) return false;
    const tag = element.tagName;
    if (rawTags.has(tag)) return true;
    if (element.hidden || (element.getAttribute('aria-hidden') || '').toLowerCase() === 'true') return true;
    if (skipChrome) {
      if (chromeTags.has(tag)) return true;
      for (const token of (element.getAttribute('role') || '').toLowerCase().split(/\s+/)) {
        if (chromeRoles.has(token)) return true;
      }
      for (const token of (element.getAttribute('class') || '').toLowerCase().split(/\s+/)) {
        if (token === 'sr-only' || token === 'visually-hidden') return true;
      }
    }
    const style = window.getComputedStyle(element);
    return style.display === 'none' || style.visibility === 'hidden';
  };
  const collect = (root, skipChrome) => {
    if (!root || hiddenInTree(root, skipChrome)) return '';
    const parts = [];
    const walk = (node) => {
      if (node.nodeType === 3) { parts.push(node.nodeValue || ''); return; }
      if (node.nodeType !== 1) return;
      if (shouldSkip(node, skipChrome)) return;
      const tag = node.tagName;
      if (tag === 'BR') { parts.push('\n'); return; }
      for (const child of node.childNodes) walk(child);
      if (blockTags.has(tag)) parts.push('\n');
    };
    walk(root);
    return normalize(parts.join(''));
  };
  const hiddenInTree = (element, skipChrome) => {
    for (let current = element; current && current.nodeType === 1; current = current.parentElement) {
      if (shouldSkip(current, skipChrome)) return true;
    }
    return false;
  };
  const count = (value) => Array.from(value).length;
  const body = document.body;
  const root = body || document.documentElement;
  let articleText = '';
  if (root) {
    for (const article of root.querySelectorAll('article')) {
      const candidate = collect(article, true);
      if (count(candidate) > count(articleText)) articleText = candidate;
    }
  }
  const mainElement = root ? root.querySelector('main') : null;
  const mainText = mainElement ? collect(mainElement, true) : '';
  const bodyChromeText = body ? collect(body, true) : (root ? collect(root, true) : '');
  const bodyPlainText = body ? collect(body, false) : (root ? collect(root, false) : '');
  let text = '';
  if (count(articleText) >= 80) text = articleText;
  else if (count(mainText) >= 40) text = mainText;
  else if (count(bodyChromeText) >= 40) text = bodyChromeText;
  else if (bodyPlainText) text = bodyPlainText;
  else if (body) text = normalize(body.innerText || '');
  else text = normalize(root ? root.innerText || '' : '');
  const runes = Array.from(text);
  const truncated = runes.length > MAX_TEXT_RUNES;
  if (truncated) { text = runes.slice(0, MAX_TEXT_RUNES).join(''); }
  return {
    title: trim(document.title),
    description: meta('description') || meta('og:description'),
    keywords: meta('keywords'),
    text: text,
    truncated: truncated
  };
})()`

type webpageProbe struct {
	mu            sync.Mutex
	frameID       cdp.FrameID
	status        int
	finalURL      string
	contentType   string
	redirects     []string
	blocked       bool
	domainBlocked bool
	network       *networkTracker
}

func newWebpageProbe(frameID cdp.FrameID, initialURL string) *webpageProbe {
	return &webpageProbe{frameID: frameID, redirects: []string{initialURL}, network: newNetworkTracker()}
}

func (p *webpageProbe) recordRequest(event *network.EventRequestWillBeSent) {
	if event == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if event.RedirectResponse != nil && event.FrameID == p.frameID && event.Type == network.ResourceTypeDocument {
		next := ""
		if event.Request != nil {
			next = event.Request.URL
		}
		if next == "" {
			next = event.RedirectResponse.URL
		}
		if len(p.redirects) == 0 || p.redirects[len(p.redirects)-1] != next {
			p.redirects = append(p.redirects, next)
		}
	}
}

func (p *webpageProbe) recordResponse(event *network.EventResponseReceived) {
	if event == nil || event.Response == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if event.FrameID == p.frameID && event.Type == network.ResourceTypeDocument {
		p.status = int(event.Response.Status)
		p.finalURL = event.Response.URL
		p.contentType = webpageResponseContentType(event.Response)
		if event.Response.Headers != nil {
			if _, ok := event.Response.Headers["X-Otonashi-SSRF-Blocked"]; ok {
				p.blocked = true
			}
		}
	}
}

func webpageResponseContentType(response *network.Response) string {
	if response == nil {
		return ""
	}
	for key, value := range response.Headers {
		if !strings.EqualFold(key, "Content-Type") {
			continue
		}
		switch typed := value.(type) {
		case string:
			return typed
		case []any:
			if len(typed) > 0 {
				if text, ok := typed[0].(string); ok {
					return text
				}
			}
		}
	}
	return response.MimeType
}

func (p *webpageProbe) contentTypeValue() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.contentType
}

func (p *webpageProbe) wasBlocked() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.blocked
}

func (p *webpageProbe) markDomainBlocked() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.domainBlocked = true
}

func (p *webpageProbe) wasDomainBlocked() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.domainBlocked
}

func (p *webpageProbe) result(requestURL string) (int, string, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	finalURL := p.finalURL
	if finalURL == "" {
		finalURL = requestURL
	}
	redirects := append([]string(nil), p.redirects...)
	if len(redirects) > 0 && redirects[len(redirects)-1] != finalURL {
		redirects = append(redirects, finalURL)
	}
	return p.status, finalURL, redirects
}

func (b *webpageBrowser) Inspect(parent context.Context, request api.WebpageRequest) (api.WebpageResponse, error) {
	if parent == nil {
		parent = context.Background()
	}
	if _, hasDeadline := parent.Deadline(); !hasDeadline && request.Options.TimeoutMS > 0 {
		// Direct callers without a deadline still need a bounded total budget
		// instead of relying on chromedp.WithPollingTimeout(0) alone.
		var deadlineCancel context.CancelFunc
		parent, deadlineCancel = context.WithTimeout(parent, time.Duration(request.Options.TimeoutMS)*time.Millisecond)
		defer deadlineCancel()
	}
	if webpageDomainDenied(request.URL, request.Options.AllowedDomains, request.Options.BlockedDomains) {
		return api.WebpageResponse{}, webpageDomainBlockedError()
	}
	if _, err := b.policy.ValidateURL(request.URL); err != nil {
		if errors.Is(err, errSSRFBlockedAddress) || errors.Is(err, errSSRFBlockedPort) {
			return api.WebpageResponse{}, &api.Error{Code: api.CodeWebpageBlocked, Message: "webpage target is blocked by the SSRF policy"}
		}
		return api.WebpageResponse{}, &api.Error{Code: api.CodeInvalidArgument, Message: "webpage target is invalid"}
	}
	pageCtx, pageCancel := chromedp.NewContext(b.ctx, chromedp.WithNewBrowserContext())
	defer pageCancel()
	// Propagate caller timeout/cancel and service shutdown to pageCtx so every
	// waiting CDP call, poll, screenshot wait and fetch goroutine is interrupted
	// promptly (ADR 0013 §3.3).
	stopCaller := context.AfterFunc(parent, pageCancel)
	defer stopCaller()
	startCtx, startCancel := context.WithTimeout(parent, 20*time.Second)
	defer startCancel()
	if err := initializeTarget(startCtx, pageCtx); err != nil {
		return api.WebpageResponse{}, classifyWebpageError(parent, err)
	}
	frameTree, err := cdp.Call(pageCtx, chromedp.FromContext(pageCtx).Target, cdpage.GetFrameTree, cdp.Empty{})
	if err != nil {
		return api.WebpageResponse{}, classifyWebpageError(parent, err)
	}
	probe := newWebpageProbe(frameTree.FrameTree.Frame.ID, request.URL)
	if err := chromedp.Listen(pageCtx, func(event any) {
		b.handlePageEvent(pageCtx, request, probe, event)
	}); err != nil {
		return api.WebpageResponse{}, classifyWebpageError(parent, err)
	}
	actions := []chromedp.Action[chromedp.Void]{
		protocolAction(network.Enable, network.EnableParams{}),
		protocolAction(fetch.Enable, fetch.EnableParams{Patterns: fetchRequestPatterns(request.Mode)}),
		protocolAction(emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{
			Width:             int64(request.Options.Width),
			Height:            int64(request.Options.Height),
			DeviceScaleFactor: request.Options.DeviceScaleFactor,
			Mobile:            false,
		}),
		protocolAction(cdpage.Navigate, cdpage.NavigateParams{URL: request.URL}),
	}
	if err := chromedp.Do(pageCtx, actions...); err != nil {
		if probe.wasDomainBlocked() {
			return api.WebpageResponse{}, webpageDomainBlockedError()
		}
		return api.WebpageResponse{}, classifyWebpageError(parent, err)
	}
	earlyScreenshot := false
	if request.Options.WaitUntil == api.WaitLoad && (request.Mode == api.ModeScreenshot || request.Mode == api.ModeBoth) {
		var waitErr error
		earlyScreenshot, waitErr = waitWebpageScreenshotLoad(pageCtx, parent, request.Options.TimeoutMS, probe, request.Mode == api.ModeScreenshot)
		if waitErr != nil {
			return api.WebpageResponse{}, classifyWebpageError(parent, waitErr)
		}
	} else {
		ready := "document.readyState === 'complete'"
		if request.Options.WaitUntil == api.WaitDOMContentLoaded {
			ready = "document.readyState !== 'loading'"
		}
		_, err = chromedp.Run(pageCtx, chromedp.Poll[bool](ready,
			chromedp.WithPollingInterval(20*time.Millisecond),
			chromedp.WithPollingTimeout(0),
		))
		if err != nil {
			return api.WebpageResponse{}, classifyWebpageError(parent, err)
		}
	}
	if request.Options.WaitUntil == api.WaitNetworkIdle {
		if err := probe.network.wait(parent, 500*time.Millisecond); err != nil {
			return api.WebpageResponse{}, classifyWebpageError(parent, err)
		}
	}
	if probe.wasDomainBlocked() {
		return api.WebpageResponse{}, webpageDomainBlockedError()
	}
	if probe.wasBlocked() {
		return api.WebpageResponse{}, &api.Error{Code: api.CodeWebpageBlocked, Message: "webpage redirect was blocked by the SSRF policy"}
	}

	status, finalURL, redirects := probe.result(request.URL)
	if status == 0 {
		return api.WebpageResponse{}, &api.Error{Code: api.CodeUnavailable, Message: "page did not return an HTTP response"}
	}
	response := api.WebpageResponse{
		URL: request.URL, FinalURL: finalURL, StatusCode: status,
		Redirects: redirects, ContentType: probe.contentTypeValue(),
	}
	if request.Mode == api.ModeScreenshot {
		if earlyScreenshot || webpageScreenshotEarlyStop(status, response.ContentType) {
			title, _ := chromedp.Run(pageCtx, chromedp.Evaluate[string]("(document.title || '').trim()"))
			response.Title = title
			return response, nil
		}
		title, err := chromedp.Run(pageCtx, chromedp.Evaluate[string]("(document.title || '').trim()"))
		if err != nil {
			return api.WebpageResponse{}, classifyWebpageError(parent, err)
		}
		response.Title = title
		image, err := captureWebpageScreenshot(pageCtx, request.Options.ImageFormat, request.Options.ImageQuality)
		if err != nil {
			return api.WebpageResponse{}, classifyWebpageError(parent, err)
		}
		response.Screenshot = image
		return response, nil
	}

	expression := strings.ReplaceAll(webpageExtractExpression, "MAX_TEXT_RUNES", fmt.Sprintf("%d", request.Options.MaxTextRunes))
	info, err := chromedp.Run(pageCtx, chromedp.Evaluate[webpagePageInfo](expression))
	if err != nil {
		return api.WebpageResponse{}, classifyWebpageError(parent, err)
	}
	response.Title = info.Title
	response.Description = info.Description
	response.Keywords = info.Keywords
	response.Text = info.Text
	response.TextTruncated = info.Truncated
	if request.Mode == api.ModeBoth {
		image, err := captureWebpageScreenshot(pageCtx, request.Options.ImageFormat, request.Options.ImageQuality)
		if err != nil {
			return api.WebpageResponse{}, classifyWebpageError(parent, err)
		}
		response.Screenshot = image
	}
	return response, nil
}

func waitWebpageScreenshotLoad(ctx context.Context, parent context.Context, timeoutMS int, probe *webpageProbe, checkEarly bool) (bool, error) {
	_, err := chromedp.Run(ctx, chromedp.Poll[bool]("document.readyState !== 'loading'",
		chromedp.WithPollingInterval(20*time.Millisecond),
		chromedp.WithPollingTimeout(0),
	))
	if err != nil {
		return false, err
	}
	if checkEarly {
		status, _, _ := probe.result("")
		if webpageScreenshotEarlyStop(status, probe.contentTypeValue()) {
			return true, nil
		}
	}
	wait := webpageLoadWaitWindow(parent, timeoutMS)
	if wait > 0 {
		loadCtx, cancel := context.WithTimeout(ctx, wait)
		_, err = chromedp.Run(loadCtx, chromedp.Poll[bool]("document.readyState === 'complete'",
			chromedp.WithPollingInterval(20*time.Millisecond),
			chromedp.WithPollingTimeout(0),
		))
		cancel()
		if err != nil && parent.Err() != nil {
			return false, parent.Err()
		}
		// A bounded soft wait that expires while the page is still interactive is
		// expected: take the frame now instead of turning a slow asset into a timeout.
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			return false, err
		}
	}
	if _, err := chromedp.Run(ctx, chromedp.Evaluate[bool](
		"new Promise(resolve => requestAnimationFrame(() => resolve(true)))",
		chromedp.EvalAwaitPromise,
	)); err != nil {
		return false, err
	}
	return false, nil
}

func webpageLoadWaitWindow(ctx context.Context, timeoutMS int) time.Duration {
	remaining := time.Duration(timeoutMS) * time.Millisecond
	if deadline, ok := ctx.Deadline(); ok {
		remaining = time.Until(deadline)
	}
	const reserve = 3 * time.Second
	if remaining <= reserve {
		return 0
	}
	window := remaining - reserve
	if window > 5*time.Second {
		window = 5 * time.Second
	}
	return window
}

func webpageScreenshotEarlyStop(status int, contentType string) bool {
	if status >= 400 {
		return true
	}
	if status <= 0 {
		return false
	}
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	if mediaType == "" {
		return false
	}
	switch mediaType {
	case "text/html", "application/xhtml+xml", "text/plain":
		return false
	default:
		return true
	}
}

func fetchRequestPatterns(mode string) []*fetch.RequestPattern {
	patterns := []*fetch.RequestPattern{{ResourceType: network.ResourceTypeDocument}}
	if mode == api.ModeExtract {
		patterns = append(patterns,
			&fetch.RequestPattern{ResourceType: network.ResourceTypeImage},
			&fetch.RequestPattern{ResourceType: network.ResourceTypeFont},
			&fetch.RequestPattern{ResourceType: network.ResourceTypeMedia},
		)
	} else {
		patterns = append(patterns, &fetch.RequestPattern{ResourceType: network.ResourceTypeMedia})
	}
	for _, scheme := range []string{"file://*", "ftp://*", "ws://*", "wss://*", "chrome://*", "chrome-extension://*"} {
		patterns = append(patterns, &fetch.RequestPattern{URLPattern: scheme})
	}
	return patterns
}

func captureWebpageScreenshot(ctx context.Context, format string, quality int) ([]byte, error) {
	target := chromedp.FromContext(ctx).Target
	if target == nil {
		return nil, errors.New("webpage screenshot target is unavailable")
	}
	if strings.EqualFold(format, "jpeg") {
		if quality <= 0 {
			quality = 85
		}
		image, err := captureWebpageImage(ctx, target, "jpeg", quality, true)
		if err != nil {
			return nil, err
		}
		if len(image) <= maxWebpageScreenshotBytes || quality <= 65 {
			return image, nil
		}
		return captureWebpageImage(ctx, target, "jpeg", 65, true)
	}
	image, err := captureWebpageImage(ctx, target, "png", 0, true)
	if err != nil {
		return nil, err
	}
	if len(image) <= maxWebpageScreenshotBytes {
		return image, nil
	}
	return captureWebpageImage(ctx, target, "png", 0, false)
}

func captureWebpageImage(ctx context.Context, target *chromedp.Target, format string, quality int, optimize bool) ([]byte, error) {
	fromSurface := true
	params := cdpage.CaptureScreenshotParams{
		Format:           cdpage.CaptureScreenshotFormat(format),
		FromSurface:      &fromSurface,
		OptimizeForSpeed: &optimize,
	}
	if format == "jpeg" {
		value := int64(quality)
		params.Quality = &value
	}
	result, err := cdp.Call(ctx, target, cdpage.CaptureScreenshot, params)
	if err != nil {
		return nil, err
	}
	return result.Data, nil
}

func (b *webpageBrowser) handlePageEvent(ctx context.Context, request api.WebpageRequest, probe *webpageProbe, event any) {
	switch typed := event.(type) {
	case *network.EventRequestWillBeSent:
		probe.network.requestStarted(typed)
		probe.recordRequest(typed)
	case *network.EventResponseReceived:
		probe.recordResponse(typed)
	case *network.EventLoadingFinished:
		probe.network.requestFinished(typed.RequestID)
	case *network.EventLoadingFailed:
		probe.network.requestFinished(typed.RequestID)
	case *fetch.EventRequestPaused:
		allowed, block := webpageRequestDecision(request, typed, probe.frameID)
		if block && typed.ResourceType == network.ResourceTypeDocument && typed.FrameID == probe.frameID {
			probe.markDomainBlocked()
		}
		go func() {
			if block {
				_ = chromedp.Do(ctx, protocolAction(fetch.FailRequest, fetch.FailRequestParams{
					RequestID: typed.RequestID, ErrorReason: network.ErrorReasonBlockedByClient,
				}))
				return
			}
			if !allowed {
				_ = chromedp.Do(ctx, protocolAction(fetch.FailRequest, fetch.FailRequestParams{
					RequestID: typed.RequestID, ErrorReason: network.ErrorReasonAborted,
				}))
				return
			}
			_ = chromedp.Do(ctx, protocolAction(fetch.ContinueRequest, fetch.ContinueRequestParams{RequestID: typed.RequestID}))
		}()
	}
}

func webpageRequestDecision(request api.WebpageRequest, event *fetch.EventRequestPaused, mainFrame cdp.FrameID) (allowed bool, block bool) {
	if event.Request == nil {
		return false, false
	}
	raw := event.Request.URL
	scheme := strings.ToLower(raw)
	if strings.HasPrefix(scheme, "data:") || strings.HasPrefix(scheme, "about:") || strings.HasPrefix(scheme, "blob:") {
		return true, false
	}
	if !strings.HasPrefix(scheme, "http://") && !strings.HasPrefix(scheme, "https://") {
		return false, false
	}
	// Domain policy applies only to main-frame document navigation and its
	// redirect hops. Subresources keep loading from third-party CDNs so a strict
	// allowlist cannot break the page's visual layout.
	if event.ResourceType == network.ResourceTypeDocument && event.FrameID == mainFrame {
		if len(request.Options.AllowedDomains) > 0 || len(request.Options.BlockedDomains) > 0 {
			parsed, err := url.Parse(raw)
			if err != nil || parsed.Hostname() == "" {
				return true, true
			}
			if webpageDomainDenied(parsed.String(), request.Options.AllowedDomains, request.Options.BlockedDomains) {
				return true, true
			}
		}
	}
	if request.Mode == api.ModeExtract {
		switch event.ResourceType {
		case network.ResourceTypeImage, network.ResourceTypeFont, network.ResourceTypeMedia:
			return false, true
		}
	}
	return true, false
}

func webpageDomainDenied(raw string, allowedDomains, blockedDomains []string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Hostname() == "" {
		return false
	}
	host := parsed.Hostname()
	for _, domain := range blockedDomains {
		if MatchDomainHost(host, domain) {
			return true
		}
	}
	if len(allowedDomains) == 0 {
		return false
	}
	for _, domain := range allowedDomains {
		if MatchDomainHost(host, domain) {
			return false
		}
	}
	return true
}

func webpageDomainBlockedError() error {
	return &api.Error{Code: api.CodeWebpageBlocked, Message: "webpage navigation was blocked by the domain policy"}
}

func classifyWebpageError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &api.Error{Code: api.CodeTimeout, Message: "webpage request timed out"}
	}
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return &api.Error{Code: api.CodeUnavailable, Message: "webpage browser is unavailable"}
	}
	var apiErr *api.Error
	if errors.As(err, &apiErr) {
		return apiErr
	}
	if errors.Is(err, errSSRFBlockedAddress) || errors.Is(err, errSSRFBlockedPort) {
		return &api.Error{Code: api.CodeWebpageBlocked, Message: "webpage navigation was blocked by the SSRF policy"}
	}
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "err_blocked_by_client") || strings.Contains(message, "err_tunnel_connection_failed") {
		return &api.Error{Code: api.CodeWebpageBlocked, Message: "webpage navigation was blocked by the SSRF policy"}
	}
	if strings.Contains(message, "port is not in the allowed port list") || strings.Contains(message, "target port is not allowed") {
		return &api.Error{Code: api.CodeWebpageBlocked, Message: "webpage navigation was blocked by the SSRF policy"}
	}
	return &api.Error{Code: api.CodeInternal, Message: err.Error()}
}
