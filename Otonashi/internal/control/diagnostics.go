package control

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/observability"
)

// DiagnosticConfig is a startup snapshot. Paths and endpoint URLs stay private.
type DiagnosticConfig struct {
	Forward, Reverse, TokenConfigured, MastersConfigured bool
	Backend, SQLitePath, RenderURL                       string
}

type diagnosticCheck struct {
	ID         string         `json:"id"`
	Title      string         `json:"title"`
	Status     string         `json:"status"`
	Summary    string         `json:"summary"`
	Metrics    map[string]any `json:"metrics"`
	Suggestion string         `json:"suggestion"`
}

type diagnosticReport struct {
	Overall   string            `json:"overall_status"`
	CheckedAt string            `json:"checked_at"`
	Duration  int64             `json:"duration_ms"`
	Checks    []diagnosticCheck `json:"checks"`
	Plain     string            `json:"plain_summary"`
}

func (s *Server) handleDiagnostics(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 2400*time.Millisecond)
	defer cancel()
	// Bound uncancellable filesystem calls even when a local volume stalls.
	select {
	case s.diagnosticSlots <- struct{}{}:
	default:
		writeError(w, http.StatusServiceUnavailable, "busy", "体检繁忙，请稍后重试")
		return
	}
	done := make(chan []diagnosticCheck, 1)
	go func() {
		defer func() { <-s.diagnosticSlots }()
		done <- s.diagnosticChecks(ctx, os.Getenv, probeProxy)
	}()
	select {
	case checks := <-done:
		writeJSON(w, http.StatusOK, buildReport(checks, s.now(), time.Since(start)))
	case <-ctx.Done():
		writeError(w, http.StatusGatewayTimeout, "timeout", "体检超时，请稍后重试")
	}
}

func buildReport(checks []diagnosticCheck, now time.Time, elapsed time.Duration) diagnosticReport {
	report := diagnosticReport{
		Overall:   "healthy",
		CheckedAt: now.In(time.FixedZone("Asia/Shanghai", 8*3600)).Format(time.RFC3339),
		Duration:  elapsed.Milliseconds(),
		Checks:    checks,
	}
	var lines strings.Builder
	for _, c := range checks {
		if c.Status == "error" {
			report.Overall = "unhealthy"
		} else if c.Status == "warn" && report.Overall == "healthy" {
			report.Overall = "degraded"
		}
		fmt.Fprintf(&lines, "\n[%s] %s · %s\n", c.Status, c.Title, c.Summary)
		keys := make([]string, 0, len(c.Metrics))
		for k := range c.Metrics {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&lines, "  %s = %v\n", k, c.Metrics[k])
		}
		if c.Suggestion != "" {
			fmt.Fprintln(&lines, c.Suggestion)
		}
	}
	report.Plain = fmt.Sprintf("音无环境体检 · %s · %s · %d ms\n%s", report.Overall, report.CheckedAt, report.Duration, lines.String())
	return report
}

func (s *Server) diagnosticChecks(ctx context.Context, getenv func(string) string, dial func(context.Context, string) bool) []diagnosticCheck {
	d := s.opts.Diagnostics
	var snap observability.StatusSnapshot
	if s.opts.Status != nil {
		snap = s.opts.Status()
	}
	online := 0
	if s.opts.Accounts != nil {
		for _, a := range s.opts.Accounts() {
			if a.Online {
				online++
			}
		}
	}
	mode := "未配置"
	switch {
	case d.Forward && d.Reverse:
		mode = "正向 + 反向 WS"
	case d.Forward:
		mode = "正向 WS"
	case d.Reverse:
		mode = "反向 WS"
	}
	bot := diagnosticCheck{"onebot", "OneBot 连接", "ok", "消息通道已连接", map[string]any{"connected": snap.OneBot.Connected, "online": online, "mode": mode}, ""}
	if !snap.OneBot.Connected {
		bot.Status, bot.Summary, bot.Suggestion = "error", "消息通道已断开", "检查 OneBot 服务、WS 地址与访问令牌是否匹配。"
	}
	host, _, err := net.SplitHostPort(s.opts.Listen)
	local := err == nil && isLoopbackHost(strings.ToLower(host))
	cfg := diagnosticCheck{"config", "配置基线", "ok", "关键配置已就绪", map[string]any{"loopback": local, "token_configured": d.TokenConfigured, "masters": d.MastersConfigured}, ""}
	if !local || !d.TokenConfigured || !d.MastersConfigured {
		cfg.Status, cfg.Summary, cfg.Suggestion = "warn", "关键配置待完善", "仅监听回环地址，为已启用的 WS 配置独立有效令牌，并设置主人账号。"
		if !local {
			cfg.Status = "error"
		}
	}
	return []diagnosticCheck{
		bot,
		renderDiagnostic(ctx, d.RenderURL),
		proxyDiagnostic(ctx, getenv, dial),
		storageDiagnostic(d),
		runtimeDiagnostic(snap),
		cfg,
	}
}

func runtimeDiagnostic(s observability.StatusSnapshot) diagnosticCheck {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	revision := "未嵌入"
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, v := range info.Settings {
			if v.Key == "vcs.revision" && len(v.Value) >= 8 {
				if _, err := hex.DecodeString(v.Value[:8]); err == nil {
					revision = v.Value[:8]
				}
			}
		}
	}
	return diagnosticCheck{"runtime", "运行状态", "ok", "进程正在运行", map[string]any{
		"plugins":            s.Plugins.Running,
		"uptime":             (time.Duration(s.UptimeSeconds) * time.Second).String(),
		"go":                 runtime.Version(),
		"goroutines":         runtime.NumGoroutine(),
		"alloc_mib":          fmt.Sprintf("%.1f", float64(mem.Alloc)/(1<<20)),
		"revision":           revision,
		"cooldown_entries":   s.Plugins.CooldownEntries,
		"cooldown_evictions": s.Plugins.CooldownEvictions,
	}, ""}
}

func storageDiagnostic(d DiagnosticConfig) diagnosticCheck {
	m := map[string]any{}
	c := diagnosticCheck{"storage", "数据存储", "ok", "已配置存储后端", m, ""}
	switch d.Backend {
	case "redis":
		m["backend"] = "Redis"
		return c
	case "sqlite":
		m["backend"] = "SQLite"
	default:
		c.Status, c.Summary, c.Suggestion = "warn", "存储类型未知", "检查 storage.backend 设置。"
		return c
	}
	// Never stat a UNC path. Absence of a WAL is normal after checkpointing.
	path := d.SQLitePath
	if path == "" || path == ":memory:" || strings.HasPrefix(filepath.ToSlash(path), "//") || strings.HasPrefix(path, "file:") {
		c.Status, c.Summary, c.Suggestion = "warn", "已跳过文件统计", "仅统计本机 SQLite 普通文件。"
		return c
	}
	for key, suffix := range map[string]string{"database": "", "wal": "-wal"} {
		f, err := os.Stat(path + suffix)
		switch {
		case err == nil && f.Mode().IsRegular():
			m[key+"_bytes"] = f.Size()
		case os.IsNotExist(err) && suffix != "":
			m["wal_bytes"] = int64(0)
		default:
			c.Status, c.Summary, c.Suggestion = "warn", "文件信息不完整", "检查主库文件是否存在及进程读取权限。"
		}
	}
	return c
}

// Return numeric addresses only. No DNS, proxy inheritance or redirects.
func localIP(host string) string {
	if strings.EqualFold(host, "localhost") {
		return "127.0.0.1"
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || ip.Zone() != "" || !ip.IsLoopback() {
		return ""
	}
	return ip.Unmap().String()
}

func renderDiagnostic(ctx context.Context, raw string) diagnosticCheck {
	m := map[string]any{"webpage": "unknown"}
	c := diagnosticCheck{"render", "渲染服务", "warn", "已跳过就绪探测", m, "仅支持本机 HTTP 回环地址，请检查 render.url。"}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || localIP(u.Hostname()) == "" {
		return c
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	target := "http://" + net.JoinHostPort(localIP(u.Hostname()), port) + "/readyz"
	ctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return c
	}
	c.Status, c.Summary, c.Suggestion = "error", "渲染服务未就绪", "检查 go-render 进程、端口及浏览器启动日志。"
	transport := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return c
	}
	defer resp.Body.Close()
	var state struct {
		Ready   bool   `json:"ready"`
		Browser bool   `json:"browser_alive"`
		Workers int    `json:"workers"`
		Webpage string `json:"webpage"`
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16385))
	if err != nil || len(body) > 16384 || json.Unmarshal(body, &state) != nil {
		return c
	}
	m["ready"], m["browser_alive"], m["workers"] = state.Ready, state.Browser, state.Workers
	switch state.Webpage {
	case "ready", "disabled", "not_ready":
		m["webpage"] = state.Webpage
	}
	if resp.StatusCode == http.StatusOK && state.Ready && state.Browser && state.Workers > 0 {
		c.Status, c.Summary, c.Suggestion = "ok", "主渲染池已就绪", ""
		if state.Webpage == "not_ready" {
			c.Status, c.Summary, c.Suggestion = "warn", "网页池未就绪", "查看 go-render 网页池的浏览器启动日志。"
		}
	}
	return c
}

func probeProxy(ctx context.Context, addr string) bool {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func proxyEndpoint(raw string) (display, addr string) {
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || len(u.Hostname()) > 253 {
		return "", ""
	}
	host, port := u.Hostname(), u.Port()
	switch u.Scheme {
	case "http":
		if port == "" {
			port = "80"
		}
	case "https":
		if port == "" {
			port = "443"
		}
	case "socks5", "socks5h", "socks":
		if port == "" {
			port = "1080"
		}
	default:
		return "", ""
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 || strings.ContainsAny(host, "%@/\\") {
		return "", ""
	}
	if ip := localIP(host); ip != "" {
		addr = net.JoinHostPort(ip, port)
	}
	return u.Scheme + "://" + net.JoinHostPort(host, port), addr
}

func proxyDiagnostic(ctx context.Context, getenv func(string) string, dial func(context.Context, string) bool) diagnosticCheck {
	env := func(key string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return strings.TrimSpace(getenv(strings.ToLower(key)))
	}
	m := map[string]any{}
	c := diagnosticCheck{"proxy", "网络代理", "ok", "未设置代理", m, ""}
	seen := map[string]bool{}
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
		raw := env(key)
		if raw == "" {
			continue
		}
		display, addr := proxyEndpoint(raw)
		if display == "" {
			m[key] = "格式无效"
			c.Status = "warn"
			continue
		}
		m[key] = display
		if addr == "" {
			m[key+"_tcp"] = "未探测"
			continue
		}
		alive, found := seen[addr]
		if !found {
			timeout, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
			alive = dial(timeout, addr)
			cancel()
			seen[addr] = alive
		}
		m[key+"_tcp"] = alive
		if !alive {
			c.Status = "warn"
		}
	}
	if len(m) > 0 {
		c.Summary = "已配置代理，仅探测本机端口"
	}
	if c.Status == "warn" {
		c.Summary, c.Suggestion = "代理配置异常或本机端口不可达", "确认代理已启动，或清除失效代理后用 start-otonashi.ps1 重启。"
	}
	var rules []string
	for _, v := range strings.Split(env("NO_PROXY"), ",") {
		v = strings.ToLower(strings.TrimSpace(v))
		if v != "" {
			rules = append(rules, v)
		}
	}
	m["no_proxy_count"] = len(rules)
	for _, domain := range []string{"bilibili.com", "mihoyo.com", "qq.com"} {
		m[domain] = false
		for _, rule := range rules {
			// A leading dot (or *.) matches subdomains only, not the apex.
			if rule == "*" || domain == rule || strings.HasSuffix(domain, "."+strings.TrimPrefix(strings.TrimPrefix(rule, "*"), ".")) {
				m[domain] = true
				break
			}
		}
	}
	return c
}
