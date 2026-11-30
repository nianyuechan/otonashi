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
	"github.com/nianyuechan/otonashi/Otonashi/plugins/system"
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
	for _, text := range []string{"#帮助", "帮助", "#菜单", "菜单", "#help", "help"} {
		if err := manager.HandleEvent(context.Background(), helpGroupEvent(text)); err != nil {
			t.Fatalf("HandleEvent(%q) error = %v", text, err)
		}
	}
	if got := len(sender.snapshot()); got != len(prefixes)*len(suffixes)*2+6 {
		t.Fatalf("alias replies = %d", got)
	}

	// The legacy regex has exactly one optional #, no internal whitespace,
	// no case folding and no trailing text.
	for _, text := range []string{"#logier 帮助", "Logier帮助", "#帮助logier", "##帮助", "#帮助x", "#帮助 ", "logier帮助我"} {
		before := len(sender.snapshot())
		if err := manager.HandleEvent(context.Background(), helpGroupEvent(text)); err != nil {
			t.Fatalf("HandleEvent(%q) error = %v", text, err)
		}
		if after := len(sender.snapshot()); after != before {
			t.Fatalf("invalid command %q replied", text)
		}
	}
}

func TestBareHelpCardOwnsSystemTextFallback(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.HelpPluginID: {Defaults: map[string]any{"enabled": true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)),
		pluginmanager.Options{Config: registry, Render: renderer})
	if err := manager.Register(system.New(system.Options{})); err != nil {
		t.Fatal(err)
	}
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

	for _, command := range []string{"#音无帮助", "#帮助", "#菜单", "#help"} {
		if err := manager.HandleEvent(context.Background(), helpGroupEvent(command)); err != nil {
			t.Fatalf("HandleEvent(%q) error = %v", command, err)
		}
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 4 {
		t.Fatalf("main help aliases produced %d replies, want four cards: %+v", len(outgoing), outgoing)
	}
	for index, reply := range outgoing {
		if len(reply.Message) != 2 || segmentOf(reply, 0).Type != "at" || segmentOf(reply, 1).Type != "image" {
			t.Fatalf("bare help reply %d is not one image: %+v", index+1, reply.Message)
		}
		if text := outgoingText(reply); strings.Contains(text, "Otonashi 指令菜单") || strings.Contains(text, "帮助目录暂不可用") {
			t.Fatalf("system text fallback duplicated card %d: %q", index+1, text)
		}
	}
	if renderer.count() != 1 {
		t.Fatalf("four identical main help pages render calls = %d, want one cached render", renderer.count())
	}
	mainHTML := renderer.last().HTML
	for _, want := range []string{"#鸢尾花帮助", "#鹿管帮助", "#群管帮助", "运势、签到、算卦、塔罗、表情包、早安晚安、老婆与CP", "鹿、鹿榜、鹿友与帮鹿", "迎新与退群通知"} {
		if !strings.Contains(mainHTML, want) {
			t.Fatalf("main help alias card misses %q", want)
		}
	}
	if strings.Contains(mainHTML, "#今日运势") || strings.Contains(mainHTML, "新成员入群") {
		t.Fatal("main help alias card still renders the full command catalog")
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
	for _, want := range []string{"签到", "算一卦", "表情包", "#塔罗牌 / #塔罗", "#占卜", "#彩虹塔罗牌"} {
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
	if !strings.Contains(privateHTML, "签到") {
		t.Fatalf("private logier directory lost private-capable features")
	}
	for _, want := range []string{"#塔罗牌 / #塔罗", "#占卜", "#彩虹塔罗牌"} {
		if !strings.Contains(privateHTML, want) {
			t.Fatalf("private menu lost tarot entry %q", want)
		}
	}
	if err := manager.HandleEvent(context.Background(), helpPrivateEvent("#鹿管帮助")); err != nil {
		t.Fatal(err)
	}
	deerHTML := renderer.last().HTML
	if strings.Contains(deerHTML, "鹿榜") {
		t.Fatal("private deer directory advertised the group-only board")
	}
	for _, want := range []string{"看鹿", "鹿友", "帮鹿"} {
		if !strings.Contains(deerHTML, want) {
			t.Fatalf("private deer directory lost %q", want)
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
	for _, want := range []string{"#签到", "早上好", "#塔罗牌 / #塔罗", "#占卜", "#彩虹塔罗牌"} {
		if !strings.Contains(html, want) {
			t.Fatalf("default private logier directory lost %q", want)
		}
	}
	if err := manager.HandleEvent(context.Background(), helpPrivateEvent("#鹿管帮助")); err != nil {
		t.Fatal(err)
	}
	privateDeerHTML := renderer.last().HTML
	if strings.Contains(privateDeerHTML, "鹿榜") {
		t.Fatal("private deer directory advertised the board")
	}
	for _, want := range []string{"看鹿", "鹿友", "帮鹿"} {
		if !strings.Contains(privateDeerHTML, want) {
			t.Fatalf("private deer directory lost %q", want)
		}
	}

	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#鹿管帮助")); err != nil {
		t.Fatal(err)
	}
	groupDeerHTML := renderer.last().HTML
	for _, want := range []string{"鹿榜", "看鹿", "鹿友", "帮鹿"} {
		if !strings.Contains(groupDeerHTML, want) {
			t.Fatalf("group deer directory lost %q", want)
		}
	}

	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#logier帮助")); err != nil {
		t.Fatal(err)
	}
	groupHTML := renderer.last().HTML
	for _, want := range []string{"今日CP", "早上好", "#塔罗牌 / #塔罗", "#占卜", "#彩虹塔罗牌"} {
		if !strings.Contains(groupHTML, want) {
			t.Fatalf("default group logier directory lost %q", want)
		}
	}
	if strings.Contains(groupHTML, "鹿榜") {
		t.Fatal("logier directory leaked the deer board")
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
		if request.Options.Height > 1500 || request.Options.Width != 700 {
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
	for _, want := range []string{"【鸢尾花帮助】", "今日系列", "#今日运势", "表情包", "默认构建无真实素材", "#塔罗牌 / #塔罗", "#占卜", "#彩虹塔罗牌", "返回 #音无帮助", "渲染提示：渲染服务不可用"} {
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
	if request.Options.Width != 700 || request.Options.Height != 960 ||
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

func TestMainHelpCardRoutesAndGeometry(t *testing.T) {
	active := allHelpFeatures()
	active[logier.CustomAPIPluginID] = true
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newHelpManager(t, sender, &helpActive{enabled: active}, nil, renderer)

	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#音无帮助")); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 1 || renderer.count() != 1 {
		t.Fatalf("main help replies/renders = %d/%d, want 1/1", len(sender.snapshot()), renderer.count())
	}
	request := renderer.last()
	if request.Options.Width != 700 || request.Options.Height != 375 {
		t.Fatalf("main help viewport = %dx%d, want 700x375", request.Options.Width, request.Options.Height)
	}
	for _, want := range []string{
		`class="plugin-entry"`, "#鸢尾花帮助", `class="plugin-count">12 条</span>`, "运势、签到、算卦、塔罗、表情包、早安晚安、老婆与CP",
		"#鹿管帮助", `class="plugin-count">4 条</span>`, "鹿、鹿榜、鹿友与帮鹿", "#群管帮助", `class="plugin-count">2 条</span>`, "迎新与退群通知",
		`class="page-label">1/1</span>`,
	} {
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("main help misses %q", want)
		}
	}
	if got := strings.Count(request.HTML, `class="plugin-entry"`); got != 3 {
		t.Fatalf("main help plugin entries = %d, want 3", got)
	}
	if strings.Contains(request.HTML, "#今日运势") || strings.Contains(request.HTML, "新成员入群") {
		t.Fatal("main help includes command rows instead of three plugin entries")
	}
}

func TestMainHelpCardUsesPluginIcons(t *testing.T) {
	active := allHelpFeatures()
	active[logier.CustomAPIPluginID] = true
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newHelpManager(t, &captureSender{}, &helpActive{enabled: active}, nil, renderer)

	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#音无帮助")); err != nil {
		t.Fatal(err)
	}
	html := renderer.last().HTML
	const imageIcon = `<img class="help-icon plugin-icon" src="data:image/`
	parts := strings.Split(html, imageIcon)
	if len(parts) != 4 {
		t.Fatalf("main help embedded plugin images = %d, want 3", len(parts)-1)
	}
	logierIcon := strings.SplitN(parts[1], `"`, 2)[0]
	deerIcon := strings.SplitN(parts[2], `"`, 2)[0]
	noticeIcon := strings.SplitN(parts[3], `"`, 2)[0]
	if logierIcon == "" || logierIcon == deerIcon || logierIcon == noticeIcon || deerIcon == noticeIcon {
		t.Fatal("all three entries must use their own distinct embedded icons")
	}
	if !strings.Contains(html, `data:image/svg`) || !strings.Contains(html, `xml;base64,`) {
		t.Fatal("notice entry does not use the embedded group vector icon")
	}
	if strings.Contains(html, `style="background-position:`) {
		t.Fatal("main help still borrows command sprite icons")
	}
}

func TestPluginDirectoryCommandsUseIndependentScopes(t *testing.T) {
	active := allHelpFeatures()
	active[logier.CustomAPIPluginID] = true
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newHelpManager(t, sender, &helpActive{enabled: active}, nil, renderer)

	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#鸢尾花帮助")); err != nil {
		t.Fatal(err)
	}
	logierHTML := renderer.last().HTML
	for _, want := range []string{"鸢尾花帮助", "今日系列", "塔罗", "表情包", "#图片指令", "返回 #音无帮助"} {
		if !strings.Contains(logierHTML, want) {
			t.Fatalf("logier directory misses %q", want)
		}
	}
	for _, forbidden := range []string{"鹿榜 / 戒鹿榜", "添加鹿友", "新成员入群", "成员退群"} {
		if strings.Contains(logierHTML, forbidden) {
			t.Fatalf("logier directory leaked %q", forbidden)
		}
	}
	if got := strings.Count(logierHTML, `class="td"`); got != 12 {
		t.Fatalf("logier directory rows = %d, want 12", got)
	}
	if got := renderer.last().Options.Height; got != 1012 {
		t.Fatalf("logier directory height = %d, want 1012", got)
	}

	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#鹿管帮助")); err != nil {
		t.Fatal(err)
	}
	deerHTML := renderer.last().HTML
	for _, want := range []string{"鹿管帮助", "鹿 / 补鹿N / 戒鹿N / 看鹿", "鹿榜 / 戒鹿榜", "添加鹿友", "帮鹿", "返回 #音无帮助"} {
		if !strings.Contains(deerHTML, want) {
			t.Fatalf("deer directory misses %q", want)
		}
	}
	if got := strings.Count(deerHTML, `class="td"`); got != 4 {
		t.Fatalf("deer directory rows = %d, want 4", got)
	}
	if got := renderer.last().Options.Height; got != 512 {
		t.Fatalf("deer directory height = %d, want 512", got)
	}

	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#群管帮助")); err != nil {
		t.Fatal(err)
	}
	noticeHTML := renderer.last().HTML
	for _, want := range []string{"群管帮助", "新成员入群", "成员退群", "返回 #音无帮助", `class="page-label">1/1</span>`} {
		if !strings.Contains(noticeHTML, want) {
			t.Fatalf("notice directory misses %q", want)
		}
	}
	if got := strings.Count(noticeHTML, `class="td"`); got != 2 {
		t.Fatalf("notice directory rows = %d, want 2", got)
	}
	if got := renderer.last().Options.Height; got != 408 {
		t.Fatalf("notice directory height = %d, want content-sized 408", got)
	}
}

func TestMainHelpCountsFollowActiveAndScene(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newHelpManager(t, sender, &helpActive{enabled: allHelpFeatures()}, nil, renderer)

	if err := manager.HandleEvent(context.Background(), helpGroupEvent("#音无帮助")); err != nil {
		t.Fatal(err)
	}
	groupHTML := renderer.last().HTML
	for _, want := range []string{`class="plugin-count">11 条</span>`, `class="plugin-count">4 条</span>`, `class="plugin-count">2 条</span>`} {
		if !strings.Contains(groupHTML, want) {
			t.Fatalf("group main help misses dynamic count %q", want)
		}
	}

	if err := manager.HandleEvent(context.Background(), helpPrivateEvent("#音无帮助")); err != nil {
		t.Fatal(err)
	}
	privateHTML := renderer.last().HTML
	for _, want := range []string{`class="plugin-count">9 条</span>`, `class="plugin-count">3 条</span>`, `class="plugin-count">0 条</span>`} {
		if !strings.Contains(privateHTML, want) {
			t.Fatalf("private main help misses dynamic count %q", want)
		}
	}
	if err := manager.HandleEvent(context.Background(), helpPrivateEvent("#群管帮助")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(renderer.last().HTML, "当前没有已运行且启用的功能") {
		t.Fatal("private notice directory lost its empty-catalog fallback")
	}
}

type helpConflictPlugin struct {
	pattern string
	handled bool
}

func (p *helpConflictPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{ID: "test.help.conflict", Version: "1", Priority: 10, Events: []string{"message"}}
}

func (p *helpConflictPlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{ID: "test.help.conflict.rule", Event: "message", Pattern: p.pattern}, func(context.Context, *sdk.Context) (sdk.Result, error) {
		p.handled = true
		return sdk.Stop, nil
	})
}

func (p *helpConflictPlugin) Start(context.Context) error { return nil }
func (p *helpConflictPlugin) Stop(context.Context) error  { return nil }

func TestHelpCommandsRegisterAndYieldThroughCommandArbiter(t *testing.T) {
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.HelpPluginID: {Defaults: map[string]any{"enabled": true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	manager := pluginmanager.NewWithOptions(&captureSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{Config: registry})
	if err := manager.Register(system.New(system.Options{})); err != nil {
		t.Fatal(err)
	}
	if err := manager.Register(logier.NewHelp(logier.HelpOptions{Active: &helpActive{enabled: allHelpFeatures()}})); err != nil {
		t.Fatal(err)
	}
	arbiter := manager.CommandArbiterFor(logier.HelpPluginID)
	for _, command := range []string{"#音无帮助", "#鸢尾花帮助", "#鹿管帮助", "#群管帮助"} {
		if arbiter.ClaimsText(command) {
			t.Fatalf("%s is unexpectedly claimed by another plugin", command)
		}
	}
	if !arbiter.ClaimsText("#帮助") {
		t.Fatal("system no longer exposes the #帮助 alias for its single-direction fallback arbitration")
	}

	for _, command := range []string{"#音无帮助", "#鹿管帮助"} {
		t.Run(command, func(t *testing.T) {
			sender := &captureSender{}
			renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
			registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
				logier.HelpPluginID: {Defaults: map[string]any{"enabled": true}},
			})
			if err != nil {
				t.Fatal(err)
			}
			manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{Config: registry, Render: renderer})
			if err := manager.Register(logier.NewHelp(logier.HelpOptions{Active: &helpActive{enabled: allHelpFeatures()}})); err != nil {
				t.Fatal(err)
			}
			conflict := &helpConflictPlugin{pattern: "^" + command + "$"}
			if err := manager.Register(conflict); err != nil {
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
			if err := manager.HandleEvent(context.Background(), helpGroupEvent(command)); err != nil {
				t.Fatal(err)
			}
			if !conflict.handled {
				t.Fatal("higher-priority command owner did not run")
			}
			if len(sender.snapshot()) != 0 || renderer.count() != 0 {
				t.Fatalf("help duplicated a reserved command: replies=%d renders=%d", len(sender.snapshot()), renderer.count())
			}
		})
	}
}
