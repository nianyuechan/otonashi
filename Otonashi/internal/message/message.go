package message

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

// Segment 是 OneBot array 消息段。Data 保持开放，
// 以保留协议端未来新增的消息段类型。
type Segment struct {
	Type string         `json:"type" yaml:"type"`
	Data map[string]any `json:"data" yaml:"data"`
}

func Text(text string) Segment {
	return Segment{Type: "text", Data: map[string]any{"text": text}}
}

// At 构造 @ 指定用户的消息段。OneBot v11 的 array 段把 qq 编成字符串，
// 与协议端实现（NapCat/Lagrange 等）的线上格式一致。
func At(userID int64) Segment {
	return Segment{Type: "at", Data: map[string]any{"qq": strconv.FormatInt(userID, 10)}}
}

// AtAll 构造 @全体成员 的消息段。
func AtAll() Segment {
	return Segment{Type: "at", Data: map[string]any{"qq": "all"}}
}

// Reply 构造引用回复消息段，id 是目标消息的 message_id。
func Reply(messageID int64) Segment {
	return Segment{Type: "reply", Data: map[string]any{"id": strconv.FormatInt(messageID, 10)}}
}

// Face 构造系统表情消息段，id 是 OneBot 表情编号。
func Face(id int) Segment {
	return Segment{Type: "face", Data: map[string]any{"id": strconv.Itoa(id)}}
}

// ImagePNG 将 PNG 字节编码成 OneBot v11 array 消息段。
// OneBot 的图片 file 字段使用 base64:// 前缀标识内联内容。
func ImagePNG(data []byte) Segment {
	return Segment{
		Type: "image",
		Data: map[string]any{
			"file": "base64://" + base64.StdEncoding.EncodeToString(data),
		},
	}
}

// VideoFile 构造本地视频消息段。协议端负责读取该绝对路径；构造器只做格式
// 校验，不检查文件是否存在，也不接管文件生命周期。
func VideoFile(path string) (Segment, error) {
	return mediaFileSegment("video", path)
}

// VideoURL 构造远程视频消息段。允许带签名查询参数，但日志中不得输出完整 URL。
func VideoURL(rawURL string) (Segment, error) {
	return mediaURLSegment("video", rawURL)
}

// RecordFile 构造本地语音消息段。
func RecordFile(path string) (Segment, error) {
	return mediaFileSegment("record", path)
}

// RecordURL 构造远程语音消息段。
func RecordURL(rawURL string) (Segment, error) {
	return mediaURLSegment("record", rawURL)
}

func mediaFileSegment(kind, path string) (Segment, error) {
	if err := validateMediaPath(path); err != nil {
		return Segment{}, fmt.Errorf("%s file: %w", kind, err)
	}
	return Segment{Type: kind, Data: map[string]any{"file": path}}, nil
}

func mediaURLSegment(kind, rawURL string) (Segment, error) {
	if err := validateMediaURL(rawURL); err != nil {
		return Segment{}, fmt.Errorf("%s url: %w", kind, err)
	}
	return Segment{Type: kind, Data: map[string]any{"file": rawURL}}, nil
}

func validateMediaPath(path string) error {
	if path == "" {
		return errors.New("path is required")
	}
	if strings.TrimSpace(path) != path {
		return errors.New("path must not have surrounding whitespace")
	}
	if len(path) > 4096 {
		return errors.New("path is too long")
	}
	if strings.Contains(path, "://") {
		return errors.New("local path must not be a URL")
	}
	if !filepath.IsAbs(path) {
		return errors.New("path must be absolute")
	}
	for _, r := range path {
		if r < 0x20 || r == 0x7f {
			return errors.New("path contains a control character")
		}
	}
	return nil
}

func validateMediaURL(rawURL string) error {
	if rawURL == "" {
		return errors.New("url is required")
	}
	if strings.TrimSpace(rawURL) != rawURL {
		return errors.New("url must not have surrounding whitespace")
	}
	if len(rawURL) > 16384 {
		return errors.New("url is too long")
	}
	if strings.ContainsAny(rawURL, " \t\r\n") {
		return errors.New("url contains whitespace")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return errors.New("url is malformed")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return errors.New("url scheme must be http or https")
	}
	if parsed.Host == "" {
		return errors.New("url host is required")
	}
	if parsed.User != nil {
		return errors.New("url must not contain credentials")
	}
	return nil
}

// Outgoing 描述 M1 支持的单个 send_msg 动作。AccountID 与 SDK 的出站账号
// 选择语义一致：0 表示由当前事件上下文或默认账号路由，非 0 表示显式账号。
type Outgoing struct {
	MessageType string
	UserID      int64
	GroupID     int64
	Message     []Segment
	AccountID   int64
}

type Result struct {
	MessageID int64
}

// Sender 由核心适配器实现，使插件无需接触 WS 连接和 API 响应细节。
type Sender interface {
	SendMessage(context.Context, Outgoing) (Result, error)
	// DeleteMessage 撤回一条已发送的消息（OneBot v11 delete_msg）。
	DeleteMessage(context.Context, int64) error
}

// AccountSender is the optional multi-account routing extension. A router that
// implements it can target a specific account; a legacy single-connection
// adapter need not implement it. accountID == 0 asks the router to use its
// current/default account.
type AccountSender interface {
	Sender
	SendMessageForAccount(context.Context, int64, Outgoing) (Result, error)
	DeleteMessageForAccount(context.Context, int64, int64) error
}

// ForwardSender is the optional OneBot v11 send_forward_msg extension. The
// outgoing message carries exactly one "forward" segment whose content is a
// list of "node" segments; the adapter extracts the nodes into the action's
// messages array.
type ForwardSender interface {
	SendForwardMessage(context.Context, Outgoing) (Result, error)
}

// Poke is one proactive send_poke action. GroupID is zero for a private poke.
type Poke struct {
	UserID  int64
	GroupID int64
}

// PokeSender is the optional OneBot v11 send_poke extension. It is separate
// from Sender so existing adapters and test doubles keep compiling.
type PokeSender interface {
	SendPoke(context.Context, Poke) error
}

// AccountForwardSender is the account-aware form of ForwardSender.
type AccountForwardSender interface {
	ForwardSender
	SendForwardMessageForAccount(context.Context, int64, Outgoing) (Result, error)
}

// AccountPokeSender is the account-aware form of PokeSender.
type AccountPokeSender interface {
	PokeSender
	SendPokeForAccount(context.Context, int64, Poke) error
}
