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

func TestLongTermPlaceholderAnnouncementsFiltered(t *testing.T) {
	cfg := Config{Enabled: true, CacheMinutes: 30, ShowUpcoming: true, MaxItemsPerGame: 10}
	raw := []annItemWithCategory{
		{
			categoryLabel: "活动公告",
			item: annItem{
				AnnID: 401, Title: "「往期」限定角色活动跃迁", TagLabel: "跃迁",
				StartTime: "2026-12-05 12:00:00", EndTime: "2036-12-05 12:00:00",
			},
		},
		{
			categoryLabel: "活动公告",
			item: annItem{
				AnnID: 402, Title: "「长期」常驻占位说明", TagLabel: "活动",
				StartTime: "2026-11-02 12:00:00", EndTime: "2027-07-14 07:00:00",
			},
		},
		{
			categoryLabel: "活动公告",
			item: annItem{
				AnnID: 403, Title: "「跨年」长时间活动", TagLabel: "活动",
				StartTime: "2026-01-01 00:00:00", EndTime: "2026-12-31 00:00:00",
			},
		},
		{
			categoryLabel: "活动公告",
			item: annItem{
				AnnID: 404, Title: "「当期」角色活动祈愿", TagLabel: "祈愿",
				StartTime: "2026-12-10 12:00:00", EndTime: "2026-12-30 12:00:00",
			},
		},
		{
			categoryLabel: "活动公告",
			item: annItem{
				AnnID: 405, Title: "「当期」限时活动", TagLabel: "活动",
				StartTime: "2026-12-15 12:00:00", EndTime: "2026-12-25 12:00:00",
			},
		},
	}
	cal := buildGameCalendar(GameStarRail, raw, fixedNow(), cfg)
	if cal.BannerCount != 1 || cal.Banners[0].ID != 404 {
		t.Fatalf("banners after long-term filtering = %+v", cal.Banners)
	}
	if cal.EventCount != 1 || cal.Events[0].ID != 405 {
		t.Fatalf("events after long-term filtering = %+v", cal.Events)
	}
}

func TestNonLimitedBannerExclusions(t *testing.T) {
	excludedTitles := []string{
		"「奔行世间」常驻祈愿说明",
		"「巡历雪境」活动：新手自选邀请「奔行世间」常驻祈愿5星角色",
		"跃迁记录统计上线！前往小程序，查看专属跃迁档案",
		"Fate[UBW] 联动跃迁说明",
	}
	for _, title := range excludedTitles {
		if isBannerAnnouncement(title, "活动公告", "活动") {
			t.Fatalf("non-limited announcement misclassified as banner: %q", title)
		}
		if !isNoiseAnnouncement(title, "活动公告", "活动") {
			t.Fatalf("non-limited announcement not excluded as noise: %q", title)
		}
	}
	raw := []annItemWithCategory{
		{
			categoryLabel: "活动公告",
			item: annItem{
				AnnID: 501, Title: "「奔行世间」常驻祈愿说明", TagLabel: "祈愿",
				StartTime: "2026-12-01 12:00:00", EndTime: "2026-12-31 12:00:00",
			},
		},
		{
			categoryLabel: "活动公告",
			item: annItem{
				AnnID: 502, Title: "新手自选角色活动说明", TagLabel: "活动",
				StartTime: "2026-12-01 12:00:00", EndTime: "2026-12-31 12:00:00",
			},
		},
		{
			categoryLabel: "活动公告",
			item: annItem{
				AnnID: 503, Title: "「极夜初晓时」祈愿：「霜冕昭苏·安娜丝塔夏(冰)」概率UP！", TagLabel: "扭蛋",
				StartTime: "2026-12-14 12:00:00", EndTime: "2027-01-05 17:59:00",
			},
		},
	}
	cal := buildGameCalendar(GameGenshin, raw, fixedNow(), Config{Enabled: true, CacheMinutes: 30, ShowUpcoming: true, MaxItemsPerGame: 10})
	if cal.BannerCount != 1 || cal.Banners[0].ID != 503 {
		t.Fatalf("banners = %+v, want only limited banner 503", cal.Banners)
	}
	if cal.EventCount != 0 {
		t.Fatalf("excluded non-limited items leaked into events: %+v", cal.Events)
	}
}

func TestStarRailMultiGroupAnnouncements(t *testing.T) {
	var resp annListResponse
	resp.Retcode = 0
	resp.Data.List = []annCategory{{
		TypeID: 4, TypeLabel: "公告",
		List: []annItem{
			{
				AnnID: 1454, Title: "「异器盈界」活动：隧洞遗器限时双倍掉落", TagLabel: "重要", TypeLabel: "公告",
				StartTime: "2026-12-10 12:00:00", EndTime: "2026-12-23 03:59:00",
			},
			{
				AnnID: 1411, Title: "跃迁记录统计上线！前往小程序，查看专属跃迁档案", TagLabel: "重要", TypeLabel: "公告",
				StartTime: "2026-08-26 14:00:00", EndTime: "2036-08-26 14:00:00",
			},
			{
				AnnID: 1471, Title: "4.7版本「无名勋礼」更新", TagLabel: "重要", TypeLabel: "公告",
				StartTime: "2026-11-07 12:00:00", EndTime: "2026-12-21 03:59:00",
			},
			{
				AnnID: 1474, Title: "4.7版本「此刻，将群星付之一笑」版本更新说明", TagLabel: "修复/更新", TypeLabel: "公告",
				StartTime: "2026-11-11 07:00:00", EndTime: "2026-12-23 07:00:00",
			},
		},
	}}
	resp.Data.PicList = []annPictureGroup{{
		TypeID: 5, TypeLabel: "资讯",
		TypeList: []annPictureTypeGroup{
			{
				PicType: 2,
				List: []annItem{
					{
						AnnID: 1406, Title: "4.7版本活动跃迁（其二）", TypeLabel: "资讯", PicType: 2,
						StartTime: "2026-12-01 12:00:00", EndTime: "2026-12-22 15:00:00",
					},
					{
						AnnID: 1402, Title: "「剧场版绒绒号：欢闹厨房」：经营甜品店、完成漫画稿，获取自塑尘脂等奖励！", TypeLabel: "资讯", PicType: 2,
						StartTime: "2026-11-10 14:00:00", EndTime: "2026-12-23 03:59:00",
					},
					{
						AnnID: 1405, Title: "「货币战争•入画奇航」全新赛季来袭！", TypeLabel: "资讯", PicType: 2,
						StartTime: "2026-11-01 12:00:00", EndTime: "2036-12-23 03:59:00",
					},
					{
						AnnID: 1437, Title: "4.8版本商店上新", TypeLabel: "资讯", PicType: 2,
						StartTime: "2026-12-11 19:50:00", EndTime: "2027-02-01 03:59:00",
					},
					{
						AnnID: 1444, Title: "4.8版本「来自胶卷的旅客」专题展示页现已上线", TypeLabel: "资讯", PicType: 2,
						StartTime: "2026-12-11 20:20:00", EndTime: "2026-12-30 04:00:00",
					},
				},
			},
			{
				PicType: 1,
				List: []annItem{{
					AnnID: 1436, Title: "", TypeLabel: "资讯", PicType: 1,
					StartTime: "2026-11-11 07:00:00", EndTime: "2026-12-23 07:00:00",
				}},
			},
		},
	}}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	var decoded annListResponse
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	cal := buildGameCalendar(GameStarRail, flattenAnnouncements(decoded), fixedNow(), Config{
		Enabled: true, CacheMinutes: 30, ShowUpcoming: true, MaxItemsPerGame: 10,
	})
	if cal.BannerCount != 1 || cal.Banners[0].Title != "4.7版本活动跃迁（其二）" {
		t.Fatalf("starrail banners = %+v", cal.Banners)
	}
	if cal.EventCount != 2 {
		t.Fatalf("starrail events = %+v, want two current limited events", cal.Events)
	}
	titles := map[string]bool{}
	for _, event := range cal.Events {
		titles[event.Title] = true
	}
	for _, want := range []string{
		"「异器盈界」活动：隧洞遗器限时双倍掉落",
		"「剧场版绒绒号：欢闹厨房」：经营甜品店、完成漫画稿，获取自塑尘脂等奖励！",
	} {
		if !titles[want] {
			t.Fatalf("starrail events missing %q: %+v", want, cal.Events)
		}
	}
	for _, unwanted := range []string{
		"跃迁记录统计上线！前往小程序，查看专属跃迁档案",
		"4.7版本「无名勋礼」更新",
		"4.7版本「此刻，将群星付之一笑」版本更新说明",
		"4.8版本商店上新",
		"4.8版本「来自胶卷的旅客」专题展示页现已上线",
		"「货币战争•入画奇航」全新赛季来袭！",
	} {
		if titles[unwanted] {
			t.Fatalf("starrail events kept noise/long-term item %q: %+v", unwanted, cal.Events)
		}
		for _, banner := range cal.Banners {
			if banner.Title == unwanted {
				t.Fatalf("starrail banners kept noise/long-term item %q", unwanted)
			}
		}
	}
}

func TestNoiseFiltersStoreBundleBattlePassAndCommunity(t *testing.T) {
	cases := []struct {
		title    string
		category string
		tag      string
		noise    bool
	}{
		{"「冒险助力礼包」第54期限时上架", "活动公告", "活动", true},
		{"「留馈纪行」活动说明", "活动公告", "活动", true},
		{"3.4版本「丽都城募」说明", "游戏公告", "活动公告", true},
		{"4.7版本「无名勋礼」更新", "公告", "重要", true},
		{"「千星创作赛·汇星季」活动正式开启！", "千星奇域", "活动", true},
		{"7.3版本「她所眷爱的世界」创作者激励计划现已开启", "游戏公告", "活动", true},
		{"3.4版本「商城」上新说明", "游戏公告", "活动公告", true},
		{"4.8版本商店上新", "资讯", "", true},
		{"米游社原神区「每日签到」有奖活动开启", "游戏公告", "活动", true},
		{"4.7版本活动跃迁（其二）", "资讯", "", false},
		{"「异器盈界」活动：隧洞遗器限时双倍掉落", "公告", "重要", false},
	}
	for _, tc := range cases {
		if got := isNoiseAnnouncement(tc.title, tc.category, tc.tag); got != tc.noise {
			t.Fatalf("isNoiseAnnouncement(%q, %q, %q) = %v, want %v", tc.title, tc.category, tc.tag, got, tc.noise)
		}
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
