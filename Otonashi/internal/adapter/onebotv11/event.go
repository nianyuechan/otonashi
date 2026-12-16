package onebotv11

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
)

type wireNoticeMember struct {
	UserID   int64  `json:"user_id"`
	Nickname string `json:"nickname"`
	Card     string `json:"card"`
	CardOld  string `json:"card_old"`
}

type wireEvent struct {
	Time          int64             `json:"time"`
	SelfID        int64             `json:"self_id"`
	PostType      string            `json:"post_type"`
	MessageType   string            `json:"message_type"`
	SubType       string            `json:"sub_type"`
	MessageID     int64             `json:"message_id"`
	UserID        int64             `json:"user_id"`
	GroupID       int64             `json:"group_id"`
	Message       json.RawMessage   `json:"message"`
	Sender        event.Sender      `json:"sender"`
	Member        *wireNoticeMember `json:"member"`
	NoticeType    string            `json:"notice_type"`
	RequestType   string            `json:"request_type"`
	MetaEventType string            `json:"meta_event_type"`
	TargetID      int64             `json:"target_id"`
	OperatorID    int64             `json:"operator_id"`
	Flag          string            `json:"flag"`
	Comment       string            `json:"comment"`
	Interval      int64             `json:"interval"`
	Duration      int64             `json:"duration"`
	Status        map[string]any    `json:"status"`
}

func DecodeEvent(data []byte) (*event.Event, error) {
	var wire wireEvent
	if err := json.Unmarshal(data, &wire); err != nil {
		return nil, fmt.Errorf("decode OneBot event: %w", err)
	}
	if wire.PostType == "" {
		return nil, fmt.Errorf("decode OneBot event: post_type is required")
	}

	evt := &event.Event{
		Time:          wire.Time,
		SelfID:        wire.SelfID,
		PostType:      wire.PostType,
		MessageType:   wire.MessageType,
		SubType:       wire.SubType,
		MessageID:     wire.MessageID,
		UserID:        wire.UserID,
		GroupID:       wire.GroupID,
		Sender:        wire.Sender,
		NoticeType:    wire.NoticeType,
		RequestType:   wire.RequestType,
		MetaEventType: wire.MetaEventType,
		TargetID:      wire.TargetID,
		OperatorID:    wire.OperatorID,
		Flag:          wire.Flag,
		Comment:       wire.Comment,
		Interval:      wire.Interval,
		Duration:      wire.Duration,
		Status:        wire.Status,
	}
	if wire.PostType == "notice" {
		// A notice root sender is trustworthy only when it carries its own
		// user_id. Without one its nickname/card/card_old fields have no
		// identity they belong to, so they are dropped before the member record
		// is consulted instead of being re-labelled with the member's id. A
		// root sender with a different user_id is not evidence for the notice
		// subject either.
		if evt.Sender.UserID == 0 {
			evt.Sender = event.Sender{}
		} else if wire.UserID > 0 && evt.Sender.UserID != wire.UserID {
			evt.Sender = event.Sender{}
		}
		// Some implementations attach the affected member object to group
		// increase/decrease notices. It is only usable when its user_id matches
		// the event subject; card_old is kept for the exit notice's original
		// display-name priority.
		if wire.Member != nil && wire.UserID > 0 && wire.Member.UserID == wire.UserID {
			if evt.Sender.UserID == 0 {
				// Rebuild the sender from the verified member: every name field
				// then shares the identity that actually matched.
				evt.Sender = event.Sender{
					UserID:   wire.Member.UserID,
					Nickname: wire.Member.Nickname,
					Card:     wire.Member.Card,
					CardOld:  wire.Member.CardOld,
				}
			} else {
				// An identity-consistent root sender keeps its own names and
				// only fills gaps from the member record.
				if evt.Sender.Nickname == "" {
					evt.Sender.Nickname = wire.Member.Nickname
				}
				if evt.Sender.Card == "" {
					evt.Sender.Card = wire.Member.Card
				}
				if evt.Sender.CardOld == "" {
					evt.Sender.CardOld = wire.Member.CardOld
				}
			}
		}
	}
	if wire.PostType == "message" {
		if len(wire.Message) == 0 {
			return nil, fmt.Errorf("decode OneBot message: array message is required")
		}
		segments, err := decodeMessageSegments(wire.Message)
		if err != nil {
			return nil, fmt.Errorf("decode OneBot array message: %w", err)
		}
		if len(segments) == 0 {
			return nil, fmt.Errorf("decode OneBot message: array message must not be empty")
		}
		evt.Message = segments
	}
	return evt, nil
}

// decodeMessageSegments decodes OneBot array segments with json.Number so a
// numeric field keeps its exact decimal literal. encoding/json's default
// float64 path would round 23.0000000000000001 to 23 before any segment-level
// validation could reject it. String-form messages are also accepted as CQ
// codes, which is how some OneBot v11 implementations deliver a QQ JSON card.
func decodeMessageSegments(raw []byte) ([]message.Segment, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return nil, err
		}
		return decodeCQMessage(text)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var segments []message.Segment
	if err := decoder.Decode(&segments); err != nil {
		return nil, err
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("trailing JSON value")
		}
		return nil, err
	}
	return segments, nil
}

// decodeCQMessage converts a string-form OneBot message into array segments.
// It intentionally keeps the payload under data["data"] as a string; the
// plugin layer is responsible for parsing the embedded JSON card.
func decodeCQMessage(text string) ([]message.Segment, error) {
	segments := make([]message.Segment, 0, 2)
	for len(text) > 0 {
		start := strings.Index(text, "[CQ:")
		if start < 0 {
			appendCQText(&segments, text)
			break
		}
		if start > 0 {
			appendCQText(&segments, text[:start])
		}
		text = text[start:]
		end := findCQEnd(text)
		if end < 0 {
			return nil, fmt.Errorf("unterminated CQ code")
		}
		segment, err := decodeCQCode(text[len("[CQ:"):end])
		if err != nil {
			return nil, err
		}
		segments = append(segments, segment)
		text = text[end+1:]
	}
	return segments, nil
}

func appendCQText(segments *[]message.Segment, text string) {
	if text == "" {
		return
	}
	*segments = append(*segments, message.Text(html.UnescapeString(text)))
}

// findCQEnd finds the closing ] outside JSON strings and nested JSON
// containers. CQ escapes most structural characters, but QQ card payloads can
// carry raw JSON arrays, so a plain strings.Index would truncate valid cards.
func findCQEnd(text string) int {
	braceDepth, bracketDepth := 0, 0
	inString, escaped := false, false
	for index := len("[CQ:"); index < len(text); index++ {
		ch := text[index]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}
		switch ch {
		case '"':
			inString = true
		case '{':
			braceDepth++
		case '}':
			if braceDepth > 0 {
				braceDepth--
			}
		case '[':
			bracketDepth++
		case ']':
			if bracketDepth == 0 && braceDepth == 0 {
				return index
			}
			if bracketDepth > 0 {
				bracketDepth--
			}
		}
	}
	return -1
}

func decodeCQCode(content string) (message.Segment, error) {
	comma := strings.IndexByte(content, ',')
	if comma < 0 {
		codeType := strings.TrimSpace(content)
		if codeType == "" {
			return message.Segment{}, fmt.Errorf("empty CQ code")
		}
		return message.Segment{Type: codeType, Data: map[string]any{}}, nil
	}
	codeType := strings.TrimSpace(content[:comma])
	if codeType == "" {
		return message.Segment{}, fmt.Errorf("empty CQ code type")
	}
	parameters := content[comma+1:]
	data := make(map[string]any)
	if strings.EqualFold(codeType, "json") {
		if index := strings.Index(parameters, "data="); index >= 0 {
			data["data"] = decodeCQValue(parameters[index+len("data="):])
		}
	} else {
		for _, pair := range strings.Split(parameters, ",") {
			key, value, found := strings.Cut(pair, "=")
			if !found {
				continue
			}
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			data[key] = decodeCQValue(value)
		}
	}
	return message.Segment{Type: codeType, Data: data}, nil
}

func decodeCQValue(value string) string {
	return html.UnescapeString(value)
}
