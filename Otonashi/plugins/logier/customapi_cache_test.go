package logier

// customapi_cache_test.go pins the contract of the bounded settings memo:
// it may reuse only a decoded commands table, only for the same published
// revision, account, group and byte-identical document; everything else stays
// per request. The tests also cover the paths that must not pay for the cache
// (missing commands, disabled layers) and the eviction bounds.

import (
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func customAPICacheDocument(commands ...string) string {
	entries := make([]map[string]string, 0, len(commands))
	for _, command := range commands {
		entries = append(entries, map[string]string{"command": command, "category": "猫图"})
	}
	encoded, err := json.Marshal(entries)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func customAPICacheDocumentN(count int) string {
	commands := make([]string, 0, count)
	for index := 0; index < count; index++ {
		commands = append(commands, fmt.Sprintf("#缓存%02d", index))
	}
	return customAPICacheDocument(commands...)
}

func customAPICacheLayers(document string) pluginconfig.Layers {
	return pluginconfig.Layers{Defaults: map[string]any{
		"enabled":  true,
		"commands": json.RawMessage(document),
	}}
}

func customAPICacheRegistry(t testing.TB, layers pluginconfig.Layers) *pluginconfig.Registry {
	t.Helper()
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{CustomAPIPluginID: layers})
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	return registry
}

func customAPICacheContext(text string, account, group int64, view sdk.ConfigView) *sdk.Context {
	messageType := "group"
	if group <= 0 {
		messageType = "private"
	}
	return &sdk.Context{
		Event: &sdk.Event{
			PostType: "message", MessageType: messageType,
			SelfID: account, UserID: 20, GroupID: group,
			Message: []sdk.Segment{sdk.Text(text)},
		},
		Runtime: sdk.RuntimeContext{
			AccountID: account, UserID: 20, GroupID: group, MessageType: messageType,
		},
		Sender: customAPIBenchSender{},
		Config: view,
	}
}

func customAPICacheEntries(c *customAPISettingsCache) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

func customAPICacheDecoded(t testing.TB, document string) customAPISettings {
	t.Helper()
	commands, err := decodeCustomAPICommands(json.RawMessage(document))
	if err != nil {
		t.Fatalf("decode %q: %v", document, err)
	}
	return customAPISettings{enabled: true, valid: true, commands: commands}
}

func TestCustomAPISettingsCacheFirstParseHitAndReload(t *testing.T) {
	registry := customAPICacheRegistry(t, customAPICacheLayers(customAPICacheDocumentN(customAPIMaxCommands)))
	view := registry.Snapshot().View(CustomAPIPluginID, 10, 100)
	plugin := NewCustomAPI(CustomAPIOptions{}).(*customAPIPlugin)
	ctx := customAPICacheContext("今天天气怎么样", 10, 100, view)

	first := plugin.settingsFor(ctx)
	if len(first.commands) != customAPIMaxCommands {
		t.Fatalf("first parse commands = %d, want %d", len(first.commands), customAPIMaxCommands)
	}
	second := plugin.settingsFor(ctx)
	if len(second.commands) != customAPIMaxCommands {
		t.Fatalf("cache hit commands = %d, want %d", len(second.commands), customAPIMaxCommands)
	}
	if &first.commands[0] != &second.commands[0] {
		t.Fatal("cache hit rebuilt the command table instead of reusing the immutable parse")
	}
	if customAPICacheEntries(plugin.cache) != 1 {
		t.Fatalf("cache entries = %d, want 1", customAPICacheEntries(plugin.cache))
	}

	// A successful reload publishes a new revision. The next message must parse
	// the new table, and the message after that may reuse it.
	if err := registry.Replace(map[string]pluginconfig.Layers{
		CustomAPIPluginID: customAPICacheLayers(customAPICacheDocument("#重载后")),
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	reloaded := registry.Snapshot().View(CustomAPIPluginID, 10, 100)
	third := plugin.settingsFor(customAPICacheContext("今天天气怎么样", 10, 100, reloaded))
	if len(third.commands) != 1 || third.commands[0].Command != "#重载后" {
		t.Fatalf("reload commands = %+v", third.commands)
	}
	if &first.commands[0] == &third.commands[0] {
		t.Fatal("reload reused the previous revision's command table")
	}
	fourth := plugin.settingsFor(customAPICacheContext("今天天气怎么样", 10, 100, reloaded))
	if len(fourth.commands) != 1 || &third.commands[0] != &fourth.commands[0] {
		t.Fatal("reloaded table was not reused on the next identical view")
	}
}

func TestCustomAPISettingsCacheSeparatesAccountsGroupsAndDocuments(t *testing.T) {
	base := customAPICacheDocument("#基础")
	group100 := customAPICacheDocument("#群100")
	account11 := customAPICacheDocument("#账号11")
	account11Group100 := customAPICacheDocument("#账号11群100")
	layers := pluginconfig.Layers{
		Defaults: map[string]any{
			"enabled":  true,
			"commands": json.RawMessage(base),
		},
		Groups: map[string]map[string]any{
			"100":        {"commands": json.RawMessage(group100)},
			"11:default": {"commands": json.RawMessage(account11)},
			"11:100":     {"commands": json.RawMessage(account11Group100)},
		},
	}
	registry := customAPICacheRegistry(t, layers)
	plugin := NewCustomAPI(CustomAPIOptions{}).(*customAPIPlugin)

	cases := []struct {
		account, group int64
		want           string
	}{
		{10, 100, "#群100"},
		{10, 200, "#基础"},
		{11, 100, "#账号11群100"},
		{11, 200, "#账号11"},
		{10, 0, "#基础"},
	}
	for _, tc := range cases {
		view := registry.Snapshot().View(CustomAPIPluginID, tc.account, tc.group)
		first := plugin.settingsFor(customAPICacheContext("今天天气怎么样", tc.account, tc.group, view))
		if len(first.commands) != 1 || first.commands[0].Command != tc.want {
			t.Fatalf("account %d group %d commands = %+v, want %q", tc.account, tc.group, first.commands, tc.want)
		}
		second := plugin.settingsFor(customAPICacheContext("今天天气怎么样", tc.account, tc.group, view))
		if len(second.commands) != 1 || second.commands[0].Command != tc.want {
			t.Fatalf("account %d group %d cache hit crossed the key: %+v", tc.account, tc.group, second.commands)
		}
		if &first.commands[0] != &second.commands[0] {
			t.Fatalf("account %d group %d did not reuse its own parse", tc.account, tc.group)
		}
	}
	if entries := customAPICacheEntries(plugin.cache); entries != len(cases) {
		t.Fatalf("cache entries = %d, want %d", entries, len(cases))
	}

	// Two independent registries both start at revision 1. The cache must not
	// treat the shared revision as identity: the raw document decides.
	firstRegistry := customAPICacheRegistry(t, customAPICacheLayers(customAPICacheDocument("#甲")))
	secondRegistry := customAPICacheRegistry(t, customAPICacheLayers(customAPICacheDocument("#乙")))
	firstView := firstRegistry.Snapshot().View(CustomAPIPluginID, 10, 100)
	secondView := secondRegistry.Snapshot().View(CustomAPIPluginID, 10, 100)
	if firstView.Revision() != secondView.Revision() {
		t.Fatalf("test setup revisions differ: %d vs %d", firstView.Revision(), secondView.Revision())
	}
	firstSettings := plugin.settingsFor(customAPICacheContext("今天天气怎么样", 10, 100, firstView))
	if got := firstSettings.commands[0].Command; got != "#甲" {
		t.Fatalf("first registry commands = %q", got)
	}
	secondSettings := plugin.settingsFor(customAPICacheContext("今天天气怎么样", 10, 100, secondView))
	if got := secondSettings.commands[0].Command; got != "#乙" {
		t.Fatalf("second registry commands = %q, want #乙", got)
	}
	if &firstSettings.commands[0] == &secondSettings.commands[0] {
		t.Fatal("different raw documents at the same revision shared one parsed table")
	}
	again := plugin.settingsFor(customAPICacheContext("今天天气怎么样", 10, 100, firstView))
	if again.commands[0].Command != "#甲" || &again.commands[0] == &secondSettings.commands[0] {
		t.Fatalf("returning to the first document reused the second table: %+v", again.commands)
	}
}

type customAPICacheCountingView struct {
	revision uint64
	values   map[string]json.RawMessage
	gets     int
}

func (v *customAPICacheCountingView) Revision() uint64 { return v.revision }

func (v *customAPICacheCountingView) Get(key string) (json.RawMessage, bool) {
	v.gets++
	value, ok := v.values[key]
	if !ok {
		return nil, false
	}
	return append(json.RawMessage(nil), value...), true
}

func TestCustomAPISettingsCacheSkipsUnconfiguredAndDisabledPaths(t *testing.T) {
	plugin := NewCustomAPI(CustomAPIOptions{}).(*customAPIPlugin)
	ctx := func(view sdk.ConfigView) *sdk.Context {
		return customAPICacheContext("今天天气怎么样", 10, 100, view)
	}

	disabled := &customAPICacheCountingView{revision: 5, values: map[string]json.RawMessage{
		"enabled":  json.RawMessage(`false`),
		"commands": json.RawMessage(customAPICacheDocumentN(customAPIMaxCommands)),
	}}
	disabledSettings := plugin.settingsFor(ctx(disabled))
	if disabledSettings.enabled || len(disabledSettings.commands) != 0 || !disabledSettings.valid {
		t.Fatalf("disabled settings = %+v", disabledSettings)
	}
	_ = plugin.settingsFor(ctx(disabled))
	if disabled.gets != 2 {
		t.Fatalf("disabled reads = %d, want one enabled read per message and no commands read", disabled.gets)
	}
	if customAPICacheEntries(plugin.cache) != 0 {
		t.Fatalf("disabled path populated %d cache entries", customAPICacheEntries(plugin.cache))
	}

	unconfigured := &customAPICacheCountingView{revision: 6, values: map[string]json.RawMessage{
		"enabled": json.RawMessage(`true`),
	}}
	unconfiguredSettings := plugin.settingsFor(ctx(unconfigured))
	if !unconfiguredSettings.enabled || len(unconfiguredSettings.commands) != 0 || !unconfiguredSettings.valid {
		t.Fatalf("unconfigured settings = %+v", unconfiguredSettings)
	}
	_ = plugin.settingsFor(ctx(unconfigured))
	if unconfigured.gets != 4 {
		t.Fatalf("unconfigured reads = %d, want the existing enabled+commands read on every message", unconfigured.gets)
	}
	if customAPICacheEntries(plugin.cache) != 0 {
		t.Fatalf("unconfigured path populated %d cache entries", customAPICacheEntries(plugin.cache))
	}
}

func TestCustomAPISettingsCacheExplicitClearAndInvalidWholeList(t *testing.T) {
	plugin := NewCustomAPI(CustomAPIOptions{}).(*customAPIPlugin)

	clearRegistry := customAPICacheRegistry(t, pluginconfig.Layers{Defaults: map[string]any{
		"enabled":  true,
		"commands": json.RawMessage(`[]`),
	}})
	clearView := clearRegistry.Snapshot().View(CustomAPIPluginID, 10, 100)
	clear := plugin.settingsFor(customAPICacheContext("今天天气怎么样", 10, 100, clearView))
	if !clear.valid || len(clear.commands) != 0 {
		t.Fatalf("explicit clear settings = %+v", clear)
	}
	clearAgain := plugin.settingsFor(customAPICacheContext("今天天气怎么样", 10, 100, clearView))
	if !clearAgain.valid || len(clearAgain.commands) != 0 {
		t.Fatalf("explicit clear cache hit settings = %+v", clearAgain)
	}
	if customAPICacheEntries(plugin.cache) != 1 {
		t.Fatalf("explicit clear cache entries = %d", customAPICacheEntries(plugin.cache))
	}

	invalidRegistry := customAPICacheRegistry(t, pluginconfig.Layers{Defaults: map[string]any{
		"enabled":  true,
		"commands": json.RawMessage(`[{"command":"#缺少分类"}]`),
	}})
	invalidView := invalidRegistry.Snapshot().View(CustomAPIPluginID, 10, 100)
	invalid := plugin.settingsFor(customAPICacheContext("今天天气怎么样", 10, 100, invalidView))
	if invalid.valid || len(invalid.commands) != 0 {
		t.Fatalf("invalid list was partially accepted: %+v", invalid)
	}
	invalidAgain := plugin.settingsFor(customAPICacheContext("今天天气怎么样", 10, 100, invalidView))
	if invalidAgain.valid || len(invalidAgain.commands) != 0 {
		t.Fatalf("invalid cache hit was partially accepted: %+v", invalidAgain)
	}
}

func TestCustomAPISettingsCacheLRUByteAndTTLBounds(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	rawA := customAPICacheDocument("#甲")
	rawB := customAPICacheDocument("#乙")
	rawC := customAPICacheDocument("#丙")
	settingsA := customAPICacheDecoded(t, rawA)
	settingsB := customAPICacheDecoded(t, rawB)
	settingsC := customAPICacheDecoded(t, rawC)
	keyA := customAPISettingsCacheKey{revision: 1, account: 10, group: 100}
	keyB := customAPISettingsCacheKey{revision: 1, account: 11, group: 100}
	keyC := customAPISettingsCacheKey{revision: 1, account: 12, group: 100}

	lru := newCustomAPISettingsCache(2, 1<<20, time.Hour, func() time.Time { return now })
	lru.put(keyA, settingsA, []byte(rawA))
	lru.put(keyB, settingsB, []byte(rawB))
	if _, ok := lru.get(keyA, []byte(rawA)); !ok {
		t.Fatal("LRU test setup lost the first entry")
	}
	lru.put(keyC, settingsC, []byte(rawC))
	if _, ok := lru.get(keyB, []byte(rawB)); ok {
		t.Fatal("least recently used entry was retained")
	}
	if _, ok := lru.get(keyA, []byte(rawA)); !ok {
		t.Fatal("recently used entry was evicted")
	}
	if _, ok := lru.get(keyC, []byte(rawC)); !ok {
		t.Fatal("new entry was evicted")
	}

	size := customAPISettingsCacheSize([]byte(rawA), settingsA)
	bytesCache := newCustomAPISettingsCache(10, size, time.Hour, func() time.Time { return now })
	bytesCache.put(keyA, settingsA, []byte(rawA))
	bytesCache.put(keyB, settingsB, []byte(rawB))
	if _, ok := bytesCache.get(keyA, []byte(rawA)); ok {
		t.Fatal("byte cap retained an entry that no longer fits")
	}
	if _, ok := bytesCache.get(keyB, []byte(rawB)); !ok {
		t.Fatal("byte cap evicted the newest entry")
	}
	oversized := newCustomAPISettingsCache(10, 100, time.Hour, func() time.Time { return now })
	oversized.put(keyA, customAPISettings{enabled: true, valid: true}, make([]byte, 32<<10))
	if customAPICacheEntries(oversized) != 0 {
		t.Fatal("oversized document entered the cache")
	}

	ttl := newCustomAPISettingsCache(10, 1<<20, time.Second, func() time.Time { return now })
	ttl.put(keyA, settingsA, []byte(rawA))
	now = now.Add(500 * time.Millisecond)
	if _, ok := ttl.get(keyA, []byte(rawA)); !ok {
		t.Fatal("entry expired before its TTL")
	}
	now = now.Add(2 * time.Second)
	if _, ok := ttl.get(keyA, []byte(rawA)); ok {
		t.Fatal("entry survived its TTL")
	}
	if customAPICacheEntries(ttl) != 0 {
		t.Fatal("expired entry was retained")
	}

	mismatch := newCustomAPISettingsCache(10, 1<<20, time.Hour, func() time.Time { return now })
	mismatch.put(keyA, settingsA, []byte(rawA))
	if _, ok := mismatch.get(keyA, []byte(rawB)); ok {
		t.Fatal("a different commands document matched the same key")
	}
	if customAPICacheEntries(mismatch) != 0 {
		t.Fatal("mismatched entry was retained")
	}
}

func TestCustomAPISettingsCacheConcurrentScenesDoNotMix(t *testing.T) {
	layers := pluginconfig.Layers{
		Defaults: map[string]any{
			"enabled":  true,
			"commands": json.RawMessage(customAPICacheDocument("#默认")),
		},
		Groups: map[string]map[string]any{
			"100":        {"commands": json.RawMessage(customAPICacheDocument("#群100"))},
			"200":        {"commands": json.RawMessage(customAPICacheDocument("#群200"))},
			"11:default": {"commands": json.RawMessage(customAPICacheDocument("#账号11"))},
			"11:200":     {"commands": json.RawMessage(customAPICacheDocument("#账号11群200"))},
		},
	}
	registry := customAPICacheRegistry(t, layers)
	plugin := NewCustomAPI(CustomAPIOptions{}).(*customAPIPlugin)

	type scene struct {
		account, group int64
		want           string
	}
	scenes := []scene{
		{10, 100, "#群100"},
		{10, 200, "#群200"},
		{11, 100, "#群100"},
		{11, 200, "#账号11群200"},
		{10, 0, "#默认"},
	}
	var wait sync.WaitGroup
	errs := make(chan string, len(scenes))
	for _, item := range scenes {
		item := item
		view := registry.Snapshot().View(CustomAPIPluginID, item.account, item.group)
		wait.Add(1)
		go func() {
			defer wait.Done()
			for index := 0; index < 100; index++ {
				settings := plugin.settingsFor(customAPICacheContext("今天天气怎么样", item.account, item.group, view))
				if len(settings.commands) != 1 || settings.commands[0].Command != item.want {
					errs <- fmt.Sprintf("account %d group %d got %+v, want %s", item.account, item.group, settings.commands, item.want)
					return
				}
			}
		}()
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

type customAPICacheProvider struct {
	mu       sync.Mutex
	calls    int
	segments map[string]sdk.Segment
}

func (p *customAPICacheProvider) Emoji(_ context.Context, category string) (sdk.Segment, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	segment, ok := p.segments[category]
	if !ok {
		return sdk.Segment{}, ErrEmojiCategoryEmpty
	}
	return segment, nil
}

func (p *customAPICacheProvider) EmojiCategories() []string { return []string{"猫图"} }

func (p *customAPICacheProvider) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func TestCustomAPISettingsCacheKeepsReservationAndProviderPerRequest(t *testing.T) {
	document := customAPICacheDocument("#缓存01", "#缓存02", "早上好")
	registry := customAPICacheRegistry(t, customAPICacheLayers(document))
	view := registry.Snapshot().View(CustomAPIPluginID, 10, 100)
	red := sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, colorRGBA(200, 0, 0)))
	blue := sdk.ImagePNG(emojiLibraryPNG(t, 2, 2, colorRGBA(0, 0, 200)))
	providerA := &customAPICacheProvider{segments: map[string]sdk.Segment{"猫图": red}}
	providerB := &customAPICacheProvider{segments: map[string]sdk.Segment{"猫图": blue}}
	reservedMorning := true
	plugin := NewCustomAPI(CustomAPIOptions{
		EmojiForAccount: func(accountID int64) EmojiProvider {
			if accountID == 11 {
				return providerB
			}
			return providerA
		},
		Reserved: func(command string) bool {
			return command == "早上好" && reservedMorning
		},
	}).(*customAPIPlugin)

	// Ordinary miss first, so the following replies all use a cached table.
	if result, err := plugin.handle(context.Background(), customAPICacheContext("今天天气怎么样", 10, 100, view)); err != nil || result != sdk.Next {
		t.Fatalf("ordinary miss = %v, %v", result, err)
	}
	senderA := &fortuneReplyCapture{}
	ctxA := customAPICacheContext("#缓存01", 10, 100, view)
	ctxA.Sender = senderA
	if result, err := plugin.handle(context.Background(), ctxA); err != nil || result != sdk.Stop {
		t.Fatalf("account 10 hit = %v, %v", result, err)
	}
	if len(senderA.outgoing) != 1 {
		t.Fatalf("account 10 replies = %d", len(senderA.outgoing))
	}
	senderB := &fortuneReplyCapture{}
	ctxB := customAPICacheContext("#缓存01", 11, 100, view)
	ctxB.Sender = senderB
	if result, err := plugin.handle(context.Background(), ctxB); err != nil || result != sdk.Stop {
		t.Fatalf("account 11 hit = %v, %v", result, err)
	}
	if len(senderB.outgoing) != 1 {
		t.Fatalf("account 11 replies = %d", len(senderB.outgoing))
	}
	if providerA.callCount() != 1 || providerB.callCount() != 1 {
		t.Fatalf("provider calls = %d/%d, want one per account request", providerA.callCount(), providerB.callCount())
	}

	// The reserved answer is recomputed per request even with the same cached
	// table; it must be silent and must not reach either provider.
	senderReserved := &fortuneReplyCapture{}
	ctxReserved := customAPICacheContext("早上好", 10, 100, view)
	ctxReserved.Sender = senderReserved
	if result, err := plugin.handle(context.Background(), ctxReserved); err != nil || result != sdk.Next {
		t.Fatalf("reserved hit = %v, %v", result, err)
	}
	if len(senderReserved.outgoing) != 0 || providerA.callCount() != 1 {
		t.Fatalf("reserved replied or called provider: replies=%d calls=%d", len(senderReserved.outgoing), providerA.callCount())
	}
	reservedMorning = false
	senderNowFree := &fortuneReplyCapture{}
	ctxNowFree := customAPICacheContext("早上好", 10, 100, view)
	ctxNowFree.Sender = senderNowFree
	if result, err := plugin.handle(context.Background(), ctxNowFree); err != nil || result != sdk.Stop {
		t.Fatalf("released reservation = %v, %v", result, err)
	}
	if len(senderNowFree.outgoing) != 1 || providerA.callCount() != 2 {
		t.Fatalf("released reservation replies=%d calls=%d", len(senderNowFree.outgoing), providerA.callCount())
	}
}

func colorRGBA(r, g, b uint8) color.RGBA {
	return color.RGBA{R: r, G: g, B: b, A: 255}
}
