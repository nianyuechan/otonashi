package app

// Every built-in assembly test rides the same default config path: New mounts
// memes.core, and without a plugins.settings entry memes.BaseURLFromConfig
// returns "" so memes.New falls back to memes.DefaultMemeBaseURL. The one-shot
// memes.availability task then issues GET https://h.winterqkl.cn/memes/keys
// with a 3s budget. On a machine without egress that is a guaranteed stall per
// application, and a bare keyword that also lives in the bundled bq.json
// (晚安 maps to kurogames_good_night) makes memes.core block its generator
// request on the same host. memes.core runs at priority 38, so
// ClaimsHigherPriority keeps it in front of later handlers and the dispatcher
// worker stays blocked until the TLS handshake fails.
//
// offlineMemesBaseURL returns a loopback generator root that answers 503 to
// every request. 503 rather than an empty key list is deliberate: a failed
// lookup keeps the full bundled corpus (768 templates / 1090 keywords), while
// an empty list would filter the accept index down to zero templates and break
// the 土块 list assertions.

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/memes"
)

func offlineMemesBaseURL(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "offline", http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	return server.URL + "/memes/"
}

// withOfflineMemes disables memes.core and points it at the loopback
// generator. Use it when the test does not exercise the meme slice: disabled
// is what keeps the generator from claiming a bare keyword (and from blocking
// the dispatcher) before the plugin under test sees the event, while the
// base_url override is separately required because the availability probe runs
// regardless of enabled.
func withOfflineMemes(t *testing.T, cfg *config.Config) {
	t.Helper()
	baseURL := offlineMemesBaseURL(t)
	if cfg.Plugins.Settings == nil {
		cfg.Plugins.Settings = make(map[string]pluginconfig.Layers, 1)
	}
	cfg.Plugins.Settings[memes.PluginID] = pluginconfig.Layers{
		Defaults: map[string]any{"enabled": false, "base_url": baseURL},
	}
}

// withOfflineMemesEnabled keeps memes.core mounted and enabled, so the bundled
// corpus still answers 土块 commands, but never touches the public generator.
func withOfflineMemesEnabled(t *testing.T, cfg *config.Config) {
	t.Helper()
	baseURL := offlineMemesBaseURL(t)
	if cfg.Plugins.Settings == nil {
		cfg.Plugins.Settings = make(map[string]pluginconfig.Layers, 1)
	}
	cfg.Plugins.Settings[memes.PluginID] = pluginconfig.Layers{
		Defaults: map[string]any{"base_url": baseURL},
	}
}
