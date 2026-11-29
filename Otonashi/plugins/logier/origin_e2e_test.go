package logier_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

type originCaptureSender struct {
	captureSender
	next atomic.Int64
}

func (s *originCaptureSender) SendMessage(_ context.Context, outgoing message.Outgoing) (message.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outgoing = append(s.outgoing, outgoing)
	return message.Result{MessageID: s.next.Add(1)}, nil
}

func (s *originCaptureSender) lastID() int64 {
	return s.next.Load()
}

func (s *originCaptureSender) lastOutgoing() message.Outgoing {
	outgoing := s.snapshot()
	if len(outgoing) == 0 {
		return message.Outgoing{}
	}
	return outgoing[len(outgoing)-1]
}

type originStoreProvider struct {
	mu     sync.Mutex
	stores map[string]sdk.KVStore
}

func newOriginStoreProvider() *originStoreProvider {
	return &originStoreProvider{stores: map[string]sdk.KVStore{}}
}

func (p *originStoreProvider) Scope(pluginID string) sdk.KVStore {
	p.mu.Lock()
	defer p.mu.Unlock()
	if store, ok := p.stores[pluginID]; ok {
		return store
	}
	store := storage.NewMemory().Scope(pluginID)
	p.stores[pluginID] = store
	return store
}

func (p *originStoreProvider) store(pluginID string) sdk.KVStore {
	return p.Scope(pluginID)
}

func originTestPNG(t *testing.T, width, height int, fill color.RGBA) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			picture.SetRGBA(x, y, fill)
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func originManagerEvent(selfID, groupID, userID, messageID int64, segments ...message.Segment) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "group", SelfID: selfID,
		UserID: userID, GroupID: groupID, MessageID: messageID,
		Message: segments,
		Sender:  event.Sender{UserID: userID, Nickname: "原图测试员", Card: "群名片"},
	}
}

func originQuotedCommand(targetID int64) []message.Segment {
	return []message.Segment{
		{Type: "reply", Data: map[string]any{"id": strconv.FormatInt(targetID, 10)}},
		message.At(9999),
		message.Text(" #查看原图"),
	}
}

func originReplyImageBytes(t *testing.T, outgoing message.Outgoing) []byte {
	t.Helper()
	for _, segment := range outgoing.Message {
		if segment.Type != "image" {
			continue
		}
		file, _ := segment.Data["file"].(string)
		payload, ok := strings.CutPrefix(file, "base64://")
		if !ok {
			t.Fatalf("image file = %q, want base64://", file)
		}
		raw, err := base64.StdEncoding.DecodeString(payload)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	t.Fatalf("outgoing %+v has no image segment", outgoing.Message)
	return nil
}

func originReplyMessageText(t *testing.T, outgoing message.Outgoing) string {
	t.Helper()
	var text strings.Builder
	for _, segment := range outgoing.Message {
		if segment.Type == "text" {
			value, _ := segment.Data["text"].(string)
			text.WriteString(value)
		}
	}
	return text.String()
}

func originMessageKey(accountID, messageID int64) string {
	return "origin:msg:" + strconv.FormatInt(accountID, 10) + ":" + strconv.FormatInt(messageID, 10)
}

// TestOriginCommandThroughManagerAndQQReplyAtFormat drives the real manager so
// the leading space after [at] is matched by the registered rule, then proves
// jrys -> sign handoff uses two isolated stores and returns each card's own
// unscaled background rather than the rendered card screenshot.
func TestOriginCommandThroughManagerAndQQReplyAtFormat(t *testing.T) {
	pictureA := originTestPNG(t, 480, 240, color.RGBA{R: 40, G: 120, B: 190, A: 255})
	pictureB := originTestPNG(t, 320, 200, color.RGBA{R: 200, G: 100, B: 80, A: 255})
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit := hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		if hit == 1 {
			_, _ = w.Write(pictureA)
			return
		}
		_, _ = w.Write(pictureB)
	}))
	defer server.Close()

	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.FortunePluginID: {},
		logier.SignPluginID:    {},
		logier.IllustrationConfigID: {Defaults: map[string]any{
			"remote_illustration_enabled": true,
			"allow_private_hosts":         true,
			"illustration_urls":           []string{server.URL + "/random.png"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	illustration := logier.NewIllustrationProvider(logier.IllustrationOptions{
		ConfigFor: func(accountID, groupID int64) sdk.ConfigView {
			return registry.Snapshot().View(logier.IllustrationConfigID, accountID, groupID)
		},
		DisableDefaultLocalDir: true,
	})
	defer func() {
		if err := illustration.(interface{ Close() error }).Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	}()

	now := func() time.Time { return time.Date(2026, 11, 29, 10, 0, 0, 0, time.Local) }
	stores := newOriginStoreProvider()
	sender := &originCaptureSender{}
	renderer := &fakePluginRenderer{image: e2ePNG(t)}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{
		Config: registry, Render: renderer, Stores: stores,
	})
	if err := manager.Register(logier.NewFortune(logier.FortuneOptions{Now: now, Illustration: illustration})); err != nil {
		t.Fatal(err)
	}
	if err := manager.Register(logier.NewSign(logier.SignOptions{Now: now, Illustration: illustration})); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Stop(ctx); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
	})

	if err := manager.HandleEvent(context.Background(), originManagerEvent(10, 100, 20, 8001, message.Text("#今日运势"))); err != nil {
		t.Fatal(err)
	}
	fortuneCardID := sender.lastID()
	if fortuneCardID == 0 {
		t.Fatal("fortune card did not return a message id")
	}
	fortuneStore := stores.store(logier.FortunePluginID)
	signStore := stores.store(logier.SignPluginID)
	encodedRecord, err := fortuneStore.Get(context.Background(), originMessageKey(10, fortuneCardID))
	if err != nil {
		t.Fatalf("fortune receipt missing: %v", err)
	}
	var record struct {
		SHA256 string `json:"sha256"`
		MIME   string `json:"mime"`
		Empty  bool   `json:"empty"`
		Group  int64  `json:"group_id"`
		User   int64  `json:"user_id"`
	}
	if err := json.Unmarshal(encodedRecord, &record); err != nil {
		t.Fatal(err)
	}
	if record.Empty || record.SHA256 == "" || record.Group != 100 || record.User != 20 {
		t.Fatalf("fortune receipt = %+v", record)
	}
	storedA, err := fortuneStore.Get(context.Background(), "origin:img:"+record.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(storedA, pictureA) {
		t.Fatalf("fortune stored image = %d bytes, want picture A", len(storedA))
	}
	if _, err := signStore.Get(context.Background(), originMessageKey(10, fortuneCardID)); err == nil {
		t.Fatal("fortune receipt leaked into the sign namespace")
	}

	if err := manager.HandleEvent(context.Background(), originManagerEvent(10, 100, 20, 8002, originQuotedCommand(fortuneCardID)...)); err != nil {
		t.Fatal(err)
	}
	if got := originReplyImageBytes(t, sender.lastOutgoing()); !bytes.Equal(got, pictureA) {
		t.Fatalf("fortune original reply = %d bytes, want picture A", len(got))
	}

	if err := manager.HandleEvent(context.Background(), originManagerEvent(10, 100, 20, 8003, message.Text("#签到"))); err != nil {
		t.Fatal(err)
	}
	signCardID := sender.lastID()
	if signCardID == fortuneCardID {
		t.Fatalf("sign card reused message id %d", signCardID)
	}
	if _, err := signStore.Get(context.Background(), originMessageKey(10, signCardID)); err != nil {
		t.Fatalf("sign receipt missing: %v", err)
	}
	if _, err := fortuneStore.Get(context.Background(), originMessageKey(10, signCardID)); err == nil {
		t.Fatal("sign receipt leaked into the fortune namespace")
	}

	before := sender.next.Load()
	if err := manager.HandleEvent(context.Background(), originManagerEvent(10, 100, 20, 8004, originQuotedCommand(signCardID)...)); err != nil {
		t.Fatal(err)
	}
	if got := originReplyImageBytes(t, sender.lastOutgoing()); !bytes.Equal(got, pictureB) {
		t.Fatalf("sign original reply = %d bytes, want picture B", len(got))
	}
	if sender.next.Load() != before+1 {
		t.Fatalf("sign command emitted %d messages, want 1", sender.next.Load()-before)
	}
	if hits.Load() != 2 {
		t.Fatalf("remote hits = %d, want one for each card", hits.Load())
	}

	// A quoted id from another group/account is indistinguishable from an
	// expired receipt even though this account's store is populated.
	if err := manager.HandleEvent(context.Background(), originManagerEvent(10, 200, 20, 8005, originQuotedCommand(fortuneCardID)...)); err != nil {
		t.Fatal(err)
	}
	if got := originReplyMessageText(t, sender.lastOutgoing()); got != "未找到该卡片的原图记录，可能已过期或不是运势/签到卡片。" {
		t.Fatalf("cross-group text = %q", got)
	}
	if err := manager.HandleEvent(context.Background(), originManagerEvent(11, 100, 20, 8006, originQuotedCommand(fortuneCardID)...)); err != nil {
		t.Fatal(err)
	}
	if got := originReplyMessageText(t, sender.lastOutgoing()); got != "未找到该卡片的原图记录，可能已过期或不是运势/签到卡片。" {
		t.Fatalf("cross-account text = %q", got)
	}
}
