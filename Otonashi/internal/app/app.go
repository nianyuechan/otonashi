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
	"github.com/nianyuechan/otonashi/Otonashi/plugins/deer"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/memes"
	miaoprofile "github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/rconsole"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/stats"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/system"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/webpage"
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
	connections := cfg.OneBot.Connections()
	if len(connections) == 0 && !cfg.OneBot.ReverseWS.Enabled {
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
	if cfg.OneBot.ReverseWS.Enabled {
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
		if err := application.registerPlugin(builtin.NewDebugPlugin(cfg.Debug.Reply)); err != nil {
			renderer.Close()
			_ = store.Close()
			return nil, err
		}
	}
	if !opts.DisableBuiltinPlugins {
		pokeOptions := logier.Options{}
		emojiHubOptions := logier.EmojiHubOptions{}
		customAPIOptions := logier.CustomAPIOptions{}
		// Arbitration is a manager-owned, read-only capability. It is evaluated
		// per message after every plugin is registered, so registration order
		// does not matter and a dynamic load/unload is visible on the next
		// message. No command-specific closure is injected here.
		availability := helpAvailability{
			running: plugins, settings: settings,
			customAPIArbiter: plugins.CommandArbiterFor(logier.CustomAPIPluginID),
		}
		autoHelp := autoHelpProvider{availability: availability, rules: plugins}
		helpOptions := logier.HelpOptions{Active: availability, Logger: logger}
		if emojiTable.mapped {
			// A configured account table is the only selector source. Its answer is
			// authoritative, including "no material", so the legacy Emoji injection
			// stays empty and the poke placeholder is unreachable.
			pokeOptions.EmojiForAccount = emojiTable.provider
			emojiHubOptions.EmojiForAccount = emojiTable.provider
			customAPIOptions.EmojiForAccount = emojiTable.provider
			// Help resolves the same table per event: the notice, the emoji
			// descriptions and the custom-command visibility all follow the asking
			// account instead of one build-wide answer.
			helpOptions.EmojiMaterialForAccount = emojiTable.hasMaterial
			availability.customAPIForAccount = emojiTable.provider
			helpOptions.Active = availability
		} else if emojiTable.defaultProvider != nil {
			// Legacy single-root wiring: one snapshot for every account, and no
			// selector at all; a configured root keeps the legacy help wiring and
			// the existing help copy byte-for-byte.
			pokeOptions.Emoji = emojiTable.defaultProvider
			emojiHubOptions.Emoji = emojiTable.defaultProvider
			// One snapshot feeds every consumer; the custom command slice never
			// loads or re-reads a library of its own.
			customAPIOptions.Emoji = emojiTable.defaultProvider
			helpOptions.EmojiLibrary = true
			availability.customAPI = emojiTable.defaultProvider
			helpOptions.Active = availability
		} else {
			// No real emoji library is configured. Production answers with the
			// built-in text replies instead of the 96x96 development placeholder,
			// and the placeholder provider stays unreachable even if an explicit
			// emoji/auto mode is selected later.
			pokeOptions.DefaultReplyMode = "text"
			pokeOptions.EmojiForAccount = func(int64) logier.EmojiProvider { return nil }
		}
		// One shared illustration provider serves every card that needs a
		// picture. It resolves the `logier.illustration` settings block per
		// account and group, so account A's sources never apply to account B,
		// and it stays fully offline unless a remote source is configured and
		// explicitly enabled.
		illustration := logier.NewIllustrationProvider(logier.IllustrationOptions{
			ConfigFor: func(accountID, groupID int64) sdk.ConfigView {
				return settings.Snapshot().View(logier.IllustrationConfigID, accountID, groupID)
			},
			Logger: logger,
		})
		application.illustration = illustration
		if closer, ok := illustration.(interface{ Close() error }); ok {
			application.illustrationStop = closer.Close
		}
		helpOptions.Illustration = illustration
		helpPlugin := logier.NewHelp(helpOptions)
		if renderer, ok := helpPlugin.(logier.HelpCardRenderer); ok {
			application.helpCard = renderer
		}
		signOptions := logier.SignOptions{Illustration: illustration, Logger: logger}
		if avatars, ok := illustration.(logier.AvatarProvider); ok {
			signOptions.Avatar = avatars
		}
		for _, plugin := range []sdk.Plugin{
			system.New(system.Options{Status: application.systemStatus, Help: autoHelp, Reload: application.reloadPluginSettings, ControlLogin: application.controlLogin}),
			logier.New(pokeOptions),
			logier.NewFortune(logier.FortuneOptions{Illustration: illustration}),
			logier.NewSign(signOptions),
			logier.NewMarry(logier.MarryOptions{}),
			logier.NewSuanGua(logier.SuanGuaOptions{}),
			logier.NewEmojiHub(emojiHubOptions),
			logier.NewHello(logier.HelloOptions{}),
			logier.NewCPMaker(logier.CPMakerOptions{}),
			logier.NewTarot(logier.TarotOptions{}),
			helpPlugin,
			logier.NewWelcome(logier.WelcomeOptions{}),
			logier.NewExit(logier.ExitOptions{}),
			// 土块表情合成：独立领域包，词库内嵌，远程生成走带缓存与并发上限的客户端。
			memes.New(memes.Options{
				Logger:  logger,
				BaseURL: memes.BaseURLFromConfig(settings.Snapshot().View(memes.PluginID, 0, 0)),
				BackgroundImageWithOrigin: func(ctx context.Context, request memes.BackgroundImageRequest) memes.BackgroundImage {
					picture, err := illustration.Illustration(ctx, logier.IllustrationRequest{
						Kind: "memes", AccountID: request.AccountID, GroupID: request.GroupID,
						UserID: request.UserID, Store: request.Store,
					})
					if err != nil || len(picture.Data) == 0 {
						return memes.BackgroundImage{}
					}
					original, mime := picture.OriginalImage()
					original, mime, err = logier.IllustrationOriginalBytes(logier.Illustration{Data: original, MIME: mime})
					if err != nil {
						return memes.BackgroundImage{URI: picture.DataURI()}
					}
					return memes.BackgroundImage{URI: picture.DataURI(), Original: original, OriginalMIME: mime}
				},
			}),
			// 喵喵面板迁移切片：与 memes 的环境自举一致，只有操作者设置
			// OTONASHI_MIAO_RESOURCE_ROOT（原 TRSS 运行时根，只读）才启用；
			// 未设置时插件休眠，不改变既有指令与装配行为。
			miaoprofile.New(miaoprofile.Options{
				Logger: logger,
				BackgroundImageWithOrigin: func(ctx context.Context, request miaoprofile.BackgroundImageRequest) miaoprofile.BackgroundImage {
					picture, err := illustration.Illustration(ctx, logier.IllustrationRequest{
						Kind: miaoprofile.PluginID, AccountID: request.AccountID, GroupID: request.GroupID,
						UserID: request.UserID, Store: request.Store,
					})
					if err != nil || len(picture.Data) == 0 {
						return miaoprofile.BackgroundImage{}
					}
					original, mime := picture.OriginalImage()
					original, mime, err = logier.IllustrationOriginalBytes(logier.Illustration{Data: original, MIME: mime})
					if err != nil {
						return miaoprofile.BackgroundImage{URI: picture.DataURI()}
					}
					return miaoprofile.BackgroundImage{URI: picture.DataURI(), Original: original, OriginalMIME: mime}
				},
			}),
			// The manager-owned arbitration capability is resolved per message,
			// after every plugin has registered, so a configured literal cannot
			// duplicate a registered command regardless of registration order.
			// No plugin-specific reservation closure is injected here.
			logier.NewCustomAPI(customAPIOptions),
			// R插件 MVP sits after the established logier slices so a capability
			// policy regression still points at the same first failing plugin.
			rconsole.New(rconsole.Options{
				Logger: logger,
				BackgroundImageWithOrigin: func(ctx context.Context, request rconsole.BackgroundImageRequest) rconsole.BackgroundImage {
					picture, err := illustration.Illustration(ctx, logier.IllustrationRequest{
						Kind: "rconsole", AccountID: request.AccountID, GroupID: request.GroupID,
						UserID: request.UserID, Store: request.Store,
					})
					if err != nil || len(picture.Data) == 0 {
						return rconsole.BackgroundImage{}
					}
					original, mime := picture.OriginalImage()
					original, mime, err = logier.IllustrationOriginalBytes(logier.Illustration{Data: original, MIME: mime})
					if err != nil {
						return rconsole.BackgroundImage{URI: picture.DataURI()}
					}
					return rconsole.BackgroundImage{URI: picture.DataURI(), Original: original, OriginalMIME: mime}
				},
			}),
			deer.New(deer.Options{
				BackgroundImageWithOrigin: func(ctx context.Context, request deer.BackgroundImageRequest) deer.BackgroundImage {
					picture, err := illustration.Illustration(ctx, logier.IllustrationRequest{
						Kind: deer.PluginID, AccountID: request.AccountID, GroupID: request.GroupID,
						UserID: request.UserID, Store: request.Store,
					})
					if err != nil || len(picture.Data) == 0 {
						return deer.BackgroundImage{}
					}
					original, mime := picture.OriginalImage()
					original, mime, err = logier.IllustrationOriginalBytes(logier.Illustration{Data: original, MIME: mime})
					if err != nil {
						return deer.BackgroundImage{URI: picture.DataURI()}
					}
					return deer.BackgroundImage{URI: picture.DataURI(), Original: original, OriginalMIME: mime}
				},
			}),
			webpage.New(webpage.Options{}),
			webpage.NewGitHub(webpage.Options{}),
			webpage.NewAuto(webpage.Options{}),
			// The statistics slice only reads the core collector; it declares no
			// storage capability and never writes plugin state of its own.
			stats.New(stats.Options{Provider: statsProvider{app: application}}),
		} {
			if err := application.registerPlugin(plugin); err != nil {
				if application.illustrationStop != nil {
					_ = application.illustrationStop()
				}
				renderer.Close()
				_ = store.Close()
				return nil, err
			}
		}
	}
	for _, plugin := range opts.ExtraPlugins {
		if err := application.registerPlugin(plugin); err != nil {
			if application.illustrationStop != nil {
				_ = application.illustrationStop()
			}
			renderer.Close()
			_ = store.Close()
			return nil, err
		}
	}
	if opts.ExtraPluginsWithDeps != nil {
		// The deps struct is built once, after the built-in branch, so the
		// illustration provider is observed exactly as assembled. With
		// DisableBuiltinPlugins the field stays nil.
		for _, plugin := range opts.ExtraPluginsWithDeps(ExtraPluginDeps{
			Illustration: application.illustration,
			Status:       application.statusSnapshot,
			Host:         func() observability.HostSnapshot { return *application.hostSampler.Snapshot() },
		}) {
			if err := application.registerPlugin(plugin); err != nil {
				if application.illustrationStop != nil {
					_ = application.illustrationStop()
				}
				renderer.Close()
				_ = store.Close()
				return nil, err
			}
		}
	}
	var handler event.Handler = plugins
	if opts.LiveScope != nil {
		handler = liveScopeGate{scope: *opts.LiveScope, next: plugins}
	}
	dispatcher.Register(handler)
	return application, nil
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
	runErr := a.safeRun(func() error { return a.accounts.Run(runCtx) })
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
		Plugins: observability.PluginStatus{Running: len(ids), IDs: ids},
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
