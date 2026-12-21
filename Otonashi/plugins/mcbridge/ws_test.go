package mcbridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func waitUntil(t *testing.T, timeout time.Duration, condition func() bool, message string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal(message)
}

func dialTestWS(t *testing.T, rawURL, serverName, token string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	headers := http.Header{}
	if serverName != "" {
		headers.Set("x-self-name", url.QueryEscape(serverName))
	}
	if token != "" {
		headers.Set("Authorization", "Bearer "+url.QueryEscape(token))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return websocket.Dial(ctx, rawURL, &websocket.DialOptions{HTTPHeader: headers})
}

func readFrameMap(t *testing.T, ctx context.Context, conn *websocket.Conn) map[string]any {
	t.Helper()
	readCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, data, err := conn.Read(readCtx)
	if err != nil {
		t.Fatalf("read websocket frame: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("decode websocket frame %q: %v", string(data), err)
	}
	return decoded
}

func startFrameReader(ctx context.Context, conn *websocket.Conn) <-chan map[string]any {
	frames := make(chan map[string]any, 16)
	go func() {
		defer close(frames)
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var decoded map[string]any
			if err := json.Unmarshal(data, &decoded); err != nil {
				continue
			}
			select {
			case frames <- decoded:
			case <-ctx.Done():
				return
			}
		}
	}()
	return frames
}

func senderMessages(sender *captureSender) []sdk.Outgoing {
	sender.mu.Lock()
	defer sender.mu.Unlock()
	return append([]sdk.Outgoing(nil), sender.messages...)
}

func waitSenderCount(t *testing.T, sender *captureSender, want int) []sdk.Outgoing {
	t.Helper()
	waitUntil(t, 2*time.Second, func() bool { return sender.count() >= want }, "timed out waiting for forwarded QQ messages")
	return senderMessages(sender)
}

func startPluginBridge(t *testing.T, instance *plugin, cfg sdk.ConfigView, sender sdk.Sender) (context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- instance.runBridge(ctx, &sdk.TaskContext{Config: cfg, Sender: sender})
	}()
	return cancel, done
}

func stopPluginBridge(t *testing.T, hub *bridgeHub, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runBridge returned error on shutdown: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runBridge did not return after context cancellation")
	}
	if hub != nil {
		hub.mu.RLock()
		remaining := len(hub.conns)
		hub.mu.RUnlock()
		if remaining != 0 {
			t.Fatalf("bridge hub still has %d connections after shutdown", remaining)
		}
	}
}

func TestReverseWSServerAuthAndDuplicate(t *testing.T) {
	sender := &captureSender{}
	hub := newBridgeHub(20 * time.Millisecond)
	token := "secret token+/"
	cfg := Config{
		Enabled:         true,
		WSServerEnabled: true,
		WSServerAddr:    "127.0.0.1:0",
		WSServerPath:    "/minecraft/ws",
		WSServerToken:   token,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- hub.Run(ctx, cfg, sender) }()
	waitUntil(t, 2*time.Second, func() bool { return hub.ServerAddr() != "" }, "reverse websocket server did not start")
	rawURL := "ws://" + hub.ServerAddr() + "/minecraft/ws"

	if _, resp, err := dialTestWS(t, rawURL, "主服", ""); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing token response = %#v err=%v, want 401", resp, err)
	}
	if _, resp, err := dialTestWS(t, rawURL, "主服", "wrong-token"); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token response = %#v err=%v, want 401", resp, err)
	}

	conn, resp, err := dialTestWS(t, rawURL, "主服", token)
	if err != nil {
		t.Fatalf("valid reverse websocket dial: %v (resp=%#v)", err, resp)
	}
	defer conn.CloseNow()
	waitUntil(t, 2*time.Second, func() bool { return hub.Connected("主服") }, "valid reverse connection was not registered")

	if _, dupResp, dupErr := dialTestWS(t, rawURL, "主服", token); dupErr == nil || dupResp == nil || dupResp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate connection response = %#v err=%v, want 409", dupResp, dupErr)
	}
	if !hub.Connected("主服") {
		t.Fatal("duplicate attempt replaced the active connection")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("hub.Run error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("hub.Run did not return after cancellation")
	}
	if hub.Connected("主服") {
		t.Fatal("hub still reports connected after shutdown")
	}
}

func TestForwardWSClientHeadersAndReconnect(t *testing.T) {
	var mu sync.Mutex
	var headers []http.Header
	secondAccepted := make(chan struct{}, 1)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Clone()
		mu.Lock()
		headers = append(headers, header)
		index := len(headers)
		mu.Unlock()
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		if index == 1 {
			_ = conn.CloseNow()
			return
		}
		secondAccepted <- struct{}{}
		defer conn.CloseNow()
		for {
			if _, _, err := conn.Read(context.Background()); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"

	hub := newBridgeHub(20 * time.Millisecond)
	cfg := Config{
		Enabled: true,
		Servers: []ServerConfig{{
			Name:      "主服",
			Host:      "mc.example.com",
			WSEnabled: true,
			WSURL:     wsURL,
			WSToken:   "forward-token",
		}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- hub.Run(ctx, cfg, &captureSender{}) }()

	select {
	case <-secondAccepted:
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("forward websocket client did not reconnect after disconnect")
	}
	waitUntil(t, 2*time.Second, func() bool { return hub.Connected("主服") }, "reconnected forward client was not registered")

	mu.Lock()
	captured := append([]http.Header(nil), headers...)
	mu.Unlock()
	if len(captured) < 2 {
		t.Fatalf("mock server accepted %d connections, want at least 2", len(captured))
	}
	for _, header := range captured {
		name, err := url.QueryUnescape(header.Get("x-self-name"))
		if err != nil || name != "主服" {
			t.Fatalf("x-self-name = %q (err=%v), want 主服", header.Get("x-self-name"), err)
		}
		if got := header.Get("Authorization"); got != "Bearer forward-token" {
			t.Fatalf("Authorization = %q, want Bearer forward-token", got)
		}
	}

	if err := hub.SendJSON(context.Background(), "主服", map[string]any{"api": "ping"}); err != nil {
		t.Fatalf("SendJSON after reconnect: %v", err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("hub.Run error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("hub.Run did not return after cancellation")
	}
	if hub.Connected("主服") {
		t.Fatal("forward connection still registered after shutdown")
	}
}

func TestForwardWSClientRespectsMaxAttempts(t *testing.T) {
	hub := newBridgeHub(10 * time.Millisecond)
	cfg := Config{
		Enabled: true,
		Servers: []ServerConfig{{
			Name:          "离线服",
			Host:          "127.0.0.1",
			WSEnabled:     true,
			WSURL:         "ws://127.0.0.1:1/ws",
			WSMaxAttempts: 2,
		}},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- hub.Run(ctx, cfg, &captureSender{}) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("hub.Run with max attempts returned error: %v", err)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("hub.Run did not return after forward client exhausted max attempts")
	}
}

func TestMCEventForwardingToBoundGroupsAndFilter(t *testing.T) {
	sender := &captureSender{}
	hub := newBridgeHub(20 * time.Millisecond)
	cfg := Config{
		Enabled:         true,
		WSServerEnabled: true,
		WSServerAddr:    "127.0.0.1:0",
		WSServerPath:    "/minecraft/ws",
		Servers: []ServerConfig{
			{
				Name:            "主服",
				Host:            "mc.example.com",
				ChatSyncEnabled: true,
				GroupIDs:        []int64{1001, 1002},
				SyncEvents:      []string{"chat", "join", "quit", "death"},
			},
			{
				Name:            "过滤服",
				Host:            "filter.example.com",
				ChatSyncEnabled: true,
				GroupIDs:        []int64{2001},
				SyncEvents:      []string{"chat"},
			},
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- hub.Run(ctx, cfg, sender) }()
	waitUntil(t, 2*time.Second, func() bool { return hub.ServerAddr() != "" }, "reverse websocket server did not start")
	rawURL := "ws://" + hub.ServerAddr() + "/minecraft/ws"

	conn, _, err := dialTestWS(t, rawURL, "主服", "")
	if err != nil {
		cancel()
		t.Fatalf("dial reverse websocket: %v", err)
	}
	waitUntil(t, 2*time.Second, func() bool { return hub.Connected("主服") }, "reverse connection missing")

	writeEvent := func(payload map[string]any) {
		encoded, marshalErr := json.Marshal(payload)
		if marshalErr != nil {
			t.Fatalf("marshal event: %v", marshalErr)
		}
		writeCtx, writeCancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := conn.Write(writeCtx, websocket.MessageText, encoded)
		writeCancel()
		if err != nil {
			t.Fatalf("write event: %v", err)
		}
	}

	writeEvent(map[string]any{
		"event_name":  "PlayerChatEvent",
		"server_name": "主服",
		"player":      map[string]any{"nickname": "Steve"},
		"message":     "hello world",
	})
	messages := waitSenderCount(t, sender, 2)
	for i, groupID := range []int64{1001, 1002} {
		if messages[i].MessageType != "group" || messages[i].GroupID != groupID {
			t.Fatalf("chat outgoing[%d] = %+v, want group %d", i, messages[i], groupID)
		}
		if got := senderText(messages[i]); got != "[主服] <Steve> hello world" {
			t.Fatalf("chat text = %q", got)
		}
	}

	writeEvent(map[string]any{
		"post_type":   "notice",
		"sub_type":    "join",
		"server_name": "主服",
		"player":      map[string]any{"nickname": "Alex"},
	})
	messages = waitSenderCount(t, sender, 4)
	if got := senderText(messages[2]); got != "[主服] Alex 加入了游戏" {
		t.Fatalf("join text = %q", got)
	}

	writeEvent(map[string]any{
		"event_name":  "PlayerQuitEvent",
		"server_name": "主服",
		"player":      map[string]any{"nickname": "Alex"},
	})
	messages = waitSenderCount(t, sender, 6)
	if got := senderText(messages[4]); got != "[主服] Alex 离开了游戏" {
		t.Fatalf("quit text = %q", got)
	}

	writeEvent(map[string]any{
		"event_name":  "PlayerDeathEvent",
		"server_name": "主服",
		"player":      map[string]any{"nickname": "Steve"},
		"message":     "Steve 被苦力怕炸死了",
	})
	messages = waitSenderCount(t, sender, 8)
	if got := senderText(messages[6]); got != "[主服] Steve 被苦力怕炸死了" {
		t.Fatalf("death text = %q", got)
	}

	filterConn, _, err := dialTestWS(t, rawURL, "过滤服", "")
	if err != nil {
		cancel()
		t.Fatalf("dial filter reverse websocket: %v", err)
	}
	defer filterConn.CloseNow()
	waitUntil(t, 2*time.Second, func() bool { return hub.Connected("过滤服") }, "filter connection missing")
	writeFilterEvent := func(payload map[string]any) {
		encoded, marshalErr := json.Marshal(payload)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		writeCtx, writeCancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := filterConn.Write(writeCtx, websocket.MessageText, encoded)
		writeCancel()
		if err != nil {
			t.Fatalf("write filter event: %v", err)
		}
	}
	writeFilterEvent(map[string]any{
		"event_name":  "PlayerChatEvent",
		"server_name": "过滤服",
		"player":      map[string]any{"nickname": "Steve"},
		"message":     "first",
	})
	messages = waitSenderCount(t, sender, 9)
	if got := senderText(messages[8]); got != "[过滤服] <Steve> first" {
		t.Fatalf("filter chat text = %q", got)
	}
	writeFilterEvent(map[string]any{
		"post_type":   "notice",
		"sub_type":    "join",
		"server_name": "过滤服",
		"player":      map[string]any{"nickname": "Alex"},
	})
	writeFilterEvent(map[string]any{
		"event_name":  "PlayerQuitEvent",
		"server_name": "过滤服",
		"player":      map[string]any{"nickname": "Alex"},
	})
	writeFilterEvent(map[string]any{
		"event_name":  "PlayerDeathEvent",
		"server_name": "过滤服",
		"player":      map[string]any{"nickname": "Alex"},
		"message":     "Alex 死了",
	})
	writeFilterEvent(map[string]any{
		"event_name":  "PlayerChatEvent",
		"server_name": "过滤服",
		"player":      map[string]any{"nickname": "Steve"},
		"message":     "marker",
	})
	messages = waitSenderCount(t, sender, 10)
	if got := senderText(messages[9]); got != "[过滤服] <Steve> marker" {
		t.Fatalf("filter marker text = %q", got)
	}
	for _, outgoing := range messages[9:] {
		text := senderText(outgoing)
		for _, forbidden := range []string{"加入了游戏", "离开了游戏", "Alex 死了"} {
			if strings.Contains(text, forbidden) {
				t.Fatalf("sync_events filter leaked %q in %q", forbidden, text)
			}
		}
	}

	_ = conn.CloseNow()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("hub.Run error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("hub.Run did not return after cancellation")
	}
}

func senderText(outgoing sdk.Outgoing) string {
	var builder strings.Builder
	for _, segment := range outgoing.Message {
		if segment.Type != "text" {
			continue
		}
		if text, ok := segment.Data["text"].(string); ok {
			builder.WriteString(text)
		}
	}
	return builder.String()
}

func TestBuildBroadcastPayloadTextAndImage(t *testing.T) {
	segments := []sdk.Segment{
		sdk.Text("你好"),
		{Type: "image", Data: map[string]any{"url": "https://example.com/a.png"}},
	}
	plain := buildBroadcastPayload("Alice", "测试群", true, ": ", false, segments)
	if plain["api"] != "broadcast" || plain["echo"] != "1" {
		t.Fatalf("payload envelope = %#v", plain)
	}
	plainJSON, _ := json.Marshal(plain)
	var decoded struct {
		API  string `json:"api"`
		Data struct {
			Message []struct {
				Type string         `json:"type"`
				Data map[string]any `json:"data"`
			} `json:"message"`
		} `json:"data"`
		Echo string `json:"echo"`
	}
	if err := json.Unmarshal(plainJSON, &decoded); err != nil {
		t.Fatalf("decode broadcast payload: %v", err)
	}
	if decoded.API != "broadcast" || decoded.Echo != "1" || len(decoded.Data.Message) != 3 {
		t.Fatalf("decoded plain payload = %+v json=%s", decoded, plainJSON)
	}
	if got := decoded.Data.Message[0].Data["text"]; got != "[测试群] Alice: " {
		t.Fatalf("speaker prefix = %v", got)
	}
	if got := decoded.Data.Message[0].Data["color"]; got != "white" {
		t.Fatalf("text color = %v", got)
	}
	if got := decoded.Data.Message[1].Data["text"]; got != "你好" {
		t.Fatalf("text segment = %v", got)
	}
	imageData := decoded.Data.Message[2].Data
	if imageData["text"] != "[图片]" || imageData["hover"] == nil || imageData["click"] != "https://example.com/a.png" {
		t.Fatalf("image component = %#v", imageData)
	}

	rich := buildBroadcastPayload("Alice", "测试群", false, ": ", true, segments)
	richJSON, _ := json.Marshal(rich)
	if !strings.Contains(string(richJSON), "CICode") || strings.Contains(string(richJSON), "[图片]") {
		t.Fatalf("chat image enabled payload = %s", richJSON)
	}
	if strings.Contains(string(richJSON), "[测试群]") {
		t.Fatalf("group name included while send_group_name=false: %s", richJSON)
	}
}

func TestQQToMCBroadcastOverWebSocketReturnsNext(t *testing.T) {
	replySender := &captureSender{}
	taskSender := &captureSender{}
	instance, handlers := newRegisteredPlugin(t, Options{})
	cfgView := newTestConfigView(t, map[string]any{
		"enabled":            true,
		"ws_server_enabled":  true,
		"ws_server_addr":     "127.0.0.1:0",
		"ws_server_path":     "/minecraft/ws",
		"send_group_name":    false,
		"chat_image_enabled": false,
		"servers": []any{map[string]any{
			"name":              "主服",
			"host":              "mc.example.com",
			"group_ids":         []int64{1001},
			"command_prefix":    "/mc ",
			"chat_sync_enabled": true,
			"say_prefix":        ": ",
			"sync_events":       []string{"chat", "join", "quit", "death"},
		}},
	})
	cancel, done := startPluginBridge(t, instance, cfgView, taskSender)
	waitUntil(t, 2*time.Second, func() bool { return instance.hub.ServerAddr() != "" }, "runBridge did not start reverse websocket server")

	conn, _, err := dialTestWS(t, "ws://"+instance.hub.ServerAddr()+"/minecraft/ws", "主服", "")
	if err != nil {
		stopPluginBridge(t, instance.hub, cancel, done)
		t.Fatalf("dial reverse websocket: %v", err)
	}
	defer conn.CloseNow()
	waitUntil(t, 2*time.Second, func() bool { return instance.hub.Connected("主服") }, "reverse connection missing")

	handler := handlers["mcbridge.rcon"]
	if handler == nil {
		t.Fatal("mcbridge.rcon handler missing")
	}
	ctx := newTestContext("", 1001, 5001, false, cfgView, nil, replySender)
	ctx.Event.Sender = sdk.SenderInfo{Nickname: "Alice"}
	ctx.Event.Message = []sdk.Segment{
		sdk.Text("你好 MC"),
		{Type: "image", Data: map[string]any{"url": "https://example.com/pic.png"}},
	}
	result, err := handler(context.Background(), ctx)
	if err != nil || result != sdk.Next {
		t.Fatalf("sync handler result=%v err=%v, want sdk.Next nil", result, err)
	}
	if replySender.count() != 0 {
		t.Fatalf("sync handler sent %d QQ replies, want 0", replySender.count())
	}
	frame := readFrameMap(t, context.Background(), conn)
	if frame["api"] != "broadcast" {
		t.Fatalf("broadcast api = %v", frame["api"])
	}
	data, _ := frame["data"].(map[string]any)
	message, _ := data["message"].([]any)
	if len(message) != 3 {
		t.Fatalf("broadcast message components = %#v", message)
	}
	var joined strings.Builder
	for _, item := range message {
		component, _ := item.(map[string]any)
		componentData, _ := component["data"].(map[string]any)
		if text, ok := componentData["text"].(string); ok {
			joined.WriteString(text)
		}
	}
	if got := joined.String(); got != "Alice: 你好 MC[图片]" {
		t.Fatalf("broadcast text = %q", got)
	}

	_ = conn.CloseNow()
	stopPluginBridge(t, instance.hub, cancel, done)
}

func TestQQToMCRCONFallbackTellrawEscapesJSON(t *testing.T) {
	var calls []string
	_, handlers := newRegisteredPlugin(t, Options{
		ExecRCON: func(_ context.Context, _, password, command string) (string, error) {
			if password == "" {
				t.Fatal("missing rcon password")
			}
			calls = append(calls, command)
			return "", nil
		},
	})
	cfgView := newTestConfigView(t, map[string]any{
		"enabled": true,
		"servers": []any{map[string]any{
			"name":              "主服",
			"host":              "mc.example.com",
			"rcon_enabled":      true,
			"rcon_host":         "127.0.0.1",
			"rcon_port":         25575,
			"rcon_password":     "rcon-secret-password",
			"group_ids":         []int64{1001},
			"command_prefix":    "/mc ",
			"chat_sync_enabled": true,
			"say_prefix":        ": ",
		}},
	})
	handler := handlers["mcbridge.rcon"]
	if handler == nil {
		t.Fatal("mcbridge.rcon handler missing")
	}
	replySender := &captureSender{}
	ctx := newTestContext("", 1001, 5001, false, cfgView, nil, replySender)
	ctx.Event.Sender = sdk.SenderInfo{Nickname: "Alice"}
	ctx.Event.Message = []sdk.Segment{sdk.Text("hi\"; op @a #")}
	result, err := handler(context.Background(), ctx)
	if err != nil || result != sdk.Next {
		t.Fatalf("fallback handler result=%v err=%v, want sdk.Next nil", result, err)
	}
	if len(calls) != 1 {
		t.Fatalf("tellraw calls = %d, want 1", len(calls))
	}
	const prefix = "tellraw @a "
	if !strings.HasPrefix(calls[0], prefix) {
		t.Fatalf("tellraw command = %q", calls[0])
	}
	var component struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(calls[0], prefix)), &component); err != nil {
		t.Fatalf("tellraw JSON invalid: %v (%q)", err, calls[0])
	}
	if component.Text != "Alice: hi\"; op @a #" {
		t.Fatalf("tellraw text = %q", component.Text)
	}
	if strings.Contains(calls[0], "\n") {
		t.Fatalf("tellraw command contains raw newline: %q", calls[0])
	}
	if strings.Contains(calls[0], "rcon-secret-password") {
		t.Fatal("tellraw command leaked rcon password")
	}
}

func TestTitleAndActionbarOverWebSocketAndPermissions(t *testing.T) {
	replySender := &captureSender{}
	taskSender := &captureSender{}
	instance, handlers := newRegisteredPlugin(t, Options{})
	cfgView := newTestConfigView(t, map[string]any{
		"enabled":           true,
		"ws_server_enabled": true,
		"ws_server_addr":    "127.0.0.1:0",
		"ws_server_path":    "/minecraft/ws",
		"servers": []any{map[string]any{
			"name":              "主服",
			"host":              "mc.example.com",
			"group_ids":         []int64{1001},
			"command_users":     []int64{2002},
			"chat_sync_enabled": true,
		}},
	})
	cancel, done := startPluginBridge(t, instance, cfgView, taskSender)
	waitUntil(t, 2*time.Second, func() bool { return instance.hub.ServerAddr() != "" }, "runBridge did not start reverse websocket server")
	conn, _, err := dialTestWS(t, "ws://"+instance.hub.ServerAddr()+"/minecraft/ws", "主服", "")
	if err != nil {
		stopPluginBridge(t, instance.hub, cancel, done)
		t.Fatalf("dial reverse websocket: %v", err)
	}
	defer conn.CloseNow()
	waitUntil(t, 2*time.Second, func() bool { return instance.hub.Connected("主服") }, "reverse connection missing")

	readCtx, readCancel := context.WithCancel(context.Background())
	defer readCancel()
	frames := startFrameReader(readCtx, conn)

	titleHandler := handlers["mcbridge.title"]
	actionbarHandler := handlers["mcbridge.actionbar"]
	if titleHandler == nil || actionbarHandler == nil {
		t.Fatal("title/actionbar handlers missing")
	}

	unauthorized := newTestContext("#mcst 入侵\n副标题", 1001, 1001, false, cfgView, nil, replySender)
	result, err := titleHandler(context.Background(), unauthorized)
	if err != nil || result != sdk.Stop {
		t.Fatalf("unauthorized title result=%v err=%v, want Stop nil", result, err)
	}
	if reply := replySender.lastText(); !strings.Contains(reply, "无权限") {
		t.Fatalf("unauthorized title reply = %q", reply)
	}
	select {
	case frame := <-frames:
		t.Fatalf("unauthorized user caused websocket frame: %#v", frame)
	case <-time.After(120 * time.Millisecond):
	}

	allowed := newTestContext("#mcst 主线标题\n副标题", 1001, 2002, false, cfgView, nil, replySender)
	before := replySender.count()
	result, err = titleHandler(context.Background(), allowed)
	if err != nil || result != sdk.Stop {
		t.Fatalf("whitelisted title result=%v err=%v, want Stop nil", result, err)
	}
	if replySender.count() != before+1 || !strings.Contains(replySender.lastText(), "已向") || !strings.Contains(replySender.lastText(), "主线标题") {
		t.Fatalf("title confirmation = %q", replySender.lastText())
	}
	select {
	case frame := <-frames:
		checkTitleFrame(t, frame, "主线标题", "副标题")
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for send_title websocket frame")
	}

	masterAction := newTestContext("#mcsa 状态提示", 1001, 9000, true, cfgView, nil, replySender)
	result, err = actionbarHandler(context.Background(), masterAction)
	if err != nil || result != sdk.Stop {
		t.Fatalf("master actionbar result=%v err=%v, want Stop nil", result, err)
	}
	if reply := replySender.lastText(); !strings.Contains(reply, "已向") || !strings.Contains(reply, "Actionbar") {
		t.Fatalf("actionbar confirmation = %q", reply)
	}
	select {
	case frame := <-frames:
		checkActionbarFrame(t, frame, "状态提示")
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for send_actionbar websocket frame")
	}

	readCancel()
	_ = conn.CloseNow()
	stopPluginBridge(t, instance.hub, cancel, done)
}

func checkTitleFrame(t *testing.T, frame map[string]any, title, subtitle string) {
	t.Helper()
	if frame["api"] != "send_title" {
		t.Fatalf("frame api = %v, want send_title (%#v)", frame["api"], frame)
	}
	data, _ := frame["data"].(map[string]any)
	if data["title"] != title || data["subtitle"] != subtitle {
		t.Fatalf("send_title data = %#v, want title=%q subtitle=%q", data, title, subtitle)
	}
}

func checkActionbarFrame(t *testing.T, frame map[string]any, text string) {
	t.Helper()
	if frame["api"] != "send_actionbar" {
		t.Fatalf("frame api = %v, want send_actionbar (%#v)", frame["api"], frame)
	}
	data, _ := frame["data"].(map[string]any)
	if data["message"] != text {
		t.Fatalf("send_actionbar data = %#v, want message=%q", data, text)
	}
}

func TestTitleAndActionbarRCONFallback(t *testing.T) {
	type call struct {
		addr     string
		password string
		command  string
	}
	var calls []call
	_, handlers := newRegisteredPlugin(t, Options{
		ExecRCON: func(_ context.Context, addr, password, command string) (string, error) {
			calls = append(calls, call{addr: addr, password: password, command: command})
			return "", nil
		},
	})
	cfgView := newTestConfigView(t, map[string]any{
		"enabled": true,
		"servers": []any{map[string]any{
			"name":           "主服",
			"host":           "mc.example.com",
			"rcon_enabled":   true,
			"rcon_host":      "127.0.0.1",
			"rcon_port":      25575,
			"rcon_password":  "rcon-secret-password",
			"group_ids":      []int64{1001},
			"command_prefix": "/mc ",
			"command_users":  []int64{2002},
		}},
	})
	replySender := &captureSender{}
	titleHandler := handlers["mcbridge.title"]
	actionbarHandler := handlers["mcbridge.actionbar"]

	unauthorized := newTestContext("#mcst 入侵", 1001, 1001, false, cfgView, nil, replySender)
	result, err := titleHandler(context.Background(), unauthorized)
	if err != nil || result != sdk.Stop || !strings.Contains(replySender.lastText(), "无权限") || len(calls) != 0 {
		t.Fatalf("unauthorized fallback result=%v err=%v calls=%d reply=%q", result, err, len(calls), replySender.lastText())
	}

	titleCtx := newTestContext("#mcst 主标题\n副标题", 1001, 2002, false, cfgView, nil, replySender)
	result, err = titleHandler(context.Background(), titleCtx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("rcon title result=%v err=%v", result, err)
	}
	if len(calls) != 2 {
		t.Fatalf("title RCON calls = %d, want 2", len(calls))
	}
	if calls[0].addr != "127.0.0.1:25575" || calls[0].password != "rcon-secret-password" {
		t.Fatalf("first RCON target = %+v", calls[0])
	}
	if calls[0].command != `title @a title {"text":"主标题"}` {
		t.Fatalf("title command = %q", calls[0].command)
	}
	if calls[1].command != `title @a subtitle {"text":"副标题"}` {
		t.Fatalf("subtitle command = %q", calls[1].command)
	}
	if !strings.Contains(replySender.lastText(), "已向") {
		t.Fatalf("title fallback confirmation = %q", replySender.lastText())
	}

	calls = nil
	actionCtx := newTestContext(`#mcsa 测试 "引号"`, 1001, 9000, true, cfgView, nil, replySender)
	result, err = actionbarHandler(context.Background(), actionCtx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("rcon actionbar result=%v err=%v", result, err)
	}
	if len(calls) != 1 {
		t.Fatalf("actionbar RCON calls = %d, want 1", len(calls))
	}
	const prefix = "title @a actionbar "
	if !strings.HasPrefix(calls[0].command, prefix) {
		t.Fatalf("actionbar command = %q", calls[0].command)
	}
	var component struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(calls[0].command, prefix)), &component); err != nil || component.Text != `测试 "引号"` {
		t.Fatalf("actionbar JSON = %q err=%v", calls[0].command, err)
	}
}

func TestStatusShowsWebSocketStates(t *testing.T) {
	taskSender := &captureSender{}
	instance, handlers := newRegisteredPlugin(t, Options{
		Ping: func(_ context.Context, address string, _ bool) (StatusResult, error) {
			return StatusResult{Address: address, Version: "1.20.4", Protocol: 765, Online: 2, Max: 10, LatencyMS: 12}, nil
		},
	})
	hubCfgView := newTestConfigView(t, map[string]any{
		"enabled":           true,
		"ws_server_enabled": true,
		"ws_server_addr":    "127.0.0.1:0",
		"ws_server_path":    "/minecraft/ws",
		"servers": []any{map[string]any{
			"name":      "主服",
			"host":      "mc.example.com",
			"group_ids": []int64{1001},
		}},
	})
	cancel, done := startPluginBridge(t, instance, hubCfgView, taskSender)
	waitUntil(t, 2*time.Second, func() bool { return instance.hub.ServerAddr() != "" }, "runBridge did not start reverse websocket server")
	conn, _, err := dialTestWS(t, "ws://"+instance.hub.ServerAddr()+"/minecraft/ws", "主服", "")
	if err != nil {
		stopPluginBridge(t, instance.hub, cancel, done)
		t.Fatalf("dial reverse websocket: %v", err)
	}
	defer conn.CloseNow()
	waitUntil(t, 2*time.Second, func() bool { return instance.hub.Connected("主服") }, "reverse connection missing")

	statusCfg := newTestConfigView(t, map[string]any{
		"enabled":           true,
		"ws_server_enabled": false,
		"servers": []any{
			map[string]any{"name": "主服", "host": "mc.example.com", "group_ids": []int64{1001}},
			map[string]any{"name": "关闭服", "host": "closed.example.com", "group_ids": []int64{1001}},
			map[string]any{"name": "待连服", "host": "pending.example.com", "group_ids": []int64{1001}, "ws_enabled": true, "ws_url": "ws://127.0.0.1:1/ws"},
		},
	})
	replySender := &captureSender{}
	result, err := handlers["mcbridge.status"](context.Background(), newTestContext("#mc状态", 1001, 1, false, statusCfg, nil, replySender))
	if err != nil || result != sdk.Stop {
		t.Fatalf("status result=%v err=%v", result, err)
	}
	reply := replySender.lastText()
	for _, want := range []string{"主服", "WebSocket：已连接", "关闭服", "WebSocket：关闭", "待连服", "WebSocket：未连接", "在线：2 / 10"} {
		if !strings.Contains(reply, want) {
			t.Fatalf("status reply missing %q: %q", want, reply)
		}
	}

	_ = conn.CloseNow()
	stopPluginBridge(t, instance.hub, cancel, done)
}

func TestRunBridgeNoConfigReturnsImmediately(t *testing.T) {
	instance, _ := newRegisteredPlugin(t, Options{})
	cfgView := newTestConfigView(t, map[string]any{
		"enabled":           true,
		"ws_server_enabled": false,
		"servers": []any{map[string]any{
			"name":         "未启用客户端服",
			"host":         "mc.example.com",
			"ws_enabled":   false,
			"ws_url":       "ws://127.0.0.1:1/ready",
			"rcon_enabled": false,
		}},
	})
	done := make(chan error, 1)
	go func() {
		done <- instance.runBridge(context.Background(), &sdk.TaskContext{Config: cfgView, Sender: &captureSender{}})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runBridge with no websocket config returned error: %v", err)
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("runBridge did not return immediately when neither websocket side is enabled")
	}
	if instance.hub.ServerAddr() != "" {
		t.Fatalf("runBridge started a listener with no websocket config: %q", instance.hub.ServerAddr())
	}
}

func TestRunBridgeGracefulShutdown(t *testing.T) {
	instance, _ := newRegisteredPlugin(t, Options{})
	cfgView := newTestConfigView(t, map[string]any{
		"enabled":           true,
		"ws_server_enabled": true,
		"ws_server_addr":    "127.0.0.1:0",
		"ws_server_path":    "/minecraft/ws",
	})
	cancel, done := startPluginBridge(t, instance, cfgView, &captureSender{})
	waitUntil(t, 2*time.Second, func() bool { return instance.hub.ServerAddr() != "" }, "runBridge did not start reverse websocket server")
	conn, _, err := dialTestWS(t, "ws://"+instance.hub.ServerAddr()+"/minecraft/ws", "主服", "")
	if err != nil {
		stopPluginBridge(t, instance.hub, cancel, done)
		t.Fatalf("dial reverse websocket: %v", err)
	}
	waitUntil(t, 2*time.Second, func() bool { return instance.hub.Connected("主服") }, "reverse connection missing")
	stopPluginBridge(t, instance.hub, cancel, done)
	_ = conn.CloseNow()
}

func TestParseConfigPhase2Extensions(t *testing.T) {
	cfg := parseConfig(newTestConfigView(t, map[string]any{
		"ws_server_enabled":  true,
		"ws_server_addr":     " 127.0.0.1:18090 ",
		"ws_server_path":     "custom/ws",
		"ws_server_token":    "server-token",
		"send_group_name":    true,
		"chat_image_enabled": true,
		"servers": []any{
			map[string]any{
				"name":              "主服",
				"host":              "mc.example.com",
				"ws_enabled":        true,
				"ws_url":            " ws://127.0.0.1:9000/ws ",
				"ws_token":          "client-token",
				"ws_max_attempts":   4,
				"chat_sync_enabled": true,
				"sync_events":       []string{"PlayerChatEvent", "join", "chat", ""},
				"say_prefix":        "说: ",
			},
			map[string]any{
				"name":            "默认服",
				"host":            "default.example.com",
				"ws_max_attempts": -3,
			},
		},
	}))
	if !cfg.WSServerEnabled || cfg.WSServerAddr != "127.0.0.1:18090" || cfg.WSServerPath != "/custom/ws" || cfg.WSServerToken != "server-token" {
		t.Fatalf("phase2 top-level config = %+v", cfg)
	}
	if !cfg.SendGroupName || !cfg.ChatImageEnabled {
		t.Fatalf("phase2 top-level booleans = %+v", cfg)
	}
	if len(cfg.Servers) != 2 {
		t.Fatalf("servers = %d, want 2", len(cfg.Servers))
	}
	server := cfg.Servers[0]
	if !server.WSEnabled || server.WSURL != "ws://127.0.0.1:9000/ws" || server.WSToken != "client-token" || server.WSMaxAttempts != 4 || !server.ChatSyncEnabled || server.SayPrefix != "说: " {
		t.Fatalf("phase2 server config = %+v", server)
	}
	if len(server.SyncEvents) != 2 || server.SyncEvents[0] != "chat" || server.SyncEvents[1] != "join" {
		t.Fatalf("normalized sync_events = %#v", server.SyncEvents)
	}
	fallback := cfg.Servers[1]
	if fallback.WSMaxAttempts != 0 || fallback.SayPrefix != ": " || len(fallback.SyncEvents) != 4 {
		t.Fatalf("default phase2 server config = %+v", fallback)
	}
}

func TestNewWithOptionsReconnectInterval(t *testing.T) {
	instance, _ := newRegisteredPlugin(t, Options{ReconnectInterval: 25 * time.Millisecond})
	if got := instance.hub.reconnectDelay(); got != 25*time.Millisecond {
		t.Fatalf("reconnectDelay = %v, want 25ms", got)
	}
	alias, _ := newRegisteredPlugin(t, Options{WSReconnectInterval: 35 * time.Millisecond})
	if got := alias.hub.reconnectDelay(); got != 35*time.Millisecond {
		t.Fatalf("alias reconnectDelay = %v, want 35ms", got)
	}
}

func TestHelpIncludesPhase2Commands(t *testing.T) {
	instance, _ := newRegisteredPlugin(t, Options{})
	sender := &captureSender{}
	result, err := instance.handleHelp(context.Background(), newTestContext("#mc帮助", 1001, 1, false, nil, nil, sender))
	if err != nil || result != sdk.Stop {
		t.Fatalf("help result=%v err=%v", result, err)
	}
	reply := sender.lastText()
	for _, want := range []string{"#mcst", "#mcsa", "chat_sync_enabled", "双向互通"} {
		if !strings.Contains(reply, want) {
			t.Fatalf("help reply missing %q: %q", want, reply)
		}
	}
}
