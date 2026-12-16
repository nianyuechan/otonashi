package renderer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/inspector"
	"github.com/chromedp/cdproto/network"
	cdpage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

type chromedpBrowser struct {
	ctx         context.Context
	allocCancel context.CancelFunc
	egress      EgressPolicy
	sinkhole    *egressSinkhole
}

// errDocumentNotStable reports a page that never reached a paint-ready state
// within the request deadline. It is an error rather than a silent continue so
// a missing image decode cannot produce a half-rendered screenshot.
var errDocumentNotStable = errors.New("document did not become stable")

// documentStableExpression resolves after fonts, <img> elements, CSS
// background images and two animation frames are ready. Every wait is
// best-effort: a broken asset resolves its waiter with an error handler so the
// expression cannot hang, while a healthy page pays only the actual decode
// time. It never fetches a URL outside the page; data URIs are decoded locally.
const documentStableExpression = `(async () => {
  if (document.readyState !== 'complete') { return false; }
  if (document.fonts && document.fonts.status !== 'loaded') {
    try { await document.fonts.ready; } catch (error) {}
  }
  const settleImage = (image) => new Promise((resolve) => {
    if (image.complete && image.naturalWidth > 0) { resolve(); return; }
    if (typeof image.decode === 'function') {
      image.decode().then(resolve, resolve);
      return;
    }
    image.addEventListener('load', resolve, { once: true });
    image.addEventListener('error', resolve, { once: true });
  });
  const images = Array.from(document.images || []);
  await Promise.all(images.map(settleImage));
  const urls = new Set();
  for (const element of document.querySelectorAll('*')) {
    const background = getComputedStyle(element).backgroundImage;
    if (!background || background === 'none') { continue; }
    const pattern = /url\("?([^")]+)"?\)/g;
    let match;
    while ((match = pattern.exec(background)) !== null) { urls.add(match[1]); }
  }
  await Promise.all(Array.from(urls).map((url) => new Promise((resolve) => {
    const image = new Image();
    image.addEventListener('load', resolve, { once: true });
    image.addEventListener('error', resolve, { once: true });
    image.src = url;
  })));
  await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
  return true;
})()`

func NewChromedpBrowser(ctx context.Context, executable string) (Browser, error) {
	return NewChromedpBrowserWithPolicy(ctx, executable, EgressPolicy{})
}

// NewChromedpBrowserWithPolicy wires the browser-level egress policy into
// every page. The zero policy blocks all network subrequests.
func NewChromedpBrowserWithPolicy(ctx context.Context, executable string, egress EgressPolicy) (Browser, error) {
	return newChromedpBrowser(ctx, executable, egress, nil)
}

// newChromedpBrowser is the single launch path. extra options exist so tests
// can isolate browser behaviour (for example Chromium's Local Network Access
// checks) without putting test-only relaxations into production defaults.
func newChromedpBrowser(ctx context.Context, executable string, egress EgressPolicy, extra []chromedp.ExecAllocatorOption) (Browser, error) {
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]),
		chromedp.ExecPath(executable),
		chromedp.DisableGPU,
	)
	var sinkhole *egressSinkhole
	if !egress.AllowNetwork {
		// A page can open a WebSocket from a dedicated worker, and neither CDP
		// Fetch interception nor Network.setBlockedURLs follows it into that
		// worker target. A process-wide proxy closes both gaps: Chromium sends
		// http(s)/ws(s) requests - including worker handshakes - to this local
		// listener, which accepts and closes them without forwarding anything.
		var err error
		sinkhole, err = newEgressSinkhole()
		if err != nil {
			return nil, fmt.Errorf("start egress sinkhole proxy: %w", err)
		}
		opts = append(opts,
			chromedp.ProxyServer(sinkhole.proxyURL()),
			// Chromium exempts loopback from proxies by default. Remove that
			// exemption so 127.0.0.1 and localhost stay inside the sinkhole too.
			chromedp.Flag("proxy-bypass-list", "<-loopback>"),
		)
	}
	opts = append(opts, extra...)
	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), opts...)
	browserCtx, browserCancel := chromedp.NewContext(allocCtx)
	if err := initializeTarget(ctx, browserCtx); err != nil {
		browserCancel()
		allocCancel()
		if sinkhole != nil {
			_ = sinkhole.Close()
		}
		return nil, err
	}
	return &chromedpBrowser{ctx: browserCtx, allocCancel: allocCancel, egress: egress, sinkhole: sinkhole}, nil
}

func (b *chromedpBrowser) NewPage(ctx context.Context) (Page, error) {
	pageCtx, pageCancel := chromedp.NewContext(b.ctx)
	if err := initializeTarget(ctx, pageCtx); err != nil {
		pageCancel()
		return nil, err
	}
	cc := chromedp.FromContext(pageCtx)
	if cc == nil || cc.Target == nil {
		pageCancel()
		return nil, errors.New("chromedp page has no target")
	}
	p := &chromedpPage{
		ctx:         pageCtx,
		browserDone: b.ctx.Done(),
		target:      cc.Target,
		network:     newNetworkTracker(),
		egress:      b.egress,
	}
	if err := chromedp.Listen(pageCtx, p.handleEvent); err != nil {
		pageCancel()
		return nil, err
	}
	// Intercept every scheme at the request stage so no page content can
	// leave the browser without passing EgressPolicy. Fetch cannot see
	// WebSocket handshakes, so the network blocklist below and the
	// process-wide sinkhole proxy carry that part of the policy.
	actions := []chromedp.Action[chromedp.Void]{
		protocolAction(network.Enable, network.EnableParams{}),
	}
	if !b.egress.AllowNetwork {
		actions = append(actions, protocolAction(network.SetBlockedURLs, network.SetBlockedURLsParams{
			URLPatterns: deniedNetworkURLPatterns(),
		}))
	}
	actions = append(actions,
		protocolAction(inspector.Enable, cdp.Empty{}),
		protocolAction(fetch.Enable, fetch.EnableParams{Patterns: []*fetch.RequestPattern{{URLPattern: "*"}}}),
	)
	if err := chromedp.Do(pageCtx, actions...); err != nil {
		pageCancel()
		return nil, err
	}
	return p, nil
}

// deniedNetworkURLPatterns is the Chromium network blocklist used when page
// egress is denied. Chromium matches a ws/wss handshake against the http/https
// pattern of its URL, so these two patterns block main-frame WebSockets before
// a socket is opened; ws:// and wss:// patterns are not accepted by the matcher
// (verified on Edge 157). data:, about: and blob: do not pass through this
// blocklist and stay available. Worker handshakes bypass this per-page
// blocklist and are stopped by the browser-level sinkhole proxy instead.
func deniedNetworkURLPatterns() []*network.BlockPattern {
	return []*network.BlockPattern{
		{URLPattern: "http://*:*/*", Block: true},
		{URLPattern: "https://*:*/*", Block: true},
	}
}

func (b *chromedpBrowser) Done() <-chan struct{} {
	return b.ctx.Done()
}

func (b *chromedpBrowser) Close() error {
	ctx, cancel := context.WithTimeout(b.ctx, 5*time.Second)
	defer cancel()
	err := chromedp.Cancel(ctx)
	b.allocCancel()
	if b.sinkhole != nil {
		_ = b.sinkhole.Close()
	}
	return err
}

func initializeTarget(ctx context.Context, targetCtx context.Context) error {
	initialized := make(chan error, 1)
	go func() { initialized <- chromedp.Do(targetCtx) }()
	select {
	case err := <-initialized:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func protocolAction[P, R any](command cdp.Command[P, R], params P) chromedp.Action[chromedp.Void] {
	return chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
		_, err := cdp.Call(ctx, target, command, params)
		return err
	})
}

func backgroundOverrideAction(omit bool) chromedp.Action[chromedp.Void] {
	return chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
		params := map[string]any{}
		if omit {
			// cdp.RGBA.A has omitempty: using that generated type would silently
			// drop zero and restore Chromium's default alpha=1. Keep zero explicit.
			params["color"] = map[string]any{"r": 0, "g": 0, "b": 0, "a": 0}
		}
		var result cdp.Empty
		return target.Call(ctx, emulation.CommandSetDefaultBackgroundColorOverride, params, &result)
	})
}

type chromedpPage struct {
	ctx           context.Context
	browserDone   <-chan struct{}
	target        *chromedp.Target
	crashed       atomic.Bool
	network       *networkTracker
	egress        EgressPolicy
	allowFileRoot atomic.Value
}

func (p *chromedpPage) Render(ctx context.Context, req api.Request) ([]byte, error) {
	p.crashed.Store(false)
	p.network.reset()
	renderCtx, cancel := context.WithCancel(p.ctx)
	stopCaller := context.AfterFunc(ctx, cancel)
	defer stopCaller()
	defer cancel()
	if deadline, ok := ctx.Deadline(); ok {
		var deadlineCancel context.CancelFunc
		renderCtx, deadlineCancel = context.WithDeadline(renderCtx, deadline)
		defer deadlineCancel()
	}

	totalStart := stageStart(ctx)
	defer stageEnd("total", ctx, totalStart)

	contentStart := stageStart(ctx)
	actions := []chromedp.Action[chromedp.Void]{
		// Always set the override: an explicit alpha=0 requests transparency,
		// while an empty payload clears it before this page is reused.
		backgroundOverrideAction(req.Options.OmitBackground),
		protocolAction(emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{
			Width:             int64(req.Options.Width),
			Height:            int64(req.Options.Height),
			DeviceScaleFactor: req.Options.DeviceScaleFactor,
			Mobile:            false,
		}),
	}
	if req.FilePath != "" {
		// file_path renders the exact static document through file://, matching
		// the original TRSS Puppeteer pipeline instead of setContent. Subresources
		// are only allowed inside the same allowlisted root.
		p.allowFileRoot.Store(req.FileRoot)
		defer p.allowFileRoot.Store("")
		actions = append(actions, chromedp.Navigate(fileURLFromPath(req.FilePath)))
	} else {
		actions = append(actions,
			chromedp.Navigate("about:blank"),
			chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
				frameTree, err := cdp.Call(ctx, target, cdpage.GetFrameTree, cdp.Empty{})
				if err != nil {
					return err
				}
				_, err = cdp.Call(ctx, target, cdpage.SetDocumentContent, cdpage.SetDocumentContentParams{
					FrameID: frameTree.FrameTree.Frame.ID,
					HTML:    req.HTML,
				})
				return err
			}),
		)
	}
	err := chromedp.Do(renderCtx, actions...)
	stageEnd("content_set", ctx, contentStart)
	if err != nil {
		return nil, p.classifyError(ctx, err)
	}

	readyExpression := "document.readyState !== 'loading'"
	if req.Options.WaitUntil != api.WaitDOMContentLoaded {
		readyExpression = "document.readyState === 'complete' && (!document.fonts || document.fonts.status === 'loaded')"
	}
	readyStart := stageStart(ctx)
	_, err = chromedp.Run(renderCtx, chromedp.Poll[bool](readyExpression,
		chromedp.WithPollingInterval(20*time.Millisecond),
		chromedp.WithPollingTimeout(0),
	))
	stageEnd("content_ready", ctx, readyStart)
	selectorStart := stageStart(ctx)
	if err == nil && req.Options.WaitSelector != "" {
		err = chromedp.Do(renderCtx, chromedp.WaitReady(chromedp.CSS(req.Options.WaitSelector)))
	}
	stageEnd("selector", ctx, selectorStart)
	if err == nil && req.Options.WaitUntil == api.WaitNetworkIdle {
		networkStart := stageStart(ctx)
		err = p.network.wait(renderCtx, 500*time.Millisecond)
		stageEnd("network_idle", ctx, networkStart)
	}
	stableStart := stageStart(ctx)
	if err == nil && req.Options.WaitUntil == api.WaitDocumentStable {
		err = p.waitDocumentStable(renderCtx)
	}
	stageEnd("document_stable", ctx, stableStart)
	if err != nil {
		return nil, p.classifyError(ctx, err)
	}

	var clip *cdpage.Viewport
	if req.Options.CaptureSelector != "" {
		clip, err = legacyCaptureClip(renderCtx, req.Options.CaptureSelector)
		if err != nil {
			return nil, p.classifyError(ctx, err)
		}
	}
	shotStart := stageStart(ctx)
	image, err := captureScreenshot(renderCtx, len(req.HTML), fastPNGMaxBytes, func(ctx context.Context, fast bool) ([]byte, error) {
		if clip != nil || req.Options.ImageFormat == api.ImageFormatJPEG {
			return chromedp.Run(ctx, captureConfiguredImage(req.Options, clip, fast))
		}
		if fast {
			return chromedp.Run(ctx, captureFastPNG)
		}
		return chromedp.Run(ctx, chromedp.CaptureScreenshot())
	})
	stageEnd("screenshot", ctx, shotStart)
	if err != nil {
		return nil, p.classifyError(ctx, err)
	}
	return image, nil
}

func legacyCaptureClip(ctx context.Context, selector string) (*cdpage.Viewport, error) {
	encodedSelector, err := json.Marshal(selector)
	if err != nil {
		return nil, err
	}
	expression := fmt.Sprintf(`(() => {
  const element = document.querySelector(%s);
  if (!element) { throw new Error('capture selector not found'); }
  const rect = element.getBoundingClientRect();
  const documentRect = element.ownerDocument.documentElement.getBoundingClientRect();
  return { x: rect.left - documentRect.left, y: rect.top - documentRect.top, width: rect.width, height: rect.height };
})()`, encodedSelector)
	if err := chromedp.Do(ctx, chromedp.ScrollIntoView(selector)); err != nil {
		return nil, err
	}
	clip, err := chromedp.Run(ctx, chromedp.Evaluate[cdpage.Viewport](expression))
	if err != nil {
		return nil, err
	}
	x, y := math.Round(clip.X), math.Round(clip.Y)
	clip.Width, clip.Height = math.Round(clip.Width+clip.X-x), math.Round(clip.Height+clip.Y-y)
	clip.X, clip.Y, clip.Scale = x, y, 1
	if clip.Width <= 0 || clip.Height <= 0 {
		return nil, errors.New("capture selector has an empty bounding box")
	}
	return &clip, nil
}

// waitDocumentStable waits for every visible asset to be ready without a
// fixed idle window. The extra animation frames let layout and paint settle
// after the last decode; the whole expression still runs under the request
// deadline, so a broken asset cannot hang the render.
func (p *chromedpPage) waitDocumentStable(ctx context.Context) error {
	stable, err := chromedp.Run(ctx, chromedp.Evaluate[bool](documentStableExpression, chromedp.EvalAwaitPromise))
	if err != nil {
		return err
	}
	if !stable {
		return errDocumentNotStable
	}
	return nil
}

func (p *chromedpPage) Close() error {
	ctx, cancel := context.WithTimeout(p.ctx, 2*time.Second)
	defer cancel()
	return chromedp.Cancel(ctx)
}

func (p *chromedpPage) handleEvent(event any) {
	switch event := event.(type) {
	case *inspector.EventTargetCrashed:
		p.crashed.Store(true)
	case *fetch.EventRequestPaused:
		// Never call CDP synchronously from the listener goroutine: command
		// responses are delivered by that same goroutine, so waiting here would
		// deadlock until the render deadline expires.
		go p.resolveRequest(event)
	case *network.EventRequestWillBeSent:
		p.network.requestStarted(event)
	case *network.EventLoadingFinished:
		p.network.requestFinished(event.RequestID)
	case *network.EventLoadingFailed:
		p.network.requestFinished(event.RequestID)
	case *network.EventRequestServedFromCache:
		p.network.requestFinished(event.RequestID)
	}
}

// resolveRequest continues in-document URLs and fails everything the policy
// denies. It runs off the listener goroutine; failures are ignored because the
// request is already unusable and the page render reports its own error.
func (p *chromedpPage) resolveRequest(event *fetch.EventRequestPaused) {
	rawURL := ""
	if event.Request != nil {
		rawURL = event.Request.URL
	}
	ctx, cancel := context.WithTimeout(p.ctx, 2*time.Second)
	defer cancel()
	if p.egress.Allows(rawURL) {
		_, _ = cdp.Call(ctx, p.target, fetch.ContinueRequest, fetch.ContinueRequestParams{RequestID: event.RequestID})
		return
	}
	// file_path rendering allows only subresources inside the same allowlisted
	// root as the main document; every other scheme stays blocked.
	if root, _ := p.allowFileRoot.Load().(string); root != "" {
		if path, ok := fileURLToPath(rawURL); ok && pathWithinRoot(root, path) {
			_, _ = cdp.Call(ctx, p.target, fetch.ContinueRequest, fetch.ContinueRequestParams{RequestID: event.RequestID})
			return
		}
	}
	_, _ = cdp.Call(ctx, p.target, fetch.FailRequest, fetch.FailRequestParams{
		RequestID: event.RequestID, ErrorReason: network.ErrorReasonBlockedByClient,
	})
}

// fileURLFromPath builds the file:// URL for an absolute OS path. url.URL owns
// the escaping, so CJK names, spaces and '#', '?', '%' characters round-trip
// through fileURLToPath instead of being parsed as fragment or query.
func fileURLFromPath(path string) string {
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

// fileURLToPath converts a file:// URL into an OS path. Only an empty or
// localhost host is accepted: a UNC host such as file://attacker/share would
// make Windows open an SMB connection (and leak NTLM credentials) while the
// path itself can still look allowlisted. url.Parse has already decoded the
// escaped characters, so CJK directories and spaces arrive as real path
// elements.
func fileURLToPath(rawURL string) (string, bool) {
	parsed, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(parsed.Scheme, "file") {
		return "", false
	}
	if parsed.Host != "" && !strings.EqualFold(parsed.Host, "localhost") {
		return "", false
	}
	path := parsed.Path
	if len(path) >= 3 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	converted := filepath.FromSlash(path)
	if !filepath.IsAbs(converted) {
		return "", false
	}
	return converted, true
}

// pathWithinRoot resolves both sides through symlinks/junctions and then
// requires the candidate to be the root or one of its descendants. The lexical
// check alone would let a link inside the root point at any local file.
func pathWithinRoot(root, candidate string) bool {
	if !filepath.IsAbs(candidate) {
		return false
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	resolvedCandidate, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(resolvedRoot, resolvedCandidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func (p *chromedpPage) classifyError(callerCtx context.Context, err error) error {
	if callerCtx.Err() != nil {
		return callerCtx.Err()
	}
	if p.crashed.Load() {
		return fmt.Errorf("%w: %v", ErrPageCrashed, err)
	}
	if done(p.browserDone) {
		return fmt.Errorf("%w: %v", ErrBrowserCrashed, err)
	}
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "target crashed"):
		return fmt.Errorf("%w: %v", ErrPageCrashed, err)
	case strings.Contains(message, "target closed"), strings.Contains(message, "session closed"):
		return fmt.Errorf("%w: %v", ErrPageCrashed, err)
	case strings.Contains(message, "websocket closed"), strings.Contains(message, "browser process"):
		return fmt.Errorf("%w: %v", ErrBrowserCrashed, err)
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return err
	default:
		return err
	}
}

type networkTracker struct {
	mu       sync.Mutex
	pending  map[network.RequestID]struct{}
	activity time.Time
}

func newNetworkTracker() *networkTracker {
	return &networkTracker{pending: make(map[network.RequestID]struct{}), activity: time.Now()}
}

func (t *networkTracker) reset() {
	t.mu.Lock()
	t.pending = make(map[network.RequestID]struct{})
	t.activity = time.Now()
	t.mu.Unlock()
}

func (t *networkTracker) requestStarted(event *network.EventRequestWillBeSent) {
	if event.Request != nil && strings.HasPrefix(event.Request.URL, "data:") {
		return
	}
	t.mu.Lock()
	t.pending[event.RequestID] = struct{}{}
	t.activity = time.Now()
	t.mu.Unlock()
}

func (t *networkTracker) requestFinished(id network.RequestID) {
	t.mu.Lock()
	delete(t.pending, id)
	t.activity = time.Now()
	t.mu.Unlock()
}

func (t *networkTracker) wait(ctx context.Context, quietWindow time.Duration) error {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		t.mu.Lock()
		idle := len(t.pending) == 0 && time.Since(t.activity) >= quietWindow
		t.mu.Unlock()
		if idle {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
