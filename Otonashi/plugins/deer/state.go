package deer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	deerMonthVersion = 1
	deerMonthLayout  = "2006-01"
	// deerCASAttempts bounds the compare-and-swap retries for one month key; the
	// per-key lock only removes same-process contention.
	deerCASAttempts = 16
	// deerDayLimit is the largest day number any month can contain. The per
	// month check below is stricter (28-31), this bound only rejects values that
	// cannot belong to any month before a time.Parse is attempted.
	deerDayLimit = 31
)

var (
	// errDeerStore separates "the store refused or failed" from "there is no
	// record yet". A store error must never be presented as an empty month.
	errDeerStore = errors.New("deer month store unavailable")
	// errDeerCorrupt marks a month record that exists but cannot be trusted.
	// Such a value is never overwritten: doing so would delete other members'
	// counts that share the account+month key.
	errDeerCorrupt = errors.New("deer month record corrupt")
	// errDeerOverflow rejects an increment that would make the member's monthly
	// total wrap. errDeerDayOverflow is the narrower single-day limit. Both are
	// checked before any write and are reported with different text.
	errDeerOverflow    = errors.New("deer month total overflow")
	errDeerDayOverflow = errors.New("deer day count overflow")
	// errDeerConflict reports that every compare-and-swap attempt lost. Callers
	// surface it as "store unavailable" rather than silently dropping the change.
	errDeerConflict = errors.New("deer month record update conflict")
	// errDeerHelpUnauthorized means the target has not granted this sender.
	// It is distinct from a failed read so the reply never suggests a retry can
	// turn an absent grant into a successful help.
	errDeerHelpUnauthorized = errors.New("deer help unauthorized")
)

// deerMonthRecord is the whole month of one bot account. All users of the
// account share this single key, which is what keeps the personal calendar and
// the current-group leaderboard on one authoritative source without a second
// ranking index that could partially fail.
type deerMonthRecord struct {
	Version int                       `json:"version"`
	Month   string                    `json:"month"`
	Users   map[string]deerUserRecord `json:"users"`
}

// deerUserRecord holds one member's day counts. JSON object keys are decimal
// text because a map[int64] would still serialise as text but silently accept
// duplicate spellings such as "1" and "01".
type deerUserRecord struct {
	Days map[string]int64 `json:"days"`
}

func deerMonthKey(accountID int64, month string) string {
	return fmt.Sprintf("deer:month:%d:%s", accountID, month)
}

func deerEmptyMonth(month string) deerMonthRecord {
	return deerMonthRecord{Version: deerMonthVersion, Month: month, Users: map[string]deerUserRecord{}}
}

func deerUserKey(userID int64) string {
	return strconv.FormatInt(userID, 10)
}

func deerDayKey(day int) string {
	return strconv.Itoa(day)
}

func deerDaysInMonth(month string) (int, error) {
	parsed, err := time.Parse(deerMonthLayout, month)
	if err != nil {
		return 0, fmt.Errorf("%w: month header %q", errDeerCorrupt, month)
	}
	return time.Date(parsed.Year(), parsed.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day(), nil
}

// deerLoadMonth returns the record, the raw bytes a compare-and-swap must
// expect, whether the storage key existed, and an error. A missing key is an
// empty month with found=false and raw=nil; a corrupt value is found=true with
// its raw bytes and errDeerCorrupt so callers can refuse to write without
// losing the compare operand (AGENTS.md §2).
func deerLoadMonth(ctx context.Context, store sdk.KVStore, key, month string) (deerMonthRecord, []byte, bool, error) {
	raw, err := store.Get(ctx, key)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return deerEmptyMonth(month), nil, false, nil
	}
	if err != nil {
		return deerMonthRecord{}, nil, false, fmt.Errorf("%w: %v", errDeerStore, err)
	}
	record, err := deerParseMonth(raw, month)
	if err != nil {
		return deerMonthRecord{}, raw, true, err
	}
	return record, raw, true, nil
}

// deerParseMonth validates the exact wire shape before any write can happen.
// Required fields must exist and have the right type; users/days must be
// objects (empty ones are legal); every user and day key must be its canonical
// decimal spelling; counts must be canonical non-negative integers. Duplicate
// keys anywhere are rejected by deerStrictJSON. A rejected value is never
// repaired or merged.
func deerParseMonth(raw []byte, month string) (deerMonthRecord, error) {
	if err := deerStrictJSON(raw); err != nil {
		return deerMonthRecord{}, fmt.Errorf("%w: invalid json: %v", errDeerCorrupt, err)
	}
	fields, ok := deerObjectFields(raw)
	if !ok {
		return deerMonthRecord{}, fmt.Errorf("%w: root is not an object", errDeerCorrupt)
	}
	versionRaw, ok := fields["version"]
	if !ok {
		return deerMonthRecord{}, fmt.Errorf("%w: version is missing", errDeerCorrupt)
	}
	version, ok := deerStrictJSONInt(versionRaw)
	if !ok || version != deerMonthVersion {
		return deerMonthRecord{}, fmt.Errorf("%w: unsupported version", errDeerCorrupt)
	}
	monthRaw, ok := fields["month"]
	if !ok {
		return deerMonthRecord{}, fmt.Errorf("%w: month is missing", errDeerCorrupt)
	}
	header, ok := deerStrictString(monthRaw)
	if !ok || header != month {
		return deerMonthRecord{}, fmt.Errorf("%w: month header mismatch", errDeerCorrupt)
	}
	usersRaw, ok := fields["users"]
	if !ok {
		return deerMonthRecord{}, fmt.Errorf("%w: users is missing", errDeerCorrupt)
	}
	users, ok := deerObjectFields(usersRaw)
	if !ok {
		return deerMonthRecord{}, fmt.Errorf("%w: users is not an object", errDeerCorrupt)
	}
	daysInMonth, err := deerDaysInMonth(month)
	if err != nil {
		return deerMonthRecord{}, err
	}
	record := deerMonthRecord{Version: int(version), Month: header, Users: make(map[string]deerUserRecord, len(users))}
	for rawUser, userRaw := range users {
		userID, ok := deerStrictJSONInt([]byte(rawUser))
		if !ok || userID <= 0 || deerUserKey(userID) != rawUser {
			return deerMonthRecord{}, fmt.Errorf("%w: invalid user id %q", errDeerCorrupt, rawUser)
		}
		userFields, ok := deerObjectFields(userRaw)
		if !ok {
			return deerMonthRecord{}, fmt.Errorf("%w: user %q is not an object", errDeerCorrupt, rawUser)
		}
		daysRaw, ok := userFields["days"]
		if !ok {
			return deerMonthRecord{}, fmt.Errorf("%w: user %q days is missing", errDeerCorrupt, rawUser)
		}
		days, ok := deerObjectFields(daysRaw)
		if !ok {
			return deerMonthRecord{}, fmt.Errorf("%w: user %q days is not an object", errDeerCorrupt, rawUser)
		}
		user := deerUserRecord{Days: make(map[string]int64, len(days))}
		for rawDay, countRaw := range days {
			day, ok := deerStrictJSONInt([]byte(rawDay))
			if !ok || day < 1 || day > int64(daysInMonth) || deerDayKey(int(day)) != rawDay {
				return deerMonthRecord{}, fmt.Errorf("%w: invalid day %q", errDeerCorrupt, rawDay)
			}
			count, ok := deerStrictJSONInt(countRaw)
			if !ok {
				return deerMonthRecord{}, fmt.Errorf("%w: invalid count for day %q", errDeerCorrupt, rawDay)
			}
			user.Days[rawDay] = count
		}
		record.Users[rawUser] = user
	}
	return record, nil
}

// deerEncodeMonth normalizes the record into its canonical wire form. Every
// write is a compare-and-swap on the bytes read in the same attempt, so the
// encoding must be deterministic.
func deerEncodeMonth(record deerMonthRecord) ([]byte, error) {
	record.Version = deerMonthVersion
	raw, err := json.Marshal(record)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errDeerStore, err)
	}
	return raw, nil
}

// deerStoreMonth compares the freshly encoded record against the bytes read in
// this attempt and reports whether it landed. A false result is a normal race
// the caller retries, never a storage failure.
func deerStoreMonth(ctx context.Context, store sdk.KVStore, key string, rawOld, rawNew []byte) (bool, error) {
	swapped, err := store.CompareAndSwap(ctx, key, rawOld, rawNew, 0)
	if err != nil {
		return false, fmt.Errorf("%w: %v", errDeerStore, err)
	}
	return swapped, nil
}

// deerEnsureUser returns the member's day map and whether the member was newly
// added to the month. A newly created member is persisted even when the count
// stays zero (戒鹿 on an empty month), which is what lets a zero-total member
// appear on the leaderboard as its own record instead of a phantom entry.
func deerEnsureUser(record *deerMonthRecord, userID int64) (map[string]int64, bool) {
	if record.Users == nil {
		record.Users = map[string]deerUserRecord{}
	}
	key := deerUserKey(userID)
	user, ok := record.Users[key]
	if !ok {
		record.Users[key] = deerUserRecord{Days: map[string]int64{}}
		return record.Users[key].Days, true
	}
	if user.Days == nil {
		user.Days = map[string]int64{}
		record.Users[key] = user
	}
	return user.Days, false
}

// deerUserTotal sums day counts with an explicit overflow check so a hostile
// record cannot wrap to a small positive leaderboard total.
func deerUserTotal(days map[string]int64) (int64, error) {
	var total int64
	for _, count := range days {
		if count > math.MaxInt64-total {
			return 0, errDeerOverflow
		}
		total += count
	}
	return total, nil
}

// deerView is the immutable snapshot handed to the renderer after the month
// lock is released. Its Days map is a fresh copy, so rendering cannot race with
// another member's update of the shared stored map.
type deerView struct {
	Month   string
	UserID  int64
	Name    string
	Days    map[int]int64
	Total   int64
	Counted int
	Today   int
}

func deerViewOf(record deerMonthRecord, userID int64, name string, today int) (deerView, error) {
	view := deerView{Month: record.Month, UserID: userID, Name: name, Days: map[int]int64{}, Today: today}
	raw := record.Users[deerUserKey(userID)]
	for rawDay, count := range raw.Days {
		day, err := strconv.Atoi(rawDay)
		if err != nil || day < 1 || day > deerDayLimit {
			return deerView{}, fmt.Errorf("%w: invalid view day", errDeerCorrupt)
		}
		view.Days[day] = count
		if count > 0 {
			view.Counted++
		}
	}
	total, err := deerUserTotal(raw.Days)
	if err != nil {
		return deerView{}, err
	}
	view.Total = total
	return view, nil
}

// deerMutationResult carries the post-write snapshot and the user-facing
// operation status. Rendering happens after the caller unlocks, using this
// snapshot rather than the shared stored structure.
type deerMutationResult struct {
	Record deerMonthRecord
	Status string
	Today  int
}

// deerNow is the single time snapshot of one command. The month key, the
// today bound, the stored day and the rendered "today" marker all derive from
// this value, so a command cannot start on one day and finish on another.
type deerNow struct {
	Month string
	Today int
}

func (p *deerPlugin) snapshotNow() deerNow {
	now := p.now()
	return deerNow{Month: now.Format(deerMonthLayout), Today: now.Day()}
}

// deerCheckAddWithinMonth rejects an increment that would make the member's
// monthly total unrepresentable. It runs before any assignment, so a rejected
// command leaves the stored bytes untouched.
func deerCheckAddWithinMonth(days map[string]int64, current, next int64) error {
	total, err := deerUserTotal(days)
	if err != nil {
		return errDeerOverflow
	}
	if next < current {
		return nil
	}
	if next-current > math.MaxInt64-total {
		return errDeerOverflow
	}
	return nil
}

func (p *deerPlugin) mutateToday(ctx context.Context, c *sdk.Context, now deerNow) (deerMutationResult, error) {
	key := deerMonthKey(c.Runtime.AccountID, now.Month)

	unlock := p.locks.lock(key)
	defer unlock()

	for attempt := 0; attempt < deerCASAttempts; attempt++ {
		record, raw, _, err := deerLoadMonth(ctx, c.Store, key, now.Month)
		if err != nil {
			return deerMutationResult{}, err
		}
		days, _ := deerEnsureUser(&record, c.Event.UserID)
		current := days[deerDayKey(now.Today)]
		if current == math.MaxInt64 {
			return deerMutationResult{}, errDeerDayOverflow
		}
		if err := deerCheckAddWithinMonth(days, current, current+1); err != nil {
			return deerMutationResult{}, err
		}
		days[deerDayKey(now.Today)] = current + 1
		encoded, err := deerEncodeMonth(record)
		if err != nil {
			return deerMutationResult{}, err
		}
		swapped, err := deerStoreMonth(ctx, c.Store, key, raw, encoded)
		if err != nil {
			return deerMutationResult{}, err
		}
		if swapped {
			return deerMutationResult{Record: record, Status: fmt.Sprintf("今天第 %d 次", current+1), Today: now.Today}, nil
		}
	}
	return deerMutationResult{}, errDeerConflict
}

// mutateMakeup only fills an empty day. It never reduces an existing positive
// count: the Node original assigned 1 unconditionally, which this rewrite
// deliberately fixes.
func (p *deerPlugin) mutateMakeup(ctx context.Context, c *sdk.Context, day int, now deerNow) (deerMutationResult, error) {
	key := deerMonthKey(c.Runtime.AccountID, now.Month)

	unlock := p.locks.lock(key)
	defer unlock()

	for attempt := 0; attempt < deerCASAttempts; attempt++ {
		record, raw, _, err := deerLoadMonth(ctx, c.Store, key, now.Month)
		if err != nil {
			return deerMutationResult{}, err
		}
		days, _ := deerEnsureUser(&record, c.Event.UserID)
		current := days[deerDayKey(day)]
		if current > 0 {
			return deerMutationResult{
				Record: record,
				Status: fmt.Sprintf("%d 日已有 %d 次，保持不变", day, current),
				Today:  now.Today,
			}, nil
		}
		if err := deerCheckAddWithinMonth(days, current, 1); err != nil {
			return deerMutationResult{}, err
		}
		days[deerDayKey(day)] = 1
		encoded, err := deerEncodeMonth(record)
		if err != nil {
			return deerMutationResult{}, err
		}
		swapped, err := deerStoreMonth(ctx, c.Store, key, raw, encoded)
		if err != nil {
			return deerMutationResult{}, err
		}
		if swapped {
			return deerMutationResult{Record: record, Status: fmt.Sprintf("补签 %d 日成功", day), Today: now.Today}, nil
		}
	}
	return deerMutationResult{}, errDeerConflict
}

// mutateHelpLocked increments the target's count for today. The caller must
// already hold the target owner's friend-record lock, which is always acquired
// before this month lock. The increment check runs before any assignment, so an
// overflow or a failed write never leaves a partial record.
func (p *deerPlugin) mutateHelpLocked(ctx context.Context, c *sdk.Context, targetID int64, now deerNow) (deerMutationResult, error) {
	key := deerMonthKey(c.Runtime.AccountID, now.Month)

	unlock := p.locks.lock(key)
	defer unlock()

	for attempt := 0; attempt < deerCASAttempts; attempt++ {
		record, raw, _, err := deerLoadMonth(ctx, c.Store, key, now.Month)
		if err != nil {
			return deerMutationResult{}, err
		}
		days, _ := deerEnsureUser(&record, targetID)
		current := days[deerDayKey(now.Today)]
		if current == math.MaxInt64 {
			return deerMutationResult{}, errDeerDayOverflow
		}
		if err := deerCheckAddWithinMonth(days, current, current+1); err != nil {
			return deerMutationResult{}, err
		}
		days[deerDayKey(now.Today)] = current + 1
		encoded, err := deerEncodeMonth(record)
		if err != nil {
			return deerMutationResult{}, err
		}
		swapped, err := deerStoreMonth(ctx, c.Store, key, raw, encoded)
		if err != nil {
			return deerMutationResult{}, err
		}
		if swapped {
			return deerMutationResult{Record: record, Status: fmt.Sprintf("今天第 %d 次", current+1), Today: now.Today}, nil
		}
	}
	return deerMutationResult{}, errDeerConflict
}

// mutateWithdraw decrements today (floor zero) or clears a past day. It never
// produces a negative count.
func (p *deerPlugin) mutateWithdraw(ctx context.Context, c *sdk.Context, day int, explicit bool, now deerNow) (deerMutationResult, error) {
	key := deerMonthKey(c.Runtime.AccountID, now.Month)

	unlock := p.locks.lock(key)
	defer unlock()

	for attempt := 0; attempt < deerCASAttempts; attempt++ {
		record, raw, _, err := deerLoadMonth(ctx, c.Store, key, now.Month)
		if err != nil {
			return deerMutationResult{}, err
		}
		days, created := deerEnsureUser(&record, c.Event.UserID)

		status := ""
		write := false
		if !explicit || day == now.Today {
			current := days[deerDayKey(now.Today)]
			if current > 0 {
				current--
				days[deerDayKey(now.Today)] = current
				status = fmt.Sprintf("今天减为 %d 次", current)
				write = true
			} else if created {
				// A newly created member is persisted even at zero so the record
				// exists for the leaderboard.
				status = "今天已经是 0 次"
				write = true
			} else {
				return deerMutationResult{Record: record, Status: "今天已经是 0 次", Today: now.Today}, nil
			}
		} else {
			current := days[deerDayKey(day)]
			if current > 0 {
				days[deerDayKey(day)] = 0
				status = fmt.Sprintf("%d 日已清零", day)
				write = true
			} else if created {
				status = fmt.Sprintf("%d 日已经是 0 次", day)
				write = true
			} else {
				return deerMutationResult{Record: record, Status: fmt.Sprintf("%d 日已经是 0 次", day), Today: now.Today}, nil
			}
		}
		if !write {
			return deerMutationResult{Record: record, Status: status, Today: now.Today}, nil
		}
		encoded, err := deerEncodeMonth(record)
		if err != nil {
			return deerMutationResult{}, err
		}
		swapped, err := deerStoreMonth(ctx, c.Store, key, raw, encoded)
		if err != nil {
			return deerMutationResult{}, err
		}
		if swapped {
			return deerMutationResult{Record: record, Status: status, Today: now.Today}, nil
		}
	}
	return deerMutationResult{}, errDeerConflict
}
