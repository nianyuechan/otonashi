package logier_test

import (
	"context"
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
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

// TestNoticeRoundTripThroughFakeOneBot proves the real OneBot adapter path:
// group-increase notices query a standard member object only when the event
// carries no identity-consistent name. Production welcomes are At+avatar+text;
// this end-to-end case sets avatar_enabled=false so it stays offline and pins
// the At+text degradation, while welcome_avatar_test.go covers the image form.
// The 30s group cooldown suppresses the second welcome; group-decrease uses the
// optional member card_old and sends text only, without querying the departed
// member.
func TestNoticeRoundTripThroughFakeOneBot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	incoming := make(chan []byte, 8)
	actions := make(chan actionEnvelope, 16)
	connected := make(chan struct{}, 1)
	var memberQueries atomic.Int32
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
				switch action.Action {
				case "get_group_member_info":
					memberQueries.Add(1)
					payload = map[string]any{
						"group_id": 100, "user_id": 20,
						"nickname": "新成员昵称", "card": "新成员名片",
					}
				default:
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
	cfg.Storage.Path = filepath.Join(tempStoreDir(t), "notice.sqlite")
	cfg.OneBot.URL = "ws" + strings.TrimPrefix(onebot.URL, "http")
	cfg.OneBot.AccessToken = "logier-notice-e2e"
	// Keep the whole round trip offline: the production default would otherwise
	// download the real qlogo avatar for the newcomer.
	cfg.Plugins.Settings = map[string]pluginconfig.Layers{
		logier.WelcomePluginID: {Defaults: map[string]any{"avatar_enabled": false}},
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

	sendNotice := func(payload map[string]any) {
		t.Helper()
		payload["post_type"] = "notice"
		payload["self_id"] = 10
		if _, ok := payload["group_id"]; !ok {
			payload["group_id"] = 100
		}
		payload["time"] = 1700000000
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case incoming <- data:
		case <-ctx.Done():
			t.Fatal("test context ended while sending a notice")
		}
	}

	expectAction := func(name string, timeout time.Duration) actionEnvelope {
		t.Helper()
		for {
			select {
			case action := <-actions:
				if action.Action == name {
					return action
				}
			case <-time.After(timeout):
				t.Fatalf("no %s action within %v", name, timeout)
			case <-ctx.Done():
				t.Fatal("test context ended while waiting for an action")
			}
		}
	}

	expectNoSend := func(wait time.Duration) {
		t.Helper()
		deadline := time.After(wait)
		for {
			select {
			case action := <-actions:
				if action.Action == "send_msg" {
					t.Fatalf("unexpected send_msg: %+v", action.Params)
				}
			case <-deadline:
				return
			case <-ctx.Done():
				t.Fatal("test context ended while asserting no send")
			}
		}
	}

	actionText := func(action actionEnvelope) string {
		var text strings.Builder
		for _, segment := range action.Params.Message {
			if segment.Type == "text" {
				value, _ := segment.Data["text"].(string)
				text.WriteString(value)
			}
		}
		return text.String()
	}

	actionAt := func(action actionEnvelope) string {
		for _, segment := range action.Params.Message {
			if segment.Type == "at" {
				value, _ := segment.Data["qq"].(string)
				return value
			}
		}
		return ""
	}

	// Standard group_increase payload: no sender/member and no top-level
	// nickname. The plugin must rely on get_group_member_info for the name.
	sendNotice(map[string]any{
		"notice_type": "group_increase", "sub_type": "approve",
		"user_id": 20, "operator_id": 10,
	})
	query := expectAction("get_group_member_info", 10*time.Second)
	if query.Echo == "" {
		t.Fatalf("member query has no echo")
	}
	welcome := expectAction("send_msg", 10*time.Second)
	if welcome.Params.MessageType != "group" || welcome.Params.GroupID != 100 {
		t.Fatalf("welcome target = %+v", welcome.Params)
	}
	if len(welcome.Params.Message) != 2 ||
		welcome.Params.Message[0].Type != "at" ||
		welcome.Params.Message[1].Type != "text" {
		t.Fatalf("welcome segments = %+v", welcome.Params.Message)
	}
	if actionAt(welcome) != "20" {
		t.Fatalf("welcome at = %q", actionAt(welcome))
	}
	if !strings.Contains(actionText(welcome), "新成员昵称") {
		t.Fatalf("welcome text = %q", actionText(welcome))
	}
	for _, segment := range welcome.Params.Message {
		if segment.Type == "image" || segment.Type == "file" {
			t.Fatalf("welcome sent an image/file segment: %+v", segment)
		}
	}
	if memberQueries.Load() != 1 {
		t.Fatalf("member queries = %d", memberQueries.Load())
	}

	// Same account+group within 30s: no second query and no second send.
	sendNotice(map[string]any{
		"notice_type": "group_increase", "sub_type": "approve",
		"user_id": 20, "operator_id": 10,
	})
	expectNoSend(400 * time.Millisecond)
	if memberQueries.Load() != 1 {
		t.Fatalf("cooldown-hit welcome still queried: %d", memberQueries.Load())
	}

	// A different group is not suppressed by the first group's cooldown.
	sendNotice(map[string]any{
		"notice_type": "group_increase", "sub_type": "approve",
		"group_id": 101, "user_id": 20, "operator_id": 10,
	})
	second := expectAction("send_msg", 10*time.Second)
	if second.Params.GroupID != 101 {
		t.Fatalf("second welcome target = %+v", second.Params)
	}
	if !strings.Contains(actionText(second), "20") {
		t.Fatalf("identity-mismatched query did not fall back to id: %q", actionText(second))
	}

	// An increase notice whose root sender has no user_id but carries a member
	// object: the member's verified name is used, and the unconfirmed root
	// nickname must not be bound to that identity.
	queriesBeforeUnbound := memberQueries.Load()
	sendNotice(map[string]any{
		"notice_type": "group_increase", "sub_type": "approve",
		"group_id": 102, "user_id": 20, "operator_id": 10,
		"sender": map[string]any{"nickname": "unbound-name", "card_old": "unbound-card"},
		"member": map[string]any{"user_id": 20, "nickname": "verified-name", "card_old": "verified-card"},
	})
	unboundWelcome := expectAction("send_msg", 10*time.Second)
	if unboundWelcome.Params.GroupID != 102 {
		t.Fatalf("unbound welcome target = %+v", unboundWelcome.Params)
	}
	if text := actionText(unboundWelcome); !strings.Contains(text, "verified-name") {
		t.Fatalf("unbound welcome did not use the verified member name: %q", text)
	}
	if text := actionText(unboundWelcome); strings.Contains(text, "unbound-name") {
		t.Fatalf("unbound root nickname leaked into the welcome: %q", text)
	}
	if memberQueries.Load() != queriesBeforeUnbound {
		t.Fatalf("verified event name still queried the member list")
	}

	// Exit notice carries an optional member object. card_old wins, and no
	// get_group_member_info may be issued for a departed member.
	beforeQueries := memberQueries.Load()
	sendNotice(map[string]any{
		"notice_type": "group_decrease", "sub_type": "leave",
		"user_id": 20, "operator_id": 10,
		"member": map[string]any{
			"user_id": 20, "nickname": "退群昵称", "card": "退群名片", "card_old": "退群旧名片",
		},
	})
	exit := expectAction("send_msg", 10*time.Second)
	if exit.Params.MessageType != "group" || exit.Params.GroupID != 100 {
		t.Fatalf("exit target = %+v", exit.Params)
	}
	if len(exit.Params.Message) != 1 || exit.Params.Message[0].Type != "text" {
		t.Fatalf("exit segments = %+v", exit.Params.Message)
	}
	if got := actionText(exit); got != "退群旧名片(20) 永久的离开了我们" {
		t.Fatalf("exit text = %q", got)
	}
	if memberQueries.Load() != beforeQueries {
		t.Fatalf("exit queried the departed member")
	}

	// Same exit shape but the root sender has no identity: the member's
	// verified old card is used and the root sender's name is discarded.
	sendNotice(map[string]any{
		"notice_type": "group_decrease", "sub_type": "leave",
		"group_id": 103, "user_id": 20, "operator_id": 10,
		"sender": map[string]any{"nickname": "unbound-name", "card_old": "unbound-card"},
		"member": map[string]any{"user_id": 20, "nickname": "verified-name", "card_old": "verified-old-card"},
	})
	unboundExit := expectAction("send_msg", 10*time.Second)
	if got := actionText(unboundExit); got != "verified-old-card(20) 永久的离开了我们" {
		t.Fatalf("unbound exit text = %q", got)
	}
	if numQueriesAfterExit := memberQueries.Load(); numQueriesAfterExit != beforeQueries {
		t.Fatalf("unbound exit queried the departed member")
	}

	// Self increase and an unrelated notice produce no send.
	sendNotice(map[string]any{
		"notice_type": "group_increase", "sub_type": "approve",
		"user_id": 10, "operator_id": 10,
	})
	sendNotice(map[string]any{
		"notice_type": "group_card", "sub_type": "set",
		"user_id": 20,
	})
	expectNoSend(400 * time.Millisecond)
}
