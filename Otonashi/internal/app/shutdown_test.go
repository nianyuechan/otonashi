package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/dispatch"
	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type shutdownBackend struct {
	inner     *storage.Memory
	wrote     chan struct{}
	release   chan struct{}
	writeDone chan struct{}
	closed    atomic.Bool
	once      sync.Once
	doneOnce  sync.Once
}

func (b *shutdownBackend) Scope(pluginID string) sdk.KVStore {
	return &shutdownStore{KVStore: b.inner.Scope(pluginID), backend: b}
}

func (b *shutdownBackend) Close() error {
	b.closed.Store(true)
	return b.inner.Close()
}

type shutdownStore struct {
	sdk.KVStore
	backend *shutdownBackend
}

func (s *shutdownStore) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	s.backend.once.Do(func() { close(s.backend.wrote) })
	select {
	case <-s.backend.release:
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Second):
		return context.DeadlineExceeded
	}
	err := s.KVStore.Set(ctx, key, value, ttl)
	s.backend.doneOnce.Do(func() { close(s.backend.writeDone) })
	return err
}

type shutdownWritePlugin struct{}

func (p *shutdownWritePlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID: "shutdown.write", Version: "1", Events: []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityStorage, sdk.CapabilityMessages},
	}
}

func (p *shutdownWritePlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{ID: "shutdown.write.rule", Event: "message"}, func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
		if c.Store == nil {
			return sdk.Stop, sdk.ErrStoreUnavailable
		}
		if err := c.Store.Set(ctx, "shutdown-key", []byte("live"), 0); err != nil {
			return sdk.Stop, err
		}
		return sdk.Stop, nil
	})
}

func (p *shutdownWritePlugin) Start(context.Context) error { return nil }
func (p *shutdownWritePlugin) Stop(context.Context) error  { return nil }

type shutdownBlockingStopPlugin struct {
	entered chan struct{}
	release chan struct{}
}

func (p *shutdownBlockingStopPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{ID: "shutdown.stop", Version: "1"}
}

func (p *shutdownBlockingStopPlugin) Register(sdk.Router) error { return nil }

func (p *shutdownBlockingStopPlugin) Start(context.Context) error { return nil }

func (p *shutdownBlockingStopPlugin) Stop(context.Context) error {
	close(p.entered)
	<-p.release
	return nil
}

// TestCloseDrainsHandlersBeforeClosingStorage pins the dependency order that
// prevents use-after-close: a handler is blocked inside Store.Set when Close
// starts, so Close must wait (not close Storage), then let the write finish.
func TestCloseDrainsHandlersBeforeClosingStorage(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	backend := &shutdownBackend{
		inner: storage.NewMemory(), wrote: make(chan struct{}),
		release: make(chan struct{}), writeDone: make(chan struct{}),
	}
	manager := pluginmanager.NewWithOptions(nil, logger, pluginmanager.Options{Stores: backend})
	if err := manager.Register(&shutdownWritePlugin{}); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background()); _ = backend.inner.Close() })

	dispatcher := dispatch.NewWithOptions(logger, dispatch.Options{MaxConcurrent: 1, QueueSize: 1})
	dispatcher.Register(manager)
	dispatcher.Dispatch(context.Background(), &event.Event{
		PostType: "message", MessageType: "private", SelfID: 10, UserID: 20,
	})

	select {
	case <-backend.wrote:
	case <-time.After(2 * time.Second):
		t.Fatal("handler never reached Store.Set")
	}

	application := &App{dispatcher: dispatcher, plugins: manager, store: backend}
	closed := make(chan error, 1)
	go func() { closed <- application.Close() }()

	// Close is now blocked behind the active handler. Storage must still be live
	// and the blocking write must not have completed.
	if backend.closed.Load() {
		t.Fatal("storage closed while a handler was still writing")
	}
	select {
	case <-backend.writeDone:
		t.Fatal("write completed before the test released it")
	case <-time.After(50 * time.Millisecond):
	}
	select {
	case err := <-closed:
		t.Fatalf("Close returned while a handler was still writing: %v", err)
	default:
	}

	close(backend.release)
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close() = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not finish after the handler drained")
	}
	if !backend.closed.Load() {
		t.Fatal("storage was not closed after the handler and Stop hooks drained")
	}
}

// TestCloseLeavesStorageOpenWhenPluginStopTimesOut covers the timeout branch:
// a Stop hook that ignores its context must not make Close tear down Storage
// underneath the still-running hook.
func TestCloseLeavesStorageOpenWhenPluginStopTimesOut(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	backend := &shutdownBackend{
		inner: storage.NewMemory(), wrote: make(chan struct{}),
		release: make(chan struct{}), writeDone: make(chan struct{}),
	}
	manager := pluginmanager.NewWithOptions(nil, logger, pluginmanager.Options{
		Stores: backend, StopTimeout: 20 * time.Millisecond,
	})
	plugin := &shutdownBlockingStopPlugin{entered: make(chan struct{}), release: make(chan struct{})}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(plugin.release) }) }
	t.Cleanup(func() { release(); _ = manager.Stop(context.Background()); _ = backend.inner.Close() })

	application := &App{plugins: manager, store: backend}
	started := time.Now()
	err := application.Close()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Close() = %v, want deadline exceeded", err)
	}
	if time.Since(started) > time.Second {
		t.Fatal("Close ignored the manager StopTimeout")
	}
	if backend.closed.Load() {
		t.Fatal("storage was closed while the timed-out Stop hook was still running")
	}
	select {
	case <-plugin.entered:
	default:
		t.Fatal("Stop hook was not invoked")
	}

	release()
}
