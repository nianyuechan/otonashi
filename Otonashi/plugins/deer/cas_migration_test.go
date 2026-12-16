package deer_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// deerLossyScope loses the first N compare-and-swap attempts on purpose, which
// is what a second process writing the same key looks like to the retry loop.
type deerLossyScope struct {
	inner sdk.KVStore

	mu       sync.Mutex
	failures int
	calls    int
	sawRaw   bool
}

func (s *deerLossyScope) Get(ctx context.Context, key string) ([]byte, error) {
	return s.inner.Get(ctx, key)
}

func (s *deerLossyScope) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	return s.inner.Set(ctx, key, value, ttl)
}

func (s *deerLossyScope) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	return s.inner.SetNX(ctx, key, value, ttl)
}

func (s *deerLossyScope) Delete(ctx context.Context, key string) error {
	return s.inner.Delete(ctx, key)
}

func (s *deerLossyScope) CompareAndSwap(ctx context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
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

func (s *deerLossyScope) stats() (calls int, sawRaw bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls, s.sawRaw
}

func (s *deerLossyScope) reset(failures int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures = failures
	s.calls = 0
	s.sawRaw = false
}

type deerLossyProvider struct {
	memory *storage.Memory
	scope  *deerLossyScope
}

func newDeerLossyProvider(memory *storage.Memory) *deerLossyProvider {
	return &deerLossyProvider{memory: memory, scope: &deerLossyScope{}}
}

func (p *deerLossyProvider) Scope(pluginID string) sdk.KVStore {
	p.scope.inner = p.memory.Scope(pluginID)
	return p.scope
}

// TestDeerMonthRetriesAfterLostSwap covers mutateToday: two lost swaps must not
// lose the increment, and the retry must compare against the raw value.
func TestDeerMonthRetriesAfterLostSwap(t *testing.T) {
	memory := storage.NewMemory()
	provider := newDeerLossyProvider(memory)
	clock := newDeerClock(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local))
	harness := newDeerHarnessWithMemory(t, clock, nil, nil, provider, nil, memory)
	provider.scope.reset(2)

	harness.send(deerGroupEvent(10, 100, 20, "鹿"))
	if count, found := harness.monthCount(10, "2026-11", 20, 16); !found || count != 1 {
		t.Fatalf("count after lost swaps = %d found=%v", count, found)
	}
	calls, _ := provider.scope.stats()
	if calls < 3 {
		t.Fatalf("cas calls = %d, want at least 3", calls)
	}
}

// TestDeerFriendsRetryAfterLostSwap covers addFriendLocked and proves the new
// entry still lands after two lost swaps.
func TestDeerFriendsRetryAfterLostSwap(t *testing.T) {
	memory := storage.NewMemory()
	provider := newDeerLossyProvider(memory)
	clock := newDeerClock(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local))
	harness := newDeerHarnessWithMemory(t, clock, nil, nil, provider, nil, memory)
	harness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[19]}`)
	provider.scope.reset(2)

	harness.send(deerGroupEvent(10, 100, 20, "添加鹿友21"))
	record, found := harness.friends(10, 20)
	if !found || len(record.Trusted) != 2 {
		t.Fatalf("friends after lost swaps = %+v found=%v", record.Trusted, found)
	}
	if record.Trusted[0] != 19 || record.Trusted[1] != 21 {
		t.Fatalf("trusted list = %v, want [19 21]", record.Trusted)
	}
	if _, sawRaw := provider.scope.stats(); !sawRaw {
		t.Fatal("an existing record was compared as nil")
	}
}

// TestDeerCorruptMonthIsNeverOverwritten keeps the read guard: a corrupt value
// must be reported and left byte-for-byte untouched, not replaced by the CAS.
func TestDeerCorruptMonthIsNeverOverwritten(t *testing.T) {
	memory := storage.NewMemory()
	provider := newDeerLossyProvider(memory)
	clock := newDeerClock(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local))
	harness := newDeerHarnessWithMemory(t, clock, nil, nil, provider, nil, memory)

	ctx := context.Background()
	scoped := memory.Scope("deer.core")
	corrupt := []byte("{oops")
	if err := scoped.Set(ctx, "deer:month:10:2026-11", corrupt, 0); err != nil {
		t.Fatal(err)
	}
	harness.send(deerGroupEvent(10, 100, 20, "鹿"))
	raw, err := scoped.Get(ctx, "deer:month:10:2026-11")
	if err != nil {
		t.Fatalf("corrupt record disappeared: %v", err)
	}
	if string(raw) != string(corrupt) {
		t.Fatalf("corrupt record was overwritten: %s", raw)
	}
	if text := deerOutgoingText(mustLast(t, harness)); !strings.Contains(text, "损坏") {
		t.Fatalf("corrupt reply = %q", text)
	}
}

var _ pluginmanager.StoreProvider = (*deerLossyProvider)(nil)
