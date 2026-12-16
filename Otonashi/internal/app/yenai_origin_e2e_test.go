package app

// yenai_origin_e2e_test.go runs the real plugin manager and its command
// arbiter with three origin owners (a lower-priority probe, yenai.assistant and
// yenai.state) and proves a quoted #查看原图 reaches exactly one of them.

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/yenai"
)

type originE2ESender struct {
	mu       sync.Mutex
	outgoing []message.Outgoing
	next     int64
}

func (s *originE2ESender) SendMessage(_ context.Context, out message.Outgoing) (message.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	s.outgoing = append(s.outgoing, out)
	return message.Result{MessageID: s.next}, nil
}

func (s *originE2ESender) DeleteMessage(context.Context, int64) error { return nil }

func (s *originE2ESender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.outgoing)
}

func (s *originE2ESender) dump() []message.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]message.Outgoing(nil), s.outgoing...)
}

func (s *originE2ESender) lastHasImage() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.outgoing) == 0 {
		return false
	}
	for _, segment := range s.outgoing[len(s.outgoing)-1].Message {
		if segment.Type == "image" {
			return true
		}
	}
	return false
}

// originE2EQuerier answers only the login lookup the state card needs.
type originE2EQuerier struct{}

func (originE2EQuerier) GetLoginInfo(context.Context) (sdk.LoginInfo, error) {
	return sdk.LoginInfo{UserID: 10, Nickname: "origin-bot"}, nil
}

func (originE2EQuerier) GetMessage(context.Context, int64) (sdk.MessageRecord, error) {
	return sdk.MessageRecord{}, sdk.ErrQueryUnavailable
}

func (originE2EQuerier) GetGroupMemberInfo(context.Context, int64, int64) (sdk.GroupMemberInfo, error) {
	return sdk.GroupMemberInfo{}, sdk.ErrQueryUnavailable
}

type originE2ERenderer struct{}

func (originE2ERenderer) Render(context.Context, sdk.RenderRequest) (sdk.RenderImage, error) {
	return sdk.RenderImage{}, errors.New("unused")
}

func (originE2ERenderer) RenderWithFallback(context.Context, sdk.RenderRequest) sdk.RenderOutcome {
	return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: []byte("png"), Format: "png"}}
}

// originProbe is a genuine earlier owner: it replies with its own card, records
// a receipt, and answers the shared command, so the chain has somewhere to
// yield to.
type originProbe struct{}

func (originProbe) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID: "probe.origin", Version: "1.0.0", Priority: 4000, Events: []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage, sdk.CapabilityRender},
	}
}

func (originProbe) Register(router sdk.Router) error {
	if err := router.Rule(sdk.Rule{ID: "probe.origin.card", Event: "message", Pattern: "^#probe卡$"},
		func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
			result, err := c.Reply(ctx, sdk.ImagePNG([]byte("probe-card")))
			if err != nil {
				return sdk.Stop, err
			}
			pluginkit.StoreCardOrigin(ctx, c, "probe.origin", result.MessageID, []byte("probe-original"), "image/png", true)
			return sdk.Stop, nil
		}); err != nil {
		return err
	}
	return router.Rule(sdk.Rule{ID: "probe.origin.origin", Event: "message", Pattern: pluginkit.OriginPattern},
		func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
			return pluginkit.HandleCardOriginCommand(ctx, c, true)
		})
}

func (originProbe) Start(context.Context) error { return nil }
func (originProbe) Stop(context.Context) error  { return nil }

func originBackdrop(context.Context, yenai.BackgroundImageRequest) yenai.BackgroundImage {
	return yenai.BackgroundImage{
		URI:          "data:image/jpeg;base64,AAAA",
		Original:     []byte("yenai-original"),
		OriginalMIME: "image/jpeg",
	}
}

func originCardEvent(text string, messageID int64) *event.Event {
	return &event.Event{
		Time: 1700000000, SelfID: 10, PostType: "message", MessageType: "group",
		GroupID: 200, UserID: 20, MessageID: messageID,
		Message: []message.Segment{message.Text(text)},
	}
}

func originQuoteEvent(target, messageID int64) *event.Event {
	evt := originCardEvent("#查看原图", messageID)
	evt.Message = []message.Segment{
		{Type: "reply", Data: map[string]any{"id": strconv.FormatInt(target, 10)}},
		message.Text("#查看原图"),
	}
	return evt
}

// originBareQuoteEvent builds the phone-client shape: a quoted card followed by
// "@bot " and the command typed WITHOUT the leading hash.
func originBareQuoteEvent(target, messageID int64) *event.Event {
	evt := originCardEvent("", messageID)
	evt.Message = []message.Segment{
		message.Segment{Type: "reply", Data: map[string]any{"id": strconv.FormatInt(target, 10)}},
		message.At(10),
		message.Text(" 查看原图"),
	}
	return evt
}

// originBareEvent is the bare command with no quotation at all.
func originBareEvent(messageID int64) *event.Event {
	evt := originCardEvent("", messageID)
	evt.Message = []message.Segment{message.At(10), message.Text(" 查看原图")}
	return evt
}

// TestOriginCommandChainAcrossPlugins is the multi-owner integration: the state
// card, the help slice and a lower-priority probe all own the literal, and each
// quoted card is answered exactly once by its own plugin.
func TestOriginCommandChainAcrossPlugins(t *testing.T) {
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		yenai.AssistantID: {Defaults: map[string]any{"enabled": true}},
		yenai.StateID:     {Defaults: map[string]any{"enabled": true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sender := &originE2ESender{}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{
		Policy:  sdk.Policy{Masters: map[int64][]int64{10: {20}}},
		Config:  registry,
		Querier: originE2EQuerier{},
		Render:  originE2ERenderer{},
		Stores:  storage.NewMemory(),
	})
	for _, plugin := range []sdk.Plugin{
		originProbe{},
		yenai.NewAssistantWithOptions(yenai.AssistantOptions{BackgroundImageWithOrigin: originBackdrop}),
		yenai.NewStateWithOptions(yenai.StateOptions{BackgroundImageWithOrigin: originBackdrop}),
	} {
		if err := manager.Register(plugin); err != nil {
			t.Fatalf("register %s: %v", plugin.Descriptor().ID, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := manager.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		_ = manager.Stop(stopCtx)
	})

	dispatch := func(evt *event.Event) {
		t.Helper()
		if err := manager.HandleEvent(ctx, evt); err != nil {
			t.Fatalf("handle event: %v", err)
		}
	}

	// 1) The state card answer is message 1 and records its receipt.
	dispatch(originCardEvent("#椰奶状态", 5101))
	if sender.count() != 1 {
		t.Fatalf("state card replies = %d, want 1", sender.count())
	}
	// 2) Quoting it reaches exactly one owner and returns an image.
	dispatch(originQuoteEvent(1, 5102))
	if sender.count() != 2 {
		t.Fatalf("state origin replies = %d, want exactly one more", sender.count())
	}
	if !sender.lastHasImage() {
		t.Fatalf("the state receipt did not return an image: %+v", sender.dump())
	}
	// 3) The probe card is message 3 and has its own receipt.
	dispatch(originCardEvent("#probe卡", 5103))
	if sender.count() != 3 {
		t.Fatalf("probe card replies = %d, want 3", sender.count())
	}
	// 4) Quoting it reaches the probe, again exactly once.
	dispatch(originQuoteEvent(3, 5104))
	if sender.count() != 4 {
		t.Fatalf("probe origin replies = %d, want exactly one more", sender.count())
	}
	if !sender.lastHasImage() {
		t.Fatal("the probe receipt did not return an image")
	}
	// 5) The help card is message 5; the assistant slice owns that receipt while
	// both yenai slices and the probe also own the literal.
	dispatch(originCardEvent("#椰奶帮助", 5105))
	if sender.count() != 5 {
		t.Fatalf("help card replies = %d, want 5", sender.count())
	}
	// 6) Quoting the help card reaches the assistant receipt exactly once.
	dispatch(originQuoteEvent(5, 5106))
	if sender.count() != 6 {
		t.Fatalf("help origin replies = %d, want exactly one more", sender.count())
	}
	if !sender.lastHasImage() {
		t.Fatalf("the help receipt did not return an image: %+v", sender.dump())
	}
}

// TestOriginBareFormOnlyAnswersQuotedCards is the shared-chain regression for the
// bare "查看原图" form: it must work on a quoted card and stay completely silent
// otherwise, so ordinary chatter never draws a bot reply.
func TestOriginBareFormOnlyAnswersQuotedCards(t *testing.T) {
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		yenai.AssistantID: {Defaults: map[string]any{"enabled": true}},
		yenai.StateID:     {Defaults: map[string]any{"enabled": true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sender := &originE2ESender{}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{
		Policy:  sdk.Policy{Masters: map[int64][]int64{10: {20}}},
		Config:  registry,
		Querier: originE2EQuerier{},
		Render:  originE2ERenderer{},
		Stores:  storage.NewMemory(),
	})
	for _, plugin := range []sdk.Plugin{
		originProbe{},
		yenai.NewAssistantWithOptions(yenai.AssistantOptions{BackgroundImageWithOrigin: originBackdrop}),
		yenai.NewStateWithOptions(yenai.StateOptions{BackgroundImageWithOrigin: originBackdrop}),
	} {
		if err := manager.Register(plugin); err != nil {
			t.Fatalf("register %s: %v", plugin.Descriptor().ID, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := manager.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		_ = manager.Stop(stopCtx)
	})
	dispatch := func(evt *event.Event) {
		t.Helper()
		if err := manager.HandleEvent(ctx, evt); err != nil {
			t.Fatalf("handle event: %v", err)
		}
	}

	// The probe card is message 1 and owns a receipt.
	dispatch(originCardEvent("#probe卡", 5201))
	if sender.count() != 1 {
		t.Fatalf("probe card replies = %d, want 1", sender.count())
	}
	// A quoted bare command reaches the receipt once through the real chain.
	dispatch(originBareQuoteEvent(1, 5202))
	if sender.count() != 2 {
		t.Fatalf("bare quoted replies = %d, want exactly one more", sender.count())
	}
	if !sender.lastHasImage() {
		t.Fatalf("the bare quoted command returned no image: %+v", sender.dump())
	}
	// Quoting a message nobody stored stays silent.
	dispatch(originBareQuoteEvent(999999, 5203))
	if sender.count() != 2 {
		t.Fatalf("an unknown quotation drew %d extra replies", sender.count()-2)
	}
	// The bare command with no quotation stays silent as well.
	dispatch(originBareEvent(5204))
	if sender.count() != 2 {
		t.Fatalf("a bare command without a quotation drew %d extra replies", sender.count()-2)
	}
	// The canonical form keeps its old behaviour: it explains the missing quote.
	dispatch(originCardEvent("#查看原图", 5205))
	if sender.count() != 3 {
		t.Fatalf("the canonical form without a quotation drew %d extra replies", sender.count()-2)
	}
}
