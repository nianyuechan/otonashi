package plugin

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// Manager owns plugin registration, lifecycle, and rule dispatch.
type Manager struct {
	lifecycleMu        sync.Mutex
	mu                 sync.RWMutex
	plugins            []*registeredPlugin
	sender             message.Sender
	querier            sdk.Querier
	renderer           sdk.Renderer
	webpage            sdk.WebpageInspector
	triggerStats       *TriggerStats
	logger             *slog.Logger
	run                *managerRun
	order              uint64
	policy             policyState
	stores             StoreProvider
	configs            *pluginconfig.Registry
	now                func() time.Time
	stopTimeout        time.Duration
	cooldownMu         sync.Mutex
	cooldowns          map[string]time.Time
	cooldownSweep      time.Time
	cooldownMaxEntries int
	cooldownEvicted    uint64
	cooldownExpired    uint64
}

// defaultMaxCooldownEntries bounds the per-manager cooldown table so a burst of
// distinct subjects during one cooldown window cannot grow it without bound.
const defaultMaxCooldownEntries = 4096

// CooldownStats is a read-only snapshot of the manager cooldown table.
type CooldownStats struct {
	ActiveEntries int
	Evictions     uint64
	Expirations   uint64
}

// Options configures plugin admission and event filtering.
type Options struct {
	Policy sdk.Policy
	Now    func() time.Time
	Stores StoreProvider
	Config *pluginconfig.Registry
	// StopTimeout bounds the drain of a plugin's active handlers, tasks and
	// Stop hook when the caller's context has no deadline. Zero uses
	// DefaultShutdownTimeout. A caller-supplied deadline always wins.
	StopTimeout time.Duration
	// Querier is the adapter-supplied read-only query backend. Nil is allowed:
	// plugin queries then fail with sdk.ErrQueryUnavailable instead of panicking.
	Querier sdk.Querier
	// Render is the core-supplied render backend. Nil is allowed: plugin
	// renders then fail with sdk.ErrRenderUnavailable instead of panicking.
	Render sdk.Renderer
	// Webpage is the core-supplied webpage inspection backend. Nil is allowed:
	// plugins then fail with sdk.ErrWebpageUnavailable.
	Webpage sdk.WebpageInspector
	// TriggerStats records per-plugin/per-rule dispatch outcomes. Nil disables
	// collection entirely (the bench assembly does this), so the hot path keeps
	// a single nil check.
	TriggerStats *TriggerStats
}

type policyState struct {
	masters             map[int64]map[int64]struct{}
	allowedCapabilities map[sdk.Capability]struct{}
	allowUsers          map[int64]struct{}
	denyUsers           map[int64]struct{}
	allowGroups         map[int64]struct{}
	denyGroups          map[int64]struct{}
	cooldown            time.Duration
}

type registeredPlugin struct {
	plugin     sdk.Plugin
	descriptor sdk.Descriptor
	rules      []registeredRule
	tasks      []registeredTask
	order      uint64
	accept     sdk.AcceptFunc
	run        *pluginRun
}

type registeredTask struct {
	task   sdk.Task
	handle sdk.TaskFunc
}

type registeredRule struct {
	rule    sdk.Rule
	pattern *regexp.Regexp
	handle  sdk.HandlerFunc
}

// New creates a plugin manager backed by the given message sender.
func New(sender message.Sender, logger *slog.Logger) *Manager {
	return NewWithOptions(sender, logger, Options{})
}

// NewWithOptions creates a manager with plugin policy and deterministic clock
// injection for cooldown tests.
func NewWithOptions(sender message.Sender, logger *slog.Logger, options Options) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	configs := options.Config
	if configs == nil {
		configs, _ = pluginconfig.New(nil)
	}
	stopTimeout := options.StopTimeout
	if stopTimeout <= 0 {
		stopTimeout = DefaultShutdownTimeout
	}
	return &Manager{
		sender:             sender,
		querier:            options.Querier,
		renderer:           options.Render,
		webpage:            options.Webpage,
		triggerStats:       options.TriggerStats,
		logger:             logger,
		policy:             newPolicyState(options.Policy),
		stores:             options.Stores,
		configs:            configs,
		now:                now,
		stopTimeout:        stopTimeout,
		cooldowns:          make(map[string]time.Time),
		cooldownMaxEntries: defaultMaxCooldownEntries,
	}
}

// Register validates and registers a plugin before the event stream starts.
func (m *Manager) Register(p sdk.Plugin) error {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	m.mu.RLock()
	running := m.run != nil && !runFinished(m.run)
	m.mu.RUnlock()
	if running {
		return fmt.Errorf("plugin manager is running or stopping")
	}
	registered, err := m.prepare(p)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.plugins = append(m.plugins, registered)
	m.sortPlugins()
	return nil
}

// prepare is serialized by lifecycleMu. Plugin callbacks run without mu so
// existing event dispatch is unaffected by a slow registration callback.
func (m *Manager) prepare(p sdk.Plugin) (registered *registeredPlugin, err error) {
	pluginID := ""
	defer func() {
		if r := recover(); r != nil {
			m.logger.Error("plugin registration panicked", "plugin", pluginID, "panic", r, "stack", string(debug.Stack()))
			registered, err = nil, fmt.Errorf("plugin registration panicked")
		}
	}()
	if p == nil {
		return nil, fmt.Errorf("plugin is nil")
	}
	descriptor := p.Descriptor()
	pluginID = descriptor.ID
	if strings.TrimSpace(descriptor.ID) == "" {
		return nil, fmt.Errorf("plugin id is required")
	}
	if strings.TrimSpace(descriptor.Version) == "" {
		return nil, fmt.Errorf("plugin %q version is required", descriptor.ID)
	}
	if err := m.policy.validateCapabilities(descriptor.Capabilities); err != nil {
		return nil, fmt.Errorf("plugin %q: %w", descriptor.ID, err)
	}

	m.mu.RLock()
	for _, existing := range m.plugins {
		if existing.descriptor.ID == descriptor.ID {
			m.mu.RUnlock()
			return nil, fmt.Errorf("plugin %q is already registered", descriptor.ID)
		}
	}
	m.mu.RUnlock()

	descriptor.Events = append([]string(nil), descriptor.Events...)
	descriptor.Capabilities = append([]sdk.Capability(nil), descriptor.Capabilities...)
	registered = &registeredPlugin{plugin: p, descriptor: descriptor, order: m.order}
	m.order++
	router := &pluginRouter{rules: &registered.rules, tasks: &registered.tasks, accept: &registered.accept}
	if err := p.Register(router); err != nil {
		return nil, fmt.Errorf("register plugin %q: %w", descriptor.ID, err)
	}
	return registered, nil
}

// sortPlugins is called with mu held.
func (m *Manager) sortPlugins() {
	sort.SliceStable(m.plugins, func(i, j int) bool {
		if m.plugins[i].descriptor.Priority != m.plugins[j].descriptor.Priority {
			return m.plugins[i].descriptor.Priority < m.plugins[j].descriptor.Priority
		}
		return m.plugins[i].order < m.plugins[j].order
	})
}

func newPolicyState(policy sdk.Policy) policyState {
	masters := make(map[int64]map[int64]struct{}, len(policy.Masters))
	for account, users := range policy.Masters {
		masters[account] = toIntSet(users)
	}
	return policyState{
		masters:             masters,
		allowedCapabilities: toSet(policy.AllowedCapabilities),
		allowUsers:          toIntSet(policy.AllowUsers),
		denyUsers:           toIntSet(policy.DenyUsers),
		allowGroups:         toIntSet(policy.AllowGroups),
		denyGroups:          toIntSet(policy.DenyGroups),
		cooldown:            policy.Cooldown,
	}
}

func toSet(values []sdk.Capability) map[sdk.Capability]struct{} {
	result := make(map[sdk.Capability]struct{}, len(values))
	for _, value := range values {
		result[value] = struct{}{}
	}
	return result
}

func toIntSet(values []int64) map[int64]struct{} {
	result := make(map[int64]struct{}, len(values))
	for _, value := range values {
		result[value] = struct{}{}
	}
	return result
}

func (p policyState) validateCapabilities(capabilities []sdk.Capability) error {
	if len(p.allowedCapabilities) == 0 {
		return nil
	}
	for _, capability := range capabilities {
		if _, ok := p.allowedCapabilities[capability]; !ok {
			return fmt.Errorf("capability %q is not allowed by policy", capability)
		}
	}
	return nil
}

func declaresStorage(capabilities []sdk.Capability) bool {
	return declaresCapability(capabilities, sdk.CapabilityStorage)
}

func declaresCapability(capabilities []sdk.Capability, want sdk.Capability) bool {
	for _, capability := range capabilities {
		if capability == want {
			return true
		}
	}
	return false
}

func (p policyState) allowsEvent(evt *event.Event) bool {
	if _, denied := p.denyUsers[evt.UserID]; denied && evt.UserID != 0 {
		return false
	}
	if evt.GroupID != 0 {
		if _, denied := p.denyGroups[evt.GroupID]; denied {
			return false
		}
	}
	if len(p.allowUsers) > 0 {
		if _, allowed := p.allowUsers[evt.UserID]; !allowed {
			return false
		}
	}
	if len(p.allowGroups) > 0 {
		if _, allowed := p.allowGroups[evt.GroupID]; !allowed {
			return false
		}
	}
	return true
}

// RunningPluginIDs returns a sorted copy of the ids of plugins whose runtime
// generation is alive: registered, started, not stopping. It is a read-only
// observation surface for the status endpoint and contains no configuration,
// credentials, or storage content.
func (m *Manager) RunningPluginIDs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]string, 0, len(m.plugins))
	for _, p := range m.plugins {
		run := p.run
		if run == nil || !run.ready || run.stopping || run.ctx.Err() != nil {
			continue
		}
		ids = append(ids, p.descriptor.ID)
	}
	sort.Strings(ids)
	return ids
}

// RunningPluginCount returns the number of plugins currently loaded and
// running. It matches len(RunningPluginIDs()) at the same instant.
func (m *Manager) RunningPluginCount() int {
	return len(m.RunningPluginIDs())
}

// PluginRunning reports whether pluginID is registered and its runtime
// generation is alive. It is the single predicate shared by the status and
// control views, so "running" cannot mean two different things.
func (m *Manager) PluginRunning(pluginID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, p := range m.plugins {
		if p.descriptor.ID != pluginID {
			continue
		}
		run := p.run
		return run != nil && run.ready && !run.stopping && run.ctx.Err() == nil
	}
	return false
}

// PluginInfo is one read-only catalogue entry: descriptor metadata plus the
// rules and task count registered by the plugin. It contains no handler,
// setting value, credential or event payload. Running reports the same
// generation predicate as RunningPluginIDs.
type PluginInfo struct {
	ID           string
	Version      string
	Description  string
	Priority     int
	Capabilities []sdk.Capability
	Running      bool
	Rules        []RuleInfo
	Tasks        int
}

// PluginInfos returns every registered plugin, running or not, in dispatch
// order. Rules hold only static metadata copied from the descriptors.
func (m *Manager) PluginInfos() []PluginInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	infos := make([]PluginInfo, 0, len(m.plugins))
	for _, p := range m.plugins {
		run := p.run
		info := PluginInfo{
			ID: p.descriptor.ID, Version: p.descriptor.Version,
			Description: p.descriptor.Description, Priority: p.descriptor.Priority,
			Capabilities: append([]sdk.Capability(nil), p.descriptor.Capabilities...),
			Running:      run != nil && run.ready && !run.stopping && run.ctx.Err() == nil,
			Tasks:        len(p.tasks),
			Rules:        make([]RuleInfo, 0, len(p.rules)),
		}
		description := p.descriptor.Description
		if strings.TrimSpace(description) == "" {
			description = p.descriptor.ID
		}
		info.Description = description
		for _, rule := range p.rules {
			ruleDescription := rule.rule.Description
			if strings.TrimSpace(ruleDescription) == "" {
				ruleDescription = rule.rule.ID
			}
			info.Rules = append(info.Rules, RuleInfo{
				PluginID: p.descriptor.ID, PluginDescription: description, PluginPriority: p.descriptor.Priority,
				RuleID: rule.rule.ID, Description: ruleDescription, Event: rule.rule.Event,
				Pattern: rule.rule.Pattern, Permission: rule.rule.Permission,
			})
		}
		infos = append(infos, info)
	}
	return infos
}

// PluginInfoByID returns the catalogue entry for one registered plugin, even
// before the manager has started. Unknown ids report false.
func (m *Manager) PluginInfoByID(pluginID string) (PluginInfo, bool) {
	for _, info := range m.PluginInfos() {
		if info.ID == pluginID {
			return info, true
		}
	}
	return PluginInfo{}, false
}

// RuleInfo is a read-only snapshot of one registered rule on a running plugin.
// It contains only static metadata: no handler, settings, credential, or event
// payload. The built-in help menu consumes this rather than hard-coding a
// catalogue in the core.
type RuleInfo struct {
	PluginID          string
	PluginDescription string
	PluginPriority    int
	RuleID            string
	Description       string
	Event             string
	Pattern           string
	Permission        sdk.Permission
}

// RuleInfos returns rules of plugins whose runtime generation is alive, in
// dispatch order (plugin priority, then registration order; rule registration
// order within a plugin). The returned strings are copies of the descriptor
// metadata, so callers cannot mutate manager state.
func (m *Manager) RuleInfos() []RuleInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]RuleInfo, 0)
	for _, p := range m.plugins {
		run := p.run
		if run == nil || !run.ready || run.stopping || run.ctx.Err() != nil {
			continue
		}
		description := p.descriptor.Description
		if strings.TrimSpace(description) == "" {
			description = p.descriptor.ID
		}
		for _, rule := range p.rules {
			ruleDescription := rule.rule.Description
			if strings.TrimSpace(ruleDescription) == "" {
				ruleDescription = rule.rule.ID
			}
			result = append(result, RuleInfo{
				PluginID:          p.descriptor.ID,
				PluginDescription: description,
				PluginPriority:    p.descriptor.Priority,
				RuleID:            rule.rule.ID,
				Description:       ruleDescription,
				Event:             rule.rule.Event,
				Pattern:           rule.rule.Pattern,
				Permission:        rule.rule.Permission,
			})
		}
	}
	return result
}

func (m *Manager) takeCooldown(pluginID, ruleID string, evt *event.Event, duration time.Duration) bool {
	subject := fmt.Sprintf("a:%d:u:%d", evt.SelfID, evt.UserID)
	if evt.GroupID != 0 {
		subject = fmt.Sprintf("a:%d:g:%d:u:%d", evt.SelfID, evt.GroupID, evt.UserID)
	}
	key := pluginID + "\x00" + ruleID + "\x00" + subject
	now := m.now()
	m.cooldownMu.Lock()
	defer m.cooldownMu.Unlock()
	if m.cooldowns == nil {
		m.cooldowns = make(map[string]time.Time)
	}
	if now.Sub(m.cooldownSweep) >= time.Minute {
		m.sweepExpiredCooldownsLocked(now)
		m.cooldownSweep = now
	}
	if until, ok := m.cooldowns[key]; ok {
		if until.After(now) {
			return false
		}
		// Drop the expired entry before re-inserting it so its old deadline
		// cannot survive or be mistaken for a live cooldown.
		delete(m.cooldowns, key)
		m.cooldownExpired++
	}
	if len(m.cooldowns) >= m.cooldownLimitLocked() {
		m.sweepExpiredCooldownsLocked(now)
		for len(m.cooldowns) >= m.cooldownLimitLocked() {
			if !m.evictEarliestCooldownLocked() {
				break
			}
		}
	}
	m.cooldowns[key] = now.Add(duration)
	return true
}

// cooldownLimitLocked resolves the table bound. A non-positive value falls back
// to the process default so tests can shrink the table without disabling it.
func (m *Manager) cooldownLimitLocked() int {
	if m.cooldownMaxEntries <= 0 {
		return defaultMaxCooldownEntries
	}
	return m.cooldownMaxEntries
}

// sweepExpiredCooldownsLocked removes every expired cooldown and counts each
// removal as an expiration.
func (m *Manager) sweepExpiredCooldownsLocked(now time.Time) {
	for staleKey, until := range m.cooldowns {
		if !until.After(now) {
			delete(m.cooldowns, staleKey)
			m.cooldownExpired++
		}
	}
}

// evictEarliestCooldownLocked removes the entry whose deadline is earliest.
// Ties break on the key so tests and diagnostics stay deterministic.
func (m *Manager) evictEarliestCooldownLocked() bool {
	var victim string
	var earliest time.Time
	found := false
	for key, until := range m.cooldowns {
		if !found || until.Before(earliest) || (until.Equal(earliest) && key < victim) {
			victim, earliest, found = key, until, true
		}
	}
	if !found {
		return false
	}
	delete(m.cooldowns, victim)
	m.cooldownEvicted++
	return true
}

// CooldownStats reports the live cooldown entry count and cumulative eviction
// and expiration counters. It only reads state under the cooldown lock; it
// never starts a background sweep.
func (m *Manager) CooldownStats() CooldownStats {
	if m == nil {
		return CooldownStats{}
	}
	m.cooldownMu.Lock()
	defer m.cooldownMu.Unlock()
	now := m.now()
	active := 0
	for _, until := range m.cooldowns {
		if until.After(now) {
			active++
		}
	}
	return CooldownStats{
		ActiveEntries: active,
		Evictions:     m.cooldownEvicted,
		Expirations:   m.cooldownExpired,
	}
}

type pluginRouter struct {
	rules  *[]registeredRule
	tasks  *[]registeredTask
	accept *sdk.AcceptFunc
}

func (r *pluginRouter) Accept(handler sdk.AcceptFunc) error {
	if handler == nil || *r.accept != nil {
		return fmt.Errorf("accept requires one non-nil handler per plugin")
	}
	*r.accept = handler
	return nil
}

func (r *pluginRouter) Task(task sdk.Task, handler sdk.TaskFunc) error {
	if strings.TrimSpace(task.ID) == "" || task.Every < 0 || handler == nil {
		return fmt.Errorf("task requires an id, non-negative interval, and handler")
	}
	for _, existing := range *r.tasks {
		if existing.task.ID == task.ID {
			return fmt.Errorf("task %q is already registered", task.ID)
		}
	}
	*r.tasks = append(*r.tasks, registeredTask{task: task, handle: handler})
	return nil
}

func (r *pluginRouter) Rule(rule sdk.Rule, handler sdk.HandlerFunc) error {
	switch rule.Permission {
	case "", sdk.PermissionAll, sdk.PermissionMaster, sdk.PermissionOwner, sdk.PermissionAdmin:
	default:
		return fmt.Errorf("rule %q has unknown permission %q", rule.ID, rule.Permission)
	}
	if strings.TrimSpace(rule.ID) == "" {
		return fmt.Errorf("rule id is required")
	}
	if rule.Event != "" && strings.TrimSpace(rule.Event) == "" {
		return fmt.Errorf("rule %q event cannot consist only of whitespace", rule.ID)
	}
	if handler == nil {
		return fmt.Errorf("rule %q handler is nil", rule.ID)
	}
	for _, existing := range *r.rules {
		if existing.rule.ID == rule.ID {
			return fmt.Errorf("rule %q is already registered", rule.ID)
		}
	}
	var pattern *regexp.Regexp
	switch rule.Engine {
	case sdk.RegexRE2:
		if rule.Pattern != "" {
			compiled, err := regexp.Compile(rule.Pattern)
			if err != nil {
				return fmt.Errorf("compile rule %q pattern: %w", rule.ID, err)
			}
			pattern = compiled
		}
	default:
		return fmt.Errorf("rule %q has unknown regex engine %d", rule.ID, rule.Engine)
	}
	*r.rules = append(*r.rules, registeredRule{rule: rule, pattern: pattern, handle: handler})
	return nil
}

func matchesEvent(ruleEvent string, evt *event.Event) bool {
	if ruleEvent == "" {
		return true
	}
	if evt == nil {
		return false
	}
	// 规则事件串形如 "<post_type>"、"<post_type>.<sub_kind>"，可选第三段
	// "<sub_type>"（如 message.group.normal）。sub_kind 按事件类别取
	// message_type / notice_type / request_type / meta_event_type。
	parts := strings.Split(ruleEvent, ".")
	if len(parts) == 0 || len(parts) > 3 || parts[0] != evt.PostType {
		return false
	}
	if len(parts) == 1 {
		return true
	}
	if parts[1] == "" || parts[1] != eventSubKind(evt) {
		return false
	}
	if len(parts) == 2 {
		return true
	}
	return parts[2] != "" && parts[2] == evt.SubType
}

func eventSubKind(evt *event.Event) string {
	switch evt.PostType {
	case "notice":
		return evt.NoticeType
	case "request":
		return evt.RequestType
	case "meta_event":
		return evt.MetaEventType
	default:
		return evt.MessageType
	}
}

func matchesPattern(pattern *regexp.Regexp, evt *sdk.Event) bool {
	if pattern == nil {
		return true
	}
	// 非消息事件没有文本段；带 Pattern 的规则不得因空串而误命中 notice、
	// request 或 meta_event（正则如 ".*" / "^$" 会匹配空串）。
	if evt == nil || evt.PostType != "message" {
		return false
	}
	var text strings.Builder
	for _, segment := range evt.Message {
		if segment.Type != "text" {
			continue
		}
		if value, ok := segment.Data["text"].(string); ok {
			text.WriteString(value)
		}
	}
	// A tapped @mention leaves a leading space in the first text segment, so
	// "@某人 #签到" would otherwise fail every ^# rule. Only the matching view
	// is trimmed; evt.Message itself is never rewritten.
	return pattern.MatchString(strings.TrimSpace(text.String()))
}

// bindRunContext derives a context that also ends when the plugin generation
// (run) ends. A plugin that passes context.Background() to Sender or Query
// must still have its in-flight adapter calls canceled by Unload/Stop, not
// only rejected at admission. The returned cleanup releases the AfterFunc
// registration and the derived cancel func.
func bindRunContext(ctx context.Context, run *pluginRun) (context.Context, func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if run == nil || run.ctx.Err() != nil {
		return nil, nil, sdk.ErrNotRunning
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	bound, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(run.ctx, cancel)
	if run.ctx.Err() != nil {
		cancel()
	}
	cleanup := func() {
		stop()
		cancel()
	}
	return bound, cleanup, nil
}

// scopedSender 把适配器 Sender 绑定到某个插件的一次运行代次：
//   - 插件停止、卸载或管理器关闭后，run.ctx 已取消，任何调用返回
//     sdk.ErrNotRunning（与 Handler/Task 的代次校验同一判据）；
//   - 撤回（delete_msg）是破坏性动作，插件未声明 CapabilityMessages 时返回
//     sdk.ErrCapabilityRequired。SendMessage 不做逐调用门控：能力白名单仍在
//     注册时生效，收紧发送需要单独的破坏性变更（见 ADR 0008）。
type scopedSender struct {
	sender   message.Sender
	run      *pluginRun
	pluginID string
	messages bool
	// accountID is the account bound to an event-scoped Context. It is zero for
	// TaskContext and other accountless senders, where AccountID in Outgoing (or
	// the application's default account) decides the route.
	accountID int64
}

func (s scopedSender) SendMessage(ctx context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	if err := s.checkAlive(); err != nil {
		return sdk.SendResult{}, err
	}
	if s.sender == nil {
		return sdk.SendResult{}, fmt.Errorf("message sender is unavailable")
	}
	bound, cleanup, err := bindRunContext(ctx, s.run)
	if err != nil {
		return sdk.SendResult{}, err
	}
	defer cleanup()
	accountID := outgoing.AccountID
	if accountID == 0 {
		accountID = s.accountID
	}
	segments := make([]message.Segment, len(outgoing.Message))
	for i, segment := range outgoing.Message {
		segments[i] = message.Segment{Type: segment.Type, Data: segment.Data}
	}
	wire := message.Outgoing{
		MessageType: outgoing.MessageType,
		UserID:      outgoing.UserID,
		GroupID:     outgoing.GroupID,
		Message:     segments,
		AccountID:   accountID,
	}
	var result message.Result
	if router, ok := s.sender.(message.AccountSender); ok {
		result, err = router.SendMessageForAccount(bound, accountID, wire)
	} else {
		result, err = s.sender.SendMessage(bound, wire)
	}
	if err != nil {
		return sdk.SendResult{}, err
	}
	return sdk.SendResult{MessageID: result.MessageID}, nil
}

func (s scopedSender) DeleteMessage(ctx context.Context, messageID int64) error {
	if err := s.checkAlive(); err != nil {
		return err
	}
	if !s.messages {
		return fmt.Errorf("%w: plugin %q must declare the %s capability to delete messages",
			sdk.ErrCapabilityRequired, s.pluginID, sdk.CapabilityMessages)
	}
	if s.sender == nil {
		return fmt.Errorf("message sender is unavailable")
	}
	bound, cleanup, err := bindRunContext(ctx, s.run)
	if err != nil {
		return err
	}
	defer cleanup()
	if router, ok := s.sender.(message.AccountSender); ok {
		return router.DeleteMessageForAccount(bound, s.accountID, messageID)
	}
	return s.sender.DeleteMessage(bound, messageID)
}

func (s scopedSender) SendForwardMessage(ctx context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	if err := s.checkAlive(); err != nil {
		return sdk.SendResult{}, err
	}
	if s.sender == nil {
		return sdk.SendResult{}, fmt.Errorf("message sender is unavailable")
	}
	bound, cleanup, err := bindRunContext(ctx, s.run)
	if err != nil {
		return sdk.SendResult{}, err
	}
	defer cleanup()
	accountID := outgoing.AccountID
	if accountID == 0 {
		accountID = s.accountID
	}
	wire := message.Outgoing{
		MessageType: outgoing.MessageType,
		UserID:      outgoing.UserID,
		GroupID:     outgoing.GroupID,
		Message:     sdkSegments(outgoing.Message),
		AccountID:   accountID,
	}
	var result message.Result
	if router, ok := s.sender.(message.AccountForwardSender); ok {
		result, err = router.SendForwardMessageForAccount(bound, accountID, wire)
	} else if forward, ok := s.sender.(message.ForwardSender); ok {
		result, err = forward.SendForwardMessage(bound, wire)
	} else {
		return sdk.SendResult{}, fmt.Errorf("%w: forward messages", sdk.ErrCapabilityRequired)
	}
	if err != nil {
		return sdk.SendResult{}, err
	}
	return sdk.SendResult{MessageID: result.MessageID}, nil
}

func (s scopedSender) SendPoke(ctx context.Context, poke sdk.Poke) error {
	if err := s.checkAlive(); err != nil {
		return err
	}
	if s.sender == nil {
		return fmt.Errorf("message sender is unavailable")
	}
	if poke.UserID <= 0 {
		return fmt.Errorf("poke requires a positive user id")
	}
	bound, cleanup, err := bindRunContext(ctx, s.run)
	if err != nil {
		return err
	}
	defer cleanup()
	accountID := poke.AccountID
	if accountID == 0 {
		accountID = s.accountID
	}
	target := message.Poke{UserID: poke.UserID, GroupID: poke.GroupID}
	if router, ok := s.sender.(message.AccountPokeSender); ok {
		return router.SendPokeForAccount(bound, accountID, target)
	}
	if poker, ok := s.sender.(message.PokeSender); ok {
		return poker.SendPoke(bound, target)
	}
	return fmt.Errorf("%w: poke", sdk.ErrCapabilityRequired)
}

func sdkSegments(segments []sdk.Segment) []message.Segment {
	result := make([]message.Segment, len(segments))
	for i, segment := range segments {
		result[i] = message.Segment{Type: segment.Type, Data: segment.Data}
	}
	return result
}

func (s scopedSender) checkAlive() error {
	if s.run == nil || s.run.ctx.Err() != nil {
		return sdk.ErrNotRunning
	}
	return nil
}

// senderFor 为一次插件代次构造发送器；accountID 来自事件的 SelfID，
// 对无事件上下文（任务）为 0。capabilities 来自插件描述符。
func (m *Manager) senderFor(run *pluginRun, plugin *registeredPlugin, accountID int64) scopedSender {
	return scopedSender{
		sender: m.sender, run: run, pluginID: plugin.descriptor.ID,
		messages:  declaresCapability(plugin.descriptor.Capabilities, sdk.CapabilityMessages),
		accountID: accountID,
	}
}

// AccountQuerier is the optional multi-account query extension of Querier.
// accountID selects the OneBot account explicitly; zero asks the backing
// router for its default account. The interface is deliberately internal: it
// is a core-to-adapter contract, not a new plugin-visible Querier method.
type AccountQuerier interface {
	sdk.Querier
	GetLoginInfoForAccount(context.Context, int64) (sdk.LoginInfo, error)
	GetMessageForAccount(context.Context, int64, int64) (sdk.MessageRecord, error)
	GetGroupMemberInfoForAccount(context.Context, int64, int64, int64) (sdk.GroupMemberInfo, error)
}

// AccountGroupMemberLister is the optional account-aware form of
// GroupMemberLister. It remains separate from AccountQuerier so a backend can
// support account routing without promising the member-list extension.
type AccountGroupMemberLister interface {
	GetGroupMemberListForAccount(context.Context, int64, int64) ([]sdk.GroupMemberInfo, error)
}

// AccountGroupInfoQuerier is the optional account-aware form of
// sdk.GroupInfoQuerier (ADR 0031). A backend can support account routing
// without promising the group-info extension, so the two stay separate.
type AccountGroupInfoQuerier interface {
	GetGroupInfoForAccount(context.Context, int64, int64) (sdk.GroupInfo, error)
}

// scopedQuerier 把适配器的只读查询能力绑定到某个插件的一次运行代次：
//   - 插件停止、卸载或管理器关闭后返回 sdk.ErrNotRunning；
//   - 插件未声明 CapabilityMessages 时返回 sdk.ErrCapabilityRequired；
//   - 核心未注入查询后端时返回 sdk.ErrQueryUnavailable。
//
// GetMessage 返回的消息段在交给插件前已深拷贝，插件修改 Data 不会污染
// 适配器缓存或另一个事件的快照。accountID 为事件 SelfID；任务上下文为 0，
// 由底层路由选择默认账号。
type scopedQuerier struct {
	backend   sdk.Querier
	run       *pluginRun
	pluginID  string
	messages  bool
	accountID int64
}

var _ sdk.GroupMemberLister = scopedQuerier{}
var _ sdk.GroupInfoQuerier = scopedQuerier{}

func (q scopedQuerier) GetLoginInfo(ctx context.Context) (sdk.LoginInfo, error) {
	if err := q.prepare(); err != nil {
		return sdk.LoginInfo{}, err
	}
	bound, cleanup, err := bindRunContext(ctx, q.run)
	if err != nil {
		return sdk.LoginInfo{}, err
	}
	defer cleanup()
	if backend, ok := q.backend.(AccountQuerier); ok {
		return backend.GetLoginInfoForAccount(bound, q.accountID)
	}
	return q.backend.GetLoginInfo(bound)
}

func (q scopedQuerier) GetMessage(ctx context.Context, messageID int64) (sdk.MessageRecord, error) {
	if err := q.prepare(); err != nil {
		return sdk.MessageRecord{}, err
	}
	if messageID == 0 {
		return sdk.MessageRecord{}, fmt.Errorf("get_msg requires a non-zero message_id")
	}
	bound, cleanup, err := bindRunContext(ctx, q.run)
	if err != nil {
		return sdk.MessageRecord{}, err
	}
	defer cleanup()
	var record sdk.MessageRecord
	if backend, ok := q.backend.(AccountQuerier); ok {
		record, err = backend.GetMessageForAccount(bound, q.accountID, messageID)
	} else {
		record, err = q.backend.GetMessage(bound, messageID)
	}
	if err != nil {
		return sdk.MessageRecord{}, err
	}
	record.Message = cloneSDKSegments(record.Message)
	return record, nil
}

func (q scopedQuerier) GetGroupMemberInfo(ctx context.Context, groupID, userID int64) (sdk.GroupMemberInfo, error) {
	if err := q.prepare(); err != nil {
		return sdk.GroupMemberInfo{}, err
	}
	if groupID <= 0 || userID <= 0 {
		return sdk.GroupMemberInfo{}, fmt.Errorf("get_group_member_info requires positive group_id and user_id")
	}
	bound, cleanup, err := bindRunContext(ctx, q.run)
	if err != nil {
		return sdk.GroupMemberInfo{}, err
	}
	defer cleanup()
	if backend, ok := q.backend.(AccountQuerier); ok {
		return backend.GetGroupMemberInfoForAccount(bound, q.accountID, groupID, userID)
	}
	return q.backend.GetGroupMemberInfo(bound, groupID, userID)
}

// GetGroupMemberList serves the optional GroupMemberLister extension. The
// facade always implements the interface so plugins can type-assert c.Query
// unconditionally; a backend that only implements the original Querier
// methods makes this return ErrQueryUnavailable. The returned slice is a copy:
// a plugin mutating it cannot change the backend's snapshot or a later call.
func (q scopedQuerier) GetGroupMemberList(ctx context.Context, groupID int64) ([]sdk.GroupMemberInfo, error) {
	if err := q.prepare(); err != nil {
		return nil, err
	}
	if groupID <= 0 {
		return nil, fmt.Errorf("get_group_member_list requires a positive group_id")
	}
	accountBackend, hasAccount := q.backend.(AccountGroupMemberLister)
	lister, hasLister := q.backend.(sdk.GroupMemberLister)
	if !hasAccount && !hasLister {
		return nil, sdk.ErrQueryUnavailable
	}
	bound, cleanup, err := bindRunContext(ctx, q.run)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	if hasAccount {
		members, err := accountBackend.GetGroupMemberListForAccount(bound, q.accountID, groupID)
		if err != nil {
			return nil, err
		}
		return cloneGroupMemberList(members), nil
	}
	members, err := lister.GetGroupMemberList(bound, groupID)
	if err != nil {
		return nil, err
	}
	return cloneGroupMemberList(members), nil
}

// GetGroupInfo serves the optional GroupInfoQuerier extension. The facade
// always implements the interface so a plugin can type-assert c.Query
// unconditionally; a backend without the extension returns ErrQueryUnavailable.
func (q scopedQuerier) GetGroupInfo(ctx context.Context, groupID int64) (sdk.GroupInfo, error) {
	if err := q.prepare(); err != nil {
		return sdk.GroupInfo{}, err
	}
	if groupID <= 0 {
		return sdk.GroupInfo{}, fmt.Errorf("get_group_info requires a positive group_id")
	}
	accountBackend, hasAccount := q.backend.(AccountGroupInfoQuerier)
	querier, hasQuerier := q.backend.(sdk.GroupInfoQuerier)
	if !hasAccount && !hasQuerier {
		return sdk.GroupInfo{}, sdk.ErrQueryUnavailable
	}
	bound, cleanup, err := bindRunContext(ctx, q.run)
	if err != nil {
		return sdk.GroupInfo{}, err
	}
	defer cleanup()
	if hasAccount {
		return accountBackend.GetGroupInfoForAccount(bound, q.accountID, groupID)
	}
	return querier.GetGroupInfo(bound, groupID)
}

func (q scopedQuerier) prepare() error {
	if q.run == nil || q.run.ctx.Err() != nil {
		return sdk.ErrNotRunning
	}
	if !q.messages {
		return fmt.Errorf("%w: plugin %q must declare the %s capability to query messages",
			sdk.ErrCapabilityRequired, q.pluginID, sdk.CapabilityMessages)
	}
	if q.backend == nil {
		return sdk.ErrQueryUnavailable
	}
	return nil
}

// querierFor 为一次插件代次构造只读查询器；accountID 来自事件 SelfID，
// 无事件上下文（任务）为 0，由底层路由选择默认账号。
func (m *Manager) querierFor(run *pluginRun, plugin *registeredPlugin, accountID int64) scopedQuerier {
	return scopedQuerier{
		backend: m.querier, run: run, pluginID: plugin.descriptor.ID,
		messages:  declaresCapability(plugin.descriptor.Capabilities, sdk.CapabilityMessages),
		accountID: accountID,
	}
}

func cloneSDKSegments(segments []sdk.Segment) []sdk.Segment {
	if segments == nil {
		return nil
	}
	clone := make([]sdk.Segment, len(segments))
	for i, segment := range segments {
		clone[i] = sdk.Segment{Type: segment.Type, Data: cloneData(segment.Data)}
	}
	return clone
}

// cloneGroupMemberList isolates the plugin-visible slice from the backend's
// snapshot. GroupMemberInfo holds only scalars/strings, so a shallow copy is
// enough; nil stays nil and an empty list stays empty.
func cloneGroupMemberList(members []sdk.GroupMemberInfo) []sdk.GroupMemberInfo {
	if members == nil {
		return nil
	}
	clone := make([]sdk.GroupMemberInfo, len(members))
	copy(clone, members)
	return clone
}

func toSDKEvent(evt *event.Event) *sdk.Event {
	segments := make([]sdk.Segment, len(evt.Message))
	for i, segment := range evt.Message {
		segments[i] = sdk.Segment{Type: segment.Type, Data: cloneData(segment.Data)}
	}
	return &sdk.Event{
		Time:          evt.Time,
		SelfID:        evt.SelfID,
		PostType:      evt.PostType,
		MessageType:   evt.MessageType,
		SubType:       evt.SubType,
		MessageID:     evt.MessageID,
		UserID:        evt.UserID,
		GroupID:       evt.GroupID,
		Message:       segments,
		Sender:        sdk.SenderInfo{UserID: evt.Sender.UserID, Nickname: evt.Sender.Nickname, Card: evt.Sender.Card, CardOld: evt.Sender.CardOld, Sex: evt.Sender.Sex, Age: evt.Sender.Age, Role: evt.Sender.Role},
		NoticeType:    evt.NoticeType,
		RequestType:   evt.RequestType,
		MetaEventType: evt.MetaEventType,
		TargetID:      evt.TargetID,
		OperatorID:    evt.OperatorID,
		Flag:          evt.Flag,
		Comment:       evt.Comment,
		Interval:      evt.Interval,
		Duration:      evt.Duration,
		Status:        cloneData(evt.Status),
	}
}

func cloneData(data map[string]any) map[string]any {
	if data == nil {
		return nil
	}
	clone := make(map[string]any, len(data))
	for key, value := range data {
		clone[key] = cloneValue(value)
	}
	return clone
}

// cloneValue 递归复制 map/slice，确保插件拿到的消息段与状态字段不共享
// 底层可变引用；标量（string/bool/数字）值本身不可变。
func cloneValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return cloneData(typed)
	case []any:
		clone := make([]any, len(typed))
		for i, item := range typed {
			clone[i] = cloneValue(item)
		}
		return clone
	default:
		return value
	}
}

func runtimeContext(evt *event.Event) sdk.RuntimeContext {
	return sdk.RuntimeContext{
		AccountID:   evt.SelfID,
		UserID:      evt.UserID,
		GroupID:     evt.GroupID,
		MessageID:   evt.MessageID,
		MessageType: evt.MessageType,
		SubType:     evt.SubType,
	}
}
