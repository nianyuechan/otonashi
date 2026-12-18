package plugin

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync/atomic"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// slowStageThreshold is the per-stage elapsed time that earns a warning. A
// timed-out event otherwise reports only its total cost, never the stage that
// spent it, so attribution requires per-stage timing.
const slowStageThreshold = 2 * time.Second

var eventDispatchSequence atomic.Uint64

type eventPlugin struct {
	plugin *registeredPlugin
	run    *pluginRun
	config sdk.ConfigView
}

// HandleEvent runs sessions, accepts, then ordinary rules. Each invocation is
// admitted against its plugin generation, so unloading also invalidates event
// snapshots captured before the unload began.
func (m *Manager) HandleEvent(ctx context.Context, evt *event.Event) error {
	if evt == nil {
		return nil
	}
	dispatchID := eventDispatchSequence.Add(1)
	m.mu.RLock()
	run := m.run
	if run == nil || !run.ready || run.stopping || run.ctx.Err() != nil {
		m.mu.RUnlock()
		return nil
	}
	run.wg.Add(1)
	plugins := make([]eventPlugin, 0, len(m.plugins))
	for _, p := range m.plugins {
		if p.run != nil && p.run.ready && !p.run.stopping && descriptorMatches(p.descriptor, evt) {
			plugins = append(plugins, eventPlugin{plugin: p, run: p.run})
		}
	}
	m.mu.RUnlock()
	defer run.wg.Done()
	ctx, cancel := context.WithCancel(ctx)
	stopCancel := context.AfterFunc(run.ctx, cancel)
	defer stopCancel()
	defer cancel()
	if !m.policy.allowsEvent(evt) {
		return nil
	}
	permissions := m.policy.permissions(evt)
	settings := m.configs.Snapshot()
	// ADR 0032: filter before session consumption, permission replies and cooldowns.
	var disabled map[string]bool
	active := plugins[:0]
	for _, p := range plugins {
		id := p.plugin.descriptor.ID
		p.config = settings.View(id, evt.SelfID, evt.GroupID)
		if raw, ok := p.config.Get("enabled"); ok && string(raw) == "false" {
			if disabled == nil {
				disabled = make(map[string]bool)
			}
			disabled[id] = true
			continue
		}
		active = append(active, p)
	}
	plugins = active
	var firstErr error
	record := func(p eventPlugin, stage string, err error) {
		if err == nil || p.run.ctx.Err() != nil {
			return
		}
		m.logger.Error("plugin handler failed", "plugin", p.plugin.descriptor.ID, "stage", stage, "error", err)
		if firstErr == nil {
			firstErr = fmt.Errorf("plugin %q %s: %w", p.plugin.descriptor.ID, stage, err)
		}
	}
	skipped := make(map[*pluginRun]bool)
	if evt.PostType == "message" {
		for _, p := range plugins {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			m.withPlugin(ctx, run, p, evt, permissions, disabled, dispatchID, func(ctx context.Context, c *sdk.Context) {
				session := c.Session.(scopedSession)
				if continuation := p.run.sessions.take(session.key); continuation != nil {
					started := time.Now()
					result, err := callHandler(m.logger, p.plugin.descriptor.ID, "session", continuation, ctx, c)
					m.observeStage(evt, p.plugin.descriptor.ID, "session", started)
					record(p, "session", err)
					m.recordTrigger(evt, p.plugin.descriptor.ID, p.plugin.descriptor.ID+".session", err, result == sdk.Stop)
					skipped[p.run] = err == nil && result == sdk.Stop
				}
			})
		}
	}
	for _, p := range plugins {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if skipped[p.run] || p.plugin.accept == nil {
			continue
		}
		decision := sdk.AcceptNextPlugin
		m.withPlugin(ctx, run, p, evt, permissions, disabled, dispatchID, func(ctx context.Context, c *sdk.Context) {
			started := time.Now()
			result, err := callAccept(m.logger, p.plugin.descriptor.ID, p.plugin.accept, ctx, c)
			m.observeStage(evt, p.plugin.descriptor.ID, "accept", started)
			record(p, "accept", err)
			if err == nil && ctx.Err() == nil {
				decision = result
			}
			// Only a claimed AcceptReturn is a user-visible trigger; skip,
			// break and config-silent paths must not inflate the counters.
			m.recordTrigger(evt, p.plugin.descriptor.ID, p.plugin.descriptor.ID+".accept", err,
				err == nil && ctx.Err() == nil && result == sdk.AcceptReturn)
		})
		if decision == sdk.AcceptReturn {
			return firstErr
		}
		if decision == sdk.AcceptBreak {
			break
		}
	}
	for _, p := range plugins {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if skipped[p.run] {
			continue
		}
		denied := false
		m.withPlugin(ctx, run, p, evt, permissions, disabled, dispatchID, func(ctx context.Context, c *sdk.Context) {
			for _, rule := range p.plugin.rules {
				if ctx.Err() != nil {
					return
				}
				if !matchesEvent(rule.rule.Event, evt) || !matchesPattern(rule.pattern, c.Event) {
					continue
				}
				if text := permissionDenial(rule.rule.Permission, evt, permissions); text != "" {
					denied = true
					_, err := c.Reply(ctx, sdk.Text(text))
					record(p, "permission reply", err)
					m.recordDenied(evt, p.plugin.descriptor.ID, rule.rule.ID, err)
					return
				}
				cooldown := rule.rule.Cooldown
				if cooldown <= 0 {
					cooldown = m.policy.cooldown
				}
				if cooldown > 0 && !m.takeCooldown(p.plugin.descriptor.ID, rule.rule.ID, evt, cooldown) {
					m.recordOutcome(evt, p.plugin.descriptor.ID, rule.rule.ID, TriggerOutcomeCooldown)
					continue
				}
				started := time.Now()
				result, err := callHandler(m.logger, p.plugin.descriptor.ID, "rule "+rule.rule.ID, rule.handle, ctx, c)
				m.observeStage(evt, p.plugin.descriptor.ID, "rule "+rule.rule.ID, started)
				record(p, "rule "+rule.rule.ID, err)
				m.recordTrigger(evt, p.plugin.descriptor.ID, rule.rule.ID, err, result == sdk.Stop)
				if result == sdk.Stop {
					return
				}
			}
		})
		// The legacy permission check replies once and terminates the event.
		if denied {
			return firstErr
		}
	}
	return firstErr
}

func (m *Manager) withPlugin(ctx context.Context, run *managerRun, p eventPlugin, evt *event.Event, permissions sdk.Permissions, disabled map[string]bool, dispatchID uint64, fn func(context.Context, *sdk.Context)) {
	m.mu.RLock()
	pr := p.run
	if m.run != run || run.stopping || p.plugin.run != pr || !pr.ready || pr.stopping || pr.ctx.Err() != nil {
		m.mu.RUnlock()
		return
	}
	pr.beginExecution()
	m.mu.RUnlock()
	defer pr.endExecution()
	ctx, cancel := context.WithCancel(ctx)
	stopCancel := context.AfterFunc(pr.ctx, cancel)
	defer stopCancel()
	defer cancel()
	if pr.ctx.Err() != nil {
		cancel()
	}
	if ctx.Err() != nil {
		return
	}
	publicEvent := toSDKEvent(evt)
	runtime := runtimeContext(evt)
	runtime.DispatchID = dispatchID
	// The event computes permissions once and every plugin shares them. The
	// master slice inside is not shareable: clone it per plugin so an in-place
	// edit cannot leak into other plugins or later rules (ADR 0029).
	pluginPermissions := permissions
	pluginPermissions.Masters = make([]int64, len(permissions.Masters))
	copy(pluginPermissions.Masters, permissions.Masters)
	pluginCtx := &sdk.Context{
		Event: publicEvent, Runtime: runtime, Permissions: pluginPermissions,
		Sender: m.senderFor(pr, p.plugin, evt.SelfID), Commands: commandArbiter{manager: m, pluginID: p.plugin.descriptor.ID, disabled: disabled},
		Query:   m.querierFor(pr, p.plugin, evt.SelfID),
		Render:  m.rendererFor(pr, p.plugin),
		Webpage: m.webpageFor(pr, p.plugin),
		Session: pr.sessions.scope(p.plugin.descriptor.ID, publicEvent),
		Config:  p.config,
	}
	if declaresStorage(p.plugin.descriptor.Capabilities) {
		pluginCtx.Store = m.storeFor(p.plugin.descriptor.ID, pr)
	}
	fn(ctx, pluginCtx)
}

// observeStage logs one handler stage that ran unusually long. Only ids and
// timings are recorded: message bodies, tokens and peer addresses stay out.
func (m *Manager) observeStage(evt *event.Event, pluginID, stage string, started time.Time) {
	elapsed := time.Since(started)
	if elapsed < slowStageThreshold {
		return
	}
	postType := ""
	if evt != nil {
		postType = evt.PostType
	}
	m.logger.Warn("slow plugin stage",
		"plugin", pluginID,
		"stage", stage,
		"elapsed_ms", elapsed.Milliseconds(),
		"post_type", postType,
	)
}

// recordTrigger classifies one handler outcome: an error is a failure, and only
// an explicit Stop is a user-visible trigger. sdk.Next and unclaimed Accept
// decisions stay uncounted so hit-chain noise never inflates rankings.
func (m *Manager) recordTrigger(evt *event.Event, pluginID, ruleID string, err error, stopped bool) {
	if m.triggerStats == nil {
		return
	}
	switch {
	case err != nil:
		m.recordOutcome(evt, pluginID, ruleID, TriggerOutcomeFailed)
	case stopped:
		m.recordOutcome(evt, pluginID, ruleID, TriggerOutcomeTriggered)
	}
}

// recordDenied counts a permission rejection and, separately, the failure of the
// denial notice itself when that reply could not be delivered.
func (m *Manager) recordDenied(evt *event.Event, pluginID, ruleID string, replyErr error) {
	if m.triggerStats == nil {
		return
	}
	m.recordOutcome(evt, pluginID, ruleID, TriggerOutcomeDenied)
	if replyErr != nil {
		m.recordOutcome(evt, pluginID, ruleID, TriggerOutcomeFailed)
	}
}

func (m *Manager) recordOutcome(evt *event.Event, pluginID, ruleID string, outcome TriggerOutcome) {
	if m.triggerStats == nil || evt == nil {
		return
	}
	m.triggerStats.Record(evt.SelfID, evt.GroupID, pluginID, ruleID, outcome)
}

func descriptorMatches(d sdk.Descriptor, evt *event.Event) bool {
	if len(d.Events) == 0 {
		return true
	}
	for _, kind := range d.Events {
		if matchesEvent(kind, evt) {
			return true
		}
	}
	return false
}

func callHandler(logger *slog.Logger, pluginID, stage string, fn sdk.HandlerFunc, ctx context.Context, c *sdk.Context) (result sdk.Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			logger.Error("plugin handler panicked", "plugin", pluginID, "stage", stage, "panic", r, "stack", string(debug.Stack()))
			err = fmt.Errorf("plugin handler panicked")
		}
	}()
	return fn(ctx, c)
}

func callAccept(logger *slog.Logger, pluginID string, fn sdk.AcceptFunc, ctx context.Context, c *sdk.Context) (result sdk.AcceptDecision, err error) {
	defer func() {
		if r := recover(); r != nil {
			logger.Error("plugin accept panicked", "plugin", pluginID, "stage", "accept", "panic", r, "stack", string(debug.Stack()))
			err = fmt.Errorf("plugin accept panicked")
		}
	}()
	result, err = fn(ctx, c)
	if err == nil && result > sdk.AcceptReturn {
		err = fmt.Errorf("invalid accept decision")
	}
	return result, err
}
