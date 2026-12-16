package system_test

import (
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
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/system"
)

type captureSender struct {
	mu        sync.Mutex
	outgoing  []message.Outgoing
	deleted   []int64
	deleteErr error
}

func (s *captureSender) SendMessage(_ context.Context, outgoing message.Outgoing) (message.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outgoing = append(s.outgoing, outgoing)
	return message.Result{MessageID: 1}, nil
}

func (s *captureSender) DeleteMessage(_ context.Context, messageID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleted = append(s.deleted, messageID)
	return s.deleteErr
}

func (s *captureSender) snapshot() ([]message.Outgoing, []int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]message.Outgoing(nil), s.outgoing...), append([]int64(nil), s.deleted...)
}

func newSystemManager(t *testing.T, sender *captureSender, status system.StatusProvider) *pluginmanager.Manager {
	t.Helper()
	return newSystemManagerWithOptions(t, sender, system.Options{Status: status})
}

func newSystemManagerWithOptions(t *testing.T, sender *captureSender, options system.Options) *pluginmanager.Manager {
	t.Helper()
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{
		Policy: sdk.Policy{Masters: map[int64][]int64{10: {20}}},
	})
	if err := manager.Register(system.New(options)); err != nil {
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

func fixedStatus() system.RuntimeStatus {
	return system.RuntimeStatus{
		UptimeSeconds: 3725.75,
		OneBot: system.OneBotStatus{
			Connected: true, ConnectTotal: 3, DisconnectTotal: 1,
		},
		Dispatcher:     system.DispatcherStatus{DeliveredTotal: 42, DroppedTotal: 1, QueueDepth: 2},
		RunningPlugins: 5,
		Accounts: system.AccountStatusSummary{
			Total: 2, Online: 1,
			Items: []system.AccountStatus{
				{AccountID: 100001, Online: true},
				{AccountID: 100002, Online: false},
			},
		},
	}
}

func groupMessage(userID, groupID, messageID int64, segments ...message.Segment) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "group", SelfID: 10,
		UserID: userID, GroupID: groupID, MessageID: messageID, Message: segments,
	}
}

func privateMessage(userID, messageID int64, segments ...message.Segment) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "private", SelfID: 10,
		UserID: userID, MessageID: messageID, Message: segments,
	}
}

func text(value string) message.Segment {
	return message.Text(value)
}

func reply(id int64) message.Segment {
	return message.Reply(id)
}

func outgoingText(outgoing message.Outgoing) string {
	var builder strings.Builder
	for _, segment := range outgoing.Message {
		if segment.Type != "text" {
			continue
		}
		if value, ok := segment.Data["text"].(string); ok {
			builder.WriteString(value)
		}
	}
	return builder.String()
}

func TestRecallIsSilentForNonMastersAndWithoutQuotedTarget(t *testing.T) {
	sender := &captureSender{}
	manager := newSystemManager(t, sender, fixedStatus)

	// A normal group member sends "#撤回" with a quoted message. Legacy
	// recallReply.js returns false silently instead of answering "权限不足".
	if err := manager.HandleEvent(context.Background(), groupMessage(30, 100, 50, reply(111), text("#撤回"))); err != nil {
		t.Fatal(err)
	}
	outgoing, deleted := sender.snapshot()
	if len(deleted) != 0 || len(outgoing) != 0 {
		t.Fatalf("non-master recall produced deletes=%v outgoing=%v", deleted, outgoing)
	}

	// The master sends "#撤回" without quoting anything: the command itself
	// must not be deleted, because there is no verified target.
	if err := manager.HandleEvent(context.Background(), groupMessage(20, 100, 51, text("#撤回"))); err != nil {
		t.Fatal(err)
	}
	if _, deleted := sender.snapshot(); len(deleted) != 0 {
		t.Fatalf("lone #撤回 deleted %v, want no deletion", deleted)
	}
}

func TestRecallByMasterDeletesQuotedAndCommandMessages(t *testing.T) {
	sender := &captureSender{}
	manager := newSystemManager(t, sender, fixedStatus)

	if err := manager.HandleEvent(context.Background(), groupMessage(20, 100, 52, reply(222), text("#撤回"))); err != nil {
		t.Fatal(err)
	}
	outgoing, deleted := sender.snapshot()
	if len(outgoing) != 0 {
		t.Fatalf("recall replied with %v", outgoing)
	}
	if len(deleted) != 2 || deleted[0] != 222 || deleted[1] != 52 {
		t.Fatalf("deleted ids = %v, want [222 52]", deleted)
	}
}

func TestRecallAttemptsBothDeletesWhenTheAPIReportsAnError(t *testing.T) {
	want := errors.New("delete_msg failed")
	sender := &captureSender{deleteErr: want}
	manager := newSystemManager(t, sender, fixedStatus)

	err := manager.HandleEvent(context.Background(), groupMessage(20, 100, 53, reply(223), text("#撤回")))
	if !errors.Is(err, want) {
		t.Fatalf("HandleEvent() error = %v, want the adapter error", err)
	}
	if _, deleted := sender.snapshot(); len(deleted) != 2 || deleted[0] != 223 || deleted[1] != 53 {
		t.Fatalf("deleted ids = %v, want both attempts [223 53]", deleted)
	}
}

func TestStatusPanelForMasterExposesOnlyExpectedFields(t *testing.T) {
	sender := &captureSender{}
	manager := newSystemManager(t, sender, fixedStatus)

	if err := manager.HandleEvent(context.Background(), privateMessage(20, 60, text("#状态"))); err != nil {
		t.Fatal(err)
	}
	outgoing, _ := sender.snapshot()
	if len(outgoing) != 1 {
		t.Fatalf("outgoing = %+v", outgoing)
	}
	if outgoing[0].MessageType != "private" || outgoing[0].UserID != 20 {
		t.Fatalf("status target = %+v", outgoing[0])
	}
	panel := outgoingText(outgoing[0])
	for _, want := range []string{
		"—— Otonashi Status ——",
		"运行时长：1h2m5s",
		"Go 运行时：",
		"堆内存：HeapAlloc ",
		"OneBot：在线（连接 3 次 / 断开 1 次）",
		"账号：已配置 2 个 / 在线 1 个",
		"***0001：在线",
		"***0002：离线",
		"Dispatcher：delivered=42 dropped=1 queue_depth=2",
		"运行插件：5",
	} {
		if !strings.Contains(panel, want) {
			t.Fatalf("master panel missing %q:\n%s", want, panel)
		}
	}
}

func TestStatusReceiptForOthersHidesInternalMetrics(t *testing.T) {
	sender := &captureSender{}
	manager := newSystemManager(t, sender, fixedStatus)

	if err := manager.HandleEvent(context.Background(), groupMessage(30, 100, 61, text("#统计"))); err != nil {
		t.Fatal(err)
	}
	outgoing, _ := sender.snapshot()
	if len(outgoing) != 1 {
		t.Fatalf("outgoing = %+v", outgoing)
	}
	if outgoing[0].MessageType != "group" || outgoing[0].GroupID != 100 {
		t.Fatalf("receipt target = %+v", outgoing[0])
	}
	receipt := outgoingText(outgoing[0])
	if receipt != "Otonashi 在线；当前会话：群 100" {
		t.Fatalf("receipt = %q", receipt)
	}
	for _, forbidden := range []string{"Go 运行时", "HeapAlloc", "Dispatcher", "运行插件", "连接 "} {
		if strings.Contains(receipt, forbidden) {
			t.Fatalf("public receipt leaked %q:\n%s", forbidden, receipt)
		}
	}

	sender = &captureSender{}
	manager = newSystemManager(t, sender, fixedStatus)
	if err := manager.HandleEvent(context.Background(), privateMessage(31, 62, text("#状态"))); err != nil {
		t.Fatal(err)
	}
	outgoing, _ = sender.snapshot()
	if len(outgoing) != 1 || outgoingText(outgoing[0]) != "Otonashi 在线；当前会话：私聊 31" {
		t.Fatalf("private receipt = %+v", outgoing)
	}
}

func TestStatusPatternsAreExactCommands(t *testing.T) {
	sender := &captureSender{}
	manager := newSystemManager(t, sender, fixedStatus)

	for _, evt := range []*event.Event{
		groupMessage(30, 100, 70, text("状态")),
		groupMessage(30, 100, 71, text("#状态栏")),
		groupMessage(30, 100, 72, text("撤回吧")),
	} {
		if err := manager.HandleEvent(context.Background(), evt); err != nil {
			t.Fatal(err)
		}
	}
	if outgoing, deleted := sender.snapshot(); len(outgoing) != 0 || len(deleted) != 0 {
		t.Fatalf("non-commands produced outgoing=%v deleted=%v", outgoing, deleted)
	}
}

func TestControlLoginIsPrivateMasterOnlyAndGroupSafe(t *testing.T) {
	calls := 0
	link := "http://127.0.0.1:6060/?code=fresh-once"
	sender := &captureSender{}
	manager := newSystemManagerWithOptions(t, sender, system.Options{
		Status: fixedStatus,
		ControlLogin: func(context.Context) (string, time.Duration, error) {
			calls++
			return link, 3 * time.Minute, nil
		},
	})

	// A non-master gets no reply and never reaches the issuing callback.
	if err := manager.HandleEvent(context.Background(), privateMessage(30, 200, text("#音无登录"))); err != nil {
		t.Fatal(err)
	}
	if outgoing, _ := sender.snapshot(); len(outgoing) != 0 || calls != 0 {
		t.Fatalf("non-master login calls=%d outgoing=%+v", calls, outgoing)
	}

	// A group master receives only the private-chat hint, never the URL/code.
	if err := manager.HandleEvent(context.Background(), groupMessage(20, 100, 201, text("#控制台登录"))); err != nil {
		t.Fatal(err)
	}
	outgoing, _ := sender.snapshot()
	if calls != 0 || len(outgoing) != 1 {
		t.Fatalf("group login calls=%d outgoing=%+v", calls, outgoing)
	}
	hint := outgoingText(outgoing[0])
	if hint != "为保护登录安全，请私聊我发送「#音无登录」获取一次性直达链接。" {
		t.Fatalf("group hint = %q", hint)
	}
	if strings.Contains(hint, "http") || strings.Contains(hint, "code=") {
		t.Fatalf("group hint leaked a login URL: %q", hint)
	}

	// The master's private command receives the loopback URL and lifetime note.
	if err := manager.HandleEvent(context.Background(), privateMessage(20, 202, text("#音无登录"))); err != nil {
		t.Fatal(err)
	}
	outgoing, _ = sender.snapshot()
	if calls != 1 || len(outgoing) != 2 {
		t.Fatalf("private login calls=%d outgoing=%+v", calls, outgoing)
	}
	reply := outgoingText(outgoing[1])
	if !strings.Contains(reply, link) {
		t.Fatalf("private login missing link: %q", reply)
	}
	for _, want := range []string{"3 分钟内单次有效", "仅限本机浏览器打开", "手动输入 control.token"} {
		if !strings.Contains(reply, want) {
			t.Fatalf("private login missing %q: %q", want, reply)
		}
	}
	if outgoing[1].MessageType != "private" || outgoing[1].UserID != 20 {
		t.Fatalf("private login target = %+v", outgoing[1])
	}
}

func TestControlLoginUnavailableIsReadable(t *testing.T) {
	sender := &captureSender{}
	manager := newSystemManagerWithOptions(t, sender, system.Options{Status: fixedStatus})
	err := manager.HandleEvent(context.Background(), privateMessage(20, 210, text("#音无登录")))
	if err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("missing callback error = %v", err)
	}
	outgoing, _ := sender.snapshot()
	if len(outgoing) != 1 || !strings.Contains(outgoingText(outgoing[0]), "控制面未启用") {
		t.Fatalf("missing callback reply = %+v", outgoing)
	}

	calls := 0
	sender = &captureSender{}
	manager = newSystemManagerWithOptions(t, sender, system.Options{
		Status: fixedStatus,
		ControlLogin: func(context.Context) (string, time.Duration, error) {
			calls++
			return "", 0, errors.New("control plane is not running")
		},
	})
	if err := manager.HandleEvent(context.Background(), privateMessage(20, 211, text("#控制面登录"))); err == nil {
		t.Fatal("callback failure did not surface")
	}
	outgoing, _ = sender.snapshot()
	if calls != 1 || len(outgoing) != 1 || !strings.Contains(outgoingText(outgoing[0]), "控制面未启用或服务未运行") {
		t.Fatalf("callback failure calls=%d outgoing=%+v", calls, outgoing)
	}
}

type staticHelp struct {
	groups []system.HelpPlugin
	seen   []string
}

func (h *staticHelp) Plugins(accountID, groupID int64) []system.HelpPlugin {
	h.seen = append(h.seen, fmt.Sprintf("%d:%d", accountID, groupID))
	return h.groups
}

func TestHelpMenuIsGroupedAndHidesInvisiblePermissions(t *testing.T) {
	help := &staticHelp{groups: []system.HelpPlugin{
		{
			ID: "logier.sign", Description: "每日签到与打卡",
			Rules: []system.HelpRule{
				{ID: "logier.sign.daily", Trigger: `^#?(今日)?(签到|打卡)$`, Description: "每日签到"},
			},
		},
		{
			ID: "builtin.system", Description: "内置系统",
			Rules: []system.HelpRule{
				{ID: "builtin.system.recall", Trigger: `^#?撤回$`, Description: "撤回消息", Permission: sdk.PermissionMaster},
			},
		},
	}}
	sender := &captureSender{}
	manager := newSystemManagerWithOptions(t, sender, system.Options{Status: fixedStatus, Help: help})

	if err := manager.HandleEvent(context.Background(), groupMessage(30, 100, 80, text("#帮助"))); err != nil {
		t.Fatal(err)
	}
	outgoing, _ := sender.snapshot()
	if len(outgoing) != 1 {
		t.Fatalf("help outgoing = %+v", outgoing)
	}
	menu := outgoingText(outgoing[0])
	for _, want := range []string{"—— Otonashi 指令菜单 ——", "【logier.sign】每日签到与打卡", "每日签到"} {
		if !strings.Contains(menu, want) {
			t.Fatalf("menu missing %q:\n%s", want, menu)
		}
	}
	if strings.Contains(menu, "撤回消息") {
		t.Fatalf("non-master menu leaked a master-only rule:\n%s", menu)
	}

	sender = &captureSender{}
	manager = newSystemManagerWithOptions(t, sender, system.Options{Status: fixedStatus, Help: help})
	if err := manager.HandleEvent(context.Background(), privateMessage(20, 81, text("#菜单"))); err != nil {
		t.Fatal(err)
	}
	outgoing, _ = sender.snapshot()
	if len(outgoing) != 1 || !strings.Contains(outgoingText(outgoing[0]), "撤回消息") {
		t.Fatalf("master menu missing master-only rule: %+v", outgoing)
	}
}

func TestReloadConfigIsMasterOnlyAndReportsResult(t *testing.T) {
	calls := 0
	reload := func(context.Context) error {
		calls++
		return nil
	}
	sender := &captureSender{}
	manager := newSystemManagerWithOptions(t, sender, system.Options{Status: fixedStatus, Reload: reload})

	if err := manager.HandleEvent(context.Background(), groupMessage(30, 100, 90, text("#重载配置"))); err != nil {
		t.Fatal(err)
	}
	if outgoing, _ := sender.snapshot(); len(outgoing) != 0 || calls != 0 {
		t.Fatalf("non-master reload calls=%d outgoing=%+v", calls, outgoing)
	}

	if err := manager.HandleEvent(context.Background(), privateMessage(20, 91, text("#重载配置"))); err != nil {
		t.Fatal(err)
	}
	outgoing, _ := sender.snapshot()
	if calls != 1 || len(outgoing) != 1 || !strings.Contains(outgoingText(outgoing[0]), "插件配置已重载") {
		t.Fatalf("master reload calls=%d outgoing=%+v", calls, outgoing)
	}
}

func TestReloadConfigFailureIsReportedWithoutPanic(t *testing.T) {
	sender := &captureSender{}
	manager := newSystemManagerWithOptions(t, sender, system.Options{
		Status: fixedStatus,
		Reload: func(context.Context) error { return errors.New("decode config: bad yaml") },
	})
	err := manager.HandleEvent(context.Background(), privateMessage(20, 92, text("#重载配置")))
	if err == nil || !strings.Contains(err.Error(), "decode config") {
		t.Fatalf("HandleEvent() error = %v, want reload failure", err)
	}
	outgoing, _ := sender.snapshot()
	if len(outgoing) != 1 || !strings.Contains(outgoingText(outgoing[0]), "配置重载失败") {
		t.Fatalf("failure reply = %+v", outgoing)
	}
}
