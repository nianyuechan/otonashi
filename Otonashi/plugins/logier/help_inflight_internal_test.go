package logier

// This file pins the same-page cold-cache contract behind the 2026-11-18 help
// sweep. The renderer blocks so two later requests with the same account and
// the same visible menu can enter while the first is still rendering. The test
// records exactly what crosses the SDK boundary: the HTML, the complete render
// options and the number of calls. It proves one render serves all three
// waiters while each request keeps its own target and reply.

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// helpBlockingRenderer parks every RenderWithFallback call until release. That
// makes the cold window deterministic: the cache is still empty when each
// overlapping request reaches the renderer, so the measured call count is the
// real number of duplicate renders, not a scheduling accident.
type helpBlockingRenderer struct {
	mu       sync.Mutex
	requests []sdk.RenderRequest
	image    []byte

	started chan struct{}
	release chan struct{}
}

func newHelpBlockingRenderer() *helpBlockingRenderer {
	return &helpBlockingRenderer{
		image:   []byte{0x89, 'P', 'N', 'G'},
		started: make(chan struct{}, 8),
		release: make(chan struct{}),
	}
}

func (r *helpBlockingRenderer) Render(ctx context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	r.record(request)
	return sdk.RenderImage{Data: r.image, Width: 825, Height: 1278}, nil
}

func (r *helpBlockingRenderer) RenderWithFallback(ctx context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	r.record(request)
	r.started <- struct{}{}
	select {
	case <-r.release:
	case <-ctx.Done():
		return sdk.RenderOutcome{Text: "render canceled", Err: ctx.Err()}
	}
	image := sdk.RenderImage{Data: r.image, Width: 825, Height: 1278}
	return sdk.RenderOutcome{Image: &image}
}

func (r *helpBlockingRenderer) record(request sdk.RenderRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, request)
}

func (r *helpBlockingRenderer) snapshot() []sdk.RenderRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]sdk.RenderRequest(nil), r.requests...)
}

func (r *helpBlockingRenderer) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}

// helpReplyRecorder captures every outgoing reply so the test can prove each
// overlapping request keeps its own target and At segment.
type helpReplyRecorder struct {
	mu       sync.Mutex
	outgoing []sdk.Outgoing
}

func (r *helpReplyRecorder) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.outgoing = append(r.outgoing, outgoing)
	return sdk.SendResult{MessageID: int64(len(r.outgoing))}, nil
}

func (r *helpReplyRecorder) DeleteMessage(context.Context, int64) error { return nil }

func (r *helpReplyRecorder) snapshot() []sdk.Outgoing {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]sdk.Outgoing(nil), r.outgoing...)
}

func helpInFlightContext(sender sdk.Sender, renderer sdk.Renderer, groupID, userID int64) *sdk.Context {
	return &sdk.Context{
		Event: &sdk.Event{
			PostType: "message", MessageType: "group", SelfID: 10,
			GroupID: groupID, UserID: userID,
		},
		Sender:  sender,
		Render:  renderer,
		Runtime: sdk.RuntimeContext{AccountID: 10, GroupID: groupID, UserID: userID, MessageType: "group"},
	}
}

func helpInFlightCatalog() []HelpGroup {
	return []HelpGroup{{
		Name: "测试",
		Items: []HelpItem{
			{Title: "#签到", Desc: "每日签到", PluginID: SignPluginID, Icon: 7},
			{Title: "#运势", Desc: "今日运势", PluginID: FortunePluginID, Icon: 8},
		},
	}}
}

func helpInFlightActive() HelpAvailability {
	return helpActiveMap{SignPluginID: true, FortunePluginID: true}
}

// TestHelpSamePageColdCacheRendersOnce pins both halves of the contract:
// three overlapping cold requests with the same account and menu must join one
// render, and each request still receives its own At plus image. The renderer
// stays parked until all three waiters are attached, so a regression to
// per-request rendering cannot pass by finishing early.
func TestHelpSamePageColdCacheRendersOnce(t *testing.T) {
	renderer := newHelpBlockingRenderer()
	sender := &helpReplyRecorder{}
	plugin := NewHelp(HelpOptions{Active: helpInFlightActive(), Catalog: helpInFlightCatalog()})
	help := plugin.(*helpPlugin)

	firstDone := make(chan error, 1)
	go func() {
		_, err := help.handle(context.Background(), helpInFlightContext(sender, renderer, 201, 21))
		firstDone <- err
	}()
	select {
	case <-renderer.started:
	case <-time.After(5 * time.Second):
		t.Fatal("first request never reached the renderer")
	}

	type result struct {
		group int64
		user  int64
		err   error
	}
	later := make(chan result, 2)
	for _, target := range []struct{ group, user int64 }{{202, 22}, {203, 23}} {
		go func(group, user int64) {
			_, err := help.handle(context.Background(), helpInFlightContext(sender, renderer, group, user))
			later <- result{group: group, user: user, err: err}
		}(target.group, target.user)
	}
	waitHelpFlightWaiters(t, help, 3)

	requests := renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("render calls = %d, want 1: three cold requests for the same page must share one render", len(requests))
	}

	close(renderer.release)
	select {
	case err := <-firstDone:
		if err != nil {
			t.Fatalf("first request error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first request did not finish after the renderer was released")
	}
	for i := 0; i < 2; i++ {
		select {
		case got := <-later:
			if got.err != nil {
				t.Fatalf("overlapping request group=%d user=%d error = %v", got.group, got.user, got.err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("overlapping request did not finish after the renderer was released")
		}
	}

	outgoing := sender.snapshot()
	if len(outgoing) != 3 {
		t.Fatalf("replies = %d, want one per request", len(outgoing))
	}
	sawGroups := make(map[int64]int64, len(outgoing))
	for _, message := range outgoing {
		if message.MessageType != "group" || len(message.Message) != 2 {
			t.Fatalf("reply = %+v, want an At plus one image", message)
		}
		if message.Message[0].Type != "at" || message.Message[1].Type != "image" {
			t.Fatalf("reply segments = %+v, want At then image", message.Message)
		}
		qq, _ := message.Message[0].Data["qq"].(string)
		userID, err := strconv.ParseInt(qq, 10, 64)
		if err != nil {
			t.Fatalf("At target = %q: %v", qq, err)
		}
		if previous, ok := sawGroups[message.GroupID]; ok {
			t.Fatalf("group %d received two replies (users %d and %d)", message.GroupID, previous, userID)
		}
		sawGroups[message.GroupID] = userID
	}
	for _, target := range []struct{ group, user int64 }{{201, 21}, {202, 22}, {203, 23}} {
		if sawGroups[target.group] != target.user {
			t.Fatalf("group %d replied to %d, want %d", target.group, sawGroups[target.group], target.user)
		}
	}
	if flights, waiters := help.flows.stats(); flights != 0 || waiters != 0 {
		t.Fatalf("after the batch: flights=%d waiters=%d, want both zero", flights, waiters)
	}

	// A warm request must not touch the renderer again, and it still carries
	// its own target.
	before := renderer.count()
	if _, err := help.handle(context.Background(), helpInFlightContext(sender, renderer, 204, 24)); err != nil {
		t.Fatalf("warm request error = %v", err)
	}
	if after := renderer.count(); after != before {
		t.Fatalf("warm request reached the renderer: %d -> %d calls", before, after)
	}
	outgoing = sender.snapshot()
	last := outgoing[len(outgoing)-1]
	if last.GroupID != 204 || len(last.Message) != 2 ||
		last.Message[0].Data["qq"] != "24" || last.Message[1].Type != "image" {
		t.Fatalf("warm reply = %+v, want group 204 At 24 image", last)
	}
}

func waitHelpFlightWaiters(t *testing.T, plugin *helpPlugin, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		flights, waiters := plugin.flows.stats()
		if flights == 1 && waiters == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("in-flight flights=%d waiters=%d, want 1 flight with %d waiters", flights, waiters, want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestHelpSamePageCacheKeySeparatesDifferentMenus is the control: the cache
// key is the finished HTML plus options, so different same-height menus must
// miss rather than reuse each other's PNG.
func TestHelpSamePageCacheKeySeparatesDifferentMenus(t *testing.T) {
	renderer := newHelpBlockingRenderer()
	close(renderer.release)
	sender := &helpReplyRecorder{}
	catalog := helpInFlightCatalog()
	catalog[0].Items = append(catalog[0].Items, HelpItem{Title: "#塔罗", Desc: "离线抽牌", PluginID: TarotPluginID, Icon: 13})
	plugin := NewHelp(HelpOptions{
		Active:  helpSameSizeAvailability{},
		Catalog: catalog,
	})

	full := helpInFlightContext(sender, renderer, 201, 21)
	small := helpInFlightContext(sender, renderer, 202, 22)
	if _, err := plugin.(*helpPlugin).handle(context.Background(), full); err != nil {
		t.Fatal(err)
	}
	if _, err := plugin.(*helpPlugin).handle(context.Background(), small); err != nil {
		t.Fatal(err)
	}
	requests := renderer.snapshot()
	if len(requests) != 2 {
		t.Fatalf("render calls = %d, want 2 for two different menus", len(requests))
	}
	if requests[0].HTML == requests[1].HTML {
		t.Fatal("a disabled plugin did not change the help HTML")
	}
	if requests[0].Options != requests[1].Options {
		t.Fatalf("same-shaped pages used different options: %+v vs %+v", requests[0].Options, requests[1].Options)
	}
	if requests[0].HTML == requests[1].HTML || helpImageKey(requests[0].HTML, requests[0].Options) == helpImageKey(requests[1].HTML, requests[1].Options) {
		t.Fatal("different menus produced the same cache key")
	}

	// Both pages are now warm; neither may render again.
	before := renderer.count()
	if _, err := plugin.(*helpPlugin).handle(context.Background(), full); err != nil {
		t.Fatal(err)
	}
	if _, err := plugin.(*helpPlugin).handle(context.Background(), small); err != nil {
		t.Fatal(err)
	}
	if after := renderer.count(); after != before {
		t.Fatalf("warm different menus reached the renderer: %d -> %d", before, after)
	}
}

type helpSameSizeAvailability struct{}

func (helpSameSizeAvailability) Active(pluginID string, _, groupID int64) bool {
	switch pluginID {
	case SignPluginID:
		return groupID == 201
	case FortunePluginID:
		return true
	case TarotPluginID:
		return groupID == 202
	default:
		return false
	}
}
