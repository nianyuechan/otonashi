package logier_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/memes"
)

// withOfflineMemes keeps one assembly test's app.New off the public meme
// generator. app.New always mounts memes.core, and without a
// plugins.settings entry it falls back to memes.DefaultMemeBaseURL. Two
// failures follow for a test that only wants an ordinary logier handler:
//
//   - the one-shot memes.availability task spends its whole 3s budget on
//     GET https://h.winterqkl.cn/memes/keys, so a machine without egress
//     delays every assembly test (and its shutdown) by that budget;
//   - 晚安 is also a bundled bq.json keyword (kurogames_good_night). memes.core
//     runs at priority 38, before the logier handler under test (logier.hello
//     sits at 4999), so ClaimsHigherPriority does not make it yield and the
//     generator blocks the single dispatcher worker until the TLS handshake
//     times out.
//
// enabled=false is what stops the generator from claiming a bare keyword; the
// base_url override is separately required because the availability probe runs
// regardless of enabled and would otherwise fall back to the public default
// again. The endpoint answers 503 instead of an empty key list on purpose: a
// failed lookup keeps the full bundled corpus, while `200 []` would filter the
// accept index down to zero templates.
//
// Keep this helper local to the package. Do not set OTONASHI_MEMES_BASE_URL
// here: the memes config tests assert that environment variable's own
// precedence, and a process-wide value would also leak across packages.
func withOfflineMemes(t *testing.T, cfg *config.Config) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "offline", http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	if cfg.Plugins.Settings == nil {
		cfg.Plugins.Settings = make(map[string]pluginconfig.Layers, 1)
	}
	cfg.Plugins.Settings[memes.PluginID] = pluginconfig.Layers{
		Defaults: map[string]any{
			"enabled":  false,
			"base_url": server.URL + "/memes/",
		},
	}
}
