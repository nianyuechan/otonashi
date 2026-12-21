package mcbridge

import (
	"encoding/json"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	defaultPingTimeoutMS = 4000
	minPingTimeoutMS     = 500
	maxPingTimeoutMS     = 15000
	defaultSLPPort       = 25565
	defaultRCONPort      = 25575
	defaultCommandPrefix = "/mc "
	defaultWSServerAddr  = "127.0.0.1:8090"
	defaultWSServerPath  = "/minecraft/ws"
	defaultSayPrefix     = ": "
)

var defaultSyncEvents = []string{"chat", "join", "quit", "death"}

// Config is the resolved per-event snapshot of the mcbridge plugin settings.
type Config struct {
	Enabled           bool
	AllowPrivateHosts bool
	PingTimeoutMS     int
	WSServerEnabled   bool
	WSServerAddr      string
	WSServerPath      string
	WSServerToken     string
	SendGroupName     bool
	ChatImageEnabled  bool
	Servers           []ServerConfig
}

// ServerConfig describes one configured Minecraft Java server and its
// optional Source RCON endpoint and WebSocket bridge settings.
type ServerConfig struct {
	Name            string   `json:"name"`
	Host            string   `json:"host"`
	Port            int      `json:"port"`
	RCONEnabled     bool     `json:"rcon_enabled"`
	RCONHost        string   `json:"rcon_host"`
	RCONPort        int      `json:"rcon_port"`
	RCONPassword    string   `json:"rcon_password"`
	GroupIDs        []int64  `json:"group_ids"`
	CommandPrefix   string   `json:"command_prefix"`
	CommandUsers    []int64  `json:"command_users"`
	MaskWords       []string `json:"mask_words"`
	WSEnabled       bool     `json:"ws_enabled"`
	WSURL           string   `json:"ws_url"`
	WSToken         string   `json:"ws_token"`
	WSMaxAttempts   int      `json:"ws_max_attempts"`
	ChatSyncEnabled bool     `json:"chat_sync_enabled"`
	SyncEvents      []string `json:"sync_events"`
	SayPrefix       string   `json:"say_prefix"`
}

func defaultConfig() Config {
	return Config{
		Enabled:       true,
		PingTimeoutMS: defaultPingTimeoutMS,
		WSServerAddr:  defaultWSServerAddr,
		WSServerPath:  defaultWSServerPath,
	}
}

func parseConfig(view sdk.ConfigView) Config {
	cfg := defaultConfig()
	if view == nil {
		return cfg
	}
	cfg.Enabled = readConfigBool(view, "enabled", cfg.Enabled)
	cfg.AllowPrivateHosts = readConfigBool(view, "allow_private_hosts", cfg.AllowPrivateHosts)
	if timeout, ok := readConfigInt(view, "ping_timeout_ms"); ok {
		cfg.PingTimeoutMS = clampInt(timeout, minPingTimeoutMS, maxPingTimeoutMS)
	}
	cfg.WSServerEnabled = readConfigBool(view, "ws_server_enabled", cfg.WSServerEnabled)
	cfg.WSServerAddr = strings.TrimSpace(readConfigString(view, "ws_server_addr", cfg.WSServerAddr))
	if cfg.WSServerAddr == "" {
		cfg.WSServerAddr = defaultWSServerAddr
	}
	cfg.WSServerPath = normalizeWSPath(readConfigString(view, "ws_server_path", cfg.WSServerPath))
	cfg.WSServerToken = readConfigString(view, "ws_server_token", cfg.WSServerToken)
	cfg.SendGroupName = readConfigBool(view, "send_group_name", cfg.SendGroupName)
	cfg.ChatImageEnabled = readConfigBool(view, "chat_image_enabled", cfg.ChatImageEnabled)

	raw, ok := view.Get("servers")
	if !ok {
		return cfg
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return cfg
	}
	for _, entry := range entries {
		var server ServerConfig
		if err := json.Unmarshal(entry, &server); err != nil {
			continue
		}
		if normalizeServer(&server) {
			cfg.Servers = append(cfg.Servers, server)
		}
	}
	return cfg
}

func normalizeServer(server *ServerConfig) bool {
	if server == nil {
		return false
	}
	server.Host = strings.TrimSpace(server.Host)
	if server.Host == "" {
		return false
	}
	server.Name = strings.TrimSpace(server.Name)
	server.RCONHost = strings.TrimSpace(server.RCONHost)
	if server.RCONHost == "" {
		server.RCONHost = server.Host
	}
	if server.Port <= 0 || server.Port > 65535 {
		server.Port = defaultSLPPort
	}
	if server.RCONPort <= 0 || server.RCONPort > 65535 {
		server.RCONPort = defaultRCONPort
	}
	if server.CommandPrefix == "" {
		server.CommandPrefix = defaultCommandPrefix
	}
	server.WSURL = strings.TrimSpace(server.WSURL)
	if server.WSMaxAttempts < 0 {
		server.WSMaxAttempts = 0
	}
	server.SyncEvents = normalizeSyncEvents(server.SyncEvents)
	if server.SayPrefix == "" {
		server.SayPrefix = defaultSayPrefix
	}
	if len(server.MaskWords) > 0 {
		words := make([]string, 0, len(server.MaskWords))
		for _, word := range server.MaskWords {
			if word == "" {
				continue
			}
			words = append(words, word)
		}
		server.MaskWords = words
	}
	return true
}

func normalizeSyncEvents(events []string) []string {
	result := make([]string, 0, len(events))
	seen := make(map[string]struct{}, len(events))
	for _, event := range events {
		event = strings.TrimSpace(event)
		if event == "" {
			continue
		}
		canonical := canonicalEventKind(event)
		if canonical == "" {
			canonical = strings.ToLower(event)
		}
		if _, exists := seen[canonical]; exists {
			continue
		}
		seen[canonical] = struct{}{}
		result = append(result, canonical)
	}
	if len(result) == 0 {
		return append([]string(nil), defaultSyncEvents...)
	}
	return result
}

func normalizeWSPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return defaultWSServerPath
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return path
}

func readConfigString(view sdk.ConfigView, key, fallback string) string {
	raw, ok := view.Get(key)
	if !ok || strings.TrimSpace(string(raw)) == "null" {
		return fallback
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return fallback
	}
	return value
}

func readConfigBool(view sdk.ConfigView, key string, fallback bool) bool {
	raw, ok := view.Get(key)
	if !ok || strings.TrimSpace(string(raw)) == "null" {
		return fallback
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return fallback
	}
	return value
}

func readConfigInt(view sdk.ConfigView, key string) (int, bool) {
	raw, ok := view.Get(key)
	if !ok || strings.TrimSpace(string(raw)) == "null" {
		return 0, false
	}
	var value int
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, false
	}
	return value, true
}

func clampInt(value, minValue, maxValue int) int {
	if value < minValue {
		return minValue
	}
	if value > maxValue {
		return maxValue
	}
	return value
}

// ConfigSchema declares the operator-facing settings for the control plane.
func (*plugin) ConfigSchema() sdk.ConfigSchema {
	minPing := float64(minPingTimeoutMS)
	maxPing := float64(maxPingTimeoutMS)
	return sdk.ConfigSchema{
		Description: "Minecraft Java 服务器状态查询、Source RCON 远程管理与 WebSocket 双向互通。",
		Fields: []sdk.ConfigField{
			{
				Key:         "enabled",
				Kind:        sdk.ConfigFieldBool,
				Default:     true,
				Title:       "启用 Minecraft 桥接",
				Description: "关闭后停止响应 #mc帮助、#mc状态、#mcping、#mcst、#mcsa、群聊 RCON 命令与 WebSocket 双向互通。",
			},
			{
				Key:         "allow_private_hosts",
				Kind:        sdk.ConfigFieldBool,
				Default:     false,
				Title:       "允许私网地址",
				Description: "开启后 #mcping 与服务器状态查询可访问回环、私网、链路本地等地址；默认仅允许公网地址。",
			},
			{
				Key:         "ping_timeout_ms",
				Kind:        sdk.ConfigFieldInt,
				Default:     defaultPingTimeoutMS,
				Min:         &minPing,
				Max:         &maxPing,
				Title:       "查询超时（毫秒）",
				Description: "SLP 查询与 RCON 命令的网络超时时间，合法范围为 500–15000 毫秒。",
			},
			{
				Key:         "ws_server_enabled",
				Kind:        sdk.ConfigFieldBool,
				Default:     false,
				Title:       "启用反向 WebSocket 服务端",
				Description: "开启后监听 ws_server_addr 与 ws_server_path，接受 Minecraft 服务端主动连入并同步事件。",
			},
			{
				Key:         "ws_server_addr",
				Kind:        sdk.ConfigFieldString,
				Default:     defaultWSServerAddr,
				Title:       "反向 WebSocket 监听地址",
				Description: "反向 WebSocket 服务端监听地址，默认 127.0.0.1:8090。",
			},
			{
				Key:         "ws_server_path",
				Kind:        sdk.ConfigFieldString,
				Default:     defaultWSServerPath,
				Title:       "反向 WebSocket 路径",
				Description: "反向 WebSocket 服务端挂载路径，默认 /minecraft/ws。",
			},
			{
				Key:         "ws_server_token",
				Kind:        sdk.ConfigFieldString,
				Secret:      true,
				Title:       "反向 WebSocket 鉴权令牌",
				Description: "反向 WebSocket 客户端的 Bearer 令牌；留空时不校验。",
			},
			{
				Key:         "send_group_name",
				Kind:        sdk.ConfigFieldBool,
				Default:     false,
				Title:       "QQ 消息附带群名",
				Description: "开启后 QQ 群消息同步到 Minecraft 时在发送者前缀中附带群名称。",
			},
			{
				Key:         "chat_image_enabled",
				Kind:        sdk.ConfigFieldBool,
				Default:     false,
				Title:       "启用聊天图片 CICode",
				Description: "开启后将 QQ 图片消息编码为 Minecraft ChatImage 的 CICode 文本；关闭时降级为可点击的 [图片] 提示。",
			},
			{
				Key:         "servers",
				Kind:        sdk.ConfigFieldList,
				Default:     []string{},
				Secret:      true,
				Title:       "服务器列表",
				Description: "服务器对象数组，每项包含 name、host、port、rcon_enabled、rcon_host、rcon_port、rcon_password、group_ids、command_prefix、command_users、mask_words、ws_enabled、ws_url、ws_token、ws_max_attempts、chat_sync_enabled、sync_events 与 say_prefix。",
			},
		},
	}
}
