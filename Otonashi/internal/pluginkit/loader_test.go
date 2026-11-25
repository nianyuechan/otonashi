package pluginkit

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type memoryStore struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newMemoryStore() *memoryStore {
	return &memoryStore{data: make(map[string][]byte)}
}

func (s *memoryStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.data[key]
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), value...), nil
}

func (s *memoryStore) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[key] = append([]byte(nil), value...)
	return nil
}

func (s *memoryStore) SetNX(context.Context, string, []byte, time.Duration) (bool, error) {
	return false, nil
}

func (s *memoryStore) CompareAndSwap(context.Context, string, []byte, []byte, time.Duration) (bool, error) {
	return false, nil
}

func (s *memoryStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
	return nil
}

func TestLoaderCoalescesConcurrentMisses(t *testing.T) {
	store := newMemoryStore()
	loader := NewLoader(store, time.Minute)
	const workers = 10
	var calls atomic.Int32
	ready := make(chan struct{})
	start := make(chan struct{})
	loadStarted := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once

	result := make(chan []byte, workers)
	errs := make(chan error, workers)
	var group sync.WaitGroup
	group.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer group.Done()
			ready <- struct{}{}
			<-start
			data, err := loader.Load(context.Background(), "test:key", func(context.Context) ([]byte, error) {
				calls.Add(1)
				once.Do(func() { close(loadStarted) })
				<-release
				return []byte("shared"), nil
			})
			result <- data
			errs <- err
		}()
	}
	for i := 0; i < workers; i++ {
		<-ready
	}
	close(start)
	<-loadStarted
	// Give every worker time to join the flight before the producer completes.
	time.Sleep(100 * time.Millisecond)
	close(release)
	group.Wait()
	close(result)
	close(errs)

	if got := calls.Load(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1", got)
	}
	for err := range errs {
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
	}
	for data := range result {
		if string(data) != "shared" {
			t.Fatalf("Load() = %q, want shared", data)
		}
	}
}

func TestLoaderCachePolicyCanSkipWrite(t *testing.T) {
	store := newMemoryStore()
	loader := NewLoader(store, time.Minute)
	data, err := loader.LoadWithCachePolicy(context.Background(), "degraded", func(context.Context) ([]byte, error) {
		return []byte("placeholder"), nil
	}, func([]byte) bool {
		return false
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "placeholder" {
		t.Fatalf("LoadWithCachePolicy() = %q", data)
	}
	if _, err := store.Get(context.Background(), "degraded"); !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("cache policy still wrote the degraded payload: %v", err)
	}
}

func TestLoaderReadsAndWritesCache(t *testing.T) {
	store := newMemoryStore()
	if err := store.Set(context.Background(), "cached", []byte("old"), time.Minute); err != nil {
		t.Fatal(err)
	}
	loader := NewLoader(store, time.Minute)
	var calls atomic.Int32
	data, err := loader.Load(context.Background(), "cached", func(context.Context) ([]byte, error) {
		calls.Add(1)
		return []byte("new"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "old" || calls.Load() != 0 {
		t.Fatalf("cache hit = %q calls=%d, want old/0", data, calls.Load())
	}

	data, err = loader.Load(context.Background(), "fresh", func(context.Context) ([]byte, error) {
		calls.Add(1)
		return []byte("new"), nil
	})
	if err != nil || string(data) != "new" {
		t.Fatalf("cache miss = %q, %v", data, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("fresh calls = %d, want 1", calls.Load())
	}
	stored, err := store.Get(context.Background(), "fresh")
	if err != nil || string(stored) != "new" {
		t.Fatalf("stored = %q, %v", stored, err)
	}
}

func TestLoaderWithoutStoreStillCoalesces(t *testing.T) {
	loader := NewLoader(nil, 0)
	var calls atomic.Int32
	data, err := loader.Load(context.Background(), "no-store", func(context.Context) ([]byte, error) {
		calls.Add(1)
		return []byte("value"), nil
	})
	if err != nil || string(data) != "value" || calls.Load() != 1 {
		t.Fatalf("Load() = %q, %v calls=%d", data, err, calls.Load())
	}
}

func TestLoaderWaiterCancellation(t *testing.T) {
	loader := NewLoader(nil, 0)
	started := make(chan struct{})
	release := make(chan struct{})
	go func() {
		_, _ = loader.Load(context.Background(), "slow", func(context.Context) ([]byte, error) {
			close(started)
			<-release
			return []byte("done"), nil
		})
	}()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := loader.Load(ctx, "slow", func(context.Context) ([]byte, error) {
		return nil, nil
	}); err == nil {
		t.Fatal("cancelled waiter did not report context error")
	}
	close(release)
}
