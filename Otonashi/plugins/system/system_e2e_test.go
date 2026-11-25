package system_test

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
)

type actionEnvelope struct {
	Action string `json:"action"`
	Echo   string `json:"echo"`
	Params struct {
		MessageType string `json:"message_type"`
		UserID      int64  `json:"user_id"`
		GroupID     int64  `json:"group_id"`
		MessageID   int64  `json:"message_id"`
		Message     []struct {
			Type string         `json:"type"`
			Data map[string]any `json:"data"`
		} `json:"message"`
	} `json:"params"`
}

func (a actionEnvelope) text() string {
	var builder strings.Builder
	for _, segment := range a.Params.Message {
		if segment.Type != "text" {
			continue
		}
		if value, ok := segment.Data["text"].(string); ok {
			builder.WriteString(value)
		}
	}
	return builder.String()
}

func TestSystemCommandsRoundTripThroughFakeOneBot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	incoming := make(chan []byte, 8)
	actions := make(chan actionEnvelope, 16)
	connected := make(chan struct{}, 1)
	var writeMu sync.Mutex

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("websocket.Accept: %v", err)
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
					"data": map[string]any{"message_id": 9001},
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
	defer server.Close()

	cfg := config.Default()
	cfg.Storage.Path = filepath.Join(t.TempDir(), "plugins.sqlite")
	cfg.OneBot.URL = "ws" + strings.TrimPrefix(server.URL, "http")
	cfg.OneBot.AccessToken = "system-e2e-token"
	cfg.Plugins.Masters = map[int64][]int64{10: {20}}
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

	send := func(payload map[string]any) {
		t.Helper()
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case incoming <- data:
		case <-ctx.Done():
			t.Fatal("test context ended while sending event")
		}
	}
	expectAction := func(want string, timeout time.Duration) actionEnvelope {
		t.Helper()
		select {
		case action := <-actions:
			if action.Action != want {
				t.Fatalf("action = %q, want %q", action.Action, want)
			}
			return action
		case <-time.After(timeout):
			t.Fatalf("no %s action within %s", want, timeout)
		case <-ctx.Done():
			t.Fatal("test context ended while waiting for an action")
		}
		return actionEnvelope{}
	}
	expectSilence := func(duration time.Duration) {
		t.Helper()
		select {
		case action := <-actions:
			t.Fatalf("unexpected action %q: %+v", action.Action, action)
		case <-time.After(duration):
		}
	}

	message := func(messageType string, userID, groupID, messageID int64, text string, replyID string) map[string]any {
		segments := []map[string]any{}
		if replyID != "" {
			segments = append(segments, map[string]any{"type": "reply", "data": map[string]any{"id": replyID}})
		}
		segments = append(segments, map[string]any{"type": "text", "data": map[string]any{"text": text}})
		payload := map[string]any{
			"post_type": "message", "message_type": messageType, "self_id": 10,
			"user_id": userID, "message_id": messageID, "message": segments,
		}
		if groupID > 0 {
			payload["group_id"] = groupID
		}
		return payload
	}

	// Non-master "#撤回" is silent: no delete_msg and no permission text.
	send(message("group", 30, 100, 50, "#撤回", "111"))
	expectSilence(500 * time.Millisecond)

	// The master's quoted recall deletes the target and then the command.
	send(message("group", 20, 100, 51, "#撤回", "222"))
	first := expectAction("delete_msg", 5*time.Second)
	if first.Params.MessageID != 222 {
		t.Fatalf("first delete_msg id = %d, want 222", first.Params.MessageID)
	}
	second := expectAction("delete_msg", 5*time.Second)
	if second.Params.MessageID != 51 {
		t.Fatalf("second delete_msg id = %d, want 51", second.Params.MessageID)
	}

	// A non-master receives only the short session receipt.
	send(message("group", 30, 100, 60, "#状态", ""))
	statusAction := expectAction("send_msg", 5*time.Second)
	if statusAction.Params.MessageType != "group" || statusAction.Params.GroupID != 100 {
		t.Fatalf("public status target = %+v", statusAction.Params)
	}
	if got := statusAction.text(); got != "Otonashi 在线；当前会话：群 100" {
		t.Fatalf("public status text = %q", got)
	}

	// The master receives the full panel in private chat.
	send(message("private", 20, 0, 70, "#统计", ""))
	panelAction := expectAction("send_msg", 5*time.Second)
	if panelAction.Params.MessageType != "private" || panelAction.Params.UserID != 20 {
		t.Fatalf("master panel target = %+v", panelAction.Params)
	}
	panel := panelAction.text()
	for _, want := range []string{"—— Otonashi Status ——", "Go 运行时：", "HeapAlloc", "Dispatcher：", "运行插件："} {
		if !strings.Contains(panel, want) {
			t.Fatalf("master panel missing %q:\n%s", want, panel)
		}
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
