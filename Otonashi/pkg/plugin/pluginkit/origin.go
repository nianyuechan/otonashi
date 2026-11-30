package pluginkit

// origin.go 为所有使用随机背景的卡片提供同一套原图回执与命令仲裁。
// 每个插件仍只读写自己的 scoped KVStore；共享的是实现，不是键空间。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	OriginCommandText = "#查看原图"
	OriginPattern     = `^\s*#查看原图\s*$`

	OriginNoReplyText = "请引用需要查看原图的卡片消息后再发送 #查看原图。"
	OriginEmptyText   = "该卡片当时未加载背景插画，没有原图可发。"
	OriginMissingText = "未找到该卡片的原图记录，可能已过期或不支持查看原图。"

	OriginMessageTTL = 24 * time.Hour
	OriginImageTTL   = 24 * time.Hour
	originHandledTTL = 2 * time.Minute
	originHashLength = 64
)

// OriginMessageRecord 是消息 ID 到原图内容哈希的短回执。
type OriginMessageRecord struct {
	Kind    string `json:"kind,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
	MIME    string `json:"mime,omitempty"`
	Empty   bool   `json:"empty,omitempty"`
	GroupID int64  `json:"group_id,omitempty"`
	UserID  int64  `json:"user_id,omitempty"`
}

type OriginLookupState uint8

const (
	OriginMissing OriginLookupState = iota
	OriginFound
	OriginEmpty
)

func OriginMessageKey(accountID, messageID int64) string {
	return "origin:msg:" + strconv.FormatInt(accountID, 10) + ":" + strconv.FormatInt(messageID, 10)
}

func OriginImageKey(hash string) string { return "origin:img:" + hash }

// StoreCardOrigin 在卡片发送成功后记录原图。original 必须由调用方完成格式和
// 大小归一化；存储失败只丢回执，绝不影响已经成功的卡片回复。
func StoreCardOrigin(ctx context.Context, c *sdk.Context, kind string, messageID int64, original []byte, mime string, hasBackground bool) {
	if c == nil || c.Event == nil || c.Store == nil || messageID <= 0 {
		return
	}
	accountID := c.Runtime.AccountID
	if accountID == 0 {
		accountID = c.Event.SelfID
	}
	if accountID <= 0 || c.Event.UserID <= 0 {
		return
	}

	record := OriginMessageRecord{Kind: kind, GroupID: c.Event.GroupID, UserID: c.Event.UserID}
	if len(original) == 0 {
		if hasBackground {
			// 有背景但未保留字节时不能误报成“无背景”。
			return
		}
		record.Empty = true
	} else {
		if len(original) > sdk.MaxRenderImageBytes {
			return
		}
		sum := sha256.Sum256(original)
		record.SHA256 = hex.EncodeToString(sum[:])
		record.MIME = mime
		if err := c.Store.Set(ctx, OriginImageKey(record.SHA256), original, OriginImageTTL); err != nil {
			return
		}
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return
	}
	_ = c.Store.Set(ctx, OriginMessageKey(accountID, messageID), encoded, OriginMessageTTL)
}

// LoadOrigin 只读取当前插件自己的回执，并先检查群或私聊作用域。
func LoadOrigin(ctx context.Context, c *sdk.Context) (OriginLookupState, []byte, string) {
	if c == nil || c.Event == nil || c.Store == nil {
		return OriginMissing, nil, ""
	}
	accountID := c.Runtime.AccountID
	if accountID == 0 {
		accountID = c.Event.SelfID
	}
	if accountID <= 0 {
		return OriginMissing, nil, ""
	}
	targetID, ok := sdk.ReplyTargetID(c.Event)
	if !ok || targetID <= 0 {
		return OriginMissing, nil, ""
	}
	encoded, err := c.Store.Get(ctx, OriginMessageKey(accountID, targetID))
	if err != nil {
		return OriginMissing, nil, ""
	}
	var record OriginMessageRecord
	if err := json.Unmarshal(encoded, &record); err != nil || !originScopeMatches(record, c.Event) {
		return OriginMissing, nil, ""
	}
	if record.Empty {
		return OriginEmpty, nil, ""
	}
	if !validOriginHash(record.SHA256) {
		return OriginMissing, nil, ""
	}
	original, err := c.Store.Get(ctx, OriginImageKey(record.SHA256))
	if err != nil || len(original) == 0 || len(original) > sdk.MaxRenderImageBytes {
		return OriginMissing, nil, ""
	}
	return OriginFound, original, record.MIME
}

func originScopeMatches(record OriginMessageRecord, event *sdk.Event) bool {
	if event == nil || event.UserID <= 0 {
		return false
	}
	if event.GroupID > 0 {
		return record.GroupID == event.GroupID
	}
	return record.GroupID == 0 && record.UserID == event.UserID
}

func validOriginHash(hash string) bool {
	if len(hash) != originHashLength {
		return false
	}
	for _, r := range hash {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

type originLaterCommandArbiter interface {
	ClaimsLater(string) bool
}

func canYieldOrigin(c *sdk.Context) bool {
	if c == nil || c.Commands == nil {
		return false
	}
	if later, ok := c.Commands.(originLaterCommandArbiter); ok {
		return later.ClaimsLater(OriginCommandText)
	}
	// 兼容只实现旧双插件仲裁接口的测试替身。
	return c.Commands.ClaimsText(OriginCommandText) && !c.Commands.ClaimsHigherPriority(OriginCommandText)
}

type originHandledKey struct {
	AccountID int64
	GroupID   int64
	UserID    int64
	MessageID int64
}

var originHandledCommands = struct {
	sync.Mutex
	expires map[originHandledKey]time.Time
}{expires: map[originHandledKey]time.Time{}}

func originCommandHandled(c *sdk.Context) bool {
	key, ok := originHandledKeyFor(c)
	if !ok {
		return false
	}
	now := time.Now()
	originHandledCommands.Lock()
	defer originHandledCommands.Unlock()
	for stale, expires := range originHandledCommands.expires {
		if !expires.After(now) {
			delete(originHandledCommands.expires, stale)
		}
	}
	expires, found := originHandledCommands.expires[key]
	return found && expires.After(now)
}

func markOriginCommandHandled(c *sdk.Context) {
	key, ok := originHandledKeyFor(c)
	if !ok {
		return
	}
	originHandledCommands.Lock()
	originHandledCommands.expires[key] = time.Now().Add(originHandledTTL)
	originHandledCommands.Unlock()
}

func originHandledKeyFor(c *sdk.Context) (originHandledKey, bool) {
	if c == nil || c.Event == nil || c.Commands == nil || c.Event.MessageID <= 0 {
		return originHandledKey{}, false
	}
	accountID := c.Runtime.AccountID
	if accountID == 0 {
		accountID = c.Event.SelfID
	}
	if accountID <= 0 || c.Event.UserID <= 0 {
		return originHandledKey{}, false
	}
	return originHandledKey{AccountID: accountID, GroupID: c.Event.GroupID, UserID: c.Event.UserID, MessageID: c.Event.MessageID}, true
}

// HandleCardOriginCommand 沿插件优先级查找回执；未命中时让下一个插件继续，
// 找到或到达链尾后只回答一次。
func HandleCardOriginCommand(ctx context.Context, c *sdk.Context, enabled bool) (sdk.Result, error) {
	if c == nil || c.Event == nil || !enabled {
		return sdk.Next, nil
	}
	if originCommandHandled(c) {
		return sdk.Next, nil
	}
	if _, ok := sdk.ReplyTargetID(c.Event); !ok {
		result, err := replyOriginText(ctx, c, OriginNoReplyText)
		if err == nil {
			markOriginCommandHandled(c)
		}
		return result, err
	}
	state, original, mime := LoadOrigin(ctx, c)
	switch state {
	case OriginFound:
		result, err := replyOriginImage(ctx, c, original, mime)
		if err == nil {
			markOriginCommandHandled(c)
		}
		return result, err
	case OriginEmpty:
		result, err := replyOriginText(ctx, c, OriginEmptyText)
		if err == nil {
			markOriginCommandHandled(c)
		}
		return result, err
	default:
		if canYieldOrigin(c) {
			return sdk.Next, nil
		}
		result, err := replyOriginText(ctx, c, OriginMissingText)
		if err == nil {
			markOriginCommandHandled(c)
		}
		return result, err
	}
}

func replyOriginText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	_, err := c.Reply(ctx, originSegments(c.Event, sdk.Text(text))...)
	return sdk.Stop, err
}

func replyOriginImage(ctx context.Context, c *sdk.Context, original []byte, mime string) (sdk.Result, error) {
	if len(original) == 0 || len(original) > sdk.MaxRenderImageBytes {
		return replyOriginText(ctx, c, OriginMissingText)
	}
	segment := sdk.ImagePNG(original)
	if strings.EqualFold(mime, "image/jpeg") || strings.EqualFold(mime, "image/jpg") {
		segment = sdk.ImageJPEG(original)
	}
	_, err := c.Reply(ctx, originSegments(c.Event, segment)...)
	return sdk.Stop, err
}

func originSegments(event *sdk.Event, content sdk.Segment) []sdk.Segment {
	if event != nil && event.GroupID > 0 && event.UserID > 0 {
		return []sdk.Segment{sdk.At(event.UserID), content}
	}
	return []sdk.Segment{content}
}
