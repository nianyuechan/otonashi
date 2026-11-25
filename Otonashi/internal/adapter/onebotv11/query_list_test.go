package onebotv11

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// rawQueryReply lets a test drive the exact JSON shape of the data field.
// Data == nil omits the field entirely, which is different from JSON null.
type rawQueryReply struct {
	Status  string
	Retcode int64
	Message string
	Data    json.RawMessage
}

func newRawQueryServer(t *testing.T, respond func(queryAction) rawQueryReply) (*httptest.Server, <-chan queryAction, <-chan struct{}) {
	t.Helper()
	actions := make(chan queryAction, 16)
	connected := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("raw query server websocket.Accept: %v", err)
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
				t.Errorf("decode raw query action: %v", err)
				return
			}
			actions <- action
			reply := respond(action)
			response := map[string]any{
				"status": "ok", "retcode": 0, "echo": action.Echo,
			}
			if reply.Status != "" {
				response["status"] = reply.Status
			}
			if reply.Retcode != 0 {
				response["retcode"] = reply.Retcode
			}
			if reply.Message != "" {
				response["message"] = reply.Message
			}
			if reply.Data != nil {
				response["data"] = reply.Data
			}
			if err := writeWSJSON(conn, response); err != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	return server, actions, connected
}

func TestGetGroupMemberListShapes(t *testing.T) {
	server, _, connected := newRawQueryServer(t, func(action queryAction) rawQueryReply {
		groupID, _ := action.Params["group_id"].(float64)
		switch int64(groupID) {
		case 1:
			return rawQueryReply{Data: json.RawMessage(`[]`)}
		case 2:
			return rawQueryReply{Data: json.RawMessage(`null`)}
		case 3:
			return rawQueryReply{}
		case 4:
			return rawQueryReply{Data: json.RawMessage(`"oops"`)}
		case 5:
			return rawQueryReply{Data: json.RawMessage(`{"user_id":1}`)}
		case 7:
			return rawQueryReply{Data: json.RawMessage(`[null]`)}
		case 8:
			return rawQueryReply{Data: json.RawMessage(`[{"user_id":"PRIVATE-NICK"}]`)}
		case 9:
			return rawQueryReply{Retcode: 1200, Message: "denied"}
		default:
			return rawQueryReply{Data: json.RawMessage(`[]`)}
		}
	})
	client, ctx := newRunningQueryClient(t, server, connected)

	if members, err := client.GetGroupMemberList(ctx, 1); err != nil || len(members) != 0 || members == nil {
		t.Fatalf("empty list = %+v, err = %v; want non-nil empty slice and nil error", members, err)
	}

	for _, test := range []struct {
		name     string
		groupID  int64
		want     string
		apiError bool
	}{
		{"null", 2, "is null", false},
		{"missing data", 3, "has no data", false},
		{"string", 4, "requires an array response (got string)", false},
		{"object", 5, "requires an array response (got object)", false},
		{"null entry", 7, "invalid user_id", false},
		{"wrong field type", 8, "wrong type", false},
		{"protocol error", 9, "retcode=1200", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := client.GetGroupMemberList(ctx, test.groupID)
			if err == nil {
				t.Fatalf("GetGroupMemberList(%d) accepted", test.groupID)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
			if strings.Contains(err.Error(), "PRIVATE-NICK") {
				t.Fatalf("error echoed member content: %v", err)
			}
			var apiErr *APIError
			if errors.As(err, &apiErr) != test.apiError {
				t.Fatalf("APIError classification = %v, want %v (err=%v)", !test.apiError, test.apiError, err)
			}
		})
	}
}

func TestGetGroupMemberListHonorsCancellation(t *testing.T) {
	actions := make(chan queryAction, 1)
	connected := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("cancellation server websocket.Accept: %v", err)
			return
		}
		defer conn.CloseNow()
		select {
		case connected <- struct{}{}:
		default:
		}
		_, data, err := conn.Read(context.Background())
		if err != nil {
			return
		}
		var action queryAction
		if err := json.Unmarshal(data, &action); err != nil {
			t.Errorf("decode cancellation action: %v", err)
			return
		}
		actions <- action
		<-release
	}))
	defer server.Close()

	client, _ := newRunningQueryClient(t, server, connected)
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := client.GetGroupMemberList(ctx, 20001)
		result <- err
	}()

	select {
	case action := <-actions:
		if action.Action != "get_group_member_list" {
			t.Fatalf("action = %q", action.Action)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server never received the member list request")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("member list query ignored cancellation")
	}
	close(release)
}

// A syntactically corrupt member payload can only appear inside data after the
// outer response was already decoded, so drive the decoder helper directly.
func TestMemberListDecodeErrorKeepsShapeWithoutEchoingValues(t *testing.T) {
	var target []groupMemberResponse
	if err := json.Unmarshal([]byte(`[{"user_id":`), &target); err == nil {
		t.Fatal("corrupt JSON decoded without an error")
	} else if msg := describeMemberListDecodeError(err).Error(); !strings.Contains(msg, "malformed JSON") {
		t.Fatalf("error = %v, want malformed JSON diagnostic", msg)
	}
	if err := json.Unmarshal([]byte(`[{"user_id":"PRIVATE-NICK"}]`), &target); err == nil {
		t.Fatal("wrong field type decoded without an error")
	} else {
		msg := describeMemberListDecodeError(err).Error()
		if !strings.Contains(msg, "wrong type") {
			t.Fatalf("error = %v, want wrong type diagnostic", msg)
		}
		if strings.Contains(msg, "PRIVATE-NICK") {
			t.Fatalf("error echoed member content: %v", msg)
		}
	}
}
