package deer

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

var (
	errDeerTargetAll      = errors.New("deer target all")
	errDeerTargetInvalid  = errors.New("deer target invalid")
	errDeerTargetMultiple = errors.New("deer target multiple")
)

type deerViewTarget struct {
	UserID int64
	Name   string
}

// deerAtTargets collects the distinct numeric @ targets. "all" and malformed
// payloads are rejected instead of being truncated into a user id.
func deerAtTargets(evt *sdk.Event) ([]int64, error) {
	if evt == nil {
		return nil, nil
	}
	var targets []int64
	seen := map[int64]bool{}
	for _, segment := range evt.Message {
		if segment.Type != "at" {
			continue
		}
		raw, ok := segment.Data["qq"]
		if !ok {
			return nil, errDeerTargetInvalid
		}
		if text, ok := raw.(string); ok && strings.TrimSpace(text) == "all" {
			return nil, errDeerTargetAll
		}
		userID, ok := deerExactUserID(raw)
		if !ok {
			return nil, errDeerTargetInvalid
		}
		if !seen[userID] {
			seen[userID] = true
			targets = append(targets, userID)
		}
	}
	return targets, nil
}

// deerExactUserID converts the wire value of an @ target only when it is a
// positive integer exactly. A float64 such as 23.5, NaN, infinity, an overflow
// or a non-integral json.Number is rejected rather than truncated.
func deerExactUserID(value any) (int64, bool) {
	switch typed := value.(type) {
	case string:
		id, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		if err != nil || id <= 0 {
			return 0, false
		}
		return id, true
	case int:
		if typed <= 0 {
			return 0, false
		}
		return int64(typed), true
	case int8:
		if typed <= 0 {
			return 0, false
		}
		return int64(typed), true
	case int16:
		if typed <= 0 {
			return 0, false
		}
		return int64(typed), true
	case int32:
		if typed <= 0 {
			return 0, false
		}
		return int64(typed), true
	case int64:
		if typed <= 0 {
			return 0, false
		}
		return typed, true
	case uint:
		if typed == 0 || uint64(typed) > math.MaxInt64 {
			return 0, false
		}
		return int64(typed), true
	case uint8:
		if typed == 0 {
			return 0, false
		}
		return int64(typed), true
	case uint16:
		if typed == 0 {
			return 0, false
		}
		return int64(typed), true
	case uint32:
		if typed == 0 {
			return 0, false
		}
		return int64(typed), true
	case uint64:
		if typed == 0 || typed > math.MaxInt64 {
			return 0, false
		}
		return int64(typed), true
	case float32:
		return deerExactFloatID(float64(typed))
	case float64:
		return deerExactFloatID(typed)
	case json.Number:
		id, ok := deerExactDecimalInt(string(typed))
		if !ok || id <= 0 {
			return 0, false
		}
		return id, true
	default:
		return 0, false
	}
}

// deerExactDecimalInt parses a JSON decimal literal into an int64 without a
// float64 round trip. The literal must first be syntactically valid JSON, so
// caller-constructed json.Number values such as "1e--2", "1." and "01" are
// rejected. Integer exponents such as 1e2 are accepted, while near-integer
// literals such as 23.0000000000000001 are rejected instead of being rounded to
// a different member id.
func deerExactDecimalInt(text string) (int64, bool) {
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
	if intPart == "" || !deerDecimalDigits(intPart) || !deerDecimalDigits(fracPart) {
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

func deerDecimalDigits(text string) bool {
	for _, char := range text {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func deerExactFloatID(value float64) (int64, bool) {
	if value <= 0 || math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) {
		return 0, false
	}
	// Above 2^53 a float64 cannot represent every integer, so a numeric id
	// there could silently turn into a different user. QQ ids are far below
	// this bound; strings and json.Number integer literals stay exact.
	if value >= float64(1<<53) {
		return 0, false
	}
	id := int64(value)
	if float64(id) != value {
		return 0, false
	}
	return id, true
}

// resolveViewTarget decides whether 看鹿 looks at the sender or at an explicit
// @ member. The second return value is a ready-to-send refusal; an empty string
// means the target was resolved.
func (p *deerPlugin) resolveViewTarget(ctx context.Context, c *sdk.Context) (deerViewTarget, string) {
	evt := c.Event
	targets, err := deerAtTargets(evt)
	if err != nil {
		switch {
		case errors.Is(err, errDeerTargetAll):
			return deerViewTarget{}, "不能查看全体成员，请 @ 一位群成员。"
		case errors.Is(err, errDeerTargetMultiple):
			return deerViewTarget{}, "一次只能查看一位成员。"
		default:
			return deerViewTarget{}, "无法识别被 @ 的成员。"
		}
	}
	if len(targets) > 1 {
		return deerViewTarget{}, "一次只能查看一位成员。"
	}
	if len(targets) == 1 {
		if evt.GroupID <= 0 {
			return deerViewTarget{}, "私聊中只能查看自己；查看群成员请在群聊里 @ 对方。"
		}
		if targets[0] == evt.UserID {
			return deerViewTarget{UserID: evt.UserID, Name: deerEventName(evt)}, ""
		}
		return p.resolveGroupMember(ctx, c, targets[0])
	}
	return deerViewTarget{UserID: evt.UserID, Name: deerEventName(evt)}, ""
}

func (p *deerPlugin) resolveGroupMember(ctx context.Context, c *sdk.Context, userID int64) (deerViewTarget, string) {
	if c.Query == nil {
		return deerViewTarget{}, "群成员查询暂时不可用，无法确认被 @ 的成员。"
	}
	info, err := c.Query.GetGroupMemberInfo(ctx, c.Event.GroupID, userID)
	if err == nil {
		if info.GroupID != c.Event.GroupID || info.UserID != userID || info.UserID <= 0 {
			// A custom Querier can return a syntactically successful response
			// for another member or another group. That is a broken lookup, not
			// evidence that this user belongs to the current group.
			return deerViewTarget{}, "成员信息查询失败，请稍后重试。"
		}
		return deerViewTarget{UserID: userID, Name: deerMemberName(info, userID)}, ""
	}
	if errors.Is(err, sdk.ErrQueryUnavailable) {
		return deerViewTarget{}, "群成员查询暂时不可用，无法确认被 @ 的成员。"
	}
	// The query failed. A member list distinguishes "this user is not in the
	// group" from "the backend is broken"; never report a failed lookup as
	// "has no record".
	lister, ok := c.Query.(sdk.GroupMemberLister)
	if !ok {
		return deerViewTarget{}, "群成员查询暂时不可用，无法确认被 @ 的成员。"
	}
	members, listErr := lister.GetGroupMemberList(ctx, c.Event.GroupID)
	if listErr != nil {
		return deerViewTarget{}, "群成员查询暂时不可用，无法确认被 @ 的成员。"
	}
	for _, member := range members {
		if member.UserID == userID {
			return deerViewTarget{}, "成员信息查询失败，请稍后重试。"
		}
	}
	return deerViewTarget{}, "该成员不在本群，无法查看。"
}

func deerMemberName(info sdk.GroupMemberInfo, fallback int64) string {
	if card := strings.TrimSpace(info.Card); card != "" {
		return card
	}
	if nickname := strings.TrimSpace(info.Nickname); nickname != "" {
		return nickname
	}
	if info.UserID > 0 {
		return strconv.FormatInt(info.UserID, 10)
	}
	return strconv.FormatInt(fallback, 10)
}
