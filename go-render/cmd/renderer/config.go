package main

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/go-render/internal/observability"
	"github.com/nianyuechan/otonashi/go-render/internal/renderer"
)

// envLookup 返回环境变量值；测试可注入替代。
type envLookup func(string) string

// Config 是 renderer 进程的启动配置。每个字段的 flag 名、类型、默认值、
// 校验规则与说明文本只在本文件定义（单一事实源）；docs/README-go-render.md
// 的参数表以这里为准，TestConfigMatchesREADME 会在两边漂移时失败。
type Config struct {
	Addr      string
	PprofAddr string
	Provider  string
	Chromium  string
	// ChromiumSource records where Chromium came from: "flag", "env", or
	// "auto". It is derived by ParseFlags and is not a CLI flag itself.
	ChromiumSource      string
	Concurrency         int
	QueueSize           int
	MaxTimeout          time.Duration
	BrowserStartTimeout time.Duration
	BodyLimit           int64
	ShutdownTimeout     time.Duration
	AuthToken           string
	AllowNetwork        bool
	AllowWebpage        bool
	WebpageConcurrency  int
	WebpageQueueSize    int
	WebpageAllowedPorts string
	WebpageProxy        string
	// FileRoot is the optional allowlist directory for file_path rendering.
	// Empty keeps file:// rendering disabled (the safe default).
	FileRoot string
}

// Defaults 返回不带任何命令行覆盖时的配置。Chromium 路径取自
// CHROMIUM_PATH 环境变量，与历史行为一致；环境变量未设置时为空，由
// ParseFlags 在 flag 与环境变量均为空时自动探测本机 Chrome/Edge/Chromium
// 填充，探测不到则由 Validate 拒绝。PprofAddr 取自
// OTONASHI_RENDER_PPROF_ADDR，默认空串（关闭）。
// AuthToken 取自 OTONASHI_RENDER_AUTH_TOKEN，默认空串（不鉴权）。AllowNetwork
// 取自 OTONASHI_RENDER_ALLOW_NETWORK，只有显式的 1/true/yes/on 才开启，其余
// 值（包括拼写错误）保持安全的关闭状态。AllowWebpage 同理取自
// OTONASHI_RENDER_ALLOW_WEBPAGE，默认 false；它与 AllowNetwork 相互独立。
// WebpageProxy 取自 OTONASHI_RENDER_WEBPAGE_PROXY，默认空串（关闭）。
func Defaults(env envLookup) Config {
	if env == nil {
		env = func(string) string { return "" }
	}
	return Config{
		Addr:                "127.0.0.1:8080",
		PprofAddr:           env("OTONASHI_RENDER_PPROF_ADDR"),
		Provider:            "chromedp",
		Chromium:            env("CHROMIUM_PATH"),
		Concurrency:         2,
		QueueSize:           16,
		MaxTimeout:          30 * time.Second,
		BrowserStartTimeout: 20 * time.Second,
		BodyLimit:           4 << 20,
		ShutdownTimeout:     15 * time.Second,
		AuthToken:           env("OTONASHI_RENDER_AUTH_TOKEN"),
		AllowNetwork:        envFlag(env("OTONASHI_RENDER_ALLOW_NETWORK")),
		AllowWebpage:        envFlag(env("OTONASHI_RENDER_ALLOW_WEBPAGE")),
		WebpageConcurrency:  1,
		WebpageQueueSize:    8,
		WebpageAllowedPorts: "80,443",
		WebpageProxy:        env("OTONASHI_RENDER_WEBPAGE_PROXY"),
		FileRoot:            env("OTONASHI_RENDER_FILE_ROOT"),
	}
}

func envFlag(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// flagBinder 抽象 flag.FlagSet，便于在测试中绑定并遍历已注册 flag。
type flagBinder interface {
	StringVar(p *string, name, value, usage string)
	IntVar(p *int, name string, value int, usage string)
	Int64Var(p *int64, name string, value int64, usage string)
	DurationVar(p *time.Duration, name string, value time.Duration, usage string)
	BoolVar(p *bool, name string, value bool, usage string)
}

// registerFlags 把配置字段绑定到命令行 flag；默认值来自 base，flag 名与
// 说明文本在此处唯一登记。
func (c *Config) registerFlags(fs flagBinder, base Config) {
	fs.StringVar(&c.Addr, "addr", base.Addr, "HTTP listen address")
	fs.StringVar(&c.PprofAddr, "pprof-addr", base.PprofAddr, "optional loopback pprof listen address (or OTONASHI_RENDER_PPROF_ADDR); disabled when empty")
	fs.StringVar(&c.Provider, "provider", base.Provider, "render provider name; an unknown value lists the registered ones")
	fs.StringVar(&c.Chromium, "chromium", base.Chromium, "path to an existing Chromium/Chrome/Edge executable (or CHROMIUM_PATH)")
	fs.IntVar(&c.Concurrency, "concurrency", base.Concurrency, "number of pooled pages and maximum concurrent renders")
	fs.IntVar(&c.QueueSize, "queue-size", base.QueueSize, "maximum number of queued requests")
	fs.DurationVar(&c.MaxTimeout, "max-timeout", base.MaxTimeout, "maximum per-request queue plus render timeout")
	fs.DurationVar(&c.BrowserStartTimeout, "browser-start-timeout", base.BrowserStartTimeout, "browser and page startup timeout")
	fs.Int64Var(&c.BodyLimit, "body-limit", base.BodyLimit, "maximum JSON request body size in bytes")
	fs.DurationVar(&c.ShutdownTimeout, "shutdown-timeout", base.ShutdownTimeout, "graceful shutdown timeout")
	fs.StringVar(&c.AuthToken, "auth-token", base.AuthToken, "optional bearer token required by POST /v1/render and POST /v1/webpage (or OTONASHI_RENDER_AUTH_TOKEN); authentication is disabled when empty")
	fs.BoolVar(&c.AllowNetwork, "allow-network", base.AllowNetwork, "allow page subresources to reach http(s)/ws(s) networks (or OTONASHI_RENDER_ALLOW_NETWORK); data/about/blob stay allowed, file and other schemes stay blocked")
	fs.BoolVar(&c.AllowWebpage, "allow-webpage", base.AllowWebpage, "enable the independent POST /v1/webpage pool and external page egress (or OTONASHI_RENDER_ALLOW_WEBPAGE); disabled by default and does not affect /v1/render")
	fs.IntVar(&c.WebpageConcurrency, "webpage-concurrency", base.WebpageConcurrency, "number of concurrent webpage inspections in the independent page pool")
	fs.IntVar(&c.WebpageQueueSize, "webpage-queue-size", base.WebpageQueueSize, "maximum number of queued webpage inspections")
	fs.StringVar(&c.WebpageAllowedPorts, "webpage-allow-ports", base.WebpageAllowedPorts, "comma-separated destination ports allowed for webpage navigation")
	fs.StringVar(&c.WebpageProxy, "webpage-proxy", base.WebpageProxy, "optional absolute http(s) upstream proxy for webpage egress (or OTONASHI_RENDER_WEBPAGE_PROXY); disabled when empty")
	fs.StringVar(&c.FileRoot, "render-file-root", base.FileRoot, "optional allowlist directory for file_path rendering (or OTONASHI_RENDER_FILE_ROOT); file:// rendering is disabled when empty")
}

// ParseFlags 解析命令行参数并填充配置；解析失败或校验失败时返回错误。
// Chromium 解析优先级：显式 -chromium > CHROMIUM_PATH > 本机自动探测。
func ParseFlags(args []string, env envLookup) (Config, error) {
	return parseFlagsWithProbe(args, env, defaultBrowserProbe())
}

func parseFlagsWithProbe(args []string, env envLookup, probe browserProbe) (Config, error) {
	probe = probe.withDefaults()
	base := Defaults(env)
	cfg := base
	fs := flag.NewFlagSet("renderer", flag.ContinueOnError)
	cfg.registerFlags(fs, base)
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	chromiumFlagSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "chromium" {
			chromiumFlagSet = true
		}
	})
	switch {
	case chromiumFlagSet:
		cfg.ChromiumSource = "flag"
	case base.Chromium != "":
		cfg.ChromiumSource = "env"
	default:
		cfg.ChromiumSource = "auto"
		if detected, err := detectBrowser(probe); err == nil {
			cfg.Chromium = detected
		}
	}
	if err := cfg.validateWith(probe.stat); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate 逐项检查配置。每条错误都包含三要素：项名（flag "..."）、
// 原因（must be ...）、期望值/取值范围（expected ...），并附上实际值，
// 便于启动日志直接指出哪一项不合法。
func (c Config) Validate() error {
	return c.validateWith(defaultBrowserProbe().stat)
}

func (c Config) validateWith(stat func(string) (os.FileInfo, error)) error {
	var errs []string
	if c.Chromium == "" {
		errs = append(errs, `flag "chromium": must not be empty; no local Chrome/Edge/Chromium executable was detected, expected an existing Chromium/Chrome/Edge executable path, specify it with -chromium or CHROMIUM_PATH, got ""`)
	} else {
		info, err := stat(c.Chromium)
		switch {
		case err != nil || info == nil:
			errs = append(errs, fmt.Sprintf(`flag "chromium": path does not exist or is not accessible, expected an existing Chromium/Chrome/Edge executable path (not a directory), got %q`, c.Chromium))
		case info.IsDir():
			errs = append(errs, fmt.Sprintf(`flag "chromium": path is a directory, expected an existing Chromium/Chrome/Edge executable file, got %q`, c.Chromium))
		}
	}
	if c.PprofAddr != "" {
		if _, err := observability.ResolveLoopbackAddr(c.PprofAddr); err != nil {
			errs = append(errs, fmt.Sprintf(`flag "pprof-addr": must resolve to loopback, expected 127.0.0.0/8 or ::1 host:port, got %q (%v)`, c.PprofAddr, err))
		}
	}
	if c.Concurrency <= 0 {
		errs = append(errs, fmt.Sprintf(`flag "concurrency": must be > 0, expected a positive integer, got %d`, c.Concurrency))
	}
	if c.QueueSize < 0 {
		errs = append(errs, fmt.Sprintf(`flag "queue-size": must be >= 0, expected a non-negative integer, got %d`, c.QueueSize))
	}
	if c.MaxTimeout <= 0 {
		errs = append(errs, fmt.Sprintf(`flag "max-timeout": must be > 0, expected a positive duration, got %s`, c.MaxTimeout))
	}
	if c.BrowserStartTimeout <= 0 {
		errs = append(errs, fmt.Sprintf(`flag "browser-start-timeout": must be > 0, expected a positive duration, got %s`, c.BrowserStartTimeout))
	}
	if c.BodyLimit <= 0 {
		errs = append(errs, fmt.Sprintf(`flag "body-limit": must be > 0, expected a positive byte count, got %d`, c.BodyLimit))
	}
	if c.ShutdownTimeout <= 0 {
		errs = append(errs, fmt.Sprintf(`flag "shutdown-timeout": must be > 0, expected a positive duration, got %s`, c.ShutdownTimeout))
	}
	if c.AuthToken != "" && (strings.TrimSpace(c.AuthToken) != c.AuthToken || strings.ContainsAny(c.AuthToken, "\r\n")) {
		errs = append(errs, fmt.Sprintf(`flag "auth-token": must not contain surrounding whitespace or line breaks, expected a single-line bearer token, got %q`, c.AuthToken))
	}
	if c.WebpageConcurrency <= 0 {
		errs = append(errs, fmt.Sprintf(`flag "webpage-concurrency": must be > 0, expected a positive integer, got %d`, c.WebpageConcurrency))
	}
	if c.WebpageQueueSize < 0 {
		errs = append(errs, fmt.Sprintf(`flag "webpage-queue-size": must be >= 0, expected a non-negative integer, got %d`, c.WebpageQueueSize))
	}
	if _, err := c.WebpagePorts(); err != nil {
		errs = append(errs, fmt.Sprintf(`flag "webpage-allow-ports": %v, got %q`, err, c.WebpageAllowedPorts))
	}
	if c.WebpageProxy != "" {
		if _, err := renderer.ParseUpstreamProxy(c.WebpageProxy); err != nil {
			errs = append(errs, fmt.Sprintf(`flag "webpage-proxy": %v, got %q`, err, redactProxyCredentials(c.WebpageProxy)))
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return errors.New(strings.Join(errs, "; "))
}

// redactProxyCredentials keeps startup validation errors from echoing a proxy
// password. Malformed values still include enough context to fix the flag.
func redactProxyCredentials(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.User == nil {
		return raw
	}
	parsed.User = url.User("***")
	return parsed.String()
}

// WebpagePorts parses the destination port allowlist. The list is required
// even when the webpage pool is disabled so a typo fails at startup instead
// of surfacing only after someone enables the feature.
func (c Config) WebpagePorts() ([]int, error) {
	parts := strings.Split(c.WebpageAllowedPorts, ",")
	ports := make([]int, 0, len(parts))
	seen := make(map[int]bool, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, errors.New("must be a comma-separated list of ports")
		}
		port, err := strconv.Atoi(part)
		if err != nil || port <= 0 || port > 65535 {
			return nil, fmt.Errorf("port %q must be an integer between 1 and 65535", part)
		}
		if seen[port] {
			continue
		}
		seen[port] = true
		ports = append(ports, port)
	}
	if len(ports) == 0 {
		return nil, errors.New("must contain at least one port")
	}
	return ports, nil
}
