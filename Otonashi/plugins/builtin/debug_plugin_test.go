package builtin

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type debugTestRule struct {
	rule    sdk.Rule
	handler sdk.HandlerFunc
}

type debugTestRouter struct {
	rules []debugTestRule
}

func (r *debugTestRouter) Rule(rule sdk.Rule, handler sdk.HandlerFunc) error {
	r.rules = append(r.rules, debugTestRule{rule: rule, handler: handler})
	return nil
}

func (*debugTestRouter) Accept(sdk.AcceptFunc) error { return nil }
func (*debugTestRouter) Task(sdk.Task, sdk.TaskFunc) error {
	return nil
}

func (r *debugTestRouter) handler(t *testing.T, id string) sdk.HandlerFunc {
	t.Helper()
	for _, candidate := range r.rules {
		if candidate.rule.ID == id {
			return candidate.handler
		}
	}
	t.Fatalf("rule %q was not registered", id)
	return nil
}

func (r *debugTestRouter) rule(t *testing.T, id string) sdk.Rule {
	t.Helper()
	for _, candidate := range r.rules {
		if candidate.rule.ID == id {
			return candidate.rule
		}
	}
	t.Fatalf("rule %q was not registered", id)
	return sdk.Rule{}
}

type debugTestSender struct {
	outgoing []sdk.Outgoing
	err      error
}

func (s *debugTestSender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.outgoing = append(s.outgoing, outgoing)
	return sdk.SendResult{}, s.err
}

func (*debugTestSender) DeleteMessage(context.Context, int64) error { return nil }

type debugTestRenderer struct {
	request sdk.RenderRequest
	outcome sdk.RenderOutcome
}

func (r *debugTestRenderer) Render(context.Context, sdk.RenderRequest) (sdk.RenderImage, error) {
	return sdk.RenderImage{}, errors.New("unexpected Render call")
}

func (r *debugTestRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	r.request = request
	return r.outcome
}

type debugTestSession struct {
	timeout time.Duration
	handler sdk.HandlerFunc
	cleared bool
}

func (s *debugTestSession) Set(timeout time.Duration, handler sdk.HandlerFunc) error {
	s.timeout = timeout
	s.handler = handler
	return nil
}

func (s *debugTestSession) Clear() { s.cleared = true }

func debugTestContext(sender sdk.Sender) *sdk.Context {
	return &sdk.Context{
		Event: &sdk.Event{
			PostType: "message", MessageType: "private", UserID: 1001,
			Message: []sdk.Segment{sdk.Text("hello")},
		},
		Sender: sender,
	}
}

func TestDebugPluginDescriptorAndFixedReply(t *testing.T) {
	plugin := NewDebugPlugin("固定回复")
	descriptor := plugin.Descriptor()
	if descriptor.ID != "builtin.debug" || descriptor.Version != "0.1.0" || descriptor.Priority != 100 ||
		len(descriptor.Events) != 1 || descriptor.Events[0] != "message" ||
		len(descriptor.Capabilities) != 3 {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	router := &debugTestRouter{}
	if err := plugin.Register(router); err != nil {
		t.Fatal(err)
	}
	sender := &debugTestSender{}
	result, err := router.handler(t, "builtin.debug.message")(context.Background(), debugTestContext(sender))
	if err != nil || result != sdk.Stop {
		t.Fatalf("catch-all result=%v err=%v", result, err)
	}
	if len(sender.outgoing) != 1 || len(sender.outgoing[0].Message) != 1 ||
		sender.outgoing[0].Message[0].Type != "text" ||
		sender.outgoing[0].Message[0].Data["text"] != "固定回复" {
		t.Fatalf("catch-all outgoing = %+v", sender.outgoing)
	}

	defaultSender := &debugTestSender{}
	defaultRouter := &debugTestRouter{}
	defaultPlugin := NewDebugPlugin("")
	if err := defaultPlugin.Register(defaultRouter); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultRouter.handler(t, "builtin.debug.message")(context.Background(), debugTestContext(defaultSender)); err != nil {
		t.Fatal(err)
	}
	if got := defaultSender.outgoing[0].Message[0].Data["text"]; got != defaultDebugReply {
		t.Fatalf("default reply = %#v, want %q", got, defaultDebugReply)
	}
}

func TestDebugPluginRenderUsesEscapedTemplateAndStableWait(t *testing.T) {
	plugin := NewDebugPlugin("固定回复")
	router := &debugTestRouter{}
	if err := plugin.Register(router); err != nil {
		t.Fatal(err)
	}
	if rule := router.rule(t, "builtin.debug.render"); rule.Pattern != `^#render(?:\s+([\s\S]+))?$` || rule.Permission != sdk.PermissionMaster {
		t.Fatalf("render rule = %+v", rule)
	}
	renderer := &debugTestRenderer{outcome: sdk.RenderOutcome{Image: &sdk.RenderImage{Data: []byte("png-data")}}}
	sender := &debugTestSender{}
	c := debugTestContext(sender)
	c.Render = renderer
	c.Event.Message = []sdk.Segment{sdk.Text("#render <script>alert(1)</script>")}
	handler := router.handler(t, "builtin.debug.render")
	result, err := handler(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("render result=%v err=%v", result, err)
	}
	if renderer.request.Options.Width != 720 || renderer.request.Options.Height != 480 ||
		renderer.request.Options.WaitUntil != sdk.WaitDocumentStable {
		t.Fatalf("render request options = %+v", renderer.request.Options)
	}
	if strings.Contains(renderer.request.HTML, "<script>") || !strings.Contains(renderer.request.HTML, "&lt;script&gt;") {
		t.Fatalf("template did not escape user content: %s", renderer.request.HTML)
	}
	if len(sender.outgoing) != 1 || len(sender.outgoing[0].Message) != 1 || sender.outgoing[0].Message[0].Type != "image" {
		t.Fatalf("render outgoing = %+v", sender.outgoing)
	}
	if got := sender.outgoing[0].Message[0].Data["file"]; got != "base64://cG5nLWRhdGE=" {
		t.Fatalf("render image file = %#v", got)
	}
}

func TestDebugPluginRenderFailureUsesFallbackText(t *testing.T) {
	plugin := NewDebugPlugin("固定回复")
	router := &debugTestRouter{}
	if err := plugin.Register(router); err != nil {
		t.Fatal(err)
	}
	renderer := &debugTestRenderer{outcome: sdk.RenderOutcome{
		Text: "图片暂时不可用：渲染超时，请稍后重试。",
		Err:  errors.New("timeout"),
	}}
	sender := &debugTestSender{}
	c := debugTestContext(sender)
	c.Render = renderer
	result, err := router.handler(t, "builtin.debug.render")(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("render fallback result=%v err=%v", result, err)
	}
	if len(sender.outgoing) != 1 || len(sender.outgoing[0].Message) != 1 || sender.outgoing[0].Message[0].Type != "text" {
		t.Fatalf("fallback outgoing = %+v", sender.outgoing)
	}
	if got := sender.outgoing[0].Message[0].Data["text"]; got != renderer.outcome.Text {
		t.Fatalf("fallback text = %#v, want %q", got, renderer.outcome.Text)
	}
}

func TestDebugPluginSessionContinuation(t *testing.T) {
	plugin := NewDebugPlugin("固定回复")
	router := &debugTestRouter{}
	if err := plugin.Register(router); err != nil {
		t.Fatal(err)
	}
	if rule := router.rule(t, "builtin.debug.session"); rule.Pattern != `^#session$` || rule.Permission != sdk.PermissionMaster {
		t.Fatalf("session rule = %+v", rule)
	}
	sender := &debugTestSender{}
	session := &debugTestSession{}
	c := debugTestContext(sender)
	c.Session = session
	result, err := router.handler(t, "builtin.debug.session")(context.Background(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("session result=%v err=%v", result, err)
	}
	if session.timeout != 30*time.Second || session.handler == nil {
		t.Fatalf("session registration = timeout %s handler %v", session.timeout, session.handler)
	}
	if len(sender.outgoing) != 1 || sender.outgoing[0].Message[0].Data["text"] != "[Otonashi] 请在 30 秒内发送下一条消息" {
		t.Fatalf("session prompt = %+v", sender.outgoing)
	}
	sender.outgoing = nil
	if _, err := session.handler(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if len(sender.outgoing) != 1 || sender.outgoing[0].Message[0].Data["text"] != "[Otonashi] 会话验证完成" {
		t.Fatalf("session continuation = %+v", sender.outgoing)
	}
}
