package gamecalendar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func fixedNow() time.Time {
	return time.Date(2026, 12, 18, 12, 0, 0, 0, shanghaiZone)
}

func makeSampleResponse(categories ...annCategory) []byte {
	var resp annListResponse
	resp.Retcode = 0
	resp.Message = "OK"
	resp.Data.List = categories
	data, err := json.Marshal(resp)
	if err != nil {
		panic(err)
	}
	return data
}

func sampleGenshinPayload() []byte {
	return makeSampleResponse(
		annCategory{
			TypeID:    1,
			TypeLabel: "活动公告",
			List: []annItem{
				{
					AnnID:     101,
					Title:     "角色活动祈愿「星辉引路」",
					StartTime: "2026-12-01 12:00:00",
					EndTime:   "2026-12-19 18:00:00",
					TagLabel:  "活动祈愿",
				},
				{
					AnnID:     102,
					Title:     "神铸赋形 武器祈愿",
					StartTime: "2026-12-10 12:00:00",
					EndTime:   "2026-12-30 12:00:00",
					TagLabel:  "武器祈愿",
				},
				{
					AnnID:     103,
					Title:     "限时活动「雪山漫游记」",
					StartTime: "2026-12-16 12:00:00",
					EndTime:   "2026-12-26 12:00:00",
					TagLabel:  "活动",
				},
				{
					AnnID:     104,
					Title:     "预告活动「海灯节前瞻」",
					StartTime: "2026-12-21 12:00:00",
					EndTime:   "2027-01-05 12:00:00",
					TagLabel:  "活动",
				},
				{
					AnnID:     105,
					Title:     "已结束活动「旧日回响」",
					StartTime: "2026-11-01 12:00:00",
					EndTime:   "2026-12-18 11:00:00",
					TagLabel:  "活动",
				},
				{
					AnnID:     106,
					Title:     "5.x 版本停服维护公告",
					StartTime: "2026-12-18 06:00:00",
					EndTime:   "2026-12-20 12:00:00",
					TagLabel:  "系统",
				},
				{
					AnnID:     107,
					Title:     "玩家问卷调查开启",
					StartTime: "2026-12-15 12:00:00",
					EndTime:   "2026-12-25 12:00:00",
					TagLabel:  "活动",
				},
				{
					AnnID:     108,
					Title:     "未成年人防沉迷通知",
					StartTime: "2026-12-01 00:00:00",
					EndTime:   "2027-12-01 00:00:00",
					TagLabel:  "公告",
				},
				{
					AnnID:     109,
					Title:     "部分角色技能问题修复说明",
					StartTime: "2026-12-17 00:00:00",
					EndTime:   "2026-12-25 00:00:00",
					TagLabel:  "公告",
				},
			},
		},
	)
}

func sampleStarRailPayload() []byte {
	return makeSampleResponse(annCategory{
		TypeID:    2,
		TypeLabel: "活动公告",
		List: []annItem{
			{
				AnnID:     201,
				Title:     "「流光定影」限定光锥活动跃迁",
				StartTime: "2026-12-05 12:00:00",
				EndTime:   "2026-12-25 12:00:00",
				TagLabel:  "跃迁",
			},
			{
				AnnID:     202,
				Title:     "星铁限时活动「银河漫游」",
				StartTime: "2026-12-12 12:00:00",
				EndTime:   "2026-12-19 06:00:00",
				TagLabel:  "活动",
			},
		},
	})
}

func sampleZZZPayload() []byte {
	return makeSampleResponse(annCategory{
		TypeID:    3,
		TypeLabel: "活动公告",
		List: []annItem{
			{
				AnnID:     301,
				Title:     "独家频段「绯色弦音」",
				StartTime: "2026-12-10 12:00:00",
				EndTime:   "2026-12-30 12:00:00",
				TagLabel:  "频段",
			},
			{
				AnnID:     302,
				Title:     "音擎频段「喧嚣协奏」",
				StartTime: "2026-12-10 12:00:00",
				EndTime:   "2026-12-20 00:00:00",
				TagLabel:  "频段",
			},
		},
	})
}

func TestDescriptorAndPriority(t *testing.T) {
	p := New()
	desc := p.Descriptor()
	if desc.ID != PluginID {
		t.Fatalf("Descriptor.ID = %q, want %q", desc.ID, PluginID)
	}
	if desc.Priority != 47 {
		t.Fatalf("Descriptor.Priority = %d, want 47", desc.Priority)
	}
	if len(desc.Capabilities) != 2 {
		t.Fatalf("Descriptor.Capabilities = %v, want [messages render]", desc.Capabilities)
	}
	wantCaps := map[sdk.Capability]bool{
		sdk.CapabilityMessages: false,
		sdk.CapabilityRender:   false,
	}
	for _, c := range desc.Capabilities {
		if _, ok := wantCaps[c]; !ok {
			t.Fatalf("unexpected capability %q", c)
		}
		wantCaps[c] = true
	}
	for c, seen := range wantCaps {
		if !seen {
			t.Fatalf("missing capability %q", c)
		}
	}
}

func TestClassifyFilterSortAndProgress(t *testing.T) {
	var resp annListResponse
	if err := json.Unmarshal(sampleGenshinPayload(), &resp); err != nil {
		t.Fatalf("unmarshal sample: %v", err)
	}
	cfg := Config{Enabled: true, CacheMinutes: 30, ShowUpcoming: true, MaxItemsPerGame: 10}
	cal := buildGameCalendar(GameGenshin, flattenAnnouncements(resp), fixedNow(), cfg)

	if cal.BannerCount != 2 {
		t.Fatalf("BannerCount = %d, want 2", cal.BannerCount)
	}
	if cal.EventCount != 2 {
		t.Fatalf("EventCount = %d, want 2 (ended + noise filtered)", cal.EventCount)
	}
	if cal.EndingSoon != 1 {
		t.Fatalf("EndingSoon = %d, want 1", cal.EndingSoon)
	}
	if cal.Banners[0].Status != StatusEndingSoon {
		t.Fatalf("first banner status = %s, want ending_soon", cal.Banners[0].Status)
	}
	if !strings.Contains(cal.Banners[0].RemainingText, "仅剩") {
		t.Fatalf("ending_soon remaining text = %q, want prefix 仅剩", cal.Banners[0].RemainingText)
	}
	if cal.Events[0].Progress != 20 {
		t.Fatalf("active event progress = %d, want 20", cal.Events[0].Progress)
	}
	if cal.Events[1].Status != StatusUpcoming || cal.Events[1].Progress != 0 {
		t.Fatalf("upcoming event = %+v, want upcoming with 0%% progress", cal.Events[1])
	}

	cfg.ShowUpcoming = false
	calNoUpcoming := buildGameCalendar(GameGenshin, flattenAnnouncements(resp), fixedNow(), cfg)
	if calNoUpcoming.EventCount != 1 {
		t.Fatalf("EventCount without upcoming = %d, want 1", calNoUpcoming.EventCount)
	}
}

func TestAggregatePartialDegradation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/genshin":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(sampleGenshinPayload())
		case "/starrail":
			w.WriteHeader(http.StatusBadGateway)
		case "/zzz":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(sampleZZZPayload())
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	client := newAnnClient(Options{
		HTTPClient: srv.Client(),
		Endpoints: map[Game]string{
			GameGenshin:  srv.URL + "/genshin",
			GameStarRail: srv.URL + "/starrail",
			GameZZZ:      srv.URL + "/zzz",
		},
		Logger: logger,
	}, logger, fixedNow)

	cfg := Config{Enabled: true, CacheMinutes: 30, ShowUpcoming: true, MaxItemsPerGame: 10}
	agg := client.fetchAll(context.Background(), cfg)
	if !agg.AnyDegraded {
		t.Fatal("expected AnyDegraded = true when starrail returns 502")
	}
	if agg.Games[0].Degraded || agg.Games[0].BannerCount != 2 {
		t.Fatalf("genshin should succeed, got %+v", agg.Games[0])
	}
	if !agg.Games[1].Degraded {
		t.Fatalf("starrail should be degraded, got %+v", agg.Games[1])
	}
	if agg.Games[2].Degraded || agg.Games[2].BannerCount != 2 {
		t.Fatalf("zzz should succeed, got %+v", agg.Games[2])
	}
	if strings.Contains(logBuf.String(), srv.URL) {
		t.Fatalf("warn log leaked URL: %s", logBuf.String())
	}
}

func TestCacheAndSingleflight(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(40 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(sampleStarRailPayload())
	}))
	defer srv.Close()

	now := fixedNow()
	client := newAnnClient(Options{
		HTTPClient: srv.Client(),
		Endpoints:  map[Game]string{GameStarRail: srv.URL + "/sr"},
	}, nil, func() time.Time { return now })

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			items, err := client.fetchGameItems(context.Background(), GameStarRail, 30*time.Minute)
			if err != nil || len(items) == 0 {
				t.Errorf("concurrent fetchGameItems failed: items=%d err=%v", len(items), err)
			}
		}()
	}
	wg.Wait()
	if hits.Load() != 1 {
		t.Fatalf("singleflight upstream hits = %d, want 1", hits.Load())
	}

	if _, err := client.fetchGameItems(context.Background(), GameStarRail, 30*time.Minute); err != nil {
		t.Fatalf("cached fetch failed: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("cache hit should not call upstream, hits = %d", hits.Load())
	}
}

func TestOfficialEndpointsPassAndLoopbackRejected(t *testing.T) {
	for game, endpoint := range defaultEndpoints() {
		if _, err := validateOfficialURL(endpoint); err != nil {
			t.Errorf("validateOfficialURL(%s) failed: %v", game, err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	if _, err := validateOfficialURL(srv.URL); err == nil {
		t.Errorf("validateOfficialURL(%q) succeeded, want rejection for loopback/http", srv.URL)
	}
	rejected := []struct {
		name string
		raw  string
		want error
	}{
		{"http scheme", "http://hk4e-ann-api.mihoyo.com/common/hk4e_cn/announcement/api/getAnnList", errURLInsecure},
		{"forged mihoyo host", "https://evilmihoyo.com/common/hk4e_cn/announcement/api/getAnnList", errURLNotAllowed},
		{"forged miyoushe host", "https://evilmiyoushe.com/common/hk4e_cn/announcement/api/getAnnList", errURLNotAllowed},
		{"lookalike suffix", "https://hk4e-ann-api.mihoyo.com.evil.example/common/hk4e_cn/announcement/api/getAnnList", errURLNotAllowed},
		{"nonstandard port", "https://hk4e-ann-api.mihoyo.com:8443/common/hk4e_cn/announcement/api/getAnnList", errURLNotAllowed},
		{"userinfo", "https://user:pass@hk4e-ann-api.mihoyo.com/common/hk4e_cn/announcement/api/getAnnList", errURLNotAllowed},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := validateOfficialURL(tc.raw); !errors.Is(err, tc.want) {
				t.Fatalf("validateOfficialURL(%q) error = %v, want %v", tc.raw, err, tc.want)
			}
		})
	}
}

func TestCardTemplateXSSAndFallback(t *testing.T) {
	cal := GameCalendar{
		Game:        GameZZZ,
		BannerCount: 1,
		EventCount:  0,
		EndingSoon:  1,
		Banners: []CalendarEvent{
			{
				Game:          GameZZZ,
				Kind:          KindBanner,
				Status:        StatusEndingSoon,
				Title:         "<script>alert(1)</script>独家频段",
				DateRange:     "12/10 - 12/20",
				RemainingText: "仅剩 36 小时",
				Progress:      85,
			},
		},
	}
	view := buildSingleCardView(cal, fixedNow())
	rendered, err := cardTemplate.Render(view)
	if err != nil {
		t.Fatalf("cardTemplate.Render failed: %v", err)
	}
	if strings.Contains(rendered, "<script>alert(1)</script>") {
		t.Fatal("rendered HTML did not escape XSS payload")
	}
	if !strings.Contains(rendered, "width:760px") {
		t.Fatal("rendered HTML missing 760px width")
	}

	fallback := formatSingleFallback(cal, fixedNow())
	if !strings.Contains(fallback, "绝区零") || !strings.Contains(fallback, "仅剩 36 小时") {
		t.Fatalf("unexpected fallback text: %q", fallback)
	}
}

type fakeSender struct {
	mu       sync.Mutex
	messages []sdk.Outgoing
}

func (s *fakeSender) SendMessage(_ context.Context, out sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, out)
	return sdk.SendResult{MessageID: 1}, nil
}

func (s *fakeSender) DeleteMessage(context.Context, int64) error { return nil }

type fakeRenderer struct {
	img *sdk.RenderImage
	err error
}

func (r fakeRenderer) Render(context.Context, sdk.RenderRequest) (sdk.RenderImage, error) {
	if r.img == nil {
		return sdk.RenderImage{}, r.err
	}
	return *r.img, r.err
}

func (r fakeRenderer) RenderWithFallback(context.Context, sdk.RenderRequest) sdk.RenderOutcome {
	if r.img == nil {
		return sdk.RenderOutcome{Text: "fallback", Err: r.err}
	}
	return sdk.RenderOutcome{Image: r.img}
}

func makeTinyPNG() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{106, 133, 230, 255})
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestSendCardImageAndTextFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(sampleGenshinPayload())
	}))
	defer srv.Close()

	p := NewWithOptions(Options{
		Now:        fixedNow,
		HTTPClient: srv.Client(),
		Endpoints:  map[Game]string{GameGenshin: srv.URL},
	}).(*plugin)

	sender := &fakeSender{}
	ctx := &sdk.Context{
		Event:  &sdk.Event{PostType: "message", MessageType: "group", GroupID: 123, UserID: 456, Message: []sdk.Segment{sdk.Text("#原神日历")}},
		Sender: sender,
		Render: fakeRenderer{img: &sdk.RenderImage{Data: makeTinyPNG(), Width: 2, Height: 2, Format: "png"}},
	}
	res, err := p.handleMessage(context.Background(), ctx)
	if err != nil || res != sdk.Stop {
		t.Fatalf("handleMessage (image) = (%v, %v), want (Stop, nil)", res, err)
	}
	if len(sender.messages) != 1 || len(sender.messages[0].Message) == 0 || sender.messages[0].Message[0].Type != "image" {
		t.Fatalf("expected image reply, got %+v", sender.messages)
	}

	senderFallback := &fakeSender{}
	ctxFallback := &sdk.Context{
		Event:  &sdk.Event{PostType: "message", MessageType: "group", GroupID: 123, UserID: 456, Message: []sdk.Segment{sdk.Text("#原神日历")}},
		Sender: senderFallback,
		Render: fakeRenderer{err: errors.New("render down")},
	}
	res, err = p.handleMessage(context.Background(), ctxFallback)
	if err != nil || res != sdk.Stop {
		t.Fatalf("handleMessage (fallback) = (%v, %v), want (Stop, nil)", res, err)
	}
	if len(senderFallback.messages) != 1 || senderFallback.messages[0].Message[0].Type != "text" {
		t.Fatalf("expected text fallback reply, got %+v", senderFallback.messages)
	}
}
