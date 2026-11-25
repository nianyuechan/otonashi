package logier

// Lifecycle regressions for the same-page render merge: one waiter canceling
// must not cancel an active peer, all waiters leaving must cancel and recycle
// the flight, a failure must be retried instead of cached, Stop must wake and
// drain every waiter, and a stale flight must never satisfy a newer one.

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

var (
	helpImageA = []byte{0x89, 'P', 'N', 'G', 'A'}
	helpImageB = []byte{0x89, 'P', 'N', 'G', 'B'}
)

type helpScriptedRenderer struct {
	mu       sync.Mutex
	calls    int
	requests []sdk.RenderRequest
	plan     func(call int, ctx context.Context) sdk.RenderOutcome
	started  chan int
	returned chan int
}

func newHelpScriptedRenderer(plan func(call int, ctx context.Context) sdk.RenderOutcome) *helpScriptedRenderer {
	return &helpScriptedRenderer{
		plan:     plan,
		started:  make(chan int, 32),
		returned: make(chan int, 32),
	}
}

func (r *helpScriptedRenderer) Render(ctx context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	outcome := r.RenderWithFallback(ctx, request)
	if outcome.Image == nil {
		return sdk.RenderImage{}, outcome.Err
	}
	return *outcome.Image, nil
}

func (r *helpScriptedRenderer) RenderWithFallback(ctx context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	r.mu.Lock()
	call := r.calls
	r.calls++
	r.requests = append(r.requests, request)
	r.mu.Unlock()
	r.started <- call
	outcome := r.plan(call, ctx)
	r.returned <- call
	return outcome
}

func (r *helpScriptedRenderer) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func (r *helpScriptedRenderer) snapshot() []sdk.RenderRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]sdk.RenderRequest(nil), r.requests...)
}

func helpImageOutcome(data []byte) sdk.RenderOutcome {
	image := sdk.RenderImage{Data: append([]byte(nil), data...), Width: 825, Height: 1200}
	return sdk.RenderOutcome{Image: &image}
}

func helpWaitCallStarted(t *testing.T, renderer *helpScriptedRenderer, want int) {
	t.Helper()
	select {
	case got := <-renderer.started:
		if got != want {
			t.Fatalf("render call %d started, want call %d", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("render call %d never started", want)
	}
}

func helpWaitCallReturned(t *testing.T, renderer *helpScriptedRenderer, want int) {
	t.Helper()
	select {
	case got := <-renderer.returned:
		if got != want {
			t.Fatalf("render call %d returned, want call %d", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("render call %d never returned", want)
	}
}

func helpAssertCallBlocked(t *testing.T, renderer *helpScriptedRenderer) {
	t.Helper()
	select {
	case got := <-renderer.returned:
		t.Fatalf("render call %d returned while a waiter was still active", got)
	case <-time.After(150 * time.Millisecond):
	}
}

type helpHandleResult struct {
	result sdk.Result
	err    error
}

func helpRunHandle(help *helpPlugin, ctx context.Context, sender *helpReplyRecorder, renderer *helpScriptedRenderer, group, user int64) <-chan helpHandleResult {
	done := make(chan helpHandleResult, 1)
	go func() {
		result, err := help.handle(ctx, helpInFlightContext(sender, renderer, group, user))
		done <- helpHandleResult{result: result, err: err}
	}()
	return done
}

func helpWaitHandle(t *testing.T, done <-chan helpHandleResult, label string) helpHandleResult {
	t.Helper()
	select {
	case result := <-done:
		return result
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not return", label)
		return helpHandleResult{}
	}
}

func helpWaitFlights(t *testing.T, help *helpPlugin, flights, waiters int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		gotFlights, gotWaiters := help.flows.stats()
		if gotFlights == flights && gotWaiters == waiters {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("flights=%d waiters=%d, want %d/%d", gotFlights, gotWaiters, flights, waiters)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestHelpRenderWaiterCancelKeepsLeader proves a waiter that leaves does not
// cancel the render another event is still waiting for.
func TestHelpRenderWaiterCancelKeepsLeader(t *testing.T) {
	release := make(chan struct{})
	renderer := newHelpScriptedRenderer(func(_ int, ctx context.Context) sdk.RenderOutcome {
		select {
		case <-release:
			return helpImageOutcome(helpImageA)
		case <-ctx.Done():
			return sdk.RenderOutcome{Text: "render canceled", Err: ctx.Err()}
		}
	})
	sender := &helpReplyRecorder{}
	help := NewHelp(HelpOptions{Active: helpInFlightActive(), Catalog: helpInFlightCatalog()}).(*helpPlugin)

	leader := helpRunHandle(help, context.Background(), sender, renderer, 201, 21)
	helpWaitCallStarted(t, renderer, 0)
	waiterCtx, cancelWaiter := context.WithCancel(context.Background())
	defer cancelWaiter()
	waiter := helpRunHandle(help, waiterCtx, sender, renderer, 202, 22)
	helpWaitFlights(t, help, 1, 2)

	cancelWaiter()
	result := helpWaitHandle(t, waiter, "canceling waiter")
	if !errors.Is(result.err, context.Canceled) {
		t.Fatalf("canceling waiter error = %v, want context.Canceled", result.err)
	}
	helpWaitFlights(t, help, 1, 1)
	helpAssertCallBlocked(t, renderer)

	close(release)
	result = helpWaitHandle(t, leader, "leader")
	if result.err != nil {
		t.Fatalf("leader error = %v", result.err)
	}
	if renderer.count() != 1 {
		t.Fatalf("render calls = %d, want 1", renderer.count())
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 || outgoing[0].GroupID != 201 || outgoing[0].Message[0].Data["qq"] != "21" {
		t.Fatalf("replies = %+v, want only the leader's group 201 At 21", outgoing)
	}
}

// TestHelpRenderLeaderCancelKeepsWaiter is the reverse boundary: the request
// that created the flight may leave without invalidating a waiting peer.
func TestHelpRenderLeaderCancelKeepsWaiter(t *testing.T) {
	release := make(chan struct{})
	renderer := newHelpScriptedRenderer(func(_ int, ctx context.Context) sdk.RenderOutcome {
		select {
		case <-release:
			return helpImageOutcome(helpImageA)
		case <-ctx.Done():
			return sdk.RenderOutcome{Text: "render canceled", Err: ctx.Err()}
		}
	})
	sender := &helpReplyRecorder{}
	help := NewHelp(HelpOptions{Active: helpInFlightActive(), Catalog: helpInFlightCatalog()}).(*helpPlugin)

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	defer cancelLeader()
	leader := helpRunHandle(help, leaderCtx, sender, renderer, 201, 21)
	helpWaitCallStarted(t, renderer, 0)
	waiter := helpRunHandle(help, context.Background(), sender, renderer, 202, 22)
	helpWaitFlights(t, help, 1, 2)

	cancelLeader()
	result := helpWaitHandle(t, leader, "canceling leader")
	if !errors.Is(result.err, context.Canceled) {
		t.Fatalf("canceling leader error = %v, want context.Canceled", result.err)
	}
	helpWaitFlights(t, help, 1, 1)
	helpAssertCallBlocked(t, renderer)

	close(release)
	result = helpWaitHandle(t, waiter, "waiter")
	if result.err != nil {
		t.Fatalf("waiter error = %v", result.err)
	}
	if renderer.count() != 1 {
		t.Fatalf("render calls = %d, want 1", renderer.count())
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 || outgoing[0].GroupID != 202 || outgoing[0].Message[0].Data["qq"] != "22" {
		t.Fatalf("replies = %+v, want only the waiter's group 202 At 22", outgoing)
	}
}

// TestHelpRenderAllWaitersCancelRecyclesFlight covers the last-waiter rule and
// the retry of the same page afterwards.
func TestHelpRenderAllWaitersCancelRecyclesFlight(t *testing.T) {
	firstRelease := make(chan struct{})
	renderer := newHelpScriptedRenderer(func(call int, ctx context.Context) sdk.RenderOutcome {
		if call == 0 {
			select {
			case <-firstRelease:
				return helpImageOutcome(helpImageA)
			case <-ctx.Done():
				return sdk.RenderOutcome{Text: "render canceled", Err: ctx.Err()}
			}
		}
		return helpImageOutcome(helpImageB)
	})
	sender := &helpReplyRecorder{}
	help := NewHelp(HelpOptions{Active: helpInFlightActive(), Catalog: helpInFlightCatalog()}).(*helpPlugin)

	ctxA, cancelA := context.WithCancel(context.Background())
	ctxB, cancelB := context.WithCancel(context.Background())
	first := helpRunHandle(help, ctxA, sender, renderer, 201, 21)
	helpWaitCallStarted(t, renderer, 0)
	second := helpRunHandle(help, ctxB, sender, renderer, 202, 22)
	helpWaitFlights(t, help, 1, 2)

	cancelA()
	cancelB()
	for _, waiting := range []struct {
		done  <-chan helpHandleResult
		label string
	}{{first, "first"}, {second, "second"}} {
		result := helpWaitHandle(t, waiting.done, waiting.label)
		if !errors.Is(result.err, context.Canceled) {
			t.Fatalf("%s error = %v, want context.Canceled", waiting.label, result.err)
		}
	}
	helpWaitCallReturned(t, renderer, 0)
	helpWaitFlights(t, help, 0, 0)
	if len(sender.snapshot()) != 0 {
		t.Fatalf("canceled requests sent %d replies, want none", len(sender.snapshot()))
	}

	// The next request is a new flight, not the canceled one.
	next := helpRunHandle(help, context.Background(), sender, renderer, 203, 23)
	helpWaitCallStarted(t, renderer, 1)
	result := helpWaitHandle(t, next, "next request")
	if result.err != nil {
		t.Fatalf("next request error = %v", result.err)
	}
	helpWaitFlights(t, help, 0, 0)
	outgoing := sender.snapshot()
	if len(outgoing) != 1 {
		t.Fatalf("replies = %d, want one", len(outgoing))
	}
	if outgoing[0].GroupID != 203 || outgoing[0].Message[1].Type != "image" {
		t.Fatalf("next reply = %+v, want group 203 image", outgoing[0])
	}
}

// TestHelpRenderFailureSharedThenRetried proves a failed shared render does
// not enter the cache: every waiter gets its own complete text menu, and the
// next request calls the renderer again.
func TestHelpRenderFailureSharedThenRetried(t *testing.T) {
	failRelease := make(chan struct{})
	renderer := newHelpScriptedRenderer(func(call int, ctx context.Context) sdk.RenderOutcome {
		if call == 0 {
			select {
			case <-failRelease:
				return sdk.RenderOutcome{Text: "渲染失败，已改为文字结果。"}
			case <-ctx.Done():
				return sdk.RenderOutcome{Text: "render canceled", Err: ctx.Err()}
			}
		}
		return helpImageOutcome(helpImageB)
	})
	sender := &helpReplyRecorder{}
	help := NewHelp(HelpOptions{Active: helpInFlightActive(), Catalog: helpInFlightCatalog()}).(*helpPlugin)

	first := helpRunHandle(help, context.Background(), sender, renderer, 201, 21)
	helpWaitCallStarted(t, renderer, 0)
	second := helpRunHandle(help, context.Background(), sender, renderer, 202, 22)
	helpWaitFlights(t, help, 1, 2)
	close(failRelease)
	for _, waiting := range []struct {
		done  <-chan helpHandleResult
		label string
	}{{first, "first"}, {second, "second"}} {
		result := helpWaitHandle(t, waiting.done, waiting.label)
		if result.err != nil {
			t.Fatalf("%s error = %v", waiting.label, result.err)
		}
	}
	if renderer.count() != 1 {
		t.Fatalf("render calls after shared failure = %d, want 1", renderer.count())
	}
	if entries, _ := help.images.size(); entries != 0 {
		t.Fatalf("failed render cached %d entries, want none", entries)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 2 {
		t.Fatalf("replies = %d, want one text menu per request", len(outgoing))
	}
	saw := map[int64]string{}
	for _, message := range outgoing {
		if len(message.Message) != 2 || message.Message[1].Type != "text" {
			t.Fatalf("reply = %+v, want At plus text", message)
		}
		qq, _ := message.Message[0].Data["qq"].(string)
		saw[message.GroupID] = qq
	}
	if saw[201] != "21" || saw[202] != "22" {
		t.Fatalf("failure replies = %+v, want group 201 At 21 and group 202 At 22", saw)
	}

	retry := helpRunHandle(help, context.Background(), sender, renderer, 203, 23)
	helpWaitCallStarted(t, renderer, 1)
	result := helpWaitHandle(t, retry, "retry")
	if result.err != nil {
		t.Fatalf("retry error = %v", result.err)
	}
	outgoing = sender.snapshot()
	last := outgoing[len(outgoing)-1]
	if last.GroupID != 203 || len(last.Message) != 2 || last.Message[1].Type != "image" {
		t.Fatalf("retry reply = %+v, want group 203 image", last)
	}
}

// TestHelpRenderStopWakesAndDrains verifies Stop cancels the shared render,
// returns every waiter through the closed generation and leaves no flight.
func TestHelpRenderStopWakesAndDrains(t *testing.T) {
	release := make(chan struct{})
	renderer := newHelpScriptedRenderer(func(call int, ctx context.Context) sdk.RenderOutcome {
		if call == 0 {
			select {
			case <-release:
				return helpImageOutcome(helpImageA)
			case <-ctx.Done():
				return sdk.RenderOutcome{Text: "render canceled", Err: ctx.Err()}
			}
		}
		return helpImageOutcome(helpImageB)
	})
	sender := &helpReplyRecorder{}
	help := NewHelp(HelpOptions{Active: helpInFlightActive(), Catalog: helpInFlightCatalog()}).(*helpPlugin)

	first := helpRunHandle(help, context.Background(), sender, renderer, 201, 21)
	helpWaitCallStarted(t, renderer, 0)
	second := helpRunHandle(help, context.Background(), sender, renderer, 202, 22)
	helpWaitFlights(t, help, 1, 2)

	if err := help.Stop(context.Background()); err != nil {
		t.Fatalf("Stop error = %v", err)
	}
	for _, waiting := range []struct {
		done  <-chan helpHandleResult
		label string
	}{{first, "first"}, {second, "second"}} {
		result := helpWaitHandle(t, waiting.done, waiting.label)
		if !errors.Is(result.err, errHelpRenderFlowsClosed) {
			t.Fatalf("%s error = %v, want closed flows", waiting.label, result.err)
		}
	}
	helpWaitCallReturned(t, renderer, 0)
	helpWaitFlights(t, help, 0, 0)
	if len(sender.snapshot()) != 0 {
		t.Fatalf("stopped requests sent %d replies, want none", len(sender.snapshot()))
	}
	if err := help.Stop(context.Background()); err != nil {
		t.Fatalf("second Stop error = %v", err)
	}

	// Start reopens the flows: the restarted generation may render again and
	// must not inherit the stopped flag.
	if err := help.Start(context.Background()); err != nil {
		t.Fatalf("Start after Stop error = %v", err)
	}
	restarted := helpRunHandle(help, context.Background(), sender, renderer, 203, 23)
	helpWaitCallStarted(t, renderer, 1)
	result := helpWaitHandle(t, restarted, "restarted request")
	if result.err != nil {
		t.Fatalf("restarted request error = %v", result.err)
	}
	outgoing := sender.snapshot()
	last := outgoing[len(outgoing)-1]
	if last.GroupID != 203 || len(last.Message) != 2 || last.Message[1].Type != "image" {
		t.Fatalf("restarted reply = %+v, want group 203 image", last)
	}
}

// TestHelpRenderStaleFlightCannotSatisfyNewer keeps an old render alive past
// its cancellation, then starts a new flight for the same page. The old bytes
// must neither close the new flight nor enter the cache.
func TestHelpRenderStaleFlightCannotSatisfyNewer(t *testing.T) {
	oldRelease := make(chan struct{})
	renderer := newHelpScriptedRenderer(func(call int, ctx context.Context) sdk.RenderOutcome {
		if call == 0 {
			// Deliberately ignore ctx cancellation so the stale result arrives
			// after its flight has already been recycled.
			<-oldRelease
			return helpImageOutcome(helpImageA)
		}
		return helpImageOutcome(helpImageB)
	})
	sender := &helpReplyRecorder{}
	help := NewHelp(HelpOptions{Active: helpInFlightActive(), Catalog: helpInFlightCatalog()}).(*helpPlugin)

	oldCtx, cancelOld := context.WithCancel(context.Background())
	old := helpRunHandle(help, oldCtx, sender, renderer, 201, 21)
	helpWaitCallStarted(t, renderer, 0)
	cancelOld()
	result := helpWaitHandle(t, old, "old request")
	if !errors.Is(result.err, context.Canceled) {
		t.Fatalf("old request error = %v, want context.Canceled", result.err)
	}
	helpWaitFlights(t, help, 0, 0)

	fresh := helpRunHandle(help, context.Background(), sender, renderer, 202, 22)
	helpWaitCallStarted(t, renderer, 1)
	result = helpWaitHandle(t, fresh, "fresh request")
	if result.err != nil {
		t.Fatalf("fresh request error = %v", result.err)
	}
	helpWaitCallReturned(t, renderer, 1)
	outgoing := sender.snapshot()
	if len(outgoing) != 1 {
		t.Fatalf("replies = %d, want only the fresh request", len(outgoing))
	}
	if !bytes.Equal(helpSegmentImage(t, outgoing[0].Message[1]), helpImageB) {
		t.Fatalf("fresh reply did not carry the fresh image")
	}

	close(oldRelease)
	helpWaitCallReturned(t, renderer, 0)
	helpWaitFlights(t, help, 0, 0)
	requests := renderer.snapshot()
	key := helpImageKey(requests[0].HTML, requests[0].Options)
	cached, ok := help.images.get(key)
	if !ok {
		t.Fatal("fresh image was not cached")
	}
	if !bytes.Equal(cached, helpImageB) {
		t.Fatalf("cache holds stale bytes instead of the fresh image")
	}
}

// TestHelpRenderTwoPageSecondFailureSendsOneTextMenu pins the all-or-nothing
// page behavior while two requests share both pages: page one renders once,
// page two fails once, every request gets exactly one complete text menu.
func TestHelpRenderTwoPageSecondFailureSendsOneTextMenu(t *testing.T) {
	catalog := stressHelpCatalog()
	active := helpActiveMap{"stress.plugin": true}
	pageOneRelease := make(chan struct{})
	pageTwoRelease := make(chan struct{})
	renderer := newHelpScriptedRenderer(func(call int, ctx context.Context) sdk.RenderOutcome {
		switch call {
		case 0:
			select {
			case <-pageOneRelease:
				return helpImageOutcome(helpImageA)
			case <-ctx.Done():
				return sdk.RenderOutcome{Text: "render canceled", Err: ctx.Err()}
			}
		case 1:
			select {
			case <-pageTwoRelease:
				return sdk.RenderOutcome{Text: "第二页渲染失败，已改为文字结果。"}
			case <-ctx.Done():
				return sdk.RenderOutcome{Text: "render canceled", Err: ctx.Err()}
			}
		default:
			return helpImageOutcome(helpImageB)
		}
	})
	sender := &helpReplyRecorder{}
	help := NewHelp(HelpOptions{Active: active, Catalog: catalog}).(*helpPlugin)

	probe := &sdk.Context{Event: &sdk.Event{GroupID: 300, UserID: 30}}
	if pages := helpCardPages(probe, catalog, active); len(pages) != 2 {
		t.Fatalf("stress catalogue pages = %d, want 2", len(pages))
	}

	first := helpRunHandle(help, context.Background(), sender, renderer, 301, 31)
	helpWaitCallStarted(t, renderer, 0)
	second := helpRunHandle(help, context.Background(), sender, renderer, 302, 32)
	helpWaitFlights(t, help, 1, 2)
	close(pageOneRelease)

	helpWaitCallStarted(t, renderer, 1)
	helpWaitFlights(t, help, 1, 2)
	close(pageTwoRelease)

	for _, waiting := range []struct {
		done  <-chan helpHandleResult
		label string
	}{{first, "first"}, {second, "second"}} {
		result := helpWaitHandle(t, waiting.done, waiting.label)
		if result.err != nil {
			t.Fatalf("%s error = %v", waiting.label, result.err)
		}
	}
	if renderer.count() != 2 {
		t.Fatalf("render calls = %d, want one per page", renderer.count())
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 2 {
		t.Fatalf("replies = %d, want one text menu per request", len(outgoing))
	}
	sawText := map[int64]string{}
	for _, message := range outgoing {
		if len(message.Message) != 2 || message.Message[1].Type != "text" {
			t.Fatalf("reply = %+v, want At plus one text menu", message)
		}
		text, _ := message.Message[1].Data["text"].(string)
		sawText[message.GroupID] = text
	}
	for _, group := range []int64{301, 302} {
		text := sawText[group]
		if text == "" {
			t.Fatalf("group %d received no text menu", group)
		}
		for _, want := range []string{"分组A", "分组F"} {
			if !strings.Contains(text, want) {
				t.Fatalf("group %d text misses %q\n%s", group, want, text)
			}
		}
	}
	if entries, _ := help.images.size(); entries != 1 {
		t.Fatalf("cache entries = %d, want only the successfully rendered first page", entries)
	}
}

// TestHelpRenderFlightKeySeparatesAccounts documents the explicit account
// boundary even when two accounts produce identical HTML.
func TestHelpRenderFlightKeySeparatesAccounts(t *testing.T) {
	imageKey := helpImageKey("<html></html>", sdk.RenderOptions{Width: 825, Height: 1200})
	if got, want := helpRenderFlightKey(10, imageKey), "10\x00"+imageKey; got != want {
		t.Fatalf("flight key = %q, want %q", got, want)
	}
	if helpRenderFlightKey(10, imageKey) == helpRenderFlightKey(11, imageKey) {
		t.Fatal("two accounts share one in-flight key")
	}
}

// TestHelpRenderCompletedFlightIsGenerationBound proves a successful flight
// that completed before Stop cannot be consumed after a restart, even if its
// waiter only wakes once the new generation is open.
func TestHelpRenderCompletedFlightIsGenerationBound(t *testing.T) {
	help := NewHelp(HelpOptions{Active: helpInFlightActive(), Catalog: helpInFlightCatalog()}).(*helpPlugin)
	flight, _, admitted := help.flows.join("generation")
	if !admitted {
		t.Fatal("initial generation refused a flight")
	}
	if !help.flows.finish("generation", flight, helpImageA, "", nil, nil) {
		t.Fatal("current generation did not cache its result")
	}
	if !help.flows.usable(flight) {
		t.Fatal("completed flight was not usable before Stop")
	}
	if err := help.Stop(context.Background()); err != nil {
		t.Fatalf("Stop error = %v", err)
	}
	if err := help.Start(context.Background()); err != nil {
		t.Fatalf("Start after Stop error = %v", err)
	}
	if help.flows.usable(flight) {
		t.Fatal("old generation result is still usable after restart")
	}
}

func helpSegmentImage(t *testing.T, segment sdk.Segment) []byte {
	t.Helper()
	raw, _ := segment.Data["file"].(string)
	raw = strings.TrimPrefix(raw, "base64://")
	data, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		t.Fatalf("decode image segment: %v", err)
	}
	return data
}
