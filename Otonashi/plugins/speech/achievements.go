package speech

// achievements.go owns the built-in achievement catalogue, the custom per-group
// definitions and the single evaluation that runs after one counted message.
// Only the unlocked identifiers and progress counters are persisted; the text
// that satisfied a text_contains condition is never stored.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// customAchievementsLimit caps one group's custom definition JSON.
	customAchievementsLimit = 32 * 1024
	// customAchievementMax caps the number of custom definitions per group.
	customAchievementMax = 32
	// customPatternLimit caps one regular expression's source length.
	customPatternLimit = 256
	// textTimesThrottle is the minimum gap between two counted matches of the
	// same text_contains_times achievement, so a burst cannot unlock it at once.
	textTimesThrottle = 60
)

//go:embed assets/achievements/*.json
var achievementAssets embed.FS

// achievementTier orders the visual weight and the notification filter.
type achievementTier string

const (
	tierCommon    achievementTier = "common"
	tierUncommon  achievementTier = "uncommon"
	tierRare      achievementTier = "rare"
	tierEpic      achievementTier = "epic"
	tierLegendary achievementTier = "legendary"
	tierSpecial   achievementTier = "special"
)

// notifyWorthy reports the tiers only_notify_rare keeps: epic, legendary and
// the group-specific special tier (ADR 0030 §5).
func notifyWorthy(tier achievementTier) bool {
	return tier == tierEpic || tier == tierLegendary || tier == tierSpecial
}

func tierRank(tier achievementTier) int {
	switch tier {
	case tierLegendary:
		return 5
	case tierEpic:
		return 4
	case tierRare:
		return 3
	case tierUncommon:
		return 2
	case tierSpecial:
		return 1
	default:
		return 0
	}
}

func normaliseTier(value string) achievementTier {
	switch achievementTier(strings.ToLower(strings.TrimSpace(value))) {
	case tierCommon:
		return tierCommon
	case tierUncommon:
		return tierUncommon
	case tierRare:
		return tierRare
	case tierEpic:
		return tierEpic
	case tierLegendary:
		return tierLegendary
	case tierSpecial:
		return tierSpecial
	default:
		return tierSpecial
	}
}

// tierLabel is the Chinese label shown on cards and in notifications.
func tierLabel(tier achievementTier) string {
	switch tier {
	case tierCommon:
		return "普通"
	case tierUncommon:
		return "优秀"
	case tierRare:
		return "稀有"
	case tierEpic:
		return "史诗"
	case tierLegendary:
		return "传说"
	default:
		return "特殊"
	}
}

// achievementCondition is the declarative unlock rule. Only the fields the type
// needs are read, so one flat struct keeps the JSON files readable.
type achievementCondition struct {
	Type      string          `json:"type"`
	Value     int             `json:"value,omitempty"`
	Times     int             `json:"times,omitempty"`
	Text      json.RawMessage `json:"text,omitempty"`
	StartHour int             `json:"start_hour,omitempty"`
	EndHour   int             `json:"end_hour,omitempty"`
}

// achievement is one catalogue entry. literals and patterns are compiled once
// at load time and are never derived from message content.
type achievement struct {
	ID        string               `json:"id"`
	Name      string               `json:"name"`
	Desc      string               `json:"desc"`
	Tier      achievementTier      `json:"tier"`
	Icon      string               `json:"icon,omitempty"`
	Condition achievementCondition `json:"condition"`
	Custom    bool                 `json:"-"`

	literals []string
	patterns []*regexp.Regexp
}

// loadBuiltinAchievements reads the embedded catalogue. A malformed file fails
// registration instead of silently dropping achievements at runtime.
func loadBuiltinAchievements() ([]achievement, error) {
	entries, err := achievementAssets.ReadDir("assets/achievements")
	if err != nil {
		return nil, fmt.Errorf("speech: read achievement assets: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	all := make([]achievement, 0, 24)
	for _, name := range names {
		raw, readErr := achievementAssets.ReadFile("assets/achievements/" + name)
		if readErr != nil {
			return nil, fmt.Errorf("speech: read achievement %s: %w", name, readErr)
		}
		var defs []achievement
		if unmarshalErr := json.Unmarshal(raw, &defs); unmarshalErr != nil {
			return nil, fmt.Errorf("speech: parse achievement %s: %w", name, unmarshalErr)
		}
		for index := range defs {
			compiled, compileErr := compileAchievement(defs[index], false)
			if compileErr != nil {
				return nil, fmt.Errorf("speech: achievement %s[%d]: %w", name, index, compileErr)
			}
			all = append(all, compiled)
		}
	}
	if len(all) == 0 {
		return nil, fmt.Errorf("speech: achievement catalogue is empty")
	}
	sort.Slice(all, func(i, j int) bool {
		left, right := tierRank(all[i].Tier), tierRank(all[j].Tier)
		if left != right {
			return left < right
		}
		return all[i].ID < all[j].ID
	})
	return all, nil
}

// compileAchievement validates one definition and precompiles its matchers.
func compileAchievement(def achievement, custom bool) (achievement, error) {
	def.ID = strings.TrimSpace(def.ID)
	def.Name = strings.TrimSpace(def.Name)
	def.Desc = strings.TrimSpace(def.Desc)
	def.Tier = normaliseTier(string(def.Tier))
	def.Custom = custom
	if def.ID == "" || len(def.ID) > 64 {
		return achievement{}, fmt.Errorf("id must be 1-64 characters")
	}
	if def.Name == "" || len([]rune(def.Name)) > 24 {
		return achievement{}, fmt.Errorf("id %q: name must be 1-24 characters", def.ID)
	}
	if def.Condition.Type == "" {
		return achievement{}, fmt.Errorf("id %q: condition type is required", def.ID)
	}
	literals, patterns, err := compileTextMatchers(def.Condition)
	if err != nil {
		return achievement{}, fmt.Errorf("id %q: %w", def.ID, err)
	}
	def.literals, def.patterns = literals, patterns
	switch def.Condition.Type {
	case "first_message", "night_time", "morning_time":
	case "total_count", "total_words", "daily_count", "daily_words", "daily_streak":
		if def.Condition.Value <= 0 {
			return achievement{}, fmt.Errorf("id %q: value must be positive", def.ID)
		}
	case "text_contains":
		if len(literals) == 0 && len(patterns) == 0 {
			return achievement{}, fmt.Errorf("id %q: text is required", def.ID)
		}
	case "text_contains_times":
		if (len(literals) == 0 && len(patterns) == 0) || def.Condition.Times <= 0 {
			return achievement{}, fmt.Errorf("id %q: text and times are required", def.ID)
		}
	default:
		return achievement{}, fmt.Errorf("id %q: unknown condition type %q", def.ID, def.Condition.Type)
	}
	return def, nil
}

// compileTextMatchers accepts a plain string, an array of strings, or an object
// with pattern/flags, mirroring the upstream configuration shape.
func compileTextMatchers(condition achievementCondition) ([]string, []*regexp.Regexp, error) {
	if len(bytes.TrimSpace(condition.Text)) == 0 {
		return nil, nil, nil
	}
	var single string
	if json.Unmarshal(condition.Text, &single) == nil {
		single = strings.TrimSpace(single)
		if single == "" {
			return nil, nil, nil
		}
		return []string{single}, nil, nil
	}
	var list []string
	if json.Unmarshal(condition.Text, &list) == nil {
		literals := make([]string, 0, len(list))
		for _, value := range list {
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				literals = append(literals, trimmed)
			}
		}
		return literals, nil, nil
	}
	var object struct {
		Pattern string `json:"pattern"`
		Flags   string `json:"flags"`
	}
	if err := json.Unmarshal(condition.Text, &object); err != nil {
		return nil, nil, fmt.Errorf("text must be a string, an array or a pattern object")
	}
	pattern := strings.TrimSpace(object.Pattern)
	if pattern == "" {
		return nil, nil, nil
	}
	if len(pattern) > customPatternLimit {
		return nil, nil, fmt.Errorf("pattern exceeds %d bytes", customPatternLimit)
	}
	prefix := ""
	for _, flag := range object.Flags {
		switch flag {
		case 'i', 'm', 's', 'U':
			prefix += string(flag)
		default:
			return nil, nil, fmt.Errorf("unsupported regex flag %q", string(flag))
		}
	}
	if prefix != "" {
		pattern = "(?" + prefix + ")" + pattern
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid pattern: %w", err)
	}
	return nil, []*regexp.Regexp{compiled}, nil
}

// matchCount counts this message's matches for one definition.
func matchCount(def achievement, text string) int {
	if text == "" {
		return 0
	}
	total := 0
	for _, literal := range def.literals {
		total += strings.Count(text, literal)
	}
	for _, pattern := range def.patterns {
		total += len(pattern.FindAllStringIndex(text, -1))
	}
	return total
}

// customCache keeps the compiled custom catalogue keyed by its raw JSON, so a
// group that never changes its settings parses once.
type customCache struct {
	mu      sync.Mutex
	entries map[string][]achievement
	order   []string
}

const customCacheLimit = 32

func newCustomCache() *customCache {
	return &customCache{entries: map[string][]achievement{}}
}

func (c *customCache) get(key string) ([]achievement, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	defs, ok := c.entries[key]
	return defs, ok
}

func (c *customCache) put(key string, defs []achievement) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[key]; !exists {
		c.order = append(c.order, key)
	}
	c.entries[key] = defs
	for len(c.entries) > customCacheLimit {
		victim := c.order[0]
		c.order = c.order[1:]
		delete(c.entries, victim)
	}
}

func (c *customCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = map[string][]achievement{}
	c.order = nil
}

// definitionsFor returns the built-ins plus this group's valid custom entries.
// Built-ins are never overridden: a duplicate id is skipped.
func (p *speechPlugin) definitionsFor(cfg speechConfig) []achievement {
	defs := make([]achievement, 0, len(p.achievements)+8)
	seen := make(map[string]struct{}, len(p.achievements))
	defs = append(defs, p.achievements...)
	for _, def := range p.achievements {
		seen[def.ID] = struct{}{}
	}
	raw := strings.TrimSpace(cfg.CustomAchievementsJSON)
	if raw == "" || len(raw) > customAchievementsLimit {
		return defs
	}
	sum := sha256.Sum256([]byte(raw))
	key := hex.EncodeToString(sum[:8])
	cached, ok := p.customCache.get(key)
	if !ok {
		cached = parseCustomAchievements(raw, p.logger)
		p.customCache.put(key, cached)
	}
	for _, def := range cached {
		if _, exists := seen[def.ID]; exists {
			continue
		}
		seen[def.ID] = struct{}{}
		defs = append(defs, def)
	}
	return defs
}

// parseCustomAchievements validates the operator-supplied definitions. Invalid
// entries are skipped individually and reported with a stage only: the JSON is
// per group, so the warning never carries an account or a group id.
func parseCustomAchievements(raw string, logger *slog.Logger) []achievement {
	var entries []achievement
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		if logger != nil {
			logger.Warn("speech custom achievements are malformed",
				"plugin", PluginID, "stage", "custom_parse", "error", "invalid_json")
		}
		return nil
	}
	if len(entries) > customAchievementMax {
		entries = entries[:customAchievementMax]
	}
	defs := make([]achievement, 0, len(entries))
	for _, entry := range entries {
		compiled, err := compileAchievement(entry, true)
		if err != nil {
			if logger != nil {
				logger.Warn("speech custom achievement skipped",
					"plugin", PluginID, "stage", "custom_compile", "error", "invalid_definition")
			}
			continue
		}
		defs = append(defs, compiled)
	}
	return defs
}

// dailyStreak counts the consecutive days ending today in the daily buckets.
func dailyStreak(stats UserStats, now time.Time) int {
	if len(stats.Daily) == 0 {
		return 0
	}
	// The streak walks local calendar days: a UTC truncation would move the
	// boundary by the zone offset and break the count for any non-UTC host.
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	streak := 0
	for {
		key := day.Format("2006-01-02")
		if _, ok := stats.Daily[key]; !ok {
			break
		}
		streak++
		day = day.AddDate(0, 0, -1)
	}
	return streak
}

// evaluateAchievements unlocks every newly satisfied definition and sends at
// most one notification message. Failures are silent: counting already
// succeeded and must not be undone by an achievement problem.
func (p *speechPlugin) evaluateAchievements(ctx context.Context, c *sdk.Context, cfg speechConfig, now time.Time, stats UserStats) {
	if len(p.achievements) == 0 {
		return
	}
	account := accountID(c)
	group := c.Event.GroupID
	user := c.Event.UserID
	key := achievementKey(account, group, user)
	profile, raw, ok := p.store.profileSnapshot(ctx, c, key)
	if !ok {
		return
	}
	defs := p.definitionsFor(cfg)
	text := eventText(c.Event)
	streak := dailyStreak(stats, now)
	today := now.Format("2006-01-02")
	// Every attempt (including CAS retries after a lost swap) re-evaluates all
	// conditions against the freshest baseline profile read inside
	// mutateProfileFrom; newlyUnlocked is reset on each attempt so a concurrent
	// unlock is neither overwritten nor announced twice.
	var newlyUnlocked []achievement
	mutate := func(target *AchievementProfile) bool {
		newlyUnlocked = newlyUnlocked[:0]
		dirty := false
		for _, def := range defs {
			if _, done := target.Unlocked[def.ID]; done {
				continue
			}
			satisfied, progress, tracked := evaluateCondition(def, stats, now, text, streak, *target, today)
			if !satisfied {
				if tracked && target.Progress[def.ID] != progress {
					target.Progress[def.ID] = progress
					target.ProgressAt[def.ID] = now.Unix()
					dirty = true
				}
				continue
			}
			target.Unlocked[def.ID] = UnlockedAch{UnlockedAt: now.Unix()}
			delete(target.Progress, def.ID)
			delete(target.ProgressAt, def.ID)
			newlyUnlocked = append(newlyUnlocked, def)
			dirty = true
		}
		return dirty
	}
	_, written, err := p.store.mutateProfileFrom(ctx, c, key, profile, raw, mutate)
	if err != nil {
		p.warn("achievement", account, err)
		return
	}
	if !written || len(newlyUnlocked) == 0 || !cfg.UnlockNotify {
		return
	}
	notify := make([]achievement, 0, len(newlyUnlocked))
	for _, def := range newlyUnlocked {
		if cfg.OnlyNotifyRare && !notifyWorthy(def.Tier) {
			continue
		}
		notify = append(notify, def)
	}
	if len(notify) == 0 {
		return
	}
	_, _ = c.Reply(ctx, sdk.Text(achievementNotice(notify)))
}

// evaluateCondition reports (satisfied, progress, tracked). tracked marks the
// counter-style conditions whose progress must be persisted.
func evaluateCondition(def achievement, stats UserStats, now time.Time, text string, streak int, profile AchievementProfile, today string) (bool, int, bool) {
	condition := def.Condition
	bucket := stats.Daily[today]
	switch condition.Type {
	case "first_message":
		return stats.Total == 1, 0, false
	case "total_count":
		return stats.Total >= uint64(condition.Value), 0, false
	case "total_words":
		return stats.TotalWords >= uint64(condition.Value), 0, false
	case "daily_count":
		return bucket.Count >= uint64(condition.Value), 0, false
	case "daily_words":
		return bucket.Words >= uint64(condition.Value), 0, false
	case "daily_streak":
		return streak >= condition.Value, 0, false
	case "night_time":
		hour := now.Hour()
		start, end := condition.StartHour, condition.EndHour
		if start == 0 && end == 0 {
			start, end = 23, 5
		}
		return hour >= start || hour < end, 0, false
	case "morning_time":
		hour := now.Hour()
		start, end := condition.StartHour, condition.EndHour
		if start == 0 && end == 0 {
			start, end = 5, 8
		}
		return hour >= start && hour < end, 0, false
	case "text_contains":
		return matchCount(def, text) > 0, 0, false
	case "text_contains_times":
		matches := matchCount(def, text)
		progress := profile.Progress[def.ID]
		if matches == 0 {
			return progress >= condition.Times, progress, false
		}
		last := profile.ProgressAt[def.ID]
		if last != 0 && now.Unix()-last < textTimesThrottle {
			return progress >= condition.Times, progress, false
		}
		progress += matches
		return progress >= condition.Times, progress, true
	default:
		return false, 0, false
	}
}

// achievementNotice renders exactly one notification message for this batch.
func achievementNotice(defs []achievement) string {
	var builder strings.Builder
	builder.WriteString("成就解锁\n")
	for _, def := range defs {
		builder.WriteString(def.Icon)
		builder.WriteString("「")
		builder.WriteString(def.Name)
		builder.WriteString("」")
		if def.Desc != "" {
			builder.WriteString("：")
			builder.WriteString(def.Desc)
		}
		builder.WriteString("（")
		builder.WriteString(tierLabel(def.Tier))
		builder.WriteString("）\n")
	}
	builder.WriteString("发送 #水群成就 查看完整成就墙。")
	return builder.String()
}
