package loadgen

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

const (
	// openLoopWriteQueueDepth 是开环写管道的容量：调度循环与 conn.Write 通过
	// 这条有界管道解耦，队列满时丢弃并计数，绝不把计划表往后推。
	openLoopWriteQueueDepth = 64
	// dropReasonBackpressure 表示槽位因写队列已满被丢弃。
	dropReasonBackpressure = "backpressure"
	// dropReasonWriteError 表示写入（含重连重试）失败，事件未送达。
	dropReasonWriteError = "write_error"
)

// writeJob 是一条已构造好的计划事件：载荷在调度阶段生成，写路径只负责发送。
type writeJob struct {
	index       int
	seq         int64
	text        string
	messageType string
	planned     time.Time
	plannedQPC  int64
	// record 是 session.events 里的计划记录下标；写入完成后补 sent_ns。
	record  int
	payload []byte
}

// pacingStats 是开环调度的过程指标，最终并入 Summary。
type pacingStats struct {
	Mode                string
	PlannedCount        int
	DroppedBackpressure int
	WriteErrors         int
	// WindowMS 是计算 achieved_rps 的负载窗口：steady 取 -duration，burst 取实际推送耗时。
	WindowMS       float64
	ScheduleSlipMS []float64
	WriteBlockedMS []float64
}

// pacingRecorder 汇总写协程产生的反压样本。
type pacingRecorder struct {
	mu          sync.Mutex
	dropped     int
	writeErrors int
	slipMS      []float64
	blockedMS   []float64
}

func (r *pacingRecorder) recordDrop() {
	r.mu.Lock()
	r.dropped++
	r.mu.Unlock()
}

func (r *pacingRecorder) recordWriteError() {
	r.mu.Lock()
	r.writeErrors++
	r.mu.Unlock()
}

func (r *pacingRecorder) recordSent(slipMS, blockedMS float64) {
	r.mu.Lock()
	r.slipMS = append(r.slipMS, slipMS)
	r.blockedMS = append(r.blockedMS, blockedMS)
	r.mu.Unlock()
}

func (r *pacingRecorder) snapshot(mode string, planned int, windowMS float64) pacingStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return pacingStats{
		Mode:                mode,
		PlannedCount:        planned,
		DroppedBackpressure: r.dropped,
		WriteErrors:         r.writeErrors,
		WindowMS:            windowMS,
		ScheduleSlipMS:      append([]float64(nil), r.slipMS...),
		WriteBlockedMS:      append([]float64(nil), r.blockedMS...),
	}
}

// openLoopPlan 把调度器与具体传输解耦，单测可注入不依赖 WebSocket 的发送实现。
type openLoopPlan struct {
	// Prepare 构造第 index 条事件的载荷，并登记计划测量记录。
	Prepare func(index int, planned time.Time, plannedQPC int64) (writeJob, error)
	// Send 发送一条已构造的载荷；返回错误表示该条未成功送达。
	Send func(ctx context.Context, job writeJob) error
	// Drop 在写队列已满时把该槽位标记为反压丢弃（保留在缺失统计里）。
	Drop func(job writeJob)
}

// steadyInterval 由目标速率换算固定间隔；速率极高时退化为 1ns。
func steadyInterval(rate float64) time.Duration {
	interval := time.Duration(float64(time.Second) / rate)
	if interval <= 0 {
		return time.Nanosecond
	}
	return interval
}

// runOpenLoop 按绝对时间表发射：planned(i) = t0 + i*interval，调度循环只做
// 非阻塞入队，单条写阻塞/超时/失败都不会推迟后续槽位。反压通过 dropped_backpressure、
// schedule_slip 与 write_blocked 暴露，而不是被节奏吸收成静默降速。
func runOpenLoop(ctx context.Context, cfg Config, log *slog.Logger, plan openLoopPlan) (pacingStats, error) {
	interval := steadyInterval(cfg.Rate)
	plannedCount := int(cfg.Duration / interval)
	if plannedCount < 1 {
		plannedCount = 1
	}
	t0 := time.Now()
	t0QPC := clockNow()
	recorder := &pacingRecorder{}
	jobs := make(chan writeJob, openLoopWriteQueueDepth)

	var writer sync.WaitGroup
	writer.Add(1)
	go func() {
		defer writer.Done()
		for job := range jobs {
			blockedStart := clockNow()
			err := plan.Send(ctx, job)
			blockedMS := float64(clockDuration(blockedStart, clockNow())) / 1e6
			if err != nil {
				recorder.recordWriteError()
				log.Warn("开环写入失败", "index", job.index, "error", err)
				continue
			}
			recorder.recordSent(float64(time.Since(job.planned))/1e6, blockedMS)
		}
	}()

	log.Info("开始开环稳定负载",
		"rate", cfg.Rate,
		"duration", cfg.Duration,
		"planned_count", plannedCount,
		"queue_depth", openLoopWriteQueueDepth,
		"pacing", string(PacingOpenLoop),
	)
	var prepareErr error
	for i := 0; i < plannedCount; i++ {
		slot := t0.Add(time.Duration(i) * interval)
		if err := sleepUntil(ctx, slot); err != nil {
			break
		}
		job, err := plan.Prepare(i, slot, t0QPC+clockTicks(time.Duration(i)*interval))
		if err != nil {
			prepareErr = fmt.Errorf("构造第 %d 条事件失败: %w", i, err)
			break
		}
		job.planned = slot
		job.plannedQPC = t0QPC + clockTicks(time.Duration(i)*interval)
		select {
		case jobs <- job:
		default:
			// 写管道已满：不阻塞调度循环，把该槽位计入反压丢弃。
			recorder.recordDrop()
			if plan.Drop != nil {
				plan.Drop(job)
			}
		}
	}
	close(jobs)
	writer.Wait()

	stats := recorder.snapshot(string(PacingOpenLoop), plannedCount, float64(cfg.Duration.Milliseconds()))
	if prepareErr != nil {
		return stats, prepareErr
	}
	if err := ctx.Err(); err != nil {
		return stats, err
	}
	return stats, nil
}

// sleepUntil 睡到绝对时刻；ctx 取消时立即返回错误。
func sleepUntil(ctx context.Context, at time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	sleep := time.Until(at)
	if sleep <= 0 {
		return nil
	}
	timer := time.NewTimer(sleep)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
