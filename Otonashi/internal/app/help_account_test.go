package app

import (
	"image/color"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

// TestHelpAvailabilityCustomAPIFollowsAccount proves the help entry is gated by
// the same per-account provider the handler and the directory use: an account
// with no material must not advertise the entry, while another account that owns
// the category still sees it.
func TestHelpAvailabilityCustomAPIFollowsAccount(t *testing.T) {
	_, libraryA := newAccountTestLibrary(t, color.RGBA{R: 200, G: 120, B: 40, A: 255}, map[string][]string{
		"猫图": {"cat.png"},
	})
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.CustomAPIPluginID: {Defaults: map[string]any{
			"enabled":  true,
			"commands": []any{map[string]any{"command": "#猫图", "category": "猫图"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	running := &helpRunningIDs{ids: []string{logier.CustomAPIPluginID}}
	availability := helpAvailability{
		running: running, settings: registry,
		customAPIForAccount: func(accountID int64) logier.EmojiProvider {
			if accountID == 10 {
				return libraryA
			}
			return nil
		},
	}
	if !availability.Active(logier.CustomAPIPluginID, 10, 100) {
		t.Fatal("account 10 owns the category but the help entry is hidden")
	}
	for _, account := range []int64{11, 12, 0} {
		if availability.Active(logier.CustomAPIPluginID, account, 100) {
			t.Fatalf("account %d has no material but the help entry is visible", account)
		}
	}

	// The legacy wiring keeps one process-wide answer for every account.
	legacy := availability
	legacy.customAPIForAccount = nil
	legacy.customAPI = libraryA
	if !legacy.Active(logier.CustomAPIPluginID, 11, 100) {
		t.Fatal("legacy availability no longer sees the process-wide library")
	}
}
