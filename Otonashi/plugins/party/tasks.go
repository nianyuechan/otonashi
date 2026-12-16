package party

import (
	"context"
	"errors"
	"log/slog"
	"sort"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// slogWarn emits only sanitized classification fields: message, plugin id,
// stage and game kind. Account, group, user or raw error text never appear.
func slogWarn(msg, stage, kind string) {
	slog.Warn(msg, "plugin", PluginID, "stage", stage, "kind", kind)
}

// tickTimers is the single bounded background task that advances expired
// guess and trivia turns. It never spawns goroutines; at most timerBatch
// due entries are examined per tick under the shared timerBudget. Each expiry
// derives its own state budget and an independent notification budget from
// the parent plugin context (never from the shared tick budget).
func (p *plugin) tickTimers(ctx context.Context, t *sdk.TaskContext) error {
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
	defer cancel()
	_, items, err := loadTimers(budgetCtx, t.Store)
	if err != nil {
		if errors.Is(err, errTimerIndexInvalid) {
			// Drop a corrupted index so the next registration starts clean.
			_ = t.Store.Delete(budgetCtx, timerIndexKey)
		}
		p.warn("timers-load", "timers", err)
		return nil
	}
	if len(items) == 0 {
		return nil
	}
	nowUnix := p.localNow().Unix()
	due := make([]timerItem, 0, len(items))
	for _, item := range items {
		if item.Deadline <= nowUnix {
			due = append(due, item)
		}
	}
	if len(due) == 0 {
		return nil
	}
	sort.SliceStable(due, func(i, j int) bool {
		if due[i].Deadline != due[j].Deadline {
			return due[i].Deadline < due[j].Deadline
		}
		if due[i].Key != due[j].Key {
			return due[i].Key < due[j].Key
		}
		return due[i].Kind < due[j].Kind
	})
	processed := 0
	for _, item := range due {
		if processed >= timerBatch || budgetCtx.Err() != nil {
			break
		}
		processed++
		switch item.Kind {
		case "guess":
			if !gameEnabled(cfg, "guess") {
				removeCtx, cancelRemove := context.WithTimeout(ctx, timerBudget)
				_ = removeTimerIfEpoch(removeCtx, t.Store, item.Kind, item.Key, item.Epoch)
				cancelRemove()
				continue
			}
			itemCtx, cancelItem := context.WithTimeout(ctx, p.itemBudgetLimit())
			p.expireGuess(itemCtx, t, item, cfg)
			cancelItem()
		case "trivia":
			if !gameEnabled(cfg, "trivia") {
				removeCtx, cancelRemove := context.WithTimeout(ctx, timerBudget)
				_ = removeTimerIfEpoch(removeCtx, t.Store, item.Kind, item.Key, item.Epoch)
				cancelRemove()
				continue
			}
			itemCtx, cancelItem := context.WithTimeout(ctx, p.itemBudgetLimit())
			p.expireTrivia(itemCtx, t, item, cfg)
			cancelItem()
		default:
			removeCtx, cancelRemove := context.WithTimeout(ctx, timerBudget)
			_ = removeTimerIfEpoch(removeCtx, t.Store, item.Kind, item.Key, item.Epoch)
			cancelRemove()
		}
	}
	return nil
}
