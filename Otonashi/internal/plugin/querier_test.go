package plugin

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type fakeQuerier struct {
	record  sdk.MessageRecord
	member  sdk.GroupMemberInfo
	login   sdk.LoginInfo
	queried []string
}

func (f *fakeQuerier) GetLoginInfo(context.Context) (sdk.LoginInfo, error) {
	f.queried = append(f.queried, "login")
	return f.login, nil
}

func (f *fakeQuerier) GetMessage(_ context.Context, messageID int64) (sdk.MessageRecord, error) {
	f.queried = append(f.queried, "message")
	record := f.record
	record.MessageID = messageID
	return record, nil
}

func (f *fakeQuerier) GetGroupMemberInfo(context.Context, int64, int64) (sdk.GroupMemberInfo, error) {
	f.queried = append(f.queried, "member")
	return f.member, nil
}

// fakeMemberLister is the optional extension: it embeds the original three
// methods and adds get_group_member_list.
type fakeMemberLister struct {
	fakeQuerier
	members []sdk.GroupMemberInfo
	calls   int
	listErr error
}

func (f *fakeMemberLister) GetGroupMemberList(context.Context, int64) ([]sdk.GroupMemberInfo, error) {
	f.calls++
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.members, nil
}

func queryTestManager(t *testing.T, backend sdk.Querier) *Manager {
	t.Helper()
	return NewWithOptions(&fakeSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{Querier: backend})
}

func queryTestEvent(text string) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "private", UserID: 42,
		Message: []message.Segment{message.Text(text)},
	}
}

// 能力门控、后端缺失与代次失效必须返回三个可区分的哨兵错误。
func TestScopedQuerierEnforcesCapabilityAvailabilityAndGeneration(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("missing capability", func(t *testing.T) {
		manager := NewWithOptions(&fakeSender{}, logger, Options{Querier: &fakeQuerier{}})
		var handlerErr error
		plugin := &fakePlugin{
			descriptor: sdk.Descriptor{ID: "no-capability", Version: "1"},
			rules: func(router sdk.Router) error {
				return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
					_, handlerErr = c.Query.GetLoginInfo(context.Background())
					return sdk.Stop, nil
				})
			},
		}
		if err := manager.Register(plugin); err != nil {
			t.Fatal(err)
		}
		startManager(t, manager)
		if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(handlerErr, sdk.ErrCapabilityRequired) {
			t.Fatalf("error = %v, want ErrCapabilityRequired", handlerErr)
		}
	})

	t.Run("no backend", func(t *testing.T) {
		manager := queryTestManager(t, nil)
		var handlerErr error
		plugin := &fakePlugin{
			descriptor: sdk.Descriptor{ID: "no-backend", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityMessages}},
			rules: func(router sdk.Router) error {
				return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
					_, handlerErr = c.Query.GetLoginInfo(context.Background())
					return sdk.Stop, nil
				})
			},
		}
		if err := manager.Register(plugin); err != nil {
			t.Fatal(err)
		}
		startManager(t, manager)
		if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(handlerErr, sdk.ErrQueryUnavailable) {
			t.Fatalf("error = %v, want ErrQueryUnavailable", handlerErr)
		}
	})

	t.Run("stopped generation", func(t *testing.T) {
		manager := queryTestManager(t, &fakeQuerier{})
		var captured sdk.Querier
		plugin := &fakePlugin{
			descriptor: sdk.Descriptor{ID: "stopped", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityMessages}},
			rules: func(router sdk.Router) error {
				return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
					captured = c.Query
					return sdk.Stop, nil
				})
			},
		}
		if err := manager.Register(plugin); err != nil {
			t.Fatal(err)
		}
		if err := manager.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
			t.Fatal(err)
		}
		if captured == nil {
			t.Fatal("handler did not capture Context.Query")
		}
		stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Stop(stopCtx); err != nil {
			t.Fatal(err)
		}
		if _, err := captured.GetLoginInfo(context.Background()); !errors.Is(err, sdk.ErrNotRunning) {
			t.Fatalf("query after stop error = %v, want ErrNotRunning", err)
		}
	})
}

// GetMessage 返回的消息段必须是深拷贝：插件改写 Data 不能污染后端记录，
// 也不能影响下一次查询。
func TestScopedQuerierDeepCopiesMessageSegmentsWithNegativeID(t *testing.T) {
	backend := &fakeQuerier{record: sdk.MessageRecord{
		MessageType: "group", GroupID: 20001, UserID: 10001,
		Message: []sdk.Segment{{Type: "text", Data: map[string]any{"text": "original", "nested": map[string]any{"k": "v"}}}},
	}}
	manager := queryTestManager(t, backend)
	var first, second string
	var nested string
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "copy-check", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityMessages}},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
				record1, err := c.Query.GetMessage(ctx, -7)
				if err != nil {
					return sdk.Stop, err
				}
				first = record1.Message[0].Data["text"].(string)
				record1.Message[0].Data["text"] = "mutated"
				record1.Message[0].Data["nested"].(map[string]any)["k"] = "mutated"
				record2, err := c.Query.GetMessage(ctx, -7)
				if err != nil {
					return sdk.Stop, err
				}
				second = record2.Message[0].Data["text"].(string)
				nested = record2.Message[0].Data["nested"].(map[string]any)["k"].(string)
				return sdk.Stop, nil
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
		t.Fatal(err)
	}
	if first != "original" || second != "original" || nested != "v" {
		t.Fatalf("segment copies = first %q second %q nested %q", first, second, nested)
	}
	if backend.record.Message[0].Data["text"] != "original" {
		t.Fatalf("backend record was mutated: %v", backend.record.Message[0].Data)
	}
}

// TaskContext.Query 与 Context.Query 使用同一代次/能力门控，并且任务默认
// 就能拿到非 nil 查询器。
func TestTaskContextQueryIsScopedAndAvailable(t *testing.T) {
	backend := &fakeQuerier{login: sdk.LoginInfo{UserID: 10000, Nickname: "Otonashi"}}
	manager := queryTestManager(t, backend)
	result := make(chan sdk.LoginInfo, 1)
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "task-query", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityMessages}},
		rules: func(router sdk.Router) error {
			return router.Task(sdk.Task{ID: "once"}, func(ctx context.Context, task *sdk.TaskContext) error {
				info, err := task.Query.GetLoginInfo(ctx)
				if err != nil {
					return err
				}
				result <- info
				return nil
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Stop(stopCtx); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
	}()
	select {
	case info := <-result:
		if info.UserID != 10000 || info.Nickname != "Otonashi" {
			t.Fatalf("task query info = %+v", info)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("task did not run its query")
	}
}

// 可选接口必须通过公开 SDK 类型断言使用；只实现原三个方法的后端仍兼容，
// 调用成员列表时返回 ErrQueryUnavailable，而不是让接口断言失败或 panic。
func TestScopedQuerierGroupMemberListRequiresOptionalBackend(t *testing.T) {
	manager := queryTestManager(t, &fakeQuerier{})
	var asserted bool
	var listErr error
	var members []sdk.GroupMemberInfo
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "optional-lister", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityMessages}},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
				lister, ok := c.Query.(sdk.GroupMemberLister)
				asserted = ok
				if ok {
					members, listErr = lister.GetGroupMemberList(context.Background(), 20001)
				}
				return sdk.Stop, nil
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
		t.Fatal(err)
	}
	if !asserted {
		t.Fatal("c.Query did not expose sdk.GroupMemberLister")
	}
	if !errors.Is(listErr, sdk.ErrQueryUnavailable) {
		t.Fatalf("error = %v, want ErrQueryUnavailable", listErr)
	}
	if members != nil {
		t.Fatalf("members = %+v, want nil on unavailable backend", members)
	}
}

// 门控顺序与参数校验：代次 → messages 能力 → 后端可用性，之后才做本地参数
// 校验；非法群号不得打到后端。
func TestScopedQuerierGroupMemberListGatingAndArguments(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	callList := func(t *testing.T, manager *Manager, plugin *fakePlugin, groupID int64) ([]sdk.GroupMemberInfo, error) {
		t.Helper()
		var members []sdk.GroupMemberInfo
		var callErr error
		plugin.rules = func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
				lister, ok := c.Query.(sdk.GroupMemberLister)
				if !ok {
					t.Fatal("c.Query did not expose sdk.GroupMemberLister")
				}
				members, callErr = lister.GetGroupMemberList(context.Background(), groupID)
				return sdk.Stop, nil
			})
		}
		if err := manager.Register(plugin); err != nil {
			t.Fatal(err)
		}
		startManager(t, manager)
		if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
			t.Fatal(err)
		}
		return members, callErr
	}

	t.Run("missing capability", func(t *testing.T) {
		manager := NewWithOptions(&fakeSender{}, logger, Options{Querier: &fakeMemberLister{}})
		_, err := callList(t, manager, &fakePlugin{
			descriptor: sdk.Descriptor{ID: "list-no-capability", Version: "1"},
		}, 20001)
		if !errors.Is(err, sdk.ErrCapabilityRequired) {
			t.Fatalf("error = %v, want ErrCapabilityRequired", err)
		}
	})

	t.Run("no backend", func(t *testing.T) {
		manager := queryTestManager(t, nil)
		_, err := callList(t, manager, &fakePlugin{
			descriptor: sdk.Descriptor{ID: "list-no-backend", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityMessages}},
		}, 20001)
		if !errors.Is(err, sdk.ErrQueryUnavailable) {
			t.Fatalf("error = %v, want ErrQueryUnavailable", err)
		}
	})

	t.Run("invalid group id", func(t *testing.T) {
		backend := &fakeMemberLister{members: []sdk.GroupMemberInfo{{UserID: 10001}}}
		manager := queryTestManager(t, backend)
		_, err := callList(t, manager, &fakePlugin{
			descriptor: sdk.Descriptor{ID: "list-invalid", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityMessages}},
		}, 0)
		if err == nil || !strings.Contains(err.Error(), "positive group_id") {
			t.Fatalf("error = %v, want positive group_id rejection", err)
		}
		if backend.calls != 0 {
			t.Fatalf("backend received %d calls for an invalid group id", backend.calls)
		}
	})

	t.Run("stopped generation", func(t *testing.T) {
		manager := queryTestManager(t, &fakeMemberLister{})
		var captured sdk.Querier
		plugin := &fakePlugin{
			descriptor: sdk.Descriptor{ID: "list-stopped", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityMessages}},
			rules: func(router sdk.Router) error {
				return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
					captured = c.Query
					return sdk.Stop, nil
				})
			},
		}
		if err := manager.Register(plugin); err != nil {
			t.Fatal(err)
		}
		if err := manager.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
			t.Fatal(err)
		}
		stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Stop(stopCtx); err != nil {
			t.Fatal(err)
		}
		lister := captured.(sdk.GroupMemberLister)
		if _, err := lister.GetGroupMemberList(context.Background(), 20001); !errors.Is(err, sdk.ErrNotRunning) {
			t.Fatalf("error = %v, want ErrNotRunning", err)
		}
	})
}

// 返回的切片必须是副本：插件改写元素或重排不能污染后端快照，也不能影响
// 下一次调用。
func TestScopedQuerierGroupMemberListCopiesSlice(t *testing.T) {
	backend := &fakeMemberLister{members: []sdk.GroupMemberInfo{
		{GroupID: 20001, UserID: 10001, Nickname: "first", Card: "A", Role: "owner"},
		{GroupID: 20001, UserID: 10002, Nickname: "second", Card: "B", Role: "member"},
	}}
	manager := queryTestManager(t, backend)
	var before, after []string
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "list-copy", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityMessages}},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
				lister := c.Query.(sdk.GroupMemberLister)
				first, err := lister.GetGroupMemberList(ctx, 20001)
				if err != nil {
					return sdk.Stop, err
				}
				for _, member := range first {
					before = append(before, member.Nickname)
				}
				first[0].Nickname = "mutated"
				first[1].Card = "mutated"
				first[0], first[1] = first[1], first[0]
				second, err := lister.GetGroupMemberList(ctx, 20001)
				if err != nil {
					return sdk.Stop, err
				}
				for _, member := range second {
					after = append(after, member.Nickname)
				}
				return sdk.Stop, nil
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
		t.Fatal(err)
	}
	if strings.Join(before, ",") != "first,second" || strings.Join(after, ",") != "first,second" {
		t.Fatalf("member names before=%v after=%v", before, after)
	}
	if backend.members[0].Nickname != "first" || backend.members[1].Card != "B" {
		t.Fatalf("backend snapshot was mutated: %+v", backend.members)
	}
}

// TaskContext.Query 同样暴露可选成员列表，并走同一套门控。
func TestTaskContextGroupMemberList(t *testing.T) {
	backend := &fakeMemberLister{members: []sdk.GroupMemberInfo{
		{GroupID: 20001, UserID: 10001, Nickname: "task-member"},
	}}
	manager := queryTestManager(t, backend)
	result := make(chan []sdk.GroupMemberInfo, 1)
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "task-list", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityMessages}},
		rules: func(router sdk.Router) error {
			return router.Task(sdk.Task{ID: "once"}, func(ctx context.Context, task *sdk.TaskContext) error {
				lister, ok := task.Query.(sdk.GroupMemberLister)
				if !ok {
					return errors.New("task.Query did not expose sdk.GroupMemberLister")
				}
				members, err := lister.GetGroupMemberList(ctx, 20001)
				if err != nil {
					return err
				}
				result <- members
				return nil
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Stop(stopCtx); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
	}()
	select {
	case members := <-result:
		if len(members) != 1 || members[0].Nickname != "task-member" {
			t.Fatalf("task member list = %+v", members)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("task did not run its member list query")
	}
}

// groupInfoQuerierFake adds the optional group-info extension on top of the
// three original methods.
type groupInfoQuerierFake struct {
	fakeQuerier
	info  sdk.GroupInfo
	calls int
}

func (f *groupInfoQuerierFake) GetGroupInfo(_ context.Context, groupID int64) (sdk.GroupInfo, error) {
	f.calls++
	info := f.info
	info.GroupID = groupID
	return info, nil
}

// TestScopedQuerierGroupInfoRequiresOptionalBackend: the facade always exposes
// sdk.GroupInfoQuerier, and a backend with only the three original methods
// answers ErrQueryUnavailable instead of failing the assertion (ADR 0031).
func TestScopedQuerierGroupInfoRequiresOptionalBackend(t *testing.T) {
	manager := queryTestManager(t, &fakeQuerier{})
	var asserted bool
	var callErr error
	var info sdk.GroupInfo
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "optional-group-info", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityMessages}},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
				querier, ok := c.Query.(sdk.GroupInfoQuerier)
				asserted = ok
				if ok {
					info, callErr = querier.GetGroupInfo(context.Background(), 20001)
				}
				return sdk.Stop, nil
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
		t.Fatal(err)
	}
	if !asserted {
		t.Fatal("c.Query did not expose sdk.GroupInfoQuerier")
	}
	if !errors.Is(callErr, sdk.ErrQueryUnavailable) {
		t.Fatalf("error = %v, want ErrQueryUnavailable", callErr)
	}
	if info.GroupID != 0 {
		t.Fatalf("info = %+v, want the zero value", info)
	}
}

// TestScopedQuerierGroupInfoForwardsAndValidates proves the extension is
// forwarded to the backend and that a non-positive id never reaches it.
func TestScopedQuerierGroupInfoForwardsAndValidates(t *testing.T) {
	backend := &groupInfoQuerierFake{info: sdk.GroupInfo{GroupName: "观测站", MemberCount: 7}}
	manager := queryTestManager(t, backend)
	var got sdk.GroupInfo
	var zeroErr error
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "group-info-forward", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityMessages}},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
				querier := c.Query.(sdk.GroupInfoQuerier)
				info, err := querier.GetGroupInfo(context.Background(), 20001)
				if err != nil {
					return sdk.Stop, err
				}
				got = info
				_, zeroErr = querier.GetGroupInfo(context.Background(), 0)
				return sdk.Stop, nil
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
		t.Fatal(err)
	}
	if got.GroupID != 20001 || got.GroupName != "观测站" || got.MemberCount != 7 {
		t.Fatalf("info = %+v", got)
	}
	if zeroErr == nil {
		t.Fatal("a zero group id was accepted")
	}
	if backend.calls != 1 {
		t.Fatalf("backend calls = %d, want 1", backend.calls)
	}
}
