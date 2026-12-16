// Package system implements the first system-plugin slice for Otonashi:
// master-only quoted-message recall and the #状态/#统计 status command.
//
// The rules deliberately do not declare sdk.PermissionMaster. The framework
// replies "权限不足" on a denied rule, which would spam every ordinary group
// member who types "#撤回"; recallReply.js instead returns false silently. The
// handlers keep that legacy behaviour by checking c.Permissions.IsMaster and
// returning sdk.Next without a reply.
package system

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// PluginID is the stable plugin identifier used in configuration and logs.
	PluginID = "builtin.system"
	// Version is the plugin version reported by Descriptor.
	Version = "0.1.0"
	// Priority runs system commands before the debug catch-all (100).
	Priority = 20
)

// OneBotStatus is the read-only connection summary shown to masters.
type OneBotStatus struct {
	Connected       bool
	ConnectTotal    uint64
	DisconnectTotal uint64
}

// DispatcherStatus is the read-only event dispatcher summary shown to masters.
type DispatcherStatus struct {
	DeliveredTotal uint64
	DroppedTotal   uint64
	QueueDepth     int
}

// RuntimeStatus is the injected, read-only view of the running core. The plugin
// fills Go runtime and heap fields itself; everything here comes from the app's
// existing status counters (no HTTP self-call and no storage scan).
type RuntimeStatus struct {
	UptimeSeconds  float64
	OneBot         OneBotStatus
	Dispatcher     DispatcherStatus
	RunningPlugins int
	Accounts       AccountStatusSummary
}

// AccountStatus is one configured bot account. AccountID may be zero for the
// legacy single-connection form before its first event reveals the self_id.
type AccountStatus struct {
	AccountID int64
	Online    bool
}

// AccountStatusSummary is the read-only account dimension of the status panel.
type AccountStatusSummary struct {
	Total  int
	Online int
	Items  []AccountStatus
}

// HelpRule is one help-menu entry projected from a registered rule.
type HelpRule struct {
	ID          string
	Trigger     string
	Description string
	Permission  sdk.Permission
}

// HelpPlugin groups the rules of one running plugin.
type HelpPlugin struct {
	ID          string
	Description string
	Rules       []HelpRule
}

// HelpProvider returns the live help catalogue for one account/group. It is
// injected by the application, which filters disabled or unloaded plugins.
type HelpProvider interface {
	Plugins(accountID, groupID int64) []HelpPlugin
}

// ReloadFunc hot-reloads plugin settings from the active configuration file.
type ReloadFunc func(context.Context) error

// ControlLoginFunc issues a loopback direct-login URL and its remaining
// lifetime. The application resolves the active control server on every call,
// because system.New runs before App.Run starts that server.
type ControlLoginFunc func(context.Context) (url string, expiresIn time.Duration, err error)

// StatusProvider returns the current read-only runtime snapshot.
type StatusProvider func() RuntimeStatus

// Options configures the system plugin. A nil Status uses a local fallback
// that only knows process uptime; the application always injects the real
// counters.
type Options struct {
	Status       StatusProvider
	Help         HelpProvider
	Reload       ReloadFunc
	ControlLogin ControlLoginFunc
}

// New creates the built-in system plugin.
func New(opts Options) sdk.Plugin {
	status := opts.Status
	if status == nil {
		status = localStatusProvider()
	}
	return &Plugin{status: status, help: opts.Help, reload: opts.Reload, controlLogin: opts.ControlLogin}
}

// Plugin implements the built-in system commands.
type Plugin struct {
	status       StatusProvider
	help         HelpProvider
	reload       ReloadFunc
	controlLogin ControlLoginFunc
}

// Descriptor identifies the system plugin.
func (p *Plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      Version,
		Priority:     Priority,
		Description:  "内置系统：撤回、状态、帮助、登录与重载配置",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages},
	}
}

// Register installs the built-in system rules.
func (p *Plugin) Register(router sdk.Router) error {
	if err := router.Rule(sdk.Rule{
		ID:          "builtin.system.recall",
		Event:       "message",
		Pattern:     `^#?撤回$`,
		Description: "撤回引用消息和当前命令（仅主人）",
	}, p.handleRecall); err != nil {
		return err
	}
	if err := router.Rule(sdk.Rule{
		ID:          "builtin.system.status",
		Event:       "message",
		Pattern:     `^#(状态|统计)$`,
		Description: "查看运行状态与账号在线情况（主人显示完整面板）",
	}, p.handleStatus); err != nil {
		return err
	}
	if err := router.Rule(sdk.Rule{
		ID:          "builtin.system.help",
		Event:       "message",
		Pattern:     `^#?(帮助|菜单|help)$`,
		Description: "查看全部已加载插件的可用指令",
	}, p.handleHelp); err != nil {
		return err
	}
	if err := router.Rule(sdk.Rule{
		ID:          "builtin.system.control_login",
		Event:       "message",
		Pattern:     `^#?(音无|控制面|控制台)登录$`,
		Description: "获取本机 Web 控制面一次性登录链接（仅私聊、仅主人）",
	}, p.handleControlLogin); err != nil {
		return err
	}
	return router.Rule(sdk.Rule{
		ID:          "builtin.system.reload",
		Event:       "message",
		Pattern:     `^#?重载配置$`,
		Description: "热重载插件配置（仅主人）",
	}, p.handleReload)
}

func (p *Plugin) Start(context.Context) error { return nil }

func (p *Plugin) Stop(context.Context) error { return nil }

// handleRecall recalls the quoted message and then the command message itself.
// A lone "#撤回" without a reply segment is a no-op: the legacy plugin only
// acted on a known target, and guessing here could delete an unrelated message.
// Both deletions are attempted even when the first one fails; the joined error
// is logged by the core and never turns into a crash.
func (p *Plugin) handleRecall(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !c.Permissions.IsMaster {
		return sdk.Next, nil
	}
	targetID, ok := sdk.ReplyTargetID(c.Event)
	if !ok {
		return sdk.Next, nil
	}
	var errs []error
	if err := c.Recall(ctx, targetID); err != nil {
		errs = append(errs, fmt.Errorf("recall quoted message %d: %w", targetID, err))
	}
	if c.Event.MessageID > 0 {
		if err := c.Recall(ctx, c.Event.MessageID); err != nil {
			errs = append(errs, fmt.Errorf("recall command message %d: %w", c.Event.MessageID, err))
		}
	}
	return sdk.Stop, errors.Join(errs...)
}

// handleStatus answers masters with the full read-only panel and everyone else
// with a short session receipt that exposes no host arch, memory, or global
// counters.
func (p *Plugin) handleStatus(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	status := p.status()
	text := sessionReceipt(status, c.Event)
	if c.Permissions.IsMaster {
		text = masterReport(status)
	}
	_, err := c.Reply(ctx, sdk.Text(text))
	return sdk.Stop, err
}

func masterReport(status RuntimeStatus) string {
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)

	var builder strings.Builder
	builder.WriteString("—— Otonashi Status ——\n")
	fmt.Fprintf(&builder, "运行时长：%s\n", formatUptime(status.UptimeSeconds))
	fmt.Fprintf(&builder, "Go 运行时：%s %s/%s\n", runtime.Version(), runtime.GOOS, runtime.GOARCH)
	fmt.Fprintf(&builder, "堆内存：HeapAlloc %.2f MiB\n", float64(memory.HeapAlloc)/(1<<20))
	connection := "离线"
	if status.OneBot.Connected {
		connection = "在线"
	}
	fmt.Fprintf(&builder, "OneBot：%s（连接 %d 次 / 断开 %d 次）\n",
		connection, status.OneBot.ConnectTotal, status.OneBot.DisconnectTotal)
	fmt.Fprintf(&builder, "账号：已配置 %d 个 / 在线 %d 个\n", status.Accounts.Total, status.Accounts.Online)
	for _, account := range status.Accounts.Items {
		state := "离线"
		if account.Online {
			state = "在线"
		}
		fmt.Fprintf(&builder, "  %s：%s\n", maskAccountID(account.AccountID), state)
	}
	fmt.Fprintf(&builder, "Dispatcher：delivered=%d dropped=%d queue_depth=%d\n",
		status.Dispatcher.DeliveredTotal, status.Dispatcher.DroppedTotal, status.Dispatcher.QueueDepth)
	fmt.Fprintf(&builder, "运行插件：%d", status.RunningPlugins)
	return builder.String()
}

func maskAccountID(accountID int64) string {
	if accountID <= 0 {
		return "默认账号"
	}
	text := fmt.Sprintf("%d", accountID)
	if len(text) <= 4 {
		return text
	}
	return "***" + text[len(text)-4:]
}

// handleHelp builds the menu from the live rule catalogue. Rules whose
// permission the current subject does not satisfy are omitted instead of
// advertising a command that will only answer "permission denied".
func (p *Plugin) handleHelp(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	// The text menu is a fallback, not a second answer. If any other running
	// plugin claims the same command, let that owner render it; with no other
	// owner the built-in text catalogue remains available.
	if c.Commands != nil {
		var text strings.Builder
		for _, segment := range c.Event.Message {
			if segment.Type != "text" {
				continue
			}
			if value, ok := segment.Data["text"].(string); ok {
				text.WriteString(value)
			}
		}
		if c.Commands.ClaimsText(text.String()) {
			return sdk.Next, nil
		}
	}
	if p.help == nil {
		_, err := c.Reply(ctx, sdk.Text("帮助目录暂不可用。"))
		return sdk.Stop, err
	}
	groups := p.help.Plugins(c.Runtime.AccountID, c.Event.GroupID)
	visible := make([]HelpPlugin, 0, len(groups))
	for _, group := range groups {
		rules := make([]HelpRule, 0, len(group.Rules))
		for _, rule := range group.Rules {
			if permissionVisible(rule.Permission, c.Permissions) {
				rules = append(rules, rule)
			}
		}
		if len(rules) > 0 {
			group.Rules = rules
			visible = append(visible, group)
		}
	}
	if len(visible) == 0 {
		_, err := c.Reply(ctx, sdk.Text("当前没有可用指令。"))
		return sdk.Stop, err
	}
	_, err := c.Reply(ctx, sdk.Text(formatHelp(visible)))
	return sdk.Stop, err
}

func permissionVisible(permission sdk.Permission, permissions sdk.Permissions) bool {
	switch permission {
	case "", sdk.PermissionAll:
		return true
	case sdk.PermissionMaster:
		return permissions.IsMaster
	case sdk.PermissionOwner:
		return permissions.IsOwner || permissions.IsMaster
	case sdk.PermissionAdmin:
		return permissions.IsAdmin || permissions.IsOwner || permissions.IsMaster
	default:
		return false
	}
}

func formatHelp(groups []HelpPlugin) string {
	var builder strings.Builder
	builder.WriteString("—— Otonashi 指令菜单 ——\n")
	for _, group := range groups {
		fmt.Fprintf(&builder, "\n【%s】%s\n", group.ID, group.Description)
		for _, rule := range group.Rules {
			trigger := rule.Trigger
			if trigger == "" {
				trigger = "事件触发"
			}
			fmt.Fprintf(&builder, "  %s — %s\n", trigger, rule.Description)
		}
	}
	return builder.String()
}

const controlLoginGroupHint = "为保护登录安全，请私聊我发送「#音无登录」获取一次性直达链接。"

// handleControlLogin is intentionally master-only and private-only. A group
// master receives only the short hint; the code and direct URL must never be
// written into group history. Non-masters fall through without a reply.
func (p *Plugin) handleControlLogin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !c.Permissions.IsMaster {
		return sdk.Next, nil
	}
	if c.Event.GroupID != 0 {
		_, err := c.Reply(ctx, sdk.Text(controlLoginGroupHint))
		return sdk.Stop, err
	}
	if p.controlLogin == nil {
		_, err := c.Reply(ctx, sdk.Text("Web 控制面未启用，无法生成登录链接。"))
		return sdk.Stop, errors.Join(errors.New("control login callback is not configured"), err)
	}
	link, expiresIn, err := p.controlLogin(ctx)
	if err != nil || strings.TrimSpace(link) == "" || expiresIn <= 0 {
		_, replyErr := c.Reply(ctx, sdk.Text("Web 控制面未启用或服务未运行，无法生成登录链接。"))
		return sdk.Stop, errors.Join(err, replyErr)
	}
	minutes := int((expiresIn + time.Minute - 1) / time.Minute)
	if minutes <= 0 {
		minutes = 3
	}
	text := fmt.Sprintf("%s\n%d 分钟内单次有效、仅限本机浏览器打开，如已设也可在网页手动输入 control.token", link, minutes)
	_, replyErr := c.Reply(ctx, sdk.Text(text))
	return sdk.Stop, replyErr
}

// handleReload is a master-only command. Non-masters fall through silently,
// matching the legacy permission style used by recall and status.
func (p *Plugin) handleReload(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !c.Permissions.IsMaster {
		return sdk.Next, nil
	}
	if p.reload == nil {
		_, err := c.Reply(ctx, sdk.Text("配置重载不可用：当前进程没有配置文件路径。"))
		return sdk.Stop, err
	}
	if err := p.reload(ctx); err != nil {
		_, replyErr := c.Reply(ctx, sdk.Text("配置重载失败："+err.Error()))
		return sdk.Stop, errors.Join(err, replyErr)
	}
	_, err := c.Reply(ctx, sdk.Text("插件配置已重载；连接、权限策略与存储变更仍需重启生效。"))
	return sdk.Stop, err
}

func sessionReceipt(status RuntimeStatus, evt *sdk.Event) string {
	state := "离线"
	if status.OneBot.Connected {
		state = "在线"
	}
	switch {
	case evt != nil && evt.GroupID > 0:
		return fmt.Sprintf("Otonashi %s；当前会话：群 %d", state, evt.GroupID)
	case evt != nil && evt.UserID > 0:
		return fmt.Sprintf("Otonashi %s；当前会话：私聊 %d", state, evt.UserID)
	default:
		return fmt.Sprintf("Otonashi %s", state)
	}
}

func formatUptime(seconds float64) string {
	if seconds < 0 {
		seconds = 0
	}
	return time.Duration(seconds * float64(time.Second)).Truncate(time.Second).String()
}

func localStatusProvider() StatusProvider {
	startedAt := time.Now()
	return func() RuntimeStatus {
		return RuntimeStatus{UptimeSeconds: time.Since(startedAt).Seconds()}
	}
}
