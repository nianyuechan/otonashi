package contractreplay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
)

// Observation is the canonical record produced by one replay execution. The
// executor fills it from real components; the comparator never reads plugin
// internals directly.
type Observation struct {
	CaseID string
	// Event is the canonical decoded event, or nil when decoding failed.
	Event json.RawMessage
	// EventError is the stable decode error category.
	EventError string
	// MatchedRules records only callbacks that actually ran. Built-in
	// profiles leave it nil.
	MatchedRules []string
	// Actions are canonical protocol actions: send_msg/delete_msg params.
	Actions []Action
	// Responses are the raw echo-keyed responses observed on the wire.
	Responses []WireResponse
	// Errors are stable error classes captured from the real pipeline.
	Errors []ErrorRecord
	// Store records storage operations made during execution (never seeds).
	Store []StoreRecord
	// Completed is the drain evidence: the event entered the dispatcher and
	// every handler finished before the case was observed.
	Completed bool
}

// WireResponse is one response frame correlated to an action by its echo.
type WireResponse struct {
	Echo    string     `json:"echo"`
	Retcode int64      `json:"retcode"`
	Data    JSONObject `json:"data"`
}

type canonicalEvent struct {
	Time          int64              `json:"time"`
	SelfID        int64              `json:"self_id"`
	PostType      string             `json:"post_type"`
	MessageType   string             `json:"message_type"`
	SubType       string             `json:"sub_type"`
	MessageID     int64              `json:"message_id"`
	UserID        int64              `json:"user_id"`
	GroupID       int64              `json:"group_id"`
	Message       []canonicalSegment `json:"message"`
	Sender        canonicalSender    `json:"sender"`
	NoticeType    string             `json:"notice_type"`
	RequestType   string             `json:"request_type"`
	MetaEventType string             `json:"meta_event_type"`
	TargetID      int64              `json:"target_id"`
	OperatorID    int64              `json:"operator_id"`
	Flag          string             `json:"flag"`
	Comment       string             `json:"comment"`
	Interval      int64              `json:"interval"`
	Status        any                `json:"status"`
}

type canonicalSegment struct {
	Type string         `json:"type"`
	Data map[string]any `json:"data"`
}

type canonicalSender struct {
	UserID   int64  `json:"user_id"`
	Nickname string `json:"nickname"`
	Card     string `json:"card"`
	CardOld  string `json:"card_old"`
	Sex      string `json:"sex"`
	Age      int    `json:"age"`
	Role     string `json:"role"`
}

// CanonicalEvent serialises the real decoder's output. Segment order and every
// segment field are preserved, and int64 identifiers are emitted as exact
// decimal literals, so nothing passes through float64.
func CanonicalEvent(evt *event.Event) (json.RawMessage, error) {
	if evt == nil {
		return nil, fmt.Errorf("canonical event: event is nil")
	}
	canonical := canonicalEvent{
		Time: evt.Time, SelfID: evt.SelfID, PostType: evt.PostType,
		MessageType: evt.MessageType, SubType: evt.SubType, MessageID: evt.MessageID,
		UserID: evt.UserID, GroupID: evt.GroupID,
		Sender: canonicalSender{
			UserID: evt.Sender.UserID, Nickname: evt.Sender.Nickname,
			Card: evt.Sender.Card, CardOld: evt.Sender.CardOld,
			Sex: evt.Sender.Sex, Age: evt.Sender.Age, Role: evt.Sender.Role,
		},
		NoticeType: evt.NoticeType, RequestType: evt.RequestType,
		MetaEventType: evt.MetaEventType, TargetID: evt.TargetID,
		OperatorID: evt.OperatorID, Flag: evt.Flag, Comment: evt.Comment,
		Interval: evt.Interval, Status: cloneAny(evt.Status),
	}
	if evt.Message != nil {
		canonical.Message = make([]canonicalSegment, len(evt.Message))
		for index, segment := range evt.Message {
			canonical.Message[index] = canonicalSegment{Type: segment.Type, Data: cloneAnyMap(segment.Data)}
		}
	}
	data, err := json.Marshal(canonical)
	if err != nil {
		return nil, fmt.Errorf("canonical event: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("canonical event: %w", err)
	}
	return json.Marshal(value)
}

func cloneAnyMap(source map[string]any) map[string]any {
	if source == nil {
		return nil
	}
	clone := make(map[string]any, len(source))
	for key, value := range source {
		clone[key] = cloneAny(value)
	}
	return clone
}

func cloneAny(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return cloneAnyMap(typed)
	case []any:
		clone := make([]any, len(typed))
		for index, item := range typed {
			clone[index] = cloneAny(item)
		}
		return clone
	default:
		return value
	}
}

// ClassifyDecodeError maps the real adapter's decode error to a stable
// category. It reads only the adapter's own wrapped message text, never a
// payload fragment.
func ClassifyDecodeError(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	switch {
	case strings.Contains(text, "post_type is required"):
		return "decode.post_type"
	case strings.Contains(text, "array message is required"):
		return "decode.message_required"
	case strings.Contains(text, "array message must not be empty"):
		return "decode.message_empty"
	case strings.Contains(text, "decode OneBot array message:"):
		return "decode.segment_shape"
	default:
		return "decode.invalid_json"
	}
}

// SegmentsJSON converts adapter segments into the canonical action form. It
// keeps the segment order and copies every data field verbatim.
func SegmentsJSON(segments []message.Segment) []any {
	result := make([]any, 0, len(segments))
	for _, segment := range segments {
		result = append(result, map[string]any{
			"type": segment.Type,
			"data": cloneAnyMap(segment.Data),
		})
	}
	return result
}
