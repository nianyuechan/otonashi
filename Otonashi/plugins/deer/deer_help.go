package deer

import (
	"context"
	"errors"
	"fmt"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// handleHelp implements 帮鹿. The target's stored authorization is checked
// under the target owner's friend lock; the month key lock is only acquired
// after that, so every two-lock path uses the same friend-lock-first order.
func (p *deerPlugin) handleHelp(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !p.ready(c) {
		return sdk.Next, nil
	}
	if c.Store == nil {
		return p.replyText(ctx, c, deerUnavailableText)
	}
	tail, ok := deerCommandTail(deerEventText(c.Event), "帮", "")
	if !ok {
		return p.replyText(ctx, c, "无法识别帮鹿命令。")
	}
	target, refusal := p.resolveHelpTarget(ctx, c, tail)
	if refusal != "" {
		return p.replyText(ctx, c, refusal)
	}
	now := p.snapshotNow()
	result, err := p.helpLocked(ctx, c, target.UserID, now)
	if err != nil {
		return p.replyText(ctx, c, deerHelpErrorText(err))
	}

	// The state change is already durable; a nickname lookup and rendering
	// happen outside both locks and cannot turn it back into a failure.
	name := p.deerTargetDisplayName(ctx, c, target)
	display, _ := deerDisplayName(name)
	status := fmt.Sprintf("帮助成功：已帮 %s 记上%s鹿", deerTargetLabel(display, target.UserID), result.Status)
	return p.replyHelpCalendar(ctx, c, result, target.UserID, name, status)
}

// helpLocked holds the target owner's authorization key from the authorization
// read through the month write. A concurrent 绝交 therefore either finishes
// before this lock (and the help is refused) or waits until the help has
// already checked and saved the grant. Only single-process ordering is claimed.
func (p *deerPlugin) helpLocked(ctx context.Context, c *sdk.Context, targetID int64, now deerNow) (deerMutationResult, error) {
	key := deerFriendsKey(c.Runtime.AccountID, targetID)
	unlock := p.locks.lock(key)
	defer unlock()

	record, _, found, err := deerLoadFriends(ctx, c.Store, key, targetID)
	if err != nil {
		return deerMutationResult{}, err
	}
	if !found || !deerFriendTrusted(record, c.Event.UserID) {
		return deerMutationResult{}, errDeerHelpUnauthorized
	}
	return p.mutateHelpLocked(ctx, c, targetID, now)
}

func (p *deerPlugin) replyHelpCalendar(ctx context.Context, c *sdk.Context, result deerMutationResult, targetID int64, name, status string) (sdk.Result, error) {
	view, err := deerViewOf(result.Record, targetID, name, result.Today)
	if err != nil {
		// The write happened before the view was built. Preserve that fact even
		// when the calendar cannot be produced.
		return p.replyText(ctx, c, fmt.Sprintf("%s\n帮助已成功保存，但目标月历暂时无法展示。", status))
	}
	return p.replyCalendar(ctx, c, view, status)
}

func deerHelpErrorText(err error) string {
	switch {
	case errors.Is(err, errDeerHelpUnauthorized):
		return "对方还没有授权你帮鹿。授权方向是“对方添加你为鹿友”，不是“你添加对方”；本次操作未记录。"
	case errors.Is(err, errDeerFriendsCorrupt):
		return "鹿友记录损坏，无法确认授权，本次操作已忽略。"
	case errors.Is(err, errDeerFriendsStore):
		return "鹿友记录暂时不可用，无法确认授权，请稍后重试。"
	case errors.Is(err, errDeerCorrupt):
		return "目标本月记录损坏，已停止写入以免覆盖其他成员的数据。"
	case errors.Is(err, errDeerStore):
		return "目标本月记录暂时不可用，请稍后重试。"
	case errors.Is(err, errDeerDayOverflow):
		return deerDayOverflowText
	case errors.Is(err, errDeerOverflow):
		return deerMonthOverflowText
	default:
		return deerUnavailableText
	}
}
