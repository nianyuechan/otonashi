package logier_test

import (
	"context"
	"encoding/base64"
	"errors"
	"image/png"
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

type captureSender struct {
	mu       sync.Mutex
	outgoing []message.Outgoing
	err      error
}

func (s *captureSender) SendMessage(_ context.Context, outgoing message.Outgoing) (message.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outgoing = append(s.outgoing, outgoing)
	if s.err != nil {
		return message.Result{}, s.err
	}
	return message.Result{MessageID: 1}, nil
}

func (s *captureSender) setError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

func (s *captureSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *captureSender) snapshot() []message.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]message.Outgoing(nil), s.outgoing...)
}

type fakeEmoji struct {
	mu         sync.Mutex
	calls      int
	categories []string
	segment    sdk.Segment
	err        error
}

func (f *fakeEmoji) Emoji(_ context.Context, category string) (sdk.Segment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.categories = append(f.categories, category)
	if f.err != nil {
		return sdk.Segment{}, f.err
	}
	if f.segment.Type == "" {
		return sdk.Segment{Type: "image", Data: map[string]any{
			"file": "base64://" + base64.StdEncoding.EncodeToString(emojiHubTestImage()),
		}}, nil
	}
	return f.segment, nil
}

func (f *fakeEmoji) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeText struct {
	mu    sync.Mutex
	calls int
	text  string
	err   error
}

func (f *fakeText) Text(context.Context, *sdk.Event) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.text, f.err
}

func (f *fakeText) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func newPokeManager(t *testing.T, sender *captureSender, opts logier.Options, defaults map[string]any) (*pluginmanager.Manager, *pluginconfig.Registry) {
	t.Helper()
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.PluginID: {Defaults: defaults},
	})
	if err != nil {
		t.Fatal(err)
	}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{
		Config: registry,
	})
	if err := manager.Register(logier.New(opts)); err != nil {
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

func pokeEvent(selfID, userID, groupID, targetID int64) *event.Event {
	return &event.Event{
		PostType: "notice", NoticeType: "notify", SubType: "poke",
		SelfID: selfID, UserID: userID, GroupID: groupID, TargetID: targetID,
	}
}

func segmentOf(outgoing message.Outgoing, index int) message.Segment {
	if len(outgoing.Message) <= index {
		return message.Segment{}
	}
	return outgoing.Message[index]
}

func TestPokeIgnoresPokesAimedAtSomeoneElse(t *testing.T) {
	sender := &captureSender{}
	emoji := &fakeEmoji{}
	manager, _ := newPokeManager(t, sender, logier.Options{Emoji: emoji}, nil)

	// A pokes B in a group, and an event without a valid self id: neither may
	// make the bot answer.
	for _, evt := range []*event.Event{
		pokeEvent(10, 20, 100, 30),
		pokeEvent(0, 20, 100, 0),
	} {
		if err := manager.HandleEvent(context.Background(), evt); err != nil {
			t.Fatal(err)
		}
	}
	if outgoing := sender.snapshot(); len(outgoing) != 0 {
		t.Fatalf("unrelated poke produced replies: %+v", outgoing)
	}
	if emoji.count() != 0 {
		t.Fatalf("unrelated poke called emoji provider %d times", emoji.count())
	}
}

func TestPokeUsesEmojiBranchWhenRateSelectsIt(t *testing.T) {
	sender := &captureSender{}
	emoji := &fakeEmoji{}
	text := &fakeText{text: "should not be used"}
	manager, _ := newPokeManager(t, sender, logier.Options{
		Rand:  func() float64 { return 0.10 },
		Emoji: emoji,
		Text:  text,
	}, map[string]any{"emoji_rate": 0.7, "category": "cats"})

	if err := manager.HandleEvent(context.Background(), pokeEvent(10, 20, 100, 10)); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 || outgoing[0].MessageType != "group" || outgoing[0].GroupID != 100 {
		t.Fatalf("emoji reply target = %+v", outgoing)
	}
	if segment := segmentOf(outgoing[0], 0); segment.Type != "image" {
		t.Fatalf("emoji reply segment = %+v", segment)
	}
	if emoji.count() != 1 || len(emoji.categories) != 1 || emoji.categories[0] != "cats" {
		t.Fatalf("emoji provider calls = %d categories=%v", emoji.count(), emoji.categories)
	}
	if text.count() != 0 {
		t.Fatalf("text provider called %d times on the emoji branch", text.count())
	}
}

func TestPokeUsesTextBranchAndPrivateTarget(t *testing.T) {
	sender := &captureSender{}
	emoji := &fakeEmoji{}
	text := &fakeText{text: "戳我干嘛"}
	manager, _ := newPokeManager(t, sender, logier.Options{
		Rand:  func() float64 { return 0.90 },
		Emoji: emoji,
		Text:  text,
	}, map[string]any{"emoji_rate": 0.7})

	if err := manager.HandleEvent(context.Background(), pokeEvent(10, 20, 0, 10)); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 || outgoing[0].MessageType != "private" || outgoing[0].UserID != 20 {
		t.Fatalf("text reply target = %+v", outgoing)
	}
	if got := segmentOf(outgoing[0], 0); got.Type != "text" || got.Data["text"] != "戳我干嘛" {
		t.Fatalf("text reply segment = %+v", got)
	}
	if emoji.count() != 0 || text.count() != 1 {
		t.Fatalf("emoji=%d text=%d", emoji.count(), text.count())
	}
}

func TestPokeFallsBackToEmojiWhenTextProviderFails(t *testing.T) {
	for _, test := range []struct {
		name string
		text *fakeText
	}{
		{"error", &fakeText{err: errors.New("gpt unavailable")}},
		{"empty", &fakeText{text: "   "}},
	} {
		t.Run(test.name, func(t *testing.T) {
			sender := &captureSender{}
			emoji := &fakeEmoji{}
			manager, _ := newPokeManager(t, sender, logier.Options{
				Rand:  func() float64 { return 0.99 },
				Emoji: emoji,
				Text:  test.text,
			}, nil)
			if err := manager.HandleEvent(context.Background(), pokeEvent(10, 20, 100, 10)); err != nil {
				t.Fatal(err)
			}
			outgoing := sender.snapshot()
			if len(outgoing) != 1 || segmentOf(outgoing[0], 0).Type != "image" {
				t.Fatalf("fallback reply = %+v", outgoing)
			}
			if emoji.count() != 1 {
				t.Fatalf("emoji provider calls = %d, want 1", emoji.count())
			}
		})
	}
}

func TestPokeFallsBackToTextWhenEmojiProviderFails(t *testing.T) {
	sender := &captureSender{}
	emoji := &fakeEmoji{err: errors.New("image source down")}
	manager, _ := newPokeManager(t, sender, logier.Options{Emoji: emoji}, nil)

	if err := manager.HandleEvent(context.Background(), pokeEvent(10, 20, 100, 10)); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 {
		t.Fatalf("fallback replies = %+v", outgoing)
	}
	if got := segmentOf(outgoing[0], 0); got.Type != "text" || got.Data["text"] != logier.FallbackText {
		t.Fatalf("fallback segment = %+v", got)
	}
}

func TestPokeRejectsSegmentsOutsideTheInlineImageContract(t *testing.T) {
	cases := []struct {
		name    string
		segment sdk.Segment
	}{
		{"text segment", sdk.Text("not an image")},
		{"remote url", sdk.Segment{Type: "image", Data: map[string]any{"file": "https://example.com/a.png"}}},
		{"file url", sdk.Segment{Type: "image", Data: map[string]any{"file": "file:///C:/synthetic/a.png"}}},
		{"invalid base64", sdk.Segment{Type: "image", Data: map[string]any{"file": "base64://%%%"}}},
		{"png header only", sdk.Segment{Type: "image", Data: map[string]any{"file": "base64://iVBORw=="}}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			sender := &captureSender{}
			manager, _ := newPokeManager(t, sender, logier.Options{
				Emoji: &fakeEmoji{segment: testCase.segment},
			}, nil)
			if err := manager.HandleEvent(context.Background(), pokeEvent(10, 20, 100, 10)); err != nil {
				t.Fatal(err)
			}
			outgoing := sender.snapshot()
			if len(outgoing) != 1 {
				t.Fatalf("outgoing = %+v", outgoing)
			}
			if got := segmentOf(outgoing[0], 0); got.Type != "text" || got.Data["text"] != logier.FallbackText {
				t.Fatalf("unverified segment reached the protocol: %+v", got)
			}
		})
	}
}

func TestPokeWithoutTextProviderAlwaysUsesEmojiAndSkipsRandom(t *testing.T) {
	sender := &captureSender{}
	emoji := &fakeEmoji{}
	randomCalls := 0
	manager, _ := newPokeManager(t, sender, logier.Options{
		Rand:  func() float64 { randomCalls++; return 0.999 },
		Emoji: emoji,
	}, map[string]any{"emoji_rate": 0.0})

	if err := manager.HandleEvent(context.Background(), pokeEvent(10, 20, 100, 10)); err != nil {
		t.Fatal(err)
	}
	if outgoing := sender.snapshot(); len(outgoing) != 1 || segmentOf(outgoing[0], 0).Type != "image" {
		t.Fatalf("reply = %+v", outgoing)
	}
	if randomCalls != 0 {
		t.Fatalf("random source called %d times without a text provider", randomCalls)
	}
}

func TestPokeHotConfigCanDisableAndReenable(t *testing.T) {
	sender := &captureSender{}
	emoji := &fakeEmoji{}
	manager, registry := newPokeManager(t, sender, logier.Options{Emoji: emoji}, map[string]any{"enabled": true})

	if err := manager.HandleEvent(context.Background(), pokeEvent(10, 20, 100, 10)); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 1 {
		t.Fatal("enabled poke did not reply")
	}

	if err := registry.Replace(map[string]pluginconfig.Layers{
		logier.PluginID: {Defaults: map[string]any{"enabled": false}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.HandleEvent(context.Background(), pokeEvent(10, 21, 100, 10)); err != nil {
		t.Fatal(err)
	}
	if outgoing := sender.snapshot(); len(outgoing) != 1 {
		t.Fatalf("disabled plugin replied again: %+v", outgoing)
	}

	if err := registry.Replace(map[string]pluginconfig.Layers{
		logier.PluginID: {Defaults: map[string]any{"enabled": true}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.HandleEvent(context.Background(), pokeEvent(10, 22, 100, 10)); err != nil {
		t.Fatal(err)
	}
	if outgoing := sender.snapshot(); len(outgoing) != 2 {
		t.Fatalf("re-enabled plugin did not reply: %+v", outgoing)
	}
}

func TestDefaultEmojiProviderDrawsADeterministicPNG(t *testing.T) {
	plugin := logier.New(logier.Options{})
	descriptor := plugin.Descriptor()
	if descriptor.ID != logier.PluginID || descriptor.Events[0] != "notice.notify.poke" {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	managerSender := &captureSender{}
	manager, _ := newPokeManager(t, managerSender, logier.Options{}, nil)
	if err := manager.HandleEvent(context.Background(), pokeEvent(10, 20, 100, 10)); err != nil {
		t.Fatal(err)
	}
	outgoing := managerSender.snapshot()
	if len(outgoing) != 1 {
		t.Fatalf("outgoing = %+v", outgoing)
	}
	segment := segmentOf(outgoing[0], 0)
	file, _ := segment.Data["file"].(string)
	if segment.Type != "image" || !strings.HasPrefix(file, "base64://") {
		t.Fatalf("default emoji segment = %+v", segment)
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(file, "base64://"))
	if err != nil {
		t.Fatal(err)
	}
	image, err := png.Decode(strings.NewReader(string(data)))
	if err != nil {
		t.Fatalf("placeholder is not a PNG: %v", err)
	}
	if image.Bounds().Dx() != 96 || image.Bounds().Dy() != 96 {
		t.Fatalf("placeholder size = %v", image.Bounds().Size())
	}
}
