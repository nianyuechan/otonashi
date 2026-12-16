package yenai

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func messageText(event *sdk.Event) string {
	if event == nil {
		return ""
	}
	var b strings.Builder
	for _, segment := range event.Message {
		if segment.Type == "text" {
			if value, ok := segment.Data["text"].(string); ok {
				b.WriteString(value)
			}
		}
	}
	return strings.TrimSpace(b.String())
}

func commandAllowed(c *sdk.Context, text string) bool {
	if c == nil || c.Commands == nil {
		return true
	}
	// The three arbiter questions are deliberately conservative: ClaimsText /
	// ClaimsLiteral catch any other plugin (including a later slice), while
	// ClaimsHigherPriority keeps the fast path for the common earlier-owner
	// case. sdk.Stop is plugin-local, so yielding here is the only way to avoid
	// a second reply.
	return !(c.Commands.ClaimsText(text) ||
		c.Commands.ClaimsLiteral(text) ||
		c.Commands.ClaimsHigherPriority(text))
}

// isMaster reports whether the speaker is one of the bot's configured masters.
// It must stay strict: sdk.Permissions.IsOwner only means "owner of the current
// QQ group", so treating it as a master would let any group owner manage the
// global allowlist, send messages to other chats and bypass the NSFW gate
// (ADR 0026 §5).
func isMaster(c *sdk.Context) bool {
	return c != nil && c.Permissions.IsMaster
}

func accountID(c *sdk.Context) int64 {
	if c == nil {
		return 0
	}
	if c.Runtime.AccountID > 0 {
		return c.Runtime.AccountID
	}
	if c.Event != nil {
		return c.Event.SelfID
	}
	return 0
}

func validID(id int64) bool { return id > 0 }

func replyText(ctx context.Context, c *sdk.Context, value string) (sdk.Result, error) {
	if c == nil {
		return sdk.Stop, errors.New("yenai: nil context")
	}
	_, err := c.Reply(ctx, sdk.Text(value))
	return sdk.Stop, err
}

func sendTo(ctx context.Context, c *sdk.Context, targetType string, targetID int64, segments ...sdk.Segment) (sdk.SendResult, error) {
	if c == nil || c.Sender == nil {
		return sdk.SendResult{}, errors.New("yenai: message sender unavailable")
	}
	if !validID(targetID) {
		return sdk.SendResult{}, errors.New("yenai: invalid target id")
	}
	out := sdk.Outgoing{
		MessageType: targetType,
		Message:     segments,
		AccountID:   accountID(c),
	}
	switch targetType {
	case "group":
		out.GroupID = targetID
	case "private":
		out.UserID = targetID
	default:
		return sdk.SendResult{}, fmt.Errorf("yenai: unsupported target type %q", targetType)
	}
	return c.Sender.SendMessage(ctx, out)
}

func notifyTarget(c *sdk.Context, cfg assistantConfig) (string, int64) {
	if cfg.NotifyGroup > 0 {
		return "group", cfg.NotifyGroup
	}
	if c != nil && c.Event != nil {
		if c.Event.GroupID > 0 {
			return "group", c.Event.GroupID
		}
		if c.Event.UserID > 0 {
			return "private", c.Event.UserID
		}
	}
	return "", 0
}

// announce sends one notification text. sent reports whether a message really
// left through the sender: the dispatcher counts sdk.Stop as "this rule
// triggered", so callers must not stop on a no-op (notifications disabled,
// no valid target) or on a failed attempt.
func announce(ctx context.Context, c *sdk.Context, cfg assistantConfig, value string) (bool, error) {
	if c == nil || !cfg.NotifyEnabled {
		return false, nil
	}
	targetType, targetID := notifyTarget(c, cfg)
	if targetType == "" || !validID(targetID) {
		return false, nil
	}
	if _, err := sendTo(ctx, c, targetType, targetID, sdk.Text(value)); err != nil {
		return false, err
	}
	return true, nil
}

func formatIntList(values []int64) string {
	if len(values) == 0 {
		return "（空）"
	}
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, strconv.FormatInt(value, 10))
	}
	return strings.Join(parts, "、")
}

func truncateRunes(value string, limit int) string {
	value = strings.TrimSpace(value)
	if limit <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}

func parsePositiveInt(value string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

func (p *assistantPlugin) formatUnix(value int64) string {
	if value <= 0 {
		return "未知时间"
	}
	return time.Unix(value, 0).In(p.location()).Format("2006-01-02 15:04:05")
}
