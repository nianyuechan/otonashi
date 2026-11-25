package logier

// customapi_perf_test.go isolates the per-message cost of the operator-defined
// image command slice. It exists to answer one question with numbers instead of
// intuition: what does an ordinary message that does NOT hit a configured
// literal pay for the settings parse?
//
// The rows deliberately separate three layers:
//
//   - ConfigView: pluginconfig.Snapshot.View, the map copy the dispatcher builds
//     for every plugin before the handler runs. Cache work inside the plugin
//     cannot remove this cost.
//   - Parse: readCustomAPISettings, including the two ConfigView.Get copies.
//   - Match: the literal scan over an already parsed list.
//
// Handle rows then add the handler's own fixed work (enabled/provider resolution
// and message text) on top. The hit/reserved/directory rows keep the provider and
// reply work visible instead of hiding it in one aggregate number.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	customAPIBenchAccount = int64(10)
	customAPIBenchGroup   = int64(100)
	customAPIBenchMiss    = "今天天气怎么样"
	customAPIBenchHit     = "#基准01"
)

var (
	customAPIBenchSettingsSink customAPISettings
	customAPIBenchResultSink   sdk.Result
	customAPIBenchCommandSink  CustomAPICommand
	customAPIBenchBoolSink     bool
	customAPIBenchViewSink     sdk.ConfigView
)

// customAPIBenchCommands builds the same shape the ordinary YAML produces: an
// array of command/category objects, all with a servable category.
func customAPIBenchCommands(count int) []any {
	commands := make([]any, 0, count)
	for index := 0; index < count; index++ {
		commands = append(commands, map[string]any{
			"command":  fmt.Sprintf("#基准%02d", index),
			"category": "猫图",
		})
	}
	return commands
}

type customAPIBenchScenario struct {
	name   string
	layers pluginconfig.Layers
}

func customAPIBenchScenarios() []customAPIBenchScenario {
	disabledCommands := customAPIBenchCommands(customAPIMaxCommands)
	return []customAPIBenchScenario{
		{
			name:   "unconfigured",
			layers: pluginconfig.Layers{},
		},
		{
			name: "disabled",
			layers: pluginconfig.Layers{Defaults: map[string]any{
				"enabled":  false,
				"commands": disabledCommands,
			}},
		},
		{
			name: "one",
			layers: pluginconfig.Layers{Defaults: map[string]any{
				"enabled":  true,
				"commands": customAPIBenchCommands(1),
			}},
		},
		{
			name: "32",
			layers: pluginconfig.Layers{Defaults: map[string]any{
				"enabled":  true,
				"commands": customAPIBenchCommands(customAPIMaxCommands),
			}},
		},
	}
}

func customAPIBenchRegistry(tb testing.TB, scenario customAPIBenchScenario) *pluginconfig.Registry {
	tb.Helper()
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		CustomAPIPluginID: scenario.layers,
	})
	if err != nil {
		tb.Fatalf("%s registry: %v", scenario.name, err)
	}
	return registry
}

func customAPIBenchView(tb testing.TB, registry *pluginconfig.Registry) sdk.ConfigView {
	tb.Helper()
	return registry.Snapshot().View(CustomAPIPluginID, customAPIBenchAccount, customAPIBenchGroup)
}

type customAPIBenchSender struct{}

func (customAPIBenchSender) SendMessage(context.Context, sdk.Outgoing) (sdk.SendResult, error) {
	return sdk.SendResult{MessageID: 1}, nil
}

func (customAPIBenchSender) DeleteMessage(context.Context, int64) error { return nil }

type customAPIBenchProvider struct {
	segment sdk.Segment
	calls   int
}

func (p *customAPIBenchProvider) Emoji(context.Context, string) (sdk.Segment, error) {
	p.calls++
	return p.segment, nil
}

func (p *customAPIBenchProvider) EmojiCategories() []string { return []string{"猫图"} }

func customAPIBenchContext(text string, view sdk.ConfigView) *sdk.Context {
	return &sdk.Context{
		Event: &sdk.Event{
			PostType: "message", MessageType: "group",
			SelfID: customAPIBenchAccount, UserID: 20, GroupID: customAPIBenchGroup,
			Message: []sdk.Segment{sdk.Text(text)},
		},
		Runtime: sdk.RuntimeContext{
			AccountID: customAPIBenchAccount, UserID: 20,
			GroupID: customAPIBenchGroup, MessageType: "group",
		},
		Sender: customAPIBenchSender{},
		Config: view,
	}
}

// customAPIBenchSegment is a real inline PNG, not just a file signature: the
// hit row must exercise the same image validation and reply path as a
// production provider instead of a downgrade text caused by a fake payload.
func customAPIBenchSegment() sdk.Segment {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			img.Set(x, y, color.RGBA{R: 200, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		panic(err)
	}
	return sdk.ImagePNG(buffer.Bytes())
}

// BenchmarkCustomAPIConfigView measures the dispatcher-side view construction:
// one Snapshot load, one map allocation and a copy of the plugin's field set.
func BenchmarkCustomAPIConfigView(b *testing.B) {
	for _, scenario := range customAPIBenchScenarios() {
		scenario := scenario
		registry := customAPIBenchRegistry(b, scenario)
		b.Run(scenario.name, func(b *testing.B) {
			b.ReportAllocs()
			for index := 0; index < b.N; index++ {
				customAPIBenchViewSink = registry.Snapshot().View(CustomAPIPluginID, customAPIBenchAccount, customAPIBenchGroup)
			}
		})
	}
}

// BenchmarkCustomAPIParse measures the plugin's own parse, including the two
// ConfigView.Get copies. It is the layer a settings cache can remove.
func BenchmarkCustomAPIParse(b *testing.B) {
	for _, scenario := range customAPIBenchScenarios() {
		scenario := scenario
		registry := customAPIBenchRegistry(b, scenario)
		view := customAPIBenchView(b, registry)
		b.Run(scenario.name, func(b *testing.B) {
			b.ReportAllocs()
			for index := 0; index < b.N; index++ {
				customAPIBenchSettingsSink = readCustomAPISettings(view)
			}
		})
	}
}

// BenchmarkCustomAPIMatch measures the literal scan alone: no JSON, no Get.
func BenchmarkCustomAPIMatch(b *testing.B) {
	for _, scenario := range customAPIBenchScenarios() {
		if scenario.name == "unconfigured" || scenario.name == "disabled" {
			continue
		}
		scenario := scenario
		registry := customAPIBenchRegistry(b, scenario)
		view := customAPIBenchView(b, registry)
		settings := readCustomAPISettings(view)
		for _, text := range []string{"miss", "hit"} {
			text := text
			value := customAPIBenchMiss
			if text == "hit" {
				value = customAPIBenchHit
			}
			b.Run(scenario.name+"/"+text, func(b *testing.B) {
				b.ReportAllocs()
				for index := 0; index < b.N; index++ {
					customAPIBenchCommandSink, customAPIBenchBoolSink = settings.lookup(value)
				}
			})
		}
	}
}

// BenchmarkCustomAPIHandleMiss is the ordinary-chat path: enabled, non-empty
// text, no literal match. The provider must never be called.
func BenchmarkCustomAPIHandleMiss(b *testing.B) {
	for _, scenario := range customAPIBenchScenarios() {
		scenario := scenario
		registry := customAPIBenchRegistry(b, scenario)
		view := customAPIBenchView(b, registry)
		provider := &customAPIBenchProvider{segment: customAPIBenchSegment()}
		plugin := NewCustomAPI(CustomAPIOptions{Emoji: provider}).(*customAPIPlugin)
		ctx := customAPIBenchContext(customAPIBenchMiss, view)
		b.Run(scenario.name, func(b *testing.B) {
			b.ReportAllocs()
			for index := 0; index < b.N; index++ {
				customAPIBenchResultSink, _ = plugin.handle(context.Background(), ctx)
			}
			if provider.calls != 0 {
				b.Fatalf("ordinary message called the provider %d times", provider.calls)
			}
		})
	}
}

// BenchmarkCustomAPISettingsHit32 isolates the warmed settings layer: the
// handler's two ConfigView.Get copies, the byte-identical check and the LRU
// lookup. It is the allocation number the cache itself owns; the separate
// HandleHit32 row keeps the image validation and reply visible.
func BenchmarkCustomAPISettingsHit32(b *testing.B) {
	scenario := customAPIBenchScenarios()[3]
	registry := customAPIBenchRegistry(b, scenario)
	view := customAPIBenchView(b, registry)
	plugin := NewCustomAPI(CustomAPIOptions{}).(*customAPIPlugin)
	ctx := customAPIBenchContext(customAPIBenchHit, view)
	if warm := plugin.settingsFor(ctx); len(warm.commands) != customAPIMaxCommands {
		b.Fatalf("warm settings commands = %d", len(warm.commands))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		customAPIBenchSettingsSink = plugin.settingsFor(ctx)
	}
}

// BenchmarkCustomAPIHandleHit32 measures a real configured literal on the
// largest legal list: settings reuse, match, provider segment validation and
// one reply.
func BenchmarkCustomAPIHandleHit32(b *testing.B) {
	scenario := customAPIBenchScenarios()[3]
	registry := customAPIBenchRegistry(b, scenario)
	view := customAPIBenchView(b, registry)
	plugin := NewCustomAPI(CustomAPIOptions{
		Emoji: &customAPIBenchProvider{segment: customAPIBenchSegment()},
	}).(*customAPIPlugin)
	ctx := customAPIBenchContext(customAPIBenchHit, view)
	b.ReportAllocs()
	for index := 0; index < b.N; index++ {
		customAPIBenchResultSink, _ = plugin.handle(context.Background(), ctx)
	}
}

// BenchmarkCustomAPIHandleReserved32 measures the duplicate-name yield: the
// literal matches, the reservation check owns it, and the slice answers nothing.
func BenchmarkCustomAPIHandleReserved32(b *testing.B) {
	scenario := customAPIBenchScenarios()[3]
	registry := customAPIBenchRegistry(b, scenario)
	view := customAPIBenchView(b, registry)
	reserved := true
	provider := &customAPIBenchProvider{segment: customAPIBenchSegment()}
	plugin := NewCustomAPI(CustomAPIOptions{
		Emoji:    provider,
		Reserved: func(string) bool { return reserved },
	}).(*customAPIPlugin)
	ctx := customAPIBenchContext(customAPIBenchHit, view)
	b.ReportAllocs()
	for index := 0; index < b.N; index++ {
		customAPIBenchResultSink, _ = plugin.handle(context.Background(), ctx)
	}
	if provider.calls != 0 {
		b.Fatalf("reserved literal called the provider %d times", provider.calls)
	}
}

// BenchmarkCustomAPIHandleDirectory32 measures the bounded directory reply on
// the largest legal list.
func BenchmarkCustomAPIHandleDirectory32(b *testing.B) {
	scenario := customAPIBenchScenarios()[3]
	registry := customAPIBenchRegistry(b, scenario)
	view := customAPIBenchView(b, registry)
	plugin := NewCustomAPI(CustomAPIOptions{
		Emoji: &customAPIBenchProvider{segment: customAPIBenchSegment()},
	}).(*customAPIPlugin)
	ctx := customAPIBenchContext(CustomAPIDirectoryCommand, view)
	b.ReportAllocs()
	for index := 0; index < b.N; index++ {
		customAPIBenchResultSink, _ = plugin.handle(context.Background(), ctx)
	}
}

// BenchmarkCustomAPIReadSettingsJSON is a control row: the same decode helper
// against an already-materialized byte slice, so the JSON token cost is visible
// without the ConfigView.Get copies.
func BenchmarkCustomAPIReadSettingsJSON(b *testing.B) {
	raw, err := json.Marshal(customAPIBenchCommands(customAPIMaxCommands))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for index := 0; index < b.N; index++ {
		commands, err := decodeCustomAPICommands(raw)
		if err != nil {
			b.Fatal(err)
		}
		customAPIBenchSettingsSink = customAPISettings{enabled: true, valid: true, commands: commands}
	}
}
