package notecard

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	renderclient "github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type renderSmokeCase struct {
	Name    string               `json:"name"`
	Request renderclient.Request `json:"request"`
}

type recordingRenderer struct {
	requests []sdk.RenderRequest
}

func (r *recordingRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	r.requests = append(r.requests, request)
	return sdk.RenderImage{Data: []byte{0x89, 'P', 'N', 'G'}, Width: 1400, Height: 2000, Format: "png"}, nil
}

func (r *recordingRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	r.requests = append(r.requests, request)
	return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: []byte{0x89, 'P', 'N', 'G'}, Width: 1400, Height: 2000, Format: "png"}}
}

type recordingSender struct{ segments []sdk.Segment }

func (s *recordingSender) SendMessage(_ context.Context, m sdk.Outgoing) (sdk.SendResult, error) {
	s.segments = append(s.segments, m.Message...)
	return sdk.SendResult{MessageID: 1}, nil
}
func (*recordingSender) DeleteMessage(context.Context, int64) error { return nil }

// TestCaptureRenderRequests exports a mixed Chinese/English note with heading,
// bullets, quote and wrapped paragraphs through the real handler for offline
// Chromium rendering. Set NOTECARD_RENDER_SMOKE_REQUESTS to the output path.
func TestCaptureRenderRequests(t *testing.T) {
	output := os.Getenv("NOTECARD_RENDER_SMOKE_REQUESTS")
	if output == "" {
		t.Skip("set NOTECARD_RENDER_SMOKE_REQUESTS to export notecard render requests")
	}
	if parseErr != nil {
		t.Fatal(parseErr)
	}
	body := strings.Join([]string{
		"# 周末计划 Weekly Plan",
		"- 整理书桌并归档旧票据、发票和充电线 accessories",
		"- 去公园散步 30 分钟，顺路买一杯 hot coffee",
		"> 慢一点也没关系，把今天过好就够了。",
		"混合中英文长段落 Mixed Chinese and English paragraph: Otonashi renders offline cards without any network fonts, remote images or scripts; 这段文字用来验证折行宽度、行高与底部安全留白是否足够。",
		"## 小提醒",
		"- 记得给植物浇水 water the plants",
	}, "\n")
	renderer := &recordingRenderer{}
	sender := &recordingSender{}
	c := &sdk.Context{
		Render: renderer, Sender: sender,
		Runtime:     sdk.RuntimeContext{AccountID: 10},
		Permissions: sdk.Permissions{IsMaster: true},
		Event: &sdk.Event{
			MessageType: "private", UserID: 20,
			Message: []sdk.Segment{sdk.Text("#MD " + body)},
		},
	}
	if _, err := handle(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if len(renderer.requests) != 1 {
		t.Fatalf("render requests = %d, want 1", len(renderer.requests))
	}
	request := renderer.requests[0]
	if strings.TrimSpace(request.HTML) == "" || request.Options.WaitSelector != "#ready" || !strings.Contains(request.HTML, `id="ready"`) {
		t.Fatal("notecard request lost its ready node")
	}
	if request.Options.DeviceScaleFactor != 2 || request.Options.WaitUntil != sdk.WaitDocumentStable {
		t.Fatalf("options = %+v", request.Options)
	}
	if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") {
		t.Fatal("notecard HTML references a network resource")
	}
	cases := []renderSmokeCase{{
		Name: "notecard-mixed",
		Request: renderclient.Request{
			HTML: request.HTML,
			Options: renderclient.RenderOptions{
				Width:             request.Options.Width,
				Height:            request.Options.Height,
				DeviceScaleFactor: request.Options.DeviceScaleFactor,
				TimeoutMS:         int(request.Options.Timeout.Milliseconds()),
				WaitUntil:         request.Options.WaitUntil,
				WaitSelector:      request.Options.WaitSelector,
				OmitBackground:    request.Options.OmitBackground,
			},
		},
	}}
	payload, err := json.MarshalIndent(cases, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, append(payload, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("captured %d notecard render requests at %s", len(cases), output)
}
