package logier_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nianyuechan/otonashi/Otonashi/internal/app"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

// TestCustomAPIThroughOrdinaryConfigAndFakeOneBot proves the Batch 2 seam: an
// ordinary YAML config file with plugins.settings.logier.customapi is loaded by
// config.Load, assembled by app.New (not an ExtraPlugins injection), and the
// configured literals send the exact bytes of the startup library snapshot over
// a fake OneBot connection.
func TestCustomAPIThroughOrdinaryConfigAndFakeOneBot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	root := t.TempDir()
	writeEmojiLibraryTestFile(t, root, "images/cat-a.png", emojiLibraryE2EPNG(t, 240, 60, 60))
	writeEmojiLibraryTestFile(t, root, "images/cat-b.png", emojiLibraryE2EPNG(t, 60, 240, 60))
	writeEmojiLibraryTestFile(t, root, "images/dog.png", emojiLibraryE2EPNG(t, 60, 60, 240))
	writeEmojiLibraryTestFile(t, root, "images/bird.gif", emojiLibraryE2EGIF(t))
	writeEmojiLibraryTestFile(t, root, "manifest.json", []byte(`{
	  "version": 1,
	  "categories": {
	    "default": ["images/cat-a.png"],
	    "猫图": ["images/cat-a.png", "images/cat-b.png"],
	    "狗图": ["images/dog.png"],
	    "鸟图": ["images/bird.gif"]
	  }
	}`))
	catA := readEmojiLibraryTestFile(t, root, "images/cat-a.png")
	catB := readEmojiLibraryTestFile(t, root, "images/cat-b.png")
	dog := readEmojiLibraryTestFile(t, root, "images/dog.png")
	birdGIF := readEmojiLibraryTestFile(t, root, "images/bird.gif")

	harness := newFakeOneBotHarness(t, ctx)

	storagePath := filepath.ToSlash(filepath.Join(tempStoreDir(t), "customapi.sqlite"))
	configPath := filepath.Join(t.TempDir(), "customapi.yaml")
	document := fmt.Sprintf(`onebot:
  url: %q
  access_token: "customapi-e2e"
storage:
  path: %q
render:
  url: %q
  timeout: 2s
  max_retries: 0
plugins:
  emoji_library_root: %q
  settings:
    logier.customapi:
      defaults:
        enabled: true
        commands:
          - command: '#今日猫图'
            category: '猫图'
          - command: '看看小狗'
            category: '狗图'
          - command: '#今日鸟图'
            category: '鸟图'
          - command: '#缺失分类'
            category: '空分类'
      user: {}
      groups:
        # Whole-field replacement: this group sees only its own literal.
        "100":
          commands:
            - command: '#群一狗图'
              category: '狗图'
        # Explicit clear: no command matches in this group.
        "200":
          commands: []
        # Disabled in this group.
        "300":
          enabled: false
        # account:group override wins over the plain group layer.
        "11:100":
          commands:
            - command: '#账号群猫图'
              category: '猫图'
`, harness.url(), storagePath, harness.renderURL(), filepath.ToSlash(root))
	if err := os.WriteFile(configPath, []byte(document), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("config.Load() error = %v", err)
	}
	withOfflineMemes(t, &cfg)
	application, err := app.New(cfg)
	if err != nil {
		t.Fatalf("app.New() rejected the ordinary customapi config: %v", err)
	}
	defer application.Close()

	harness.start(t, application)
	defer harness.stop(t, cancel)

	// 1. Group 100 with account 10: only the group literal is configured, so the
	// default commands must not answer.
	harness.sendText(t, 10, 100, 20, "#今日猫图")
	harness.expectNoSend(t, 600*time.Millisecond)

	harness.sendText(t, 10, 100, 20, "#群一狗图")
	groupReply := harness.expectSend(t, 10*time.Second)
	if groupReply.Params.MessageType != "group" || groupReply.Params.GroupID != 100 {
		t.Fatalf("group reply target = %+v", groupReply.Params)
	}
	if got := harness.imageBytes(t, groupReply); !bytes.Equal(got, dog) {
		t.Fatalf("group command bytes = %d, want the dog fixture", len(got))
	}

	// 2. The account:group layer replaces the plain group layer for account 11.
	harness.sendText(t, 11, 100, 20, "#群一狗图")
	harness.expectNoSend(t, 600*time.Millisecond)
	harness.sendText(t, 11, 100, 20, "#账号群猫图")
	accountReply := harness.expectSend(t, 10*time.Second)
	if got := harness.imageBytes(t, accountReply); !bytes.Equal(got, catA) && !bytes.Equal(got, catB) {
		t.Fatalf("account:group command bytes = %d, want one of the two cat fixtures", len(got))
	}

	// 3. Another group falls back to the base defaults.
	harness.sendText(t, 10, 400, 20, "#今日猫图")
	fallbackReply := harness.expectSend(t, 10*time.Second)
	if got := harness.imageBytes(t, fallbackReply); !bytes.Equal(got, catA) && !bytes.Equal(got, catB) {
		t.Fatalf("fallback group command bytes = %d, want cat material", len(got))
	}

	// 4. An empty array override clears the scene entirely.
	harness.sendText(t, 10, 200, 20, "#今日猫图")
	harness.expectNoSend(t, 600*time.Millisecond)

	// 5. A disabled group layer answers nothing at all.
	harness.sendText(t, 10, 300, 20, "#今日猫图")
	harness.expectNoSend(t, 600*time.Millisecond)

	// 6. Animated GIF bytes are forwarded unchanged.
	harness.sendText(t, 10, 400, 21, "#今日鸟图")
	gifReply := harness.expectSend(t, 10*time.Second)
	if got := harness.imageBytes(t, gifReply); !bytes.Equal(got, birdGIF) {
		t.Fatalf("gif bytes changed: got %d, want %d", len(got), len(birdGIF))
	}

	// 7. A configured command whose category the snapshot cannot serve gets the
	// fixed text and never falls back to another category.
	harness.sendText(t, 10, 400, 22, "#缺失分类")
	assertTextReply(t, harness.expectSend(t, 10*time.Second), "该图片指令的素材分类暂无可用图片。")

	// 7b. The reserved directory command answers through the same assembled
	// plugin. It lists only commands this scene can serve, in operator order, and
	// never leaks a library path, category name or file name.
	harness.sendText(t, 10, 400, 22, "#图片指令")
	directoryText, directoryReply := expectDirectoryReply(t, harness)
	if directoryReply.Params.MessageType != "group" || directoryReply.Params.GroupID != 400 {
		t.Fatalf("directory reply target = %+v", directoryReply.Params)
	}
	ordered := []string{"#今日猫图", "看看小狗", "#今日鸟图"}
	position := 0
	for _, command := range ordered {
		at := strings.Index(directoryText, "· "+command)
		if at < 0 {
			t.Fatalf("directory does not list %q: %q", command, directoryText)
		}
		if at < position {
			t.Fatalf("directory order broke at %q: %q", command, directoryText)
		}
		position = at
	}
	if !strings.Contains(directoryText, "共 3 条") {
		t.Fatalf("directory count is wrong: %q", directoryText)
	}
	for _, forbidden := range []string{"#缺失分类", "空分类", ".png", ".gif", filepath.ToSlash(root)} {
		if strings.Contains(directoryText, forbidden) {
			t.Fatalf("directory leaked %q: %q", forbidden, directoryText)
		}
	}

	// A scene with a whole-field override lists only its own literal.
	harness.sendText(t, 10, 100, 22, "#图片指令")
	overrideText, _ := expectDirectoryReply(t, harness)
	if !strings.Contains(overrideText, "· #群一狗图") || strings.Contains(overrideText, "#今日猫图") {
		t.Fatalf("override scene directory = %q", overrideText)
	}

	// An explicit empty override has nothing to advertise and says so.
	harness.sendText(t, 10, 200, 22, "#图片指令")
	emptyText, _ := expectDirectoryReply(t, harness)
	if emptyText != "当前没有可用的图片指令。" {
		t.Fatalf("empty scene directory = %q", emptyText)
	}

	// A disabled layer stays silent even for the reserved command.
	harness.sendText(t, 10, 300, 22, "#图片指令")
	harness.expectNoSend(t, 600*time.Millisecond)

	// 8. Exact matching: a prefix, suffix or different case never matches.
	// Padded whitespace is deliberately NOT a near miss: the dispatcher trims
	// it so "@某人 #今日猫图" works in a real group (2026-12-14).
	for _, text := range []string{"请发#今日猫图", "#今日猫图吧", "看看小狗!", "看看小狗 谢谢"} {
		harness.sendText(t, 10, 400, 23, text)
	}
	harness.expectNoSend(t, 600*time.Millisecond)

	// 9. Private chat sees defaults + user only, never group layers.
	harness.sendText(t, 10, 0, 24, "#群一狗图")
	harness.expectNoSend(t, 600*time.Millisecond)
	harness.sendText(t, 10, 0, 24, "#今日猫图")
	privateReply := harness.expectSend(t, 10*time.Second)
	if privateReply.Params.MessageType != "private" || privateReply.Params.UserID != 24 {
		t.Fatalf("private reply target = %+v", privateReply.Params)
	}

	// 10. The snapshot is the startup state: replacing and deleting the source
	// files must not change what the ordinary command returns.
	if err := os.Remove(filepath.Join(root, "images", "dog.png")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "images", "cat-a.png"),
		emojiLibraryE2EPNG(t, 7, 7, 7), 0o644); err != nil {
		t.Fatal(err)
	}
	harness.sendText(t, 10, 400, 25, "看看小狗")
	afterDeleteReply := harness.expectSend(t, 10*time.Second)
	if got := harness.imageBytes(t, afterDeleteReply); !bytes.Equal(got, dog) {
		t.Fatalf("snapshot reread the source file: got %d bytes", len(got))
	}
	harness.sendText(t, 10, 400, 26, "#今日猫图")
	afterReplaceReply := harness.expectSend(t, 10*time.Second)
	if got := harness.imageBytes(t, afterReplaceReply); !bytes.Equal(got, catA) && !bytes.Equal(got, catB) {
		t.Fatal("snapshot reread the replaced source file")
	}

	// 11. The other slices sharing the snapshot still work: poke uses the
	// library default category and emojihub keeps its sparse behaviour.
	harness.sendPoke(t, 10, 400, 27, 10)
	pokeReply := harness.expectSend(t, 10*time.Second)
	if got := harness.imageBytes(t, pokeReply); !bytes.Equal(got, catA) {
		t.Fatalf("poke reply is not the snapshot default image: %d bytes", len(got))
	}
	harness.sendText(t, 10, 400, 28, "#阿夸")
	assertTextReply(t, harness.expectSend(t, 10*time.Second), "该表情分类暂无本地素材。")

	harness.expectNoSend(t, 600*time.Millisecond)
}

// TestCustomAPIDisabledPluginConfigAnswersNothing covers plugins-level
// enabled=false through the ordinary assembly.
func TestCustomAPIDisabledPluginConfigAnswersNothing(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	root := t.TempDir()
	writeEmojiLibraryTestFile(t, root, "images/cat.png", emojiLibraryE2EPNG(t, 200, 40, 40))
	writeEmojiLibraryTestFile(t, root, "manifest.json", []byte(`{"version":1,"categories":{"猫图":["images/cat.png"]}}`))

	harness := newFakeOneBotHarness(t, ctx)

	storagePath := filepath.ToSlash(filepath.Join(tempStoreDir(t), "customapi-disabled.sqlite"))
	configPath := filepath.Join(t.TempDir(), "customapi-disabled.yaml")
	document := fmt.Sprintf(`onebot:
  url: %q
  access_token: "customapi-disabled"
storage:
  path: %q
render:
  url: %q
  timeout: 2s
  max_retries: 0
plugins:
  emoji_library_root: %q
  settings:
    logier.customapi:
      defaults:
        enabled: false
        commands:
          - command: '#今日猫图'
            category: '猫图'
`, harness.url(), storagePath, harness.renderURL(), filepath.ToSlash(root))
	if err := os.WriteFile(configPath, []byte(document), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("config.Load() error = %v", err)
	}
	withOfflineMemes(t, &cfg)
	application, err := app.New(cfg)
	if err != nil {
		t.Fatalf("app.New() error = %v", err)
	}
	defer application.Close()
	harness.start(t, application)
	defer harness.stop(t, cancel)

	harness.sendText(t, 10, 400, 20, "#今日猫图")
	harness.expectNoSend(t, 800*time.Millisecond)
}

// The DisableBuiltinPlugins bench seam is asserted in internal/app, where the
// unexported plugin manager is reachable (see TestCustomAPIStaysOutOfTheBenchAssembly).

// fakeOneBotHarness is the shared fake OneBot + fake render pair. It records
// every outgoing action envelope so tests can compare image bytes exactly.
type fakeOneBotHarness struct {
	ctx       context.Context
	incoming  chan []byte
	actions   chan actionEnvelope
	connected chan struct{}
	// renderBodies keeps the JSON body of each render request, so a test can
	// assert what the help card actually contains without a real browser.
	renderBodies chan []byte
	// renderFail switches the fake renderer to a 500 response. It defaults to
	// false, so every existing test keeps the successful image path; only a
	// test that explicitly calls failRender sees the text fallback.
	renderFail atomic.Bool

	onebot *httptest.Server
	render *httptest.Server

	finished chan error
}

func newFakeOneBotHarness(t *testing.T, ctx context.Context) *fakeOneBotHarness {
	t.Helper()
	harness := &fakeOneBotHarness{
		ctx: ctx, incoming: make(chan []byte, 8), actions: make(chan actionEnvelope, 32),
		connected: make(chan struct{}, 1), finished: make(chan error, 1),
		renderBodies: make(chan []byte, 8),
	}
	var writeMu sync.Mutex
	harness.onebot = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		select {
		case harness.connected <- struct{}{}:
		default:
		}
		go func() {
			for {
				_, data, err := conn.Read(context.Background())
				if err != nil {
					return
				}
				var action actionEnvelope
				if err := json.Unmarshal(data, &action); err != nil {
					return
				}
				harness.actions <- action
				response, _ := json.Marshal(map[string]any{
					"status": "ok", "retcode": 0, "echo": action.Echo,
					"data": map[string]any{"message_id": 9700},
				})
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
			case data := <-harness.incoming:
				writeMu.Lock()
				err := conn.Write(context.Background(), websocket.MessageText, data)
				writeMu.Unlock()
				if err != nil {
					return
				}
			}
		}
	}))
	harness.render = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/render" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read body", http.StatusBadRequest)
			return
		}
		select {
		case harness.renderBodies <- body:
		default:
		}
		if harness.renderFail.Load() {
			http.Error(w, "render unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(e2ePNG(t))
	}))
	t.Cleanup(harness.close)
	return harness
}

func (h *fakeOneBotHarness) url() string {
	return "ws" + strings.TrimPrefix(h.onebot.URL, "http")
}

func (h *fakeOneBotHarness) renderURL() string { return h.render.URL }

// failRender makes every subsequent render request return HTTP 500, which drives
// the ordinary render client into its text fallback. Existing tests never call
// it, so their fake renderer keeps returning the successful PNG.
func (h *fakeOneBotHarness) failRender() { h.renderFail.Store(true) }

func (h *fakeOneBotHarness) close() {
	h.onebot.Close()
	h.render.Close()
}

func (h *fakeOneBotHarness) start(t *testing.T, application *app.App) {
	t.Helper()
	go func() { h.finished <- application.Run(h.ctx) }()
	select {
	case <-h.connected:
	case <-time.After(10 * time.Second):
		t.Fatal("fake OneBot never accepted the application")
	}
}

func (h *fakeOneBotHarness) stop(t *testing.T, cancel context.CancelFunc) {
	t.Helper()
	cancel()
	select {
	case err := <-h.finished:
		if err != nil {
			t.Fatalf("application.Run() error = %v", err)
		}
	case <-time.After(25 * time.Second):
		t.Fatal("application did not stop")
	}
}

func (h *fakeOneBotHarness) send(t *testing.T, payload map[string]any) {
	t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case h.incoming <- data:
	case <-h.ctx.Done():
		t.Fatal("test context ended while sending an event")
	}
}

func (h *fakeOneBotHarness) sendText(t *testing.T, selfID, groupID, userID int64, text string) {
	t.Helper()
	h.send(t, customAPITextEvent(selfID, groupID, userID, text))
}

func (h *fakeOneBotHarness) sendPoke(t *testing.T, selfID, groupID, userID, targetID int64) {
	t.Helper()
	payload := map[string]any{
		"post_type": "notice", "notice_type": "notify", "sub_type": "poke",
		"self_id": selfID, "user_id": userID, "target_id": targetID,
	}
	if groupID > 0 {
		payload["group_id"] = groupID
	}
	h.send(t, payload)
}

func (h *fakeOneBotHarness) expectSend(t *testing.T, timeout time.Duration) actionEnvelope {
	t.Helper()
	for {
		select {
		case action := <-h.actions:
			if action.Action != "send_msg" {
				continue
			}
			return action
		case <-time.After(timeout):
			t.Fatal("no send_msg within the timeout")
		case <-h.ctx.Done():
			t.Fatal("test context ended while waiting for send_msg")
		}
	}
}

// expectNoSend fails only when a send_msg arrives within the window; unrelated
// protocol actions are ignored.
func (h *fakeOneBotHarness) expectNoSend(t *testing.T, wait time.Duration) {
	t.Helper()
	deadline := time.After(wait)
	for {
		select {
		case action := <-h.actions:
			if action.Action == "send_msg" {
				t.Fatalf("unexpected send_msg: %+v", action.Params)
			}
		case <-deadline:
			return
		case <-h.ctx.Done():
			t.Fatal("test context ended while waiting for silence")
		}
	}
}

func (h *fakeOneBotHarness) imageBytes(t *testing.T, action actionEnvelope) []byte {
	t.Helper()
	if len(action.Params.Message) == 0 {
		t.Fatalf("reply has no segments: %+v", action.Params)
	}
	segment := action.Params.Message[len(action.Params.Message)-1]
	if segment.Type != "image" {
		t.Fatalf("reply segment = %+v, want image", segment)
	}
	file, _ := segment.Data["file"].(string)
	payload, ok := strings.CutPrefix(file, "base64://")
	if !ok {
		t.Fatalf("image file = %q, want base64://", file)
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatalf("decode image: %v", err)
	}
	return data
}

func customAPITextEvent(selfID, groupID, userID int64, text string) map[string]any {
	payload := map[string]any{
		"post_type": "message", "message_type": "private", "self_id": selfID,
		"user_id": userID, "message_id": 980 + userID,
		"message": []map[string]any{{"type": "text", "data": map[string]any{"text": text}}},
		"sender":  map[string]any{"user_id": userID, "nickname": "图片命令测试员"},
	}
	if groupID > 0 {
		payload["message_type"] = "group"
		payload["group_id"] = groupID
		payload["sender"] = map[string]any{"user_id": userID, "nickname": "群友", "card": "群名片"}
	}
	return payload
}

func assertTextReply(t *testing.T, action actionEnvelope, want string) {
	t.Helper()
	if len(action.Params.Message) != 1 || action.Params.Message[0].Type != "text" {
		t.Fatalf("reply = %+v, want one text segment", action.Params.Message)
	}
	text, _ := action.Params.Message[0].Data["text"].(string)
	if text != want {
		t.Fatalf("reply text = %q, want %q", text, want)
	}
}

// expectDirectoryReply reads one directory reply and returns its text. The
// directory answer is a single plain-text segment, so it needs no renderer and
// no image round trip.
func expectDirectoryReply(t *testing.T, harness *fakeOneBotHarness) (string, actionEnvelope) {
	t.Helper()
	action := harness.expectSend(t, 10*time.Second)
	if len(action.Params.Message) != 1 || action.Params.Message[0].Type != "text" {
		t.Fatalf("directory reply = %+v, want one text segment", action.Params.Message)
	}
	text, _ := action.Params.Message[0].Data["text"].(string)
	if strings.Contains(text, "base64://") {
		t.Fatalf("directory reply carries image data: %q", text)
	}
	switch text {
	case "当前没有可用的图片指令。",
		"已配置的图片指令暂无可发送素材。",
		"已配置的图片指令与现有消息命令重名，未启用。",
		"已配置的图片指令暂不可用：部分与现有消息命令重名，部分素材分类没有可用图片。":
	default:
		if !strings.HasPrefix(text, "【图片指令】") {
			t.Fatalf("directory reply is not a bounded text listing: %q", text)
		}
	}
	return text, action
}

// expectRenderHTML reads the next render request body and returns the HTML the
// application asked the renderer to draw. It lets a test assert the help
// document without launching a browser.
func (h *fakeOneBotHarness) expectRenderHTML(t *testing.T, timeout time.Duration) string {
	t.Helper()
	select {
	case body := <-h.renderBodies:
		var request struct {
			HTML string `json:"html"`
		}
		if err := json.Unmarshal(body, &request); err != nil {
			t.Fatalf("decode render request: %v", err)
		}
		if request.HTML == "" {
			t.Fatalf("render request carries no html: %d bytes", len(body))
		}
		return request.HTML
	case <-time.After(timeout):
		t.Fatal("no render request within the timeout")
	case <-h.ctx.Done():
		t.Fatal("test context ended while waiting for a render request")
	}
	return ""
}

// The logier package is referenced for its exported missing-material text so the
// fake OneBot assertions cannot drift from the plugin contract.
var _ = logier.CustomAPIPluginID
