package control

import (
	"net/http"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestMergeLayersDeletesOmittedFieldsButKeepsSecretsAndOpaqueKeys(t *testing.T) {
	schema := boolSchema()
	existing := pluginconfig.Layers{
		Defaults: map[string]any{"enabled": true, "level": 4, "token": "real", "opaque": map[string]any{"x": 1}},
		User:     map[string]any{"mode": "a"},
	}
	merged, err := mergeLayers(existing, layersRequest{
		Defaults: map[string]any{"enabled": false, "names": []any{"n1", "n2"}},
		User:     map[string]any{"mode": nil},
	}, schema)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Defaults["enabled"] != false {
		t.Fatalf("enabled = %v", merged.Defaults["enabled"])
	}
	if _, ok := merged.Defaults["level"]; ok {
		t.Fatal("omitted schema field was not removed")
	}
	if merged.Defaults["token"] != "real" {
		t.Fatalf("secret not preserved: %v", merged.Defaults["token"])
	}
	if _, ok := merged.Defaults["opaque"]; !ok {
		t.Fatal("opaque key not preserved")
	}
	names, ok := merged.Defaults["names"].([]string)
	if !ok || len(names) != 2 {
		t.Fatalf("names = %#v", merged.Defaults["names"])
	}
	if _, ok := merged.User["mode"]; ok {
		t.Fatal("null did not delete a non-secret field")
	}
}

func TestMergeLayersKeepsUntouchedLayerWhenNil(t *testing.T) {
	schema := boolSchema()
	existing := pluginconfig.Layers{
		Defaults: map[string]any{"enabled": true},
		User:     map[string]any{"level": 2},
		Groups:   map[string]map[string]any{"10": {"enabled": false}},
	}
	merged, err := mergeLayers(existing, layersRequest{}, schema)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Defaults["enabled"] != true || merged.User["level"] != 2 || merged.Groups["10"]["enabled"] != false {
		t.Fatalf("nil request changed layers: %#v", merged)
	}
	emptyGroups, err := mergeLayers(existing, layersRequest{Groups: map[string]map[string]any{}}, schema)
	if err != nil {
		t.Fatal(err)
	}
	if len(emptyGroups.Groups) != 0 {
		t.Fatalf("empty groups did not clear selectors: %#v", emptyGroups.Groups)
	}
}

func TestMergeLayersRejectsUnknownAndWrongTypes(t *testing.T) {
	schema := boolSchema()
	if _, err := mergeLayers(pluginconfig.Layers{}, layersRequest{Defaults: map[string]any{"nope": 1}}, schema); err == nil || !strings.Contains(err.Error(), "unknown setting") {
		t.Fatalf("unknown key error = %v", err)
	}
	if _, err := mergeLayers(pluginconfig.Layers{}, layersRequest{Defaults: map[string]any{"enabled": 1}}, schema); err == nil {
		t.Fatal("wrong type accepted")
	}
}

func TestMaskFieldsMasksOnlySecrets(t *testing.T) {
	schema := boolSchema()
	masked := maskFields(map[string]any{"enabled": true, "token": "real", "empty": ""}, schema)
	if masked["token"] != secretMask {
		t.Fatalf("token = %v", masked["token"])
	}
	if masked["enabled"] != true {
		t.Fatalf("enabled = %v", masked["enabled"])
	}
	if _, ok := masked["empty"]; ok {
		t.Fatalf("undeclared key was exposed = %v", masked["empty"])
	}
	emptySecret := maskFields(map[string]any{"token": ""}, schema)
	if emptySecret["token"] != "" {
		t.Fatalf("empty declared secret = %v", emptySecret["token"])
	}
}

func TestSecretListIsMaskedAndRoundTripPreservesValue(t *testing.T) {
	schema := sdk.ConfigSchema{Fields: []sdk.ConfigField{
		{Key: "urls", Kind: sdk.ConfigFieldList, Secret: true},
	}}
	masked := maskFields(map[string]any{"urls": []string{"https://example.test/a?token=real"}}, schema)
	urls, ok := masked["urls"].([]string)
	if !ok || len(urls) != 1 || urls[0] != secretMask {
		t.Fatalf("masked list = %#v", masked["urls"])
	}
	empty := maskFields(map[string]any{"urls": []string{}}, schema)
	if got, ok := empty["urls"].([]string); !ok || len(got) != 0 {
		t.Fatalf("empty secret list = %#v", empty["urls"])
	}
	existing := pluginconfig.Layers{Defaults: map[string]any{"urls": []string{"https://real.test/a"}}}
	for _, placeholder := range []any{[]any{secretMask}, []string{}, []any{}} {
		merged, err := mergeLayers(existing, layersRequest{Defaults: map[string]any{"urls": placeholder}}, schema)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := merged.Defaults["urls"].([]string)
		if !ok || len(got) != 1 || got[0] != "https://real.test/a" {
			t.Fatalf("placeholder %#v replaced secret list: %#v", placeholder, merged.Defaults["urls"])
		}
	}
	merged, err := mergeLayers(existing, layersRequest{Defaults: map[string]any{"urls": []any{"https://new.test/b"}}}, schema)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := merged.Defaults["urls"].([]string)
	if !ok || len(got) != 1 || got[0] != "https://new.test/b" {
		t.Fatalf("new secret list = %#v", merged.Defaults["urls"])
	}
}

func TestSchemaIndexRejectsMalformedSchema(t *testing.T) {
	_, err := schemaIndex(sdk.ConfigSchema{Fields: []sdk.ConfigField{
		{Key: "x", Kind: sdk.ConfigFieldString},
		{Key: "x", Kind: sdk.ConfigFieldString},
	}})
	if err == nil {
		t.Fatal("duplicate key schema accepted")
	}
}

// visibleSettingsSchema mirrors a shared settings namespace whose fields are
// fully visible, like logier.illustration: local directories and source lists
// the operator must be able to read back.
func visibleSettingsSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{Fields: []sdk.ConfigField{
		{Key: "illustration_dir", Kind: sdk.ConfigFieldString},
		{Key: "sources", Kind: sdk.ConfigFieldList},
		{Key: "illustration_urls", Kind: sdk.ConfigFieldList},
		{Key: "avatar_source", Kind: sdk.ConfigFieldString},
	}}
}

func TestMaskUserinfoMasksOnlyCredentialURLs(t *testing.T) {
	cases := []struct {
		name  string
		value string
		want  string
	}{
		{name: "https credential", value: "https://user:pass@example.com/img", want: "https://***@example.com/img"},
		{name: "http credential", value: "http://user:pass@example.com/img", want: "http://***@example.com/img"},
		{name: "ws credential", value: "ws://user:pass@example.com:6700/x", want: "ws://***@example.com:6700/x"},
		{name: "wss credential", value: "wss://user:pass@example.com/x", want: "wss://***@example.com/x"},
		{name: "ftp credential", value: "ftp://user:pass@example.com/x", want: "ftp://***@example.com/x"},
		{name: "socks5 credential", value: "socks5://user:pass@example.com:1080", want: "socks5://***@example.com:1080"},
		{name: "socks5h credential", value: "socks5h://user:pass@example.com:1080", want: "socks5h://***@example.com:1080"},
		{name: "upper case scheme", value: "HTTPS://user:pass@example.com/img", want: "HTTPS://***@example.com/img"},
		{
			name:  "query and fragment kept",
			value: "https://user:pass@example.com/img?a=1&b=2#top",
			want:  "https://***@example.com/img?a=1&b=2#top",
		},
		{name: "relative path", value: "./data/illustrations", want: "./data/illustrations"},
		{name: "windows drive path", value: `D:\pics`, want: `D:\pics`},
		{name: "unix absolute path", value: "/home/user/pics", want: "/home/user/pics"},
		{name: "plain https url", value: "https://api.example.com/img", want: "https://api.example.com/img"},
		{name: "loopback with port", value: "http://127.0.0.1:18080", want: "http://127.0.0.1:18080"},
		{name: "no userinfo", value: "http://example.com/x", want: "http://example.com/x"},
		{name: "userinfo without password", value: "https://user@example.com/x", want: "https://user@example.com/x"},
		{name: "unknown scheme", value: "file://user:pass@example.com/x", want: "file://user:pass@example.com/x"},
		{name: "empty", value: "", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := maskUserinfo(tc.value); got != tc.want {
				t.Fatalf("maskUserinfo(%q) = %q, want %q", tc.value, got, tc.want)
			}
		})
	}
}

func TestRestoreUserinfoRestoresStoredCredential(t *testing.T) {
	cases := []struct {
		name     string
		incoming string
		stored   string
		want     string
	}{
		{
			name:     "masked credential",
			incoming: "https://***@example.com/img",
			stored:   "https://user:pass@example.com/img",
			want:     "https://user:pass@example.com/img",
		},
		{
			name:     "masked credential keeps incoming query",
			incoming: "https://***@example.com/img?a=1",
			stored:   "https://user:pass@example.com/img",
			want:     "https://user:pass@example.com/img?a=1",
		},
		{
			name:     "stored without credential",
			incoming: "https://***@example.com/img",
			stored:   "https://example.com/img",
			want:     "https://***@example.com/img",
		},
		{
			name:     "stored userinfo without password",
			incoming: "https://***@example.com/img",
			stored:   "https://user@example.com/img",
			want:     "https://***@example.com/img",
		},
		{
			name:     "stored local path",
			incoming: "https://***@example.com/img",
			stored:   "./data/illustrations",
			want:     "https://***@example.com/img",
		},
		{
			name:     "incoming is not a mask",
			incoming: "https://user:pass@example.com/img",
			stored:   "https://user:pass@example.com/img",
			want:     "https://user:pass@example.com/img",
		},
		{
			name:     "incoming local path",
			incoming: "./data/illustrations",
			stored:   "https://user:pass@example.com/img",
			want:     "./data/illustrations",
		},
		{name: "bare mask", incoming: "***", stored: "https://user:pass@example.com/img", want: "***"},
		{name: "mask without host", incoming: "https://***", stored: "https://user:pass@example.com/img", want: "https://***"},
		{
			// 安全边界：凭据只回到它被存下的那个 host。改了 host 就绝不还原，
			// 否则管理员把掩码里的主机名改掉就会把密文挂到另一个目的地。
			name:     "different host must not receive the stored credential",
			incoming: "https://***@evil.example.com/img",
			stored:   "https://user:pass@example.com/img",
			want:     "https://***@evil.example.com/img",
		},
		{
			name:     "different port must not receive the stored credential",
			incoming: "https://***@example.com:8443/img",
			stored:   "https://user:pass@example.com/img",
			want:     "https://***@example.com:8443/img",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := restoreUserinfo(tc.incoming, tc.stored); got != tc.want {
				t.Fatalf("restoreUserinfo(%q, %q) = %q, want %q", tc.incoming, tc.stored, got, tc.want)
			}
		})
	}
}

func TestMaskFieldsKeepsSecretWholeValueMasked(t *testing.T) {
	schema := sdk.ConfigSchema{Fields: []sdk.ConfigField{
		{Key: "token", Kind: sdk.ConfigFieldString, Secret: true},
	}}
	masked := maskFields(map[string]any{"token": "https://user:pass@example.com/img"}, schema)
	if masked["token"] != secretMask {
		t.Fatalf("token = %v", masked["token"])
	}
}

func TestVisibleSettingsRoundTripKeepsStoredCredential(t *testing.T) {
	catalog := newFakeCatalog()
	catalog.infos = []PluginInfo{{ID: "logier.illustration", Kind: PluginKindShared, Description: "shared"}}
	catalog.schemas["logier.illustration"] = visibleSettingsSchema()
	settings := newFakeSettings()
	settings.layers["logier.illustration"] = pluginconfig.Layers{
		Defaults: map[string]any{
			"illustration_dir":  "./data/illustrations",
			"avatar_source":     "https://user:pass@example.com/img",
			"sources":           []string{"https://user:pass@example.com/a", "./local/pics"},
			"illustration_urls": []string{"https://user:pass@example.com/b"},
		},
	}
	server := startTestServer(t, Options{Plugins: catalog, Settings: settings})
	client := sessionClient(t)

	config := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/plugins/logier.illustration/config", nil, bearer())
	if config.status != http.StatusOK {
		t.Fatalf("config status = %d: %s", config.status, config.body)
	}
	layers, _ := config.decoded["layers"].(map[string]any)
	defaults, _ := layers["defaults"].(map[string]any)
	if defaults["illustration_dir"] != "./data/illustrations" {
		t.Fatalf("illustration_dir = %v", defaults["illustration_dir"])
	}
	if defaults["avatar_source"] != "https://***@example.com/img" {
		t.Fatalf("avatar_source = %v", defaults["avatar_source"])
	}
	sources, _ := defaults["sources"].([]any)
	if len(sources) != 2 || sources[0] != "https://***@example.com/a" || sources[1] != "./local/pics" {
		t.Fatalf("sources = %#v", defaults["sources"])
	}
	if strings.Contains(string(config.body), "user:pass") {
		t.Fatal("config response leaked an embedded credential")
	}

	// Sending the masked view back unchanged must not downgrade the stored
	// credential to the mask.
	saved := doRequest(t, client, http.MethodPut, baseURL(server)+"/api/plugins/logier.illustration/config", map[string]any{
		"defaults": defaults,
	}, bearer())
	if saved.status != http.StatusOK {
		t.Fatalf("save status = %d: %s", saved.status, saved.body)
	}
	savedLayers, ok := settings.savedLayers("logier.illustration")
	if !ok {
		t.Fatal("settings service did not receive a save")
	}
	if savedLayers.Defaults["avatar_source"] != "https://user:pass@example.com/img" {
		t.Fatalf("avatar_source saved = %v", savedLayers.Defaults["avatar_source"])
	}
	if savedLayers.Defaults["illustration_dir"] != "./data/illustrations" {
		t.Fatalf("illustration_dir saved = %v", savedLayers.Defaults["illustration_dir"])
	}
	storedSources, ok := savedLayers.Defaults["sources"].([]string)
	if !ok || len(storedSources) != 2 ||
		storedSources[0] != "https://user:pass@example.com/a" || storedSources[1] != "./local/pics" {
		t.Fatalf("sources saved = %#v", savedLayers.Defaults["sources"])
	}
	storedURLs, ok := savedLayers.Defaults["illustration_urls"].([]string)
	if !ok || len(storedURLs) != 1 || storedURLs[0] != "https://user:pass@example.com/b" {
		t.Fatalf("illustration_urls saved = %#v", savedLayers.Defaults["illustration_urls"])
	}
}

func TestVisibleListRestoreMatchesByHostAfterRemovalOrReorder(t *testing.T) {
	stored := []string{
		"https://alice:secret1@a.example.com/a",
		"https://bob:secret2@b.example.com/b",
	}
	// Deleting the first entry shifts the second one to index 0; an
	// index-based match would compare it with a.example.com and lose the
	// credential.
	got := restoreVisibleValue([]string{"https://***@b.example.com/b"}, stored)
	restored, ok := got.([]string)
	if !ok || len(restored) != 1 || restored[0] != "https://bob:secret2@b.example.com/b" {
		t.Fatalf("restored after removal = %#v", got)
	}
	got = restoreVisibleValue([]string{"https://***@b.example.com/b", "https://***@a.example.com/a"}, stored)
	restored, ok = got.([]string)
	if !ok || len(restored) != 2 ||
		restored[0] != "https://bob:secret2@b.example.com/b" ||
		restored[1] != "https://alice:secret1@a.example.com/a" {
		t.Fatalf("restored after reorder = %#v", got)
	}
	got = restoreVisibleValue([]any{"https://***@b.example.com/b"}, []any{stored[0], stored[1]})
	anyRestored, ok := got.([]any)
	if !ok || len(anyRestored) != 1 || anyRestored[0] != "https://bob:secret2@b.example.com/b" {
		t.Fatalf("restored []any = %#v", got)
	}
	ambiguous := restoreVisibleValue([]string{"https://***@a.example.com/x"}, []string{
		"https://alice:secret1@a.example.com/a",
		"https://carol:secret3@a.example.com/c",
	})
	ambiguousRestored, ok := ambiguous.([]string)
	if !ok || len(ambiguousRestored) != 1 || ambiguousRestored[0] != "https://***@a.example.com/x" {
		t.Fatalf("ambiguous restore = %#v", ambiguous)
	}
	same := restoreVisibleValue([]string{"https://***@a.example.com/x"}, []string{
		"https://alice:secret1@a.example.com/a",
		"https://alice:secret1@a.example.com/b",
	})
	sameRestored, ok := same.([]string)
	if !ok || len(sameRestored) != 1 || sameRestored[0] != "https://alice:secret1@a.example.com/x" {
		t.Fatalf("same-credential restore = %#v", same)
	}
}

func TestMergeLayersRestoresVisibleListCredentialAfterItemRemoved(t *testing.T) {
	existing := pluginconfig.Layers{Defaults: map[string]any{
		"sources": []string{
			"https://alice:secret1@a.example.com/a",
			"https://bob:secret2@b.example.com/b",
		},
	}}
	merged, err := mergeLayers(existing, layersRequest{
		Defaults: map[string]any{"sources": []any{"https://***@b.example.com/b"}},
	}, visibleSettingsSchema())
	if err != nil {
		t.Fatal(err)
	}
	got, ok := merged.Defaults["sources"].([]string)
	if !ok || len(got) != 1 || got[0] != "https://bob:secret2@b.example.com/b" {
		t.Fatalf("sources = %#v", merged.Defaults["sources"])
	}
}

// promoteSettingsSchema mirrors a plugin whose settings carry a plain switch,
// a secret endpoint and a visible source URL. A legacy key the schema never
// declares (for example logier.customapi commands) may still live in the
// stored user layer.
func promoteSettingsSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{Fields: []sdk.ConfigField{
		{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: false},
		{Key: "proxy_url", Kind: sdk.ConfigFieldString, Secret: true},
		{Key: "avatar_source", Kind: sdk.ConfigFieldString},
	}}
}

func TestMergeLayersPromotesUserOverlayIntoDefaults(t *testing.T) {
	schema := promoteSettingsSchema()
	existing := pluginconfig.Layers{
		Defaults: map[string]any{"enabled": false, "legacy": map[string]any{"opaque": true}},
		User: map[string]any{
			"enabled":       true,
			"proxy_url":     "http://user:pass@proxy.example.com:8080",
			"avatar_source": "https://user:pass@example.com/img",
			"commands":      []any{"one", "two"},
		},
	}
	merged, err := mergeLayers(existing, layersRequest{
		Defaults: map[string]any{
			"enabled":       false,
			"proxy_url":     secretMask,
			"avatar_source": "https://***@example.com/img",
		},
		PromoteUserToDefaults: true,
	}, schema)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Defaults["enabled"] != false {
		t.Fatalf("enabled = %v", merged.Defaults["enabled"])
	}
	if merged.Defaults["proxy_url"] != "http://user:pass@proxy.example.com:8080" {
		t.Fatalf("stored secret was not promoted: %v", merged.Defaults["proxy_url"])
	}
	if merged.Defaults["avatar_source"] != "https://user:pass@example.com/img" {
		t.Fatalf("masked userinfo was not restored: %v", merged.Defaults["avatar_source"])
	}
	for _, key := range []string{"enabled", "proxy_url", "avatar_source"} {
		if _, ok := merged.User[key]; ok {
			t.Fatalf("schema key %q survived in the user layer: %v", key, merged.User)
		}
	}
	if _, ok := merged.User["commands"]; !ok {
		t.Fatalf("opaque user key was dropped: %v", merged.User)
	}
	if _, ok := merged.Defaults["commands"]; ok {
		t.Fatalf("opaque user key leaked into the defaults layer: %v", merged.Defaults)
	}
	if _, ok := merged.Defaults["legacy"]; !ok {
		t.Fatalf("opaque defaults key was dropped: %v", merged.Defaults)
	}
}

func TestMergeLayersPromoteWithEmptyDefaultsClearsOverlayButKeepsSecret(t *testing.T) {
	schema := promoteSettingsSchema()
	existing := pluginconfig.Layers{
		User: map[string]any{
			"enabled":       true,
			"proxy_url":     "http://user:pass@proxy.example.com:8080",
			"avatar_source": "https://user:pass@example.com/img",
			"commands":      []any{"one"},
		},
	}
	merged, err := mergeLayers(existing, layersRequest{
		Defaults:              map[string]any{},
		PromoteUserToDefaults: true,
	}, schema)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"enabled", "avatar_source"} {
		if _, ok := merged.Defaults[key]; ok {
			t.Fatalf("non-secret key %q survived the clear: %v", key, merged.Defaults)
		}
	}
	if merged.Defaults["proxy_url"] != "http://user:pass@proxy.example.com:8080" {
		t.Fatalf("secret was not promoted: %v", merged.Defaults["proxy_url"])
	}
	for _, key := range []string{"enabled", "proxy_url", "avatar_source"} {
		if _, ok := merged.User[key]; ok {
			t.Fatalf("schema key %q survived in the user layer: %v", key, merged.User)
		}
	}
	if _, ok := merged.User["commands"]; !ok {
		t.Fatalf("opaque user key was dropped: %v", merged.User)
	}
}

func TestMergeLayersRejectsMalformedPromoteRequests(t *testing.T) {
	schema := promoteSettingsSchema()
	if _, err := mergeLayers(pluginconfig.Layers{}, layersRequest{
		PromoteUserToDefaults: true,
	}, schema); err == nil || !strings.Contains(err.Error(), "promote_user_to_defaults") {
		t.Fatalf("missing defaults error = %v", err)
	}
	if _, err := mergeLayers(pluginconfig.Layers{}, layersRequest{
		Defaults:              map[string]any{},
		User:                  map[string]any{},
		PromoteUserToDefaults: true,
	}, schema); err == nil || !strings.Contains(err.Error(), "promote_user_to_defaults") {
		t.Fatalf("ambiguous user layer error = %v", err)
	}
}

func TestMergeLayersGroupPatchesPreservesOtherSelectors(t *testing.T) {
	schema := boolSchema()
	existing := pluginconfig.Layers{
		Defaults: map[string]any{"enabled": true, "level": 1},
		User:     map[string]any{"mode": "a"},
		Groups: map[string]map[string]any{
			"10": {"enabled": false, "level": 2, "token": "group-secret", "opaque": "keep"},
			"30": {"enabled": true},
		},
	}
	merged, err := mergeLayers(existing, layersRequest{
		GroupPatches: map[string]map[string]any{
			"20": {"enabled": false, "level": 4},
		},
	}, schema)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Defaults["enabled"] != true || merged.Defaults["level"] != 1 {
		t.Fatalf("defaults changed: %#v", merged.Defaults)
	}
	if merged.User["mode"] != "a" {
		t.Fatalf("user changed: %#v", merged.User)
	}
	if merged.Groups["10"]["enabled"] != false || merged.Groups["10"]["level"] != 2 || merged.Groups["10"]["token"] != "group-secret" || merged.Groups["10"]["opaque"] != "keep" {
		t.Fatalf("untouched selector lost fields: %#v", merged.Groups["10"])
	}
	if merged.Groups["30"]["enabled"] != true {
		t.Fatalf("untouched selector 30 lost: %#v", merged.Groups["30"])
	}
	if merged.Groups["20"]["enabled"] != false || merged.Groups["20"]["level"] != int64(4) {
		t.Fatalf("patched selector 20 = %#v", merged.Groups["20"])
	}
	// A later patch on another selector keeps both previous ones.
	again, err := mergeLayers(merged, layersRequest{
		GroupPatches: map[string]map[string]any{"10": {"level": 5}},
	}, schema)
	if err != nil {
		t.Fatal(err)
	}
	if again.Groups["10"]["level"] != int64(5) || again.Groups["10"]["enabled"] != nil || again.Groups["10"]["token"] != "group-secret" {
		t.Fatalf("patched selector 10 = %#v, want level=5 and non-secret enabled cleared, secret kept", again.Groups["10"])
	}
	if again.Groups["20"]["enabled"] != false || again.Groups["30"]["enabled"] != true {
		t.Fatalf("other selectors lost after second patch: %#v", again.Groups)
	}
}

func TestMergeLayersGroupPatchesEmptyPatchKeepsSecretsAndRemovesEmptySelector(t *testing.T) {
	schema := boolSchema()
	existing := pluginconfig.Layers{
		Groups: map[string]map[string]any{
			"10": {"enabled": false, "level": 2, "token": "real-secret", "opaque": map[string]any{"k": "v"}},
			"20": {"enabled": false, "level": 2},
		},
	}
	merged, err := mergeLayers(existing, layersRequest{
		GroupPatches: map[string]map[string]any{"10": nil, "20": {}},
	}, schema)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := merged.Groups["20"]; exists {
		t.Fatalf("emptied selector 20 was not removed: %#v", merged.Groups)
	}
	kept := merged.Groups["10"]
	if kept["token"] != "real-secret" {
		t.Fatalf("secret lost: %#v", kept)
	}
	if _, ok := kept["opaque"]; !ok {
		t.Fatalf("opaque key lost: %#v", kept)
	}
	if _, ok := kept["enabled"]; ok {
		t.Fatalf("non-secret enabled not cleared: %#v", kept)
	}
	if _, ok := kept["level"]; ok {
		t.Fatalf("non-secret level not cleared: %#v", kept)
	}
	onlyEmpty, err := mergeLayers(pluginconfig.Layers{Groups: map[string]map[string]any{"20": {"enabled": false}}}, layersRequest{
		GroupPatches: map[string]map[string]any{"20": {}},
	}, schema)
	if err != nil {
		t.Fatal(err)
	}
	if onlyEmpty.Groups != nil {
		t.Fatalf("groups = %#v, want nil after last selector removed", onlyEmpty.Groups)
	}
}

func TestMergeLayersGroupPatchesMutuallyExclusiveWithGroups(t *testing.T) {
	schema := boolSchema()
	existing := pluginconfig.Layers{Groups: map[string]map[string]any{"10": {"enabled": false}}}
	if _, err := mergeLayers(existing, layersRequest{
		Groups:       map[string]map[string]any{"10": {"enabled": true}},
		GroupPatches: map[string]map[string]any{"20": {"enabled": true}},
	}, schema); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("mixed request error = %v, want mutual exclusion", err)
	}
	unchanged, err := mergeLayers(existing, layersRequest{GroupPatches: map[string]map[string]any{}}, schema)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.Groups["10"]["enabled"] != false {
		t.Fatalf("empty patch set changed groups: %#v", unchanged.Groups)
	}
}

func TestMergeLayersWithoutPromoteKeepsUserLayerUntouched(t *testing.T) {
	schema := promoteSettingsSchema()
	existing := pluginconfig.Layers{
		Defaults: map[string]any{"enabled": true},
		User: map[string]any{
			"enabled":   false,
			"proxy_url": "http://user:pass@proxy.example.com:8080",
		},
	}
	merged, err := mergeLayers(existing, layersRequest{
		Defaults: map[string]any{"enabled": true},
	}, schema)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Defaults["enabled"] != true {
		t.Fatalf("enabled = %v", merged.Defaults["enabled"])
	}
	if merged.User["enabled"] != false {
		t.Fatalf("user layer changed without the promote flag: %v", merged.User)
	}
	if merged.User["proxy_url"] != "http://user:pass@proxy.example.com:8080" {
		t.Fatalf("user secret changed without the promote flag: %v", merged.User)
	}
}
