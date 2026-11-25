package dispatch

import (
	"context"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
)

func TestHandlerTimeoutReleasesPartitionForNextEvent(t *testing.T) {
	dispatcher := NewWithOptions(slog.New(slog.NewTextHandler(io.Discard, nil)), Options{
		MaxConcurrent:  1,
		QueueSize:      8,
		HandlerTimeout: 50 * time.Millisecond,
	})
	var slowStarted, slowDone, followRan atomic.Bool
	dispatcher.Register(event.HandlerFunc(func(ctx context.Context, evt *event.Event) error {
		switch evt.MessageID {
		case 1:
			slowStarted.Store(true)
			// Simulate a render/network call that only unblocks on cancellation.
			<-ctx.Done()
			slowDone.Store(true)
			return ctx.Err()
		case 2:
			followRan.Store(true)
		}
		return nil
	}))

	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 100, MessageID: 1, PostType: "message"})
	waitFor(t, slowStarted.Load)
	start := time.Now()
	dispatcher.Dispatch(context.Background(), &event.Event{GroupID: 100, MessageID: 2, PostType: "message"})

	waitFor(t, followRan.Load)
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("same-partition follow-up took %v; timeout did not release the partition", elapsed)
	}
	dispatcher.Wait()
	if !slowDone.Load() {
		t.Fatal("slow handler did not observe context cancellation")
	}
	if got := dispatcher.activePartitions(); got != 0 {
		t.Fatalf("idle partitions = %d, want 0", got)
	}
}

func TestDispatcherHandlerTimeoutDefaultsAndOverride(t *testing.T) {
	defaults := NewWithOptions(nil, Options{MaxConcurrent: 1, QueueSize: 1})
	if defaults.handlerTimeout != DefaultHandlerTimeout {
		t.Fatalf("default handler timeout = %v, want %v", defaults.handlerTimeout, DefaultHandlerTimeout)
	}
	override := NewWithOptions(nil, Options{MaxConcurrent: 1, QueueSize: 1, HandlerTimeout: 2 * time.Second})
	if override.handlerTimeout != 2*time.Second {
		t.Fatalf("handler timeout = %v, want 2s", override.handlerTimeout)
	}
}
