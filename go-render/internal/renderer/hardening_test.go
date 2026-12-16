package renderer

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

type rendererLogRecord struct {
	msg   string
	attrs map[string]any
}

type rendererLogCapture struct {
	mu      sync.Mutex
	records []rendererLogRecord
}

func (l *rendererLogCapture) Enabled(context.Context, slog.Level) bool { return true }

func (l *rendererLogCapture) Handle(_ context.Context, r slog.Record) error {
	attrs := make(map[string]any)
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	l.mu.Lock()
	l.records = append(l.records, rendererLogRecord{msg: r.Message, attrs: attrs})
	l.mu.Unlock()
	return nil
}

func (l *rendererLogCapture) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *rendererLogCapture) WithGroup(string) slog.Handler      { return l }

func (l *rendererLogCapture) find(msg string) (rendererLogRecord, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, record := range l.records {
		if record.msg == msg {
			return record, true
		}
	}
	return rendererLogRecord{}, false
}

// A caller that times out or cancels while the shared browser is starting must
// get its own context error, but the started browser must stay installed and
// be reused by the next caller instead of being torn down or started twice.
func TestBrowserManagerBrowserStartIsolatedFromCallerCancellation(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var starts atomic.Int32
	browser := &fakeBrowser{done: make(chan struct{})}
	browser.newPage = func() Page { return &fakePage{} }
	factory := func(ctx context.Context) (Browser, error) {
		starts.Add(1)
		close(entered)
		<-release
		if err := ctx.Err(); err != nil {
			t.Errorf("factory context was canceled by the caller: %v", err)
		}
		return browser, nil
	}
	manager := &browserManager{factory: factory, metrics: NewMetrics(prometheus.NewRegistry()), startTimeout: time.Second}

	callerCtx, cancelCaller := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() {
		_, err := manager.newPage(callerCtx)
		first <- err
	}()
	<-entered
	cancelCaller()
	close(release)
	select {
	case err := <-first:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("newPage() error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("newPage() did not return after the browser start finished")
	}

	slot, err := manager.newPage(context.Background())
	if err != nil {
		t.Fatalf("newPage() after caller cancellation error = %v", err)
	}
	if starts.Load() != 1 {
		t.Fatalf("browser factory starts = %d, want 1 (shared browser reused)", starts.Load())
	}
	if browser.closed.Load() != 0 {
		t.Fatalf("shared browser closed after caller cancellation: closed=%d", browser.closed.Load())
	}
	_ = slot.page.Close()
	_ = manager.close()
}

// A newPage failure caused by the caller going away must not invalidate the
// shared browser; only a genuine browser failure does.
func TestBrowserManagerCallerTimeoutKeepsSharedBrowser(t *testing.T) {
	pageStarted := make(chan struct{})
	var calls atomic.Int32
	slow := &blockingNewPageBrowser{done: make(chan struct{}), started: pageStarted, calls: &calls}
	factory := func(context.Context) (Browser, error) { return slow, nil }
	manager := &browserManager{factory: factory, metrics: NewMetrics(prometheus.NewRegistry()), startTimeout: time.Second}

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := manager.newPage(ctx)
		result <- err
	}()
	select {
	case <-pageStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("browser.NewPage was not called")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("newPage() error = %v, want context.DeadlineExceeded", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("newPage() did not return")
	}
	if slow.closed.Load() != 0 {
		t.Fatalf("caller deadline closed the shared browser: closed=%d", slow.closed.Load())
	}
	// The shared browser is still installed for the next caller.
	slot, err := manager.newPage(context.Background())
	if err != nil {
		t.Fatalf("newPage() after caller timeout error = %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("NewPage calls = %d, want 2 (same browser reused)", calls.Load())
	}
	_ = slot.page.Close()
	_ = manager.close()
}

// blockingNewPageBrowser is a Browser whose first NewPage blocks until the
// page context ends, so a test can expire the caller context mid-creation.
type blockingNewPageBrowser struct {
	done    chan struct{}
	started chan struct{}
	calls   *atomic.Int32
	closed  atomic.Int32
}

func (b *blockingNewPageBrowser) NewPage(ctx context.Context) (Page, error) {
	if b.calls.Add(1) == 1 {
		close(b.started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &fakePage{}, nil
}

func (b *blockingNewPageBrowser) Done() <-chan struct{} { return b.done }

func (b *blockingNewPageBrowser) Close() error {
	b.closed.Add(1)
	return nil
}

func TestRenderOnPagePanicLogsStackAndReturnsPageCrashed(t *testing.T) {
	logs := &rendererLogCapture{}
	page := &fakePage{render: func(context.Context, api.Request) ([]byte, error) {
		panic("page boom")
	}}
	_, err := renderOnPage(page, context.Background(), api.Request{HTML: "<p>x</p>"}, slog.New(logs))
	if !errors.Is(err, ErrPageCrashed) {
		t.Fatalf("renderOnPage() error = %v, want ErrPageCrashed", err)
	}
	record, ok := logs.find("render page panicked")
	if !ok {
		t.Fatal("render page panic was not logged")
	}
	stack, _ := record.attrs["stack"].(string)
	if !strings.Contains(stack, "goroutine ") {
		t.Fatalf("stack attr = %q, want a goroutine trace", stack)
	}
	if got := record.attrs["panic"]; got != "page boom" {
		t.Fatalf("panic attr = %v, want page boom", got)
	}
}

// A panic inside the webpage executor must fail only that request with
// CodeInternal and leave the worker alive for the next job.
func TestWebpageWorkerRecoversFromInspectPanic(t *testing.T) {
	logs := &rendererLogCapture{}
	fake := newFakeWebpageExecutor()
	fake.respond = func(_ context.Context, req api.WebpageRequest) (api.WebpageResponse, error) {
		if strings.Contains(req.URL, "boom") {
			panic("inspect boom")
		}
		return api.WebpageResponse{URL: req.URL, StatusCode: 200, Text: "ok"}, nil
	}
	service := newWebpageService(context.Background(), WebpageServiceConfig{
		AllowedPorts: []int{443},
		Concurrency:  1,
		QueueSize:    4,
		Logger:       slog.New(logs),
	}, func(context.Context, WebpageBrowserConfig) (WebpageExecutor, error) {
		return fake, nil
	})
	if err := service.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })

	_, err := service.Inspect(context.Background(), api.WebpageRequest{URL: "https://example.com/boom"})
	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Code != api.CodeInternal {
		t.Fatalf("panic request error = %v, want internal", err)
	}
	record, ok := logs.find("webpage inspection panicked")
	if !ok {
		t.Fatal("webpage inspect panic was not logged")
	}
	stack, _ := record.attrs["stack"].(string)
	if !strings.Contains(stack, "goroutine ") {
		t.Fatalf("stack attr = %q, want a goroutine trace", stack)
	}

	response, err := service.Inspect(context.Background(), api.WebpageRequest{URL: "https://example.com/ok"})
	if err != nil || response.StatusCode != 200 || response.Text != "ok" {
		t.Fatalf("post-panic request = %+v, %v; worker must survive", response, err)
	}
}

// dialUpstreamProxy must return promptly when the request context deadline
// expires, both for a plain HTTP proxy that never answers the CONNECT
// handshake and for a TLS proxy that never completes the handshake.
func TestDialUpstreamProxyHonorsContextDeadline(t *testing.T) {
	for _, scheme := range []string{"http", "https"} {
		t.Run(scheme, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = listener.Close() })
			accepted := make(chan net.Conn, 1)
			go func() {
				conn, err := listener.Accept()
				if err == nil {
					accepted <- conn
				}
			}()
			proxyURL, err := url.Parse(scheme + "://" + listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			proxy := &ssrfProxy{policy: NetworkPolicy{UpstreamProxy: proxyURL}}
			ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
			defer cancel()
			start := time.Now()
			conn, err := proxy.dialUpstreamProxy(ctx, "example.com:443")
			elapsed := time.Since(start)
			if err == nil {
				_ = conn.Close()
				t.Fatal("dialUpstreamProxy() succeeded against a silent upstream proxy")
			}
			if elapsed > 3*time.Second {
				t.Fatalf("dialUpstreamProxy() blocked %v despite a 150ms context deadline", elapsed)
			}
			select {
			case c := <-accepted:
				_ = c.Close()
			case <-time.After(time.Second):
			}
		})
	}
}

// A canceled context without a deadline must interrupt the CONNECT handshake
// immediately instead of blocking until the fallback deadline.
func TestDialUpstreamProxyHonorsContextCancellation(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	proxyURL, err := url.Parse("http://" + listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	proxy := &ssrfProxy{policy: NetworkPolicy{UpstreamProxy: proxyURL}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		conn, err := proxy.dialUpstreamProxy(ctx, "example.com:443")
		if err == nil {
			_ = conn.Close()
		}
		done <- err
	}()
	select {
	case c := <-accepted:
		t.Cleanup(func() { _ = c.Close() })
	case <-time.After(2 * time.Second):
		t.Fatal("upstream proxy never accepted the connection")
	}
	// Let the CONNECT request be written and the read block on the silent peer.
	time.Sleep(50 * time.Millisecond)
	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("dialUpstreamProxy() succeeded against a silent upstream proxy")
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("dialUpstreamProxy() error = %v, want context.Canceled", err)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("dialUpstreamProxy() blocked %v after cancellation", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("dialUpstreamProxy() did not return promptly after context cancellation")
	}
}
