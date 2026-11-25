//go:build !renderstage

package renderer

import (
	"context"
	"time"
)

// Stage timing is a diagnostic build feature. The default build compiles these
// calls to no-ops so production latency and behaviour are unchanged.
func withStageWorker(ctx context.Context, worker int) context.Context { return ctx }

func stageStart(context.Context) time.Time { return time.Time{} }

func stageEnd(string, context.Context, time.Time) {}

func stageJobDone(int, int, int, time.Duration, time.Duration, error) {}
