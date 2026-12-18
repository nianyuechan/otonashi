package renderer

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

type fakeWebpageExecutor struct {
	mu      sync.Mutex
	calls   []api.WebpageRequest
	respond func(context.Context, api.WebpageRequest) (api.WebpageResponse, error)
	started chan struct{}
	release chan struct{}
	done    chan struct{}
	closed  bool
}

func newFakeWebpageExecutor() *fakeWebpageExecutor {
	return &fakeWebpageExecutor{started: make(chan struct{}, 8), release: make(chan struct{}), done: make(chan struct{})}
}

func (f *fakeWebpageExecutor) Inspect(ctx context.Context, req api.WebpageRequest) (api.WebpageResponse, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	respond := f.respond
	f.mu.Unlock()
	if f.started != nil {
		select {
		case f.started <- struct{}{}:
		default:
		}
	}
	if respond != nil {
		return respond(ctx, req)
	}
	select {
	case <-f.release:
	case <-ctx.Done():
		return api.WebpageResponse{}, ctx.Err()
	}
	return api.WebpageResponse{URL: req.URL, FinalURL: req.URL, StatusCode: 200, Text: "fake"}, nil
}

func (f *fakeWebpageExecutor) Done() <-chan struct{} { return f.done }

func (f *fakeWebpageExecutor) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.closed = true
		close(f.done)
	}
	return nil
}

func startFakeWebpageService(t *testing.T, config WebpageServiceConfig, fake *fakeWebpageExecutor) *WebpageService {
	t.Helper()
	service := newWebpageService(context.Background(), config, func(context.Context, WebpageBrowserConfig) (WebpageExecutor, error) {
		return fake, nil
	})
	if err := service.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	return service
}

func TestWebpageServiceRequiresStartAndValidatesPorts(t *testing.T) {
	service := newWebpageService(context.Background(), WebpageServiceConfig{AllowedPorts: []int{8443}}, nil)
	if service.WebpageReady() {
		t.Fatal("unstarted webpage pool reported ready")
	}
	_, err := service.Inspect(context.Background(), api.WebpageRequest{URL: "https://example.com:8443/"})
	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Code != api.CodeUnavailable {
		t.Fatalf("unstarted Inspect error = %v, want unavailable", err)
	}

	fake := newFakeWebpageExecutor()
	close(fake.release)
	service = startFakeWebpageService(t, WebpageServiceConfig{AllowedPorts: []int{8443}}, fake)
	if !service.WebpageReady() {
		t.Fatal("live webpage pool reported unavailable")
	}
	_, err = service.Inspect(context.Background(), api.WebpageRequest{URL: "https://example.com/"})
	if !errors.As(err, &apiErr) || apiErr.Code != api.CodeInvalidArgument {
		t.Fatalf("port-whitelist error = %v, want invalid_argument", err)
	}
	response, err := service.Inspect(context.Background(), api.WebpageRequest{URL: "https://example.com:8443/"})
	if err != nil || response.StatusCode != 200 {
		t.Fatalf("allowed request = %+v, %v", response, err)
	}
}

func TestWebpageServiceRejectsDomainPolicyBeforeBrowser(t *testing.T) {
	fake := newFakeWebpageExecutor()
	close(fake.release)
	service := startFakeWebpageService(t, WebpageServiceConfig{AllowedPorts: []int{443}}, fake)
	_, err := service.Inspect(context.Background(), api.WebpageRequest{
		URL: "https://evil.test/",
		Options: api.WebpageOptions{
			AllowedDomains: []string{"example.com"},
			BlockedDomains: []string{"ads.example.com"},
		},
	})
	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Code != api.CodeWebpageBlocked {
		t.Fatalf("domain-policy error = %v, want webpage_blocked", err)
	}
	if len(fake.calls) != 0 {
		t.Fatalf("blocked request reached the browser: %+v", fake.calls)
	}
}

func TestWebpageServiceAllowsSubdomainWithinDomainPolicy(t *testing.T) {
	fake := newFakeWebpageExecutor()
	close(fake.release)
	service := startFakeWebpageService(t, WebpageServiceConfig{AllowedPorts: []int{443}}, fake)
	response, err := service.Inspect(context.Background(), api.WebpageRequest{
		URL: "https://gist.github.com/", Options: api.WebpageOptions{AllowedDomains: []string{"github.com"}},
	})
	if err != nil || response.StatusCode != 200 || len(fake.calls) != 1 {
		t.Fatalf("allowed subdomain = %+v, %v, browser calls=%d", response, err, len(fake.calls))
	}
}

func TestWebpageServiceRejectsOversizedScreenshot(t *testing.T) {
	fake := newFakeWebpageExecutor()
	fake.respond = func(_ context.Context, req api.WebpageRequest) (api.WebpageResponse, error) {
		return api.WebpageResponse{Screenshot: make([]byte, maxWebpageScreenshotBytes+1)}, nil
	}
	service := startFakeWebpageService(t, WebpageServiceConfig{AllowedPorts: []int{443}}, fake)
	_, err := service.Inspect(context.Background(), api.WebpageRequest{URL: "https://example.com/", Mode: api.ModeScreenshot})
	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Code != api.CodeWebpageTooLarge {
		t.Fatalf("oversized screenshot error = %v, want webpage_too_large", err)
	}
}

func TestWebpageServiceQueueFullAndTimeout(t *testing.T) {
	fake := newFakeWebpageExecutor()
	service := startFakeWebpageService(t, WebpageServiceConfig{AllowedPorts: []int{443}, Concurrency: 1, QueueSize: 1}, fake)
	request := api.WebpageRequest{URL: "https://example.com/", Options: api.WebpageOptions{TimeoutMS: 10000}}

	firstDone := make(chan error, 1)
	go func() {
		_, err := service.Inspect(context.Background(), request)
		firstDone <- err
	}()
	select {
	case <-fake.started:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start the first request")
	}
	secondDone := make(chan error, 1)
	go func() {
		_, err := service.Inspect(context.Background(), request)
		secondDone <- err
	}()
	// Give the second request time to occupy the single queue slot.
	time.Sleep(20 * time.Millisecond)
	_, err := service.Inspect(context.Background(), request)
	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Code != api.CodeQueueFull {
		t.Fatalf("third request error = %v, want queue_full", err)
	}
	close(fake.release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first request: %v", err)
	}
	if err := <-secondDone; err != nil {
		t.Fatalf("second request: %v", err)
	}

	fake2 := newFakeWebpageExecutor()
	service2 := startFakeWebpageService(t, WebpageServiceConfig{AllowedPorts: []int{443}, Concurrency: 1, QueueSize: 1}, fake2)
	timeoutRequest := api.WebpageRequest{URL: "https://example.com/", Options: api.WebpageOptions{TimeoutMS: 1}}
	_, err = service2.Inspect(context.Background(), timeoutRequest)
	if !errors.As(err, &apiErr) || apiErr.Code != api.CodeTimeout {
		t.Fatalf("timeout error = %v, want timeout", err)
	}
}

func TestWebpageServiceBlocksLiteralPrivateTargets(t *testing.T) {
	fake := newFakeWebpageExecutor()
	close(fake.release)
	service := startFakeWebpageService(t, WebpageServiceConfig{AllowedPorts: []int{80}}, fake)
	_, err := service.Inspect(context.Background(), api.WebpageRequest{URL: "http://127.0.0.1/"})
	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Code != api.CodeWebpageBlocked {
		t.Fatalf("loopback error = %v, want webpage_blocked", err)
	}
	fake.mu.Lock()
	calls := len(fake.calls)
	fake.mu.Unlock()
	if calls != 0 {
		t.Fatalf("blocked target reached executor %d times", calls)
	}

	fixtureFake := newFakeWebpageExecutor()
	close(fixtureFake.release)
	fixture := startFakeWebpageService(t, WebpageServiceConfig{AllowedPorts: []int{80}, AllowPrivateForTests: true}, fixtureFake)
	if _, err := fixture.Inspect(context.Background(), api.WebpageRequest{URL: "http://127.0.0.1/"}); err != nil {
		t.Fatalf("fixture loopback should be allowed: %v", err)
	}
}

func TestWebpageProbeTracksRedirectChainAndBlockedHeader(t *testing.T) {
	frame := cdp.FrameID("frame")
	probe := newWebpageProbe(frame, "https://a.example/")
	probe.recordRequest(&network.EventRequestWillBeSent{
		FrameID: frame, Type: network.ResourceTypeDocument,
		Request:          &network.Request{URL: "https://b.example/"},
		RedirectResponse: &network.Response{URL: "https://a.example/"},
	})
	probe.recordResponse(&network.EventResponseReceived{
		FrameID: frame, Type: network.ResourceTypeDocument,
		Response: &network.Response{
			URL: "https://b.example/final", Status: 200,
			Headers: network.Headers{"X-Otonashi-SSRF-Blocked": "1"},
		},
	})
	status, finalURL, redirects := probe.result("https://a.example/")
	if status != 200 || finalURL != "https://b.example/final" {
		t.Fatalf("status=%d final=%q", status, finalURL)
	}
	want := []string{"https://a.example/", "https://b.example/", "https://b.example/final"}
	if len(redirects) != len(want) {
		t.Fatalf("redirects = %v, want %v", redirects, want)
	}
	for index := range want {
		if redirects[index] != want[index] {
			t.Fatalf("redirects = %v, want %v", redirects, want)
		}
	}
	if !probe.wasBlocked() {
		t.Fatal("SSRF blocked response header was not recorded")
	}
}

func TestWebpageRequestDecisionBlocksNonHTTPAndExtractAssets(t *testing.T) {
	request := api.WebpageRequest{Mode: api.ModeExtract}
	const mainFrame = cdp.FrameID("main")
	cases := []struct {
		url      string
		resource string
		allowed  bool
		block    bool
	}{
		{url: "https://example.com/a.png", resource: "Image", allowed: false, block: true},
		{url: "https://example.com/a.css", resource: "Stylesheet", allowed: true},
		{url: "data:image/png;base64,AA==", resource: "Image", allowed: true},
		{url: "file:///etc/passwd", resource: "Other", allowed: false, block: false},
		{url: "wss://example.com/socket", resource: "WebSocket", allowed: false, block: false},
	}
	for _, tc := range cases {
		event := &fetch.EventRequestPaused{Request: &network.Request{URL: tc.url}, ResourceType: network.ResourceType(tc.resource), FrameID: mainFrame}
		allowed, block := webpageRequestDecision(request, event, mainFrame)
		if allowed != tc.allowed || block != tc.block {
			t.Errorf("decision(%s, %s) = %v,%v want %v,%v", tc.url, tc.resource, allowed, block, tc.allowed, tc.block)
		}
	}
	if allowed, _ := webpageRequestDecision(api.WebpageRequest{Mode: api.ModeScreenshot}, &fetch.EventRequestPaused{
		Request: &network.Request{URL: "https://example.com/a.png"}, ResourceType: network.ResourceTypeImage, FrameID: mainFrame,
	}, mainFrame); !allowed {
		t.Fatal("screenshot mode must allow images")
	}
}

func TestWebpageServiceRebuildsCrashedBrowser(t *testing.T) {
	first := newFakeWebpageExecutor()
	var mu sync.Mutex
	created := 0
	factory := func(_ context.Context, _ WebpageBrowserConfig) (WebpageExecutor, error) {
		mu.Lock()
		defer mu.Unlock()
		created++
		if created == 1 {
			return first, nil
		}
		replacement := newFakeWebpageExecutor()
		close(replacement.release)
		return replacement, nil
	}
	service := newWebpageService(context.Background(), WebpageServiceConfig{
		AllowedPorts: []int{443}, Concurrency: 1, QueueSize: 4,
	}, factory)
	t.Cleanup(func() { _ = service.Close() })
	if err := service.Start(); err != nil {
		t.Fatal(err)
	}

	request := api.WebpageRequest{URL: "https://example.com/", Options: api.WebpageOptions{TimeoutMS: 10000}}
	firstDone := make(chan error, 1)
	go func() {
		_, err := service.Inspect(context.Background(), request)
		firstDone <- err
	}()
	select {
	case <-first.started:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start the first request")
	}
	close(first.release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first request: %v", err)
	}

	// Simulate the page Chromium dying between requests.
	_ = first.Close()

	response, err := service.Inspect(context.Background(), request)
	if err != nil {
		t.Fatalf("request after browser crash: %v", err)
	}
	if response.StatusCode != 200 {
		t.Fatalf("response after browser crash = %+v, want status 200", response)
	}
	mu.Lock()
	got := created
	mu.Unlock()
	if got != 2 {
		t.Fatalf("browser factory calls = %d, want 2", got)
	}

	if _, err := service.Inspect(context.Background(), request); err != nil {
		t.Fatalf("request after replacement: %v", err)
	}
	mu.Lock()
	got = created
	mu.Unlock()
	if got != 2 {
		t.Fatalf("replacement browser was recreated needlessly: factory calls = %d", got)
	}
}

func TestClassifyWebpageErrorMapsBlockedPortToWebpageBlocked(t *testing.T) {
	err := classifyWebpageError(context.Background(), errSSRFBlockedPort)
	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Code != api.CodeWebpageBlocked {
		t.Fatalf("blocked port error = %v, want webpage_blocked", err)
	}
}

// TestWebpageServiceTimeoutReleasesWorkerForNextRequest proves a timed-out
// inspection is truly canceled: the single worker becomes free for the next
// request immediately instead of staying stuck inside Inspect.
func TestWebpageServiceTimeoutReleasesWorkerForNextRequest(t *testing.T) {
	fake := newFakeWebpageExecutor()
	slowObservedCancel := make(chan struct{})
	fake.respond = func(ctx context.Context, req api.WebpageRequest) (api.WebpageResponse, error) {
		if req.URL == "https://example.com/slow" {
			<-ctx.Done()
			close(slowObservedCancel)
			return api.WebpageResponse{}, ctx.Err()
		}
		return api.WebpageResponse{URL: req.URL, FinalURL: req.URL, StatusCode: 200, Text: "fast"}, nil
	}
	service := startFakeWebpageService(t, WebpageServiceConfig{AllowedPorts: []int{443}, Concurrency: 1, QueueSize: 2}, fake)

	start := time.Now()
	_, err := service.Inspect(context.Background(), api.WebpageRequest{
		URL:     "https://example.com/slow",
		Options: api.WebpageOptions{TimeoutMS: 40},
	})
	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Code != api.CodeTimeout {
		t.Fatalf("slow request error = %v, want timeout", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("slow request took %s, want a prompt timeout", elapsed)
	}
	select {
	case <-slowObservedCancel:
	case <-time.After(time.Second):
		t.Fatal("timed-out executor never observed context cancellation")
	}

	fastDone := make(chan struct{})
	go func() {
		response, err := service.Inspect(context.Background(), api.WebpageRequest{
			URL:     "https://example.com/fast",
			Options: api.WebpageOptions{TimeoutMS: 2000},
		})
		if err != nil || response.StatusCode != 200 || response.Text != "fast" {
			t.Errorf("fast request = %+v, %v; want status 200 fast", response, err)
		}
		close(fastDone)
	}()
	select {
	case <-fastDone:
	case <-time.After(2 * time.Second):
		t.Fatal("single worker was not released after the timed-out inspection")
	}
}

// TestWebpageServiceCloseContextCancelsInflight proves service shutdown stops
// an in-flight inspection promptly and CloseContext returns nil once drained.
func TestWebpageServiceCloseContextCancelsInflight(t *testing.T) {
	fake := newFakeWebpageExecutor()
	service := startFakeWebpageService(t, WebpageServiceConfig{AllowedPorts: []int{443}, Concurrency: 1, QueueSize: 2}, fake)

	inspectDone := make(chan error, 1)
	go func() {
		_, err := service.Inspect(context.Background(), api.WebpageRequest{
			URL:     "https://example.com/",
			Options: api.WebpageOptions{TimeoutMS: 10000},
		})
		inspectDone <- err
	}()
	select {
	case <-fake.started:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start the in-flight request")
	}

	closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	if err := service.CloseContext(closeCtx); err != nil {
		t.Fatalf("CloseContext() error = %v, want nil", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("CloseContext took %s, want prompt cancellation propagation", elapsed)
	}
	select {
	case err := <-inspectDone:
		if err == nil {
			t.Fatal("in-flight Inspect returned nil error after service close")
		}
	case <-time.After(time.Second):
		t.Fatal("in-flight Inspect did not return after CloseContext")
	}
}

// TestWebpageServiceCloseContextIsBoundedWhenWorkerStubborn proves a worker
// that ignores cancellation cannot deadlock CloseContext: the deadline forces
// the browser closed and CloseContext returns ctx.Err().
func TestWebpageServiceCloseContextIsBoundedWhenWorkerStubborn(t *testing.T) {
	fake := newFakeWebpageExecutor()
	block := make(chan struct{})
	fake.respond = func(_ context.Context, req api.WebpageRequest) (api.WebpageResponse, error) {
		<-block
		return api.WebpageResponse{URL: req.URL, FinalURL: req.URL, StatusCode: 200}, nil
	}
	service := newWebpageService(context.Background(), WebpageServiceConfig{AllowedPorts: []int{443}, Concurrency: 1, QueueSize: 2},
		func(context.Context, WebpageBrowserConfig) (WebpageExecutor, error) { return fake, nil })
	if err := service.Start(); err != nil {
		t.Fatal(err)
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(block) }) }
	t.Cleanup(func() { _ = service.Close() })
	t.Cleanup(release)

	inspectDone := make(chan error, 1)
	go func() {
		_, err := service.Inspect(context.Background(), api.WebpageRequest{
			URL:     "https://example.com/",
			Options: api.WebpageOptions{TimeoutMS: 10000},
		})
		inspectDone <- err
	}()
	select {
	case <-fake.started:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start the stubborn request")
	}

	closeCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := service.CloseContext(closeCtx)
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CloseContext() error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed > time.Second {
		t.Fatalf("CloseContext blocked for %s, want bounded return near the 50ms deadline", elapsed)
	}
	fake.mu.Lock()
	closed := fake.closed
	fake.mu.Unlock()
	if !closed {
		t.Fatal("browser was not force-closed after the shutdown deadline")
	}
	// Releasing the stubborn worker lets it exit; the second close keeps the
	// recorded deadline error and must not block or panic.
	release()
	select {
	case <-inspectDone:
	case <-time.After(2 * time.Second):
		t.Fatal("stubborn worker did not exit after release")
	}
}

// TestWebpageBrowserCloseBoundaries covers nil receiver and zero-value guards.
func TestWebpageBrowserCloseBoundaries(t *testing.T) {
	var nilBrowser *webpageBrowser
	if err := nilBrowser.Close(); err != nil {
		t.Fatalf("(*webpageBrowser)(nil).Close() = %v, want nil", err)
	}
	zero := &webpageBrowser{}
	if err := zero.Close(); err != nil {
		t.Fatalf("(&webpageBrowser{}).Close() = %v, want nil", err)
	}
	var nilService *WebpageService
	if err := nilService.CloseContext(context.Background()); err != nil {
		t.Fatalf("(*WebpageService)(nil).CloseContext() = %v, want nil", err)
	}
	if err := nilService.Close(); err != nil {
		t.Fatalf("(*WebpageService)(nil).Close() = %v, want nil", err)
	}
	fake := newFakeWebpageExecutor()
	service := startFakeWebpageService(t, WebpageServiceConfig{AllowedPorts: []int{443}}, fake)
	if err := service.CloseContext(nil); err != nil {
		t.Fatalf("CloseContext(nil) = %v, want nil", err)
	}
}
