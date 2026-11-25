package logier_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

// fakePluginRenderer stands in for the core render backend at the SDK level.
// It records every request so tests can inspect the HTML the plugin produced
// and switch between the image and text paths.
type fakePluginRenderer struct {
	mu       sync.Mutex
	requests []sdk.RenderRequest
	image    []byte
	text     string
	err      error
}

func (f *fakePluginRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	f.record(request)
	if f.err != nil {
		return sdk.RenderImage{}, f.err
	}
	return sdk.RenderImage{Data: f.image, Width: 480, Height: 700}, nil
}

func (f *fakePluginRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	f.record(request)
	if f.err != nil {
		return sdk.RenderOutcome{Text: f.text, Err: f.err}
	}
	image := sdk.RenderImage{Data: f.image, Width: 480, Height: 700}
	return sdk.RenderOutcome{Image: &image}
}

func (f *fakePluginRenderer) record(request sdk.RenderRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, request)
}

func (f *fakePluginRenderer) last() sdk.RenderRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return sdk.RenderRequest{}
	}
	return f.requests[len(f.requests)-1]
}

func (f *fakePluginRenderer) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func (f *fakePluginRenderer) snapshot() []sdk.RenderRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sdk.RenderRequest(nil), f.requests...)
}

func newFortuneManager(t *testing.T, sender *captureSender, opts logier.FortuneOptions, defaults map[string]any, renderer sdk.Renderer, withStore bool) (*pluginmanager.Manager, *pluginconfig.Registry) {
	t.Helper()
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.FortunePluginID: {Defaults: defaults},
	})
	if err != nil {
		t.Fatal(err)
	}
	options := pluginmanager.Options{Config: registry, Render: renderer}
	if withStore {
		options.Stores = storage.NewMemory()
	}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), options)
	if err := manager.Register(logier.NewFortune(opts)); err != nil {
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

func fortuneGroupEvent(userID int64, text string) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "group", SelfID: 10,
		UserID: userID, GroupID: 100, MessageID: 500, Message: []message.Segment{message.Text(text)},
		Sender: event.Sender{UserID: userID, Nickname: "测试员", Card: "群名片"},
	}
}

func fortunePrivateEvent(userID int64, text string) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "private", SelfID: 10,
		UserID: userID, MessageID: 501, Message: []message.Segment{message.Text(text)},
		Sender: event.Sender{UserID: userID, Nickname: "私聊测试员"},
	}
}

var fortuneDivPattern = regexp.MustCompile(`<div class="([^"]+)">([^<]*)</div>`)

// fortuneDivText reads one flat card field out of the rendered HTML. The card
// template keeps name/date/status/level/stars/verse as single text nodes, so
// this stays a test helper instead of a full HTML parser.
func fortuneDivText(html, class string) string {
	for _, match := range fortuneDivPattern.FindAllStringSubmatch(html, -1) {
		if match[1] == class {
			return match[2]
		}
	}
	return ""
}

func lastOutgoingText(outgoing message.Outgoing) string {
	var builder strings.Builder
	for _, segment := range outgoing.Message {
		if segment.Type != "text" {
			continue
		}
		if value, ok := segment.Data["text"].(string); ok {
			builder.WriteString(value)
		}
	}
	return builder.String()
}

func TestFortuneDrawReusesTodayAndRedrawsOnce(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	now := time.Date(2026, 11, 16, 9, 30, 0, 0, time.Local)
	manager, _ := newFortuneManager(t, sender, logier.FortuneOptions{
		Now:  func() time.Time { return now },
		Rand: func(int) int { return 0 },
	}, nil, renderer, true)

	handle := func(text string) {
		t.Helper()
		if err := manager.HandleEvent(context.Background(), fortuneGroupEvent(20, text)); err != nil {
			t.Fatal(err)
		}
	}

	handle("#今日运势")
	outgoing := sender.snapshot()
	if len(outgoing) != 1 || outgoing[0].MessageType != "group" || len(outgoing[0].Message) != 2 {
		t.Fatalf("first draw reply = %+v", outgoing)
	}
	if segmentOf(outgoing[0], 0).Type != "at" || segmentOf(outgoing[0], 1).Type != "image" {
		t.Fatalf("first draw segments = %+v", outgoing[0].Message)
	}
	firstVerse := fortuneDivText(renderer.last().HTML, "verse")
	if firstVerse == "" {
		t.Fatalf("card HTML has no verse: %s", renderer.last().HTML)
	}
	if status := fortuneDivText(renderer.last().HTML, "status"); status != "今日运势已测算" {
		t.Fatalf("first draw status = %q", status)
	}

	// A second draw on the same day reuses the stored reading.
	handle("今日运势")
	if renderer.count() != 2 {
		t.Fatalf("render calls = %d, want 2", renderer.count())
	}
	if verse := fortuneDivText(renderer.last().HTML, "verse"); verse != firstVerse {
		t.Fatalf("same-day draw changed verse: %q -> %q", firstVerse, verse)
	}
	if status := fortuneDivText(renderer.last().HTML, "status"); status != "今日已测算，签文保持不变" {
		t.Fatalf("same-day status = %q", status)
	}

	// One redraw is allowed and must move to a different sign.
	handle("#悔签")
	if verse := fortuneDivText(renderer.last().HTML, "verse"); verse == firstVerse {
		t.Fatalf("redraw kept the same verse %q", verse)
	}
	if status := fortuneDivText(renderer.last().HTML, "status"); status != "异象骤生，运势已改" {
		t.Fatalf("redraw status = %q", status)
	}
	redrawnVerse := fortuneDivText(renderer.last().HTML, "verse")

	// The second redraw is refused: the card keeps the redrawn sign.
	handle("重新抽取运势")
	if verse := fortuneDivText(renderer.last().HTML, "verse"); verse != redrawnVerse {
		t.Fatalf("second redraw changed verse: %q -> %q", redrawnVerse, verse)
	}
	if status := fortuneDivText(renderer.last().HTML, "status"); status != "今日已悔过签，签文保持不变" {
		t.Fatalf("second redraw status = %q", status)
	}
	if outgoing := sender.snapshot(); len(outgoing) != 4 {
		t.Fatalf("replies = %d, want 4", len(outgoing))
	}
}

func TestFortuneCrossDayResetsStateAndRedrawBudget(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	day := time.Date(2026, 11, 16, 23, 50, 0, 0, time.Local)
	manager, _ := newFortuneManager(t, sender, logier.FortuneOptions{
		Now:  func() time.Time { return day },
		Rand: func(int) int { return 3 },
	}, nil, renderer, true)

	handle := func(text string) {
		t.Helper()
		if err := manager.HandleEvent(context.Background(), fortuneGroupEvent(20, text)); err != nil {
			t.Fatal(err)
		}
	}

	handle("今日运势")
	dayOneVerse := fortuneDivText(renderer.last().HTML, "verse")
	handle("悔签")
	if verse := fortuneDivText(renderer.last().HTML, "verse"); verse == dayOneVerse {
		t.Fatalf("day one redraw kept the same verse %q", verse)
	}

	// Crossing midnight resets both the reading and the redraw budget.
	day = day.Add(10 * time.Minute)
	handle("今日运势")
	if status := fortuneDivText(renderer.last().HTML, "status"); status != "今日运势已测算" {
		t.Fatalf("cross-day status = %q, want a fresh draw", status)
	}
	if date := fortuneDivText(renderer.last().HTML, "date"); date != "2026-11-17" {
		t.Fatalf("cross-day date = %q", date)
	}
	secondDayVerse := fortuneDivText(renderer.last().HTML, "verse")
	handle("悔签")
	if verse := fortuneDivText(renderer.last().HTML, "verse"); verse == secondDayVerse {
		t.Fatalf("cross-day redraw was refused: verse %q", verse)
	}
}

// A sender name is user-controlled input: the card must escape it instead of
// letting it become markup.
func TestFortuneEscapesSenderNameInCard(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newFortuneManager(t, sender, logier.FortuneOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 12, 0, 0, 0, time.Local) },
		Rand: func(int) int { return 0 },
	}, nil, renderer, true)

	evt := fortuneGroupEvent(20, "今日运势")
	evt.Sender.Nickname = `<script>alert(1)</script>`
	evt.Sender.Card = `<img src=x onerror=alert(2)>`
	if err := manager.HandleEvent(context.Background(), evt); err != nil {
		t.Fatal(err)
	}
	html := renderer.last().HTML
	if strings.Contains(html, "<script>alert(1)</script>") || strings.Contains(html, "<img src=x") {
		t.Fatalf("card contains unescaped sender name: %s", html)
	}
	if !strings.Contains(html, "&lt;img src=x onerror=alert(2)&gt;") {
		t.Fatalf("card did not escape the group card: %s", html)
	}
}

func TestFortuneFallsBackToTextWhenRenderFails(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{text: "图片暂时不可用：渲染超时，请稍后重试。", err: errors.New("render timeout")}
	manager, _ := newFortuneManager(t, sender, logier.FortuneOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 8, 0, 0, 0, time.Local) },
		Rand: func(int) int { return 1 },
	}, nil, renderer, true)

	if err := manager.HandleEvent(context.Background(), fortuneGroupEvent(20, "今日运势")); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 || len(outgoing[0].Message) != 2 {
		t.Fatalf("fallback reply = %+v", outgoing)
	}
	if segmentOf(outgoing[0], 0).Type != "at" || segmentOf(outgoing[0], 1).Type != "text" {
		t.Fatalf("fallback segments = %+v", outgoing[0].Message)
	}
	text := lastOutgoingText(outgoing[0])
	for _, want := range []string{"【今日运势】", "群名片", "日期：2026-11-16", "宜：", "忌：", "签语：", "图片暂时不可用"} {
		if !strings.Contains(text, want) {
			t.Fatalf("fallback text missing %q:\n%s", want, text)
		}
	}
}

func TestFortuneDegradesWhenStorageIsUnavailable(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newFortuneManager(t, sender, logier.FortuneOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 8, 0, 0, 0, time.Local) },
		Rand: func(int) int { return 0 },
	}, nil, renderer, false)

	if err := manager.HandleEvent(context.Background(), fortunePrivateEvent(20, "今日运势")); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 || len(outgoing[0].Message) != 1 || segmentOf(outgoing[0], 0).Type != "text" {
		t.Fatalf("storage-unavailable reply = %+v", outgoing)
	}
	if text := lastOutgoingText(outgoing[0]); !strings.Contains(text, "运势记录暂时不可用") {
		t.Fatalf("storage-unavailable text = %q", text)
	}
	if renderer.count() != 0 {
		t.Fatalf("storage failure still rendered %d cards", renderer.count())
	}
}

func TestFortuneConfigToggleAppliesWithoutRestart(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, registry := newFortuneManager(t, sender, logier.FortuneOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 8, 0, 0, 0, time.Local) },
		Rand: func(int) int { return 0 },
	}, map[string]any{"enabled": false}, renderer, true)

	if err := manager.HandleEvent(context.Background(), fortunePrivateEvent(20, "今日运势")); err != nil {
		t.Fatal(err)
	}
	if outgoing := sender.snapshot(); len(outgoing) != 0 {
		t.Fatalf("disabled plugin replied: %+v", outgoing)
	}
	if err := registry.Replace(map[string]pluginconfig.Layers{
		logier.FortunePluginID: {Defaults: map[string]any{"enabled": true}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.HandleEvent(context.Background(), fortunePrivateEvent(20, "今日运势")); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 || segmentOf(outgoing[0], 0).Type != "image" {
		t.Fatalf("enabled plugin reply = %+v", outgoing)
	}
}
