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
)

type actionEnvelope struct {
	Action string `json:"action"`
	Echo   string `json:"echo"`
	Params struct {
		MessageType string `json:"message_type"`
		UserID      int64  `json:"user_id"`
		GroupID     int64  `json:"group_id"`
		Message     []struct {
			Type string         `json:"type"`
			Data map[string]any `json:"data"`
		} `json:"message"`
	} `json:"params"`
}

func TestPokeRoundTripThroughFakeOneBot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	incoming := make(chan []byte, 8)
	actions := make(chan actionEnvelope, 8)
	connected := make(chan struct{}, 1)
	var writeMu sync.Mutex

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	cfg.Storage.Path = filepath.Join(tempStoreDir(t), "poke.sqlite")
	cfg.OneBot.URL = "ws" + strings.TrimPrefix(server.URL, "http")
	cfg.OneBot.AccessToken = "logier-e2e-token"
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
	poke := func(userID, groupID, targetID int64) map[string]any {
		payload := map[string]any{
			"post_type": "notice", "notice_type": "notify", "sub_type": "poke",
			"self_id": 10, "user_id": userID, "target_id": targetID,
		}
		if groupID > 0 {
			payload["group_id"] = groupID
		}
		return payload
	}
	assertText := func(action actionEnvelope, messageType string, userID, groupID int64) {
		t.Helper()
		if action.Params.MessageType != messageType || action.Params.UserID != userID || action.Params.GroupID != groupID {
			t.Fatalf("poke reply target = %+v", action.Params)
		}
		if len(action.Params.Message) != 1 || action.Params.Message[0].Type != "text" {
			t.Fatalf("poke reply message = %+v", action.Params.Message)
		}
		text, _ := action.Params.Message[0].Data["text"].(string)
		if strings.TrimSpace(text) == "" || strings.HasPrefix(text, "[logier]") {
			t.Fatalf("poke reply text = %q, want a built-in reply", text)
		}
	}

	// A pokes B: the bot must stay silent.
	send(poke(20, 100, 30))
	select {
	case action := <-actions:
		t.Fatalf("poke aimed at another member produced %q", action.Action)
	case <-time.After(500 * time.Millisecond):
	}

	// Group poke aimed at the bot: with no emoji library configured, answer
	// with a built-in text reply in the group instead of the development
	// placeholder image.
	send(poke(20, 100, 10))
	assertText(expectAction("send_msg", 5*time.Second), "group", 0, 100)

	// Private poke aimed at the bot: reply in the private conversation.
	send(poke(20, 0, 10))
	assertText(expectAction("send_msg", 5*time.Second), "private", 20, 0)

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
