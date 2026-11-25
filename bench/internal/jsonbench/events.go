// Package jsonbench 在本地对 OneBot v11 真实形态事件做 encoding/json
// v1 / v2 解码基准。本包内的结构体是 Otonashi/internal/adapter/onebotv11
// 事件结构的只读镜像（上游源码未改动），字段与 json 标签一一对应。
package jsonbench

import "encoding/json/jsontext"

// segment 镜像 Otonashi/internal/message.Segment。
type segment struct {
	Type string         `json:"type"`
	Data map[string]any `json:"data"`
}

// sender 镜像 Otonashi/internal/event.Sender。
type sender struct {
	UserID   int64  `json:"user_id"`
	Nickname string `json:"nickname"`
	Card     string `json:"card"`
	Sex      string `json:"sex"`
	Age      int    `json:"age"`
	Role     string `json:"role"`
}

// wireEvent 镜像 onebotv11.wireEvent。Message 字段在真实代码里是
// json.RawMessage；这里用 jsontext.Value（v2 体系下等价的原始 JSON 容器，
// 同时实现了 UnmarshalJSON，v1/v2 都能填充）持有消息段数组原始字节，
// 第二阶段再解成 []segment，与上游 DecodeEvent 的两段式解码保持一致。
type wireEvent struct {
	Time          int64          `json:"time"`
	SelfID        int64          `json:"self_id"`
	PostType      string         `json:"post_type"`
	MessageType   string         `json:"message_type"`
	SubType       string         `json:"sub_type"`
	MessageID     int64          `json:"message_id"`
	UserID        int64          `json:"user_id"`
	GroupID       int64          `json:"group_id"`
	Message       jsontext.Value `json:"message"`
	Sender        sender         `json:"sender"`
	NoticeType    string         `json:"notice_type"`
	RequestType   string         `json:"request_type"`
	MetaEventType string         `json:"meta_event_type"`
	TargetID      int64          `json:"target_id"`
	OperatorID    int64          `json:"operator_id"`
	Flag          string         `json:"flag"`
	Comment       string         `json:"comment"`
	Interval      int64          `json:"interval"`
	Status        map[string]any `json:"status"`
}
