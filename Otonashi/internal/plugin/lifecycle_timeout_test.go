package plugin

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type lockedLogBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (b *lockedLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *lockedLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func TestStopHookTimeoutWarnsWithoutHoldingManagerLock(t *testing.T) {
	var logs lockedLogBuffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	manager := NewWithOptions(&fakeSender{}, logger, Options{StopTimeout: 20 * time.Millisecond})

	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce, releaseOnce sync.Once
	var stopCalls atomic.Int32
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(func() { releaseFn(); _ = manager.Stop(context.Background()) })

	p := &callbackPlugin{
		fakePlugin: fakePlugin{descriptor: sdk.Descriptor{ID: "slow-stop", Version: "1"}},
		stop: func(context.Context) error {
			stopCalls.Add(1)
			enteredOnce.Do(func() { close(entered) })
			<-release
			return nil
		},
	}
	if err := manager.Register(p); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := manager.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop() = %v, want deadline exceeded", err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("Stop hook did not start")
	}

	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(logs.String(), "plugin stop timed out") {
		if time.Now().After(deadline) {
			t.Fatalf("timeout warning missing; logs = %q", logs.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	text := logs.String()
	if !strings.Contains(text, "plugin=slow-stop") || !strings.Contains(text, "timeout=") {
		t.Fatalf("warning lacks plugin id or timeout: %q", text)
	}

	releaseFn()
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatalf("Stop after release = %v", err)
	}
	if got := stopCalls.Load(); got != 1 {
		t.Fatalf("Stop hook calls = %d, want 1", got)
	}
}

func TestStopTimeoutWarnsForHungTask(t *testing.T) {
	var logs lockedLogBuffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	manager := NewWithOptions(&fakeSender{}, logger, Options{StopTimeout: 20 * time.Millisecond})

	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(func() { releaseFn(); _ = manager.Stop(context.Background()) })

	p := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "slow-task", Version: "1"},
		rules: func(r sdk.Router) error {
			return r.Task(sdk.Task{ID: "slow"}, func(context.Context, *sdk.TaskContext) error {
				close(entered)
				<-release
				return nil
			})
		},
	}
	if err := manager.Register(p); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	awaitSignal(t, entered)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := manager.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop() = %v, want deadline exceeded", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(logs.String(), "plugin stop timed out") {
		if time.Now().After(deadline) {
			t.Fatalf("timeout warning missing; logs = %q", logs.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !strings.Contains(logs.String(), "plugin=slow-task") {
		t.Fatalf("warning lacks plugin id: %q", logs.String())
	}
	releaseFn()
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatalf("Stop after release = %v", err)
	}
}

func TestUnloadStopHookTimeoutWarnsAndLeavesManagerUsable(t *testing.T) {
	var logs lockedLogBuffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	manager := NewWithOptions(&fakeSender{}, logger, Options{StopTimeout: 20 * time.Millisecond})

	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(func() { releaseFn(); _ = manager.Stop(context.Background()) })

	p := &callbackPlugin{
		fakePlugin: fakePlugin{descriptor: sdk.Descriptor{ID: "slow-unload", Version: "1"}},
		stop: func(context.Context) error {
			close(entered)
			<-release
			return nil
		},
	}
	if err := manager.Register(p); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	manager.mu.RLock()
	var pr *pluginRun
	for _, registered := range manager.plugins {
		if registered.descriptor.ID == "slow-unload" {
			pr = registered.run
			break
		}
	}
	manager.mu.RUnlock()
	if pr == nil {
		t.Fatal("registered plugin run is missing")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := manager.Unload(ctx, "slow-unload"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Unload() = %v, want deadline exceeded", err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("Unload Stop hook did not start")
	}

	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(logs.String(), "plugin stop timed out") {
		if time.Now().After(deadline) {
			t.Fatalf("timeout warning missing; logs = %q", logs.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	text := logs.String()
	if !strings.Contains(text, "plugin=slow-unload") || !strings.Contains(text, "timeout=") {
		t.Fatalf("warning lacks plugin id or timeout: %q", text)
	}

	// The manager lock is free during the hung Stop hook: an unrelated dynamic
	// load still succeeds.
	if err := manager.Load(context.Background(), &fakePlugin{descriptor: sdk.Descriptor{ID: "other", Version: "1"}}); err != nil {
		t.Fatalf("Load during hung Stop = %v", err)
	}

	releaseFn()
	awaitSignal(t, pr.done)
	if err := manager.Load(context.Background(), &fakePlugin{descriptor: p.descriptor}); err != nil {
		t.Fatalf("reload after cleanup = %v", err)
	}
}
