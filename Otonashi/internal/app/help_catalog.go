package app

import (
	"encoding/json"

	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/system"
)

// runningPluginIDs is the manager surface needed by the help snapshot. Narrow
// it to an interface so the availability logic can be tested without a running
// application.
type runningPluginIDs interface {
	RunningPluginIDs() []string
}

// helpAvailability answers "is this feature currently running and enabled for
// this account/group?" from live app state. It reads the same layered settings
// view the plugin manager hands to every handler, so a settings reload changes
// the next help menu without a restart, and a dynamic unload immediately
// removes the entry. No internal registry is added to the public SDK.
//
// Built-in plugins such as rconsole are intentionally not listed in a static
// table here: their Descriptor.Description and Rule.Description are the single
// source for the menu, and RuleInfos already reflects only live plugins. This
// keeps a newly mounted plugin visible (and an unloaded/disabled one hidden)
// without a second hand-maintained catalogue.
type helpAvailability struct {
	running  runningPluginIDs
	settings *pluginconfig.Registry
	// customAPI is the startup emoji library snapshot handed to the custom
	// image command slice. It is nil when the build has no library: the menu
	// must then hide the entry, because the plugin has no material to send.
	customAPI logier.EmojiProvider
	// customAPIForAccount optionally resolves the snapshot per bot account when
	// the app has a plugins.emoji_library_roots table. It replaces customAPI for
	// visibility, so a menu opened by an account with no material hides the entry
	// even while another account can serve it. Nil keeps the legacy answer.
	customAPIForAccount func(accountID int64) logier.EmojiProvider
	// customAPIReserved is the same read-only reservation check the custom image
	// command handler uses. A literal owned by an existing message rule is not
	// advertised, so the menu cannot point at a command that stays silent.
	// customAPIArbiter is the standard manager-provided alternative; when both
	// are set the legacy function wins so standalone tests keep their exact
	// behaviour.
	customAPIReserved logier.CustomAPIReservedFunc
	customAPIArbiter  sdk.CommandArbiter
}

// customAPIProvider resolves the snapshot for one help request.
func (h helpAvailability) customAPIProvider(accountID int64) logier.EmojiProvider {
	if h.customAPIForAccount != nil {
		return h.customAPIForAccount(accountID)
	}
	return h.customAPI
}

func (h helpAvailability) Active(pluginID string, accountID, groupID int64) bool {
	if pluginID == "" || h.running == nil {
		return false
	}
	found := false
	for _, id := range h.running.RunningPluginIDs() {
		if id == pluginID {
			found = true
			break
		}
	}
	if !found {
		return false
	}
	if h.settings == nil {
		return true
	}
	view := h.settings.Snapshot().View(pluginID, accountID, groupID)
	if raw, ok := view.Get("enabled"); ok {
		var enabled bool
		if err := json.Unmarshal(raw, &enabled); err != nil {
			// Malformed values follow each plugin's documented default (enabled)
			// instead of hiding a feature behind a bad config edit.
			enabled = true
		}
		if !enabled {
			return false
		}
	}
	if pluginID == logier.CustomAPIPluginID {
		// Running and enabled is not enough: the entry must also have at least
		// one configured command that no other message rule claims and whose
		// category the library can serve. The helper shares the handler/directory
		// parse, so help cannot advertise a command those two would reject.
		return logier.CustomAPIHelpVisible(view, h.customAPIProvider(accountID), h.customAPIReservation())
	}
	return true
}

// customAPIReservation prefers the injected legacy function for standalone
// tests, then the standard SDK arbiter supplied by the plugin manager.
func (h helpAvailability) customAPIReservation() logier.CustomAPIReservedFunc {
	if h.customAPIReserved != nil {
		return h.customAPIReserved
	}
	if h.customAPIArbiter == nil {
		return nil
	}
	return func(command string) bool {
		return h.customAPIArbiter.ClaimsLiteral(command)
	}
}

var _ runningPluginIDs = (*pluginmanager.Manager)(nil)

// ruleCatalog is the manager surface needed to build the global menu. Narrow
// it so the projection can be unit-tested without an App.
type ruleCatalog interface {
	RuleInfos() []pluginmanager.RuleInfo
}

// autoHelpProvider projects the live rule catalogue into the system plugin's
// help groups. The manager owns registration order and already returns only
// live plugins; availability adds the per-account/group enabled filter, so a
// disabled plugin disappears from the next menu without a restart.
type autoHelpProvider struct {
	availability helpAvailability
	rules        ruleCatalog
}

func (p autoHelpProvider) Plugins(accountID, groupID int64) []system.HelpPlugin {
	if p.rules == nil {
		return nil
	}
	infos := p.rules.RuleInfos()
	groups := make([]system.HelpPlugin, 0)
	index := make(map[string]int, len(infos))
	for _, info := range infos {
		if !p.availability.Active(info.PluginID, accountID, groupID) {
			continue
		}
		position, exists := index[info.PluginID]
		if !exists {
			position = len(groups)
			index[info.PluginID] = position
			description := info.PluginDescription
			if description == "" {
				description = info.PluginID
			}
			groups = append(groups, system.HelpPlugin{
				ID: info.PluginID, Description: description,
			})
		}
		trigger := info.Pattern
		if trigger == "" {
			if info.Event == "" {
				trigger = "所有事件"
			} else {
				trigger = "[" + info.Event + "]"
			}
		}
		description := info.Description
		if description == "" {
			description = info.RuleID
		}
		groups[position].Rules = append(groups[position].Rules, system.HelpRule{
			ID: info.RuleID, Trigger: trigger, Description: description,
			Permission: info.Permission,
		})
	}
	return groups
}
