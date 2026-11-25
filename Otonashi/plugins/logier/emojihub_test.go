package logier_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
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

var (
	emojiHubTestImageOnce  sync.Once
	emojiHubTestImageBytes []byte
)

// emojiHubTestImage builds a fully decodable 2x2 PNG. A four-byte PNG header is
// not an image: the output contract decodes the whole payload, so every success
// fixture must pass the same validation a real provider would.
func emojiHubTestImage() []byte {
	emojiHubTestImageOnce.Do(func() {
		picture := image.NewRGBA(image.Rect(0, 0, 2, 2))
		picture.Set(0, 0, color.RGBA{R: 0x2A, G: 0x1E, B: 0x44, A: 0xFF})
		var buffer bytes.Buffer
		if err := png.Encode(&buffer, picture); err != nil {
			panic(err)
		}
		emojiHubTestImageBytes = buffer.Bytes()
	})
	return append([]byte(nil), emojiHubTestImageBytes...)
}

type emojiHubRecordingProvider struct {
	mu    sync.Mutex
	calls []string
	fn    func(category string) (sdk.Segment, error)
}

func (p *emojiHubRecordingProvider) Emoji(_ context.Context, category string) (sdk.Segment, error) {
	p.mu.Lock()
	p.calls = append(p.calls, category)
	p.mu.Unlock()
	if p.fn != nil {
		return p.fn(category)
	}
	return sdk.ImagePNG(emojiHubTestImage()), nil
}

func (p *emojiHubRecordingProvider) categories() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.calls...)
}

// emojiHubSparseProvider is an EmojiProvider plus the optional category lister,
// modelling an operator library that only contains some of the 21 categories.
type emojiHubSparseProvider struct {
	*emojiHubRecordingProvider
	available []string
}

func (p *emojiHubSparseProvider) EmojiCategories() []string {
	return append([]string(nil), p.available...)
}

func newEmojiHubManager(t *testing.T, sender *captureSender, opts logier.EmojiHubOptions, defaults map[string]any) (*pluginmanager.Manager, *pluginconfig.Registry) {
	t.Helper()
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.EmojiHubPluginID: {Defaults: defaults},
	})
	if err != nil {
		t.Fatal(err)
	}
	_manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{Config: registry})
	if err := _manager.Register(logier.NewEmojiHub(opts)); err != nil {
		t.Fatal(err)
	}
	if err := _manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := _manager.Stop(ctx); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
	})
	return _manager, registry
}

func emojiHubEvent(userID, groupID int64, text string) *event.Event {
	messageType := "private"
	if groupID > 0 {
		messageType = "group"
	}
	return &event.Event{
		PostType: "message", MessageType: messageType, SelfID: 10,
		UserID: userID, GroupID: groupID, MessageID: 900 + userID,
		Message: []message.Segment{message.Text(text)},
		Sender:  event.Sender{UserID: userID, Nickname: "表情测试员", Card: "群名片"},
	}
}

func emojiHubOutgoingText(t *testing.T, sender *captureSender) string {
	t.Helper()
	outgoing := sender.snapshot()
	if len(outgoing) == 0 {
		return ""
	}
	return lastOutgoingText(outgoing[len(outgoing)-1])
}

func assertEmojiHubImage(t *testing.T, sender *captureSender) {
	t.Helper()
	outgoing := sender.snapshot()
	if len(outgoing) != 1 {
		t.Fatalf("outgoing = %+v, want one message", outgoing)
	}
	if len(outgoing[0].Message) != 1 || segmentOf(outgoing[0], 0).Type != "image" {
		t.Fatalf("reply segments = %+v, want one image", outgoing[0].Message)
	}
	file, _ := segmentOf(outgoing[0], 0).Data["file"].(string)
	if !strings.HasPrefix(file, "base64://") {
		t.Fatalf("image file = %q, want base64://", file)
	}
}

func TestEmojiHubSpecifiedCategorySendsOnlyAnImage(t *testing.T) {
	sender := &captureSender{}
	provider := &emojiHubRecordingProvider{}
	manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}, nil)
	if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "阿夸")); err != nil {
		t.Fatal(err)
	}
	assertEmojiHubImage(t, sender)
	if calls := provider.categories(); fmt.Sprint(calls) != "[阿夸]" {
		t.Fatalf("provider calls = %v", calls)
	}
}

func TestEmojiHubRepositoryUsesOrderedCategoryIndex(t *testing.T) {
	sender := &captureSender{}
	provider := &emojiHubRecordingProvider{}
	manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}, nil)
	if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "表情包")); err != nil {
		t.Fatal(err)
	}
	assertEmojiHubImage(t, sender)
	if calls := provider.categories(); fmt.Sprint(calls) != "[3bk]" {
		t.Fatalf("provider calls = %v, want the first index category", calls)
	}
}

func TestEmojiHubSparseProviderRepositoryIntersectsAvailableCategories(t *testing.T) {
	sender := &captureSender{}
	provider := &emojiHubSparseProvider{emojiHubRecordingProvider: &emojiHubRecordingProvider{}, available: []string{"阿夸"}}
	manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}, nil)
	if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "表情包")); err != nil {
		t.Fatal(err)
	}
	assertEmojiHubImage(t, sender)
	if calls := provider.categories(); fmt.Sprint(calls) != "[阿夸]" {
		t.Fatalf("provider calls = %v, want the only available repository category", calls)
	}

	// Only poke/自定义 material, none of the 21 repository categories: the
	// repository must report "no category", not pick an unavailable category or
	// mix the default category into the pool.
	sender = &captureSender{}
	provider = &emojiHubSparseProvider{emojiHubRecordingProvider: &emojiHubRecordingProvider{}, available: []string{"default", "自定义"}}
	manager, _ = newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}, map[string]any{"custom_rate": 0})
	if err := manager.HandleEvent(context.Background(), emojiHubEvent(21, 100, "表情包")); err != nil {
		t.Fatal(err)
	}
	if got := emojiHubOutgoingText(t, sender); got != "当前没有可用的表情分类。" {
		t.Fatalf("reply = %q", got)
	}
	if calls := provider.categories(); len(calls) != 0 {
		t.Fatalf("provider calls = %v, want none", calls)
	}
}

func TestEmojiHubSparseProviderMissingCategoryText(t *testing.T) {
	provider := &emojiHubSparseProvider{
		emojiHubRecordingProvider: &emojiHubRecordingProvider{fn: func(category string) (sdk.Segment, error) {
			return sdk.Segment{}, fmt.Errorf("%w: %q", logier.ErrEmojiCategoryEmpty, category)
		}},
		available: []string{"阿夸"},
	}
	sender := &captureSender{}
	manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}, nil)
	if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "心海")); err != nil {
		t.Fatal(err)
	}
	if got := emojiHubOutgoingText(t, sender); got != "该表情分类暂无本地素材。" {
		t.Fatalf("missing category reply = %q", got)
	}

	if err := manager.HandleEvent(context.Background(), emojiHubEvent(21, 100, "自定义表情包")); err != nil {
		t.Fatal(err)
	}
	if got := emojiHubOutgoingText(t, sender); got != "自定义表情素材暂不可用。" {
		t.Fatalf("missing custom reply = %q", got)
	}
}

func TestEmojiHubCustomCommandsUseTheCustomCategory(t *testing.T) {
	sender := &captureSender{}
	provider := &emojiHubRecordingProvider{}
	manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}, nil)
	for index, text := range []string{"自定义表情包", "我的表情包", "#自定义表情包"} {
		if err := manager.HandleEvent(context.Background(), emojiHubEvent(int64(20+index), 100, text)); err != nil {
			t.Fatal(err)
		}
	}
	if calls := provider.categories(); fmt.Sprint(calls) != "[自定义 自定义 自定义]" {
		t.Fatalf("provider calls = %v", calls)
	}
	if got := len(sender.snapshot()); got != 3 {
		t.Fatalf("replies = %d, want 3", got)
	}
}

func TestEmojiHubCustomRateBoundaries(t *testing.T) {
	t.Run("zero never selects custom", func(t *testing.T) {
		sender := &captureSender{}
		provider := &emojiHubRecordingProvider{}
		random := &sequenceRand{values: []int{0}}
		manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: random.intn, Emoji: provider}, map[string]any{"custom_rate": 0})
		if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "表情包仓库")); err != nil {
			t.Fatal(err)
		}
		if calls := provider.categories(); fmt.Sprint(calls) != "[3bk]" || random.count() != 1 {
			t.Fatalf("calls = %v, random = %d", calls, random.count())
		}
	})
	t.Run("one always selects custom", func(t *testing.T) {
		sender := &captureSender{}
		provider := &emojiHubRecordingProvider{}
		random := &sequenceRand{values: []int{9999}}
		manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: random.intn, Emoji: provider}, map[string]any{"custom_rate": 1})
		if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "表情包仓库")); err != nil {
			t.Fatal(err)
		}
		if calls := provider.categories(); fmt.Sprint(calls) != "[自定义]" || random.count() != 1 {
			t.Fatalf("calls = %v, random = %d", calls, random.count())
		}
	})
	t.Run("quarter boundary is exact", func(t *testing.T) {
		sender := &captureSender{}
		provider := &emojiHubRecordingProvider{}
		random := &sequenceRand{values: []int{2499, 0}}
		manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: random.intn, Emoji: provider}, map[string]any{"custom_rate": 0.25})
		if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "表情包仓库")); err != nil {
			t.Fatal(err)
		}
		if calls := provider.categories(); fmt.Sprint(calls) != "[自定义]" {
			t.Fatalf("below threshold calls = %v", calls)
		}

		sender = &captureSender{}
		provider = &emojiHubRecordingProvider{}
		random = &sequenceRand{values: []int{2500, 0}}
		manager, _ = newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: random.intn, Emoji: provider}, map[string]any{"custom_rate": 0.25})
		if err := manager.HandleEvent(context.Background(), emojiHubEvent(21, 100, "表情包仓库")); err != nil {
			t.Fatal(err)
		}
		if calls := provider.categories(); fmt.Sprint(calls) != "[3bk]" {
			t.Fatalf("at threshold calls = %v", calls)
		}
	})
}

func TestEmojiHubBlacklistGroupPriorityAndPrivateDefault(t *testing.T) {
	defaults := map[string]any{
		"blacklist": []map[string]any{
			{"group": "default", "categories": []string{"阿夸", "龙图"}},
			{"group": 100, "categories": []string{"龙图"}},
		},
	}
	sender := &captureSender{}
	provider := &emojiHubRecordingProvider{}
	manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}, defaults)

	cases := []struct {
		name      string
		groupID   int64
		text      string
		wantImage bool
		wantCalls int
		wantReply string
	}{
		{"group override allows a default-disabled category", 100, "阿夸", true, 1, ""},
		{"group override disables 龙图", 100, "龙图", false, 0, "该表情分类已被禁用。"},
		{"other group falls back to default", 200, "阿夸", false, 0, "该表情分类已被禁用。"},
		{"private uses default", 0, "阿夸", false, 0, "该表情分类已被禁用。"},
		{"group override allows 龙图 when default allows it", 100, "龙图表情包", false, 0, "该表情分类已被禁用。"},
	}
	calls := 0
	for index, test := range cases {
		userID := int64(20 + index)
		if err := manager.HandleEvent(context.Background(), emojiHubEvent(userID, test.groupID, test.text)); err != nil {
			t.Fatal(err)
		}
		if test.wantImage {
			outgoing := sender.snapshot()
			last := outgoing[len(outgoing)-1]
			if len(last.Message) != 1 || segmentOf(last, 0).Type != "image" {
				t.Fatalf("%s: reply = %+v", test.name, last.Message)
			}
		} else {
			if text := emojiHubOutgoingText(t, sender); text != test.wantReply {
				t.Fatalf("%s: text = %q, want %q", test.name, text, test.wantReply)
			}
		}
		calls += test.wantCalls
	}
	if got := provider.categories(); len(got) != calls || fmt.Sprint(got) != "[阿夸]" {
		t.Fatalf("provider calls = %v, want %d and only 阿夸", got, calls)
	}
}

func TestEmojiHubEmptyGroupEntryOverridesDefault(t *testing.T) {
	defaults := map[string]any{
		"blacklist": []map[string]any{
			{"group": "default", "categories": []string{"阿夸"}},
			{"group": 100, "categories": []string{}},
		},
	}
	sender := &captureSender{}
	provider := &emojiHubRecordingProvider{}
	manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}, defaults)
	if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "阿夸")); err != nil {
		t.Fatal(err)
	}
	assertEmojiHubImage(t, sender)
	if calls := provider.categories(); fmt.Sprint(calls) != "[阿夸]" {
		t.Fatalf("provider calls = %v", calls)
	}
}

func TestEmojiHubRepositoryCategoryBlacklisted(t *testing.T) {
	sender := &captureSender{}
	provider := &emojiHubRecordingProvider{}
	manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}, map[string]any{
		"blacklist": []map[string]any{{"group": "default", "categories": []string{"表情包仓库"}}},
	})
	if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "表情包")); err != nil {
		t.Fatal(err)
	}
	if text := emojiHubOutgoingText(t, sender); text != "该表情分类已被禁用。" {
		t.Fatalf("text = %q", text)
	}
	if len(provider.categories()) != 0 {
		t.Fatalf("provider called for a blacklisted repository: %v", provider.categories())
	}
}

func TestEmojiHubAllCategoriesDisabled(t *testing.T) {
	all := []string{
		"3bk", "七濑胡桃", "吉伊卡哇", "喵内", "孤独摇滚", "亚托莉", "小狐狸", "心海",
		"小黑子", "狗妈", "柴郡", "白圣女", "真寻酱", "羽衣", "碧蓝档案", "阿喵喵",
		"甘城猫猫", "阿夸", "阿尼亚", "猫猫虫咖波", "龙图",
	}
	sender := &captureSender{}
	provider := &emojiHubRecordingProvider{}
	random := &sequenceRand{values: []int{0}}
	manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: random.intn, Emoji: provider}, map[string]any{
		"blacklist": []map[string]any{{"group": "default", "categories": all}},
	})
	if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "表情包")); err != nil {
		t.Fatal(err)
	}
	if text := emojiHubOutgoingText(t, sender); text != "当前没有可用的表情分类。" {
		t.Fatalf("text = %q", text)
	}
	if len(provider.categories()) != 0 || random.count() != 0 {
		t.Fatalf("provider = %v, random = %d", provider.categories(), random.count())
	}
}

func TestEmojiHubAllCategoriesDisabledStillAllowsCustomWhenRateOne(t *testing.T) {
	all := []string{
		"3bk", "七濑胡桃", "吉伊卡哇", "喵内", "孤独摇滚", "亚托莉", "小狐狸", "心海",
		"小黑子", "狗妈", "柴郡", "白圣女", "真寻酱", "羽衣", "碧蓝档案", "阿喵喵",
		"甘城猫猫", "阿夸", "阿尼亚", "猫猫虫咖波", "龙图",
	}
	sender := &captureSender{}
	provider := &emojiHubRecordingProvider{}
	random := &sequenceRand{values: []int{0}}
	manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: random.intn, Emoji: provider}, map[string]any{
		"custom_rate": 1,
		"blacklist":   []map[string]any{{"group": "default", "categories": all}},
	})
	if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "表情包")); err != nil {
		t.Fatal(err)
	}
	assertEmojiHubImage(t, sender)
	if calls := provider.categories(); fmt.Sprint(calls) != "[自定义]" {
		t.Fatalf("provider calls = %v", calls)
	}
}

func TestEmojiHubCustomBlacklistIsNotBypassedByRate(t *testing.T) {
	sender := &captureSender{}
	provider := &emojiHubRecordingProvider{}
	random := &sequenceRand{values: []int{0}}
	manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: random.intn, Emoji: provider}, map[string]any{
		"custom_rate": 1,
		"blacklist":   []map[string]any{{"group": "default", "categories": []string{"自定义"}}},
	})
	if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "表情包")); err != nil {
		t.Fatal(err)
	}
	assertEmojiHubImage(t, sender)
	if calls := provider.categories(); fmt.Sprint(calls) != "[3bk]" {
		t.Fatalf("provider calls = %v, want a repository category", calls)
	}
}

func TestEmojiHubProviderFailuresNeverSendBrokenSegments(t *testing.T) {
	cases := []struct {
		name string
		fn   func(string) (sdk.Segment, error)
		want string
	}{
		{"provider error", func(string) (sdk.Segment, error) {
			return sdk.Segment{}, errors.New("secret backend detail")
		}, "表情包获取失败，请稍后重试。"},
		{"empty segment", func(string) (sdk.Segment, error) { return sdk.Segment{}, nil }, "表情包获取失败，请稍后重试。"},
		{"text segment", func(string) (sdk.Segment, error) { return sdk.Text("not an image"), nil }, "表情包获取失败，请稍后重试。"},
		{"image without file", func(string) (sdk.Segment, error) {
			return sdk.Segment{Type: "image", Data: map[string]any{}}, nil
		}, "表情包获取失败，请稍后重试。"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			sender := &captureSender{}
			provider := &emojiHubRecordingProvider{fn: test.fn}
			manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}, nil)
			if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "阿夸")); err != nil {
				t.Fatal(err)
			}
			text := emojiHubOutgoingText(t, sender)
			if text != test.want {
				t.Fatalf("text = %q, want %q", text, test.want)
			}
			if strings.Contains(text, "secret") {
				t.Fatalf("provider error leaked into the reply: %q", text)
			}
			outgoing := sender.snapshot()
			if len(outgoing) != 1 || len(outgoing[0].Message) != 1 || segmentOf(outgoing[0], 0).Type != "text" {
				t.Fatalf("reply = %+v", outgoing)
			}
		})
	}
}

func TestEmojiHubCancellationSendsNothing(t *testing.T) {
	t.Run("canceled event context", func(t *testing.T) {
		sender := &captureSender{}
		provider := &emojiHubRecordingProvider{}
		manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}, nil)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := manager.HandleEvent(ctx, emojiHubEvent(20, 100, "阿夸")); err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled event error = %v", err)
		}
		if len(sender.snapshot()) != 0 || len(provider.categories()) != 0 {
			t.Fatalf("outgoing = %+v, provider = %v", sender.snapshot(), provider.categories())
		}
	})
	t.Run("provider returns context canceled", func(t *testing.T) {
		sender := &captureSender{}
		provider := &emojiHubRecordingProvider{fn: func(string) (sdk.Segment, error) {
			return sdk.Segment{}, context.Canceled
		}}
		manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}, nil)
		if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "阿夸")); err != nil {
			t.Fatal(err)
		}
		if len(sender.snapshot()) != 0 {
			t.Fatalf("outgoing after cancellation = %+v", sender.snapshot())
		}
	})
}

func TestEmojiHubDisabledConfigAndReload(t *testing.T) {
	sender := &captureSender{}
	provider := &emojiHubRecordingProvider{}
	manager, registry := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}, map[string]any{"enabled": false})
	if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "阿夸")); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 0 || len(provider.categories()) != 0 {
		t.Fatalf("disabled plugin replied: %+v", sender.snapshot())
	}
	if err := registry.Replace(map[string]pluginconfig.Layers{
		logier.EmojiHubPluginID: {Defaults: map[string]any{"enabled": true}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.HandleEvent(context.Background(), emojiHubEvent(21, 100, "阿夸")); err != nil {
		t.Fatal(err)
	}
	assertEmojiHubImage(t, sender)
	if calls := provider.categories(); fmt.Sprint(calls) != "[阿夸]" {
		t.Fatalf("provider calls after reload = %v", calls)
	}
}

func TestEmojiHubMalformedConfigurationFallsBack(t *testing.T) {
	sender := &captureSender{}
	provider := &emojiHubRecordingProvider{}
	manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}, map[string]any{
		"enabled":     "not-a-bool",
		"custom_rate": "not-a-number",
		"blacklist":   []any{"not-an-object", map[string]any{"group": true, "categories": []string{"阿夸"}}},
	})
	if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "表情包")); err != nil {
		t.Fatal(err)
	}
	assertEmojiHubImage(t, sender)
	if calls := provider.categories(); fmt.Sprint(calls) != "[3bk]" {
		t.Fatalf("provider calls = %v", calls)
	}
}

func TestEmojiHubRateOutOfRangeIsClamped(t *testing.T) {
	sender := &captureSender{}
	provider := &emojiHubRecordingProvider{}
	random := &sequenceRand{values: []int{0}}
	manager, registry := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: random.intn, Emoji: provider}, map[string]any{"custom_rate": -3})
	if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "表情包")); err != nil {
		t.Fatal(err)
	}
	if calls := provider.categories(); fmt.Sprint(calls) != "[3bk]" {
		t.Fatalf("negative rate calls = %v", calls)
	}
	if err := registry.Replace(map[string]pluginconfig.Layers{
		logier.EmojiHubPluginID: {Defaults: map[string]any{"custom_rate": 9}},
	}); err != nil {
		t.Fatal(err)
	}
	random.values = []int{9999}
	if err := manager.HandleEvent(context.Background(), emojiHubEvent(21, 100, "表情包")); err != nil {
		t.Fatal(err)
	}
	if calls := provider.categories(); fmt.Sprint(calls) != "[3bk 自定义]" {
		t.Fatalf("oversized rate calls = %v", calls)
	}
}

func TestEmojiHubDoesNotSwallowOtherCommands(t *testing.T) {
	sender := &captureSender{}
	provider := &emojiHubRecordingProvider{}
	manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}, nil)
	for index, text := range []string{
		"算卦", "悔卦", "今日运势", "签到", "今日老婆", "戳一戳",
		"帮我表情包", "表情包仓库吗", "emoji hub", "阿夸吗",
	} {
		if err := manager.HandleEvent(context.Background(), emojiHubEvent(int64(20+index), 100, text)); err != nil {
			t.Fatal(err)
		}
	}
	if len(sender.snapshot()) != 0 || len(provider.categories()) != 0 {
		t.Fatalf("non-command inputs replied: %+v", sender.snapshot())
	}
}

func emojiHubTestGIF(t *testing.T) []byte {
	t.Helper()
	palette := color.Palette{
		color.RGBA{R: 0x2A, G: 0x1E, B: 0x44, A: 0xFF},
		color.RGBA{R: 0xF7, G: 0xC9, B: 0x4A, A: 0xFF},
	}
	first := image.NewPaletted(image.Rect(0, 0, 4, 4), palette)
	second := image.NewPaletted(image.Rect(0, 0, 4, 4), palette)
	for index := range second.Pix {
		second.Pix[index] = 1
	}
	var buffer bytes.Buffer
	if err := gif.EncodeAll(&buffer, &gif.GIF{
		Image: []*image.Paletted{first, second},
		Delay: []int{10, 10},
	}); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func emojiHubTestJPEG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			picture.Set(x, y, color.RGBA{R: uint8(0x20 + x), G: uint8(0x40 + y), B: 0x80, A: 0xFF})
		}
	}
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, picture, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestEmojiHubOutputsVerifiedInlineImageBytes(t *testing.T) {
	pngBytes := emojiHubTestImage()
	gifBytes := emojiHubTestGIF(t)
	jpegBytes := emojiHubTestJPEG(t)
	cases := []struct {
		name  string
		data  []byte
		check func(*testing.T, []byte)
	}{
		{"png", pngBytes, func(t *testing.T, data []byte) {
			config, format, err := image.DecodeConfig(bytes.NewReader(data))
			if err != nil || format != "png" || config.Width != 2 || config.Height != 2 {
				t.Fatalf("decoded png config = %+v format=%q err=%v", config, format, err)
			}
		}},
		{"jpeg", jpegBytes, func(t *testing.T, data []byte) {
			config, format, err := image.DecodeConfig(bytes.NewReader(data))
			if err != nil || format != "jpeg" || config.Width != 8 || config.Height != 8 {
				t.Fatalf("decoded jpeg config = %+v format=%q err=%v", config, format, err)
			}
		}},
		{"animated gif keeps every frame", gifBytes, func(t *testing.T, data []byte) {
			animation, err := gif.DecodeAll(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if len(animation.Image) != 2 {
				t.Fatalf("gif frames = %d, want 2", len(animation.Image))
			}
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			sender := &captureSender{}
			provider := &emojiHubRecordingProvider{fn: func(string) (sdk.Segment, error) {
				return sdk.ImagePNG(test.data), nil
			}}
			manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}, nil)
			if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "阿夸")); err != nil {
				t.Fatal(err)
			}
			outgoing := sender.snapshot()
			if len(outgoing) != 1 || len(outgoing[0].Message) != 1 || segmentOf(outgoing[0], 0).Type != "image" {
				t.Fatalf("outgoing = %+v, want one image", outgoing)
			}
			segment := segmentOf(outgoing[0], 0)
			if len(segment.Data) != 1 {
				t.Fatalf("segment data = %+v, want only file", segment.Data)
			}
			file, _ := segment.Data["file"].(string)
			encoded, ok := strings.CutPrefix(file, "base64://")
			if !ok {
				t.Fatalf("file = %q, want base64://", file)
			}
			decoded, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(decoded, test.data) {
				t.Fatalf("sent bytes differ from the verified provider bytes")
			}
			test.check(t, decoded)
		})
	}
}

func TestEmojiHubRejectsNonInlineOrCorruptSources(t *testing.T) {
	pngBytes := emojiHubTestImage()
	gifBytes := emojiHubTestGIF(t)
	cases := []struct {
		name string
		data any
	}{
		{"https url", "https://example.invalid/image.png"},
		{"http url", "http://example.invalid/image.png"},
		{"file url", "file:///C:/synthetic/image.png"},
		{"windows path", `C:\synthetic\image.png`},
		{"posix path", "/tmp/synthetic/image.png"},
		{"data uri", "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)},
		{"empty file", ""},
		{"non-string file", 42},
		{"invalid base64", "base64://%%%"},
		{"four byte png header", "base64://iVBORw=="},
		{"truncated png", "base64://" + base64.StdEncoding.EncodeToString(pngBytes[:len(pngBytes)-12])},
		{"truncated gif", "base64://" + base64.StdEncoding.EncodeToString(gifBytes[:len(gifBytes)-8])},
		{"unsupported format", "base64://" + base64.StdEncoding.EncodeToString([]byte("BM-synthetic-bitmap"))},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			sender := &captureSender{}
			provider := &emojiHubRecordingProvider{fn: func(string) (sdk.Segment, error) {
				data := map[string]any{"file": test.data}
				return sdk.Segment{Type: "image", Data: data}, nil
			}}
			manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}, nil)
			if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "阿夸")); err != nil {
				t.Fatal(err)
			}
			outgoing := sender.snapshot()
			if len(outgoing) != 1 || len(outgoing[0].Message) != 1 {
				t.Fatalf("%s: outgoing = %+v, want one reply", test.name, outgoing)
			}
			segment := segmentOf(outgoing[0], 0)
			text, _ := segment.Data["text"].(string)
			if segment.Type != "text" || text != "表情包获取失败，请稍后重试。" {
				t.Fatalf("%s: reply = %+v", test.name, segment)
			}
			for _, forbidden := range []string{"example.invalid", "synthetic", "C:\\", "/tmp/", "BM-"} {
				if strings.Contains(text, forbidden) {
					t.Fatalf("%s: rejection leaked %q in %q", test.name, forbidden, text)
				}
			}
		})
	}
}

func TestEmojiHubProviderOnlyFileFieldIsForwarded(t *testing.T) {
	sender := &captureSender{}
	provider := &emojiHubRecordingProvider{fn: func(string) (sdk.Segment, error) {
		return sdk.Segment{Type: "image", Data: map[string]any{
			"file":     "base64://" + base64.StdEncoding.EncodeToString(emojiHubTestImage()),
			"url":      "https://example.invalid/leak.png",
			"summary":  "[动画表情]",
			"sub_type": "1",
		}}, nil
	}}
	manager, _ := newEmojiHubManager(t, sender, logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}, nil)
	if err := manager.HandleEvent(context.Background(), emojiHubEvent(20, 100, "阿夸")); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 || len(outgoing[0].Message) != 1 {
		t.Fatalf("outgoing = %+v", outgoing)
	}
	segment := segmentOf(outgoing[0], 0)
	if segment.Type != "image" || len(segment.Data) != 1 {
		t.Fatalf("segment = %+v, want one image with only file", segment)
	}
	if _, ok := segment.Data["file"]; !ok {
		t.Fatalf("segment data lacks file: %+v", segment.Data)
	}
	for _, key := range []string{"url", "summary", "sub_type"} {
		if _, ok := segment.Data[key]; ok {
			t.Fatalf("provider field %q was forwarded: %+v", key, segment.Data)
		}
	}
}
