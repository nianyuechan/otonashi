package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/control"
	"github.com/nianyuechan/otonashi/Otonashi/internal/observability"
	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

// registerPlugin is the single registration entry used by NewWith. It keeps the
// manager and the control-plane catalogue in sync: only plugins that actually
// registered successfully become enable/disable targets.
func (a *App) registerPlugin(plugin sdk.Plugin) error {
	if err := a.plugins.Register(plugin); err != nil {
		return err
	}
	if a.controlCatalog != nil {
		a.controlCatalog.add(plugin)
	}
	return nil
}

// controlPluginCatalog remembers the plugin instances the application already
// constructed, plus the last static metadata snapshot. It never constructs a
// plugin on demand and never reaches into another plugin's state.
type controlPluginCatalog struct {
	manager *pluginmanager.Manager

	mu        sync.Mutex
	instances map[string]sdk.Plugin
	known     map[string]pluginmanager.PluginInfo
	shared    map[string]controlSharedConfig
}

// controlSharedConfig is one explicit, app-registered settings namespace that
// belongs to a shared service rather than an sdk.Plugin. It has a schema and
// four-layer settings, but no lifecycle: the control plane can read/write its
// configuration and must never call Load/Unload for it.
type controlSharedConfig struct {
	info   control.PluginInfo
	schema sdk.ConfigSchema
}

func (c *controlPluginCatalog) add(plugin sdk.Plugin) {
	id := plugin.Descriptor().ID
	// Read the manager snapshot before taking the catalogue lock: the manager
	// sorts and copies rules under its own lock, and this ordering avoids a
	// catalogue-lock -> manager-lock cycle.
	info, ok := c.manager.PluginInfoByID(id)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.instances[id] = plugin
	if ok {
		c.known[id] = info
	}
}

func (c *controlPluginCatalog) List() []control.PluginInfo {
	live := c.manager.PluginInfos()
	c.mu.Lock()
	defer c.mu.Unlock()
	seen := make(map[string]bool, len(live)+len(c.shared))
	result := make([]control.PluginInfo, 0, len(live)+len(c.known)+len(c.shared))
	for _, info := range live {
		c.known[info.ID] = info
		seen[info.ID] = true
		result = append(result, convertPluginInfo(info))
	}
	for id, info := range c.known {
		if seen[id] {
			continue
		}
		converted := convertPluginInfo(info)
		converted.Running = false
		result = append(result, converted)
	}
	for id, shared := range c.shared {
		if seen[id] {
			continue
		}
		info := shared.info
		info.Running = false
		result = append(result, info)
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}

func (c *controlPluginCatalog) addSharedConfig(info control.PluginInfo, schema sdk.ConfigSchema) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.shared == nil {
		c.shared = make(map[string]controlSharedConfig)
	}
	info.Kind = control.PluginKindShared
	c.shared[info.ID] = controlSharedConfig{info: info, schema: schema}
}

func (c *controlPluginCatalog) Schema(pluginID string) (sdk.ConfigSchema, bool) {
	c.mu.Lock()
	shared, sharedOK := c.shared[pluginID]
	plugin, ok := c.instances[pluginID]
	c.mu.Unlock()
	if sharedOK {
		return shared.schema, true
	}
	if !ok {
		return sdk.ConfigSchema{}, false
	}
	provider, ok := plugin.(sdk.ConfigSchemaProvider)
	if !ok {
		return sdk.ConfigSchema{}, false
	}
	return provider.ConfigSchema(), true
}

func (c *controlPluginCatalog) Enable(ctx context.Context, pluginID string) error {
	c.mu.Lock()
	_, shared := c.shared[pluginID]
	instance, ok := c.instances[pluginID]
	c.mu.Unlock()
	if shared {
		return control.ErrLifecycleUnmanaged
	}
	if !ok {
		return control.ErrUnknownPlugin
	}
	if c.manager.PluginRunning(pluginID) {
		return nil
	}
	if err := c.manager.Load(ctx, instance); err != nil {
		return err
	}
	if info, ok := c.manager.PluginInfoByID(pluginID); ok {
		c.mu.Lock()
		c.known[pluginID] = info
		c.mu.Unlock()
	}
	return nil
}

func (c *controlPluginCatalog) Disable(ctx context.Context, pluginID string) error {
	c.mu.Lock()
	_, shared := c.shared[pluginID]
	_, ok := c.instances[pluginID]
	c.mu.Unlock()
	if shared {
		return control.ErrLifecycleUnmanaged
	}
	if !ok {
		return control.ErrUnknownPlugin
	}
	return c.manager.Unload(ctx, pluginID)
}

func convertPluginInfo(info pluginmanager.PluginInfo) control.PluginInfo {
	capabilities := make([]string, len(info.Capabilities))
	for i, capability := range info.Capabilities {
		capabilities[i] = string(capability)
	}
	rules := make([]control.RuleInfo, 0, len(info.Rules))
	for _, rule := range info.Rules {
		rules = append(rules, control.RuleInfo{
			ID: rule.RuleID, Description: rule.Description, Event: rule.Event,
			Pattern: rule.Pattern, Permission: rule.Permission,
		})
	}
	return control.PluginInfo{
		ID: info.ID, Version: info.Version, Description: info.Description,
		Priority: info.Priority, Capabilities: capabilities, Running: info.Running,
		Rules: rules, Tasks: info.Tasks,
	}
}

// controlSettingsService adapts the live pluginconfig.Registry and the YAML
// writer for the control plane. The registry is the read source, so the view
// always matches what running plugins see; the file is only touched on save.
type controlSettingsService struct {
	app *App
}

func (s controlSettingsService) Revision() uint64 {
	return s.app.settings.Revision()
}

func (s controlSettingsService) Layers(pluginID string) (pluginconfig.Layers, bool) {
	return s.app.settings.Layers(pluginID)
}

func (s controlSettingsService) LayersWithRevision(pluginID string) (pluginconfig.Layers, uint64, bool) {
	return s.app.settings.LayersWithRevision(pluginID)
}

func (s controlSettingsService) Save(ctx context.Context, pluginID string, layers pluginconfig.Layers) (uint64, error) {
	app := s.app
	app.settingsMu.Lock()
	defer app.settingsMu.Unlock()
	return app.savePluginLayersLocked(ctx, pluginID, layers)
}

// UpdateLayers reads the live layers, runs merge and persists the result under
// the same settingsMu that Save and ReloadPluginSettings take. Two concurrent
// saves for the same plugin therefore merge against the latest published
// layers instead of overwriting each other's changes.
func (s controlSettingsService) UpdateLayers(
	ctx context.Context,
	pluginID string,
	merge func(current pluginconfig.Layers, revision uint64) (pluginconfig.Layers, error),
) (uint64, error) {
	app := s.app
	app.settingsMu.Lock()
	defer app.settingsMu.Unlock()
	if merge == nil {
		return 0, errors.New("settings merge callback is required")
	}
	if app.controlFileStore == nil || app.configPath == "" {
		return 0, control.ErrNoConfigFile
	}
	// Read the layers and revision from the same immutable snapshot under the
	// settings write lock so expected_revision checks and merges see one view.
	snapshot := app.settings.Snapshot()
	current, _ := snapshot.Layers(pluginID)
	merged, err := merge(current, snapshot.Revision())
	if err != nil {
		return 0, err
	}
	return app.savePluginLayersLocked(ctx, pluginID, merged)
}

// savePluginLayersLocked persists one plugin's layers and hot-applies them.
// The caller must hold app.settingsMu.
func (a *App) savePluginLayersLocked(ctx context.Context, pluginID string, layers pluginconfig.Layers) (uint64, error) {
	if a.controlFileStore == nil || a.configPath == "" {
		return 0, control.ErrNoConfigFile
	}
	return a.controlFileStore.SavePluginLayers(ctx, pluginID, layers, func(settings map[string]pluginconfig.Layers) (uint64, error) {
		if err := a.settings.Replace(settings); err != nil {
			return 0, err
		}
		return a.settings.Revision(), nil
	})
}

var errControlPlaneClosed = errors.New("control plane is closed")

// Reduce effective credentials to flags before crossing the control boundary.
func (a *App) diagnosticConfig() control.DiagnosticConfig {
	bot := a.cfg.OneBot
	connections := bot.Connections()
	valid := func(token string) bool {
		switch strings.ToLower(strings.TrimSpace(token)) {
		case "", "replace-with-onebot-access-token", "your-token", "changeme", "change-me":
			return false
		}
		return true
	}
	ok := len(connections) > 0 || bot.ReverseWS.Enabled
	for _, c := range connections {
		ok = ok && valid(c.AccessToken)
	}
	if bot.ReverseWS.Enabled {
		ok = ok && valid(bot.ReverseWS.EffectiveAccessToken(bot.AccessToken))
	}
	return control.DiagnosticConfig{
		Forward: len(connections) > 0, Reverse: bot.ReverseWS.Enabled,
		TokenConfigured: ok, MastersConfigured: masterUserCount(a.cfg.Plugins.Masters) > 0,
		RenderURL: a.renderURL, Backend: a.cfg.Storage.BackendKind(), SQLitePath: a.cfg.Storage.Path,
	}
}

func (a *App) startControlServer() error {
	if !a.cfg.Control.Enabled || a.builtinPluginsDisabled {
		return nil
	}
	a.controlMu.Lock()
	closed := a.controlClosed
	a.controlMu.Unlock()
	if closed {
		return errControlPlaneClosed
	}
	server, err := control.Start(control.Options{
		Diagnostics: a.diagnosticConfig(),
		Listen:      a.cfg.Control.EffectiveListen(),
		Token:       a.cfg.Control.Token,
		SessionTTL:  a.cfg.Control.EffectiveSessionTTL(),
		Logger:      a.logger,
		Status:      a.statusSnapshot,
		Accounts:    a.controlAccounts,
		RenderProbe: a.probeRender,
		// The application owns one sampler for the whole process; the control
		// plane reuses it instead of sampling a second time (ADR 0026 §4).
		Host:         func() *observability.HostSnapshot { return a.hostSampler.Snapshot() },
		Background:   a.controlBackground,
		Logs:         a.controlLogs,
		HelpCard:     a.controlHelpCard,
		Plugins:      a.controlCatalog,
		Settings:     controlSettingsService{app: a},
		SystemConfig: a.controlSystemConfig,
		FileStore:    a.controlFileStore,
	})
	if err != nil {
		return err
	}
	if a.controlStartHook != nil {
		a.controlStartHook()
	}
	a.controlMu.Lock()
	if a.controlClosed {
		a.controlMu.Unlock()
		// Close raced with start: shut the freshly bound listener down instead of
		// publishing it after the application already closed the control plane.
		if closeErr := server.Close(); closeErr != nil {
			return errors.Join(errControlPlaneClosed, fmt.Errorf("close late control plane: %w", closeErr))
		}
		return errControlPlaneClosed
	}
	a.controlServer = server
	a.controlMu.Unlock()
	if a.cfg.NeedsSetup() {
		a.prepareSetupBrowser()
	}
	return nil
}

// prepareSetupBrowser issues a one-time control login code for the portable
// first-run/setup mode, logs the direct loopback URL and opens the default
// browser asynchronously. Opening failures are logged as warnings only; the
// URL is also available in the startup log and via the #音无登录 command once a
// master is configured.
func (a *App) prepareSetupBrowser() {
	a.controlMu.Lock()
	server := a.controlServer
	a.controlMu.Unlock()
	if server == nil {
		return
	}
	code, ttl, err := server.IssueLoginCode()
	if err != nil || strings.TrimSpace(code) == "" || ttl <= 0 {
		a.logger.Warn("control setup login link unavailable", "error", err)
		return
	}
	link := server.LoginURL(code)
	a.logger.Info("control setup link ready", "url", link)
	if browserOpenDisabled() {
		return
	}
	open := a.openBrowser
	if open == nil {
		open = openBrowserURL
	}
	go func() {
		if err := open(link); err != nil {
			a.logger.Warn("open default browser failed", "error", err)
		}
	}()
}

func (a *App) stopControlServer() error {
	a.controlMu.Lock()
	server := a.controlServer
	a.controlServer = nil
	a.controlMu.Unlock()
	if server != nil {
		return server.Close()
	}
	return nil
}

// ControlAddr returns the bound control-plane address, or "" when the feature
// is disabled or the server has already stopped.
func (a *App) ControlAddr() string {
	a.controlMu.Lock()
	defer a.controlMu.Unlock()
	if a.controlServer == nil {
		return ""
	}
	return a.controlServer.Addr()
}

// controlLogin is injected into builtin.system. It must resolve the active
// server on every call: system.New is constructed by NewWith, while the control
// plane is only started later by Run.
func (a *App) controlLogin(ctx context.Context) (string, time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	a.controlMu.Lock()
	server := a.controlServer
	a.controlMu.Unlock()
	if server == nil {
		return "", 0, errors.New("control plane is not enabled or not listening")
	}
	code, ttl, err := server.IssueLoginCode()
	if err != nil {
		return "", 0, err
	}
	return server.LoginURL(code), ttl, nil
}

// controlLogs serves the read-only runtime log view from the in-memory ring.
// The ring is already sanitized on write, so this adapter only maps shapes: the
// control plane never sees raw text, and no log file is ever opened.
func (a *App) controlLogs(_ context.Context, query control.LogQuery) (control.LogResponse, error) {
	if a == nil || a.logBuffer == nil {
		return control.LogResponse{}, errors.New("runtime log buffer is not available")
	}
	snapshot := a.logBuffer.Query(observability.LogQuery{
		MinLevel: controlLogLevel(query.Level),
		Keyword:  query.Keyword,
		Since:    query.Since,
		Limit:    query.Limit,
	})
	entries := make([]control.LogEntry, 0, len(snapshot.Entries))
	for _, entry := range snapshot.Entries {
		attrs := make([]control.LogAttr, 0, len(entry.Attrs))
		for _, attr := range entry.Attrs {
			attrs = append(attrs, control.LogAttr{Key: attr.Key, Value: attr.Value})
		}
		recorded := entry.Time
		if recorded.IsZero() {
			recorded = time.Now()
		}
		entries = append(entries, control.LogEntry{
			Seq:     entry.Seq,
			Time:    recorded.Format(logTimeLayout),
			Level:   entry.Level.String(),
			Message: entry.Message,
			Attrs:   attrs,
		})
	}
	return control.LogResponse{
		Entries:        entries,
		LatestSeq:      snapshot.LatestSeq,
		TotalCaptured:  snapshot.TotalCaptured,
		Capacity:       snapshot.Capacity,
		DroppedTotal:   snapshot.Dropped,
		EffectiveLevel: a.cfg.Log.Level,
	}, nil
}

// logTimeLayout is RFC3339 with milliseconds, which is what the console renders
// as HH:mm:ss.SSS without re-parsing locale data.
const logTimeLayout = "2006-01-02T15:04:05.000Z07:00"

func controlLogLevel(level string) slog.Level {
	switch level {
	case control.LogLevelWarn:
		return slog.LevelWarn
	case control.LogLevelError:
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func (a *App) controlAccounts() []control.Account {
	if a.accounts == nil {
		return nil
	}
	statuses := a.accounts.AccountStatuses()
	result := make([]control.Account, 0, len(statuses))
	for _, status := range statuses {
		result = append(result, control.Account{AccountID: status.AccountID, Online: status.Online})
	}
	return result
}

// controlHelpCard builds a synthetic private-session context and asks the same
// logier.help instance for a render-only snapshot. The context has no Sender
// and no Session, so the help code cannot reply or register continuations; it
// only sees the first available account, no group, the live settings view and
// the real renderer. The control request's context carries the timeout.
func (a *App) controlHelpCard(ctx context.Context) (control.HelpCard, error) {
	if a == nil || a.helpCard == nil {
		return control.HelpCard{}, errors.New("help card renderer is not available")
	}
	accountID := a.controlHelpAccount()
	if accountID == 0 {
		return control.HelpCard{}, errors.New("no bot account is available for the help card")
	}
	var configView sdk.ConfigView
	if a.settings != nil {
		configView = a.settings.Snapshot().View(logier.HelpPluginID, accountID, 0)
	}
	event := &sdk.Event{
		Time:        time.Now().Unix(),
		SelfID:      accountID,
		PostType:    "message",
		MessageType: "private",
		SubType:     "friend",
		Message:     []sdk.Segment{{Type: "text", Data: map[string]any{"text": "音无帮助"}}},
	}
	requestContext := &sdk.Context{
		Event: event,
		Query: a.accounts,
		Runtime: sdk.RuntimeContext{
			AccountID:   accountID,
			MessageType: "private",
		},
		Permissions: sdk.Permissions{IsMaster: true},
		Config:      configView,
	}
	if a.renderer != nil {
		requestContext.Render = pluginRenderer{client: a.renderer}
	}
	if a.store != nil {
		requestContext.Store = a.store.Scope(logier.HelpPluginID)
	}
	result, err := a.helpCard.RenderCard(ctx, requestContext)
	if err != nil {
		return control.HelpCard{Text: result.Text, Reason: result.Reason}, err
	}
	return control.HelpCard{
		Image: result.Image, Text: result.Text, Reason: result.Reason,
		Cached: result.Cached, Elapsed: result.Elapsed,
	}, nil
}

// controlHelpAccount picks the first online account, falling back to the first
// configured route. GroupID stays zero: the help page is the private-session
// view and never exposes group members or group-scoped settings.
func (a *App) controlHelpAccount() int64 {
	var fallback int64
	for _, account := range a.controlAccounts() {
		if fallback == 0 {
			fallback = account.AccountID
		}
		if account.Online {
			return account.AccountID
		}
	}
	return fallback
}

const (
	controlBackgroundMaxDraws   = 3
	controlBackgroundRetryLimit = 50 * time.Millisecond
)

// controlBackground returns one full-resolution validated image from the
// shared fortune/sign illustration provider. Fast local draws retry briefly to
// avoid showing the exact same picture twice in a row; remote draws stop on
// the first valid image so a click never fans out multiple upstream requests.
func (a *App) controlBackground(ctx context.Context) ([]byte, string, error) {
	if a == nil || a.illustration == nil {
		return nil, "", errors.New("illustration provider is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	accountID, groupID := a.controlBackgroundScope()
	lastID := a.currentLastBackgroundID()
	started := time.Now()
	var chosen logier.Illustration
	for attempt := 0; attempt < controlBackgroundMaxDraws; attempt++ {
		picture, err := a.illustration.Illustration(ctx, logier.IllustrationRequest{
			Kind:      "control",
			AccountID: accountID,
			GroupID:   groupID,
		})
		if err != nil {
			if len(chosen.Data) > 0 {
				break
			}
			return nil, "", err
		}
		chosen = picture
		if lastID == "" || chosen.ID == "" || chosen.ID != lastID || time.Since(started) > controlBackgroundRetryLimit {
			break
		}
	}
	data, mediaType := chosen.OriginalImage()
	if len(data) == 0 {
		return nil, "", errors.New("empty illustration payload")
	}
	if chosen.ID != "" {
		a.setLastBackgroundID(chosen.ID)
	}
	return data, mediaType, nil
}

func (a *App) controlBackgroundScope() (int64, int64) {
	var accountID int64
	for _, account := range a.controlAccounts() {
		if accountID == 0 {
			accountID = account.AccountID
		}
		if account.Online {
			accountID = account.AccountID
			break
		}
	}
	var groupID int64
	if a.settings != nil {
		if layers, ok := a.settings.Layers(logier.IllustrationConfigID); ok {
			groupID = controlBackgroundGroupID(layers.Groups, accountID)
		}
	}
	return accountID, groupID
}

// controlBackgroundGroupID picks the synthetic group view used by the control
// backdrop. A synthetic id is only needed when the operator configured a
// default layer (plain "default" or "<account>:default"): groupID > 0 makes
// Snapshot.View apply those layers, while the id is chosen to collide with no
// real group override.
func controlBackgroundGroupID(groups map[string]map[string]any, accountID int64) int64 {
	if len(groups) == 0 {
		return 0
	}
	_, hasDefault := groups["default"]
	hasAccountDefault := accountID > 0 && hasControlLayerKey(groups, fmt.Sprintf("%d:default", accountID))
	if !hasDefault && !hasAccountDefault {
		return 0
	}
	return nextUnusedControlGroupID(groups, accountID)
}

func hasControlLayerKey(groups map[string]map[string]any, key string) bool {
	_, ok := groups[key]
	return ok
}

func nextUnusedControlGroupID(groups map[string]map[string]any, accountID int64) int64 {
	for candidate := int64(1); candidate < 10000; candidate++ {
		if hasControlLayerKey(groups, strconv.FormatInt(candidate, 10)) {
			continue
		}
		if accountID > 0 && hasControlLayerKey(groups, fmt.Sprintf("%d:%d", accountID, candidate)) {
			continue
		}
		return candidate
	}
	return 0
}

func (a *App) currentLastBackgroundID() string {
	a.backgroundMu.Lock()
	defer a.backgroundMu.Unlock()
	return a.lastBackgroundID
}

func (a *App) setLastBackgroundID(id string) {
	a.backgroundMu.Lock()
	a.lastBackgroundID = id
	a.backgroundMu.Unlock()
}

// probeRender performs a bounded GET of the go-render liveness endpoint. The
// control plane reports only ok/latency; the error text never leaves this
// method, so an internal address cannot leak through /api/overview.
func (a *App) probeRender(ctx context.Context) error {
	if strings.TrimSpace(a.renderURL) == "" {
		return errors.New("render endpoint is not configured")
	}
	client := a.probeClient
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Second}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(a.renderURL, "/")+"/healthz", nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4<<10))
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("render health check returned %d", response.StatusCode)
	}
	return nil
}

// controlSystemConfig is the whitelisted read-only core configuration view.
// Every entry requires a restart; plugin settings are the only hot-reloaded
// values and they live under /api/plugins/{id}/config instead.
func (a *App) controlSystemConfig() []control.SystemEntry {
	cfg := a.cfg
	configuredSettings := len(cfg.Plugins.Settings)
	if a.settings != nil {
		configuredSettings = a.settings.Snapshot().PluginCount()
	}
	entries := []control.SystemEntry{
		{Key: "control.enabled", Value: cfg.Control.Enabled, RestartRequired: true, Description: "内置控制面开关"},
		{Key: "control.listen", Value: cfg.Control.EffectiveListen(), RestartRequired: true, Description: "控制面监听地址（仅回环）"},
		{Key: "control.token", Value: maskedSetting(cfg.Control.Token), Secret: true, RestartRequired: true, Description: "控制面登录密钥"},
		{Key: "log.level", Value: cfg.Log.Level, RestartRequired: true, Description: "日志级别"},
		{Key: "debug.enabled", Value: cfg.Debug.Enabled, RestartRequired: true, Description: "调试回复开关"},
		{Key: "onebot.url", Value: maskEndpoint(cfg.OneBot.URL), RestartRequired: true, Description: "OneBot 正向连接地址"},
		{Key: "onebot.access_token", Value: maskedSetting(cfg.OneBot.AccessToken), Secret: true, RestartRequired: true, Description: "OneBot 访问凭据"},
		{Key: "onebot.connections", Value: len(cfg.OneBot.Connections()), RestartRequired: true, Description: "配置的 OneBot 连接数"},
		{Key: "onebot.default_account", Value: maskedAccount(cfg.OneBot.DefaultAccount), RestartRequired: true, Description: "无账号发送的默认账号"},
		{Key: "onebot.reverse_ws.enabled", Value: cfg.OneBot.ReverseWS.Enabled, RestartRequired: true, Description: "反向 WebSocket 开关"},
		{Key: "onebot.reverse_ws.listen", Value: cfg.OneBot.ReverseWS.EffectiveListen(), RestartRequired: true, Description: "反向 WebSocket 监听地址"},
		{Key: "onebot.reverse_ws.path", Value: cfg.OneBot.ReverseWS.EffectivePath(), RestartRequired: true, Description: "反向 WebSocket 路径"},
		{Key: "onebot.reverse_ws.access_token", Value: maskedSetting(cfg.OneBot.ReverseWS.AccessToken), Secret: true, RestartRequired: true, Description: "反向 WebSocket 访问凭据"},
		{Key: "render.url", Value: maskEndpoint(cfg.Render.URL), RestartRequired: true, Description: "go-render 服务地址"},
		{Key: "render.timeout", Value: cfg.Render.Timeout.String(), RestartRequired: true, Description: "渲染请求超时"},
		{Key: "render.max_retries", Value: cfg.Render.MaxRetries, RestartRequired: true, Description: "渲染重试次数"},
		{Key: "render.max_concurrent", Value: cfg.Render.MaxConcurrent, RestartRequired: true, Description: "渲染并发上限"},
		{Key: "render.auth_token", Value: maskedSetting(cfg.Render.AuthToken), Secret: true, RestartRequired: true, Description: "go-render 访问凭据"},
		{Key: "storage.backend", Value: cfg.Storage.BackendKind(), RestartRequired: true, Description: "插件状态存储后端"},
		{Key: "storage.path", Value: maskedSetting(cfg.Storage.Path), Secret: true, RestartRequired: true, Description: "SQLite 数据文件"},
		{Key: "observability.status_addr", Value: cfg.Observability.StatusAddr, RestartRequired: true, Description: "只读状态端点监听地址"},
		{Key: "dispatch.max_concurrent", Value: cfg.Dispatch.MaxConcurrent, RestartRequired: true, Description: "事件处理并发上限"},
		{Key: "dispatch.queue_size", Value: cfg.Dispatch.QueueSize, RestartRequired: true, Description: "事件队列容量"},
		{Key: "dispatch.handler_timeout", Value: cfg.Dispatch.HandlerTimeout.String(), RestartRequired: true, Description: "单事件处理超时"},
		{Key: "plugins.masters", Value: len(cfg.Plugins.Masters), RestartRequired: true, Description: "配置了主人的账号数"},
		{Key: "plugins.masters.users", Value: masterUserCount(cfg.Plugins.Masters), RestartRequired: true, Description: "主人用户总数"},
		{Key: "plugins.allow_users", Value: len(cfg.Plugins.AllowUsers), RestartRequired: true, Description: "用户白名单数量"},
		{Key: "plugins.deny_users", Value: len(cfg.Plugins.DenyUsers), RestartRequired: true, Description: "用户黑名单数量"},
		{Key: "plugins.allow_groups", Value: len(cfg.Plugins.AllowGroups), RestartRequired: true, Description: "群白名单数量"},
		{Key: "plugins.deny_groups", Value: len(cfg.Plugins.DenyGroups), RestartRequired: true, Description: "群黑名单数量"},
		{Key: "plugins.allowed_capabilities", Value: capabilityStrings(cfg.Plugins.AllowedCapabilities), RestartRequired: true, Description: "能力白名单"},
		{Key: "plugins.emoji_library_root", Value: maskedSetting(cfg.Plugins.EmojiLibraryRoot), Secret: true, RestartRequired: true, Description: "默认表情图库目录"},
		{Key: "plugins.settings", Value: configuredSettings, RestartRequired: false, Description: "已配置插件设置数量（热生效走插件配置接口）"},
	}
	return entries
}

func maskedSetting(value string) string {
	if strings.TrimSpace(value) == "" {
		return ""
	}
	return "***"
}

// maskEndpoint keeps the endpoint shape useful for diagnostics while removing
// embedded credentials and query parameters. A token accidentally placed in a
// OneBot or render URL must not reach the control API.
func maskEndpoint(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "***"
	}
	if parsed.User != nil {
		parsed.User = url.User("***")
	}
	if parsed.RawQuery != "" {
		parsed.RawQuery = "***"
	}
	return parsed.String()
}

func maskedAccount(accountID int64) string {
	if accountID <= 0 {
		return ""
	}
	return control.MaskAccountID(accountID)
}

func masterUserCount(masters map[int64][]int64) int {
	total := 0
	for _, users := range masters {
		total += len(users)
	}
	return total
}

func capabilityStrings(capabilities []sdk.Capability) []string {
	result := make([]string, len(capabilities))
	for i, capability := range capabilities {
		result[i] = string(capability)
	}
	return result
}
