package control

// api_concurrency_test.go pins same-plugin save atomicity: two PUTs for the
// same plugin that touch different layers must both survive, because the
// handler merges inside SettingsService.UpdateLayers instead of reading layers
// outside the settings write lock.

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
)

type concurrentPutResult struct {
	status int
	body   string
}

// putConfig does not touch *testing.T so it is safe to call from goroutines.
func putConfig(client *http.Client, target, body string) concurrentPutResult {
	request, err := http.NewRequest(http.MethodPut, target, strings.NewReader(body))
	if err != nil {
		return concurrentPutResult{body: err.Error()}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+testControlToken)
	response, err := client.Do(request)
	if err != nil {
		return concurrentPutResult{body: err.Error()}
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	return concurrentPutResult{status: response.StatusCode, body: string(data)}
}

func TestPluginConfigPutConcurrentSamePluginKeepsBothLayers(t *testing.T) {
	catalog := newFakeCatalog()
	catalog.infos = []PluginInfo{{ID: "demo", Running: true}}
	catalog.schemas["demo"] = boolSchema()
	settings := newFakeSettings()
	settings.layers["demo"] = pluginconfig.Layers{
		Defaults: map[string]any{"enabled": true, "token": "real-secret"},
	}
	server := startTestServer(t, Options{Plugins: catalog, Settings: settings})
	target := baseURL(server) + "/api/plugins/demo/config"
	client := &http.Client{Timeout: 5 * time.Second}

	for round := 1; round <= 10; round++ {
		defaultsBody := fmt.Sprintf(`{"defaults":{"level":%d}}`, round)
		groupEnabled := round%2 == 0
		groupsBody := fmt.Sprintf(`{"groups":{"10":{"enabled":%t}}}`, groupEnabled)

		start := make(chan struct{})
		results := make(chan concurrentPutResult, 2)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			results <- putConfig(client, target, defaultsBody)
		}()
		go func() {
			defer wg.Done()
			<-start
			results <- putConfig(client, target, groupsBody)
		}()
		close(start)
		wg.Wait()
		close(results)
		for result := range results {
			if result.status != http.StatusOK {
				t.Fatalf("round %d: save status = %d body = %s", round, result.status, result.body)
			}
		}

		layers, ok := settings.Layers("demo")
		if !ok {
			t.Fatalf("round %d: demo layers missing", round)
		}
		if value, ok := layers.Defaults["level"].(int64); !ok || value != int64(round) {
			t.Fatalf("round %d: defaults update lost: %#v", round, layers.Defaults)
		}
		if value, ok := layers.Groups["10"]["enabled"].(bool); !ok || value != groupEnabled {
			t.Fatalf("round %d: groups update lost: %#v", round, layers.Groups)
		}
		if layers.Defaults["token"] != "real-secret" {
			t.Fatalf("round %d: stored secret overwritten: %#v", round, layers.Defaults)
		}
	}
}
