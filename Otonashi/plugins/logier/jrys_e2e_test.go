package logier_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nianyuechan/otonashi/Otonashi/internal/app"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// e2ePNG builds the smallest valid PNG the render client will accept: the
// HTTP client decodes it and derives the image size from the pixel bounds.
func e2ePNG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 2, 2))
	picture.Set(0, 0, color.RGBA{R: 0x2a, G: 0x1e, B: 0x44, A: 0xff})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// e2eOversizePNG returns a fully encoded, decodable PNG above the SDK send
// limit but below the HTTP client's 32 MiB response limit. NoCompression keeps
// the fixture deterministic and makes its 2048x2048 RGBA payload exceed 8 MiB.
func e2eOversizePNG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 2048, 2048))
	picture.Set(0, 0, color.RGBA{R: 0x2a, G: 0x1e, B: 0x44, A: 0xff})
	var buffer bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.NoCompression}
	if err := encoder.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	data := buffer.Bytes()
	if len(data) <= sdk.MaxRenderImageBytes || len(data) >= 32<<20 {
		t.Fatalf("oversize fixture length = %d, want > %d and < %d", len(data), sdk.MaxRenderImageBytes, 32<<20)
	}
	decoded, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || decoded.Width != 2048 || decoded.Height != 2048 {
		t.Fatalf("oversize fixture is not a valid 2048x2048 PNG: config=%+v err=%v", decoded, err)
	}
	return data
}

func TestFortuneRoundTripThroughFakeOneBotAndRenderService(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	pngBytes := e2ePNG(t)
	var renderCalls atomic.Int32
	var renderPayload atomic.Value
	renderPayload.Store(pngBytes)
	renderServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/render" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		renderCalls.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(renderPayload.Load().([]byte))
	}))

	incoming := make(chan []byte, 8)
	actions := make(chan actionEnvelope, 8)
	connected := make(chan struct{}, 1)
	var writeMu sync.Mutex
	onebot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		select {
		case connected <- struct{}{}:
		default:
		}
		go func() {
			for {
				_, data, err := conn.Read(context.Background())
				if err != nil {
					return
				}
				var action actionEnvelope
				if err := json.Unmarshal(data, &action); err != nil {
					return
				}
				actions <- action
				response, _ := json.Marshal(map[string]any{
					"status": "ok", "retcode": 0, "echo": action.Echo,
					"data": map[string]any{"message_id": 9100},
				})
				writeMu.Lock()
				err = conn.Write(context.Background(), websocket.MessageText, response)
				writeMu.Unlock()
				if err != nil {
					return
				}
			}
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case data := <-incoming:
				writeMu.Lock()
				err := conn.Write(context.Background(), websocket.MessageText, data)
				writeMu.Unlock()
				if err != nil {
					return
				}
			}
		}
	}))
	defer onebot.Close()

	cfg := config.Default()
	cfg.Storage.Path = filepath.Join(tempStoreDir(t), "jrys.sqlite")
	cfg.OneBot.URL = "ws" + strings.TrimPrefix(onebot.URL, "http")
	cfg.OneBot.AccessToken = "logier-jrys-e2e"
	cfg.Render.URL = renderServer.URL
	cfg.Render.MaxRetries = 0
	cfg.Render.Timeout = 5 * time.Second
	withOfflineMemes(t, &cfg)
	application, err := app.New(cfg)
	if err != nil {
		renderServer.Close()
		t.Fatal(err)
	}
	defer application.Close()

	finished := make(chan error, 1)
	go func() { finished <- application.Run(ctx) }()
	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		renderServer.Close()
		t.Fatal("fake OneBot never accepted the application")
	}

	send := func(userID int64, text string) {
		t.Helper()
		payload := map[string]any{
			"post_type": "message", "message_type": "group", "self_id": 10,
			"user_id": userID, "group_id": 100, "message_id": 700 + userID,
			"message": []map[string]any{{"type": "text", "data": map[string]any{"text": text}}},
			"sender":  map[string]any{"user_id": userID, "nickname": "群友", "card": "群友名片"},
		}
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case incoming <- data:
		case <-ctx.Done():
			t.Fatal("test context ended while sending an event")
		}
	}
	expectSend := func(timeout time.Duration) actionEnvelope {
		t.Helper()
		select {
		case action := <-actions:
			if action.Action != "send_msg" {
				t.Fatalf("action = %q, want send_msg", action.Action)
			}
			return action
		case <-time.After(timeout):
			t.Fatal("no send_msg within the timeout")
		case <-ctx.Done():
			t.Fatal("test context ended while waiting for send_msg")
		}
		return actionEnvelope{}
	}

	// The default app mounts logier.jrys, so a plain message renders a card
	// through the SDK renderer and the real HTTP client.
	send(20, "#今日运势")
	card := expectSend(10 * time.Second)
	if card.Params.MessageType != "group" || card.Params.GroupID != 100 {
		t.Fatalf("card target = %+v", card.Params)
	}
	if len(card.Params.Message) != 2 || card.Params.Message[0].Type != "at" || card.Params.Message[1].Type != "image" {
		t.Fatalf("card segments = %+v", card.Params.Message)
	}
	file, _ := card.Params.Message[1].Data["file"].(string)
	payload, ok := strings.CutPrefix(file, "base64://")
	if !ok {
		t.Fatalf("card image file = %q, want base64://", file)
	}
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatalf("card image payload is not base64: %v", err)
	}
	if string(decoded) != string(pngBytes) {
		t.Fatalf("card image bytes = %d, want the fake service PNG", len(decoded))
	}

	send(20, "#悔签")
	if redrawn := expectSend(10 * time.Second); len(redrawn.Params.Message) != 2 || redrawn.Params.Message[1].Type != "image" {
		t.Fatalf("redraw segments = %+v", redrawn.Params.Message)
	}

	// A valid >8 MiB PNG must pass HTTP download and png.Decode in the real
	// client, then be rejected by the SDK facade and answered as plugin text.
	renderPayload.Store(e2eOversizePNG(t))
	send(22, "#今日运势")
	oversize := expectSend(10 * time.Second)
	if len(oversize.Params.Message) != 2 || oversize.Params.Message[1].Type != "text" {
		t.Fatalf("oversize fallback segments = %+v", oversize.Params.Message)
	}
	oversizeText, _ := oversize.Params.Message[1].Data["text"].(string)
	for _, want := range []string{"【今日运势】", "日期：", "签语：", "渲染图片超过 8 MiB，已改为文字结果。"} {
		if !strings.Contains(oversizeText, want) {
			t.Fatalf("oversize fallback missing %q:\n%s", want, oversizeText)
		}
	}

	// With the render service gone the same command must answer in text.
	renderServer.Close()
	send(21, "今日运势")
	fallback := expectSend(10 * time.Second)
	if len(fallback.Params.Message) != 2 || fallback.Params.Message[1].Type != "text" {
		t.Fatalf("fallback segments = %+v", fallback.Params.Message)
	}
	textValue, _ := fallback.Params.Message[1].Data["text"].(string)
	for _, want := range []string{"【今日运势】", "群友名片", "日期：", "宜：", "忌：", "签语："} {
		if !strings.Contains(textValue, want) {
			t.Fatalf("fallback text missing %q:\n%s", want, textValue)
		}
	}
	if calls := renderCalls.Load(); calls != 3 {
		t.Fatalf("render service calls = %d, want 3 successful ones", calls)
	}

	cancel()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("application.Run() error = %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("application did not stop")
	}
}
