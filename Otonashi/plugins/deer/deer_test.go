package deer_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/deer"
)

type deerCaptureSender struct {
	mu        sync.Mutex
	outgoing  []message.Outgoing
	messageID int64
}

func (s *deerCaptureSender) SendMessage(_ context.Context, outgoing message.Outgoing) (message.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outgoing = append(s.outgoing, outgoing)
	messageID := int64(len(s.outgoing))
	if s.messageID != 0 {
		messageID = s.messageID
	}
	return message.Result{MessageID: messageID}, nil
}

func (s *deerCaptureSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *deerCaptureSender) last() (message.Outgoing, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.outgoing) == 0 {
		return message.Outgoing{}, false
	}
	return s.outgoing[len(s.outgoing)-1], true
}

func (s *deerCaptureSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.outgoing)
}

func deerOutgoingText(out message.Outgoing) string {
	var builder strings.Builder
	for _, segment := range out.Message {
		if segment.Type != "text" {
			continue
		}
		if value, ok := segment.Data["text"].(string); ok {
			builder.WriteString(value)
		}
	}
	return builder.String()
}

type deerFakeRenderer struct {
	mu       sync.Mutex
	requests []sdk.RenderRequest
	image    []byte
	text     string
	err      error
}

func (f *deerFakeRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	f.record(request)
	if f.err != nil {
		return sdk.RenderImage{}, f.err
	}
	return sdk.RenderImage{Data: f.image, Width: 700, Height: 600}, nil
}

func (f *deerFakeRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	f.record(request)
	if f.err != nil {
		return sdk.RenderOutcome{Text: f.text, Err: f.err}
	}
	image := sdk.RenderImage{Data: f.image, Width: 700, Height: 600}
	return sdk.RenderOutcome{Image: &image}
}

func (f *deerFakeRenderer) record(request sdk.RenderRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, request)
}

func (f *deerFakeRenderer) last() sdk.RenderRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return sdk.RenderRequest{}
	}
	return f.requests[len(f.requests)-1]
}

func (f *deerFakeRenderer) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

type deerClock struct {
	mu  sync.Mutex
	now time.Time
}

func newDeerClock(at time.Time) *deerClock { return &deerClock{now: at} }

func (c *deerClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *deerClock) Set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = at
}

type deerHarness struct {
	t        *testing.T
	manager  *pluginmanager.Manager
	sender   *deerCaptureSender
	store    *storage.Memory
	renderer *deerFakeRenderer
	clock    *deerClock
}

func newDeerHarness(t *testing.T, clock *deerClock, renderer sdk.Renderer, query sdk.Querier, stores pluginmanager.StoreProvider, defaults map[string]any) *deerHarness {
	t.Helper()
	return newDeerHarnessWithMemory(t, clock, renderer, query, stores, defaults, storage.NewMemory())
}

func newDeerHarnessWithMemory(t *testing.T, clock *deerClock, renderer sdk.Renderer, query sdk.Querier, stores pluginmanager.StoreProvider, defaults map[string]any, memory *storage.Memory) *deerHarness {
	t.Helper()
	if clock == nil {
		clock = newDeerClock(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local))
	}
	harness := newDeerHarnessWithMemoryOptions(t, deer.Options{Now: clock.Now}, renderer, query, stores, defaults, memory)
	harness.clock = clock
	return harness
}

func newDeerHarnessWithOptions(t *testing.T, options deer.Options, renderer sdk.Renderer, query sdk.Querier) *deerHarness {
	t.Helper()
	return newDeerHarnessWithMemoryOptions(t, options, renderer, query, nil, nil, storage.NewMemory())
}

func newDeerHarnessWithMemoryOptions(t *testing.T, options deer.Options, renderer sdk.Renderer, query sdk.Querier, stores pluginmanager.StoreProvider, defaults map[string]any, memory *storage.Memory) *deerHarness {
	t.Helper()
	clock := newDeerClock(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local))
	if options.Now == nil {
		options.Now = clock.Now
	}
	if renderer == nil {
		renderer = &deerFakeRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	}
	if stores == nil {
		stores = memory
	}
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		deer.PluginID: {Defaults: defaults},
	})
	if err != nil {
		t.Fatal(err)
	}
	sender := &deerCaptureSender{}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{
		Stores:  stores,
		Querier: query,
		Render:  renderer,
		Config:  registry,
	})
	if err := manager.Register(deer.New(options)); err != nil {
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
	harness := &deerHarness{t: t, manager: manager, sender: sender, store: memory, renderer: renderer.(*deerFakeRenderer), clock: clock}
	return harness
}

func (h *deerHarness) send(evt *event.Event) {
	h.t.Helper()
	if err := h.manager.HandleEvent(context.Background(), evt); err != nil {
		h.t.Fatalf("HandleEvent() error = %v", err)
	}
}

type deerStoredMonth struct {
	Version int    `json:"version"`
	Month   string `json:"month"`
	Users   map[string]struct {
		Days map[string]int64 `json:"days"`
	} `json:"users"`
}

func deerMonthStorageKey(accountID int64, month string) string {
	return fmt.Sprintf("deer:month:%d:%s", accountID, month)
}

func (h *deerHarness) month(accountID int64, month string) (deerStoredMonth, bool) {
	h.t.Helper()
	raw, err := h.store.Scope(deer.PluginID).Get(context.Background(), deerMonthStorageKey(accountID, month))
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return deerStoredMonth{}, false
	}
	if err != nil {
		h.t.Fatalf("read stored month: %v", err)
	}
	var record deerStoredMonth
	if err := json.Unmarshal(raw, &record); err != nil {
		h.t.Fatalf("decode stored month: %v", err)
	}
	return record, true
}

func (h *deerHarness) rawMonth(accountID int64, month string) ([]byte, bool) {
	h.t.Helper()
	raw, err := h.store.Scope(deer.PluginID).Get(context.Background(), deerMonthStorageKey(accountID, month))
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return nil, false
	}
	if err != nil {
		h.t.Fatalf("read raw month: %v", err)
	}
	return raw, true
}

func (h *deerHarness) seedMonth(accountID int64, month, raw string) {
	h.t.Helper()
	if err := h.store.Scope(deer.PluginID).Set(context.Background(), deerMonthStorageKey(accountID, month), []byte(raw), 0); err != nil {
		h.t.Fatalf("seed month: %v", err)
	}
}

func deerGroupEvent(selfID, groupID, userID int64, text string, at ...int64) *event.Event {
	segments := []message.Segment{message.Text(text)}
	for _, target := range at {
		segments = append(segments, message.At(target))
	}
	return &event.Event{
		PostType: "message", MessageType: "group", SelfID: selfID,
		UserID: userID, GroupID: groupID, MessageID: 700 + userID,
		Message: segments,
		Sender:  event.Sender{UserID: userID, Nickname: "群友" + fmt.Sprint(userID), Card: "名片" + fmt.Sprint(userID)},
	}
}

func deerPrivateEvent(selfID, userID int64, text string) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "private", SelfID: selfID,
		UserID: userID, MessageID: 900 + userID,
		Message: []message.Segment{message.Text(text)},
		Sender:  event.Sender{UserID: userID, Nickname: "私聊" + fmt.Sprint(userID), Card: ""},
	}
}

var (
	deerSummaryPattern = regexp.MustCompile(`<div class="summary"><span>([^<]*)</span>`)
	deerStatusPattern  = regexp.MustCompile(`<div class="status">([^<]*)</div>`)
	deerNamePattern    = regexp.MustCompile(`<div class="name([^"]*)">([^<]*)</div>`)
	deerCellPattern    = regexp.MustCompile(`<div class="cell"><div class="day">(\d+)</div><div class="count[^"]*">([^<]*)</div></div>`)
)

func deerMatch(pattern *regexp.Regexp, html string) string {
	match := pattern.FindStringSubmatch(html)
	if len(match) < 2 {
		return ""
	}
	return match[len(match)-1]
}

const deerTestBackgroundURI = "data:image/png;base64,QUJD"

func TestDeerCardsUseInjectedBackgroundAndStoreSignedOrigins(t *testing.T) {
	original := []byte("original-deer-background")
	tests := []struct {
		name  string
		query sdk.Querier
		seed  func(*deerHarness)
		event *event.Event
	}{
		{
			name: "calendar",
			seed: func(h *deerHarness) {
				h.seedMonth(10, "2026-11", `{"version":1,"month":"2026-11","users":{"20":{"days":{"16":2}}}}`)
			},
			event: deerGroupEvent(10, 100, 20, "看鹿"),
		},
		{
			name:  "friends",
			query: &deerFakeQuerier{members: []sdk.GroupMemberInfo{{UserID: 20, Card: "名片20"}, {UserID: 21, Card: "名片21"}}},
			seed: func(h *deerHarness) {
				h.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[21]}`)
			},
			event: deerGroupEvent(10, 100, 20, "我的鹿友"),
		},
		{
			name:  "board",
			query: &deerFakeQuerier{members: []sdk.GroupMemberInfo{{UserID: 20, Card: "名片20"}}},
			seed: func(h *deerHarness) {
				h.seedMonth(10, "2026-11", `{"version":1,"month":"2026-11","users":{"20":{"days":{"16":2}}}}`)
			},
			event: deerGroupEvent(10, 100, 20, "鹿榜"),
		},
	}
	for index, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var requests []deer.BackgroundImageRequest
			harness := newDeerHarnessWithOptions(t, deer.Options{
				BackgroundImageWithOrigin: func(_ context.Context, request deer.BackgroundImageRequest) deer.BackgroundImage {
					requests = append(requests, request)
					return deer.BackgroundImage{URI: deerTestBackgroundURI, Original: original, OriginalMIME: "image/png"}
				},
			}, nil, test.query)
			test.seed(harness)
			messageID := int64(-800 - index)
			harness.sender.messageID = messageID
			harness.send(test.event)

			if len(requests) != 1 {
				t.Fatalf("background requests = %d, want 1", len(requests))
			}
			request := requests[0]
			if request.AccountID != 10 || request.GroupID != 100 || request.UserID != 20 || request.Store == nil {
				t.Fatalf("background request = %+v", request)
			}
			renderRequest := harness.renderer.last()
			for _, want := range []string{`url("` + deerTestBackgroundURI + `")`, "backdrop-filter:blur(2px) saturate(1.10)", "OTONASHI · 音无"} {
				if !strings.Contains(renderRequest.HTML, want) {
					t.Fatalf("card HTML misses %q", want)
				}
			}
			if renderRequest.Options.Width != 700 || renderRequest.Options.DeviceScaleFactor != 2 ||
				renderRequest.Options.WaitUntil != sdk.WaitDocumentStable || renderRequest.Options.WaitSelector != "#ready" ||
				!renderRequest.Options.OmitBackground {
				t.Fatalf("render options = %+v", renderRequest.Options)
			}
			encoded, err := harness.store.Scope(deer.PluginID).Get(context.Background(), pluginkit.OriginMessageKey(10, messageID))
			if err != nil {
				t.Fatalf("signed origin receipt missing: %v", err)
			}
			var receipt pluginkit.OriginMessageRecord
			if err := json.Unmarshal(encoded, &receipt); err != nil || receipt.Kind != deer.PluginID || receipt.Empty {
				t.Fatalf("origin receipt = %+v, err=%v", receipt, err)
			}

			if index == 0 {
				originEvent := deerGroupEvent(10, 100, 20, " #查看原图")
				originEvent.MessageID = 90001
				originEvent.Message = append([]message.Segment{message.Reply(messageID)}, originEvent.Message...)
				harness.send(originEvent)
				outgoing := mustLast(t, harness)
				if len(outgoing.Message) != 2 || outgoing.Message[1].Type != "image" {
					t.Fatalf("origin reply = %+v", outgoing)
				}
				wantFile := "base64://" + base64.StdEncoding.EncodeToString(original)
				if got := outgoing.Message[1].Data["file"]; got != wantFile {
					t.Fatalf("origin image = %v, want %q", got, wantFile)
				}
			}
		})
	}
}

func TestDeerGradientFallbackStillRepliesAndStoresEmptyOrigin(t *testing.T) {
	for _, test := range []struct {
		name       string
		background func(context.Context, deer.BackgroundImageRequest) deer.BackgroundImage
	}{
		{name: "no_callback"},
		{name: "empty_image", background: func(context.Context, deer.BackgroundImageRequest) deer.BackgroundImage {
			return deer.BackgroundImage{}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			harness := newDeerHarnessWithOptions(t, deer.Options{BackgroundImageWithOrigin: test.background}, nil, nil)
			harness.sender.messageID = -777
			harness.send(deerGroupEvent(10, 100, 20, "鹿"))
			request := harness.renderer.last()
			for _, want := range []string{`class="backdrop fallback"`, "#1B1F3B", "#2F3464", "OTONASHI · 音无"} {
				if !strings.Contains(request.HTML, want) {
					t.Fatalf("gradient card misses %q", want)
				}
			}
			if strings.Contains(request.HTML, `url("data:image/`) {
				t.Fatal("empty provider produced an illustration URL")
			}
			outgoing := mustLast(t, harness)
			if len(outgoing.Message) != 2 || outgoing.Message[1].Type != "image" {
				t.Fatalf("gradient fallback did not send the rendered card: %+v", outgoing)
			}
			encoded, err := harness.store.Scope(deer.PluginID).Get(context.Background(), pluginkit.OriginMessageKey(10, -777))
			if err != nil {
				t.Fatalf("empty origin receipt missing: %v", err)
			}
			var receipt pluginkit.OriginMessageRecord
			if err := json.Unmarshal(encoded, &receipt); err != nil || !receipt.Empty {
				t.Fatalf("empty origin receipt = %+v, err=%v", receipt, err)
			}
		})
	}
}

func TestDeerTodayAccumulatesAndRendersCalendar(t *testing.T) {
	harness := newDeerHarness(t, nil, nil, nil, nil, nil)
	harness.send(deerGroupEvent(10, 100, 20, "鹿"))
	harness.send(deerGroupEvent(10, 100, 20, "🦌"))

	request := harness.renderer.last()
	if request.Options.Width != 700 || request.Options.WaitSelector != "#ready" {
		t.Fatalf("render options = %+v", request.Options)
	}
	if !strings.Contains(request.HTML, `id="ready"`) {
		t.Fatal("calendar card has no ready node")
	}
	if !strings.Contains(request.HTML, "2026-11 鹿月历") {
		t.Fatal("calendar title does not contain the month")
	}
	if got := deerMatch(deerSummaryPattern, request.HTML); got != "本月合计 2 次 · 有记录 1 天" {
		t.Fatalf("summary = %q", got)
	}
	if got := deerMatch(deerStatusPattern, request.HTML); got != "今天第 2 次" {
		t.Fatalf("status = %q", got)
	}
	if !strings.Contains(request.HTML, `<div class="count">x2</div>`) {
		t.Fatal("second increment did not render x2")
	}
	record, found := harness.month(10, "2026-11")
	if !found || record.Users["20"].Days["16"] != 2 {
		t.Fatalf("stored month = %+v found=%v", record, found)
	}

	out, ok := harness.sender.last()
	if !ok {
		t.Fatal("no reply was sent")
	}
	if out.MessageType != "group" || out.GroupID != 100 || len(out.Message) != 2 || out.Message[0].Type != "at" || out.Message[1].Type != "image" {
		t.Fatalf("reply = %+v", out)
	}
}

func TestDeerMakeupKeepsExistingCount(t *testing.T) {
	harness := newDeerHarness(t, nil, nil, nil, nil, nil)
	harness.send(deerGroupEvent(10, 100, 20, "鹿"))
	harness.send(deerGroupEvent(10, 100, 20, "鹿"))
	harness.send(deerGroupEvent(10, 100, 20, "补鹿16"))

	record, _ := harness.month(10, "2026-11")
	if record.Users["20"].Days["16"] != 2 {
		t.Fatalf("repeat makeup changed the count: %+v", record.Users["20"].Days)
	}
	if got := deerMatch(deerStatusPattern, harness.renderer.last().HTML); got != "16 日已有 2 次，保持不变" {
		t.Fatalf("repeat makeup status = %q", got)
	}

	harness.send(deerGroupEvent(10, 100, 20, "补🦌5"))
	record, _ = harness.month(10, "2026-11")
	if record.Users["20"].Days["5"] != 1 {
		t.Fatalf("empty-day makeup = %+v", record.Users["20"].Days)
	}
	if got := deerMatch(deerStatusPattern, harness.renderer.last().HTML); got != "补签 5 日成功" {
		t.Fatalf("makeup status = %q", got)
	}
}

func TestDeerWithdrawNeverGoesNegative(t *testing.T) {
	harness := newDeerHarness(t, nil, nil, nil, nil, nil)
	for index := 0; index < 3; index++ {
		harness.send(deerGroupEvent(10, 100, 20, "鹿"))
	}
	harness.send(deerGroupEvent(10, 100, 20, "戒鹿"))
	harness.send(deerGroupEvent(10, 100, 20, "戒🦌"))
	harness.send(deerGroupEvent(10, 100, 20, "戒鹿"))
	harness.send(deerGroupEvent(10, 100, 20, "戒鹿"))

	record, _ := harness.month(10, "2026-11")
	if record.Users["20"].Days["16"] != 0 {
		t.Fatalf("today count = %d, want 0", record.Users["20"].Days["16"])
	}
	if got := deerMatch(deerStatusPattern, harness.renderer.last().HTML); got != "今天已经是 0 次" {
		t.Fatalf("zero withdraw status = %q", got)
	}

	harness.send(deerGroupEvent(10, 100, 20, "戒鹿3"))
	record, _ = harness.month(10, "2026-11")
	if record.Users["20"].Days["3"] != 0 {
		t.Fatalf("past withdraw = %v", record.Users["20"].Days)
	}
	if got := deerMatch(deerStatusPattern, harness.renderer.last().HTML); got != "3 日已经是 0 次" {
		t.Fatalf("past zero status = %q", got)
	}
}

func TestDeerInvalidDatesDoNotWrite(t *testing.T) {
	harness := newDeerHarness(t, nil, nil, nil, nil, nil)
	cases := []struct {
		text string
		want string
	}{
		{"补鹿0", "日期要从 1 开始"},
		{"补鹿17", "只能处理 1 到 16 日"},
		{"补鹿99999999999999999999", "日期数字过大"},
		{"戒鹿0", "日期要从 1 开始"},
		{"戒鹿17", "只能处理 1 到 16 日"},
	}
	for _, test := range cases {
		before := harness.sender.count()
		harness.send(deerGroupEvent(10, 100, 30, test.text))
		if harness.sender.count() != before+1 {
			t.Fatalf("%s produced no reply", test.text)
		}
		out, _ := harness.sender.last()
		if text := deerOutgoingText(out); !strings.Contains(text, test.want) {
			t.Fatalf("%s reply = %q, want %q", test.text, text, test.want)
		}
		if _, found := harness.month(10, "2026-11"); found {
			t.Fatalf("%s wrote a month record", test.text)
		}
	}
}

func TestDeerSharesAcrossGroupsPrivateAndAccounts(t *testing.T) {
	harness := newDeerHarness(t, nil, nil, nil, nil, nil)
	harness.send(deerGroupEvent(10, 100, 20, "鹿"))
	harness.send(deerGroupEvent(10, 101, 20, "鹿"))
	harness.send(deerPrivateEvent(10, 20, "鹿"))

	harness.send(deerGroupEvent(10, 101, 20, "看鹿"))
	if got := deerMatch(deerSummaryPattern, harness.renderer.last().HTML); got != "本月合计 3 次 · 有记录 1 天" {
		t.Fatalf("shared calendar summary = %q", got)
	}
	if got := deerMatch(deerNamePattern, harness.renderer.last().HTML); got != "名片20" {
		t.Fatalf("group card name = %q", got)
	}

	harness.send(deerPrivateEvent(10, 20, "看鹿"))
	if got := deerMatch(deerSummaryPattern, harness.renderer.last().HTML); got != "本月合计 3 次 · 有记录 1 天" {
		t.Fatalf("private calendar summary = %q", got)
	}

	harness.send(deerGroupEvent(11, 100, 20, "鹿"))
	other, found := harness.month(11, "2026-11")
	if !found || other.Users["20"].Days["16"] != 1 {
		t.Fatalf("second account record = %+v found=%v", other, found)
	}
	first, _ := harness.month(10, "2026-11")
	if first.Users["20"].Days["16"] != 3 {
		t.Fatalf("first account was changed by the second: %+v", first.Users["20"].Days)
	}
}

func TestDeerMonthAndYearRollover(t *testing.T) {
	clock := newDeerClock(time.Date(2026, 12, 31, 23, 0, 0, 0, time.Local))
	harness := newDeerHarness(t, clock, nil, nil, nil, nil)
	harness.send(deerGroupEvent(10, 100, 20, "鹿"))

	clock.Set(time.Date(2027, 1, 1, 0, 30, 0, 0, time.Local))
	harness.send(deerGroupEvent(10, 100, 20, "鹿"))

	december, found := harness.month(10, "2026-12")
	if !found || december.Users["20"].Days["31"] != 1 {
		t.Fatalf("december record = %+v found=%v", december, found)
	}
	january, found := harness.month(10, "2027-01")
	if !found || january.Users["20"].Days["1"] != 1 {
		t.Fatalf("january record = %+v found=%v", january, found)
	}
	harness.send(deerGroupEvent(10, 100, 20, "看鹿"))
	if !strings.Contains(harness.renderer.last().HTML, "2027-01 鹿月历") {
		t.Fatal("january card did not use the 2027-01 month")
	}
	if got := deerMatch(deerSummaryPattern, harness.renderer.last().HTML); got != "本月合计 1 次 · 有记录 1 天" {
		t.Fatalf("january summary = %q", got)
	}
}

func TestDeerViewDoesNotCreateRecord(t *testing.T) {
	harness := newDeerHarness(t, nil, nil, nil, nil, nil)
	before := harness.renderer.count()
	harness.send(deerPrivateEvent(10, 40, "看鹿"))
	out, _ := harness.sender.last()
	if text := deerOutgoingText(out); !strings.Contains(text, "你本月还没有鹿记录") {
		t.Fatalf("empty view reply = %q", text)
	}
	if _, found := harness.month(10, "2026-11"); found {
		t.Fatal("view created a month record")
	}
	if harness.renderer.count() != before {
		t.Fatal("empty view rendered a card")
	}
}

func TestDeerCorruptRecordIsNotOverwritten(t *testing.T) {
	harness := newDeerHarness(t, nil, nil, nil, nil, nil)
	const corrupt = `{"version":1,"month":"2026-11","users":{"20":{"days":{"31":1}}}}`
	harness.seedMonth(10, "2026-11", corrupt)

	harness.send(deerGroupEvent(10, 100, 20, "鹿"))
	out, _ := harness.sender.last()
	if text := deerOutgoingText(out); !strings.Contains(text, "本月记录损坏，已停止写入") {
		t.Fatalf("write on corrupt record reply = %q", text)
	}
	raw, found := harness.rawMonth(10, "2026-11")
	if !found || string(raw) != corrupt {
		t.Fatalf("corrupt record was overwritten: found=%v raw=%s", found, raw)
	}

	harness.send(deerGroupEvent(10, 100, 20, "看鹿"))
	out, _ = harness.sender.last()
	if text := deerOutgoingText(out); !strings.Contains(text, "本月记录损坏，暂时无法查看") {
		t.Fatalf("read on corrupt record reply = %q", text)
	}
}

type deerFailingProvider struct{ mode string }

func (p deerFailingProvider) Scope(string) sdk.KVStore { return deerFailingStore{mode: p.mode} }

type deerFailingStore struct{ mode string }

func (s deerFailingStore) Get(context.Context, string) ([]byte, error) {
	if s.mode == "get" {
		return nil, errors.New("storage read failed")
	}
	return nil, sdk.ErrKeyNotFound
}

func (s deerFailingStore) Set(context.Context, string, []byte, time.Duration) error {
	return errors.New("storage write failed")
}

func (s deerFailingStore) Delete(context.Context, string) error { return nil }

func (s deerFailingStore) SetNX(context.Context, string, []byte, time.Duration) (bool, error) {
	return false, errors.New("storage write failed")
}

func (s deerFailingStore) CompareAndSwap(context.Context, string, []byte, []byte, time.Duration) (bool, error) {
	return false, errors.New("storage write failed")
}

func TestDeerStoreFailuresAreReported(t *testing.T) {
	for _, mode := range []string{"get", "set"} {
		renderer := &deerFakeRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		harness := newDeerHarness(t, nil, renderer, nil, deerFailingProvider{mode: mode}, nil)
		harness.send(deerGroupEvent(10, 100, 20, "鹿"))
		out, _ := harness.sender.last()
		if text := deerOutgoingText(out); !strings.Contains(text, "鹿记录暂时不可用") {
			t.Fatalf("%s failure reply = %q", mode, text)
		}
		for _, segment := range out.Message {
			if segment.Type == "image" {
				t.Fatalf("%s failure sent an image", mode)
			}
		}
		if renderer.count() != 0 {
			t.Fatalf("%s failure still rendered %d times", mode, renderer.count())
		}
	}
}

func TestDeerDescriptorAndDisabledConfig(t *testing.T) {
	descriptor := deer.New(deer.Options{}).Descriptor()
	if descriptor.ID != deer.PluginID || descriptor.Version != deer.Version || descriptor.Priority != deer.Priority {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	if len(descriptor.Events) != 1 || descriptor.Events[0] != "message" {
		t.Fatalf("descriptor events = %v", descriptor.Events)
	}
	want := map[sdk.Capability]bool{sdk.CapabilityMessages: true, sdk.CapabilityStorage: true, sdk.CapabilityRender: true}
	if len(descriptor.Capabilities) != len(want) {
		t.Fatalf("capabilities = %v", descriptor.Capabilities)
	}
	for _, capability := range descriptor.Capabilities {
		if !want[capability] {
			t.Fatalf("unexpected capability %q", capability)
		}
	}

	harness := newDeerHarness(t, nil, nil, nil, nil, map[string]any{"enabled": false})
	harness.send(deerGroupEvent(10, 100, 20, "鹿"))
	if harness.sender.count() != 0 {
		t.Fatalf("disabled plugin replied %d times", harness.sender.count())
	}
}
