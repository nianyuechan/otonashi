package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/nianyuechan/otonashi/Otonashi/internal/adapter/onebotv11"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/control"
	"github.com/nianyuechan/otonashi/Otonashi/internal/dispatch"
	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/observability"
	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	renderclient "github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/builtin"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

type App struct {
	// onebot is the default/legacy client retained for status compatibility and
	// existing single-account tests. accounts owns all configured connections.
	onebot     *onebotv11.Client
	accounts   *accountRouter
	dispatcher *dispatch.Dispatcher
	plugins    *pluginmanager.Manager
	renderer   *renderclient.Client
	store      storage.Backend
	settings   *pluginconfig.Registry
	// triggerStats is the center-collected trigger counter. It is nil when the
	// built-in product assembly is disabled (bench), so that path keeps no extra
	// state and performs no extra writes.
	triggerStats *pluginmanager.TriggerStats
	// hostSampler is primed once during assembly and shared by the control plane
	// and the generic ExtraPluginDeps.Host seam. It never starts a goroutine.
	hostSampler *observability.HostSampler
	logger      *slog.Logger
	// logBuffer is the bounded, already sanitized runtime log ring backing the
	// control plane's read-only /api/logs view. It is nil whenever the control
	// plane cannot be started (control disabled, or the bench assembly), so
	// those paths allocate no ring and take no extra lock.
	logBuffer *observability.LogBuffer
	// triggerFlushInterval is the periodic merge cadence resolved at construction.
	triggerFlushInterval time.Duration
	// configPath is the file hot-reloaded by the master-only #重载配置 command.
	// Empty means the caller used an in-memory config and reload is unavailable.
	configPath string
	// cfg is the validated configuration resolved at construction. It is kept
	// for the read-only control-plane system view; secrets are masked there and
	// never logged.
	cfg config.Config
	// settingsMu serializes plugin-settings reloads and control-plane saves so a
	// concurrent #重载配置 cannot republish stale settings after a file write.
	settingsMu sync.Mutex
	// controlCatalog is the application-owned plugin catalogue for the control
	// plane (nil when the control plane is not assembled).
	controlCatalog *controlPluginCatalog
	// controlFileStore is the only writer for plugins.settings. A nil or empty
	// path makes every save report control.ErrNoConfigFile.
	controlFileStore *control.FileStore
	// renderURL and probeClient back the optional read-only go-render health
	// probe. They are never exposed in responses.
	renderURL   string
	probeClient *http.Client
	// builtinPluginsDisabled mirrors Options.DisableBuiltinPlugins so the bench
	// assembly can never start the control plane even if the file enables it.
	builtinPluginsDisabled bool
	controlMu              sync.Mutex
	controlServer          *control.Server
	controlClosed          bool
	// controlStartHook is a test seam invoked after control.Start binds but
	// before the server is published, so a test can race Close with startup.
	controlStartHook func()
	// illustration backs the authenticated control-plane backdrop with the shared
	// fortune/sign gallery; illustrationStop cancels its detached workers on Close.
	illustration     logier.IllustrationProvider
	illustrationStop func() error
	// helpCard is the same logier.help instance registered in the plugin list,
	// exposed through its render-only interface. It never sends a message; the
	// control plane calls it only after authentication.
	helpCard         logier.HelpCardRenderer
	backgroundMu     sync.Mutex
	lastBackgroundID string

	openBrowser      func(string) error
	renderSupervisor *renderSupervisor
	// setupMode is resolved once at construction from cfg.NeedsSetup(): the
	// app starts the control plane and waits for cancellation instead of
	// running the OneBot loops.
	setupMode bool

	statusAddr string
	startedAt  time.Time

	statusMu sync.Mutex
	status   *observability.StatusServer

	closeOnce sync.Once
	closeErr  error
}

// ExtraPluginDeps carries the shared services the application already owns to
// plugins supplied by Options.ExtraPluginsWithDeps. It is deliberately
// plugin-agnostic: no field names or handling depends on a particular plugin.
// A nil field means the corresponding shared service was not assembled; the
// callback must degrade instead of panicking.
type ExtraPluginDeps struct {
	// Illustration is the same shared `logier.illustration` provider that backs
	// the built-in cards. It is nil when DisableBuiltinPlugins is set, because
	// the provider is only created inside the built-in assembly branch.
	Illustration logier.IllustrationProvider
	// Status is the read-only runtime snapshot the /status endpoint serves. It
	// carries counters and plugin ids only, and is safe to call from any plugin.
	Status func() observability.StatusSnapshot
	// Host is the shared, already primed host sampler snapshot. Both the control
	// plane and any card use the same instance instead of sampling twice.
	Host func() observability.HostSnapshot
}

// Options adjusts which plugins an application instance registers.
type Options struct {
	// DisableBuiltinDebug omits the built-in debug catch-all plugin.
	DisableBuiltinDebug bool
	// DisableBuiltinPlugins omits the built-in product plugins (builtin.system,
	// rconsole and the logier.* business plugins). Otonashi-bench sets this so
	// its rule set stays byte-for-byte identical to the phase-zero workload.
	DisableBuiltinPlugins bool
	// ExtraPlugins registers additional plugins after the built-in ones.
	ExtraPlugins []sdk.Plugin
	// ExtraPluginsWithDeps registers additional plugins after the built-in ones
	// and hands the caller the shared dependencies the application already owns,
	// currently the illustration provider. The callback runs once, after the
	// built-in set is registered; ExtraPlugins stays the zero-dependency form and
	// both may be combined. Nil leaves ExtraPlugins unchanged.
	ExtraPluginsWithDeps func(ExtraPluginDeps) []sdk.Plugin
	// LiveScope, when non-nil, wraps the plugin manager with the explicit
	// live-integration admission gate. Nil keeps the default product entry
	// unchanged: every event reaches the policy and plugin layers as before.
	// This is not a replacement for plugins.allow_users/allow_groups and does
	// not change the SDK policy contract.
	LiveScope *LiveScope
	// ConfigPath enables the master-only #重载配置 command to re-read the same
	// file. Empty keeps in-memory configurations and tests working, with reload
	// reporting that no path was supplied.
	ConfigPath string
	// OpenBrowser overrides launching the default browser for the first-run
	// setup link. Nil uses the platform command; tests inject a recorder. The
	// OTONASHI_NO_BROWSER=1 environment variable always disables the launch.
	OpenBrowser func(string) error
	// TriggerStatsFlushInterval overrides how often the trigger-statistics engine
	// merges its in-memory deltas into storage. Zero uses the 30s default; a
	// negative value disables the periodic sweep (the shutdown flush still runs).
	TriggerStatsFlushInterval time.Duration
}

func New(cfg config.Config) (*App, error) {
	return NewWith(cfg, Options{})
}

func NewWith(cfg config.Config, opts Options) (*App, error) {
	// The control token may be injected by the environment so a container or a
	// service manager can keep it out of the YAML file. It wins over the file
	// value, and validation below sees the effective value.
	if override := os.Getenv(config.ControlTokenEnv); override != "" {
		cfg.Control.Token = override
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	// The runtime log ring only exists when the control plane can actually be
	// started for this assembly: a disabled control section, or the bench
	// assembly with DisableBuiltinPlugins, must keep the original stderr-only
	// logger with zero ring allocation and zero extra locking.
	var logBuffer *observability.LogBuffer
	var logger *slog.Logger
	var err error
	if cfg.Control.Enabled && !opts.DisableBuiltinPlugins {
		logBuffer = observability.NewLogBuffer(observability.DefaultLogBufferCapacity)
		logger, err = observability.NewBufferedLogger(cfg.Log.Level, logBuffer)
	} else {
		logger, err = observability.NewLogger(cfg.Log.Level)
	}
	if err != nil {
		return nil, fmt.Errorf("create logger: %w", err)
	}

	// 状态端点地址：环境变量优先于配置文件。空串表示关闭；非回环地址在
	// 启动前就拒绝，避免把只读状态暴露到本机之外。
	statusAddr := cfg.Observability.StatusAddr
	if override := os.Getenv(observability.StatusAddrEnv); override != "" {
		statusAddr = override
	}
	if strings.TrimSpace(statusAddr) != "" {
		if err := observability.ValidateLoopbackAddr(statusAddr); err != nil {
			return nil, fmt.Errorf("observability.status_addr: %w", err)
		}
	}

	dispatcher := dispatch.NewWithOptions(logger, dispatch.Options{
		MaxConcurrent:  cfg.Dispatch.MaxConcurrent,
		QueueSize:      cfg.Dispatch.QueueSize,
		HandlerTimeout: cfg.Dispatch.HandlerTimeout,
	})
	accounts := newAccountRouter(logger, cfg.OneBot.DefaultAccount)
	setupMode := cfg.NeedsSetup()
	var connections []config.OneBotConnection
	if !setupMode {
		connections = cfg.OneBot.Connections()
	}
	if !setupMode && len(connections) == 0 && !cfg.OneBot.ReverseWS.Enabled {
		return nil, fmt.Errorf("onebot requires at least one connection")
	}
	var defaultClient *onebotv11.Client
	for _, connection := range connections {
		var client *onebotv11.Client
		handler := &accountEventHandler{
			router: accounts,
			next: func(ctx context.Context, evt *event.Event) error {
				dispatcher.Dispatch(ctx, evt)
				return nil
			},
		}
		client, err = onebotv11.NewClient(onebotv11.Options{
			URL:               connection.URL,
			AccessToken:       connection.AccessToken,
			Handler:           handler,
			Logger:            logger,
			RequestTimeout:    cfg.OneBot.RequestTimeout,
			HeartbeatInterval: cfg.OneBot.HeartbeatInterval,
			ReconnectInitial:  cfg.OneBot.Reconnect.Initial,
			ReconnectMax:      cfg.OneBot.Reconnect.Max,
			ReadLimit:         cfg.OneBot.ReadLimit,
			ExpectedSelfID:    connection.SelfID,
			OnConnectionState: func(connected bool) {
				if connected {
					accounts.markOnline(client)
				} else {
					accounts.markOffline(client)
				}
			},
		})
		if err != nil {
			return nil, err
		}
		handler.client = client
		isDefault := len(connections) == 1
		if cfg.OneBot.DefaultAccount > 0 && connection.SelfID == cfg.OneBot.DefaultAccount {
			isDefault = true
		}
		if err := accounts.addClient(client, connection.SelfID, isDefault); err != nil {
			return nil, err
		}
		if isDefault && defaultClient == nil {
			defaultClient = client
		}
	}
	if defaultClient == nil {
		defaultClient = accounts.firstClient()
	}
	if cfg.OneBot.ReverseWS.Enabled && !setupMode {
		reverse, err := onebotv11.NewReverseServer(onebotv11.ReverseOptions{
			Listen:      cfg.OneBot.ReverseWS.EffectiveListen(),
			Path:        cfg.OneBot.ReverseWS.EffectivePath(),
			AccessToken: cfg.OneBot.ReverseWS.EffectiveAccessToken(cfg.OneBot.AccessToken),
			Logger:      logger,
			Accept: func(ctx context.Context, conn *websocket.Conn, selfID int64) error {
				handler := &accountEventHandler{
					router: accounts,
					next: func(ctx context.Context, evt *event.Event) error {
						dispatcher.Dispatch(ctx, evt)
						return nil
					},
				}
				var client *onebotv11.Client
				var err error
				client, err = onebotv11.NewAcceptedClient(onebotv11.Options{
					AccessToken:       cfg.OneBot.ReverseWS.EffectiveAccessToken(cfg.OneBot.AccessToken),
					Handler:           handler,
					Logger:            logger,
					RequestTimeout:    cfg.OneBot.RequestTimeout,
					HeartbeatInterval: cfg.OneBot.HeartbeatInterval,
					ReadLimit:         cfg.OneBot.ReadLimit,
					ExpectedSelfID:    selfID,
					OnConnectionState: func(connected bool) {
						if connected {
							accounts.markOnline(client)
						} else {
							accounts.markOffline(client)
						}
					},
				})
				if err != nil {
					return err
				}
				handler.client = client
				// The first accepted reverse account is the sole account in a
				// reverse-only deployment, so accountless task sends have the same
				// unambiguous default as the legacy single-connection mode.
				isDefault := cfg.OneBot.DefaultAccount == selfID ||
					(len(connections) == 0 && !accounts.hasDefault())
				if err := accounts.addReverseClient(client, selfID, isDefault); err != nil {
					return err
				}
				defer accounts.removeClient(client)
				return client.RunConn(ctx, conn)
			},
		})
		if err != nil {
			return nil, err
		}
		accounts.setReverse(reverse)
	}
	renderer, err := renderclient.NewClient(renderclient.Options{
		URL:           cfg.Render.URL,
		Timeout:       cfg.Render.Timeout,
		MaxRetries:    cfg.Render.MaxRetries,
		RetryBackoff:  cfg.Render.RetryBackoff,
		MaxConcurrent: cfg.Render.MaxConcurrent,
		FallbackText:  cfg.Render.FallbackText,
		AuthToken:     cfg.Render.AuthToken,
	})
	if err != nil {
		return nil, err
	}

	// 存储打开预算 60s：实测本机存在持续 ~30s 的机器级 IO 停滞（多进程同时被
	// 拖慢，单次采证 30.23s），停滞期间 modernc SQLite 的阻塞 IO 无法被 context
	// 中断，ctx 只能在 IO 返回后生效；旧预算 30s 小于实测停滞，同类停滞仍会把
	// "慢但能完成"的启动判死，因此放宽到 60s（约 2 倍余量）。文件锁竞争在
	// busy_timeout(5000) 下最多等待 5s 后报错，不是"立即报错"；同时注意
	// busy_timeout 只约束 SQLite 文件锁等待，SetMaxOpenConns(1) 的连接池排队与
	// 阻塞文件 IO 不受它限制——锁竞争并未被完全排除，只是其量级（≤5s）与
	// 实测的 ~30s 停滞不符。权限不足、目录不可写等损坏路径仍然立即报错。
	openCtx, cancelOpen := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancelOpen()
	store, err := openStorage(openCtx, cfg.Storage, logger)
	if err != nil {
		renderer.Close()
		return nil, fmt.Errorf("open plugin storage: %w", err)
	}
	if sqlite, ok := store.(*storage.SQLite); ok {
		logger.Info("plugin storage opened", "path", sqlite.Path())
	}
	settings, err := pluginconfig.New(cfg.Plugins.Settings)
	if err != nil {
		renderer.Close()
		_ = store.Close()
		return nil, err
	}
	// The optional offline emoji libraries are startup-only snapshots. They are
	// skipped entirely when built-in product plugins are disabled (bench), so a
	// stale or missing path cannot affect that assembly. A configured-but-invalid
	// library fails here, before Run accepts any protocol traffic, instead of
	// silently falling back to placeholder material or another account's library.
	//
	// The account table is resolved once: the default root feeds unmapped
	// accounts, mapped accounts select their own snapshot or an authoritative
	// empty answer. Plugins receive the same immutable snapshots and never load a
	// library themselves.
	var emojiTable emojiAccountTable
	if !opts.DisableBuiltinPlugins {
		emojiTable, err = loadEmojiAccountTable(cfg.Plugins)
		if err != nil {
			renderer.Close()
			_ = store.Close()
			return nil, err
		}
	}
	// Trigger statistics live in the core layer: the dispatch chain is the only
	// place that can see session/accept/rule outcomes, and the final flush must
	// precede store.Close (see ADR 0014). The bench assembly keeps the engine nil
	// so its hot path and write volume stay unchanged.
	var triggerStats *pluginmanager.TriggerStats
	if !opts.DisableBuiltinPlugins {
		triggerStats = pluginmanager.NewTriggerStats(pluginmanager.TriggerStatsOptions{Store: store, Logger: logger})
		// One bounded read seeds the cross-restart baseline used by /status; a
		// failure is reported and downgraded to a zero baseline.
		seedCtx, seedCancel := context.WithTimeout(context.Background(), triggerStatsSeedTimeout)
		if seedErr := triggerStats.Seed(seedCtx); seedErr != nil {
			logger.Warn("trigger stats baseline unavailable", "error", seedErr)
		}
		seedCancel()
	}
	plugins := pluginmanager.NewWithOptions(accounts, logger, pluginmanager.Options{
		Policy: cfg.Plugins.SDKPolicy(), Stores: store, Config: settings, Querier: accounts,
		Render:       pluginRenderer{client: renderer},
		Webpage:      pluginWebpage{client: renderer},
		TriggerStats: triggerStats,
	})
	flushInterval := opts.TriggerStatsFlushInterval
	if flushInterval == 0 {
		flushInterval = defaultTriggerStatsFlushInterval
	}
	// One shared host sampler for the control plane and the generic plugin deps.
	// It is primed synchronously so the first reader measures a real interval;
	// no goroutine is started and Control.Enabled does not matter.
	hostSampler := observability.NewHostSampler(time.Now)
	hostSampler.Prime()
	application := &App{
		onebot: defaultClient, accounts: accounts, dispatcher: dispatcher, plugins: plugins, renderer: renderer,
		store: store, settings: settings, configPath: opts.ConfigPath, statusAddr: statusAddr, startedAt: time.Now(),
		triggerStats: triggerStats, logger: logger, logBuffer: logBuffer, triggerFlushInterval: flushInterval,
		hostSampler: hostSampler,
		cfg:         cfg, controlFileStore: control.NewFileStore(opts.ConfigPath),
		renderURL: cfg.Render.URL, probeClient: &http.Client{Timeout: 2 * time.Second},
		builtinPluginsDisabled: opts.DisableBuiltinPlugins,
		openBrowser:            opts.OpenBrowser,
		renderSupervisor:       newRenderSupervisor(cfg.Render.URL, logger),
		setupMode:              setupMode,
	}
	// The catalogue is assembled before any plugin registers so every successful
	// registration can be recorded. It owns no plugin logic; it only remembers
	// the instances the application already constructed, which is what makes a
	// later enable possible after a disable.
	application.controlCatalog = &controlPluginCatalog{
		manager: plugins, instances: make(map[string]sdk.Plugin), known: make(map[string]pluginmanager.PluginInfo),
	}
	// logier.illustration is a shared service namespace, not an sdk.Plugin. It is
	// registered explicitly so the console can edit its four settings layers
	// without ever calling Load/Unload for it (ADR 0025).
	application.controlCatalog.addSharedConfig(control.PluginInfo{
		ID:          logier.IllustrationConfigID,
		Description: "签到、运势、欢迎等卡片共用的本地图库、远程图源与头像配置（共享资源，无插件生命周期）",
	}, logier.IllustrationConfigSchema())
	// 在 Run 接收协议流量之前完成插件注册。
	if !opts.DisableBuiltinDebug && cfg.Debug.Enabled {
		if err := application.registerPlugins([]sdk.Plugin{builtin.NewDebugPlugin(cfg.Debug.Reply)}); err != nil {
			return nil, err
		}
	}
	if !opts.DisableBuiltinPlugins {
		if err := application.registerBuiltinPlugins(emojiTable); err != nil {
			return nil, err
		}
	}
	if err := application.registerPlugins(opts.ExtraPlugins); err != nil {
		return nil, err
	}
	if opts.ExtraPluginsWithDeps != nil {
		// The deps struct is built once, after the built-in branch, so the
		// illustration provider is observed exactly as assembled. With
		// DisableBuiltinPlugins the field stays nil.
		extras := opts.ExtraPluginsWithDeps(ExtraPluginDeps{
			Illustration: application.illustration,
			Status:       application.statusSnapshot,
			Host:         func() observability.HostSnapshot { return *application.hostSampler.Snapshot() },
		})
		if err := application.registerPlugins(extras); err != nil {
			return nil, err
		}
	}
	var handler event.Handler = plugins
	if opts.LiveScope != nil {
		handler = liveScopeGate{scope: *opts.LiveScope, next: plugins}
	}
	dispatcher.Register(handler)
	return application, nil
}

// registerPlugins registers one assembly batch in order. The first failure
// rolls back the resources NewWith owns: the assembled illustration provider
// (when present), the renderer and the storage backend.
func (a *App) registerPlugins(plugins []sdk.Plugin) error {
	for _, plugin := range plugins {
		if err := a.registerPlugin(plugin); err != nil {
			a.rollbackPluginRegistration()
			return err
		}
	}
	return nil
}

func (a *App) rollbackPluginRegistration() {
	if a.illustrationStop != nil {
		_ = a.illustrationStop()
	}
	a.renderer.Close()
	_ = a.store.Close()
}

// openStorage resolves the backend through the same normalization used by
// config.Validate. One shared entry point means a value accepted as Redis can
// never silently fall back to SQLite here (and vice versa), including values
// with surrounding whitespace or mixed case.
func openStorage(ctx context.Context, cfg config.Storage, loggers ...*slog.Logger) (storage.Backend, error) {
	var logger *slog.Logger
	if len(loggers) > 0 {
		logger = loggers[0]
	}
	switch cfg.BackendKind() {
	case "redis":
		return storage.OpenRedis(ctx, storage.RedisOptions{
			Addr: cfg.Redis.Addr, Username: cfg.Redis.Username, Password: cfg.Redis.Password,
			DB: cfg.Redis.DB, MaxRetries: cfg.Redis.MaxRetries,
			DialTimeout: cfg.Redis.DialTimeout, ReadTimeout: cfg.Redis.ReadTimeout, WriteTimeout: cfg.Redis.WriteTimeout,
		})
	case "sqlite":
		// 可选 logger 只用于存储层的分类告警（清理失败/慢耗时、读写失败类别），
		// 不传时与历史行为完全一致。
		return storage.OpenWithOptions(ctx, cfg.Path, storage.SQLiteOptions{Logger: logger})
	default:
		return nil, fmt.Errorf("storage.backend must be sqlite or redis")
	}
}

var ErrRuntimePanicked = errors.New("application runtime panicked")

const (
	// defaultTriggerStatsFlushInterval bounds how much a hard crash can lose: at
	// most one interval of increments.
	defaultTriggerStatsFlushInterval = 30 * time.Second
	// triggerStatsSeedTimeout bounds the single startup read of the baseline.
	triggerStatsSeedTimeout = 5 * time.Second
	// triggerStatsFlushTimeout bounds one periodic or shutdown merge sweep. It is
	// its own budget and never borrows from the drain/stop barriers.
	triggerStatsFlushTimeout = 5 * time.Second
)

// startTriggerStatsFlush merges pending increments while the application runs.
// The returned stop function waits for the goroutine, so a caller can guarantee
// that no sweep races the shutdown flush.
func (a *App) startTriggerStatsFlush(ctx context.Context, interval time.Duration) (stop func()) {
	if a.triggerStats == nil || interval <= 0 {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := a.flushTriggerStats(context.Background()); err != nil {
					a.logger.Warn("trigger stats flush deferred", "error", err)
				}
			}
		}
	}()
	return func() { <-done }
}

// flushTriggerStats performs one bounded merge sweep. Exported behaviour stays
// private: only Run/Close decide when a sweep is safe.
func (a *App) flushTriggerStats(parent context.Context) error {
	if a.triggerStats == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, triggerStatsFlushTimeout)
	defer cancel()
	return a.triggerStats.Flush(ctx)
}

func safeRun(fn func() error, loggers ...*slog.Logger) (err error) {
	defer func() {
		if r := recover(); r != nil {
			// 哨兵错误保持不变，调用方判断不受影响；panic 现场与堆栈只进日志。
			logger := slog.Default()
			if len(loggers) > 0 && loggers[0] != nil {
				logger = loggers[0]
			}
			logger.Error("application runtime panicked",
				"panic", fmt.Sprint(r),
				"stack", string(debug.Stack()))
			err = ErrRuntimePanicked
		}
	}()
	return fn()
}

// safeRun 让阶段屏障把应用日志器带进 panic 现场；不传日志器的包级 safeRun
// 回落 slog.Default()，两个入口返回同一个哨兵错误。
func (a *App) safeRun(fn func() error) error {
	return safeRun(fn, a.logger)
}
