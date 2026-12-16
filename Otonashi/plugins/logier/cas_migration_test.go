package logier_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

// casLossyScope wraps one plugin scope and loses the first N compare-and-swap
// attempts, which is what two processes racing on the same key look like to the
// retry loop (AGENTS.md §2).
type casLossyScope struct {
	inner sdk.KVStore

	mu       sync.Mutex
	failures int
	calls    int
	sawRaw   bool
}

func (s *casLossyScope) Get(ctx context.Context, key string) ([]byte, error) {
	return s.inner.Get(ctx, key)
}

func (s *casLossyScope) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	return s.inner.Set(ctx, key, value, ttl)
}

func (s *casLossyScope) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	return s.inner.SetNX(ctx, key, value, ttl)
}

func (s *casLossyScope) Delete(ctx context.Context, key string) error {
	return s.inner.Delete(ctx, key)
}

func (s *casLossyScope) CompareAndSwap(ctx context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	s.calls++
	if expectedOld != nil {
		s.sawRaw = true
	}
	lose := s.failures > 0
	if lose {
		s.failures--
	}
	s.mu.Unlock()
	if lose {
		return false, nil
	}
	return s.inner.CompareAndSwap(ctx, key, expectedOld, newValue, ttl)
}

func (s *casLossyScope) stats() (calls int, sawRaw bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls, s.sawRaw
}

type casLossyProvider struct {
	memory *storage.Memory
	scope  *casLossyScope
}

func newCASLossyProvider(memory *storage.Memory, failures int) *casLossyProvider {
	return &casLossyProvider{memory: memory, scope: &casLossyScope{failures: failures}}
}

func (p *casLossyProvider) Scope(pluginID string) sdk.KVStore {
	p.scope.inner = p.memory.Scope(pluginID)
	return p.scope
}

// TestCPMakerRetriesAfterLostSwap proves the loop re-reads and lands the record
// after lost swaps instead of reporting the friendly storage error.
func TestCPMakerRetriesAfterLostSwap(t *testing.T) {
	memory := storage.NewMemory()
	provider := newCASLossyProvider(memory, 2)
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	querier := &fakeCPQuerier{members: standardCPMembers()}
	manager := newCPManager(t, sender, logier.CPMakerOptions{
		Now:  fixedCPNow(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)),
		Rand: func(int) int { return 0 },
	}, map[string]any{"enabled": true}, renderer, provider, querier)

	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#今日CP")); err != nil {
		t.Fatalf("HandleEvent error = %v", err)
	}
	calls, sawRaw := provider.scope.stats()
	if calls < 3 {
		t.Fatalf("cas calls = %d, want at least 3 (two losses then success)", calls)
	}
	if sawRaw {
		t.Fatal("a first write against a missing key compared against bytes")
	}
	raw, err := memory.Scope(logier.CPMakerPluginID).Get(context.Background(), "cpmaker:10:100:20")
	if err != nil {
		t.Fatalf("stored record missing: %v", err)
	}
	if !strings.Contains(string(raw), "2026-11-16") {
		t.Fatalf("stored record = %s", raw)
	}
}

// TestCPMakerReplacesCorruptRecordWithRawOld pins the trap from AGENTS.md §2: a
// corrupt value occupies the key, so the compare operand must be its raw bytes
// (non-nil), never nil.
func TestCPMakerReplacesCorruptRecordWithRawOld(t *testing.T) {
	memory := storage.NewMemory()
	provider := newCASLossyProvider(memory, 0)
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	querier := &fakeCPQuerier{members: standardCPMembers()}
	manager := newCPManager(t, sender, logier.CPMakerOptions{
		Now:  fixedCPNow(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)),
		Rand: func(int) int { return 0 },
	}, map[string]any{"enabled": true}, renderer, provider, querier)

	ctx := context.Background()
	scoped := memory.Scope(logier.CPMakerPluginID)
	if err := scoped.Set(ctx, "cpmaker:10:100:20", []byte("{not json"), 0); err != nil {
		t.Fatal(err)
	}
	if err := manager.HandleEvent(ctx, cpGroupEvent(10, 100, 20, "#今日CP")); err != nil {
		t.Fatalf("HandleEvent error = %v", err)
	}
	if _, sawRaw := provider.scope.stats(); !sawRaw {
		t.Fatal("the corrupt record was compared as nil; the swap can never land")
	}
	raw, err := scoped.Get(ctx, "cpmaker:10:100:20")
	if err != nil {
		t.Fatalf("stored record missing: %v", err)
	}
	if !strings.Contains(string(raw), "2026-11-16") || strings.Contains(string(raw), "not json") {
		t.Fatalf("corrupt record was not replaced: %s", raw)
	}
}

var _ pluginmanager.StoreProvider = (*casLossyProvider)(nil)
