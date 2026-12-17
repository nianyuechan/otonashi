package config

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/observability"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"gopkg.in/yaml.v3"
)

const (
	DefaultDebugReply      = "[Otonashi] M1 调试回复"
	DefaultOneBotReadLimit = 16 << 20
	MaxOneBotReadLimit     = 64 << 20
	MaxOneBotAccounts      = 32
)

type Config struct {
	OneBot        OneBot        `yaml:"onebot"`
	Render        Render        `yaml:"render"`
	Log           Log           `yaml:"log"`
	Debug         Debug         `yaml:"debug"`
	Dispatch      Dispatch      `yaml:"dispatch"`
	Plugins       Plugins       `yaml:"plugins"`
	Storage       Storage       `yaml:"storage"`
	Observability Observability `yaml:"observability"`
	Control       Control       `yaml:"control"`
}

// Control configures the built-in web control plane (ADR 0025). It is disabled
// by default: an empty/disabled block listens on no port and starts no
// goroutine. When enabled it must bind loopback and carry a non-empty token;
// the token can be overridden with OTONASHI_CONTROL_TOKEN so deployments can
// inject it without writing it to disk.
type Control struct {
	Enabled    bool          `yaml:"enabled"`
	Listen     string        `yaml:"listen"`
	Token      string        `yaml:"token"`
	SessionTTL time.Duration `yaml:"session_ttl"`
}

// NeedsSetup reports whether the configuration is in the portable first-run
// setup mode: the control plane is enabled, but no OneBot connection carries
// an access token yet. In that mode the application starts the control plane
// (and skips the OneBot loops) so the operator can finish configuration from
// the browser. A control-disabled configuration with an empty token never
// enters setup mode; Validate rejects that combination outright.
func (c Config) NeedsSetup() bool {
	if !c.Control.Enabled {
		return false
	}
	if c.OneBot.ReverseWS.Enabled && strings.TrimSpace(c.OneBot.ReverseWS.EffectiveAccessToken(c.OneBot.AccessToken)) != "" {
		return false
	}
	connections := c.OneBot.Connections()
	if len(connections) == 0 {
		return true
	}
	for _, connection := range connections {
		if strings.TrimSpace(connection.AccessToken) != "" {
			return false
		}
	}
	return true
}

const (
	// ControlTokenEnv overrides control.token at startup.
	ControlTokenEnv = "OTONASHI_CONTROL_TOKEN"
	// DefaultControlListen keeps the control plane on the local machine only.
	DefaultControlListen = "127.0.0.1:6060"
	// DefaultControlSessionTTL bounds how long a login stays valid.
	DefaultControlSessionTTL = 8 * time.Hour
	// MinControlSessionTTL and MaxControlSessionTTL bound the configured
	// lifetime of a signed control session.
	MinControlSessionTTL = time.Minute
	MaxControlSessionTTL = 168 * time.Hour
)

// EffectiveListen returns the configured listen address or the loopback
// default. It never widens the address.
func (c Control) EffectiveListen() string {
	if strings.TrimSpace(c.Listen) == "" {
		return DefaultControlListen
	}
	return c.Listen
}

// EffectiveSessionTTL returns the configured session lifetime or the default.
func (c Control) EffectiveSessionTTL() time.Duration {
	if c.SessionTTL <= 0 {
		return DefaultControlSessionTTL
	}
	return c.SessionTTL
}

// Observability 控制只读诊断端点。StatusAddr 为空时不监听任何端口；
// 非空时必须是 loopback 地址（127.0.0.0/8 或 ::1），由 Validate 提前拒绝。
// 环境变量 OTONASHI_STATUS_ADDR 会覆盖该字段（见 internal/app）。
type Observability struct {
	StatusAddr string `yaml:"status_addr"`
}

// Dispatch 控制入站事件的并发处理上限与过载队列容量。
type Dispatch struct {
	MaxConcurrent int `yaml:"max_concurrent"`
	QueueSize     int `yaml:"queue_size"`
	// HandlerTimeout 是单个事件 handler 链的执行上限；0 表示使用 dispatch
	// 包的默认 30s，负值由 Validate 拒绝。
	HandlerTimeout time.Duration `yaml:"handler_timeout"`
}

type Storage struct {
	Backend string       `yaml:"backend"`
	Path    string       `yaml:"path"`
	Redis   RedisStorage `yaml:"redis"`
}

// BackendKind is the single normalization entry point shared by validation and
// the storage factory. It trims surrounding whitespace, folds case, and maps an
// empty value to the documented "sqlite" default, so a configured " redis "
// cannot validate as Redis and then silently open SQLite (or the reverse).
func (s Storage) BackendKind() string {
	backend := strings.ToLower(strings.TrimSpace(s.Backend))
	if backend == "" {
		backend = "sqlite"
	}
	return backend
}

type RedisStorage struct {
	Addr         string        `yaml:"addr"`
	Username     string        `yaml:"username"`
	Password     string        `yaml:"password"`
	DB           int           `yaml:"db"`
	MaxRetries   int           `yaml:"max_retries"`
	DialTimeout  time.Duration `yaml:"dial_timeout"`
	ReadTimeout  time.Duration `yaml:"read_timeout"`
	WriteTimeout time.Duration `yaml:"write_timeout"`
}

// Plugins configures trusted account owners and plugin admission policies.
type Plugins struct {
	Masters             map[int64][]int64              `yaml:"masters"`
	AllowedCapabilities []sdk.Capability               `yaml:"allowed_capabilities"`
	AllowUsers          []int64                        `yaml:"allow_users"`
	DenyUsers           []int64                        `yaml:"deny_users"`
	AllowGroups         []int64                        `yaml:"allow_groups"`
	DenyGroups          []int64                        `yaml:"deny_groups"`
	Cooldown            time.Duration                  `yaml:"cooldown"`
	Settings            map[string]pluginconfig.Layers `yaml:"settings"`
	// EmojiLibraryRoot optionally names an absolute local directory whose
	// manifest.json is loaded once at startup into a read-only emoji snapshot.
	// Empty keeps the explicit no-material behaviour. The path is never written
	// back and is not exposed to plugins or status output.
	EmojiLibraryRoot string `yaml:"emoji_library_root"`
	// EmojiLibraryRoots optionally overrides that default root per bot account.
	// A positive account id always wins: a non-empty root loads that account's
	// own snapshot, an explicit empty string disables material for it, and an
	// unmapped account falls back to EmojiLibraryRoot. The table is read once at
	// startup; it never triggers a watcher, reload or download.
	EmojiLibraryRoots EmojiLibraryAccountRoots `yaml:"emoji_library_roots"`
}

func (p Plugins) SDKPolicy() sdk.Policy {
	return sdk.Policy{
		Masters: p.Masters, AllowedCapabilities: p.AllowedCapabilities,
		AllowUsers: p.AllowUsers, DenyUsers: p.DenyUsers,
		AllowGroups: p.AllowGroups, DenyGroups: p.DenyGroups, Cooldown: p.Cooldown,
	}
}

type OneBot struct {
	URL               string        `yaml:"url"`
	AccessToken       string        `yaml:"access_token"`
	RequestTimeout    time.Duration `yaml:"request_timeout"`
	HeartbeatInterval time.Duration `yaml:"heartbeat_interval"`
	ReadLimit         int64         `yaml:"read_limit"`
	Reconnect         Reconnect     `yaml:"reconnect"`
	// Accounts enables multi-account mode. Empty keeps the legacy single
	// connection assembled from the fields above. Entries inherit URL,
	// AccessToken, timeouts and reconnect settings when their own URL/token are
	// empty, so an operator can share those values or override each account.
	Accounts []OneBotAccount `yaml:"accounts"`
	// DefaultAccount is the account used by accountless senders (tasks and
	// proactive pushes) when Outgoing.AccountID is zero. Zero means "the sole
	// configured account", and is required to be explicit when several accounts
	// are configured.
	DefaultAccount int64 `yaml:"default_account"`
	// ReverseWS accepts protocol-side initiated OneBot v11 websocket
	// connections. It is independent from the forward dial connections above;
	// both can run at the same time.
	ReverseWS ReverseWS `yaml:"reverse_ws"`
}

// ReverseWS configures the OneBot v11 reverse websocket server. The protocol
// end (NapCat/Lagrange/SnowLuma) dials this address, sends X-Self-ID, and then
// exchanges the same Universal actions as a forward connection.
type ReverseWS struct {
	Enabled     bool   `yaml:"enabled"`
	Listen      string `yaml:"listen"`
	Path        string `yaml:"path"`
	AccessToken string `yaml:"access_token"`
}

const (
	DefaultReverseWSListen = "127.0.0.1:3002"
	DefaultReverseWSPath   = "/onebot/v11/ws"
)

func (r ReverseWS) EffectiveListen() string {
	if strings.TrimSpace(r.Listen) == "" {
		return DefaultReverseWSListen
	}
	return r.Listen
}

func (r ReverseWS) EffectivePath() string {
	if strings.TrimSpace(r.Path) == "" {
		return DefaultReverseWSPath
	}
	return r.Path
}

// EffectiveAccessToken falls back to the forward access token, matching the
// accounts inheritance rule so one secret can cover both connection modes.
func (r ReverseWS) EffectiveAccessToken(fallback string) string {
	if strings.TrimSpace(r.AccessToken) == "" {
		return fallback
	}
	return r.AccessToken
}

// OneBotAccount is one independently dialled OneBot connection. SelfID is
// optional: when set, the connection must report the same self_id and the
// router knows the account before the first event; when zero, identity is
// learned from get_login_info or the first event carrying self_id.
type OneBotAccount struct {
	SelfID      int64  `yaml:"self_id"`
	URL         string `yaml:"url"`
	AccessToken string `yaml:"access_token"`
}

// OneBotConnection is the normalized connection form consumed by the app.
type OneBotConnection struct {
	SelfID      int64
	URL         string
	AccessToken string
}

// Connections returns the connections to dial. Legacy single-account configs
// produce exactly one entry from the top-level fields; multi-account configs
// produce one entry per account and inherit missing URL/token values.
func (o OneBot) Connections() []OneBotConnection {
	if len(o.Accounts) == 0 {
		// The legacy top-level block has no identity field. default_account is
		// only the accountless-send fallback, not a pin on the live self_id.
		// An empty URL means this deployment is reverse-WS only; returning no
		// dial connections keeps that mode from inventing a bogus endpoint.
		if strings.TrimSpace(o.URL) == "" {
			return nil
		}
		return []OneBotConnection{{SelfID: 0, URL: o.URL, AccessToken: o.AccessToken}}
	}
	connections := make([]OneBotConnection, len(o.Accounts))
	for i, account := range o.Accounts {
		endpoint := account.URL
		if endpoint == "" {
			endpoint = o.URL
		}
		token := account.AccessToken
		if token == "" {
			token = o.AccessToken
		}
		connections[i] = OneBotConnection{SelfID: account.SelfID, URL: endpoint, AccessToken: token}
	}
	return connections
}

type Reconnect struct {
	Initial time.Duration `yaml:"initial"`
	Max     time.Duration `yaml:"max"`
}

type Log struct {
	Level string `yaml:"level"`
}

type Debug struct {
	Enabled bool   `yaml:"enabled"`
	Reply   string `yaml:"reply"`
}

type Render struct {
	URL           string        `yaml:"url"`
	Timeout       time.Duration `yaml:"timeout"`
	MaxRetries    int           `yaml:"max_retries"`
	RetryBackoff  time.Duration `yaml:"retry_backoff"`
	MaxConcurrent int           `yaml:"max_concurrent"`
	FallbackText  string        `yaml:"fallback_text"`
	AuthToken     string        `yaml:"auth_token"`
}

func Default() Config {
	return Config{
		OneBot: OneBot{
			URL:               "ws://127.0.0.1:3001/",
			RequestTimeout:    30 * time.Second,
			HeartbeatInterval: 20 * time.Second,
			ReadLimit:         DefaultOneBotReadLimit,
			Reconnect: Reconnect{
				Initial: 500 * time.Millisecond,
				Max:     30 * time.Second,
			},
		},
		Render: Render{
			URL:           "http://127.0.0.1:8080",
			Timeout:       15 * time.Second,
			MaxRetries:    1,
			RetryBackoff:  100 * time.Millisecond,
			MaxConcurrent: 4,
			FallbackText:  "图片暂时不可用",
		},
		Log:      Log{Level: "info"},
		Debug:    Debug{Reply: DefaultDebugReply},
		Dispatch: Dispatch{MaxConcurrent: 256, QueueSize: 1024, HandlerTimeout: 30 * time.Second},
		Storage:  Storage{Backend: "sqlite", Path: "data/plugin-state.sqlite"},
		// 只读状态端点默认关闭；启用时只允许回环地址。
		Observability: Observability{StatusAddr: ""},
		// 内置 Web 控制面默认关闭；不监听端口、不启动协程。
		Control: Control{Enabled: false, Listen: DefaultControlListen, SessionTTL: DefaultControlSessionTTL},
	}
}

// controlTokenPlaceholder is replaced with a freshly generated 32-byte random
// hex token when the first-run configuration template is written.
const controlTokenPlaceholder = "__CONTROL_TOKEN__"

// defaultConfigTemplate is written when the requested configuration file does
// not exist. It is a bootable portable template: the loopback control plane is
// enabled with a freshly generated token while onebot.access_token stays empty,
// which puts the process into setup mode (Validate accepts it and
// Config.NeedsSetup reports true) instead of exiting immediately.
const defaultConfigTemplate = `# Otonashi 首次启动配置模板
# 本模板可立即启动：内置 Web 控制面默认启用并已生成随机登录令牌，
# 未填写 onebot.access_token 时进入待配模式（只启动控制面，不连接协议端）。
# 在浏览器完成配置或手动填写下面的 onebot.access_token 后重启即可连接协议端。
onebot:
  # 协议端（NapCat / Lagrange / SnowLuma 等）正向 WebSocket 地址。
  url: "ws://127.0.0.1:3001/"
  # 必填：与协议端配置中的 access_token 保持一致；不要提交真实 token。
  access_token: ""
  request_timeout: 30s
  heartbeat_interval: 20s
  read_limit: 16777216
  reconnect:
    initial: 500ms
    max: 30s
  # 单账号模式保持 accounts 为空；多账号可参考 config.example.yaml。
  accounts: []
  default_account: 0
  # 可选反向 WebSocket：让协议端主动连入 Otonashi（与上面的正向 url 可同时使用）。
  # enabled 为 true 时，listen 需要与协议端填写的反向地址一致；access_token
  # 留空则复用上面的 onebot.access_token。
  reverse_ws:
    enabled: false
    listen: "127.0.0.1:3002"
    path: "/onebot/v11/ws"
    access_token: ""
render:
  # 本地 go-render 服务地址；如果 go-render 使用 -addr 改了端口，这里同步修改。
  url: "http://127.0.0.1:8080"
  timeout: 15s
  max_retries: 1
  retry_backoff: 100ms
  max_concurrent: 4
  fallback_text: "图片暂时不可用"
  auth_token: ""
log:
  level: info
dispatch:
  max_concurrent: 256
  queue_size: 1024
  handler_timeout: 30s
debug:
  enabled: false
  reply: "[Otonashi] M1 调试回复"
storage:
  backend: sqlite
  # 相对启动目录；建议使用绝对路径或确保启动目录稳定。
  path: "data/plugin-state.sqlite"
  redis:
    addr: "127.0.0.1:6379"
    username: ""
    password: ""
    db: 0
    max_retries: 2
    dial_timeout: 2s
    read_timeout: 2s
    write_timeout: 2s
observability:
  status_addr: ""
control:
  # 内置 Web 控制面：首次启动默认启用，只允许监听回环地址，令牌已完成随机生成。
  # 未启用时不监听端口、不启动协程。详见 docs/adr/0025-builtin-web-control-plane.md。
  enabled: true
  listen: "127.0.0.1:6060"
  token: "__CONTROL_TOKEN__"
  session_ttl: 8h
plugins:
  # 主人权限按机器人账号配置，格式为 {机器人账号: [主人QQ号]}。
  # 例：masters: {10001: [123456789]}
  # 留空表示不授予任何人主人权限；#状态、#重载配置、#撤回 等主人指令不会生效。
  masters: {}
  allowed_capabilities: []
  allow_users: []
  deny_users: []
  allow_groups: []
  deny_groups: []
  cooldown: 0s
  emoji_library_root: ""
  emoji_library_roots: {}
  settings: {}
`

// LoadOrCreate loads path, or creates a bootable portable template when it does
// not exist. The bool result reports that a template was written; the returned
// Config is always loaded and validated from the file, so a freshly created
// setup-mode template can be run immediately. Other I/O or validation errors
// are returned unchanged.
func LoadOrCreate(path string) (Config, bool, error) {
	cfg, err := Load(path)
	if err == nil {
		return cfg, false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return Config{}, false, err
	}
	created, writeErr := writeDefaultTemplate(path)
	if writeErr != nil {
		return Config{}, false, writeErr
	}
	cfg, err = Load(path)
	if err != nil {
		return Config{}, created, err
	}
	return cfg, created, nil
}

// generateControlToken returns 32 random bytes encoded as lowercase hex.
func generateControlToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate control token: %w", err)
	}
	return hex.EncodeToString(raw), nil
}

func writeDefaultTemplate(path string) (bool, error) {
	dir := filepath.Dir(path)
	if dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return false, fmt.Errorf("create config directory: %w", err)
		}
	}
	token, err := generateControlToken()
	if err != nil {
		return false, err
	}
	rendered := strings.Replace(defaultConfigTemplate, controlTokenPlaceholder, token, 1)
	if rendered == defaultConfigTemplate {
		return false, errors.New("config template is missing the control token placeholder")
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, fmt.Errorf("create config template: %w", err)
	}
	if _, err := file.WriteString(rendered); err != nil {
		file.Close()
		_ = os.Remove(path)
		return false, fmt.Errorf("write config template: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return false, fmt.Errorf("close config template: %w", err)
	}
	return true, nil
}

func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}

	cfg := Default()
	// yaml leaves a null field at its zero value before it ever calls a
	// field-level Unmarshaler, so `emoji_library_roots: null` would silently
	// look like an absent field. The contract says the field must be a mapping:
	// reject the null shape explicitly, with the same narrow scope as the field
	// itself and without touching the rest of the decoder.
	if err := rejectNullEmojiLibraryRoots(data); err != nil {
		return Config{}, err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// rejectNullEmojiLibraryRoots inspects only the plugins.emoji_library_roots node.
// A syntactic error elsewhere is left to the real decoder, which reports it with
// line information.
func rejectNullEmojiLibraryRoots(data []byte) error {
	var probe struct {
		Plugins struct {
			Roots yaml.Node `yaml:"emoji_library_roots"`
		} `yaml:"plugins"`
	}
	if err := yaml.NewDecoder(bytes.NewReader(data)).Decode(&probe); err != nil {
		return nil
	}
	if probe.Plugins.Roots.Kind == 0 {
		// The field is absent; there is no node to judge.
		return nil
	}
	if probe.Plugins.Roots.ShortTag() != "!!null" {
		return nil
	}
	return fmt.Errorf("decode config: plugins.emoji_library_roots must be a mapping of account ids to absolute local directories")
}

func (c Config) validateOneBot() error {
	reverse := c.OneBot.ReverseWS
	// When the control plane is enabled, an empty OneBot token selects setup
	// mode: the process starts the control plane and skips OneBot instead of
	// rejecting the configuration. A control-disabled deployment still requires
	// a token.
	setup := c.Control.Enabled
	if reverse.Enabled {
		if err := validateReverseWS(reverse, c.OneBot.AccessToken); err != nil {
			return err
		}
	}
	if len(c.OneBot.Accounts) == 0 {
		if strings.TrimSpace(c.OneBot.URL) == "" {
			if !reverse.Enabled {
				return fmt.Errorf("onebot.url is required when onebot.reverse_ws is disabled")
			}
			if strings.TrimSpace(c.OneBot.AccessToken) == "" && strings.TrimSpace(reverse.AccessToken) == "" {
				return fmt.Errorf("onebot.access_token is required for reverse_ws")
			}
		} else if err := validateOneBotEndpoint("onebot", c.OneBot.URL, c.OneBot.AccessToken, setup); err != nil {
			return err
		}
		if c.OneBot.DefaultAccount < 0 {
			return fmt.Errorf("onebot.default_account must be non-negative")
		}
	} else {
		if len(c.OneBot.Accounts) > MaxOneBotAccounts {
			return fmt.Errorf("onebot.accounts supports at most %d entries", MaxOneBotAccounts)
		}
		if c.OneBot.DefaultAccount < 0 {
			return fmt.Errorf("onebot.default_account must be non-negative")
		}
		seen := make(map[int64]struct{}, len(c.OneBot.Accounts))
		allIdentitiesKnown := true
		for i, account := range c.OneBot.Accounts {
			if account.SelfID < 0 {
				return fmt.Errorf("onebot.accounts[%d].self_id must be non-negative", i)
			}
			if account.SelfID > 0 {
				if _, exists := seen[account.SelfID]; exists {
					return fmt.Errorf("onebot.accounts contains duplicate self_id %d", account.SelfID)
				}
				seen[account.SelfID] = struct{}{}
			} else {
				allIdentitiesKnown = false
			}
			endpoint := account.URL
			if endpoint == "" {
				endpoint = c.OneBot.URL
			}
			token := account.AccessToken
			if token == "" {
				token = c.OneBot.AccessToken
			}
			if err := validateOneBotEndpoint(fmt.Sprintf("onebot.accounts[%d]", i), endpoint, token, setup); err != nil {
				return err
			}
		}
		if c.OneBot.DefaultAccount > 0 && allIdentitiesKnown && !reverse.Enabled {
			if _, ok := seen[c.OneBot.DefaultAccount]; !ok {
				return fmt.Errorf("onebot.default_account %d is not one of onebot.accounts", c.OneBot.DefaultAccount)
			}
		}
	}
	if c.OneBot.RequestTimeout <= 0 || c.OneBot.HeartbeatInterval <= 0 {
		return fmt.Errorf("onebot timeouts must be positive")
	}
	if c.OneBot.Reconnect.Initial <= 0 || c.OneBot.Reconnect.Max < c.OneBot.Reconnect.Initial {
		return fmt.Errorf("onebot.reconnect requires 0 < initial <= max")
	}
	if c.OneBot.ReadLimit <= 0 || c.OneBot.ReadLimit > MaxOneBotReadLimit {
		return fmt.Errorf("onebot.read_limit must be between 1 and %d", MaxOneBotReadLimit)
	}
	return nil
}

func validateReverseWS(reverse ReverseWS, fallbackToken string) error {
	if strings.TrimSpace(reverse.Listen) != "" {
		_, port, err := net.SplitHostPort(strings.TrimSpace(reverse.Listen))
		if err != nil || strings.TrimSpace(port) == "" {
			return fmt.Errorf("onebot.reverse_ws.listen must be a host:port address")
		}
		if value, err := strconv.Atoi(port); err != nil || value < 1 || value > 65535 {
			return fmt.Errorf("onebot.reverse_ws.listen has an invalid port")
		}
	}
	path := strings.TrimSpace(reverse.EffectivePath())
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, " \t\r\n") {
		return fmt.Errorf("onebot.reverse_ws.path must start with / and contain no whitespace")
	}
	if strings.TrimSpace(reverse.EffectiveAccessToken(fallbackToken)) == "" {
		return fmt.Errorf("onebot.reverse_ws.access_token is required")
	}
	return nil
}

func validateOneBotEndpoint(prefix, rawURL, token string, allowEmptyToken bool) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || (u.Scheme != "ws" && u.Scheme != "wss") {
		return fmt.Errorf("%s.url must be an absolute ws:// or wss:// URL", prefix)
	}
	if u.User != nil {
		return fmt.Errorf("%s.url must not contain credentials", prefix)
	}
	if sensitiveQueryValue(u.Query()) {
		return fmt.Errorf("%s.url must not contain credentials in query parameters", prefix)
	}
	if strings.TrimSpace(token) == "" && !allowEmptyToken {
		return fmt.Errorf("%s.access_token is required", prefix)
	}
	return nil
}

func (c Config) Validate() error {
	switch backend := c.Storage.BackendKind(); backend {
	case "sqlite":
		if strings.TrimSpace(c.Storage.Path) == "" || c.Storage.Path == ":memory:" {
			return fmt.Errorf("storage.path must name a persistent database file")
		}
	case "redis":
		if strings.TrimSpace(c.Storage.Redis.Addr) == "" {
			return fmt.Errorf("storage.redis.addr is required when storage.backend is redis")
		}
		if c.Storage.Redis.DB < 0 || c.Storage.Redis.MaxRetries < 0 {
			return fmt.Errorf("storage.redis.db and max_retries must be non-negative")
		}
	default:
		return fmt.Errorf("storage.backend must be sqlite or redis")
	}
	if _, err := pluginconfig.New(c.Plugins.Settings); err != nil {
		return fmt.Errorf("plugins.settings: %w", err)
	}
	if strings.TrimSpace(c.Plugins.EmojiLibraryRoot) != "" {
		if strings.TrimSpace(c.Plugins.EmojiLibraryRoot) != c.Plugins.EmojiLibraryRoot {
			return fmt.Errorf("plugins.emoji_library_root must not have surrounding whitespace")
		}
		if !filepath.IsAbs(c.Plugins.EmojiLibraryRoot) {
			return fmt.Errorf("plugins.emoji_library_root must be an absolute local directory")
		}
		if strings.HasPrefix(c.Plugins.EmojiLibraryRoot, `\\`) || strings.HasPrefix(c.Plugins.EmojiLibraryRoot, `//`) {
			return fmt.Errorf("plugins.emoji_library_root must be an absolute local directory, not a network or device path")
		}
	}
	if err := c.Plugins.EmojiLibraryRoots.Validate(); err != nil {
		return fmt.Errorf("plugins.emoji_library_roots %w", err)
	}
	if err := c.validateOneBot(); err != nil {
		return err
	}
	switch strings.ToLower(c.Log.Level) {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("log.level must be debug, info, warn, or error")
	}
	if c.Debug.Reply == "" {
		return fmt.Errorf("debug.reply must not be empty")
	}
	renderURL, err := url.Parse(c.Render.URL)
	if err != nil || renderURL.Host == "" || (renderURL.Scheme != "http" && renderURL.Scheme != "https") {
		return fmt.Errorf("render.url must be an absolute http:// or https:// URL")
	}
	if renderURL.User != nil {
		return fmt.Errorf("render.url must not contain credentials")
	}
	if c.Render.Timeout <= 0 || c.Render.RetryBackoff < 0 {
		return fmt.Errorf("render.timeout must be positive and retry_backoff non-negative")
	}
	if c.Render.MaxRetries < 0 || c.Render.MaxRetries > 10 || c.Render.MaxConcurrent <= 0 {
		return fmt.Errorf("render requires 0 <= max_retries <= 10 and max_concurrent > 0")
	}
	if strings.TrimSpace(c.Render.FallbackText) == "" {
		return fmt.Errorf("render.fallback_text must not be empty")
	}
	if c.Render.AuthToken != "" && (strings.TrimSpace(c.Render.AuthToken) != c.Render.AuthToken || strings.ContainsAny(c.Render.AuthToken, "\r\n")) {
		return fmt.Errorf("render.auth_token must be a single line without surrounding whitespace")
	}
	if c.Plugins.Cooldown < 0 {
		return fmt.Errorf("plugins.cooldown must be non-negative")
	}
	if c.Dispatch.MaxConcurrent <= 0 || c.Dispatch.MaxConcurrent > 4096 {
		return fmt.Errorf("dispatch.max_concurrent must be between 1 and 4096")
	}
	if c.Dispatch.QueueSize <= 0 || c.Dispatch.QueueSize > 1<<20 {
		return fmt.Errorf("dispatch.queue_size must be between 1 and %d", 1<<20)
	}
	if c.Dispatch.HandlerTimeout < 0 {
		return fmt.Errorf("dispatch.handler_timeout must be non-negative")
	}
	for account, users := range c.Plugins.Masters {
		if account <= 0 {
			return fmt.Errorf("plugins.masters requires positive account ids")
		}
		for _, user := range users {
			if user <= 0 {
				return fmt.Errorf("plugins.masters requires positive user ids")
			}
		}
	}
	for _, ids := range [][]int64{c.Plugins.AllowUsers, c.Plugins.DenyUsers, c.Plugins.AllowGroups, c.Plugins.DenyGroups} {
		for _, id := range ids {
			if id <= 0 {
				return fmt.Errorf("plugin subject lists require positive ids")
			}
		}
	}
	for _, capability := range c.Plugins.AllowedCapabilities {
		if strings.TrimSpace(string(capability)) == "" {
			return fmt.Errorf("plugins.allowed_capabilities must not contain blank entries")
		}
	}
	if strings.TrimSpace(c.Observability.StatusAddr) != "" {
		if err := observability.ValidateLoopbackAddr(c.Observability.StatusAddr); err != nil {
			return fmt.Errorf("observability.status_addr: %w", err)
		}
	}
	if err := c.validateControl(); err != nil {
		return err
	}
	return nil
}

func (c Config) validateControl() error {
	control := c.Control
	if strings.TrimSpace(control.Listen) != "" {
		if err := observability.ValidateLoopbackAddr(control.Listen); err != nil {
			return fmt.Errorf("control.listen: %w", err)
		}
	}
	if control.SessionTTL < 0 {
		return fmt.Errorf("control.session_ttl must be non-negative")
	}
	if control.SessionTTL > 0 && control.SessionTTL < MinControlSessionTTL {
		return fmt.Errorf("control.session_ttl must be at least 1m when set")
	}
	if control.SessionTTL > MaxControlSessionTTL {
		return fmt.Errorf("control.session_ttl must not exceed 168h")
	}
	if !control.Enabled {
		return nil
	}
	token := control.Token
	if override := os.Getenv(ControlTokenEnv); override != "" {
		token = override
	}
	if strings.TrimSpace(token) == "" {
		return fmt.Errorf("control.token is required when control.enabled is true")
	}
	if strings.TrimSpace(token) != token || strings.ContainsAny(token, "\r\n") {
		return fmt.Errorf("control.token must be a single line without surrounding whitespace")
	}
	return nil
}

func sensitiveQueryValue(values url.Values) bool {
	for key := range values {
		switch strings.ToLower(key) {
		case "access_token", "token", "secret", "password", "authorization":
			return true
		}
	}
	return false
}
