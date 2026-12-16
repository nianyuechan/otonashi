package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/internal/observability"
	"github.com/nianyuechan/otonashi/Otonashi/internal/render"
)

func statusTestConfig(t *testing.T, renderURL string) config.Config {
	t.Helper()
	cfg := config.Default()
	cfg.OneBot.AccessToken = "status-secret-token"
	cfg.OneBot.URL = "ws://127.0.0.1:9/"
	cfg.OneBot.RequestTimeout = 200 * time.Millisecond
	cfg.OneBot.Reconnect.Initial = 100 * time.Millisecond
	cfg.OneBot.Reconnect.Max = 500 * time.Millisecond
	cfg.Render.URL = renderURL
	cfg.Render.MaxRetries = 0
	cfg.Render.RetryBackoff = time.Millisecond
	cfg.Storage.Path = filepath.Join(sqliteTempDir(t), "plugin-state.sqlite")
	cfg.Dispatch = config.Dispatch{MaxConcurrent: 1, QueueSize: 1}
	cfg.Observability.StatusAddr = "127.0.0.1:0"
	withOfflineMemes(t, &cfg)
	return cfg
}

// 用真实组件（Dispatcher、render.Client、plugin.Manager）制造计数，再通过
// 状态端点读回；同时确认响应里没有任何配置凭据、路径或消息正文。
func TestStatusSnapshotReportsRealCountersWithoutSecrets(t *testing.T) {
	renderServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"code":"boom","message":"render failed"}}`, http.StatusInternalServerError)
	}))
	defer renderServer.Close()

	cfg := statusTestConfig(t, renderServer.URL)
	application, err := NewWith(cfg, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()

	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	application.dispatcher.Register(event.HandlerFunc(func(context.Context, *event.Event) error {
		once.Do(func() { close(started) })
		<-release
		return nil
	}))
	const messageBody = "secret-message-body"
	evt := &event.Event{
		SelfID: 100, PostType: "message", MessageType: "private", UserID: 42,
		Message: []message.Segment{{Type: "text", Data: map[string]any{"text": messageBody}}},
	}
	application.dispatcher.Dispatch(context.Background(), evt)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("dispatcher never started the blocking handler")
	}
	application.dispatcher.Dispatch(context.Background(), evt) // 排队，深度 1
	application.dispatcher.Dispatch(context.Background(), evt) // 队列满，丢弃
	if depth := application.dispatcher.QueueDepth(); depth != 1 {
		t.Fatalf("queue depth = %d, want 1", depth)
	}
	close(release)
	application.dispatcher.Wait()

	outcome := application.renderer.RenderWithFallback(context.Background(), render.Request{HTML: "<html></html>"})
	if outcome.Err == nil || outcome.Text == "" {
		t.Fatalf("render fallback outcome = %+v", outcome)
	}

	server, err := observability.StartStatus(application.statusAddr, application.statusSnapshot)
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
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /status: status=%d err=%v", resp.StatusCode, err)
	}
	var snapshot observability.StatusSnapshot
	if err := json.Unmarshal(body, &snapshot); err != nil {
		t.Fatalf("decode /status: %v", err)
	}

	if snapshot.Dispatcher.DeliveredTotal != 2 || snapshot.Dispatcher.DroppedTotal != 1 || snapshot.Dispatcher.QueueDepth != 0 {
		t.Fatalf("dispatcher status = %+v", snapshot.Dispatcher)
	}
	// 两条成功入队的都是 PostType == "message"；被丢弃的那条不计入任何计数。
	if snapshot.Dispatcher.MessagesTotal != 2 {
		t.Fatalf("messages_total = %d, want 2", snapshot.Dispatcher.MessagesTotal)
	}
	if snapshot.Render.RequestsTotal != 1 || snapshot.Render.FailuresTotal != 1 || snapshot.Render.FallbacksTotal != 1 {
		t.Fatalf("render status = %+v", snapshot.Render)
	}
	if snapshot.OneBot.Connected || snapshot.OneBot.ConnectTotal != 0 || snapshot.OneBot.DisconnectTotal != 0 {
		t.Fatalf("onebot status = %+v", snapshot.OneBot)
	}
	// 管理器未 Start：注册了插件（debug 默认关闭，所以这里是 0）也不应算运行中。
	if snapshot.Plugins.Running != len(snapshot.Plugins.IDs) {
		t.Fatalf("plugin status = %+v", snapshot.Plugins)
	}

	text := string(body)
	for _, forbidden := range []string{cfg.OneBot.AccessToken, cfg.OneBot.URL, cfg.Render.URL, cfg.Storage.Path, messageBody} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("status body leaked %q: %s", forbidden, text)
		}
	}
}

// Run 必须在协议流量之前启动端点，并在返回前关闭监听。
func TestRunStartsAndStopsStatusEndpoint(t *testing.T) {
	cfg := statusTestConfig(t, "http://127.0.0.1:18080")
	// This test owns the status endpoint lifecycle, not remote plugin probes.
	// Built-ins stay disabled so a cancel right after /healthz cannot race
	// memes.core's synchronous /memes/keys startup lookup.
	application, err := NewWith(cfg, Options{DisableBuiltinPlugins: true})
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- application.Run(ctx) }()

	var addr string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if addr = application.StatusAddr(); addr != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if addr == "" {
		cancel()
		t.Fatal("status endpoint was never started")
	}

	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://" + addr + "/healthz")
	if err != nil {
		cancel()
		t.Fatalf("GET /healthz: %v", err)
	}
	var health map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		resp.Body.Close()
		cancel()
		t.Fatalf("decode /healthz: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || health["status"] != "ok" || health["onebot_connected"] != false {
		cancel()
		t.Fatalf("unexpected /healthz: status=%d body=%+v", resp.StatusCode, health)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if application.StatusAddr() != "" {
		t.Fatal("StatusAddr() still reports a server after Run returned")
	}
	if _, err := client.Get("http://" + addr + "/healthz"); err == nil {
		t.Fatal("status endpoint still reachable after Run returned")
	}
}
