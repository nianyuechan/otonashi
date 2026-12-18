package wordcloud

import (
	"context"
	"testing"
	"time"
)

func TestIdleWritersExitOnCancellation(t *testing.T) {
	p := New().(*plugin)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer p.Stop(context.Background())
	done := make(chan struct{})
	go func() { p.workers.Wait(); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("idle workers still waiting on queue after cancellation")
	}
}
