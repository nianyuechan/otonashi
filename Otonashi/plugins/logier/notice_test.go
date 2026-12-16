package logier_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

type noticeQuerier struct {
	mu    sync.Mutex
	info  sdk.GroupMemberInfo
	err   error
	calls int
}

func (q *noticeQuerier) GetLoginInfo(context.Context) (sdk.LoginInfo, error) {
	return sdk.LoginInfo{}, nil
}

func (q *noticeQuerier) GetMessage(context.Context, int64) (sdk.MessageRecord, error) {
	return sdk.MessageRecord{}, nil
}

func (q *noticeQuerier) GetGroupMemberInfo(context.Context, int64, int64) (sdk.GroupMemberInfo, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.calls++
	if q.err != nil {
		return sdk.GroupMemberInfo{}, q.err
	}
	return q.info, nil
}

func (q *noticeQuerier) GetGroupMemberList(context.Context, int64) ([]sdk.GroupMemberInfo, error) {
	return nil, nil
}

func (q *noticeQuerier) count() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.calls
}

type noticeValue struct {
	data    []byte
	expires time.Time
}

// noticeStore is a TTL-aware in-memory KVStore. It records the last TTL so a
// test can prove the 30-second boundary, and can fail either storage operation.
type noticeStore struct {
	mu       sync.Mutex
	now      func() time.Time
	values   map[string]noticeValue
	lastTTL  time.Duration
	getErr   error
	setErr   error
	setCalls int
	// nxWins counts the SetNX calls that actually claimed the key; attempts are
	// counted by setCalls, so a concurrent burst can show 8 attempts and 1 win.
	nxWins int
}

func newNoticeStore() *noticeStore {
	return &noticeStore{now: time.Now, values: make(map[string]noticeValue)}
}

func (s *noticeStore) Scope(string) sdk.KVStore { return s }

func (s *noticeStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.getErr != nil {
		return nil, s.getErr
	}
	value, ok := s.values[key]
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	if !value.expires.IsZero() && !s.now().Before(value.expires) {
		delete(s.values, key)
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), value.data...), nil
}

func (s *noticeStore) Set(_ context.Context, key string, data []byte, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setCalls++
	s.lastTTL = ttl
	if s.setErr != nil {
		return s.setErr
	}
	value := noticeValue{data: append([]byte(nil), data...)}
	if ttl > 0 {
		value.expires = s.now().Add(ttl)
	}
	s.values[key] = value
	return nil
}

func (s *noticeStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, key)
	return nil
}

func (s *noticeStore) SetNX(_ context.Context, key string, data []byte, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setCalls++
	s.lastTTL = ttl
	if s.setErr != nil {
		return false, s.setErr
	}
	if value, ok := s.values[key]; ok && (value.expires.IsZero() || s.now().Before(value.expires)) {
		return false, nil
	}
	s.nxWins++
	value := noticeValue{data: append([]byte(nil), data...)}
	if ttl > 0 {
		value.expires = s.now().Add(ttl)
	}
	s.values[key] = value
	return true, nil
}

func (s *noticeStore) CompareAndSwap(_ context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setCalls++
	s.lastTTL = ttl
	if s.setErr != nil {
		return false, s.setErr
	}
	current, ok := s.values[key]
	live := ok && (current.expires.IsZero() || s.now().Before(current.expires))
	if expectedOld == nil {
		if live {
			return false, nil
		}
	} else if !live || !bytes.Equal(current.data, expectedOld) {
		return false, nil
	}
	value := noticeValue{data: append([]byte(nil), newValue...)}
	if ttl > 0 {
		value.expires = s.now().Add(ttl)
	}
	s.values[key] = value
	return true, nil
}

func (s *noticeStore) advance(delta time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.now = func() time.Time { return now.Add(delta) }
}

func newWelcomeManager(t *testing.T, sender *captureSender, store pluginmanager.StoreProvider, querier sdk.Querier, layers map[string]pluginconfig.Layers, opts logier.WelcomeOptions) (*pluginmanager.Manager, *pluginconfig.Registry) {
	t.Helper()
	if opts.Avatar == nil {
		// Keep the pre-existing cases offline: the production default downloads
		// the real qlogo avatar, while these tests pin the text-only fallback.
		opts.Avatar = func(context.Context, int64) ([]byte, error) {
			return nil, errors.New("welcome avatar disabled in test")
		}
	}
	if layers == nil {
		layers = map[string]pluginconfig.Layers{logier.WelcomePluginID: {}}
	}
	registry, err := pluginconfig.New(layers)
	if err != nil {
		t.Fatal(err)
	}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{
		Config: registry, Stores: store, Querier: querier,
	})
	if err := manager.Register(logier.NewWelcome(opts)); err != nil {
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

func newExitManager(t *testing.T, sender *captureSender, layers map[string]pluginconfig.Layers) *pluginmanager.Manager {
	t.Helper()
	if layers == nil {
		layers = map[string]pluginconfig.Layers{logier.ExitPluginID: {}}
	}
	registry, err := pluginconfig.New(layers)
	if err != nil {
		t.Fatal(err)
	}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{Config: registry})
	if err := manager.Register(logier.NewExit(logier.ExitOptions{})); err != nil {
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

func noticeEvent(selfID, groupID, userID int64, noticeType, subtype string) *event.Event {
	return &event.Event{
		PostType: "notice", NoticeType: noticeType, SubType: subtype,
		SelfID: selfID, GroupID: groupID, UserID: userID,
		Time: 1700000000,
	}
}

func outgoingText(outgoing message.Outgoing) string {
	var text strings.Builder
	for _, segment := range outgoing.Message {
		if segment.Type == "text" {
			value, _ := segment.Data["text"].(string)
			text.WriteString(value)
		}
	}
	return text.String()
}

func outgoingAt(outgoing message.Outgoing) string {
	for _, segment := range outgoing.Message {
		if segment.Type == "at" {
			value, _ := segment.Data["qq"].(string)
			return value
		}
	}
	return ""
}

func TestWelcomeUsesIdentityEventNameWithoutQuery(t *testing.T) {
	sender := &captureSender{}
	store := newNoticeStore()
	querier := &noticeQuerier{info: sdk.GroupMemberInfo{GroupID: 100, UserID: 20, Nickname: "不应查询"}}
	manager, _ := newWelcomeManager(t, sender, store, querier, nil, logier.WelcomeOptions{Random: func(int) int { return 0 }})

	evt := noticeEvent(10, 100, 20, "group_increase", "approve")
	evt.Sender = event.Sender{UserID: 20, Nickname: "活动昵称", Card: "群名片"}
	if err := manager.HandleEvent(context.Background(), evt); err != nil {
		t.Fatal(err)
	}
	if querier.count() != 0 {
		t.Fatalf("identity event name still queried the member: %d calls", querier.count())
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 {
		t.Fatalf("welcome sends = %d", len(outgoing))
	}
	if outgoing[0].MessageType != "group" || outgoing[0].GroupID != 100 {
		t.Fatalf("welcome target = %+v", outgoing[0])
	}
	if len(outgoing[0].Message) != 2 || outgoing[0].Message[0].Type != "at" || outgoing[0].Message[1].Type != "text" {
		t.Fatalf("welcome segments = %+v", outgoing[0].Message)
	}
	if outgoingAt(outgoing[0]) != "20" {
		t.Fatalf("welcome at = %q", outgoingAt(outgoing[0]))
	}
	if !strings.Contains(outgoingText(outgoing[0]), "活动昵称") {
		t.Fatalf("welcome text = %q", outgoingText(outgoing[0]))
	}
	for _, segment := range outgoing[0].Message {
		if segment.Type == "image" {
			t.Fatalf("welcome sent an image: %+v", segment)
		}
	}
}

func TestWelcomeQueriesMemberAndFallsBackToID(t *testing.T) {
	t.Run("query_success", func(t *testing.T) {
		sender := &captureSender{}
		store := newNoticeStore()
		querier := &noticeQuerier{info: sdk.GroupMemberInfo{GroupID: 100, UserID: 20, Nickname: "群成员昵称"}}
		manager, _ := newWelcomeManager(t, sender, store, querier, nil, logier.WelcomeOptions{Random: func(int) int { return 0 }})
		if err := manager.HandleEvent(context.Background(), noticeEvent(10, 100, 20, "group_increase", "approve")); err != nil {
			t.Fatal(err)
		}
		if querier.count() != 1 {
			t.Fatalf("member queries = %d", querier.count())
		}
		if outgoing := sender.snapshot(); len(outgoing) != 1 || !strings.Contains(outgoingText(outgoing[0]), "群成员昵称") {
			t.Fatalf("welcome did not use queried nickname: %+v", outgoing)
		}
	})

	t.Run("query_failure", func(t *testing.T) {
		sender := &captureSender{}
		store := newNoticeStore()
		querier := &noticeQuerier{err: errors.New("backend down")}
		manager, _ := newWelcomeManager(t, sender, store, querier, nil, logier.WelcomeOptions{Random: func(int) int { return 0 }})
		if err := manager.HandleEvent(context.Background(), noticeEvent(10, 100, 20, "group_increase", "approve")); err != nil {
			t.Fatal(err)
		}
		outgoing := sender.snapshot()
		if len(outgoing) != 1 || !strings.Contains(outgoingText(outgoing[0]), "20") {
			t.Fatalf("query failure did not fall back to the numeric id: %+v", outgoing)
		}
	})

	t.Run("identity_mismatch", func(t *testing.T) {
		sender := &captureSender{}
		store := newNoticeStore()
		querier := &noticeQuerier{info: sdk.GroupMemberInfo{GroupID: 100, UserID: 21, Nickname: "另一个成员"}}
		manager, _ := newWelcomeManager(t, sender, store, querier, nil, logier.WelcomeOptions{Random: func(int) int { return 0 }})
		if err := manager.HandleEvent(context.Background(), noticeEvent(10, 100, 20, "group_increase", "approve")); err != nil {
			t.Fatal(err)
		}
		outgoing := sender.snapshot()
		if len(outgoing) != 1 {
			t.Fatalf("welcome sends = %d", len(outgoing))
		}
		if strings.Contains(outgoingText(outgoing[0]), "另一个成员") || !strings.Contains(outgoingText(outgoing[0]), "20") {
			t.Fatalf("mismatched member name leaked: %q", outgoingText(outgoing[0]))
		}
	})
}

func TestWelcomeIgnoresSelfPrivateAndUnrelatedNotices(t *testing.T) {
	sender := &captureSender{}
	store := newNoticeStore()
	querier := &noticeQuerier{info: sdk.GroupMemberInfo{GroupID: 100, UserID: 20, Nickname: "群成员"}}
	manager, _ := newWelcomeManager(t, sender, store, querier, nil, logier.WelcomeOptions{Random: func(int) int { return 0 }})

	cases := []*event.Event{
		noticeEvent(10, 100, 10, "group_increase", "approve"),
		{PostType: "message", MessageType: "private", SelfID: 10, UserID: 20, MessageID: 1},
		noticeEvent(10, 100, 20, "notify", "poke"),
		noticeEvent(10, 0, 20, "group_increase", "approve"),
		noticeEvent(10, 100, 0, "group_increase", "approve"),
		noticeEvent(0, 100, 20, "group_increase", "approve"),
	}
	for index, evt := range cases {
		if err := manager.HandleEvent(context.Background(), evt); err != nil {
			t.Fatalf("case %d error = %v", index, err)
		}
	}
	if len(sender.snapshot()) != 0 || querier.count() != 0 || store.setCalls != 0 {
		t.Fatalf("ignored notices sent=%d queries=%d writes=%d", len(sender.snapshot()), querier.count(), store.setCalls)
	}
}

func TestWelcomeCooldownTTLAndAccountGroupIsolation(t *testing.T) {
	sender := &captureSender{}
	store := newNoticeStore()
	querier := &noticeQuerier{info: sdk.GroupMemberInfo{GroupID: 100, UserID: 20, Nickname: "群成员"}}
	manager, _ := newWelcomeManager(t, sender, store, querier, nil, logier.WelcomeOptions{Random: func(int) int { return 0 }})

	send := func(selfID, groupID int64) {
		t.Helper()
		if err := manager.HandleEvent(context.Background(), noticeEvent(selfID, groupID, 20, "group_increase", "approve")); err != nil {
			t.Fatal(err)
		}
	}

	send(10, 100)
	if len(sender.snapshot()) != 1 {
		t.Fatalf("first welcome sends = %d", len(sender.snapshot()))
	}
	if store.lastTTL != 30*time.Second {
		t.Fatalf("cooldown ttl = %v", store.lastTTL)
	}

	send(10, 100)
	if len(sender.snapshot()) != 1 {
		t.Fatalf("second welcome within the cooldown sent: %d", len(sender.snapshot()))
	}

	store.advance(29 * time.Second)
	send(10, 100)
	if len(sender.snapshot()) != 1 {
		t.Fatalf("welcome sent before the 30-second boundary")
	}

	store.advance(time.Second)
	send(10, 100)
	if len(sender.snapshot()) != 2 {
		t.Fatalf("welcome did not send at the expiry boundary: %d", len(sender.snapshot()))
	}

	send(10, 101)
	send(11, 100)
	if got := len(sender.snapshot()); got != 4 {
		t.Fatalf("account/group isolation sends = %d", got)
	}
}

func TestWelcomeConcurrentSameGroupOnlyOneSend(t *testing.T) {
	sender := &captureSender{}
	store := newNoticeStore()
	querier := &noticeQuerier{info: sdk.GroupMemberInfo{GroupID: 100, UserID: 20, Nickname: "群成员"}}
	manager, _ := newWelcomeManager(t, sender, store, querier, nil, logier.WelcomeOptions{Random: func(int) int { return 0 }})

	const workers = 8
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		go func() {
			errs <- manager.HandleEvent(context.Background(), noticeEvent(10, 100, 20, "group_increase", "approve"))
		}()
	}
	for i := 0; i < workers; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent welcome error = %v", err)
		}
	}
	if got := len(sender.snapshot()); got != 1 {
		t.Fatalf("concurrent welcomes = %d", got)
	}
	if got := querier.count(); got != 1 {
		t.Fatalf("concurrent member queries = %d", got)
	}
	if store.nxWins != 1 {
		t.Fatalf("concurrent cooldown claims = %d, want exactly one winner", store.nxWins)
	}
}

func TestWelcomeStorageAndSendFailures(t *testing.T) {
	t.Run("unavailable", func(t *testing.T) {
		// The cooldown is one conditional write now, so an unavailable store
		// surfaces on that write; the classification must stay distinct from an
		// ordinary write error.
		sender := &captureSender{}
		store := newNoticeStore()
		store.setErr = fmt.Errorf("kv unavailable: %w", sdk.ErrStoreUnavailable)
		querier := &noticeQuerier{info: sdk.GroupMemberInfo{GroupID: 100, UserID: 20, Nickname: "群成员"}}
		manager, _ := newWelcomeManager(t, sender, store, querier, nil, logier.WelcomeOptions{Random: func(int) int { return 0 }})
		err := manager.HandleEvent(context.Background(), noticeEvent(10, 100, 20, "group_increase", "approve"))
		if err == nil || !strings.Contains(err.Error(), "cooldown unavailable") {
			t.Fatalf("unavailable store error = %v", err)
		}
		if len(sender.snapshot()) != 0 || querier.count() != 0 {
			t.Fatalf("unavailable store sent or queried")
		}
	})

	t.Run("write_failure", func(t *testing.T) {
		sender := &captureSender{}
		store := newNoticeStore()
		store.setErr = errors.New("kv write refused")
		querier := &noticeQuerier{info: sdk.GroupMemberInfo{GroupID: 100, UserID: 20, Nickname: "群成员"}}
		manager, _ := newWelcomeManager(t, sender, store, querier, nil, logier.WelcomeOptions{Random: func(int) int { return 0 }})
		err := manager.HandleEvent(context.Background(), noticeEvent(10, 100, 20, "group_increase", "approve"))
		if err == nil || !strings.Contains(err.Error(), "write cooldown") {
			t.Fatalf("write failure error = %v", err)
		}
		if len(sender.snapshot()) != 0 || querier.count() != 0 {
			t.Fatalf("write failure sent or queried")
		}
	})

	t.Run("send_failure_consumes_cooldown", func(t *testing.T) {
		sender := &captureSender{}
		store := newNoticeStore()
		querier := &noticeQuerier{info: sdk.GroupMemberInfo{GroupID: 100, UserID: 20, Nickname: "群成员"}}
		manager, _ := newWelcomeManager(t, sender, store, querier, nil, logier.WelcomeOptions{Random: func(int) int { return 0 }})
		sender.setError(errors.New("onebot send failed"))
		err := manager.HandleEvent(context.Background(), noticeEvent(10, 100, 20, "group_increase", "approve"))
		if err == nil || !strings.Contains(err.Error(), "send notice") {
			t.Fatalf("send failure error = %v", err)
		}
		if len(sender.snapshot()) != 1 || store.setCalls != 1 {
			t.Fatalf("send attempt=%d cooldown writes=%d", len(sender.snapshot()), store.setCalls)
		}

		sender.setError(nil)
		if err := manager.HandleEvent(context.Background(), noticeEvent(10, 100, 20, "group_increase", "approve")); err != nil {
			t.Fatal(err)
		}
		if len(sender.snapshot()) != 1 {
			t.Fatalf("failed send did not consume the cooldown: %d attempts", len(sender.snapshot()))
		}

		store.advance(31 * time.Second)
		if err := manager.HandleEvent(context.Background(), noticeEvent(10, 100, 20, "group_increase", "approve")); err != nil {
			t.Fatal(err)
		}
		if len(sender.snapshot()) != 2 {
			t.Fatalf("welcome did not resume after the cooldown: %d attempts", len(sender.snapshot()))
		}
	})

	t.Run("missing_store", func(t *testing.T) {
		sender := &captureSender{}
		querier := &noticeQuerier{info: sdk.GroupMemberInfo{GroupID: 100, UserID: 20, Nickname: "群成员"}}
		manager, _ := newWelcomeManager(t, sender, nil, querier, nil, logier.WelcomeOptions{Random: func(int) int { return 0 }})
		err := manager.HandleEvent(context.Background(), noticeEvent(10, 100, 20, "group_increase", "approve"))
		if err == nil || !strings.Contains(err.Error(), "cooldown unavailable") {
			t.Fatalf("missing store error = %v", err)
		}
		if len(sender.snapshot()) != 0 {
			t.Fatalf("missing store sent a welcome")
		}
	})
}

func TestWelcomeLayeredEnabledSwitch(t *testing.T) {
	sender := &captureSender{}
	store := newNoticeStore()
	querier := &noticeQuerier{info: sdk.GroupMemberInfo{GroupID: 100, UserID: 20, Nickname: "群成员"}}
	layers := map[string]pluginconfig.Layers{
		logier.WelcomePluginID: {
			Defaults: map[string]any{"enabled": true},
			Groups: map[string]map[string]any{
				"100": {"enabled": false},
			},
		},
	}
	manager, registry := newWelcomeManager(t, sender, store, querier, layers, logier.WelcomeOptions{Random: func(int) int { return 0 }})

	if err := manager.HandleEvent(context.Background(), noticeEvent(10, 100, 20, "group_increase", "approve")); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 0 {
		t.Fatalf("group-disabled welcome sent")
	}
	if err := manager.HandleEvent(context.Background(), noticeEvent(10, 101, 20, "group_increase", "approve")); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 1 {
		t.Fatalf("other group did not send")
	}

	if err := registry.Replace(map[string]pluginconfig.Layers{
		logier.WelcomePluginID: {Defaults: map[string]any{"enabled": false}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.HandleEvent(context.Background(), noticeEvent(10, 102, 20, "group_increase", "approve")); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 1 {
		t.Fatalf("global disable did not take effect on the next event")
	}
}

func TestExitTextIdentitySubtypeAndNoCooldown(t *testing.T) {
	sender := &captureSender{}
	manager := newExitManager(t, sender, nil)

	send := func(evt *event.Event) {
		t.Helper()
		if err := manager.HandleEvent(context.Background(), evt); err != nil {
			t.Fatal(err)
		}
	}

	evt := noticeEvent(10, 100, 20, "group_decrease", "leave")
	evt.Sender = event.Sender{UserID: 20, CardOld: "旧名片", Nickname: "昵称", Card: "名片"}
	send(evt)
	outgoing := sender.snapshot()
	if len(outgoing) != 1 {
		t.Fatalf("exit sends = %d", len(outgoing))
	}
	if outgoing[0].MessageType != "group" || outgoing[0].GroupID != 100 {
		t.Fatalf("exit target = %+v", outgoing[0])
	}
	if len(outgoing[0].Message) != 1 || outgoing[0].Message[0].Type != "text" {
		t.Fatalf("exit segments = %+v", outgoing[0].Message)
	}
	if got := outgoingText(outgoing[0]); got != "旧名片(20) 永久的离开了我们" {
		t.Fatalf("exit text = %q", got)
	}

	// Repeated exits are not suppressed; there is no cooldown.
	send(noticeEvent(10, 100, 30, "group_decrease", "kick"))
	got := sender.snapshot()
	if len(got) != 2 || outgoingText(got[1]) != "30 永久的离开了我们" {
		t.Fatalf("minimal/kick exit = %+v", got)
	}
	for _, segment := range got[1].Message {
		if segment.Type == "image" {
			t.Fatalf("exit sent an image")
		}
	}

	// A mismatched sender identity must not lend its name to another member.
	evt = noticeEvent(10, 100, 31, "group_decrease", "leave")
	evt.Sender = event.Sender{UserID: 32, Nickname: "别人的名字"}
	send(evt)
	got = sender.snapshot()
	if outgoingText(got[2]) != "31 永久的离开了我们" {
		t.Fatalf("mismatched exit name = %q", outgoingText(got[2]))
	}
}

func TestExitIgnoresSelfPrivateAndUnrelatedNotices(t *testing.T) {
	sender := &captureSender{}
	manager := newExitManager(t, sender, nil)
	for _, evt := range []*event.Event{
		noticeEvent(10, 100, 10, "group_decrease", "leave"),
		{PostType: "message", MessageType: "group", SelfID: 10, GroupID: 100, UserID: 20, MessageID: 1},
		noticeEvent(10, 0, 20, "group_decrease", "leave"),
		noticeEvent(10, 100, 20, "group_increase", "approve"),
	} {
		if err := manager.HandleEvent(context.Background(), evt); err != nil {
			t.Fatal(err)
		}
	}
	if len(sender.snapshot()) != 0 {
		t.Fatalf("ignored exit notice sent %d messages", len(sender.snapshot()))
	}
}

func TestExitDisabled(t *testing.T) {
	sender := &captureSender{}
	manager := newExitManager(t, sender, map[string]pluginconfig.Layers{
		logier.ExitPluginID: {Defaults: map[string]any{"enabled": false}},
	})
	if err := manager.HandleEvent(context.Background(), noticeEvent(10, 100, 20, "group_decrease", "leave")); err != nil {
		t.Fatal(err)
	}
	if len(sender.snapshot()) != 0 {
		t.Fatalf("disabled exit sent")
	}
}
