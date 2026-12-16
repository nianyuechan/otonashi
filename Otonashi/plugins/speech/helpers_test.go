package speech

// helpers_test.go holds the storage, sender, renderer, session and config stubs
// used by the package tests. They implement the real contracts, including the
// compare-and-swap semantics, so a test can prove an increment is never lost.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type memStore struct {
	mu      sync.Mutex
	values  map[string][]byte
	ttls    map[string]time.Duration
	gets    int
	writes  int
	casCall int

	// injectAt is the CAS call number that first fails after running
	// injectLocked, which simulates another process winning the race.
	injectAt     int
	injectLocked func(store *memStore)
}

func newMemStore() *memStore {
	return &memStore{values: map[string][]byte{}, ttls: map[string]time.Duration{}}
}

func (s *memStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gets++
	value, ok := s.values[key]
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), value...), nil
}

func (s *memStore) Set(_ context.Context, key string, value []byte, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[key] = append([]byte(nil), value...)
	s.ttls[key] = ttl
	s.writes++
	return nil
}

func (s *memStore) SetNX(_ context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.values[key]; ok {
		return false, nil
	}
	s.values[key] = append([]byte(nil), value...)
	s.ttls[key] = ttl
	s.writes++
	return true, nil
}

func (s *memStore) CompareAndSwap(_ context.Context, key string, expected, next []byte, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.casCall++
	if s.injectAt > 0 && s.casCall == s.injectAt && s.injectLocked != nil {
		s.injectLocked(s)
		return false, nil
	}
	current, ok := s.values[key]
	switch {
	case expected == nil:
		if ok {
			return false, nil
		}
	case !ok || !bytes.Equal(current, expected):
		return false, nil
	}
	s.values[key] = append([]byte(nil), next...)
	s.ttls[key] = ttl
	s.writes++
	return true, nil
}

func (s *memStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, key)
	delete(s.ttls, key)
	return nil
}

func (s *memStore) raw(t *testing.T, key string) []byte {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.values[key]...)
}

func (s *memStore) seed(t *testing.T, key string, value any) {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("seed %s: %v", key, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[key] = encoded
}

func (s *memStore) keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.values))
	for key := range s.values {
		out = append(out, key)
	}
	return out
}

type capturedMessage struct {
	Outgoing sdk.Outgoing
}

type fakeSender struct {
	mu       sync.Mutex
	outgoing []sdk.Outgoing
	next     int64
}

func (s *fakeSender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outgoing = append(s.outgoing, outgoing)
	s.next++
	return sdk.SendResult{MessageID: s.next}, nil
}

func (s *fakeSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *fakeSender) messages() []sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdk.Outgoing(nil), s.outgoing...)
}

func (s *fakeSender) lastText() string {
	messages := s.messages()
	if len(messages) == 0 {
		return ""
	}
	return textOfSegments(messages[len(messages)-1].Message)
}

func textOfSegments(segments []sdk.Segment) string {
	var builder bytes.Buffer
	for _, segment := range segments {
		if segment.Type != "text" {
			continue
		}
		if value, ok := segment.Data["text"].(string); ok {
			builder.WriteString(value)
		}
	}
	return builder.String()
}

type fakeRenderer struct {
	mu       sync.Mutex
	data     []byte
	requests []sdk.RenderRequest
	fail     bool
}

func (r *fakeRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	r.mu.Lock()
	r.requests = append(r.requests, request)
	r.mu.Unlock()
	if r.fail {
		return sdk.RenderImage{}, fmt.Errorf("render failed")
	}
	return sdk.RenderImage{Data: r.data, Width: 760, Height: 560, Format: "png"}, nil
}

func (r *fakeRenderer) RenderWithFallback(ctx context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	image, err := r.Render(ctx, request)
	if err != nil {
		return sdk.RenderOutcome{Text: "渲染不可用", Err: err}
	}
	return sdk.RenderOutcome{Image: &image}
}

func (r *fakeRenderer) lastRequest() (sdk.RenderRequest, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.requests) == 0 {
		return sdk.RenderRequest{}, false
	}
	return r.requests[len(r.requests)-1], true
}

type fakeSession struct {
	handler sdk.HandlerFunc
	timeout time.Duration
	sets    int
	clears  int
}

func (s *fakeSession) Set(timeout time.Duration, handler sdk.HandlerFunc) error {
	s.handler, s.timeout = handler, timeout
	s.sets++
	return nil
}

func (s *fakeSession) Clear() {
	s.clears++
}

type fakeConfig map[string]json.RawMessage

func (c fakeConfig) Revision() uint64 { return 1 }

func (c fakeConfig) Get(key string) (json.RawMessage, bool) {
	value, ok := c[key]
	return value, ok
}

type testEvent struct {
	SelfID    int64
	GroupID   int64
	UserID    int64
	MessageID int64
	Segments  []sdk.Segment
	Nickname  string
	Card      string
}

func textEvent(text string) []sdk.Segment { return []sdk.Segment{sdk.Text(text)} }

func newEvent(spec testEvent) *sdk.Event {
	if spec.SelfID == 0 {
		spec.SelfID = 10001
	}
	if spec.GroupID == 0 {
		spec.GroupID = 20002
	}
	if spec.UserID == 0 {
		spec.UserID = 30003
	}
	return &sdk.Event{
		PostType:    "message",
		MessageType: "group",
		SelfID:      spec.SelfID,
		GroupID:     spec.GroupID,
		UserID:      spec.UserID,
		MessageID:   spec.MessageID,
		Message:     spec.Segments,
		Sender:      sdk.SenderInfo{UserID: spec.UserID, Nickname: spec.Nickname, Card: spec.Card},
	}
}

func newContextWith(sender sdk.Sender, store sdk.KVStore, event *sdk.Event) *sdk.Context {
	return &sdk.Context{
		Event:   event,
		Sender:  sender,
		Runtime: sdk.RuntimeContext{AccountID: event.SelfID, GroupID: event.GroupID, UserID: event.UserID, MessageID: event.MessageID, MessageType: event.MessageType},
		Store:   store,
		Config:  fakeConfig{},
	}
}

func fixedNow(at time.Time) func() time.Time { return func() time.Time { return at } }

// tinyPNG encodes one solid 8x8 PNG for render and avatar stubs.
func tinyPNG() []byte {
	picture := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			picture.SetRGBA(x, y, color.RGBA{R: 200, G: 220, B: 255, A: 255})
		}
	}
	var buffer bytes.Buffer
	// A solid RGBA image cannot fail to encode.
	_ = png.Encode(&buffer, picture)
	return buffer.Bytes()
}

func mustPNG(t *testing.T) []byte {
	t.Helper()
	return tinyPNG()
}

func testPNGDataURI() string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(tinyPNG())
}
