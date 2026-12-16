package yenai

// recall_quoted.go implements the graded quoted "撤回" command. Masters never
// reach it: builtin.system.recall (priority 20) already deletes the quoted
// message and the command itself for them, so the first guard here returns
// sdk.Next. Because builtin.system.recall declares the same text, the rule is
// registered through a thin wrapper that skips command arbitration; going
// through claim() would make yenai yield unconditionally.
//
// Safety order for everyone else:
//  1. the feature switch (quoted_recall) and the master exclusion;
//  2. a positive reply target, otherwise silence;
//  3. a real get_msg record proving sender and chat scope, otherwise silence
//     (no Querier, unknown id, cross-group id and private/group mismatch all
//     stay silent instead of reporting an error);
//  4. role grading: private chat may only recall the bot's own message, group
//     admins/owners may recall anyone's, ordinary members only the bot's;
//  5. recall the target, then best-effort delete the command message in groups
//     only. A failure replies a fixed sentence and never echoes the protocol
//     error or the recalled content.

import (
	"context"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	quotedRecallRuleID        = "yenai.recall.quoted"
	quotedRecallFailedGroup   = "撤回失败：需要群管理员权限，或消息已超出可撤回时限。"
	quotedRecallFailedPrivate = "撤回失败：仅支持撤回两分钟内机器人发送的消息。"
)

// quotedRecallWrapper keeps only the minimum event and account gate. It does
// not call commandAllowed: builtin.system.recall owns the same text on purpose,
// and yielding there would make the graded rule unreachable.
func (p *assistantPlugin) quotedRecallWrapper(next sdk.HandlerFunc) sdk.HandlerFunc {
	return func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
		if c == nil || c.Event == nil || accountID(c) <= 0 || c.Event.PostType != "message" {
			return sdk.Next, nil
		}
		return next(ctx, c)
	}
}

func (p *assistantPlugin) handleQuotedRecall(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	// builtin.system.recall is the master path. Never duplicate its deletion.
	if c.Permissions.IsMaster {
		return sdk.Next, nil
	}
	cfg := loadAssistantConfig(c.Config)
	if !cfg.Enabled || !cfg.QuotedRecall {
		return sdk.Next, nil
	}
	targetID, ok := sdk.ReplyTargetID(c.Event)
	if !ok {
		return sdk.Next, nil
	}
	record, ok := quotedRecallTarget(ctx, c, targetID)
	if !ok {
		return sdk.Next, nil
	}
	if !quotedRecallAllowed(c, cfg, record.UserID == accountID(c)) {
		return sdk.Next, nil
	}
	if err := c.Recall(ctx, targetID); err != nil {
		reply := quotedRecallFailedPrivate
		if c.Event.MessageType == "group" {
			reply = quotedRecallFailedGroup
		}
		return replyText(ctx, c, reply)
	}
	// Group chats only: the sender's command message is deleted on a best-effort
	// basis. A second failure must not hide the successful target recall, and a
	// private chat cannot delete the peer's command message at all.
	if c.Event.MessageType == "group" && c.Event.GroupID > 0 && c.Event.MessageID > 0 {
		_ = c.Recall(ctx, c.Event.MessageID)
	}
	return sdk.Stop, nil
}

// quotedRecallTarget loads the quoted message and proves it belongs to the
// current chat. Every uncertainty returns false so the caller stays silent.
func quotedRecallTarget(ctx context.Context, c *sdk.Context, targetID int64) (sdk.MessageRecord, bool) {
	if c.Query == nil || targetID <= 0 {
		return sdk.MessageRecord{}, false
	}
	record, err := c.Query.GetMessage(ctx, targetID)
	if err != nil || record.UserID <= 0 {
		return sdk.MessageRecord{}, false
	}
	switch c.Event.MessageType {
	case "group":
		if c.Event.GroupID <= 0 {
			return sdk.MessageRecord{}, false
		}
		if record.MessageType != "" && record.MessageType != "group" {
			return sdk.MessageRecord{}, false
		}
		// A protocol side that omits group_id (0) is accepted; a different
		// non-zero group is a cross-chat id and must be rejected.
		if record.GroupID != 0 && record.GroupID != c.Event.GroupID {
			return sdk.MessageRecord{}, false
		}
	case "private":
		if record.MessageType != "" && record.MessageType != "private" {
			return sdk.MessageRecord{}, false
		}
		if record.GroupID != 0 {
			return sdk.MessageRecord{}, false
		}
	default:
		return sdk.MessageRecord{}, false
	}
	return record, true
}

// quotedRecallAllowed applies the upstream grading: private chat only recalls
// the bot's own message; group admins/owners recall anyone's; ordinary members
// recall the bot's message only while quoted_recall_member_bot is on.
func quotedRecallAllowed(c *sdk.Context, cfg assistantConfig, botMessage bool) bool {
	if c.Event.MessageType == "private" {
		return botMessage && cfg.QuotedRecallMemberBot
	}
	if botMessage {
		return cfg.QuotedRecallMemberBot || c.Permissions.IsAdmin || c.Permissions.IsOwner
	}
	return c.Permissions.IsAdmin || c.Permissions.IsOwner
}
