package yenai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type requestLedgerStatus int

const (
	ledgerStored requestLedgerStatus = iota
	ledgerWriteFailed
	ledgerUnavailable
)

// requestLedgerNotice returns the truthful result suffix for a request
// announcement: it only claims the applicant was registered when the ledger
// write actually succeeded (ADR 0026 §3).
func requestLedgerNotice(status requestLedgerStatus) string {
	switch status {
	case ledgerStored:
		return "\n已登记，可在 #椰奶申请 查看；本插件不提供同意/拒绝。"
	case ledgerWriteFailed:
		return "\n登记失败（记录未保存，#椰奶申请 暂不可查）；本插件不提供同意/拒绝。"
	default:
		return "\n未启用记录存储（#椰奶申请 暂不可查）；本插件不提供同意/拒绝。"
	}
}

func (p *assistantPlugin) handleRequest(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	cfg := loadAssistantConfig(c.Config)
	if !cfg.Enabled {
		return sdk.Next, nil
	}
	kind := c.Event.RequestType
	if kind != "friend" && kind != "group" {
		return sdk.Next, nil
	}
	record := requestRecord{
		Kind:    kind,
		SubType: c.Event.SubType,
		Flag:    c.Event.Flag,
		Comment: truncateRunes(c.Event.Comment, cfg.MaxCommentRunes),
		UserID:  c.Event.UserID,
		GroupID: c.Event.GroupID,
		At:      c.Event.Time,
	}
	if record.At <= 0 {
		record.At = p.nowUnix()
	}
	ledgerStatus := ledgerUnavailable
	if c.Store != nil {
		if err := appendRequest(ctx, c, record, cfg.RequestRetentionDays); err != nil {
			ledgerStatus = ledgerWriteFailed
			// The ledger is best-effort, but a silent failure hid a 100% broken
			// write path. Keep it observable and keep the applicant's QQ number,
			// group, comment and flag out of the log (ADR 0026 §3).
			slog.Warn("yenai request ledger write failed",
				"plugin", AssistantID, "stage", "request.ledger", "account", accountID(c),
				"error", sanitizedLedgerErr(err))
		} else {
			ledgerStatus = ledgerStored
		}
	}
	if !cfg.NotifyEnabled || !cfg.OnRequest {
		// The ledger write above is the whole effect: nothing was announced, so
		// the rule did not trigger (dispatch.go counts every sdk.Stop).
		return sdk.Next, nil
	}
	label := "好友申请"
	if kind == "group" {
		label = "群邀请/申请"
		if c.Event.SubType == "invite" {
			label = "群邀请"
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "【椰奶】%s\n用户：%d", label, record.UserID)
	if record.GroupID > 0 {
		fmt.Fprintf(&b, "\n群：%d", record.GroupID)
	}
	if record.Comment != "" {
		fmt.Fprintf(&b, "\n附言：%s", record.Comment)
	}
	b.WriteString(requestLedgerNotice(ledgerStatus))
	if sent, _ := announce(ctx, c, cfg, b.String()); sent {
		return sdk.Stop, nil
	}
	return sdk.Next, nil
}

func (p *assistantPlugin) handleNotice(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	cfg := loadAssistantConfig(c.Config)
	if !cfg.Enabled {
		return sdk.Next, nil
	}
	notice := c.Event.NoticeType
	if notice == "group_recall" || notice == "friend_recall" {
		return p.handleRecallNotice(ctx, c, cfg)
	}
	if !cfg.NotifyEnabled {
		return sdk.Next, nil
	}
	selfID := accountID(c)
	subject := noticeSubjectID(c.Event)
	// A real notice about the bot itself is the only case that must never be
	// sent back into the chat that produced it (the bot may have just been
	// kicked or muted there). SelfID 0 in older tests cannot be the bot.
	selfTargeted := selfID > 0 && subject == selfID
	message := ""
	toOwner := false
	switch notice {
	case "group_increase":
		if !cfg.OnMemberChange {
			// Nothing is announced, so the rule must not count as triggered.
			return sdk.Next, nil
		}
		if selfTargeted {
			message = fmt.Sprintf("【椰奶】机器人加入新群\n群：%d", c.Event.GroupID)
			if c.Event.OperatorID > 0 {
				message += fmt.Sprintf("\n操作者：%d", c.Event.OperatorID)
			}
			toOwner = true
		} else {
			message = fmt.Sprintf("【椰奶】成员进群\n群：%d\n成员：%d\n操作者：%d", c.Event.GroupID, subject, c.Event.OperatorID)
		}
	case "group_decrease":
		if !cfg.OnMemberChange {
			return sdk.Next, nil
		}
		if selfTargeted {
			if c.Event.SubType == "kick_me" || (c.Event.OperatorID > 0 && c.Event.OperatorID != selfID) {
				message = fmt.Sprintf("【椰奶】机器人被踢出群\n群：%d", c.Event.GroupID)
				if c.Event.OperatorID > 0 {
					message += fmt.Sprintf("\n操作者：%d", c.Event.OperatorID)
				}
			} else {
				message = fmt.Sprintf("【椰奶】机器人已退群\n群：%d", c.Event.GroupID)
			}
			toOwner = true
		} else {
			label := "成员退群"
			if c.Event.SubType == "kick" || c.Event.SubType == "kick_me" {
				label = "成员被移出"
			}
			message = fmt.Sprintf("【椰奶】%s\n群：%d\n成员：%d\n操作者：%d", label, c.Event.GroupID, subject, c.Event.OperatorID)
		}
	case "group_ban":
		if !cfg.OnBan {
			return sdk.Next, nil
		}
		// The protocol puts the mute length on the notice root; status.duration
		// is only a compatibility fallback for older drivers.
		duration := c.Event.Duration
		if duration <= 0 {
			duration = statusInt(c.Event.Status, "duration")
		}
		// "ban" with duration 0 is not a lift: only an explicit lift_ban, or a
		// non-ban subtype without a duration, means the mute was removed.
		lifted := c.Event.SubType == "lift_ban" || (c.Event.SubType != "ban" && duration == 0)
		label := "成员被禁言"
		if lifted {
			label = "成员解除禁言"
			duration = 0
		}
		if selfTargeted {
			if lifted {
				label = "机器人被解除禁言"
			} else {
				label = "机器人被禁言"
			}
			toOwner = true
		}
		message = fmt.Sprintf("【椰奶】%s\n群：%d\n成员：%d\n操作者：%d", label, c.Event.GroupID, subject, c.Event.OperatorID)
		if duration > 0 {
			message += fmt.Sprintf("\n时长：%s", (time.Duration(duration) * time.Second).String())
		}
	case "group_admin":
		if !cfg.OnAdminChange {
			return sdk.Next, nil
		}
		if subject <= 0 {
			return sdk.Next, nil
		}
		set := c.Event.SubType == "set"
		if selfTargeted {
			title := "机器人被取消管理员"
			if set {
				title = "机器人被设为管理员"
			}
			message = fmt.Sprintf("【椰奶】%s\n群：%d", title, c.Event.GroupID)
			toOwner = true
		} else {
			title := "成员被取消管理员"
			if set {
				title = "成员被设为管理员"
			}
			message = fmt.Sprintf("【椰奶】%s\n群：%d\n成员：%d", title, c.Event.GroupID, subject)
		}
		if c.Event.OperatorID > 0 && c.Event.OperatorID != subject {
			message += fmt.Sprintf("\n操作者：%d", c.Event.OperatorID)
		}
	case "friend_add":
		if !cfg.OnFriendChange {
			return sdk.Next, nil
		}
		if subject <= 0 {
			return sdk.Next, nil
		}
		message = fmt.Sprintf("【椰奶】新增好友\n好友：%d", subject)
		if name := strings.TrimSpace(c.Event.Sender.Nickname); name != "" {
			message += fmt.Sprintf("\n昵称：%s", truncateRunes(name, 40))
		}
		toOwner = true
	case "notify":
		// Only a friend's private poke is announced; group pokes belong to
		// logier.poke and would otherwise double-report every group poke.
		if c.Event.SubType != "poke" || c.Event.GroupID > 0 {
			return sdk.Next, nil
		}
		if selfID <= 0 || c.Event.TargetID != selfID || c.Event.UserID <= 0 || c.Event.UserID == selfID {
			return sdk.Next, nil
		}
		if !cfg.OnPrivatePoke {
			return sdk.Next, nil
		}
		message = fmt.Sprintf("【椰奶】好友戳一戳\n好友：%d", c.Event.UserID)
		toOwner = true
	default:
		return sdk.Next, nil
	}
	if message == "" {
		return sdk.Next, nil
	}
	if toOwner {
		if announceOwnerOrNotifyGroup(ctx, c, cfg, message, true) {
			return sdk.Stop, nil
		}
		return sdk.Next, nil
	}
	if sent, _ := announce(ctx, c, cfg, message); sent {
		return sdk.Stop, nil
	}
	return sdk.Next, nil
}

// announceOwnerOrNotifyGroup routes a notice about the bot itself, or a friend
// event, away from the chat that produced it: a bot that was just kicked or
// muted must not report that into the same group, and a brand-new friend must
// not receive the bot's own bookkeeping. An explicit notify_group is respected
// unless it is exactly the forbidden chat; otherwise every configured owner
// (recall recipients, falling back to plugins.masters) gets a private copy.
func announceOwnerOrNotifyGroup(ctx context.Context, c *sdk.Context, cfg assistantConfig, value string, forbidCurrentGroup bool) bool {
	if c == nil || !cfg.NotifyEnabled {
		return false
	}
	currentGroup := int64(0)
	if c.Event != nil {
		currentGroup = c.Event.GroupID
	}
	if cfg.NotifyGroup > 0 && !(forbidCurrentGroup && cfg.NotifyGroup == currentGroup) {
		_, err := sendTo(ctx, c, "group", cfg.NotifyGroup, sdk.Text(value))
		return err == nil
	}
	sentAny := false
	for _, master := range recallRecipients(c, cfg) {
		if _, err := sendTo(ctx, c, "private", master, sdk.Text(value)); err == nil {
			sentAny = true
		}
	}
	if !sentAny {
		// Same sanitization rule as the recall path: plugin, stage and account only.
		slog.Warn("yenai owner notification delivery failed",
			"plugin", AssistantID, "stage", "notice.owner", "account", accountID(c))
	}
	return sentAny
}

// noticeSubjectID is the member a notice is about. Real OneBot v11 group
// notices carry it in user_id; older stubs used target_id, which is only a
// fallback so no live notice reports 成员：0 (ADR 0026 §3).
func noticeSubjectID(event *sdk.Event) int64 {
	if event == nil {
		return 0
	}
	if event.UserID > 0 {
		return event.UserID
	}
	if event.TargetID > 0 {
		return event.TargetID
	}
	return 0
}

// handleRecallStash stores a message body so a later recall notice can show
// what was withdrawn. It never replies and never stops the chain.
func (p *assistantPlugin) handleRecallStash(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	cfg := loadAssistantConfig(c.Config)
	if !cfg.Enabled {
		return sdk.Next, nil
	}
	switch c.Event.MessageType {
	case "group":
		if !cfg.RecallForwardGroup || c.Event.GroupID <= 0 {
			return sdk.Next, nil
		}
	case "private":
		if !cfg.RecallForwardPrivate {
			return sdk.Next, nil
		}
	default:
		return sdk.Next, nil
	}
	account := accountID(c)
	if c.Event.UserID <= 0 || c.Event.MessageID == 0 || c.Store == nil {
		return sdk.Next, nil
	}
	if c.Event.UserID == account || c.Permissions.IsMaster {
		return sdk.Next, nil
	}
	// Nothing would ever be delivered without a recipient, so an empty list must
	// not produce KV entries that can never be sent.
	if len(recallRecipients(c, cfg)) == 0 {
		return sdk.Next, nil
	}
	senderName := senderSnapshotName(c.Event)
	payload, err := json.Marshal(recallStashRecord{SenderName: senderName, Segments: c.Event.Message})
	if err == nil && senderName != "" && len(payload) > maxRecallBytes {
		// The sender snapshot is a convenience: drop it before giving up on the
		// message body.
		payload, err = json.Marshal(recallStashRecord{Segments: c.Event.Message})
	}
	if err != nil || len(payload) > maxRecallBytes {
		return sdk.Next, nil
	}
	ttl := time.Duration(cfg.RecallStoreSeconds) * time.Second
	_ = c.Store.Set(ctx, recallKey(account, c.Event.MessageID), payload, ttl)
	return sdk.Next, nil
}

// senderSnapshotName captures the sender's display name for the stash only when
// the event sender snapshot belongs to the message author (Sender.UserID 0 is
// the legacy unpinned shape).
func senderSnapshotName(event *sdk.Event) string {
	if event == nil {
		return ""
	}
	if event.Sender.UserID != 0 && event.Sender.UserID != event.UserID {
		return ""
	}
	if name := sanitizeRecallName(event.Sender.Card); name != "" {
		return name
	}
	return sanitizeRecallName(event.Sender.Nickname)
}

func (p *assistantPlugin) handleRecallNotice(ctx context.Context, c *sdk.Context, cfg assistantConfig) (sdk.Result, error) {
	switch c.Event.NoticeType {
	case "group_recall":
		if !cfg.RecallForwardGroup || c.Event.GroupID <= 0 {
			return sdk.Next, nil
		}
	case "friend_recall":
		if !cfg.RecallForwardPrivate {
			return sdk.Next, nil
		}
	default:
		return sdk.Next, nil
	}
	account := accountID(c)
	victim := c.Event.UserID
	operator := c.Event.OperatorID
	// SnowLuma message ids are signed hashes, so a negative id is a valid key
	// component here; only a missing id (0) is unusable (ADR 0026 §3).
	if victim <= 0 || c.Event.MessageID == 0 || victim == account || operator == account || c.Permissions.IsMaster {
		return sdk.Next, nil
	}
	// The dispatcher records every sdk.Stop as "this rule triggered", so only
	// the path that really sends a notification may return Stop. Every early
	// exit above and below stays Next so a recall nobody could forward does not
	// inflate the yenai.notice trigger count.
	recipients := recallRecipients(c, cfg)
	if len(recipients) == 0 {
		return sdk.Next, nil
	}
	segments, stashedName, ok := readRecallStash(ctx, c, c.Event.MessageID)
	if !ok {
		return sdk.Next, nil
	}

	var text, name string
	group := c.Event.NoticeType == "group_recall"
	if group {
		name = recallMemberName(ctx, c, c.Event.GroupID, victim, stashedName)
		groupLabel := recallIdentity(p.recallGroupName(ctx, c, account, c.Event.GroupID), c.Event.GroupID)
		var b strings.Builder
		if operator > 0 && operator != victim {
			opName := recallMemberName(ctx, c, c.Event.GroupID, operator, "")
			fmt.Fprintf(&b, "【椰奶】群聊管理撤回\n账号：%d\n群聊：%s\n撤回管理：%s\n被撤回人：%s\n时间：%s",
				account, groupLabel, recallIdentity(opName, operator), recallIdentity(name, victim), p.recallTime(c.Event.Time))
		} else {
			fmt.Fprintf(&b, "【椰奶】群聊撤回\n账号：%d\n群聊：%s\n撤回人：%s\n时间：%s",
				account, groupLabel, recallIdentity(name, victim), p.recallTime(c.Event.Time))
		}
		text = b.String()
	} else {
		// The sender snapshot is reused when it is the victim; no extra query is
		// issued for a friend recall.
		name = recallMemberName(ctx, c, 0, victim, stashedName)
		var b strings.Builder
		fmt.Fprintf(&b, "【椰奶】好友消息撤回\n账号：%d\n好友：%s", account, recallIdentity(name, victim))
		if operator > 0 && operator != victim {
			fmt.Fprintf(&b, "\n操作者：%d", operator)
		}
		fmt.Fprintf(&b, "\n时间：%s", p.recallTime(c.Event.Time))
		text = b.String()
	}

	// Resolve the avatar once: every recipient shares the same image and the
	// provider is not called per master.
	avatarGroup := int64(0)
	if group {
		avatarGroup = c.Event.GroupID
	}
	avatar, hasAvatar := p.resolveRecallAvatar(ctx, c, cfg, account, avatarGroup, victim)

	node := sdk.ForwardNode{Name: name, UserID: victim, Time: c.Event.Time, Content: segments}
	sentAny := false
	for _, master := range recipients {
		if delivered, _ := p.sendRecallToMaster(ctx, c, master, text, avatar, hasAvatar, node, group); delivered {
			sentAny = true
		}
	}
	// Only a real delivery may count as a trigger. The failure is surfaced as a
	// sanitized error (the dispatcher logs plugin/stage) plus a fixed warn line:
	// neither carries the excerpt, the message body, group ids or user ids.
	if !sentAny {
		slog.Warn("recall notification delivery failed",
			"plugin", AssistantID, "stage", "recall.notice", "account", account)
		return sdk.Next, errRecallUndelivered
	}
	return sdk.Stop, nil
}

// errRecallUndelivered is the stable, sanitized failure of a recall notice that
// reached no recipient at all. It deliberately carries no cause text: protocol
// errors may echo the target QQ number.
var errRecallUndelivered = errors.New("yenai: recall notification was not delivered to any recipient")

// recallRecipients resolves the private recipients of a recall notification.
// The stash precheck and the notice path share it so the two cannot drift: a
// message is only stashed when at least one recipient could receive it.
//
// An explicit recall_forward_masters overrides the core list; when it is empty
// the account's Permissions.Masters is used instead (ADR 0029), so configuring
// plugins.masters alone is enough.
func recallRecipients(c *sdk.Context, cfg assistantConfig) []int64 {
	source := cfg.RecallForwardMasters
	if len(source) == 0 && c != nil {
		source = c.Permissions.Masters
	}
	return recallRecipientIDs(source, accountID(c))
}

// recallRecipientIDs keeps the configured order and drops non-positive values,
// duplicates and the current account: the bot must never private-message
// itself.
func recallRecipientIDs(values []int64, account int64) []int64 {
	seen := make(map[int64]struct{}, len(values))
	recipients := make([]int64, 0, len(values))
	for _, value := range values {
		if value <= 0 || value == account {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		recipients = append(recipients, value)
	}
	return recipients
}

// readRecallStash decodes one stashed recall payload. It accepts both the
// structured object written by this version and the legacy bare
// []sdk.Segment array so existing KV entries survive the upgrade (ADR 0026 §3).
func readRecallStash(ctx context.Context, c *sdk.Context, messageID int64) ([]sdk.Segment, string, bool) {
	if c == nil || c.Store == nil {
		return nil, "", false
	}
	raw, err := c.Store.Get(ctx, recallKey(accountID(c), messageID))
	if err != nil || len(raw) == 0 {
		return nil, "", false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, "", false
	}
	switch trimmed[0] {
	case '{':
		var record recallStashRecord
		if json.Unmarshal(trimmed, &record) != nil || record.Segments == nil {
			return nil, "", false
		}
		return record.Segments, sanitizeRecallName(record.SenderName), true
	case '[':
		var segments []sdk.Segment
		if json.Unmarshal(trimmed, &segments) != nil {
			return nil, "", false
		}
		return segments, "", true
	default:
		return nil, "", false
	}
}

const (
	recallGroupNameLimit       = 256
	recallGroupNameTTL         = 6 * time.Hour
	recallGroupNameNegativeTTL = 60 * time.Second
	recallGroupInfoTimeout     = 1500 * time.Millisecond
	recallAvatarTimeout        = 2 * time.Second
)

type recallGroupNameEntry struct {
	name    string
	expires time.Time
}

// recallGroupNameCache is a small, bounded, goroutine-free FIFO cache of group
// names for recall notices. It never touches KV storage.
type recallGroupNameCache struct {
	mu      sync.Mutex
	entries map[string]recallGroupNameEntry
	order   []string
	limit   int
}

func newRecallGroupNameCache() *recallGroupNameCache {
	return &recallGroupNameCache{entries: map[string]recallGroupNameEntry{}, limit: recallGroupNameLimit}
}

func (c *recallGroupNameCache) lookup(key string, now time.Time) (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return "", false
	}
	if !entry.expires.After(now) {
		delete(c.entries, key)
		for index, existing := range c.order {
			if existing == key {
				c.order = append(c.order[:index], c.order[index+1:]...)
				break
			}
		}
		return "", false
	}
	return entry.name, true
}

func (c *recallGroupNameCache) put(key, name string, ttl time.Duration, now time.Time) {
	if c == nil || ttl <= 0 || key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]recallGroupNameEntry{}
	}
	if _, exists := c.entries[key]; !exists {
		c.order = append(c.order, key)
	}
	limit := c.limit
	if limit <= 0 {
		limit = recallGroupNameLimit
	}
	c.entries[key] = recallGroupNameEntry{name: name, expires: now.Add(ttl)}
	for len(c.order) > limit {
		victim := c.order[0]
		c.order = c.order[1:]
		delete(c.entries, victim)
	}
}

func (c *recallGroupNameCache) clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = map[string]recallGroupNameEntry{}
	c.order = nil
}

// recallGroupName resolves one group's display name for a recall notice. Only a
// query facade implementing sdk.GroupInfoQuerier is consulted; the lookup is
// bounded by recallGroupInfoTimeout and served from an in-process cache (6h
// positive, 60s negative). Any failure falls back to the empty string so the
// notice shows the numeric group id instead (ADR 0026 §3).
func (p *assistantPlugin) recallGroupName(ctx context.Context, c *sdk.Context, account, groupID int64) string {
	if groupID <= 0 || c == nil || c.Query == nil {
		return ""
	}
	querier, ok := c.Query.(sdk.GroupInfoQuerier)
	if !ok {
		return ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	key := strconv.FormatInt(account, 10) + ":" + strconv.FormatInt(groupID, 10)
	now := p.now()
	if p != nil && p.groupNames != nil {
		if name, hit := p.groupNames.lookup(key, now); hit {
			return name
		}
	}
	lookupCtx, cancel := context.WithTimeout(ctx, recallGroupInfoTimeout)
	info, err := querier.GetGroupInfo(lookupCtx, groupID)
	cancel()
	name := ""
	if err == nil {
		name = sanitizeRecallName(info.GroupName)
	}
	if p != nil && p.groupNames != nil {
		if name != "" {
			p.groupNames.put(key, name, recallGroupNameTTL, now)
		} else {
			p.groupNames.put(key, "", recallGroupNameNegativeTTL, now)
		}
	}
	return name
}

// resolveRecallAvatar resolves the optional avatar segment attached ahead of a
// recall notice. The provider is called at most once per notice; only JPEG or
// PNG payloads within avatarMaxBytes are accepted, everything else degrades to
// a text-only notice.
func (p *assistantPlugin) resolveRecallAvatar(ctx context.Context, c *sdk.Context, cfg assistantConfig, account, groupID, victim int64) (sdk.Segment, bool) {
	if !cfg.RecallAvatar || p == nil || p.options.RecallAvatar == nil || c == nil {
		return sdk.Segment{}, false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	avatarCtx, cancel := context.WithTimeout(ctx, recallAvatarTimeout)
	image := p.options.RecallAvatar(avatarCtx, RecallAvatarRequest{
		AccountID: account, GroupID: groupID, UserID: victim, Store: c.Store,
	})
	cancel()
	if len(image.Data) == 0 || len(image.Data) > avatarMaxBytes {
		return sdk.Segment{}, false
	}
	switch strings.ToLower(strings.TrimSpace(image.MIME)) {
	case "image/jpeg":
		return sdk.ImageJPEG(image.Data), true
	case "image/png":
		return sdk.ImagePNG(image.Data), true
	default:
		return sdk.Segment{}, false
	}
}

func recallMemberName(ctx context.Context, c *sdk.Context, groupID, userID int64, stashedName string) string {
	// A friend recall has no group, and get_group_member_info would fail on
	// groupID 0; only query the protocol side for a real group.
	if groupID > 0 {
		if c != nil && c.Query != nil {
			if ctx == nil {
				ctx = context.Background()
			}
			lookupCtx, cancel := context.WithTimeout(ctx, recallGroupInfoTimeout)
			info, err := c.Query.GetGroupMemberInfo(lookupCtx, groupID, userID)
			cancel()
			if err == nil {
				if name := sanitizeRecallName(info.Card); name != "" {
					return name
				}
				if name := sanitizeRecallName(info.Nickname); name != "" {
					return name
				}
			}
		}
		if name := sanitizeRecallName(stashedName); name != "" {
			return name
		}
		return recallSenderName(c, userID, "")
	}
	return recallSenderName(c, userID, stashedName)
}

// recallSenderName resolves a friend (or the group fallback) sender name from
// the event sender snapshot, then the stashed snapshot, then the numeric id. It
// never issues a protocol query (ADR 0026 §3).
func recallSenderName(c *sdk.Context, userID int64, stashedName string) string {
	if c != nil && c.Event != nil && c.Event.Sender.UserID == userID {
		if name := sanitizeRecallName(c.Event.Sender.Card); name != "" {
			return name
		}
		if name := sanitizeRecallName(c.Event.Sender.Nickname); name != "" {
			return name
		}
	}
	if name := sanitizeRecallName(stashedName); name != "" {
		return name
	}
	return strconv.FormatInt(userID, 10)
}

func recallIdentity(name string, userID int64) string {
	name = strings.TrimSpace(name)
	id := strconv.FormatInt(userID, 10)
	if name == "" {
		return id
	}
	if name == id {
		return id
	}
	return fmt.Sprintf("%s（%d）", name, userID)
}

// recallTime formats an event timestamp in the plugin's configured zone. The
// zone is injectable so contract replay can pin UTC and keep notice texts
// machine-independent (ADR 0026 §3).
func (p *assistantPlugin) recallTime(value int64) string {
	return time.Unix(value, 0).In(p.location()).Format("01-02 15:04:05")
}

// sendRecallToMaster delivers one notification. The metadata text always goes
// first so a media failure cannot lose it: when an avatar is attached the
// [image, text] message is tried first and any failure immediately resends the
// plain text. Group recalls then try a merged forward; friend recalls with only
// regular display segments send the content directly (no nested forward card),
// while special segments fall back to the forward path. Every failure ends in
// the same bounded text excerpt, which only ever reaches the recipient's private
// chat.
func (p *assistantPlugin) sendRecallToMaster(ctx context.Context, c *sdk.Context, master int64, text string, avatar sdk.Segment, hasAvatar bool, node sdk.ForwardNode, group bool) (bool, error) {
	if hasAvatar {
		if _, err := sendTo(ctx, c, "private", master, avatar, sdk.Text(text)); err != nil {
			// The avatar must never cost the recall notification: retry the
			// metadata header as plain text immediately.
			if _, textErr := sendTo(ctx, c, "private", master, sdk.Text(text)); textErr != nil {
				return false, textErr
			}
		}
	} else {
		if _, err := sendTo(ctx, c, "private", master, sdk.Text(text)); err != nil {
			return false, err
		}
	}
	if len(node.Content) == 0 {
		return true, nil
	}
	if !group && !hasSpecialRecallSegment(node.Content) {
		direct := sanitizeDirectRecallSegments(node.Content)
		if len(direct) > 0 {
			if _, err := sendTo(ctx, c, "private", master, direct...); err == nil {
				return true, nil
			}
		}
		return p.sendRecallFallback(ctx, c, master, node.Content)
	}
	forwarder, ok := c.Sender.(sdk.ForwardSender)
	if ok {
		out := sdk.Outgoing{
			MessageType: "private",
			UserID:      master,
			AccountID:   accountID(c),
			Message:     []sdk.Segment{sdk.Forward(node)},
		}
		if _, err := forwarder.SendForwardMessage(ctx, out); err == nil {
			return true, nil
		}
	}
	return p.sendRecallFallback(ctx, c, master, node.Content)
}

func (p *assistantPlugin) sendRecallFallback(ctx context.Context, c *sdk.Context, master int64, segments []sdk.Segment) (bool, error) {
	types := recallSegmentTypes(segments)
	fallback := fmt.Sprintf("【椰奶】撤回内容降级\n消息段：%s\n合并转发不可用，已改为文本通知。", types)
	// The excerpt only ever goes to a recipient's private chat; it is never
	// logged, replied to the origin chat, or exposed through /status.
	if summary := recallTextSummary(segments); summary != "" {
		fallback = fmt.Sprintf("【椰奶】撤回内容降级\n消息段：%s\n文本：%s\n合并转发不可用，已改为文本通知。", types, summary)
	}
	if _, err := sendTo(ctx, c, "private", master, sdk.Text(fallback)); err != nil {
		return false, err
	}
	return true, nil
}

// hasSpecialRecallSegment reports whether a recalled message contains anything
// that must not be re-sent as-is into a private chat (media files, protocol
// control segments, unknown types).
func hasSpecialRecallSegment(segments []sdk.Segment) bool {
	for _, segment := range segments {
		switch segment.Type {
		case "text", "image", "face", "at", "reply":
		default:
			return true
		}
	}
	return false
}

// sanitizeDirectRecallSegments prepares a direct private re-send. A reply
// segment points at a message id from the original chat, which does not exist
// in the recipient's private conversation, so it becomes a plain text marker.
func sanitizeDirectRecallSegments(segments []sdk.Segment) []sdk.Segment {
	out := make([]sdk.Segment, 0, len(segments)+1)
	marked := false
	for _, segment := range segments {
		if segment.Type == "reply" {
			if !marked {
				out = append(out, sdk.Text("[引用消息] "))
				marked = true
			}
			continue
		}
		out = append(out, segment)
	}
	return out
}

// recallTextSummary builds a readable, bounded excerpt for the degraded path:
// text is copied, at becomes @all/@qq, and other segments become inline
// placeholders. A message with no readable text and no at segment yields "" so
// pure media never produces an empty 文本 line.
func recallTextSummary(segments []sdk.Segment) string {
	const summaryLimit = 300
	var b strings.Builder
	readable := false
	for _, segment := range segments {
		switch segment.Type {
		case "text":
			value, _ := segment.Data["text"].(string)
			if strings.TrimSpace(value) != "" {
				readable = true
			}
			b.WriteString(value)
		case "at":
			readable = true
			b.WriteString(recallAtText(segment))
		default:
			b.WriteString(recallSegmentPlaceholder(segment.Type))
		}
	}
	if !readable {
		return ""
	}
	return truncateRunes(b.String(), summaryLimit)
}

func recallAtText(segment sdk.Segment) string {
	switch value := segment.Data["qq"].(type) {
	case string:
		if strings.TrimSpace(value) == "all" {
			return "@全体成员"
		}
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return "@" + trimmed
		}
	case float64:
		return "@" + strconv.FormatInt(int64(value), 10)
	case int64:
		return "@" + strconv.FormatInt(value, 10)
	case json.Number:
		return "@" + value.String()
	}
	return "[@]"
}

func recallSegmentPlaceholder(kind string) string {
	switch kind {
	case "image":
		return "[图片]"
	case "record":
		return "[语音]"
	case "video":
		return "[视频]"
	case "face", "mface":
		return "[表情]"
	case "file":
		return "[文件]"
	case "forward":
		return "[合并转发]"
	case "reply":
		return "[引用]"
	case "":
		return "[未知]"
	default:
		return "[" + kind + "]"
	}
}

func recallSegmentTypes(segments []sdk.Segment) string {
	seen := make(map[string]struct{}, len(segments))
	types := make([]string, 0, len(segments))
	for _, segment := range segments {
		kind := strings.TrimSpace(segment.Type)
		if kind == "" {
			kind = "unknown"
		}
		if _, exists := seen[kind]; exists {
			continue
		}
		seen[kind] = struct{}{}
		types = append(types, kind)
	}
	if len(types) == 0 {
		return "（空）"
	}
	return strings.Join(types, "、")
}

func statusInt(status map[string]any, key string) int64 {
	if status == nil {
		return 0
	}
	switch value := status[key].(type) {
	case float64:
		return int64(value)
	case int64:
		return value
	case int:
		return int64(value)
	case string:
		parsed, _ := strconv.ParseInt(value, 10, 64)
		return parsed
	default:
		return 0
	}
}

func (p *assistantPlugin) nowUnix() int64 {
	return p.now().Unix()
}
