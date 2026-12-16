package memes

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMemeProcessStartHonorsContextCancellation(t *testing.T) {
	blocking := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		<-request.Context().Done()
	}))
	defer blocking.Close()
	addr := strings.TrimPrefix(blocking.URL, "http://")
	process := &memeProcess{
		addr:          addr,
		logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		client:        &http.Client{Timeout: memeProcessStartTimeout},
		probeInterval: 20 * time.Millisecond,
		command: func() *exec.Cmd {
			t.Fatal("unreachable probe should cancel before launching the generator")
			return nil
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	err := process.start(ctx)
	elapsed := time.Since(started)
	if err == nil {
		t.Fatal("start returned nil after context cancellation")
	}
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		t.Fatalf("start error = %v, want context cancellation", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("start took %v after cancellation, want immediate return (<2s, well below 25s)", elapsed)
	}
	if process.currentWatch() != nil {
		t.Fatal("cancelled start installed a supervisor watch")
	}
}

type cancelTestTransport struct {
	mu           sync.Mutex
	calls        int
	blockStarted chan struct{}
	release      chan struct{}
	blockOnce    sync.Once

	active    atomic.Int64
	maxActive atomic.Int64
}

func (t *cancelTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	active := t.active.Add(1)
	for {
		current := t.maxActive.Load()
		if active <= current || t.maxActive.CompareAndSwap(current, active) {
			break
		}
	}
	defer t.active.Add(-1)
	t.mu.Lock()
	t.calls++
	call := t.calls
	t.mu.Unlock()
	if call == 2 {
		t.blockOnce.Do(func() { close(t.blockStarted) })
		select {
		case <-t.release:
		case <-time.After(5 * time.Second):
		}
		return nil, errors.New("blocked probe released")
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(`{"version":"test"}`)),
		Header:     make(http.Header),
	}, nil
}

func TestMemeSupervisorStopTimeoutAndRestartDoNotOverlap(t *testing.T) {
	transport := &cancelTestTransport{
		blockStarted: make(chan struct{}),
		release:      make(chan struct{}),
	}
	var launches atomic.Int32
	process := &memeProcess{
		addr:          "127.0.0.1:1",
		logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		client:        &http.Client{Transport: transport, Timeout: 5 * time.Second},
		probeInterval: 10 * time.Millisecond,
		command: func() *exec.Cmd {
			launches.Add(1)
			return exec.Command(os.Args[0], "-test.run=TestMemeServerNoSuchTest")
		},
	}
	if err := process.start(context.Background()); err != nil {
		t.Fatalf("start first watch: %v", err)
	}
	select {
	case <-transport.blockStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("watch probe never blocked")
	}
	firstWatch := process.currentWatch()
	if firstWatch == nil {
		t.Fatal("no watch installed")
	}

	pluginInstance := New(Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}).(*plugin)
	pluginInstance.server = process
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	stopErr := pluginInstance.Stop(shortCtx)
	shortCancel()
	if !errors.Is(stopErr, context.DeadlineExceeded) {
		t.Fatalf("plugin Stop = %v, want context.DeadlineExceeded", stopErr)
	}
	if process.currentWatch() != firstWatch {
		t.Fatal("timed-out stop detached the still-running watch without waiting")
	}

	restartCtx, restartCancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	restartErr := process.start(restartCtx)
	restartCancel()
	if !errors.Is(restartErr, context.DeadlineExceeded) {
		t.Fatalf("start while previous probe blocked = %v, want context.DeadlineExceeded", restartErr)
	}
	if process.currentWatch() != firstWatch {
		t.Fatal("second start created a concurrent watch before the first exited")
	}

	close(transport.release)
	select {
	case <-firstWatch.doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("released first watch did not exit")
	}

	if err := process.start(context.Background()); err != nil {
		t.Fatalf("start after first watch exited: %v", err)
	}
	secondWatch := process.currentWatch()
	if secondWatch == nil || secondWatch == firstWatch {
		t.Fatal("restart did not install a fresh watch generation")
	}
	stopCtx, stopCancel := context.WithTimeout(context.Background(), time.Second)
	defer stopCancel()
	if err := process.stop(stopCtx); err != nil {
		t.Fatalf("clean stop = %v want nil", err)
	}
	if process.currentWatch() != nil {
		t.Fatal("clean stop left a watch registered")
	}
	if launches.Load() != 0 {
		t.Fatalf("unexpected generator launches = %d", launches.Load())
	}
	if maxActive := transport.maxActive.Load(); maxActive > 1 {
		t.Fatalf("observed %d concurrent probes, want at most 1", maxActive)
	}
}
