package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const (
	harnessToken  = "livescope-test-token"
	testAccountID = int64(200001)
	testUserID    = int64(100001)
	testGroupID   = int64(900001)
	otherUserID   = int64(100002)
)

func scopeArgs(configPath string) []string {
	return []string{
		"-enable-live-scope", "-config", configPath,
		"-account", fmt.Sprintf("%d", testAccountID),
		"-user", fmt.Sprintf("%d", testUserID),
		"-group", fmt.Sprintf("%d", testGroupID),
	}
}

func TestPrepareRequiresExplicitEnableScopeAndConfig(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"missing enable", []string{"-config", "config.yaml", "-account", "200001", "-user", "100001", "-group", "900001"}},
		{"missing config", []string{"-enable-live-scope", "-account", "200001", "-user", "100001", "-group", "900001"}},
		{"blank config", []string{"-enable-live-scope", "-config", "  ", "-account", "200001", "-user", "100001", "-group", "900001"}},
		{"positional argument", append(scopeArgs("config.yaml"), "extra")},
		{"missing account", []string{"-enable-live-scope", "-config", "config.yaml", "-user", "100001", "-group", "900001"}},
		{"zero account", []string{"-enable-live-scope", "-config", "config.yaml", "-account", "0", "-user", "100001", "-group", "900001"}},
		{"negative user", []string{"-enable-live-scope", "-config", "config.yaml", "-account", "200001", "-user", "-1", "-group", "900001"}},
		{"missing group", []string{"-enable-live-scope", "-config", "config.yaml", "-account", "200001", "-user", "100001"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := prepare(testCase.args); err == nil {
				t.Fatalf("prepare accepted %v", testCase.args)
			}
		})
	}
}

func TestPrepareReturnsTheExplicitScope(t *testing.T) {
	options, err := prepare(scopeArgs("config.yaml"))
	if err != nil {
		t.Fatalf("prepare rejected the explicit invocation: %v", err)
	}
	if options.configPath != "config.yaml" {
		t.Fatalf("config path = %q, want config.yaml", options.configPath)
	}
	if options.scope.AccountID != testAccountID || options.scope.UserID != testUserID || options.scope.GroupID != testGroupID {
		t.Fatalf("scope = %+v, want account/user/group %d/%d/%d",
			options.scope, testAccountID, testUserID, testGroupID)
	}
}

// ---------------------------------------------------------------------------
// End-to-end run through the real command path (config.Load → app.RunWith).
// ---------------------------------------------------------------------------

type recordedAction struct {
	Action string `json:"action"`
	Params struct {
		MessageType string `json:"message_type"`
		UserID      int64  `json:"user_id"`
		GroupID     int64  `json:"group_id"`
	} `json:"params"`
}

type runHarness struct {
	server    *httptest.Server
	incoming  chan []byte
	connected chan struct{}

	mu        sync.Mutex
	actions   []recordedAction
	messageID int64
}

func newRunHarness(t *testing.T) *runHarness {
	t.Helper()
	harness := &runHarness{incoming: make(chan []byte, 8), connected: make(chan struct{}, 1)}
	var writeMu sync.Mutex
	harness.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+harnessToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		select {
		case harness.connected <- struct{}{}:
		default:
		}
		go func() {
			for {
				_, payload, err := conn.Read(context.Background())
				if err != nil {
					return
				}
				var action recordedAction
				if err := json.Unmarshal(payload, &action); err != nil {
					return
				}
				harness.mu.Lock()
				harness.actions = append(harness.actions, action)
				harness.messageID++
				id := harness.messageID
				harness.mu.Unlock()
				response, err := json.Marshal(map[string]any{
					"status": "ok", "retcode": 0, "echo": localEcho(payload),
					"data": map[string]any{"message_id": id + 5000},
				})
				if err != nil {
					return
				}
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
			case <-r.Context().Done():
				return
			case data := <-harness.incoming:
				writeMu.Lock()
				err := conn.Write(context.Background(), websocket.MessageText, data)
				writeMu.Unlock()
				if err != nil {
					return
				}
			}
		}
	}))
	t.Cleanup(harness.server.Close)
	return harness
}

func localEcho(payload []byte) string {
	var request struct {
		Echo string `json:"echo"`
	}
	_ = json.Unmarshal(payload, &request)
	return request.Echo
}

func (h *runHarness) endpoint() string {
	return "ws" + strings.TrimPrefix(h.server.URL, "http")
}

func (h *runHarness) send(t *testing.T, event map[string]any) {
	t.Helper()
	data, err := json.Marshal(event)
	if err != nil {
		t.Fatalf("encode event: %v", err)
	}
	h.incoming <- data
}

func (h *runHarness) sendActions() []recordedAction {
	h.mu.Lock()
	defer h.mu.Unlock()
	result := make([]recordedAction, 0, len(h.actions))
	for _, action := range h.actions {
		if action.Action == "send_msg" {
			result = append(result, action)
		}
	}
	return result
}

func (h *runHarness) waitSends(t *testing.T, want int) []recordedAction {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		sends := h.sendActions()
		if len(sends) >= want {
			if len(sends) != want {
				t.Fatalf("send actions = %d, want %d: %+v", len(sends), want, sends)
			}
			return sends
		}
		if time.Now().After(deadline) {
			t.Fatalf("send actions = %d, want %d", len(sends), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRunRestrictedScopeEndToEnd(t *testing.T) {
	harness := newRunHarness(t)
	configPath := writeRunConfig(t, harness, filepath.Join(t.TempDir(), "livescope.sqlite"))

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	finished := make(chan int, 1)
	go func() {
		finished <- run(ctx, scopeArgs(configPath), &stdout, &stderr)
	}()
	select {
	case <-harness.connected:
	case <-time.After(20 * time.Second):
		t.Fatal("livescope never connected to the fake OneBot")
	}

	// Allowed private check-in: one reply to the authorised user.
	harness.send(t, privateEvent(testAccountID, testUserID, "#签到"))
	sends := harness.waitSends(t, 1)
	if sends[0].Params.MessageType != "private" || sends[0].Params.UserID != testUserID {
		t.Fatalf("allowed private reply target = %+v", sends[0])
	}

	// Allowed group greeting: one reply to the authorised group.
	harness.send(t, groupEvent(testAccountID, testGroupID, testUserID, "早上好"))
	sends = harness.waitSends(t, 2)
	if sends[1].Params.MessageType != "group" || sends[1].Params.GroupID != testGroupID {
		t.Fatalf("allowed group reply target = %+v", sends[1])
	}

	// Rejected other-user command followed by an allowed command in the same
	// group partition: the dispatcher's FIFO barrier means the greeting reply
	// can only arrive after the rejected event has been fully handled. A total
	// of three sends therefore proves the other user's check-in produced none.
	harness.send(t, groupEvent(testAccountID, testGroupID, otherUserID, "#签到"))
	harness.send(t, groupEvent(testAccountID, testGroupID, testUserID, "早上好"))
	sends = harness.waitSends(t, 3)
	if sends[2].Params.MessageType != "group" || sends[2].Params.GroupID != testGroupID {
		t.Fatalf("second allowed group reply target = %+v", sends[2])
	}

	cancel()
	select {
	case code := <-finished:
		if code != 0 {
			t.Fatalf("livescope exit = %d, want 0; stderr:\n%s", code, stderr.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatal("livescope did not stop after context cancellation")
	}
	if !strings.Contains(stdout.String(), fmt.Sprintf("私聊 %d", testUserID)) || !strings.Contains(stdout.String(), fmt.Sprintf("群 %d", testGroupID)) {
		t.Fatalf("startup line does not describe the explicit scope:\n%s", stdout.String())
	}
}

func writeRunConfig(t *testing.T, harness *runHarness, storagePath string) string {
	t.Helper()
	quoted := func(value string) string { return fmt.Sprintf("%q", filepath.ToSlash(value)) }
	var document strings.Builder
	document.WriteString("onebot:\n")
	fmt.Fprintf(&document, "  url: %s\n", quoted(harness.endpoint()))
	fmt.Fprintf(&document, "  access_token: %q\n", harnessToken)
	document.WriteString("  request_timeout: 10s\n")
	document.WriteString("render:\n")
	document.WriteString("  url: \"http://127.0.0.1:1\"\n")
	document.WriteString("  timeout: 200ms\n")
	document.WriteString("  max_retries: 0\n")
	document.WriteString("  retry_backoff: 10ms\n")
	document.WriteString("  max_concurrent: 1\n")
	document.WriteString("  fallback_text: \"图片暂时不可用\"\n")
	document.WriteString("log:\n  level: error\n")
	document.WriteString("debug:\n  enabled: false\n")
	document.WriteString("  reply: \"[Otonashi] M1 调试回复\"\n")
	document.WriteString("dispatch:\n  max_concurrent: 1\n  queue_size: 64\n")
	document.WriteString("storage:\n  backend: sqlite\n")
	fmt.Fprintf(&document, "  path: %s\n", quoted(storagePath))
	document.WriteString("plugins:\n")
	document.WriteString("  settings:\n")
	document.WriteString("    logier.sign:\n")
	document.WriteString("      defaults:\n        enabled: true\n")

	path := filepath.Join(t.TempDir(), "livescope.yaml")
	if err := os.WriteFile(path, []byte(document.String()), 0o600); err != nil {
		t.Fatalf("write livescope config: %v", err)
	}
	return path
}

func privateEvent(selfID, userID int64, text string) map[string]any {
	return map[string]any{
		"post_type": "message", "message_type": "private", "sub_type": "friend", "self_id": selfID,
		"user_id": userID, "message_id": 4100 + userID,
		"message": []map[string]any{{"type": "text", "data": map[string]any{"text": text}}},
		"sender":  map[string]any{"user_id": userID, "nickname": "受限联调"},
	}
}

func groupEvent(selfID, groupID, userID int64, text string) map[string]any {
	return map[string]any{
		"post_type": "message", "message_type": "group", "sub_type": "normal", "self_id": selfID,
		"group_id": groupID, "user_id": userID, "message_id": 4100 + userID,
		"message": []map[string]any{{"type": "text", "data": map[string]any{"text": text}}},
		"sender":  map[string]any{"user_id": userID, "nickname": "受限联调"},
	}
}
