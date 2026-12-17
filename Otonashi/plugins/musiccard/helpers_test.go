package musiccard

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type mapConfigView map[string]json.RawMessage

func (mapConfigView) Revision() uint64 { return 1 }

func (v mapConfigView) Get(key string) (json.RawMessage, bool) {
	raw, ok := v[key]
	if !ok {
		return nil, false
	}
	return append(json.RawMessage(nil), raw...), true
}

func configWith(values map[string]any) sdk.ConfigView {
	view := mapConfigView{}
	for key, value := range values {
		raw, err := json.Marshal(value)
		if err != nil {
			panic(err)
		}
		view[key] = raw
	}
	return view
}

type captureSender struct {
	mu       sync.Mutex
	messages []sdk.Outgoing
}

func (s *captureSender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, outgoing)
	return sdk.SendResult{MessageID: int64(len(s.messages))}, nil
}

func (s *captureSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *captureSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

func (s *captureSender) last() sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.messages) == 0 {
		return sdk.Outgoing{}
	}
	return s.messages[len(s.messages)-1]
}

func (s *captureSender) lastText() string {
	outgoing := s.last()
	var builder strings.Builder
	for _, segment := range outgoing.Message {
		if segment.Type != "text" {
			continue
		}
		if text, ok := segment.Data["text"].(string); ok {
			builder.WriteString(text)
		}
	}
	return builder.String()
}

func (s *captureSender) reset() {
	s.mu.Lock()
	s.messages = nil
	s.mu.Unlock()
}

type fakeRenderer struct {
	mu       sync.Mutex
	requests []sdk.RenderRequest
	outcome  func(sdk.RenderRequest) sdk.RenderOutcome
	data     []byte
}

func (r *fakeRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	r.record(request)
	data := r.data
	if len(data) == 0 {
		data = testPNG(nil)
	}
	return sdk.RenderImage{Data: append([]byte(nil), data...), Width: request.Options.Width, Height: request.Options.Height, Format: "png"}, nil
}

func (r *fakeRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	r.mu.Lock()
	r.requests = append(r.requests, request)
	outcome := r.outcome
	data := r.data
	r.mu.Unlock()
	if outcome != nil {
		return outcome(request)
	}
	if len(data) == 0 {
		data = testPNG(nil)
	}
	return sdk.RenderOutcome{Image: &sdk.RenderImage{
		Data: append([]byte(nil), data...), Width: request.Options.Width, Height: request.Options.Height, Format: "png",
	}}
}

func (r *fakeRenderer) record(request sdk.RenderRequest) {
	r.mu.Lock()
	r.requests = append(r.requests, request)
	r.mu.Unlock()
}

func (r *fakeRenderer) snapshot() []sdk.RenderRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]sdk.RenderRequest(nil), r.requests...)
}

func (r *fakeRenderer) reset() {
	r.mu.Lock()
	r.requests = nil
	r.mu.Unlock()
}

type rewriteTransport struct {
	target *url.URL
	base   http.RoundTripper

	mu       sync.Mutex
	requests []recordedRequest
}

type recordedRequest struct {
	method string
	url    string
	rangeH string
	ua     string
}

func newRewriteClient(t *testing.T, server *httptest.Server) *http.Client {
	t.Helper()
	return &http.Client{Transport: &rewriteTransport{target: mustURL(t, server.URL), base: rewriteBase(server)}}
}

func rewriteBase(server *httptest.Server) http.RoundTripper {
	base := server.Client().Transport
	if base == nil {
		base = http.DefaultTransport
	}
	return base
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func (t *rewriteTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	t.mu.Lock()
	t.requests = append(t.requests, recordedRequest{
		method: request.Method,
		url:    request.URL.String(),
		rangeH: request.Header.Get("Range"),
		ua:     request.Header.Get("User-Agent"),
	})
	t.mu.Unlock()
	clone := request.Clone(request.Context())
	clone.URL.Scheme = t.target.Scheme
	clone.URL.Host = t.target.Host
	clone.Host = t.target.Host
	return t.base.RoundTrip(clone)
}

func (t *rewriteTransport) snapshot() []recordedRequest {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]recordedRequest(nil), t.requests...)
}

func (t *rewriteTransport) reset() {
	t.mu.Lock()
	t.requests = nil
	t.mu.Unlock()
}

func testContext(sender sdk.Sender, renderer sdk.Renderer, cfg sdk.ConfigView, group, user int64) *sdk.Context {
	messageType := "private"
	if group > 0 {
		messageType = "group"
	}
	event := &sdk.Event{
		SelfID: 10001, UserID: user, GroupID: group, MessageType: messageType, PostType: "message",
	}
	return &sdk.Context{
		Event: event, Sender: sender, Render: renderer, Config: cfg,
		Runtime: sdk.RuntimeContext{AccountID: 10001, UserID: user, GroupID: group, MessageType: messageType},
	}
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 2, 2))
	picture.Set(0, 0, color.NRGBA{R: 112, G: 146, B: 232, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func testJPEG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 2, 2))
	picture.Set(0, 0, color.NRGBA{R: 240, G: 180, B: 120, A: 255})
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, picture, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func testWebP() []byte {
	return []byte{'R', 'I', 'F', 'F', 0x10, 0x00, 0x00, 0x00, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' '}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func fixedNow() time.Time {
	return time.Date(2026, 12, 18, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
}
