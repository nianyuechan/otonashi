// 可选只读状态端点：通过配置 observability.status_addr 或环境变量
// OTONASHI_STATUS_ADDR 启用，默认空串关闭。监听地址强制为 loopback
// （127.0.0.0/8 或 ::1），与 pprof 使用同一套校验；端点只暴露计数与布尔态，
// 不包含 token、URL 凭据、数据库路径或任何消息内容。
package observability

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// StatusAddrEnv 是覆盖 observability.status_addr 的环境变量名。
const StatusAddrEnv = "OTONASHI_STATUS_ADDR"

// OneBotStatus 是 OneBot 适配器的只读连接摘要。
type OneBotStatus struct {
	Connected            bool   `json:"connected"`
	ConnectTotal         uint64 `json:"connect_total"`
	DisconnectTotal      uint64 `json:"disconnect_total"`
	MalformedEventsTotal uint64 `json:"malformed_events_total"`
}

// DispatcherStatus 是事件调度器的只读计数摘要。
type DispatcherStatus struct {
	DeliveredTotal uint64 `json:"delivered_total"`
	DroppedTotal   uint64 `json:"dropped_total"`
	QueueDepth     int    `json:"queue_depth"`
	// MessagesTotal 只统计成功入队的聊天消息事件（PostType == "message"），
	// 不含 notice / request / meta_event；它同样只是脱敏整型计数。
	MessagesTotal uint64 `json:"messages_total"`
}

// RenderStatus 是渲染客户端的只读计数摘要。
type RenderStatus struct {
	RequestsTotal  uint64 `json:"requests_total"`
	FailuresTotal  uint64 `json:"failures_total"`
	FallbacksTotal uint64 `json:"fallbacks_total"`
}

// PluginStatus 是当前已加载并运行中的插件摘要。
type PluginStatus struct {
	Running           int      `json:"running"`
	IDs               []string `json:"ids"`
	CooldownEntries   int      `json:"cooldown_entries"`
	CooldownEvictions uint64   `json:"cooldown_evictions"`
}

// TriggerStatsStatus is the global, sanitized trigger summary. It carries only
// plugin ids (code-registered descriptors) and integer counters: no account,
// group, user, command text or message body.
type TriggerStatsStatus struct {
	TriggeredTotal uint64            `json:"triggered_total"`
	FailedTotal    uint64            `json:"failed_total"`
	DeniedTotal    uint64            `json:"denied_total"`
	CooldownTotal  uint64            `json:"cooldown_total"`
	Plugins        map[string]uint64 `json:"plugins"`
}

// StatusSnapshot 是 /status 返回的完整结构。字段只允许计数、布尔量与插件
// ID（插件 ID 来自代码内注册的描述符，不是用户输入）。
type StatusSnapshot struct {
	GeneratedAt   string             `json:"generated_at"`
	UptimeSeconds float64            `json:"uptime_seconds"`
	OneBot        OneBotStatus       `json:"onebot"`
	Dispatcher    DispatcherStatus   `json:"dispatcher"`
	Render        RenderStatus       `json:"render"`
	Plugins       PluginStatus       `json:"plugins"`
	TriggerStats  TriggerStatsStatus `json:"trigger_stats"`
}

type healthResponse struct {
	Status          string  `json:"status"`
	OneBotConnected bool    `json:"onebot_connected"`
	UptimeSeconds   float64 `json:"uptime_seconds"`
}

// StatusProvider returns the current read-only snapshot. It must not perform
// blocking IO; the status server calls it on every request.
type StatusProvider func() StatusSnapshot

// StatusServer is a running read-only status endpoint. A nil *StatusServer
// means the endpoint is disabled.
type StatusServer struct {
	addr string

	once sync.Once
	stop func()
}

// Addr returns the bound address (host:port), which is useful when the caller
// requested port 0.
func (s *StatusServer) Addr() string {
	if s == nil {
		return ""
	}
	return s.addr
}

// Stop shuts the server down. It is idempotent and safe to call concurrently.
func (s *StatusServer) Stop() {
	if s == nil {
		return
	}
	s.once.Do(s.stop)
}

// StartStatus starts the read-only health/status HTTP server. An empty addr
// disables the endpoint and returns (nil, nil): the process keeps listening on
// no extra port. Non-loopback addresses are rejected before binding.
func StartStatus(addr string, provider StatusProvider) (*StatusServer, error) {
	if addr == "" {
		return nil, nil
	}
	if provider == nil {
		return nil, fmt.Errorf("status snapshot provider is required")
	}
	listener, err := ListenLoopback(addr)
	if err != nil {
		return nil, fmt.Errorf("status %w", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if !allowGet(w, r) {
			return
		}
		snapshot := provider()
		writeJSON(w, healthResponse{
			Status:          "ok",
			OneBotConnected: snapshot.OneBot.Connected,
			UptimeSeconds:   snapshot.UptimeSeconds,
		})
	})
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		if !allowGet(w, r) {
			return
		}
		writeJSON(w, provider())
	})

	server := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	go func() { _ = server.Serve(listener) }()

	statusServer := &StatusServer{addr: listener.Addr().String()}
	statusServer.stop = func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
		_ = listener.Close()
	}
	return statusServer, nil
}

func allowGet(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	w.Header().Set("Allow", "GET, HEAD")
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	return false
}

func writeJSON(w http.ResponseWriter, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(true)
	_ = encoder.Encode(payload)
}
