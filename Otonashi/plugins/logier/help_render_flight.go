package logier

// help_render_flight.go merges concurrent renders of the same finished help
// page. Every event still computes its own visible menu, page split, HTML,
// target and At segment; only the PNG bytes of an identical (HTML, options)
// pair are shared. The cache key remains helpImageKey, so a permission,
// account material or catalogue change changes the HTML and neither joins nor
// reuses the old page. The flight key adds the bot account id, keeping
// cross-account in-progress work separate even though the final cache is still
// shared by identical HTML.
//
// A flight is owned by the plugin generation that created it. Stop closes the
// generation, cancels the shared render context, wakes every waiter and waits
// for the render goroutine. A flight whose waiters all leave is removed and
// canceled immediately; if its render later finishes, the identity check in
// finish prevents the stale bytes from entering the cache or satisfying a
// newer flight.

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"sync"
)

var (
	errHelpRenderFlowsClosed = errors.New("help render flows are closed")
	// errHelpRenderPanicked is the fixed diagnostic for a renderer panic. The
	// recovered value is deliberately dropped: it can carry arbitrary caller
	// data, and the waiter only needs a stable error to leave the flight.
	errHelpRenderPanicked = errors.New("help render panicked")
)

type helpRenderFlows struct {
	mu         sync.Mutex
	flights    map[string]*helpRenderFlight
	ctx        context.Context
	cancel     context.CancelFunc
	logger     *slog.Logger
	bound      bool
	closed     bool
	generation uint64
	wg         sync.WaitGroup
}

type helpRenderFlight struct {
	key        string
	generation uint64
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	finish     sync.Once
	waiters    int
	finished   bool
	image      []byte
	text       string
	err        error
}

func newHelpRenderFlows(logger *slog.Logger) *helpRenderFlows {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &helpRenderFlows{
		flights:    map[string]*helpRenderFlight{},
		ctx:        ctx,
		cancel:     cancel,
		logger:     logger,
		generation: 1,
	}
}

// bind attaches the flows to the plugin lifetime context supplied by Start.
// Handler calls made before Start (package tests) keep the background context
// until Stop closes the plugin explicitly. A restart after Stop reopens the
// flows on the new lifetime context; an already running bind is a no-op.
func (f *helpRenderFlows) bind(parent context.Context) {
	if parent == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.flights) > 0 {
		return
	}
	if f.closed {
		f.closed = false
		f.bound = true
		f.generation++
		f.ctx, f.cancel = context.WithCancel(parent)
		return
	}
	if f.bound {
		return
	}
	f.cancel()
	f.ctx, f.cancel = context.WithCancel(parent)
	f.bound = true
}

func helpRenderFlightKey(accountID int64, imageKey string) string {
	return strconv.FormatInt(accountID, 10) + "\x00" + imageKey
}

// join returns the current flight for key or installs the caller as leader.
// The boolean pair is (leader, admitted); a closed flow admits nobody.
func (f *helpRenderFlows) join(key string) (*helpRenderFlight, bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil, false, false
	}
	if flight, ok := f.flights[key]; ok {
		flight.waiters++
		return flight, false, true
	}
	flight := &helpRenderFlight{key: key, generation: f.generation, done: make(chan struct{}), waiters: 1}
	flight.ctx, flight.cancel = context.WithCancel(f.ctx)
	f.flights[key] = flight
	return flight, true, true
}

// start runs the leader's render on a plugin-scoped context. The caller's
// event context is deliberately not used: one waiter canceling must not
// invalidate the result another active waiter is about to receive.
//
// The render runs in its own goroutine, so a renderer panic cannot be caught by
// the plugin dispatcher's handler-level recover. It is recovered here and ends
// the flight through the same error result a failed render uses: every waiter
// leaves promptly, the failed page never enters the cache, and later requests
// can retry. The log line is fixed; neither the log nor the returned error
// carries the recovered value.
func (f *helpRenderFlows) start(flight *helpRenderFlight, render func(context.Context)) bool {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return false
	}
	f.wg.Add(1)
	f.mu.Unlock()
	go func() {
		defer f.wg.Done()
		defer func() {
			if recovered := recover(); recovered != nil {
				f.logger.Error("help render panicked")
				f.finish(flight.key, flight, nil, "", errHelpRenderPanicked, nil)
			}
		}()
		render(flight.ctx)
	}()
	return true
}

// finish publishes one result exactly once and removes the flight if it is
// still the current generation for key. Successful bytes are inserted into the
// image cache before done is closed, so a request arriving at the completion
// boundary cannot miss a page that is already available. cacheable is true
// only for the current, non-closed flight with a non-empty image; a stale
// flight that was already removed must not poison the image cache.
func (f *helpRenderFlows) finish(key string, flight *helpRenderFlight, image []byte, text string, err error, cache func([]byte)) bool {
	cacheable := false
	flight.finish.Do(func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		current := f.flights[key] == flight
		if current {
			delete(f.flights, key)
		}
		closed := f.closed
		cacheable = current && !closed && flight.generation == f.generation && err == nil && len(image) > 0
		if cacheable && cache != nil {
			cache(image)
		}
		flight.image = image
		flight.text = text
		flight.err = err
		flight.finished = true
		// The result is published and this flight's render has already
		// returned (a cache hit never started one), so its child context has
		// no remaining consumer. Cancel before waking waiters so a completion
		// observer always sees the released context. cancel is idempotent
		// with leave and close.
		flight.cancel()
		close(flight.done)
	})
	return cacheable
}

// leave drops one waiter. The last waiter of an unfinished flight cancels the
// render as soon as nobody can consume it; the render goroutine still exits
// through its context and finish is a no-op for the removed flight.
func (f *helpRenderFlows) leave(flight *helpRenderFlight) {
	f.mu.Lock()
	if flight.waiters > 0 {
		flight.waiters--
	}
	cancel := flight.waiters == 0 && !flight.finished && f.flights[flight.key] == flight
	if cancel {
		delete(f.flights, flight.key)
	}
	f.mu.Unlock()
	if cancel {
		flight.cancel()
	}
}

// usable reports whether a completed flight still belongs to the open
// generation. A waiter woken after Stop/Start must not send the old
// generation's bytes into the new one.
func (f *helpRenderFlows) usable(flight *helpRenderFlight) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.closed && flight.generation == f.generation
}

func (f *helpRenderFlows) stats() (flights, waiters int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, flight := range f.flights {
		waiters += flight.waiters
	}
	return len(f.flights), waiters
}

// close stops admitting work, cancels every shared render, wakes all waiters
// with the closed error, then waits for the render goroutines. It is idempotent.
func (f *helpRenderFlows) close() {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		f.wg.Wait()
		return
	}
	f.closed = true
	f.cancel()
	flights := make([]*helpRenderFlight, 0, len(f.flights))
	for _, flight := range f.flights {
		flights = append(flights, flight)
	}
	f.mu.Unlock()
	for _, flight := range flights {
		flight.cancel()
	}
	for _, flight := range flights {
		f.finish(flight.key, flight, nil, "", errHelpRenderFlowsClosed, nil)
	}
	f.wg.Wait()
}
