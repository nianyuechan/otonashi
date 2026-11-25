package logier_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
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
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

// accountLibraryFixture builds two independent synthetic libraries. Every
// category either exists in both libraries with different bytes or exists in
// exactly one of them, so a cross-account leak is visible as the wrong bytes.
type accountLibraryFixture struct {
	rootA, rootB                   string
	aDefault, aAqua, aCustom, aCat []byte
	bDefault, bAqua, bWhite, bDog  []byte
}

func newAccountLibraryFixture(t *testing.T) accountLibraryFixture {
	t.Helper()
	fixture := accountLibraryFixture{rootA: t.TempDir(), rootB: t.TempDir()}
	fixture.aDefault = emojiLibraryE2EPNG(t, 220, 40, 40)
	fixture.aAqua = emojiLibraryE2EPNG(t, 40, 220, 40)
	fixture.aCustom = emojiLibraryE2EPNG(t, 40, 40, 220)
	fixture.aCat = emojiLibraryE2EPNG(t, 220, 220, 40)
	fixture.bDefault = emojiLibraryE2EPNG(t, 240, 60, 60)
	fixture.bAqua = emojiLibraryE2EPNG(t, 60, 240, 60)
	fixture.bWhite = emojiLibraryE2EPNG(t, 60, 60, 240)
	fixture.bDog = emojiLibraryE2EPNG(t, 240, 240, 60)

	for name, data := range map[string][]byte{
		"images/a-default.png": fixture.aDefault,
		"images/a-aqua.png":    fixture.aAqua,
		"images/a-custom.png":  fixture.aCustom,
		"images/a-cat.png":     fixture.aCat,
	} {
		writeEmojiLibraryTestFile(t, fixture.rootA, name, data)
	}
	for name, data := range map[string][]byte{
		"images/b-default.png": fixture.bDefault,
		"images/b-aqua.png":    fixture.bAqua,
		"images/b-white.png":   fixture.bWhite,
		"images/b-dog.png":     fixture.bDog,
	} {
		writeEmojiLibraryTestFile(t, fixture.rootB, name, data)
	}
	writeEmojiLibraryTestFile(t, fixture.rootA, "manifest.json", []byte(`{
	  "version": 1,
	  "categories": {
	    "default": ["images/a-default.png"],
	    "阿夸": ["images/a-aqua.png"],
	    "自定义": ["images/a-custom.png"],
	    "猫图": ["images/a-cat.png"]
	  }
	}`))
	writeEmojiLibraryTestFile(t, fixture.rootB, "manifest.json", []byte(`{
	  "version": 1,
	  "categories": {
	    "default": ["images/b-default.png"],
	    "阿夸": ["images/b-aqua.png"],
	    "白圣女": ["images/b-white.png"],
	    "狗图": ["images/b-dog.png"]
	  }
	}`))
	return fixture
}

func (f accountLibraryFixture) libraries(t *testing.T) (*logier.EmojiLibrary, *logier.EmojiLibrary) {
	t.Helper()
	libraryA, err := logier.LoadEmojiLibrary(logier.EmojiLibraryOptions{Root: f.rootA})
	if err != nil {
		t.Fatalf("load library A: %v", err)
	}
	libraryB, err := logier.LoadEmojiLibrary(logier.EmojiLibraryOptions{Root: f.rootB})
	if err != nil {
		t.Fatalf("load library B: %v", err)
	}
	return libraryA, libraryB
}

// accountProviderTable is the selector a test hands to the option layer. It
// records one call per account so the tests can prove the plugins select once
// per accepted event, and it returns an untyped nil interface for an account
// that deliberately has no material.
type accountProviderTable struct {
	mu    sync.Mutex
	byID  map[int64]logier.EmojiProvider
	calls map[int64]int
}

func newAccountProviderTable(providers map[int64]logier.EmojiProvider) *accountProviderTable {
	return &accountProviderTable{byID: providers, calls: make(map[int64]int, len(providers))}
}

func (t *accountProviderTable) selector(accountID int64) logier.EmojiProvider {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.calls[accountID]++
	return t.byID[accountID]
}

func (t *accountProviderTable) callsFor(accountID int64) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.calls[accountID]
}

func (t *accountProviderTable) totalCalls() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	total := 0
	for _, count := range t.calls {
		total += count
	}
	return total
}

func newAccountManager(t *testing.T, sender *captureSender, layers map[string]pluginconfig.Layers, plugins ...sdk.Plugin) *pluginmanager.Manager {
	t.Helper()
	registry, err := pluginconfig.New(layers)
	if err != nil {
		t.Fatal(err)
	}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{Config: registry})
	for _, plugin := range plugins {
		if err := manager.Register(plugin); err != nil {
			t.Fatal(err)
		}
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Stop(ctx); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
	})
	return manager
}

// accountTextEvent builds one group message for an explicit bot account. The
// existing helpers hard-code SelfID 10, and these tests must vary it.
func accountTextEvent(selfID, groupID, userID int64, text string) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "group", SelfID: selfID,
		UserID: userID, GroupID: groupID, MessageID: 700 + userID,
		Message: []message.Segment{message.Text(text)},
		Sender:  event.Sender{UserID: userID, Nickname: "账号图库测试员", Card: "群名片"},
	}
}

func latestReplyText(t *testing.T, sender *captureSender) string {
	t.Helper()
	outgoing := sender.snapshot()
	if len(outgoing) == 0 {
		t.Fatal("latestReplyText: no reply recorded")
	}
	return lastOutgoingText(outgoing[len(outgoing)-1])
}

func latestReplyImageBytes(t *testing.T, sender *captureSender) []byte {
	t.Helper()
	outgoing := sender.snapshot()
	if len(outgoing) == 0 {
		t.Fatalf("no reply recorded")
	}
	segment := segmentOf(outgoing[len(outgoing)-1], 0)
	if segment.Type != "image" {
		t.Fatalf("reply segment = %+v, want one inline image", segment)
	}
	file, _ := segment.Data["file"].(string)
	payload, ok := strings.CutPrefix(file, "base64://")
	if !ok {
		t.Fatalf("image file = %q, want base64://", file)
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatalf("decode inline image: %v", err)
	}
	return data
}

func assertReplyCount(t *testing.T, sender *captureSender, want int) {
	t.Helper()
	if got := len(sender.snapshot()); got != want {
		t.Fatalf("reply count = %d, want %d", got, want)
	}
}

func TestPokeSelectsOneProviderPerAccount(t *testing.T) {
	fixture := newAccountLibraryFixture(t)
	libraryA, libraryB := fixture.libraries(t)
	legacy := &fakeEmoji{}
	table := newAccountProviderTable(map[int64]logier.EmojiProvider{10: libraryA, 11: libraryB})

	sender := &captureSender{}
	manager := newAccountManager(t, sender, map[string]pluginconfig.Layers{logier.PluginID: {}}, logier.New(logier.Options{
		// 0.0 floors the rate check into the image branch without touching the text
		// provider; Emoji is the legacy provider that the selector must override.
		Rand:            func() float64 { return 0 },
		Emoji:           legacy,
		EmojiForAccount: table.selector,
	}))

	// Same command, same group, two accounts: the poke image of each account's
	// own library must be sent, with no cross-leak.
	if err := manager.HandleEvent(context.Background(), pokeEvent(10, 20, 100, 10)); err != nil {
		t.Fatal(err)
	}
	if got := latestReplyImageBytes(t, sender); !bytes.Equal(got, fixture.aDefault) {
		t.Fatalf("account 10 poke used %d bytes, want library A default", len(got))
	}
	if err := manager.HandleEvent(context.Background(), pokeEvent(11, 20, 100, 11)); err != nil {
		t.Fatal(err)
	}
	if got := latestReplyImageBytes(t, sender); !bytes.Equal(got, fixture.bDefault) {
		t.Fatalf("account 11 poke used %d bytes, want library B default", len(got))
	}
	if legacy.count() != 0 {
		t.Fatalf("legacy provider was called %d times while a selector was active", legacy.count())
	}
	if table.callsFor(10) != 1 || table.callsFor(11) != 1 {
		t.Fatalf("selector calls = %d/%d, want one per accepted event", table.callsFor(10), table.callsFor(11))
	}

	// An account with no mapping is an authoritative "no material" state: accurate
	// text, no placeholder, no other account's image.
	before := len(sender.snapshot())
	if err := manager.HandleEvent(context.Background(), pokeEvent(12, 20, 100, 12)); err != nil {
		t.Fatal(err)
	}
	assertReplyCount(t, sender, before+1)
	if got := latestReplyText(t, sender); got != "[logier] 当前账号没有可用的表情素材" {
		t.Fatalf("account 12 poke text = %q", got)
	}
	if legacy.count() != 0 || table.callsFor(12) != 1 {
		t.Fatalf("account 12 called legacy=%d selector=%d", legacy.count(), table.callsFor(12))
	}

	// A non-positive account id never reaches a provider at all.
	before = len(sender.snapshot())
	if err := manager.HandleEvent(context.Background(), pokeEvent(0, 20, 100, 0)); err != nil {
		t.Fatal(err)
	}
	assertReplyCount(t, sender, before)
	if table.callsFor(0) != 0 {
		t.Fatalf("invalid account reached the selector %d times", table.callsFor(0))
	}
}

func TestEmojiHubSelectsOneProviderPerAccount(t *testing.T) {
	fixture := newAccountLibraryFixture(t)
	libraryA, libraryB := fixture.libraries(t)
	legacy := &fakeEmoji{}
	table := newAccountProviderTable(map[int64]logier.EmojiProvider{10: libraryA, 11: libraryB})

	sender := &captureSender{}
	manager := newAccountManager(t, sender, map[string]pluginconfig.Layers{
		logier.EmojiHubPluginID: {
			Defaults: map[string]any{
				"blacklist": []any{map[string]any{"group": "200", "categories": []any{"阿夸"}}},
			},
			Groups: map[string]map[string]any{"300": {"custom_rate": 1.0}},
		},
	}, logier.NewEmojiHub(logier.EmojiHubOptions{
		Rand:            func(int) int { return 0 },
		Emoji:           legacy,
		EmojiForAccount: table.selector,
	}))

	events := 0
	send := func(selfID, groupID, userID int64, text string) {
		t.Helper()
		events++
		if err := manager.HandleEvent(context.Background(), accountTextEvent(selfID, groupID, userID, text)); err != nil {
			t.Fatal(err)
		}
	}

	// Same category, two accounts: the bytes must come from the account that
	// asked. The category list is not involved here.
	send(10, 100, 20, "#阿夸")
	if got := latestReplyImageBytes(t, sender); !bytes.Equal(got, fixture.aAqua) {
		t.Fatalf("account 10 阿夸 used %d bytes, want library A", len(got))
	}
	send(11, 100, 21, "#阿夸")
	if got := latestReplyImageBytes(t, sender); !bytes.Equal(got, fixture.bAqua) {
		t.Fatalf("account 11 阿夸 used %d bytes, want library B", len(got))
	}

	// A category only one library owns is a sparse miss for the other account.
	send(10, 100, 22, "#白圣女")
	if got := latestReplyText(t, sender); got != "该表情分类暂无本地素材。" {
		t.Fatalf("account 10 白圣女 text = %q", got)
	}
	send(11, 100, 23, "#白圣女")
	if got := latestReplyImageBytes(t, sender); !bytes.Equal(got, fixture.bWhite) {
		t.Fatalf("account 11 白圣女 used %d bytes, want library B", len(got))
	}

	// General repository: the candidate pool and the image must both come from
	// this event's provider. A advertises only 阿夸 among the 21 index categories,
	// so a split selection would leak B's 阿夸 bytes.
	send(10, 100, 24, "#表情包")
	if got := latestReplyImageBytes(t, sender); !bytes.Equal(got, fixture.aAqua) {
		t.Fatalf("account 10 repository used %d bytes, want library A 阿夸", len(got))
	}

	// The blacklist keeps working: group 200 bans 阿夸, so even a library that
	// owns it answers with the disabled text before any provider call.
	send(11, 200, 25, "#阿夸")
	if got := latestReplyText(t, sender); got != "该表情分类已被禁用。" {
		t.Fatalf("blacklisted 阿夸 text = %q", got)
	}

	// custom_rate=1 in group 300 selects the 自定义 category, still through the
	// event's own provider: A owns it, B does not.
	send(10, 300, 26, "#表情包")
	if got := latestReplyImageBytes(t, sender); !bytes.Equal(got, fixture.aCustom) {
		t.Fatalf("account 10 custom branch used %d bytes, want library A 自定义", len(got))
	}
	send(11, 300, 27, "#表情包")
	if got := latestReplyText(t, sender); got != "自定义表情素材暂不可用。" {
		t.Fatalf("account 11 custom branch text = %q", got)
	}

	// The explicit custom command follows the same sparse rule.
	send(10, 100, 28, "#自定义表情包")
	if got := latestReplyImageBytes(t, sender); !bytes.Equal(got, fixture.aCustom) {
		t.Fatalf("account 10 自定义表情包 used %d bytes, want library A", len(got))
	}
	send(11, 100, 29, "#自定义表情包")
	if got := latestReplyText(t, sender); got != "自定义表情素材暂不可用。" {
		t.Fatalf("account 11 自定义表情包 text = %q", got)
	}

	// Unmapped account: account-scoped text, never the build-level text and never
	// another library.
	send(12, 100, 30, "#阿夸")
	if got := latestReplyText(t, sender); got != "当前账号没有可用的表情素材。" {
		t.Fatalf("account 12 text = %q", got)
	}
	if strings.Contains(latestReplyText(t, sender), "当前构建未内置离线素材") {
		t.Fatal("account 12 reused the whole-build no-material text")
	}

	if legacy.count() != 0 {
		t.Fatalf("legacy provider was called %d times", legacy.count())
	}
	if table.totalCalls() != events {
		t.Fatalf("selector calls = %d, want one per event (%d)", table.totalCalls(), events)
	}
}

func TestCustomAPISelectsOneProviderPerAccount(t *testing.T) {
	fixture := newAccountLibraryFixture(t)
	libraryA, libraryB := fixture.libraries(t)
	legacy := &fakeEmoji{}
	table := newAccountProviderTable(map[int64]logier.EmojiProvider{10: libraryA, 11: libraryB})

	sender := &captureSender{}
	manager := newAccountManager(t, sender, map[string]pluginconfig.Layers{
		logier.CustomAPIPluginID: {
			Defaults: map[string]any{
				"enabled": true,
				"commands": []any{
					map[string]any{"command": "#猫图", "category": "猫图"},
					map[string]any{"command": "#狗图", "category": "狗图"},
				},
			},
			Groups: map[string]map[string]any{"400": {"enabled": false}},
		},
	}, logier.NewCustomAPI(logier.CustomAPIOptions{
		Emoji:           legacy,
		EmojiForAccount: table.selector,
	}))

	events := 0
	send := func(selfID, groupID, userID int64, text string) {
		t.Helper()
		events++
		if err := manager.HandleEvent(context.Background(), accountTextEvent(selfID, groupID, userID, text)); err != nil {
			t.Fatal(err)
		}
	}

	// Same literal, same group, two accounts: only the asking account's category
	// exists, so the other account gets the accurate missing text.
	send(10, 100, 20, "#猫图")
	if got := latestReplyImageBytes(t, sender); !bytes.Equal(got, fixture.aCat) {
		t.Fatalf("account 10 #猫图 used %d bytes, want library A 猫图", len(got))
	}
	send(10, 100, 21, "#狗图")
	if got := latestReplyText(t, sender); got != "该图片指令的素材分类暂无可用图片。" {
		t.Fatalf("account 10 #狗图 text = %q", got)
	}
	send(11, 100, 22, "#狗图")
	if got := latestReplyImageBytes(t, sender); !bytes.Equal(got, fixture.bDog) {
		t.Fatalf("account 11 #狗图 used %d bytes, want library B 狗图", len(got))
	}

	// The bounded directory lists exactly what the current account can serve.
	send(10, 100, 23, "#图片指令")
	directoryA := latestReplyText(t, sender)
	if !strings.Contains(directoryA, "· #猫图") || strings.Contains(directoryA, "#狗图") || !strings.Contains(directoryA, "共 1 条") {
		t.Fatalf("account 10 directory = %q", directoryA)
	}
	send(11, 100, 24, "#图片指令")
	directoryB := latestReplyText(t, sender)
	if !strings.Contains(directoryB, "· #狗图") || strings.Contains(directoryB, "#猫图") || !strings.Contains(directoryB, "共 1 条") {
		t.Fatalf("account 11 directory = %q", directoryB)
	}

	// Unmapped account: accurate single-command text and the configured-but-empty
	// directory state, with no borrowed material.
	send(12, 100, 25, "#猫图")
	if got := latestReplyText(t, sender); got != "当前账号没有可用的图片指令素材。" {
		t.Fatalf("account 12 #猫图 text = %q", got)
	}
	send(12, 100, 26, "#图片指令")
	if got := latestReplyText(t, sender); got != "已配置的图片指令暂无可发送素材。" {
		t.Fatalf("account 12 directory = %q", got)
	}

	// A disabled layer stays silent even though material exists.
	before := len(sender.snapshot())
	send(10, 400, 27, "#猫图")
	assertReplyCount(t, sender, before)

	if legacy.count() != 0 {
		t.Fatalf("legacy provider was called %d times", legacy.count())
	}
	// The disabled layer returns sdk.Next before any provider selection, so one
	// sent event deliberately does not reach the selector.
	if table.totalCalls() != events-1 {
		t.Fatalf("selector calls = %d, want one per enabled event (%d)", table.totalCalls(), events-1)
	}
}

// TestAccountSelectorReservationStillWins proves the reservation check keeps
// running before the material provider: a literal owned by another message rule
// stays silent even when the account has material for it.
func TestAccountSelectorReservationStillWins(t *testing.T) {
	fixture := newAccountLibraryFixture(t)
	libraryA, _ := fixture.libraries(t)
	material := &fakeEmoji{}
	table := newAccountProviderTable(map[int64]logier.EmojiProvider{10: libraryA})

	sender := &captureSender{}
	manager := newAccountManager(t, sender, map[string]pluginconfig.Layers{
		logier.CustomAPIPluginID: {
			Defaults: map[string]any{
				"enabled":  true,
				"commands": []any{map[string]any{"command": "#猫图", "category": "猫图"}},
			},
		},
	}, logier.NewCustomAPI(logier.CustomAPIOptions{
		Emoji:           material,
		EmojiForAccount: table.selector,
		Reserved:        func(command string) bool { return command == "#猫图" },
	}))

	if err := manager.HandleEvent(context.Background(), accountTextEvent(10, 100, 20, "#猫图")); err != nil {
		t.Fatal(err)
	}
	assertReplyCount(t, sender, 0)
	if material.count() != 0 {
		t.Fatalf("reserved literal called the provider %d times", material.count())
	}
}

// TestAccountSelectorNeverFallsBackToLegacyOrPlaceholder pins the authoritative
// nil: with a selector configured, an account without material must not borrow
// opts.Emoji, the poke placeholder or the build-level texts.
func TestAccountSelectorNeverFallsBackToLegacyOrPlaceholder(t *testing.T) {
	legacy := &fakeEmoji{}
	table := newAccountProviderTable(nil)

	t.Run("poke", func(t *testing.T) {
		sender := &captureSender{}
		manager := newAccountManager(t, sender, map[string]pluginconfig.Layers{logier.PluginID: {}}, logier.New(logier.Options{
			Rand:            func() float64 { return 0 },
			Emoji:           legacy,
			EmojiForAccount: table.selector,
		}))
		if err := manager.HandleEvent(context.Background(), pokeEvent(10, 20, 100, 10)); err != nil {
			t.Fatal(err)
		}
		if got := latestReplyText(t, sender); got != "[logier] 当前账号没有可用的表情素材" {
			t.Fatalf("poke text = %q", got)
		}
		if len(sender.snapshot()[0].Message) != 1 || segmentOf(sender.snapshot()[0], 0).Type != "text" {
			t.Fatalf("poke reply = %+v, want one text segment", sender.snapshot()[0].Message)
		}
	})

	t.Run("emojihub", func(t *testing.T) {
		sender := &captureSender{}
		manager := newAccountManager(t, sender, map[string]pluginconfig.Layers{logier.EmojiHubPluginID: {}}, logier.NewEmojiHub(logier.EmojiHubOptions{
			Emoji:           legacy,
			EmojiForAccount: table.selector,
		}))
		if err := manager.HandleEvent(context.Background(), accountTextEvent(10, 100, 20, "#阿夸")); err != nil {
			t.Fatal(err)
		}
		if got := latestReplyText(t, sender); got != "当前账号没有可用的表情素材。" {
			t.Fatalf("emojihub text = %q", got)
		}
	})

	t.Run("customapi", func(t *testing.T) {
		sender := &captureSender{}
		manager := newAccountManager(t, sender, map[string]pluginconfig.Layers{
			logier.CustomAPIPluginID: {Defaults: map[string]any{
				"enabled":  true,
				"commands": []any{map[string]any{"command": "#猫图", "category": "猫图"}},
			}},
		}, logier.NewCustomAPI(logier.CustomAPIOptions{
			Emoji:           legacy,
			EmojiForAccount: table.selector,
		}))
		if err := manager.HandleEvent(context.Background(), accountTextEvent(10, 100, 20, "#猫图")); err != nil {
			t.Fatal(err)
		}
		if got := latestReplyText(t, sender); got != "当前账号没有可用的图片指令素材。" {
			t.Fatalf("customapi text = %q", got)
		}
	})

	if legacy.count() != 0 {
		t.Fatalf("legacy provider was called %d times across all three slices", legacy.count())
	}
	if table.totalCalls() != 3 {
		t.Fatalf("selector calls = %d, want one per slice event", table.totalCalls())
	}
}

// TestLegacyProviderWiringIsUnchangedWhenNoSelector pins the old constructor
// calls: no selector means the injected provider, and a zero-value construction
// keeps the documented default (poke placeholder, emojihub build-level text,
// customapi missing-material text).
func TestLegacyProviderWiringIsUnchangedWhenNoSelector(t *testing.T) {
	t.Run("poke injected provider", func(t *testing.T) {
		sender := &captureSender{}
		emoji := &fakeEmoji{}
		manager := newAccountManager(t, sender, map[string]pluginconfig.Layers{logier.PluginID: {}}, logier.New(logier.Options{
			Emoji: emoji,
		}))
		if err := manager.HandleEvent(context.Background(), pokeEvent(10, 20, 100, 10)); err != nil {
			t.Fatal(err)
		}
		if got := latestReplyImageBytes(t, sender); !bytes.Equal(got, emojiHubTestImage()) {
			t.Fatalf("legacy poke image = %d bytes, want the injected provider image", len(got))
		}
		if emoji.count() != 1 {
			t.Fatalf("legacy provider calls = %d, want 1", emoji.count())
		}
	})

	t.Run("poke placeholder", func(t *testing.T) {
		sender := &captureSender{}
		manager := newAccountManager(t, sender, map[string]pluginconfig.Layers{logier.PluginID: {}}, logier.New(logier.Options{}))
		if err := manager.HandleEvent(context.Background(), pokeEvent(10, 20, 100, 10)); err != nil {
			t.Fatal(err)
		}
		payload := latestReplyImageBytes(t, sender)
		config, format, err := image.DecodeConfig(bytes.NewReader(payload))
		if err != nil || format != "png" {
			t.Fatalf("placeholder image is not a png: %v", err)
		}
		if config.Width != 96 || config.Height != 96 {
			t.Fatalf("placeholder size = %dx%d, want 96x96", config.Width, config.Height)
		}
	})

	t.Run("emojihub default", func(t *testing.T) {
		sender := &captureSender{}
		manager := newAccountManager(t, sender, map[string]pluginconfig.Layers{logier.EmojiHubPluginID: {}}, logier.NewEmojiHub(logier.EmojiHubOptions{}))
		if err := manager.HandleEvent(context.Background(), accountTextEvent(10, 100, 20, "#阿夸")); err != nil {
			t.Fatal(err)
		}
		if got := latestReplyText(t, sender); got != logier.EmojiHubUnavailableText {
			t.Fatalf("emojihub default text = %q", got)
		}
	})

	t.Run("customapi default", func(t *testing.T) {
		sender := &captureSender{}
		manager := newAccountManager(t, sender, map[string]pluginconfig.Layers{
			logier.CustomAPIPluginID: {Defaults: map[string]any{
				"commands": []any{map[string]any{"command": "#猫图", "category": "猫图"}},
			}},
		}, logier.NewCustomAPI(logier.CustomAPIOptions{}))
		if err := manager.HandleEvent(context.Background(), accountTextEvent(10, 100, 20, "#猫图")); err != nil {
			t.Fatal(err)
		}
		if got := latestReplyText(t, sender); got != "该图片指令的素材分类暂无可用图片。" {
			t.Fatalf("customapi default text = %q", got)
		}
		if err := manager.HandleEvent(context.Background(), accountTextEvent(10, 100, 21, "#图片指令")); err != nil {
			t.Fatal(err)
		}
		if got := latestReplyText(t, sender); got != "已配置的图片指令暂无可发送素材。" {
			t.Fatalf("customapi default directory = %q", got)
		}
	})
}

// TestAccountSelectorStaysLocalUnderInterleavedEvents runs poke and emojihub
// against one shared selector from several goroutines. Each group id maps to
// exactly one expected image, so any cross-account or cross-slice leak fails.
func TestAccountSelectorStaysLocalUnderInterleavedEvents(t *testing.T) {
	fixture := newAccountLibraryFixture(t)
	libraryA, libraryB := fixture.libraries(t)
	table := newAccountProviderTable(map[int64]logier.EmojiProvider{10: libraryA, 11: libraryB})

	sender := &captureSender{}
	manager := newAccountManager(t, sender, map[string]pluginconfig.Layers{
		logier.PluginID:         {},
		logier.EmojiHubPluginID: {},
	},
		logier.New(logier.Options{Rand: func() float64 { return 0 }, EmojiForAccount: table.selector}),
		logier.NewEmojiHub(logier.EmojiHubOptions{Rand: func(int) int { return 0 }, EmojiForAccount: table.selector}),
	)

	type job struct {
		event *event.Event
		want  []byte
	}
	jobs := []job{
		{pokeEvent(10, 20, 110, 10), fixture.aDefault},
		{pokeEvent(11, 20, 210, 11), fixture.bDefault},
		{accountTextEvent(10, 120, 20, "#阿夸"), fixture.aAqua},
		{accountTextEvent(11, 220, 20, "#阿夸"), fixture.bAqua},
	}

	const rounds = 6
	var wait sync.WaitGroup
	errs := make(chan error, len(jobs)*rounds)
	for worker := 0; worker < len(jobs); worker++ {
		wait.Add(1)
		go func(worker int) {
			defer wait.Done()
			for round := 0; round < rounds; round++ {
				if err := manager.HandleEvent(context.Background(), jobs[worker].event); err != nil {
					errs <- err
					return
				}
			}
		}(worker)
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	wanted := map[int64][]byte{110: fixture.aDefault, 210: fixture.bDefault, 120: fixture.aAqua, 220: fixture.bAqua}
	outgoing := sender.snapshot()
	if len(outgoing) != len(jobs)*rounds {
		t.Fatalf("replies = %d, want %d", len(outgoing), len(jobs)*rounds)
	}
	for _, reply := range outgoing {
		want, ok := wanted[reply.GroupID]
		if !ok {
			t.Fatalf("unexpected reply target %+v", reply)
		}
		segment := segmentOf(reply, 0)
		if segment.Type != "image" {
			t.Fatalf("reply to group %d = %+v, want an image", reply.GroupID, segment)
		}
		file, _ := segment.Data["file"].(string)
		payload, _ := strings.CutPrefix(file, "base64://")
		data, err := base64.StdEncoding.DecodeString(payload)
		if err != nil {
			t.Fatalf("decode reply image: %v", err)
		}
		if !bytes.Equal(data, want) {
			t.Fatalf("group %d got %d bytes from another account's library", reply.GroupID, len(data))
		}
	}
	if table.totalCalls() != len(jobs)*rounds {
		t.Fatalf("selector calls = %d, want one per event", table.totalCalls())
	}
}
