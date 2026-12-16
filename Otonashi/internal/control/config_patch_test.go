package control

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
)

func newDemoPatchServer(t *testing.T, settings SettingsService) (*Server, *http.Client) {
	t.Helper()
	catalog := newFakeCatalog()
	catalog.infos = []PluginInfo{{ID: "demo", Running: true}}
	catalog.schemas["demo"] = boolSchema()
	server := startTestServer(t, Options{Plugins: catalog, Settings: settings})
	return server, &http.Client{Timeout: 5 * time.Second}
}

func seedDemoPatchSettings() *fakeSettings {
	settings := newFakeSettings()
	settings.revision = 1
	settings.layers["demo"] = pluginconfig.Layers{
		Defaults: map[string]any{"enabled": true, "level": int64(1)},
		User:     map[string]any{"mode": "a"},
		Groups: map[string]map[string]any{
			"10": {"enabled": false, "level": int64(2), "token": "group-secret", "opaque": "keep"},
		},
	}
	return settings
}

func errorCodeOf(result httpResult) string {
	if result.decoded == nil {
		return ""
	}
	body, _ := result.decoded["error"].(map[string]any)
	code, _ := body["code"].(string)
	return code
}

func TestPluginConfigPutGroupPatchesPreservesOtherSelectors(t *testing.T) {
	settings := seedDemoPatchSettings()
	server, client := newDemoPatchServer(t, settings)
	target := baseURL(server) + "/api/plugins/demo/config"

	saved := doRequest(t, client, http.MethodPut, target, map[string]any{
		"group_patches":     map[string]any{"20": map[string]any{"enabled": false, "level": 4}},
		"expected_revision": 1,
	}, bearer())
	if saved.status != http.StatusOK {
		t.Fatalf("patch status = %d body = %s", saved.status, saved.body)
	}
	layers, ok := settings.Layers("demo")
	if !ok {
		t.Fatal("demo layers missing")
	}
	if layers.Defaults["enabled"] != true || layers.Defaults["level"] != int64(1) {
		t.Fatalf("defaults changed: %#v", layers.Defaults)
	}
	if layers.User["mode"] != "a" {
		t.Fatalf("user changed: %#v", layers.User)
	}
	if layers.Groups["10"]["enabled"] != false || layers.Groups["10"]["level"] != int64(2) || layers.Groups["10"]["token"] != "group-secret" || layers.Groups["10"]["opaque"] != "keep" {
		t.Fatalf("selector 10 changed: %#v", layers.Groups["10"])
	}
	if layers.Groups["20"]["enabled"] != false || layers.Groups["20"]["level"] != int64(4) {
		t.Fatalf("selector 20 = %#v", layers.Groups["20"])
	}
	if settings.Revision() != 2 {
		t.Fatalf("revision = %d, want 2", settings.Revision())
	}
}

func TestPluginConfigPutGroupPatchesNullClearsAndRemovesSelectors(t *testing.T) {
	settings := seedDemoPatchSettings()
	settings.layers["demo"] = pluginconfig.Layers{
		Groups: map[string]map[string]any{
			"10": {"enabled": false, "level": int64(2), "token": "group-secret", "opaque": "keep"},
			"20": {"enabled": false},
		},
	}
	server, client := newDemoPatchServer(t, settings)
	target := baseURL(server) + "/api/plugins/demo/config"

	result := doRequest(t, client, http.MethodPut, target, map[string]any{
		"group_patches":     map[string]any{"10": nil, "20": map[string]any{}},
		"expected_revision": 1,
	}, bearer())
	if result.status != http.StatusOK {
		t.Fatalf("clear status = %d body = %s", result.status, result.body)
	}
	layers, _ := settings.Layers("demo")
	if _, exists := layers.Groups["20"]; exists {
		t.Fatalf("emptied selector 20 was not removed: %#v", layers.Groups)
	}
	kept := layers.Groups["10"]
	if kept["token"] != "group-secret" || kept["opaque"] != "keep" {
		t.Fatalf("secret/opaque not kept: %#v", kept)
	}
	if _, exists := kept["enabled"]; exists {
		t.Fatalf("non-secret enabled not cleared: %#v", kept)
	}
	if _, exists := kept["level"]; exists {
		t.Fatalf("non-secret level not cleared: %#v", kept)
	}
}

func TestPluginConfigPutRejectsMixedPatchesAndInvalidSelector(t *testing.T) {
	settings := seedDemoPatchSettings()
	before, _ := settings.Layers("demo")
	server, client := newDemoPatchServer(t, settings)
	target := baseURL(server) + "/api/plugins/demo/config"

	cases := []struct {
		name string
		body map[string]any
	}{
		{"groups and group_patches", map[string]any{
			"groups":            map[string]any{"10": map[string]any{"enabled": true}},
			"group_patches":     map[string]any{"20": map[string]any{"enabled": true}},
			"expected_revision": 1,
		}},
		{"invalid selector", map[string]any{
			"group_patches":     map[string]any{"default:10": map[string]any{"enabled": true}},
			"expected_revision": 1,
		}},
		{"empty selector", map[string]any{
			"group_patches":     map[string]any{"": map[string]any{"enabled": true}},
			"expected_revision": 1,
		}},
		{"unknown field", map[string]any{
			"group_patches":     map[string]any{"10": map[string]any{"nope": true}},
			"expected_revision": 1,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := doRequest(t, client, http.MethodPut, target, tc.body, bearer())
			if result.status != http.StatusBadRequest {
				t.Fatalf("status = %d body = %s, want 400", result.status, result.body)
			}
			if code := errorCodeOf(result); code != "invalid_settings" {
				t.Fatalf("error code = %q, want invalid_settings", code)
			}
			if settings.Revision() != 1 {
				t.Fatalf("revision changed to %d after rejected write", settings.Revision())
			}
			after, _ := settings.Layers("demo")
			beforeJSON, _ := json.Marshal(before)
			afterJSON, _ := json.Marshal(after)
			if string(beforeJSON) != string(afterJSON) {
				t.Fatalf("settings changed after rejected write: before=%s after=%s", beforeJSON, afterJSON)
			}
		})
	}
}

func TestPluginConfigPutExpectedRevisionConflict(t *testing.T) {
	settings := seedDemoPatchSettings()
	server, client := newDemoPatchServer(t, settings)
	target := baseURL(server) + "/api/plugins/demo/config"

	first := doRequest(t, client, http.MethodPut, target, map[string]any{
		"group_patches":     map[string]any{"10": map[string]any{"level": 5}},
		"expected_revision": 1,
	}, bearer())
	if first.status != http.StatusOK {
		t.Fatalf("first save = %d body = %s", first.status, first.body)
	}
	stale := doRequest(t, client, http.MethodPut, target, map[string]any{
		"group_patches":     map[string]any{"20": map[string]any{"level": 6}},
		"expected_revision": 1,
	}, bearer())
	if stale.status != http.StatusConflict {
		t.Fatalf("stale save status = %d body = %s, want 409", stale.status, stale.body)
	}
	if code := errorCodeOf(stale); code != "revision_conflict" {
		t.Fatalf("stale save error code = %q, want revision_conflict", code)
	}
	layers, _ := settings.Layers("demo")
	if settings.Revision() != 2 || layers.Groups["10"]["level"] != int64(5) {
		t.Fatalf("stale save changed persisted state: revision=%d groups=%#v", settings.Revision(), layers.Groups)
	}
	if _, exists := layers.Groups["20"]; exists {
		t.Fatalf("stale save wrote selector 20: %#v", layers.Groups)
	}

	// Two concurrent writers carrying the same expected_revision: exactly one
	// may win, the other must receive 409 revision_conflict.
	start := make(chan struct{})
	results := make(chan concurrentPutResult, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	bodies := []string{
		fmt.Sprintf(`{"group_patches":{"10":{"level":7}},"expected_revision":%d}`, settings.Revision()),
		fmt.Sprintf(`{"group_patches":{"20":{"level":8}},"expected_revision":%d}`, settings.Revision()),
	}
	for _, body := range bodies {
		body := body
		go func() {
			defer wg.Done()
			<-start
			results <- putConfig(client, target, body)
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	okCount, conflictCount := 0, 0
	for result := range results {
		switch result.status {
		case http.StatusOK:
			okCount++
		case http.StatusConflict:
			conflictCount++
			if !strings.Contains(result.body, "revision_conflict") {
				t.Fatalf("409 body missing revision_conflict: %s", result.body)
			}
		default:
			t.Fatalf("unexpected concurrent status = %d body = %s", result.status, result.body)
		}
	}
	if okCount != 1 || conflictCount != 1 {
		t.Fatalf("concurrent same-revision results: ok=%d conflict=%d, want 1/1", okCount, conflictCount)
	}
	layers, _ = settings.Layers("demo")
	if settings.Revision() != 3 {
		t.Fatalf("revision = %d, want 3 after one concurrent win", settings.Revision())
	}
	has10 := layers.Groups["10"] != nil && layers.Groups["10"]["level"] == int64(7)
	has20 := layers.Groups["20"] != nil && layers.Groups["20"]["level"] == int64(8)
	if has10 == has20 {
		t.Fatalf("exactly one concurrent winner must persist: groups=%#v", layers.Groups)
	}
}

func TestPluginConfigPutConcurrentGroupPatchesKeepBothSelectors(t *testing.T) {
	settings := newFakeSettings()
	settings.revision = 1
	settings.layers["demo"] = pluginconfig.Layers{
		Defaults: map[string]any{"enabled": true},
		User:     map[string]any{"mode": "a"},
		Groups: map[string]map[string]any{
			"30": {"enabled": false},
		},
	}
	server, client := newDemoPatchServer(t, settings)
	target := baseURL(server) + "/api/plugins/demo/config"

	for round := 1; round <= 5; round++ {
		start := make(chan struct{})
		results := make(chan concurrentPutResult, 2)
		var wg sync.WaitGroup
		wg.Add(2)
		bodies := []string{
			fmt.Sprintf(`{"group_patches":{"10":{"enabled":%t}}}`, round%2 == 0),
			fmt.Sprintf(`{"group_patches":{"20":{"enabled":%t}}}`, round%2 == 1),
		}
		for _, body := range bodies {
			body := body
			go func() {
				defer wg.Done()
				<-start
				results <- putConfig(client, target, body)
			}()
		}
		close(start)
		wg.Wait()
		close(results)
		for result := range results {
			if result.status != http.StatusOK {
				t.Fatalf("round %d: concurrent group_patches status=%d body=%s", round, result.status, result.body)
			}
		}
		layers, ok := settings.Layers("demo")
		if !ok {
			t.Fatalf("round %d: demo layers missing", round)
		}
		if value, ok := layers.Groups["10"]["enabled"].(bool); !ok || value != (round%2 == 0) {
			t.Fatalf("round %d: selector 10 lost: %#v", round, layers.Groups)
		}
		if value, ok := layers.Groups["20"]["enabled"].(bool); !ok || value != (round%2 == 1) {
			t.Fatalf("round %d: selector 20 lost: %#v", round, layers.Groups)
		}
		if value, ok := layers.Groups["30"]["enabled"].(bool); !ok || value != false {
			t.Fatalf("round %d: untouched selector 30 lost: %#v", round, layers.Groups)
		}
		if layers.Defaults["enabled"] != true || layers.User["mode"] != "a" {
			t.Fatalf("round %d: defaults/user lost: %#v %#v", round, layers.Defaults, layers.User)
		}
	}
}

type splitSnapshotSettings struct {
	*fakeSettings
	layersCalls int
}

// Layers intentionally mutates the stored state after reading, simulating a
// concurrent Replace landing between separate Layers() and Revision() calls.
func (s *splitSnapshotSettings) Layers(pluginID string) (pluginconfig.Layers, bool) {
	s.layersCalls++
	layers, ok := s.fakeSettings.Layers(pluginID)
	s.fakeSettings.mu.Lock()
	s.fakeSettings.revision++
	s.fakeSettings.layers[pluginID] = pluginconfig.Layers{Defaults: map[string]any{"enabled": true, "level": int64(9)}}
	s.fakeSettings.mu.Unlock()
	return layers, ok
}

func TestPluginConfigGetReadsLayersAndRevisionFromSameSnapshot(t *testing.T) {
	t.Run("single-request-snapshot", func(t *testing.T) {
		base := seedDemoPatchSettings()
		settings := &splitSnapshotSettings{fakeSettings: base}
		server, client := newDemoPatchServer(t, settings)
		result := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/plugins/demo/config", nil, bearer())
		if result.status != http.StatusOK {
			t.Fatalf("GET status = %d body = %s", result.status, result.body)
		}
		if settings.layersCalls != 0 {
			t.Fatalf("GET called legacy separate Layers() %d times; want LayersWithRevision only", settings.layersCalls)
		}
		revision := uint64(result.decoded["revision"].(float64))
		layers := result.decoded["layers"].(map[string]any)
		defaults := layers["defaults"].(map[string]any)
		if revision != 1 {
			t.Fatalf("revision = %d, want 1", revision)
		}
		if level, ok := defaults["level"].(float64); !ok || level != 1 {
			t.Fatalf("defaults = %#v, want level=1 from the same snapshot as revision 1", defaults)
		}
	})

	t.Run("concurrent-put-and-get", func(t *testing.T) {
		settings := newFakeSettings()
		settings.revision = 1
		settings.layers["demo"] = pluginconfig.Layers{Defaults: map[string]any{"enabled": true, "level": int64(0)}}
		server, client := newDemoPatchServer(t, settings)
		target := baseURL(server) + "/api/plugins/demo/config"

		initial := doRequest(t, client, http.MethodGet, target, nil, bearer())
		if initial.status != http.StatusOK {
			t.Fatalf("initial GET status = %d body = %s", initial.status, initial.body)
		}
		done := make(chan struct{})
		writerResults := make(chan concurrentPutResult, 10)
		go func() {
			defer close(done)
			for round := 1; round <= 10; round++ {
				body := fmt.Sprintf(`{"defaults":{"enabled":true,"level":%d}}`, round)
				writerResults <- putConfig(client, target, body)
			}
		}()
		observed := 0
		for {
			select {
			case <-done:
				close(writerResults)
				for result := range writerResults {
					if result.status != http.StatusOK {
						t.Fatalf("writer PUT failed: status=%d body=%s", result.status, result.body)
					}
				}
				if observed == 0 {
					t.Fatal("no GET observed during concurrent writes")
				}
				return
			default:
			}
			result := doRequest(t, client, http.MethodGet, target, nil, bearer())
			if result.status != http.StatusOK {
				t.Fatalf("GET status = %d body = %s", result.status, result.body)
			}
			revision := uint64(result.decoded["revision"].(float64))
			layers := result.decoded["layers"].(map[string]any)
			defaults, _ := layers["defaults"].(map[string]any)
			if level, ok := defaults["level"].(float64); ok {
				if int(level) != int(revision)-1 {
					t.Fatalf("GET paired layers level=%v with revision=%d (different snapshots)", level, revision)
				}
			}
			observed++
			time.Sleep(time.Millisecond)
		}
	})
}
