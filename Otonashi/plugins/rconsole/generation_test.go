package rconsole

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type generationBlockingSender struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *generationBlockingSender) SendMessage(context.Context, sdk.Outgoing) (sdk.SendResult, error) {
	s.once.Do(func() { close(s.started) })
	<-s.release
	return sdk.SendResult{MessageID: 1}, nil
}

func (s *generationBlockingSender) DeleteMessage(context.Context, int64) error { return nil }

type generationCaptureSender struct {
	ch chan sdk.Outgoing
}

func (s *generationCaptureSender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.ch <- outgoing
	return sdk.SendResult{MessageID: 2}, nil
}

func (s *generationCaptureSender) DeleteMessage(context.Context, int64) error { return nil }

type generationFailTransport struct{ delay time.Duration }

func (t generationFailTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	timer := time.NewTimer(t.delay)
	defer timer.Stop()
	select {
	case <-req.Context().Done():
		return nil, req.Context().Err()
	case <-timer.C:
		return nil, errors.New("offline generation test transport")
	}
}

func newGenerationTestPlugin(t *testing.T) *plugin {
	t.Helper()
	if t == nil {
		panic("test required")
	}
	fetcher := func(ctx context.Context, _ string) ([]byte, error) {
		timer := time.NewTimer(2 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			return nil, errors.New("offline generation test fetcher")
		}
	}
	instance := New(Options{
		HTTPClient:           &http.Client{Transport: generationFailTransport{delay: 2 * time.Millisecond}},
		DouyinHTTPClient:     &http.Client{Transport: generationFailTransport{delay: 2 * time.Millisecond}},
		APIBase:              "http://127.0.0.1:1",
		XHHAPIBase:           "http://127.0.0.1:1",
		NeteaseAPIBase:       "http://127.0.0.1:1",
		XHSImageFetcher:      fetcher,
		MiyousheImageFetcher: fetcher,
		TempDir:              t.TempDir(),
		Logger:               slog.New(slog.NewTextHandler(io.Discard, nil)),
		Workers:              1,
		QueueSize:            8,
	}).(*plugin)
	if instance.setupErr != nil {
		t.Fatalf("plugin setup: %v", instance.setupErr)
	}
	return instance
}

func TestStopTimeoutIsolatesOldGenerationFromRestart(t *testing.T) {
	instance := newGenerationTestPlugin(t)
	if err := instance.Start(context.Background()); err != nil {
		t.Fatalf("Start first generation: %v", err)
	}
	oldGen := instance.activeGeneration()
	if oldGen == nil {
		t.Fatal("first generation is not active")
	}
	oldSender := &generationBlockingSender{started: make(chan struct{}), release: make(chan struct{})}
	meta := videoMeta{BVID: "BV1xx411c7mD", URL: "https://www.bilibili.com/video/BV1xx411c7mD"}
	if !instance.enqueue(videoJob{
		sender:   oldSender,
		outgoing: sdk.Outgoing{AccountID: 10001, GroupID: 20001},
		meta:     meta, maxBytes: 1 << 20,
	}) {
		t.Fatal("old generation job was not queued")
	}
	select {
	case <-oldSender.started:
	case <-time.After(2 * time.Second):
		t.Fatal("old generation worker did not reach the blocking send")
	}

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	stopErr := instance.Stop(stopCtx)
	stopCancel()
	if !errors.Is(stopErr, context.DeadlineExceeded) {
		t.Fatalf("first Stop = %v, want context.DeadlineExceeded", stopErr)
	}
	if err := instance.Start(context.Background()); err != nil {
		t.Fatalf("Start second generation after timed-out Stop: %v", err)
	}
	newGen := instance.activeGeneration()
	if newGen == nil || newGen == oldGen {
		t.Fatal("restart did not create a fresh generation")
	}
	if newGen.jobs == oldGen.jobs || newGen.ctx == oldGen.ctx {
		t.Fatal("new generation shares queues or context with the retired one")
	}

	// Queue an old-generation prefetch with a temp file while its worker is
	// still stuck; once released, the retired generation's drain must clean it.
	tempFile, err := os.CreateTemp(t.TempDir(), "rconsole-old-*.mp4")
	if err != nil {
		t.Fatal(err)
	}
	tempPath := tempFile.Name()
	if _, err := tempFile.Write([]byte("temp-video")); err != nil {
		t.Fatal(err)
	}
	_ = tempFile.Close()
	oldPrefetch := &douyinPrefetch{done: make(chan struct{}), cancel: func() {}}
	oldPrefetch.result.videoPath = tempPath
	close(oldPrefetch.done)
	oldGen.douyinJobs <- douyinJob{prefetch: oldPrefetch}

	newSender := &generationCaptureSender{ch: make(chan sdk.Outgoing, 1)}
	if !instance.enqueue(videoJob{
		sender:   newSender,
		outgoing: sdk.Outgoing{AccountID: 10001, GroupID: 20001},
		meta:     meta, maxBytes: 1 << 20,
	}) {
		t.Fatal("new generation job was not queued")
	}
	select {
	case <-newSender.ch:
	case <-time.After(2 * time.Second):
		t.Fatal("new generation did not process its own job while old generation was blocked")
	}

	close(oldSender.release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(tempPath); errors.Is(err, os.ErrNotExist) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(tempPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("retired generation prefetch temp file leaked: %v", err)
	}

	secondStopCtx, secondStopCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer secondStopCancel()
	if err := instance.Stop(secondStopCtx); err != nil {
		t.Fatalf("second Stop = %v, want nil", err)
	}
}

func TestPrefetchStartConcurrentStopHasNoWaitGroupRace(t *testing.T) {
	instance := newGenerationTestPlugin(t)
	for round := 0; round < 15; round++ {
		if err := instance.Start(context.Background()); err != nil {
			t.Fatalf("round %d Start: %v", round, err)
		}
		startGate := make(chan struct{})
		stopDone := make(chan error, 1)
		go func() {
			<-startGate
			stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			stopDone <- instance.Stop(stopCtx)
		}()
		var prefetchWG sync.WaitGroup
		for index := 0; index < 9; index++ {
			prefetchWG.Add(1)
			go func(index int) {
				defer prefetchWG.Done()
				<-startGate
				var done <-chan struct{}
				switch index % 3 {
				case 0:
					prefetch := instance.startDouyinPrefetch(context.Background(), douyinMeta{
						MediaType: "note",
						Images:    []string{"https://example.invalid/a.png"},
					})
					done = prefetch.done
				case 1:
					prefetch := instance.startXhsPrefetch(context.Background(), xhsMeta{
						NoteType: "normal",
						Images:   []string{"https://example.invalid/a.png"},
					}, 0)
					done = prefetch.done
				case 2:
					prefetch := instance.startMiyoushePrefetch(context.Background(), miyousheMeta{
						PostID: "1",
						Images: []string{"https://example.invalid/a.png"},
					}, 0)
					done = prefetch.done
				}
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					t.Errorf("round %d prefetch %d did not finish", round, index)
				}
			}(index)
		}
		close(startGate)
		if err := <-stopDone; err != nil {
			t.Fatalf("round %d Stop = %v, want nil", round, err)
		}
		prefetchWG.Wait()
		if instance.activeGeneration() != nil {
			t.Fatalf("round %d generation still active after Stop", round)
		}
	}
}
