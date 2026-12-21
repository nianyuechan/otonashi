package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/app"
	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type matrixIO struct {
	sends, text, renders, mode atomic.Int64
}

func (m *matrixIO) SendMessage(_ context.Context, out message.Outgoing) (message.Result, error) {
	m.sends.Add(1)
	for _, seg := range out.Message {
		if seg.Type == "text" && seg.Data["text"] != "" {
			m.text.Add(1)
		}
	}
	return message.Result{}, nil
}
func (m *matrixIO) DeleteMessage(context.Context, int64) error { m.sends.Add(1); return nil }
func (m *matrixIO) Render(context.Context, sdk.RenderRequest) (sdk.RenderImage, error) {
	m.renders.Add(1)
	switch m.mode.Load() {
	case 0:
		return sdk.RenderImage{}, errors.New("HTTP 503")
	case 1:
		return sdk.RenderImage{}, errors.New("connection refused")
	case 2:
		return sdk.RenderImage{}, context.DeadlineExceeded
	case 3:
		return sdk.RenderImage{}, nil
	default:
		return sdk.RenderImage{}, errors.New("HTTP 500")
	}
}
func (m *matrixIO) RenderWithFallback(ctx context.Context, r sdk.RenderRequest) sdk.RenderOutcome {
	img, err := m.Render(ctx, r)
	if err != nil {
		return sdk.RenderOutcome{Err: err, Text: "渲染暂不可用"}
	}
	return sdk.RenderOutcome{Image: &img}
}

type matrix struct {
	*matrixIO
	manager  *plugin.Manager
	registry *pluginconfig.Registry
	stats    *plugin.TriggerStats
	list     []sdk.Plugin
}

func newMatrix(t *testing.T) *matrix {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	t.Cleanup(server.Close)
	t.Setenv("OTONASHI_MEMES_BASE_URL", server.URL+"/memes/")
	t.Setenv("OTONASHI_MEMES_EMBED_SERVER", "")
	t.Setenv("OTONASHI_MIAO_RESOURCE_ROOT", "")
	settings, err := pluginconfig.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	mem := storage.NewMemory()
	t.Cleanup(func() {
		if err := mem.Close(); err != nil {
			t.Error(err)
		}
	})
	m := &matrix{matrixIO: &matrixIO{}, registry: settings, stats: plugin.NewTriggerStats(plugin.TriggerStatsOptions{})}
	m.manager = plugin.NewWithOptions(m.matrixIO, slog.New(slog.DiscardHandler), plugin.Options{Config: settings, Stores: mem, Render: m.matrixIO, TriggerStats: m.stats})
	list, release := app.ReplayPlugins(m.manager, settings, productPlugins)
	t.Cleanup(func() {
		if err := release(); err != nil {
			t.Error(err)
		}
	})
	m.list = list
	for _, p := range list {
		if err := m.manager.Register(p); err != nil {
			t.Fatal(err)
		}
	}
	if len(list) < 47 {
		t.Fatalf("product assembly shrank to %d", len(list))
	}
	t.Logf("%d registered plugins", len(list))
	return m
}

func (m *matrix) start(t *testing.T) {
	t.Helper()
	if err := m.manager.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.stop(t) })
	if m.manager.RunningPluginCount() != len(m.list) {
		t.Fatal("partial start")
	}
}
func (m *matrix) stop(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.manager.Stop(ctx); err != nil {
		t.Error(err)
	}
}
func chat(text string) *event.Event {
	return &event.Event{PostType: "message", MessageType: "group", SelfID: 1, GroupID: 2, UserID: 3, Message: []message.Segment{message.Text(text)}}
}
func corpus() []*event.Event {
	empty := chat("")
	empty.Message = nil
	missing := chat("边界")
	missing.GroupID = 0
	missing.UserID = 0
	events := []*event.Event{chat("群聊 词云 音乐 周末 游戏 电影"), empty, missing, chat(strings.Repeat("z", 16384)), chat("𠮷\u200d🌙\x00<script>alert(1)</script>"), chat("#词云帮助"), chat("#文字工具"), chat("#zzz面板帮助"), chat("#绝区零展柜")}
	for _, data := range []string{`{"app":"com.tencent.music","meta":{}}`, `{"app":`} {
		e := chat("")
		e.Message = []message.Segment{{Type: "json", Data: map[string]any{"data": data}}, {Type: "text"}}
		events = append(events, e)
	}
	for _, kind := range []string{"notify", "group_increase", "group_decrease"} {
		e := &event.Event{PostType: "notice", NoticeType: kind, SelfID: 1, GroupID: 2, UserID: 3, TargetID: 1}
		if kind == "notify" {
			e.SubType = "poke"
		}
		events = append(events, e)
	}
	return events
}
func (m *matrix) send(t *testing.T, e *event.Event) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := m.manager.HandleEvent(ctx, e); err != nil {
		t.Errorf("dispatch %s: %v", e.PostType, err)
	}
	if ctx.Err() != nil {
		t.Error(ctx.Err())
	}
}

func TestPluginMatrixMetadata(t *testing.T) {
	m := newMatrix(t)
	seen := map[string]bool{}
	layers := map[string]pluginconfig.Layers{}
	schemas := 0
	for _, p := range m.list {
		d := p.Descriptor()
		if seen[d.ID] || strings.TrimSpace(d.ID) == "" || d.Priority < 0 || len(d.Capabilities) == 0 {
			t.Fatalf("bad descriptor %s", d.ID)
		}
		seen[d.ID] = true
		for _, cap := range d.Capabilities {
			switch cap {
			case sdk.CapabilityMessages, sdk.CapabilityStorage, sdk.CapabilityRender, sdk.CapabilityWebpage:
			default:
				t.Errorf("%s unknown capability %s", d.ID, cap)
			}
		}
		if provider, ok := p.(sdk.ConfigSchemaProvider); ok {
			schemas++
			schema := provider.ConfigSchema()
			if err := schema.Validate(); err != nil {
				t.Fatalf("%s %v", d.ID, err)
			}
			values := map[string]any{}
			for _, field := range schema.Fields {
				if field.Default != nil {
					values[field.Key] = field.Default
				}
			}
			layers[d.ID] = pluginconfig.Layers{Defaults: values}
		}
	}
	t.Logf("%d schema providers", schemas)
	if err := m.registry.Replace(layers); err != nil {
		t.Fatal(err)
	}
	snapshot := m.registry.Snapshot()
	for id, layer := range layers {
		view := snapshot.View(id, 1, 2)
		for key, value := range layer.Defaults {
			got, ok := view.Get(key)
			want, err := json.Marshal(value)
			if !ok || err != nil || !bytes.Equal(got, want) {
				t.Errorf("%s.%s default mismatch", id, key)
			}
			layer.Defaults[key] = map[string]any{"wrong": "type"}
		}
	}
	m.start(t)
	m.send(t, chat("#词云帮助"))
	if err := m.registry.Replace(layers); err != nil {
		t.Fatal(err)
	}
	before := m.text.Load()
	m.send(t, chat("配置类型回退"))
	m.send(t, chat("#词云帮助"))
	if m.text.Load() <= before {
		t.Fatal("invalid enabled type did not fall back")
	}
}

func TestPluginMatrixLifecycle(t *testing.T) {
	before := runtime.NumGoroutine()
	t.Run("cycle", func(t *testing.T) {
		m := newMatrix(t)
		m.start(t)
		for _, e := range corpus() {
			m.send(t, e)
		}
		m.stop(t)
		m.stop(t)
		if m.manager.RunningPluginCount() != 0 {
			t.Error("still running")
		}
		for _, p := range m.list {
			if err := p.Stop(t.Context()); err != nil {
				t.Errorf("%s repeated stop: %v", p.Descriptor().ID, err)
			}
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	after := runtime.NumGoroutine()
	t.Logf("goroutines %d -> %d", before, after)
	if after > before {
		t.Errorf("goroutine growth +%d", after-before)
	}
}

func (m *matrix) disabled() map[string]pluginconfig.Layers {
	layers := map[string]pluginconfig.Layers{}
	for _, p := range m.list {
		layers[p.Descriptor().ID] = pluginconfig.Layers{Defaults: map[string]any{"enabled": true}, Groups: map[string]map[string]any{"1:2": {"enabled": false}}}
	}
	return layers
}
func TestPluginMatrixDisabled(t *testing.T) {
	m := newMatrix(t)
	if err := m.registry.Replace(m.disabled()); err != nil {
		t.Fatal(err)
	}
	m.start(t)
	events := append(corpus(), chat("#状态"), chat("#重载配置"), chat("#md test"), chat("#猜成语"), chat("#五子棋"), chat("#今日词云"))
	for _, e := range events {
		e.GroupID = 2
		m.send(t, e)
	}
	stats := m.stats.Status()
	if m.sends.Load() != 0 || m.renders.Load() != 0 || stats.Triggered+stats.Failed+stats.Denied+stats.Cooldown != 0 {
		t.Errorf("disabled sends=%d renders=%d stats=%+v", m.sends.Load(), m.renders.Load(), stats)
	}
	e := chat("#词云帮助")
	e.GroupID = 4
	before := m.text.Load()
	m.send(t, e)
	if m.text.Load() <= before {
		t.Error("unrelated group silenced")
	}
}

func TestPluginMatrixFaults(t *testing.T) {
	m := newMatrix(t)
	m.start(t)
	for _, e := range corpus() {
		m.send(t, e)
	}
	for i := int64(0); i < 5; i++ {
		m.mode.Store(i)
		sample := chat("音无 周末 游戏 咖啡 电影 词云")
		sample.GroupID = 30 + i
		m.send(t, sample)
		for _, cmd := range []string{"#猜成语", "#五子棋", "#今日词云"} {
			before, txt := m.renders.Load(), m.text.Load()
			e := chat(cmd)
			e.GroupID = sample.GroupID
			m.send(t, e)
			if m.renders.Load() <= before || m.text.Load() <= txt {
				t.Errorf("fault %d %s did not reach renderer + fallback", i, cmd)
			}
		}
	}
}

func TestPluginMatrixConcurrent(t *testing.T) {
	m := newMatrix(t)
	m.start(t)
	off := m.disabled()
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			for n := 0; n < 12; n++ {
				if i == 0 {
					var v map[string]pluginconfig.Layers
					if n%2 == 0 {
						v = off
					}
					if err := m.registry.Replace(v); err != nil {
						t.Error(err)
					}
				}
				e := chat([]string{"周末 游戏 咖啡", "词云帮助", "#文字工具", "#进制转换", "#我的词云", "多账号 统计"}[(i+n)%6])
				e.SelfID += int64(i % 3)
				e.GroupID += int64(i % 7)
				e.UserID += int64(i)
				e.MessageID = int64(100*i + n)
				m.send(t, e)
			}
		}(i)
	}
	close(start)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(45 * time.Second):
		t.Fatal("dispatch stalled")
	}
	if m.sends.Load() == 0 {
		t.Fatal("no command exercised")
	}
	t.Logf("50 x 12 events, %d sends", m.sends.Load())
}
