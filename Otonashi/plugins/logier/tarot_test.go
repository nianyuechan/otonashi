package logier_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

var tarotFakePNG = []byte{0x89, 'P', 'N', 'G'}

func newTarotManager(t *testing.T, sender *captureSender, layers map[string]pluginconfig.Layers, renderer sdk.Renderer, opts logier.TarotOptions) (*pluginmanager.Manager, *pluginconfig.Registry) {
	t.Helper()
	if layers == nil {
		layers = map[string]pluginconfig.Layers{
			logier.TarotPluginID: {Defaults: map[string]any{"enabled": true}},
		}
	}
	registry, err := pluginconfig.New(layers)
	if err != nil {
		t.Fatal(err)
	}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{
		Config: registry, Render: renderer,
	})
	if err := manager.Register(logier.NewTarot(opts)); err != nil {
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

func tarotSequenceRand(values ...int) func(n int) int {
	index := 0
	return func(n int) int {
		value := values[index%len(values)]
		index++
		return value
	}
}

func TestTarotDescriptorMatchesOfflineSlice(t *testing.T) {
	descriptor := logier.NewTarot(logier.TarotOptions{}).Descriptor()
	if descriptor.ID != logier.TarotPluginID || descriptor.Priority != 5000 || descriptor.Version == "" {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	if len(descriptor.Events) != 1 || descriptor.Events[0] != "message" {
		t.Fatalf("events = %v", descriptor.Events)
	}
	want := map[sdk.Capability]bool{sdk.CapabilityMessages: true, sdk.CapabilityRender: true}
	if len(descriptor.Capabilities) != len(want) {
		t.Fatalf("capabilities = %v, want messages and render only", descriptor.Capabilities)
	}
	for _, capability := range descriptor.Capabilities {
		if !want[capability] {
			t.Fatalf("unexpected capability %q", capability)
		}
	}
}

// TestTarotSingleOnlyMatchesTheLegacyCommand keeps the original rule surface:
// optional '#', both 塔罗牌 and 塔罗 prefixes, and an arbitrary suffix. It also
// records Go's trailing-newline difference instead of adding a hidden command.
func TestTarotSingleOnlyMatchesTheLegacyCommand(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: tarotFakePNG}
	manager, _ := newTarotManager(t, sender, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(0)})

	// Leading/trailing whitespace is normalized by the dispatcher, which is what
	// makes "@某人 塔罗" work in a real group; the raw regex still needs the
	// exact form, so the helpful cases below are event-level only (2026-12-14).
	valid := []string{"塔罗", "#塔罗", "塔罗牌", "#塔罗牌", "塔罗牌 今天运势", "#塔罗工作", "#塔罗 工作", "塔罗牌 ", " 塔罗", "塔罗\n", "塔罗牌\n"}
	for _, text := range valid {
		before := len(sender.snapshot())
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, text)); err != nil {
			t.Fatalf("HandleEvent(%q) error = %v", text, err)
		}
		if got := len(sender.snapshot()); got != before+1 {
			t.Fatalf("%q produced %d replies, want 1", text, got-before)
		}
	}

	invalid := []string{"我塔罗", "Tarot", "##塔罗", "算卦"}
	for _, text := range invalid {
		before := len(sender.snapshot())
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, text)); err != nil {
			t.Fatalf("HandleEvent(%q) error = %v", text, err)
		}
		if got := len(sender.snapshot()); got != before {
			t.Fatalf("%q produced a reply", text)
		}
	}
}

// TestTarotThreeAndRainbowCommandsMatchTheLegacyRules proves the three
// upstream rules stay separate: each command produces exactly one reading, and
// no single-prefix rule swallows 彩虹塔罗牌 or 占卜. The trailing-newline
// difference is still documented rather than patched with a hidden pattern.
func TestTarotThreeAndRainbowCommandsMatchTheLegacyRules(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: tarotFakePNG}
	manager, _ := newTarotManager(t, sender, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(0)})

	valid := []struct {
		text  string
		pages int
	}{
		{"占卜", 3}, {"#占卜", 3}, {"占卜 工作", 3},
		{"彩虹塔罗牌", 1}, {"#彩虹塔罗牌", 1}, {"彩虹塔罗牌 工作", 1},
		{" 占卜", 3}, {" 彩虹塔罗牌", 1},
		// Trailing whitespace is normalised with the same trim.
		{"占卜\n", 3}, {"彩虹塔罗牌\n", 1},
	}
	for _, test := range valid {
		before := len(sender.snapshot())
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, test.text)); err != nil {
			t.Fatalf("HandleEvent(%q) error = %v", test.text, err)
		}
		if got := len(sender.snapshot()) - before; got != test.pages {
			t.Fatalf("%q produced %d replies, want %d", test.text, got, test.pages)
		}
	}

	invalid := []string{"我占卜", "##占卜", "彩虹塔罗", "##彩虹塔罗牌"}
	for _, text := range invalid {
		before := len(sender.snapshot())
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, text)); err != nil {
			t.Fatalf("HandleEvent(%q) error = %v", text, err)
		}
		if got := len(sender.snapshot()); got != before {
			t.Fatalf("%q produced a reply", text)
		}
	}
}

// TestTarotThreeGroupSendsThreePagesWithOneAt pins the delivery shape: three
// distinct cards, three image messages, At only on the first page, and the
// page labels/questions split across the three screenshots.
func TestTarotThreeGroupSendsThreePagesWithOneAt(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: tarotFakePNG}
	manager, _ := newTarotManager(t, sender, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(0, 0, 0, 0, 0, 0)})

	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#占卜 工作")); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 3 {
		t.Fatalf("three-card group replies = %d, want 3", len(outgoing))
	}
	for index, reply := range outgoing {
		if reply.MessageType != "group" || reply.GroupID != 100 {
			t.Fatalf("page %d target = %+v", index+1, reply)
		}
		if index == 0 {
			if len(reply.Message) != 2 || reply.Message[0].Type != "at" || reply.Message[1].Type != "image" {
				t.Fatalf("first page segments = %+v", reply.Message)
			}
			if at := outgoingAt(reply); at != "20" {
				t.Fatalf("first page at = %q", at)
			}
		} else if len(reply.Message) != 1 || reply.Message[0].Type != "image" {
			t.Fatalf("page %d segments = %+v", index+1, reply.Message)
		}
	}
	if renderer.count() != 3 {
		t.Fatalf("render calls = %d, want 3", renderer.count())
	}
	requests := renderer.snapshot()
	for index, request := range requests {
		if !strings.Contains(request.HTML, fmt.Sprintf("THREE CARD · %d/3", index+1)) ||
			!strings.Contains(request.HTML, fmt.Sprintf("第 %d/3 张", index+1)) ||
			!strings.Contains(request.HTML, tarotReadingNoteForTest()) {
			t.Fatalf("page %d HTML lacks its page label or reading note", index+1)
		}
		if request.Options.Height > 1200 {
			t.Fatalf("page %d height = %d", index+1, request.Options.Height)
		}
	}
	if !strings.Contains(requests[0].HTML, "问题摘要") || !strings.Contains(requests[0].HTML, "工作") {
		t.Fatalf("first page lost the question")
	}
	for _, request := range requests[1:] {
		if strings.Contains(request.HTML, "问题摘要") {
			t.Fatalf("later pages repeated the question")
		}
	}
	for index, want := range []string{"愚者", "魔术师", "女祭司"} {
		if !strings.Contains(requests[index].HTML, want) {
			t.Fatalf("page %d card = %s, want %s", index+1, requests[index].HTML, want)
		}
	}
	for _, request := range requests {
		for _, banned := range []string{"http://", "https://", "url(", "@font-face", "<img", "<script", "gitee"} {
			if strings.Contains(request.HTML, banned) {
				t.Fatalf("three-card HTML contains remote/resource marker %q", banned)
			}
		}
	}
}

func TestTarotThreePrivateSendsThreeImagesWithoutAt(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: tarotFakePNG}
	manager, _ := newTarotManager(t, sender, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(0, 0, 0, 0, 0, 0)})
	if err := manager.HandleEvent(context.Background(), cpPrivateEvent(10, 30, "占卜")); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 3 {
		t.Fatalf("three-card private replies = %d, want 3", len(outgoing))
	}
	for index, reply := range outgoing {
		if reply.MessageType != "private" || reply.UserID != 30 || reply.GroupID != 0 {
			t.Fatalf("page %d target = %+v", index+1, reply)
		}
		if len(reply.Message) != 1 || reply.Message[0].Type != "image" {
			t.Fatalf("page %d segments = %+v", index+1, reply.Message)
		}
	}
}

func TestTarotThreeAnyPageFailureFallsBackToWholeText(t *testing.T) {
	sender := &captureSender{}
	renderer := &tarotFailAfterRenderer{failAt: 2, image: tarotFakePNG, text: "第二页渲染失败"}
	manager, _ := newTarotManager(t, sender, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(0, 0, 0, 0, 0, 0)})
	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "占卜 工作")); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 {
		t.Fatalf("partial three-card render delivered %d messages, want one full fallback", len(outgoing))
	}
	reply := outgoing[0]
	if len(reply.Message) != 2 || reply.Message[0].Type != "at" || reply.Message[1].Type != "text" {
		t.Fatalf("fallback segments = %+v", reply.Message)
	}
	text := outgoingText(reply)
	for _, want := range []string{
		"【塔罗牌】三牌占卜（共 3 张）", "第1张 第0位", "第2张 第1位", "第3张 第2位",
		"问题摘要：“工作”", tarotReadingNoteForTest(), "第二页渲染失败",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("whole-text fallback missing %q:\n%s", want, text)
		}
	}
	if renderer.calls != 2 {
		t.Fatalf("render attempts = %d, want 2 (first page rendered, second failed)", renderer.calls)
	}
}

// tarotFailAfterRenderer returns images for pages before failAt and a text
// outcome from failAt onward. It proves the plugin renders all pages before
// sending any of them.
type tarotFailAfterRenderer struct {
	calls  int
	failAt int
	image  []byte
	text   string
}

func (r *tarotFailAfterRenderer) Render(_ context.Context, _ sdk.RenderRequest) (sdk.RenderImage, error) {
	r.calls++
	if r.calls >= r.failAt {
		return sdk.RenderImage{}, errors.New("render failed")
	}
	return sdk.RenderImage{Data: r.image}, nil
}

func (r *tarotFailAfterRenderer) RenderWithFallback(_ context.Context, _ sdk.RenderRequest) sdk.RenderOutcome {
	r.calls++
	if r.calls >= r.failAt {
		return sdk.RenderOutcome{Text: r.text, Err: errors.New("render failed")}
	}
	image := sdk.RenderImage{Data: r.image}
	return sdk.RenderOutcome{Image: &image}
}

func tarotReadingNoteForTest() string {
	return "本次抽取三张不同的牌，每张分别解读。"
}

func TestTarotRainbowGroupAndPrivate(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: tarotFakePNG}
	manager, _ := newTarotManager(t, sender, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(0, 0)})
	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#彩虹塔罗牌")); err != nil {
		t.Fatal(err)
	}
	group := sender.snapshot()[0]
	if len(group.Message) != 2 || group.Message[0].Type != "at" || group.Message[1].Type != "image" {
		t.Fatalf("rainbow group segments = %+v", group.Message)
	}
	html := renderer.last().HTML
	for _, want := range []string{"彩虹塔罗", "RAINBOW · 0–21", "大阿尔卡那", "大阿尔卡那 · 彩虹牌", "card rainbow", "--hue: 8", "愚者"} {
		if !strings.Contains(html, want) {
			t.Fatalf("rainbow card missing %q", want)
		}
	}
	for _, banned := range []string{"http://", "https://", "url(", "@font-face", "<img", "<script", "gitee"} {
		if strings.Contains(html, banned) {
			t.Fatalf("rainbow card contains remote/resource marker %q", banned)
		}
	}

	if err := manager.HandleEvent(context.Background(), cpPrivateEvent(10, 30, "#彩虹塔罗牌")); err != nil {
		t.Fatal(err)
	}
	private := sender.snapshot()[1]
	if private.MessageType != "private" || len(private.Message) != 1 || private.Message[0].Type != "image" {
		t.Fatalf("rainbow private reply = %+v", private)
	}
}

func TestTarotRainbowNoRendererTextUsesMajorArcana(t *testing.T) {
	sender := &captureSender{}
	manager, _ := newTarotManager(t, sender, nil, nil, logier.TarotOptions{Rand: tarotSequenceRand(0, 0)})
	if err := manager.HandleEvent(context.Background(), cpPrivateEvent(10, 30, "彩虹塔罗牌")); err != nil {
		t.Fatal(err)
	}
	reply := sender.snapshot()[0]
	if len(reply.Message) != 1 || reply.Message[0].Type != "text" {
		t.Fatalf("rainbow text segments = %+v", reply.Message)
	}
	text := outgoingText(reply)
	for _, want := range []string{"【塔罗牌】彩虹塔罗（大阿尔卡那 0–21）", "第0位 愚者（The Fool）", "渲染服务未配置"} {
		if !strings.Contains(text, want) {
			t.Fatalf("rainbow text missing %q:\n%s", want, text)
		}
	}
}

func TestTarotThreeNoRendererTextCarriesThreeCards(t *testing.T) {
	sender := &captureSender{}
	manager, _ := newTarotManager(t, sender, nil, nil, logier.TarotOptions{Rand: tarotSequenceRand(0, 0, 0, 0, 0, 0)})
	if err := manager.HandleEvent(context.Background(), cpPrivateEvent(10, 30, "占卜 工作")); err != nil {
		t.Fatal(err)
	}
	reply := sender.snapshot()[0]
	if len(reply.Message) != 1 || reply.Message[0].Type != "text" {
		t.Fatalf("three-card text segments = %+v", reply.Message)
	}
	text := outgoingText(reply)
	for _, want := range []string{
		"【塔罗牌】三牌占卜（共 3 张）", "第1张 第0位", "第2张 第1位", "第3张 第2位",
		"问题摘要：“工作”", tarotReadingNoteForTest(), "渲染服务未配置",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("three-card text missing %q:\n%s", want, text)
		}
	}
}

func TestTarotSingleGroupAtImageAndPrivateImage(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: tarotFakePNG}
	manager, _ := newTarotManager(t, sender, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(0, 0)})

	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#塔罗牌")); err != nil {
		t.Fatal(err)
	}
	group := sender.snapshot()[0]
	if group.MessageType != "group" || group.GroupID != 100 {
		t.Fatalf("group reply target = %+v", group)
	}
	if len(group.Message) != 2 || group.Message[0].Type != "at" || group.Message[1].Type != "image" {
		t.Fatalf("group reply segments = %+v", group.Message)
	}
	if at := outgoingAt(group); at != "20" {
		t.Fatalf("group reply at = %q, want sender", at)
	}

	request := renderer.last()
	if request.Options.Width != 640 || request.Options.Height < 780 || request.Options.DeviceScaleFactor != 2 ||
		request.Options.WaitUntil != sdk.WaitDocumentStable || request.Options.WaitSelector != "#ready" {
		t.Fatalf("render options = %+v", request.Options)
	}
	for _, want := range []string{"离线塔罗", "愚者", "The Fool", "大阿尔卡那", "正位", "牌义", "解读", "OFFLINE TAROT"} {
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("card HTML missing %q", want)
		}
	}
	for _, banned := range []string{"http://", "https://", "url(", "@font-face", "<img", "<script", "gitee"} {
		if strings.Contains(request.HTML, banned) {
			t.Fatalf("card HTML contains remote/resource marker %q", banned)
		}
	}

	if err := manager.HandleEvent(context.Background(), cpPrivateEvent(10, 30, "塔罗")); err != nil {
		t.Fatal(err)
	}
	private := sender.snapshot()[1]
	if private.MessageType != "private" || private.UserID != 30 || private.GroupID != 0 {
		t.Fatalf("private reply target = %+v", private)
	}
	if len(private.Message) != 1 || private.Message[0].Type != "image" {
		t.Fatalf("private reply segments = %+v", private.Message)
	}
}

func TestTarotSingleTextFallbackCarriesSameOrientation(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{err: errors.New("render offline"), text: "渲染服务不可用"}
	manager, _ := newTarotManager(t, sender, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(1)})

	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#塔罗牌 今天的工作")); err != nil {
		t.Fatal(err)
	}
	reply := sender.snapshot()[0]
	if len(reply.Message) != 2 || reply.Message[0].Type != "at" || reply.Message[1].Type != "text" {
		t.Fatalf("text fallback segments = %+v", reply.Message)
	}
	text := outgoingText(reply)
	for _, want := range []string{
		"【塔罗牌】离线单牌", "第1位 魔术师（The Magician）", "朝向：逆位",
		"问题摘要：“今天的工作”", logierOfflineNoticeForTest(), "渲染服务不可用",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("text fallback missing %q: %s", want, text)
		}
	}
	if strings.Contains(text, "朝向：正位") {
		t.Fatalf("reversed fallback leaked the upright badge: %s", text)
	}
}

func logierOfflineNoticeForTest() string {
	return "离线静态牌义，仅供参考娱乐，不构成个性化解读。"
}

func TestTarotSingleNoRendererUsesText(t *testing.T) {
	sender := &captureSender{}
	manager, _ := newTarotManager(t, sender, nil, nil, logier.TarotOptions{Rand: tarotSequenceRand(0)})
	if err := manager.HandleEvent(context.Background(), cpPrivateEvent(10, 30, "塔罗")); err != nil {
		t.Fatal(err)
	}
	reply := sender.snapshot()[0]
	if len(reply.Message) != 1 || reply.Message[0].Type != "text" {
		t.Fatalf("no-renderer reply segments = %+v", reply.Message)
	}
	if text := outgoingText(reply); !strings.Contains(text, "第0位 愚者（The Fool）") ||
		!strings.Contains(text, "渲染服务未配置") {
		t.Fatalf("no-renderer fallback = %q", text)
	}
}

func TestTarotSingleEnabledLayers(t *testing.T) {
	t.Run("default disabled", func(t *testing.T) {
		sender := &captureSender{}
		renderer := &fakePluginRenderer{image: tarotFakePNG}
		manager, _ := newTarotManager(t, sender, map[string]pluginconfig.Layers{
			logier.TarotPluginID: {Defaults: map[string]any{"enabled": false}},
		}, renderer, logier.TarotOptions{Rand: tarotSequenceRand(0)})
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "塔罗")); err != nil {
			t.Fatal(err)
		}
		if len(sender.snapshot()) != 0 || renderer.count() != 0 {
			t.Fatalf("disabled plugin replied")
		}
	})

	t.Run("malformed keeps default", func(t *testing.T) {
		sender := &captureSender{}
		renderer := &fakePluginRenderer{image: tarotFakePNG}
		manager, _ := newTarotManager(t, sender, map[string]pluginconfig.Layers{
			logier.TarotPluginID: {Defaults: map[string]any{"enabled": "yes"}},
		}, renderer, logier.TarotOptions{Rand: tarotSequenceRand(0)})
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "塔罗")); err != nil {
			t.Fatal(err)
		}
		if len(sender.snapshot()) != 1 {
			t.Fatalf("malformed enabled value hid the plugin")
		}
	})

	t.Run("per group layer", func(t *testing.T) {
		sender := &captureSender{}
		renderer := &fakePluginRenderer{image: tarotFakePNG}
		manager, _ := newTarotManager(t, sender, map[string]pluginconfig.Layers{
			logier.TarotPluginID: {
				Defaults: map[string]any{"enabled": true},
				Groups:   map[string]map[string]any{"100": {"enabled": false}},
			},
		}, renderer, logier.TarotOptions{Rand: tarotSequenceRand(0)})
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "塔罗")); err != nil {
			t.Fatal(err)
		}
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 200, 20, "塔罗")); err != nil {
			t.Fatal(err)
		}
		if err := manager.HandleEvent(context.Background(), cpPrivateEvent(10, 30, "塔罗")); err != nil {
			t.Fatal(err)
		}
		outgoing := sender.snapshot()
		if len(outgoing) != 2 || outgoing[0].GroupID != 200 || outgoing[1].MessageType != "private" {
			t.Fatalf("per-group enabled replies = %+v", outgoing)
		}
	})

	t.Run("registry replace applies to the next event", func(t *testing.T) {
		sender := &captureSender{}
		renderer := &fakePluginRenderer{image: tarotFakePNG}
		manager, registry := newTarotManager(t, sender, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(0)})
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "塔罗")); err != nil {
			t.Fatal(err)
		}
		if err := registry.Replace(map[string]pluginconfig.Layers{
			logier.TarotPluginID: {Defaults: map[string]any{"enabled": false}},
		}); err != nil {
			t.Fatal(err)
		}
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "塔罗")); err != nil {
			t.Fatal(err)
		}
		if got := len(sender.snapshot()); got != 1 {
			t.Fatalf("registry replacement did not apply to the next event: %d replies", got)
		}
	})
}

func TestTarotSingleQuestionIsEscapedAndBounded(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: tarotFakePNG}
	manager, _ := newTarotManager(t, sender, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(0)})

	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#塔罗牌 <b>工作&生活</b>")); err != nil {
		t.Fatal(err)
	}
	html := renderer.last().HTML
	if !strings.Contains(html, "&lt;b&gt;工作&amp;生活&lt;/b&gt;") || strings.Contains(html, "<b>工作") {
		t.Fatalf("question was not HTML-escaped: %s", html)
	}

	long := strings.Repeat("长", 80)
	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "塔罗牌 "+long)); err != nil {
		t.Fatal(err)
	}
	html = renderer.last().HTML
	if !strings.Contains(html, strings.Repeat("长", 60)) || strings.Contains(html, strings.Repeat("长", 61)) {
		t.Fatalf("question in card is not capped at %d runes", 60)
	}
	if !strings.Contains(html, "…") {
		t.Fatalf("truncated question lost the explicit ellipsis")
	}

	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "塔罗牌 今天   工作")); err != nil {
		t.Fatal(err)
	}
	html = renderer.last().HTML
	if !strings.Contains(html, "今天 工作") || strings.Contains(html, "今天   工作") {
		t.Fatalf("question whitespace was not flattened: %s", html)
	}
}

func TestTarotSingleDrawsAfreshWithoutState(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: tarotFakePNG}
	// First event: card 0 upright; second event: card 1 reversed.
	manager, _ := newTarotManager(t, sender, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(0, 0, 1, 1)})
	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "塔罗")); err != nil {
		t.Fatal(err)
	}
	first := renderer.last().HTML
	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "塔罗")); err != nil {
		t.Fatal(err)
	}
	second := renderer.last().HTML
	if !strings.Contains(first, "愚者") || !strings.Contains(first, "正位") {
		t.Fatalf("first draw = %s", first)
	}
	if !strings.Contains(second, "魔术师") || !strings.Contains(second, "逆位") {
		t.Fatalf("second draw = %s", second)
	}
	if len(sender.snapshot()) != 2 {
		t.Fatalf("draw replies = %d, want 2", len(sender.snapshot()))
	}
}
