package renderer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

var (
	ErrPageCrashed          = errors.New("page crashed")
	ErrBrowserCrashed       = errors.New("browser crashed")
	errBrowserManagerClosed = errors.New("browser manager is closed")
)

type Page interface {
	Render(context.Context, api.Request) ([]byte, error)
	Close() error
}

type Browser interface {
	NewPage(context.Context) (Page, error)
	Done() <-chan struct{}
	Close() error
}

type BrowserFactory func(context.Context) (Browser, error)

type Config struct {
	Concurrency         int
	QueueSize           int
	BrowserStartTimeout time.Duration
}

type Service struct {
	factory BrowserFactory
	config  Config
	logger  *slog.Logger
	metrics *Metrics
	manager *browserManager

	jobs     chan renderJob
	queueLen atomic.Int64
	// idleWorkers counts workers currently waiting for a job. It is seeded with
	// the configured concurrency when Start succeeds and updated by each worker
	// around every job, so /readyz can report avail/idle capacity without
	// inspecting worker goroutines.
	idleWorkers atomic.Int64
	forceCtx    context.Context
	force       context.CancelFunc
	wg          sync.WaitGroup

	mu      sync.RWMutex
	started bool
	closed  bool
}

type renderJob struct {
	ctx      context.Context
	req      api.Request
	enqueued time.Time
	result   chan renderResult
}

type renderResult struct {
	data []byte
	err  error
}

type pageSlot struct {
	page       Page
	generation uint64
	// index is the slot (and therefore page) identity used by the diagnostic
	// build. It is stable for the lifetime of the worker even when a crashed
	// page is recreated.
	index int
}

func NewService(factory BrowserFactory, cfg Config, logger *slog.Logger, metrics *Metrics) *Service {
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 1
	}
	if cfg.QueueSize < 0 {
		cfg.QueueSize = 0
	}
	if cfg.BrowserStartTimeout <= 0 {
		cfg.BrowserStartTimeout = 15 * time.Second
	}
	if logger == nil {
		logger = slog.Default()
	}
	forceCtx, force := context.WithCancel(context.Background())
	service := &Service{
		factory:  factory,
		config:   cfg,
		logger:   logger,
		metrics:  metrics,
		jobs:     make(chan renderJob, cfg.QueueSize),
		forceCtx: forceCtx,
		force:    force,
	}
	service.manager = &browserManager{factory: factory, metrics: metrics, startTimeout: cfg.BrowserStartTimeout, baseCtx: forceCtx}
	return service
}

func (s *Service) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.closed || s.started {
		s.mu.Unlock()
		return fmt.Errorf("renderer service cannot be started")
	}
	s.started = true
	s.mu.Unlock()

	slots := make([]pageSlot, 0, s.config.Concurrency)
	for i := 0; i < s.config.Concurrency; i++ {
		slot, err := s.manager.newPage(ctx)
		if err != nil {
			for _, created := range slots {
				_ = created.page.Close()
			}
			_ = s.manager.reset()
			s.mu.Lock()
			s.started = false
			s.mu.Unlock()
			return fmt.Errorf("create browser page %d: %w", i+1, err)
		}
		slot.index = i
		slots = append(slots, slot)
	}
	s.idleWorkers.Store(int64(len(slots)))
	for _, slot := range slots {
		s.wg.Add(1)
		go s.worker(slot)
	}
	s.logger.Info("renderer started", "concurrency", s.config.Concurrency, "queue_size", s.config.QueueSize)
	return nil
}

func (s *Service) Render(ctx context.Context, req api.Request) (data []byte, err error) {
	start := time.Now()
	defer func() { s.metrics.observe(start, err) }()

	jobCtx, cancel := context.WithCancel(ctx)
	stopForce := context.AfterFunc(s.forceCtx, cancel)
	defer stopForce()
	defer cancel()
	job := renderJob{ctx: jobCtx, req: req, enqueued: time.Now(), result: make(chan renderResult, 1)}

	s.mu.RLock()
	if !s.started || s.closed {
		s.mu.RUnlock()
		return nil, &api.Error{Code: api.CodeUnavailable, Message: "renderer is not accepting requests"}
	}
	select {
	case <-jobCtx.Done():
		s.mu.RUnlock()
		return nil, mapError(jobCtx.Err())
	default:
	}
	s.queueLen.Add(1)
	s.metrics.queue.Inc()
	select {
	case s.jobs <- job:
		s.mu.RUnlock()
	default:
		s.queueLen.Add(-1)
		s.metrics.queue.Dec()
		s.mu.RUnlock()
		return nil, &api.Error{Code: api.CodeQueueFull, Message: "render queue is full"}
	}

	select {
	case result := <-job.result:
		return result.data, result.err
	case <-jobCtx.Done():
		return nil, mapError(jobCtx.Err())
	}
}

func (s *Service) worker(slot pageSlot) {
	defer s.wg.Done()
	defer func() {
		if slot.page != nil {
			_ = slot.page.Close()
		}
	}()
	for job := range s.jobs {
		s.idleWorkers.Add(-1)
		s.handleJob(&slot, job)
		s.idleWorkers.Add(1)
	}
	// The worker has left the pool; the seed must not keep counting it idle.
	s.idleWorkers.Add(-1)
}

// handleJob runs one queued request on the worker's page. The slot is passed
// by pointer so a page recreated here is reused by the next iteration.
func (s *Service) handleJob(slot *pageSlot, job renderJob) {
	s.queueLen.Add(-1)
	s.metrics.queue.Dec()
	var queueWait time.Duration
	if !job.enqueued.IsZero() {
		queueWait = time.Since(job.enqueued)
		s.metrics.observeQueueWait(queueWait)
	}
	if err := job.ctx.Err(); err != nil {
		job.result <- renderResult{err: mapError(err)}
		return
	}

	if slot.page == nil || slot.generation != s.manager.currentGeneration() || s.manager.browserStopped(slot.generation) {
		if slot.page != nil {
			_ = slot.page.Close()
			slot.page = nil
		}
		recovered, err := s.manager.newPage(job.ctx)
		if err != nil {
			s.logger.Error("browser page recovery failed", "error", err)
			job.result <- renderResult{err: &api.Error{Code: api.CodeBrowserUnavailable, Message: "browser is unavailable"}}
			return
		}
		recovered.index = slot.index
		*slot = recovered
	}

	s.metrics.active.Inc()
	renderStart := time.Now()
	data, renderErr := renderOnPage(slot.page, withStageWorker(job.ctx, slot.index), job.req, s.logger)
	s.metrics.active.Dec()
	stageJobDone(slot.index, len(job.req.HTML), len(data), queueWait, time.Since(renderStart), renderErr)
	if renderErr != nil {
		switch {
		case errors.Is(renderErr, ErrBrowserCrashed), s.manager.browserStopped(slot.generation):
			s.logger.Warn("browser crashed; invalidating browser and its pages")
			s.manager.invalidate(slot.generation)
			_ = slot.page.Close()
			slot.page = nil
			renderErr = mapError(ErrBrowserCrashed)
		case errors.Is(renderErr, ErrPageCrashed):
			s.logger.Warn("page crashed; recreating it for the next request")
			_ = slot.page.Close()
			slot.page = nil
			renderErr = mapError(ErrPageCrashed)
		default:
			renderErr = mapError(renderErr)
		}
	}
	job.result <- renderResult{data: data, err: renderErr}
}

func renderOnPage(page Page, ctx context.Context, req api.Request, logger *slog.Logger) (data []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			if logger != nil {
				logger.Error("render page panicked", "panic", r, "stack", string(debug.Stack()))
			}
			err = ErrPageCrashed
		}
	}()
	return page.Render(ctx, req)
}

// Close 停止接收新请求并排空工作队列。
//
// 超期回收契约：若 ctx 在所有 worker 退出前到期，Close 会触发强制取消上下文、
// 关闭底层 Browser（并禁止后续重建）后立即返回 ctx.Err()，不会无限期阻塞。
// 此时若仍有未响应取消而滞留的 worker，其所持 Page 的生命周期归该 worker 自身：
// 待其最终从 Page.Render 返回并退出循环时，由 worker 的 defer 自动调用
// Page.Close() 完成回收；调用方若需异步等待滞留 worker 彻底退出，可调用 WaitWorkers。
func (s *Service) Close(ctx context.Context) error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.jobs)
	}
	s.mu.Unlock()

	if err := s.WaitWorkers(ctx); err != nil {
		s.force()
		_ = s.manager.close()
		return err
	}
	s.force()
	return s.manager.close()
}

// WaitWorkers 等待全部渲染 worker 退出（含 Close 超期后滞留的 worker），或直到 ctx 结束。
func (s *Service) WaitWorkers(ctx context.Context) error {
	workersDone := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(workersDone)
	}()
	select {
	case <-workersDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Readiness reports the live pool state used by GET /readyz. It exposes only
// counters and the browser generation: no configuration, filesystem path, or
// page content leaves the service. Ready requires a started, open service with
// a live Chromium instance; a crashed browser makes the probe return not-ready
// until the manager starts a new generation.
func (s *Service) Readiness() api.Readiness {
	s.mu.RLock()
	started, closed := s.started, s.closed
	s.mu.RUnlock()

	browserAlive, generation := s.manager.health()
	workers := s.config.Concurrency
	idle, busy := 0, 0
	if started && !closed {
		idle = int(s.idleWorkers.Load())
		if idle < 0 {
			idle = 0
		}
		if idle > workers {
			idle = workers
		}
		busy = workers - idle
	}
	queued := s.queueLen.Load()
	if queued < 0 {
		queued = 0
	}
	state := api.Readiness{
		Workers: workers, IdleWorkers: idle, BusyWorkers: busy,
		Queued: int(queued), BrowserAlive: browserAlive, BrowserGeneration: generation,
	}
	switch {
	case closed:
		state.Reason = "renderer is closed"
	case !started:
		state.Reason = "renderer is not started"
	case workers <= 0:
		state.Reason = "renderer has no workers"
	case !browserAlive:
		state.Reason = "chromium browser is not running"
	}
	state.Ready = state.Reason == ""
	state.Status = "not_ready"
	if state.Ready {
		state.Status = "ready"
	}
	return state
}

func mapError(err error) error {
	if err == nil {
		return nil
	}
	var apiErr *api.Error
	if errors.As(err, &apiErr) {
		return err
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return &api.Error{Code: api.CodeTimeout, Message: "render exceeded its deadline"}
	case errors.Is(err, ErrPageCrashed):
		return &api.Error{Code: api.CodePageCrashed, Message: "browser page crashed"}
	case errors.Is(err, ErrBrowserCrashed):
		return &api.Error{Code: api.CodeBrowserUnavailable, Message: "browser crashed"}
	case errors.Is(err, context.Canceled):
		return &api.Error{Code: api.CodeUnavailable, Message: "render was canceled"}
	default:
		return fmt.Errorf("render page: %w", err)
	}
}

type browserManager struct {
	factory      BrowserFactory
	metrics      *Metrics
	startTimeout time.Duration

	// baseCtx bounds how long the shared browser may take to start. It is the
	// service lifetime context, not any single caller's context: a caller that
	// times out or cancels while the browser is starting must not abort the
	// start that the whole pool shares. Nil falls back to context.Background().
	baseCtx context.Context

	mu         sync.Mutex
	startMu    sync.Mutex
	browser    Browser
	generation uint64
	closed     bool
}

func (m *browserManager) newPage(ctx context.Context) (pageSlot, error) {
	// Serialize page acquisition without holding mu: starting a browser can
	// block for seconds, and close/generation queries must not wait on it.
	m.startMu.Lock()
	defer m.startMu.Unlock()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return pageSlot{}, errBrowserManagerClosed
	}
	browser := m.browser
	generation := m.generation
	if browser != nil && done(browser.Done()) {
		_ = browser.Close()
		browser = nil
		m.browser = nil
	}
	m.mu.Unlock()

	if browser == nil {
		baseCtx := m.baseCtx
		if baseCtx == nil {
			baseCtx = context.Background()
		}
		browserStartCtx, cancelStart := context.WithTimeout(baseCtx, m.startTimeout)
		started, err := m.factory(browserStartCtx)
		cancelStart()
		if err != nil {
			return pageSlot{}, fmt.Errorf("start browser: %w", err)
		}
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			_ = started.Close()
			return pageSlot{}, errBrowserManagerClosed
		}
		m.browser = started
		m.generation++
		generation = m.generation
		m.mu.Unlock()
		m.metrics.browserStarts.Inc()
		browser = started
	}
	if err := ctx.Err(); err != nil {
		// The shared browser is up, but this caller already gave up waiting.
		// Keep the browser for later requests and report its own cancellation.
		return pageSlot{}, err
	}
	pageCtx, cancelPage := context.WithTimeout(ctx, m.startTimeout)
	defer cancelPage()
	page, err := browser.NewPage(pageCtx)
	if err != nil {
		if ctx.Err() == nil {
			// Only a real browser failure invalidates the shared browser; a
			// caller cancellation or short timeout must not tear down the pool.
			m.mu.Lock()
			if m.browser == browser {
				_ = browser.Close()
				m.browser = nil
			}
			m.mu.Unlock()
		}
		return pageSlot{}, fmt.Errorf("create page: %w", err)
	}
	return pageSlot{page: page, generation: generation}, nil
}

func (m *browserManager) currentGeneration() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.generation
}

func (m *browserManager) browserStopped(generation uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return generation != m.generation || m.browser == nil || done(m.browser.Done())
}

// health reports whether the current browser process is still alive. A closed
// manager or a nil browser is not alive; the generation is returned either way
// so a crashed generation can be told apart from a never-started one.
func (m *browserManager) health() (alive bool, generation uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.browser == nil {
		return false, m.generation
	}
	return !done(m.browser.Done()), m.generation
}

func (m *browserManager) invalidate(generation uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if generation != m.generation {
		return
	}
	if m.browser != nil {
		_ = m.browser.Close()
	}
	m.browser = nil
}

func (m *browserManager) reset() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closeBrowser()
}

func (m *browserManager) close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return m.closeBrowser()
}

func (m *browserManager) closeBrowser() error {
	if m.browser == nil {
		return nil
	}
	err := m.browser.Close()
	m.browser = nil
	return err
}

func done(channel <-chan struct{}) bool {
	select {
	case <-channel:
		return true
	default:
		return false
	}
}
