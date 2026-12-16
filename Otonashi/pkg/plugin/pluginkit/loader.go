package pluginkit

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// flightTimeout bounds one coalesced upstream load regardless of how long its
	// callers keep waiting.
	flightTimeout = 30 * time.Second
	// flightCacheWriteTimeout bounds the best-effort cache write that follows a
	// successful load, so a store that is closing cannot hold the flight open.
	flightCacheWriteTimeout = 2 * time.Second
)

// Loader combines a read-through sdk.KVStore cache with in-process request
// coalescing. Concurrent callers for the same key share one upstream call, so
// a burst of group messages does not trigger a burst of API or render requests.
// Cache errors are deliberately non-fatal: a failed read or write still serves
// freshly loaded data.
//
// A shared flight is detached from any single caller's cancellation but stops
// as soon as its last waiter leaves. A leader that times out therefore neither
// fails the remaining waiters nor keeps touching the store after the owning
// plugin stopped and released it.
type Loader struct {
	store sdk.KVStore
	ttl   time.Duration
	group flightGroup
}

// NewLoader creates a loader. A nil store disables caching; ttl <= 0 also
// disables cache writes. The TTL is passed to KVStore.Set unchanged.
func NewLoader(store sdk.KVStore, ttl time.Duration) *Loader {
	return &Loader{store: store, ttl: ttl}
}

// Load returns cached bytes or loads them exactly once per key among concurrent
// callers. The callback runs once per flight with a context that outlives the
// caller that started it but ends when no caller is waiting any longer, so a
// leader that cancels cannot fail its waiters. A waiting caller that cancels
// returns its own context error without disturbing the flight. Returned bytes
// never alias loader-owned memory.
func (l *Loader) Load(ctx context.Context, key string, load func(context.Context) ([]byte, error)) ([]byte, error) {
	return l.LoadWithCachePolicy(ctx, key, load, nil)
}

// LoadWithCachePolicy behaves like Load, but cacheable can veto the KV write
// after the upstream call succeeds. This lets a producer coalesce concurrent
// misses while refusing to persist a degraded fallback (for example, a card
// rendered because its cover download failed). A cache hit is returned before
// the callback runs; cacheable is not consulted for it.
func (l *Loader) LoadWithCachePolicy(ctx context.Context, key string, load func(context.Context) ([]byte, error), cacheable func([]byte) bool) ([]byte, error) {
	if l == nil {
		return nil, errors.New("pluginkit: nil loader")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if key == "" {
		return nil, errors.New("pluginkit: cache key is required")
	}
	if load == nil {
		return nil, errors.New("pluginkit: load callback is required")
	}
	if data, err := l.readCache(ctx, key); err == nil {
		return data, nil
	} else if !errors.Is(err, sdk.ErrKeyNotFound) {
		// A cache outage must not turn into a user-visible failure. Fall through
		// to a single upstream call; the write below is also best-effort.
	}
	return l.group.Do(ctx, key, func(flightCtx context.Context) ([]byte, error) {
		// Double-check after joining the flight: another process may have filled
		// the cache while this caller was contending for the in-process slot.
		if data, err := l.readCache(flightCtx, key); err == nil {
			return data, nil
		}
		data, err := load(flightCtx)
		if err != nil {
			return nil, err
		}
		data = append([]byte(nil), data...)
		// The flight owns the cache fill, not the caller that started it: that
		// caller may already have given up, and its departure must not lose the
		// result for the waiters that are still here.
		//
		// The write inherits the flight context on purpose. A flight whose last
		// waiter left is cancelled, and cancelling it must also cancel the write:
		// at shutdown the owning plugin stops after the dispatcher drains, so a
		// write that outlived its waiters could touch a store that is already
		// closed.
		if l.store != nil && l.ttl > 0 && (cacheable == nil || cacheable(data)) {
			writeCtx, cancel := context.WithTimeout(flightCtx, flightCacheWriteTimeout)
			_ = l.store.Set(writeCtx, key, data, l.ttl)
			cancel()
		}
		return data, nil
	})
}

func (l *Loader) readCache(ctx context.Context, key string) ([]byte, error) {
	if l.store == nil {
		return nil, sdk.ErrKeyNotFound
	}
	data, err := l.store.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	return append([]byte(nil), data...), nil
}

type flightGroup struct {
	mu    sync.Mutex
	calls map[string]*flightCall
}

type flightCall struct {
	key     string
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	data    []byte
	err     error
}

// Do runs load once per key among concurrent callers. The load outlives the
// caller that started it, because other waiters may depend on it, but it still
// ends at flightTimeout or as soon as the last waiter leaves.
func (g *flightGroup) Do(ctx context.Context, key string, load func(context.Context) ([]byte, error)) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.mu.Lock()
	if call, ok := g.calls[key]; ok {
		call.waiters++
		g.mu.Unlock()
		data, err := waitFlight(ctx, call)
		g.leave(call)
		return data, err
	}
	if g.calls == nil {
		g.calls = make(map[string]*flightCall)
	}
	loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), flightTimeout)
	call := &flightCall{key: key, done: make(chan struct{}), cancel: cancel, waiters: 1}
	g.calls[key] = call
	g.mu.Unlock()

	go func() {
		var panicValue any
		func() {
			defer func() { panicValue = recover() }()
			call.data, call.err = load(loadCtx)
		}()
		if panicValue != nil {
			call.data = nil
			call.err = fmt.Errorf("pluginkit: load callback panicked")
		}
		cancel()
		g.finish(call)
	}()

	data, err := waitFlight(ctx, call)
	g.leave(call)
	return data, err
}

// leave releases one waiter. When the last one leaves before the load finished,
// the flight is abandoned: it is unregistered and cancelled so the next caller
// starts fresh work instead of joining a doomed call.
func (g *flightGroup) leave(call *flightCall) {
	g.mu.Lock()
	call.waiters--
	abandoned := call.waiters == 0 && !flightDone(call)
	if abandoned && g.calls[call.key] == call {
		delete(g.calls, call.key)
	}
	g.mu.Unlock()
	if abandoned {
		call.cancel()
	}
}

func (g *flightGroup) finish(call *flightCall) {
	g.mu.Lock()
	if g.calls[call.key] == call {
		delete(g.calls, call.key)
	}
	close(call.done)
	g.mu.Unlock()
}

func flightDone(call *flightCall) bool {
	select {
	case <-call.done:
		return true
	default:
		return false
	}
}

func waitFlight(ctx context.Context, call *flightCall) ([]byte, error) {
	select {
	case <-call.done:
		return append([]byte(nil), call.data...), call.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
