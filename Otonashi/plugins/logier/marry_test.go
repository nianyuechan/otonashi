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

type fakeMarryQuerier struct {
	mu      sync.Mutex
	members []sdk.GroupMemberInfo
	err     error
	calls   int
}

func (f *fakeMarryQuerier) GetLoginInfo(context.Context) (sdk.LoginInfo, error) {
	return sdk.LoginInfo{}, nil
}

func (f *fakeMarryQuerier) GetMessage(context.Context, int64) (sdk.MessageRecord, error) {
	return sdk.MessageRecord{}, nil
}

func (f *fakeMarryQuerier) GetGroupMemberInfo(context.Context, int64, int64) (sdk.GroupMemberInfo, error) {
	return sdk.GroupMemberInfo{}, nil
}

func (f *fakeMarryQuerier) GetGroupMemberList(context.Context, int64) ([]sdk.GroupMemberInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return append([]sdk.GroupMemberInfo(nil), f.members...), nil
}

func (f *fakeMarryQuerier) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeMarryQuerier) set(members []sdk.GroupMemberInfo, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.members = members
	f.err = err
}

// failStore fails the configured storage operation while still counting
// writes, so a test can prove that no record was written after an error.
type failStore struct {
	getErr   error
	setErr   error
	setCalls int
}

func (f *failStore) Scope(string) sdk.KVStore { return f }

func (f *failStore) Get(context.Context, string) ([]byte, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	return nil, sdk.ErrKeyNotFound
}

func (f *failStore) Set(context.Context, string, []byte, time.Duration) error {
	f.setCalls++
	return f.setErr
}

func (f *failStore) SetNX(context.Context, string, []byte, time.Duration) (bool, error) {
	f.setCalls++
	return false, f.setErr
}

func (f *failStore) CompareAndSwap(context.Context, string, []byte, []byte, time.Duration) (bool, error) {
	f.setCalls++
	return false, f.setErr
}

func (f *failStore) Delete(context.Context, string) error { return nil }

func newMarryManager(t *testing.T, sender *captureSender, opts logier.MarryOptions, defaults map[string]any, renderer sdk.Renderer, store pluginmanager.StoreProvider, querier sdk.Querier) *pluginmanager.Manager {
	t.Helper()
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.MarryPluginID: {Defaults: defaults},
	})
	if err != nil {
		t.Fatal(err)
	}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{
		Config: registry, Render: renderer, Stores: store, Querier: querier,
	})
	if err := manager.Register(logier.NewMarry(opts)); err != nil {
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

func marryGroupEvent(selfID, groupID, userID int64, text string) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "group", SelfID: selfID,
		UserID: userID, GroupID: groupID, MessageID: 900 + userID,
		Message: []message.Segment{message.Text(text)},
		Sender:  event.Sender{UserID: userID, Nickname: "请求者", Card: "请求者名片"},
	}
}

func marryPrivateEvent(selfID, userID int64, text string) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "private", SelfID: selfID,
		UserID: userID, MessageID: 950 + userID,
		Message: []message.Segment{message.Text(text)},
		Sender:  event.Sender{UserID: userID, Nickname: "私聊请求者"},
	}
}

func standardMarryMembers() []sdk.GroupMemberInfo {
	return []sdk.GroupMemberInfo{
		{GroupID: 100, UserID: 10, Nickname: "机器人"},
		{GroupID: 100, UserID: 20, Nickname: "请求者"},
		{GroupID: 100, UserID: 10001, Nickname: "小满", Card: "小满"},
		{GroupID: 100, UserID: 10002, Nickname: "阿禾"},
		{GroupID: 100, UserID: 10002, Nickname: "重复成员"},
	}
}

func TestMarryFirstDrawReusesTodayWithoutRequerying(t *testing.T) {
	lister := &fakeMarryQuerier{members: standardMarryMembers()}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	sender := &captureSender{}
	memory := storage.NewMemory()
	manager := newMarryManager(t, sender, logier.MarryOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 9, 30, 0, 0, time.Local) },
		Rand: func(int) int { return 0 },
	}, nil, renderer, memory, lister)

	event := marryGroupEvent(10, 100, 20, "#今日老婆")
	if err := manager.HandleEvent(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	if lister.count() != 1 {
		t.Fatalf("member list calls = %d, want 1", lister.count())
	}
	request := renderer.last()
	for _, want := range []string{"小满", "QQ：10001", "2026-11-16", "今日新婚", `id="ready"`, "请求者名片"} {
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("first card missing %q:\n%s", want, request.HTML)
		}
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 || len(outgoing[0].Message) != 2 || outgoing[0].Message[0].Type != "at" || outgoing[0].Message[1].Type != "image" {
		t.Fatalf("first reply = %+v", outgoing)
	}

	scoped := memory.Scope(logier.MarryPluginID)
	raw, err := scoped.Get(context.Background(), "marry:10:100:20")
	if err != nil {
		t.Fatalf("stored record missing: %v", err)
	}
	var record struct {
		Date       string `json:"date"`
		MemberID   int64  `json:"member_id"`
		MemberName string `json:"member_name"`
		Verse      int    `json:"verse"`
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatalf("stored record is not JSON: %v", err)
	}
	if record.Date != "2026-11-16" || record.MemberID != 10001 || record.MemberName != "小满" {
		t.Fatalf("stored record = %+v", record)
	}

	// A same-day repeat must reuse the stored snapshot even when the member
	// backend is now unavailable: this is the deliberate improvement.
	lister.set(nil, errors.New("backend down"))
	if err := manager.HandleEvent(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	if lister.count() != 1 {
		t.Fatalf("same-day repeat queried members again: calls=%d", lister.count())
	}
	repeat := renderer.last()
	for _, want := range []string{"小满", "QQ：10001", "今天已经迎娶过了"} {
		if !strings.Contains(repeat.HTML, want) {
			t.Fatalf("repeat card missing %q:\n%s", want, repeat.HTML)
		}
	}
	if len(sender.snapshot()) != 2 {
		t.Fatalf("repeat reply count = %d, want 2", len(sender.snapshot()))
	}
}

func TestMarryCrossDayRedrawsAndExcludesRequesterBotAndDuplicates(t *testing.T) {
	lister := &fakeMarryQuerier{members: standardMarryMembers()}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	now := time.Date(2026, 11, 16, 23, 0, 0, 0, time.Local)
	manager := newMarryManager(t, &captureSender{}, logier.MarryOptions{
		Now:  func() time.Time { return now },
		Rand: func(int) int { return 0 },
	}, nil, renderer, storage.NewMemory(), lister)

	event := marryGroupEvent(10, 100, 20, "今日老婆")
	if err := manager.HandleEvent(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(renderer.last().HTML, "小满") {
		t.Fatal("first draw did not select the first eligible member")
	}

	// Next day: only one non-requester, non-bot candidate remains, and the
	// duplicate id is ignored.
	now = time.Date(2026, 11, 17, 8, 0, 0, 0, time.Local)
	lister.set([]sdk.GroupMemberInfo{
		{GroupID: 100, UserID: 10, Nickname: "机器人"},
		{GroupID: 100, UserID: 20, Nickname: "请求者"},
		{GroupID: 100, UserID: 10003, Nickname: "阿新"},
		{GroupID: 100, UserID: 10003, Nickname: "重复"},
	}, nil)
	if err := manager.HandleEvent(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	if lister.count() != 2 {
		t.Fatalf("cross-day draw calls = %d, want 2", lister.count())
	}
	card := renderer.last()
	for _, want := range []string{"阿新", "QQ：10003", "2026-11-17", "今日新婚"} {
		if !strings.Contains(card.HTML, want) {
			t.Fatalf("cross-day card missing %q:\n%s", want, card.HTML)
		}
	}
	if strings.Contains(card.HTML, "机器人") || !strings.Contains(card.HTML, "请求者名片 的今日老婆") {
		t.Fatalf("requester line missing or bot leaked into member name:\n%s", card.HTML)
	}
}

func TestMarryStateIsolatedByAccountGroupAndRequester(t *testing.T) {
	lister := &fakeMarryQuerier{members: standardMarryMembers()}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager := newMarryManager(t, &captureSender{}, logier.MarryOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 9, 0, 0, 0, time.Local) },
		Rand: func(int) int { return 0 },
	}, nil, renderer, storage.NewMemory(), lister)

	events := []*event.Event{
		marryGroupEvent(10, 100, 20, "今日老婆"),
		marryGroupEvent(10, 200, 20, "今日老婆"),
		marryGroupEvent(11, 100, 20, "今日老婆"),
		marryGroupEvent(10, 100, 21, "今日老婆"),
	}
	for _, event := range events {
		if err := manager.HandleEvent(context.Background(), event); err != nil {
			t.Fatal(err)
		}
	}
	if lister.count() != len(events) {
		t.Fatalf("member list calls = %d, want %d distinct tuples", lister.count(), len(events))
	}
	// Repeating the first tuple must not touch storage state of the others.
	if err := manager.HandleEvent(context.Background(), events[0]); err != nil {
		t.Fatal(err)
	}
	if lister.count() != len(events) {
		t.Fatalf("repeat of the first tuple queried again: calls=%d", lister.count())
	}
}

func TestMarryPrivateChatDoesNotQueryOrWrite(t *testing.T) {
	lister := &fakeMarryQuerier{members: standardMarryMembers()}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	sender := &captureSender{}
	manager := newMarryManager(t, sender, logier.MarryOptions{}, nil, renderer, storage.NewMemory(), lister)
	if err := manager.HandleEvent(context.Background(), marryPrivateEvent(10, 20, "今日老婆")); err != nil {
		t.Fatal(err)
	}
	if lister.count() != 0 || renderer.count() != 0 {
		t.Fatalf("private chat queried=%d rendered=%d", lister.count(), renderer.count())
	}
	text := lastOutgoingText(sender.snapshot()[0])
	if !strings.Contains(text, "只能在群里") {
		t.Fatalf("private reply = %q", text)
	}
}

func TestMarryNoCandidatesRepliesWithoutRecord(t *testing.T) {
	lister := &fakeMarryQuerier{members: []sdk.GroupMemberInfo{
		{GroupID: 100, UserID: 10, Nickname: "机器人"},
		{GroupID: 100, UserID: 20, Nickname: "请求者"},
		{GroupID: 100, UserID: 0, Nickname: "无效"},
	}}
	sender := &captureSender{}
	memory := storage.NewMemory()
	manager := newMarryManager(t, sender, logier.MarryOptions{}, nil, &fakePluginRenderer{image: []byte{1}}, memory, lister)
	if err := manager.HandleEvent(context.Background(), marryGroupEvent(10, 100, 20, "今日老婆")); err != nil {
		t.Fatal(err)
	}
	text := lastOutgoingText(sender.snapshot()[0])
	if !strings.Contains(text, "没有可抽取的成员") {
		t.Fatalf("no-candidate reply = %q", text)
	}
	if _, err := memory.Scope(logier.MarryPluginID).Get(context.Background(), "marry:10:100:20"); !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("no-candidate path wrote a record: %v", err)
	}
}

func TestMarryQueryFailureDoesNotWriteRecord(t *testing.T) {
	lister := &fakeMarryQuerier{err: sdk.ErrQueryUnavailable}
	sender := &captureSender{}
	memory := storage.NewMemory()
	manager := newMarryManager(t, sender, logier.MarryOptions{}, nil, &fakePluginRenderer{image: []byte{1}}, memory, lister)
	if err := manager.HandleEvent(context.Background(), marryGroupEvent(10, 100, 20, "今日老婆")); err != nil {
		t.Fatal(err)
	}
	text := lastOutgoingText(sender.snapshot()[0])
	if !strings.Contains(text, "群成员列表暂时不可用") {
		t.Fatalf("query failure reply = %q", text)
	}
	if _, err := memory.Scope(logier.MarryPluginID).Get(context.Background(), "marry:10:100:20"); !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("query failure wrote a record: %v", err)
	}
}

func TestMarryStorageFailureDoesNotWriteFalseRecord(t *testing.T) {
	t.Run("read failure", func(t *testing.T) {
		sender := &captureSender{}
		store := &failStore{getErr: errors.New("store down")}
		manager := newMarryManager(t, sender, logier.MarryOptions{}, nil, &fakePluginRenderer{image: []byte{1}}, store, &fakeMarryQuerier{members: standardMarryMembers()})
		if err := manager.HandleEvent(context.Background(), marryGroupEvent(10, 100, 20, "今日老婆")); err != nil {
			t.Fatal(err)
		}
		if text := lastOutgoingText(sender.snapshot()[0]); !strings.Contains(text, "记录暂时不可用") {
			t.Fatalf("read failure reply = %q", text)
		}
		if store.setCalls != 0 {
			t.Fatalf("read failure still wrote %d records", store.setCalls)
		}
	})

	t.Run("write failure", func(t *testing.T) {
		sender := &captureSender{}
		store := &failStore{setErr: errors.New("store down")}
		manager := newMarryManager(t, sender, logier.MarryOptions{}, nil, &fakePluginRenderer{image: []byte{1}}, store, &fakeMarryQuerier{members: standardMarryMembers()})
		if err := manager.HandleEvent(context.Background(), marryGroupEvent(10, 100, 20, "今日老婆")); err != nil {
			t.Fatal(err)
		}
		if text := lastOutgoingText(sender.snapshot()[0]); !strings.Contains(text, "记录暂时不可用") {
			t.Fatalf("write failure reply = %q", text)
		}
		if store.setCalls != 1 {
			t.Fatalf("write attempts = %d, want 1", store.setCalls)
		}
	})
}

func TestMarryCorruptStateRedrawsAndRepairs(t *testing.T) {
	sender := &captureSender{}
	memory := storage.NewMemory()
	scoped := memory.Scope(logier.MarryPluginID)
	if err := scoped.Set(context.Background(), "marry:10:100:20", []byte(`{"date":`), 0); err != nil {
		t.Fatal(err)
	}
	lister := &fakeMarryQuerier{members: standardMarryMembers()}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager := newMarryManager(t, sender, logier.MarryOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 9, 0, 0, 0, time.Local) },
		Rand: func(int) int { return 0 },
	}, nil, renderer, memory, lister)
	event := marryGroupEvent(10, 100, 20, "今日老婆")
	if err := manager.HandleEvent(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	if lister.count() != 1 || !strings.Contains(renderer.last().HTML, "小满") {
		t.Fatalf("corrupt record was not replaced: calls=%d html=%s", lister.count(), renderer.last().HTML)
	}
	raw, err := scoped.Get(context.Background(), "marry:10:100:20")
	if err != nil {
		t.Fatalf("repaired record missing: %v", err)
	}
	if !json.Valid(raw) {
		t.Fatalf("repaired record is still corrupt: %s", raw)
	}
	if err := manager.HandleEvent(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	if lister.count() != 1 {
		t.Fatalf("repaired record was not reused: calls=%d", lister.count())
	}
}

func TestMarryRenderFailureReturnsCompleteText(t *testing.T) {
	sender := &captureSender{}
	renderer := &fakePluginRenderer{err: errors.New("render down"), text: "渲染服务不可用"}
	manager := newMarryManager(t, sender, logier.MarryOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 9, 0, 0, 0, time.Local) },
		Rand: func(int) int { return 0 },
	}, nil, renderer, storage.NewMemory(), &fakeMarryQuerier{members: standardMarryMembers()})
	if err := manager.HandleEvent(context.Background(), marryGroupEvent(10, 100, 20, "今日老婆")); err != nil {
		t.Fatal(err)
	}
	text := lastOutgoingText(sender.snapshot()[0])
	for _, want := range []string{"【今日老婆】", "成员：小满", "身份：QQ 10001", "日期：2026-11-16", "状态：今日新婚", "寄语：", "渲染服务不可用"} {
		if !strings.Contains(text, want) {
			t.Fatalf("fallback missing %q:\n%s", want, text)
		}
	}
}

func TestMarryConcurrentRequestsProduceOneRecord(t *testing.T) {
	lister := &fakeMarryQuerier{members: standardMarryMembers()}
	sender := &captureSender{}
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager := newMarryManager(t, sender, logier.MarryOptions{
		Now:  func() time.Time { return time.Date(2026, 11, 16, 9, 0, 0, 0, time.Local) },
		Rand: func(int) int { return 0 },
	}, nil, renderer, storage.NewMemory(), lister)

	const requests = 8
	var wg sync.WaitGroup
	errs := make(chan error, requests)
	for index := 0; index < requests; index++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- manager.HandleEvent(context.Background(), marryGroupEvent(10, 100, 20, "今日老婆"))
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if lister.count() != 1 {
		t.Fatalf("concurrent draws queried members %d times, want 1", lister.count())
	}
	outgoing := sender.snapshot()
	if len(outgoing) != requests {
		t.Fatalf("reply count = %d, want %d", len(outgoing), requests)
	}
	for _, reply := range outgoing {
		if len(reply.Message) != 2 || reply.Message[1].Type != "image" {
			t.Fatalf("concurrent reply = %+v", reply)
		}
	}
}
