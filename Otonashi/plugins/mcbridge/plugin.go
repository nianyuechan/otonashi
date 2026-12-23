// Package mcbridge provides clean-room, standard-library Minecraft Java
// Server List Ping queries, crystal-glass status cards, and Source RCON
// command bridging for group chats.
package mcbridge

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// PluginID is the stable identifier of the mcbridge plugin.
const PluginID = "mcbridge"

const helpText = `【Minecraft 服务器桥接】
#mcping <地址>  查询 Java 版服务器状态（默认端口 25565）
#mc状态  查看当前群绑定服务器的实时状态与 WebSocket 连接
#mc帮助 / #mchelp  显示本帮助
#mcst <主标题>  发送 Title（换行后为副标题，仅主人或 command_users）
#mcsa <文本>  发送 Actionbar（仅主人或 command_users）
/mc <命令>  执行已绑定服务器的 RCON 命令（以服务器配置的前缀为准）
双向互通：开启 chat_sync_enabled 后，QQ 群消息会同步到游戏；游戏内聊天、进服、退服、死亡事件会转发到绑定的 QQ 群。`

var (
	helpPattern      = regexp.MustCompile(`(?i)^[#/]?mc(?:帮助|help)\s*$`)
	pingPattern      = regexp.MustCompile(`(?i)^[#/]?mcping\s+(\S+)\s*$`)
	statusPattern    = regexp.MustCompile(`(?i)^[#/]?mc状态\s*$`)
	titlePattern     = regexp.MustCompile(`(?i)^[#/]?mcst\s+([\s\S]+)$`)
	actionbarPattern = regexp.MustCompile(`(?i)^[#/]?mcsa\s+([\s\S]+)$`)
)

// Options allows tests to inject a custom dialer, ping function, RCON
// executor, renderer, help card backdrop or WebSocket reconnect interval
// without changing production defaults.
type Options struct {
	Ping        func(ctx context.Context, address string, allowPrivate bool) (StatusResult, error)
	ExecRCON    func(ctx context.Context, addr, password, command string) (string, error)
	Renderer    sdk.Renderer
	DialContext func(ctx context.Context, network, address string) (net.Conn, error)
	// BackgroundImageWithOrigin supplies the optional help card backdrop.
	BackgroundImageWithOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
	// ReconnectInterval overrides the default 5s WebSocket reconnect delay.
	ReconnectInterval time.Duration
	// WSReconnectInterval is an alias for ReconnectInterval.
	WSReconnectInterval time.Duration
}

type plugin struct {
	ping              func(ctx context.Context, address string, allowPrivate bool) (StatusResult, error)
	execRCON          func(ctx context.Context, addr, password, command string) (string, error)
	renderer          sdk.Renderer
	helpBackgroundFor func(context.Context, BackgroundImageRequest) BackgroundImage
	hub               *bridgeHub
}

// New creates the production mcbridge plugin.
func New() sdk.Plugin {
	return NewWithOptions(Options{})
}

// NewWithOptions creates mcbridge with optional test seams.
func NewWithOptions(options Options) sdk.Plugin {
	reconnectInterval := options.ReconnectInterval
	if reconnectInterval <= 0 {
		reconnectInterval = options.WSReconnectInterval
	}
	instance := &plugin{
		ping:              options.Ping,
		execRCON:          options.ExecRCON,
		renderer:          options.Renderer,
		helpBackgroundFor: options.BackgroundImageWithOrigin,
		hub:               newBridgeHub(reconnectInterval),
	}
	if instance.ping == nil {
		dial := options.DialContext
		if dial == nil {
			dial = (&net.Dialer{}).DialContext
		}
		instance.ping = func(ctx context.Context, address string, allowPrivate bool) (StatusResult, error) {
			return pingSLPWithDialer(ctx, address, allowPrivate, dialContextFunc(dial))
		}
	}
	if instance.execRCON == nil {
		instance.execRCON = execRCON
	}
	return instance
}

func (*plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      "1.0.0",
		Priority:     50,
		Description:  "Minecraft 服务器状态查询与 RCON 远程管理",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender},
	}
}

func (p *plugin) Register(router sdk.Router) error {
	if cardTemplateErr != nil {
		return cardTemplateErr
	}
	if mcbridgeHelpTemplateErr != nil {
		return mcbridgeHelpTemplateErr
	}
	if router == nil {
		return errors.New("mcbridge: missing router")
	}
	rules := []struct {
		rule    sdk.Rule
		handler sdk.HandlerFunc
	}{
		{
			rule: sdk.Rule{
				ID:          "mcbridge.help",
				Event:       "message",
				Pattern:     `(?i)^[#/]?mc(?:帮助|help)\s*$`,
				Description: "显示 Minecraft 桥接帮助",
				Permission:  sdk.PermissionAll,
			},
			handler: p.handleHelp,
		},
		{
			rule: sdk.Rule{
				ID:          "mcbridge.ping",
				Event:       "message",
				Pattern:     `(?i)^[#/]?mcping\s+(\S+)\s*$`,
				Description: "查询 Minecraft Java 服务器状态",
				Permission:  sdk.PermissionAll,
			},
			handler: p.handlePing,
		},
		{
			rule: sdk.Rule{
				ID:          "mcbridge.status",
				Event:       "message",
				Pattern:     `(?i)^[#/]?mc状态\s*$`,
				Description: "查看已绑定 Minecraft 服务器状态",
				Permission:  sdk.PermissionAll,
			},
			handler: p.handleStatus,
		},
		{
			rule: sdk.Rule{
				ID:          "mcbridge.title",
				Event:       "message",
				Pattern:     `(?i)^[#/]?mcst\s+([\s\S]+)$`,
				Description: "向当前群绑定服务器发送 Title 标题与副标题",
				Permission:  sdk.PermissionAll,
			},
			handler: p.handleTitle,
		},
		{
			rule: sdk.Rule{
				ID:          "mcbridge.actionbar",
				Event:       "message",
				Pattern:     `(?i)^[#/]?mcsa\s+([\s\S]+)$`,
				Description: "向当前群绑定服务器发送 Actionbar 文本",
				Permission:  sdk.PermissionAll,
			},
			handler: p.handleActionbar,
		},
		{
			rule: sdk.Rule{
				ID:    "mcbridge.rcon",
				Event: "message",
				// Pattern 必须留空：高优先级通配正则会让 commandArbiter.ClaimsHigherPriority
				// 误判并拦截 rconsole 等下游插件；空 Pattern 仍由规则调度器匹配所有消息。
				Pattern:     "",
				Description: "执行已绑定服务器的 RCON 命令并同步群聊消息到游戏",
				Permission:  sdk.PermissionAll,
			},
			handler: p.handleRCON,
		},
	}
	for _, entry := range rules {
		if err := router.Rule(entry.rule, entry.handler); err != nil {
			return err
		}
	}
	return router.Task(sdk.Task{ID: "mcbridge.bridge", Every: 0}, p.runBridge)
}

func (*plugin) Start(context.Context) error { return nil }

func (*plugin) Stop(context.Context) error { return nil }

func (p *plugin) handleHelp(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !readyMessageContext(c) {
		return sdk.Next, nil
	}
	ctx = ensureContext(ctx)
	cfg := parseConfig(c.Config)
	if !cfg.Enabled {
		return sdk.Next, nil
	}
	text := strings.TrimSpace(pluginkit.CommandText(c.Event))
	if !helpPattern.MatchString(text) {
		return sdk.Next, nil
	}
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.Next, nil
	}
	return p.renderHelpCard(ctx, c)
}

func (p *plugin) handlePing(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !readyMessageContext(c) {
		return sdk.Next, nil
	}
	ctx = ensureContext(ctx)
	cfg := parseConfig(c.Config)
	if !cfg.Enabled {
		return sdk.Next, nil
	}
	text := strings.TrimSpace(pluginkit.CommandText(c.Event))
	match := pingPattern.FindStringSubmatch(text)
	if match == nil {
		return sdk.Next, nil
	}
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.Next, nil
	}
	address := match[1]
	pingCtx, cancel := context.WithTimeout(ctx, time.Duration(cfg.PingTimeoutMS)*time.Millisecond)
	result, err := p.ping(pingCtx, address, cfg.AllowPrivateHosts)
	cancel()
	if err != nil {
		return pluginkit.ReplyText(ctx, c, "Minecraft 服务器查询失败："+shortError(err))
	}
	if strings.TrimSpace(result.Address) == "" {
		result.Address = address
	}
	return p.sendStatusCard(ctx, c, "Minecraft 服务器", result)
}

func (p *plugin) handleStatus(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !readyMessageContext(c) {
		return sdk.Next, nil
	}
	ctx = ensureContext(ctx)
	cfg := parseConfig(c.Config)
	if !cfg.Enabled {
		return sdk.Next, nil
	}
	text := strings.TrimSpace(pluginkit.CommandText(c.Event))
	if !statusPattern.MatchString(text) {
		return sdk.Next, nil
	}
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.Next, nil
	}
	if len(cfg.Servers) == 0 {
		return pluginkit.ReplyText(ctx, c, "尚未配置任何 Minecraft 服务器。请在插件配置的 servers 中添加服务器。")
	}

	var selected []ServerConfig
	if isGroupEvent(c.Event) {
		for _, server := range cfg.Servers {
			if containsInt64(server.GroupIDs, c.Event.GroupID) {
				selected = append(selected, server)
			}
		}
	} else {
		if !c.Permissions.IsMaster {
			return pluginkit.ReplyText(ctx, c, "仅主人可在私聊查看已配置的 Minecraft 服务器。")
		}
		selected = append(selected, cfg.Servers...)
	}
	if len(selected) == 0 {
		return pluginkit.ReplyText(ctx, c, "当前群尚未绑定任何 Minecraft 服务器。")
	}

	var builder strings.Builder
	builder.WriteString("【Minecraft 服务器状态】")
	for index, server := range selected {
		name := serverDisplayName(server)
		address := serverAddress(server)
		rconLabel := "关闭"
		if server.RCONEnabled {
			rconLabel = "开启"
		}
		wsLabel := p.wsStatusLabel(cfg, server)
		builder.WriteString(fmt.Sprintf("\n%d. %s（%s） · RCON：%s · WebSocket：%s", index+1, name, address, rconLabel, wsLabel))
		pingCtx, cancel := context.WithTimeout(ctx, time.Duration(cfg.PingTimeoutMS)*time.Millisecond)
		result, err := p.ping(pingCtx, address, cfg.AllowPrivateHosts)
		cancel()
		if err != nil {
			builder.WriteString("\n   探测失败：")
			builder.WriteString(shortError(err))
			continue
		}
		version := strings.TrimSpace(result.Version)
		if version == "" {
			version = "未知版本"
		}
		online := result.Online
		if online < 0 {
			online = 0
		}
		maxPlayers := result.Max
		if maxPlayers < 0 {
			maxPlayers = 0
		}
		latency := result.LatencyMS
		if latency < 0 {
			latency = 0
		}
		builder.WriteString(fmt.Sprintf("\n   在线：%d / %d · 延迟：%d ms · 版本：%s", online, maxPlayers, latency, version))
	}
	return pluginkit.ReplyText(ctx, c, builder.String())
}

func (p *plugin) handleRCON(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if c.Event.PostType != "" && c.Event.PostType != "message" {
		return sdk.Next, nil
	}
	ctx = ensureContext(ctx)
	cfg := parseConfig(c.Config)
	if !cfg.Enabled {
		return sdk.Next, nil
	}
	event := c.Event
	if !isGroupEvent(event) {
		return sdk.Next, nil
	}
	text := strings.TrimSpace(pluginkit.CommandText(event))

	var matched *ServerConfig
	matchedPrefix := ""
	if text != "" {
		for index := range cfg.Servers {
			server := &cfg.Servers[index]
			if !server.RCONEnabled || !containsInt64(server.GroupIDs, event.GroupID) {
				continue
			}
			prefix := server.CommandPrefix
			if prefix == "" {
				prefix = defaultCommandPrefix
			}
			if strings.HasPrefix(text, prefix) && len(prefix) > len(matchedPrefix) {
				matched = server
				matchedPrefix = prefix
			}
		}
	}
	if matched == nil {
		if c.Sender != nil {
			p.syncGroupMessageToMC(ctx, cfg, event)
		}
		return sdk.Next, nil
	}
	if c.Sender == nil {
		return sdk.Next, nil
	}
	if !c.Permissions.IsMaster && !containsInt64(matched.CommandUsers, event.UserID) {
		return pluginkit.ReplyText(ctx, c, "无权限执行 RCON 命令。")
	}
	command := strings.TrimSpace(strings.TrimPrefix(text, matchedPrefix))
	if command == "" {
		return pluginkit.ReplyText(ctx, c, "请提供要执行的 RCON 命令。")
	}

	timeoutCtx, cancel := context.WithTimeout(ctx, time.Duration(cfg.PingTimeoutMS)*time.Millisecond)
	output, err := p.execRCON(timeoutCtx, serverRCONAddress(*matched), matched.RCONPassword, command)
	cancel()
	maskWords := append([]string(nil), matched.MaskWords...)
	if matched.RCONPassword != "" {
		maskWords = append(maskWords, matched.RCONPassword)
	}
	if err != nil {
		return pluginkit.ReplyText(ctx, c, "RCON 执行失败："+shortMaskedError(err, maskWords))
	}
	masked := strings.TrimSpace(maskResponse(output, maskWords))
	if masked == "" {
		return pluginkit.ReplyText(ctx, c, "命令已执行（无返回输出）")
	}
	return pluginkit.ReplyText(ctx, c, masked)
}

func (p *plugin) runBridge(ctx context.Context, task *sdk.TaskContext) error {
	if p == nil || task == nil {
		return nil
	}
	cfg := parseConfig(task.Config)
	if !cfg.Enabled {
		return nil
	}
	hasClient := false
	for _, server := range cfg.Servers {
		if server.WSEnabled && strings.TrimSpace(server.WSURL) != "" {
			hasClient = true
			break
		}
	}
	if !cfg.WSServerEnabled && !hasClient {
		return nil
	}
	if p.hub == nil {
		return errors.New("mcbridge: bridge hub not initialized")
	}
	return p.hub.Run(ensureContext(ctx), cfg, task.Sender)
}

func (p *plugin) wsStatusLabel(cfg Config, server ServerConfig) string {
	name := serverDisplayName(server)
	if p != nil && p.hub != nil {
		if p.hub.Connected(name) {
			return "已连接"
		}
		if trimmed := strings.TrimSpace(server.Name); trimmed != "" && p.hub.Connected(trimmed) {
			return "已连接"
		}
		if trimmed := strings.TrimSpace(server.Host); trimmed != "" && p.hub.Connected(trimmed) {
			return "已连接"
		}
	}
	if cfg.WSServerEnabled || server.WSEnabled {
		return "未连接"
	}
	return "关闭"
}

func (p *plugin) handleTitle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return p.handleVisualCommand(ctx, c, titlePattern, true)
}

func (p *plugin) handleActionbar(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return p.handleVisualCommand(ctx, c, actionbarPattern, false)
}

func (p *plugin) handleVisualCommand(ctx context.Context, c *sdk.Context, pattern *regexp.Regexp, isTitle bool) (sdk.Result, error) {
	if !readyMessageContext(c) {
		return sdk.Next, nil
	}
	ctx = ensureContext(ctx)
	text := strings.TrimSpace(pluginkit.CommandText(c.Event))
	if text == "" {
		return sdk.Next, nil
	}
	match := pattern.FindStringSubmatch(text)
	if match == nil {
		return sdk.Next, nil
	}
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.Next, nil
	}
	cfg := parseConfig(c.Config)
	if !cfg.Enabled {
		return sdk.Next, nil
	}
	if !isGroupEvent(c.Event) {
		return pluginkit.ReplyText(ctx, c, "该指令仅支持在群聊中使用。")
	}
	content := strings.TrimSpace(match[1])
	if content == "" {
		return pluginkit.ReplyText(ctx, c, "请提供要发送的内容。")
	}

	title := content
	subtitle := ""
	if isTitle {
		if index := strings.Index(content, "\n"); index >= 0 {
			title = strings.TrimSpace(content[:index])
			subtitle = strings.TrimSpace(content[index+1:])
		} else {
			title = strings.TrimSpace(content)
		}
		if title == "" {
			return pluginkit.ReplyText(ctx, c, "主标题不能为空。")
		}
	}

	bound := make([]ServerConfig, 0)
	authorized := make([]ServerConfig, 0)
	for _, server := range cfg.Servers {
		if !containsInt64(server.GroupIDs, c.Event.GroupID) {
			continue
		}
		bound = append(bound, server)
		if c.Permissions.IsMaster || containsInt64(server.CommandUsers, c.Event.UserID) {
			authorized = append(authorized, server)
		}
	}
	if len(bound) == 0 {
		return pluginkit.ReplyText(ctx, c, "当前群尚未绑定任何 Minecraft 服务器。")
	}
	if len(authorized) == 0 {
		if isTitle {
			return pluginkit.ReplyText(ctx, c, "无权限发送 Title 标题。")
		}
		return pluginkit.ReplyText(ctx, c, "无权限发送 Actionbar 文本。")
	}

	var sent []string
	var failures []string
	for _, server := range authorized {
		var wsPayload map[string]any
		var rconCommands []string
		if isTitle {
			wsPayload = buildTitlePayload(title, subtitle)
			rconCommands = buildTitleFallbackCommands(title, subtitle)
		} else {
			wsPayload = buildActionbarPayload(content)
			rconCommands = []string{buildActionbarFallbackCommand(content)}
		}
		if err := p.deliverVisual(ctx, cfg, server, wsPayload, rconCommands); err != nil {
			failures = append(failures, fmt.Sprintf("%s（%s）", serverDisplayName(server), shortError(err)))
			continue
		}
		sent = append(sent, serverDisplayName(server))
	}

	var builder strings.Builder
	if len(sent) > 0 {
		if isTitle {
			builder.WriteString("已向 ")
			builder.WriteString(strings.Join(sent, "、"))
			builder.WriteString(" 发送 Title 标题：")
			builder.WriteString(title)
			if subtitle != "" {
				builder.WriteString(" / ")
				builder.WriteString(subtitle)
			}
		} else {
			builder.WriteString("已向 ")
			builder.WriteString(strings.Join(sent, "、"))
			builder.WriteString(" 发送 Actionbar：")
			builder.WriteString(content)
		}
	}
	if len(failures) > 0 {
		if builder.Len() > 0 {
			builder.WriteString("\n")
		}
		builder.WriteString("发送失败：")
		builder.WriteString(strings.Join(failures, "；"))
	}
	return pluginkit.ReplyText(ctx, c, builder.String())
}

func (p *plugin) deliverVisual(ctx context.Context, cfg Config, server ServerConfig, wsPayload map[string]any, rconCommands []string) error {
	name := serverDisplayName(server)
	var wsErr error
	if p.hub != nil && p.hub.Connected(name) {
		sendCtx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
		wsErr = p.hub.SendJSON(sendCtx, name, wsPayload)
		cancel()
		if wsErr == nil {
			return nil
		}
	} else {
		wsErr = errWSNotConnected
	}
	if server.RCONEnabled {
		for _, command := range rconCommands {
			if err := p.execRCONServer(ctx, cfg, server, command); err != nil {
				return err
			}
		}
		return nil
	}
	if wsErr != nil && p.hub != nil && p.hub.Connected(name) {
		return errors.New("WebSocket 发送失败")
	}
	return errors.New("服务器未连接 WebSocket，且未开启 RCON")
}

func (p *plugin) execRCONServer(ctx context.Context, cfg Config, server ServerConfig, command string) error {
	timeoutCtx, cancel := context.WithTimeout(ctx, time.Duration(cfg.PingTimeoutMS)*time.Millisecond)
	_, err := p.execRCON(timeoutCtx, serverRCONAddress(server), server.RCONPassword, command)
	cancel()
	if err == nil {
		return nil
	}
	maskWords := append([]string(nil), server.MaskWords...)
	if server.RCONPassword != "" {
		maskWords = append(maskWords, server.RCONPassword)
	}
	return errors.New(shortMaskedError(err, maskWords))
}

func (p *plugin) syncGroupMessageToMC(ctx context.Context, cfg Config, event *sdk.Event) {
	if p == nil || event == nil || len(event.Message) == 0 {
		return
	}
	senderName := eventSenderName(event)
	for _, server := range cfg.Servers {
		if !server.ChatSyncEnabled || !containsInt64(server.GroupIDs, event.GroupID) {
			continue
		}
		payload := buildBroadcastPayload(senderName, "", cfg.SendGroupName, server.SayPrefix, cfg.ChatImageEnabled, event.Message)
		name := serverDisplayName(server)
		if p.hub != nil && p.hub.Connected(name) {
			sendCtx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
			err := p.hub.SendJSON(sendCtx, name, payload)
			cancel()
			if err == nil {
				continue
			}
		}
		if server.RCONEnabled {
			command := buildTellrawCommand(broadcastTextFromPayload(payload))
			_ = p.execRCONServer(ctx, cfg, server, command)
		}
	}
}

func eventSenderName(event *sdk.Event) string {
	if event == nil {
		return "QQ用户"
	}
	if name := strings.TrimSpace(event.Sender.Card); name != "" {
		return name
	}
	if name := strings.TrimSpace(event.Sender.Nickname); name != "" {
		return name
	}
	if event.UserID > 0 {
		return strconv.FormatInt(event.UserID, 10)
	}
	return "QQ用户"
}

func (p *plugin) sendStatusCard(ctx context.Context, c *sdk.Context, title string, result StatusResult) (sdk.Result, error) {
	page, data, err := renderStatusCardHTML(title, result)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, formatStatusText(result))
	}
	renderer := c.Render
	if renderer == nil {
		renderer = p.renderer
	}
	if renderer == nil {
		return pluginkit.ReplyText(ctx, c, formatStatusText(result))
	}
	height := statusCardHeight(data)
	renderCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	outcome := renderer.RenderWithFallback(renderCtx, sdk.RenderRequest{
		HTML: page,
		Options: sdk.RenderOptions{
			Width:             statusCardWidth,
			Height:            height,
			DeviceScaleFactor: statusCardScaleFactor,
			Timeout:           15 * time.Second,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			OmitBackground:    true,
			CaptureSelector:   ".oto-card",
			ImageFormat:       "png",
		},
	})
	if outcome.Err != nil || outcome.Image == nil || len(outcome.Image.Data) == 0 || len(outcome.Image.Data) > sdk.MaxRenderImageBytes {
		return pluginkit.ReplyText(ctx, c, formatStatusText(result))
	}
	segment, err := pluginkit.CompressCardTo(outcome.Image.Data, pluginkit.MaxCardBytes)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, formatStatusText(result))
	}
	if _, err := c.Reply(ctx, segment); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}

func readyMessageContext(c *sdk.Context) bool {
	if c == nil || c.Event == nil || c.Sender == nil {
		return false
	}
	if c.Event.PostType == "" || c.Event.PostType == "message" {
		return true
	}
	return false
}

func ensureContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func isGroupEvent(event *sdk.Event) bool {
	if event == nil {
		return false
	}
	if event.MessageType == "group" && event.GroupID > 0 {
		return true
	}
	return event.MessageType == "" && event.GroupID > 0
}

func containsInt64(values []int64, target int64) bool {
	if target <= 0 {
		return false
	}
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func bareHost(host string) string {
	host = strings.TrimSpace(host)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") && len(host) > 2 {
		return host[1 : len(host)-1]
	}
	return host
}

func serverAddress(server ServerConfig) string {
	port := server.Port
	if port <= 0 || port > 65535 {
		port = defaultSLPPort
	}
	return net.JoinHostPort(bareHost(server.Host), strconv.Itoa(port))
}

func serverRCONAddress(server ServerConfig) string {
	host := strings.TrimSpace(server.RCONHost)
	if host == "" {
		host = server.Host
	}
	port := server.RCONPort
	if port <= 0 || port > 65535 {
		port = defaultRCONPort
	}
	return net.JoinHostPort(bareHost(host), strconv.Itoa(port))
}

func shortError(err error) string {
	if err == nil {
		return ""
	}
	return shortenText(strings.ReplaceAll(err.Error(), "\n", " "), 240)
}

func shortMaskedError(err error, words []string) string {
	if err == nil {
		return ""
	}
	masked := maskResponse(err.Error(), words)
	return shortenText(strings.ReplaceAll(masked, "\n", " "), 240)
}

func shortenText(text string, limit int) string {
	text = strings.TrimSpace(text)
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return text
}
