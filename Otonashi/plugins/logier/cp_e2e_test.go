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

// TestCPMakerRoundTripThroughFakeOneBotAndRenderService proves the offline CP
// chain end to end: a group message enters through the real OneBot adapter, the
// plugin queries get_group_member_list through the SDK extension, renders
// through the real HTTP render client, and sends At+image. The same-day repeat
// must not issue a second member-list query. A valid >8 MiB PNG must pass the
// real HTTP download and png.Decode, then fall back to the complete text with
// the same card fields.
func TestCPMakerRoundTripThroughFakeOneBotAndRenderService(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	pngBytes := e2ePNG(t)
	var renderPayload atomic.Value
	renderPayload.Store(pngBytes)
	var renderCalls atomic.Int32
	renderServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/render" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		renderCalls.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(renderPayload.Load().([]byte))
	}))
	defer renderServer.Close()

	incoming := make(chan []byte, 8)
	actions := make(chan actionEnvelope, 16)
	connected := make(chan struct{}, 1)
	var memberListCalls atomic.Int32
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
				var payload any
				if action.Action == "get_group_member_list" {
					memberListCalls.Add(1)
					payload = []map[string]any{
						{"group_id": 100, "user_id": 10, "nickname": "机器人", "role": "owner"},
						{"group_id": 100, "user_id": 20, "nickname": "请求者", "card": "请求者名片"},
						{"group_id": 100, "user_id": 10001, "nickname": "小满", "card": "小满"},
						{"group_id": 100, "user_id": 10002, "nickname": "阿雾", "card": "阿雾"},
						{"group_id": 200, "user_id": 20001, "nickname": "外群成员", "card": "外群成员"},
					}
				} else {
					payload = map[string]any{"message_id": 9300}
				}
				response, _ := json.Marshal(map[string]any{
					"status": "ok", "retcode": 0, "echo": action.Echo, "data": payload,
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
	cfg.Storage.Path = filepath.Join(tempStoreDir(t), "cp.sqlite")
	cfg.OneBot.URL = "ws" + strings.TrimPrefix(onebot.URL, "http")
	cfg.OneBot.AccessToken = "logier-cp-e2e"
	cfg.Render.URL = renderServer.URL
	cfg.Render.MaxRetries = 0
	cfg.Render.Timeout = 5 * time.Second
	withOfflineMemes(t, &cfg)
	application, err := app.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()

	finished := make(chan error, 1)
	go func() { finished <- application.Run(ctx) }()
	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		t.Fatal("fake OneBot never accepted the application")
	}

	send := func(userID int64, text string) {
		t.Helper()
		payload := map[string]any{
			"post_type": "message", "message_type": "group", "self_id": 10,
			"user_id": userID, "group_id": 100, "message_id": 900 + userID,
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
		for {
			select {
			case action := <-actions:
				if action.Action != "send_msg" {
					continue
				}
				return action
			case <-time.After(timeout):
				t.Fatal("no send_msg within the timeout")
			case <-ctx.Done():
				t.Fatal("test context ended while waiting for send_msg")
			}
		}
	}

	// First draw: member list query + image card. The other-group member must
	// never appear because the plugin filters it before sampling.
	send(20, "#今日CP")
	card := expectSend(10 * time.Second)
	if card.Params.MessageType != "group" || card.Params.GroupID != 100 {
		t.Fatalf("card target = %+v", card.Params)
	}
	if len(card.Params.Message) != 2 || card.Params.Message[0].Type != "at" || card.Params.Message[1].Type != "image" {
		t.Fatalf("first card segments = %+v", card.Params.Message)
	}
	file, _ := card.Params.Message[1].Data["file"].(string)
	payload, ok := strings.CutPrefix(file, "base64://")
	if !ok {
		t.Fatalf("card image file = %q, want base64://", file)
	}
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil || string(decoded) != string(pngBytes) {
		t.Fatalf("card image payload = %d bytes, err=%v", len(decoded), err)
	}

	// Same-day repeat: no second get_group_member_list, still an image card.
	send(20, "cp生成")
	repeat := expectSend(10 * time.Second)
	if len(repeat.Params.Message) != 2 || repeat.Params.Message[1].Type != "image" {
		t.Fatalf("repeat segments = %+v", repeat.Params.Message)
	}
	if got := memberListCalls.Load(); got != 1 {
		t.Fatalf("same-day repeat member list calls = %d, want 1", got)
	}

	// A valid >8 MiB PNG passes the real HTTP download and png.Decode, is then
	// rejected by the SDK facade, and must be answered with the complete text.
	renderPayload.Store(e2eOversizePNG(t))
	send(21, "#今日CP")
	oversize := expectSend(10 * time.Second)
	if len(oversize.Params.Message) != 2 || oversize.Params.Message[1].Type != "text" {
		t.Fatalf("oversize fallback segments = %+v", oversize.Params.Message)
	}
	text, _ := oversize.Params.Message[1].Data["text"].(string)
	for _, want := range []string{"【今日CP】", "对象：", "身份：QQ ", "日期：", "状态：", "渲染图片超过 8 MiB，已改为文字结果。"} {
		if !strings.Contains(text, want) {
			t.Fatalf("oversize fallback missing %q:\n%s", want, text)
		}
	}
	if got := memberListCalls.Load(); got != 2 {
		t.Fatalf("member list calls = %d, want 2 (first user + oversize user)", got)
	}
	if got := renderCalls.Load(); got != 3 {
		t.Fatalf("render service calls = %d, want 3", got)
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
