package onebotv11

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type queryAction struct {
	Action string         `json:"action"`
	Params map[string]any `json:"params"`
	Echo   string         `json:"echo"`
}

func newQueryServer(t *testing.T, respond func(queryAction) any) (*httptest.Server, <-chan queryAction, <-chan struct{}) {
	t.Helper()
	actions := make(chan queryAction, 8)
	connected := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("query server websocket.Accept: %v", err)
			return
		}
		defer conn.CloseNow()
		select {
		case connected <- struct{}{}:
		default:
		}
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			var action queryAction
			if err := json.Unmarshal(data, &action); err != nil {
				t.Errorf("decode query action: %v", err)
				return
			}
			actions <- action
			response := map[string]any{
				"status": "ok", "retcode": 0, "echo": action.Echo,
				"data": respond(action),
			}
			if err := writeWSJSON(conn, response); err != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	return server, actions, connected
}

func newRunningQueryClient(t *testing.T, server *httptest.Server, connected <-chan struct{}) (*Client, context.Context) {
	t.Helper()
	client := newTestClient(t, "ws"+strings.TrimPrefix(server.URL, "http"), "query-token", noopDispatcher{})
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- client.Run(runCtx) }()
	select {
	case <-connected:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("query server never accepted the client")
	}
	waitForCondition(t, "query client connected", func() bool {
		return client.Stats().Connected
	})
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("query client did not stop")
		}
	})
	return client, context.Background()
}

// TestGetGroupInfoValidatesTheResponse covers the optional group-info query:
// the standard shape parses, and every malformed or mismatched shape fails
// without leaking the group name into the error.
func TestGetGroupInfoValidatesTheResponse(t *testing.T) {
	cases := []struct {
		name    string
		groupID int64
		respond any
		wantErr bool
		check   func(*testing.T, sdk.GroupInfo)
	}{
		{
			name: "standard", groupID: 20001,
			respond: map[string]any{"group_id": 20001, "group_name": "观测站", "member_count": 42, "max_member_count": 200},
			check: func(t *testing.T, info sdk.GroupInfo) {
				t.Helper()
				if info.GroupID != 20001 || info.GroupName != "观测站" || info.MemberCount != 42 || info.MaxMemberCount != 200 {
					t.Fatalf("info = %+v", info)
				}
			},
		},
		{name: "wrong group", groupID: 20001, respond: map[string]any{"group_id": 20002, "group_name": "另一个群"}, wantErr: true},
		{name: "null data", groupID: 20001, respond: nil, wantErr: true},
		{name: "array data", groupID: 20001, respond: []any{}, wantErr: true},
		{name: "string data", groupID: 20001, respond: "nope", wantErr: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			server, actions, connected := newQueryServer(t, func(action queryAction) any {
				if action.Action != "get_group_info" {
					t.Errorf("unexpected action %q", action.Action)
				}
				if got, _ := action.Params["group_id"].(float64); int64(got) != testCase.groupID {
					t.Errorf("group_id param = %v", action.Params["group_id"])
				}
				return testCase.respond
			})
			client, ctx := newRunningQueryClient(t, server, connected)
			info, err := client.GetGroupInfo(ctx, testCase.groupID)
			<-actions
			if testCase.wantErr {
				if err == nil {
					t.Fatalf("err = nil, info = %+v", info)
				}
				if strings.Contains(err.Error(), "观测站") || strings.Contains(err.Error(), "另一个群") {
					t.Fatalf("error leaks the group name: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("GetGroupInfo: %v", err)
			}
			if testCase.check != nil {
				testCase.check(t, info)
			}
		})
	}
}

// TestGetGroupInfoRejectsNonPositiveGroup proves an invalid id never hits the
// wire: the fake server records no action.
func TestGetGroupInfoRejectsNonPositiveGroup(t *testing.T) {
	server, actions, connected := newQueryServer(t, func(queryAction) any { return map[string]any{} })
	client, ctx := newRunningQueryClient(t, server, connected)
	if _, err := client.GetGroupInfo(ctx, 0); err == nil {
		t.Fatal("a zero group id was accepted")
	}
	if _, err := client.GetGroupInfo(ctx, -5); err == nil {
		t.Fatal("a negative group id was accepted")
	}
	select {
	case action := <-actions:
		t.Fatalf("an invalid id reached the wire: %+v", action)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestQueriesDecodeStandardActions(t *testing.T) {
	server, actions, connected := newQueryServer(t, func(action queryAction) any {
		switch action.Action {
		case "get_login_info":
			return map[string]any{"user_id": 10000, "nickname": "Otonashi"}
		case "get_msg":
			return map[string]any{
				"message_id": 70001, "message_type": "group", "user_id": 10001, "group_id": 20001,
				"time": 1794750000,
				"sender": map[string]any{
					"user_id": 10001, "nickname": "tester", "card": "测试名片", "role": "admin",
				},
				"message": []map[string]any{
					{"type": "text", "data": map[string]any{"text": "hello"}},
					{"type": "at", "data": map[string]any{"qq": "10002"}},
				},
			}
		case "get_group_member_info":
			return map[string]any{
				"group_id": 20001, "user_id": 10001,
				"nickname": "tester", "card": "测试名片", "role": "owner",
			}
		case "get_group_member_list":
			return []map[string]any{
				{"group_id": 20001, "user_id": 10001, "nickname": "tester", "card": "测试名片", "role": "owner"},
				{"group_id": 20001, "user_id": 10002, "nickname": "second", "card": "", "role": "member"},
			}
		default:
			return map[string]any{}
		}
	})
	client, ctx := newRunningQueryClient(t, server, connected)

	info, err := client.GetLoginInfo(ctx)
	if err != nil {
		t.Fatalf("GetLoginInfo() error = %v", err)
	}
	if info.UserID != 10000 || info.Nickname != "Otonashi" {
		t.Fatalf("login info = %+v", info)
	}
	action := <-actions
	if action.Action != "get_login_info" {
		t.Fatalf("first action = %q", action.Action)
	}

	record, err := client.GetMessage(ctx, 70001)
	if err != nil {
		t.Fatalf("GetMessage() error = %v", err)
	}
	if record.MessageID != 70001 || record.MessageType != "group" || record.UserID != 10001 || record.GroupID != 20001 || record.Time != 1794750000 {
		t.Fatalf("message record = %+v", record)
	}
	if record.Sender.Nickname != "tester" || record.Sender.Card != "测试名片" || record.Sender.Role != "admin" {
		t.Fatalf("sender = %+v", record.Sender)
	}
	if len(record.Message) != 2 || record.Message[0].Type != "text" || record.Message[1].Type != "at" {
		t.Fatalf("segments = %+v", record.Message)
	}
	action = <-actions
	if action.Action != "get_msg" || action.Params["message_id"] != float64(70001) {
		t.Fatalf("get_msg action = %+v", action)
	}

	member, err := client.GetGroupMemberInfo(ctx, 20001, 10001)
	if err != nil {
		t.Fatalf("GetGroupMemberInfo() error = %v", err)
	}
	if member.GroupID != 20001 || member.UserID != 10001 || member.Nickname != "tester" || member.Card != "测试名片" || member.Role != "owner" {
		t.Fatalf("member = %+v", member)
	}
	action = <-actions
	if action.Action != "get_group_member_info" || action.Params["group_id"] != float64(20001) || action.Params["user_id"] != float64(10001) {
		t.Fatalf("get_group_member_info action = %+v", action)
	}

	members, err := client.GetGroupMemberList(ctx, 20001)
	if err != nil {
		t.Fatalf("GetGroupMemberList() error = %v", err)
	}
	if len(members) != 2 || members[0].UserID != 10001 || members[0].Card != "测试名片" || members[1].UserID != 10002 || members[1].Role != "member" {
		t.Fatalf("member list = %+v", members)
	}
	action = <-actions
	if action.Action != "get_group_member_list" || action.Params["group_id"] != float64(20001) {
		t.Fatalf("get_group_member_list action = %+v", action)
	}
}

func TestGetMessageAcceptsNegativeMessageID(t *testing.T) {
	server, actions, connected := newQueryServer(t, func(action queryAction) any {
		return map[string]any{
			"message_id": -70001, "message_type": "group", "user_id": 10001, "group_id": 20001,
			"sender":  map[string]any{"user_id": 10001},
			"message": []map[string]any{{"type": "text", "data": map[string]any{"text": "synthetic"}}},
		}
	})
	client, ctx := newRunningQueryClient(t, server, connected)
	record, err := client.GetMessage(ctx, -70001)
	if err != nil {
		t.Fatalf("GetMessage(-70001) error = %v", err)
	}
	if record.MessageID != -70001 {
		t.Fatalf("message id = %d, want -70001", record.MessageID)
	}
	action := <-actions
	if action.Action != "get_msg" || action.Params["message_id"] != float64(-70001) {
		t.Fatalf("get_msg action = %+v", action)
	}
}

func TestQueriesRejectInvalidIDsLocally(t *testing.T) {
	server, actions, connected := newQueryServer(t, func(queryAction) any { return map[string]any{} })
	client, ctx := newRunningQueryClient(t, server, connected)

	if _, err := client.GetMessage(ctx, 0); err == nil {
		t.Fatal("GetMessage(0) accepted")
	}
	if _, err := client.GetGroupMemberInfo(ctx, 0, 10001); err == nil {
		t.Fatal("GetGroupMemberInfo(0, user) accepted")
	}
	if _, err := client.GetGroupMemberInfo(ctx, 20001, 0); err == nil {
		t.Fatal("GetGroupMemberInfo(group, 0) accepted")
	}
	if _, err := client.GetGroupMemberList(ctx, 0); err == nil {
		t.Fatal("GetGroupMemberList(0) accepted")
	}
	if _, err := client.GetGroupMemberList(ctx, -5); err == nil {
		t.Fatal("GetGroupMemberList(-5) accepted")
	}
	select {
	case action := <-actions:
		t.Fatalf("local validation still sent action %q", action.Action)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestGetMessageRejectsNonArrayMessage(t *testing.T) {
	server, _, connected := newQueryServer(t, func(action queryAction) any {
		id, _ := action.Params["message_id"].(float64)
		switch int64(id) {
		case 1:
			return map[string]any{"message_id": 1, "message": "hello"}
		case 2:
			return map[string]any{"message_id": 2, "message": nil}
		case 3:
			return map[string]any{"message_id": 3, "message": map[string]any{"type": "text"}}
		default:
			return map[string]any{"message_id": 4}
		}
	})
	client, ctx := newRunningQueryClient(t, server, connected)

	for _, test := range []struct {
		name string
		id   int64
		want string
	}{
		{"string message", 1, "string"},
		{"null message", 2, "null"},
		{"object message", 3, "object"},
		{"missing message", 4, "missing field"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := client.GetMessage(ctx, test.id)
			if err == nil || !strings.Contains(err.Error(), "get_msg requires array message") {
				t.Fatalf("GetMessage(%d) error = %v", test.id, err)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("GetMessage(%d) error = %v, want shape %q", test.id, err, test.want)
			}
		})
	}
}
