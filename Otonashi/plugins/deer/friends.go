package deer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const deerFriendsVersion = 1

var (
	// errDeerFriendsCorrupt marks an existing authorization value that cannot
	// be trusted. It is never overwritten: the owner's full trusted list lives
	// in this one value.
	errDeerFriendsCorrupt = errors.New("deer friends record corrupt")
	// errDeerFriendsStore separates a failed Get/Set from a missing key.
	errDeerFriendsStore = errors.New("deer friends store unavailable")
	// errDeerFriendsConflict reports that every compare-and-swap attempt lost;
	// the caller surfaces it as "store unavailable" rather than silently
	// dropping the change.
	errDeerFriendsConflict = errors.New("deer friends update conflict")
)

// deerFriendsCASAttempts bounds the compare-and-swap retries for one owner's
// list; the local lock only removes same-process contention.
const deerFriendsCASAttempts = 16

// deerFriendsRecord is one owner's authorization list. Trusted contains only
// canonical user ids, never group cards or nicknames, so a rename cannot change
// who is allowed to help and a missing group cannot erase the grant.
type deerFriendsRecord struct {
	Version int     `json:"version"`
	Owner   int64   `json:"owner"`
	Trusted []int64 `json:"trusted"`
}

func deerFriendsKey(accountID, ownerID int64) string {
	return fmt.Sprintf("deer:friends:%d:%d", accountID, ownerID)
}

func deerEmptyFriends(ownerID int64) deerFriendsRecord {
	return deerFriendsRecord{Version: deerFriendsVersion, Owner: ownerID, Trusted: []int64{}}
}

// deerLoadFriends returns the decoded record, the raw bytes a compare-and-swap
// must expect (nil only when the key is absent), whether the key exists, and an
// error. A corrupt value keeps found=true and its raw bytes so callers refuse
// to overwrite it while still being able to compare against it (AGENTS.md §2).
func deerLoadFriends(ctx context.Context, store sdk.KVStore, key string, ownerID int64) (deerFriendsRecord, []byte, bool, error) {
	raw, err := store.Get(ctx, key)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return deerEmptyFriends(ownerID), nil, false, nil
	}
	if err != nil {
		return deerFriendsRecord{}, nil, false, fmt.Errorf("%w: %v", errDeerFriendsStore, err)
	}
	record, err := deerParseFriends(raw, ownerID)
	if err != nil {
		return deerFriendsRecord{}, raw, true, err
	}
	return record, raw, true, nil
}

func deerParseFriends(raw []byte, ownerID int64) (deerFriendsRecord, error) {
	if err := deerStrictJSON(raw); err != nil {
		return deerFriendsRecord{}, fmt.Errorf("%w: invalid json: %v", errDeerFriendsCorrupt, err)
	}
	fields, ok := deerObjectFields(raw)
	if !ok {
		return deerFriendsRecord{}, fmt.Errorf("%w: root is not an object", errDeerFriendsCorrupt)
	}
	versionRaw, ok := fields["version"]
	if !ok {
		return deerFriendsRecord{}, fmt.Errorf("%w: version is missing", errDeerFriendsCorrupt)
	}
	version, ok := deerStrictJSONInt(versionRaw)
	if !ok || version != deerFriendsVersion {
		return deerFriendsRecord{}, fmt.Errorf("%w: unsupported version", errDeerFriendsCorrupt)
	}
	ownerRaw, ok := fields["owner"]
	if !ok {
		return deerFriendsRecord{}, fmt.Errorf("%w: owner is missing", errDeerFriendsCorrupt)
	}
	owner, ok := deerStrictJSONInt(ownerRaw)
	if !ok || owner <= 0 || owner != ownerID {
		return deerFriendsRecord{}, fmt.Errorf("%w: owner mismatch", errDeerFriendsCorrupt)
	}
	trustedRaw, ok := fields["trusted"]
	if !ok {
		return deerFriendsRecord{}, fmt.Errorf("%w: trusted is missing", errDeerFriendsCorrupt)
	}
	values, ok := deerStrictJSONArray(trustedRaw)
	if !ok {
		return deerFriendsRecord{}, fmt.Errorf("%w: trusted is not an array", errDeerFriendsCorrupt)
	}
	record := deerFriendsRecord{Version: int(version), Owner: owner, Trusted: make([]int64, 0, len(values))}
	seen := make(map[int64]struct{}, len(values))
	for _, value := range values {
		id, ok := deerStrictJSONInt(value)
		if !ok || id <= 0 {
			return deerFriendsRecord{}, fmt.Errorf("%w: invalid trusted id", errDeerFriendsCorrupt)
		}
		if _, exists := seen[id]; exists {
			return deerFriendsRecord{}, fmt.Errorf("%w: duplicate trusted id", errDeerFriendsCorrupt)
		}
		seen[id] = struct{}{}
		record.Trusted = append(record.Trusted, id)
	}
	sort.Slice(record.Trusted, func(left, right int) bool { return record.Trusted[left] < record.Trusted[right] })
	return record, nil
}

// deerEncodeFriends normalizes the record into its canonical wire form. Writes
// go through CompareAndSwap with the bytes read in the same attempt, so the
// encode step must be deterministic.
func deerEncodeFriends(record deerFriendsRecord) ([]byte, error) {
	record.Version = deerFriendsVersion
	sort.Slice(record.Trusted, func(left, right int) bool { return record.Trusted[left] < record.Trusted[right] })
	raw, err := json.Marshal(record)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errDeerFriendsStore, err)
	}
	return raw, nil
}

func deerFriendTrusted(record deerFriendsRecord, userID int64) bool {
	for _, trusted := range record.Trusted {
		if trusted == userID {
			return true
		}
	}
	return false
}

func deerFriendAdd(record *deerFriendsRecord, userID int64) bool {
	if deerFriendTrusted(*record, userID) {
		return false
	}
	record.Trusted = append(record.Trusted, userID)
	sort.Slice(record.Trusted, func(left, right int) bool { return record.Trusted[left] < record.Trusted[right] })
	return true
}

func deerFriendRemove(record *deerFriendsRecord, userID int64) bool {
	for index, trusted := range record.Trusted {
		if trusted != userID {
			continue
		}
		record.Trusted = append(record.Trusted[:index], record.Trusted[index+1:]...)
		return true
	}
	return false
}

func deerFriendReadErrorText(err error) string {
	switch {
	case errors.Is(err, errDeerFriendsCorrupt):
		return "鹿友记录损坏，暂时无法读取。"
	case errors.Is(err, errDeerFriendsStore):
		return "鹿友记录暂时不可用，请稍后重试。"
	default:
		return "鹿友记录暂时不可用，请稍后重试。"
	}
}

func deerFriendWriteErrorText(err error) string {
	switch {
	case errors.Is(err, errDeerFriendsCorrupt):
		return "鹿友记录损坏，已停止写入以免覆盖。"
	case errors.Is(err, errDeerFriendsStore):
		return "鹿友记录暂时不可用，请稍后重试。"
	default:
		return "鹿友记录暂时不可用，请稍后重试。"
	}
}

func deerParseTailUserID(text string) (int64, bool) {
	trimmed := text
	if trimmed == "" {
		return 0, false
	}
	id, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}
