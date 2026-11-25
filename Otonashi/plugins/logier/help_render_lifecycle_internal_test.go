package logier

// Deterministic lifecycle regressions for the completed-flight context release
// and render-worker panic isolation. Before the fix the first test fails
// because a normally finished flight keeps its child context registered on the
// plugin lifetime context until Stop; the second test terminates the test
// process because a renderer panic escapes the worker goroutine.

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func helpWaitFlightDone(t *testing.T, flight *helpRenderFlight) {
	t.Helper()
	select {
	case <-flight.done:
	case <-time.After(5 * time.Second):
		t.Fatal("flight did not publish its result")
	}
}

func helpAssertFlightContextReleased(t *testing.T, flight *helpRenderFlight) {
	t.Helper()
	if err := flight.ctx.Err(); err != context.Canceled {
		t.Fatalf("flight context err = %v after completion, want context.Canceled before Stop", err)
	}
}

// TestHelpRenderFinishReleasesContextBeforeStop covers the three ways a flight
// can finish: a rendered image, a readable render failure, and a cache hit
// found after the leader joined. In every case the waiters must still receive
// the published result, while the flight's child context must already be
// canceled without waiting for Stop.
func TestHelpRenderFinishReleasesContextBeforeStop(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		flows := newHelpRenderFlows(nil)
		defer flows.close()
		release := make(chan struct{})
		flight, leader, admitted := flows.join("success")
		if !admitted || !leader {
			t.Fatalf("initial join = (%v, %v), want leader admitted", leader, admitted)
		}
		if !flows.start(flight, func(context.Context) {
			<-release
			flows.finish("success", flight, helpImageA, "", nil, nil)
		}) {
			t.Fatal("start refused an open flow")
		}
		peer, peerLeader, peerAdmitted := flows.join("success")
		if !peerAdmitted || peerLeader || peer != flight {
			t.Fatalf("peer join = (%v, %v, same=%v), want waiter on the same flight", peerLeader, peerAdmitted, peer == flight)
		}
		if flights, waiters := flows.stats(); flights != 1 || waiters != 2 {
			t.Fatalf("before release: flights=%d waiters=%d, want 1/2", flights, waiters)
		}
		close(release)
		helpWaitFlightDone(t, flight)
		if !bytes.Equal(flight.image, helpImageA) || flight.err != nil {
			t.Fatalf("published result = (%x, %v), want the shared image and no error", flight.image, flight.err)
		}
		helpAssertFlightContextReleased(t, flight)
		flows.leave(peer)
		flows.leave(flight)
		if flights, waiters := flows.stats(); flights != 0 || waiters != 0 {
			t.Fatalf("after waiters leave: flights=%d waiters=%d, want 0/0", flights, waiters)
		}
	})

	t.Run("render failure", func(t *testing.T) {
		flows := newHelpRenderFlows(nil)
		defer flows.close()
		release := make(chan struct{})
		cached := 0
		flight, leader, admitted := flows.join("failure")
		if !admitted || !leader {
			t.Fatalf("initial join = (%v, %v), want leader admitted", leader, admitted)
		}
		if !flows.start(flight, func(context.Context) {
			<-release
			flows.finish("failure", flight, nil, "渲染失败，已改为文字结果。", nil, func([]byte) {
				cached++
			})
		}) {
			t.Fatal("start refused an open flow")
		}
		peer, peerLeader, peerAdmitted := flows.join("failure")
		if !peerAdmitted || peerLeader || peer != flight {
			t.Fatalf("peer join = (%v, %v, same=%v), want waiter on the same flight", peerLeader, peerAdmitted, peer == flight)
		}
		close(release)
		helpWaitFlightDone(t, flight)
		if flight.err != nil || flight.image != nil || flight.text != "渲染失败，已改为文字结果。" {
			t.Fatalf("published failure = (%v, %x, %q), want text fallback", flight.err, flight.image, flight.text)
		}
		if cached != 0 {
			t.Fatalf("failed flight cached %d images, want none", cached)
		}
		helpAssertFlightContextReleased(t, flight)
		flows.leave(peer)
		flows.leave(flight)
	})

	t.Run("cache hit after join", func(t *testing.T) {
		flows := newHelpRenderFlows(nil)
		defer flows.close()
		flight, leader, admitted := flows.join("cache")
		if !admitted || !leader {
			t.Fatalf("initial join = (%v, %v), want leader admitted", leader, admitted)
		}
		peer, peerLeader, peerAdmitted := flows.join("cache")
		if !peerAdmitted || peerLeader || peer != flight {
			t.Fatalf("peer join = (%v, %v, same=%v), want waiter on the same flight", peerLeader, peerAdmitted, peer == flight)
		}
		// The leader found the page in the image cache after joining, so it
		// publishes those bytes without starting a render goroutine.
		flows.finish("cache", flight, helpImageA, "", nil, nil)
		helpWaitFlightDone(t, flight)
		if !bytes.Equal(flight.image, helpImageA) || flight.err != nil {
			t.Fatalf("published cache hit = (%x, %v), want the cached image", flight.image, flight.err)
		}
		helpAssertFlightContextReleased(t, flight)
		flows.leave(peer)
		flows.leave(flight)
	})
}

// TestHelpRenderPanicIsolatedFromProcess requires the render worker to end its
// flight through the normal error result instead of letting the panic escape
// the goroutine and terminate the process. Both waiters must return, the
// failed page must not be cached, and a later request must retry. The fixed
// diagnostic is logged, while the panic value stays out of both the log and the
// error the handler receives.
func TestHelpRenderPanicIsolatedFromProcess(t *testing.T) {
	const panicValue = "synthetic render panic: must-not-be-logged"
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelError}))
	release := make(chan struct{})
	renderer := newHelpScriptedRenderer(func(call int, _ context.Context) sdk.RenderOutcome {
		if call == 0 {
			<-release
			panic(panicValue)
		}
		return helpImageOutcome(helpImageB)
	})
	sender := &helpReplyRecorder{}
	help := NewHelp(HelpOptions{Active: helpInFlightActive(), Catalog: helpInFlightCatalog(), Logger: logger}).(*helpPlugin)

	first := helpRunHandle(help, context.Background(), sender, renderer, 201, 21)
	helpWaitCallStarted(t, renderer, 0)
	second := helpRunHandle(help, context.Background(), sender, renderer, 202, 22)
	helpWaitFlights(t, help, 1, 2)
	close(release)

	firstResult := helpWaitHandle(t, first, "first")
	secondResult := helpWaitHandle(t, second, "second")
	if !errors.Is(firstResult.err, errHelpRenderPanicked) || !errors.Is(secondResult.err, errHelpRenderPanicked) {
		t.Fatalf("panic results = (%v, %v), want both waiters to end with errHelpRenderPanicked", firstResult.err, secondResult.err)
	}
	if strings.Contains(logs.String(), panicValue) {
		t.Fatalf("panic diagnostic leaked the recovered value:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "help render panicked") {
		t.Fatalf("panic diagnostic missing the fixed message:\n%s", logs.String())
	}
	if strings.Contains(firstResult.err.Error(), panicValue) {
		t.Fatalf("waiter error leaked the panic value: %v", firstResult.err)
	}
	if renderer.count() != 1 {
		t.Fatalf("render calls after panic = %d, want 1", renderer.count())
	}
	if entries, _ := help.images.size(); entries != 0 {
		t.Fatalf("panicked render cached %d entries, want none", entries)
	}
	if len(sender.snapshot()) != 0 {
		t.Fatalf("panicked requests sent %d replies, want none", len(sender.snapshot()))
	}

	retry := helpRunHandle(help, context.Background(), sender, renderer, 203, 23)
	helpWaitCallStarted(t, renderer, 1)
	result := helpWaitHandle(t, retry, "retry")
	if result.err != nil {
		t.Fatalf("retry error = %v", result.err)
	}
	outgoing := sender.snapshot()
	last := outgoing[len(outgoing)-1]
	if last.GroupID != 203 || len(last.Message) != 2 || last.Message[1].Type != "image" {
		t.Fatalf("retry reply = %+v, want group 203 image", last)
	}

	stopped := make(chan error, 1)
	go func() { stopped <- help.Stop(context.Background()) }()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatalf("Stop error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not complete after a panicked render")
	}
}
