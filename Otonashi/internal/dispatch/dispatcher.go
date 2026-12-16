package dispatch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
)

var errEventHandlerPanicked = errors.New("event handler panicked")

const (
	// DefaultMaxConcurrent 限制同时执行的事件处理数，同时是 worker goroutine 的
	// 数量上限：突发流量下不会再按分区数派生 goroutine。
	DefaultMaxConcurrent = 256
	// DefaultQueueSize 限制等待执行的事件总数；与 config 默认值保持一致。
	DefaultQueueSize = 1024
	// DefaultHandlerTimeout 限制单个事件整条 handler 链的执行时长。超时后
	// 分区立即归还，慢渲染或外部网络卡顿不能永久占住一个群/私聊分区。
	DefaultHandlerTimeout = 30 * time.Second
	// overloadLogInterval 限制过载告警频率，避免队列持续打满时形成日志风暴。
	overloadLogInterval = time.Second
)

// orderKey 是事件保序的分区键：同一键内严格 FIFO 串行，不同键可并行。
// 键按共享会话状态边界划分：账号 + 群组 / 私聊用户 / 系统事件类型。
type orderKey struct {
	selfID int64
	kind   string
	id     int64
	detail string
}

func orderKeyFor(evt *event.Event) orderKey {
	if evt == nil {
		return orderKey{kind: "system"}
	}
	switch {
	case evt.GroupID > 0:
		return orderKey{selfID: evt.SelfID, kind: "group", id: evt.GroupID}
	case evt.UserID > 0:
		return orderKey{selfID: evt.SelfID, kind: "user", id: evt.UserID}
	default:
		return orderKey{selfID: evt.SelfID, kind: "system", detail: evt.PostType}
	}
}

// Options 是 Dispatcher 的构造参数。
type Options struct {
	// MaxConcurrent 是全局同时执行上限；<=0 时退化为 1。它同时约束 worker
	// goroutine 总数，因此不会再因为分区数量增长而膨胀。
	MaxConcurrent int
	// QueueSize 是等待执行的事件容量上限；<=0 时使用 DefaultQueueSize。
	QueueSize int
	// HandlerTimeout 是单个事件 handler 链的执行上限；<=0 时使用
	// DefaultHandlerTimeout。超时通过 context 传给 handler，处理器应尊重
	// ctx.Done() 才能及时释放分区。
	HandlerTimeout time.Duration
}

type queuedEvent struct {
	ctx context.Context
	evt *event.Event
}

// partition 保存一个顺序域的待执行队列，三个状态互斥：
//
//	队列中（inReady）：已挂进全局调度队列，等待某个 worker 取走；
//	执行中（busy）：已有 worker 独占该分区，新事件只能追加到 queue 尾部；
//	空闲：queue 为空且已从 partitions 表中删除。
//
// 同一分区同一时刻至多被一个 worker 持有，这是同 key 严格 FIFO 的来源。
type partition struct {
	key     orderKey
	queue   []queuedEvent
	inReady bool
	busy    bool
}

// Dispatcher 按顺序域分区消费事件：同一顺序域严格 FIFO，不同顺序域并行，
// 全局并发受 MaxConcurrent 限制，队列满时立即拒绝而不阻塞调用方（通常是
// OneBot 唯一读循环）。
//
// 并发模型（2026-11-15 修复）：worker 是一个固定上限池，而不是"每个新分区
// 一个 goroutine"。Dispatch 只做入队与按需拉起 worker；worker 从全局 FIFO
// 调度队列里取一个分区、弹出队首事件、执行完再决定是否把分区放回调度队列。
// 因此：
//   - 活跃 worker 数 <= maxConcurrent，10,000 个不同 orderKey 也不会派生
//     10,000 个阻塞 goroutine；
//   - 事件只有在被 worker 取走、真正取得执行槽位时才扣减 pending，QueueDepth
//     精确等于"已入队但尚未开始执行"的事件数，且绝不超过 queueSize。
type Dispatcher struct {
	mu       sync.RWMutex
	handlers []event.Handler
	logger   *slog.Logger

	maxConcurrent  int
	queueSize      int
	handlerTimeout time.Duration

	stateMu    sync.Mutex
	partitions map[orderKey]*partition
	ready      []*partition
	// workers 是当前存活的 worker 数（含正在执行 handler 的），受 stateMu 保护。
	workers int

	// pending 统计已入队但尚未取得执行槽位的事件数，即等待队列占用。
	pending atomic.Int64
	// delivered / dropped 是过载可观测计数：接受入队数、拒绝数。
	delivered atomic.Uint64
	dropped   atomic.Uint64
	lastDrop  atomic.Int64
	// messages 只统计成功入队的聊天消息事件（PostType == "message"）。
	// 热路径上只有一次轻量条件判断与一次原子自增：不新增锁、阻塞、日志 IO 或分配。
	messages atomic.Uint64

	jobs       sync.WaitGroup
	workerWait sync.WaitGroup
}

func New(logger *slog.Logger) *Dispatcher {
	return NewWithLimit(logger, DefaultMaxConcurrent)
}

func NewWithLimit(logger *slog.Logger, maxConcurrent int) *Dispatcher {
	return NewWithOptions(logger, Options{MaxConcurrent: maxConcurrent, QueueSize: DefaultQueueSize})
}

func NewWithOptions(logger *slog.Logger, opts Options) *Dispatcher {
	if logger == nil {
		logger = slog.Default()
	}
	if opts.MaxConcurrent <= 0 {
		opts.MaxConcurrent = 1
	}
	if opts.QueueSize <= 0 {
		opts.QueueSize = DefaultQueueSize
	}
	if opts.HandlerTimeout <= 0 {
		opts.HandlerTimeout = DefaultHandlerTimeout
	}
	return &Dispatcher{
		logger:         logger,
		maxConcurrent:  opts.MaxConcurrent,
		queueSize:      opts.QueueSize,
		handlerTimeout: opts.HandlerTimeout,
		partitions:     make(map[orderKey]*partition),
	}
}

func (d *Dispatcher) Register(handler event.Handler) {
	if handler == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.handlers = append(d.handlers, handler)
}

// Dispatch 接受事件入队后立即返回，绝不因队列或并发已满而阻塞调用方。
// 队列满时丢弃该事件、累加 DroppedCount 并输出受控告警。
func (d *Dispatcher) Dispatch(ctx context.Context, evt *event.Event) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !d.reserveQueueSlot() {
		d.dropped.Add(1)
		d.logOverload(evt)
		return
	}

	key := orderKeyFor(evt)
	d.stateMu.Lock()
	p := d.partitions[key]
	if p == nil {
		p = &partition{key: key}
		d.partitions[key] = p
	}
	p.queue = append(p.queue, queuedEvent{ctx: ctx, evt: evt})
	d.jobs.Add(1)
	// 分区正在执行时不能同时挂进调度队列，否则同一 key 会被两个 worker
	// 并发处理；它的剩余事件由持有者执行完后自行放回。
	if !p.busy && !p.inReady {
		p.inReady = true
		d.ready = append(d.ready, p)
	}
	// 每次入队最多拉起一个 worker，总量由 maxConcurrent 封顶。
	if d.workers < d.maxConcurrent && len(d.ready) > 0 {
		d.workers++
		d.workerWait.Add(1)
		go d.worker()
	}
	d.stateMu.Unlock()

	d.delivered.Add(1)
	// 口径：只统计成功入队的聊天消息事件；notice / request 与 OneBot 心跳、
	// 生命周期 meta_event 不计入，但它们与 message 一并计入 DeliveredCount()。
	// 队列满被丢弃的事件在上面的 reserveQueueSlot 失败分支里已经返回，不会走到这里。
	if evt != nil && evt.PostType == "message" {
		d.messages.Add(1)
	}
}

func (d *Dispatcher) reserveQueueSlot() bool {
	for {
		current := d.pending.Load()
		if current >= int64(d.queueSize) {
			return false
		}
		if d.pending.CompareAndSwap(current, current+1) {
			return true
		}
	}
}

func (d *Dispatcher) logOverload(evt *event.Event) {
	now := time.Now().UnixNano()
	last := d.lastDrop.Load()
	if last != 0 && now-last < int64(overloadLogInterval) {
		return
	}
	if !d.lastDrop.CompareAndSwap(last, now) {
		return
	}
	// 只记录类型与计数，不记录消息正文、用户或群标识。
	d.logger.Warn("event dispatch queue full; dropping event",
		"post_type", eventPostType(evt),
		"queue_size", d.queueSize,
		"max_concurrent", d.maxConcurrent,
		"dropped_total", d.dropped.Load(),
		"delivered_total", d.delivered.Load(),
	)
}

// worker 是唯一的执行者：取一个就绪分区 -> 弹队首事件 -> 执行 -> 放回或回收。
// 调度队列为空时 worker 立即退出，空闲态不留下常驻 goroutine。
func (d *Dispatcher) worker() {
	defer d.workerWait.Done()
	for {
		d.stateMu.Lock()
		if len(d.ready) == 0 {
			d.workers--
			d.stateMu.Unlock()
			return
		}
		p := d.ready[0]
		d.ready[0] = nil
		d.ready = trimDispatcherSlice(d.ready[1:])
		p.inReady = false
		p.busy = true
		if len(p.queue) == 0 {
			// 不变量：空分区不会挂在调度队列上；保守处理避免空转。
			p.busy = false
			delete(d.partitions, p.key)
			d.stateMu.Unlock()
			continue
		}
		job := p.queue[0]
		p.queue[0] = queuedEvent{}
		p.queue = trimDispatcherSlice(p.queue[1:])
		// 事件在此刻取得执行槽位，才释放等待队列配额。
		d.pending.Add(-1)
		d.stateMu.Unlock()

		if job.ctx.Err() != nil {
			// 排队期间被取消：不执行 handler，立即归还 WaitGroup 与分区。
			d.jobs.Done()
			d.release(p)
			continue
		}
		d.process(job.ctx, job.evt)
		d.release(p)
	}
}

// release 结束对分区的独占：剩余事件放回调度队列，排空后回收分区。
func (d *Dispatcher) release(p *partition) {
	d.stateMu.Lock()
	p.busy = false
	if len(p.queue) == 0 {
		delete(d.partitions, p.key)
	} else if !p.inReady {
		p.inReady = true
		d.ready = append(d.ready, p)
	}
	d.stateMu.Unlock()
}

func (d *Dispatcher) process(ctx context.Context, evt *event.Event) {
	defer d.jobs.Done()
	started := time.Now()

	handlerCtx, cancel := context.WithTimeout(ctx, d.handlerTimeout)
	defer cancel()

	d.mu.RLock()
	handlers := append([]event.Handler(nil), d.handlers...)
	d.mu.RUnlock()

	for _, handler := range handlers {
		if err := callEventHandler(d.logger, handler, handlerCtx, evt); err != nil {
			d.logger.Error("event handler failed", "post_type", eventPostType(evt), "error", err)
		}
		// Once the event deadline fires, stop the chain and hand the partition
		// back. Handler implementations must honor ctx.Done(); a handler that
		// ignores it cannot be preempted by Go, but later handlers are skipped
		// so a timed-out event never keeps extending the blockage.
		if handlerCtx.Err() != nil {
			if errors.Is(handlerCtx.Err(), context.DeadlineExceeded) {
				d.logger.Warn("event handler timed out; releasing partition",
					"post_type", eventPostType(evt),
					"handler_timeout", d.handlerTimeout,
					"late_ms", time.Since(started).Milliseconds(),
				)
			}
			return
		}
	}
}

func callEventHandler(logger *slog.Logger, handler event.Handler, ctx context.Context, evt *event.Event) (err error) {
	if handler == nil {
		return nil
	}
	defer func() {
		if r := recover(); r != nil {
			// 哨兵错误保持不变，调用方判断不受影响；现场与堆栈只进日志。
			if logger != nil {
				logger.Error("event handler panicked",
					"post_type", eventPostType(evt),
					"panic", fmt.Sprint(r),
					"stack", string(debug.Stack()))
			}
			err = errEventHandlerPanicked
		}
	}()
	return handler.HandleEvent(ctx, evt)
}

func eventPostType(evt *event.Event) string {
	if evt == nil {
		return ""
	}
	return evt.PostType
}

// DeliveredCount 返回成功接受入队的事件数。它与 DroppedCount 之和等于
// Dispatch 的调用数（包含排队期间因 context 取消而未执行的事件）；两者都不
// 表示 handler 已成功执行。
func (d *Dispatcher) DeliveredCount() uint64 {
	return d.delivered.Load()
}

// DroppedCount 返回因队列满被拒绝的事件数。
func (d *Dispatcher) DroppedCount() uint64 {
	return d.dropped.Load()
}

// MessagesCount 返回成功入队的聊天消息事件数（PostType == "message"）。
// 它不包含 notice、request 与 OneBot 定时心跳/生命周期 meta_event；这些事件
// 仍然计入 DeliveredCount()。队列满被丢弃的消息不计入本计数。
func (d *Dispatcher) MessagesCount() uint64 {
	return d.messages.Load()
}

// QueueDepth 返回当前等待执行的事件数（不含正在执行的事件）。
func (d *Dispatcher) QueueDepth() int {
	depth := d.pending.Load()
	if depth < 0 {
		return 0
	}
	return int(depth)
}

// activePartitions 返回当前尚未排空的分区数，供测试确认空闲分区被回收。
func (d *Dispatcher) activePartitions() int {
	d.stateMu.Lock()
	defer d.stateMu.Unlock()
	return len(d.partitions)
}

// Wait 在适配器停止接收新事件后调用，等待已入队事件全部执行完。
func (d *Dispatcher) Wait() {
	d.jobs.Wait()
	d.workerWait.Wait()
}

// trimDispatcherSlice clears empty queues and compacts a heavily slid head so
// long-lived partitions do not retain oversized backing arrays forever.
func trimDispatcherSlice[T any](items []T) []T {
	if len(items) == 0 {
		return nil
	}
	if cap(items) > 64 && len(items)*4 <= cap(items) {
		compact := make([]T, len(items))
		copy(compact, items)
		return compact
	}
	return items
}

// WaitContext bounds the drain after the adapter has stopped accepting events.
func (d *Dispatcher) WaitContext(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		d.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
