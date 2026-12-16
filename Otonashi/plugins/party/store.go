package party

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	lobbyTTL         = 10 * time.Minute
	diceGameTTL      = 5 * time.Minute
	diceUserIndexTTL = 10 * time.Minute
	userIndexTTL     = 30 * time.Minute
	activeGameTTL    = 30 * time.Minute
	finishedTTL      = time.Second

	timerIndexKey = "party:timers"
	maxTimers     = 128
	timerBudget   = 4 * time.Second
	// timeoutItemBudget caps one timed-out turn end to end: state phase plus
	// notification phase plus the rollback reserve.
	timeoutItemBudget = 20 * time.Second
	// defaultNotifyTimeout is the primary notification budget of a timed-out
	// turn, derived from the per-item context rather than the timer tick's
	// state budget.
	defaultNotifyTimeout = 10 * time.Second
	// defaultFallbackTimeout reserves an independent short budget for the
	// plain-text fallback after a card failure and for the secondary channel
	// (group notice) after a private-word attempt.
	defaultFallbackTimeout = 4 * time.Second
	// maxRollbackFailures bounds consecutive failed-notification retries for
	// the same Epoch; reaching it commits the transition instead of rolling
	// back again.
	maxRollbackFailures = 3
	// timeoutFinishedTTL keeps a timeout-committed finished record readable
	// through the whole notification/rollback window so a slow failure can
	// still roll back (or commit statistics) deterministically.
	timeoutFinishedTTL = timeoutItemBudget + 5*time.Second
	timerBatch         = 16

	casAttempts = 8
)

func gameKey(kind string, account, group int64) string {
	return fmt.Sprintf("party:%s:%d:%d", kind, account, group)
}

func userKey(kind string, account, user int64) string {
	return fmt.Sprintf("party:%s:user:%d:%d", kind, account, user)
}

func loadRaw(ctx context.Context, store sdk.KVStore, key string) ([]byte, error) {
	raw, err := store.Get(ctx, key)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func validRoundID(id string) bool {
	return len(id) >= 8 && len(id) <= 64
}

// timerItem is one bounded timeout registration. Epoch pins it to the exact
// game state revision that scheduled it.
type timerItem struct {
	Kind     string `json:"kind"`
	Key      string `json:"key"`
	Account  int64  `json:"account"`
	Group    int64  `json:"group"`
	Epoch    uint64 `json:"epoch"`
	Deadline int64  `json:"deadline"`
	// Failures counts consecutive failed-notification rollbacks for this same
	// Epoch; it is stored inside the existing timer index entry (no new key).
	Failures int `json:"failures,omitempty"`
}

func validTimerItem(item timerItem) bool {
	return (item.Kind == "guess" || item.Kind == "trivia") &&
		item.Key != "" && item.Account > 0 && item.Group > 0 && item.Epoch > 0 && item.Deadline > 0 &&
		item.Failures >= 0 && item.Failures < maxRollbackFailures
}

var errTimerIndexInvalid = errors.New("party: invalid timer index")

func loadTimers(ctx context.Context, store sdk.KVStore) ([]byte, []timerItem, error) {
	raw, err := store.Get(ctx, timerIndexKey)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if len(raw) > 128<<10 {
		return nil, nil, errTimerIndexInvalid
	}
	var list []timerItem
	if json.Unmarshal(raw, &list) != nil || len(list) > maxTimers {
		return nil, nil, errTimerIndexInvalid
	}
	for _, item := range list {
		if !validTimerItem(item) {
			return nil, nil, errTimerIndexInvalid
		}
	}
	return raw, list, nil
}

func saveTimers(ctx context.Context, store sdk.KVStore, old []byte, list []timerItem) (bool, error) {
	if list == nil {
		list = []timerItem{}
	}
	data, err := json.Marshal(list)
	if err != nil {
		return false, err
	}
	ttl := 24 * time.Hour
	if len(list) == 0 {
		ttl = 5 * time.Minute
	}
	return store.CompareAndSwap(ctx, timerIndexKey, old, data, ttl)
}

// upsertTimer replaces one Kind+Key entry or appends it while below the bound.
func upsertTimer(ctx context.Context, store sdk.KVStore, item timerItem) error {
	if !validTimerItem(item) {
		return errors.New("party: invalid timer item")
	}
	for range casAttempts {
		old, list, err := loadTimers(ctx, store)
		if err != nil {
			return err
		}
		next := make([]timerItem, 0, len(list)+1)
		replaced := false
		for _, existing := range list {
			if existing.Kind == item.Kind && existing.Key == item.Key {
				next = append(next, item)
				replaced = true
				continue
			}
			next = append(next, existing)
		}
		if !replaced {
			if len(next) >= maxTimers {
				return errors.New("party: timer index full")
			}
			next = append(next, item)
		}
		ok, err := saveTimers(ctx, store, old, next)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	return errors.New("party: timer index conflict")
}

func removeTimer(ctx context.Context, store sdk.KVStore, kind, key string) error {
	for range casAttempts {
		old, list, err := loadTimers(ctx, store)
		if err != nil {
			return err
		}
		next := make([]timerItem, 0, len(list))
		found := false
		for _, existing := range list {
			if existing.Kind == kind && existing.Key == key {
				found = true
				continue
			}
			next = append(next, existing)
		}
		if !found {
			return nil
		}
		ok, err := saveTimers(ctx, store, old, next)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	return errors.New("party: timer index conflict")
}

// removeTimerIfEpoch removes the timer only when it still belongs to the given
// epoch, so a newer turn's timeout registration is never dropped.
func removeTimerIfEpoch(ctx context.Context, store sdk.KVStore, kind, key string, epoch uint64) error {
	for range casAttempts {
		old, list, err := loadTimers(ctx, store)
		if err != nil {
			return err
		}
		next := make([]timerItem, 0, len(list))
		removed := false
		for _, existing := range list {
			if existing.Kind == kind && existing.Key == key {
				if existing.Epoch != epoch {
					next = append(next, existing)
				} else {
					removed = true
				}
				continue
			}
			next = append(next, existing)
		}
		if !removed {
			return nil
		}
		ok, err := saveTimers(ctx, store, old, next)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	return errors.New("party: timer index conflict")
}

var (
	errGameConflict                = errors.New("party: game state conflict")
	errGameCorrupt                 = errors.New("party: corrupt game state")
	errTimeoutRollbackStateChanged = errors.New("party: timeout rollback skipped, state changed")
	errTimeoutRollbackExhausted    = errors.New("party: timeout rollback retries exhausted")
)

// updateGame runs apply against the latest decoded game state until a
// CompareAndSwap succeeds or apply chooses not to write (next == nil).
func updateGame[T any](
	ctx context.Context,
	store sdk.KVStore,
	key string,
	decode func(raw []byte) (T, bool),
	ttlFor func(T) time.Duration,
	apply func(raw []byte, value T, exists bool) (*T, string, error),
) (string, error) {
	for range casAttempts {
		raw, err := loadRaw(ctx, store, key)
		if err != nil {
			return "", err
		}
		var value T
		exists := false
		if raw != nil {
			decoded, ok := decode(raw)
			if !ok {
				return "", errGameCorrupt
			}
			value = decoded
			exists = true
		}
		next, reply, err := apply(raw, value, exists)
		if err != nil {
			return "", err
		}
		if next == nil {
			return reply, nil
		}
		data, err := json.Marshal(next)
		if err != nil {
			return "", err
		}
		ok, err := store.CompareAndSwap(ctx, key, raw, data, ttlFor(*next))
		if err != nil {
			return "", err
		}
		if ok {
			return reply, nil
		}
	}
	return "", errGameConflict
}
