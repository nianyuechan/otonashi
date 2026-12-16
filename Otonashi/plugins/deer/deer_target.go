package deer

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// deerTarget is a resolved authorization target. Name may be empty until a
// best-effort group lookup after the state change; the numeric id is always
// authoritative and never comes from a nickname.
type deerTarget struct {
	UserID int64
	Name   string
	Source string
}

// resolveCommandTarget applies the shared priority: explicit @, then the
// sender of a quoted message, then the numeric id at the end of the command.
// A present but invalid high-priority target refuses instead of falling back to
// a lower-priority one. Friend commands do not require the target to be a
// current group member: a grant is valid across groups and private chats.
func (p *deerPlugin) resolveCommandTarget(ctx context.Context, c *sdk.Context, tail string) (deerTarget, string) {
	return p.resolveTarget(ctx, c, tail, false)
}

// resolveHelpTarget uses the same priority but, in a group, requires the
// resolved member to belong to the current group. A failed membership check
// refuses the help instead of silently counting for an absent member.
func (p *deerPlugin) resolveHelpTarget(ctx context.Context, c *sdk.Context, tail string) (deerTarget, string) {
	return p.resolveTarget(ctx, c, tail, true)
}

func (p *deerPlugin) resolveTarget(ctx context.Context, c *sdk.Context, tail string, requireMember bool) (deerTarget, string) {
	evt := c.Event
	targets, err := deerAtTargets(evt)
	if err != nil {
		switch {
		case errors.Is(err, errDeerTargetAll):
			return deerTarget{}, "不能对全体成员使用，请 @ 一位成员。"
		default:
			return deerTarget{}, "无法识别被 @ 的成员。"
		}
	}
	if len(targets) > 1 {
		return deerTarget{}, "一次只能指定一位成员。"
	}
	var target deerTarget
	if len(targets) == 1 {
		target = deerTarget{UserID: targets[0], Source: "at"}
		if targets[0] == evt.UserID {
			target.Name = deerEventName(evt)
		}
	} else if deerHasReplySegment(evt) {
		var refusal string
		target, refusal = p.resolveReplyTarget(ctx, c)
		if refusal != "" {
			return deerTarget{}, refusal
		}
	} else {
		trimmed := strings.TrimSpace(tail)
		if trimmed == "" {
			return deerTarget{}, "无法获取鹿友信息，请在命令后写数字 ID、@对方或引用消息。"
		}
		userID, ok := deerParseTailUserID(trimmed)
		if !ok {
			return deerTarget{}, "鹿友 ID 必须是正整数。"
		}
		target = deerTarget{UserID: userID, Source: "tail"}
	}

	if requireMember && evt.GroupID > 0 && target.UserID != evt.UserID {
		member, refusal := p.resolveGroupMember(ctx, c, target.UserID)
		if refusal != "" {
			return deerTarget{}, refusal
		}
		target.Name = member.Name
	}
	return target, ""
}

func deerHasReplySegment(evt *sdk.Event) bool {
	if evt == nil {
		return false
	}
	for _, segment := range evt.Message {
		if segment.Type == "reply" {
			return true
		}
	}
	return false
}

func (p *deerPlugin) resolveReplyTarget(ctx context.Context, c *sdk.Context) (deerTarget, string) {
	messageID, ok := sdk.ReplyTargetMessageID(c.Event)
	if !ok {
		return deerTarget{}, "引用消息无效，无法确定鹿友。"
	}
	if c.Query == nil {
		return deerTarget{}, "引用消息查询暂时不可用，无法确定鹿友。"
	}
	record, err := c.Query.GetMessage(ctx, messageID)
	if err != nil {
		if errors.Is(err, sdk.ErrQueryUnavailable) {
			return deerTarget{}, "引用消息查询暂时不可用，无法确定鹿友。"
		}
		return deerTarget{}, "引用消息查询失败，无法确定鹿友。"
	}
	if record.MessageID != messageID {
		return deerTarget{}, "引用消息与请求的消息不一致，无法确定鹿友。"
	}
	userID := record.UserID
	senderID := record.Sender.UserID
	if userID > 0 && senderID > 0 && userID != senderID {
		return deerTarget{}, "引用消息的身份信息不一致。"
	}
	if userID <= 0 {
		userID = senderID
	}
	if userID <= 0 {
		return deerTarget{}, "引用消息缺少有效的发送者。"
	}
	if c.Event.GroupID > 0 {
		// A missing group_id means the backend did not disclose the original
		// message scope. It is not proof of a different group; 帮鹿 still
		// re-checks that the target is a member of the current group.
		if record.GroupID != 0 && record.GroupID != c.Event.GroupID {
			return deerTarget{}, "引用消息不属于本群，无法使用。"
		}
		if record.MessageType != "" && record.MessageType != "group" {
			return deerTarget{}, "引用消息类型与本群不一致，不属于本群，无法使用。"
		}
	} else {
		if record.GroupID != 0 {
			return deerTarget{}, "引用消息属于群聊，无法在私聊中使用。"
		}
		if record.MessageType != "" && record.MessageType != "private" {
			return deerTarget{}, "引用消息不是私聊消息，无法使用。"
		}
	}
	return deerTarget{UserID: userID, Name: deerSenderName(record.Sender, userID), Source: "reply"}, ""
}

func deerSenderName(sender sdk.SenderInfo, fallback int64) string {
	if card := strings.TrimSpace(sender.Card); card != "" {
		return card
	}
	if nickname := strings.TrimSpace(sender.Nickname); nickname != "" {
		return nickname
	}
	return strconv.FormatInt(fallback, 10)
}

// deerTargetDisplayName resolves a nickname only for presentation. A failed
// lookup falls back to the id and never turns a saved grant into a failure.
func (p *deerPlugin) deerTargetDisplayName(ctx context.Context, c *sdk.Context, target deerTarget) string {
	if target.Name != "" {
		return target.Name
	}
	if target.UserID == c.Event.UserID {
		return deerEventName(c.Event)
	}
	if c.Event.GroupID > 0 && c.Query != nil {
		if info, err := c.Query.GetGroupMemberInfo(ctx, c.Event.GroupID, target.UserID); err == nil &&
			info.GroupID == c.Event.GroupID && info.UserID == target.UserID && info.UserID > 0 {
			return deerMemberName(info, target.UserID)
		}
	}
	return strconv.FormatInt(target.UserID, 10)
}

func deerTargetLabel(name string, userID int64) string {
	if trimmed := strings.TrimSpace(name); trimmed != "" && trimmed != strconv.FormatInt(userID, 10) {
		return trimmed + "（ID " + strconv.FormatInt(userID, 10) + "）"
	}
	return "ID " + strconv.FormatInt(userID, 10)
}
