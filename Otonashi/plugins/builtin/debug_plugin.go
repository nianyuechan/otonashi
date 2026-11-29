package builtin

import (
	"context"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	defaultDebugReply = "[Otonashi] M1 调试回复"

	debugRenderTemplateName = "builtin.debug.render"
	debugRenderTemplateText = `<!doctype html><html><head><meta charset="utf-8"><title>Otonashi render</title><style>body{margin:0;padding:24px;background:#F6F7FF;color:#282E4A;font-family:sans-serif}h1{margin:0 0 14px;color:#4F5EC7;font-size:24px}pre{white-space:pre-wrap;padding:16px;border:1px solid #D9DDF5;border-radius:12px;background:rgba(255,255,255,.82);box-shadow:0 8px 20px rgba(80,88,150,.10)}</style></head><body><h1>Otonashi render</h1><pre>{{.Content}}</pre></body></html>`
)

type debugRenderTemplateData struct {
	Content string
}

// debugPlugin is the pure-SDK built-in demonstration plugin. It depends only on
// the public plugin contract; the adapter-level event handler used by transport
// tests lives beside the adapter instead of leaking internal types here.
type debugPlugin struct {
	reply string
}

// NewDebugPlugin creates the built-in debug plugin with a fixed fallback reply.
func NewDebugPlugin(reply string) sdk.Plugin {
	if reply == "" {
		reply = defaultDebugReply
	}
	return &debugPlugin{reply: reply}
}

func (p *debugPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           "builtin.debug",
		Version:      "0.1.0",
		Priority:     100,
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender, sdk.CapabilityStorage},
	}
}

func (p *debugPlugin) Register(router sdk.Router) error {
	if err := router.Rule(sdk.Rule{
		ID: "builtin.debug.note", Event: "message", Pattern: `(?s)^#note(?:\s|$)`,
	}, handleNote); err != nil {
		return err
	}
	if err := router.Rule(sdk.Rule{
		ID: "builtin.debug.render", Event: "message", Pattern: `^#render(?:\s+([\s\S]+))?$`, Permission: sdk.PermissionMaster,
	}, p.handleRender); err != nil {
		return err
	}
	if err := router.Rule(sdk.Rule{
		ID: "builtin.debug.session", Event: "message", Pattern: `^#session$`, Permission: sdk.PermissionMaster,
	}, p.handleSession); err != nil {
		return err
	}
	return router.Rule(sdk.Rule{
		ID:    "builtin.debug.message",
		Event: "message",
	}, p.handleMessage)
}

func (p *debugPlugin) Start(context.Context) error { return nil }

func (p *debugPlugin) Stop(context.Context) error { return nil }

func (p *debugPlugin) handleRender(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Stop, nil
	}
	htmlText, err := sdk.RenderHTMLTemplate(debugRenderTemplateName, debugRenderTemplateText, debugRenderTemplateData{
		Content: renderContent(c.Event),
	})
	if err != nil {
		return sdk.Stop, err
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: htmlText,
		Options: sdk.RenderOptions{
			Width:     720,
			Height:    480,
			WaitUntil: sdk.WaitDocumentStable,
		},
	})
	if outcome.Image != nil && len(outcome.Image.Data) > 0 && len(outcome.Image.Data) <= sdk.MaxRenderImageBytes {
		_, err := c.Reply(ctx, sdk.ImagePNG(outcome.Image.Data))
		return sdk.Stop, err
	}
	text := strings.TrimSpace(outcome.Text)
	if text == "" {
		text = "图片暂时不可用"
	}
	_, err = c.Reply(ctx, sdk.Text(text))
	return sdk.Stop, err
}

func (p *debugPlugin) handleSession(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Session == nil {
		return sdk.Stop, nil
	}
	if err := c.Session.Set(30*time.Second, func(ctx context.Context, next *sdk.Context) (sdk.Result, error) {
		_, err := next.Reply(ctx, sdk.Text("[Otonashi] 会话验证完成"))
		return sdk.Stop, err
	}); err != nil {
		return sdk.Stop, err
	}
	_, err := c.Reply(ctx, sdk.Text("[Otonashi] 请在 30 秒内发送下一条消息"))
	if err != nil {
		c.Session.Clear()
	}
	return sdk.Stop, err
}

func (p *debugPlugin) handleMessage(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil || c.Sender == nil {
		return sdk.Stop, nil
	}
	if c.Event.MessageType != "private" && c.Event.MessageType != "group" {
		return sdk.Stop, nil
	}
	_, err := c.Reply(ctx, sdk.Text(p.reply))
	return sdk.Stop, err
}

func renderContent(evt *sdk.Event) string {
	var text strings.Builder
	for _, segment := range evt.Message {
		if segment.Type == "text" {
			if value, ok := segment.Data["text"].(string); ok {
				text.WriteString(value)
			}
		}
	}
	content := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text.String()), "#render"))
	if content == "" {
		return "render pipeline is working"
	}
	return content
}
