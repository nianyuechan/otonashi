package minigames

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	bjGameTTL     = 10 * time.Minute
	bjStatsTTL    = time.Duration(0)
	bjFinishedTTL = time.Second

	scGameTTL     = 5 * time.Minute
	scFinishedTTL = time.Second
	scBoardTTL    = 30 * 24 * time.Hour
	scBestTTL     = time.Duration(0)
	scBoardLimit  = 512

	timerIndexKey   = "minigames:timers"
	maxTimers       = 128
	timerBudget     = 4 * time.Second
	scNotifyTimeout = 10 * time.Second
	// timeoutItemBudget caps one timed-out item end to end: state phase plus
	// notification phase plus the rollback/statistics reserve.
	timeoutItemBudget = 20 * time.Second
	// tableFallbackTimeout is the independent plain-text fallback budget of a
	// multiplayer blackjack table timeout notice.
	tableFallbackTimeout = 4 * time.Second
	// maxRollbackFailures bounds consecutive failed-notification retries for
	// the same Epoch; reaching it commits the transition instead of rolling
	// back again.
	maxRollbackFailures = 3
	// timeoutFinishedTTL keeps a timeout-committed finished table readable
	// through the notification/rollback window so statistics are committed or
	// rolled back deterministically even after slow failures.
	timeoutFinishedTTL = timeoutItemBudget + 5*time.Second
	timerBatch         = 16

	casAttempts = 8
)

func scopeForEvent(c *sdk.Context) (string, bool) {
	if c == nil || c.Event == nil {
		return "", false
	}
	if eventIsGroup(c) {
		group := groupIDOf(c)
		if group <= 0 {
			return "", false
		}
		return fmt.Sprintf("g:%d", group), true
	}
	user := c.Event.UserID
	if user <= 0 {
		return "", false
	}
	return fmt.Sprintf("p:%d", user), true
}

// parseScope decodes "g:<group>" or "p:<user>" into its kind and positive id.
func parseScope(scope string) (isGroup bool, id int64, ok bool) {
	if len(scope) < 3 || scope[1] != ':' {
		return false, 0, false
	}
	switch scope[0] {
	case 'g':
		isGroup = true
	case 'p':
		isGroup = false
	default:
		return false, 0, false
	}
	value, err := strconv.ParseInt(scope[2:], 10, 64)
	if err != nil || value <= 0 {
		return false, 0, false
	}
	return isGroup, value, true
}

func bjGameKey(account int64, scope string, user int64) string {
	return fmt.Sprintf("minigames:bj:game:%d:%s:%d", account, scope, user)
}

func bjStatsKey(account, user int64) string {
	return fmt.Sprintf("minigames:bj:stats:%d:%d", account, user)
}

func scGameKey(account int64, scope string) string {
	return fmt.Sprintf("minigames:sc:game:%d:%s", account, scope)
}

func scBoardKey(account, group int64) string {
	return fmt.Sprintf("minigames:sc:board:%d:%d", account, group)
}

func scBestKey(account, user int64) string {
	return fmt.Sprintf("minigames:sc:best:%d:%d", account, user)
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

func validRoundID(id string) bool { return len(id) >= 8 && len(id) <= 64 }

var (
	errKVConflict           = errors.New("minigames: state conflict")
	errKVCorrupt            = errors.New("minigames: corrupt state")
	errTimerIndexInvalid    = errors.New("minigames: invalid timer index")
	errRollbackStateChanged = errors.New("minigames: timeout rollback skipped, state changed")
	errRollbackExhausted    = errors.New("minigames: timeout rollback retries exhausted")
)

// updateKV runs apply against the latest decoded value until a CompareAndSwap
// succeeds or apply chooses not to write (next == nil).
func updateKV[T any](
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
				return "", errKVCorrupt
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
	return "", errKVConflict
}

// timerItem is one bounded timeout registration. Kind distinguishes the
// timer namespace sharing minigames:timers: empty means legacy seecolor,
// "bj_table" registers a multiplayer blackjack table turn. Epoch pins it to
// the exact game state revision that scheduled it.
type timerItem struct {
	Kind     string `json:"kind,omitempty"`
	Account  int64  `json:"account"`
	Scope    string `json:"scope"`
	UserID   int64  `json:"user_id"`
	Epoch    uint64 `json:"epoch"`
	Deadline int64  `json:"deadline"`
	// Failures counts consecutive failed-notification rollbacks for the same
	// Epoch; it lives inside the existing timer index entry (no new key).
	Failures int `json:"failures,omitempty"`
}

// timerKind normalizes the optional timer kind. Legacy records without Kind
// decode as empty and keep meaning seecolor.
func timerKind(raw string) string {
	if raw == "bj_table" {
		return "bj_table"
	}
	return "seecolor"
}

func validTimerKind(raw string) bool {
	return raw == "" || raw == "seecolor" || raw == "bj_table"
}

func validTimerItem(item timerItem) bool {
	if item.Account <= 0 || item.UserID <= 0 || item.Epoch == 0 || item.Deadline <= 0 {
		return false
	}
	if item.Failures < 0 || item.Failures >= maxRollbackFailures {
		return false
	}
	if !validTimerKind(item.Kind) {
		return false
	}
	_, _, ok := parseScope(item.Scope)
	return ok
}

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

func upsertTimer(ctx context.Context, store sdk.KVStore, item timerItem) error {
	if !validTimerItem(item) {
		return errors.New("minigames: invalid timer item")
	}
	for range casAttempts {
		old, list, err := loadTimers(ctx, store)
		if err != nil {
			return err
		}
		next := make([]timerItem, 0, len(list)+1)
		replaced := false
		for _, existing := range list {
			if timerKind(existing.Kind) == timerKind(item.Kind) && existing.Account == item.Account && existing.Scope == item.Scope {
				next = append(next, item)
				replaced = true
				continue
			}
			next = append(next, existing)
		}
		if !replaced {
			if len(next) >= maxTimers {
				return errors.New("minigames: timer index full")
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
	return errors.New("minigames: timer index conflict")
}

// removeTimerIfEpoch removes the entry only when it belongs to the given epoch.
func removeTimerIfEpoch(ctx context.Context, store sdk.KVStore, item timerItem) error {
	for range casAttempts {
		old, list, err := loadTimers(ctx, store)
		if err != nil {
			return err
		}
		next := make([]timerItem, 0, len(list))
		removed := false
		for _, existing := range list {
			if timerKind(existing.Kind) == timerKind(item.Kind) && existing.Account == item.Account && existing.Scope == item.Scope {
				if existing.Epoch != item.Epoch {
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
	return errors.New("minigames: timer index conflict")
}

func scopeKeyPrefix(scope string) string {
	if isGroup, id, ok := parseScope(scope); ok {
		if isGroup {
			return fmt.Sprintf("g:%d", id)
		}
		return fmt.Sprintf("p:%d", id)
	}
	return strings.TrimSpace(scope)
}
