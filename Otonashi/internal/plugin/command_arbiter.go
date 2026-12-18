package plugin

import (
	"regexp"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// commandArbiter is a late-bound read-only view of the manager's static message
// rules. It intentionally looks the plugin up on every call: plugins are
// registered before the application starts dispatching, and a dynamic
// Load/Unload must reserve or release a literal without rebuilding any injected
// callback.
type commandArbiter struct {
	manager  *Manager
	pluginID string
	disabled map[string]bool // event snapshot only
}

var _ sdk.CommandArbiter = commandArbiter{}

// CommandArbiterFor returns a read-only arbitration view scoped to one plugin.
// The view is live and safe to keep across dynamic plugin changes. A nil
// manager has no arbitration source, so it returns nil.
func (m *Manager) CommandArbiterFor(pluginID string) sdk.CommandArbiter {
	if m == nil {
		return nil
	}
	return commandArbiter{manager: m, pluginID: pluginID}
}

// CommandClaimsFor reports whether text is claimed by any other plugin's
// registered message rule. It is the convenience form for callers that do not
// need to retain the arbiter; use ClaimsHigherPriority for dispatch-order-local
// arbitration.
func (m *Manager) CommandClaimsFor(pluginID, text string) bool {
	arbiter := m.CommandArbiterFor(pluginID)
	return arbiter != nil && arbiter.ClaimsText(text)
}

func (m *Manager) commandArbiterFor(plugin *registeredPlugin) sdk.CommandArbiter {
	if m == nil || plugin == nil {
		return nil
	}
	return commandArbiter{manager: m, pluginID: plugin.descriptor.ID}
}

func (a commandArbiter) ClaimsText(text string) bool {
	return a.claims(text, false)
}

func (a commandArbiter) ClaimsLiteral(command string) bool {
	return a.claims(command, false)
}

func (a commandArbiter) ClaimsHigherPriority(text string) bool {
	return a.claimsOrdered(text, -1)
}

// ClaimsLater reports whether a plugin after the caller in dispatch order also
// claims the text. Origin lookup uses it to support any number of card plugins.
func (a commandArbiter) ClaimsLater(text string) bool {
	return a.claimsOrdered(text, 1)
}

func (a commandArbiter) claims(text string, earlierOnly bool) bool {
	if earlierOnly {
		return a.claimsOrdered(text, -1)
	}
	return a.claimsOrdered(text, 0)
}

func (a commandArbiter) claimsOrdered(text string, direction int) bool {
	// The dispatcher matches the trimmed text view, so the arbiter must use the
	// same form or a leading @mention would let two rules disagree.
	trimmed := strings.TrimSpace(text)
	if a.manager == nil || trimmed == "" {
		return false
	}
	m := a.manager
	m.mu.RLock()
	var self *registeredPlugin
	for _, p := range m.plugins {
		if p.descriptor.ID == a.pluginID {
			self = p
			break
		}
	}
	if direction != 0 && self == nil {
		m.mu.RUnlock()
		return false
	}
	patterns := make([]*regexp.Regexp, 0, len(m.plugins))
	for _, p := range m.plugins {
		if a.disabled[p.descriptor.ID] || p == self || (direction < 0 && !runsBefore(p, self)) || (direction > 0 && !runsBefore(self, p)) {
			continue
		}
		for _, rule := range p.rules {
			if rule.pattern == nil || !messageRuleEvent(rule.rule.Event) {
				continue
			}
			patterns = append(patterns, rule.pattern)
		}
	}
	m.mu.RUnlock()
	for _, pattern := range patterns {
		if pattern.MatchString(trimmed) {
			return true
		}
	}
	return false
}

// runsBefore implements the dispatcher's stable priority order: lower Priority
// first, then earlier registration order within the same priority.
func runsBefore(candidate, self *registeredPlugin) bool {
	if candidate.descriptor.Priority != self.descriptor.Priority {
		return candidate.descriptor.Priority < self.descriptor.Priority
	}
	return candidate.order < self.order
}
