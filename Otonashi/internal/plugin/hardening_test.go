package plugin

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type pluginLogRecord struct {
	msg   string
	attrs map[string]any
}

type pluginLogCapture struct {
	mu      sync.Mutex
	records []pluginLogRecord
}

func (l *pluginLogCapture) Enabled(context.Context, slog.Level) bool { return true }

func (l *pluginLogCapture) Handle(_ context.Context, r slog.Record) error {
	attrs := make(map[string]any)
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	l.mu.Lock()
	l.records = append(l.records, pluginLogRecord{msg: r.Message, attrs: attrs})
	l.mu.Unlock()
	return nil
}

func (l *pluginLogCapture) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *pluginLogCapture) WithGroup(string) slog.Handler      { return l }

func (l *pluginLogCapture) find(msg string) (pluginLogRecord, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, record := range l.records {
		if record.msg == msg {
			return record, true
		}
	}
	return pluginLogRecord{}, false
}

func waitForPluginLog(t *testing.T, logs *pluginLogCapture, msg string) pluginLogRecord {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if record, ok := logs.find(msg); ok {
			return record
		}
		if time.Now().After(deadline) {
			t.Fatalf("log %q was not recorded", msg)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func assertPanicAttrs(t *testing.T, record pluginLogRecord, wantPanic any) {
	t.Helper()
	stack, _ := record.attrs["stack"].(string)
	if !strings.Contains(stack, "goroutine ") {
		t.Fatalf("stack attr = %q, want a goroutine trace", stack)
	}
	if record.attrs["panic"] != wantPanic {
		t.Fatalf("panic attr = %v, want %v", record.attrs["panic"], wantPanic)
	}
}

// The descriptor/rules panic in prepare() must keep the historical error text
// and log the recovered value with its stack.
func TestRegistrationPanicLogsStack(t *testing.T) {
	logs := &pluginLogCapture{}
	manager := New(&fakeSender{}, slog.New(logs))
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "reg-panic", Version: "1"},
		rules:      func(sdk.Router) error { panic("registration boom") },
	}
	err := manager.Register(plugin)
	if err == nil || err.Error() != "plugin registration panicked" {
		t.Fatalf("Register() error = %v, want the unchanged panic text", err)
	}
	record, ok := logs.find("plugin registration panicked")
	if !ok {
		t.Fatal("registration panic was not logged")
	}
	assertPanicAttrs(t, record, "registration boom")
	if record.attrs["plugin"] != "reg-panic" {
		t.Fatalf("plugin attr = %v, want reg-panic", record.attrs["plugin"])
	}
}

func TestLifecyclePanicLogsStack(t *testing.T) {
	for _, phase := range []string{"start", "stop"} {
		t.Run(phase, func(t *testing.T) {
			logs := &pluginLogCapture{}
			manager := New(&fakeSender{}, slog.New(logs))
			plugin := &panicLifecyclePlugin{
				fakePlugin:   fakePlugin{descriptor: sdk.Descriptor{ID: "life-" + phase, Version: "1"}},
				panicOnStart: phase == "start",
				panicOnStop:  phase == "stop",
			}
			if err := manager.Register(plugin); err != nil {
				t.Fatal(err)
			}
			var err error
			if phase == "start" {
				err = manager.Start(context.Background())
			} else {
				if err := manager.Start(context.Background()); err != nil {
					t.Fatal(err)
				}
				stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				err = manager.Stop(stopCtx)
			}
			if err == nil || !strings.Contains(err.Error(), "plugin lifecycle panicked") {
				t.Fatalf("error = %v, want plugin lifecycle panicked", err)
			}
			record, ok := logs.find("plugin lifecycle panicked")
			if !ok {
				t.Fatal("lifecycle panic was not logged")
			}
			assertPanicAttrs(t, record, "private panic payload")
			if record.attrs["plugin"] != "life-"+phase || record.attrs["stage"] != phase {
				t.Fatalf("attrs = %v, want plugin life-%s stage %s", record.attrs, phase, phase)
			}
		})
	}
}

func TestAcceptPanicLogsStack(t *testing.T) {
	logs := &pluginLogCapture{}
	manager := New(&fakeSender{}, slog.New(logs))
	plugin := &acceptPlugin{
		fakePlugin: fakePlugin{descriptor: sdk.Descriptor{ID: "accept-panic", Version: "1"}},
		accept: func(context.Context, *sdk.Context) (sdk.AcceptDecision, error) {
			panic("accept boom")
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	err := manager.HandleEvent(context.Background(), queryTestEvent("hello"))
	if err == nil || !strings.Contains(err.Error(), "plugin accept panicked") {
		t.Fatalf("HandleEvent() error = %v, want plugin accept panicked", err)
	}
	record, ok := logs.find("plugin accept panicked")
	if !ok {
		t.Fatal("accept panic was not logged")
	}
	assertPanicAttrs(t, record, "accept boom")
	if record.attrs["plugin"] != "accept-panic" || record.attrs["stage"] != "accept" {
		t.Fatalf("attrs = %v, want plugin accept-panic stage accept", record.attrs)
	}
}

func TestHandlerPanicLogsStack(t *testing.T) {
	logs := &pluginLogCapture{}
	manager := New(&fakeSender{}, slog.New(logs))
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "handler-panic", Version: "1"},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "boom", Event: "message"}, func(context.Context, *sdk.Context) (sdk.Result, error) {
				panic("handler boom")
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	err := manager.HandleEvent(context.Background(), queryTestEvent("hello"))
	if err == nil || !strings.Contains(err.Error(), "plugin handler panicked") {
		t.Fatalf("HandleEvent() error = %v, want plugin handler panicked", err)
	}
	record, ok := logs.find("plugin handler panicked")
	if !ok {
		t.Fatal("handler panic was not logged")
	}
	assertPanicAttrs(t, record, "handler boom")
	if record.attrs["plugin"] != "handler-panic" || record.attrs["stage"] != "rule boom" {
		t.Fatalf("attrs = %v, want plugin handler-panic stage rule boom", record.attrs)
	}
}

func TestTaskPanicLogsStack(t *testing.T) {
	logs := &pluginLogCapture{}
	manager := New(&fakeSender{}, slog.New(logs))
	started := make(chan struct{})
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "task-panic", Version: "1"},
		rules: func(router sdk.Router) error {
			return router.Task(sdk.Task{ID: "boom-task"}, func(context.Context, *sdk.TaskContext) error {
				close(started)
				panic("task boom")
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("task did not start")
	}
	record := waitForPluginLog(t, logs, "plugin task panicked")
	assertPanicAttrs(t, record, "task boom")
	if record.attrs["plugin"] != "task-panic" || record.attrs["task"] != "boom-task" {
		t.Fatalf("attrs = %v, want plugin task-panic task boom-task", record.attrs)
	}
}

// ctxBlockingSender records the context the adapter receives and blocks until
// that context is canceled.
type ctxBlockingSender struct {
	gotCtx chan context.Context
}

func (s *ctxBlockingSender) SendMessage(ctx context.Context, _ message.Outgoing) (message.Result, error) {
	s.gotCtx <- ctx
	<-ctx.Done()
	return message.Result{}, ctx.Err()
}

func (s *ctxBlockingSender) DeleteMessage(context.Context, int64) error { return nil }

// ctxBlockingQuerier records the context GetLoginInfo receives and blocks
// until that context is canceled.
type ctxBlockingQuerier struct {
	gotCtx chan context.Context
}

func (q *ctxBlockingQuerier) GetLoginInfo(ctx context.Context) (sdk.LoginInfo, error) {
	q.gotCtx <- ctx
	<-ctx.Done()
	return sdk.LoginInfo{}, ctx.Err()
}

func (q *ctxBlockingQuerier) GetMessage(context.Context, int64) (sdk.MessageRecord, error) {
	return sdk.MessageRecord{}, nil
}

func (q *ctxBlockingQuerier) GetGroupMemberInfo(context.Context, int64, int64) (sdk.GroupMemberInfo, error) {
	return sdk.GroupMemberInfo{}, nil
}

// A plugin that hands context.Background() to Sender.SendMessage must still
// see the backend context canceled when Unload ends its generation.
func TestScopedSenderBindsContextToRunLifetime(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	blocker := &ctxBlockingSender{gotCtx: make(chan context.Context, 1)}
	manager := New(blocker, logger)
	var captured sdk.Sender
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "ctx-sender", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityMessages}},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
				captured = c.Sender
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
	if captured == nil {
		t.Fatal("handler did not capture the sender")
	}

	sendDone := make(chan error, 1)
	go func() {
		_, err := captured.SendMessage(context.Background(), sdk.Outgoing{
			MessageType: "private", UserID: 1001, Message: []sdk.Segment{sdk.Text("hi")},
		})
		sendDone <- err
	}()
	var backendCtx context.Context
	select {
	case backendCtx = <-blocker.gotCtx:
	case <-time.After(2 * time.Second):
		t.Fatal("sender backend was not called")
	}
	unloadCtx, cancelUnload := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelUnload()
	if err := manager.Unload(unloadCtx, "ctx-sender"); err != nil {
		t.Fatalf("Unload() error = %v", err)
	}
	select {
	case <-backendCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("backend context was not canceled by Unload")
	}
	select {
	case err := <-sendDone:
		if err == nil {
			t.Fatal("SendMessage() returned nil after Unload canceled the backend context")
		}
	case <-time.After(time.Second):
		t.Fatal("SendMessage did not return after Unload")
	}
}

// Same contract for Query: once Stop cancels the generation, the context
// handed to the backend must be canceled even if the plugin passed Background.
func TestScopedQuerierBindsContextToRunLifetime(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	blocker := &ctxBlockingQuerier{gotCtx: make(chan context.Context, 1)}
	manager := NewWithOptions(&fakeSender{}, logger, Options{Querier: blocker})
	var captured sdk.Querier
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "ctx-query", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityMessages}},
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
	startManager(t, manager)
	if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
		t.Fatal(err)
	}
	if captured == nil {
		t.Fatal("handler did not capture the querier")
	}

	queryDone := make(chan error, 1)
	go func() {
		_, err := captured.GetLoginInfo(context.Background())
		queryDone <- err
	}()
	var backendCtx context.Context
	select {
	case backendCtx = <-blocker.gotCtx:
	case <-time.After(2 * time.Second):
		t.Fatal("query backend was not called")
	}
	stopCtx, cancelStop := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelStop()
	if err := manager.Stop(stopCtx); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	select {
	case <-backendCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("backend context was not canceled by Stop")
	}
	select {
	case err := <-queryDone:
		if err == nil {
			t.Fatal("GetLoginInfo() returned nil after Stop canceled the backend context")
		}
	case <-time.After(time.Second):
		t.Fatal("GetLoginInfo did not return after Stop")
	}
}

// After an Unload with a long-lived context finishes, the stop warning
// AfterFunc must already be released (stopWarning cleared), and later expiry
// of that context must not emit a stop warning.
func TestUnloadReleasesStopWarningCallback(t *testing.T) {
	logs := &pluginLogCapture{}
	manager := New(&fakeSender{}, slog.New(logs))
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "warn-cleanup", Version: "1"},
		stopErr:    nil,
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	manager.mu.RLock()
	run := manager.plugins[0].run
	manager.mu.RUnlock()

	longCtx, cancelLong := context.WithTimeout(context.Background(), time.Hour)
	defer cancelLong()
	if err := manager.Unload(longCtx, "warn-cleanup"); err != nil {
		t.Fatalf("Unload() error = %v", err)
	}
	manager.mu.RLock()
	armed := run.warningArmed
	stopWarning := run.stopWarning
	manager.mu.RUnlock()
	if !armed {
		t.Fatal("stop warning was never armed")
	}
	if stopWarning != nil {
		t.Fatal("stopWarning AfterFunc is still registered after Unload completed")
	}
	cancelLong()
	time.Sleep(30 * time.Millisecond)
	if _, ok := logs.find("plugin stop timed out"); ok {
		t.Fatal("stop warning fired after Unload completed")
	}
}

// seedFlakyStore fails one Get to simulate a transient backend failure.
type seedFlakyStore struct {
	sdk.KVStore
	failNext atomic.Int32
}

func (s *seedFlakyStore) Get(ctx context.Context, key string) ([]byte, error) {
	if s.failNext.CompareAndSwap(1, 0) {
		return nil, io.ErrUnexpectedEOF
	}
	return s.KVStore.Get(ctx, key)
}

type seedFlakyProvider struct{ store *seedFlakyStore }

func (p seedFlakyProvider) Scope(string) sdk.KVStore { return p.store }

// A failed Seed must not latch seeded: the next call retries and loads the
// persisted baseline once.
func TestTriggerStatsSeedRetriesAfterTransientFailure(t *testing.T) {
	backend := storage.NewMemory()
	defer backend.Close()
	scoped := backend.Scope(TriggerStatsNamespace)
	existing, err := encodeTriggerBucket(map[string]uint64{"alpha|alpha.hit": 4, "beta|beta.accept": 6})
	if err != nil {
		t.Fatal(err)
	}
	if err := scoped.Set(context.Background(), "global:total", existing, 0); err != nil {
		t.Fatal(err)
	}
	flaky := &seedFlakyStore{KVStore: scoped}
	flaky.failNext.Store(1)
	stats := NewTriggerStats(TriggerStatsOptions{Store: seedFlakyProvider{store: flaky}, Logger: statsTestLogger()})

	if err := stats.Seed(context.Background()); err == nil {
		t.Fatal("first Seed() succeeded despite the backend failure")
	}
	if got := stats.Status().Triggered; got != 0 {
		t.Fatalf("triggered after failed seed = %d, want 0", got)
	}
	if err := stats.Seed(context.Background()); err != nil {
		t.Fatalf("second Seed() error = %v, want retry success", err)
	}
	summary := stats.Status()
	if summary.Triggered != 10 || summary.Plugins["alpha"] != 4 || summary.Plugins["beta"] != 6 {
		t.Fatalf("seeded summary = %+v, want 10 split 4/6", summary)
	}
	// A third call must be a no-op once seeded latched.
	if err := stats.Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := stats.Status().Triggered; got != 10 {
		t.Fatalf("triggered after third seed = %d, want 10", got)
	}
}
