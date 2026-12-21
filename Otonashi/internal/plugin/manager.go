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
