package logier_test

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

type fakeCPQuerier struct {
	mu      sync.Mutex
	members []sdk.GroupMemberInfo
	err     error
	calls   int
	delay   time.Duration
}

func (f *fakeCPQuerier) GetLoginInfo(context.Context) (sdk.LoginInfo, error) {
	return sdk.LoginInfo{}, nil
}

func (f *fakeCPQuerier) GetMessage(context.Context, int64) (sdk.MessageRecord, error) {
	return sdk.MessageRecord{}, nil
}

func (f *fakeCPQuerier) GetGroupMemberInfo(context.Context, int64, int64) (sdk.GroupMemberInfo, error) {
	return sdk.GroupMemberInfo{}, nil
}

func (f *fakeCPQuerier) GetGroupMemberList(context.Context, int64) ([]sdk.GroupMemberInfo, error) {
	f.mu.Lock()
	f.calls++
	delay := f.delay
	members, err := append([]sdk.GroupMemberInfo(nil), f.members...), f.err
	f.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	if err != nil {
		return nil, err
	}
	return members, nil
}

func (f *fakeCPQuerier) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func newCPManager(t *testing.T, sender *captureSender, opts logier.CPMakerOptions, defaults map[string]any, renderer sdk.Renderer, store pluginmanager.StoreProvider, querier sdk.Querier) *pluginmanager.Manager {
	t.Helper()
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.CPMakerPluginID: {Defaults: defaults},
	})
	if err != nil {
		t.Fatal(err)
	}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{
		Config: registry, Render: renderer, Stores: store, Querier: querier,
	})
	if err := manager.Register(logier.NewCPMaker(opts)); err != nil {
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
	return manager
}

func cpGroupEvent(selfID, groupID, userID int64, text string) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "group", SelfID: selfID,
		UserID: userID, GroupID: groupID, MessageID: 1200 + userID,
		Message: []message.Segment{message.Text(text)},
		Sender:  event.Sender{UserID: userID, Nickname: "请求者", Card: "请求者名片"},
	}
}

func cpPrivateEvent(selfID, userID int64, text string) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "private", SelfID: selfID,
		UserID: userID, MessageID: 1250 + userID,
		Message: []message.Segment{message.Text(text)},
		Sender:  event.Sender{UserID: userID, Nickname: "私聊请求者", Card: "私聊名片"},
	}
}

func standardCPMembers() []sdk.GroupMemberInfo {
	return []sdk.GroupMemberInfo{
		{GroupID: 100, UserID: 10, Nickname: "机器人"},
		{GroupID: 100, UserID: 20, Nickname: "请求者", Card: "请求者名片"},
		{GroupID: 100, UserID: 10001, Nickname: "小满", Card: "小满"},
		{GroupID: 100, UserID: 10002, Nickname: "阿雾", Card: "阿雾"},
	}
}

func fixedCPNow(at time.Time) func() time.Time {
	return func() time.Time { return at }
}

func TestCPMakerFirstDrawStoresPairAndRendersCard(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	querier := &fakeCPQuerier{members: standardCPMembers()}
	store := storage.NewMemory()
	manager := newCPManager(t, sender, logier.CPMakerOptions{
		Now:  fixedCPNow(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)),
		Rand: func(int) int { return 0 },
	}, map[string]any{"enabled": true}, renderer, store, querier)

	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#今日CP")); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 {
		t.Fatalf("first CP replies = %d", len(outgoing))
	}
	if outgoing[0].MessageType != "group" || outgoing[0].GroupID != 100 {
		t.Fatalf("first CP target = %+v", outgoing[0])
	}
	if len(outgoing[0].Message) != 2 || outgoing[0].Message[0].Type != "at" || outgoing[0].Message[1].Type != "image" {
		t.Fatalf("first CP segments = %+v", outgoing[0].Message)
	}
	request := renderer.last()
	for _, want := range []string{"请求者", "小满", "10001", "2026-11-16", "今日新配对"} {
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("first CP card missing %q", want)
		}
	}
	if request.Options.Width != 480 || request.Options.Height != 640 {
		t.Fatalf("CP card viewport = %dx%d", request.Options.Width, request.Options.Height)
	}

	raw, err := store.Scope(logier.CPMakerPluginID).Get(context.Background(), "cpmaker:10:100:20")
	if err != nil {
		t.Fatal(err)
	}
	var record struct {
		Version     int    `json:"version"`
		Date        string `json:"date"`
		PartnerID   int64  `json:"partner_id"`
		PartnerName string `json:"partner_name"`
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	if record.Version != 1 || record.Date != "2026-11-16" || record.PartnerID != 10001 || record.PartnerName != "小满" {
		t.Fatalf("stored CP record = %+v", record)
	}
}

func TestCPMakerSameDayReuseSkipsMemberQuery(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	querier := &fakeCPQuerier{members: standardCPMembers()}
	manager := newCPManager(t, sender, logier.CPMakerOptions{
		Now:  fixedCPNow(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)),
		Rand: func(int) int { return 0 },
	}, map[string]any{"enabled": true}, renderer, storage.NewMemory(), querier)

	for i := 0; i < 2; i++ {
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "cp生成")); err != nil {
			t.Fatal(err)
		}
	}
	if querier.count() != 1 {
		t.Fatalf("same-day CP queried members %d times, want 1", querier.count())
	}
	request := renderer.last()
	for _, want := range []string{"小满", "今天已经配过了"} {
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("reused CP card missing %q", want)
		}
	}
	if len(sender.snapshot()) != 2 {
		t.Fatalf("same-day CP replies = %d", len(sender.snapshot()))
	}
}

func TestCPMakerNextDayRerolls(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	querier := &fakeCPQuerier{members: standardCPMembers()}
	now := time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)
	pick := 0
	manager := newCPManager(t, sender, logier.CPMakerOptions{
		Now:  func() time.Time { return now },
		Rand: func(int) int { return pick },
	}, map[string]any{"enabled": true}, renderer, storage.NewMemory(), querier)

	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "今日cp")); err != nil {
		t.Fatal(err)
	}
	first := renderer.last()
	if !strings.Contains(first.HTML, "小满") {
		t.Fatalf("first CP partner missing: %s", first.HTML)
	}
	now = now.Add(24 * time.Hour)
	pick = 1
	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "CP生成")); err != nil {
		t.Fatal(err)
	}
	second := renderer.last()
	if !strings.Contains(second.HTML, "阿雾") || !strings.Contains(second.HTML, "2026-11-17") {
		t.Fatalf("next-day CP did not reroll: %s", second.HTML)
	}
	if querier.count() != 2 {
		t.Fatalf("next-day CP queried members %d times, want 2", querier.count())
	}
}

func TestCPMakerNoCandidateAndQueryFailure(t *testing.T) {
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	querier := &fakeCPQuerier{members: []sdk.GroupMemberInfo{
		{GroupID: 100, UserID: 10, Nickname: "机器人"},
		{GroupID: 100, UserID: 20, Nickname: "请求者"},
	}}
	sender := &captureSender{}
	manager := newCPManager(t, sender, logier.CPMakerOptions{
		Now:  fixedCPNow(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)),
		Rand: func(int) int { return 0 },
	}, map[string]any{"enabled": true}, renderer, storage.NewMemory(), querier)
	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#今日CP")); err != nil {
		t.Fatal(err)
	}
	if text := outgoingText(sender.snapshot()[0]); !strings.Contains(text, "没有可抽取") {
		t.Fatalf("no-candidate text = %q", text)
	}
	if renderer.count() != 0 {
		t.Fatalf("no-candidate CP rendered %d cards", renderer.count())
	}

	querier.err = errors.New("boom")
	before := len(sender.snapshot())
	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 21, "#今日CP")); err != nil {
		t.Fatal(err)
	}
	if text := outgoingText(sender.snapshot()[before]); !strings.Contains(text, "成员列表暂时不可用") {
		t.Fatalf("query-failure text = %q", text)
	}
}

func TestCPMakerStorageFailuresDoNotReplyCard(t *testing.T) {
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	querier := &fakeCPQuerier{members: standardCPMembers()}
	sender := &captureSender{}
	manager := newCPManager(t, sender, logier.CPMakerOptions{
		Now:  fixedCPNow(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)),
		Rand: func(int) int { return 0 },
	}, map[string]any{"enabled": true}, renderer, &failStore{getErr: errors.New("get")}, querier)
	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#今日CP")); err != nil {
		t.Fatal(err)
	}
	if text := outgoingText(sender.snapshot()[0]); !strings.Contains(text, "记录暂时不可用") {
		t.Fatalf("read-failure text = %q", text)
	}

	sender2 := &captureSender{}
	store := &failStore{setErr: errors.New("set")}
	manager2 := newCPManager(t, sender2, logier.CPMakerOptions{
		Now:  fixedCPNow(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)),
		Rand: func(int) int { return 0 },
	}, map[string]any{"enabled": true}, renderer, store, querier)
	if err := manager2.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#今日CP")); err != nil {
		t.Fatal(err)
	}
	if store.setCalls != 1 {
		t.Fatalf("write-failure set calls = %d", store.setCalls)
	}
	if text := outgoingText(sender2.snapshot()[0]); !strings.Contains(text, "记录暂时不可用") {
		t.Fatalf("write-failure text = %q", text)
	}
	if len(sender.snapshot()[0].Message) != 2 || sender.snapshot()[0].Message[1].Type != "text" {
		t.Fatalf("failure reply was not a At+text message: %+v", sender.snapshot()[0].Message)
	}
}

func TestCPMakerCorruptRecordIsRepaired(t *testing.T) {
	for _, raw := range [][]byte{
		[]byte(`{broken`),
		[]byte(`{"version":0,"date":"2026-11-16","partner_id":10001,"partner_name":"旧版"}`),
		[]byte(`{"version":1,"date":"2026-11-16","partner_id":0,"partner_name":"坏记录"}`),
	} {
		sender := &captureSender{}
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		store := storage.NewMemory()
		if err := store.Scope(logier.CPMakerPluginID).Set(context.Background(), "cpmaker:10:100:20", raw, 0); err != nil {
			t.Fatal(err)
		}
		manager := newCPManager(t, sender, logier.CPMakerOptions{
			Now:  fixedCPNow(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)),
			Rand: func(int) int { return 0 },
		}, map[string]any{"enabled": true}, renderer, store, &fakeCPQuerier{members: standardCPMembers()})
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#今日CP")); err != nil {
			t.Fatal(err)
		}
		if renderer.count() != 1 || !strings.Contains(renderer.last().HTML, "小满") {
			t.Fatalf("corrupt record %s was not repaired", raw)
		}
	}
}

// TestCPMakerStoredNameKeepsDisplayBound covers the abnormal persisted-data
// boundary, not the normal draw path: a hand-edited or legacy imported same-day
// version-1 record carries a 1024-rune display name. The pair must stay
// reusable without a member query or reroll, while both the card and the text
// fallback receive the same six-rune, whitelist-normalized snapshot.
func TestCPMakerStoredNameKeepsDisplayBound(t *testing.T) {
	longName := strings.Repeat("长", 1024)
	raw := []byte(`{"version":1,"date":"2026-11-16","partner_id":10001,"partner_name":"` + longName + `"}`)
	store := storage.NewMemory()
	if err := store.Scope(logier.CPMakerPluginID).Set(context.Background(), "cpmaker:10:100:20", raw, 0); err != nil {
		t.Fatal(err)
	}
	bounded := strings.Repeat("长", 6)
	septet := strings.Repeat("长", 7)

	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	querier := &fakeCPQuerier{members: standardCPMembers()}
	manager := newCPManager(t, sender, logier.CPMakerOptions{
		Now:  fixedCPNow(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)),
		Rand: func(int) int { return 1 },
	}, map[string]any{"enabled": true}, renderer, store, querier)
	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#今日CP")); err != nil {
		t.Fatal(err)
	}
	html := renderer.last().HTML
	if !strings.Contains(html, bounded) || strings.Contains(html, septet) {
		t.Fatalf("stored name bypassed the six-rune card bound")
	}
	for _, want := range []string{"10001", "今天已经配过了", "2026-11-16"} {
		if !strings.Contains(html, want) {
			t.Fatalf("reused card missing %q", want)
		}
	}
	if got := querier.count(); got != 0 {
		t.Fatalf("same-day stored record queried members %d times, want 0", got)
	}

	// The text fallback must carry the same normalized snapshot, not the raw
	// persisted 1024-rune value.
	textSender := &captureSender{}
	textRenderer := &fakePluginRenderer{err: context.DeadlineExceeded, text: "渲染服务不可用"}
	textManager := newCPManager(t, textSender, logier.CPMakerOptions{
		Now:  fixedCPNow(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)),
		Rand: func(int) int { return 1 },
	}, map[string]any{"enabled": true}, textRenderer, store, querier)
	if err := textManager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "cp生成")); err != nil {
		t.Fatal(err)
	}
	text := outgoingText(textSender.snapshot()[0])
	if strings.Contains(text, septet) || !strings.Contains(text, "对象："+bounded) ||
		!strings.Contains(text, "身份：QQ 10001") || !strings.Contains(text, "今天已经配过了") {
		t.Fatalf("text fallback bypassed the six-rune bound: %q", text)
	}
	if got := querier.count(); got != 0 {
		t.Fatalf("same-day text fallback queried members %d times, want 0", got)
	}
}

func TestCPMakerPrivateAndDisabled(t *testing.T) {
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	sender := &captureSender{}
	manager := newCPManager(t, sender, logier.CPMakerOptions{
		Now:  fixedCPNow(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)),
		Rand: func(int) int { return 0 },
	}, map[string]any{"enabled": true}, renderer, storage.NewMemory(), &fakeCPQuerier{members: standardCPMembers()})
	if err := manager.HandleEvent(context.Background(), cpPrivateEvent(10, 20, "#今日CP")); err != nil {
		t.Fatal(err)
	}
	if text := outgoingText(sender.snapshot()[0]); !strings.Contains(text, "只能在群里") {
		t.Fatalf("private CP text = %q", text)
	}
	if renderer.count() != 0 {
		t.Fatalf("private CP rendered a card")
	}

	disabledSender := &captureSender{}
	disabled := newCPManager(t, disabledSender, logier.CPMakerOptions{
		Now:  fixedCPNow(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)),
		Rand: func(int) int { return 0 },
	}, map[string]any{"enabled": false}, renderer, storage.NewMemory(), &fakeCPQuerier{members: standardCPMembers()})
	if err := disabled.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#今日CP")); err != nil {
		t.Fatal(err)
	}
	if len(disabledSender.snapshot()) != 0 {
		t.Fatalf("disabled CP replied")
	}
}

func TestCPMakerMalformedEnabledFallsBackToOn(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager := newCPManager(t, sender, logier.CPMakerOptions{
		Now:  fixedCPNow(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)),
		Rand: func(int) int { return 0 },
	}, map[string]any{"enabled": "not-a-bool"}, renderer, storage.NewMemory(), &fakeCPQuerier{members: standardCPMembers()})
	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#今日CP")); err != nil {
		t.Fatal(err)
	}
	if len(renderer.requests) != 1 {
		t.Fatalf("malformed enabled did not default on")
	}
}

func TestCPMakerConfigLayerAppliesPerGroup(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.CPMakerPluginID: {
			Defaults: map[string]any{"enabled": true},
			Groups:   map[string]map[string]any{"100": {"enabled": false}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)),
		pluginmanager.Options{Config: registry, Render: renderer, Stores: storage.NewMemory(), Querier: &fakeCPQuerier{members: standardCPMembers()}})
	if err := manager.Register(logier.NewCPMaker(logier.CPMakerOptions{
		Now:  fixedCPNow(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)),
		Rand: func(int) int { return 0 },
	})); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Stop(ctx); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
	}()

	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#今日CP")); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 0 {
		t.Fatalf("group-disabled CP replied")
	}
	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 200, 21, "#今日CP")); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 1 {
		t.Fatalf("unrelated group CP should stay enabled")
	}
}

func TestCPMakerFiltersOtherGroupMembers(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	querier := &fakeCPQuerier{members: []sdk.GroupMemberInfo{
		{GroupID: 200, UserID: 20001, Nickname: "外群成员"},
		{GroupID: 100, UserID: 10001, Nickname: "小满", Card: "小满"},
		{GroupID: 0, UserID: 10002, Nickname: "未标注群", Card: "未标注群"},
	}}
	manager := newCPManager(t, sender, logier.CPMakerOptions{
		Now: fixedCPNow(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)),
		Rand: func(int) int {
			return 0
		},
	}, map[string]any{"enabled": true}, renderer, storage.NewMemory(), querier)
	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#今日CP")); err != nil {
		t.Fatal(err)
	}
	request := renderer.last()
	if strings.Contains(request.HTML, "外群成员") {
		t.Fatalf("other-group member appeared in CP card: %s", request.HTML)
	}
	if !strings.Contains(request.HTML, "小满") {
		t.Fatalf("in-group member missing from CP card: %s", request.HTML)
	}
}

func TestCPMakerSendFailureRetryReusesSavedPair(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	querier := &fakeCPQuerier{members: standardCPMembers()}
	manager := newCPManager(t, sender, logier.CPMakerOptions{
		Now: fixedCPNow(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)),
		Rand: func(int) int {
			return 0
		},
	}, map[string]any{"enabled": true}, renderer, storage.NewMemory(), querier)

	sender.setError(errors.New("send failed"))
	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#今日CP")); err == nil {
		t.Fatal("send failure was not surfaced")
	}
	sender.setError(nil)
	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#今日CP")); err != nil {
		t.Fatal(err)
	}
	if querier.count() != 1 {
		t.Fatalf("retry after send failure queried members %d times, want 1", querier.count())
	}
	request := renderer.last()
	if !strings.Contains(request.HTML, "小满") || !strings.Contains(request.HTML, "今天已经配过了") {
		t.Fatalf("retry did not reuse the saved pair: %s", request.HTML)
	}
}

func TestCPMakerConcurrentSameUserDrawsOnce(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	querier := &fakeCPQuerier{members: standardCPMembers(), delay: 10 * time.Millisecond}
	manager := newCPManager(t, sender, logier.CPMakerOptions{
		Now:  fixedCPNow(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)),
		Rand: func(int) int { return 0 },
	}, map[string]any{"enabled": true}, renderer, storage.NewMemory(), querier)

	const workers = 8
	var wait sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			errs <- manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#今日CP"))
		}()
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if querier.count() != 1 {
		t.Fatalf("concurrent CP queried members %d times, want 1", querier.count())
	}
	if len(sender.snapshot()) != workers {
		t.Fatalf("concurrent CP replies = %d, want %d", len(sender.snapshot()), workers)
	}
	for _, outgoing := range sender.snapshot() {
		if len(outgoing.Message) != 2 || outgoing.Message[1].Type != "image" {
			t.Fatalf("concurrent CP response = %+v", outgoing.Message)
		}
	}
}

func TestCPMakerRenderFailureFallsBackToText(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{err: errors.New("render down"), text: "渲染暂不可用"}
	manager := newCPManager(t, sender, logier.CPMakerOptions{
		Now:  fixedCPNow(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)),
		Rand: func(int) int { return 0 },
	}, map[string]any{"enabled": true}, renderer, storage.NewMemory(), &fakeCPQuerier{members: standardCPMembers()})
	if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#今日CP")); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 || len(outgoing[0].Message) != 2 || outgoing[0].Message[1].Type != "text" {
		t.Fatalf("fallback response = %+v", outgoing)
	}
	text := outgoingText(outgoing[0])
	for _, want := range []string{"小满", "QQ 10001", "2026-11-16", "渲染暂不可用"} {
		if !strings.Contains(text, want) {
			t.Fatalf("fallback CP text missing %q: %s", want, text)
		}
	}
}
