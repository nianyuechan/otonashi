package wordcloud

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type memory struct {
	sdk.KVStore
	mu        sync.Mutex
	now       time.Time
	values    map[string][]byte
	expires   map[string]time.Time
	conflicts int
}

func newMemory() *memory {
	return &memory{now: time.Date(2026, 12, 31, 16, 1, 0, 0, time.UTC), values: map[string][]byte{}, expires: map[string]time.Time{}}
}
func (m *memory) Get(_ context.Context, k string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.now.Before(m.expires[k]) {
		return nil, sdk.ErrKeyNotFound
	}
	return bytes.Clone(m.values[k]), nil
}
func (m *memory) CompareAndSwap(_ context.Context, k string, old, next []byte, ttl time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conflicts > 0 {
		m.conflicts--
		return false, nil
	}
	exists := m.now.Before(m.expires[k])
	if (old != nil) != exists || exists && !bytes.Equal(old, m.values[k]) {
		return false, nil
	}
	m.values[k] = bytes.Clone(next)
	m.expires[k] = m.now.Add(ttl)
	return true, nil
}
func (m *memory) SetNX(ctx context.Context, k string, b []byte, ttl time.Duration) (bool, error) {
	return m.CompareAndSwap(ctx, k, nil, b, ttl)
}

func record(t *testing.T, m sdk.KVStore, d delta) {
	t.Helper()
	for _, personal := range []bool{false, true} {
		if err := d.update(context.Background(), m, personal); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRetentionAndPrivacy(t *testing.T) {
	ctx := context.Background()
	m := newMemory()
	s := scope{1, 2}
	const message = "今天我在玩绝区零，抽卡真的好玩！ https://example.invalid/private"
	words, ok := messageTerms(&sdk.Event{Message: []sdk.Segment{sdk.Text(message)}}, nil)
	if !ok {
		t.Fatal("sample ignored")
	}
	m.conflicts = 2
	record(t, m, delta{s, 3, m.now, words})
	for key, raw := range m.values {
		if bytes.Contains(raw, []byte(message)) || bytes.Contains(raw, []byte("private")) || !bytes.Contains(raw, []byte("绝区零")) {
			t.Error("unexpected stored text")
		}
		if m.expires[key].Sub(m.now) != 14*24*time.Hour {
			t.Fatal("bad TTL")
		}
	}
	words = counts{}
	for i := 0; i < 450; i++ {
		words[fmt.Sprintf("term%d", i)] = i + 1
	}
	record(t, m, delta{s, 3, m.now, words})
	for id, limit := range map[int64]int{0: 300, 3: 100} {
		key := s.key(m.now, id)
		b, _, err := load(ctx, m, key, limit)
		if err != nil || len(b.Words) != limit || b.Words["term449"] != 450 || b.Words["term0"] != 0 || b.Messages != 2 {
			t.Errorf("invalid trim: %v", err)
		}
	}
	m.now = m.now.Add(14 * 24 * time.Hour)
	for k := range m.values {
		if _, err := m.Get(ctx, k); !errors.Is(err, sdk.ErrKeyNotFound) {
			t.Error("bucket survived expiry")
		}
	}
}

func TestShanghaiWindowAndIsolation(t *testing.T) {
	m := newMemory()
	s := scope{1, 2}
	for i, at := range []time.Time{m.now, m.now.Add(-2 * time.Minute), m.now.AddDate(0, 0, -6), m.now.AddDate(0, 0, -7)} {
		record(t, m, delta{s, int64(3 + i%2), at, counts{"聊天": 1}})
	}
	for _, other := range []scope{{2, 2}, {1, 3}} {
		record(t, m, delta{other, 3, m.now, counts{"其他": 10}})
	}
	if _, ok := m.values["day:1:2:0:2027-01-01"]; !ok {
		t.Fatal("UTC day used")
	}
	for _, tc := range []struct {
		user                             int64
		days, n, people, midnight, night int
	}{
		{0, 1, 1, 1, 1, 0}, {0, 7, 3, 2, 2, 1}, {3, 7, 2, 0, 2, 0}, {4, 7, 1, 0, 0, 1},
	} {
		got, err := s.report(context.Background(), m, m.now, tc.user, tc.days, nil)
		if err != nil || got.Messages != tc.n || got.People != tc.people || got.Hours[0] != tc.midnight || got.Hours[23] != tc.night || len(got.Words) != 1 || got.Words[0] != (term{"聊天", tc.n}) {
			t.Errorf("%+v: %+v err=%v", tc, got, err)
		}
	}
}

func TestCorruptBucketNotOverwritten(t *testing.T) {
	m := newMemory()
	d := delta{scope{1, 2}, 3, m.now, counts{"话题": 1}}
	key := d.key(m.now, 0)
	for _, raw := range []string{"null", "{", "{}"} {
		m.values[key] = []byte(raw)
		m.expires[key] = m.now.Add(time.Hour)
		if err := d.update(context.Background(), m, false); !errors.Is(err, errCorrupt) || string(m.values[key]) != raw {
			t.Fatalf("corrupt data replaced: %v", err)
		}
	}
}

func TestConcurrentCAS(t *testing.T) {
	m := newMemory()
	d := delta{scope{1, 2}, 3, m.now, counts{"话题": 1}}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, personal := range []bool{false, true} {
				if err := d.update(context.Background(), m, personal); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	for _, id := range []int64{0, 3} {
		got, err := d.report(context.Background(), m, m.now, id, 1, nil)
		if err != nil || got.Messages != 12 || len(got.Words) != 1 || got.Words[0].Count != 12 {
			t.Fatalf("lost increments: %+v %v", got, err)
		}
	}
}

func TestLateTopicEntersFullBucket(t *testing.T) {
	m := newMemory()
	s := scope{1, 2}
	initial := counts{}
	for i := 0; i < 300; i++ {
		initial[fmt.Sprintf("first%d", i)] = 3
	}
	record(t, m, delta{s, 3, m.now, initial})
	for i := 0; i < 5; i++ {
		record(t, m, delta{s, 3, m.now, counts{"新话题": 1}})
	}
	for _, id := range []int64{0, 3} {
		got, err := s.report(context.Background(), m, m.now, id, 1, nil)
		if err != nil || len(got.Words) == 0 || got.Words[0] != (term{"新话题", 5}) {
			t.Fatalf("late topic excluded: %v", err)
		}
	}
}
