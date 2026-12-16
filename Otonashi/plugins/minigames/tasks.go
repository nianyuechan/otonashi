package minigames

import (
	"context"
	"errors"
	"log/slog"
	"sort"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// slogWarn emits only sanitized classification fields: message, plugin id,
// stage and game kind. Account, group, user or raw error text never appear.
func slogWarn(msg, stage, kind string) {
	slog.Warn(msg, "plugin", PluginID, "stage", stage, "kind", kind)
}

func (p plugin) removeTimerShort(ctx context.Context, t *sdk.TaskContext, item timerItem) {
	removeCtx, cancel := context.WithTimeout(ctx, timerBudget)
	defer cancel()
	_ = removeTimerIfEpoch(removeCtx, t.Store, item)
}

func (p plugin) tickTimers(ctx context.Context, t *sdk.TaskContext) error {
	if t == nil || t.Store == nil {
		return nil
	}
	cfg := configFor(t.Config)
	if !cfg.Enabled {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	budgetCtx, cancel := context.WithTimeout(ctx, timerBudget)
	_, items, err := loadTimers(budgetCtx, t.Store)
	if err != nil {
		if errors.Is(err, errTimerIndexInvalid) {
			_ = t.Store.Delete(budgetCtx, timerIndexKey)
		}
		cancel()
		p.warn("timers-load", "seecolor", err)
		return nil
	}
	if len(items) == 0 {
		cancel()
		return nil
	}
	nowUnix := p.currentNow().Unix()
	// Self-heal raw-number hints for active seecolor games after a process
	// restart: the timer index already carries the deadline, so rebuild the
	// in-memory hint with an unknown total (0). This adds no KV keys and the
	// message path stays read-free; disabled games never get a hint rebuilt.
	if gameEnabled(cfg, "seecolor") {
		for _, item := range items {
			if timerKind(item.Kind) != "seecolor" || item.Deadline <= nowUnix {
				continue
			}
			if _, _, ok := p.seeColorHint(item.Account, item.Scope); ok {
				continue
			}
			p.activeSC.set(item.Account, item.Scope, item.Deadline, 0, nowUnix)
		}
	}
	due := make([]timerItem, 0, len(items))
	for _, item := range items {
		if item.Deadline <= nowUnix {
			due = append(due, item)
		}
	}
	if len(due) == 0 {
		cancel()
		return nil
	}
	sort.SliceStable(due, func(i, j int) bool {
		if due[i].Deadline != due[j].Deadline {
			return due[i].Deadline < due[j].Deadline
		}
		if due[i].Account != due[j].Account {
			return due[i].Account < due[j].Account
		}
		return due[i].Scope < due[j].Scope
	})
	processed := 0
	for _, item := range due {
		if processed >= timerBatch || budgetCtx.Err() != nil {
			break
		}
		processed++
		switch timerKind(item.Kind) {
		case "seecolor":
			if !gameEnabled(cfg, "seecolor") {
				p.forgetSeeColor(item.Account, item.Scope)
				p.removeTimerShort(ctx, t, item)
				continue
			}
			// Expire derives its own short state budget and bounded
			// notification sub-budgets from the per-item context.
			itemCtx, cancelItem := context.WithTimeout(ctx, p.itemTimeoutBudget())
			p.expireSeeColor(itemCtx, t, item, cfg)
			cancelItem()
		case "bj_table":
			if !gameEnabled(cfg, "blackjack") {
				p.removeTimerShort(ctx, t, item)
				continue
			}
			itemCtx, cancelItem := context.WithTimeout(ctx, p.itemTimeoutBudget())
			p.expireBlackjackTable(itemCtx, t, item, cfg)
			cancelItem()
		default:
			p.removeTimerShort(ctx, t, item)
		}
	}
	cancel()
	return nil
}

func (p plugin) expireSeeColor(ctx context.Context, t *sdk.TaskContext, item timerItem, cfg Config) {
	if t == nil || t.Store == nil || t.Sender == nil {
		return
	}
	key := scGameKey(item.Account, item.Scope)
	var finished seecolorGame
	var oldEpoch uint64
	var oldTimerUser int64
	finishedOK := false
	preserveHint := false
	stateCtx, cancelState := context.WithTimeout(ctx, timerBudget)
	reply, err := updateKV(stateCtx, t.Store, key, decodeSeeColorGame, seeColorTTL,
		func(raw []byte, game seecolorGame, exists bool) (*seecolorGame, string, error) {
			if !exists || game.State != "playing" {
				return nil, "stale", nil
			}
			if game.Epoch != item.Epoch {
				preserveHint = true
				return nil, "stale", nil
			}
			next := cloneSeeColorGame(game)
			next.State = "finished"
			next.Epoch++
			finished = next
			oldEpoch = game.Epoch
			oldTimerUser = game.OwnerID
			finishedOK = true
			return &next, "", nil
		})
	if err != nil {
		if errors.Is(err, errKVCorrupt) {
			p.forgetSeeColor(item.Account, item.Scope)
			_ = removeTimerIfEpoch(stateCtx, t.Store, item)
		}
		cancelState()
		p.warn("sc-timeout", "seecolor", err)
		return
	}
	if reply == "stale" || !finishedOK {
		if !preserveHint {
			p.forgetSeeColor(item.Account, item.Scope)
		}
		_ = removeTimerIfEpoch(stateCtx, t.Store, item)
		cancelState()
		return
	}
	p.forgetSeeColor(item.Account, item.Scope)
	_ = removeTimerIfEpoch(stateCtx, t.Store, timerItem{
		Account: item.Account, Scope: item.Scope, UserID: oldTimerUser, Epoch: oldEpoch,
	})
	cancelState()
	recordsCtx, cancelRecords := context.WithTimeout(ctx, timerBudget)
	p.updateSeeColorRecords(recordsCtx, t.Store, finished)
	cancelRecords()

	isGroup, targetID, ok := parseScope(item.Scope)
	if !ok {
		return
	}
	groupID := int64(0)
	userID := item.UserID
	messageType := "private"
	if isGroup {
		groupID = targetID
		messageType = "group"
	} else {
		userID = targetID
	}
	fallbackText := seeColorResultText(finished)
	sendText := func(sendCtx context.Context) error {
		_, sendErr := t.Sender.SendMessage(sendCtx, sdk.Outgoing{
			AccountID: item.Account, MessageType: messageType, UserID: userID, GroupID: groupID,
			Message: []sdk.Segment{sdk.Text(fallbackText)},
		})
		return sendErr
	}
	if cfg.UsePicture && t.Render != nil && cardTemplates != nil && cardTemplates["sc_board"] != nil {
		notifyCtx, cancelNotify := context.WithTimeout(ctx, scNotifyTimeout)
		background := p.backgroundFor(notifyCtx, item.Account, groupID, userID, t.Store)
		view := buildSeeColorResultView(finished)
		if segment, ok := p.buildCardSegment(notifyCtx, t.Render, "sc_board", view, background); ok {
			result, sendErr := t.Sender.SendMessage(notifyCtx, sdk.Outgoing{
				AccountID: item.Account, MessageType: messageType, UserID: userID, GroupID: groupID,
				Message: []sdk.Segment{segment},
			})
			if sendErr == nil {
				originCtx := &sdk.Context{
					Event:   &sdk.Event{SelfID: item.Account, MessageType: messageType, GroupID: groupID, UserID: userID},
					Runtime: sdk.RuntimeContext{AccountID: item.Account, GroupID: groupID, UserID: userID, MessageType: messageType},
					Store:   t.Store,
				}
				pluginkit.StoreCardOrigin(notifyCtx, originCtx, PluginID, result.MessageID, background.Original, background.OriginalMIME, background.URI != "")
				cancelNotify()
				return
			}
			p.warn("sc-timeout-notify", "seecolor", sendErr)
			cancelNotify()
			if ctx.Err() != nil {
				return
			}
		} else {
			cancelNotify()
			if ctx.Err() != nil {
				return
			}
		}
	} else if ctx.Err() != nil {
		return
	}
	textCtx, cancelText := context.WithTimeout(ctx, scNotifyTimeout)
	defer cancelText()
	if sendErr := sendText(textCtx); sendErr != nil {
		p.warn("sc-timeout-notify", "seecolor", sendErr)
	}
}
