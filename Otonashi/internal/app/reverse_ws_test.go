package app

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nianyuechan/otonashi/Otonashi/internal/adapter/onebotv11"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
)

type reverseAction struct {
	Action string `json:"action"`
	Echo   string `json:"echo"`
	Params struct {
		MessageType string            `json:"message_type"`
		UserID      int64             `json:"user_id"`
		GroupID     int64             `json:"group_id"`
		Message     []message.Segment `json:"message"`
		Messages    []message.Segment `json:"messages"`
	} `json:"params"`
}

func TestReverseWSServesEventsAndOutboundActions(t *testing.T) {
	addr := freeTCPAddr(t)
	cfg := config.Default()
	cfg.Storage.Path = sqliteTempDir(t) + "/plugins.sqlite"
	cfg.OneBot.URL = ""
	cfg.OneBot.AccessToken = "reverse-token"
	cfg.OneBot.ReverseWS = config.ReverseWS{
		Enabled: true, Listen: addr, Path: config.DefaultReverseWSPath,
	}
	withOfflineMemes(t, &cfg)
	application, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()
	if err := application.plugins.Register(&accountEchoPlugin{}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan error, 1)
	stopped := false
	go func() { finished <- application.Run(ctx) }()
	defer func() {
		cancel()
		if stopped {
			return
		}
		select {
		case err := <-finished:
			if err != nil {
				t.Errorf("application Run() error = %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("application did not stop")
		}
	}()

	header := http.Header{
		"Authorization": []string{"Bearer reverse-token"},
		"X-Self-ID":     []string{"10001"},
	}
	conn, _, err := websocket.Dial(ctx, "ws://"+application.reverseAddr(t)+config.DefaultReverseWSPath,
		&websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatalf("reverse dial error = %v", err)
	}
	defer conn.CloseNow()
	waitForReverseAccountsOnline(t, application, 1)
	actions := make(chan reverseAction, 4)
	go serveReverseActions(conn, ctx, actions)

	event, _ := json.Marshal(map[string]any{
		"post_type": "message", "message_type": "group", "self_id": 10001,
		"group_id": 7001, "user_id": 2001, "message_id": 9001,
		"message": []map[string]any{{"type": "text", "data": map[string]any{"text": "account-echo"}}},
	})
	if err := conn.Write(ctx, websocket.MessageText, event); err != nil {
		t.Fatal(err)
	}
	reply := readReverseAction(t, actions, ctx)
	if reply.Action != "send_msg" || reply.Params.GroupID != 7001 || len(reply.Params.Message) != 1 {
		t.Fatalf("reply action = %+v", reply)
	}
	if text, _ := reply.Params.Message[0].Data["text"].(string); text != "account-10001" {
		t.Fatalf("reply text = %q", text)
	}

	content := []message.Segment{{Type: "node", Data: map[string]any{
		"name": "甲", "uin": "10001", "content": []message.Segment{message.Text("合并")},
	}}}
	if _, err := application.accounts.SendForwardMessageForAccount(ctx, 10001, message.Outgoing{
		MessageType: "group", GroupID: 7001,
		Message: []message.Segment{{Type: "forward", Data: map[string]any{"content": content}}},
	}); err != nil {
		t.Fatalf("SendForwardMessageForAccount() error = %v", err)
	}
	action := readReverseAction(t, actions, ctx)
	if action.Action != "send_forward_msg" || len(action.Params.Messages) != 1 || action.Params.Messages[0].Type != "node" {
		t.Fatalf("forward action = %+v", action)
	}

	if err := application.accounts.SendPokeForAccount(ctx, 10001, message.Poke{UserID: 2001, GroupID: 7001}); err != nil {
		t.Fatalf("SendPokeForAccount() error = %v", err)
	}
	action = readReverseAction(t, actions, ctx)
	if action.Action != "send_poke" || action.Params.UserID != 2001 || action.Params.GroupID != 7001 {
		t.Fatalf("poke action = %+v", action)
	}

	_ = conn.Close(websocket.StatusNormalClosure, "test done")
	cancel()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("application Run() error = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("application did not stop after reverse disconnect")
	}
	stopped = true
}

func waitForReverseAccountsGone(t *testing.T, application *App) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		application.accounts.mu.RLock()
		clients := len(application.accounts.clients)
		application.accounts.mu.RUnlock()
		online := 0
		for _, status := range application.accounts.AccountStatuses() {
			if status.Online {
				online++
			}
		}
		if clients == 0 && online == 0 {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("reverse clients were not removed: clients/stats=%+v", application.accounts.Stats())
}

func waitForReverseStats(t *testing.T, application *App, want func(onebotv11.Stats) bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var last onebotv11.Stats
	for time.Now().Before(deadline) {
		last = application.accounts.Stats()
		if want(last) {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("reverse stats did not reach expectation: %+v", last)
}

func TestReverseWSDisconnectArchivesCountersAcrossReconnects(t *testing.T) {
	addr := freeTCPAddr(t)
	cfg := config.Default()
	cfg.Storage.Path = sqliteTempDir(t) + "/plugins.sqlite"
	cfg.OneBot.URL = ""
	cfg.OneBot.AccessToken = "reverse-token"
	cfg.OneBot.ReverseWS = config.ReverseWS{
		Enabled: true, Listen: addr, Path: config.DefaultReverseWSPath,
	}
	withOfflineMemes(t, &cfg)
	application, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()

	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan error, 1)
	stopped := false
	go func() { finished <- application.Run(ctx) }()
	defer func() {
		cancel()
		if stopped {
			return
		}
		select {
		case err := <-finished:
			if err != nil {
				t.Errorf("application Run() error = %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("application did not stop")
		}
	}()

	header := http.Header{
		"Authorization": []string{"Bearer reverse-token"},
		"X-Self-ID":     []string{"10001"},
	}
	dial := func() *websocket.Conn {
		conn, _, err := websocket.Dial(ctx, "ws://"+application.reverseAddr(t)+config.DefaultReverseWSPath,
			&websocket.DialOptions{HTTPHeader: header})
		if err != nil {
			t.Fatalf("reverse dial error = %v", err)
		}
		return conn
	}

	// First connection: send a malformed frame so MalformedEventsTotal advances,
	// close normally, and wait until the router has removed the client.
	firstConn := dial()
	waitForReverseAccountsOnline(t, application, 1)
	if err := firstConn.Write(ctx, websocket.MessageText, []byte("{malformed")); err != nil {
		t.Fatal(err)
	}
	waitForReverseStats(t, application, func(stats onebotv11.Stats) bool {
		return stats.Connected && stats.ConnectTotal == 1 && stats.DisconnectTotal == 0 && stats.MalformedEventsTotal == 1
	})
	application.accounts.mu.RLock()
	firstClient := application.accounts.routes[10001].client
	application.accounts.mu.RUnlock()
	if firstClient == nil {
		t.Fatal("first reverse client was not routed")
	}
	_ = firstConn.Close(websocket.StatusNormalClosure, "first done")
	waitForReverseAccountsGone(t, application)
	stats := application.accounts.Stats()
	if stats.Connected || stats.ConnectTotal != 1 || stats.DisconnectTotal != 1 || stats.MalformedEventsTotal != 1 {
		t.Fatalf("stats after first disconnect = %+v, want Connected=false 1/1/1", stats)
	}
	// A duplicate cleanup call for the already-removed client must not
	// double-count the archived counters.
	application.accounts.removeClient(firstClient)
	stats = application.accounts.Stats()
	if stats.ConnectTotal != 1 || stats.DisconnectTotal != 1 || stats.MalformedEventsTotal != 1 {
		t.Fatalf("duplicate removeClient changed stats = %+v, want 1/1/1", stats)
	}

	// Second connection with the same self_id: counters must accumulate rather
	// than reset or double-count during predecessor replacement.
	secondConn := dial()
	waitForReverseAccountsOnline(t, application, 1)
	if err := secondConn.Write(ctx, websocket.MessageText, []byte("{malformed-again")); err != nil {
		t.Fatal(err)
	}
	waitForReverseStats(t, application, func(stats onebotv11.Stats) bool {
		return stats.Connected && stats.ConnectTotal == 2 && stats.DisconnectTotal == 1 && stats.MalformedEventsTotal == 2
	})
	_ = secondConn.Close(websocket.StatusNormalClosure, "second done")
	waitForReverseAccountsGone(t, application)
	stats = application.accounts.Stats()
	if stats.Connected || stats.ConnectTotal != 2 || stats.DisconnectTotal != 2 || stats.MalformedEventsTotal != 2 {
		t.Fatalf("stats after second disconnect = %+v, want Connected=false 2/2/2", stats)
	}
	if len(application.accounts.AccountStatuses()) > 0 {
		for _, status := range application.accounts.AccountStatuses() {
			if status.Online {
				t.Fatalf("offline reverse account still reported online: %+v", application.accounts.AccountStatuses())
			}
		}
	}

	cancel()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("application Run() error = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("application did not stop after reverse disconnect")
	}
	stopped = true
}

func (a *App) reverseAddr(t *testing.T) string {
	t.Helper()
	a.accounts.mu.RLock()
	server := a.accounts.reverse
	a.accounts.mu.RUnlock()
	if server == nil {
		t.Fatal("reverse server was not configured")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if addr := server.Addr(); addr != "" {
			return addr
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("reverse server did not bind")
	return ""
}

func waitForReverseAccountsOnline(t *testing.T, application *App, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		online := 0
		for _, status := range application.accounts.AccountStatuses() {
			if status.Online {
				online++
			}
		}
		if online == want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("reverse accounts online = %+v, want %d", application.accounts.AccountStatuses(), want)
}

func serveReverseActions(conn *websocket.Conn, ctx context.Context, actions chan<- reverseAction) {
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var action reverseAction
		if err := json.Unmarshal(data, &action); err != nil {
			continue
		}
		select {
		case actions <- action:
		case <-ctx.Done():
			return
		}
		response, _ := json.Marshal(map[string]any{
			"status": "ok", "retcode": 0, "echo": action.Echo,
			"data": map[string]any{"message_id": 100},
		})
		if err := conn.Write(ctx, websocket.MessageText, response); err != nil {
			return
		}
	}
}

func readReverseAction(t *testing.T, actions <-chan reverseAction, ctx context.Context) reverseAction {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case action := <-actions:
		return action
	case <-timer.C:
		t.Fatal("reverse action did not arrive")
	case <-ctx.Done():
		t.Fatal("reverse action wait was cancelled")
	}
	return reverseAction{}
}

func freeTCPAddr(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()
	return addr
}
