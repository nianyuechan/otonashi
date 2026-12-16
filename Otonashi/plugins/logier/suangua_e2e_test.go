package logier_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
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
)

func TestSuanGuaRoundTripThroughFakeOneBotAndRenderService(t *testing.T) {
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
	actions := make(chan actionEnvelope, 16)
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
					"data": map[string]any{"message_id": 9200},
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
	cfg.Storage.Path = filepath.Join(tempStoreDir(t), "suangua.sqlite")
	cfg.OneBot.URL = "ws" + strings.TrimPrefix(onebot.URL, "http")
	cfg.OneBot.AccessToken = "logier-suangua-e2e"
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
			"user_id": userID, "group_id": 100, "message_id": 800 + userID,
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

	// The default app mounts logier.suangua; the fake render service returns a
	// real decodable PNG so the whole SDK/HTTP path is exercised.
	send(30, "#算一卦 明日面试")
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

	send(30, "#悔卦")
	if redrawn := expectSend(10 * time.Second); len(redrawn.Params.Message) != 2 || redrawn.Params.Message[1].Type != "image" {
		t.Fatalf("redraw segments = %+v", redrawn.Params.Message)
	}

	// A valid >8 MiB PNG must pass HTTP download and png.Decode in the real
	// client, then be rejected by the SDK facade and answered as plugin text.
	renderPayload.Store(e2eOversizePNG(t))
	send(31, "#算卦 长问题会不会挤出页脚")
	oversize := expectSend(10 * time.Second)
	if len(oversize.Params.Message) != 2 || oversize.Params.Message[1].Type != "text" {
		t.Fatalf("oversize fallback segments = %+v", oversize.Params.Message)
	}
	oversizeText, _ := oversize.Params.Message[1].Data["text"].(string)
	for _, want := range []string{"【算一卦】", "卦象：", "诗词：", "解释：", "日期：", "状态：", "渲染图片超过 8 MiB"} {
		if !strings.Contains(oversizeText, want) {
			t.Fatalf("oversize fallback missing %q:\n%s", want, oversizeText)
		}
	}

	// With the render service gone the same command must answer in text.
	renderServer.Close()
	send(32, "悔卦")
	fallback := expectSend(10 * time.Second)
	if len(fallback.Params.Message) != 2 || fallback.Params.Message[1].Type != "text" {
		t.Fatalf("fallback segments = %+v", fallback.Params.Message)
	}
	textValue, _ := fallback.Params.Message[1].Data["text"].(string)
	for _, want := range []string{"【算一卦】", "群友名片", "卦象：", "诗词：", "解释：", "日期：", "状态：", "图片暂时不可用"} {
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
