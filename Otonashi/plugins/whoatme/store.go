package whoatme

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// personalQueueLimit 是每个 (群, 被艾特人) 保留的最新记录条数。
const personalQueueLimit = 20

// allQueueLimit 是每个群 @全体成员 单独保留的最新记录条数，避免 @全体 挤占个人队列。
const allQueueLimit = 5

const (
	recordTTL        = 7 * 24 * time.Hour
	recordTTLSeconds = int64(recordTTL / time.Second)
	maxSnippetRunes  = 120
	emptySnippet     = "（无文字内容）"
	maxCASAttempts   = 8
	// maxQQFloat 限制 float64 形式的 QQ 号转换范围，避免超范围浮点转 int64 未定义。
	maxQQFloat = 1e15
)

// Record 是持久化在 KVStore 中的一条艾特记录。
type Record struct {
	SenderID   int64  `json:"sender_id"`
	SenderName string `json:"sender_name"`
	MessageID  int64  `json:"message_id"`
	Snippet    string `json:"snippet"`
	IsAtAll    bool   `json:"is_at_all"`
	CreatedAt  int64  `json:"created_at"`
}

type queue struct {
	Items []Record `json:"items"`
}

func personalKey(groupID, userID int64) string {
	return fmt.Sprintf("at:g:%d:u:%d", groupID, userID)
}

func allKey(groupID int64) string {
	return fmt.Sprintf("at:g:%d:all", groupID)
}

func eventUserID(evt *sdk.Event) int64 {
	if evt == nil {
		return 0
	}
	if evt.UserID > 0 {
		return evt.UserID
	}
	if evt.Sender.UserID > 0 {
		return evt.Sender.UserID
	}
	return 0
}

// senderName 优先取群名片，其次取昵称，并压平空白与控制换行。
func senderName(evt *sdk.Event) string {
	if evt == nil {
		return ""
	}
	for _, candidate := range []string{evt.Sender.Card, evt.Sender.Nickname} {
		if name := collapseSpace(candidate); name != "" {
			return name
		}
	}
	return ""
}

func collapseSpace(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// parseAtTarget 解析 OneBot v11 at 段的 qq 字段。qq 可能是字符串、浮点数、
// 整数或 json.Number；"all"（不区分大小写）表示 @全体成员。
func parseAtTarget(value any) (id int64, atAll bool) {
	switch typed := value.(type) {
	case string:
		trimmed := strings.TrimSpace(typed)
		if strings.EqualFold(trimmed, "all") {
			return 0, true
		}
		if parsed, err := strconv.ParseInt(trimmed, 10, 64); err == nil && parsed > 0 {
			return parsed, false
		}
	case float64:
		if typed > 0 && typed <= maxQQFloat && typed == math.Trunc(typed) {
			return int64(typed), false
		}
	case int64:
		if typed > 0 {
			return typed, false
		}
	case int:
		if typed > 0 {
			return int64(typed), false
		}
	case json.Number:
		if parsed, err := typed.Int64(); err == nil && parsed > 0 {
			return parsed, false
		}
	}
	return 0, false
}

// mentionTargets 提取一条消息里显式 @ 的个人目标（去重、忽略艾特自己）以及
// 是否 @全体成员。@全体 只表示一次全体记录，不展开成个人记录。
func mentionTargets(message []sdk.Segment, senderID int64) ([]int64, bool) {
	var targets []int64
	seen := make(map[int64]struct{})
	atAll := false
	for _, segment := range message {
		if segment.Type != "at" {
			continue
		}
		id, all := parseAtTarget(segment.Data["qq"])
		if all {
			atAll = true
			continue
		}
		if id <= 0 || id == senderID {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		targets = append(targets, id)
	}
	return targets, atAll
}

var segmentPlaceholders = map[string]string{
	"image":   "[图片]",
	"record":  "[语音]",
	"video":   "[视频]",
	"forward": "[转发]",
	"face":    "[表情]",
	"mface":   "[表情]",
	"json":    "[卡片]",
	"xml":     "[卡片]",
}

// extractSnippet 把消息段压成一行摘要：文本段直接合并，图片/语音/视频/转发/
// 表情等替换为简短占位符；at 与 reply 属于触发/引用元数据，不计入摘要。
// 结果压平空白并按 rune 截断到 maxSnippetRunes（含省略号）。
func extractSnippet(message []sdk.Segment) string {
	var builder strings.Builder
	for _, segment := range message {
		switch segment.Type {
		case "text":
			if text, ok := segment.Data["text"].(string); ok {
				builder.WriteString(text)
			}
		case "at", "reply":
			// 元数据段，不作为发言内容。
		default:
			if placeholder, ok := segmentPlaceholders[segment.Type]; ok {
				builder.WriteString(placeholder)
			} else {
				builder.WriteString("[其他]")
			}
		}
	}
	cleaned := collapseSpace(builder.String())
	if cleaned == "" {
		return emptySnippet
	}
	return truncateRunes(cleaned, maxSnippetRunes)
}

func truncateRunes(text string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(text) <= limit {
		return text
	}
	runes := []rune(text)
	return string(runes[:limit-1]) + "…"
}

func decodeQueue(raw []byte) []Record {
	if len(raw) == 0 {
		return nil
	}
	var stored queue
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil
	}
	return stored.Items
}

func encodeQueue(items []Record) ([]byte, error) {
	if items == nil {
		items = []Record{}
	}
	return json.Marshal(queue{Items: items})
}

func expired(rec Record, now time.Time) bool {
	return now.Unix()-rec.CreatedAt >= recordTTLSeconds
}

func pruneExpired(items []Record, now time.Time) []Record {
	if len(items) == 0 {
		return nil
	}
	kept := items[:0]
	for _, rec := range items {
		if !expired(rec, now) {
			kept = append(kept, rec)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

// appendRecord 用有界 CompareAndSwap 重试循环向定长队列追加记录：写入前清理
// 过期记录并只保留最新的 limit 条，TTL 续为 recordTTL。返回 false 属于正常并发
// 竞争，重新读取后重试。
func appendRecord(ctx context.Context, store sdk.KVStore, key string, rec Record, limit int, now time.Time) error {
	if store == nil {
		return sdk.ErrStoreUnavailable
	}
	if limit <= 0 {
		return nil
	}
	for range maxCASAttempts {
		var expected []byte
		var items []Record
		raw, err := store.Get(ctx, key)
		switch {
		case err == nil:
			expected = raw
			items = decodeQueue(raw)
		case errors.Is(err, sdk.ErrKeyNotFound):
			expected = nil
		default:
			return err
		}
		items = pruneExpired(items, now)
		items = append(items, rec)
		if len(items) > limit {
			items = items[len(items)-limit:]
		}
		data, err := encodeQueue(items)
		if err != nil {
			return err
		}
		swapped, err := store.CompareAndSwap(ctx, key, expected, data, recordTTL)
		if err != nil {
			return err
		}
		if swapped {
			return nil
		}
	}
	return errors.New("whoatme: record queue conflict")
}

// loadQueue 读取队列并过滤过期记录；发现过期项时顺手清理（空队列删键，否则
// 用 CAS 写回，失败只意味着有并发写入）。
func loadQueue(ctx context.Context, store sdk.KVStore, key string, now time.Time) ([]Record, error) {
	if store == nil {
		return nil, nil
	}
	raw, err := store.Get(ctx, key)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	items := decodeQueue(raw)
	live := pruneExpired(items, now)
	if len(live) == len(items) {
		return items, nil
	}
	if len(live) == 0 {
		_ = store.Delete(ctx, key)
		return nil, nil
	}
	if data, err := encodeQueue(live); err == nil {
		_, _ = store.CompareAndSwap(ctx, key, raw, data, recordTTL)
	}
	return live, nil
}

// collectRecords 合并个人队列与全体队列，按时间倒序返回；全体记录强制标记
// IsAtAll，个人队列记录强制清除该标记（以队列身份为准）。
func collectRecords(ctx context.Context, store sdk.KVStore, groupID, userID int64, now time.Time) ([]Record, error) {
	personal, err := loadQueue(ctx, store, personalKey(groupID, userID), now)
	if err != nil {
		return nil, err
	}
	all, err := loadQueue(ctx, store, allKey(groupID), now)
	if err != nil {
		return nil, err
	}
	merged := make([]Record, 0, len(personal)+len(all))
	for _, rec := range personal {
		rec.IsAtAll = false
		merged = append(merged, rec)
	}
	for _, rec := range all {
		rec.IsAtAll = true
		merged = append(merged, rec)
	}
	sort.SliceStable(merged, func(i, j int) bool {
		return merged[i].CreatedAt > merged[j].CreatedAt
	})
	return merged, nil
}

func clearPersonal(ctx context.Context, store sdk.KVStore, groupID, userID int64) error {
	if store == nil {
		return sdk.ErrStoreUnavailable
	}
	return store.Delete(ctx, personalKey(groupID, userID))
}
