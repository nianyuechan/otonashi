package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// TriggerStatsNamespace is the KV namespace owned by the statistics engine.
// It is scoped exactly like a plugin namespace (yzgo:stats:v1) but stays in the
// core layer: the engine flushes before store.Close, whereas a plugin Stop hook
// would already see sdk.ErrNotRunning (see ADR 0014 §6).
const TriggerStatsNamespace = "stats"

const (
	triggerBucketVersion = 1
	// defaultMaxEntriesPerBucket bounds one bucket's entry map so an abnormal
	// dynamic key space cannot grow a single KV value without limit.
	defaultMaxEntriesPerBucket = 256
	// defaultMaxPendingBuckets bounds unscheduled deltas when the backend stays
	// unavailable for a long time.
	defaultMaxPendingBuckets = 4096
	// defaultMaxPersistedBuckets bounds the in-memory persisted read cache. It
	// only limits memory: evicted entries reload from the KV store on demand.
	defaultMaxPersistedBuckets = 1024
	// persistedPinnedKey is the global cumulative bucket; the eviction policy
	// keeps it in the read cache ahead of historical day/month/group buckets.
	persistedPinnedKey = "global:total"
	// maxTriggerFlushAttempts bounds the CAS retry loop of one bucket.
	maxTriggerFlushAttempts = 8
	// triggerDayBucketTTL keeps 90 days of daily buckets, matching the range
	// operators actually look at.
	triggerDayBucketTTL = 90 * 24 * time.Hour
)

// TriggerOutcome classifies one dispatch observation.
type TriggerOutcome uint8

const (
	// TriggerOutcomeTriggered is a successful, user-visible command execution.
	TriggerOutcomeTriggered TriggerOutcome = iota
	// TriggerOutcomeFailed is an execution that returned an error or panicked.
	TriggerOutcomeFailed
	// TriggerOutcomeDenied is a rule rejected by the permission gate.
	TriggerOutcomeDenied
	// TriggerOutcomeCooldown is a rule skipped by the dispatch cooldown.
	TriggerOutcomeCooldown
)

// TriggerWindow selects one time bucket.
type TriggerWindow uint8

const (
	TriggerWindowTotal TriggerWindow = iota
	TriggerWindowMonth
	TriggerWindowDay
)

// String returns the stable key segment of the window.
func (w TriggerWindow) String() string {
	switch w {
	case TriggerWindowMonth:
		return "month"
	case TriggerWindowDay:
		return "day"
	default:
		return "total"
	}
}

// TriggerCount is one entry (plugin + rule or stage) with its trigger count.
type TriggerCount struct {
	PluginID string
	RuleID   string
	// Stage is "rule" for ordinary rules and "accept"/"session" for hooks.
	Stage string
	Count uint64
}

// TriggerSummary is the process-wide, zero-IO view exposed by /status. It
// contains no account, group, user or message data.
type TriggerSummary struct {
	Triggered uint64
	Failed    uint64
	Denied    uint64
	Cooldown  uint64
	// Plugins maps a plugin id to its cumulative triggered count.
	Plugins map[string]uint64
}

// TriggerStatsOptions configures the engine.
type TriggerStatsOptions struct {
	// Store is the application-level store factory. Nil keeps the engine purely
	// in memory (tests without storage, and any assembly that must not write).
	Store  StoreProvider
	Now    func() time.Time
	Logger *slog.Logger
	// MaxEntriesPerBucket bounds one bucket. Zero uses the default.
	MaxEntriesPerBucket int
	// MaxPendingBuckets bounds unscheduled deltas. Zero uses the default.
	MaxPendingBuckets int
	// MaxPersistedBuckets bounds the in-memory persisted read cache. Zero
	// uses the default; eviction never touches the KV store.
	MaxPersistedBuckets int
}

// TriggerStats aggregates dispatch outcomes in memory and merges them into the
// scoped KV store with SetNX/CompareAndSwap. The hot path never touches disk.
type TriggerStats struct {
	kvs          sdk.KVStore
	now          func() time.Time
	logger       *slog.Logger
	maxEntries   int
	maxPending   int
	maxPersisted int

	// flushMu serializes whole flushes so a periodic sweep, a plugin task and
	// the shutdown flush never re-send the same delta.
	flushMu sync.Mutex

	mu        sync.Mutex
	pending   map[string]map[string]uint64
	flushing  map[string]map[string]uint64
	persisted map[string]map[string]uint64
	// persistedOrder records persisted insertion order for FIFO eviction.
	persistedOrder []string
	// persistEpoch increments on every persisted cache publication so an
	// in-flight cold read cannot overwrite a newer snapshot.
	persistEpoch uint64
	summary      TriggerSummary
	seeded       bool
	// Diagnostic counters for the guard rails. They are deliberately not part
	// of the status payload: they describe internal pressure, not user activity.
	overflow       uint64
	droppedBuckets uint64
	corrupt        uint64
}

// NewTriggerStats builds the engine. A nil Store keeps it memory-only.
func NewTriggerStats(options TriggerStatsOptions) *TriggerStats {
	now := options.Now
	if now == nil {
		now = time.Now
	}
	logger := options.Logger
	if logger == nil {
		logger = slog.Default()
	}
	maxEntries := options.MaxEntriesPerBucket
	if maxEntries <= 0 {
		maxEntries = defaultMaxEntriesPerBucket
	}
	maxPending := options.MaxPendingBuckets
	if maxPending <= 0 {
		maxPending = defaultMaxPendingBuckets
	}
	maxPersisted := options.MaxPersistedBuckets
	if maxPersisted <= 0 {
		maxPersisted = defaultMaxPersistedBuckets
	}
	stats := &TriggerStats{
		now: now, logger: logger, maxEntries: maxEntries, maxPending: maxPending,
		maxPersisted: maxPersisted,
		pending:      make(map[string]map[string]uint64), flushing: make(map[string]map[string]uint64),
		persisted: make(map[string]map[string]uint64),
		summary:   TriggerSummary{Plugins: make(map[string]uint64)},
	}
	if options.Store != nil {
		stats.kvs = options.Store.Scope(TriggerStatsNamespace)
	}
	return stats
}

// Record admits one dispatch observation. It performs no IO and is safe for
// concurrent use. A nil receiver is a no-op so callers need no guard.
func (s *TriggerStats) Record(accountID, groupID int64, pluginID, ruleID string, outcome TriggerOutcome) {
	if s == nil {
		return
	}
	pluginID = strings.TrimSpace(pluginID)
	if pluginID == "" {
		return
	}
	if strings.TrimSpace(ruleID) == "" {
		ruleID = pluginID
	}
	if outcome != TriggerOutcomeTriggered {
		s.mu.Lock()
		switch outcome {
		case TriggerOutcomeFailed:
			s.summary.Failed++
		case TriggerOutcomeDenied:
			s.summary.Denied++
		case TriggerOutcomeCooldown:
			s.summary.Cooldown++
		}
		s.mu.Unlock()
		return
	}
	entry := pluginID + "|" + ruleID
	now := s.now()
	s.mu.Lock()
	s.summary.Triggered++
	s.summary.Plugins[pluginID]++
	// Every trigger lands in the global windows; a group trigger additionally
	// lands in its own account/group bucket. Private traffic never creates a
	// group bucket.
	for _, window := range []TriggerWindow{TriggerWindowTotal, TriggerWindowMonth, TriggerWindowDay} {
		s.incrementLocked(globalBucketKey(window, now), entry)
	}
	if groupID > 0 {
		for _, window := range []TriggerWindow{TriggerWindowTotal, TriggerWindowMonth, TriggerWindowDay} {
			s.incrementLocked(groupBucketKey(window, accountID, groupID, now), entry)
		}
	}
	s.mu.Unlock()
}

// dirtyBucketCountLocked returns the number of distinct buckets that carry
// unflushed state across pending and flushing. In the steady state (flushing
// empty) it is O(1). It requires s.mu held.
func (s *TriggerStats) dirtyBucketCountLocked() int {
	if len(s.flushing) == 0 {
		return len(s.pending)
	}
	total := len(s.pending)
	for key := range s.flushing {
		if _, inPending := s.pending[key]; !inPending {
			total++
		}
	}
	return total
}

// incrementLocked adds one count for entry and enforces both guard rails. It
// requires s.mu held.
func (s *TriggerStats) incrementLocked(key, entry string) {
	bucket, ok := s.pending[key]
	if !ok {
		_, inFlushing := s.flushing[key]
		if !inFlushing && s.dirtyBucketCountLocked() >= s.maxPending {
			s.droppedBuckets++
			return
		}
		bucket = make(map[string]uint64, 4)
		s.pending[key] = bucket
	}
	if _, exists := bucket[entry]; !exists && len(bucket) >= s.maxEntries {
		s.overflow++
		return
	}
	bucket[entry]++
}

// Seed loads the persisted global total once so /status and the cards share one
// cumulative baseline. A missing key is not an error. seeded is only latched
// after the backend read actually succeeded (found, absent, or merged), so a
// transient IO failure or a decode error can be retried by the next caller.
func (s *TriggerStats) Seed(ctx context.Context) error {
	if s == nil || s.kvs == nil {
		return nil
	}
	// flushMu serializes Seed with Flush (and concurrent Seeds): a second
	// caller either sees seeded=true or waits for the first read to finish.
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.mu.Lock()
	if s.seeded {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	key := globalBucketKey(TriggerWindowTotal, s.now())
	raw, err := s.kvs.Get(ctx, key)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		s.mu.Lock()
		s.seeded = true
		s.mu.Unlock()
		return nil
	}
	if err != nil {
		return fmt.Errorf("load trigger stats baseline: %w", err)
	}
	counts, err := decodeTriggerBucket(raw)
	if err != nil {
		s.mu.Lock()
		s.corrupt++
		s.mu.Unlock()
		return fmt.Errorf("decode trigger stats baseline: %w", err)
	}
	var total uint64
	plugins := make(map[string]uint64, len(counts))
	for entry, count := range counts {
		total += count
		if pluginID, _ := splitTriggerEntry(entry); pluginID != "" {
			plugins[pluginID] += count
		}
	}
	s.mu.Lock()
	s.cachePersistedLocked(key, counts)
	s.summary.Triggered += total
	for pluginID, count := range plugins {
		s.summary.Plugins[pluginID] += count
	}
	s.seeded = true
	s.mu.Unlock()
	return nil
}

// Flush merges every pending delta into the KV store. Failed buckets are
// returned to pending, so a backend outage delays counts instead of losing them.
func (s *TriggerStats) Flush(ctx context.Context) error {
	if s == nil || s.kvs == nil {
		return nil
	}
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.mu.Lock()
	if len(s.pending) == 0 {
		s.mu.Unlock()
		return nil
	}
	batch := s.pending
	s.pending = make(map[string]map[string]uint64, len(batch))
	// Mirror the extracted delta into flushing (a separate map sharing the
	// immutable per-key delta maps) so Bucket() keeps seeing persisted +
	// flushing + pending with no gap while CAS is in flight.
	s.flushing = make(map[string]map[string]uint64, len(batch))
	for key, delta := range batch {
		if len(delta) > 0 {
			s.flushing[key] = delta
		}
	}
	s.mu.Unlock()
	defer s.flushLeftovers()

	keys := make([]string, 0, len(batch))
	for key, delta := range batch {
		if len(delta) > 0 {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	var errs []error
	for index, key := range keys {
		// Once the context is done, every remaining delta goes back to pending
		// instead of being reported as a per-bucket failure.
		if err := ctx.Err(); err != nil {
			for _, rest := range keys[index:] {
				s.requeue(rest, batch[rest])
			}
			errs = append(errs, err)
			break
		}
		if err := s.flushBucket(ctx, key, batch[key]); err != nil {
			s.requeue(key, batch[key])
			errs = append(errs, fmt.Errorf("flush %s: %w", key, err))
		}
	}
	return errors.Join(errs...)
}

// requeue returns an unflushed delta to pending so the next flush retries it,
// dropping it from the flushing shadow in the same critical section so the
// count moves from flushing to pending without a visible gap.
func (s *TriggerStats) requeue(key string, delta map[string]uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.flushing, key)
	s.mergePendingLocked(key, delta)
}

func (s *TriggerStats) mergePendingLocked(key string, delta map[string]uint64) {
	if len(delta) == 0 {
		return
	}
	bucket, ok := s.pending[key]
	if !ok {
		if s.dirtyBucketCountLocked() >= s.maxPending {
			s.droppedBuckets++
			return
		}
		hasNonZero := false
		for _, count := range delta {
			if count > 0 {
				hasNonZero = true
				break
			}
		}
		if !hasNonZero {
			return
		}
		capacity := len(delta)
		if capacity > s.maxEntries {
			capacity = s.maxEntries
		}
		bucket = make(map[string]uint64, capacity)
		s.pending[key] = bucket
	}
	entries := make([]string, 0, len(delta))
	for entry, count := range delta {
		if count == 0 {
			continue
		}
		entries = append(entries, entry)
	}
	sort.Strings(entries)
	for _, entry := range entries {
		count := delta[entry]
		if _, exists := bucket[entry]; !exists && len(bucket) >= s.maxEntries {
			s.overflow++
			continue
		}
		bucket[entry] += count
	}
}

// flushLeftovers is the Flush defer: any delta still marked as flushing
// (for example a path that returned before flushBucket/requeue ran) goes back
// to pending so no count is lost, and the shadow is left empty.
func (s *TriggerStats) flushLeftovers() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, delta := range s.flushing {
		// Delete from flushing before merging so the union capacity check in
		// mergePendingLocked does not double-count this bucket.
		delete(s.flushing, key)
		s.mergePendingLocked(key, delta)
	}
	s.flushing = make(map[string]map[string]uint64)
}

// liveCountsLocked merges persisted + flushing + pending for one key. It
// requires s.mu held.
func (s *TriggerStats) liveCountsLocked(key string) map[string]uint64 {
	merged := mergeTriggerCounts(s.persisted[key], s.flushing[key], 0, nil)
	return mergeTriggerCounts(merged, s.pending[key], 0, nil)
}

// cachePersistedLocked stores one bucket in the bounded read cache and bumps
// persistEpoch so an in-flight cold read cannot clobber it with an older KV
// snapshot. It never touches the KV store and requires s.mu held.
func (s *TriggerStats) cachePersistedLocked(key string, counts map[string]uint64) {
	if _, exists := s.persisted[key]; !exists {
		s.persistedOrder = append(s.persistedOrder, key)
	}
	s.persisted[key] = counts
	s.persistEpoch++
	s.evictPersistedLocked()
}

// evictPersistedLocked enforces MaxPersistedBuckets in insertion order. The
// global cumulative bucket is pinned and buckets with an in-flight flush are
// skipped; every other cached bucket is evictable. Eviction only drops the
// in-memory entry: KV rows are never deleted and reload on the next query.
// Requires s.mu held.
func (s *TriggerStats) evictPersistedLocked() {
	for len(s.persisted) > s.maxPersisted && len(s.persistedOrder) > 0 {
		victim := -1
		for index, key := range s.persistedOrder {
			if key == persistedPinnedKey {
				continue
			}
			if _, flushing := s.flushing[key]; flushing {
				continue
			}
			victim = index
			break
		}
		if victim < 0 {
			// Everything is pinned or flushing; drop the oldest to stay bounded.
			victim = 0
		}
		key := s.persistedOrder[victim]
		s.persistedOrder = append(s.persistedOrder[:victim], s.persistedOrder[victim+1:]...)
		delete(s.persisted, key)
	}
}

func (s *TriggerStats) flushBucket(ctx context.Context, key string, delta map[string]uint64) error {
	ttl := triggerBucketTTL(key)
	for attempt := 0; attempt < maxTriggerFlushAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, err := s.kvs.Get(ctx, key)
		exists := true
		switch {
		case errors.Is(err, sdk.ErrKeyNotFound):
			exists, raw = false, nil
		case err != nil:
			return err
		}
		current := map[string]uint64{}
		if exists {
			current, err = decodeTriggerBucket(raw)
			if err != nil {
				s.mu.Lock()
				s.corrupt++
				s.mu.Unlock()
				// Never overwrite a bucket we could not read: a decode failure
				// must not erase history.
				return err
			}
		}
		// Publish the KV baseline to the read cache while the flush is in
		// flight: Bucket() then sees baseline + flushing delta instead of
		// dipping during the CAS window on a bucket that was never cached.
		s.mu.Lock()
		if _, cached := s.persisted[key]; !cached {
			s.cachePersistedLocked(key, current)
		}
		s.mu.Unlock()
		merged := mergeTriggerCounts(current, delta, s.maxEntries, func() {
			s.mu.Lock()
			s.overflow++
			s.mu.Unlock()
		})
		next, err := encodeTriggerBucket(merged)
		if err != nil {
			return err
		}
		if !exists {
			stored, err := s.kvs.SetNX(ctx, key, next, ttl)
			if err != nil {
				return err
			}
			if !stored {
				continue
			}
		} else {
			swapped, err := s.kvs.CompareAndSwap(ctx, key, raw, next, ttl)
			if err != nil {
				return err
			}
			if !swapped {
				continue
			}
		}
		s.mu.Lock()
		s.cachePersistedLocked(key, merged)
		delete(s.flushing, key)
		s.mu.Unlock()
		return nil
	}
	return fmt.Errorf("compare-and-swap retries exhausted")
}

// Bucket returns the merged (persisted + flushing + pending) entries of one
// bucket sorted by count desc, then plugin id and rule id. groupID==0 reads
// the global scope.
func (s *TriggerStats) Bucket(ctx context.Context, window TriggerWindow, accountID, groupID int64) ([]TriggerCount, error) {
	if s == nil {
		return nil, nil
	}
	key := bucketKey(window, accountID, groupID, s.now())
	return s.bucketCounts(ctx, key)
}

func (s *TriggerStats) bucketCounts(ctx context.Context, key string) ([]TriggerCount, error) {
	s.mu.Lock()
	cached, cachedOK := s.persisted[key]
	epoch := s.persistEpoch
	merged := mergeTriggerCounts(cached, s.flushing[key], 0, nil)
	merged = mergeTriggerCounts(merged, s.pending[key], 0, nil)
	s.mu.Unlock()
	if !cachedOK && s.kvs != nil {
		raw, err := s.kvs.Get(ctx, key)
		switch {
		case errors.Is(err, sdk.ErrKeyNotFound):
			// Absent bucket is an empty result, not an error. Recompute from the
			// live memory state in case a flush or record moved while we read.
			s.mu.Lock()
			merged = s.liveCountsLocked(key)
			s.mu.Unlock()
		case err != nil:
			return nil, err
		default:
			persisted, decodeErr := decodeTriggerBucket(raw)
			if decodeErr != nil {
				s.mu.Lock()
				s.corrupt++
				s.mu.Unlock()
				return nil, decodeErr
			}
			s.mu.Lock()
			if _, newer := s.persisted[key]; newer {
				// A cached baseline already exists (published by a flush or a
				// sibling reader while this cold read was in flight): answer from
				// the live merged view and never overwrite it with the older KV
				// snapshot we just read.
				merged = s.liveCountsLocked(key)
			} else if s.persistEpoch != epoch {
				// The global cache epoch moved while this read was in flight (for
				// example another bucket finished flushing, or this bucket was
				// flushed then evicted). Do not poison the read cache with a
				// potentially stale snapshot, but keep the KV baseline we just
				// read and merge live flushing/pending deltas on top of it so a
				// cold read never drops the stored baseline in favor of the
				// in-flight flushing delta alone.
				merged = mergeTriggerCounts(persisted, s.flushing[key], 0, nil)
				merged = mergeTriggerCounts(merged, s.pending[key], 0, nil)
			} else {
				// No cached baseline exists and the epoch did not move, so this
				// bucket cannot have committed a newer value while we read. Cache
				// the baseline and answer from the live merged view.
				s.cachePersistedLocked(key, persisted)
				merged = s.liveCountsLocked(key)
			}
			s.mu.Unlock()
		}
	}
	return triggerCounts(merged), nil
}

// Status returns the zero-IO cumulative summary for /status.
func (s *TriggerStats) Status() TriggerSummary {
	if s == nil {
		return TriggerSummary{Plugins: map[string]uint64{}}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	plugins := make(map[string]uint64, len(s.summary.Plugins))
	for pluginID, count := range s.summary.Plugins {
		plugins[pluginID] = count
	}
	return TriggerSummary{
		Triggered: s.summary.Triggered, Failed: s.summary.Failed,
		Denied: s.summary.Denied, Cooldown: s.summary.Cooldown, Plugins: plugins,
	}
}

// Pending reports scheduling pressure for diagnostics and tests.
func (s *TriggerStats) Pending() (buckets int, overflow, droppedBuckets, corrupt uint64) {
	if s == nil {
		return 0, 0, 0, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pending), s.overflow, s.droppedBuckets, s.corrupt
}

// bucketKey builds the key a reader/writer uses for one scope window: the group
// bucket when groupID>0 and the global bucket otherwise.
func bucketKey(window TriggerWindow, accountID, groupID int64, now time.Time) string {
	if groupID > 0 {
		return groupBucketKey(window, accountID, groupID, now)
	}
	return globalBucketKey(window, now)
}

func globalBucketKey(window TriggerWindow, now time.Time) string {
	return "global:" + windowKey(window, now)
}

func groupBucketKey(window TriggerWindow, accountID, groupID int64, now time.Time) string {
	var builder strings.Builder
	builder.Grow(48)
	builder.WriteString("group:")
	builder.WriteString(strconv.FormatInt(accountID, 10))
	builder.WriteByte(':')
	builder.WriteString(strconv.FormatInt(groupID, 10))
	builder.WriteByte(':')
	builder.WriteString(windowKey(window, now))
	return builder.String()
}

func windowKey(window TriggerWindow, now time.Time) string {
	switch window {
	case TriggerWindowMonth:
		return "month:" + now.Format("2006-01")
	case TriggerWindowDay:
		return "day:" + now.Format("2006-01-02")
	default:
		return "total"
	}
}

func triggerBucketTTL(key string) time.Duration {
	if strings.Contains(key, ":day:") {
		return triggerDayBucketTTL
	}
	return 0
}

type triggerBucketPayload struct {
	Version int               `json:"version"`
	Entries map[string]uint64 `json:"entries"`
}

func decodeTriggerBucket(raw []byte) (map[string]uint64, error) {
	if len(raw) == 0 {
		return map[string]uint64{}, nil
	}
	var payload triggerBucketPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("trigger stats bucket is not valid json")
	}
	if payload.Version != triggerBucketVersion {
		return nil, fmt.Errorf("trigger stats bucket version %d is unsupported", payload.Version)
	}
	counts := make(map[string]uint64, len(payload.Entries))
	for entry, count := range payload.Entries {
		if count == 0 {
			continue
		}
		counts[entry] = count
	}
	return counts, nil
}

func encodeTriggerBucket(counts map[string]uint64) ([]byte, error) {
	return json.Marshal(triggerBucketPayload{Version: triggerBucketVersion, Entries: counts})
}

// mergeTriggerCounts adds delta onto base. A positive limit keeps the base
// entries and drops new ones beyond the cap; limit<=0 means "no cap" and is used
// for read-only merges. onOverflow may be nil.
func mergeTriggerCounts(base, delta map[string]uint64, limit int, onOverflow func()) map[string]uint64 {
	merged := make(map[string]uint64, len(base)+len(delta))
	for entry, count := range base {
		merged[entry] = count
	}
	for entry, count := range delta {
		if count == 0 {
			continue
		}
		if _, exists := merged[entry]; !exists && limit > 0 && len(merged) >= limit {
			if onOverflow != nil {
				onOverflow()
			}
			continue
		}
		merged[entry] += count
	}
	return merged
}

func triggerCounts(merged map[string]uint64) []TriggerCount {
	counts := make([]TriggerCount, 0, len(merged))
	for entry, count := range merged {
		pluginID, ruleID := splitTriggerEntry(entry)
		if pluginID == "" {
			continue
		}
		counts = append(counts, TriggerCount{
			PluginID: pluginID, RuleID: ruleID, Stage: triggerStage(pluginID, ruleID), Count: count,
		})
	}
	sort.Slice(counts, func(i, j int) bool {
		if counts[i].Count != counts[j].Count {
			return counts[i].Count > counts[j].Count
		}
		if counts[i].PluginID != counts[j].PluginID {
			return counts[i].PluginID < counts[j].PluginID
		}
		return counts[i].RuleID < counts[j].RuleID
	})
	return counts
}

func splitTriggerEntry(entry string) (pluginID, ruleID string) {
	if index := strings.IndexByte(entry, '|'); index >= 0 {
		return entry[:index], entry[index+1:]
	}
	return entry, ""
}

func triggerStage(pluginID, ruleID string) string {
	switch ruleID {
	case pluginID + ".accept":
		return "accept"
	case pluginID + ".session":
		return "session"
	default:
		return "rule"
	}
}
