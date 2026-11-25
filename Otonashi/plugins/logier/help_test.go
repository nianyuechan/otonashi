package logier_test

import (
	"context"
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

type helpActive struct {
	mu      sync.Mutex
	enabled map[string]bool
	missing bool
	calls   []string
}

func (h *helpActive) Active(pluginID string, accountID, groupID int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, pluginID)
	if h.missing {
		return false
	}
	return h.enabled[pluginID]
}

func allHelpFeatures() map[string]bool {
	return map[string]bool{
		logier.FortunePluginID:  true,
		logier.SignPluginID:     true,
		logier.MarryPluginID:    true,
		logier.SuanGuaPluginID:  true,
		logier.EmojiHubPluginID: true,
		logier.HelloPluginID:    true,
		logier.CPMakerPluginID:  true,
		logier.PluginID:         true,
		logier.WelcomePluginID:  true,
		logier.ExitPluginID:     true,
		logier.TarotPluginID:    true,
		"deer.core":             true,
	}
}

func newHelpManager(t *testing.T, sender *captureSender, active logier.HelpAvailability, defaults map[string]any, renderer sdk.Renderer) (*pluginmanager.Manager, *pluginconfig.Registry) {
	t.Helper()
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.HelpPluginID: {Defaults: defaults},
	})
	if err != nil {
		t.Fatal(err)
	}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{
		Config: registry, Render: renderer,
	})
	if err := manager.Register(logier.NewHelp(logier.HelpOptions{Active: active})); err != nil {
		t.Fatal(err)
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
	return manager, registry
}

func helpGroupEvent(text string) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "group", SelfID: 10,
		UserID: 20, GroupID: 100, MessageID: 700, Message: []message.Segment{message.Text(text)},
		Sender: event.Sender{UserID: 20, Nickname: "测试员", Card: "群名片20"},
	}
}

func helpPrivateEvent(text string) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "private", SelfID: 10,
		UserID: 20, MessageID: 701, Message: []message.Segment{message.Text(text)},
		Sender: event.Sender{UserID: 20, Nickname: "私聊测试员"},
	}
}

func TestHelpAllAliasesAndCommandSuffixes(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newHelpManager(t, sender, &helpActive{enabled: allHelpFeatures()}, nil, renderer)

	prefixes := []string{"logier", "鸢尾花", "yuanweihua", "iris", "鸢尾", "yuanwei"}
	suffixes := []string{"帮助", "help", "指令", "菜单", "命令"}
	for _, prefix := range prefixes {
		for _, suffix := range suffixes {
			for _, hash := range []string{"", "#"} {
				text := hash + prefix + suffix
				if err := manager.HandleEvent(context.Background(), helpGroupEvent(text)); err != nil {
					t.Fatalf("HandleEvent(%q) error = %v", text, err)
				}
			}
		}
	}
	if got := len(sender.snapshot()); got != len(prefixes)*len(suffixes)*2 {
		t.Fatalf("alias replies = %d", got)
	}

	// The legacy regex has exactly one optional #, no internal whitespace,
	// no case folding and no trailing text.
	for _, text := range []string{"#logier 帮助", "Logier帮助", "#帮助logier", "##帮助", "logier帮助我", "帮助"} {
		before := len(sender.snapshot())
		if err := manager.HandleEvent(context.Background(), helpGroupEvent(text)); err != nil {
			t.Fatalf("HandleEvent(%q) error = %v", text, err)
		}
		if after := len(sender.snapshot()); after != before {
			t.Fatalf("invalid command %q replied", text)
		}
	}
}

func TestHelpShowsOnlyActiveFeaturesAndCurrentScene(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	active := allHelpFeatures()
	active[logier.FortunePluginID] = false
	manager, _ := newHelpManager(t, sender, &helpActive{enabled: active}, nil, renderer)

	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#logier帮助")); err != nil {
		t.Fatal(err)
	}
	html := renderer.last().HTML
	if strings.Contains(html, "今日运势") {
		t.Fatalf("disabled fortune appeared in menu: %s", html)
	}
	for _, want := range []string{"签到", "算一卦", "表情包", "鹿榜", "帮鹿", "#塔罗牌 / #塔罗", "#占卜", "#彩虹塔罗牌"} {
		if !strings.Contains(html, want) {
			t.Fatalf("menu missing %q", want)
		}
	}
	if strings.Contains(html, "天气") || strings.Contains(html, "今日cp") {
		t.Fatalf("unmigrated feature advertised: %s", html)
	}
	if !strings.Contains(html, "默认构建无真实素材") || !strings.Contains(html, "未接入真实 GPT") {
		t.Fatalf("default-build limits missing from menu")
	}

	// 今日老婆 is group-only; the private menu must not offer it. The deer
	// board is equally group-only and must be hidden from the default catalog
	// itself, not only from an injected test catalog.
	if err := manager.HandleEvent(context.Background(), helpPrivateEvent("iris帮助")); err != nil {
		t.Fatal(err)
	}
	privateHTML := renderer.last().HTML
	if strings.Contains(privateHTML, "今日老婆") {
		t.Fatalf("group-only command shown in private menu")
	}
	if strings.Contains(privateHTML, "鹿榜") {
		t.Fatalf("group-only deer board shown in private menu")
	}
	if strings.Contains(privateHTML, "今日CP") {
		t.Fatalf("group-only daily CP shown in private menu")
	}
	if !strings.Contains(privateHTML, "签到") || !strings.Contains(privateHTML, "看鹿") || !strings.Contains(privateHTML, "鹿友") {
		t.Fatalf("private menu lost private-capable features")
	}
	for _, want := range []string{"#塔罗牌 / #塔罗", "#占卜", "#彩虹塔罗牌"} {
		if !strings.Contains(privateHTML, want) {
			t.Fatalf("private menu lost tarot entry %q", want)
		}
	}
}

func TestHelpDefaultCatalogPrivateMenuFiltersBoard(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newHelpManager(t, sender, &helpActive{enabled: allHelpFeatures()}, nil, renderer)

	if err := manager.HandleEvent(context.Background(), helpPrivateEvent("#logier帮助")); err != nil {
		t.Fatal(err)
	}
	html := renderer.last().HTML
	if strings.Contains(html, "鹿榜") || strings.Contains(html, "今日老婆") || strings.Contains(html, "今日CP") {
		t.Fatalf("default private catalog advertises a group-only entry")
	}
	for _, want := range []string{"看鹿", "鹿友", "#签到", "早上好", "#塔罗牌 / #塔罗", "#占卜", "#彩虹塔罗牌"} {
		if !strings.Contains(html, want) {
			t.Fatalf("default private catalog lost %q", want)
		}
	}

	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#logier帮助")); err != nil {
		t.Fatal(err)
	}
	groupHTML := renderer.last().HTML
	for _, want := range []string{"鹿榜", "今日CP", "早上好", "#塔罗牌 / #塔罗", "#占卜", "#彩虹塔罗牌"} {
		if !strings.Contains(groupHTML, want) {
			t.Fatalf("default group catalog lost %q", want)
		}
	}
}

func TestHelpPaginatesLargeCatalogIntoBoundedCards(t *testing.T) {
	counts := []int{5, 5, 4, 4, 4, 2}
	catalog := make([]logier.HelpGroup, 0, len(counts))
	for groupIndex, count := range counts {
		items := make([]logier.HelpItem, 0, count)
		for itemIndex := 0; itemIndex < count; itemIndex++ {
			items = append(items, logier.HelpItem{
				Title:    "分组" + string(rune('A'+groupIndex)) + "命令" + string(rune('0'+itemIndex)) + "长标题",
				Desc:     strings.Repeat("离线说明", 6),
				PluginID: "stress.plugin",
			})
		}
		catalog = append(catalog, logier.HelpGroup{Name: "分组" + string(rune('A'+groupIndex)), Items: items})
	}
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager := newHelpCatalogManager(t, sender, &helpActive{enabled: map[string]bool{"stress.plugin": true}}, catalog, renderer)
	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#logier帮助")); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) < 2 {
		t.Fatalf("24-item catalogue produced %d messages", len(outgoing))
	}
	if renderer.count() != len(outgoing) {
		t.Fatalf("render attempts = %d, messages = %d", renderer.count(), len(outgoing))
	}
	for index, message := range outgoing {
		wantSegments := 1
		if index == 0 {
			wantSegments = 2
		}
		if len(message.Message) != wantSegments {
			t.Fatalf("page %d segments = %+v", index+1, message.Message)
		}
	}
	for _, request := range renderer.snapshot() {
		if request.Options.Height > 1500 || request.Options.Width != 825 {
			t.Fatalf("page viewport = %dx%d", request.Options.Width, request.Options.Height)
		}
	}
}

func TestHelpDisabledAndEmptyCatalog(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{err: context.DeadlineExceeded, text: "渲染服务不可用"}
	manager, _ := newHelpManager(t, sender, &helpActive{enabled: allHelpFeatures()},
		map[string]any{"enabled": false}, renderer)

	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#logier帮助")); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 0 || renderer.count() != 0 {
		t.Fatalf("disabled help replied or rendered")
	}

	manager, _ = newHelpManager(t, sender, &helpActive{missing: true}, nil, renderer)
	if err := manager.HandleEvent(context.Background(), helpGroupEvent("logierhelp")); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 {
		t.Fatalf("empty menu replies = %d", len(outgoing))
	}
	if len(outgoing[0].Message) != 2 || segmentOf(outgoing[0], 0).Type != "at" || segmentOf(outgoing[0], 1).Type != "text" {
		t.Fatalf("text fallback segments = %+v", outgoing[0].Message)
	}
	text := lastOutgoingText(outgoing[0])
	if !strings.Contains(text, "当前没有已运行且启用的功能") || !strings.Contains(text, "渲染提示：渲染服务不可用") {
		t.Fatalf("empty fallback text = %q", text)
	}
}

func TestHelpTextFallbackCarriesSameFunctionsAndLimits(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{err: context.DeadlineExceeded, text: "渲染服务不可用"}
	manager, _ := newHelpManager(t, sender, &helpActive{enabled: allHelpFeatures()}, nil, renderer)
	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#鸢尾花菜单")); err != nil {
		t.Fatal(err)
	}
	if renderer.count() != 1 {
		t.Fatalf("render attempts = %d", renderer.count())
	}
	text := lastOutgoingText(sender.snapshot()[0])
	for _, want := range []string{"【音无帮助】", "今日系列", "#今日运势", "表情包", "默认构建无真实素材", "鹿", "#塔罗牌 / #塔罗", "#占卜", "#彩虹塔罗牌", "渲染提示：渲染服务不可用"} {
		if !strings.Contains(text, want) {
			t.Fatalf("fallback missing %q\n%s", want, text)
		}
	}
	if strings.Contains(text, "天气") {
		t.Fatalf("fallback advertised unmigrated feature")
	}
}

func TestHelpCardUsesImageSegmentsAndOfflineTemplate(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, registry := newHelpManager(t, sender, &helpActive{enabled: allHelpFeatures()}, nil, renderer)

	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#logier帮助")); err != nil {
		t.Fatal(err)
	}
	request := renderer.last()
	if request.Options.Width != 825 || request.Options.Height < 620 ||
		request.Options.WaitSelector != "#ready" || request.Options.WaitUntil != sdk.WaitDocumentStable {
		t.Fatalf("render options = %+v", request.Options)
	}
	if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") ||
		strings.Contains(request.HTML, "url(file:") || strings.Contains(request.HTML, "url(../") ||
		strings.Contains(request.HTML, "url(/") {
		t.Fatalf("help card references an external resource")
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 || len(outgoing[0].Message) != 2 ||
		segmentOf(outgoing[0], 0).Type != "at" || segmentOf(outgoing[0], 1).Type != "image" {
		t.Fatalf("image reply segments = %+v", outgoing)
	}

	// A settings reload changes the next event without re-registering.
	if err := registry.Replace(map[string]pluginconfig.Layers{
		logier.HelpPluginID: {Defaults: map[string]any{"enabled": false}},
	}); err != nil {
		t.Fatal(err)
	}
	before := len(sender.snapshot())
	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#logier帮助")); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != before {
		t.Fatalf("disabled help still replied after reload")
	}
}

func TestHelpMalformedEnabledFallsBackToDefault(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newHelpManager(t, sender, &helpActive{enabled: allHelpFeatures()},
		map[string]any{"enabled": "yes"}, renderer)
	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#logier帮助")); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 1 {
		t.Fatalf("malformed enabled hid the menu instead of using default true")
	}
}

func TestHelpConfigLayerAppliesPerGroup(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.HelpPluginID: {
			Defaults: map[string]any{"enabled": true},
			Groups:   map[string]map[string]any{"100": {"enabled": false}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)),
		pluginmanager.Options{Config: registry, Render: renderer})
	if err := manager.Register(logier.NewHelp(logier.HelpOptions{Active: &helpActive{enabled: allHelpFeatures()}})); err != nil {
		t.Fatal(err)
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

	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#logier帮助")); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 0 {
		t.Fatalf("group-disabled help replied")
	}
	private := helpPrivateEvent("#logier帮助")
	private.UserID = 20
	if err := manager.HandleEvent(context.Background(), private); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 1 {
		t.Fatalf("private layer should stay enabled")
	}
}

func TestHelpAvailabilityReceivesCurrentScene(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	active := &helpActive{enabled: allHelpFeatures()}
	manager, _ := newHelpManager(t, sender, active, nil, renderer)
	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#logier帮助")); err != nil {
		t.Fatal(err)
	}
	if len(active.calls) == 0 {
		t.Fatalf("help did not consult the availability snapshot")
	}
}

func TestHelpImageCacheReusesOnlyIdenticalMenu(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	active := &helpActive{enabled: allHelpFeatures()}
	manager, _ := newHelpManager(t, sender, active, nil, renderer)

	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#logier帮助")); err != nil {
		t.Fatal(err)
	}
	if renderer.count() != 1 {
		t.Fatalf("render attempts = %d after first help", renderer.count())
	}
	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#logier帮助")); err != nil {
		t.Fatal(err)
	}
	if renderer.count() != 1 {
		t.Fatalf("identical menu re-rendered: attempts = %d", renderer.count())
	}
	if len(sender.snapshot()) != 2 {
		t.Fatalf("cached help did not send twice: %d replies", len(sender.snapshot()))
	}

	// Removing one plugin changes the visible menu, so the old image must not
	// be reused even though the account and render options stayed the same.
	active.mu.Lock()
	active.enabled[logier.TarotPluginID] = false
	active.mu.Unlock()
	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#logier帮助")); err != nil {
		t.Fatal(err)
	}
	if renderer.count() != 2 {
		t.Fatalf("changed menu reused the cached image: attempts = %d", renderer.count())
	}
}
