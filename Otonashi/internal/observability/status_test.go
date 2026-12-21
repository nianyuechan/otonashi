package observability

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func testSnapshot() StatusSnapshot {
	return StatusSnapshot{
		GeneratedAt:   "2026-11-15T12:00:00Z",
		UptimeSeconds: 12.5,
		OneBot: OneBotStatus{
			Connected: true, ConnectTotal: 3, DisconnectTotal: 2, MalformedEventsTotal: 4,
		},
		Dispatcher: DispatcherStatus{DeliveredTotal: 10, DroppedTotal: 1, QueueDepth: 2, MessagesTotal: 6},
		Render:     RenderStatus{RequestsTotal: 7, FailuresTotal: 1, FallbacksTotal: 1},
		Plugins: PluginStatus{
			Running:           2,
			IDs:               []string{"builtin.debug", "bench.workload"},
			CooldownEntries:   5,
			CooldownEvictions: 2,
		},
		TriggerStats: TriggerStatsStatus{
			TriggeredTotal: 12, FailedTotal: 1, DeniedTotal: 2, CooldownTotal: 3,
			Plugins: map[string]uint64{"builtin.debug": 9, "bench.workload": 3},
		},
	}
}

func TestStartStatusDisabledWhenEmpty(t *testing.T) {
	server, err := StartStatus("", func() StatusSnapshot { return StatusSnapshot{} })
	if err != nil {
		t.Fatalf("empty address should disable the endpoint without error: %v", err)
	}
	if server != nil {
		t.Fatal("empty address returned a running server")
	}
	if server.Addr() != "" {
		t.Fatal("nil server must report an empty address")
	}
	server.Stop() // nil receiver stop is a no-op.
}

func TestStartStatusRejectsNonLoopbackAddresses(t *testing.T) {
	for _, addr := range []string{
		"0.0.0.0:60616",
		":60616",
		"[::]:60616",
		"192.0.2.1:60616",
		"[fe80::1]:60616",
	} {
		server, err := StartStatus(addr, func() StatusSnapshot { return StatusSnapshot{} })
		if err == nil {
			server.Stop()
			t.Fatalf("StartStatus(%q) accepted a non-loopback address", addr)
		}
	}
}

func TestStartStatusRequiresProvider(t *testing.T) {
	if _, err := StartStatus("127.0.0.1:0", nil); err == nil {
		t.Fatal("StartStatus accepted a nil provider")
	}
}

func TestStartStatusServesHealthAndStatus(t *testing.T) {
	server, err := StartStatus("127.0.0.1:0", testSnapshot)
	if err != nil {
		t.Fatalf("StartStatus() error = %v", err)
	}
	defer server.Stop()
	if server.Addr() == "" {
		t.Fatal("server did not report its bound address")
	}
	base := "http://" + server.Addr()
	client := &http.Client{Timeout: 5 * time.Second}

	resp, err := client.Get(base + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	var health map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		resp.Body.Close()
		t.Fatalf("decode /healthz: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || health["status"] != "ok" || health["onebot_connected"] != true {
		t.Fatalf("unexpected /healthz: status=%d body=%+v", resp.StatusCode, health)
	}

	resp, err = client.Get(base + "/status")
	if err != nil {
		t.Fatalf("GET /status: %v", err)
	}
	var snapshot StatusSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snapshot); err != nil {
		resp.Body.Close()
		t.Fatalf("decode /status: %v", err)
	}
	resp.Body.Close()
	want := testSnapshot()
	if snapshot.OneBot != want.OneBot || snapshot.Dispatcher != want.Dispatcher || snapshot.Render != want.Render {
		t.Fatalf("status counters = %+v", snapshot)
	}
	if snapshot.Plugins.Running != 2 || len(snapshot.Plugins.IDs) != 2 || snapshot.Plugins.CooldownEntries != 5 || snapshot.Plugins.CooldownEvictions != 2 {
		t.Fatalf("plugin status = %+v", snapshot.Plugins)
	}

	request, err := http.NewRequest(http.MethodPost, base+"/status", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err = client.Do(request)
	if err != nil {
		t.Fatalf("POST /status: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /status status = %d, want 405", resp.StatusCode)
	}

	resp, err = client.Get(base + "/missing")
	if err != nil {
		t.Fatalf("GET /missing: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown path status = %d, want 404", resp.StatusCode)
	}

	server.Stop()
	server.Stop() // stop 必须可以重复调用。
	if _, err := client.Get(base + "/healthz"); err == nil {
		t.Fatal("status endpoint still reachable after Stop")
	}
}

// 状态响应只能是计数与布尔量：把响应读成字符串，确认没有任何自由文本
// （消息正文）或典型凭据字段名被序列化进去。
func TestStatusResponseCarriesNoFreeText(t *testing.T) {
	snapshot := testSnapshot()
	server, err := StartStatus("127.0.0.1:0", func() StatusSnapshot { return snapshot })
	if err != nil {
		t.Fatal(err)
	}
	defer server.Stop()
	resp, err := http.Get("http://" + server.Addr() + "/status")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if !strings.Contains(text, `"messages_total":6`) {
		t.Fatalf("status body must expose the sanitized messages_total counter: %s", text)
	}
	for _, forbidden := range []string{"access_token", "auth_token", "password", "secret", "ws://", "http://", ".sqlite"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("status body contains %q: %s", forbidden, text)
		}
	}
}

// trigger_stats 只有全局计数与插件 ID：不得出现群号、账号或消息字段。
func TestStatusTriggerStatsIsGlobalAndCountOnly(t *testing.T) {
	server, err := StartStatus("127.0.0.1:0", func() StatusSnapshot { return testSnapshot() })
	if err != nil {
		t.Fatal(err)
	}
	defer server.Stop()
	resp, err := http.Get("http://" + server.Addr() + "/status")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		TriggerStats struct {
			TriggeredTotal uint64            `json:"triggered_total"`
			FailedTotal    uint64            `json:"failed_total"`
			DeniedTotal    uint64            `json:"denied_total"`
			CooldownTotal  uint64            `json:"cooldown_total"`
			Plugins        map[string]uint64 `json:"plugins"`
		} `json:"trigger_stats"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("decode /status: %v", err)
	}
	stats := decoded.TriggerStats
	if stats.TriggeredTotal != 12 || stats.FailedTotal != 1 || stats.DeniedTotal != 2 || stats.CooldownTotal != 3 {
		t.Fatalf("trigger_stats totals = %+v", stats)
	}
	if stats.Plugins["builtin.debug"] != 9 || len(stats.Plugins) != 2 {
		t.Fatalf("trigger_stats plugins = %+v", stats.Plugins)
	}
	text := string(body)
	// trigger_stats 只能有全局计数与插件 ID。按该对象自身的 JSON 检查，避免把
	// dispatcher.messages_total 这类脱敏计数器误判成消息正文泄漏。
	var scoped struct {
		TriggerStats json.RawMessage `json:"trigger_stats"`
	}
	if err := json.Unmarshal(body, &scoped); err != nil {
		t.Fatalf("decode trigger_stats scope: %v", err)
	}
	statsText := string(scoped.TriggerStats)
	for _, forbidden := range []string{"group_id", "account_id", "user_id", "message", "command"} {
		if strings.Contains(statsText, forbidden) {
			t.Fatalf("trigger_stats leaked %q: %s", forbidden, statsText)
		}
	}
	// 整包仍不得出现真实身份字段。
	for _, forbidden := range []string{"group_id", "account_id", "user_id"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("status body leaked %q: %s", forbidden, text)
		}
	}
}
