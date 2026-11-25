package logier

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type signFaultStore struct {
	mu          sync.Mutex
	values      map[string][]byte
	getFailures map[string]error
	setFailures map[string]error
}

func newSignFaultStore() *signFaultStore {
	return &signFaultStore{
		values:      make(map[string][]byte),
		getFailures: make(map[string]error),
		setFailures: make(map[string]error),
	}
}

func (s *signFaultStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.getFailures[key]; err != nil {
		return nil, err
	}
	value, ok := s.values[key]
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), value...), nil
}

func (s *signFaultStore) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.setFailures[key]; err != nil {
		return err
	}
	s.values[key] = append([]byte(nil), value...)
	return nil
}

func (s *signFaultStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, key)
	return nil
}

func (s *signFaultStore) SetNX(_ context.Context, key string, value []byte, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.setFailures[key]; err != nil {
		return false, err
	}
	if _, ok := s.values[key]; ok {
		return false, nil
	}
	s.values[key] = append([]byte(nil), value...)
	return true, nil
}

func (s *signFaultStore) CompareAndSwap(_ context.Context, key string, expectedOld, newValue []byte, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.setFailures[key]; err != nil {
		return false, err
	}
	current, ok := s.values[key]
	if expectedOld == nil {
		if ok {
			return false, nil
		}
	} else if !ok || !bytes.Equal(current, expectedOld) {
		return false, nil
	}
	s.values[key] = append([]byte(nil), newValue...)
	return true, nil
}

func (s *signFaultStore) failGet(key string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getFailures[key] = err
}

func (s *signFaultStore) failSet(key string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setFailures[key] = err
}

func (s *signFaultStore) recover(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.getFailures, key)
	delete(s.setFailures, key)
}

func newSignApplyFixture(store sdk.KVStore, randomCalls *int) (*signPlugin, *sdk.Context) {
	p := NewSign(SignOptions{
		Now: func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		RandIntn: func(int) int {
			*randomCalls++
			return 3
		},
	}).(*signPlugin)
	return p, &sdk.Context{
		Event:   &sdk.Event{SelfID: 10, UserID: 20, GroupID: 100, MessageType: "group"},
		Runtime: sdk.RuntimeContext{AccountID: 10, UserID: 20, GroupID: 100, MessageType: "group"},
		Store:   store,
	}
}

func TestSignGroupBoardFailureDegradesAndRecoveryIsIdempotent(t *testing.T) {
	for _, failure := range []string{"read", "write"} {
		t.Run(failure, func(t *testing.T) {
			store := newSignFaultStore()
			randomCalls := 0
			p, c := newSignApplyFixture(store, &randomCalls)
			boardKey := signGroupKey(10, 100)
			if failure == "read" {
				store.failGet(boardKey, errors.New("injected board read failure"))
			} else {
				store.failSet(boardKey, errors.New("injected board write failure"))
			}

			first, err := p.apply(context.Background(), c, "2026-11-16", true)
			if err != nil {
				t.Fatalf("first apply returned storage failure = %v", err)
			}
			if first.status != "签到成功" || first.favor != 4 || first.days != 1 || first.rankText != "群排名暂不可用" {
				t.Fatalf("first degraded state = %+v", first)
			}

			// Retrying while the board is still down must remain a repeat and must
			// not add favor or another day.
			repeat, err := p.apply(context.Background(), c, "2026-11-16", true)
			if err != nil || repeat.status != signRepeatStatus || repeat.favor != 4 || repeat.days != 1 || repeat.rankText != "群排名暂不可用" {
				t.Fatalf("repeat degraded state = %+v, err = %v", repeat, err)
			}

			store.recover(boardKey)
			recovered, err := p.apply(context.Background(), c, "2026-11-16", true)
			if err != nil || recovered.status != signRepeatStatus || recovered.favor != 4 || recovered.days != 1 || recovered.rankText != "群内第 1 名" {
				t.Fatalf("recovered state = %+v, err = %v", recovered, err)
			}
			if randomCalls != 1 {
				t.Fatalf("gain random calls = %d, want 1", randomCalls)
			}
			record, err := p.loadRecord(context.Background(), store, signUserKey(10, 20))
			if err != nil || record.Favor != 4 || record.Days != 1 || record.LastGain != 4 || record.LastDate != "2026-11-16" {
				t.Fatalf("personal record = %+v, err = %v", record, err)
			}
			board, err := p.loadBoard(context.Background(), store, boardKey)
			if err != nil || board.Favor["20"] != 4 {
				t.Fatalf("recovered board = %+v, err = %v", board, err)
			}
		})
	}
}

func TestSignPersonalStorageFailuresRemainErrors(t *testing.T) {
	for _, failure := range []string{"read", "write"} {
		t.Run(failure, func(t *testing.T) {
			store := newSignFaultStore()
			randomCalls := 0
			p, c := newSignApplyFixture(store, &randomCalls)
			userKey := signUserKey(10, 20)
			if failure == "read" {
				store.failGet(userKey, errors.New("injected personal read failure"))
			} else {
				store.failSet(userKey, errors.New("injected personal write failure"))
			}
			state, err := p.apply(context.Background(), c, "2026-11-16", true)
			if err == nil {
				t.Fatalf("personal %s failure returned state %+v without error", failure, state)
			}
			record, loadErr := p.loadRecord(context.Background(), store, userKey)
			if failure == "write" && (loadErr != nil || record.LastDate != "" || record.Favor != 0 || record.Days != 0) {
				t.Fatalf("failed personal write left record = %+v, err = %v", record, loadErr)
			}
		})
	}
}
