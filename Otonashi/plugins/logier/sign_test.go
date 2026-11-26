package logier_test

import (
	"context"
	"errors"
	htmlpkg "html"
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

type fixedQuote struct {
	text string
	err  error
}

func (q fixedQuote) Quote(context.Context) (string, error) { return q.text, q.err }

func newSignManager(t *testing.T, sender *captureSender, opts logier.SignOptions, defaults map[string]any, renderer sdk.Renderer, withStore bool) (*pluginmanager.Manager, *pluginconfig.Registry) {
	t.Helper()
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.SignPluginID: {Defaults: defaults},
	})
	if err != nil {
		t.Fatal(err)
	}
	options := pluginmanager.Options{Config: registry, Render: renderer}
	if withStore {
		options.Stores = storage.NewMemory()
	}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), options)
	if err := manager.Register(logier.NewSign(opts)); err != nil {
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

func signGroupEvent(userID int64, text string) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "group", SelfID: 10,
		UserID: userID, GroupID: 100, MessageID: 600, Message: []message.Segment{message.Text(text)},
		Sender: event.Sender{UserID: userID, Nickname: "签到员", Card: "签到名片"},
	}
}

func signPrivateEvent(userID int64, text string) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "private", SelfID: 10,
		UserID: userID, MessageID: 601, Message: []message.Segment{message.Text(text)},
		Sender: event.Sender{UserID: userID, Nickname: "私聊签到员"},
	}
}

var (
	signSpanPattern  = regexp.MustCompile(`<span class="([^"]+)">([^<]*)</span>`)
	signFavorPattern = regexp.MustCompile(`<span class="pill pill--accent">好感度 ([^<]+)</span>`)
	signRankPattern  = regexp.MustCompile(`<span class="pill">群排名 · 第 ([0-9]+) 位</span>`)
)

func signSpanText(html, class string) string {
	for _, match := range signSpanPattern.FindAllStringSubmatch(html, -1) {
		if match[1] == class {
			return htmlpkg.UnescapeString(match[2])
		}
	}
	return ""
}

func signDivText(html, class string) string {
	return htmlpkg.UnescapeString(fortuneDivText(html, class))
}

// signHighlights returns the profile-meta values in order: favor, then the
// rank label when the check-in happened in a group. A private card has only
// the favor. The rank label is normalized to the old "第N位" test form.
func signHighlights(html string) []string {
	values := make([]string, 0, 2)
	if match := signFavorPattern.FindStringSubmatch(html); len(match) == 2 {
		values = append(values, htmlpkg.UnescapeString(match[1]))
	}
	if match := signRankPattern.FindStringSubmatch(html); len(match) == 2 {
		values = append(values, "第"+match[1]+"位")
	}
	return values
}

func fixedGain(value int) func(int) int {
	return func(int) int { return value }
}

type fixedAvatar struct {
	image logier.Illustration
	err   error
}

func (a fixedAvatar) Avatar(context.Context, logier.AvatarRequest) (logier.Illustration, error) {
	return a.image, a.err
}

// TestSignCardEmbedsAvatarAndCompactGainStat checks the two user-visible
// details added for the check-in card: the avatar image replaces the initial
// placeholder when the provider returns bytes, and the first stat is the short
// +N 好感 form rather than the repeat sentence that used to be clipped.
func TestSignCardEmbedsAvatarAndCompactGainStat(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	avatars := fixedAvatar{image: logier.Illustration{
		Data: []byte("avatar-bytes"),
		MIME: "image/png",
	}}
	manager, _ := newSignManager(t, sender, logier.SignOptions{
		Now:      func() time.Time { return time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local) },
		RandIntn: fixedGain(5),
		Quote:    fixedQuote{text: "今天也要好好吃饭。"},
		Avatar:   avatars,
	}, nil, renderer, true)
	if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
		t.Fatal(err)
	}
	html := htmlpkg.UnescapeString(renderer.last().HTML)
	if !strings.Contains(html, `<span class="stat-value">+6 好感</span>`) {
		t.Fatal("first stat is not the compact +N 好感 form")
	}
	if !strings.Contains(html, `<img class="avatar" src="data:image/png;base64,`) {
		t.Fatal("validated avatar was not embedded in the card")
	}
	if strings.Contains(html, `<div class="avatar">签</div>`) {
		t.Fatal("avatar placeholder remained beside a real avatar")
	}
}

func TestSignAddsGainOncePerDay(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newSignManager(t, sender, logier.SignOptions{
		Now:      func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		RandIntn: fixedGain(3),
		Quote:    fixedQuote{text: "固定寄语"},
	}, nil, renderer, true)

	if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
		t.Fatal(err)
	}
	first := renderer.last().HTML
	if got := signDivText(first, "sign-line"); got != "好感度+4" {
		t.Fatalf("first sign line = %q", got)
	}
	if got := signSpanText(first, "greeting"); got != "上午好！" {
		t.Fatalf("greeting = %q", got)
	}
	if got := signSpanText(first, "name"); got != "签到员" {
		t.Fatalf("name = %q", got)
	}
	if got := signDivText(first, "date-text"); got != "2026/11/16" {
		t.Fatalf("date = %q", got)
	}
	if got := signDivText(first, "quote"); got != "固定寄语" {
		t.Fatalf("quote = %q", got)
	}
	if values := signHighlights(first); len(values) != 2 || values[0] != "4" || values[1] != "第1位" {
		t.Fatalf("first sign footer = %v", values)
	}

	// A repeat on the same day must not add favor or days.
	if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "#打卡")); err != nil {
		t.Fatal(err)
	}
	second := renderer.last().HTML
	if got := signDivText(second, "sign-line"); got != "今日已签到，今日已获得 +4 好感" {
		t.Fatalf("repeat sign line = %q", got)
	}
	if values := signHighlights(second); len(values) != 2 || values[0] != "4" || values[1] != "第1位" {
		t.Fatalf("repeat sign footer = %v", values)
	}
}

func TestSignUsesAvatarImageAndKeepsImageFallback(t *testing.T) {
	avatar := logier.Illustration{Data: signStylePNG(t, 4, 4), MIME: "image/png"}
	for _, test := range []struct {
		name     string
		provider fixedAvatar
		wantURI  bool
	}{
		{name: "validated avatar", provider: fixedAvatar{image: avatar}, wantURI: true},
		{name: "provider error", provider: fixedAvatar{err: errors.New("avatar unavailable")}},
		{name: "empty avatar", provider: fixedAvatar{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			sender := &captureSender{}
			renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
			manager, _ := newSignManager(t, sender, logier.SignOptions{
				Now:      func() time.Time { return time.Date(2026, 11, 19, 10, 0, 0, 0, time.Local) },
				RandIntn: fixedGain(3), Quote: fixedQuote{text: "固定寄语"}, Avatar: test.provider,
			}, nil, renderer, true)
			if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
				t.Fatal(err)
			}
			html := htmlpkg.UnescapeString(renderer.last().HTML)
			if test.wantURI {
				if !strings.Contains(html, `<img class="avatar" src="`+avatar.DataURI()+`"`) {
					t.Fatal("sign card did not embed the validated avatar")
				}
			} else if !strings.Contains(html, `<div class="avatar">签</div>`) {
				t.Fatalf("sign card lost its placeholder after avatar failure: %s", html)
			}
			outgoing := sender.snapshot()
			if len(outgoing) != 1 || segmentOf(outgoing[0], len(outgoing[0].Message)-1).Type != "image" {
				t.Fatalf("avatar failure degraded the whole card to text: %+v", outgoing)
			}
		})
	}
}

func TestSignCrossDayAddsFavorAndDay(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	day := time.Date(2026, 11, 16, 20, 0, 0, 0, time.Local)
	manager, _ := newSignManager(t, sender, logier.SignOptions{
		Now:      func() time.Time { return day },
		RandIntn: fixedGain(3),
		Quote:    fixedQuote{text: "固定寄语"},
	}, nil, renderer, true)

	if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "签到")); err != nil {
		t.Fatal(err)
	}
	if values := signHighlights(renderer.last().HTML); len(values) != 2 || values[0] != "4" || values[1] != "第1位" {
		t.Fatalf("day one footer = %v", values)
	}

	day = day.Add(24 * time.Hour)
	if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "签到")); err != nil {
		t.Fatal(err)
	}
	html := renderer.last().HTML
	if got := signSpanText(html, "greeting"); got != "晚上好！" {
		t.Fatalf("next day greeting = %q", got)
	}
	if got := signDivText(html, "sign-line"); got != "好感度+4" {
		t.Fatalf("next day sign line = %q", got)
	}
	if got := signDivText(html, "date-text"); got != "2026/11/17" {
		t.Fatalf("next day date = %q", got)
	}
	if values := signHighlights(html); len(values) != 2 || values[0] != "8" || values[1] != "第1位" {
		t.Fatalf("next day footer = %v", values)
	}
}

func TestSignRankOrdersByFavorThenUserID(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	gains := []int{9, 3, 3}
	calls := 0
	sequential := func(int) int {
		value := gains[calls%len(gains)]
		calls++
		return value
	}
	manager, _ := newSignManager(t, sender, logier.SignOptions{
		Now:      func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		RandIntn: sequential,
		Quote:    fixedQuote{text: "固定寄语"},
	}, nil, renderer, true)

	handle := func(userID int64) {
		t.Helper()
		if err := manager.HandleEvent(context.Background(), signGroupEvent(userID, "签到")); err != nil {
			t.Fatal(err)
		}
	}

	handle(20) // gain 10
	if values := signHighlights(renderer.last().HTML); len(values) != 2 || values[0] != "10" || values[1] != "第1位" {
		t.Fatalf("first member footer = %v", values)
	}
	handle(30) // gain 4
	if values := signHighlights(renderer.last().HTML); len(values) != 2 || values[0] != "4" || values[1] != "第2位" {
		t.Fatalf("second member footer = %v", values)
	}
	// A repeat must not change the order.
	handle(30)
	if values := signHighlights(renderer.last().HTML); len(values) != 2 || values[1] != "第2位" {
		t.Fatalf("repeat rank = %v", values)
	}

	// Equal favors fall back to the smaller member id.
	sender = &captureSender{}
	renderer = &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ = newSignManager(t, sender, logier.SignOptions{
		Now:      func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		RandIntn: fixedGain(3),
		Quote:    fixedQuote{text: "固定寄语"},
	}, nil, renderer, true)
	for _, userID := range []int64{60, 50, 40} {
		if err := manager.HandleEvent(context.Background(), signGroupEvent(userID, "签到")); err != nil {
			t.Fatal(err)
		}
	}
	if values := signHighlights(renderer.last().HTML); len(values) != 2 || values[1] != "第1位" {
		t.Fatalf("smallest id rank = %v", values)
	}
	if err := manager.HandleEvent(context.Background(), signGroupEvent(60, "签到")); err != nil {
		t.Fatal(err)
	}
	if values := signHighlights(renderer.last().HTML); len(values) != 2 || values[1] != "第3位" {
		t.Fatalf("largest id rank = %v", values)
	}
}

func TestSignPrivateSkipsGroupRank(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newSignManager(t, sender, logier.SignOptions{
		Now:      func() time.Time { return time.Date(2026, 11, 16, 15, 0, 0, 0, time.Local) },
		RandIntn: fixedGain(0),
		Quote:    fixedQuote{text: "固定寄语"},
	}, nil, renderer, true)

	if err := manager.HandleEvent(context.Background(), signPrivateEvent(20, "今日签到")); err != nil {
		t.Fatal(err)
	}
	html := renderer.last().HTML
	if got := signSpanText(html, "greeting"); got != "下午好！" {
		t.Fatalf("private greeting = %q", got)
	}
	if got := signDivText(html, "sign-line"); got != "好感度+1" {
		t.Fatalf("private sign line = %q", got)
	}
	if values := signHighlights(html); len(values) != 1 || values[0] != "1" {
		t.Fatalf("private footer = %v", values)
	}
	if strings.Contains(html, "当前群排名") || strings.Contains(html, "群内第") {
		t.Fatalf("private card exposes a group rank: %s", html)
	}
	// A private check-in must not create a group board entry either.
	outgoing := sender.snapshot()
	if len(outgoing) != 1 || len(outgoing[0].Message) != 1 || segmentOf(outgoing[0], 0).Type != "image" {
		t.Fatalf("private reply = %+v", outgoing)
	}
}

func TestSignQuoteProviderFallback(t *testing.T) {
	for _, test := range []struct {
		name  string
		quote logier.QuoteProvider
	}{
		{"error", fixedQuote{err: errors.New("quote service down")}},
		{"blank", fixedQuote{text: "   "}},
	} {
		t.Run(test.name, func(t *testing.T) {
			sender := &captureSender{}
			renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
			manager, _ := newSignManager(t, sender, logier.SignOptions{
				Now:      func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
				RandIntn: fixedGain(3),
				Quote:    test.quote,
			}, nil, renderer, true)
			if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "签到")); err != nil {
				t.Fatal(err)
			}
			quote := signDivText(renderer.last().HTML, "quote")
			if strings.TrimSpace(quote) == "" {
				t.Fatal("fallback quote is empty")
			}
			if strings.Contains(quote, "quote service down") {
				t.Fatalf("fallback quote leaked the provider error: %q", quote)
			}
		})
	}
}

func TestSignFallsBackToTextWhenRenderFails(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{text: "图片暂时不可用：渲染超时，请稍后重试。", err: errors.New("render timeout")}
	manager, _ := newSignManager(t, sender, logier.SignOptions{
		Now:      func() time.Time { return time.Date(2026, 11, 16, 18, 30, 0, 0, time.Local) },
		RandIntn: fixedGain(4),
		Quote:    fixedQuote{text: "固定寄语"},
	}, nil, renderer, true)

	if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "签到")); err != nil {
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
	for _, want := range []string{
		"【每日签到】", "晚上好", "签到成功", "今日好感：好感度+5",
		"累计好感：5", "累计天数：1 天", "群内第 1 名", "寄语：固定寄语", "图片暂时不可用",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("fallback text missing %q:\n%s", want, text)
		}
	}
}

func TestSignDegradesWhenStorageIsUnavailable(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newSignManager(t, sender, logier.SignOptions{
		Now:      func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		RandIntn: fixedGain(3),
	}, nil, renderer, false)

	if err := manager.HandleEvent(context.Background(), signPrivateEvent(20, "签到")); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 || segmentOf(outgoing[0], 0).Type != "text" {
		t.Fatalf("storage-unavailable reply = %+v", outgoing)
	}
	if text := lastOutgoingText(outgoing[0]); !strings.Contains(text, "签到记录暂时不可用") {
		t.Fatalf("storage-unavailable text = %q", text)
	}
	if renderer.count() != 0 {
		t.Fatalf("storage failure still rendered %d cards", renderer.count())
	}
}

func TestSignConfigToggleAppliesWithoutRestart(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, registry := newSignManager(t, sender, logier.SignOptions{
		Now:      func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		RandIntn: fixedGain(3),
		Quote:    fixedQuote{text: "固定寄语"},
	}, map[string]any{"enabled": false}, renderer, true)

	if err := manager.HandleEvent(context.Background(), signPrivateEvent(20, "签到")); err != nil {
		t.Fatal(err)
	}
	if outgoing := sender.snapshot(); len(outgoing) != 0 {
		t.Fatalf("disabled plugin replied: %+v", outgoing)
	}
	if err := registry.Replace(map[string]pluginconfig.Layers{
		logier.SignPluginID: {Defaults: map[string]any{"enabled": true}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.HandleEvent(context.Background(), signPrivateEvent(20, "签到")); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 || segmentOf(outgoing[0], 0).Type != "image" {
		t.Fatalf("enabled plugin reply = %+v", outgoing)
	}
}

// Concurrent check-ins from different members must all land on the group board:
// a lost read-modify-write would hide a member and shrink the last rank.
func TestSignConcurrentCheckInsKeepEveryMember(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newSignManager(t, sender, logier.SignOptions{
		Now:      func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		RandIntn: fixedGain(3),
		Quote:    fixedQuote{text: "固定寄语"},
	}, nil, renderer, true)

	const members = 8
	var wait sync.WaitGroup
	errs := make(chan error, members)
	for index := 0; index < members; index++ {
		userID := int64(1001 + index)
		wait.Add(1)
		go func() {
			defer wait.Done()
			if err := manager.HandleEvent(context.Background(), signGroupEvent(userID, "签到")); err != nil {
				errs <- err
			}
		}()
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent check-in error = %v", err)
	}
	if renderer.count() != members {
		t.Fatalf("render calls = %d, want %d", renderer.count(), members)
	}

	// The largest member id is last on an equal-favor tie, so rank 8 proves all
	// eight entries survived; the smallest id must still be first.
	if err := manager.HandleEvent(context.Background(), signGroupEvent(1008, "签到")); err != nil {
		t.Fatal(err)
	}
	if values := signHighlights(renderer.last().HTML); len(values) != 2 || values[0] != "4" || values[1] != "第8位" {
		t.Fatalf("largest member footer = %v", values)
	}
	if err := manager.HandleEvent(context.Background(), signGroupEvent(1001, "签到")); err != nil {
		t.Fatal(err)
	}
	if values := signHighlights(renderer.last().HTML); len(values) != 2 || values[1] != "第1位" {
		t.Fatalf("smallest member footer = %v", values)
	}
}
