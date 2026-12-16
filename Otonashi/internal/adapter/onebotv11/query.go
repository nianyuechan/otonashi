package onebotv11

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// Compile-time proof that the adapter serves the SDK read-only query contract.
var _ sdk.Querier = (*Client)(nil)

// Compile-time proof that the adapter serves the optional member-list query.
var _ sdk.GroupMemberLister = (*Client)(nil)

// Compile-time proof that the adapter serves the optional group-info query.
var _ sdk.GroupInfoQuerier = (*Client)(nil)

type groupInfoParams struct {
	GroupID int64 `json:"group_id"`
}

type groupInfoResponse struct {
	GroupID        int64  `json:"group_id"`
	GroupName      string `json:"group_name"`
	MemberCount    int    `json:"member_count"`
	MaxMemberCount int    `json:"max_member_count"`
}

type loginInfoResponse struct {
	UserID   int64  `json:"user_id"`
	Nickname string `json:"nickname"`
}

type messageIDParams struct {
	MessageID int64 `json:"message_id"`
}

type messageRecordResponse struct {
	MessageID   int64           `json:"message_id"`
	MessageType string          `json:"message_type"`
	UserID      int64           `json:"user_id"`
	GroupID     int64           `json:"group_id"`
	Sender      event.Sender    `json:"sender"`
	Message     json.RawMessage `json:"message"`
	Time        int64           `json:"time"`
}

type groupMemberParams struct {
	GroupID int64 `json:"group_id"`
	UserID  int64 `json:"user_id"`
}

type groupMemberListParams struct {
	GroupID int64 `json:"group_id"`
}

type groupMemberResponse struct {
	GroupID  int64  `json:"group_id"`
	UserID   int64  `json:"user_id"`
	Nickname string `json:"nickname"`
	Card     string `json:"card"`
	Role     string `json:"role"`
}

// GetLoginInfo 查询机器人自身账号（OneBot v11 get_login_info）。
func (c *Client) GetLoginInfo(ctx context.Context) (sdk.LoginInfo, error) {
	data, _, err := c.call(ctx, "get_login_info", struct{}{})
	if err != nil {
		return sdk.LoginInfo{}, err
	}
	if len(data) == 0 {
		return sdk.LoginInfo{}, fmt.Errorf("get_login_info response has no data")
	}
	var response loginInfoResponse
	if err := json.Unmarshal(data, &response); err != nil {
		return sdk.LoginInfo{}, fmt.Errorf("decode get_login_info response: %w", err)
	}
	if response.UserID <= 0 {
		return sdk.LoginInfo{}, fmt.Errorf("get_login_info response has no valid user_id")
	}
	if !c.observeSelfID(response.UserID) {
		return sdk.LoginInfo{}, fmt.Errorf("get_login_info returned a self_id that does not match this connection")
	}
	return sdk.LoginInfo{UserID: response.UserID, Nickname: response.Nickname}, nil
}

// GetMessage 按 message_id 读取一条历史消息（OneBot v11 get_msg）。零
// message_id 在本地直接拒绝，不发请求；SnowLuma 的负数 ID 是有效只读引用。
// 标准响应只承诺 sender.user_id，
// 因此有效发送者从顶层 user_id 或 sender.user_id 归一化取得；两个非零值
// 冲突、message_id 与请求不一致、对象为空或损坏都作为查询失败。
func (c *Client) GetMessage(ctx context.Context, messageID int64) (sdk.MessageRecord, error) {
	if messageID == 0 {
		return sdk.MessageRecord{}, fmt.Errorf("get_msg requires a non-zero message_id")
	}
	data, _, err := c.call(ctx, "get_msg", messageIDParams{MessageID: messageID})
	if err != nil {
		return sdk.MessageRecord{}, err
	}
	raw := bytes.TrimSpace(data)
	if len(raw) == 0 {
		return sdk.MessageRecord{}, fmt.Errorf("get_msg response has no data")
	}
	if raw[0] != '{' {
		return sdk.MessageRecord{}, fmt.Errorf("get_msg requires an object response (got %s)", jsonShape(raw))
	}
	var response messageRecordResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return sdk.MessageRecord{}, fmt.Errorf("decode get_msg response: %w", err)
	}
	rawMessage := bytes.TrimSpace(response.Message)
	if len(rawMessage) == 0 || rawMessage[0] != '[' {
		return sdk.MessageRecord{}, fmt.Errorf("get_msg requires array message (got %s)", messageShape(rawMessage))
	}
	if response.MessageID != messageID {
		return sdk.MessageRecord{}, fmt.Errorf("get_msg returned a different message_id")
	}
	userID := response.UserID
	senderID := response.Sender.UserID
	if userID > 0 && senderID > 0 && userID != senderID {
		return sdk.MessageRecord{}, fmt.Errorf("get_msg response has conflicting user identities")
	}
	if userID <= 0 {
		userID = senderID
	}
	if userID <= 0 {
		return sdk.MessageRecord{}, fmt.Errorf("get_msg response has no valid user identity")
	}
	wireSegments, err := decodeMessageSegments(rawMessage)
	if err != nil {
		return sdk.MessageRecord{}, fmt.Errorf("decode get_msg array message: %w", err)
	}
	segments := make([]sdk.Segment, len(wireSegments))
	for i, segment := range wireSegments {
		segments[i] = sdk.Segment{Type: segment.Type, Data: segment.Data}
	}
	return sdk.MessageRecord{
		MessageID:   response.MessageID,
		MessageType: response.MessageType,
		UserID:      userID,
		GroupID:     response.GroupID,
		Sender: sdk.SenderInfo{
			UserID: userID, Nickname: response.Sender.Nickname,
			Card: response.Sender.Card, CardOld: response.Sender.CardOld, Sex: response.Sender.Sex,
			Age: response.Sender.Age, Role: response.Sender.Role,
		},
		Message: segments,
		Time:    response.Time,
	}, nil
}

// GetGroupMemberInfo 查询群成员名片与角色（OneBot v11
// get_group_member_info）。群号与用户号都必须为正数，响应必须是对象且
// 携带与请求一致的正整数 group_id/user_id；null、空对象、错群或错用户
// 都作为查询失败，不能当成成员存在的证据。
func (c *Client) GetGroupMemberInfo(ctx context.Context, groupID, userID int64) (sdk.GroupMemberInfo, error) {
	if groupID <= 0 || userID <= 0 {
		return sdk.GroupMemberInfo{}, fmt.Errorf("get_group_member_info requires positive group_id and user_id")
	}
	data, _, err := c.call(ctx, "get_group_member_info", groupMemberParams{GroupID: groupID, UserID: userID})
	if err != nil {
		return sdk.GroupMemberInfo{}, err
	}
	raw := bytes.TrimSpace(data)
	if len(raw) == 0 {
		return sdk.GroupMemberInfo{}, fmt.Errorf("get_group_member_info response has no data")
	}
	if raw[0] != '{' {
		return sdk.GroupMemberInfo{}, fmt.Errorf("get_group_member_info requires an object response (got %s)", jsonShape(raw))
	}
	var response groupMemberResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return sdk.GroupMemberInfo{}, fmt.Errorf("decode get_group_member_info response: %w", err)
	}
	if response.GroupID != groupID || response.UserID != userID {
		return sdk.GroupMemberInfo{}, fmt.Errorf("get_group_member_info response identity does not match request")
	}
	return sdk.GroupMemberInfo{
		GroupID: response.GroupID, UserID: response.UserID,
		Nickname: response.Nickname, Card: response.Card, Role: response.Role,
	}, nil
}

// GetGroupMemberList 查询群成员快照（OneBot v11 get_group_member_list）。
// 非正群号在本地拒绝，不发请求。合法空数组返回空切片 + nil 错误；缺失、
// null、非数组与损坏的 JSON 分别给出不包含成员内容的诊断。
func (c *Client) GetGroupMemberList(ctx context.Context, groupID int64) ([]sdk.GroupMemberInfo, error) {
	if groupID <= 0 {
		return nil, fmt.Errorf("get_group_member_list requires a positive group_id")
	}
	data, _, err := c.call(ctx, "get_group_member_list", groupMemberListParams{GroupID: groupID})
	if err != nil {
		return nil, err
	}
	raw := bytes.TrimSpace(data)
	if len(raw) == 0 {
		return nil, fmt.Errorf("get_group_member_list response has no data")
	}
	if bytes.Equal(raw, []byte("null")) {
		return nil, fmt.Errorf("get_group_member_list response is null")
	}
	if raw[0] != '[' {
		return nil, fmt.Errorf("get_group_member_list requires an array response (got %s)", jsonShape(raw))
	}
	var response []groupMemberResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, describeMemberListDecodeError(err)
	}
	members := make([]sdk.GroupMemberInfo, len(response))
	for i, member := range response {
		if member.UserID <= 0 {
			return nil, fmt.Errorf("get_group_member_list entry %d has an invalid user_id", i)
		}
		members[i] = sdk.GroupMemberInfo{
			GroupID: member.GroupID, UserID: member.UserID,
			Nickname: member.Nickname, Card: member.Card, Role: member.Role,
		}
	}
	return members, nil
}

// messageShape names the JSON value that replaced the required array message
// without echoing its contents: get_msg responses may carry user text, and an
// error string must not leak it into logs.
func messageShape(raw json.RawMessage) string {
	switch {
	case len(raw) == 0:
		return "missing field"
	case bytes.HasPrefix(raw, []byte("null")):
		return "null"
	case raw[0] == '"':
		return "string"
	case raw[0] == '{':
		return "object"
	default:
		return "non-array"
	}
}

// jsonShape names a JSON value without quoting the payload. Member lists carry
// nicknames and cards, so a diagnostic must never echo raw content.
func jsonShape(raw []byte) string {
	if len(raw) == 0 {
		return "empty"
	}
	switch raw[0] {
	case '"':
		return "string"
	case '{':
		return "object"
	case '[':
		return "array"
	case 't', 'f':
		return "boolean"
	case 'n':
		return "null"
	default:
		return "number"
	}
}

// describeMemberListDecodeError keeps the useful shape of a JSON decode failure
// (byte offset or struct field name) while never echoing member values.
func describeMemberListDecodeError(err error) error {
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		return fmt.Errorf("decode get_group_member_list response: malformed JSON at byte %d", syntaxErr.Offset)
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		return fmt.Errorf("decode get_group_member_list response: field %q has the wrong type", typeErr.Field)
	}
	return fmt.Errorf("decode get_group_member_list response: malformed payload")
}

// GetGroupInfo 查询一个群的名称与成员数（OneBot v11 get_group_info）。
// 非正群号在本地拒绝、不发请求；响应必须是对象且回显与请求一致的
// group_id，null/数组/错群都算查询失败。任何错误文案都不回显群名。
func (c *Client) GetGroupInfo(ctx context.Context, groupID int64) (sdk.GroupInfo, error) {
	if groupID <= 0 {
		return sdk.GroupInfo{}, fmt.Errorf("get_group_info requires a positive group_id")
	}
	data, _, err := c.call(ctx, "get_group_info", groupInfoParams{GroupID: groupID})
	if err != nil {
		return sdk.GroupInfo{}, err
	}
	raw := bytes.TrimSpace(data)
	if len(raw) == 0 {
		return sdk.GroupInfo{}, fmt.Errorf("get_group_info response has no data")
	}
	if raw[0] != '{' {
		return sdk.GroupInfo{}, fmt.Errorf("get_group_info requires an object response (got %s)", jsonShape(raw))
	}
	var response groupInfoResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return sdk.GroupInfo{}, fmt.Errorf("decode get_group_info response: %w", err)
	}
	if response.GroupID != groupID {
		// A mismatched echo would poison the caller's per-group cache.
		return sdk.GroupInfo{}, fmt.Errorf("get_group_info returned a different group_id")
	}
	return sdk.GroupInfo{
		GroupID:        response.GroupID,
		GroupName:      response.GroupName,
		MemberCount:    response.MemberCount,
		MaxMemberCount: response.MaxMemberCount,
	}, nil
}
