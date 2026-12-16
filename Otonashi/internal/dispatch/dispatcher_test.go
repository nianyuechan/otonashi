package dispatch

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
)

func newTestDispatcher(maxConcurrent, queueSize int) *Dispatcher {
	return NewWithOptions(slog.New(slog.NewTextHandler(io.Discard, nil)), Options{
		MaxConcurrent: maxConcurrent,
		QueueSize:     queueSize,
	})
}

func TestDispatchBoundsConcurrency(t *testing.T) {
	dispatcher := newTestDispatcher(4, 64)
	var active, peak, completed atomic.Int32
	release := make(chan struct{})
	dispatcher.Register(event.HandlerFunc(func(context.Context, *event.Event) error {
		current := active.Add(1)
		for {
			maximum := peak.Load()
			if current <= maximum || peak.CompareAndSwap(maximum, current) {
				break
			}
		}
		<-release
		active.Add(-1)
		completed.Add(1)
		return nil
	}))

	const events = 12
	var dispatched sync.WaitGroup
	for i := range events {
		// 不同群属于不同顺序域，才能达到全局并发上限。
		dispatched.Add(1)
		go func() {
			defer dispatched.Done()
			dispatcher.Dispatch(context.Background(), &event.Event{GroupID: int64(100 + i), PostType: "message"})
		}()
	}
	waitFor(t, func() bool { return active.Load() == 4 })
	if got := peak.Load(); got > 4 {
		t.Fatalf("peak concurrency = %d, want <= 4", got)
	}
	close(release)
	dispatched.Wait()
	waitFor(t, func() bool { return completed.Load() == events })
	dispatcher.Wait()
	if got := dispatcher.activePartitions(); got != 0 {
		t.Fatalf("idle partitions = %d, want 0", got)
	}
}

func TestDispatchPreservesOrderWithinPartition(t *testing.T) {
	dispatcher := newTestDispatcher(8, 64)
	var mu sync.Mutex
	var order []int64
	dispatcher.Register(event.HandlerFunc(func(_ context.Context, evt *event.Event) error {
		// 首条事件故意变慢：若同分区并行执行，后续事件会插队。
		if evt.MessageID == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		mu.Lock()
		order = append(order, evt.MessageID)
		mu.Unlock()
		return nil
	}))

	const events = 20
	for i := range events {
		dispatcher.Dispatch(context.Background(), &event.Event{
			SelfID: 9000, GroupID: 42, PostType: "message", MessageID: int64(i),
		})
	}
	dispatcher.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(order) != events {
		t.Fatalf("processed %d events, want %d", len(order), events)
	}
	for i, id := range order {
		if id != int64(i) {
			t.Fatalf("order[%d] = %d, want %d (full order: %v)", i, id, i, order)
		}
	}
}

func TestDispatchRunsDifferentPartitionsInParallel(t *testing.T) {
	dispatcher := newTestDispatcher(2, 16)
	started := make(chan struct{}, 1)
	releaseFirst := make(chan struct{})
	secondDone := make(chan struct{}, 1)

	dispatcher.Register(event.HandlerFunc(func(_ context.Context, evt *event.Event) error {
		if evt.GroupID == 1 {
			started <- struct{}{}
			<-releaseFirst
			return nil
		}
		secondDone <- struct{}{}
		return nil
	}))

	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 1, PostType: "message"})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("first partition did not start")
	}

	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 2, PostType: "message"})
	select {
	case <-secondDone:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("second partition was blocked by the slow first partition")
	}
	close(releaseFirst)
	dispatcher.Wait()
}

func TestDispatchRejectsOverloadWithoutBlocking(t *testing.T) {
	dispatcher := newTestDispatcher(1, 2)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var startedOnce sync.Once
	var completed atomic.Int32

	dispatcher.Register(event.HandlerFunc(func(context.Context, *event.Event) error {
		startedOnce.Do(func() { started <- struct{}{} })
		<-release
		completed.Add(1)
		return nil
	}))

	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 7, PostType: "message"})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("running handler did not start")
	}
	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 7, PostType: "message"})
	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 7, PostType: "message"})
	if got := dispatcher.QueueDepth(); got != 2 {
		t.Fatalf("queue depth = %d, want 2", got)
	}

	// Overload rejection must not wait for queue capacity. The single worker is
	// blocked inside its handler and the queue is full, so a Dispatch that ever
	// waited for a slot would never return before release closes: a generous
	// hang watchdog is deterministic where a tight wall-clock latency bound
	// flaked under scheduler/GC stalls.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 3 {
			dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 7, PostType: "message"})
		}
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("overload dispatch did not return; want immediate rejection without waiting for queue capacity")
	}
	if got := dispatcher.QueueDepth(); got != 2 {
		t.Fatalf("queue depth after overload = %d, want 2", got)
	}
	if got := dispatcher.DroppedCount(); got != 3 {
		t.Fatalf("dropped = %d, want 3", got)
	}
	if got := dispatcher.DeliveredCount(); got != 3 {
		t.Fatalf("delivered = %d, want 3", got)
	}
	// Deterministic no-block evidence without wall-clock thresholds: the three
	// overload calls have all returned while the handler is still occupied
	// (completed is unchanged), the queue depth is untouched and dropped rose.
	if got := completed.Load(); got != 0 {
		t.Fatalf("handler completed while release was still held: %d", got)
	}

	close(release)
	dispatcher.Wait()
	if got := completed.Load(); got != 3 {
		t.Fatalf("completed = %d, want 3", got)
	}
	if got := dispatcher.QueueDepth(); got != 0 {
		t.Fatalf("queue depth after drain = %d, want 0", got)
	}
	if got := dispatcher.activePartitions(); got != 0 {
		t.Fatalf("idle partitions = %d, want 0", got)
	}
}

func TestDispatchRecoversHandlerPanicAndKeepsPartitionAlive(t *testing.T) {
	dispatcher := newTestDispatcher(1, 8)
	var afterPanic atomic.Int32
	dispatcher.Register(event.HandlerFunc(func(context.Context, *event.Event) error {
		panic("boom in first handler")
	}))
	dispatcher.Register(event.HandlerFunc(func(context.Context, *event.Event) error {
		afterPanic.Add(1)
		return nil
	}))

	// 同一顺序域连续两条事件：panic 只终止当前 handler，不得卡死分区消费。
	dispatcher.Dispatch(context.Background(), nil)
	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 9, PostType: "message"})
	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 9, PostType: "message"})
	dispatcher.Wait()

	if got := afterPanic.Load(); got != 3 {
		t.Fatalf("subsequent handler runs = %d, want 3", got)
	}
	if got := dispatcher.activePartitions(); got != 0 {
		t.Fatalf("idle partitions = %d, want 0", got)
	}
}

func TestWaitContextBoundsDrain(t *testing.T) {
	dispatcher := newTestDispatcher(1, 8)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	dispatcher.Register(event.HandlerFunc(func(context.Context, *event.Event) error {
		started <- struct{}{}
		<-release
		return nil
	}))

	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 5, PostType: "message"})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not start")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := dispatcher.WaitContext(ctx); err == nil {
		t.Fatal("WaitContext returned nil while a handler was still running")
	}

	close(release)
	dispatcher.Wait()
}

func TestRegisterIgnoresNilHandler(t *testing.T) {
	dispatcher := newTestDispatcher(1, 4)
	dispatcher.Register(nil)

	dispatcher.mu.RLock()
	handlers := len(dispatcher.handlers)
	dispatcher.mu.RUnlock()
	if handlers != 0 {
		t.Fatalf("nil handler appended: handlers = %d", handlers)
	}

	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 1, PostType: "message"})
	dispatcher.Wait()
	if got := dispatcher.activePartitions(); got != 0 {
		t.Fatalf("idle partitions = %d, want 0", got)
	}
}

func TestWaitContextHandlesNilAndAlreadyCanceledContext(t *testing.T) {
	dispatcher := newTestDispatcher(1, 4)
	if err := dispatcher.WaitContext(nil); err != nil {
		t.Fatalf("WaitContext(nil) on idle dispatcher = %v", err)
	}

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	dispatcher.Register(event.HandlerFunc(func(context.Context, *event.Event) error {
		started <- struct{}{}
		<-release
		return nil
	}))
	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 2, PostType: "message"})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not start")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	begin := time.Now()
	err := dispatcher.WaitContext(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("WaitContext(canceled) = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(begin); elapsed > time.Second {
		t.Fatalf("WaitContext(canceled) took %v, want fast return", elapsed)
	}

	close(release)
	dispatcher.Wait()
}

func TestTrimDispatcherSlice(t *testing.T) {
	if got := trimDispatcherSlice[int](nil); got != nil {
		t.Fatalf("nil slice = %#v, want nil", got)
	}
	if got := trimDispatcherSlice(make([]int, 0, 128)); got != nil {
		t.Fatalf("empty slice = %#v, want nil", got)
	}
	backing := make([]int, 128)
	for i := range backing {
		backing[i] = i
	}
	compacted := trimDispatcherSlice(backing[:32])
	if len(compacted) != 32 || cap(compacted) != 32 {
		t.Fatalf("compacted slice len/cap = %d/%d, want 32/32", len(compacted), cap(compacted))
	}
	for i, value := range compacted {
		if value != i {
			t.Fatalf("compacted[%d] = %d, want %d", i, value, i)
		}
	}
	small := make([]int, 64)
	kept := trimDispatcherSlice(small[:16])
	if len(kept) != 16 || cap(kept) != 64 {
		t.Fatalf("small slice len/cap = %d/%d, want 16/64 (not compacted)", len(kept), cap(kept))
	}
}

func TestDispatcherQueueSlicesResetAfterBursts(t *testing.T) {
	const (
		burst  = 300
		cycles = 3
	)
	dispatcher := newTestDispatcher(1, burst)
	release := make(chan struct{})
	var mu sync.Mutex
	sawNilQueue := false
	dispatcher.Register(event.HandlerFunc(func(_ context.Context, evt *event.Event) error {
		if evt.MessageID == 0 {
			<-release
		}
		key := orderKeyFor(evt)
		dispatcher.stateMu.Lock()
		if p := dispatcher.partitions[key]; p != nil {
			if len(p.queue) == 0 {
				if p.queue != nil {
					t.Errorf("empty partition queue retained len=0 cap=%d", cap(p.queue))
				}
				mu.Lock()
				sawNilQueue = true
				mu.Unlock()
			} else if cap(p.queue) > 64 && len(p.queue)*4 <= cap(p.queue) {
				t.Errorf("partition queue not compacted: len=%d cap=%d", len(p.queue), cap(p.queue))
			}
		}
		dispatcher.stateMu.Unlock()
		return nil
	}))

	for cycle := range cycles {
		base := int64(cycle * burst)
		for i := range burst {
			dispatcher.Dispatch(context.Background(), &event.Event{
				SelfID: 1, GroupID: 42, PostType: "message", MessageID: base + int64(i),
			})
		}
		if cycle == 0 {
			// Only the first event of the first burst blocks until every event of
			// this burst has been enqueued, growing the partition slice.
			close(release)
		}
		dispatcher.Wait()
	}

	dispatcher.stateMu.Lock()
	if dispatcher.ready != nil {
		dispatcher.stateMu.Unlock()
		t.Fatalf("ready queue retained after drain: len=%d cap=%d", len(dispatcher.ready), cap(dispatcher.ready))
	}
	if len(dispatcher.partitions) != 0 {
		count := len(dispatcher.partitions)
		dispatcher.stateMu.Unlock()
		t.Fatalf("partitions retained after drain: %d", count)
	}
	dispatcher.stateMu.Unlock()
	mu.Lock()
	gotNil := sawNilQueue
	mu.Unlock()
	if !gotNil {
		t.Fatal("never observed an empty partition queue reset to nil")
	}
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("condition was not met before deadline")
}

// TestDispatchEnforcesQueueQuotaAcrossPartitions 是多分区防绕过回归测试。
// max_concurrent=2、queue_size=4 时，200 个不同 orderKey 各来一条事件：只有
// 2 条能占住执行槽位、4 条能进入等待队列，其余 194 条必须立即被拒；队列深度
// 不得因为"每个新分区弹出一条事件"而失真为 0。
func TestDispatchEnforcesQueueQuotaAcrossPartitions(t *testing.T) {
	dispatcher := newTestDispatcher(2, 4)
	var active, peak atomic.Int32
	release := make(chan struct{})
	dispatcher.Register(event.HandlerFunc(func(context.Context, *event.Event) error {
		current := active.Add(1)
		for {
			maximum := peak.Load()
			if current <= maximum || peak.CompareAndSwap(maximum, current) {
				break
			}
		}
		<-release
		active.Add(-1)
		return nil
	}))

	baselineGoroutines := runtime.NumGoroutine()

	// 前两条来自不同分区，占满两个执行槽位。
	dispatcher.Dispatch(context.Background(), &event.Event{UserID: 900001, PostType: "message"})
	dispatcher.Dispatch(context.Background(), &event.Event{UserID: 900002, PostType: "message"})
	waitFor(t, func() bool { return active.Load() == 2 })

	// 其后 198 条各属不同分区：队列容量只剩 4，其余 194 条必须被拒。
	begin := time.Now()
	for i := range 198 {
		dispatcher.Dispatch(context.Background(), &event.Event{UserID: int64(900100 + i), PostType: "message"})
	}
	if elapsed := time.Since(begin); elapsed > 200*time.Millisecond {
		t.Fatalf("多分区过载投递阻塞了 %v，Dispatch 必须立即返回", elapsed)
	}

	if got := dispatcher.QueueDepth(); got != 4 {
		t.Fatalf("queue depth = %d, want 4（必须精确等于 queue_size）", got)
	}
	if got := dispatcher.DroppedCount(); got != 194 {
		t.Fatalf("dropped = %d, want 194", got)
	}
	if got := dispatcher.DeliveredCount(); got != 6 {
		t.Fatalf("delivered = %d, want 6（2 条在跑 + 4 条排队）", got)
	}
	if got := peak.Load(); got > 2 {
		t.Fatalf("peak concurrency = %d, want <= 2", got)
	}
	// 分区数量不能转化为 goroutine 数量：只允许 worker 池的量级。
	if delta := runtime.NumGoroutine() - baselineGoroutines; delta > 16 {
		t.Fatalf("goroutine 增量 = %d，want <= 16（不得随分区数增长）", delta)
	}

	close(release)
	dispatcher.Wait()
	if got := dispatcher.QueueDepth(); got != 0 {
		t.Fatalf("queue depth after drain = %d, want 0", got)
	}
	if got := dispatcher.activePartitions(); got != 0 {
		t.Fatalf("idle partitions = %d, want 0", got)
	}
}

// TestDispatchCanceledWaitingEventReleasesQueueQuota 验证排队等待执行槽位的事件
// 在 ctx 取消后快速放弃：不调用 handler、归还 QueueDepth 与 WaitGroup，且不
// 影响同分区与其他分区中未取消的事件。
func TestDispatchCanceledWaitingEventReleasesQueueQuota(t *testing.T) {
	dispatcher := newTestDispatcher(1, 8)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var mu sync.Mutex
	var executed []int64
	dispatcher.Register(event.HandlerFunc(func(_ context.Context, evt *event.Event) error {
		if evt.GroupID == 1 {
			started <- struct{}{}
			<-release
		}
		mu.Lock()
		executed = append(executed, evt.MessageID)
		mu.Unlock()
		return nil
	}))

	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 1, PostType: "message", MessageID: 1})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("慢事件没有开始执行")
	}

	cancelCtx, cancel := context.WithCancel(context.Background())
	// 同一分区里先放一条随后被取消的事件，再放一条正常事件。
	dispatcher.Dispatch(cancelCtx, &event.Event{GroupID: 2, PostType: "message", MessageID: 2})
	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 2, PostType: "message", MessageID: 3})
	// 另一个分区的事件不应受取消影响。
	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 3, PostType: "message", MessageID: 4})
	if got := dispatcher.QueueDepth(); got != 3 {
		t.Fatalf("queue depth = %d, want 3", got)
	}

	cancel()
	close(release)
	dispatcher.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(executed) != 3 {
		t.Fatalf("executed = %v, want 3 条（被取消的 1 条不得执行）", executed)
	}
	for _, id := range executed {
		if id == 2 {
			t.Fatalf("已取消的事件仍被执行：%v", executed)
		}
	}
	if got := dispatcher.QueueDepth(); got != 0 {
		t.Fatalf("queue depth after cancel = %d, want 0", got)
	}
	if got := dispatcher.activePartitions(); got != 0 {
		t.Fatalf("idle partitions = %d, want 0", got)
	}
}

// TestMessagesCountOnlyCountsChatMessages 锁定 messages_total 口径：只有成功入队的
// PostType == "message" 事件累加；notice / request / meta_event 心跳与 nil 事件
// 不累加，但它们与 message 一并计入 DeliveredCount()。
func TestMessagesCountOnlyCountsChatMessages(t *testing.T) {
	dispatcher := newTestDispatcher(4, 64)
	dispatcher.Register(event.HandlerFunc(func(context.Context, *event.Event) error { return nil }))

	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 1, PostType: "message"})
	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 1, PostType: "message"})
	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 1, PostType: "notice"})
	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 1, PostType: "request"})
	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 1, PostType: "meta_event"})
	dispatcher.Dispatch(context.Background(), nil)
	dispatcher.Wait()

	if got := dispatcher.DeliveredCount(); got != 6 {
		t.Fatalf("delivered = %d, want 6", got)
	}
	if got := dispatcher.MessagesCount(); got != 2 {
		t.Fatalf("messages = %d, want 2（只统计 PostType == message）", got)
	}
}

// TestMessagesCountIgnoresDroppedEvents 验证队列满被拒绝的消息既不计入
// DeliveredCount() 也不计入 MessagesCount()。
func TestMessagesCountIgnoresDroppedEvents(t *testing.T) {
	dispatcher := newTestDispatcher(1, 1)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var once sync.Once
	dispatcher.Register(event.HandlerFunc(func(context.Context, *event.Event) error {
		once.Do(func() { started <- struct{}{} })
		<-release
		return nil
	}))

	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 7, PostType: "message"})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not start")
	}
	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 7, PostType: "message"}) // 入队
	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 7, PostType: "message"}) // 队列满，丢弃

	if got := dispatcher.MessagesCount(); got != 2 {
		t.Fatalf("messages = %d, want 2（被丢弃的消息不计入）", got)
	}
	if got := dispatcher.DeliveredCount(); got != 2 {
		t.Fatalf("delivered = %d, want 2", got)
	}
	if got := dispatcher.DroppedCount(); got != 1 {
		t.Fatalf("dropped = %d, want 1", got)
	}
	close(release)
	dispatcher.Wait()
}
