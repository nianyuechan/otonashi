package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type fakeAccountAction struct {
	Action string `json:"action"`
	Echo   string `json:"echo"`
	Params struct {
		MessageType string `json:"message_type"`
		UserID      int64  `json:"user_id"`
		GroupID     int64  `json:"group_id"`
		Message     []struct {
			Type string `json:"type"`
			Data struct {
				Text string `json:"text"`
			} `json:"data"`
		} `json:"message"`
	} `json:"params"`
}

// fakeAccountEndpoint is one independent fake OneBot server. Each endpoint
// records only actions that arrive on its own websocket, so a reply routed to
// the wrong account is observable as an unexpected action here.
type fakeAccountEndpoint struct {
	selfID    int64
	server    *httptest.Server
	connected chan struct{}
	events    chan []byte
	actions   chan fakeAccountAction
	done      chan struct{}
	closeOnce sync.Once
}

func newFakeAccountEndpoint(t *testing.T, selfID int64) *fakeAccountEndpoint {
	t.Helper()
	endpoint := &fakeAccountEndpoint{
		selfID:    selfID,
		connected: make(chan struct{}, 1),
		events:    make(chan []byte),
		actions:   make(chan fakeAccountAction, 8),
		done:      make(chan struct{}),
	}
	endpoint.server = httptest.NewServer(http.HandlerFunc(endpoint.handle))
	return endpoint
}

func (e *fakeAccountEndpoint) handle(w http.ResponseWriter, req *http.Request) {
	conn, err := websocket.Accept(w, req, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	select {
	case e.connected <- struct{}{}:
	default:
	}

	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	var writeMu sync.Mutex
	write := func(data []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.Write(ctx, websocket.MessageText, data)
	}

	go func() {
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var action fakeAccountAction
			if err := json.Unmarshal(data, &action); err != nil {
				continue
			}
			select {
			case e.actions <- action:
			default:
			}
			response, _ := json.Marshal(map[string]any{
				"status": "ok", "retcode": 0, "echo": action.Echo,
				"data": map[string]any{"user_id": e.selfID, "message_id": 100},
			})
			if err := write(response); err != nil {
				return
			}
		}
	}()

	for {
		select {
		case data := <-e.events:
			if err := write(data); err != nil {
				return
			}
		case <-ctx.Done():
			return
		case <-e.done:
			return
		}
	}
}

func (e *fakeAccountEndpoint) wsURL() string {
	return "ws" + strings.TrimPrefix(e.server.URL, "http")
}

func (e *fakeAccountEndpoint) pushEvent(t *testing.T, selfID, groupID, userID int64, text string) {
	t.Helper()
	event := map[string]any{
		"post_type": "message", "message_type": "group", "self_id": selfID,
		"group_id": groupID, "user_id": userID, "message_id": userID,
		"message": []map[string]any{{"type": "text", "data": map[string]any{"text": text}}},
	}
	data, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case e.events <- data:
	case <-time.After(2 * time.Second):
		t.Fatal("fake OneBot endpoint did not accept the event")
	}
}

func (e *fakeAccountEndpoint) nextAction(t *testing.T) fakeAccountAction {
	t.Helper()
	select {
	case action := <-e.actions:
		return action
	case <-time.After(2 * time.Second):
		t.Fatal("fake OneBot endpoint did not receive an action")
		return fakeAccountAction{}
	}
}

func (e *fakeAccountEndpoint) noAction(t *testing.T) {
	t.Helper()
	select {
	case action := <-e.actions:
		t.Fatalf("action was routed to the wrong account: %+v", action)
	case <-time.After(250 * time.Millisecond):
	}
}

func (e *fakeAccountEndpoint) close() {
	e.closeOnce.Do(func() {
		close(e.done)
		e.server.CloseClientConnections()
		e.server.Close()
	})
}

type accountEchoPlugin struct{}

func (p *accountEchoPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID: "test.account-echo", Version: "0.1.0", Priority: 200,
		Events: []string{"message"}, Capabilities: []sdk.Capability{sdk.CapabilityMessages},
	}
}

func (p *accountEchoPlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{ID: "test.account.echo", Event: "message", Pattern: `^account-echo$`}, func(ctx context.Context, pluginCtx *sdk.Context) (sdk.Result, error) {
		if pluginCtx == nil || pluginCtx.Event == nil {
			return sdk.Stop, nil
		}
		_, err := pluginCtx.Reply(ctx, sdk.Segment{
			Type: "text", Data: map[string]any{"text": fmt.Sprintf("account-%d", pluginCtx.Event.SelfID)},
		})
		return sdk.Stop, err
	})
}

func (p *accountEchoPlugin) Start(context.Context) error { return nil }
func (p *accountEchoPlugin) Stop(context.Context) error  { return nil }

func TestMultiAccountOutboundAndQueriesRouteBySelfID(t *testing.T) {
	first := newFakeAccountEndpoint(t, 10001)
	second := newFakeAccountEndpoint(t, 10002)
	defer first.close()
	defer second.close()

	cfg := config.Default()
	cfg.Storage.Path = sqliteTempDir(t) + "/plugins.sqlite"
	cfg.Debug.Enabled = false
	cfg.OneBot.URL = first.wsURL()
	cfg.OneBot.AccessToken = "multi-account-token"
	cfg.OneBot.Accounts = []config.OneBotAccount{
		{SelfID: 10001, URL: first.wsURL(), AccessToken: "multi-account-token"},
		{SelfID: 10002, URL: second.wsURL(), AccessToken: "multi-account-token"},
	}
	cfg.OneBot.DefaultAccount = 10001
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
	defer cancel()
	finished := make(chan error, 1)
	go func() { finished <- application.Run(ctx) }()
	for _, endpoint := range []*fakeAccountEndpoint{first, second} {
		select {
		case <-endpoint.connected:
		case <-time.After(10 * time.Second):
			t.Fatal("fake OneBot endpoint was not connected")
		}
	}
	waitForAccountsOnline(t, application, 2)
	if status := application.systemStatus(); status.Accounts.Total != 2 || status.Accounts.Online != 2 || len(status.Accounts.Items) != 2 {
		t.Fatalf("system account summary = %+v", status.Accounts)
	}

	// A task-style send with an explicit account must route immediately after
	// connection, before any inbound event has taught the router an identity.
	taskOutgoing := message.Outgoing{
		MessageType: "private", UserID: 3002,
		Message: []message.Segment{{Type: "text", Data: map[string]any{"text": "task-push"}}},
	}
	if _, err := application.accounts.SendMessageForAccount(ctx, 10002, taskOutgoing); err != nil {
		t.Fatalf("explicit-account task send error = %v", err)
	}
	taskAction := second.nextAction(t)
	first.noAction(t)
	if taskAction.Action != "send_msg" || taskAction.Params.MessageType != "private" || taskAction.Params.UserID != 3002 ||
		len(taskAction.Params.Message) != 1 || taskAction.Params.Message[0].Data.Text != "task-push" {
		t.Fatalf("unexpected explicit-account task action: %+v", taskAction)
	}

	first.pushEvent(t, 10001, 7001, 2001, "account-echo")
	firstAction := first.nextAction(t)
	second.noAction(t)
	assertAccountReply(t, firstAction, 7001, "account-10001")

	second.pushEvent(t, 10002, 7002, 2002, "account-echo")
	secondAction := second.nextAction(t)
	first.noAction(t)
	assertAccountReply(t, secondAction, 7002, "account-10002")

	// A query without an event context must use the explicit account rather
	// than the router default (10001).
	info, err := application.accounts.GetLoginInfoForAccount(ctx, 10002)
	if err != nil {
		t.Fatalf("GetLoginInfoForAccount() error = %v", err)
	}
	if info.UserID != 10002 {
		t.Fatalf("GetLoginInfoForAccount() user_id = %d, want 10002", info.UserID)
	}

	outgoing := message.Outgoing{
		MessageType: "private", UserID: 2001,
		Message: []message.Segment{{Type: "text", Data: map[string]any{"text": "unroutable"}}},
	}
	if _, err := application.accounts.SendMessageForAccount(ctx, 19999, outgoing); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("unknown account error = %v, want ErrAccountNotFound", err)
	}
	application.accounts.markOffline(application.onebot)
	if _, err := application.accounts.SendMessageForAccount(ctx, 10001, outgoing); !errors.Is(err, ErrAccountOffline) {
		t.Fatalf("offline account error = %v, want ErrAccountOffline", err)
	}

	if err := application.dispatcher.WaitContext(ctx); err != nil {
		t.Fatalf("dispatcher drain failed: %v", err)
	}
	cancel()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("application run error = %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("application did not stop")
	}
}

func waitForAccountsOnline(t *testing.T, application *App, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		statuses := application.accounts.AccountStatuses()
		online := 0
		for _, status := range statuses {
			if status.Online {
				online++
			}
		}
		if online == want && len(statuses) == want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	statuses := application.accounts.AccountStatuses()
	t.Fatalf("accounts online = %+v, want %d online", statuses, want)
}

func assertAccountReply(t *testing.T, action fakeAccountAction, groupID int64, text string) {
	t.Helper()
	if action.Action != "send_msg" || action.Params.MessageType != "group" || action.Params.GroupID != groupID {
		t.Fatalf("unexpected action target: %+v", action)
	}
	if len(action.Params.Message) != 1 || action.Params.Message[0].Data.Text != text {
		t.Fatalf("unexpected action text: %+v", action.Params.Message)
	}
}
