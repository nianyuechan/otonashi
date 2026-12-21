package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/adapter/onebotv11"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/observability"
	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/system"
)

func (a *App) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// 只读状态端点先于协议流量启动：即使插件启动失败或 OneBot 连不上，
	// /healthz 仍能回答进程存活。关闭时在返回前停止监听。
	statusServer, err := observability.StartStatus(a.statusAddr, a.statusSnapshot)
	if err != nil {
		return fmt.Errorf("start status server: %w", err)
	}
	if statusServer != nil {
		a.setStatusServer(statusServer)
		defer func() {
			a.setStatusServer(nil)
			statusServer.Stop()
		}()
	}

	// Start plugins before the control plane: enable/disable calls require a
	// running manager, and a half-started plugin set must not look editable.
	// The control plane still starts before protocol traffic.
	if err := a.safeRun(func() error { return a.plugins.Start(runCtx) }); err != nil {
		return err
	}
	if err := a.startControlServer(); err != nil {
		return fmt.Errorf("start control plane: %w", err)
	}
	controlStopped := false
	defer func() {
		// Panic/early-return fallback only; the normal path below records the
		// close error in runErr instead of swallowing it here.
		if !controlStopped {
			_ = a.stopControlServer()
		}
	}()
	stopTriggerFlush := a.startTriggerStatsFlush(runCtx, a.triggerFlushInterval)
	if a.renderSupervisor != nil {
		a.renderSupervisor.Start(runCtx)
	}
	var runErr error
	if a.setupMode {
		// Setup mode skips the OneBot loops entirely: the control plane is up
		// and the process waits here until shutdown.
		<-runCtx.Done()
	} else {
		runErr = a.safeRun(func() error { return a.accounts.Run(runCtx) })
	}
	// OneBot.Run returns only after the adapter stops accepting events (its
	// context ended). The dependency order below is strict: drain the dispatcher
	// before touching plugin lifecycle, then stop/unload plugins before Close
	// releases Render and Storage. A timed-out phase must not consume the next
	// phase's budget, or a slow handler would let Close race a live plugin.
	cancel()
	controlStopped = true
	if closeErr := a.stopControlServer(); closeErr != nil {
		runErr = errors.Join(runErr, fmt.Errorf("stop control plane: %w", closeErr))
	}
	stopTriggerFlush()
	drainCtx, drainCancel := context.WithTimeout(context.Background(), pluginmanager.DefaultShutdownTimeout)
	drainErr := a.safeRun(func() error { return a.dispatcher.WaitContext(drainCtx) })
	drainCancel()
	stopCtx, stopCancel := context.WithTimeout(context.Background(), pluginmanager.DefaultShutdownTimeout)
	stopErr := a.safeRun(func() error { return a.plugins.Stop(stopCtx) })
	stopCancel()
	// Final statistics flush: both barriers drained, so no handler can add more
	// counts, and the store is still open. Storage is closed later by Close, so
	// this is the last point where the increments can be merged safely.
	var flushErr error
	if drainErr == nil && stopErr == nil {
		flushErr = a.safeRun(func() error { return a.flushTriggerStats(context.Background()) })
		if flushErr != nil {
			a.logger.Warn("trigger stats final flush failed", "error", flushErr)
		}
	}
	return errors.Join(runErr, drainErr, stopErr, flushErr)
}

func (a *App) setStatusServer(server *observability.StatusServer) {
	a.statusMu.Lock()
	defer a.statusMu.Unlock()
	a.status = server
}

// StatusAddr returns the bound address of the read-only status endpoint, or an
// empty string when the endpoint is disabled or Run has already returned.
func (a *App) StatusAddr() string {
	a.statusMu.Lock()
	defer a.statusMu.Unlock()
	return a.status.Addr()
}

// statusSnapshot collects the read-only counters exposed by /status. Only
// booleans, counters, and plugin ids leave this method: no token, URL, storage
// path, or message content.
func (a *App) statusSnapshot() observability.StatusSnapshot {
	var onebotStats onebotv11.Stats
	if a.accounts != nil {
		onebotStats = a.accounts.Stats()
	} else if a.onebot != nil {
		onebotStats = a.onebot.Stats()
	}
	renderStats := a.renderer.Stats()
	ids := a.plugins.RunningPluginIDs()
	cooldownStats := a.plugins.CooldownStats()
	triggerSummary := a.triggerStats.Status()
	if triggerSummary.Plugins == nil {
		triggerSummary.Plugins = map[string]uint64{}
	}
	return observability.StatusSnapshot{
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339Nano),
		UptimeSeconds: time.Since(a.startedAt).Seconds(),
		OneBot: observability.OneBotStatus{
			Connected:            onebotStats.Connected,
			ConnectTotal:         onebotStats.ConnectTotal,
			DisconnectTotal:      onebotStats.DisconnectTotal,
			MalformedEventsTotal: onebotStats.MalformedEventsTotal,
		},
		Dispatcher: observability.DispatcherStatus{
			DeliveredTotal: a.dispatcher.DeliveredCount(),
			DroppedTotal:   a.dispatcher.DroppedCount(),
			QueueDepth:     a.dispatcher.QueueDepth(),
			MessagesTotal:  a.dispatcher.MessagesCount(),
		},
		Render: observability.RenderStatus{
			RequestsTotal:  renderStats.RequestsTotal,
			FailuresTotal:  renderStats.FailuresTotal,
			FallbacksTotal: renderStats.FallbacksTotal,
		},
		Plugins: observability.PluginStatus{
			Running:           len(ids),
			IDs:               ids,
			CooldownEntries:   cooldownStats.ActiveEntries,
			CooldownEvictions: cooldownStats.Evictions,
		},
		TriggerStats: observability.TriggerStatsStatus{
			TriggeredTotal: triggerSummary.Triggered,
			FailedTotal:    triggerSummary.Failed,
			DeniedTotal:    triggerSummary.Denied,
			CooldownTotal:  triggerSummary.Cooldown,
			Plugins:        triggerSummary.Plugins,
		},
	}
}

// systemStatus adapts the read-only status snapshot to the system plugin's
// provider. It performs no IO: every field is an in-process counter already
// maintained by the adapter, dispatcher, and plugin manager.
func (a *App) systemStatus() system.RuntimeStatus {
	snapshot := a.statusSnapshot()
	summary := system.AccountStatusSummary{}
	if a.accounts != nil {
		statuses := a.accounts.AccountStatuses()
		summary.Total = len(statuses)
		summary.Items = make([]system.AccountStatus, 0, len(statuses))
		for _, account := range statuses {
			if account.Online {
				summary.Online++
			}
			summary.Items = append(summary.Items, system.AccountStatus{
				AccountID: account.AccountID, Online: account.Online,
			})
		}
	}
	return system.RuntimeStatus{
		UptimeSeconds: snapshot.UptimeSeconds,
		OneBot: system.OneBotStatus{
			Connected:       snapshot.OneBot.Connected,
			ConnectTotal:    snapshot.OneBot.ConnectTotal,
			DisconnectTotal: snapshot.OneBot.DisconnectTotal,
		},
		Dispatcher: system.DispatcherStatus{
			DeliveredTotal: snapshot.Dispatcher.DeliveredTotal,
			DroppedTotal:   snapshot.Dispatcher.DroppedTotal,
			QueueDepth:     snapshot.Dispatcher.QueueDepth,
		},
		RunningPlugins: snapshot.Plugins.Running,
		Accounts:       summary,
	}
}

// Close releases shared dependencies after Run has returned. It is idempotent
// and repeats the quiescence barriers when a caller invokes it earlier: first
// the dispatcher drains queued events, then the plugin manager drains handlers,
// tasks and Stop hooks, and only then are Render and Storage closed. If a
// barrier misses its deadline, shared dependencies are left open rather than
// closed under an execution that is still using them.
func (a *App) Close() error {
	a.closeOnce.Do(func() {
		// Stop the control plane first: it is the only component that can start
		// new plugin/config work from outside the event chain. Marking it closed
		// also makes a late startControlServer close its fresh listener instead of
		// leaving an orphan port behind. Stopping before the drain barriers is
		// idempotent with Run's explicit stop order.
		a.controlMu.Lock()
		a.controlClosed = true
		a.controlMu.Unlock()
		if closeErr := a.stopControlServer(); closeErr != nil {
			a.closeErr = errors.Join(a.closeErr, fmt.Errorf("stop control plane: %w", closeErr))
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*pluginmanager.DefaultShutdownTimeout)
		defer cancel()
		quiesced := true
		if a.dispatcher != nil {
			if err := a.dispatcher.WaitContext(ctx); err != nil {
				a.closeErr = errors.Join(a.closeErr, fmt.Errorf("drain dispatcher: %w", err))
				quiesced = false
			}
		}
		if a.plugins != nil {
			// Let the manager apply its own StopTimeout (and its per-plugin
			// reporting) rather than handing it an already-consumed dispatcher
			// deadline.
			if err := a.plugins.Stop(context.Background()); err != nil {
				a.closeErr = errors.Join(a.closeErr, fmt.Errorf("stop plugins: %w", err))
				if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
					quiesced = false
				}
			}
		}
		if !quiesced {
			// A handler, task or Stop hook is still active after the bounded
			// barrier. Closing shared dependencies here would reintroduce
			// use-after-close; the caller already received the deadline error.
			return
		}
		// Both quiescence barriers passed: no handler, task or Stop hook can add
		// counts any more, and the store is still open. Merge the last deltas
		// before renderer/storage teardown (ADR 0014 §6).
		if a.triggerStats != nil {
			if err := a.flushTriggerStats(context.Background()); err != nil {
				a.closeErr = errors.Join(a.closeErr, fmt.Errorf("flush trigger stats: %w", err))
			}
		}
		if a.illustrationStop != nil {
			_ = a.illustrationStop()
		}
		if a.renderSupervisor != nil {
			if err := a.renderSupervisor.Close(); err != nil {
				a.closeErr = errors.Join(a.closeErr, fmt.Errorf("stop render supervisor: %w", err))
			}
		}
		if a.renderer != nil {
			a.renderer.Close()
		}
		if a.store != nil {
			if err := a.store.Close(); err != nil {
				a.closeErr = errors.Join(a.closeErr, err)
			}
		}
	})
	return a.closeErr
}

// ReloadPluginSettings validates a complete config file, then atomically
// replaces plugin settings only. Connection, policy and database settings
// continue to require an application restart. Failed loads keep the old view.
func (a *App) ReloadPluginSettings(path string) error {
	// Serialize with control-plane saves: both paths read the file and publish a
	// whole settings snapshot, so an interleaving could republish stale layers.
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	return a.settings.Replace(cfg.Plugins.Settings)
}

// reloadPluginSettings is the closure handed to builtin.system. It keeps the
// path private to the App and refuses reload when the caller used an in-memory
// Config, instead of guessing a filename.
func (a *App) reloadPluginSettings(context.Context) error {
	if a.configPath == "" {
		return errors.New("no config path supplied at startup")
	}
	return a.ReloadPluginSettings(a.configPath)
}

// LoadPlugin starts a constructed plugin on the running application.
func (a *App) LoadPlugin(ctx context.Context, p sdk.Plugin) error {
	return a.plugins.Load(ctx, p)
}

// UnloadPlugin drains and removes one plugin without stopping the application.
func (a *App) UnloadPlugin(ctx context.Context, id string) error {
	return a.plugins.Unload(ctx, id)
}

func Run(ctx context.Context, cfg config.Config) (err error) {
	return RunWith(ctx, cfg, Options{})
}

func RunWith(ctx context.Context, cfg config.Config, opts Options) (err error) {
	application, err := NewWith(cfg, opts)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, application.Close()) }()
	return application.Run(ctx)
}
