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

// sequenceRand returns pinned values in order and counts every call so tests
// can distinguish "no draw" from "drew the same hexagram".
type sequenceRand struct {
	mu     sync.Mutex
	calls  int
	values []int
}

func (r *sequenceRand) intn(n int) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	value := 0
	if len(r.values) > 0 {
		value = r.values[0]
		r.values = r.values[1:]
	}
	if n > 0 {
		value %= n
		if value < 0 {
			value += n
		}
	}
	r.calls++
	return value
}

func (r *sequenceRand) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func newSuanGuaManager(t *testing.T, sender *captureSender, opts logier.SuanGuaOptions, defaults map[string]any, renderer sdk.Renderer, stores storage.Backend) (*pluginmanager.Manager, *pluginconfig.Registry) {
	t.Helper()
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.SuanGuaPluginID: {Defaults: defaults},
	})
	if err != nil {
		t.Fatal(err)
	}
	options := pluginmanager.Options{Config: registry, Render: renderer}
	if stores != nil {
		options.Stores = stores
	}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), options)
	if err := manager.Register(logier.NewSuanGua(opts)); err != nil {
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

var suanGuaSpanPattern = regexp.MustCompile(`<span class="([^"]+)">([^<]*)</span>`)

// suanGuaSpanText reads the date/status spans in the suangua footer.
func suanGuaSpanText(html, class string) string {
	for _, match := range suanGuaSpanPattern.FindAllStringSubmatch(html, -1) {
		if match[1] == class {
			return match[2]
		}
	}
	return ""
}

func suanGuaGroupEvent(userID int64, text string) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "group", SelfID: 10,
		UserID: userID, GroupID: 100, MessageID: 600, Message: []message.Segment{message.Text(text)},
		Sender: event.Sender{UserID: userID, Nickname: "测试员", Card: "群名片"},
	}
}

func suanGuaPrivateEvent(userID int64, text string) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "private", SelfID: 10,
		UserID: userID, MessageID: 601, Message: []message.Segment{message.Text(text)},
		Sender: event.Sender{UserID: userID, Nickname: "私聊测试员"},
	}
}

func TestSuanGuaDrawCommandsMatchAndNearMissesDoNot(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newSuanGuaManager(t, sender, logier.SuanGuaOptions{
		Now: func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		Rand: func(int) int {
			return 0
		},
	}, nil, renderer, storage.NewMemory())

	positive := []string{
		"#算一卦 明日面试",
		"算一卦",
		"#算卦",
		"算卦",
		"算卦吗", // the legacy pattern accepts any suffix after the command
		// A tapped @mention leaves a leading space; the dispatcher normalizes it
		// before matching, so the command still fires (2026-12-14).
		" 算卦",
	}
	for index, text := range positive {
		if err := manager.HandleEvent(context.Background(), suanGuaGroupEvent(int64(200+index), text)); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(sender.snapshot()); got != len(positive) {
		t.Fatalf("draw command replies = %d, want %d", got, len(positive))
	}

	negative := []string{
		"帮我算卦", // not anchored at the start
		"算", "卦", "算一",
		"#算", "##算卦", // at most one leading #
		"今日运势",
	}
	before := len(sender.snapshot())
	for index, text := range negative {
		if err := manager.HandleEvent(context.Background(), suanGuaGroupEvent(int64(300+index), text)); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(sender.snapshot()); got != before {
		t.Fatalf("near-miss inputs produced replies: %d -> %d", before, got)
	}
}

func TestSuanGuaRedrawCommandsMatch(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newSuanGuaManager(t, sender, logier.SuanGuaOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		Rand: func(int) int { return 0 },
	}, nil, renderer, storage.NewMemory())

	for index, text := range []string{"#悔卦", "悔卦", "#逆天改命 改命", "逆天改命", "悔卦吗"} {
		if err := manager.HandleEvent(context.Background(), suanGuaGroupEvent(int64(200+index), text)); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(sender.snapshot()); got != 5 {
		t.Fatalf("redraw command replies = %d, want 5", got)
	}
}

func TestSuanGuaFirstDrawReusesSameDayAcrossGroupsAndPrivate(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	random := &sequenceRand{values: []int{5, 6}}
	manager, _ := newSuanGuaManager(t, sender, logier.SuanGuaOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		Rand: random.intn,
	}, nil, renderer, storage.NewMemory())

	handle := func(evt *event.Event) {
		t.Helper()
		if err := manager.HandleEvent(context.Background(), evt); err != nil {
			t.Fatal(err)
		}
	}
	handle(suanGuaGroupEvent(20, "#算一卦 明日面试"))
	if status := suanGuaSpanText(renderer.last().HTML, "status"); status != "今日首卦" {
		t.Fatalf("first draw status = %q", status)
	}
	first := fortuneDivText(renderer.last().HTML, "guaname")
	if first == "" {
		t.Fatalf("first draw has no hexagram name: %s", renderer.last().HTML)
	}

	// A second group and the private conversation share the same account+user
	// record and must not draw again.
	handle(&event.Event{
		PostType: "message", MessageType: "group", SelfID: 10,
		UserID: 20, GroupID: 200, MessageID: 602, Message: []message.Segment{message.Text("算卦")},
		Sender: event.Sender{UserID: 20, Nickname: "测试员"},
	})
	if got := fortuneDivText(renderer.last().HTML, "guaname"); got != first {
		t.Fatalf("cross-group hexagram = %q, want %q", got, first)
	}
	if status := suanGuaSpanText(renderer.last().HTML, "status"); status != "今日已算卦，卦象保持不变" {
		t.Fatalf("cross-group status = %q", status)
	}
	handle(suanGuaPrivateEvent(20, "算卦"))
	if status := suanGuaSpanText(renderer.last().HTML, "status"); status != "今日已算卦，卦象保持不变" {
		t.Fatalf("private status = %q", status)
	}
	if random.count() != 1 {
		t.Fatalf("random calls = %d, want exactly one draw", random.count())
	}

	// A different account is an independent state machine.
	handle(&event.Event{
		PostType: "message", MessageType: "group", SelfID: 11,
		UserID: 20, GroupID: 100, MessageID: 603, Message: []message.Segment{message.Text("算卦")},
		Sender: event.Sender{UserID: 20, Nickname: "测试员"},
	})
	if status := suanGuaSpanText(renderer.last().HTML, "status"); status != "今日首卦" {
		t.Fatalf("second account status = %q", status)
	}
	if random.count() != 2 {
		t.Fatalf("random calls = %d, want one draw per account", random.count())
	}
}

func TestSuanGuaCrossDayMonthAndYearReset(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	random := &sequenceRand{values: []int{0, 1, 2, 3}}
	now := time.Date(2026, 11, 16, 23, 50, 0, 0, time.Local)
	manager, _ := newSuanGuaManager(t, sender, logier.SuanGuaOptions{
		Now:  func() time.Time { return now },
		Rand: random.intn,
	}, nil, renderer, storage.NewMemory())

	handle := func(text string) {
		t.Helper()
		if err := manager.HandleEvent(context.Background(), suanGuaGroupEvent(20, text)); err != nil {
			t.Fatal(err)
		}
	}

	handle("算卦")
	if status := suanGuaSpanText(renderer.last().HTML, "status"); status != "今日首卦" {
		t.Fatalf("day one status = %q", status)
	}
	for _, next := range []time.Time{
		time.Date(2026, 11, 17, 0, 5, 0, 0, time.Local), // cross day
		time.Date(2026, 12, 1, 8, 0, 0, 0, time.Local),  // cross month
		time.Date(2027, 1, 1, 9, 0, 0, 0, time.Local),   // cross year
	} {
		now = next
		handle("算卦")
		if status := suanGuaSpanText(renderer.last().HTML, "status"); status != "今日首卦" {
			t.Fatalf("status after %s = %q, want a fresh draw", next.Format("2006-01-02"), status)
		}
		if date := suanGuaSpanText(renderer.last().HTML, "date"); date != next.Format("2006-01-02") {
			t.Fatalf("date after %s = %q", next.Format("2006-01-02"), date)
		}
	}
	if random.count() != 4 {
		t.Fatalf("random calls = %d, want one draw per date", random.count())
	}
}

func TestSuanGuaFirstRedrawConsumesDailyBudget(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	random := &sequenceRand{values: []int{7}}
	manager, _ := newSuanGuaManager(t, sender, logier.SuanGuaOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		Rand: random.intn,
	}, nil, renderer, storage.NewMemory())

	handle := func(text string) {
		t.Helper()
		if err := manager.HandleEvent(context.Background(), suanGuaGroupEvent(20, text)); err != nil {
			t.Fatal(err)
		}
	}

	// No history: the legacy path consumed the daily redraw budget immediately.
	handle("#悔卦")
	if status := suanGuaSpanText(renderer.last().HTML, "status"); status != "异象骤生，卦象重新推演" {
		t.Fatalf("first redraw status = %q", status)
	}
	first := fortuneDivText(renderer.last().HTML, "guaname")
	if random.count() != 1 {
		t.Fatalf("random calls after first redraw = %d, want 1", random.count())
	}

	// The budget is gone for the rest of the day.
	handle("逆天改命")
	if status := suanGuaSpanText(renderer.last().HTML, "status"); status != "今日已悔过卦，卦象保持不变" {
		t.Fatalf("exhausted status = %q", status)
	}
	if got := fortuneDivText(renderer.last().HTML, "guaname"); got != first {
		t.Fatalf("exhausted hexagram = %q, want %q", got, first)
	}
	if random.count() != 1 {
		t.Fatalf("exhausted redraw drew again: %d calls", random.count())
	}

	// A normal draw on the same day reuses the redrawn result.
	handle("算卦")
	if status := suanGuaSpanText(renderer.last().HTML, "status"); status != "今日已算卦，卦象保持不变" {
		t.Fatalf("same-day draw status = %q", status)
	}
	if got := fortuneDivText(renderer.last().HTML, "guaname"); got != first {
		t.Fatalf("same-day draw hexagram = %q, want %q", got, first)
	}
}

func TestSuanGuaRedrawAfterDrawAndCrossDayBranch(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	random := &sequenceRand{values: []int{3, 4, 5, 6}}
	now := time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)
	manager, _ := newSuanGuaManager(t, sender, logier.SuanGuaOptions{
		Now:  func() time.Time { return now },
		Rand: random.intn,
	}, nil, renderer, storage.NewMemory())

	handle := func(text string) {
		t.Helper()
		if err := manager.HandleEvent(context.Background(), suanGuaGroupEvent(20, text)); err != nil {
			t.Fatal(err)
		}
	}

	handle("算卦")
	dayOne := fortuneDivText(renderer.last().HTML, "guaname")
	handle("悔卦")
	if status := suanGuaSpanText(renderer.last().HTML, "status"); status != "异象骤生，卦象重新推演" {
		t.Fatalf("same-day redraw status = %q", status)
	}
	if got := fortuneDivText(renderer.last().HTML, "guaname"); got == dayOne {
		t.Fatalf("same-day redraw kept the hexagram %q", got)
	}

	// Crossing midnight turns the redraw into the legacy new-day branch: a
	// fresh reading with the redraw budget untouched.
	now = time.Date(2026, 11, 17, 8, 0, 0, 0, time.Local)
	handle("悔卦")
	if status := suanGuaSpanText(renderer.last().HTML, "status"); status != "今日首卦" {
		t.Fatalf("cross-day redraw status = %q, want a new-day draw", status)
	}
	second := fortuneDivText(renderer.last().HTML, "guaname")
	handle("悔卦")
	if status := suanGuaSpanText(renderer.last().HTML, "status"); status != "异象骤生，卦象重新推演" {
		t.Fatalf("new-day first redraw status = %q", status)
	}
	if got := fortuneDivText(renderer.last().HTML, "guaname"); got == second {
		t.Fatalf("new-day redraw kept the hexagram %q", got)
	}
	if random.count() != 4 {
		t.Fatalf("random calls = %d, want 4", random.count())
	}
}

func TestSuanGuaRedrawMayReturnTheSameHexagram(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newSuanGuaManager(t, sender, logier.SuanGuaOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		Rand: func(int) int { return 0 },
	}, nil, renderer, storage.NewMemory())

	if err := manager.HandleEvent(context.Background(), suanGuaGroupEvent(20, "算卦")); err != nil {
		t.Fatal(err)
	}
	first := fortuneDivText(renderer.last().HTML, "guaname")
	if err := manager.HandleEvent(context.Background(), suanGuaGroupEvent(20, "悔卦")); err != nil {
		t.Fatal(err)
	}
	if status := suanGuaSpanText(renderer.last().HTML, "status"); status != "异象骤生，卦象重新推演" {
		t.Fatalf("same-hexagram redraw status = %q", status)
	}
	if got := fortuneDivText(renderer.last().HTML, "guaname"); got != first {
		t.Fatalf("pinned rng changed the hexagram: %q -> %q", first, got)
	}
}

func TestSuanGuaCorruptRecordIsReplaced(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	backend := storage.NewMemory()
	store := backend.Scope(logier.SuanGuaPluginID)
	if err := store.Set(context.Background(), "suangua:10:20", []byte(`{"date":`), 0); err != nil {
		t.Fatal(err)
	}
	random := &sequenceRand{values: []int{9}}
	manager, _ := newSuanGuaManager(t, sender, logier.SuanGuaOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		Rand: random.intn,
	}, nil, renderer, backend)

	if err := manager.HandleEvent(context.Background(), suanGuaGroupEvent(20, "算卦")); err != nil {
		t.Fatal(err)
	}
	if status := suanGuaSpanText(renderer.last().HTML, "status"); status != "今日首卦" {
		t.Fatalf("corrupt record status = %q, want a fresh draw", status)
	}
	if random.count() != 1 {
		t.Fatalf("corrupt record draw calls = %d", random.count())
	}
	raw, err := store.Get(context.Background(), "suangua:10:20")
	if err != nil {
		t.Fatalf("record was not replaced: %v", err)
	}
	if !strings.Contains(string(raw), `"date":"2026-11-16"`) || !strings.Contains(string(raw), `"index":9`) {
		t.Fatalf("replacement record = %s", raw)
	}
}

func TestSuanGuaStorageUnavailableRepliesFriendlyText(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newSuanGuaManager(t, sender, logier.SuanGuaOptions{}, nil, renderer, nil)

	if err := manager.HandleEvent(context.Background(), suanGuaPrivateEvent(20, "算卦")); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 || len(outgoing[0].Message) != 1 || segmentOf(outgoing[0], 0).Type != "text" {
		t.Fatalf("storage-unavailable reply = %+v", outgoing)
	}
	if text := lastOutgoingText(outgoing[0]); text != "卦象记录暂时不可用，请稍后重试。" {
		t.Fatalf("storage-unavailable text = %q", text)
	}
	if renderer.count() != 0 {
		t.Fatalf("storage failure still rendered %d cards", renderer.count())
	}
}

func TestSuanGuaRenderFallbackCarriesTheWholeReading(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{text: "图片暂时不可用：渲染超时，请稍后重试。", err: errors.New("render timeout")}
	manager, _ := newSuanGuaManager(t, sender, logier.SuanGuaOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		Rand: func(int) int { return 0 },
	}, nil, renderer, storage.NewMemory())

	if err := manager.HandleEvent(context.Background(), suanGuaGroupEvent(20, "#算一卦 明日面试")); err != nil {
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
		"【算一卦】", "群名片", "明日面试", "卦象：第1卦 乾为天·自强不息【上上卦】",
		"██████", "诗词：", "困龙得水好运交", "解释：", "日期：2026-11-16", "状态：今日首卦", "图片暂时不可用",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("fallback text missing %q:\n%s", want, text)
		}
	}
}

func TestSuanGuaEscapesNicknameAndQuestion(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newSuanGuaManager(t, sender, logier.SuanGuaOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		Rand: func(int) int { return 0 },
	}, nil, renderer, storage.NewMemory())

	evt := suanGuaGroupEvent(20, `#算卦 <script>alert(1)</script>`)
	evt.Sender.Card = `<img src=x onerror=alert(2)>`
	if err := manager.HandleEvent(context.Background(), evt); err != nil {
		t.Fatal(err)
	}
	html := renderer.last().HTML
	if strings.Contains(html, "<script>alert(1)</script>") || strings.Contains(html, "<img src=x") {
		t.Fatalf("card contains unescaped user input: %s", html)
	}
	if !strings.Contains(html, "&lt;img src=x onerror=alert(2)&gt;") {
		t.Fatalf("card did not escape the nickname: %s", html)
	}
	if !strings.Contains(html, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("card did not escape the question: %s", html)
	}
}

func TestSuanGuaLongQuestionIsCappedAndClassed(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newSuanGuaManager(t, sender, logier.SuanGuaOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		Rand: func(int) int { return 0 },
	}, nil, renderer, storage.NewMemory())

	long := strings.Repeat("长问题需要换行但不能挤出页脚。", 40)
	evt := suanGuaGroupEvent(20, "#算卦 "+long)
	if err := manager.HandleEvent(context.Background(), evt); err != nil {
		t.Fatal(err)
	}
	question := fortuneDivText(renderer.last().HTML, "question question-long")
	if question == "" {
		t.Fatalf("long question class missing: %s", renderer.last().HTML)
	}
	trimmed := strings.Trim(question, "“”")
	if !strings.HasSuffix(trimmed, "…") {
		t.Fatalf("long question has no truncation marker: %q", question)
	}
	if runes := []rune(trimmed); len(runes) != 121 {
		t.Fatalf("displayed question runes = %d, want 120 plus ellipsis", len(runes))
	}
	if !strings.Contains(renderer.last().HTML, `id="ready"`) {
		t.Fatal("long-question card has no ready footer")
	}
}

func TestSuanGuaConfigToggleAppliesWithoutRestart(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, registry := newSuanGuaManager(t, sender, logier.SuanGuaOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 8, 0, 0, 0, time.Local) },
		Rand: func(int) int { return 0 },
	}, map[string]any{"enabled": false}, renderer, storage.NewMemory())

	if err := manager.HandleEvent(context.Background(), suanGuaPrivateEvent(20, "算卦")); err != nil {
		t.Fatal(err)
	}
	if outgoing := sender.snapshot(); len(outgoing) != 0 {
		t.Fatalf("disabled plugin replied: %+v", outgoing)
	}
	if err := registry.Replace(map[string]pluginconfig.Layers{
		logier.SuanGuaPluginID: {Defaults: map[string]any{"enabled": true}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.HandleEvent(context.Background(), suanGuaPrivateEvent(20, "算卦")); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 || segmentOf(outgoing[0], 0).Type != "image" {
		t.Fatalf("enabled plugin reply = %+v", outgoing)
	}
}
