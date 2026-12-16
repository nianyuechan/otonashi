package yenai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	allowKeyPrefix   = "allow:"
	requestKeyPrefix = "requests:"
	recallKeyPrefix  = "recall:msg:"
	maxAllowEntries  = 200
	maxRequestItems  = 200
	requestPageSize  = 8
	maxRecallBytes   = 64 * 1024
	// recallDisplayNameMaxRunes mirrors the nickname cap for stashed sender
	// snapshots and resolved group names (ADR 0026 §3).
	recallDisplayNameMaxRunes = 32
	// storeCASAttempts bounds the compare-and-swap retry loop. A lost swap is a
	// normal race, not an error, so the loop only exists to stop a livelock if
	// the key is hammered by many writers at once.
	storeCASAttempts = 32
)

// recallStashRecord is the structured stash payload written by the stash rule.
// Older entries stored a bare []sdk.Segment JSON array; readRecallStash accepts
// both shapes (ADR 0026 §3).
type recallStashRecord struct {
	SenderName string        `json:"sender_name,omitempty"`
	Segments   []sdk.Segment `json:"segments"`
}

// sanitizeRecallName cleans one displayed sender or group name: line breaks
// and control characters cannot break the notice layout, whitespace is
// collapsed and the value is capped at recallDisplayNameMaxRunes runes.
func sanitizeRecallName(value string) string {
	replacer := strings.NewReplacer("\r", " ", "\n", " ", "\t", " ", "\v", " ", "\f", " ")
	cleaned := replacer.Replace(value)
	cleaned = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, cleaned)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	runes := []rune(cleaned)
	if len(runes) > recallDisplayNameMaxRunes {
		runes = runes[:recallDisplayNameMaxRunes]
	}
	return strings.TrimSpace(string(runes))
}

type allowState struct {
	Users  []int64 `json:"users"`
	Groups []int64 `json:"groups"`
}

type requestRecord struct {
	Kind    string `json:"kind"`
	SubType string `json:"sub_type,omitempty"`
	Flag    string `json:"flag"`
	Comment string `json:"comment,omitempty"`
	UserID  int64  `json:"user_id"`
	GroupID int64  `json:"group_id,omitempty"`
	At      int64  `json:"at"`
}

func allowKey(c *sdk.Context) string {
	return allowKeyPrefix + strconv.FormatInt(accountID(c), 10)
}

func requestKey(c *sdk.Context) string {
	return requestKeyPrefix + strconv.FormatInt(accountID(c), 10)
}

func recallKey(account, messageID int64) string {
	return recallKeyPrefix + strconv.FormatInt(account, 10) + ":" + strconv.FormatInt(messageID, 10)
}

func readAllow(ctx context.Context, c *sdk.Context) allowState {
	var state allowState
	if c == nil || c.Store == nil {
		return state
	}
	raw, err := c.Store.Get(ctx, allowKey(c))
	if err != nil || len(raw) == 0 {
		return state
	}
	if json.Unmarshal(raw, &state) != nil {
		return allowState{}
	}
	return state
}

func (p *assistantPlugin) isAllowed(ctx context.Context, c *sdk.Context) bool {
	if isMaster(c) {
		return true
	}
	if c == nil || c.Store == nil || c.Event == nil {
		return false
	}
	state := readAllow(ctx, c)
	if containsID(state.Users, c.Event.UserID) {
		return true
	}
	return c.Event.GroupID > 0 && containsID(state.Groups, c.Event.GroupID)
}

// errAllowRecordCorrupt and errRequestLedgerCorrupt are fixed, desensitized
// classifications for an existing KV record that cannot be decoded safely.
// Writes refuse to overwrite such records and never echo raw bytes or IDs
// (ADR 0026 §3).
var (
	errAllowRecordCorrupt   = errors.New("白名单存储记录损坏，已拒绝覆盖")
	errRequestLedgerCorrupt = errors.New("request ledger record corrupt")
)

// decodeStoredRecord classifies a present KV value for a read-modify-write:
// valid JSON matching dst's shape decodes normally, while blank values, JSON
// null, malformed JSON or an unexpected JSON shape all map to the fixed
// corrupt error. Missing keys are handled by callers via sdk.ErrKeyNotFound
// and never reach this helper.
func decodeStoredRecord(raw []byte, dst any, corrupt error) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return corrupt
	}
	if err := json.Unmarshal(trimmed, dst); err != nil {
		return corrupt
	}
	return nil
}

func updateAllow(ctx context.Context, c *sdk.Context, kind string, id int64, add bool) (bool, error) {
	if c == nil || c.Store == nil {
		return false, sdk.ErrStoreUnavailable
	}
	key := allowKey(c)
	for attempt := 0; attempt < storeCASAttempts; attempt++ {
		old, err := c.Store.Get(ctx, key)
		missing := false
		if errors.Is(err, sdk.ErrKeyNotFound) {
			// A missing key must be compared as "absent"; an empty slice would
			// ask for "stored value is empty" and never match (ADR 0026 §3).
			old = nil
			missing = true
			err = nil
		}
		if err != nil {
			return false, err
		}
		var state allowState
		if !missing {
			// A corrupt record is never overwritten: refuse before any CAS.
			if err := decodeStoredRecord(old, &state, errAllowRecordCorrupt); err != nil {
				return false, err
			}
		}
		target := &state.Users
		if kind == "群" {
			target = &state.Groups
		}
		next := make([]int64, 0, len(*target)+1)
		found := false
		for _, value := range *target {
			if value == id {
				found = true
				if !add {
					continue
				}
			}
			next = append(next, value)
		}
		if add && !found {
			if len(next) >= maxAllowEntries {
				return false, fmt.Errorf("白名单最多 %d 项", maxAllowEntries)
			}
			next = append(next, id)
		}
		if !add && !found {
			return false, nil
		}
		// A duplicate add must not rewrite the same bytes and report a change:
		// the handler owns the "already listed" reply.
		if add && found {
			return false, nil
		}
		*target = next
		encoded, err := json.Marshal(state)
		if err != nil {
			return false, err
		}
		swapped, err := c.Store.CompareAndSwap(ctx, key, old, encoded, 0)
		if err != nil {
			return false, err
		}
		if swapped {
			return true, nil
		}
	}
	return false, errors.New("白名单更新冲突次数过多")
}

func (p *assistantPlugin) handleAllowList(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !isMaster(c) {
		return replyText(ctx, c, "仅主人可以查看助手白名单。")
	}
	state := readAllow(ctx, c)
	return replyText(ctx, c, fmt.Sprintf("椰奶助手白名单\n用户：%s\n群：%s", formatIntList(state.Users), formatIntList(state.Groups)))
}

func (p *assistantPlugin) handleAllowAdd(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !isMaster(c) {
		return replyText(ctx, c, "仅主人可以修改助手白名单。")
	}
	match := allowAddPattern.FindStringSubmatch(messageText(c.Event))
	if len(match) < 3 {
		return replyText(ctx, c, "白名单参数不完整。")
	}
	id, ok := parsePositiveInt(match[2])
	if !ok {
		return replyText(ctx, c, "ID 必须是正整数。")
	}
	changed, err := updateAllow(ctx, c, match[1], id, true)
	if err != nil {
		return replyText(ctx, c, "白名单更新失败："+err.Error())
	}
	if !changed {
		return replyText(ctx, c, "该条目已在白名单中。")
	}
	return replyText(ctx, c, "已加入白名单。")
}

func (p *assistantPlugin) handleAllowRemove(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !isMaster(c) {
		return replyText(ctx, c, "仅主人可以修改助手白名单。")
	}
	match := allowRemovePattern.FindStringSubmatch(messageText(c.Event))
	if len(match) < 3 {
		return replyText(ctx, c, "白名单参数不完整。")
	}
	id, ok := parsePositiveInt(match[2])
	if !ok {
		return replyText(ctx, c, "ID 必须是正整数。")
	}
	changed, err := updateAllow(ctx, c, match[1], id, false)
	if err != nil {
		return replyText(ctx, c, "白名单更新失败："+err.Error())
	}
	if !changed {
		return replyText(ctx, c, "该条目不在白名单中。")
	}
	return replyText(ctx, c, "已移出白名单。")
}

func appendRequest(ctx context.Context, c *sdk.Context, record requestRecord, retentionDays int) error {
	if c == nil || c.Store == nil {
		return sdk.ErrStoreUnavailable
	}
	key := requestKey(c)
	if retentionDays <= 0 {
		// A negative or zero retention would produce an invalid TTL; the config
		// schema already clamps it, so this only guards a hand-built call.
		retentionDays = defaultRequestRetention
	}
	ttl := time.Duration(retentionDays) * 24 * time.Hour
	for attempt := 0; attempt < storeCASAttempts; attempt++ {
		old, err := c.Store.Get(ctx, key)
		missing := false
		if errors.Is(err, sdk.ErrKeyNotFound) {
			old = nil
			missing = true
			err = nil
		}
		if err != nil {
			return err
		}
		var items []requestRecord
		if !missing {
			// A corrupt ledger is never overwritten: refuse before any CAS.
			if err := decodeStoredRecord(old, &items, errRequestLedgerCorrupt); err != nil {
				return err
			}
		}
		duplicate := false
		for _, item := range items {
			if item.Flag != "" && item.Flag == record.Flag {
				duplicate = true
				break
			}
		}
		if !duplicate {
			items = append(items, record)
		}
		if len(items) > maxRequestItems {
			items = items[len(items)-maxRequestItems:]
		}
		encoded, err := json.Marshal(items)
		if err != nil {
			return err
		}
		swapped, err := c.Store.CompareAndSwap(ctx, key, old, encoded, ttl)
		if err != nil {
			return err
		}
		if swapped {
			return nil
		}
	}
	return errors.New("申请队列更新冲突次数过多")
}

// errLedgerWriteFailed is the fixed classification used when a ledger error has
// no safe public form: the raw text may carry storage internals, while the
// caller must never see the applicant's identifiers.
var errLedgerWriteFailed = errors.New("request ledger write failed")

// sanitizedLedgerErr maps a ledger write error onto a controlled taxonomy. The
// mapping drops every detail that could carry the applicant's QQ number, group
// id, comment or request flag (ADR 0026 §3).
func sanitizedLedgerErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.Is(err, sdk.ErrStoreUnavailable):
		return sdk.ErrStoreUnavailable
	case errors.Is(err, sdk.ErrStoreClosed):
		return sdk.ErrStoreClosed
	case errors.Is(err, sdk.ErrStoreCommand):
		return sdk.ErrStoreCommand
	case errors.Is(err, sdk.ErrInvalidTTL):
		return sdk.ErrInvalidTTL
	case errors.Is(err, errRequestLedgerCorrupt):
		return errRequestLedgerCorrupt
	default:
		return errLedgerWriteFailed
	}
}

func readRequests(ctx context.Context, c *sdk.Context) []requestRecord {
	if c == nil || c.Store == nil {
		return nil
	}
	raw, err := c.Store.Get(ctx, requestKey(c))
	if err != nil || len(raw) == 0 {
		return nil
	}
	var items []requestRecord
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	return items
}

func (p *assistantPlugin) handleRequests(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c.Store == nil {
		return replyText(ctx, c, "申请登记存储不可用。")
	}
	match := requestPattern.FindStringSubmatch(messageText(c.Event))
	page := int64(1)
	if len(match) >= 2 && match[1] != "" {
		if parsed, ok := parsePositiveInt(match[1]); ok {
			page = parsed
		}
	}
	items := readRequests(ctx, c)
	filtered := make([]requestRecord, 0, len(items))
	for _, item := range items {
		if c.Event != nil && c.Event.GroupID > 0 && !isMaster(c) && item.GroupID != c.Event.GroupID {
			continue
		}
		filtered = append(filtered, item)
	}
	if len(filtered) == 0 {
		return replyText(ctx, c, "当前没有登记的好友申请或群邀请。")
	}
	totalPages := int64((len(filtered) + requestPageSize - 1) / requestPageSize)
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * requestPageSize
	end := start + requestPageSize
	if end > int64(len(filtered)) {
		end = int64(len(filtered))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "申请登记 %d–%d / 共 %d 条（第 %d/%d 页）\n", start+1, end, len(filtered), page, totalPages)
	for _, item := range filtered[start:end] {
		fmt.Fprintf(&b, "\n[%s] %s\n用户：%d", item.Kind, item.SubType, item.UserID)
		if item.GroupID > 0 {
			fmt.Fprintf(&b, " · 群：%d", item.GroupID)
		}
		fmt.Fprintf(&b, "\n时间：%s", p.formatUnix(item.At))
		if item.Comment != "" {
			fmt.Fprintf(&b, "\n附言：%s", item.Comment)
		}
		b.WriteString("\n")
	}
	b.WriteString("\n本命令只读登记，不提供同意或拒绝。")
	return replyText(ctx, c, b.String())
}
