package main

import (
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func writeTempChromium(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "chrome.exe")
	if err := os.WriteFile(path, []byte("placeholder"), 0o755); err != nil {
		t.Fatalf("write temp chromium: %v", err)
	}
	return path
}

func validConfigWithChromium(t *testing.T) Config {
	t.Helper()
	cfg := Defaults(func(string) string { return "" })
	cfg.Chromium = writeTempChromium(t)
	return cfg
}

func TestDefaultsMatchOriginal(t *testing.T) {
	env := func(string) string { return "" }
	got := Defaults(env)
	want := Config{
		Addr:                "127.0.0.1:8080",
		PprofAddr:           "",
		Provider:            "chromedp",
		Chromium:            "",
		Concurrency:         2,
		QueueSize:           16,
		MaxTimeout:          30 * time.Second,
		BrowserStartTimeout: 20 * time.Second,
		BodyLimit:           4 << 20,
		ShutdownTimeout:     15 * time.Second,
		AllowWebpage:        false,
		WebpageConcurrency:  1,
		WebpageQueueSize:    8,
		WebpageAllowedPorts: "80,443",
	}
	if got != want {
		t.Fatalf("Defaults() = %+v, want %+v", got, want)
	}

	// CHROMIUM_PATH 与 OTONASHI_RENDER_PPROF_ADDR 环境变量进入各自默认值。
	gotEnv := Defaults(func(key string) string {
		switch key {
		case "CHROMIUM_PATH":
			return "C:/chrome.exe"
		case "OTONASHI_RENDER_PPROF_ADDR":
			return "127.0.0.1:6060"
		case "OTONASHI_RENDER_AUTH_TOKEN":
			return "env-token"
		case "OTONASHI_RENDER_ALLOW_NETWORK":
			return "true"
		case "OTONASHI_RENDER_ALLOW_WEBPAGE":
			return "true"
		case "OTONASHI_RENDER_WEBPAGE_PROXY":
			return "http://127.0.0.1:7897"
		default:
			return ""
		}
	})
	if gotEnv.Chromium != "C:/chrome.exe" {
		t.Fatalf("Chromium default = %q, want env CHROMIUM_PATH value", gotEnv.Chromium)
	}
	if gotEnv.PprofAddr != "127.0.0.1:6060" {
		t.Fatalf("PprofAddr default = %q, want env OTONASHI_RENDER_PPROF_ADDR value", gotEnv.PprofAddr)
	}
	if gotEnv.AuthToken != "env-token" {
		t.Fatalf("AuthToken default = %q, want env OTONASHI_RENDER_AUTH_TOKEN value", gotEnv.AuthToken)
	}
	if !gotEnv.AllowNetwork {
		t.Fatal("AllowNetwork default = false, want env OTONASHI_RENDER_ALLOW_NETWORK=true to enable it")
	}
	if !gotEnv.AllowWebpage {
		t.Fatal("AllowWebpage default = false, want env OTONASHI_RENDER_ALLOW_WEBPAGE=true to enable it")
	}
	if gotEnv.WebpageProxy != "http://127.0.0.1:7897" {
		t.Fatalf("WebpageProxy default = %q, want env OTONASHI_RENDER_WEBPAGE_PROXY value", gotEnv.WebpageProxy)
	}
	if Defaults(func(key string) string {
		if key == "OTONASHI_RENDER_ALLOW_NETWORK" {
			return "typo"
		}
		return ""
	}).AllowNetwork {
		t.Fatal("AllowNetwork accepted an unrecognized environment value")
	}
	if Defaults(func(key string) string {
		if key == "OTONASHI_RENDER_ALLOW_WEBPAGE" {
			return "typo"
		}
		return ""
	}).AllowWebpage {
		t.Fatal("AllowWebpage accepted an unrecognized environment value")
	}
}

func TestParseFlagsAppliesDefaults(t *testing.T) {
	chromium := writeTempChromium(t)
	cfg, err := ParseFlags([]string{"-chromium", chromium}, func(string) string { return "" })
	if err != nil {
		t.Fatalf("ParseFlags() error = %v", err)
	}
	base := Defaults(func(string) string { return "" })
	base.Chromium = chromium
	base.ChromiumSource = "flag"
	if cfg != base {
		t.Fatalf("ParseFlags() = %+v, want defaults %+v", cfg, base)
	}
}

func TestParseFlagsAcceptsExplicitOverrides(t *testing.T) {
	chromium := writeTempChromium(t)
	args := []string{
		"-addr", "127.0.0.1:18080",
		"-provider", "chromedp",
		"-chromium", chromium,
		"-concurrency", "3",
		"-queue-size", "4",
		"-max-timeout", "10s",
		"-browser-start-timeout", "5s",
		"-body-limit", "2048",
		"-shutdown-timeout", "7s",
		"-auth-token", "cli-token",
		"-allow-network",
		"-allow-webpage",
		"-webpage-concurrency", "2",
		"-webpage-queue-size", "5",
		"-webpage-allow-ports", "443,8443",
		"-webpage-proxy", "http://127.0.0.1:7897",
	}
	cfg, err := ParseFlags(args, func(string) string { return "" })
	if err != nil {
		t.Fatalf("ParseFlags() error = %v", err)
	}
	if cfg.Addr != "127.0.0.1:18080" || cfg.Concurrency != 3 || cfg.QueueSize != 4 ||
		cfg.MaxTimeout != 10*time.Second || cfg.BrowserStartTimeout != 5*time.Second ||
		cfg.BodyLimit != 2048 || cfg.ShutdownTimeout != 7*time.Second ||
		cfg.AuthToken != "cli-token" || !cfg.AllowNetwork || !cfg.AllowWebpage ||
		cfg.WebpageConcurrency != 2 || cfg.WebpageQueueSize != 5 || cfg.WebpageAllowedPorts != "443,8443" ||
		cfg.WebpageProxy != "http://127.0.0.1:7897" {
		t.Fatalf("explicit overrides not applied: %+v", cfg)
	}
	if cfg.Chromium != chromium || cfg.ChromiumSource != "flag" {
		t.Fatalf("chromium=%q source=%q, want explicit flag %q", cfg.Chromium, cfg.ChromiumSource, chromium)
	}
	ports, err := cfg.WebpagePorts()
	if err != nil || len(ports) != 2 || ports[0] != 443 || ports[1] != 8443 {
		t.Fatalf("WebpagePorts() = %v, %v", ports, err)
	}
}

func TestWebpageProxyDefaultsToDisabled(t *testing.T) {
	if got := Defaults(func(string) string { return "" }).WebpageProxy; got != "" {
		t.Fatalf("WebpageProxy default = %q, want empty (disabled)", got)
	}
}

func TestChromiumResolutionPriorityAndAutoDetection(t *testing.T) {
	autoEdge := `C:\Program Files\Microsoft\Edge\Application\msedge.exe`
	envChrome := `D:\env\chrome.exe`
	flagChrome := `D:\flag\chrome.exe`
	emptyEnv := func(string) string { return "" }
	envWithChromium := func(key string) string {
		if key == "CHROMIUM_PATH" {
			return envChrome
		}
		return ""
	}
	newHost := func() *fakeBrowserHost {
		host := newFakeBrowserHost("windows")
		host.withFile(autoEdge).withFile(envChrome).withFile(flagChrome)
		return host
	}

	t.Run("flag overrides env and auto", func(t *testing.T) {
		cfg, err := parseFlagsWithProbe([]string{"-chromium", flagChrome}, envWithChromium, newHost().probe())
		if err != nil {
			t.Fatalf("parseFlagsWithProbe() error = %v", err)
		}
		if cfg.Chromium != flagChrome || cfg.ChromiumSource != "flag" {
			t.Fatalf("chromium=%q source=%q, want flag %q", cfg.Chromium, cfg.ChromiumSource, flagChrome)
		}
	})

	t.Run("env overrides auto", func(t *testing.T) {
		cfg, err := parseFlagsWithProbe(nil, envWithChromium, newHost().probe())
		if err != nil {
			t.Fatalf("parseFlagsWithProbe() error = %v", err)
		}
		if cfg.Chromium != envChrome || cfg.ChromiumSource != "env" {
			t.Fatalf("chromium=%q source=%q, want env %q", cfg.Chromium, cfg.ChromiumSource, envChrome)
		}
	})

	t.Run("auto detection when flag and env empty", func(t *testing.T) {
		cfg, err := parseFlagsWithProbe(nil, emptyEnv, newHost().probe())
		if err != nil {
			t.Fatalf("parseFlagsWithProbe() error = %v", err)
		}
		if cfg.Chromium != autoEdge || cfg.ChromiumSource != "auto" {
			t.Fatalf("chromium=%q source=%q, want auto %q", cfg.Chromium, cfg.ChromiumSource, autoEdge)
		}
	})

	t.Run("explicit empty flag overrides env and auto", func(t *testing.T) {
		cfg, err := parseFlagsWithProbe([]string{"-chromium", ""}, envWithChromium, newHost().probe())
		if err == nil {
			t.Fatalf("parseFlagsWithProbe() = %+v, want empty chromium error", cfg)
		}
		if !strings.Contains(err.Error(), "must not be empty") {
			t.Fatalf("error %q missing empty chromium guidance", err.Error())
		}
	})

	t.Run("invalid env path does not fall back to auto", func(t *testing.T) {
		host := newFakeBrowserHost("windows")
		host.withFile(autoEdge)
		cfg, err := parseFlagsWithProbe(nil, envWithChromium, host.probe())
		if err == nil {
			t.Fatalf("parseFlagsWithProbe() = %+v, want invalid CHROMIUM_PATH error", cfg)
		}
		if !strings.Contains(err.Error(), "does not exist") {
			t.Fatalf("error %q missing missing-path reason", err.Error())
		}
	})

	t.Run("no detected browser mentions overrides", func(t *testing.T) {
		host := newFakeBrowserHost("windows")
		cfg, err := parseFlagsWithProbe(nil, emptyEnv, host.probe())
		if err == nil {
			t.Fatalf("parseFlagsWithProbe() = %+v, want detection error", cfg)
		}
		for _, want := range []string{"no local Chrome/Edge/Chromium", "-chromium", "CHROMIUM_PATH"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q missing %q", err.Error(), want)
			}
		}
	})
}

func TestValidateChromiumPathMustExistAndNotBeDirectory(t *testing.T) {
	valid := validConfigWithChromium(t)

	missingCfg := valid
	missingCfg.Chromium = filepath.Join(t.TempDir(), "missing.exe")
	if err := missingCfg.Validate(); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("missing chromium error = %v, want does not exist", err)
	}

	dirCfg := valid
	dirCfg.Chromium = t.TempDir()
	if err := dirCfg.Validate(); err == nil || !strings.Contains(err.Error(), "directory") {
		t.Fatalf("directory chromium error = %v, want directory rejection", err)
	}
}

func TestValidateEmptyChromiumMentionsDetectionAndOverrides(t *testing.T) {
	cfg := validConfigWithChromium(t)
	cfg.Chromium = ""
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate() accepted empty chromium")
	}
	for _, want := range []string{"no local Chrome/Edge/Chromium", "-chromium", "CHROMIUM_PATH"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q missing %q", err.Error(), want)
		}
	}
}

func TestValidateProxyErrorRedactsCredentials(t *testing.T) {
	cfg := validConfigWithChromium(t)
	cfg.WebpageProxy = "http://user:s3cret@127.0.0.1:0"
	err := cfg.Validate()
	if err == nil {
		t.Fatal("invalid proxy with credentials was accepted")
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("validation error leaked proxy password: %v", err)
	}
	if !strings.Contains(err.Error(), "webpage-proxy") {
		t.Fatalf("validation error lost flag name: %v", err)
	}
}

func TestValidateRejectsEachInvalidField(t *testing.T) {
	// 每条用例：在合法配置上改坏一个字段，断言错误信息同时包含
	// 项名、原因（must ...）、期望值（expected ...）和实际值（got ...）。
	valid := validConfigWithChromium(t)
	cases := []struct {
		name     string
		mutate   func(*Config)
		flagName string
		reason   string
		expected string
		got      string
	}{
		{
			name:     "empty chromium",
			mutate:   func(c *Config) { c.Chromium = "" },
			flagName: "chromium",
			reason:   "must not be empty",
			expected: "executable path",
			got:      `got ""`,
		},
		{
			name:     "non-loopback pprof-addr",
			mutate:   func(c *Config) { c.PprofAddr = "0.0.0.0:6060" },
			flagName: "pprof-addr",
			reason:   "must resolve to loopback",
			expected: "127.0.0.0/8 or ::1",
			got:      `got "0.0.0.0:6060"`,
		},
		{
			name:     "concurrency zero",
			mutate:   func(c *Config) { c.Concurrency = 0 },
			flagName: "concurrency",
			reason:   "must be > 0",
			expected: "positive integer",
			got:      "got 0",
		},
		{
			name:     "queue-size negative",
			mutate:   func(c *Config) { c.QueueSize = -1 },
			flagName: "queue-size",
			reason:   "must be >= 0",
			expected: "non-negative integer",
			got:      "got -1",
		},
		{
			name:     "max-timeout zero",
			mutate:   func(c *Config) { c.MaxTimeout = 0 },
			flagName: "max-timeout",
			reason:   "must be > 0",
			expected: "positive duration",
			got:      "got 0s",
		},
		{
			name:     "browser-start-timeout zero",
			mutate:   func(c *Config) { c.BrowserStartTimeout = 0 },
			flagName: "browser-start-timeout",
			reason:   "must be > 0",
			expected: "positive duration",
			got:      "got 0s",
		},
		{
			name:     "body-limit zero",
			mutate:   func(c *Config) { c.BodyLimit = 0 },
			flagName: "body-limit",
			reason:   "must be > 0",
			expected: "positive byte count",
			got:      "got 0",
		},
		{
			name:     "shutdown-timeout zero",
			mutate:   func(c *Config) { c.ShutdownTimeout = 0 },
			flagName: "shutdown-timeout",
			reason:   "must be > 0",
			expected: "positive duration",
			got:      "got 0s",
		},
		{
			name:     "auth token with surrounding whitespace",
			mutate:   func(c *Config) { c.AuthToken = " token" },
			flagName: "auth-token",
			reason:   "must not contain surrounding whitespace",
			expected: "single-line bearer token",
			got:      `" token"`,
		},
		{
			name:     "auth token with line break",
			mutate:   func(c *Config) { c.AuthToken = "line1\nline2" },
			flagName: "auth-token",
			reason:   "must not contain surrounding whitespace",
			expected: "single-line bearer token",
			got:      `"line1\nline2"`,
		},
		{
			name:     "webpage concurrency zero",
			mutate:   func(c *Config) { c.WebpageConcurrency = 0 },
			flagName: "webpage-concurrency",
			reason:   "must be > 0",
			expected: "positive integer",
			got:      "got 0",
		},
		{
			name:     "webpage queue size negative",
			mutate:   func(c *Config) { c.WebpageQueueSize = -1 },
			flagName: "webpage-queue-size",
			reason:   "must be >= 0",
			expected: "non-negative integer",
			got:      "got -1",
		},
		{
			name:     "webpage ports malformed",
			mutate:   func(c *Config) { c.WebpageAllowedPorts = "443,abc" },
			flagName: "webpage-allow-ports",
			reason:   "must be an integer between 1 and 65535",
			expected: "between 1 and 65535",
			got:      `"443,abc"`,
		},
		{
			name:     "webpage proxy surrounding whitespace",
			mutate:   func(c *Config) { c.WebpageProxy = " http://127.0.0.1:7897" },
			flagName: "webpage-proxy",
			reason:   "surrounding whitespace",
			expected: "must not contain surrounding whitespace",
			got:      `" http://127.0.0.1:7897"`,
		},
		{
			name:     "webpage proxy control character",
			mutate:   func(c *Config) { c.WebpageProxy = "http://127.0.0.1:7897/\x01" },
			flagName: "webpage-proxy",
			reason:   "control characters",
			expected: "must not contain control characters",
			got:      `"http://127.0.0.1:7897/`,
		},
		{
			name:     "webpage proxy non-http scheme",
			mutate:   func(c *Config) { c.WebpageProxy = "socks5://127.0.0.1:7897" },
			flagName: "webpage-proxy",
			reason:   "must use http or https",
			expected: "http",
			got:      `"socks5://127.0.0.1:7897"`,
		},
		{
			name:     "webpage proxy missing hostname",
			mutate:   func(c *Config) { c.WebpageProxy = "http://" },
			flagName: "webpage-proxy",
			reason:   "absolute http or https URL with a host",
			expected: "http",
			got:      `"http://"`,
		},
		{
			name:     "webpage proxy invalid port",
			mutate:   func(c *Config) { c.WebpageProxy = "http://127.0.0.1:0" },
			flagName: "webpage-proxy",
			reason:   "proxy port must be between 1 and 65535",
			expected: "between 1 and 65535",
			got:      `"http://127.0.0.1:0"`,
		},
		{
			name:     "webpage proxy fragment",
			mutate:   func(c *Config) { c.WebpageProxy = "http://127.0.0.1:7897/#clash" },
			flagName: "webpage-proxy",
			reason:   "must not contain a fragment",
			expected: "http",
			got:      `"http://127.0.0.1:7897/#clash"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := valid
			tc.mutate(&cfg)
			err := cfg.Validate()
			if err == nil {
				t.Fatal("Validate() accepted invalid config")
			}
			msg := err.Error()
			for _, want := range []string{tc.flagName, tc.reason, tc.expected, tc.got} {
				if !strings.Contains(msg, want) {
					t.Fatalf("error %q missing %q", msg, want)
				}
			}
		})
	}
}

func TestValidateAcceptsConfiguredDefaults(t *testing.T) {
	cfg := validConfigWithChromium(t)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("defaults with chromium rejected: %v", err)
	}
}

// TestConfigMatchesREADME 保证 docs/README-go-render.md 参数表与代码里的
// 默认值不漂移：代码是单一事实源，README 表必须逐行对上；任何一边改了
// 默认值而另一边没同步，本测试直接失败。
func TestConfigMatchesREADME(t *testing.T) {
	readme := filepath.Join("..", "..", "..", "docs", "README-go-render.md")
	data, err := os.ReadFile(readme)
	if err != nil {
		t.Fatalf("read README: %v", err)
	}
	lines := strings.Split(string(data), "\n")

	base := Defaults(func(string) string { return "" })
	expected := map[string]string{
		"addr":                  base.Addr,
		"provider":              base.Provider,
		"concurrency":           strconv.Itoa(base.Concurrency),
		"queue-size":            strconv.Itoa(base.QueueSize),
		"max-timeout":           base.MaxTimeout.String(),
		"browser-start-timeout": base.BrowserStartTimeout.String(),
		"body-limit":            strconv.FormatInt(base.BodyLimit, 10),
		"shutdown-timeout":      base.ShutdownTimeout.String(),
		"webpage-concurrency":   strconv.Itoa(base.WebpageConcurrency),
		"webpage-queue-size":    strconv.Itoa(base.WebpageQueueSize),
		"webpage-allow-ports":   base.WebpageAllowedPorts,
	}

	rows := map[string]string{}
	for _, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), "|") {
			continue
		}
		parts := strings.Split(line, "|")
		if len(parts) < 3 {
			continue
		}
		name := strings.Trim(strings.TrimSpace(parts[1]), "`")
		if !strings.HasPrefix(name, "-") {
			continue
		}
		rows[strings.TrimPrefix(name, "-")] = strings.Trim(strings.TrimSpace(parts[2]), "`")
	}

	for name, want := range expected {
		got, ok := rows[name]
		if !ok {
			t.Fatalf("README 缺少 flag %q 的参数行", name)
		}
		if got != want {
			t.Fatalf("README %q 默认值 = %q, 代码 = %q（两边漂移）", name, got, want)
		}
	}

	// chromium 与 pprof-addr 的默认值来自环境变量；README 行必须指明对应变量名。
	if row, ok := rows["chromium"]; !ok || !strings.Contains(row, "CHROMIUM_PATH") {
		t.Fatalf("README chromium 行未指向 CHROMIUM_PATH: %q", row)
	}
	if row, ok := rows["pprof-addr"]; !ok || !strings.Contains(row, "OTONASHI_RENDER_PPROF_ADDR") {
		t.Fatalf("README pprof-addr 行未指向 OTONASHI_RENDER_PPROF_ADDR: %q", row)
	}
	if row, ok := rows["auth-token"]; !ok || !strings.Contains(row, "OTONASHI_RENDER_AUTH_TOKEN") {
		t.Fatalf("README auth-token 行未指向 OTONASHI_RENDER_AUTH_TOKEN: %q", row)
	}
	if row, ok := rows["allow-network"]; !ok || !strings.Contains(row, "OTONASHI_RENDER_ALLOW_NETWORK") {
		t.Fatalf("README allow-network 行未指向 OTONASHI_RENDER_ALLOW_NETWORK: %q", row)
	}
	if row, ok := rows["allow-webpage"]; !ok || !strings.Contains(row, "OTONASHI_RENDER_ALLOW_WEBPAGE") {
		t.Fatalf("README allow-webpage 行未指向 OTONASHI_RENDER_ALLOW_WEBPAGE: %q", row)
	}
	if row, ok := rows["webpage-proxy"]; !ok || !strings.Contains(row, "OTONASHI_RENDER_WEBPAGE_PROXY") {
		t.Fatalf("README webpage-proxy 行未指向 OTONASHI_RENDER_WEBPAGE_PROXY: %q", row)
	}

	// 反向守卫：代码注册的每个 flag 都必须出现在 README 表中。
	fs := flag.NewFlagSet("renderer", flag.ContinueOnError)
	cfg := base
	cfg.registerFlags(fs, base)
	fs.VisitAll(func(f *flag.Flag) {
		if _, ok := rows[f.Name]; !ok {
			t.Fatalf("README 未登记代码已注册的 flag %q", f.Name)
		}
	})
}

// TestStdlibBoolFlagUnsetEqualsExplicitFalse 固定 CLI bool flag 的语义：
// Go 标准库 flag.Bool 无法区分“未设置”与“显式 -flag=false”，两者等价为
// false。本仓 cmd/Otonashi-bench 的 -store 即采用该语义，不引入三态区分；
// 若将来需要区分“未设置/显式 false”，必须换成 *bool 或指针型解析，而不是
// 在现有 bool 上偷偷改行为。
func TestStdlibBoolFlagUnsetEqualsExplicitFalse(t *testing.T) {
	parse := func(args []string) (bool, error) {
		fs := flag.NewFlagSet("demo", flag.ContinueOnError)
		v := fs.Bool("store", false, "demo bool flag")
		if err := fs.Parse(args); err != nil {
			return false, err
		}
		return *v, nil
	}

	unset, err := parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	explicitFalse, err := parse([]string{"-store=false"})
	if err != nil {
		t.Fatal(err)
	}
	if unset != explicitFalse {
		t.Fatalf("未设置(%v) 与显式 false(%v) 不等价", unset, explicitFalse)
	}
	if unset {
		t.Fatal("缺省 bool 必须为 false")
	}
	explicitTrue, err := parse([]string{"-store=true"})
	if err != nil {
		t.Fatal(err)
	}
	if !explicitTrue {
		t.Fatal("显式 true 必须解析为 true")
	}
}
