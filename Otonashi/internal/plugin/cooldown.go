package plugin

import (
	"fmt"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
)

// defaultMaxCooldownEntries bounds the per-manager cooldown table so a burst of
// distinct subjects during one cooldown window cannot grow it without bound.
const defaultMaxCooldownEntries = 4096

// CooldownStats is a read-only snapshot of the manager cooldown table.
type CooldownStats struct {
	ActiveEntries int
	Evictions     uint64
	Expirations   uint64
}

func (m *Manager) takeCooldown(pluginID, ruleID string, evt *event.Event, duration time.Duration) bool {
	subject := fmt.Sprintf("a:%d:u:%d", evt.SelfID, evt.UserID)
	if evt.GroupID != 0 {
		subject = fmt.Sprintf("a:%d:g:%d:u:%d", evt.SelfID, evt.GroupID, evt.UserID)
	}
	key := pluginID + "\x00" + ruleID + "\x00" + subject
	now := m.now()
	m.cooldownMu.Lock()
	defer m.cooldownMu.Unlock()
	if m.cooldowns == nil {
		m.cooldowns = make(map[string]time.Time)
	}
	if now.Sub(m.cooldownSweep) >= time.Minute {
		m.sweepExpiredCooldownsLocked(now)
		m.cooldownSweep = now
	}
	if until, ok := m.cooldowns[key]; ok {
		if until.After(now) {
			return false
		}
		// Drop the expired entry before re-inserting it so its old deadline
		// cannot survive or be mistaken for a live cooldown.
		delete(m.cooldowns, key)
		m.cooldownExpired++
	}
	if len(m.cooldowns) >= m.cooldownLimitLocked() {
		m.sweepExpiredCooldownsLocked(now)
		for len(m.cooldowns) >= m.cooldownLimitLocked() {
			if !m.evictEarliestCooldownLocked() {
				break
			}
		}
	}
	m.cooldowns[key] = now.Add(duration)
	return true
}

// cooldownLimitLocked resolves the table bound. A non-positive value falls back
// to the process default so tests can shrink the table without disabling it.
func (m *Manager) cooldownLimitLocked() int {
	if m.cooldownMaxEntries <= 0 {
		return defaultMaxCooldownEntries
	}
	return m.cooldownMaxEntries
}

// sweepExpiredCooldownsLocked removes every expired cooldown and counts each
// removal as an expiration.
func (m *Manager) sweepExpiredCooldownsLocked(now time.Time) {
	for staleKey, until := range m.cooldowns {
		if !until.After(now) {
			delete(m.cooldowns, staleKey)
			m.cooldownExpired++
		}
	}
}

// evictEarliestCooldownLocked removes the entry whose deadline is earliest.
// Ties break on the key so tests and diagnostics stay deterministic.
func (m *Manager) evictEarliestCooldownLocked() bool {
	var victim string
	var earliest time.Time
	found := false
	for key, until := range m.cooldowns {
		if !found || until.Before(earliest) || (until.Equal(earliest) && key < victim) {
			victim, earliest, found = key, until, true
		}
	}
	if !found {
		return false
	}
	delete(m.cooldowns, victim)
	m.cooldownEvicted++
	return true
}

// CooldownStats reports the live cooldown entry count and cumulative eviction
// and expiration counters. It only reads state under the cooldown lock; it
// never starts a background sweep.
func (m *Manager) CooldownStats() CooldownStats {
	if m == nil {
		return CooldownStats{}
	}
	m.cooldownMu.Lock()
	defer m.cooldownMu.Unlock()
	now := m.now()
	active := 0
	for _, until := range m.cooldowns {
		if until.After(now) {
			active++
		}
	}
	return CooldownStats{
		ActiveEntries: active,
		Evictions:     m.cooldownEvicted,
		Expirations:   m.cooldownExpired,
	}
}
