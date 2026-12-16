package speech

// store.go owns the KV data model, the bounded in-process cache and the
// compare-and-swap write path. Every persisted value is aggregate numbers: no
// message body, nickname beyond the sender snapshot and no group name is ever
// stored (ADR 0030 §3).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	userCacheLimit    = 4096
	profileCacheLimit = 4096
	groupMemberLimit  = 5000
	accountGroupLimit = 1000
	dailyKeep         = 400
	weeklyKeep        = 60
	monthlyKeep       = 24
	yearlyKeep        = 10
	caseAttempts      = 8
	writeBudget       = 500 * time.Millisecond
	readBudget        = 2 * time.Second
	globalScanLimit   = 20000
	// globalScanBudgetDefault is the single shared read budget for one
	// cross-group aggregation (#水群全局统计).
	globalScanBudgetDefault = 3 * time.Second
	// globalSummaryCacheTTL bounds the per-account summary cache. Entries are
	// also invalidated immediately by record, clearGroup and clear.
	globalSummaryCacheTTL = 30 * time.Second
	// globalSummaryAccounts bounds how many account summaries are cached.
	globalSummaryAccounts = 64
	// cacheEpochStripes bounds the fixed-size stripe epoch arrays used to stop
	// stale cold reads from writing back into the in-process caches.
	cacheEpochStripes = 256
	// reportGroupMaxDefault bounds the cross-group scan of #水群查询.
	reportGroupMaxDefault = 200
)

var (
	errCorruptRecord = errors.New("speech: statistic record is corrupt")
	errStatsStore    = errors.New("speech: statistics store unavailable")
)

// CountWords is one time bucket of a member's activity.
type CountWords struct {
	Count uint64 `json:"c"`
	Words uint64 `json:"w"`
}

// UserStats is the per-account/per-group/per-user record. Maps are keyed by
// day (YYYY-MM-DD), ISO week (YYYY-Www), month (YYYY-MM) and year (YYYY).
type UserStats struct {
	UserID        int64                 `json:"u"`
	Nickname      string                `json:"n,omitempty"`
	Total         uint64                `json:"t"`
	TotalWords    uint64                `json:"tw"`
	ActiveDays    uint64                `json:"ad"`
	LastSpeakUnix int64                 `json:"ls,omitempty"`
	Daily         map[string]CountWords `json:"d,omitempty"`
	Weekly        map[string]CountWords `json:"w,omitempty"`
	Monthly       map[string]CountWords `json:"m,omitempty"`
	Yearly        map[string]CountWords `json:"y,omitempty"`
}

type groupIndex struct {
	Users []int64 `json:"users"`
}

type accountIndex struct {
	Groups       []int64 `json:"groups"`
	EarliestUnix int64   `json:"earliest,omitempty"`
}

// UnlockedAch records when one achievement was unlocked.
type UnlockedAch struct {
	UnlockedAt int64 `json:"at"`
}

// AchievementProfile is the per-user achievement state in one group.
type AchievementProfile struct {
	Unlocked   map[string]UnlockedAch `json:"unlocked,omitempty"`
	Progress   map[string]int         `json:"progress,omitempty"`
	ProgressAt map[string]int64       `json:"progress_at,omitempty"`
	DisplayID  string                 `json:"display,omitempty"`
}

func userKey(account, group, user int64) string {
	return fmt.Sprintf("u:%d:%d:%d", account, group, user)
}

func groupKey(account, group int64) string {
	return fmt.Sprintf("g:%d:%d", account, group)
}

func accountKey(account int64) string {
	return fmt.Sprintf("idx:%d", account)
}

func achievementKey(account, group, user int64) string {
	return fmt.Sprintf("ach:%d:%d:%d", account, group, user)
}

func overrideKey(account int64) string {
	return fmt.Sprintf("cfg:%d", account)
}

// maskGroupID keeps the output useful while never printing a full group id.
func maskGroupID(id int64) string {
	if id <= 0 {
		return "—"
	}
	digits := fmt.Sprintf("%d", id)
	if len(digits) <= 4 {
		return strings.Repeat("*", len(digits))
	}
	return digits[:2] + strings.Repeat("*", len(digits)-4) + digits[len(digits)-2:]
}

func sanitizeNickname(value string) string {
	value = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value))
	if value == "" {
		return ""
	}
	if utf8.RuneCountInString(value) > 32 {
		runes := []rune(value)
		value = string(runes[:32])
	}
	return value
}

// countableMessage decides whether one event is recorded and how many units it
// carries (ADR 0030 §2).
func countableMessage(event *sdk.Event, cfg speechConfig, account int64) (uint64, bool) {
	if event == nil || event.PostType != "message" || event.MessageType != "group" {
		return 0, false
	}
	if event.GroupID <= 0 || event.UserID <= 0 || account <= 0 {
		return 0, false
	}
	if !cfg.CountBotMessages && event.UserID == account {
		return 0, false
	}
	words := uint64(0)
	textSegments := 0
	otherSegments := 0
	for _, segment := range event.Message {
		if segment.Type == "text" {
			value, _ := segment.Data["text"].(string)
			if strings.TrimSpace(value) != "" {
				textSegments++
			}
			words += uint64(utf8.RuneCountInString(value))
			continue
		}
		otherSegments++
		words++
	}
	if cfg.OnlyTextMessages && (textSegments == 0 || otherSegments > 0) {
		return 0, false
	}
	if !cfg.EnableWordCount {
		words = 0
	}
	return words, true
}

type userEntry struct {
	raw   []byte
	stats UserStats
}

type profileEntry struct {
	raw     []byte
	profile AchievementProfile
}

type statsCache struct {
	mu       sync.Mutex
	users    map[string]*userEntry
	userKeys []string
	profiles map[string]*profileEntry
	profKeys []string

	// members and groups remember index writes that are already persisted, so
	// the hot path can skip the g:/idx: reads. An entry is only ever added
	// after a confirmed read or a successful swap.
	members     map[string]map[int64]struct{}
	memberOrder []string
	groups      map[int64]map[int64]struct{}

	// Fixed-size stripe epochs (FNV-1a 64-bit % cacheEpochStripes). A cold read
	// samples the stripe before Get and only writes the value back when the
	// stripe did not change, so a concurrent commit, drop or clear can never be
	// overwritten by an older snapshot or resurrect a cleared key.
	userEpochs   [cacheEpochStripes]uint64
	profEpochs   [cacheEpochStripes]uint64
	memberEpochs [cacheEpochStripes]uint64
	groupEpochs  [cacheEpochStripes]uint64
}

func newStatsCache() *statsCache {
	return &statsCache{
		users:    map[string]*userEntry{},
		profiles: map[string]*profileEntry{},
		members:  map[string]map[int64]struct{}{},
		groups:   map[int64]map[int64]struct{}{},
	}
}

func cacheEpochStripe(key string) int {
	hasher := fnv.New64a()
	_, _ = hasher.Write([]byte(key))
	return int(hasher.Sum64() % cacheEpochStripes)
}

func (c *statsCache) userEpoch(key string) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.userEpochs[cacheEpochStripe(key)]
}

func (c *statsCache) profileEpoch(key string) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.profEpochs[cacheEpochStripe(key)]
}

func (c *statsCache) memberEpoch(key string) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.memberEpochs[cacheEpochStripe(key)]
}

func (c *statsCache) groupEpoch(account int64) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.groupEpochs[cacheEpochStripe(accountKey(account))]
}

func (c *statsCache) user(key string) (*userEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.users[key]
	if ok {
		c.touchLocked(&c.userKeys, key)
	}
	return entry, ok
}

// storeUserLocked writes one committed user entry and evicts the oldest key
// beyond the LRU bound. The caller holds c.mu.
func (c *statsCache) storeUserLocked(key string, raw []byte, stats UserStats) {
	if _, exists := c.users[key]; !exists {
		c.userKeys = append(c.userKeys, key)
	} else {
		c.touchLocked(&c.userKeys, key)
	}
	c.users[key] = &userEntry{raw: append([]byte(nil), raw...), stats: cloneStats(stats)}
	for len(c.users) > userCacheLimit {
		victim := c.userKeys[0]
		c.userKeys = c.userKeys[1:]
		delete(c.users, victim)
	}
}

// putUserCommitted always writes and advances the stripe epoch. It is used by
// confirmed writers (record CAS success) so a concurrent cold read cannot
// overwrite the newer snapshot or resurrect a cleared key.
func (c *statsCache) putUserCommitted(key string, raw []byte, stats UserStats) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.storeUserLocked(key, raw, stats)
	c.userEpochs[cacheEpochStripe(key)]++
}

// putUserIfFresh writes a cold-read value back only when the stripe epoch is
// still the one sampled before the KV read and the key is not already cached.
func (c *statsCache) putUserIfFresh(key string, seenEpoch uint64, raw []byte, stats UserStats) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	stripe := cacheEpochStripe(key)
	if c.userEpochs[stripe] != seenEpoch {
		return false
	}
	if _, exists := c.users[key]; exists {
		return false
	}
	c.storeUserLocked(key, raw, stats)
	return true
}

// putUser keeps the historical name for callers that seed the cache directly;
// it has committed semantics.
func (c *statsCache) putUser(key string, raw []byte, stats UserStats) {
	c.putUserCommitted(key, raw, stats)
}

func (c *statsCache) dropUser(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.users, key)
	for index, existing := range c.userKeys {
		if existing == key {
			c.userKeys = append(c.userKeys[:index], c.userKeys[index+1:]...)
			break
		}
	}
	c.userEpochs[cacheEpochStripe(key)]++
}

func (c *statsCache) profile(key string) (*profileEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.profiles[key]
	if ok {
		c.touchLocked(&c.profKeys, key)
	}
	return entry, ok
}

// storeProfileLocked writes one committed profile entry with LRU eviction. The
// caller holds c.mu.
func (c *statsCache) storeProfileLocked(key string, raw []byte, profile AchievementProfile) {
	if _, exists := c.profiles[key]; !exists {
		c.profKeys = append(c.profKeys, key)
	} else {
		c.touchLocked(&c.profKeys, key)
	}
	c.profiles[key] = &profileEntry{raw: append([]byte(nil), raw...), profile: cloneProfile(profile)}
	for len(c.profiles) > profileCacheLimit {
		victim := c.profKeys[0]
		c.profKeys = c.profKeys[1:]
		delete(c.profiles, victim)
	}
}

func (c *statsCache) putProfileCommitted(key string, raw []byte, profile AchievementProfile) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.storeProfileLocked(key, raw, profile)
	c.profEpochs[cacheEpochStripe(key)]++
}

func (c *statsCache) putProfileIfFresh(key string, seenEpoch uint64, raw []byte, profile AchievementProfile) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	stripe := cacheEpochStripe(key)
	if c.profEpochs[stripe] != seenEpoch {
		return false
	}
	if _, exists := c.profiles[key]; exists {
		return false
	}
	c.storeProfileLocked(key, raw, profile)
	return true
}

// putProfile keeps the historical name with committed semantics.
func (c *statsCache) putProfile(key string, raw []byte, profile AchievementProfile) {
	c.putProfileCommitted(key, raw, profile)
}

func (c *statsCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.users = map[string]*userEntry{}
	c.userKeys = nil
	c.profiles = map[string]*profileEntry{}
	c.profKeys = nil
	c.members = map[string]map[int64]struct{}{}
	c.memberOrder = nil
	c.groups = map[int64]map[int64]struct{}{}
	for stripe := 0; stripe < cacheEpochStripes; stripe++ {
		c.userEpochs[stripe]++
		c.profEpochs[stripe]++
		c.memberEpochs[stripe]++
		c.groupEpochs[stripe]++
	}
}

func (c *statsCache) dropProfile(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.profiles, key)
	for index, existing := range c.profKeys {
		if existing == key {
			c.profKeys = append(c.profKeys[:index], c.profKeys[index+1:]...)
			break
		}
	}
	c.profEpochs[cacheEpochStripe(key)]++
}

func (c *statsCache) memberKnown(key string, user int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.members[key][user]
	return ok
}

// markMembersLocked records ids for groupKey. The caller holds c.mu.
func (c *statsCache) markMembersLocked(key string, ids []int64) {
	set, exists := c.members[key]
	if !exists {
		set = map[int64]struct{}{}
		c.members[key] = set
		c.memberOrder = append(c.memberOrder, key)
		for len(c.memberOrder) > accountGroupLimit {
			victim := c.memberOrder[0]
			c.memberOrder = c.memberOrder[1:]
			delete(c.members, victim)
		}
	}
	for index, id := range ids {
		if index >= groupMemberLimit {
			break
		}
		set[id] = struct{}{}
	}
}

// markMembersCommitted records ids confirmed by a successful CAS and advances
// the stripe epoch so in-flight cold reads cannot write stale sets back.
func (c *statsCache) markMembersCommitted(key string, ids []int64) {
	if len(ids) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.markMembersLocked(key, ids)
	c.memberEpochs[cacheEpochStripe(key)]++
}

// markMembers records ids with committed semantics (historical name).
func (c *statsCache) markMembers(key string, ids []int64) {
	c.markMembersCommitted(key, ids)
}

// markMembersIfFresh records ids confirmed only by a Get when the stripe epoch
// is unchanged since the read started.
func (c *statsCache) markMembersIfFresh(key string, seenEpoch uint64, ids []int64) bool {
	if len(ids) == 0 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	stripe := cacheEpochStripe(key)
	if c.memberEpochs[stripe] != seenEpoch {
		return false
	}
	c.markMembersLocked(key, ids)
	return true
}

func (c *statsCache) dropMembers(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.members, key)
	for index, existing := range c.memberOrder {
		if existing == key {
			c.memberOrder = append(c.memberOrder[:index], c.memberOrder[index+1:]...)
			break
		}
	}
	c.memberEpochs[cacheEpochStripe(key)]++
}

func (c *statsCache) groupKnown(account, group int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.groups[account][group]
	return ok
}

func (c *statsCache) markGroupLocked(account, group int64) {
	set, exists := c.groups[account]
	if !exists {
		if len(c.groups) >= accountGroupLimit {
			for victim := range c.groups {
				delete(c.groups, victim)
				break
			}
		}
		set = map[int64]struct{}{}
		c.groups[account] = set
	}
	if len(set) < accountGroupLimit {
		set[group] = struct{}{}
	}
}

// markGroupCommitted records a group confirmed by a successful CAS and bumps
// the account stripe epoch.
func (c *statsCache) markGroupCommitted(account, group int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.markGroupLocked(account, group)
	c.groupEpochs[cacheEpochStripe(accountKey(account))]++
}

// markGroup records a group with committed semantics (historical name).
func (c *statsCache) markGroup(account, group int64) {
	c.markGroupCommitted(account, group)
}

func (c *statsCache) markGroupIfFresh(account, group int64, seenEpoch uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	stripe := cacheEpochStripe(accountKey(account))
	if c.groupEpochs[stripe] != seenEpoch {
		return false
	}
	c.markGroupLocked(account, group)
	return true
}

func (c *statsCache) dropGroup(account, group int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.groups[account], group)
	if len(c.groups[account]) == 0 {
		delete(c.groups, account)
	}
	c.groupEpochs[cacheEpochStripe(accountKey(account))]++
}

func (c *statsCache) touchLocked(order *[]string, key string) {
	list := *order
	for index, existing := range list {
		if existing != key {
			continue
		}
		copy(list[index:], list[index+1:])
		list[len(list)-1] = key
		return
	}
}

func cloneStats(stats UserStats) UserStats {
	clone := stats
	clone.Daily = cloneBuckets(stats.Daily)
	clone.Weekly = cloneBuckets(stats.Weekly)
	clone.Monthly = cloneBuckets(stats.Monthly)
	clone.Yearly = cloneBuckets(stats.Yearly)
	return clone
}

func cloneBuckets(source map[string]CountWords) map[string]CountWords {
	if source == nil {
		return map[string]CountWords{}
	}
	clone := make(map[string]CountWords, len(source))
	for key, value := range source {
		clone[key] = value
	}
	return clone
}

func cloneProfile(profile AchievementProfile) AchievementProfile {
	clone := profile
	clone.Unlocked = make(map[string]UnlockedAch, len(profile.Unlocked))
	for key, value := range profile.Unlocked {
		clone.Unlocked[key] = value
	}
	clone.Progress = make(map[string]int, len(profile.Progress))
	for key, value := range profile.Progress {
		clone.Progress[key] = value
	}
	clone.ProgressAt = make(map[string]int64, len(profile.ProgressAt))
	for key, value := range profile.ProgressAt {
		clone.ProgressAt[key] = value
	}
	return clone
}

// overrideCacheTTL bounds how often the hot path re-reads one account's runtime
// override. A master command invalidates the entry immediately.
const overrideCacheTTL = 30 * time.Second

// groupGlobalSummary is one group row of the account-wide summary. Members is
// always the exact index count; Messages/Words aggregate the member records
// scanned so far. Partial marks a group whose members were not all read
// because the shared scan budget or the global member-key cap ran out.
type groupGlobalSummary struct {
	GroupID  int64
	Members  int
	Messages uint64
	Words    uint64
	Partial  bool
}

// accountGlobalSummary is the bounded cross-group aggregation behind
// #水群全局统计. Groups is sorted with complete groups first, then Messages,
// Words, Members descending and GroupID ascending.
type accountGlobalSummary struct {
	Groups        []groupGlobalSummary
	TotalMsgs     uint64
	TotalWords    uint64
	MemberTotal   int
	EarliestUnix  int64
	Truncated     bool
	HasError      bool
	BudgetExpired bool
	CapReached    bool
}

// incomplete reports whether any degradation flag is set. Incomplete results
// are never cached for the 30s summary window.
func (s accountGlobalSummary) incomplete() bool {
	return s.Truncated || s.HasError || s.BudgetExpired || s.CapReached
}

type globalSummaryEntry struct {
	summary accountGlobalSummary
	expires time.Time
}

func cloneGlobalSummary(source accountGlobalSummary) accountGlobalSummary {
	clone := source
	clone.Groups = append([]groupGlobalSummary(nil), source.Groups...)
	return clone
}

type overrideEntry struct {
	raw     []byte
	expires time.Time
}

// statsStore is the only writer of the KV records.
type statsStore struct {
	cache *statsCache

	mu        sync.Mutex
	overrides map[int64]overrideEntry

	gmu    sync.Mutex
	gnames map[string]groupNameEntry
	gorder []string

	// sumMu guards the per-account summary cache and its invalidation epoch.
	// Only complete (non-truncated) summaries are cached.
	sumMu        sync.Mutex
	summaries    map[int64]globalSummaryEntry
	summaryOrder []int64
	summaryEpoch uint64
	// globalScanMax and globalScanTimeout bound one cross-group aggregation
	// (#水群全局统计). Zero falls back to the package defaults; tests inject
	// smaller values instead of writing tens of thousands of records.
	globalScanMax     int
	globalScanTimeout time.Duration
	// boardScanMax injects a smaller single-group scan cap for tests; zero
	// falls back to boardScanLimit (5000, aligned with groupMemberLimit).
	boardScanMax int
	// reportGroupMax injects a smaller cross-group scan cap for #水群查询;
	// zero falls back to reportGroupMaxDefault (200).
	reportGroupMax int
}

func newStatsStore() *statsStore {
	return &statsStore{
		cache:             newStatsCache(),
		overrides:         map[int64]overrideEntry{},
		gnames:            map[string]groupNameEntry{},
		summaries:         map[int64]globalSummaryEntry{},
		globalScanMax:     globalScanLimit,
		globalScanTimeout: globalScanBudgetDefault,
		boardScanMax:      boardScanLimit,
		reportGroupMax:    reportGroupMaxDefault,
	}
}

func (s *statsStore) clear() {
	s.cache.clear()
	s.mu.Lock()
	s.overrides = map[int64]overrideEntry{}
	s.mu.Unlock()
	s.clearGroupNames()
	s.sumMu.Lock()
	s.summaries = map[int64]globalSummaryEntry{}
	s.summaryOrder = nil
	s.summaryEpoch++
	s.sumMu.Unlock()
}

// overrideJSON reads the account override through a short in-process cache, so
// counting one message does not add a SELECT beside the counter CAS.
func (s *statsStore) overrideJSON(ctx context.Context, c *sdk.Context, account int64) ([]byte, error) {
	if account <= 0 || c == nil || c.Store == nil {
		return nil, nil
	}
	now := time.Now()
	s.mu.Lock()
	entry, ok := s.overrides[account]
	s.mu.Unlock()
	if ok && entry.expires.After(now) {
		return append([]byte(nil), entry.raw...), nil
	}
	raw, err := overrideJSONOf(ctx, c, account)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.overrides == nil {
		s.overrides = map[int64]overrideEntry{}
	}
	s.overrides[account] = overrideEntry{raw: append([]byte(nil), raw...), expires: now.Add(overrideCacheTTL)}
	s.mu.Unlock()
	return raw, nil
}

func (s *statsStore) invalidateOverride(account int64) {
	s.mu.Lock()
	delete(s.overrides, account)
	s.mu.Unlock()
}

// record applies one message to the member's group record. The delta closure is
// re-applied to the freshest base after every lost swap, so no increment is
// ever dropped.
func (s *statsStore) record(ctx context.Context, c *sdk.Context, now time.Time, nickname string, words uint64) (UserStats, error) {
	if c == nil || c.Store == nil || c.Event == nil {
		return UserStats{}, errStatsStore
	}
	account := accountID(c)
	group := c.Event.GroupID
	user := c.Event.UserID
	key := userKey(account, group, user)
	day := now.Format("2006-01-02")
	week := isoWeekKey(now)
	month := now.Format("2006-01")
	year := now.Format("2006")
	apply := func(stats *UserStats) bool {
		if stats.Daily == nil {
			stats.Daily = map[string]CountWords{}
		}
		if stats.Weekly == nil {
			stats.Weekly = map[string]CountWords{}
		}
		if stats.Monthly == nil {
			stats.Monthly = map[string]CountWords{}
		}
		if stats.Yearly == nil {
			stats.Yearly = map[string]CountWords{}
		}
		if _, exists := stats.Daily[day]; !exists {
			stats.ActiveDays++
		}
		stats.UserID = user
		if nickname != "" {
			stats.Nickname = nickname
		}
		stats.Total++
		stats.TotalWords += words
		stats.LastSpeakUnix = now.Unix()
		addBucket(stats.Daily, day, words)
		addBucket(stats.Weekly, week, words)
		addBucket(stats.Monthly, month, words)
		addBucket(stats.Yearly, year, words)
		pruneBuckets(stats.Daily, dailyKeep)
		pruneBuckets(stats.Weekly, weeklyKeep)
		pruneBuckets(stats.Monthly, monthlyKeep)
		pruneBuckets(stats.Yearly, yearlyKeep)
		return true
	}

	base, rawOld := UserStats{}, []byte(nil)
	if entry, ok := s.cache.user(key); ok {
		base, rawOld = entry.stats, entry.raw
	}
	for attempt := 0; attempt < caseAttempts; attempt++ {
		next := cloneStats(base)
		apply(&next)
		encoded, err := json.Marshal(next)
		if err != nil {
			return UserStats{}, err
		}
		writeCtx, cancel := context.WithTimeout(ctx, writeBudget)
		swapped, err := c.Store.CompareAndSwap(writeCtx, key, rawOld, encoded, 0)
		cancel()
		if err != nil {
			return UserStats{}, fmt.Errorf("%w: %v", errStatsStore, err)
		}
		if swapped {
			s.cache.putUserCommitted(key, encoded, next)
			s.dropGlobalSummary(account)
			return next, nil
		}
		readCtx, readCancel := context.WithTimeout(ctx, readBudget)
		raw, readErr := c.Store.Get(readCtx, key)
		readCancel()
		switch {
		case errors.Is(readErr, sdk.ErrKeyNotFound):
			base, rawOld = UserStats{}, nil
		case readErr != nil:
			return UserStats{}, fmt.Errorf("%w: %v", errStatsStore, readErr)
		default:
			var fresh UserStats
			if err := json.Unmarshal(raw, &fresh); err != nil {
				return UserStats{}, errCorruptRecord
			}
			base, rawOld = fresh, raw
		}
	}
	return UserStats{}, errStatsStore
}

func addBucket(buckets map[string]CountWords, key string, words uint64) {
	value := buckets[key]
	value.Count++
	value.Words += words
	buckets[key] = value
}

func pruneBuckets(buckets map[string]CountWords, keep int) {
	if len(buckets) <= keep {
		return
	}
	keys := make([]string, 0, len(buckets))
	for key := range buckets {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys[:len(keys)-keep] {
		delete(buckets, key)
	}
}

func isoWeekKey(now time.Time) string {
	year, week := now.ISOWeek()
	return fmt.Sprintf("%04d-W%02d", year, week)
}

func userStatsOf(ctx context.Context, c *sdk.Context, account, group, user int64) (UserStats, bool) {
	if c == nil || c.Store == nil {
		return UserStats{}, false
	}
	readCtx, cancel := context.WithTimeout(ctx, readBudget)
	raw, err := c.Store.Get(readCtx, userKey(account, group, user))
	cancel()
	if err != nil {
		return UserStats{}, false
	}
	var stats UserStats
	if json.Unmarshal(raw, &stats) != nil {
		return UserStats{}, false
	}
	return stats, true
}

// loadGroupMembers reads the group's member index and distinguishes a missing
// index (nil, nil) from a real read failure or a corrupt record. Destructive
// callers such as clearGroup must use this strict form so a storage outage can
// never be mistaken for an empty group and wipe the remaining records.
func loadGroupMembers(ctx context.Context, c *sdk.Context, account, group int64) ([]int64, error) {
	if c == nil || c.Store == nil {
		return nil, errStatsStore
	}
	readCtx, cancel := context.WithTimeout(ctx, readBudget)
	raw, err := c.Store.Get(readCtx, groupKey(account, group))
	cancel()
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errStatsStore, err)
	}
	var index groupIndex
	if json.Unmarshal(raw, &index) != nil {
		return nil, errCorruptRecord
	}
	return index.Users, nil
}

// groupMembers is the tolerant read-only view used by display paths: a read
// failure or corrupt record is an empty member list, never a write decision.
func groupMembers(ctx context.Context, c *sdk.Context, account, group int64) []int64 {
	users, err := loadGroupMembers(ctx, c, account, group)
	if err != nil {
		return nil
	}
	return users
}

// loadAccountIndex reads idx:<account> strictly: a missing key is the true
// empty account (nil error), while a real store failure is wrapped as
// errStatsStore and corrupt JSON is errCorruptRecord.
func loadAccountIndex(ctx context.Context, c *sdk.Context, account int64) (accountIndex, error) {
	if c == nil || c.Store == nil {
		return accountIndex{}, errStatsStore
	}
	readCtx, cancel := context.WithTimeout(ctx, readBudget)
	raw, err := c.Store.Get(readCtx, accountKey(account))
	cancel()
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return accountIndex{}, nil
	}
	if err != nil {
		return accountIndex{}, fmt.Errorf("%w: %v", errStatsStore, err)
	}
	var index accountIndex
	if json.Unmarshal(raw, &index) != nil {
		return accountIndex{}, errCorruptRecord
	}
	return index, nil
}

// accountGroups is the tolerant read-only wrapper used by display paths that
// cannot surface an error; strict callers use loadAccountIndex directly.
func accountGroups(ctx context.Context, c *sdk.Context, account int64) accountIndex {
	index, err := loadAccountIndex(ctx, c, account)
	if err != nil {
		return accountIndex{}
	}
	return index
}

// ensureIndexes records the (group, member) pair the first time a member speaks
// in a group. Both keys are written at most once per pair, so the hot path
// normally performs a single CAS on the user record only.
func (s *statsStore) ensureIndexes(ctx context.Context, c *sdk.Context, now time.Time) error {
	account := accountID(c)
	group := c.Event.GroupID
	user := c.Event.UserID
	if err := ensureGroupMember(ctx, c, s.cache, account, group, user); err != nil {
		return err
	}
	return ensureAccountGroup(ctx, c, s.cache, account, group, now)
}

func ensureGroupMember(ctx context.Context, c *sdk.Context, cache *statsCache, account, group, user int64) error {
	key := groupKey(account, group)
	// A hit means this pair is already persisted, so the hot path performs no
	// index read at all.
	if cache != nil && cache.memberKnown(key, user) {
		return nil
	}
	for attempt := 0; attempt < caseAttempts; attempt++ {
		epoch := uint64(0)
		if cache != nil {
			epoch = cache.memberEpoch(key)
		}
		readCtx, readCancel := context.WithTimeout(ctx, readBudget)
		raw, err := c.Store.Get(readCtx, key)
		readCancel()
		var index groupIndex
		switch {
		case errors.Is(err, sdk.ErrKeyNotFound):
			raw = nil
		case err != nil:
			return fmt.Errorf("%w: %v", errStatsStore, err)
		default:
			if json.Unmarshal(raw, &index) != nil {
				return errCorruptRecord
			}
		}
		if containsID(index.Users, user) {
			if cache != nil {
				// Get-confirmed membership only enters the cache while the stripe
				// epoch is unchanged; a concurrent clear must not be undone.
				cache.markMembersIfFresh(key, epoch, index.Users)
			}
			return nil
		}
		if len(index.Users) >= groupMemberLimit {
			// Nothing was persisted, so nothing may enter the cache.
			return nil
		}
		index.Users = append(index.Users, user)
		sort.Slice(index.Users, func(i, j int) bool { return index.Users[i] < index.Users[j] })
		encoded, err := json.Marshal(index)
		if err != nil {
			return err
		}
		writeCtx, cancel := context.WithTimeout(ctx, writeBudget)
		swapped, err := c.Store.CompareAndSwap(writeCtx, key, raw, encoded, 0)
		cancel()
		if err != nil {
			return fmt.Errorf("%w: %v", errStatsStore, err)
		}
		if swapped {
			if cache != nil {
				cache.markMembersCommitted(key, index.Users)
			}
			return nil
		}
	}
	return errStatsStore
}

func ensureAccountGroup(ctx context.Context, c *sdk.Context, cache *statsCache, account, group int64, now time.Time) error {
	key := accountKey(account)
	if cache != nil && cache.groupKnown(account, group) {
		return nil
	}
	for attempt := 0; attempt < caseAttempts; attempt++ {
		epoch := uint64(0)
		if cache != nil {
			epoch = cache.groupEpoch(account)
		}
		readCtx, readCancel := context.WithTimeout(ctx, readBudget)
		raw, err := c.Store.Get(readCtx, key)
		readCancel()
		var index accountIndex
		switch {
		case errors.Is(err, sdk.ErrKeyNotFound):
			raw = nil
		case err != nil:
			return fmt.Errorf("%w: %v", errStatsStore, err)
		default:
			if json.Unmarshal(raw, &index) != nil {
				return errCorruptRecord
			}
		}
		changed := false
		if !containsID(index.Groups, group) && len(index.Groups) < accountGroupLimit {
			index.Groups = append(index.Groups, group)
			sort.Slice(index.Groups, func(i, j int) bool { return index.Groups[i] < index.Groups[j] })
			changed = true
		}
		if index.EarliestUnix == 0 {
			index.EarliestUnix = now.Unix()
			changed = true
		}
		if !changed {
			// Only a group that is really recorded may enter the cache, and only
			// while the account's stripe epoch is still the sampled value.
			if cache != nil && containsID(index.Groups, group) {
				cache.markGroupIfFresh(account, group, epoch)
			}
			return nil
		}
		encoded, err := json.Marshal(index)
		if err != nil {
			return err
		}
		writeCtx, cancel := context.WithTimeout(ctx, writeBudget)
		swapped, err := c.Store.CompareAndSwap(writeCtx, key, raw, encoded, 0)
		cancel()
		if err != nil {
			return fmt.Errorf("%w: %v", errStatsStore, err)
		}
		if swapped {
			if cache != nil {
				cache.markGroupCommitted(account, group)
			}
			return nil
		}
	}
	return errStatsStore
}

func containsID(values []int64, want int64) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// profileOf loads (or creates) one member's achievement profile without writing.
func profileOf(ctx context.Context, c *sdk.Context, account, group, user int64) AchievementProfile {
	empty := AchievementProfile{Unlocked: map[string]UnlockedAch{}, Progress: map[string]int{}, ProgressAt: map[string]int64{}}
	if c == nil || c.Store == nil {
		return empty
	}
	readCtx, cancel := context.WithTimeout(ctx, readBudget)
	raw, err := c.Store.Get(readCtx, achievementKey(account, group, user))
	cancel()
	if err != nil {
		return empty
	}
	var profile AchievementProfile
	if json.Unmarshal(raw, &profile) != nil {
		return empty
	}
	if profile.Unlocked == nil {
		profile.Unlocked = map[string]UnlockedAch{}
	}
	if profile.Progress == nil {
		profile.Progress = map[string]int{}
	}
	if profile.ProgressAt == nil {
		profile.ProgressAt = map[string]int64{}
	}
	return profile
}

// emptyProfile returns a profile whose maps are ready for use.
func emptyProfile() AchievementProfile {
	return AchievementProfile{
		Unlocked:   map[string]UnlockedAch{},
		Progress:   map[string]int{},
		ProgressAt: map[string]int64{},
	}
}

// profileSnapshot returns the achievement profile plus the exact bytes the
// next compare-and-swap must expect. A cache miss reads the store once and
// seeds the cache, so a burst of messages costs one read at most.
func (s *statsStore) profileSnapshot(ctx context.Context, c *sdk.Context, key string) (AchievementProfile, []byte, bool) {
	if entry, ok := s.cache.profile(key); ok {
		return cloneProfile(entry.profile), entry.raw, true
	}
	if c == nil || c.Store == nil {
		return emptyProfile(), nil, false
	}
	seenEpoch := s.cache.profileEpoch(key)
	readCtx, cancel := context.WithTimeout(ctx, readBudget)
	raw, err := c.Store.Get(readCtx, key)
	cancel()
	switch {
	case errors.Is(err, sdk.ErrKeyNotFound):
		profile := emptyProfile()
		s.cache.putProfileIfFresh(key, seenEpoch, nil, profile)
		return profile, nil, true
	case err != nil:
		return emptyProfile(), nil, false
	}
	var profile AchievementProfile
	if json.Unmarshal(raw, &profile) != nil {
		return emptyProfile(), nil, false
	}
	if profile.Unlocked == nil {
		profile.Unlocked = map[string]UnlockedAch{}
	}
	if profile.Progress == nil {
		profile.Progress = map[string]int{}
	}
	if profile.ProgressAt == nil {
		profile.ProgressAt = map[string]int64{}
	}
	s.cache.putProfileIfFresh(key, seenEpoch, raw, profile)
	return cloneProfile(profile), raw, true
}

// mutateProfileFrom applies a change with compare-and-swap and reports whether
// the stored bytes really changed.
func (s *statsStore) mutateProfileFrom(ctx context.Context, c *sdk.Context, key string, base AchievementProfile, rawOld []byte, mutate func(*AchievementProfile) bool) (AchievementProfile, bool, error) {
	if c == nil || c.Store == nil {
		return base, false, errStatsStore
	}
	for attempt := 0; attempt < caseAttempts; attempt++ {
		next := cloneProfile(base)
		if next.Unlocked == nil {
			next.Unlocked = map[string]UnlockedAch{}
		}
		if next.Progress == nil {
			next.Progress = map[string]int{}
		}
		if next.ProgressAt == nil {
			next.ProgressAt = map[string]int64{}
		}
		if !mutate(&next) {
			return next, false, nil
		}
		encoded, err := json.Marshal(next)
		if err != nil {
			return next, false, err
		}
		writeCtx, cancel := context.WithTimeout(ctx, writeBudget)
		swapped, err := c.Store.CompareAndSwap(writeCtx, key, rawOld, encoded, 0)
		cancel()
		if err != nil {
			return next, false, fmt.Errorf("%w: %v", errStatsStore, err)
		}
		if swapped {
			s.cache.putProfileCommitted(key, encoded, next)
			return next, true, nil
		}
		readCtx, readCancel := context.WithTimeout(ctx, readBudget)
		raw, readErr := c.Store.Get(readCtx, key)
		readCancel()
		switch {
		case errors.Is(readErr, sdk.ErrKeyNotFound):
			base, rawOld = AchievementProfile{Unlocked: map[string]UnlockedAch{}, Progress: map[string]int{}, ProgressAt: map[string]int64{}}, nil
		case readErr != nil:
			return base, false, fmt.Errorf("%w: %v", errStatsStore, readErr)
		default:
			var fresh AchievementProfile
			if err := json.Unmarshal(raw, &fresh); err != nil {
				return base, false, errCorruptRecord
			}
			base, rawOld = fresh, raw
		}
	}
	return base, false, errStatsStore
}

// overrideJSON implements overrideReader for loadConfig.
func overrideJSONOf(ctx context.Context, c *sdk.Context, account int64) ([]byte, error) {
	if c == nil || c.Store == nil || account <= 0 {
		return nil, nil
	}
	readCtx, cancel := context.WithTimeout(ctx, readBudget)
	defer cancel()
	raw, err := c.Store.Get(readCtx, overrideKey(account))
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// mutateOverride applies one change with compare-and-swap and reports whether
// anything was really written, so a caller never announces an update that the
// closure declined to make.
func (s *statsStore) mutateOverride(ctx context.Context, c *sdk.Context, account int64, mutate func(*configOverride) bool) (bool, error) {
	if c == nil || c.Store == nil {
		return false, errStatsStore
	}
	key := overrideKey(account)
	for attempt := 0; attempt < caseAttempts; attempt++ {
		readCtx, readCancel := context.WithTimeout(ctx, readBudget)
		raw, err := c.Store.Get(readCtx, key)
		readCancel()
		var override configOverride
		switch {
		case errors.Is(err, sdk.ErrKeyNotFound):
			raw = nil
		case err != nil:
			return false, fmt.Errorf("%w: %v", errStatsStore, err)
		default:
			if json.Unmarshal(raw, &override) != nil {
				return false, errCorruptRecord
			}
		}
		if !mutate(&override) {
			return false, nil
		}
		encoded, err := json.Marshal(override)
		if err != nil {
			return false, err
		}
		writeCtx, cancel := context.WithTimeout(ctx, writeBudget)
		swapped, err := c.Store.CompareAndSwap(writeCtx, key, raw, encoded, 0)
		cancel()
		if err != nil {
			return false, fmt.Errorf("%w: %v", errStatsStore, err)
		}
		if swapped {
			s.invalidateOverride(account)
			return true, nil
		}
	}
	return false, errStatsStore
}

// boardScanLimit bounds one ranking scan. It is aligned with
// groupMemberLimit (5000) so every indexed member can enter the board; tests
// may inject a smaller statsStore.boardScanMax.
const boardScanLimit = 5000

// groupUsersScan is the structured result of one single-group member scan.
type groupUsersScan struct {
	Users        []UserStats
	IndexedTotal int
	Scanned      int
	Limit        int
	Truncated    bool
	TimedOut     bool
	AtIndexCap   bool
	ReadError    bool
}

// loadGroupUsers reads every indexed member record under one shared deadline,
// reusing the LRU first so a repeated board costs almost no storage calls. A
// large group (> userCacheLimit) is still fully scanned but its records are not
// written back into the LRU so it cannot wash out the hot ranking cache.
func (s *statsStore) loadGroupUsers(ctx context.Context, c *sdk.Context, account, group int64, limit int) groupUsersScan {
	if limit <= 0 {
		limit = s.boardScanMax
		if limit <= 0 {
			limit = boardScanLimit
		}
	}
	scan := groupUsersScan{Limit: limit}
	ids, err := loadGroupMembers(ctx, c, account, group)
	if err != nil {
		scan.ReadError = true
		return scan
	}
	scan.IndexedTotal = len(ids)
	if scan.IndexedTotal >= groupMemberLimit {
		scan.AtIndexCap = true
	}
	if len(ids) > limit {
		ids = ids[:limit]
		scan.Truncated = true
	}
	scan.Users = make([]UserStats, 0, len(ids))
	if c == nil || c.Store == nil || len(ids) == 0 {
		return scan
	}
	writeBack := scan.IndexedTotal <= userCacheLimit
	readCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for _, id := range ids {
		if readCtx.Err() != nil {
			scan.Truncated = true
			scan.TimedOut = true
			break
		}
		scan.Scanned++
		key := userKey(account, group, id)
		if entry, ok := s.cache.user(key); ok {
			stats := cloneStats(entry.stats)
			if stats.UserID == 0 {
				stats.UserID = id
			}
			scan.Users = append(scan.Users, stats)
			continue
		}
		seenEpoch := s.cache.userEpoch(key)
		raw, getErr := c.Store.Get(readCtx, key)
		if getErr != nil {
			if readCtx.Err() != nil || errors.Is(getErr, context.DeadlineExceeded) || errors.Is(getErr, context.Canceled) {
				scan.Truncated = true
				scan.TimedOut = true
				break
			}
			if errors.Is(getErr, sdk.ErrKeyNotFound) {
				continue
			}
			scan.ReadError = true
			continue
		}
		var stats UserStats
		if json.Unmarshal(raw, &stats) != nil {
			scan.ReadError = true
			continue
		}
		if stats.UserID == 0 {
			stats.UserID = id
		}
		if writeBack {
			s.cache.putUserIfFresh(key, seenEpoch, raw, stats)
		}
		scan.Users = append(scan.Users, stats)
	}
	return scan
}

// groupRecord is one group's slice of a member's cross-group report.
type groupRecord struct {
	GroupID int64
	Stats   UserStats
	Found   bool
}

// userGroupsScan is the structured result of one member's cross-group scan.
type userGroupsScan struct {
	Records      []groupRecord
	IndexedTotal int
	Scanned      int
	Limit        int
	Truncated    bool
	TimedOut     bool
	AtAccountCap bool
	ReadError    bool
}

// loadUserAcrossGroups reads one member's record in every indexed group and
// reports the real coverage/error state instead of silently truncating.
func loadUserAcrossGroups(ctx context.Context, c *sdk.Context, account, user int64, maxGroups int) userGroupsScan {
	if maxGroups <= 0 {
		maxGroups = reportGroupMaxDefault
	}
	scan := userGroupsScan{Limit: maxGroups}
	index, err := loadAccountIndex(ctx, c, account)
	if err != nil {
		scan.ReadError = true
		return scan
	}
	scan.IndexedTotal = len(index.Groups)
	if scan.IndexedTotal >= accountGroupLimit {
		scan.AtAccountCap = true
	}
	groups := index.Groups
	if len(groups) > maxGroups {
		groups = groups[:maxGroups]
		scan.Truncated = true
	}
	scan.Records = make([]groupRecord, 0, len(groups))
	if c == nil || c.Store == nil || len(groups) == 0 {
		return scan
	}
	readCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for _, group := range groups {
		if readCtx.Err() != nil {
			scan.Truncated = true
			scan.TimedOut = true
			break
		}
		scan.Scanned++
		raw, getErr := c.Store.Get(readCtx, userKey(account, group, user))
		if getErr != nil {
			if readCtx.Err() != nil || errors.Is(getErr, context.DeadlineExceeded) || errors.Is(getErr, context.Canceled) {
				scan.Truncated = true
				scan.TimedOut = true
				break
			}
			if errors.Is(getErr, sdk.ErrKeyNotFound) {
				scan.Records = append(scan.Records, groupRecord{GroupID: group})
				continue
			}
			scan.ReadError = true
			scan.Records = append(scan.Records, groupRecord{GroupID: group})
			continue
		}
		var stats UserStats
		if json.Unmarshal(raw, &stats) != nil {
			scan.ReadError = true
			scan.Records = append(scan.Records, groupRecord{GroupID: group})
			continue
		}
		scan.Records = append(scan.Records, groupRecord{GroupID: group, Stats: stats, Found: true})
	}
	return scan
}

// clearGroup deletes the group's records, both indexes and every in-process
// cache that mirrors them. The member index is read strictly: a missing index
// (never created or already cleared) is idempotent, but a real storage error
// or a corrupt index aborts before anything is deleted, and a deletion error
// is reported instead of pretending the wipe succeeded.
func (s *statsStore) clearGroup(ctx context.Context, c *sdk.Context, account, group int64) (int, error) {
	if c == nil || c.Store == nil {
		return 0, errStatsStore
	}
	// Drop the account summary first: even a failed wipe may already have
	// deleted some member records, so the next summary must recompute.
	s.dropGlobalSummary(account)
	users, err := loadGroupMembers(ctx, c, account, group)
	if err != nil {
		return 0, err
	}
	// Invalidate the account summary again when the wipe returns (success or
	// mid-way failure): a concurrent globalSummary may have finished while the
	// deletion loop was between keys and stored a residual summary.
	defer s.dropGlobalSummary(account)
	removed := 0
	for _, user := range users {
		dataKey := userKey(account, group, user)
		if err := deleteKey(ctx, c, dataKey); err != nil {
			return removed, err
		}
		profileKey := achievementKey(account, group, user)
		if err := deleteKey(ctx, c, profileKey); err != nil {
			return removed, err
		}
		s.cache.dropUser(dataKey)
		s.cache.dropProfile(profileKey)
		removed++
	}
	indexKey := groupKey(account, group)
	if err := deleteKey(ctx, c, indexKey); err != nil {
		return removed, err
	}
	s.cache.dropMembers(indexKey)
	metaKey := groupMetaKey(account, group)
	if err := deleteKey(ctx, c, metaKey); err != nil {
		return removed, err
	}
	s.dropGroupName(metaKey)
	if err := s.removeAccountGroup(ctx, c, account, group); err != nil {
		return removed, err
	}
	return removed, nil
}

// deleteKey removes one key, treating a missing key as success.
func deleteKey(ctx context.Context, c *sdk.Context, key string) error {
	writeCtx, cancel := context.WithTimeout(ctx, writeBudget)
	err := c.Store.Delete(writeCtx, key)
	cancel()
	if err == nil || errors.Is(err, sdk.ErrKeyNotFound) {
		return nil
	}
	return fmt.Errorf("%w: %v", errStatsStore, err)
}

// removeAccountGroup drops one group from idx:<account> with compare-and-swap,
// so a cleared group disappears from the group list and can be re-added later.
func (s *statsStore) removeAccountGroup(ctx context.Context, c *sdk.Context, account, group int64) error {
	key := accountKey(account)
	for attempt := 0; attempt < caseAttempts; attempt++ {
		readCtx, readCancel := context.WithTimeout(ctx, readBudget)
		raw, err := c.Store.Get(readCtx, key)
		readCancel()
		var index accountIndex
		switch {
		case errors.Is(err, sdk.ErrKeyNotFound):
			raw = nil
		case err != nil:
			return fmt.Errorf("%w: %v", errStatsStore, err)
		default:
			if json.Unmarshal(raw, &index) != nil {
				return errCorruptRecord
			}
		}
		kept := make([]int64, 0, len(index.Groups))
		for _, existing := range index.Groups {
			if existing != group {
				kept = append(kept, existing)
			}
		}
		if len(kept) == len(index.Groups) {
			s.cache.dropGroup(account, group)
			return nil
		}
		index.Groups = kept
		encoded, marshalErr := json.Marshal(index)
		if marshalErr != nil {
			return marshalErr
		}
		writeCtx, cancel := context.WithTimeout(ctx, writeBudget)
		swapped, swapErr := c.Store.CompareAndSwap(writeCtx, key, raw, encoded, 0)
		cancel()
		if swapErr != nil {
			return fmt.Errorf("%w: %v", errStatsStore, swapErr)
		}
		if swapped {
			s.cache.dropGroup(account, group)
			return nil
		}
	}
	return errStatsStore
}

// globalSummary returns the bounded cross-group aggregation for one account.
// Complete results are cached for globalSummaryCacheTTL; truncated results are
// never cached so the next query can retry. The returned Groups slice is a copy.
func (s *statsStore) globalSummary(ctx context.Context, c *sdk.Context, account int64) accountGlobalSummary {
	if s == nil || account <= 0 || c == nil || c.Store == nil {
		return accountGlobalSummary{}
	}
	if cached, ok := s.cachedGlobalSummary(account); ok {
		return cached
	}
	epoch := s.summaryEpochValue()
	summary := s.computeGlobalSummary(ctx, c, account)
	if !summary.incomplete() {
		s.storeGlobalSummary(account, summary, epoch)
	}
	return summary
}

// computeGlobalSummary reads every indexed group's member list for the exact
// base counts, then aggregates the members' u: records inside one shared read
// budget and one global KV-read cap. LRU hits cost no IO and do not count
// against the cap; the first KV read that would exceed the cap or the expired
// budget marks that group Partial and leaves already-complete groups intact.
func (s *statsStore) computeGlobalSummary(ctx context.Context, c *sdk.Context, account int64) accountGlobalSummary {
	summary := accountGlobalSummary{}
	index, err := loadAccountIndex(ctx, c, account)
	if err != nil {
		summary.HasError = true
		summary.Truncated = true
		return summary
	}
	summary.EarliestUnix = index.EarliestUnix
	if len(index.Groups) == 0 {
		return summary
	}
	type groupScan struct {
		group      int64
		ids        []int64
		loadFailed bool
	}
	scans := make([]groupScan, 0, len(index.Groups))
	for _, group := range index.Groups {
		ids, loadErr := loadGroupMembers(ctx, c, account, group)
		if loadErr != nil {
			summary.HasError = true
			summary.Truncated = true
			scans = append(scans, groupScan{group: group, loadFailed: true})
			continue
		}
		summary.MemberTotal += len(ids)
		scans = append(scans, groupScan{group: group, ids: ids})
	}
	limit := s.globalScanMax
	if limit <= 0 {
		limit = globalScanLimit
	}
	timeout := s.globalScanTimeout
	if timeout <= 0 {
		timeout = globalScanBudgetDefault
	}
	scanCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// Small accounts (the common case) benefit from writing the scanned users
	// back into the ranking LRU; a huge account must not wash that LRU out.
	writeBack := summary.MemberTotal <= userCacheLimit
	scanned := 0
	for _, scan := range scans {
		if scan.loadFailed {
			row := groupGlobalSummary{GroupID: scan.group, Partial: true}
			summary.Groups = append(summary.Groups, row)
			continue
		}
		row := groupGlobalSummary{GroupID: scan.group, Members: len(scan.ids)}
		complete := true
		for _, user := range scan.ids {
			if scanCtx.Err() != nil {
				summary.BudgetExpired = true
				complete = false
				break
			}
			key := userKey(account, scan.group, user)
			if entry, ok := s.cache.user(key); ok {
				row.Messages += entry.stats.Total
				row.Words += entry.stats.TotalWords
				continue
			}
			if scanned >= limit {
				summary.CapReached = true
				complete = false
				break
			}
			scanned++
			seenEpoch := s.cache.userEpoch(key)
			raw, getErr := c.Store.Get(scanCtx, key)
			if getErr != nil {
				if scanCtx.Err() != nil || errors.Is(getErr, context.DeadlineExceeded) || errors.Is(getErr, context.Canceled) {
					summary.BudgetExpired = true
					complete = false
					break
				}
				if errors.Is(getErr, sdk.ErrKeyNotFound) {
					// A stale index entry for a missing member record is not an
					// error; only real failures or corrupt JSON set HasError.
					continue
				}
				summary.HasError = true
				complete = false
				continue
			}
			var stats UserStats
			if json.Unmarshal(raw, &stats) != nil {
				summary.HasError = true
				complete = false
				continue
			}
			row.Messages += stats.Total
			row.Words += stats.TotalWords
			if writeBack {
				s.cache.putUserIfFresh(key, seenEpoch, raw, stats)
			}
		}
		if !complete {
			row.Partial = true
		}
		summary.TotalMsgs += row.Messages
		summary.TotalWords += row.Words
		summary.Groups = append(summary.Groups, row)
	}
	if summary.HasError || summary.BudgetExpired || summary.CapReached {
		summary.Truncated = true
	}
	sortGlobalGroups(summary.Groups)
	return summary
}

// sortGlobalGroups orders complete groups before partial ones, then by
// messages, words, members descending and group id ascending (ADR 0030 §4).
func sortGlobalGroups(groups []groupGlobalSummary) {
	sort.SliceStable(groups, func(i, j int) bool {
		a, b := groups[i], groups[j]
		if a.Partial != b.Partial {
			return !a.Partial
		}
		if a.Messages != b.Messages {
			return a.Messages > b.Messages
		}
		if a.Words != b.Words {
			return a.Words > b.Words
		}
		if a.Members != b.Members {
			return a.Members > b.Members
		}
		return a.GroupID < b.GroupID
	})
}

func (s *statsStore) summaryEpochValue() uint64 {
	s.sumMu.Lock()
	defer s.sumMu.Unlock()
	return s.summaryEpoch
}

func (s *statsStore) cachedGlobalSummary(account int64) (accountGlobalSummary, bool) {
	s.sumMu.Lock()
	defer s.sumMu.Unlock()
	entry, ok := s.summaries[account]
	if !ok {
		return accountGlobalSummary{}, false
	}
	if !entry.expires.After(time.Now()) {
		delete(s.summaries, account)
		for index, existing := range s.summaryOrder {
			if existing == account {
				s.summaryOrder = append(s.summaryOrder[:index], s.summaryOrder[index+1:]...)
				break
			}
		}
		return accountGlobalSummary{}, false
	}
	return cloneGlobalSummary(entry.summary), true
}

// storeGlobalSummary publishes one complete summary unless an invalidation
// happened while it was being computed (epoch changed), so a concurrent
// record/clear can never leave a stale summary cached.
func (s *statsStore) storeGlobalSummary(account int64, summary accountGlobalSummary, epoch uint64) {
	s.sumMu.Lock()
	defer s.sumMu.Unlock()
	if s.summaryEpoch != epoch {
		return
	}
	if _, exists := s.summaries[account]; !exists {
		s.summaryOrder = append(s.summaryOrder, account)
	}
	s.summaries[account] = globalSummaryEntry{summary: cloneGlobalSummary(summary), expires: time.Now().Add(globalSummaryCacheTTL)}
	for len(s.summaryOrder) > globalSummaryAccounts {
		victim := s.summaryOrder[0]
		s.summaryOrder = s.summaryOrder[1:]
		delete(s.summaries, victim)
	}
}

// dropGlobalSummary invalidates one account's cached summary and bumps the
// epoch so an in-flight computation cannot republish stale data.
func (s *statsStore) dropGlobalSummary(account int64) {
	if s == nil {
		return
	}
	s.sumMu.Lock()
	defer s.sumMu.Unlock()
	s.summaryEpoch++
	if _, ok := s.summaries[account]; !ok {
		return
	}
	delete(s.summaries, account)
	for index, existing := range s.summaryOrder {
		if existing == account {
			s.summaryOrder = append(s.summaryOrder[:index], s.summaryOrder[index+1:]...)
			break
		}
	}
}
