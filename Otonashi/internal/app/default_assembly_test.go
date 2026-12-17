package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/genshinhistory"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/memes"
	miaoprofile "github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/rconsole"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/stats"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/webpage"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/xianxin"
)

// This file is the default-assembly regression slice. The M0 replay suite and
// its product seam (internal/contractreplay/product_test.go) exercise one
// DisableBuiltinPlugins + system path; the plugin e2e files cover their own
// areas one at a time (account material, custom literals, check-in state), and
// internal/app itself only had that seam. What this file adds is one ordinary
// assembly driven as a single app: a real YAML file through config.Load,
// app.New with the default product plugin set, a fake OneBot endpoint, a temp
// SQLite file, a controlled render service and a temp per-account material
// fixture — with a group-scoped settings layer crossing help and its handler.
//
// The five combinations this slice covers are exactly the ones that only exist
// when the real default set is wired together:
//
//   - a custom image literal that collides with the greeting must not double
//     reply (the reservation check reads the live registry of every plugin);
//   - per-account emoji material must not leak between accounts (default,
//     two overrides and one explicit empty account);
//   - the help menu and the handlers must agree on what is usable, both for a
//     per-group settings layer and for the account-scoped custom image entry;
//   - a repeat check-in must reuse the stored record (days do not grow);
//   - a failed render must degrade to the complete text reply.
//
// Completion is not inferred from a fixed sleep or from "the expected number
// just arrived". Every event is settled by the dispatcher itself: the test
// waits until the adapter has delivered exactly one more event, then blocks on
// Dispatcher.WaitContext, which only returns when every queued job and worker
// has finished. A later event cannot start before the previous handler chain
// (including every plugin that still receives the event after sdk.Stop) has
// completed, so the cumulative action list is final at every assertion point.

const defaultAssemblyToken = "default-assembly-offline-token"

// ---------------------------------------------------------------------------
// Fixtures: three material libraries and one real PNG for the fake renderer.
// ---------------------------------------------------------------------------

type defaultAssemblyFixtures struct {
	rootD, rootA, rootB string
	d, a, b             map[string][]byte
}

// newDefaultAssemblyFixtures builds one library per account. The same category
// names carry different bytes on purpose, so any cross-account leak is visible
// in the outbound send_msg payload instead of hiding behind a shared pointer.
func newDefaultAssemblyFixtures(t *testing.T) defaultAssemblyFixtures {
	t.Helper()
	rootD, libraryD := newAccountTestLibrary(t, color.RGBA{R: 30, G: 30, B: 30, A: 255}, map[string][]string{
		"猫图": {"d-cat.png"},
		"独有": {"d-only.png"},
	})
	rootA, libraryA := newAccountTestLibrary(t, color.RGBA{R: 210, G: 40, B: 40, A: 255}, map[string][]string{
		"猫图": {"a-cat.png"},
		"独有": {"a-only.png"},
	})
	rootB, libraryB := newAccountTestLibrary(t, color.RGBA{R: 40, G: 210, B: 40, A: 255}, map[string][]string{
		"猫图": {"b-cat.png"},
	})
	fixtures := defaultAssemblyFixtures{
		rootD: rootD, rootA: rootA, rootB: rootB,
		d: map[string][]byte{
			"猫图": providerImageBytes(t, libraryD, "猫图"),
			"独有": providerImageBytes(t, libraryD, "独有"),
		},
		a: map[string][]byte{
			"猫图": providerImageBytes(t, libraryA, "猫图"),
			"独有": providerImageBytes(t, libraryA, "独有"),
		},
		b: map[string][]byte{
			"猫图": providerImageBytes(t, libraryB, "猫图"),
		},
	}
	return fixtures
}

// assemblyRenderPNG is the single valid PNG the controlled render service
// returns. Every successful card reply must carry these exact bytes, which
// proves the render response reached the outbound segment unchanged.
func assemblyRenderPNG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 4, 3))
	picture.Set(0, 0, color.RGBA{R: 12, G: 34, B: 56, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatalf("encode render PNG: %v", err)
	}
	return buffer.Bytes()
}

func assemblyOversizeRenderPNG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 2048, 2048))
	var buffer bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.NoCompression}
	if err := encoder.Encode(&buffer, picture); err != nil {
		t.Fatalf("encode oversized render PNG: %v", err)
	}
	if buffer.Len() <= 8<<20 {
		t.Fatalf("oversized render fixture = %d bytes, want over 8 MiB", buffer.Len())
	}
	return buffer.Bytes()
}

// writeDefaultAssemblyConfig writes the one real YAML file this test loads. The
// document deliberately relies on config.Load for defaults (timeouts, queue
// size, log level) instead of handing a struct to app.New.
func writeDefaultAssemblyConfig(t *testing.T, harness *assemblyHarness, storagePath string, fixtures defaultAssemblyFixtures) string {
	t.Helper()
	quoted := func(value string) string {
		return fmt.Sprintf("%q", filepath.ToSlash(value))
	}
	var document strings.Builder
	document.WriteString("onebot:\n")
	fmt.Fprintf(&document, "  url: %s\n", quoted(harness.onebotURL()))
	fmt.Fprintf(&document, "  access_token: %q\n", defaultAssemblyToken)
	document.WriteString("  request_timeout: 10s\n")
	document.WriteString("render:\n")
	fmt.Fprintf(&document, "  url: %s\n", quoted(harness.renderURL()))
	document.WriteString("  timeout: 3s\n")
	document.WriteString("  max_retries: 0\n")
	document.WriteString("  retry_backoff: 10ms\n")
	document.WriteString("  max_concurrent: 2\n")
	document.WriteString("  fallback_text: \"图片暂时不可用\"\n")
	document.WriteString("log:\n  level: error\n")
	document.WriteString("debug:\n  enabled: false\n")
	document.WriteString("  reply: \"[Otonashi] M1 调试回复\"\n")
	document.WriteString("dispatch:\n  max_concurrent: 1\n  queue_size: 128\n")
	document.WriteString("storage:\n  backend: sqlite\n")
	fmt.Fprintf(&document, "  path: %s\n", quoted(storagePath))
	document.WriteString("plugins:\n")
	fmt.Fprintf(&document, "  emoji_library_root: %s\n", quoted(fixtures.rootD))
	document.WriteString("  emoji_library_roots:\n")
	fmt.Fprintf(&document, "    \"10\": %s\n", quoted(fixtures.rootA))
	fmt.Fprintf(&document, "    \"11\": %s\n", quoted(fixtures.rootB))
	document.WriteString("    \"12\": \"\"\n")
	document.WriteString("  settings:\n")
	document.WriteString("    logier.sign:\n")
	document.WriteString("      defaults:\n        enabled: true\n")
	document.WriteString("      groups:\n        \"700\":\n          enabled: false\n")
	document.WriteString("    logier.customapi:\n")
	document.WriteString("      defaults:\n        enabled: true\n        commands:\n")
	document.WriteString("          - command: \"#猫图\"\n            category: \"猫图\"\n")
	document.WriteString("          - command: \"#独有图\"\n            category: \"独有\"\n")
	// Owned by logier.hello's anchored alternation: the custom slice must stay
	// silent and the help menu must not advertise it.
	document.WriteString("          - command: \"早上好\"\n            category: \"猫图\"\n")

	directory := t.TempDir()
	path := filepath.Join(directory, "default-assembly.yaml")
	if err := os.WriteFile(path, []byte(document.String()), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

// ---------------------------------------------------------------------------
// Fake protocol end and controlled render service.
// ---------------------------------------------------------------------------

type assemblySegment struct {
	Type string         `json:"type"`
	Data map[string]any `json:"data"`
}

type assemblySendParams struct {
	MessageType string            `json:"message_type"`
	UserID      int64             `json:"user_id"`
	GroupID     int64             `json:"group_id"`
	Message     []assemblySegment `json:"message"`
}

type assemblyAction struct {
	Action string             `json:"action"`
	Echo   string             `json:"echo"`
	Params assemblySendParams `json:"params"`
}

type assemblyHarness struct {
	ctx       context.Context
	onebot    *httptest.Server
	render    *httptest.Server
	incoming  chan []byte
	connected chan struct{}
	finished  chan error

	authOK         atomic.Bool
	renderFail     atomic.Bool
	renderCalls    atomic.Int64
	renderFailures atomic.Int64
	messageID      atomic.Int64
	renderPayload  atomic.Value

	mu      sync.Mutex
	actions []assemblyAction
	renders []string
}

func newAssemblyHarness(t *testing.T, ctx context.Context, token string, renderPNG []byte) *assemblyHarness {
	t.Helper()
	h := &assemblyHarness{
		ctx: ctx, incoming: make(chan []byte, 8),
		connected: make(chan struct{}, 1), finished: make(chan error, 1),
	}
	h.renderPayload.Store(renderPNG)
	var writeMu sync.Mutex
	h.onebot = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		// The token is asserted, never logged: a mismatch makes the dial fail, so
		// a missing config value cannot silently pass this assembly.
		if request.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		conn, err := websocket.Accept(w, request, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		h.authOK.Store(true)
		select {
		case h.connected <- struct{}{}:
		default:
		}
		go func() {
			for {
				_, data, err := conn.Read(context.Background())
				if err != nil {
					return
				}
				var action assemblyAction
				if err := json.Unmarshal(data, &action); err != nil {
					return
				}
				h.mu.Lock()
				h.actions = append(h.actions, action)
				h.mu.Unlock()
				response, err := json.Marshal(map[string]any{
					"status": "ok", "retcode": 0, "echo": action.Echo,
					"data": map[string]any{"message_id": h.messageID.Add(1) + 7000},
				})
				if err != nil {
					return
				}
				writeMu.Lock()
				err = conn.Write(context.Background(), websocket.MessageText, response)
				writeMu.Unlock()
				if err != nil {
					return
				}
			}
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case data := <-h.incoming:
				writeMu.Lock()
				err := conn.Write(context.Background(), websocket.MessageText, data)
				writeMu.Unlock()
				if err != nil {
					return
				}
			}
		}
	}))
	h.render = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v1/render" || request.Method != http.MethodPost {
			http.NotFound(w, request)
			return
		}
		body, err := io.ReadAll(request.Body)
		if err != nil {
			http.Error(w, "read body", http.StatusBadRequest)
			return
		}
		var payload struct {
			HTML string `json:"html"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			http.Error(w, "decode body", http.StatusBadRequest)
			return
		}
		h.renderCalls.Add(1)
		h.mu.Lock()
		h.renders = append(h.renders, payload.HTML)
		h.mu.Unlock()
		if h.renderFail.Load() {
			h.renderFailures.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"code":"render_failed","message":"controlled failure"}}`))
			return
		}
		w.Header().Set("Content-Type", "image/png")
		data := h.renderPayload.Load().([]byte)
		_, _ = w.Write(data)
	}))
	t.Cleanup(func() {
		h.onebot.Close()
		h.render.Close()
	})
	return h
}

func (h *assemblyHarness) onebotURL() string {
	return "ws" + strings.TrimPrefix(h.onebot.URL, "http")
}

func (h *assemblyHarness) renderURL() string { return h.render.URL }

func (h *assemblyHarness) setRenderFailure(fail bool) { h.renderFail.Store(fail) }

func (h *assemblyHarness) setRenderPayload(data []byte) { h.renderPayload.Store(data) }

func (h *assemblyHarness) start(t *testing.T, application *App) {
	t.Helper()
	go func() { h.finished <- application.Run(h.ctx) }()
	select {
	case <-h.connected:
	case <-time.After(10 * time.Second):
		t.Fatal("fake OneBot never accepted the application")
	}
	if !h.authOK.Load() {
		t.Fatal("fake OneBot accepted a connection without the configured token")
	}
}

func (h *assemblyHarness) stop(t *testing.T, cancel context.CancelFunc) {
	t.Helper()
	cancel()
	select {
	case err := <-h.finished:
		if err != nil {
			t.Fatalf("application.Run() error = %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("application did not stop")
	}
}

func (h *assemblyHarness) send(t *testing.T, payload map[string]any) {
	t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("encode event: %v", err)
	}
	select {
	case h.incoming <- data:
	case <-h.ctx.Done():
		t.Fatal("test context ended while sending an event")
	}
}

// step sends one event and settles it with the dispatcher drain barrier, then
// asserts the cumulative outbound list. The barrier is the completion evidence:
// Dispatcher.WaitContext returns only after every queued job and worker has
// finished, so no later action can appear for this event after the assertion.
func (h *assemblyHarness) step(t *testing.T, application *App, payload map[string]any, want []expectedSend) {
	t.Helper()
	before := application.dispatcher.DeliveredCount()
	h.send(t, payload)
	deadline := time.Now().Add(20 * time.Second)
	for application.dispatcher.DeliveredCount() == before {
		if time.Now().After(deadline) {
			t.Fatal("the event was never accepted by the dispatcher")
		}
		time.Sleep(2 * time.Millisecond)
	}
	waitCtx, waitCancel := context.WithTimeout(h.ctx, 30*time.Second)
	defer waitCancel()
	if err := application.dispatcher.WaitContext(waitCtx); err != nil {
		t.Fatalf("dispatcher did not drain: %v", err)
	}
	got := h.sent()
	if diffs := diffSends(got, want); len(diffs) != 0 {
		t.Fatalf("outbound actions diverged after the event:\n  %s", strings.Join(diffs, "\n  "))
	}
}

func (h *assemblyHarness) sent() []recordedSend {
	h.mu.Lock()
	defer h.mu.Unlock()
	recorded := make([]recordedSend, 0, len(h.actions))
	for _, action := range h.actions {
		recorded = append(recorded, recordedSend{
			Action:      action.Action,
			MessageType: action.Params.MessageType,
			UserID:      action.Params.UserID,
			GroupID:     action.Params.GroupID,
			Segments:    action.Params.Message,
		})
	}
	return recorded
}

func (h *assemblyHarness) renderBodies() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	bodies := make([]string, len(h.renders))
	copy(bodies, h.renders)
	return bodies
}

// signFavorFromHTML reads the profile-meta favor capsule the sign card binds,
// so the assembly regression can compare the first and repeat cards without
// relying on the removed status/day text fields.
func signFavorFromHTML(html string) string {
	const marker = `<span class="pill pill--accent">好感度 `
	start := strings.Index(html, marker)
	if start < 0 {
		return ""
	}
	rest := html[start+len(marker):]
	end := strings.Index(rest, `</span>`)
	if end < 0 {
		return ""
	}
	return rest[:end]
}

// signLineFromHTML reads the header gain line after html/template unescapes
// operators such as + into character references in the raw document.
func signLineFromHTML(document string) string {
	const marker = `<div class="sign-line">`
	start := strings.Index(document, marker)
	if start < 0 {
		return ""
	}
	rest := document[start+len(marker):]
	end := strings.Index(rest, `</div>`)
	if end < 0 {
		return ""
	}
	return html.UnescapeString(rest[:end])
}

func assemblyGroupEvent(selfID, groupID, userID int64, text string) map[string]any {
	return map[string]any{
		"post_type": "message", "message_type": "group", "self_id": selfID,
		"user_id": userID, "group_id": groupID, "message_id": 1200 + userID,
		"message": []map[string]any{{"type": "text", "data": map[string]any{"text": text}}},
		"sender":  map[string]any{"user_id": userID, "nickname": "联调群友", "card": "联调名片"},
	}
}

// ---------------------------------------------------------------------------
// Semantic outbound comparison. It is a pure function so the negative test can
// prove that an extra reply, a wrong target and a wrong expectation each fail.
// ---------------------------------------------------------------------------

type recordedSend struct {
	Action      string
	MessageType string
	UserID      int64
	GroupID     int64
	Segments    []assemblySegment
}

type expectedSend struct {
	MessageType string
	UserID      int64
	GroupID     int64
	// AtUser is the expected At segment target; zero means the reply must not
	// start with an At segment.
	AtUser int64
	// Exactly one content segment follows the optional At.
	Text         string
	TextAny      bool
	TextContains []string
	TextForbid   []string
	Image        []byte
}

func expectedGroupText(groupID, userID int64, text string) expectedSend {
	// OneBot group send_msg omits user_id; the At segment is what targets the
	// member, so the target check stays on group_id plus the At user.
	return expectedSend{MessageType: "group", GroupID: groupID, AtUser: userID, Text: text}
}

func expectedGroupAnyText(groupID, userID int64, forbid ...string) expectedSend {
	return expectedSend{
		MessageType: "group", GroupID: groupID, AtUser: userID,
		TextAny: true, TextForbid: append([]string{"http://", "https://"}, forbid...),
	}
}

func expectedGroupTextWith(groupID, userID int64, contains, forbid []string) expectedSend {
	return expectedSend{
		MessageType: "group", GroupID: groupID, AtUser: userID,
		TextContains: contains, TextForbid: forbid,
	}
}

func expectedGroupImage(groupID, userID int64, data []byte) expectedSend {
	return expectedSend{MessageType: "group", GroupID: groupID, AtUser: userID, Image: data}
}

// logier.customapi deliberately replies with the bare image/text segment, so
// its commands carry no At even in a group. The target check is still exact.
func expectedGroupBareText(groupID int64, text string) expectedSend {
	return expectedSend{MessageType: "group", GroupID: groupID, Text: text}
}

func expectedGroupBareImage(groupID int64, data []byte) expectedSend {
	return expectedSend{MessageType: "group", GroupID: groupID, Image: data}
}

func expectedGroupBareTextWith(groupID int64, contains, forbid []string) expectedSend {
	return expectedSend{MessageType: "group", GroupID: groupID, TextContains: contains, TextForbid: forbid}
}

func diffSends(got []recordedSend, want []expectedSend) []string {
	var diffs []string
	if len(got) > len(want) {
		for index := len(want); index < len(got); index++ {
			diffs = append(diffs, fmt.Sprintf("unexpected extra action #%d: %s", index+1, describeRecorded(got[index])))
		}
	}
	if len(got) < len(want) {
		for index := len(got); index < len(want); index++ {
			diffs = append(diffs, fmt.Sprintf("missing action #%d: expected %s", index+1, describeExpected(want[index])))
		}
	}
	for index := 0; index < len(got) && index < len(want); index++ {
		diffs = append(diffs, diffSend(index, got[index], want[index])...)
	}
	return diffs
}

func diffSend(index int, got recordedSend, want expectedSend) []string {
	prefix := fmt.Sprintf("action #%d", index+1)
	var diffs []string
	if got.Action != "send_msg" {
		diffs = append(diffs, fmt.Sprintf("%s: action %q, want send_msg", prefix, got.Action))
	}
	if got.MessageType != want.MessageType {
		diffs = append(diffs, fmt.Sprintf("%s: message_type %q, want %q", prefix, got.MessageType, want.MessageType))
	}
	if got.GroupID != want.GroupID || got.UserID != want.UserID {
		diffs = append(diffs, fmt.Sprintf("%s: target group=%d user=%d, want group=%d user=%d",
			prefix, got.GroupID, got.UserID, want.GroupID, want.UserID))
	}

	wantSegments := 1
	if want.AtUser > 0 {
		wantSegments = 2
	}
	if len(got.Segments) != wantSegments {
		return append(diffs, fmt.Sprintf("%s: segment count = %d, want %d (%s)",
			prefix, len(got.Segments), wantSegments, describeSegments(got.Segments)))
	}
	if want.AtUser > 0 {
		at := got.Segments[0]
		qq, _ := at.Data["qq"].(string)
		if at.Type != "at" || qq != fmt.Sprintf("%d", want.AtUser) {
			diffs = append(diffs, fmt.Sprintf("%s: first segment = %+v, want at %d", prefix, at, want.AtUser))
		}
	}

	content := got.Segments[len(got.Segments)-1]
	if want.Image != nil {
		if content.Type != "image" {
			return append(diffs, fmt.Sprintf("%s: content type = %q, want image", prefix, content.Type))
		}
		file, _ := content.Data["file"].(string)
		payload, ok := strings.CutPrefix(file, "base64://")
		if !ok {
			return append(diffs, fmt.Sprintf("%s: image file is not inline base64", prefix))
		}
		data, err := base64.StdEncoding.DecodeString(payload)
		if err != nil {
			return append(diffs, fmt.Sprintf("%s: decode image: %v", prefix, err))
		}
		if !bytes.Equal(data, want.Image) {
			diffs = append(diffs, fmt.Sprintf("%s: image bytes = %d, want %d (another library or render response)",
				prefix, len(data), len(want.Image)))
		}
		return diffs
	}

	if content.Type != "text" {
		return append(diffs, fmt.Sprintf("%s: content type = %q, want text", prefix, content.Type))
	}
	text, _ := content.Data["text"].(string)
	switch {
	case want.TextAny:
		if strings.TrimSpace(text) == "" {
			diffs = append(diffs, fmt.Sprintf("%s: text is empty", prefix))
		}
	case want.Text != "":
		if text != want.Text {
			diffs = append(diffs, fmt.Sprintf("%s: text = %q, want %q", prefix, truncateText(text), truncateText(want.Text)))
		}
	}
	for _, fragment := range want.TextContains {
		if !strings.Contains(text, fragment) {
			diffs = append(diffs, fmt.Sprintf("%s: text misses %q", prefix, fragment))
		}
	}
	for _, fragment := range want.TextForbid {
		if strings.Contains(text, fragment) {
			diffs = append(diffs, fmt.Sprintf("%s: text carries forbidden %q", prefix, fragment))
		}
	}
	return diffs
}

func describeRecorded(send recordedSend) string {
	return fmt.Sprintf("action=%q type=%q group=%d user=%d segments=%s",
		send.Action, send.MessageType, send.GroupID, send.UserID, describeSegments(send.Segments))
}

func describeExpected(send expectedSend) string {
	kind := "text"
	if send.Image != nil {
		kind = fmt.Sprintf("image(%d bytes)", len(send.Image))
	}
	return fmt.Sprintf("type=%q group=%d user=%d at=%d %s text=%q",
		send.MessageType, send.GroupID, send.UserID, send.AtUser, kind, truncateText(send.Text))
}

func describeSegments(segments []assemblySegment) string {
	var builder strings.Builder
	builder.WriteString("[")
	for index, segment := range segments {
		if index > 0 {
			builder.WriteString(" ")
		}
		builder.WriteString(segment.Type)
		if text, ok := segment.Data["text"].(string); ok {
			fmt.Fprintf(&builder, "(%q)", truncateText(text))
		}
	}
	builder.WriteString("]")
	return builder.String()
}

func truncateText(text string) string {
	runes := []rune(text)
	if len(runes) <= 48 {
		return text
	}
	return string(runes[:48]) + "…"
}

// ---------------------------------------------------------------------------
// The regression itself.
// ---------------------------------------------------------------------------

func TestDefaultProductAssemblyRegression(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	defer cancel()

	fixtures := newDefaultAssemblyFixtures(t)
	renderPNG := assemblyRenderPNG(t)
	harness := newAssemblyHarness(t, ctx, defaultAssemblyToken, renderPNG)

	configPath := writeDefaultAssemblyConfig(t, harness, filepath.Join(sqliteTempDir(t), "default-assembly.sqlite"), fixtures)
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("config.Load() error = %v", err)
	}
	withOfflineMemesEnabled(t, &cfg)
	if cfg.OneBot.URL != harness.onebotURL() {
		t.Fatalf("config.Load did not carry the fake OneBot URL: %q", cfg.OneBot.URL)
	}
	if cfg.Debug.Enabled {
		t.Fatal("the YAML asked for debug.enabled=false but config.Load enabled the catch-all")
	}
	if len(cfg.Plugins.EmojiLibraryRoots) != 3 {
		t.Fatalf("config.Load carried %d account roots, want 3", len(cfg.Plugins.EmojiLibraryRoots))
	}

	// Default options: this is the ordinary assembly, not the bench seam.
	application, err := New(cfg)
	if err != nil {
		t.Fatalf("New(config) error = %v", err)
	}
	t.Cleanup(func() { _ = application.Close() })
	harness.start(t, application)

	// 1. The default product set is registered and running, and the disabled
	// debug catch-all is absent.
	wantIDs := []string{
		"builtin.system", "deer.core", rconsole.PluginID, xianxin.PluginID,
		logier.CPMakerPluginID, logier.CustomAPIPluginID, logier.EmojiHubPluginID,
		logier.ExitPluginID, logier.HelloPluginID, logier.HelpPluginID,
		logier.FortunePluginID, logier.MarryPluginID, logier.PluginID, // poke exports the unqualified id
		logier.SignPluginID, logier.SuanGuaPluginID, logier.TarotPluginID,
		logier.WelcomePluginID,
		memes.PluginID,
		miaoprofile.PluginID,
		webpage.PluginID, webpage.GitHubPluginID, webpage.AutoPluginID,
		stats.PluginID,
		genshinhistory.PluginID,
	}
	sort.Strings(wantIDs)
	if got := application.plugins.RunningPluginIDs(); !equalStrings(got, wantIDs) {
		t.Fatalf("default running plugins = %v, want %v", got, wantIDs)
	}

	var want []expectedSend

	// 2. Greeting vs custom image command collision. logier.hello owns "早上好";
	// the configured custom literal with the same text must stay silent, so the
	// event produces exactly one At+text reply.
	want = append(want, expectedGroupAnyText(600, 20, "[Otonashi] M1 调试回复"))
	harness.step(t, application, assemblyGroupEvent(10, 600, 20, "早上好"), want)

	// 3. Per-account material isolation through the ordinary assembly: the same
	// literal and the same group on four bot accounts. Two overrides, one
	// explicit empty and one unmapped account falling back to the default root.
	want = append(want, expectedGroupBareImage(600, fixtures.a["猫图"]))
	harness.step(t, application, assemblyGroupEvent(10, 600, 20, "#猫图"), want)

	want = append(want, expectedGroupBareImage(600, fixtures.b["猫图"]))
	harness.step(t, application, assemblyGroupEvent(11, 600, 21, "#猫图"), want)

	want = append(want, expectedGroupBareText(600, "当前账号没有可用的图片指令素材。"))
	harness.step(t, application, assemblyGroupEvent(12, 600, 22, "#猫图"), want)

	want = append(want, expectedGroupBareImage(600, fixtures.d["猫图"]))
	harness.step(t, application, assemblyGroupEvent(13, 600, 23, "#猫图"), want)

	// 4. The bounded directory lists exactly the commands the handler would
	// accept: the reserved greeting literal is filtered out here as well.
	want = append(want, expectedGroupBareTextWith(600,
		[]string{"【图片指令】", "· #猫图", "· #独有图", "共 2 条"},
		[]string{"早上好"}))
	harness.step(t, application, assemblyGroupEvent(10, 600, 24, "#图片指令"), want)

	// The explicit-empty account has no material and one reserved literal, so
	// the directory reports both blocking reasons and advertises nothing.
	want = append(want, expectedGroupBareText(600,
		"已配置的图片指令暂不可用：部分与现有消息命令重名，部分素材分类没有可用图片。"))
	harness.step(t, application, assemblyGroupEvent(12, 600, 25, "#图片指令"), want)

	// 5. Help vs actual availability, first axis: the per-group settings layer.
	// The render service is forced to fail, so the delivered artifact is one
	// complete text menu (the same catalog the card would have drawn). For group
	// 600 the check-in is enabled, so both the sign entry and the custom entry
	// must appear.
	harness.setRenderFailure(true)
	want = append(want, expectedGroupTextWith(600, 26,
		[]string{"· #签到 / #打卡", "· #图片指令", "表情素材仅来自本地图库只读快照"},
		[]string{"当前账号没有可用表情素材"}))
	harness.step(t, application, assemblyGroupEvent(10, 600, 26, "#鸢尾花帮助"), want)

	// The explicit-empty account still sees the check-in, but the custom entry
	// must be hidden because no configured command is usable there.
	want = append(want, expectedGroupTextWith(600, 27,
		[]string{"· #签到 / #打卡", "当前账号没有可用表情素材"},
		[]string{"· #图片指令", "表情素材仅来自本地图库只读快照"}))
	harness.step(t, application, assemblyGroupEvent(12, 600, 27, "#鸢尾花帮助"), want)

	// Group 700 disables logier.sign for this group. The menu must hide the
	// entry, and the handler below must actually stay silent in that group.
	want = append(want, expectedGroupTextWith(700, 28,
		[]string{"· #图片指令"},
		[]string{"· #签到 / #打卡"}))
	harness.step(t, application, assemblyGroupEvent(10, 700, 28, "#鸢尾花帮助"), want)

	// No new action is expected here: the cumulative list stays unchanged, and
	// the drain barrier proves the disabled handler really finished without a
	// reply instead of the test simply not looking yet.
	harness.step(t, application, assemblyGroupEvent(10, 700, 29, "#签到"), want)

	// 6. Storage reuse. The controlled render service is restored, so the first
	// check-in is an image card. The render request HTML names the fresh state.
	harness.setRenderFailure(false)
	want = append(want, expectedGroupImage(600, 30, renderPNG))
	harness.step(t, application, assemblyGroupEvent(10, 600, 30, "#签到"), want)

	renders := harness.renderBodies()
	if len(renders) != 4 {
		t.Fatalf("render requests before the repeat check-in = %d, want 4", len(renders))
	}
	firstFavor := signFavorFromHTML(renders[3])
	firstLine := signLineFromHTML(renders[3])
	if firstFavor == "" || firstLine != "好感度+"+firstFavor {
		t.Fatalf("first check-in render request does not carry the fresh state: favor=%q line=%q", firstFavor, firstLine)
	}

	// The repeat check-in reuses the stored record: same day, no second gain.
	want = append(want, expectedGroupImage(600, 30, renderPNG))
	harness.step(t, application, assemblyGroupEvent(10, 600, 30, "#签到"), want)
	renders = harness.renderBodies()
	if len(renders) != 5 {
		t.Fatalf("render requests after the repeat check-in = %d, want 5", len(renders))
	}
	repeatFavor := signFavorFromHTML(renders[4])
	repeatLine := signLineFromHTML(renders[4])
	if repeatFavor != firstFavor || repeatLine != "今日已签到，今日已获得 +"+firstFavor+" 好感" {
		t.Fatalf("repeat check-in render request does not reuse the stored record: first favor=%q repeat favor=%q line=%q", firstFavor, repeatFavor, repeatLine)
	}

	// 7. Render failure degrades to the complete text reply instead of losing
	// the check-in or sending a partial image.
	harness.setRenderFailure(true)
	want = append(want, expectedGroupTextWith(600, 30,
		[]string{"【每日签到】", "今日已签到", "累计天数：1 天", "图片暂时不可用：渲染服务暂不可用，请稍后重试。"},
		[]string{"base64://"}))
	harness.step(t, application, assemblyGroupEvent(10, 600, 30, "#签到"), want)
	renders = harness.renderBodies()
	if len(renders) != 6 {
		t.Fatalf("render requests after the failed check-in = %d, want 6", len(renders))
	}

	// 8. The disabled debug catch-all stays silent for ordinary chat. Without
	// this step a regression that turns the catch-all on would only surface as
	// the extra-action diff, but the explicit silent step makes the intent local.
	harness.step(t, application, assemblyGroupEvent(10, 600, 31, "今天状态不错"), want)

	// A valid image above the SDK limit produces the help plugin's complete
	// text menu rather than an image or a truncated menu.
	harness.setRenderFailure(false)
	harness.setRenderPayload(assemblyOversizeRenderPNG(t))
	want = append(want, expectedGroupTextWith(600, 33,
		[]string{"【鸢尾花帮助】", "#今日运势", "#签到 / #打卡", "#塔罗牌 / #塔罗", "返回 #音无帮助", "进退群通知仅纯文本", "渲染提示：渲染图片超过 8 MiB"},
		[]string{"base64://", "· 成员退群 ——", "· 鹿榜 / 戒鹿榜 ——"}))
	harness.step(t, application, assemblyGroupEvent(10, 600, 33, "#logier帮助"), want)

	// The scoped logier help card reaches OneBot as one image: its twelve rows
	// fit one page, and the deer/notice directories do not add another render.
	harness.setRenderPayload(renderPNG)
	want = append(want, expectedGroupImage(600, 34, renderPNG))
	harness.step(t, application, assemblyGroupEvent(10, 600, 34, "#logier帮助"), want)

	if calls, failures := harness.renderCalls.Load(), harness.renderFailures.Load(); calls != 8 || failures != 4 {
		t.Fatalf("render attempts = %d (failures %d), want 8 attempts and 4 service failures", calls, failures)
	}

	harness.stop(t, cancel)
	if err := application.Close(); err != nil {
		t.Fatalf("application.Close() error = %v", err)
	}
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

// TestDefaultAssemblyVerifierRejectsMutations proves the comparison above is not
// vacuously true. The three failure classes the task asks about — an extra
// reply, a wrong target and a wrong expectation — must each produce a diff.
func TestDefaultAssemblyVerifierRejectsMutations(t *testing.T) {
	valid := []recordedSend{{
		Action: "send_msg", MessageType: "group", GroupID: 600, UserID: 20,
		Segments: []assemblySegment{
			{Type: "at", Data: map[string]any{"qq": "20"}},
			{Type: "text", Data: map[string]any{"text": "早上好呀，今天也要好好吃饭。"}},
		},
	}}
	want := []expectedSend{{
		MessageType: "group", GroupID: 600, UserID: 20, AtUser: 20,
		Text: "早上好呀，今天也要好好吃饭。",
	}}
	if diffs := diffSends(valid, want); len(diffs) != 0 {
		t.Fatalf("the matching observation was rejected: %v", diffs)
	}

	t.Run("extra reply", func(t *testing.T) {
		duplicated := append(cloneSends(valid), valid[0])
		diffs := diffSends(duplicated, want)
		if len(diffs) == 0 || !strings.Contains(strings.Join(diffs, "\n"), "unexpected extra action #2") {
			t.Fatalf("an extra reply was not reported: %v", diffs)
		}
	})

	t.Run("wrong target", func(t *testing.T) {
		got := cloneSends(valid)
		got[0].GroupID = 601
		diffs := diffSends(got, want)
		if len(diffs) == 0 || !strings.Contains(strings.Join(diffs, "\n"), "target group=601") {
			t.Fatalf("a wrong target was not reported: %v", diffs)
		}
	})

	t.Run("wrong expectation", func(t *testing.T) {
		got := cloneSends(valid)
		muated := append([]expectedSend(nil), want...)
		muated[0].Text = "早安"
		diffs := diffSends(got, muated)
		if len(diffs) == 0 || !strings.Contains(strings.Join(diffs, "\n"), "text =") {
			t.Fatalf("a wrong expectation was not reported: %v", diffs)
		}
	})
}

func cloneSends(source []recordedSend) []recordedSend {
	cloned := make([]recordedSend, len(source))
	copy(cloned, source)
	return cloned
}
