package gachasim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const maxCASAttempts = 16

var (
	errStateCorrupt     = errors.New("gachasim: corrupt state")
	errStateConflict    = errors.New("gachasim: state update conflict")
	errStoreUnavailable = errors.New("gachasim: storage unavailable")
)

func accountIDOf(c *sdk.Context) int64 {
	if c == nil {
		return 0
	}
	if c.Runtime.AccountID > 0 {
		return c.Runtime.AccountID
	}
	if c.Event != nil && c.Event.SelfID > 0 {
		return c.Event.SelfID
	}
	return 0
}

func userIDOf(c *sdk.Context) int64 {
	if c == nil {
		return 0
	}
	if c.Runtime.UserID > 0 {
		return c.Runtime.UserID
	}
	if c.Event != nil {
		return c.Event.UserID
	}
	return 0
}

func scopeName(groupID int64) string {
	if groupID > 0 {
		return fmt.Sprintf("group:%d", groupID)
	}
	return "private"
}

func stateKey(accountID, groupID, userID int64) string {
	return fmt.Sprintf("state:v1:%d:%s:%d", accountID, scopeName(groupID), userID)
}

func stateKeyForContext(c *sdk.Context) string {
	var groupID int64
	if c != nil && c.Event != nil {
		groupID = c.Event.GroupID
	}
	return stateKey(accountIDOf(c), groupID, userIDOf(c))
}

// updateUserState runs apply against the latest decoded state until the
// CompareAndSwap primitive accepts the new bytes. A missing key is decoded as a
// fresh versioned state; malformed or foreign-version records are refused
// instead of being overwritten with empty defaults.
func updateUserState(
	ctx context.Context,
	store sdk.KVStore,
	key string,
	apply func(*userState) (string, bool, error),
) (string, error) {
	if store == nil {
		return "", errStoreUnavailable
	}
	for attempt := 0; attempt < maxCASAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		raw, err := store.Get(ctx, key)
		var expected []byte
		state := newUserState()
		switch {
		case err == nil:
			expected = raw
			var decoded userState
			if decodeErr := json.Unmarshal(raw, &decoded); decodeErr != nil || decoded.Version != stateVersion {
				return "", errStateCorrupt
			}
			state = decoded
		case errors.Is(err, sdk.ErrKeyNotFound):
			expected = nil
		default:
			return "", err
		}
		reply, persist, applyErr := apply(&state)
		if applyErr != nil {
			return "", applyErr
		}
		if !persist {
			return reply, nil
		}
		state.Version = stateVersion
		data, err := json.Marshal(&state)
		if err != nil {
			return "", err
		}
		swapped, err := store.CompareAndSwap(ctx, key, expected, data, 0)
		if err != nil {
			return "", err
		}
		if swapped {
			return reply, nil
		}
	}
	return "", errStateConflict
}
