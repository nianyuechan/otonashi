package gomoku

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
	return sdk.RenderImage{Data: []byte{0x89, 'P', 'N', 'G'}, Width: 1400, Height: 1740, Format: "png"}, nil
}

func (r *recordingRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	r.requests = append(r.requests, request)
	return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: []byte{0x89, 'P', 'N', 'G'}, Width: 1400, Height: 1740, Format: "png"}}
}

type recordingSender struct{ segments []sdk.Segment }

func (s *recordingSender) SendMessage(_ context.Context, m sdk.Outgoing) (sdk.SendResult, error) {
	s.segments = append(s.segments, m.Message...)
	return sdk.SendResult{MessageID: 1}, nil
}
func (*recordingSender) DeleteMessage(context.Context, int64) error { return nil }

// TestCaptureRenderRequests exports one mid-game board request through the
// real handler for offline Chromium rendering. Set GOMOKU_RENDER_SMOKE_REQUESTS
// to the output JSON path; no public network resource is referenced.
func TestCaptureRenderRequests(t *testing.T) {
	output := os.Getenv("GOMOKU_RENDER_SMOKE_REQUESTS")
	if output == "" {
		t.Skip("set GOMOKU_RENDER_SMOKE_REQUESTS to export gomoku render requests")
	}
	if templateErr != nil {
		t.Fatal(templateErr)
	}
	var b board
	status, _ := b.apply(1, "五子棋")
	for _, move := range []struct {
		user int64
		cmd  string
	}{
		{1, "落子H8"}, {2, "落子H9"}, {1, "落子I8"}, {2, "落子G8"}, {1, "落子J8"}, {2, "落子I9"},
	} {
		status, _ = b.apply(move.user, move.cmd)
	}
	renderer := &recordingRenderer{}
	sender := &recordingSender{}
	c := &sdk.Context{
		Render: renderer, Sender: sender,
		Runtime: sdk.RuntimeContext{AccountID: 10},
		Event:   &sdk.Event{GroupID: 100, UserID: 20, MessageType: "group"},
	}
	if _, err := show(t.Context(), c, b, status); err != nil {
		t.Fatal(err)
	}
	if len(renderer.requests) != 1 {
		t.Fatalf("render requests = %d, want 1", len(renderer.requests))
	}
	request := renderer.requests[0]
	if strings.TrimSpace(request.HTML) == "" || request.Options.WaitSelector != "#ready" || !strings.Contains(request.HTML, `id="ready"`) {
		t.Fatal("gomoku request lost its ready node")
	}
	if request.Options.DeviceScaleFactor != 2 || request.Options.WaitUntil != sdk.WaitDocumentStable {
		t.Fatalf("options = %+v", request.Options)
	}
	if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") {
		t.Fatal("gomoku HTML references a network resource")
	}
	cases := []renderSmokeCase{{
		Name: "gomoku-midgame",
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
	t.Logf("captured %d gomoku render requests at %s", len(cases), output)
}
