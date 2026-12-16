package memes

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// scriptedTransport answers health probes from a fixed script so a supervisor
// test can decide exactly how many probes fail before the generator recovers.
type scriptedTransport struct {
	mu      sync.Mutex
	results []error
	calls   int
}

func (t *scriptedTransport) RoundTrip(*http.Request) (*http.Response, error) {
	t.mu.Lock()
	var err error
	if t.calls < len(t.results) {
		err = t.results[t.calls]
	}
	t.calls++
	t.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(`{"version":"test"}`)),
		Header:     make(http.Header),
	}, nil
}

func newRetryTestProcess(t *testing.T, results []error) (*memeProcess, *atomic.Int32) {
	t.Helper()
	var restarts atomic.Int32
	server := &memeProcess{
		addr:          "127.0.0.1:1",
		logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		client:        &http.Client{Transport: &scriptedTransport{results: results}},
		probeInterval: 20 * time.Millisecond,
		command: func() *exec.Cmd {
			restarts.Add(1)
			return exec.Command(os.Args[0], "-test.run=TestMemeServerNoSuchTest")
		},
	}
	return server, &restarts
}

func startRetryWatch(server *memeProcess) *memeWatch {
	watch := server.beginWatch(context.Background())
	go server.watchLoop(watch)
	return watch
}

func stopRetryWatch(t *testing.T, watch *memeWatch) {
	t.Helper()
	watch.stop()
	select {
	case <-watch.doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("supervisor did not stop")
	}
}

// TestMemeGeneratorIgnoresTransientProbeFailures proves a couple of slow probes
// no longer kill a healthy generator: restarts only follow the configured
// number of consecutive failures, so a busy GIF render cannot trigger one.
func TestMemeGeneratorIgnoresTransientProbeFailures(t *testing.T) {
	failure := errors.New("probe timeout")
	server, restarts := newRetryTestProcess(t, []error{failure, failure})
	watch := startRetryWatch(server)
	time.Sleep(500 * time.Millisecond)
	stopRetryWatch(t, watch)
	if got := restarts.Load(); got != 0 {
		t.Fatalf("restarts = %d, want 0 after 2 transient probe failures", got)
	}
}

// TestMemeGeneratorRestartsAfterPersistentProbeFailures proves the threshold
// still recovers a genuinely dead generator.
func TestMemeGeneratorRestartsAfterPersistentProbeFailures(t *testing.T) {
	failure := errors.New("probe timeout")
	results := make([]error, memeProcessUnhealthyRuns)
	for i := range results {
		results[i] = failure
	}
	server, restarts := newRetryTestProcess(t, results)
	watch := startRetryWatch(server)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if restarts.Load() > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	stopRetryWatch(t, watch)
	if got := restarts.Load(); got != 1 {
		t.Fatalf("restarts = %d, want 1 after %d consecutive failures", got, memeProcessUnhealthyRuns)
	}
}
