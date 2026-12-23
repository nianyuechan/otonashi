package mcbridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type testConfigView struct {
	values map[string]json.RawMessage
}

func newTestConfigView(t *testing.T, values map[string]any) sdk.ConfigView {
	t.Helper()
	raw := make(map[string]json.RawMessage, len(values))
	for key, value := range values {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("marshal config %s: %v", key, err)
		}
		raw[key] = encoded
	}
	return testConfigView{values: raw}
}

func (v testConfigView) Revision() uint64 { return 1 }

func (v testConfigView) Get(key string) (json.RawMessage, bool) {
	raw, ok := v.values[key]
	if !ok {
		return nil, false
	}
	return append(json.RawMessage(nil), raw...), true
}

type recordedRule struct {
	rule    sdk.Rule
	handler sdk.HandlerFunc
}

type recordedTask struct {
	task    sdk.Task
	handler sdk.TaskFunc
}

type recordingRouter struct {
	rules []recordedRule
	tasks []recordedTask
}

func (r *recordingRouter) Rule(rule sdk.Rule, handler sdk.HandlerFunc) error {
	r.rules = append(r.rules, recordedRule{rule: rule, handler: handler})
	return nil
}

func (r *recordingRouter) Accept(sdk.AcceptFunc) error { return nil }

func (r *recordingRouter) Task(task sdk.Task, handler sdk.TaskFunc) error {
	r.tasks = append(r.tasks, recordedTask{task: task, handler: handler})
	return nil
}

type captureSender struct {
	mu       sync.Mutex
	messages []sdk.Outgoing
}

func (s *captureSender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, outgoing)
	return sdk.SendResult{MessageID: int64(len(s.messages))}, nil
}

func (s *captureSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *captureSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

func (s *captureSender) last() sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.messages) == 0 {
		return sdk.Outgoing{}
	}
	return s.messages[len(s.messages)-1]
}

func (s *captureSender) lastText() string {
	outgoing := s.last()
	var builder strings.Builder
	for _, segment := range outgoing.Message {
		if segment.Type != "text" {
			continue
		}
		if text, ok := segment.Data["text"].(string); ok {
			builder.WriteString(text)
		}
	}
	return builder.String()
}

type fakeRenderer struct {
	mu       sync.Mutex
	requests []sdk.RenderRequest
	outcome  sdk.RenderOutcome
}

func (f *fakeRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	f.record(request)
	if f.outcome.Err != nil {
		return sdk.RenderImage{}, f.outcome.Err
	}
	if f.outcome.Image == nil {
		return sdk.RenderImage{}, errors.New("fake renderer has no image")
	}
	return *f.outcome.Image, nil
}

func (f *fakeRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	f.record(request)
	return f.outcome
}

func (f *fakeRenderer) record(request sdk.RenderRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, request)
}

func (f *fakeRenderer) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func (f *fakeRenderer) lastRequest() sdk.RenderRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return sdk.RenderRequest{}
	}
	return f.requests[len(f.requests)-1]
}

func newTestContext(text string, groupID, userID int64, master bool, cfg sdk.ConfigView, renderer sdk.Renderer, sender sdk.Sender) *sdk.Context {
	messageType := "group"
	if groupID <= 0 {
		messageType = "private"
	}
	event := &sdk.Event{
		PostType:    "message",
		MessageType: messageType,
		GroupID:     groupID,
		UserID:      userID,
		SelfID:      10000,
		Message:     []sdk.Segment{sdk.Text(text)},
	}
	return &sdk.Context{
		Event:       event,
		Sender:      sender,
		Config:      cfg,
		Permissions: sdk.Permissions{IsMaster: master},
		Render:      renderer,
	}
}

func newRegisteredPlugin(t *testing.T, options Options) (*plugin, map[string]sdk.HandlerFunc) {
	t.Helper()
	instance, ok := NewWithOptions(options).(*plugin)
	if !ok {
		t.Fatal("NewWithOptions did not return *plugin")
	}
	router := &recordingRouter{}
	if err := instance.Register(router); err != nil {
		t.Fatalf("Register returned error: %v", err)
	}
	handlers := make(map[string]sdk.HandlerFunc, len(router.rules))
	for _, entry := range router.rules {
		handlers[entry.rule.ID] = entry.handler
	}
	return instance, handlers
}

func TestDescriptorAndConfigSchema(t *testing.T) {
	instance := New()
	descriptor := instance.Descriptor()
	if PluginID != "mcbridge" || descriptor.ID != PluginID {
		t.Fatalf("Descriptor.ID = %q, want mcbridge", descriptor.ID)
	}
	if descriptor.Version != "1.0.0" {
		t.Fatalf("Descriptor.Version = %q, want 1.0.0", descriptor.Version)
	}
	if descriptor.Priority != 50 {
		t.Fatalf("Descriptor.Priority = %d, want 50", descriptor.Priority)
	}
	if descriptor.Description != "Minecraft 服务器状态查询与 RCON 远程管理" {
		t.Fatalf("Descriptor.Description = %q", descriptor.Description)
	}
	if len(descriptor.Events) != 1 || descriptor.Events[0] != "message" {
		t.Fatalf("Descriptor.Events = %#v, want [message]", descriptor.Events)
	}
	if len(descriptor.Capabilities) != 2 || descriptor.Capabilities[0] != sdk.CapabilityMessages || descriptor.Capabilities[1] != sdk.CapabilityRender {
		t.Fatalf("Descriptor.Capabilities = %#v", descriptor.Capabilities)
	}

	provider, ok := instance.(interface{ ConfigSchema() sdk.ConfigSchema })
	if !ok {
		t.Fatal("plugin does not implement ConfigSchemaProvider")
	}
	schema := provider.ConfigSchema()
	if err := schema.Validate(); err != nil {
		t.Fatalf("ConfigSchema.Validate() error: %v", err)
	}
	fields := make(map[string]sdk.ConfigField, len(schema.Fields))
	for _, field := range schema.Fields {
		fields[field.Key] = field
		if field.Title == "" || field.Description == "" {
			t.Fatalf("field %q lacks Title/Description", field.Key)
		}
	}
	enabled, ok := fields["enabled"]
	if !ok || enabled.Kind != sdk.ConfigFieldBool || enabled.Default != true {
		t.Fatalf("enabled field = %#v", enabled)
	}
	allowPrivate, ok := fields["allow_private_hosts"]
	if !ok || allowPrivate.Kind != sdk.ConfigFieldBool || allowPrivate.Default != false {
		t.Fatalf("allow_private_hosts field = %#v", allowPrivate)
	}
	timeout, ok := fields["ping_timeout_ms"]
	if !ok || timeout.Kind != sdk.ConfigFieldInt || timeout.Default != 4000 || timeout.Min == nil || *timeout.Min != 500 || timeout.Max == nil || *timeout.Max != 15000 {
		t.Fatalf("ping_timeout_ms field = %#v", timeout)
	}
	servers, ok := fields["servers"]
	if !ok || servers.Kind != sdk.ConfigFieldList || !servers.Secret {
		t.Fatalf("servers field = %#v", servers)
	}
	if field, ok := fields["ws_server_enabled"]; !ok || field.Kind != sdk.ConfigFieldBool || field.Default != false {
		t.Fatalf("ws_server_enabled field = %#v", field)
	}
	if field, ok := fields["ws_server_addr"]; !ok || field.Kind != sdk.ConfigFieldString || field.Default != "127.0.0.1:8090" {
		t.Fatalf("ws_server_addr field = %#v", field)
	}
	if field, ok := fields["ws_server_path"]; !ok || field.Kind != sdk.ConfigFieldString || field.Default != "/minecraft/ws" {
		t.Fatalf("ws_server_path field = %#v", field)
	}
	if field, ok := fields["ws_server_token"]; !ok || field.Kind != sdk.ConfigFieldString || !field.Secret {
		t.Fatalf("ws_server_token field = %#v", field)
	}
	if field, ok := fields["send_group_name"]; !ok || field.Kind != sdk.ConfigFieldBool || field.Default != false {
		t.Fatalf("send_group_name field = %#v", field)
	}
	if field, ok := fields["chat_image_enabled"]; !ok || field.Kind != sdk.ConfigFieldBool || field.Default != false {
		t.Fatalf("chat_image_enabled field = %#v", field)
	}

	router := &recordingRouter{}
	if err := instance.Register(router); err != nil {
		t.Fatalf("Register returned error: %v", err)
	}
	if len(router.rules) != 6 {
		t.Fatalf("registered rules = %d, want 6", len(router.rules))
	}
	wantRules := map[string]string{
		"mcbridge.help":      `(?i)^[#/]?mc(?:帮助|help)\s*$`,
		"mcbridge.ping":      `(?i)^[#/]?mcping\s+(\S+)\s*$`,
		"mcbridge.status":    `(?i)^[#/]?mc状态\s*$`,
		"mcbridge.title":     `(?i)^[#/]?mcst\s+([\s\S]+)$`,
		"mcbridge.actionbar": `(?i)^[#/]?mcsa\s+([\s\S]+)$`,
		"mcbridge.rcon":      ``,
	}
	for _, entry := range router.rules {
		if entry.rule.Event != "message" {
			t.Fatalf("rule %s event = %q, want message", entry.rule.ID, entry.rule.Event)
		}
		if entry.rule.Pattern != wantRules[entry.rule.ID] {
			t.Fatalf("rule %s pattern = %q, want %q", entry.rule.ID, entry.rule.Pattern, wantRules[entry.rule.ID])
		}
		if entry.handler == nil {
			t.Fatalf("rule %s has nil handler", entry.rule.ID)
		}
	}
	if len(router.tasks) != 1 || router.tasks[0].task.ID != "mcbridge.bridge" || router.tasks[0].task.Every != 0 || router.tasks[0].handler == nil {
		t.Fatalf("registered tasks = %#v", router.tasks)
	}
	if err := NewWithOptions(Options{}).Register(nil); err == nil {
		t.Fatal("Register(nil) succeeded, want error")
	}
}

func TestParseConfigDefaultsAndNormalization(t *testing.T) {
	defaults := parseConfig(nil)
	if !defaults.Enabled || defaults.AllowPrivateHosts || defaults.PingTimeoutMS != 4000 || len(defaults.Servers) != 0 {
		t.Fatalf("parseConfig(nil) = %+v", defaults)
	}
	if defaults.WSServerEnabled || defaults.WSServerAddr != "127.0.0.1:8090" || defaults.WSServerPath != "/minecraft/ws" || defaults.WSServerToken != "" || defaults.SendGroupName || defaults.ChatImageEnabled {
		t.Fatalf("parseConfig(nil) websocket defaults = %+v", defaults)
	}
	cfg := parseConfig(newTestConfigView(t, map[string]any{
		"enabled":             false,
		"allow_private_hosts": true,
		"ping_timeout_ms":     10,
		"servers": []any{
			map[string]any{
				"name":           "主服",
				"host":           "mc.example.com",
				"rcon_enabled":   true,
				"rcon_password":  "pw",
				"group_ids":      []int64{100, 200},
				"command_users":  []int64{300},
				"mask_words":     []string{"secret", ""},
				"command_prefix": "",
			},
			map[string]any{"host": ""},
		},
	}))
	if cfg.Enabled || !cfg.AllowPrivateHosts || cfg.PingTimeoutMS != 500 {
		t.Fatalf("parseConfig clamp/enabled = %+v", cfg)
	}
	if len(cfg.Servers) != 1 {
		t.Fatalf("valid servers = %d, want 1", len(cfg.Servers))
	}
	server := cfg.Servers[0]
	if server.Port != 25565 || server.RCONPort != 25575 || server.RCONHost != "mc.example.com" || server.CommandPrefix != "/mc " {
		t.Fatalf("server defaults = %+v", server)
	}
	if server.WSEnabled || server.WSURL != "" || server.WSToken != "" || server.WSMaxAttempts != 0 || server.ChatSyncEnabled || server.SayPrefix != ": " || len(server.SyncEvents) != 4 {
		t.Fatalf("server websocket defaults = %+v", server)
	}
	if len(server.MaskWords) != 1 || server.MaskWords[0] != "secret" {
		t.Fatalf("mask words = %#v", server.MaskWords)
	}
	high := parseConfig(newTestConfigView(t, map[string]any{"ping_timeout_ms": 999999}))
	if high.PingTimeoutMS != 15000 {
		t.Fatalf("ping timeout clamp high = %d, want 15000", high.PingTimeoutMS)
	}
}

func TestHelpAndDisabled(t *testing.T) {
	instance, _ := newRegisteredPlugin(t, Options{})
	for _, text := range []string{"#mc帮助", "#mchelp", "/mchelp"} {
		sender := &captureSender{}
		result, err := instance.handleHelp(context.Background(), newTestContext(text, 100, 1, false, nil, nil, sender))
		if err != nil || result != sdk.Stop {
			t.Fatalf("%q result=%v err=%v, want Stop nil", text, result, err)
		}
		reply := sender.lastText()
		for _, want := range []string{"Minecraft", "#mcping", "#mc状态", "#mc帮助"} {
			if !strings.Contains(reply, want) {
				t.Fatalf("%q reply missing %q: %q", text, want, reply)
			}
		}
	}
	sender := &captureSender{}
	disabled := newTestConfigView(t, map[string]any{"enabled": false})
	result, err := instance.handleHelp(context.Background(), newTestContext("#mc帮助", 100, 1, false, disabled, nil, sender))
	if err != nil || result != sdk.Next || sender.count() != 0 {
		t.Fatalf("disabled help result=%v err=%v replies=%d", result, err, sender.count())
	}
	sender = &captureSender{}
	result, err = instance.handleHelp(context.Background(), newTestContext("not a command", 100, 1, false, nil, nil, sender))
	if err != nil || result != sdk.Next || sender.count() != 0 {
		t.Fatalf("non-help result=%v err=%v replies=%d", result, err, sender.count())
	}
}

func TestHelpCardRendersGlassPoster(t *testing.T) {
	for _, testCase := range []struct {
		name      string
		options   Options
		ctxRender sdk.Renderer
	}{
		{"options-renderer", Options{Renderer: &fakeRenderer{outcome: sdk.RenderOutcome{Image: &sdk.RenderImage{Data: []byte("fake-png-help"), Width: 760, Height: 960, Format: "png"}}}}, nil},
		{"context-renderer", Options{}, &fakeRenderer{outcome: sdk.RenderOutcome{Image: &sdk.RenderImage{Data: []byte("fake-png-help"), Width: 760, Height: 960, Format: "png"}}}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			instance, _ := newRegisteredPlugin(t, testCase.options)
			sender := &captureSender{}
			result, err := instance.handleHelp(context.Background(), newTestContext("#mc帮助", 100, 1, false, nil, testCase.ctxRender, sender))
			if err != nil || result != sdk.Stop {
				t.Fatalf("result=%v err=%v, want Stop nil", result, err)
			}
			if sender.count() != 1 {
				t.Fatalf("replies = %d, want 1", sender.count())
			}
			outgoing := sender.last()
			if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" {
				t.Fatalf("help reply = %#v, want one image card", outgoing.Message)
			}
			renderer := testCase.options.Renderer
			if renderer == nil {
				renderer = testCase.ctxRender
			}
			fake, ok := renderer.(*fakeRenderer)
			if !ok || fake.requestCount() != 1 {
				t.Fatalf("render requests = %v, want 1", renderer)
			}
			request := fake.lastRequest()
			options := request.Options
			wantHeight := newHelpCardData("").Height
			if options.Width != 760 || options.Height != wantHeight || wantHeight <= 0 || options.DeviceScaleFactor != 2 ||
				options.WaitUntil != sdk.WaitDocumentStable || options.WaitSelector != "#ready" ||
				options.CaptureSelector != "" || !options.OmitBackground {
				t.Fatalf("help options = %+v, want full-page height %d and no capture selector", options, wantHeight)
			}
			for _, want := range []string{
				`<div class="backdrop" aria-hidden="true"></div>`,
				`class="container"`, `class="header"`, `class="stats"`, `class="section-title"`,
				`class="row command-row"`, `class="usage"`, `class="footer" id="ready"`,
				`--glass-edge:rgba(226,232,255,.30)`,
				`,none,`,
				`<div class="title">Minecraft 桥接</div>`,
				`<div class="subtitle">MCBRIDGE MENU · 状态查询与双向互通 · v1.0.0</div>`,
				`#mcping &lt;地址&gt;`, `#mc状态`, `#mc帮助 / #mchelp`,
				`#mcst &lt;主标题&gt;`, `#mcsa &lt;文本&gt;`, `/mc &lt;命令&gt;`, `双向聊天互通`,
				`OTONASHI · 音无`, `MCBRIDGE MENU · v1.0.0`, `1/1`,
			} {
				if !strings.Contains(request.HTML, want) {
					t.Fatalf("help card HTML missing %q", want)
				}
			}
			if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") {
				t.Fatal("help card HTML leaks an external URL")
			}
		})
	}
}

func TestHelpCardUsesInjectedBackdrop(t *testing.T) {
	renderer := &fakeRenderer{outcome: sdk.RenderOutcome{Image: &sdk.RenderImage{Data: []byte("fake-png-help"), Width: 760, Height: 885, Format: "png"}}}
	var gotRequest BackgroundImageRequest
	var calls int
	instance, _ := newRegisteredPlugin(t, Options{
		Renderer: renderer,
		BackgroundImageWithOrigin: func(_ context.Context, request BackgroundImageRequest) BackgroundImage {
			calls++
			gotRequest = request
			return BackgroundImage{URI: "data:image/png;base64,QUJD", Original: []byte{1, 2, 3}, OriginalMIME: "image/png"}
		},
	})
	sender := &captureSender{}
	// newTestContext leaves Runtime zero, so the request maps to the Event
	// SelfID / GroupID / UserID identifiers.
	result, err := instance.handleHelp(context.Background(), newTestContext("#mc帮助", 100, 1, false, nil, nil, sender))
	if err != nil || result != sdk.Stop {
		t.Fatalf("result=%v err=%v, want Stop nil", result, err)
	}
	if calls != 1 {
		t.Fatalf("background provider calls = %d, want 1", calls)
	}
	if gotRequest.AccountID != 10000 || gotRequest.GroupID != 100 || gotRequest.UserID != 1 {
		t.Fatalf("background request = %+v", gotRequest)
	}
	request := renderer.lastRequest()
	options := request.Options
	if options.CaptureSelector != "" {
		t.Fatalf("help render must not capture a selector: %+v", options)
	}
	if want := newHelpCardData("").Height; options.Height != want || want <= 0 {
		t.Fatalf("help height = %d, want dynamic %d", options.Height, want)
	}
	if !strings.Contains(request.HTML, `url("data:image/png;base64,QUJD")`) || !strings.Contains(request.HTML, "data:image/png;base64,QUJD") {
		t.Fatal("help card HTML missing the injected backdrop URI")
	}
	if strings.Contains(request.HTML, ",none,") {
		t.Fatal("injected backdrop should replace the none fallback")
	}

	// An empty provider image keeps the gradient-only none fallback.
	emptyRenderer := &fakeRenderer{outcome: sdk.RenderOutcome{Image: &sdk.RenderImage{Data: []byte("fake-png-help"), Width: 760, Height: 885, Format: "png"}}}
	emptyInstance, _ := newRegisteredPlugin(t, Options{
		Renderer: emptyRenderer,
		BackgroundImageWithOrigin: func(context.Context, BackgroundImageRequest) BackgroundImage {
			return BackgroundImage{}
		},
	})
	emptySender := &captureSender{}
	if result, err := emptyInstance.handleHelp(context.Background(), newTestContext("#mchelp", 100, 1, false, nil, nil, emptySender)); err != nil || result != sdk.Stop {
		t.Fatalf("empty backdrop result=%v err=%v", result, err)
	}
	emptyHTML := emptyRenderer.lastRequest().HTML
	if !strings.Contains(emptyHTML, ",none,") || strings.Contains(emptyHTML, `url("data:image`) {
		t.Fatal("empty backdrop URI should keep the gradient-only none fallback")
	}
}

func TestHelpCardFallsBackToText(t *testing.T) {
	for _, testCase := range []struct {
		name     string
		renderer sdk.Renderer
	}{
		{"nil renderer", nil},
		{"render error", &fakeRenderer{outcome: sdk.RenderOutcome{Err: errors.New("render failed")}}},
		{"empty image", &fakeRenderer{outcome: sdk.RenderOutcome{Image: &sdk.RenderImage{}}}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			instance, _ := newRegisteredPlugin(t, Options{Renderer: testCase.renderer})
			sender := &captureSender{}
			result, err := instance.handleHelp(context.Background(), newTestContext("#mchelp", 100, 1, false, nil, nil, sender))
			if err != nil || result != sdk.Stop {
				t.Fatalf("result=%v err=%v, want Stop nil", result, err)
			}
			if sender.count() != 1 {
				t.Fatalf("replies = %d, want 1", sender.count())
			}
			if outgoing := sender.last(); len(outgoing.Message) != 1 || outgoing.Message[0].Type != "text" {
				t.Fatalf("fallback reply = %#v, want plain text", outgoing.Message)
			}
			reply := sender.lastText()
			for _, want := range []string{"【Minecraft 服务器桥接】", "#mcping", "#mc状态", "#mc帮助 / #mchelp", "/mc <命令>", "双向互通"} {
				if !strings.Contains(reply, want) {
					t.Fatalf("fallback help text missing %q: %q", want, reply)
				}
			}
		})
	}
}

func TestEmptyConfigStartStopAndStatusNoNetwork(t *testing.T) {
	var pingCalls, rconCalls int
	instance, _ := newRegisteredPlugin(t, Options{
		Ping: func(context.Context, string, bool) (StatusResult, error) {
			pingCalls++
			return StatusResult{}, errors.New("unexpected ping")
		},
		ExecRCON: func(context.Context, string, string, string) (string, error) {
			rconCalls++
			return "", errors.New("unexpected rcon")
		},
	})
	if err := instance.Start(context.Background()); err != nil {
		t.Fatalf("Start error: %v", err)
	}
	if err := instance.Stop(context.Background()); err != nil {
		t.Fatalf("Stop error: %v", err)
	}
	sender := &captureSender{}
	result, err := instance.handleStatus(context.Background(), newTestContext("#mc状态", 100, 1, false, nil, nil, sender))
	if err != nil || result != sdk.Stop {
		t.Fatalf("empty status result=%v err=%v", result, err)
	}
	if !strings.Contains(sender.lastText(), "尚未配置") {
		t.Fatalf("empty status reply = %q", sender.lastText())
	}
	result, err = instance.handleRCON(context.Background(), newTestContext("/mc list", 100, 1, true, nil, nil, sender))
	if err != nil || result != sdk.Next {
		t.Fatalf("empty rcon result=%v err=%v, want Next", result, err)
	}
	if pingCalls != 0 || rconCalls != 0 {
		t.Fatalf("empty config network calls: ping=%d rcon=%d", pingCalls, rconCalls)
	}
}

func TestStatusConfiguredServersAndPermissions(t *testing.T) {
	var pinged []string
	instance, _ := newRegisteredPlugin(t, Options{
		Ping: func(_ context.Context, address string, allowPrivate bool) (StatusResult, error) {
			pinged = append(pinged, address)
			if address == "offline.example.com:25570" {
				return StatusResult{}, errors.New("server offline")
			}
			return StatusResult{
				Address:   address,
				Version:   "1.20.4",
				Protocol:  765,
				Online:    4,
				Max:       20,
				LatencyMS: 37,
			}, nil
		},
	})
	cfg := newTestConfigView(t, map[string]any{
		"servers": []any{
			map[string]any{
				"name":         "主服",
				"host":         "mc.example.com",
				"port":         25565,
				"rcon_enabled": true,
				"group_ids":    []int64{100},
			},
			map[string]any{
				"name":         "备用服",
				"host":         "offline.example.com",
				"port":         25570,
				"rcon_enabled": false,
				"group_ids":    []int64{300},
			},
			map[string]any{
				"name": "未绑定服",
				"host": "private.example.com",
				"port": 25565,
			},
		},
	})

	sender := &captureSender{}
	result, err := instance.handleStatus(context.Background(), newTestContext("#mc状态", 100, 1, false, cfg, nil, sender))
	if err != nil || result != sdk.Stop {
		t.Fatalf("group status result=%v err=%v", result, err)
	}
	reply := sender.lastText()
	for _, want := range []string{"主服", "mc.example.com:25565", "RCON：开启", "在线：4 / 20", "延迟：37 ms", "1.20.4"} {
		if !strings.Contains(reply, want) {
			t.Fatalf("group status reply missing %q: %q", want, reply)
		}
	}
	if strings.Contains(reply, "备用服") || strings.Contains(reply, "未绑定服") {
		t.Fatalf("group status leaked unbound servers: %q", reply)
	}

	sender = &captureSender{}
	result, err = instance.handleStatus(context.Background(), newTestContext("#mc状态", 300, 1, false, cfg, nil, sender))
	if err != nil || result != sdk.Stop {
		t.Fatalf("second group status result=%v err=%v", result, err)
	}
	if reply := sender.lastText(); !strings.Contains(reply, "备用服") || !strings.Contains(reply, "RCON：关闭") || !strings.Contains(reply, "探测失败") {
		t.Fatalf("second group status reply = %q", reply)
	}

	pinged = nil
	sender = &captureSender{}
	result, err = instance.handleStatus(context.Background(), newTestContext("#mc状态", 999, 1, false, cfg, nil, sender))
	if err != nil || result != sdk.Stop || !strings.Contains(sender.lastText(), "当前群尚未绑定") {
		t.Fatalf("unbound group status result=%v err=%v reply=%q", result, err, sender.lastText())
	}
	if len(pinged) != 0 {
		t.Fatalf("unbound group pinged servers: %v", pinged)
	}

	pinged = nil
	sender = &captureSender{}
	result, err = instance.handleStatus(context.Background(), newTestContext("#mc状态", 0, 1, true, cfg, nil, sender))
	if err != nil || result != sdk.Stop {
		t.Fatalf("private master status result=%v err=%v", result, err)
	}
	reply = sender.lastText()
	for _, want := range []string{"主服", "备用服", "未绑定服"} {
		if !strings.Contains(reply, want) {
			t.Fatalf("private master status missing %q: %q", want, reply)
		}
	}
	if len(pinged) != 3 {
		t.Fatalf("private master pinged %d servers, want 3", len(pinged))
	}

	pinged = nil
	sender = &captureSender{}
	result, err = instance.handleStatus(context.Background(), newTestContext("#mc状态", 0, 2, false, cfg, nil, sender))
	if err != nil || result != sdk.Stop {
		t.Fatalf("private non-master status result=%v err=%v", result, err)
	}
	reply = sender.lastText()
	if !strings.Contains(reply, "仅主人") {
		t.Fatalf("private non-master reply = %q", reply)
	}
	for _, secret := range []string{"mc.example.com", "offline.example.com", "主服"} {
		if strings.Contains(reply, secret) {
			t.Fatalf("private non-master reply leaked %q: %q", secret, reply)
		}
	}
	if len(pinged) != 0 {
		t.Fatalf("private non-master pinged %d servers, want 0", len(pinged))
	}
}

func sampleStatusResult() StatusResult {
	icon := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("icon-bytes"))
	return StatusResult{
		Address:        "play.example.com:25565",
		Version:        "1.20.4",
		Protocol:       765,
		Online:         2,
		Max:            20,
		SamplePlayers:  []string{"Alice", "<Bob>"},
		MOTD:           "Hello <script>alert(1)</script>\nSecond line",
		FaviconDataURI: icon,
		LatencyMS:      42,
	}
}

func TestPingRendersStatusCard(t *testing.T) {
	instance, _ := newRegisteredPlugin(t, Options{
		Ping: func(context.Context, string, bool) (StatusResult, error) {
			return sampleStatusResult(), nil
		},
	})
	renderer := &fakeRenderer{outcome: sdk.RenderOutcome{Image: &sdk.RenderImage{Data: []byte("fake-png-card"), Width: 760, Height: 900, Format: "png"}}}
	sender := &captureSender{}
	ctx := newTestContext("#mcping play.example.com:25565", 100, 1, false, nil, renderer, sender)
	result, err := instance.handlePing(context.Background(), ctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("handlePing result=%v err=%v", result, err)
	}
	outgoing := sender.last()
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" {
		t.Fatalf("outgoing segments = %#v, want one image", outgoing.Message)
	}
	file, _ := outgoing.Message[0].Data["file"].(string)
	if !strings.HasPrefix(file, "base64://") {
		t.Fatalf("image segment file = %q, want base64://", file)
	}
	if renderer.requestCount() != 1 {
		t.Fatalf("render requests = %d, want 1", renderer.requestCount())
	}
	request := renderer.lastRequest()
	for _, want := range []string{
		"play.example.com:25565", "1.20.4", "2 / 20", "42 ms",
		"Alice", "&lt;Bob&gt;", "Hello &lt;script&gt;alert(1)&lt;/script&gt;",
		"OTONASHI · 音无", "MCBRIDGE · STATUS", `id="ready"`,
		"oto-card", "oto-glass-wash", "oto-motif", "mc-icon",
		"data:image/png;base64,",
	} {
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("card HTML missing %q", want)
		}
	}
	if strings.Contains(request.HTML, "<script>alert(1)</script>") {
		t.Fatal("card HTML contains unescaped script tag")
	}
	for _, forbidden := range []string{"http://", "https://"} {
		if strings.Contains(request.HTML, forbidden) {
			t.Fatalf("card HTML contains external resource prefix %q", forbidden)
		}
	}
	options := request.Options
	if options.Width != 760 || options.Height <= 0 || options.DeviceScaleFactor != 2 {
		t.Fatalf("render dimensions = %d x %d @ %.1f", options.Width, options.Height, options.DeviceScaleFactor)
	}
	if options.WaitUntil != sdk.WaitDocumentStable || options.WaitSelector != "#ready" || !options.OmitBackground || options.CaptureSelector != ".oto-card" {
		t.Fatalf("render options = %+v", options)
	}
}

func TestPingFallsBackToTextWhenRendererMissingOrFails(t *testing.T) {
	cases := []struct {
		name     string
		renderer sdk.Renderer
	}{
		{"nil renderer", nil},
		{"render error", &fakeRenderer{outcome: sdk.RenderOutcome{Err: errors.New("render failed")}}},
		{"empty image", &fakeRenderer{outcome: sdk.RenderOutcome{Image: &sdk.RenderImage{}}}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			instance, _ := newRegisteredPlugin(t, Options{
				Ping: func(context.Context, string, bool) (StatusResult, error) {
					return sampleStatusResult(), nil
				},
			})
			sender := &captureSender{}
			ctx := newTestContext("#mcping play.example.com", 100, 1, false, nil, testCase.renderer, sender)
			result, err := instance.handlePing(context.Background(), ctx)
			if err != nil || result != sdk.Stop {
				t.Fatalf("handlePing result=%v err=%v", result, err)
			}
			if sender.count() != 1 {
				t.Fatalf("reply count = %d, want 1", sender.count())
			}
			outgoing := sender.last()
			if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "text" {
				t.Fatalf("fallback segments = %#v, want one text", outgoing.Message)
			}
			reply := sender.lastText()
			for _, want := range []string{
				"Minecraft 服务器状态", "play.example.com:25565", "1.20.4",
				"在线：2 / 20", "延迟：42 ms", "Hello <script>alert(1)</script>", "Alice", "<Bob>",
			} {
				if !strings.Contains(reply, want) {
					t.Fatalf("fallback text missing %q: %q", want, reply)
				}
			}
		})
	}
}

func TestPingErrorReplyDoesNotExposeSecrets(t *testing.T) {
	instance, _ := newRegisteredPlugin(t, Options{
		Ping: func(context.Context, string, bool) (StatusResult, error) {
			return StatusResult{}, errors.New("connection refused")
		},
	})
	sender := &captureSender{}
	result, err := instance.handlePing(context.Background(), newTestContext("#mcping bad.example.com", 100, 1, false, nil, nil, sender))
	if err != nil || result != sdk.Stop {
		t.Fatalf("handlePing result=%v err=%v", result, err)
	}
	if reply := sender.lastText(); !strings.Contains(reply, "查询失败") || !strings.Contains(reply, "connection refused") {
		t.Fatalf("ping error reply = %q", reply)
	}
}

func TestStatusCardHeightAndFallbackIcon(t *testing.T) {
	shortData := buildStatusCardData("Minecraft 服务器", sampleStatusResult())
	shortHeight := statusCardHeight(shortData)
	if shortHeight < 390 {
		t.Fatalf("short card height = %d, want conservative minimum >= 390", shortHeight)
	}
	longResult := sampleStatusResult()
	longResult.MOTD = strings.Repeat("很长的一行 MOTD 文本\n", 20)
	longResult.SamplePlayers = []string{"Player1", "Player2", "Player3", "Player4", "Player5", "Player6", "Player7", "Player8", "Player9", "Player10", "Player11", "Player12"}
	longData := buildStatusCardData("Minecraft 服务器", longResult)
	if longHeight := statusCardHeight(longData); longHeight <= shortHeight+300 {
		t.Fatalf("long card height = %d, short = %d; expected much taller", longHeight, shortHeight)
	}
	fallbackResult := sampleStatusResult()
	fallbackResult.FaviconDataURI = "https://evil.example/icon.png"
	html, data, err := renderStatusCardHTML("Minecraft 服务器", fallbackResult)
	if err != nil {
		t.Fatalf("renderStatusCardHTML error: %v", err)
	}
	if data.HasIcon || strings.Contains(html, "evil.example") || !strings.Contains(html, "mc-icon-fallback") {
		t.Fatalf("fallback icon rendering broken: HasIcon=%v html=%q", data.HasIcon, html)
	}
}

func rconTestConfigView(t *testing.T, enabled, rconEnabled bool) sdk.ConfigView {
	t.Helper()
	return newTestConfigView(t, map[string]any{
		"enabled": enabled,
		"servers": []any{
			map[string]any{
				"name":           "主服",
				"host":           "127.0.0.1",
				"port":           25565,
				"rcon_enabled":   rconEnabled,
				"rcon_host":      "127.0.0.1",
				"rcon_port":      25575,
				"rcon_password":  "rcon-secret-password",
				"group_ids":      []int64{100},
				"command_prefix": "/mc ",
				"command_users":  []int64{2002, 3003},
				"mask_words":     []string{"secretword"},
			},
		},
	})
}

func TestRCONPermissionAndRouting(t *testing.T) {
	type call struct {
		addr     string
		password string
		command  string
	}
	var calls []call
	execFunc := func(_ context.Context, addr, password, command string) (string, error) {
		calls = append(calls, call{addr: addr, password: password, command: command})
		return "result for secretword and rcon-secret-password", nil
	}
	instance, _ := newRegisteredPlugin(t, Options{ExecRCON: execFunc})
	cfg := rconTestConfigView(t, true, true)

	// Ordinary group member is denied and must not trigger RCON.
	sender := &captureSender{}
	result, err := instance.handleRCON(context.Background(), newTestContext("/mc say hi", 100, 1001, false, cfg, nil, sender))
	if err != nil || result != sdk.Stop {
		t.Fatalf("ordinary member result=%v err=%v", result, err)
	}
	if len(calls) != 0 {
		t.Fatalf("ordinary member triggered %d RCON calls, want 0", len(calls))
	}
	if reply := sender.lastText(); !strings.Contains(reply, "无权限") || strings.Contains(reply, "rcon-secret-password") {
		t.Fatalf("ordinary member reply = %q", reply)
	}

	// Whitelisted user is allowed; command and password reach RCON safely.
	sender = &captureSender{}
	result, err = instance.handleRCON(context.Background(), newTestContext("/mc say secretword", 100, 2002, false, cfg, nil, sender))
	if err != nil || result != sdk.Stop {
		t.Fatalf("whitelisted user result=%v err=%v", result, err)
	}
	if len(calls) != 1 {
		t.Fatalf("whitelisted RCON calls = %d, want 1", len(calls))
	}
	if calls[0].addr != "127.0.0.1:25575" || calls[0].password != "rcon-secret-password" || calls[0].command != "say secretword" {
		t.Fatalf("whitelisted RCON call = %+v", calls[0])
	}
	reply := sender.lastText()
	if !strings.Contains(reply, "result for *** and ***") {
		t.Fatalf("masked RCON reply = %q", reply)
	}
	if strings.Contains(reply, "secretword") || strings.Contains(reply, "rcon-secret-password") {
		t.Fatalf("RCON reply leaked secret: %q", reply)
	}

	// Master passes without being in command_users.
	instanceEmpty, _ := newRegisteredPlugin(t, Options{
		ExecRCON: func(context.Context, string, string, string) (string, error) { return "", nil },
	})
	sender = &captureSender{}
	result, err = instanceEmpty.handleRCON(context.Background(), newTestContext("/mc list", 100, 9000, true, cfg, nil, sender))
	if err != nil || result != sdk.Stop {
		t.Fatalf("master empty response result=%v err=%v", result, err)
	}
	if reply := sender.lastText(); reply != "命令已执行（无返回输出）" {
		t.Fatalf("master empty response reply = %q", reply)
	}

	// RCON errors are masked before replying.
	instanceErr, _ := newRegisteredPlugin(t, Options{
		ExecRCON: func(context.Context, string, string, string) (string, error) {
			return "", errors.New("server rejected rcon-secret-password and secretword")
		},
	})
	sender = &captureSender{}
	result, err = instanceErr.handleRCON(context.Background(), newTestContext("/mc list", 100, 3003, false, cfg, nil, sender))
	if err != nil || result != sdk.Stop {
		t.Fatalf("RCON error result=%v err=%v", result, err)
	}
	reply = sender.lastText()
	if !strings.Contains(reply, "RCON 执行失败") || strings.Contains(reply, "rcon-secret-password") || strings.Contains(reply, "secretword") {
		t.Fatalf("RCON error reply leaked or malformed: %q", reply)
	}

	// Messages that must not be swallowed return sdk.Next without replying.
	cases := []struct {
		name    string
		text    string
		groupID int64
		userID  int64
		master  bool
		cfg     sdk.ConfigView
	}{
		{"non-bound group", "/mc say hi", 999, 2002, true, cfg},
		{"non-prefix", "hello world", 100, 2002, true, cfg},
		{"private message", "/mc say hi", 0, 9000, true, cfg},
		{"rcon disabled", "/mc say hi", 100, 9000, true, rconTestConfigView(t, true, false)},
		{"plugin disabled", "/mc say hi", 100, 9000, true, rconTestConfigView(t, false, true)},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			before := len(calls)
			sender := &captureSender{}
			result, err := instance.handleRCON(context.Background(), newTestContext(testCase.text, testCase.groupID, testCase.userID, testCase.master, testCase.cfg, nil, sender))
			if err != nil || result != sdk.Next {
				t.Fatalf("result=%v err=%v, want sdk.Next nil", result, err)
			}
			if sender.count() != 0 {
				t.Fatalf("reply count = %d, want 0", sender.count())
			}
			if len(calls) != before {
				t.Fatalf("RCON called %d extra times, want 0", len(calls)-before)
			}
		})
	}
}

func TestPingTimeoutUsesConfiguredDuration(t *testing.T) {
	var deadlineSeen bool
	instance, _ := newRegisteredPlugin(t, Options{
		Ping: func(ctx context.Context, _ string, _ bool) (StatusResult, error) {
			deadline, ok := ctx.Deadline()
			remaining := time.Until(deadline)
			deadlineSeen = ok && remaining >= 0 && remaining <= 600*time.Millisecond
			return sampleStatusResult(), nil
		},
	})
	cfg := newTestConfigView(t, map[string]any{"ping_timeout_ms": 500})
	sender := &captureSender{}
	result, err := instance.handlePing(context.Background(), newTestContext("#mcping play.example.com", 100, 1, false, cfg, nil, sender))
	if err != nil || result != sdk.Stop {
		t.Fatalf("handlePing result=%v err=%v", result, err)
	}
	if !deadlineSeen {
		t.Fatal("Ping did not receive a deadline derived from ping_timeout_ms")
	}
	if !strings.Contains(sender.lastText(), "play.example.com:25565") {
		t.Fatalf("fallback text = %q", sender.lastText())
	}
}
