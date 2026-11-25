package onebotv11

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// TestGetMessageNormalizesStandardSenderIdentity pins the OneBot v11 standard
// get_msg shape: only sender.user_id is promised, top-level user_id/group_id
// are extensions. A standard response must still produce a usable identity,
// while top-level-only and agreeing responses keep working.
func TestGetMessageNormalizesStandardSenderIdentity(t *testing.T) {
	cases := []struct {
		name        string
		payload     string
		wantUser    int64
		wantRefusal string
	}{
		{
			name:     "sender only",
			payload:  `{"message_id":70001,"message_type":"group","time":1794750000,"sender":{"user_id":10001,"nickname":"synthetic"},"message":[{"type":"text","data":{"text":"synthetic"}}]}`,
			wantUser: 10001,
		},
		{
			name:     "top level only",
			payload:  `{"message_id":70001,"message_type":"group","user_id":10001,"time":1794750000,"message":[{"type":"text","data":{"text":"synthetic"}}]}`,
			wantUser: 10001,
		},
		{
			name:     "top level and sender agree",
			payload:  `{"message_id":70001,"message_type":"group","user_id":10001,"group_id":20001,"sender":{"user_id":10001},"message":[{"type":"text","data":{"text":"synthetic"}}]}`,
			wantUser: 10001,
		},
		{
			name:        "conflicting identities",
			payload:     `{"message_id":70001,"message_type":"group","user_id":10001,"sender":{"user_id":10002},"message":[{"type":"text","data":{"text":"synthetic"}}]}`,
			wantRefusal: "conflicting user identities",
		},
		{
			name:        "no identity",
			payload:     `{"message_id":70001,"message_type":"group","message":[{"type":"text","data":{"text":"synthetic"}}]}`,
			wantRefusal: "no valid user identity",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			server, _, connected := newQueryServer(t, func(queryAction) any {
				return json.RawMessage(test.payload)
			})
			client, ctx := newRunningQueryClient(t, server, connected)
			record, err := client.GetMessage(ctx, 70001)
			if test.wantRefusal != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantRefusal) {
					t.Fatalf("GetMessage() error = %v, want %q", err, test.wantRefusal)
				}
				return
			}
			if err != nil {
				t.Fatalf("GetMessage() error = %v", err)
			}
			if record.UserID != test.wantUser || record.Sender.UserID != test.wantUser {
				t.Fatalf("normalized identity = record %d sender %d, want %d", record.UserID, record.Sender.UserID, test.wantUser)
			}
			if record.GroupID != 0 && test.name == "sender only" {
				t.Fatalf("standard response invented group_id = %d", record.GroupID)
			}
		})
	}
}

// TestGetMessageRejectsMismatchedMessageID makes a response for another
// message an explicit query failure instead of trusting its sender.
func TestGetMessageRejectsMismatchedMessageID(t *testing.T) {
	server, _, connected := newQueryServer(t, func(queryAction) any {
		return json.RawMessage(`{"message_id":70002,"message_type":"group","user_id":10001,"group_id":20001,"sender":{"user_id":10001},"message":[{"type":"text","data":{"text":"synthetic"}}]}`)
	})
	client, ctx := newRunningQueryClient(t, server, connected)
	if record, err := client.GetMessage(ctx, 70001); err == nil {
		t.Fatalf("mismatched message accepted: %+v", record)
	}
}

// TestGetMessageRejectsEmptyObject covers null and an object without the
// required fields. Neither may be normalized into a zero-identity record.
func TestGetMessageRejectsEmptyObject(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    string
	}{
		{"null", `null`, "object response"},
		{"empty object with empty message", `{"message":[]}`, "different message_id"},
		{"array", `[]`, "object response"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			server, _, connected := newQueryServer(t, func(queryAction) any {
				return json.RawMessage(test.payload)
			})
			client, ctx := newRunningQueryClient(t, server, connected)
			_, err := client.GetMessage(ctx, 70001)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("GetMessage() error = %v, want %q", err, test.want)
			}
		})
	}
}

// TestGetGroupMemberInfoRequiresMatchingIdentity treats null, an empty object,
// another user and another group as failed queries rather than membership
// evidence.
func TestGetGroupMemberInfoRequiresMatchingIdentity(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		wantOK  bool
	}{
		{"valid", `{"group_id":20001,"user_id":10001,"nickname":"tester","card":"测试名片","role":"owner"}`, true},
		{"null", `null`, false},
		{"empty object", `{}`, false},
		{"wrong user", `{"group_id":20001,"user_id":10002,"nickname":"tester"}`, false},
		{"wrong group", `{"group_id":20002,"user_id":10001,"nickname":"tester"}`, false},
		{"missing ids", `{"nickname":"tester"}`, false},
		{"array", `[]`, false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			server, _, connected := newQueryServer(t, func(queryAction) any {
				return json.RawMessage(test.payload)
			})
			client, ctx := newRunningQueryClient(t, server, connected)
			member, err := client.GetGroupMemberInfo(ctx, 20001, 10001)
			if test.wantOK {
				if err != nil {
					t.Fatalf("GetGroupMemberInfo() error = %v", err)
				}
				if member.GroupID != 20001 || member.UserID != 10001 {
					t.Fatalf("member = %+v", member)
				}
				return
			}
			if err == nil {
				t.Fatalf("invalid member accepted: %+v", member)
			}
		})
	}
}

// TestGetMessagePreservesExactNumbers sends the numeric literals on the wire
// and verifies the decoder keeps json.Number text instead of rounding through
// float64 before the SDK validates them.
func TestGetMessagePreservesExactNumbers(t *testing.T) {
	server, _, connected := newQueryServer(t, func(action queryAction) any {
		id, _ := action.Params["message_id"].(float64)
		switch int64(id) {
		case 70001:
			return json.RawMessage(`{"message_id":70001,"message_type":"group","user_id":10001,"group_id":20001,"sender":{"user_id":10001},"message":[{"type":"at","data":{"qq":23.0000000000000001}},{"type":"reply","data":{"id":1e2}}]}`)
		default:
			return json.RawMessage(`{"message_id":70002,"message_type":"group","user_id":10001,"group_id":20001,"sender":{"user_id":10001},"message":[{"type":"reply","data":{"id":23.0000000000000001}}]}`)
		}
	})
	client, ctx := newRunningQueryClient(t, server, connected)

	record, err := client.GetMessage(ctx, 70001)
	if err != nil {
		t.Fatalf("GetMessage(70001) error = %v", err)
	}
	atNumber, ok := record.Message[0].Data["qq"].(json.Number)
	if !ok || string(atNumber) != "23.0000000000000001" {
		t.Fatalf("at qq lost its exact literal: %#v", record.Message[0].Data["qq"])
	}
	evt := &sdk.Event{Message: record.Message}
	if id, ok := sdk.ReplyTargetID(evt); !ok || id != 100 {
		t.Fatalf("exact 1e2 reply id = %d,%v, want 100,true", id, ok)
	}

	record, err = client.GetMessage(ctx, 70002)
	if err != nil {
		t.Fatalf("GetMessage(70002) error = %v", err)
	}
	evt = &sdk.Event{Message: record.Message}
	if id, ok := sdk.ReplyTargetID(evt); ok {
		t.Fatalf("near-integer reply id rounded to %d", id)
	}
}
