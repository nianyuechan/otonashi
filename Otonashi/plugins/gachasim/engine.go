package gachasim

import (
	"fmt"
	"strings"
	"time"
)

// Random is the minimal deterministic RNG surface the engine needs. Tests inject
// a scripted implementation; production uses the concurrency-safe global source.
type Random interface {
	Intn(n int) int
}

type poolID string

const (
	poolRole1    poolID = "role1"
	poolRole2    poolID = "role2"
	poolWeapon   poolID = "weapon"
	poolStandard poolID = "standard"
)

const (
	stateVersion = 1

	probScale   = 10000
	charBase5   = 60 // 0.6%
	charBase4   = 510
	weaponBase5 = 70
	weaponBase4 = 600

	fiveUpRate         = 50
	weaponFourUpRate   = 75
	maxFatePoints      = 2
	roleFiveHardPity   = 90
	weaponFiveHardPity = 80
	fourStarHardPity   = 10

	maxStoredFiveStars = 100
	dayCutoffHour      = 4
)

type poolState struct {
	Pity5            int  `json:"pity5"`
	Pity4            int  `json:"pity4"`
	Guarantee5       bool `json:"guarantee5,omitempty"`
	Guarantee4       bool `json:"guarantee4,omitempty"`
	EpitomizedTarget int  `json:"epitomized_target,omitempty"`
	FatePoints       int  `json:"fate_points,omitempty"`
}

type fiveStarRecord struct {
	Name           string `json:"name"`
	Pool           string `json:"pool"`
	Pity           int    `json:"pity"`
	IsUp           bool   `json:"is_up,omitempty"`
	IsBigGuarantee bool   `json:"is_big_guarantee,omitempty"`
	IsEpitomized   bool   `json:"is_epitomized,omitempty"`
}

type periodStats struct {
	Pulls     int              `json:"pulls"`
	FiveCount int              `json:"five_count"`
	FiveStars []fiveStarRecord `json:"five_stars,omitempty"`
}

type userState struct {
	Version  int         `json:"version"`
	DayKey   string      `json:"day_key"`
	WeekKey  string      `json:"week_key"`
	CoinDay  string      `json:"coin_day"`
	Pink     int         `json:"pink"`
	Blue     int         `json:"blue"`
	Role     poolState   `json:"role"`
	Weapon   poolState   `json:"weapon"`
	Standard poolState   `json:"standard"`
	Today    periodStats `json:"today"`
	Week     periodStats `json:"week"`
}

type drawRecord struct {
	Name           string
	Rarity         int
	Kind           string
	Pool           poolID
	Pity           int
	IsUp           bool
	IsBigGuarantee bool
	IsEpitomized   bool
}

func newUserState() userState {
	return userState{Version: stateVersion}
}

func cloneFiveStars(records []fiveStarRecord) []fiveStarRecord {
	return append([]fiveStarRecord(nil), records...)
}

func cloneUserState(state userState) userState {
	clone := state
	clone.Today.FiveStars = cloneFiveStars(state.Today.FiveStars)
	clone.Week.FiveStars = cloneFiveStars(state.Week.FiveStars)
	return clone
}

func poolStateFor(state *userState, pool poolID) *poolState {
	switch pool {
	case poolWeapon:
		return &state.Weapon
	case poolStandard:
		return &state.Standard
	default:
		return &state.Role
	}
}

func poolUsesPink(pool poolID) bool {
	return pool != poolStandard
}

func poolFiveHardPity(pool poolID) int {
	if pool == poolWeapon {
		return weaponFiveHardPity
	}
	return roleFiveHardPity
}

func poolDisplayName(pool poolID) string {
	switch pool {
	case poolRole1:
		return "角色活动祈愿 · 1 期"
	case poolRole2:
		return "角色活动祈愿 · 2 期"
	case poolWeapon:
		return "武器活动祈愿"
	case poolStandard:
		return "常驻祈愿"
	default:
		return "祈愿"
	}
}

func poolShortName(pool poolID) string {
	switch pool {
	case poolRole1:
		return "角色池 1 期"
	case poolRole2:
		return "角色池 2 期"
	case poolWeapon:
		return "武器池"
	case poolStandard:
		return "常驻池"
	default:
		return "祈愿"
	}
}

// timeKeys maps one instant to the 04:00 local day key and ISO week key. The
// 04:00 cutoff means 00:00-03:59 still belongs to the previous day/week.
func timeKeys(now time.Time, loc *time.Location) (dayKey, weekKey string) {
	if loc == nil {
		loc = time.Local
	}
	adjusted := now.In(loc).Add(-dayCutoffHour * time.Hour)
	dayKey = adjusted.Format("2006-01-02")
	year, week := adjusted.ISOWeek()
	weekKey = fmt.Sprintf("%04d-W%02d", year, week)
	return dayKey, weekKey
}

// normalizeState applies the daily/weekly resets, grants the daily currency on
// the first interaction after the 04:00 cutoff and repairs bounded counters.
// The returned bool reports whether the daily currency was granted now.
func normalizeState(state *userState, now time.Time, loc *time.Location, cfg Config) bool {
	if state.Version == 0 {
		state.Version = stateVersion
	}
	dayKey, weekKey := timeKeys(now, loc)
	if state.DayKey != dayKey {
		state.DayKey = dayKey
		state.Today = periodStats{}
	}
	if state.WeekKey != weekKey {
		state.WeekKey = weekKey
		state.Week = periodStats{}
	}
	granted := false
	if state.CoinDay != dayKey {
		state.CoinDay = dayKey
		state.Pink = cfg.DailyPink
		state.Blue = cfg.DailyBlue
		granted = true
	}
	sanitizePoolState(&state.Role, 0)
	sanitizePoolState(&state.Weapon, len(cfg.Up5Weapon))
	sanitizePoolState(&state.Standard, 0)
	state.Standard.Guarantee5 = false
	state.Standard.Guarantee4 = false
	state.Standard.EpitomizedTarget = 0
	state.Standard.FatePoints = 0
	sanitizePeriod(&state.Today)
	sanitizePeriod(&state.Week)
	return granted
}

func sanitizePoolState(state *poolState, upFiveCount int) {
	if state.Pity5 < 0 {
		state.Pity5 = 0
	}
	if state.Pity4 < 0 {
		state.Pity4 = 0
	}
	if upFiveCount > 2 {
		upFiveCount = 2
	}
	if state.EpitomizedTarget < 0 || state.EpitomizedTarget > upFiveCount {
		state.EpitomizedTarget = 0
		state.FatePoints = 0
	}
	if state.EpitomizedTarget == 0 {
		state.FatePoints = 0
	}
	if state.FatePoints < 0 {
		state.FatePoints = 0
	}
	if state.FatePoints > maxFatePoints {
		state.FatePoints = maxFatePoints
	}
}

func sanitizePeriod(period *periodStats) {
	if period.Pulls < 0 {
		period.Pulls = 0
	}
	if period.FiveCount < 0 {
		period.FiveCount = 0
	}
	if len(period.FiveStars) > maxStoredFiveStars {
		period.FiveStars = cloneFiveStars(period.FiveStars[len(period.FiveStars)-maxStoredFiveStars:])
	}
}

// fiveStarChance returns an integer probability out of 10000 for the next pull.
// Characters/standard: 0.6% base, gentle preheat from pull 60, soft pity from
// pull 74 and hard pity on pull 90. Weapon: 0.7% base, preheat from pull 45,
// soft pity from pull 62 and hard pity on pull 80.
func fiveStarChance(pool poolID, pity5, weekFiveCount int, cfg Config) int {
	pull := pity5 + 1
	if pull < 1 {
		pull = 1
	}
	chance := charBase5
	if pool == poolWeapon {
		switch {
		case pull >= weaponFiveHardPity:
			chance = probScale
		case pull >= 62:
			chance = 1090 + (pull-62)*500
		case pull >= 45:
			chance = 70 + (pull-44)*60
		default:
			chance = weaponBase5
		}
		if cfg.WeeklySecondFiveBonus && weekFiveCount == 1 {
			chance *= 3
		}
	} else {
		switch {
		case pull >= roleFiveHardPity:
			chance = probScale
		case pull >= 74:
			chance = 620 + (pull-74)*530
		case pull >= 60:
			chance = 60 + (pull-59)*40
		default:
			chance = charBase5
		}
		if cfg.WeeklySecondFiveBonus && weekFiveCount == 1 {
			chance *= 2
		}
	}
	if chance > probScale {
		chance = probScale
	}
	if chance < 0 {
		chance = 0
	}
	return chance
}

// fourStarChance mirrors the classic 10-pull guarantee: base rate through the
// fifth pull, ramping pulls 6-9 and a guaranteed 4-star (or higher) on pull 10.
func fourStarChance(pool poolID, pity4 int) int {
	base := charBase4
	if pool == poolWeapon {
		base = weaponBase4
	}
	pull := pity4 + 1
	if pull < 1 {
		pull = 1
	}
	switch {
	case pull >= fourStarHardPity:
		return probScale
	case pull >= 6:
		step := pull - 5
		chance := base + step*step*500
		if chance > probScale {
			chance = probScale
		}
		return chance
	default:
		return base
	}
}

func rollBelow(rng Random, scale int) int {
	if scale <= 0 {
		return 0
	}
	value := rng.Intn(scale)
	if value < 0 || value >= scale {
		value = ((value % scale) + scale) % scale
	}
	return value
}

func pickRandom(rng Random, list []string) string {
	if len(list) == 0 {
		return "未命名"
	}
	if len(list) == 1 {
		return list[0]
	}
	return list[rng.Intn(len(list))]
}

func excludeNames(list []string, excludedGroups ...[]string) []string {
	blocked := make(map[string]struct{})
	for _, group := range excludedGroups {
		for _, name := range group {
			if trimmed := strings.TrimSpace(name); trimmed != "" {
				blocked[trimmed] = struct{}{}
			}
		}
	}
	result := make([]string, 0, len(list))
	for _, name := range list {
		if _, found := blocked[strings.TrimSpace(name)]; !found {
			result = append(result, name)
		}
	}
	if len(result) == 0 {
		return list
	}
	return result
}

// drawOne is the single source of truth for one wish. #单抽, #十连 and the
// pity helpers all funnel through this function.
func drawOne(pool poolID, state *userState, cfg Config, rng Random) drawRecord {
	ps := poolStateFor(state, pool)
	weekFive := state.Week.FiveCount
	if rollBelow(rng, probScale) < fiveStarChance(pool, ps.Pity5, weekFive, cfg) {
		usedPity := ps.Pity5 + 1
		ps.Pity5 = 0
		// A 5-star satisfies the "4-star or higher" guarantee too.
		ps.Pity4 = 0
		name, kind, isUp, bigGuarantee, epitomized := chooseFiveStar(pool, ps, cfg, rng)
		return drawRecord{
			Name: name, Rarity: 5, Kind: kind, Pool: pool, Pity: usedPity,
			IsUp: isUp, IsBigGuarantee: bigGuarantee, IsEpitomized: epitomized,
		}
	}
	if rollBelow(rng, probScale) < fourStarChance(pool, ps.Pity4) {
		usedPity := ps.Pity4 + 1
		ps.Pity5++
		ps.Pity4 = 0
		name, kind, isUp := chooseFourStar(pool, ps, cfg, rng)
		return drawRecord{Name: name, Rarity: 4, Kind: kind, Pool: pool, Pity: usedPity, IsUp: isUp}
	}
	ps.Pity5++
	ps.Pity4++
	return drawRecord{Name: pickRandom(rng, cfg.Standard3Weapon), Rarity: 3, Kind: "weapon", Pool: pool}
}

func chooseFiveStar(pool poolID, ps *poolState, cfg Config, rng Random) (name, kind string, isUp, bigGuarantee, epitomized bool) {
	switch pool {
	case poolRole1, poolRole2:
		up := cfg.Up5RoleBanner1
		if pool == poolRole2 {
			up = cfg.Up5RoleBanner2
		}
		if ps.Guarantee5 {
			ps.Guarantee5 = false
			return pickRandom(rng, up), "character", true, true, false
		}
		if rollBelow(rng, 100) < fiveUpRate {
			return pickRandom(rng, up), "character", true, false, false
		}
		ps.Guarantee5 = true
		return pickRandom(rng, excludeNames(cfg.Standard5Role, up)), "character", false, false, false
	case poolStandard:
		if rollBelow(rng, 100) < 50 {
			return pickRandom(rng, cfg.Standard5Role), "character", false, false, false
		}
		return pickRandom(rng, cfg.Standard5Weapon), "weapon", false, false, false
	case poolWeapon:
		up := cfg.Up5Weapon
		maxTarget := len(up)
		if maxTarget > 2 {
			maxTarget = 2
		}
		hasTarget := ps.EpitomizedTarget >= 1 && ps.EpitomizedTarget <= maxTarget
		if hasTarget && ps.FatePoints >= maxFatePoints {
			target := up[ps.EpitomizedTarget-1]
			ps.FatePoints = 0
			ps.Guarantee5 = false
			return target, "weapon", true, false, true
		}
		chosen := ""
		if ps.Guarantee5 {
			ps.Guarantee5 = false
			chosen = pickRandom(rng, up)
			isUp, bigGuarantee = true, true
		} else if rollBelow(rng, 100) < fiveUpRate {
			chosen = pickRandom(rng, up)
			isUp = true
		} else {
			ps.Guarantee5 = true
			chosen = pickRandom(rng, excludeNames(cfg.Standard5Weapon, up))
		}
		if hasTarget {
			if chosen == up[ps.EpitomizedTarget-1] {
				ps.FatePoints = 0
			} else if ps.FatePoints < maxFatePoints {
				ps.FatePoints++
			}
		} else {
			ps.FatePoints = 0
		}
		return chosen, "weapon", isUp, bigGuarantee, false
	default:
		return pickRandom(rng, cfg.Standard5Role), "character", false, false, false
	}
}

func chooseFourStar(pool poolID, ps *poolState, cfg Config, rng Random) (name, kind string, isUp bool) {
	switch pool {
	case poolRole1, poolRole2:
		if ps.Guarantee4 {
			ps.Guarantee4 = false
			return pickRandom(rng, cfg.Up4Role), "character", true
		}
		if rollBelow(rng, 100) < fiveUpRate {
			return pickRandom(rng, cfg.Up4Role), "character", true
		}
		ps.Guarantee4 = true
		if rollBelow(rng, 100) < 50 {
			return pickRandom(rng, excludeNames(cfg.Standard4Role, cfg.Up4Role)), "character", false
		}
		return pickRandom(rng, excludeNames(cfg.Standard4Weapon, cfg.Up4Role)), "weapon", false
	case poolWeapon:
		if ps.Guarantee4 {
			ps.Guarantee4 = false
			return pickRandom(rng, cfg.Up4Weapon), "weapon", true
		}
		if rollBelow(rng, 100) < weaponFourUpRate {
			return pickRandom(rng, cfg.Up4Weapon), "weapon", true
		}
		ps.Guarantee4 = true
		if rollBelow(rng, 100) < 50 {
			return pickRandom(rng, cfg.Standard4Role), "character", false
		}
		return pickRandom(rng, excludeNames(cfg.Standard4Weapon, cfg.Up4Weapon)), "weapon", false
	default:
		ps.Guarantee4 = false
		if rollBelow(rng, 100) < 50 {
			return pickRandom(rng, cfg.Standard4Role), "character", false
		}
		return pickRandom(rng, cfg.Standard4Weapon), "weapon", false
	}
}

func appendFiveRecord(records []fiveStarRecord, record fiveStarRecord) []fiveStarRecord {
	records = append(records, record)
	if len(records) > maxStoredFiveStars {
		records = append([]fiveStarRecord(nil), records[len(records)-maxStoredFiveStars:]...)
	}
	return records
}

func drawBatch(pool poolID, state *userState, count int, cfg Config, rng Random) []drawRecord {
	if count <= 0 {
		return nil
	}
	records := make([]drawRecord, 0, count)
	for i := 0; i < count; i++ {
		record := drawOne(pool, state, cfg, rng)
		records = append(records, record)
		state.Today.Pulls++
		state.Week.Pulls++
		if record.Rarity == 5 {
			entry := fiveStarRecord{
				Name: record.Name, Pool: poolShortName(pool), Pity: record.Pity,
				IsUp: record.IsUp, IsBigGuarantee: record.IsBigGuarantee, IsEpitomized: record.IsEpitomized,
			}
			state.Today.FiveCount++
			state.Week.FiveCount++
			state.Today.FiveStars = appendFiveRecord(state.Today.FiveStars, entry)
			state.Week.FiveStars = appendFiveRecord(state.Week.FiveStars, entry)
		}
	}
	return records
}
