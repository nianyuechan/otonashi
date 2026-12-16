package logier

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestCustomAPIDescriptorKeepsTheLegacyLatePriority(t *testing.T) {
	descriptor := NewCustomAPI(CustomAPIOptions{}).Descriptor()
	if descriptor.ID != CustomAPIPluginID || descriptor.Version != CustomAPIVersion {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	if descriptor.Priority != 5000 {
		t.Fatalf("priority = %d, want the legacy 5000", descriptor.Priority)
	}
	if len(descriptor.Events) != 1 || descriptor.Events[0] != "message" {
		t.Fatalf("events = %v, want exactly message", descriptor.Events)
	}
	if len(descriptor.Capabilities) != 1 || descriptor.Capabilities[0] != sdk.CapabilityMessages {
		t.Fatalf("capabilities = %v, want messages only", descriptor.Capabilities)
	}
}

func TestCustomAPIRegistrationFailsWithoutTheMessagesCapability(t *testing.T) {
	manager := pluginmanager.NewWithOptions(suanGuaNoopSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{
		Policy: sdk.Policy{AllowedCapabilities: []sdk.Capability{sdk.CapabilityStorage}},
	})
	err := manager.Register(NewCustomAPI(CustomAPIOptions{}))
	if err == nil {
		t.Fatal("registration succeeded without the messages capability")
	}
	if !strings.Contains(err.Error(), CustomAPIPluginID) || !strings.Contains(err.Error(), string(sdk.CapabilityMessages)) {
		t.Fatalf("rejection error = %v", err)
	}
}

// TestCustomAPIExactLiteralMatching is the handler contract: only the complete
// configured text matches. Case, prefixes, suffixes and regex metacharacters
// behave as plain characters.
func TestCustomAPIExactLiteralMatching(t *testing.T) {
	view := commandsView(`[
	  {"command": "#今日猫图", "category": "猫图"},
	  {"command": "看看小狗", "category": "狗图"},
	  {"command": "a.b", "category": "点号"},
	  {"command": "A+B", "category": "加号"}
	]`)
	provider := &customAPITestProvider{segments: map[string]sdk.Segment{
		"猫图": sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, color.RGBA{R: 200, A: 255})),
		"狗图": sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, color.RGBA{G: 200, A: 255})),
		"点号": sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, color.RGBA{B: 200, A: 255})),
		"加号": sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, color.RGBA{R: 10, G: 10, B: 10, A: 255})),
	}}
	plugin := NewCustomAPI(CustomAPIOptions{Emoji: provider}).(*customAPIPlugin)

	hit := func(text string) bool {
		provider.mu.Lock()
		before := provider.calls
		provider.mu.Unlock()
		sender := &fortuneReplyCapture{}
		result, err := plugin.handle(context.Background(), customAPIContext(text, view, sender))
		if err != nil {
			t.Fatalf("handle(%q) error = %v", text, err)
		}
		provider.mu.Lock()
		after := provider.calls
		provider.mu.Unlock()
		if result == sdk.Next && after != before {
			t.Fatalf("handle(%q) returned Next after calling the provider", text)
		}
		return result == sdk.Stop
	}

	// Leading/trailing whitespace is normalised before matching (a tapped
	// @mention leaves one), so the padded forms are positive cases now.
	for _, text := range []string{"#今日猫图", "看看小狗", "a.b", "A+B", "#今日猫图 ", " #今日猫图", "#今日猫图\n"} {
		if !hit(text) {
			t.Fatalf("configured literal %q did not match", text)
		}
	}
	// Case, prefixes, suffixes, extra body and regex interpretation must all
	// miss: a.b is not "axb", A+B is not a repetition of A.
	for _, text := range []string{
		"请发#今日猫图", "#今日猫图吧", "看看小狗！",
		"看看小狗 谢谢", "axb", "aXb", "AAB", "a.bc", "",
	} {
		if hit(text) {
			t.Fatalf("near miss %q matched a configured literal", text)
		}
	}
}

func TestCustomAPICommandListBoundariesInvalidateTheWholeList(t *testing.T) {
	reserved := CustomAPIDirectoryCommand
	long := strings.Repeat("长", customAPIMaxFieldRunes)
	tooLong := strings.Repeat("长", customAPIMaxFieldRunes+1)
	many := make([]string, 0, customAPIMaxCommands+1)
	for index := 0; index <= customAPIMaxCommands; index++ {
		many = append(many, fmt.Sprintf(`{"command":"#c%d","category":"c"}`, index))
	}
	huge := make([]string, 0, 8)
	for index := 0; index < 8; index++ {
		huge = append(huge, fmt.Sprintf(`{"command":"%s%d","category":"c"}`, strings.Repeat("x", 5000), index))
	}

	valid := map[string]string{
		"empty array clears":   `[]`,
		"longest legal fields": fmt.Sprintf(`[{"command":%q,"category":%q}]`, long, long),
		"metacharacters":       `[{"command":"^#a|b$","category":"c"}]`,
		"punctuation":          `[{"command":"「看图」？","category":"猫.图"}]`,
		"exactly 32 entries":   "[" + strings.Join(many[:customAPIMaxCommands], ",") + "]",
	}
	invalid := map[string]string{
		"null":                     `null`,
		"object instead of array":  `{"command":"#a","category":"c"}`,
		"string instead of array":  `"#a"`,
		"number instead of array":  `1`,
		"entry is not an object":   `["#a"]`,
		"unknown field":            `[{"command":"#a","category":"c","source":"https://example.com/a.png"}]`,
		"missing command":          `[{"category":"c"}]`,
		"missing category":         `[{"command":"#a"}]`,
		"duplicate field":          `[{"command":"#a","command":"#b","category":"c"}]`,
		"duplicate category field": `[{"command":"#a","category":"c","category":"d"}]`,
		"numeric command":          `[{"command":1,"category":"c"}]`,
		"numeric category":         `[{"command":"#a","category":2}]`,
		"null command":             `[{"command":null,"category":"c"}]`,
		"array category":           `[{"command":"#a","category":["c"]}]`,
		"empty command":            `[{"command":"","category":"c"}]`,
		"empty category":           `[{"command":"#a","category":""}]`,
		"padded command":           `[{"command":" #a","category":"c"}]`,
		"padded category":          `[{"command":"#a","category":"c "}]`,
		"newline in command":       `[{"command":"#a\nb","category":"c"}]`,
		"tab in category":          `[{"command":"#a","category":"c\td"}]`,
		"command too long":         fmt.Sprintf(`[{"command":%q,"category":"c"}]`, tooLong),
		"category too long":        fmt.Sprintf(`[{"command":"#a","category":%q}]`, tooLong),
		"duplicate command":        `[{"command":"#a","category":"c"},{"command":"#a","category":"d"}]`,
		"reserved directory":       fmt.Sprintf(`[{"command":%q,"category":"c"}]`, reserved),
		"reserved with duplicate":  fmt.Sprintf(`[{"command":"#a","category":"c"},{"command":%q,"category":"c"}]`, reserved),
		"33 entries":               "[" + strings.Join(many, ",") + "]",
		"document above 32 KiB":    "[" + strings.Join(huge, ",") + "]",
		"trailing value":           `[{"command":"#a","category":"c"}] null`,
		"trailing garbage":         `[{"command":"#a","category":"c"}]x`,
		"unclosed array":           `[{"command":"#a","category":"c"}`,
		"unclosed object":          `[{"command":"#a","category":"c"`,
		"empty document":           ``,
	}

	for name, document := range valid {
		settings := readCustomAPISettings(rawCommandView(document))
		if !settings.enabled || !settings.valid {
			t.Fatalf("%s: settings = %+v, want a valid list", name, settings)
		}
		if name != "empty array clears" && len(settings.commands) == 0 {
			t.Fatalf("%s: parsed no commands", name)
		}
	}
	for name, document := range invalid {
		settings := readCustomAPISettings(rawCommandView(document))
		if settings.valid || len(settings.commands) != 0 {
			t.Fatalf("%s: settings = %+v, want the whole list rejected", name, settings)
		}
		if _, ok := settings.lookup("#a"); ok {
			t.Fatalf("%s: an invalid list still matched a command", name)
		}
	}

	// Missing commands keeps the documented default (no commands, still valid);
	// enabled parsing follows the same fallback as the other slices.
	defaults := readCustomAPISettings(nil)
	if !defaults.enabled || !defaults.valid || len(defaults.commands) != 0 {
		t.Fatalf("nil view = %+v, want enabled with no commands", defaults)
	}
	if settings := readCustomAPISettings(&rawConfigView{values: map[string]json.RawMessage{}}); !settings.valid || len(settings.commands) != 0 {
		t.Fatalf("missing commands = %+v", settings)
	}
	for document, want := range map[string]bool{
		`false`: false,
		`true`:  true,
		`"no"`:  true,  // malformed values keep the documented enabled default
		`null`:  false, // JSON null leaves the bool at its zero value, i.e. disabled
		`{}`:    true,
	} {
		settings := readCustomAPISettings(&rawConfigView{values: map[string]json.RawMessage{
			"enabled":  json.RawMessage(document),
			"commands": json.RawMessage(`[]`),
		}})
		if settings.enabled != want {
			t.Fatalf("enabled %s = %v, want %v", document, settings.enabled, want)
		}
	}
}

func TestCustomAPILayeredCommandsReplaceTheWholeField(t *testing.T) {
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		CustomAPIPluginID: {
			Defaults: map[string]any{
				"enabled": true,
				"commands": []any{
					map[string]any{"command": "#默认猫", "category": "猫图"},
					map[string]any{"command": "#默认狗", "category": "狗图"},
				},
			},
			Groups: map[string]map[string]any{
				"100": {"commands": []any{map[string]any{"command": "#群一百鸟", "category": "鸟图"}}},
				"200": {"commands": []any{}},
				"300": {"enabled": false},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	commands := func(accountID, groupID int64) []string {
		settings := readCustomAPISettings(registry.Snapshot().View(CustomAPIPluginID, accountID, groupID))
		names := make([]string, 0, len(settings.commands))
		for _, entry := range settings.commands {
			names = append(names, entry.Command)
		}
		return names
	}
	enabled := func(accountID, groupID int64) bool {
		return readCustomAPISettings(registry.Snapshot().View(CustomAPIPluginID, accountID, groupID)).enabled
	}

	// A group override replaces the whole array: the defaults are gone, not
	// merged.
	if got := commands(10, 100); len(got) != 1 || got[0] != "#群一百鸟" {
		t.Fatalf("group 100 commands = %v, want only the override", got)
	}
	// An empty array override explicitly clears the scene.
	if got := commands(10, 200); len(got) != 0 {
		t.Fatalf("group 200 commands = %v, want an explicit clear", got)
	}
	// Another group falls back to the base defaults.
	if got := commands(10, 400); len(got) != 2 || got[0] != "#默认猫" || got[1] != "#默认狗" {
		t.Fatalf("group 400 commands = %v, want the defaults", got)
	}
	// Private chat only sees defaults + user, never group layers.
	if got := commands(10, 0); len(got) != 2 {
		t.Fatalf("private commands = %v, want the defaults", got)
	}
	if !enabled(10, 100) || !enabled(10, 400) {
		t.Fatal("groups without an enabled override must stay enabled")
	}
	if enabled(10, 300) {
		t.Fatal("a disabled group layer was ignored")
	}
}

// TestCustomAPIInvalidConfigurationNeverCallsTheProvider proves an invalid list
// stays inert: no provider call, no reply, and the message falls through.
func TestCustomAPIInvalidConfigurationNeverCallsTheProvider(t *testing.T) {
	provider := &customAPITestProvider{}
	plugin := NewCustomAPI(CustomAPIOptions{Emoji: provider}).(*customAPIPlugin)
	sender := &fortuneReplyCapture{}
	view := commandsView(`[{"command":"#今日猫图","category":"猫图","url":"https://example.com/a.png"}]`)

	result, err := plugin.handle(context.Background(), customAPIContext("#今日猫图", view, sender))
	if err != nil {
		t.Fatalf("handle error = %v", err)
	}
	if result != sdk.Next {
		t.Fatalf("result = %v, want Next for an invalid list", result)
	}
	if calls := provider.callCount(); calls != 0 {
		t.Fatalf("provider calls = %d, want 0", calls)
	}
	if len(sender.outgoing) != 0 {
		t.Fatalf("invalid configuration produced a reply: %+v", sender.outgoing)
	}
	// An unrelated message is never swallowed either.
	result, err = plugin.handle(context.Background(), customAPIContext("今天天气怎么样", view, sender))
	if err != nil || result != sdk.Next {
		t.Fatalf("unrelated message result = %v, err = %v", result, err)
	}
	if len(sender.outgoing) != 0 {
		t.Fatal("unrelated message produced a reply")
	}
}

// TestCustomAPIProviderByteFidelity proves PNG, JPEG and animated GIF bytes
// reach the protocol unchanged through the shared inline-image boundary.
func TestCustomAPIProviderByteFidelity(t *testing.T) {
	root := t.TempDir()
	pngBytes := emojiLibraryPNG(t, 3, 2, color.RGBA{R: 12, G: 200, B: 90, A: 255})
	jpegBytes := emojiLibraryJPEG(t, 4, 4, color.RGBA{B: 180, A: 255})
	gifBytes := emojiLibraryGIF(t, 2)
	writeEmojiLibraryFile(t, root, "images/cat.png", pngBytes)
	writeEmojiLibraryFile(t, root, "images/dog.jpg", jpegBytes)
	writeEmojiLibraryFile(t, root, "images/bird.gif", gifBytes)
	writeEmojiLibraryManifest(t, root, `{
	  "version": 1,
	  "categories": {
	    "猫图": ["images/cat.png"],
	    "狗图": ["images/dog.jpg"],
	    "鸟图": ["images/bird.gif"]
	  }
	}`)
	library := mustLoadEmojiLibrary(t, root, func(int) int { return 0 })
	plugin := NewCustomAPI(CustomAPIOptions{Emoji: library}).(*customAPIPlugin)
	view := commandsView(`[
	  {"command":"#今日猫图","category":"猫图"},
	  {"command":"#今日狗图","category":"狗图"},
	  {"command":"#今日鸟图","category":"鸟图"}
	]`)

	cases := []struct {
		command string
		bytes   []byte
	}{{"#今日猫图", pngBytes}, {"#今日狗图", jpegBytes}, {"#今日鸟图", gifBytes}}
	for _, c := range cases {
		sender := &fortuneReplyCapture{}
		result, err := plugin.handle(context.Background(), customAPIContext(c.command, view, sender))
		if err != nil {
			t.Fatalf("%s handle error = %v", c.command, err)
		}
		if result != sdk.Stop {
			t.Fatalf("%s result = %v, want Stop", c.command, result)
		}
		if len(sender.outgoing) != 1 {
			t.Fatalf("%s sent %d messages, want exactly one", c.command, len(sender.outgoing))
		}
		segment := sender.outgoing[0].Message[len(sender.outgoing[0].Message)-1]
		if segment.Type != "image" {
			t.Fatalf("%s replied with %+v, want an image", c.command, segment)
		}
		if len(segment.Data) != 1 {
			t.Fatalf("%s image segment carries extra fields: %+v", c.command, segment.Data)
		}
		got := customAPITestSegmentBytes(t, segment)
		if !bytes.Equal(got, c.bytes) {
			t.Fatalf("%s bytes changed: got %d, want %d", c.command, len(got), len(c.bytes))
		}
	}
}

// TestCustomAPIRejectsNonInlineProviderOutput covers the shared output boundary:
// URLs, paths, data URIs, non-image segments, fake headers and truncated images
// all degrade to the fixed failure text instead of reaching the protocol.
func TestCustomAPIRejectsNonInlineProviderOutput(t *testing.T) {
	validPNG := emojiLibraryPNG(t, 2, 2, color.RGBA{R: 255, A: 255})
	cases := map[string]sdk.Segment{
		"https url":       {Type: "image", Data: map[string]any{"file": "https://example.com/a.png"}},
		"http url":        {Type: "image", Data: map[string]any{"file": "http://example.com/a.png"}},
		"local path":      {Type: "image", Data: map[string]any{"file": `F:\images\a.png`}},
		"forward slashes": {Type: "image", Data: map[string]any{"file": "images/a.png"}},
		"file url":        {Type: "image", Data: map[string]any{"file": "file:///F:/images/a.png"}},
		"data uri":        {Type: "image", Data: map[string]any{"file": "data:image/png;base64,iVBORw0KGgo="}},
		"empty payload":   {Type: "image", Data: map[string]any{"file": "base64://"}},
		"bad base64":      {Type: "image", Data: map[string]any{"file": "base64://not-base64!!"}},
		"missing file":    {Type: "image", Data: map[string]any{"url": "https://example.com/a.png"}},
		"text segment":    sdk.Text("not an image"),
		"at segment":      sdk.At(12345),
		"non-image type":  {Type: "video", Data: map[string]any{"file": "base64://" + base64.StdEncoding.EncodeToString(validPNG)}},
		"fake png header": {Type: "image", Data: map[string]any{"file": "base64://" + base64.StdEncoding.EncodeToString(validPNG[:8])}},
		"truncated png":   {Type: "image", Data: map[string]any{"file": "base64://" + base64.StdEncoding.EncodeToString(validPNG[:40])}},
		"bmp payload":     {Type: "image", Data: map[string]any{"file": "base64://" + base64.StdEncoding.EncodeToString([]byte("BM fake bmp payload"))}},
	}

	for name, segment := range cases {
		provider := &customAPITestProvider{segments: map[string]sdk.Segment{"猫图": segment}}
		plugin := NewCustomAPI(CustomAPIOptions{Emoji: provider}).(*customAPIPlugin)
		sender := &fortuneReplyCapture{}
		result, err := plugin.handle(context.Background(), customAPIContext("#今日猫图", commandsView(`[{"command":"#今日猫图","category":"猫图"}]`), sender))
		if err != nil {
			t.Fatalf("%s handle error = %v", name, err)
		}
		if result != sdk.Stop {
			t.Fatalf("%s result = %v, want Stop", name, result)
		}
		if len(sender.outgoing) != 1 {
			t.Fatalf("%s sent %d messages, want one fixed text", name, len(sender.outgoing))
		}
		if sender.outgoing[0].Message[0].Type != "text" {
			t.Fatalf("%s forwarded %+v, want the fixed failure text", name, sender.outgoing[0].Message)
		}
		if text := sender.text(); text != customAPIFailureText {
			t.Fatalf("%s text = %q, want %q", name, text, customAPIFailureText)
		}
	}
}

// TestCustomAPIDropsProviderOnlyFields proves a valid inline image with extra
// provider fields is accepted but rebuilt as a minimal segment: the extra keys
// never reach the protocol side.
func TestCustomAPIDropsProviderOnlyFields(t *testing.T) {
	pngBytes := emojiLibraryPNG(t, 2, 2, color.RGBA{R: 30, G: 60, B: 90, A: 255})
	provider := &customAPITestProvider{segments: map[string]sdk.Segment{
		"猫图": {Type: "image", Data: map[string]any{
			"file":    "base64://" + base64.StdEncoding.EncodeToString(pngBytes),
			"summary": "[图片]",
			"url":     "https://example.com/a.png",
			"subType": 1,
		}},
	}}
	plugin := NewCustomAPI(CustomAPIOptions{Emoji: provider}).(*customAPIPlugin)
	sender := &fortuneReplyCapture{}
	if _, err := plugin.handle(context.Background(), customAPIContext("#今日猫图", commandsView(`[{"command":"#今日猫图","category":"猫图"}]`), sender)); err != nil {
		t.Fatal(err)
	}
	if len(sender.outgoing) != 1 {
		t.Fatalf("sent %d messages, want one", len(sender.outgoing))
	}
	segment := sender.outgoing[0].Message[0]
	if len(segment.Data) != 1 {
		t.Fatalf("provider-only fields survived: %+v", segment.Data)
	}
	if got := customAPITestSegmentBytes(t, segment); !bytes.Equal(got, pngBytes) {
		t.Fatal("inline bytes changed")
	}
}

func TestCustomAPIMissingMaterialAndProviderFailure(t *testing.T) {
	view := commandsView(`[{"command":"#今日猫图","category":"猫图"},{"command":"#今日鸟图","category":"鸟图"}]`)

	// No provider at all: explicit no-material state, never the poke placeholder.
	plugin := NewCustomAPI(CustomAPIOptions{}).(*customAPIPlugin)
	sender := &fortuneReplyCapture{}
	if _, err := plugin.handle(context.Background(), customAPIContext("#今日猫图", view, sender)); err != nil {
		t.Fatal(err)
	}
	if text := sender.text(); text != customAPIMissingText {
		t.Fatalf("nil provider text = %q, want %q", text, customAPIMissingText)
	}
	if len(sender.outgoing) != 1 || sender.outgoing[0].Message[0].Type != "text" {
		t.Fatalf("nil provider reply = %+v, want one text segment", sender.outgoing)
	}

	// A library without the configured category is the same accurate miss.
	root := t.TempDir()
	writeEmojiLibraryFile(t, root, "images/cat.png", emojiLibraryPNG(t, 2, 2, color.RGBA{A: 255}))
	writeEmojiLibraryManifest(t, root, `{"version":1,"categories":{"猫图":["images/cat.png"]}}`)
	library := mustLoadEmojiLibrary(t, root, func(int) int { return 0 })
	plugin = NewCustomAPI(CustomAPIOptions{Emoji: library}).(*customAPIPlugin)
	sender = &fortuneReplyCapture{}
	if _, err := plugin.handle(context.Background(), customAPIContext("#今日鸟图", view, sender)); err != nil {
		t.Fatal(err)
	}
	if text := sender.text(); text != customAPIMissingText {
		t.Fatalf("missing category text = %q, want %q", text, customAPIMissingText)
	}

	// A provider error that is not a category miss degrades to the fixed
	// failure text and never leaks the provider's message.
	broken := &customAPITestProvider{errors: map[string]error{"猫图": errors.New("dial tcp 10.0.0.1:443: connect: connection refused")}}
	plugin = NewCustomAPI(CustomAPIOptions{Emoji: broken}).(*customAPIPlugin)
	sender = &fortuneReplyCapture{}
	if _, err := plugin.handle(context.Background(), customAPIContext("#今日猫图", view, sender)); err != nil {
		t.Fatal(err)
	}
	if text := sender.text(); text != customAPIFailureText {
		t.Fatalf("provider failure text = %q, want %q", text, customAPIFailureText)
	}
	if strings.Contains(sender.text(), "10.0.0.1") || strings.Contains(sender.text(), "connection refused") {
		t.Fatal("provider error detail leaked into the reply")
	}
}

func TestCustomAPICancellationSendsNothing(t *testing.T) {
	provider := &customAPITestProvider{segments: map[string]sdk.Segment{
		"猫图": sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, color.RGBA{A: 255})),
	}}
	plugin := NewCustomAPI(CustomAPIOptions{Emoji: provider}).(*customAPIPlugin)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sender := &fortuneReplyCapture{}
	result, err := plugin.handle(ctx, customAPIContext("#今日猫图", commandsView(`[{"command":"#今日猫图","category":"猫图"}]`), sender))
	if err != nil {
		t.Fatalf("cancelled handle error = %v", err)
	}
	if result != sdk.Stop {
		t.Fatalf("cancelled result = %v, want Stop without sending", result)
	}
	if len(sender.outgoing) != 0 {
		t.Fatalf("cancelled request sent %+v", sender.outgoing)
	}
	if calls := provider.callCount(); calls != 0 {
		t.Fatalf("cancelled request still called the provider %d time(s)", calls)
	}
}

func TestCustomAPISendFailureIsReturnedNotSwallowed(t *testing.T) {
	provider := &customAPITestProvider{segments: map[string]sdk.Segment{
		"猫图": sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, color.RGBA{A: 255})),
	}}
	plugin := NewCustomAPI(CustomAPIOptions{Emoji: provider}).(*customAPIPlugin)
	sender := &customAPIErrorSender{err: errors.New("send_msg failed")}
	result, err := plugin.handle(context.Background(), customAPIContext("#今日猫图", commandsView(`[{"command":"#今日猫图","category":"猫图"}]`), sender))
	if result != sdk.Stop {
		t.Fatalf("result = %v, want Stop", result)
	}
	if err == nil || !strings.Contains(err.Error(), "send_msg failed") {
		t.Fatalf("send error = %v, want the sender error returned", err)
	}
	if sender.sends != 1 {
		t.Fatalf("sends = %d, want exactly one attempt without a blind retry", sender.sends)
	}
}

// TestCustomAPIReadsOneSnapshotPerMessage proves the parsed snapshot is
// independent: mutating the view between messages changes the next match and
// the handler never writes to the view.
func TestCustomAPIReadsOneSnapshotPerMessage(t *testing.T) {
	provider := &customAPITestProvider{segments: map[string]sdk.Segment{
		"猫图": sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, color.RGBA{R: 90, A: 255})),
		"狗图": sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, color.RGBA{G: 90, A: 255})),
	}}
	plugin := NewCustomAPI(CustomAPIOptions{Emoji: provider}).(*customAPIPlugin)
	view := commandsView(`[{"command":"#今日猫图","category":"猫图"}]`)

	sender := &fortuneReplyCapture{}
	if _, err := plugin.handle(context.Background(), customAPIContext("#今日猫图", view, sender)); err != nil {
		t.Fatal(err)
	}
	if len(sender.outgoing) != 1 {
		t.Fatal("first message did not reply")
	}

	// Reload the view to a different command set: the old mapping must not be
	// cached, and the new one must take effect on the next message.
	view.values["commands"] = json.RawMessage(`[{"command":"#今日狗图","category":"狗图"}]`)
	sender = &fortuneReplyCapture{}
	if result, err := plugin.handle(context.Background(), customAPIContext("#今日猫图", view, sender)); err != nil || result != sdk.Next {
		t.Fatalf("stale command result = %v, err = %v", result, err)
	}
	if len(sender.outgoing) != 0 {
		t.Fatal("a stale command still replied after the reload")
	}
	sender = &fortuneReplyCapture{}
	if result, err := plugin.handle(context.Background(), customAPIContext("#今日狗图", view, sender)); err != nil || result != sdk.Stop {
		t.Fatalf("reloaded command result = %v, err = %v", result, err)
	}
	if len(sender.outgoing) != 1 {
		t.Fatal("reloaded command did not reply")
	}

	// Get returns copies; the handler cannot mutate the stored raw message.
	raw, ok := view.Get("commands")
	if !ok {
		t.Fatal("commands disappeared from the view")
	}
	if string(raw) != `[{"command":"#今日狗图","category":"狗图"}]` {
		t.Fatalf("view was mutated by the handler: %s", raw)
	}
}

// TestCustomAPIDirectoryListsOnlyUsableCommands is the directory contract: the
// reserved command lists exactly the literals the handler would accept, never a
// command whose category the snapshot cannot serve, and never a path, URL or
// category name.
func TestCustomAPIDirectoryListsOnlyUsableCommands(t *testing.T) {
	root := t.TempDir()
	writeEmojiLibraryFile(t, root, "images/cat.png", emojiLibraryPNG(t, 2, 2, color.RGBA{R: 20, G: 200, A: 255}))
	writeEmojiLibraryManifest(t, root, `{"version":1,"categories":{"猫图":["images/cat.png"]}}`)
	library := mustLoadEmojiLibrary(t, root, func(int) int { return 0 })
	plugin := NewCustomAPI(CustomAPIOptions{Emoji: library}).(*customAPIPlugin)
	view := commandsView(`[
	  {"command":"#今日猫图","category":"猫图"},
	  {"command":"#缺图","category":"空分类"}
	]`)

	sender := &fortuneReplyCapture{}
	result, err := plugin.handle(context.Background(), customAPIContext(CustomAPIDirectoryCommand, view, sender))
	if err != nil {
		t.Fatalf("directory handle error = %v", err)
	}
	if result != sdk.Stop {
		t.Fatalf("directory result = %v, want Stop", result)
	}
	if len(sender.outgoing) != 1 || sender.outgoing[0].Message[0].Type != "text" {
		t.Fatalf("directory reply = %+v, want one text message", sender.outgoing)
	}
	text := sender.text()
	if !strings.Contains(text, "#今日猫图") {
		t.Fatalf("directory lost the usable command: %q", text)
	}
	for _, forbidden := range []string{"#缺图", "空分类", root, "images", ".png"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("directory leaked %q: %q", forbidden, text)
		}
	}
	if !strings.Contains(text, "共 1 条") {
		t.Fatalf("directory lost its bound count: %q", text)
	}

	// The reserved command is answered even when the list is malformed: the
	// accurate state is "no usable command", not silence.
	sender = &fortuneReplyCapture{}
	if _, err := plugin.handle(context.Background(), customAPIContext(CustomAPIDirectoryCommand, rawCommandView(`null`), sender)); err != nil {
		t.Fatal(err)
	}
	if text := sender.text(); text != customAPIDirectoryEmptyText {
		t.Fatalf("malformed-list directory text = %q, want %q", text, customAPIDirectoryEmptyText)
	}

	// Disabled: the directory must not answer at all.
	sender = &fortuneReplyCapture{}
	disabledView := &rawConfigView{values: map[string]json.RawMessage{
		"enabled":  json.RawMessage(`false`),
		"commands": json.RawMessage(`[{"command":"#今日猫图","category":"猫图"}]`),
	}}
	result, err = plugin.handle(context.Background(), customAPIContext(CustomAPIDirectoryCommand, disabledView, sender))
	if err != nil || result != sdk.Next {
		t.Fatalf("disabled directory result = %v, err = %v", result, err)
	}
	if len(sender.outgoing) != 0 {
		t.Fatalf("disabled directory replied: %+v", sender.outgoing)
	}

	// Enabled, no commands: accurate empty state.
	sender = &fortuneReplyCapture{}
	if _, err := plugin.handle(context.Background(), customAPIContext(CustomAPIDirectoryCommand, commandsView(`[]`), sender)); err != nil {
		t.Fatal(err)
	}
	if text := sender.text(); text != customAPIDirectoryEmptyText {
		t.Fatalf("empty directory text = %q, want %q", text, customAPIDirectoryEmptyText)
	}

	// Configured but no servable material: accurate no-material state.
	sender = &fortuneReplyCapture{}
	if _, err := plugin.handle(context.Background(), customAPIContext(CustomAPIDirectoryCommand, commandsView(`[{"command":"#缺图","category":"空分类"}]`), sender)); err != nil {
		t.Fatal(err)
	}
	if text := sender.text(); text != customAPIDirectoryNoMaterialText {
		t.Fatalf("no-material directory text = %q, want %q", text, customAPIDirectoryNoMaterialText)
	}

	// A build with no provider cannot advertise anything either.
	plugin = NewCustomAPI(CustomAPIOptions{}).(*customAPIPlugin)
	sender = &fortuneReplyCapture{}
	if _, err := plugin.handle(context.Background(), customAPIContext(CustomAPIDirectoryCommand, commandsView(`[{"command":"#今日猫图","category":"猫图"}]`), sender)); err != nil {
		t.Fatal(err)
	}
	if text := sender.text(); text != customAPIDirectoryNoMaterialText {
		t.Fatalf("nil provider directory text = %q, want %q", text, customAPIDirectoryNoMaterialText)
	}
}

// TestCustomAPIDirectoryIsBoundedAndOrdered proves the listing stays inside the
// configured bound and keeps the operator's order.
func TestCustomAPIDirectoryIsBoundedAndOrdered(t *testing.T) {
	entries := make([]string, 0, customAPIMaxCommands)
	want := make([]string, 0, customAPIMaxCommands)
	for index := 0; index < customAPIMaxCommands; index++ {
		command := fmt.Sprintf("#命令%02d", index)
		entries = append(entries, fmt.Sprintf(`{"command":%q,"category":"猫图"}`, command))
		want = append(want, command)
	}
	provider := &customAPITestProvider{segments: map[string]sdk.Segment{
		"猫图": sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, color.RGBA{A: 255})),
	}}
	plugin := NewCustomAPI(CustomAPIOptions{Emoji: provider}).(*customAPIPlugin)
	sender := &fortuneReplyCapture{}
	if _, err := plugin.handle(context.Background(), customAPIContext(CustomAPIDirectoryCommand, commandsView("["+strings.Join(entries, ",")+"]"), sender)); err != nil {
		t.Fatal(err)
	}
	text := sender.text()
	if !strings.Contains(text, fmt.Sprintf("共 %d 条", customAPIMaxCommands)) {
		t.Fatalf("directory count is not the configured bound: %q", text)
	}
	lines := strings.Split(text, "\n")
	listed := 0
	for _, line := range lines {
		if !strings.HasPrefix(line, "· ") {
			continue
		}
		if got := strings.TrimPrefix(line, "· "); got != want[listed] {
			t.Fatalf("directory entry %d = %q, want %q", listed, got, want[listed])
		}
		listed++
	}
	if listed != customAPIMaxCommands {
		t.Fatalf("listed %d entries, want %d", listed, customAPIMaxCommands)
	}
	// A bounded text reply has no renderer dependency and no image segment.
	if len(sender.outgoing) != 1 || len(sender.outgoing[0].Message) != 1 {
		t.Fatalf("directory reply shape = %+v", sender.outgoing)
	}
}

// TestCustomAPIHandlerDirectoryAndHelpAgree is the cross-surface contract: one
// settings view plus one provider must produce the same "usable" answer in the
// handler, the directory reply and the help visibility helper. Account/group
// overrides, disabled layers and empty layers are checked on all three.
func TestCustomAPIHandlerDirectoryAndHelpAgree(t *testing.T) {
	root := t.TempDir()
	writeEmojiLibraryFile(t, root, "images/cat.png", emojiLibraryPNG(t, 2, 2, color.RGBA{R: 200, G: 20, A: 255}))
	writeEmojiLibraryFile(t, root, "images/dog.png", emojiLibraryPNG(t, 2, 2, color.RGBA{G: 200, A: 255}))
	writeEmojiLibraryManifest(t, root, `{
	  "version": 1,
	  "categories": {"猫图": ["images/cat.png"], "狗图": ["images/dog.png"]}
	}`)
	library := mustLoadEmojiLibrary(t, root, func(int) int { return 0 })
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		CustomAPIPluginID: {
			Defaults: map[string]any{
				"commands": []any{map[string]any{"command": "#今日猫图", "category": "猫图"}},
			},
			Groups: map[string]map[string]any{
				"100": {"commands": []any{map[string]any{"command": "#群一狗图", "category": "狗图"}}},
				"200": {"commands": []any{}},
				"300": {"enabled": false},
				"400": {"commands": []any{map[string]any{"command": "#缺图", "category": "空分类"}}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	plugin := NewCustomAPI(CustomAPIOptions{Emoji: library}).(*customAPIPlugin)

	// wantReply is the handler's answer for the named command: an image, the
	// documented missing-material notice, or silence. A configured command with
	// an empty category is still matched, so it answers the notice; the directory
	// and the menu only advertise commands that can actually send an image.
	type wantReply string
	const (
		replyImage   wantReply = "image"
		replyMissing wantReply = "missing"
		replySilent  wantReply = "silent"
	)
	type scene struct {
		name           string
		account, group int64
		command        string
		wantReply      wantReply
		// wantHelp is scene-wide, not per command: the menu entry is advertised
		// when the scene has any usable command at all.
		wantHelp bool
	}
	scenes := []scene{
		{"defaults", 10, 0, "#今日猫图", replyImage, true},
		{"group override", 10, 100, "#群一狗图", replyImage, true},
		{"group override hides the default", 10, 100, "#今日猫图", replySilent, true},
		{"empty override", 10, 200, "#今日猫图", replySilent, false},
		{"disabled layer", 10, 300, "#今日猫图", replySilent, false},
		{"unservable category", 10, 400, "#缺图", replyMissing, false},
	}
	for _, scene := range scenes {
		view := registry.Snapshot().View(CustomAPIPluginID, scene.account, scene.group)

		// 1. Handler.
		sender := &fortuneReplyCapture{}
		result, err := plugin.handle(context.Background(), customAPIContext(scene.command, view, sender))
		if err != nil {
			t.Fatalf("%s: handler error = %v", scene.name, err)
		}
		switch scene.wantReply {
		case replyImage:
			if result != sdk.Stop || len(sender.outgoing) != 1 || sender.outgoing[0].Message[0].Type != "image" {
				t.Fatalf("%s: handler result = %v reply = %+v", scene.name, result, sender.outgoing)
			}
		case replyMissing:
			if result != sdk.Stop || len(sender.outgoing) != 1 || sender.text() != customAPIMissingText {
				t.Fatalf("%s: handler result = %v reply = %+v", scene.name, result, sender.outgoing)
			}
		case replySilent:
			if result != sdk.Next || len(sender.outgoing) != 0 {
				t.Fatalf("%s: unusable command answered: result = %v reply = %+v", scene.name, result, sender.outgoing)
			}
		}

		// 2. Directory: it lists the scene's usable command, or reports the
		// accurate state.
		sender = &fortuneReplyCapture{}
		if _, err := plugin.handle(context.Background(), customAPIContext(CustomAPIDirectoryCommand, view, sender)); err != nil {
			t.Fatalf("%s: directory error = %v", scene.name, err)
		}
		directoryText := sender.text()
		if scene.wantReply == replyImage {
			if !strings.Contains(directoryText, scene.command) {
				t.Fatalf("%s: directory does not list %q: %q", scene.name, scene.command, directoryText)
			}
		} else if strings.Contains(directoryText, scene.command) {
			t.Fatalf("%s: directory lists an unservable %q", scene.name, scene.command)
		}

		// 3. Help visibility: an entry is advertised exactly when the scene has
		// a command both the handler and the directory accept.
		if got := CustomAPIHelpVisible(view, library, nil); got != scene.wantHelp {
			t.Fatalf("%s: help visibility = %v, want %v", scene.name, got, scene.wantHelp)
		}
		if got, want := len(CustomAPIUsableCommands(view, library, nil)) > 0, scene.wantHelp; got != want {
			t.Fatalf("%s: usable commands presence = %v, want %v", scene.name, got, want)
		}
	}
}

// TestCustomAPIUsableCommandsIsACopy proves the exported helper cannot hand out
// the snapshot's own slice.
func TestCustomAPIUsableCommandsIsACopy(t *testing.T) {
	view := commandsView(`[{"command":"#今日猫图","category":"猫图"}]`)
	provider := &customAPITestProvider{segments: map[string]sdk.Segment{"猫图": sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, color.RGBA{A: 255}))}}
	first := CustomAPIUsableCommands(view, provider, nil)
	if len(first) != 1 {
		t.Fatalf("usable commands = %v", first)
	}
	first[0].Command = "mutated"
	second := CustomAPIUsableCommands(view, provider, nil)
	if second[0].Command != "#今日猫图" {
		t.Fatalf("helper returned an aliased slice: %v", second)
	}
}

// TestCustomAPIRunsLastInTheRealDispatchChain registers a probe slice at a
// lower priority and proves the manager reaches it first: the legacy 5000
// priority appends the custom command slice to the end of the chain, so an
// earlier business rule can never be pre-empted by the catch-all.
func TestCustomAPIRunsLastInTheRealDispatchChain(t *testing.T) {
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		CustomAPIPluginID: {Defaults: map[string]any{
			"commands": []any{map[string]any{"command": "#今日猫图", "category": "猫图"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	order := &customAPIOrderLog{}
	provider := &customAPIOrderProvider{
		log:   order,
		inner: sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, color.RGBA{R: 40, G: 90, B: 160, A: 255})),
	}
	sender := &customAPIManagerSender{}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{Config: registry})

	probe := &customAPIProbePlugin{log: order}
	if err := manager.Register(probe); err != nil {
		t.Fatal(err)
	}
	if err := manager.Register(NewCustomAPI(CustomAPIOptions{Emoji: provider})); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Stop(ctx); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
	}()

	if err := manager.HandleEvent(context.Background(), customAPIManagerEvent("#今日猫图")); err != nil {
		t.Fatal(err)
	}
	if got := order.snapshot(); fmt.Sprint(got) != "[probe provider]" {
		t.Fatalf("dispatch order = %v, want the probe slice first", got)
	}
	if got := sender.snapshot(); len(got) != 1 || len(got[0].Message) != 1 || got[0].Message[0].Type != "image" {
		t.Fatalf("reply = %+v, want one image", got)
	}

	// An unrelated message reaches both slices and neither replies.
	sender.reset()
	if err := manager.HandleEvent(context.Background(), customAPIManagerEvent("你好")); err != nil {
		t.Fatal(err)
	}
	if got := sender.snapshot(); len(got) != 0 {
		t.Fatalf("ordinary chat produced %+v", got)
	}
	if got := len(order.snapshot()); got != 3 {
		t.Fatalf("ordinary chat ran %d steps, want only the probe", got-2)
	}
}

type customAPIManagerSender struct {
	mu       sync.Mutex
	outgoing []message.Outgoing
}

func (s *customAPIManagerSender) SendMessage(_ context.Context, outgoing message.Outgoing) (message.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outgoing = append(s.outgoing, outgoing)
	return message.Result{MessageID: 1}, nil
}

func (s *customAPIManagerSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *customAPIManagerSender) snapshot() []message.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]message.Outgoing(nil), s.outgoing...)
}

func (s *customAPIManagerSender) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outgoing = nil
}

type customAPIOrderLog struct {
	mu    sync.Mutex
	steps []string
}

func (l *customAPIOrderLog) add(step string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.steps = append(l.steps, step)
}

func (l *customAPIOrderLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	steps := make([]string, len(l.steps))
	copy(steps, l.steps)
	return steps
}

type customAPIOrderProvider struct {
	log   *customAPIOrderLog
	inner sdk.Segment
}

func (p *customAPIOrderProvider) Emoji(context.Context, string) (sdk.Segment, error) {
	p.log.add("provider")
	return p.inner, nil
}

// customAPIProbePlugin is an earlier business slice: it sees every message first
// and always declines, so the later custom command slice still gets its turn.
type customAPIProbePlugin struct {
	log *customAPIOrderLog
}

func (p *customAPIProbePlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID: "customapi.probe", Version: "0.0.1", Priority: 30,
		Events: []string{"message"}, Capabilities: []sdk.Capability{sdk.CapabilityMessages},
	}
}

func (p *customAPIProbePlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{ID: "customapi.probe.rule", Event: "message"}, func(context.Context, *sdk.Context) (sdk.Result, error) {
		p.log.add("probe")
		return sdk.Next, nil
	})
}

func (p *customAPIProbePlugin) Start(context.Context) error { return nil }

func (p *customAPIProbePlugin) Stop(context.Context) error { return nil }

// customAPIManagerEvent builds the internal event the dispatcher hands to the
// plugin manager.
func customAPIManagerEvent(text string) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "group", SelfID: 10, UserID: 20, GroupID: 100, MessageID: 960,
		Message: []message.Segment{message.Text(text)},
		Sender:  event.Sender{UserID: 20, Nickname: "图片命令测试员", Card: "群名片"},
	}
}

// customAPIContext builds the sdk.Context a rule handler receives.
func customAPIContext(text string, view sdk.ConfigView, sender sdk.Sender) *sdk.Context {
	return &sdk.Context{
		Event: &sdk.Event{
			PostType: "message", MessageType: "group", SelfID: 10, UserID: 20, GroupID: 100,
			Message: []sdk.Segment{sdk.Text(text)},
		},
		Runtime: sdk.RuntimeContext{AccountID: 10, UserID: 20, GroupID: 100, MessageType: "group"},
		Sender:  sender,
		Config:  view,
	}
}

// commandsView wraps one raw commands document in a working enabled view.
func commandsView(document string) *rawConfigView {
	return &rawConfigView{values: map[string]json.RawMessage{
		"enabled":  json.RawMessage(`true`),
		"commands": json.RawMessage(document),
	}}
}

// rawCommandView exposes only the commands field, so tests cover the documented
// "missing enabled means enabled" default.
func rawCommandView(document string) *rawConfigView {
	return &rawConfigView{values: map[string]json.RawMessage{"commands": json.RawMessage(document)}}
}

type rawConfigView struct {
	values map[string]json.RawMessage
}

func (v *rawConfigView) Revision() uint64 { return 0 }

func (v *rawConfigView) Get(key string) (json.RawMessage, bool) {
	value, ok := v.values[key]
	if !ok {
		return nil, false
	}
	return append(json.RawMessage(nil), value...), true
}

type customAPITestProvider struct {
	mu       sync.Mutex
	calls    int
	segments map[string]sdk.Segment
	errors   map[string]error
}

func (p *customAPITestProvider) Emoji(_ context.Context, category string) (sdk.Segment, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	if err, ok := p.errors[category]; ok {
		return sdk.Segment{}, err
	}
	if segment, ok := p.segments[category]; ok {
		return segment, nil
	}
	return sdk.Segment{}, ErrEmojiCategoryEmpty
}

func (p *customAPITestProvider) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

type customAPIErrorSender struct {
	sends int
	err   error
}

func (s *customAPIErrorSender) SendMessage(context.Context, sdk.Outgoing) (sdk.SendResult, error) {
	s.sends++
	return sdk.SendResult{}, s.err
}

func (s *customAPIErrorSender) DeleteMessage(context.Context, int64) error { return nil }

func customAPITestSegmentBytes(t *testing.T, segment sdk.Segment) []byte {
	t.Helper()
	file, ok := segment.Data["file"].(string)
	if !ok {
		t.Fatalf("segment has no string file: %+v", segment.Data)
	}
	payload, ok := strings.CutPrefix(file, "base64://")
	if !ok {
		t.Fatalf("segment file is not inline: %q", file)
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatalf("decode inline image: %v", err)
	}
	return data
}

// reservedLiterals builds a reservation function from an explicit literal set so
// a test can name exactly which configured commands are already owned by
// another message rule.
func reservedLiterals(commands ...string) CustomAPIReservedFunc {
	owned := make(map[string]bool, len(commands))
	for _, command := range commands {
		owned[command] = true
	}
	return func(command string) bool { return owned[command] }
}

// TestCustomAPIReservedCommandIsSilentAndUnlisted is the collision contract of
// the slice: a configured literal that another message rule already owns must
// not reach the provider, must not reply, and must disappear from both the
// directory listing and the help visibility answer. A sibling literal in the
// same layer keeps working, so one collision cannot disqualify a whole config.
func TestCustomAPIReservedCommandIsSilentAndUnlisted(t *testing.T) {
	view := commandsView(`[
	  {"command":"早上好","category":"猫图"},
	  {"command":"#今日猫图","category":"猫图"}
	]`)
	provider := &customAPITestProvider{segments: map[string]sdk.Segment{
		"猫图": sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, color.RGBA{R: 200, A: 255})),
	}}
	plugin := NewCustomAPI(CustomAPIOptions{Emoji: provider, Reserved: reservedLiterals("早上好")}).(*customAPIPlugin)

	// 1. The reserved literal stays silent and never touches the provider.
	sender := &fortuneReplyCapture{}
	result, err := plugin.handle(context.Background(), customAPIContext("早上好", view, sender))
	if err != nil {
		t.Fatalf("reserved command error = %v", err)
	}
	if result != sdk.Next || len(sender.outgoing) != 0 {
		t.Fatalf("reserved command answered: result = %v reply = %+v", result, sender.outgoing)
	}
	if provider.callCount() != 0 {
		t.Fatalf("reserved command called the provider %d times", provider.callCount())
	}

	// 2. The ordinary literal in the same layer still sends its image.
	sender = &fortuneReplyCapture{}
	result, err = plugin.handle(context.Background(), customAPIContext("#今日猫图", view, sender))
	if err != nil {
		t.Fatalf("ordinary command error = %v", err)
	}
	if result != sdk.Stop || len(sender.outgoing) != 1 || sender.outgoing[0].Message[0].Type != "image" {
		t.Fatalf("ordinary command result = %v reply = %+v", result, sender.outgoing)
	}
	if provider.callCount() != 1 {
		t.Fatalf("ordinary command called the provider %d times", provider.callCount())
	}

	// 3. The directory lists only the usable sibling and keeps the count honest.
	sender = &fortuneReplyCapture{}
	if _, err := plugin.handle(context.Background(), customAPIContext(CustomAPIDirectoryCommand, view, sender)); err != nil {
		t.Fatalf("directory error = %v", err)
	}
	directoryText := sender.text()
	if !strings.Contains(directoryText, "· #今日猫图") || strings.Contains(directoryText, "早上好") {
		t.Fatalf("directory = %q, want only the unowned command", directoryText)
	}
	if !strings.Contains(directoryText, "共 1 条") {
		t.Fatalf("directory count = %q, want 1", directoryText)
	}

	// 4. Help and the exported helpers agree with the two surfaces above.
	if !CustomAPIHelpVisible(view, provider, reservedLiterals("早上好")) {
		t.Fatal("help hidden although one usable command remains")
	}
	usable := CustomAPIUsableCommands(view, provider, reservedLiterals("早上好"))
	if len(usable) != 1 || usable[0].Command != "#今日猫图" {
		t.Fatalf("usable commands = %v", usable)
	}
}

// TestCustomAPIReservedOnlyCommandsReportTheConflictState distinguishes a
// reserved list from a missing-material list: material exists here, so the
// directory must not claim the library has no images.
func TestCustomAPIReservedOnlyCommandsReportTheConflictState(t *testing.T) {
	view := commandsView(`[{"command":"早上好","category":"猫图"},{"command":"晚上好","category":"猫图"}]`)
	provider := &customAPITestProvider{segments: map[string]sdk.Segment{
		"猫图": sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, color.RGBA{G: 200, A: 255})),
	}}
	reserved := reservedLiterals("早上好", "晚上好")
	plugin := NewCustomAPI(CustomAPIOptions{Emoji: provider, Reserved: reserved}).(*customAPIPlugin)

	sender := &fortuneReplyCapture{}
	if _, err := plugin.handle(context.Background(), customAPIContext(CustomAPIDirectoryCommand, view, sender)); err != nil {
		t.Fatalf("directory error = %v", err)
	}
	if got := sender.text(); got != customAPIDirectoryReservedText {
		t.Fatalf("directory = %q, want the conflict state %q", got, customAPIDirectoryReservedText)
	}
	if sender.text() == customAPIDirectoryNoMaterialText {
		t.Fatal("conflict state reused the missing-material wording")
	}

	sender = &fortuneReplyCapture{}
	for _, command := range []string{"早上好", "晚上好"} {
		result, err := plugin.handle(context.Background(), customAPIContext(command, view, sender))
		if err != nil || result != sdk.Next || len(sender.outgoing) != 0 {
			t.Fatalf("%q answered: result = %v err = %v reply = %+v", command, result, err, sender.outgoing)
		}
	}
	if provider.callCount() != 0 {
		t.Fatalf("reserved commands called the provider %d times", provider.callCount())
	}
	if CustomAPIHelpVisible(view, provider, reserved) {
		t.Fatal("help visible although every command is reserved")
	}
}

// customAPIListedProvider adds the optional category lister to the recording
// provider, so material availability is authoritative instead of the legacy
// "try the configured category" path. It is a separate type on purpose: the
// shared provider must keep exercising the compatibility path elsewhere.
type customAPIListedProvider struct {
	*customAPITestProvider
	categories []string
}

func (p customAPIListedProvider) EmojiCategories() []string { return p.categories }

// TestCustomAPIMissingMaterialKeepsTheNoMaterialState is the counterpart: with
// no reservation at all, an unservable category keeps the existing wording, so
// the two reasons stay distinguishable in tests and documentation.
func TestCustomAPIMissingMaterialKeepsTheNoMaterialState(t *testing.T) {
	view := commandsView(`[{"command":"#缺图","category":"空分类"}]`)
	provider := customAPIListedProvider{customAPITestProvider: &customAPITestProvider{}, categories: []string{"猫图"}}
	plugin := NewCustomAPI(CustomAPIOptions{Emoji: provider}).(*customAPIPlugin)

	sender := &fortuneReplyCapture{}
	if _, err := plugin.handle(context.Background(), customAPIContext(CustomAPIDirectoryCommand, view, sender)); err != nil {
		t.Fatalf("directory error = %v", err)
	}
	if got := sender.text(); got != customAPIDirectoryNoMaterialText {
		t.Fatalf("directory = %q, want %q", got, customAPIDirectoryNoMaterialText)
	}
	if CustomAPIHelpVisible(view, provider, nil) {
		t.Fatal("help visible although no command has material")
	}
}

// TestCustomAPIMixedReasonsReportBothStates pins the mixed empty state: some
// entries are owned by another rule and others have no material, so neither
// single-reason wording would be accurate.
func TestCustomAPIMixedReasonsReportBothStates(t *testing.T) {
	view := commandsView(`[
	  {"command":"早上好","category":"猫图"},
	  {"command":"#缺图","category":"空分类"}
	]`)
	provider := customAPIListedProvider{
		customAPITestProvider: &customAPITestProvider{segments: map[string]sdk.Segment{
			"猫图": sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, color.RGBA{B: 200, A: 255})),
		}},
		categories: []string{"猫图"},
	}
	plugin := NewCustomAPI(CustomAPIOptions{Emoji: provider, Reserved: reservedLiterals("早上好")}).(*customAPIPlugin)

	sender := &fortuneReplyCapture{}
	if _, err := plugin.handle(context.Background(), customAPIContext(CustomAPIDirectoryCommand, view, sender)); err != nil {
		t.Fatalf("directory error = %v", err)
	}
	if got := sender.text(); got != customAPIDirectoryMixedText {
		t.Fatalf("directory = %q, want the mixed state %q", got, customAPIDirectoryMixedText)
	}
	if CustomAPIHelpVisible(view, provider, reservedLiterals("早上好")) {
		t.Fatal("help visible although no command is usable")
	}
}

// TestCustomAPIDirectorySurvivesItsOwnReservation proves the fixed directory
// command is answered before the reservation filter runs: even a predicate that
// claims every literal (a catch-all shape) cannot suppress or hide the
// directory, so the slice never judges its own reserved command as owned.
func TestCustomAPIDirectorySurvivesItsOwnReservation(t *testing.T) {
	view := commandsView(`[{"command":"#今日猫图","category":"猫图"}]`)
	provider := &customAPITestProvider{segments: map[string]sdk.Segment{
		"猫图": sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, color.RGBA{R: 90, G: 90, A: 255})),
	}}
	plugin := NewCustomAPI(CustomAPIOptions{
		Emoji:    provider,
		Reserved: func(string) bool { return true },
	}).(*customAPIPlugin)

	sender := &fortuneReplyCapture{}
	_, err := plugin.handle(context.Background(), customAPIContext(CustomAPIDirectoryCommand, view, sender))
	if err != nil {
		t.Fatalf("directory error = %v", err)
	}
	if got := sender.text(); got != customAPIDirectoryReservedText {
		t.Fatalf("directory = %q, want a bounded text answer", got)
	}
	if len(sender.outgoing) != 1 || len(sender.outgoing[0].Message) != 1 {
		t.Fatalf("directory reply shape = %+v", sender.outgoing)
	}
}

// customAPIPatternPlugin is a real registered slice with one anchored pattern.
// Its handler declines, so a test can observe the reservation helper alone: only
// the registered pattern decides whether a literal is owned.
type customAPIPatternPlugin struct {
	id      string
	pattern string
}

func (p *customAPIPatternPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID: p.id, Version: "0.0.1", Priority: 40, Events: []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages},
	}
}

func (p *customAPIPatternPlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{ID: p.id + ".rule", Event: "message", Pattern: p.pattern}, func(context.Context, *sdk.Context) (sdk.Result, error) {
		return sdk.Next, nil
	})
}

func (p *customAPIPatternPlugin) Start(context.Context) error { return nil }

func (p *customAPIPatternPlugin) Stop(context.Context) error { return nil }

// TestCustomAPIReservedPrefixPatternIsFiltered covers a prefix-shaped built-in
// rule instead of a literal alternation: the configured command "#note 内容"
// matches `^#note(?:\s|$)`, so it must be filtered, while an unrelated literal
// keeps working. The same manager supplies handler, directory and help, so all
// three agree without a second copy of the rule text.
func TestCustomAPIReservedPrefixPatternIsFiltered(t *testing.T) {
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		CustomAPIPluginID: {Defaults: map[string]any{
			"commands": []any{
				map[string]any{"command": "#note 内容", "category": "猫图"},
				map[string]any{"command": "#今日猫图", "category": "猫图"},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	provider := &customAPITestProvider{segments: map[string]sdk.Segment{
		"猫图": sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, color.RGBA{R: 30, G: 120, A: 255})),
	}}
	sender := &customAPIManagerSender{}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{Config: registry})
	reserved := func(command string) bool {
		return manager.MessagePatternClaims(command, CustomAPIPluginID)
	}
	if err := manager.Register(&customAPIPatternPlugin{id: "builtin.prefix", pattern: `^#note(?:\s|$)`}); err != nil {
		t.Fatal(err)
	}
	if err := manager.Register(NewCustomAPI(CustomAPIOptions{Emoji: provider, Reserved: reserved})); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Stop(ctx); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
	}()

	if err := manager.HandleEvent(context.Background(), customAPIManagerEvent("#note 内容")); err != nil {
		t.Fatal(err)
	}
	if got := sender.snapshot(); len(got) != 0 || provider.callCount() != 0 {
		t.Fatalf("prefix-owned literal answered: outgoing=%d provider=%d", len(got), provider.callCount())
	}

	sender.reset()
	if err := manager.HandleEvent(context.Background(), customAPIManagerEvent("#今日猫图")); err != nil {
		t.Fatal(err)
	}
	if got := sender.snapshot(); len(got) != 1 || provider.callCount() != 1 {
		t.Fatalf("unowned literal failed: outgoing=%d provider=%d", len(got), provider.callCount())
	}

	sender.reset()
	if err := manager.HandleEvent(context.Background(), customAPIManagerEvent(CustomAPIDirectoryCommand)); err != nil {
		t.Fatal(err)
	}
	replies := sender.snapshot()
	if len(replies) != 1 || len(replies[0].Message) != 1 || replies[0].Message[0].Type != "text" {
		t.Fatalf("directory reply = %+v", replies)
	}
	text, _ := replies[0].Message[0].Data["text"].(string)
	if strings.Contains(text, "#note 内容") || !strings.Contains(text, "· #今日猫图") {
		t.Fatalf("directory = %q, want only the unowned literal", text)
	}

	view := registry.Snapshot().View(CustomAPIPluginID, 10, 100)
	if !CustomAPIHelpVisible(view, provider, reserved) {
		t.Fatal("help hidden although one literal remains usable")
	}
}

// TestCustomAPIReservedCommandDoesNotDuplicateBuiltinHello is the real
// dispatch-chain regression the reviewer reproduced: the built-in greeting and
// this slice both match "早上好". Because the reservation predicate reads the
// live registered patterns, the slice stays silent: one greeting, no provider
// call. An unrelated configured literal still reaches the provider exactly once.
func TestCustomAPIReservedCommandDoesNotDuplicateBuiltinHello(t *testing.T) {
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		CustomAPIPluginID: {Defaults: map[string]any{
			"commands": []any{
				map[string]any{"command": "早上好", "category": "猫图"},
				map[string]any{"command": "#今日猫图", "category": "猫图"},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	provider := &customAPITestProvider{segments: map[string]sdk.Segment{
		"猫图": sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, color.RGBA{R: 200, G: 20, A: 255})),
	}}
	sender := &customAPIManagerSender{}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{Config: registry})
	reserved := func(command string) bool {
		return manager.MessagePatternClaims(command, CustomAPIPluginID)
	}
	for _, plugin := range []sdk.Plugin{
		NewHello(HelloOptions{Random: func(int) int { return 0 }}),
		NewCustomAPI(CustomAPIOptions{Emoji: provider, Reserved: reserved}),
	} {
		if err := manager.Register(plugin); err != nil {
			t.Fatal(err)
		}
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Stop(ctx); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
	}()

	if err := manager.HandleEvent(context.Background(), customAPIManagerEvent("早上好")); err != nil {
		t.Fatal(err)
	}
	replies := sender.snapshot()
	if len(replies) != 1 {
		t.Fatalf("outgoing = %d (%+v), want exactly the built-in greeting", len(replies), replies)
	}
	if provider.callCount() != 0 {
		t.Fatalf("provider calls = %d, want 0 for the reserved literal", provider.callCount())
	}
	if len(replies[0].Message) == 0 || replies[0].Message[0].Type == "image" {
		t.Fatalf("the single reply is not the built-in greeting: %+v", replies[0])
	}

	// The non-colliding literal still works through the same chain.
	sender.reset()
	if err := manager.HandleEvent(context.Background(), customAPIManagerEvent("#今日猫图")); err != nil {
		t.Fatal(err)
	}
	replies = sender.snapshot()
	if len(replies) != 1 || provider.callCount() != 1 {
		t.Fatalf("ordinary literal: outgoing = %d provider = %d", len(replies), provider.callCount())
	}
	if len(replies[0].Message) != 1 || replies[0].Message[0].Type != "image" {
		t.Fatalf("ordinary literal did not send one image: %+v", replies[0])
	}
}
