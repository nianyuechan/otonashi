package logier_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nianyuechan/otonashi/Otonashi/internal/app"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
)

func TestSignRoundTripThroughFakeOneBotAndRenderService(t *testing.T) {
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
	onebot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		conn, err := websocket.Accept(w, req, nil)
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
	cfg.Storage.Path = filepath.Join(tempStoreDir(t), "sign.sqlite")
	cfg.OneBot.URL = "ws" + strings.TrimPrefix(onebot.URL, "http")
	cfg.OneBot.AccessToken = "logier-sign-e2e"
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
			"sender":  map[string]any{"user_id": userID, "nickname": "签到群友"},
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
	assertCheckInCard := func(action actionEnvelope, userID int64) {
		t.Helper()
		if action.Params.MessageType != "group" || action.Params.GroupID != 100 {
			t.Fatalf("check-in target = %+v", action.Params)
		}
		if len(action.Params.Message) != 2 || action.Params.Message[0].Type != "at" || action.Params.Message[1].Type != "image" {
			t.Fatalf("check-in segments = %+v", action.Params.Message)
		}
		if at, _ := action.Params.Message[0].Data["qq"].(string); at != strconv.FormatInt(userID, 10) {
			t.Fatalf("check-in at target = %q, want %d", at, userID)
		}
		file, _ := action.Params.Message[1].Data["file"].(string)
		if _, ok := strings.CutPrefix(file, "base64://"); !ok {
			t.Fatalf("check-in image file = %q", file)
		}
		if _, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(file, "base64://")); err != nil {
			t.Fatalf("check-in image payload is not base64: %v", err)
		}
	}

	send(20, "#签到")
	assertCheckInCard(expectSend(10*time.Second), 20)
	send(30, "#打卡")
	assertCheckInCard(expectSend(10*time.Second), 30)

	// The oversized fixture is a real PNG: the HTTP client must decode it
	// successfully before the SDK send limit turns the plugin reply into text.
	renderPayload.Store(e2eOversizePNG(t))
	send(40, "#签到")
	oversize := expectSend(10 * time.Second)
	if len(oversize.Params.Message) != 2 || oversize.Params.Message[1].Type != "text" {
		t.Fatalf("oversize fallback segments = %+v", oversize.Params.Message)
	}
	oversizeText, _ := oversize.Params.Message[1].Data["text"].(string)
	for _, want := range []string{"【每日签到】", "签到成功", "累计好感：", "群内第", "渲染图片超过 8 MiB，已改为文字结果。"} {
		if !strings.Contains(oversizeText, want) {
			t.Fatalf("oversize fallback missing %q:\n%s", want, oversizeText)
		}
	}

	// The render service is gone: a repeat check-in still answers, in text.
	renderServer.Close()
	send(20, "#签到")
	fallback := expectSend(10 * time.Second)
	if len(fallback.Params.Message) != 2 || fallback.Params.Message[1].Type != "text" {
		t.Fatalf("fallback segments = %+v", fallback.Params.Message)
	}
	textValue, _ := fallback.Params.Message[1].Data["text"].(string)
	for _, want := range []string{"【每日签到】", "今日已签到", "累计好感：", "累计天数：1 天", "群内第"} {
		if !strings.Contains(textValue, want) {
			t.Fatalf("fallback text missing %q:\n%s", want, textValue)
		}
	}
	if calls := renderCalls.Load(); calls != 3 {
		t.Fatalf("render service calls = %d, want 3", calls)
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
