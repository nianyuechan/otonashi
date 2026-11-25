//go:build renderstage

package renderer

// This file exists only in builds tagged `renderstage`. It writes one JSON line
// per render stage and one per completed job to stderr when
// OTONASHI_RENDER_STAGE_TIMING=1. It is measurement tooling: a normal
// `go build ./cmd/renderer` ignores it entirely.
//
// The worker index is the page slot the job ran on. A slot owns one page for its
// lifetime, so "worker 0" and "the first page created at startup" are the same
// object; that is what makes a drift that follows one page distinguishable from
// a drift that follows elapsed time or load.

import (
	"context"
	"log/slog"
	"os"
	"sync/atomic"
	"time"
)

var (
	stageTimingEnabled = os.Getenv("OTONASHI_RENDER_STAGE_TIMING") == "1"
	stageLogger        = slog.New(slog.NewJSONHandler(os.Stderr, nil))
	stageOrder         atomic.Uint64
)

type stageWorkerKey struct{}

func withStageWorker(ctx context.Context, worker int) context.Context {
	if !stageTimingEnabled {
		return ctx
	}
	return context.WithValue(ctx, stageWorkerKey{}, worker)
}

func stageWorker(ctx context.Context) int {
	if worker, ok := ctx.Value(stageWorkerKey{}).(int); ok {
		return worker
	}
	return -1
}

func stageStart(ctx context.Context) time.Time {
	if !stageTimingEnabled {
		return time.Time{}
	}
	return time.Now()
}

func stageEnd(name string, ctx context.Context, start time.Time) {
	if !stageTimingEnabled || start.IsZero() {
		return
	}
	stageLogger.Info("render stage", "seq", stageOrder.Add(1), "stage", name,
		"worker", stageWorker(ctx),
		"duration_ms", float64(time.Since(start).Microseconds())/1000)
}

// stageJobDone records the whole job: which slot ran it, how large the page and
// PNG were, how long it waited in the queue and how long the render took. The
// queue wait is measured from enqueue to the worker picking the job up.
func stageJobDone(worker, htmlBytes, pngBytes int, queueWait, renderDuration time.Duration, err error) {
	if !stageTimingEnabled {
		return
	}
	errorText := ""
	if err != nil {
		errorText = err.Error()
	}
	stageLogger.Info("render job", "seq", stageOrder.Add(1), "kind", "job",
		"worker", worker,
		"html_bytes", htmlBytes,
		"png_bytes", pngBytes,
		"queue_ms", float64(queueWait.Microseconds())/1000,
		"render_ms", float64(renderDuration.Microseconds())/1000,
		"error", errorText)
}
