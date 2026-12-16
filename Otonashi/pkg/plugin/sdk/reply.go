package sdk

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// ReplyTargetID extracts the quoted message id from the first "reply" segment
// of an event. It returns (0, false) when the event has no reply segment or the
// id is missing, non-positive, fractional, or otherwise malformed.
//
// OneBot v11 implementations disagree on the wire type of reply.data.id:
// strings like "12345", JSON numbers decoded as float64, and ints all occur.
// The helper accepts them without forcing a plugin to hand-parse map values.
// 这个仅接受正数的入口保留给撤回等破坏性操作。
func ReplyTargetID(evt *Event) (int64, bool) {
	return replyTargetSegmentID(evt, true)
}

// ReplyTargetMessageID 提取只读查询使用的非零有符号引用消息 ID。
// SnowLuma 的消息 ID 是有符号哈希，因此负数在这里是有效引用；破坏性操作
// 仍使用会拒绝负数的 ReplyTargetID。
func ReplyTargetMessageID(evt *Event) (int64, bool) {
	return replyTargetSegmentID(evt, false)
}

func replyTargetSegmentID(evt *Event, positiveOnly bool) (int64, bool) {
	if evt == nil {
		return 0, false
	}
	for _, segment := range evt.Message {
		if segment.Type != "reply" {
			continue
		}
		return segmentID(segment.Data["id"], positiveOnly)
	}
	return 0, false
}

func segmentID(value any, positiveOnly bool) (int64, bool) {
	valid := func(id int64) bool {
		if positiveOnly {
			return id > 0
		}
		return id != 0
	}
	switch typed := value.(type) {
	case string:
		id, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		if err != nil || !valid(id) {
			return 0, false
		}
		return id, true
	case int:
		id := int64(typed)
		if !valid(id) {
			return 0, false
		}
		return id, true
	case int64:
		if !valid(typed) {
			return 0, false
		}
		return typed, true
	case int32:
		id := int64(typed)
		if !valid(id) {
			return 0, false
		}
		return id, true
	case uint64:
		if typed == 0 || typed > math.MaxInt64 {
			return 0, false
		}
		return int64(typed), true
	case float64:
		if (positiveOnly && typed <= 0) || typed == 0 || math.IsNaN(typed) || math.IsInf(typed, 0) || typed != math.Trunc(typed) {
			return 0, false
		}
		// float64 cannot represent MaxInt64 exactly; values outside the int64
		// interval would overflow the conversion.
		if typed >= float64(1<<63) || typed < -float64(1<<63) {
			return 0, false
		}
		return int64(typed), true
	case json.Number:
		id, ok := exactDecimalInt64(string(typed))
		if !ok || !valid(id) {
			return 0, false
		}
		return id, true
	default:
		return 0, false
	}
}

// exactDecimalInt64 parses a JSON decimal literal into an int64 without a
// float64 round trip. The literal must first be a syntactically valid JSON
// number: "01", "1.", "1e--2" and "+1" are rejected even though the decimal
// helpers below could otherwise make sense of them. Integer exponents such as
// 1e2 are supported, but the literal must denote an exact integer:
// 23.0000000000000001 or 2.30000000000000001e1 is rejected instead of being
// rounded to 23.
func exactDecimalInt64(text string) (int64, bool) {
	s := strings.TrimSpace(text)
	if s == "" || !json.Valid([]byte(s)) {
		return 0, false
	}
	negative := false
	switch s[0] {
	case '-':
		negative = true
		s = s[1:]
	case '+':
		return 0, false
	}
	mantissa := s
	exponent := 0
	if index := strings.IndexAny(s, "eE"); index >= 0 {
		if strings.IndexAny(s[index+1:], "eE") >= 0 {
			return 0, false
		}
		expText := s[index+1:]
		if expText == "" {
			return 0, false
		}
		expSign := 1
		switch expText[0] {
		case '+':
			expText = expText[1:]
		case '-':
			expSign = -1
			expText = expText[1:]
		}
		if expText == "" {
			return 0, false
		}
		value, err := strconv.Atoi(expText)
		if err != nil || value > 100000 || value < -100000 {
			return 0, false
		}
		exponent = expSign * value
		mantissa = s[:index]
	}
	intPart, fracPart := mantissa, ""
	if dot := strings.IndexByte(mantissa, '.'); dot >= 0 {
		if strings.IndexByte(mantissa[dot+1:], '.') >= 0 {
			return 0, false
		}
		intPart, fracPart = mantissa[:dot], mantissa[dot+1:]
	}
	if intPart == "" || !allDecimalDigits(intPart) || !allDecimalDigits(fracPart) {
		return 0, false
	}
	digits := strings.TrimLeft(intPart+fracPart, "0")
	if digits == "" {
		return 0, true
	}
	scale := exponent - len(fracPart)
	if scale >= 0 {
		if len(digits)+scale > 19 {
			return 0, false
		}
		value, err := strconv.ParseInt(digits+strings.Repeat("0", scale), 10, 64)
		if err != nil {
			return 0, false
		}
		if negative {
			value = -value
		}
		return value, true
	}
	cut := -scale
	if cut >= len(digits) {
		return 0, false
	}
	if strings.Trim(digits[len(digits)-cut:], "0") != "" {
		return 0, false
	}
	value, err := strconv.ParseInt(digits[:len(digits)-cut], 10, 64)
	if err != nil {
		return 0, false
	}
	if negative {
		value = -value
	}
	return value, true
}

func allDecimalDigits(text string) bool {
	for _, char := range text {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}
