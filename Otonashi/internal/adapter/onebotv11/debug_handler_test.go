package onebotv11

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// These adapter-level fixtures used to live in plugins/builtin/debug.go. They
// exercise the pre-SDK event/sender contract from the adapter's own package so
// builtin production code can stay on the public SDK only.
const renderCommand = "#render"

const (
	debugFixtureRenderTemplateName = "onebotv11-debug-render"
	debugFixtureRenderTemplateText = `<!doctype html><html><head><meta charset="utf-8"><title>{{.Title}}</title><style>body{font-family:sans-serif;padding:24px}h1{color:#2f6feb}</style></head><body><h1>{{.Title}}</h1><p>{{.Body}}</p></body></html>`
)

type debugRenderTemplateData struct {
	Title string
	Body  string
}

const debugFixtureMaxRenderImageBytes = 8 << 20

type debugHandler struct {
	sender   message.Sender
	reply    string
	renderer render.Renderer
}

func newDebugHandler(sender message.Sender, reply string) *debugHandler {
	return newDebugHandlerWithRenderer(sender, nil, reply)
}

func newDebugHandlerWithRenderer(sender message.Sender, renderer render.Renderer, reply string) *debugHandler {
	if reply == "" {
		reply = "[Otonashi] M1 调试回复"
	}
	return &debugHandler{sender: sender, reply: reply, renderer: renderer}
}

func (h *debugHandler) HandleEvent(ctx context.Context, evt *event.Event) error {
	if evt.PostType != "message" || (evt.MessageType != "private" && evt.MessageType != "group") {
		return nil
	}

	if h.renderer != nil && isRenderCommand(evt.Message) {
		return h.handleRender(ctx, evt)
	}

	outgoing := message.Outgoing{
		MessageType: evt.MessageType,
		UserID:      evt.UserID,
		GroupID:     evt.GroupID,
		Message:     []message.Segment{message.Text(h.reply)},
		AccountID:   evt.SelfID,
	}
	if _, err := h.sender.SendMessage(ctx, outgoing); err != nil {
		return fmt.Errorf("send debug reply: %w", err)
	}
	return nil
}

func (h *debugHandler) handleRender(ctx context.Context, evt *event.Event) error {
	htmlText, err := sdk.RenderHTMLTemplate(debugFixtureRenderTemplateName, debugFixtureRenderTemplateText, debugRenderTemplateData{
		Title: "go-yunzai render",
		Body:  "render pipeline is working",
	})
	if err != nil {
		return fmt.Errorf("render template: %w", err)
	}
	outcome := h.renderer.RenderWithFallback(ctx, render.Request{
		HTML: htmlText,
		Options: render.RenderOptions{
			Width:             640,
			Height:            360,
			DeviceScaleFactor: 1,
			WaitUntil:         "network_idle",
		},
	})

	segments := []message.Segment{message.Text(outcome.Text)}
	if outcome.Image != nil && len(outcome.Image.Data) > 0 {
		if len(outcome.Image.Data) > debugFixtureMaxRenderImageBytes {
			segments = []message.Segment{message.Text("渲染图片超过 8 MiB，已跳过发送")}
		} else {
			segments = []message.Segment{message.ImagePNG(outcome.Image.Data)}
		}
	}
	if segments[0].Type == "text" && strings.TrimSpace(segments[0].Data["text"].(string)) == "" {
		segments = []message.Segment{message.Text("图片暂时不可用")}
	}

	if _, err := h.sender.SendMessage(ctx, message.Outgoing{
		MessageType: evt.MessageType,
		UserID:      evt.UserID,
		GroupID:     evt.GroupID,
		Message:     segments,
		AccountID:   evt.SelfID,
	}); err != nil {
		return fmt.Errorf("send render reply: %w", err)
	}
	return nil
}

func isRenderCommand(segments []message.Segment) bool {
	var text strings.Builder
	for _, segment := range segments {
		if segment.Type != "text" {
			continue
		}
		value, ok := segment.Data["text"].(string)
		if ok {
			text.WriteString(value)
		}
	}
	return strings.TrimSpace(text.String()) == renderCommand
}

type debugCaptureSender struct {
	outgoing message.Outgoing
	deleted  []int64
	err      error
}

func (s *debugCaptureSender) SendMessage(_ context.Context, outgoing message.Outgoing) (message.Result, error) {
	s.outgoing = outgoing
	return message.Result{}, s.err
}

func (s *debugCaptureSender) DeleteMessage(_ context.Context, messageID int64) error {
	s.deleted = append(s.deleted, messageID)
	return s.err
}

type debugFakeRenderer struct {
	outcome render.Outcome
	request render.Request
}

func (r *debugFakeRenderer) RenderWithFallback(_ context.Context, request render.Request) render.Outcome {
	r.request = request
	return r.outcome
}

func TestDebugHandlerRenderCommandSendsImage(t *testing.T) {
	sender := &debugCaptureSender{}
	renderer := &debugFakeRenderer{outcome: render.Outcome{
		Image: &render.Image{Data: []byte("png-data")},
	}}
	handler := newDebugHandlerWithRenderer(sender, renderer, "固定回复")

	err := handler.HandleEvent(context.Background(), &event.Event{
		PostType:    "message",
		MessageType: "group",
		GroupID:     2001,
		Message:     []message.Segment{message.Text(" #render ")},
	})
	if err != nil {
		t.Fatalf("HandleEvent() error = %v", err)
	}
	if renderer.request.Options.Width != 640 || renderer.request.Options.Height != 360 {
		t.Fatalf("unexpected render request: %+v", renderer.request)
	}
	if sender.outgoing.MessageType != "group" || sender.outgoing.GroupID != 2001 {
		t.Fatalf("unexpected outgoing target: %+v", sender.outgoing)
	}
	if len(sender.outgoing.Message) != 1 || sender.outgoing.Message[0].Type != "image" {
		t.Fatalf("unexpected outgoing message: %+v", sender.outgoing.Message)
	}
	if got := sender.outgoing.Message[0].Data["file"]; got != "base64://cG5nLWRhdGE=" {
		t.Fatalf("unexpected image file: %#v", got)
	}
}

func TestDebugHandlerRenderFailureSendsFallbackText(t *testing.T) {
	sender := &debugCaptureSender{}
	renderer := &debugFakeRenderer{outcome: render.Outcome{
		Text: "图片暂时不可用：渲染超时，请稍后重试。",
		Err:  errors.New("timeout"),
	}}
	handler := newDebugHandlerWithRenderer(sender, renderer, "固定回复")

	if err := handler.HandleEvent(context.Background(), &event.Event{
		PostType:    "message",
		MessageType: "private",
		UserID:      1001,
		Message:     []message.Segment{message.Text(renderCommand)},
	}); err != nil {
		t.Fatalf("HandleEvent() error = %v", err)
	}
	if len(sender.outgoing.Message) != 1 || sender.outgoing.Message[0].Type != "text" {
		t.Fatalf("unexpected fallback message: %+v", sender.outgoing.Message)
	}
	if sender.outgoing.Message[0].Data["text"] != renderer.outcome.Text {
		t.Fatalf("fallback text = %#v, want %q", sender.outgoing.Message[0].Data["text"], renderer.outcome.Text)
	}
}

func TestDebugHandlerSkipsOversizedRenderImage(t *testing.T) {
	sender := &debugCaptureSender{}
	renderer := &debugFakeRenderer{outcome: render.Outcome{
		Image: &render.Image{Data: make([]byte, debugFixtureMaxRenderImageBytes+1)},
	}}
	handler := newDebugHandlerWithRenderer(sender, renderer, "固定回复")

	if err := handler.HandleEvent(context.Background(), &event.Event{
		PostType:    "message",
		MessageType: "private",
		UserID:      1001,
		Message:     []message.Segment{message.Text(renderCommand)},
	}); err != nil {
		t.Fatalf("HandleEvent() error = %v", err)
	}
	if len(sender.outgoing.Message) != 1 || sender.outgoing.Message[0].Type != "text" {
		t.Fatalf("oversized image was sent: %+v", sender.outgoing.Message)
	}
	if sender.outgoing.Message[0].Data["text"] != "渲染图片超过 8 MiB，已跳过发送" {
		t.Fatalf("unexpected oversized-image reply: %#v", sender.outgoing.Message[0].Data["text"])
	}
}

func TestDebugHandlerNormalMessageKeepsFixedReply(t *testing.T) {
	sender := &debugCaptureSender{}
	renderer := &debugFakeRenderer{outcome: render.Outcome{Image: &render.Image{Data: []byte("unused")}}}
	handler := newDebugHandlerWithRenderer(sender, renderer, "固定回复")

	if err := handler.HandleEvent(context.Background(), &event.Event{
		PostType:    "message",
		MessageType: "private",
		UserID:      1001,
		Message:     []message.Segment{message.Text("普通消息")},
	}); err != nil {
		t.Fatalf("HandleEvent() error = %v", err)
	}
	if len(sender.outgoing.Message) != 1 || sender.outgoing.Message[0].Type != "text" || sender.outgoing.Message[0].Data["text"] != "固定回复" {
		t.Fatalf("unexpected fixed reply: %+v", sender.outgoing.Message)
	}
	if renderer.request.HTML != "" {
		t.Fatal("renderer was called for a normal message")
	}
}
