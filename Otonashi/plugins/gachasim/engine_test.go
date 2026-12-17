package gachasim

import (
	"testing"
	"time"
)

func TestFiveStarChanceThresholds(t *testing.T) {
	cfg := defaultConfig()
	roleExpect := map[int]int{
		1: 60, 59: 60, 60: 100, 73: 620, 74: 620, 75: 1150, 89: 8570, 90: 10000,
	}
	for pull, want := range roleExpect {
		for _, pool := range []poolID{poolRole1, poolRole2, poolStandard} {
			if got := fiveStarChance(pool, pull-1, 0, cfg); got != want {
				t.Fatalf("%s pull %d chance = %d, want %d", pool, pull, got, want)
			}
		}
	}
	previous := -1
	for pull := 1; pull <= roleFiveHardPity; pull++ {
		chance := fiveStarChance(poolRole1, pull-1, 0, cfg)
		if chance < previous {
			t.Fatalf("role chance decreased at pull %d: %d < %d", pull, chance, previous)
		}
		previous = chance
	}
	if previous != probScale {
		t.Fatalf("role hard pity chance = %d, want %d", previous, probScale)
	}

	weaponExpect := map[int]int{
		1: 70, 44: 70, 45: 130, 61: 1090, 62: 1090, 63: 1590, 79: 9590, 80: 10000,
	}
	for pull, want := range weaponExpect {
		if got := fiveStarChance(poolWeapon, pull-1, 0, cfg); got != want {
			t.Fatalf("weapon pull %d chance = %d, want %d", pull, got, want)
		}
	}
	previous = -1
	for pull := 1; pull <= weaponFiveHardPity; pull++ {
		chance := fiveStarChance(poolWeapon, pull-1, 0, cfg)
		if chance < previous {
			t.Fatalf("weapon chance decreased at pull %d: %d < %d", pull, chance, previous)
		}
		previous = chance
	}
	if previous != probScale {
		t.Fatalf("weapon hard pity chance = %d, want %d", previous, probScale)
	}
}

func TestWeeklySecondFiveStarBonus(t *testing.T) {
	cfg := defaultConfig()
	if got := fiveStarChance(poolRole1, 0, 0, cfg); got != 60 {
		t.Fatalf("first five chance = %d, want 60", got)
	}
	if got := fiveStarChance(poolRole1, 0, 1, cfg); got != 120 {
		t.Fatalf("second five chance with bonus = %d, want 120", got)
	}
	if got := fiveStarChance(poolWeapon, 0, 1, cfg); got != 210 {
		t.Fatalf("second weapon five chance with bonus = %d, want 210", got)
	}
	if got := fiveStarChance(poolRole1, 0, 2, cfg); got != 60 {
		t.Fatalf("third five chance = %d, want unboosted 60", got)
	}
	if got := fiveStarChance(poolRole1, 89, 1, cfg); got != probScale {
		t.Fatalf("boosted hard pity = %d, want %d", got, probScale)
	}
	cfg.WeeklySecondFiveBonus = false
	if got := fiveStarChance(poolRole1, 0, 1, cfg); got != 60 {
		t.Fatalf("disabled bonus chance = %d, want 60", got)
	}
	if got := fiveStarChance(poolWeapon, 0, 1, cfg); got != 70 {
		t.Fatalf("disabled weapon bonus chance = %d, want 70", got)
	}
}

func TestFourStarPityCurve(t *testing.T) {
	roleExpect := map[int]int{1: 510, 5: 510, 6: 1010, 7: 2510, 8: 5010, 9: 8510, 10: 10000}
	for pull, want := range roleExpect {
		if got := fourStarChance(poolRole1, pull-1); got != want {
			t.Fatalf("role four-star pull %d chance = %d, want %d", pull, got, want)
		}
	}
	weaponExpect := map[int]int{1: 600, 5: 600, 6: 1100, 7: 2600, 8: 5100, 9: 8600, 10: 10000}
	for pull, want := range weaponExpect {
		if got := fourStarChance(poolWeapon, pull-1); got != want {
			t.Fatalf("weapon four-star pull %d chance = %d, want %d", pull, got, want)
		}
	}
	for pull := 1; pull <= fourStarHardPity; pull++ {
		if got := fourStarChance(poolRole1, pull-1); got > 10000 || got < 0 {
			t.Fatalf("four-star chance out of range at pull %d: %d", pull, got)
		}
	}
}

func TestDrawRespectsHardPity90AndFourStarReset(t *testing.T) {
	cfg := defaultConfig()
	state := newUserState()
	state.Role.Pity5 = 89
	state.Role.Pity4 = 5
	rng := newScripted(9999) // would miss any chance below 10000
	record := drawOne(poolRole1, &state, cfg, rng)
	if record.Rarity != 5 || record.Pity != 90 {
		t.Fatalf("hard pity record = %+v, want 5-star on pull 90", record)
	}
	if state.Role.Pity5 != 0 || state.Role.Pity4 != 0 {
		t.Fatalf("5-star did not reset pity counters: %+v", state.Role)
	}
}

func TestDrawRespectsWeaponHardPity80(t *testing.T) {
	cfg := defaultConfig()
	state := newUserState()
	state.Weapon.Pity5 = 79
	rng := newScripted(9999)
	record := drawOne(poolWeapon, &state, cfg, rng)
	if record.Rarity != 5 || record.Pity != 80 {
		t.Fatalf("weapon hard pity record = %+v, want 5-star on pull 80", record)
	}
	if state.Weapon.Pity5 != 0 {
		t.Fatalf("weapon pity5 = %d, want 0", state.Weapon.Pity5)
	}
}

func TestSoftPityBoundaries(t *testing.T) {
	cfg := defaultConfig()

	// Pull 74 has chance 620: roll 619 hits, roll 620 misses.
	hitState := newUserState()
	hitState.Role.Pity5 = 73
	hitRNG := newScripted(619)
	if record := drawOne(poolRole1, &hitState, cfg, hitRNG); record.Rarity != 5 {
		t.Fatalf("role pull 74 roll 619 = rarity %d, want 5", record.Rarity)
	}
	missState := newUserState()
	missState.Role.Pity5 = 73
	missRNG := newScripted(620, 9999) // 5-star 620 misses, 4-star 9999 misses
	if record := drawOne(poolRole1, &missState, cfg, missRNG); record.Rarity != 3 {
		t.Fatalf("role pull 74 roll 620 = rarity %d, want 3", record.Rarity)
	}

	// Pull 60 begins the preheat ramp with chance 100: roll 99 hits, 100 misses.
	preheatHit := newUserState()
	preheatHit.Role.Pity5 = 59
	if record := drawOne(poolRole1, &preheatHit, cfg, newScripted(99)); record.Rarity != 5 {
		t.Fatalf("role pull 60 roll 99 = rarity %d, want 5", record.Rarity)
	}
	preheatMiss := newUserState()
	preheatMiss.Role.Pity5 = 59
	if record := drawOne(poolRole1, &preheatMiss, cfg, newScripted(100, 9999)); record.Rarity != 3 {
		t.Fatalf("role pull 60 roll 100 = rarity %d, want 3", record.Rarity)
	}

	// Weapon soft pity begins at pull 62 with chance 1090.
	weaponHit := newUserState()
	weaponHit.Weapon.Pity5 = 61
	if record := drawOne(poolWeapon, &weaponHit, cfg, newScripted(1089)); record.Rarity != 5 {
		t.Fatalf("weapon pull 62 roll 1089 = rarity %d, want 5", record.Rarity)
	}
	weaponMiss := newUserState()
	weaponMiss.Weapon.Pity5 = 61
	if record := drawOne(poolWeapon, &weaponMiss, cfg, newScripted(1090, 9999)); record.Rarity != 3 {
		t.Fatalf("weapon pull 62 roll 1090 = rarity %d, want 3", record.Rarity)
	}
}

func TestTenPullFourStarHardPity(t *testing.T) {
	cfg := defaultConfig()
	state := newUserState()
	// 9999 misses every 5-star/4-star check until the 10th pull's guaranteed
	// 4-star (chance 10000 > 9999).
	rng := newScripted(9999)
	records := drawBatch(poolRole1, &state, 10, cfg, rng)
	if len(records) != 10 {
		t.Fatalf("records = %d, want 10", len(records))
	}
	for index := 0; index < 9; index++ {
		if records[index].Rarity != 3 {
			t.Fatalf("pull %d rarity = %d, want 3 (all 5/4 rolls scripted to miss)", index+1, records[index].Rarity)
		}
	}
	if records[9].Rarity != 4 {
		t.Fatalf("10th pull rarity = %d, want 4-star guarantee", records[9].Rarity)
	}
	if records[9].Pity != 10 {
		t.Fatalf("10th pull pity = %d, want 10", records[9].Pity)
	}
	if state.Role.Pity4 != 0 {
		t.Fatalf("pity4 after 4-star = %d, want 0", state.Role.Pity4)
	}
	if state.Role.Pity5 != 10 {
		t.Fatalf("pity5 after ten misses = %d, want 10", state.Role.Pity5)
	}
	if state.Today.Pulls != 10 || state.Week.Pulls != 10 {
		t.Fatalf("pull stats today=%d week=%d, want 10/10", state.Today.Pulls, state.Week.Pulls)
	}
}

func TestFiftyFiftyLoseThenBigGuarantee(t *testing.T) {
	cfg := defaultConfig()
	upName := cfg.Up5RoleBanner1[0]
	state := newUserState()
	state.Role.Pity5 = 89
	// Roll 1: 5-star hit (hard pity), roll 2: 99 loses 50/50, roll 3: pick
	// standard character by index 0.
	loseRNG := newScripted(9999, 99, 0)
	lost := drawOne(poolRole1, &state, cfg, loseRNG)
	if lost.Rarity != 5 || lost.IsUp || lost.IsBigGuarantee {
		t.Fatalf("lost 50/50 record = %+v", lost)
	}
	if lost.Name == upName {
		t.Fatalf("lost 50/50 still returned UP name %q", upName)
	}
	if !state.Role.Guarantee5 {
		t.Fatal("losing 50/50 did not set Guarantee5")
	}

	state.Role.Pity5 = 89
	// Guaranteed path: only the 5-star probability roll is consumed because
	// the single UP name needs no selection roll.
	winRNG := newScripted(9999)
	won := drawOne(poolRole1, &state, cfg, winRNG)
	if won.Rarity != 5 || !won.IsUp || !won.IsBigGuarantee || won.Name != upName {
		t.Fatalf("big guarantee record = %+v, want UP %q with big-guarantee marker", won, upName)
	}
	if state.Role.Guarantee5 {
		t.Fatal("big guarantee did not clear Guarantee5")
	}
}

func TestFiftyFiftyWin(t *testing.T) {
	cfg := defaultConfig()
	state := newUserState()
	state.Role.Pity5 = 89
	rng := newScripted(9999, 0) // hit, then 50/50 win
	record := drawOne(poolRole1, &state, cfg, rng)
	if record.Rarity != 5 || !record.IsUp || record.IsBigGuarantee {
		t.Fatalf("50/50 win record = %+v", record)
	}
	if record.Name != cfg.Up5RoleBanner1[0] {
		t.Fatalf("win name = %q, want %q", record.Name, cfg.Up5RoleBanner1[0])
	}
	if state.Role.Guarantee5 {
		t.Fatal("50/50 win set Guarantee5")
	}
}

func TestFourStarGuaranteeAfterLoss(t *testing.T) {
	cfg := defaultConfig()
	state := newUserState()
	state.Role.Pity4 = 9
	// 5-star miss (9999), 4-star hard pity hit (9999 < 10000), 50/50 lose
	// (9999 mod 100 = 99), then standard role/weapon split (99) and pick.
	lose := drawOne(poolRole1, &state, cfg, newScripted(9999))
	if lose.Rarity != 4 || lose.IsUp {
		t.Fatalf("4-star loss record = %+v", lose)
	}
	if !state.Role.Guarantee4 {
		t.Fatal("4-star loss did not set Guarantee4")
	}
	state.Role.Pity4 = 9
	win := drawOne(poolRole1, &state, cfg, newScripted(9999))
	if win.Rarity != 4 || !win.IsUp || win.Name != cfg.Up4Role[0] {
		t.Fatalf("guaranteed 4-star record = %+v, want UP %q", win, cfg.Up4Role[0])
	}
	if state.Role.Guarantee4 {
		t.Fatal("guaranteed 4-star did not clear Guarantee4")
	}
}

func TestWeaponEpitomizedFatePoints(t *testing.T) {
	cfg := defaultConfig()
	cfg.Up5Weapon = []string{"定轨甲", "定轨乙"}
	state := newUserState()
	state.Weapon.EpitomizedTarget = 1
	state.Weapon.Pity5 = 79

	// First 5-star: lose 50/50 to a standard weapon -> fate 1, Guarantee5.
	first := drawOne(poolWeapon, &state, cfg, newScripted(9999, 99, 0))
	if first.Rarity != 5 || first.IsUp || first.IsEpitomized {
		t.Fatalf("first weapon record = %+v", first)
	}
	if state.Weapon.FatePoints != 1 || !state.Weapon.Guarantee5 {
		t.Fatalf("after first non-target: fate=%d guarantee=%v", state.Weapon.FatePoints, state.Weapon.Guarantee5)
	}

	// Second 5-star: guarantee UP but picks the other featured weapon (roll 1
	// of two) -> fate reaches cap 2, Guarantee5 clears.
	state.Weapon.Pity5 = 79
	second := drawOne(poolWeapon, &state, cfg, newScripted(9999, 1))
	if second.Rarity != 5 || !second.IsUp || !second.IsBigGuarantee || second.IsEpitomized || second.Name != "定轨乙" {
		t.Fatalf("second weapon record = %+v, want non-target featured UP going through big guarantee", second)
	}
	if state.Weapon.FatePoints != maxFatePoints {
		t.Fatalf("fate points after second non-target = %d, want %d", state.Weapon.FatePoints, maxFatePoints)
	}

	// Third 5-star: fate cap forces the epitomized target and clears fate.
	state.Weapon.Pity5 = 79
	third := drawOne(poolWeapon, &state, cfg, newScripted(9999))
	if third.Rarity != 5 || !third.IsUp || !third.IsEpitomized || third.Name != "定轨甲" {
		t.Fatalf("third weapon record = %+v, want epitomized 定轨甲", third)
	}
	if state.Weapon.FatePoints != 0 {
		t.Fatalf("fate points after epitomized target = %d, want 0", state.Weapon.FatePoints)
	}
}

func TestEpitomizedNormalHitResetsFate(t *testing.T) {
	cfg := defaultConfig()
	cfg.Up5Weapon = []string{"定轨甲", "定轨乙"}
	state := newUserState()
	state.Weapon.EpitomizedTarget = 1
	state.Weapon.FatePoints = 1
	state.Weapon.Pity5 = 79
	// 50/50 win (roll 0) and selection picks index 0 == target -> fate resets.
	record := drawOne(poolWeapon, &state, cfg, newScripted(9999, 0, 0))
	if record.Rarity != 5 || !record.IsUp || record.IsEpitomized || record.Name != "定轨甲" {
		t.Fatalf("target hit record = %+v", record)
	}
	if state.Weapon.FatePoints != 0 {
		t.Fatalf("fate after hitting target = %d, want 0", state.Weapon.FatePoints)
	}
}

func TestWeeklyBonusInDrawBatch(t *testing.T) {
	cfg := defaultConfig()
	cfg.DailyPink = 100
	state := newUserState()
	// First 5-star of the week: pity 0 chance 60; roll 59 hits.
	state.Role.Pity5 = 0
	firstRNG := newScripted(59, 0)
	first := drawOne(poolRole1, &state, cfg, firstRNG)
	if first.Rarity != 5 {
		t.Fatalf("first 5-star with roll 59 = rarity %d, want 5", first.Rarity)
	}
	state.Week.FiveCount = 1 // as if the first 5-star was already recorded this week
	// Second 5-star of the week: chance doubles to 120; roll 119 hits.
	state.Role.Pity5 = 0
	second := drawOne(poolRole1, &state, cfg, newScripted(119, 0))
	if second.Rarity != 5 {
		t.Fatalf("second 5-star with roll 119 and bonus = rarity %d, want 5", second.Rarity)
	}
	cfg.WeeklySecondFiveBonus = false
	state.Role.Pity5 = 0
	third := drawOne(poolRole1, &state, cfg, newScripted(119, 9999))
	if third.Rarity == 5 {
		t.Fatalf("second 5-star with bonus disabled still hit at roll 119: %+v", third)
	}
}

func TestTimeKeysFourAMDayAndWeekBoundaries(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	// 03:59 belongs to the previous day; 04:00 starts the new day.
	dayBefore, _ := timeKeys(time.Date(2026, 12, 17, 3, 59, 0, 0, loc), loc)
	dayAfter, _ := timeKeys(time.Date(2026, 12, 17, 4, 0, 0, 0, loc), loc)
	if dayBefore != "2026-12-16" || dayAfter != "2026-12-17" {
		t.Fatalf("day keys = %q / %q, want 2026-12-16 / 2026-12-17", dayBefore, dayAfter)
	}
	// 2026-12-21 is a Monday: 03:59 still belongs to the previous ISO week.
	_, weekBefore := timeKeys(time.Date(2026, 12, 21, 3, 59, 0, 0, loc), loc)
	_, weekAfter := timeKeys(time.Date(2026, 12, 21, 4, 0, 0, 0, loc), loc)
	if weekBefore == weekAfter {
		t.Fatalf("week keys did not change at Monday 04:00: %q", weekBefore)
	}
	// 03:59 next calendar day still shares the 04:00 day key of the prior day.
	lateNextDay, _ := timeKeys(time.Date(2026, 12, 18, 3, 59, 0, 0, loc), loc)
	if lateNextDay != dayAfter {
		t.Fatalf("post-cutoff 03:59 day key = %q, want %q", lateNextDay, dayAfter)
	}
}
