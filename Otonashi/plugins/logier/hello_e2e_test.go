package logier_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nianyuechan/otonashi/Otonashi/internal/app"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

// TestHelloRoundTripThroughFakeOneBot completes the Hello evidence gap: a real
// group and private message enter through the OneBot adapter, the mounted
// logier.hello handler answers, and the final send_msg is asserted. The group
// layer disables group 100, which must stay silent, while group 200 keeps the
// At+text greeting. With MaxConcurrent 1 the dispatcher processes the queue in
// arrival order, so a silent disabled event is settled before the next expected
// reply arrives instead of being asserted with a sleep.
func TestHelloRoundTripThroughFakeOneBot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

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
					"data": map[string]any{"message_id": 9400},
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
	cfg.Storage.Path = filepath.Join(tempStoreDir(t), "hello.sqlite")
	cfg.OneBot.URL = "ws" + strings.TrimPrefix(onebot.URL, "http")
	cfg.OneBot.AccessToken = "logier-hello-e2e"
	// One worker makes the per-partition queue order deterministic for the
	// disabled-group assertion below.
	cfg.Dispatch.MaxConcurrent = 1
	cfg.Plugins.Settings = map[string]pluginconfig.Layers{
		logier.HelloPluginID: {
			Defaults: map[string]any{"enabled": true},
			Groups:   map[string]map[string]any{"100": {"enabled": false}},
		},
	}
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

	sends := 0
	expectSend := func(timeout time.Duration) actionEnvelope {
		t.Helper()
		for {
			select {
			case action := <-actions:
				if action.Action != "send_msg" {
					continue
				}
				sends++
				return action
			case <-time.After(timeout):
				t.Fatal("no send_msg within the timeout")
			case <-ctx.Done():
				t.Fatal("test context ended while waiting for send_msg")
			}
		}
	}
	send := func(payload map[string]any) {
		t.Helper()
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
	groupMessage := func(userID, groupID int64, text string) map[string]any {
		return map[string]any{
			"post_type": "message", "message_type": "group", "self_id": 10,
			"user_id": userID, "group_id": groupID, "message_id": 940 + userID,
			"message": []map[string]any{{"type": "text", "data": map[string]any{"text": text}}},
			"sender":  map[string]any{"user_id": userID, "nickname": "群友", "card": "群友名片"},
		}
	}
	privateMessage := func(userID int64, text string) map[string]any {
		return map[string]any{
			"post_type": "message", "message_type": "private", "self_id": 10,
			"user_id": userID, "message_id": 950 + userID,
			"message": []map[string]any{{"type": "text", "data": map[string]any{"text": text}}},
			"sender":  map[string]any{"user_id": userID, "nickname": "私聊测试员"},
		}
	}

	// Disabled for group 100: this event must never produce a send_msg. It is
	// enqueued before the private greeting, and the single worker drains it
	// first, so the private reply arriving proves the silent case was handled.
	send(groupMessage(20, 100, "早上好"))
	send(privateMessage(20, "晚安"))
	privateReply := expectSend(10 * time.Second)
	if privateReply.Params.MessageType != "private" || privateReply.Params.UserID != 20 || privateReply.Params.GroupID != 0 {
		t.Fatalf("private greeting target = %+v", privateReply.Params)
	}
	if len(privateReply.Params.Message) != 1 || privateReply.Params.Message[0].Type != "text" {
		t.Fatalf("private greeting segments = %+v", privateReply.Params.Message)
	}
	privateText, _ := privateReply.Params.Message[0].Data["text"].(string)
	if strings.TrimSpace(privateText) == "" || strings.Contains(privateText, "http") {
		t.Fatalf("private greeting text = %q", privateText)
	}

	// Group 200 has no disabling layer: At the sender plus the offline text.
	send(groupMessage(21, 200, "早安"))
	groupReply := expectSend(10 * time.Second)
	if groupReply.Params.MessageType != "group" || groupReply.Params.GroupID != 200 {
		t.Fatalf("group greeting target = %+v", groupReply.Params)
	}
	if len(groupReply.Params.Message) != 2 ||
		groupReply.Params.Message[0].Type != "at" || groupReply.Params.Message[1].Type != "text" {
		t.Fatalf("group greeting segments = %+v", groupReply.Params.Message)
	}
	if at, _ := groupReply.Params.Message[0].Data["qq"].(string); at != "21" {
		t.Fatalf("group greeting at = %q, want the sender", at)
	}
	groupText, _ := groupReply.Params.Message[1].Data["text"].(string)
	if strings.TrimSpace(groupText) == "" || strings.Contains(groupText, "http") {
		t.Fatalf("group greeting text = %q", groupText)
	}

	// A near-miss phrase and the third greeting use the same private partition,
	// so the near miss is processed before the expected reply; exactly one new
	// send_msg must appear.
	send(privateMessage(20, "早安呀"))
	send(privateMessage(20, "午安"))
	afterMiss := expectSend(10 * time.Second)
	if afterMiss.Params.MessageType != "private" || afterMiss.Params.UserID != 20 {
		t.Fatalf("post-miss greeting target = %+v", afterMiss.Params)
	}
	if len(afterMiss.Params.Message) != 1 || afterMiss.Params.Message[0].Type != "text" {
		t.Fatalf("post-miss greeting segments = %+v", afterMiss.Params.Message)
	}

	// Four accepted messages, three replies: the disabled group event and the
	// near-miss phrase stayed silent.
	if sends != 3 {
		t.Fatalf("send_msg count = %d, want 3", sends)
	}
	select {
	case action := <-actions:
		t.Fatalf("unexpected extra action %q", action.Action)
	case <-time.After(500 * time.Millisecond):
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
