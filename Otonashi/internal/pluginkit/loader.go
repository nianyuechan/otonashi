package pluginkit

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// Loader combines a read-through sdk.KVStore cache with in-process request
// coalescing. Concurrent callers for the same key share one upstream call, so
// a burst of group messages does not trigger a burst of API or render requests.
// Cache errors are deliberately non-fatal: a failed read or write still serves
// freshly loaded data.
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
// callers. The callback receives the first caller's context; a waiting caller
// that cancels returns its own context error without disturbing the shared
// flight. Returned bytes never alias loader-owned memory.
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
	returnData, returnCacheable, returnErr := l.group.DoWithCache(ctx, key, func(flightCtx context.Context) ([]byte, bool, error) {
		// Double-check after joining the flight: another process may have filled
		// the cache while this caller was contending for the in-process slot.
		if data, err := l.readCache(flightCtx, key); err == nil {
			return data, false, nil
		}
		data, err := load(flightCtx)
		if err != nil {
			return nil, false, err
		}
		data = append([]byte(nil), data...)
		writeCache := l.store != nil && l.ttl > 0
		if writeCache && cacheable != nil {
			writeCache = cacheable(data)
		}
		return data, writeCache, nil
	})
	if returnErr != nil {
		return nil, returnErr
	}
	if returnCacheable && l.store != nil && l.ttl > 0 {
		// Ignore write failures: a full or briefly unavailable cache must not
		// discard a successful upstream result.
		_ = l.store.Set(ctx, key, returnData, l.ttl)
	}
	return returnData, nil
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
	done      chan struct{}
	data      []byte
	cacheable bool
	err       error
}

func (g *flightGroup) Do(ctx context.Context, key string, load func(context.Context) ([]byte, error)) ([]byte, error) {
	data, _, err := g.DoWithCache(ctx, key, func(loadCtx context.Context) ([]byte, bool, error) {
		value, loadErr := load(loadCtx)
		return value, false, loadErr
	})
	return data, err
}

func (g *flightGroup) DoWithCache(ctx context.Context, key string, load func(context.Context) ([]byte, bool, error)) ([]byte, bool, error) {
	g.mu.Lock()
	if call, ok := g.calls[key]; ok {
		g.mu.Unlock()
		data, _, err := waitFlight(ctx, call)
		return data, false, err
	}
	call := &flightCall{done: make(chan struct{})}
	if g.calls == nil {
		g.calls = make(map[string]*flightCall)
	}
	g.calls[key] = call
	g.mu.Unlock()

	go func() {
		var panicValue any
		func() {
			defer func() { panicValue = recover() }()
			call.data, call.cacheable, call.err = load(ctx)
		}()
		if panicValue != nil {
			call.data = nil
			call.cacheable = false
			call.err = fmt.Errorf("pluginkit: load callback panicked")
		}
		g.mu.Lock()
		delete(g.calls, key)
		close(call.done)
		g.mu.Unlock()
	}()

	return waitFlight(ctx, call)
}

func waitFlight(ctx context.Context, call *flightCall) ([]byte, bool, error) {
	select {
	case <-call.done:
		return append([]byte(nil), call.data...), call.cacheable, call.err
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
}
