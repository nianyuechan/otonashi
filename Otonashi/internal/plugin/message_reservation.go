package plugin

import (
	"regexp"
	"strings"
)

// MessagePatternClaims reports whether one literal message text is already
// claimed by a registered message rule pattern owned by a plugin other than
// excludePluginID.
//
// It exists because a rule result is plugin-local: sdk.Stop ends the current
// plugin's rule loop and the dispatcher then continues with the next plugin
// (see dispatch.go). Priority only orders plugins, so a late catch-all slice
// cannot rely on "running last" to avoid a second reply to a built-in command.
// A slice that answers operator-configured literals therefore has to ask
// whether the literal is already reserved before it acts.
//
// The registered rule definitions are the fact source: the compiled pattern
// object itself, not a copied list of command strings that could drift from the
// slices. Anchors and alternations keep their original meaning because the same
// compiled expression is used. A rule without Pattern is a catch-all and claims
// nothing, so an unrelated catch-all cannot reserve every text. Notice, request
// and meta-event rules are skipped, and message rules are considered regardless
// of their message sub-kind: group and private text commands stay reserved in
// every scene, which is the conservative choice this deployment documents.
//
// The pattern snapshot is taken under the read lock and matching runs after the
// lock is released, so no handler, provider or configuration read is invoked
// while the manager lock is held. Patterns are immutable after registration and
// regexp is safe for concurrent use, so the answer is live: Load reserves a
// literal immediately, Unload releases it, while a plugin's own enabled=false
// does not release anything because its rules stay registered.
func (m *Manager) MessagePatternClaims(text, excludePluginID string) bool {
	if m == nil || text == "" {
		return false
	}
	m.mu.RLock()
	patterns := make([]*regexp.Regexp, 0, len(m.plugins))
	for _, p := range m.plugins {
		if p.descriptor.ID == excludePluginID {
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
		if pattern.MatchString(text) {
			return true
		}
	}
	return false
}

// messageRuleEvent reports whether a rule event string belongs to the message
// category. "<post_type>.<sub_kind>.<sub_type>" is the documented shape, so the
// first segment decides the category; a sub-kind restriction is deliberately
// ignored here (see MessagePatternClaims).
func messageRuleEvent(event string) bool {
	if event == "" {
		return true
	}
	return event == "message" || strings.HasPrefix(event, "message.")
}
