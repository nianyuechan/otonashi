package renderer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/nianyuechan/otonashi/go-render/internal/httpapi"
	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

type fakePage struct {
	render func(context.Context, api.Request) ([]byte, error)
	closed atomic.Int32
}

func (p *fakePage) Render(ctx context.Context, req api.Request) ([]byte, error) {
	return p.render(ctx, req)
}

func (p *fakePage) Close() error {
	p.closed.Add(1)
	return nil
}

type fakeBrowser struct {
	done    chan struct{}
	newPage func() Page
	closed  atomic.Int32
}

func (b *fakeBrowser) NewPage(context.Context) (Page, error) { return b.newPage(), nil }
func (b *fakeBrowser) Done() <-chan struct{}                 { return b.done }
func (b *fakeBrowser) Close() error {
	b.closed.Add(1)
	select {
	case <-b.done:
	default:
		close(b.done)
	}
	return nil
}

func testConfig() Config {
	return Config{Concurrency: 1, QueueSize: 4, BrowserStartTimeout: time.Second}
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func startService(t *testing.T, cfg Config, factory BrowserFactory) *Service {
	t.Helper()
	service := NewService(factory, cfg, testLogger(), NewMetrics(prometheus.NewRegistry()))
	if err := service.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	return service
}

func closeService(t *testing.T, service *Service) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := service.Close(ctx); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func TestServiceLimitsConcurrencyAndReusesBrowserPages(t *testing.T) {
	var browserStarts, pageStarts, active, maxActive atomic.Int32
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	factory := func(context.Context) (Browser, error) {
		browserStarts.Add(1)
		browser := &fakeBrowser{done: make(chan struct{})}
		browser.newPage = func() Page {
			pageStarts.Add(1)
			return &fakePage{render: func(ctx context.Context, _ api.Request) ([]byte, error) {
				current := active.Add(1)
				for {
					maximum := maxActive.Load()
					if current <= maximum || maxActive.CompareAndSwap(maximum, current) {
						break
					}
				}
				started <- struct{}{}
				select {
				case <-release:
				case <-ctx.Done():
					active.Add(-1)
					return nil, ctx.Err()
				}
				active.Add(-1)
				return []byte("png"), nil
			}}
		}
		return browser, nil
	}
	cfg := Config{Concurrency: 2, QueueSize: 4, BrowserStartTimeout: time.Second}
	service := startService(t, cfg, factory)

	const requests = 4
	var wg sync.WaitGroup
	errs := make(chan error, requests)
	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_, err := service.Render(ctx, api.Request{HTML: "ok"})
			errs <- err
		}()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("two workers did not start")
		}
	}
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("Render() error = %v", err)
		}
	}
	if got := maxActive.Load(); got != 2 {
		t.Fatalf("maximum concurrency = %d, want 2", got)
	}
	if got := browserStarts.Load(); got != 1 {
		t.Fatalf("browser starts = %d, want 1", got)
	}
	if got := pageStarts.Load(); got != 2 {
		t.Fatalf("page starts = %d, want 2", got)
	}
	closeService(t, service)
}

func TestServiceRejectsRequestWhenQueueIsFull(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	factory := func(context.Context) (Browser, error) {
		browser := &fakeBrowser{done: make(chan struct{})}
		browser.newPage = func() Page {
			return &fakePage{render: func(ctx context.Context, _ api.Request) ([]byte, error) {
				started <- struct{}{}
				select {
				case <-release:
					return []byte("png"), nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}}
		}
		return browser, nil
	}
	cfg := testConfig()
	cfg.QueueSize = 1
	service := startService(t, cfg, factory)

	firstDone := make(chan error, 1)
	go func() {
		_, err := service.Render(context.Background(), api.Request{HTML: "first"})
		firstDone <- err
	}()
	<-started
	secondDone := make(chan error, 1)
	go func() {
		_, err := service.Render(context.Background(), api.Request{HTML: "second"})
		secondDone <- err
	}()
	waitFor(t, func() bool { return service.queueLen.Load() == 1 })

	_, err := service.Render(context.Background(), api.Request{HTML: "third"})
	assertErrorCode(t, err, api.CodeQueueFull)
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first Render() error = %v", err)
	}
	if err := <-secondDone; err != nil {
		t.Fatalf("second Render() error = %v", err)
	}
	closeService(t, service)
}

func TestServiceQueueWaitUsesRequestDeadline(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	factory := func(context.Context) (Browser, error) {
		browser := &fakeBrowser{done: make(chan struct{})}
		browser.newPage = func() Page {
			return &fakePage{render: func(ctx context.Context, _ api.Request) ([]byte, error) {
				started <- struct{}{}
				select {
				case <-release:
					return []byte("png"), nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}}
		}
		return browser, nil
	}
	service := startService(t, testConfig(), factory)

	firstDone := make(chan error, 1)
	go func() {
		_, err := service.Render(context.Background(), api.Request{HTML: "first"})
		firstDone <- err
	}()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := service.Render(ctx, api.Request{HTML: "queued"})
	assertErrorCode(t, err, api.CodeTimeout)
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first Render() error = %v", err)
	}
	closeService(t, service)
}

func TestServiceRecreatesCrashedPageWithoutRestartingBrowser(t *testing.T) {
	var browserStarts, pageStarts atomic.Int32
	factory := func(context.Context) (Browser, error) {
		browserStarts.Add(1)
		browser := &fakeBrowser{done: make(chan struct{})}
		browser.newPage = func() Page {
			pageNumber := pageStarts.Add(1)
			return &fakePage{render: func(context.Context, api.Request) ([]byte, error) {
				if pageNumber == 1 {
					return nil, ErrPageCrashed
				}
				return []byte("png"), nil
			}}
		}
		return browser, nil
	}
	service := startService(t, testConfig(), factory)
	_, err := service.Render(context.Background(), api.Request{HTML: "crash"})
	assertErrorCode(t, err, api.CodePageCrashed)
	data, err := service.Render(context.Background(), api.Request{HTML: "ok"})
	if err != nil || string(data) != "png" {
		t.Fatalf("second Render() = %q, %v", data, err)
	}
	if browserStarts.Load() != 1 || pageStarts.Load() != 2 {
		t.Fatalf("browser starts = %d, page starts = %d; want 1, 2", browserStarts.Load(), pageStarts.Load())
	}
	closeService(t, service)
}

func TestServiceRebuildsCrashedBrowser(t *testing.T) {
	var browserStarts, pageStarts atomic.Int32
	factory := func(context.Context) (Browser, error) {
		browserNumber := browserStarts.Add(1)
		browser := &fakeBrowser{done: make(chan struct{})}
		browser.newPage = func() Page {
			pageStarts.Add(1)
			return &fakePage{render: func(context.Context, api.Request) ([]byte, error) {
				if browserNumber == 1 {
					close(browser.done)
					return nil, ErrBrowserCrashed
				}
				return []byte("png"), nil
			}}
		}
		return browser, nil
	}
	service := startService(t, testConfig(), factory)
	_, err := service.Render(context.Background(), api.Request{HTML: "crash"})
	assertErrorCode(t, err, api.CodeBrowserUnavailable)
	data, err := service.Render(context.Background(), api.Request{HTML: "ok"})
	if err != nil || string(data) != "png" {
		t.Fatalf("second Render() = %q, %v", data, err)
	}
	if browserStarts.Load() != 2 || pageStarts.Load() != 2 {
		t.Fatalf("browser starts = %d, page starts = %d; want 2, 2", browserStarts.Load(), pageStarts.Load())
	}
	closeService(t, service)
}

func TestServiceCloseWaitsForActiveRenderAndRejectsNewWork(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	factory := func(context.Context) (Browser, error) {
		browser := &fakeBrowser{done: make(chan struct{})}
		browser.newPage = func() Page {
			return &fakePage{render: func(context.Context, api.Request) ([]byte, error) {
				started <- struct{}{}
				<-release
				return []byte("png"), nil
			}}
		}
		return browser, nil
	}
	service := startService(t, testConfig(), factory)
	renderDone := make(chan error, 1)
	go func() {
		_, err := service.Render(context.Background(), api.Request{HTML: "active"})
		renderDone <- err
	}()
	<-started
	closeDone := make(chan error, 1)
	go func() { closeDone <- service.Close(context.Background()) }()
	select {
	case err := <-closeDone:
		t.Fatalf("Close() returned before active render finished: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	_, err := service.Render(context.Background(), api.Request{HTML: "new"})
	assertErrorCode(t, err, api.CodeUnavailable)
	close(release)
	if err := <-renderDone; err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if err := <-closeDone; err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func TestServiceAppliesBrowserStartTimeout(t *testing.T) {
	factory := func(ctx context.Context) (Browser, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 100*time.Millisecond {
			return nil, errors.New("browser factory did not receive startup deadline")
		}
		browser := &fakeBrowser{done: make(chan struct{})}
		browser.newPage = func() Page {
			return &fakePage{render: func(context.Context, api.Request) ([]byte, error) {
				return []byte("png"), nil
			}}
		}
		return browser, nil
	}
	cfg := testConfig()
	cfg.BrowserStartTimeout = 50 * time.Millisecond
	service := startService(t, cfg, factory)
	closeService(t, service)
}

func TestServiceStartFailureCanBeRetried(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	factory := func(context.Context) (Browser, error) {
		if fail.Load() {
			return nil, errors.New("synthetic startup failure")
		}
		browser := &fakeBrowser{done: make(chan struct{})}
		browser.newPage = func() Page {
			return &fakePage{render: func(context.Context, api.Request) ([]byte, error) {
				return []byte("png"), nil
			}}
		}
		return browser, nil
	}

	service := NewService(factory, testConfig(), testLogger(), NewMetrics(prometheus.NewRegistry()))
	if err := service.Start(context.Background()); err == nil {
		t.Fatal("first Start() unexpectedly succeeded")
	}

	fail.Store(false)
	if err := service.Start(context.Background()); err != nil {
		t.Fatalf("second Start() error = %v", err)
	}
	closeService(t, service)
}

func TestServiceCloseReturnsWhenWorkerExceedsDeadline(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	factory := func(context.Context) (Browser, error) {
		browser := &fakeBrowser{done: make(chan struct{})}
		browser.newPage = func() Page {
			return &fakePage{render: func(context.Context, api.Request) ([]byte, error) {
				started <- struct{}{}
				<-release
				return []byte("png"), nil
			}}
		}
		return browser, nil
	}

	service := startService(t, testConfig(), factory)
	renderDone := make(chan error, 1)
	go func() {
		_, err := service.Render(context.Background(), api.Request{HTML: "blocked"})
		renderDone <- err
	}()
	<-started

	closeCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := service.Close(closeCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Close() error = %v, want context deadline exceeded", err)
	}

	close(release)
	select {
	case <-renderDone:
	case <-time.After(time.Second):
		t.Fatal("render worker did not finish after release")
	}
}

func TestBrowserManagerDoesNotRestartAfterClose(t *testing.T) {
	var starts atomic.Int32
	factory := func(context.Context) (Browser, error) {
		starts.Add(1)
		browser := &fakeBrowser{done: make(chan struct{})}
		browser.newPage = func() Page { return &fakePage{} }
		return browser, nil
	}
	manager := &browserManager{factory: factory, metrics: NewMetrics(prometheus.NewRegistry()), startTimeout: time.Second}
	slot, err := manager.newPage(context.Background())
	if err != nil {
		t.Fatalf("newPage() error = %v", err)
	}
	if err := slot.page.Close(); err != nil {
		t.Fatal(err)
	}
	if err := manager.close(); err != nil {
		t.Fatalf("close() error = %v", err)
	}
	if _, err := manager.newPage(context.Background()); !errors.Is(err, errBrowserManagerClosed) {
		t.Fatalf("newPage() after close error = %v, want errBrowserManagerClosed", err)
	}
	if starts.Load() != 1 {
		t.Fatalf("browser factory starts = %d, want 1", starts.Load())
	}
}

func TestBrowserManagerCloseDoesNotWaitForBrowserStart(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	browser := &fakeBrowser{done: make(chan struct{})}
	browser.newPage = func() Page { return &fakePage{} }
	factory := func(context.Context) (Browser, error) {
		close(entered)
		<-release
		return browser, nil
	}
	manager := &browserManager{factory: factory, metrics: NewMetrics(prometheus.NewRegistry()), startTimeout: time.Second}
	result := make(chan error, 1)
	go func() {
		_, err := manager.newPage(context.Background())
		result <- err
	}()
	<-entered
	closed := make(chan error, 1)
	go func() { closed <- manager.close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("close() blocked on an in-progress browser start")
	}
	close(release)
	select {
	case err := <-result:
		if !errors.Is(err, errBrowserManagerClosed) {
			t.Fatalf("newPage() error = %v, want errBrowserManagerClosed", err)
		}
	case <-time.After(time.Second):
		t.Fatal("newPage() did not finish")
	}
	if browser.closed.Load() != 1 {
		t.Fatalf("browser started after close was not released: closed=%d", browser.closed.Load())
	}
}

// TestServiceReadinessTracksPoolState pins the /readyz contract at the service
// layer: idle/busy worker counts follow real jobs, a dead Chromium instance
// flips the probe to not-ready, and a closed service never reports ready.
func TestServiceReadinessTracksPoolState(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	factory := func(context.Context) (Browser, error) {
		browser := &fakeBrowser{done: make(chan struct{})}
		browser.newPage = func() Page {
			return &fakePage{render: func(ctx context.Context, _ api.Request) ([]byte, error) {
				select {
				case started <- struct{}{}:
				default:
				}
				select {
				case <-release:
					return []byte("png"), nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}}
		}
		return browser, nil
	}
	cfg := Config{Concurrency: 1, QueueSize: 2, BrowserStartTimeout: time.Second}
	service := NewService(factory, cfg, testLogger(), NewMetrics(prometheus.NewRegistry()))

	state := service.Readiness()
	if state.Ready || state.Reason != "renderer is not started" || state.Workers != 1 {
		t.Fatalf("before Start readiness = %+v, want not started with one worker", state)
	}
	if state.IdleWorkers != 0 || state.BusyWorkers != 0 {
		t.Fatalf("before Start counters = idle %d busy %d, want zero", state.IdleWorkers, state.BusyWorkers)
	}

	if err := service.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	state = service.Readiness()
	if !state.Ready || state.Status != "ready" || state.Reason != "" {
		t.Fatalf("after Start readiness = %+v, want ready", state)
	}
	if !state.BrowserAlive || state.BrowserGeneration == 0 {
		t.Fatalf("after Start browser = alive %v generation %d", state.BrowserAlive, state.BrowserGeneration)
	}
	if state.IdleWorkers != 1 || state.BusyWorkers != 0 {
		t.Fatalf("after Start counters = idle %d busy %d, want 1/0", state.IdleWorkers, state.BusyWorkers)
	}

	rendered := make(chan error, 1)
	go func() {
		_, err := service.Render(context.Background(), api.Request{HTML: "ok"})
		rendered <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("render did not reach the page")
	}
	waitFor(t, func() bool { return service.Readiness().IdleWorkers == 0 })
	state = service.Readiness()
	if !state.Ready || state.BusyWorkers != 1 {
		t.Fatalf("while rendering readiness = %+v, want ready with one busy worker", state)
	}

	close(release)
	if err := <-rendered; err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	waitFor(t, func() bool { return service.Readiness().IdleWorkers == 1 })

	service.manager.mu.Lock()
	browser := service.manager.browser
	service.manager.mu.Unlock()
	if browser == nil {
		t.Fatal("browser was not retained by the manager")
	}
	if err := browser.Close(); err != nil {
		t.Fatalf("browser Close() error = %v", err)
	}
	state = service.Readiness()
	if state.Ready || state.BrowserAlive || state.Reason != "chromium browser is not running" {
		t.Fatalf("after browser death readiness = %+v, want not ready", state)
	}

	closeService(t, service)
	state = service.Readiness()
	if state.Ready || state.Reason != "renderer is closed" {
		t.Fatalf("after Close readiness = %+v, want closed", state)
	}
}

func assertErrorCode(t *testing.T, err error, code string) {
	t.Helper()
	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Code != code {
		t.Fatalf("error = %#v, want code %q", err, code)
	}
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("condition was not met before deadline")
}

func TestServiceCloseOverdueWorkerReclaimsPageOnExit(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	var page *fakePage
	var browser *fakeBrowser
	factory := func(context.Context) (Browser, error) {
		browser = &fakeBrowser{done: make(chan struct{})}
		browser.newPage = func() Page {
			page = &fakePage{render: func(context.Context, api.Request) ([]byte, error) {
				started <- struct{}{}
				<-release
				return []byte("png"), nil
			}}
			return page
		}
		return browser, nil
	}

	service := startService(t, testConfig(), factory)
	go func() {
		_, _ = service.Render(context.Background(), api.Request{HTML: "blocked"})
	}()
	<-started

	closeCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := service.Close(closeCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Close() error = %v, want context deadline exceeded", err)
	}
	if browser.closed.Load() != 1 {
		t.Fatalf("browser closed = %d, want 1 immediately on Close deadline", browser.closed.Load())
	}
	if page.closed.Load() != 0 {
		t.Fatalf("page closed = %d while worker still running, want 0", page.closed.Load())
	}

	close(release)
	waitCtx, waitCancel := context.WithTimeout(context.Background(), time.Second)
	defer waitCancel()
	if err := service.WaitWorkers(waitCtx); err != nil {
		t.Fatalf("WaitWorkers() error = %v", err)
	}
	if page.closed.Load() != 1 {
		t.Fatalf("overdue worker did not close its page on exit: closed=%d", page.closed.Load())
	}
}

func TestServiceRecoversPageRenderPanicAsPageCrash(t *testing.T) {
	var pages atomic.Int32
	factory := func(context.Context) (Browser, error) {
		browser := &fakeBrowser{done: make(chan struct{})}
		browser.newPage = func() Page {
			id := pages.Add(1)
			return &fakePage{render: func(context.Context, api.Request) ([]byte, error) {
				if id == 1 {
					panic("unexpected provider page panic")
				}
				return []byte("recovered-png"), nil
			}}
		}
		return browser, nil
	}

	service := startService(t, testConfig(), factory)
	defer closeService(t, service)

	_, err := service.Render(context.Background(), api.Request{HTML: "<p>boom</p>"})
	assertErrorCode(t, err, api.CodePageCrashed)

	got, err := service.Render(context.Background(), api.Request{HTML: "<p>ok</p>"})
	if err != nil {
		t.Fatalf("subsequent Render() error = %v", err)
	}
	if string(got) != "recovered-png" || pages.Load() != 2 {
		t.Fatalf("got = %q, pages = %d; want recovered-png and page replacement", got, pages.Load())
	}
}

// TestServiceRecoversFromBrowserDeathOnNextRequest pins the documented crash
// deployment boundary: after the browser process dies on its own (no request in
// flight) /readyz turns 503 immediately, the service stays not-ready with no
// background watcher, and the next concurrent render requests lazily start a
// new browser generation, succeed, and flip /readyz back to 200.
func TestServiceRecoversFromBrowserDeathOnNextRequest(t *testing.T) {
	var browserStarts, pageStarts atomic.Int32
	var pagesMu sync.Mutex
	var createdPages []*fakePage
	var browsersMu sync.Mutex
	var createdBrowsers []*fakeBrowser
	factory := func(context.Context) (Browser, error) {
		browserStarts.Add(1)
		browser := &fakeBrowser{done: make(chan struct{})}
		browsersMu.Lock()
		createdBrowsers = append(createdBrowsers, browser)
		browsersMu.Unlock()
		browser.newPage = func() Page {
			pageStarts.Add(1)
			page := &fakePage{render: func(context.Context, api.Request) ([]byte, error) {
				return []byte("png"), nil
			}}
			pagesMu.Lock()
			createdPages = append(createdPages, page)
			pagesMu.Unlock()
			return page
		}
		return browser, nil
	}
	cfg := Config{Concurrency: 2, QueueSize: 4, BrowserStartTimeout: time.Second}
	service := startService(t, cfg, factory)
	defer closeService(t, service)
	handler := httpapi.NewHandler(service, httpapi.Config{
		MaxTimeout: 30 * time.Second, BodyLimit: 4096, Logger: testLogger(), Registry: prometheus.NewRegistry(),
	})
	readyz := func() (int, api.Readiness) {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		var state api.Readiness
		if err := json.Unmarshal(recorder.Body.Bytes(), &state); err != nil {
			t.Fatalf("decode /readyz body %q: %v", recorder.Body.String(), err)
		}
		return recorder.Code, state
	}

	status, before := readyz()
	if status != http.StatusOK || !before.Ready || !before.BrowserAlive || before.BrowserGeneration == 0 {
		t.Fatalf("initial /readyz = %d %+v, want ready with a live browser", status, before)
	}

	// Simulate Chromium dying on its own while no request is in flight.
	browsersMu.Lock()
	crashed := createdBrowsers[0]
	browsersMu.Unlock()
	close(crashed.done)
	status, dead := readyz()
	if status != http.StatusServiceUnavailable || dead.Ready || dead.BrowserAlive || dead.Reason != "chromium browser is not running" {
		t.Fatalf("/readyz after browser death = %d %+v, want 503 not ready", status, dead)
	}
	// There is deliberately no background recovery loop: the probe stays 503
	// until traffic arrives.
	time.Sleep(30 * time.Millisecond)
	if status, again := readyz(); status != http.StatusServiceUnavailable || again.BrowserAlive {
		t.Fatalf("/readyz without traffic = %d %+v, want 503 until the next request", status, again)
	}

	// The first post-crash requests (all workers) trigger one lazy rebuild.
	const requests = 3
	var wg sync.WaitGroup
	errs := make(chan error, requests)
	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/v1/render", strings.NewReader(`{"html":"<p>ok</p>"}`))
			request.Header.Set("Content-Type", "application/json")
			handler.ServeHTTP(recorder, request)
			if recorder.Code != http.StatusOK || recorder.Body.String() != "png" {
				errs <- fmt.Errorf("post-crash render status=%d body=%q", recorder.Code, recorder.Body.String())
				return
			}
			errs <- nil
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	if got := browserStarts.Load(); got != 2 {
		t.Fatalf("browser starts = %d, want 2 (one lazy rebuild, no start storm)", got)
	}
	if got := pageStarts.Load(); got != 4 {
		t.Fatalf("page starts = %d, want 4 (2 initial + 1 per worker on the new generation)", got)
	}
	status, after := readyz()
	if status != http.StatusOK || !after.Ready || !after.BrowserAlive || after.BrowserGeneration != before.BrowserGeneration+1 {
		t.Fatalf("/readyz after lazy recovery = %d %+v, want 200 with generation %d", status, after, before.BrowserGeneration+1)
	}
	pagesMu.Lock()
	oldClosed := 0
	for i := 0; i < 2; i++ {
		if createdPages[i].closed.Load() > 0 {
			oldClosed++
		}
	}
	pagesMu.Unlock()
	if oldClosed != 2 {
		t.Fatalf("crashed-generation pages closed = %d, want 2", oldClosed)
	}
}
