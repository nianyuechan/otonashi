package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/yenai"
)

// The identifiers below are synthetic test fixtures, not real accounts.
const (
	yenaiE2EAccount    int64 = 10001
	yenaiE2EMaster     int64 = 900
	yenaiE2EGroup      int64 = 300
	yenaiE2EAllowed    int64 = 424242
	yenaiE2EAllowedGrp int64 = 555666
	yenaiE2EApplicant  int64 = 4243
)

type yenaiAllowDoc struct {
	Users  []int64 `json:"users"`
	Groups []int64 `json:"groups"`
}

func waitForRunningPlugin(t *testing.T, application *App, id string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, running := range application.plugins.RunningPluginIDs() {
			if running == id {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%s never reached the running state", id)
}

// waitForOneBotConnects waits for the fake protocol end to be routable. The
// plugin may be running before the websocket handshake finishes, and a send
// attempted in that window fails with "account is offline" (visible under
// -race, where the handshake is slower).
func waitForOneBotConnects(t *testing.T, application *App) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if application.statusSnapshot().OneBot.Connected {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the fake OneBot connection never became routable")
}

func yenaiTextEvent(text string) *event.Event {
	return &event.Event{
		SelfID: yenaiE2EAccount, PostType: "message", MessageType: "group",
		GroupID: yenaiE2EGroup, UserID: yenaiE2EMaster,
		Message: []message.Segment{message.Text(text)},
	}
}

func dispatchAndWait(application *App, evt *event.Event) {
	application.dispatcher.Dispatch(context.Background(), evt)
	application.dispatcher.Wait()
}

func yenaiAllowState(t *testing.T, store sdk.KVStore, key string) yenaiAllowDoc {
	t.Helper()
	raw, err := store.Get(context.Background(), key)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return yenaiAllowDoc{}
	}
	if err != nil {
		t.Fatalf("read %s: %v", key, err)
	}
	var doc yenaiAllowDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("%s is not the allow JSON: %v (%s)", key, err, raw)
	}
	return doc
}

func yenaiLedger(t *testing.T, store sdk.KVStore, key string) []map[string]any {
	t.Helper()
	raw, err := store.Get(context.Background(), key)
	if err != nil {
		t.Fatalf("read %s: %v", key, err)
	}
	var items []map[string]any
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatalf("%s is not the request JSON: %v (%s)", key, err, raw)
	}
	return items
}

// TestYenaiSQLiteAllowListAndLedgerPersist is the end-to-end regression for the
// CompareAndSwap argument inversion: before the fix every one of these writes
// failed on a real SQLite store while the unit tests stayed green (ADR 0026 §3).
func TestYenaiSQLiteAllowListAndLedgerPersist(t *testing.T) {
	cfg := statsE2EConfig(t)
	cfg.Plugins.Masters = map[int64][]int64{yenaiE2EAccount: {yenaiE2EMaster}}
	cfg.Plugins.Cooldown = 0
	// A real WebSocket end makes every reply succeed, so a failed trigger can
	// only mean a handler error rather than "no account connected".
	fake := newYenaiFakeOneBot(t, "yenai-e2e-token")
	cfg.OneBot.URL = fake.wsURL()
	cfg.OneBot.AccessToken = "yenai-e2e-token"
	// One explicit account is what makes outbound replies routable before the
	// first event; the router gets the self id from this table.
	cfg.OneBot.Accounts = []config.OneBotAccount{{
		SelfID: yenaiE2EAccount, URL: fake.wsURL(), AccessToken: "yenai-e2e-token",
	}}

	application, err := NewWith(cfg, Options{ExtraPlugins: []sdk.Plugin{yenai.NewAssistant()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- application.Run(ctx) }()
	waitForRunningPlugin(t, application, yenai.AssistantID)
	waitForOneBotConnects(t, application)

	allowKey := "allow:" + "10001"
	requestKey := "requests:" + "10001"
	scoped := application.store.Scope(yenai.AssistantID)

	// 1. First allow write on an empty key.
	dispatchAndWait(application, yenaiTextEvent("#椰奶许可 用户 424242"))
	if doc := yenaiAllowState(t, scoped, allowKey); len(doc.Users) != 1 || doc.Users[0] != yenaiE2EAllowed {
		t.Fatalf("after first allow write: %+v", doc)
	}

	// 2. Append a second entry of the other kind.
	dispatchAndWait(application, yenaiTextEvent("#椰奶许可 群 555666"))
	doc := yenaiAllowState(t, scoped, allowKey)
	if len(doc.Users) != 1 || doc.Users[0] != yenaiE2EAllowed || len(doc.Groups) != 1 || doc.Groups[0] != yenaiE2EAllowedGrp {
		t.Fatalf("after second allow write: %+v", doc)
	}

	// 3. #椰奶名单 reads the persisted state; the reply must list both entries and
	// the write must not be disturbed.
	dispatchAndWait(application, yenaiTextEvent("#椰奶名单"))
	doc = yenaiAllowState(t, scoped, allowKey)
	if len(doc.Users) != 1 || len(doc.Groups) != 1 {
		t.Fatalf("#椰奶名单 disturbed the allow state: %+v", doc)
	}
	listReply := ""
	for _, text := range fake.sentTexts() {
		if strings.Contains(text, "椰奶助手白名单") {
			listReply = text
		}
	}
	if !strings.Contains(listReply, "424242") || !strings.Contains(listReply, "555666") {
		t.Fatalf("#椰奶名单 reply does not list both persisted entries: %q", listReply)
	}

	// 4. Remove one entry, then add a different one again.
	dispatchAndWait(application, yenaiTextEvent("#椰奶移除 用户 424242"))
	doc = yenaiAllowState(t, scoped, allowKey)
	if len(doc.Users) != 0 || len(doc.Groups) != 1 {
		t.Fatalf("after allow removal: %+v", doc)
	}
	dispatchAndWait(application, yenaiTextEvent("#椰奶许可 用户 100001"))
	doc = yenaiAllowState(t, scoped, allowKey)
	if len(doc.Users) != 1 || doc.Users[0] != 100001 {
		t.Fatalf("after re-adding another user: %+v", doc)
	}

	// 5. A friend request lands in the ledger on the real store.
	request := &event.Event{
		SelfID: yenaiE2EAccount, PostType: "request", RequestType: "friend",
		UserID: yenaiE2EApplicant, Flag: "fixture-flag-1", Comment: "fixture comment",
		Time: time.Now().Unix(),
	}
	dispatchAndWait(application, request)
	items := yenaiLedger(t, application.store.Scope(yenai.AssistantID), requestKey)
	if len(items) != 1 || items[0]["flag"] != "fixture-flag-1" || items[0]["user_id"] != float64(yenaiE2EApplicant) {
		t.Fatalf("ledger after one request: %+v", items)
	}

	// 6. #椰奶申请 is read-only: the ledger stays exactly as it was.
	dispatchAndWait(application, yenaiTextEvent("#椰奶申请"))
	if items := yenaiLedger(t, application.store.Scope(yenai.AssistantID), requestKey); len(items) != 1 {
		t.Fatalf("#椰奶申请 changed the ledger: %+v", items)
	}

	// No handler may have failed: a failed write would surface here.
	if stats := application.statusSnapshot().TriggerStats; stats.FailedTotal != 0 {
		t.Fatalf("failed triggers = %d, want 0 (a handler returned an error)", stats.FailedTotal)
	}

	cancel()
	select {
	case runErr := <-done:
		if runErr != nil {
			t.Fatalf("Run() error = %v", runErr)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if err := application.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	// 7. Both keys survive the process lifetime: reopen the same SQLite file.
	sideCtx, sideCancel := context.WithTimeout(context.Background(), 10*time.Second)
	backend, err := storage.Open(sideCtx, cfg.Storage.Path)
	sideCancel()
	if err != nil {
		t.Fatalf("reopen storage: %v", err)
	}
	persisted := backend.Scope(yenai.AssistantID)
	doc = yenaiAllowState(t, persisted, allowKey)
	if len(doc.Users) != 1 || doc.Users[0] != 100001 || len(doc.Groups) != 1 || doc.Groups[0] != yenaiE2EAllowedGrp {
		t.Fatalf("allow state after reopen: %+v", doc)
	}
	if items := yenaiLedger(t, persisted, requestKey); len(items) != 1 || items[0]["flag"] != "fixture-flag-1" {
		t.Fatalf("ledger after reopen: %+v", items)
	}
	if err := backend.Close(); err != nil {
		t.Fatalf("close side reader: %v", err)
	}
}

// yenaiFakeOneBot is a minimal OneBot v11 WebSocket endpoint: it accepts the
// connection with the configured token, records every action and answers with a
// successful retcode so plugin replies really go through the adapter.
type yenaiFakeOneBot struct {
	server *httptest.Server

	mu          sync.Mutex
	actions     []assemblyAction
	recordedRaw []json.RawMessage
	responder   func(assemblyAction, json.RawMessage) map[string]any
	nextID      int64
}

// setResponder overrides the default success response per action. Returning
// nil keeps the built-in message_id response. Call it before Run.
func (f *yenaiFakeOneBot) setResponder(responder func(assemblyAction, json.RawMessage) map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.responder = responder
}

// rawActions returns a copy of every raw action payload the fake received.
func (f *yenaiFakeOneBot) rawActions() []json.RawMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]json.RawMessage, len(f.recordedRaw))
	for index := range f.recordedRaw {
		out[index] = append(json.RawMessage(nil), f.recordedRaw[index]...)
	}
	return out
}

func newYenaiFakeOneBot(t *testing.T, token string) *yenaiFakeOneBot {
	t.Helper()
	fake := &yenaiFakeOneBot{}
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		conn, err := websocket.Accept(w, request, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		var writeMu sync.Mutex
		for {
			_, data, readErr := conn.Read(context.Background())
			if readErr != nil {
				return
			}
			var action assemblyAction
			if json.Unmarshal(data, &action) != nil {
				return
			}
			fake.mu.Lock()
			fake.actions = append(fake.actions, action)
			fake.recordedRaw = append(fake.recordedRaw, append(json.RawMessage(nil), data...))
			fake.nextID++
			messageID := fake.nextID
			responder := fake.responder
			fake.mu.Unlock()
			responseBody := map[string]any{
				"status": "ok", "retcode": 0, "echo": action.Echo,
				"data": map[string]any{"message_id": 900000 + messageID},
			}
			if responder != nil {
				if custom := responder(action, data); custom != nil {
					custom["echo"] = action.Echo
					responseBody = custom
				}
			}
			response, marshalErr := json.Marshal(responseBody)
			if marshalErr != nil {
				return
			}
			writeMu.Lock()
			writeErr := conn.Write(context.Background(), websocket.MessageText, response)
			writeMu.Unlock()
			if writeErr != nil {
				return
			}
		}
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

func (f *yenaiFakeOneBot) wsURL() string {
	return "ws" + strings.TrimPrefix(f.server.URL, "http")
}

// sentTexts returns every text segment the bot sent, in order.
func (f *yenaiFakeOneBot) sentTexts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.actions))
	for _, action := range f.actions {
		if action.Action != "send_msg" {
			continue
		}
		var b strings.Builder
		for _, segment := range action.Params.Message {
			if segment.Type != "text" {
				continue
			}
			if value, ok := segment.Data["text"].(string); ok {
				b.WriteString(value)
			}
		}
		out = append(out, b.String())
	}
	return out
}

// TestYenaiSQLiteRecallNoticeWithGroupNameAvatarAndStash runs the recall
// upgrade through the real SQLite store, plugin manager and a fake OneBot WS
// endpoint: a group message is stashed as {sender_name, segments}, then a
// group_recall delivers [image, text] with the queried group name, the stashed
// sender snapshot (get_group_member_info fails) and a merged-forward frame.
func TestYenaiSQLiteRecallNoticeWithGroupNameAvatarAndStash(t *testing.T) {
	cfg := statsE2EConfig(t)
	cfg.Plugins.Masters = map[int64][]int64{yenaiE2EAccount: {yenaiE2EMaster}}
	cfg.Plugins.Cooldown = 0
	if cfg.Plugins.Settings == nil {
		cfg.Plugins.Settings = make(map[string]pluginconfig.Layers, 1)
	}
	cfg.Plugins.Settings[yenai.AssistantID] = pluginconfig.Layers{
		Defaults: map[string]any{
			"enabled":                true,
			"recall_forward_group":   true,
			"recall_forward_masters": []int64{yenaiE2EMaster},
			"recall_avatar":          true,
		},
	}

	fake := newYenaiFakeOneBot(t, "yenai-recall-token")
	fake.setResponder(func(action assemblyAction, _ json.RawMessage) map[string]any {
		switch action.Action {
		case "get_group_info":
			return map[string]any{"status": "ok", "retcode": 0, "data": map[string]any{
				"group_id": yenaiE2EGroup, "group_name": "测试群",
				"member_count": 5, "max_member_count": 100,
			}}
		case "get_group_member_info":
			return map[string]any{"status": "failed", "retcode": 100, "message": "member lookup failed", "data": nil}
		}
		return nil
	})
	cfg.OneBot.URL = fake.wsURL()
	cfg.OneBot.AccessToken = "yenai-recall-token"
	cfg.OneBot.Accounts = []config.OneBotAccount{{
		SelfID: yenaiE2EAccount, URL: fake.wsURL(), AccessToken: "yenai-recall-token",
	}}

	avatarBytes := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10}
	var avatarMu sync.Mutex
	var avatarRequests []yenai.RecallAvatarRequest
	plugin := yenai.NewAssistantWithOptions(yenai.AssistantOptions{
		RecallAvatar: func(_ context.Context, request yenai.RecallAvatarRequest) yenai.RecallAvatarImage {
			avatarMu.Lock()
			avatarRequests = append(avatarRequests, request)
			avatarMu.Unlock()
			return yenai.RecallAvatarImage{Data: avatarBytes, MIME: "image/jpeg"}
		},
	})

	application, err := NewWith(cfg, Options{ExtraPlugins: []sdk.Plugin{plugin}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- application.Run(ctx) }()
	waitForRunningPlugin(t, application, yenai.AssistantID)
	waitForOneBotConnects(t, application)

	// 1. Group message from member 30 is stashed as {sender_name, segments}.
	dispatchAndWait(application, &event.Event{
		Time: time.Now().Unix(), SelfID: yenaiE2EAccount,
		PostType: "message", MessageType: "group",
		GroupID: yenaiE2EGroup, UserID: 30, MessageID: 4242,
		Message: []message.Segment{message.Text("秘密正文")},
		Sender:  event.Sender{UserID: 30, Nickname: "昵称乙", Card: "群名片甲"},
	})
	rawStash, err := application.store.Scope(yenai.AssistantID).Get(context.Background(), "recall:msg:10001:4242")
	if err != nil {
		t.Fatalf("read recall stash: %v", err)
	}
	var stash struct {
		SenderName string `json:"sender_name"`
		Segments   []struct {
			Type string         `json:"type"`
			Data map[string]any `json:"data"`
		} `json:"segments"`
	}
	if err := json.Unmarshal(rawStash, &stash); err != nil {
		t.Fatalf("decode stash %s: %v", rawStash, err)
	}
	if stash.SenderName != "群名片甲" || len(stash.Segments) != 1 || stash.Segments[0].Data["text"] != "秘密正文" {
		t.Fatalf("recall stash = %+v, want sender snapshot + segments", stash)
	}

	// 2. Push the group_recall notice.
	dispatchAndWait(application, &event.Event{
		Time: time.Now().Unix(), SelfID: yenaiE2EAccount,
		PostType: "notice", NoticeType: "group_recall",
		GroupID: yenaiE2EGroup, UserID: 30, OperatorID: 30, MessageID: 4242,
	})

	avatarMu.Lock()
	requests := append([]yenai.RecallAvatarRequest(nil), avatarRequests...)
	avatarMu.Unlock()
	if len(requests) != 1 {
		t.Fatalf("RecallAvatar calls = %d, want 1", len(requests))
	}
	if requests[0].AccountID != yenaiE2EAccount || requests[0].GroupID != yenaiE2EGroup ||
		requests[0].UserID != 30 || requests[0].Store == nil {
		t.Fatalf("RecallAvatar request = %+v", requests[0])
	}

	fake.mu.Lock()
	actions := append([]assemblyAction(nil), fake.actions...)
	fake.mu.Unlock()
	groupInfoCalls, memberInfoCalls := 0, 0
	var header *assemblyAction
	for index := range actions {
		action := actions[index]
		switch action.Action {
		case "get_group_info":
			groupInfoCalls++
		case "get_group_member_info":
			memberInfoCalls++
		case "send_msg":
			if action.Params.MessageType != "private" || action.Params.UserID != yenaiE2EMaster {
				continue
			}
			text := ""
			for _, segment := range action.Params.Message {
				if segment.Type == "text" {
					if value, ok := segment.Data["text"].(string); ok {
						text += value
					}
				}
			}
			if strings.Contains(text, "【椰奶】群聊撤回") {
				header = &actions[index]
			}
		}
	}
	if groupInfoCalls != 1 || memberInfoCalls == 0 {
		t.Fatalf("query calls = get_group_info %d, get_group_member_info %d", groupInfoCalls, memberInfoCalls)
	}
	if header == nil {
		t.Fatalf("no group recall header to master; actions = %+v", actions)
	}
	if len(header.Params.Message) != 2 || header.Params.Message[0].Type != "image" ||
		header.Params.Message[1].Type != "text" {
		t.Fatalf("header segments = %+v, want [image, text]", header.Params.Message)
	}
	file, _ := header.Params.Message[0].Data["file"].(string)
	const base64Prefix = "base64://"
	if !strings.HasPrefix(file, base64Prefix) {
		t.Fatalf("header image file = %q, want base64 data URI", file)
	}
	imageData, decodeErr := base64.StdEncoding.DecodeString(strings.TrimPrefix(file, base64Prefix))
	if decodeErr != nil || string(imageData) != string(avatarBytes) {
		t.Fatalf("header image bytes = %v (%v), want %v", imageData, decodeErr, avatarBytes)
	}
	headerText, _ := header.Params.Message[1].Data["text"].(string)
	for _, want := range []string{
		"【椰奶】群聊撤回", "账号：10001", "群聊：测试群（300）", "撤回人：群名片甲（30）",
	} {
		if !strings.Contains(headerText, want) {
			t.Fatalf("header text = %q, missing %q", headerText, want)
		}
	}
	if strings.Contains(headerText, "群聊管理撤回") || strings.Contains(headerText, "撤回内容降级") {
		t.Fatalf("header text = %q, want self-recall delivered as [image, text]", headerText)
	}

	// 3. The merged-forward frame carries the stashed sender snapshot as node name.
	var forwardBody []byte
	for _, raw := range fake.rawActions() {
		var envelope struct {
			Action string `json:"action"`
			Params struct {
				MessageType string          `json:"message_type"`
				UserID      int64           `json:"user_id"`
				Messages    json.RawMessage `json:"messages"`
			} `json:"params"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil || envelope.Action != "send_forward_msg" {
			continue
		}
		if envelope.Params.MessageType == "private" && envelope.Params.UserID == yenaiE2EMaster {
			forwardBody = raw
		}
	}
	if forwardBody == nil {
		t.Fatalf("no send_forward_msg action to master; raw actions = %s", fake.rawActions())
	}
	var forwardEnvelope struct {
		Params struct {
			Messages []struct {
				Type string `json:"type"`
				Data struct {
					Name    string `json:"name"`
					Uin     string `json:"uin"`
					Content []struct {
						Type string         `json:"type"`
						Data map[string]any `json:"data"`
					} `json:"content"`
				} `json:"data"`
			} `json:"messages"`
		} `json:"params"`
	}
	if err := json.Unmarshal(forwardBody, &forwardEnvelope); err != nil {
		t.Fatalf("decode forward frame: %v (%s)", err, forwardBody)
	}
	if len(forwardEnvelope.Params.Messages) != 1 {
		t.Fatalf("forward nodes = %+v, want 1", forwardEnvelope.Params.Messages)
	}
	node := forwardEnvelope.Params.Messages[0]
	if node.Type != "node" || node.Data.Name != "群名片甲" || node.Data.Uin != "30" ||
		len(node.Data.Content) != 1 || node.Data.Content[0].Data["text"] != "秘密正文" {
		t.Fatalf("forward node = %+v", node)
	}

	cancel()
	select {
	case runErr := <-done:
		if runErr != nil {
			t.Fatalf("Run() error = %v", runErr)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if err := application.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}
