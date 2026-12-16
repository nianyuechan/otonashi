package logier_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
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
)

// TestEmojiLibraryThroughOrdinaryConfigAndFakeOneBot proves the whole Batch 3
// seam: a plain plugins.emoji_library_root in a YAML config file is loaded by
// app.New and the same read-only snapshot feeds logier.emojihub (sparse
// categories), logier.poke (default category) and logier.help (copy). Only a
// fake OneBot and a fake render service are used; no real account or network
// image source is involved.
func TestEmojiLibraryThroughOrdinaryConfigAndFakeOneBot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	root := t.TempDir()
	writeEmojiLibraryTestFile(t, root, "images/aqua-a.png", emojiLibraryE2EPNG(t, 230, 40, 40))
	writeEmojiLibraryTestFile(t, root, "images/aqua-b.png", emojiLibraryE2EPNG(t, 40, 230, 40))
	writeEmojiLibraryTestFile(t, root, "images/poke.png", emojiLibraryE2EPNG(t, 40, 40, 230))
	writeEmojiLibraryTestFile(t, root, "images/custom.gif", emojiLibraryE2EGIF(t))
	writeEmojiLibraryTestFile(t, root, "manifest.json", []byte(`{
	  "version": 1,
	  "categories": {
	    "default": ["images/poke.png"],
	    "阿夸": ["images/aqua-a.png", "images/aqua-b.png"],
	    "自定义": ["images/custom.gif"]
	  }
	}`))
	aquaA := readEmojiLibraryTestFile(t, root, "images/aqua-a.png")
	aquaB := readEmojiLibraryTestFile(t, root, "images/aqua-b.png")
	pokeImage := readEmojiLibraryTestFile(t, root, "images/poke.png")
	customGIF := readEmojiLibraryTestFile(t, root, "images/custom.gif")

	var renderPayload atomic.Value
	renderPayload.Store(e2ePNG(t))
	var renderBodies []string
	var bodyMu sync.Mutex
	renderServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/render" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read body", http.StatusBadRequest)
			return
		}
		var request struct {
			HTML string `json:"html"`
		}
		html := string(body)
		if err := json.Unmarshal(body, &request); err == nil && request.HTML != "" {
			html = request.HTML
		}
		bodyMu.Lock()
		renderBodies = append(renderBodies, html)
		bodyMu.Unlock()
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(renderPayload.Load().([]byte))
	}))
	defer renderServer.Close()

	incoming := make(chan []byte, 8)
	actions := make(chan actionEnvelope, 16)
	connected := make(chan struct{}, 1)
	var writeMu sync.Mutex
	onebot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		select {
		case connected <- struct{}{}:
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
				actions <- action
				response, _ := json.Marshal(map[string]any{
					"status": "ok", "retcode": 0, "echo": action.Echo,
					"data": map[string]any{"message_id": 9600},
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
			case data := <-incoming:
				writeMu.Lock()
				err := conn.Write(context.Background(), websocket.MessageText, data)
				writeMu.Unlock()
				if err != nil {
					return
				}
			}
		}
	}))
	defer onebot.Close()

	onebotURL := "ws" + strings.TrimPrefix(onebot.URL, "http")
	storagePath := filepath.ToSlash(filepath.Join(tempStoreDir(t), "emoji-library.sqlite"))
	libraryRoot := filepath.ToSlash(root)
	configPath := filepath.Join(t.TempDir(), "emoji-library.yaml")
	document := fmt.Sprintf(`onebot:
  url: %q
  access_token: "emoji-library-e2e"
storage:
  path: %q
render:
  url: %q
  timeout: 2s
  max_retries: 0
plugins:
  emoji_library_root: %q
  settings:
    logier.emojihub:
      defaults:
        blacklist:
          - group: default
            categories: ["白圣女"]
`, onebotURL, storagePath, renderServer.URL, libraryRoot)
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
		t.Fatalf("app.New() rejected a valid library: %v", err)
	}
	defer application.Close()

	finished := make(chan error, 1)
	go func() { finished <- application.Run(ctx) }()
	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		t.Fatal("fake OneBot never accepted the application")
	}

	send := func(payload map[string]any) {
		t.Helper()
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case incoming <- data:
		case <-ctx.Done():
			t.Fatal("test context ended while sending an event")
		}
	}
	expectSend := func(timeout time.Duration) actionEnvelope {
		t.Helper()
		for {
			select {
			case action := <-actions:
				if action.Action != "send_msg" {
					continue
				}
				return action
			case <-time.After(timeout):
				t.Fatal("no send_msg within the timeout")
			case <-ctx.Done():
				t.Fatal("test context ended while waiting for send_msg")
			}
		}
	}
	setText := func(userID, groupID int64, text string) map[string]any {
		payload := map[string]any{
			"post_type": "message", "message_type": "private", "self_id": 10,
			"user_id": userID, "message_id": 950 + userID,
			"message": []map[string]any{{"type": "text", "data": map[string]any{"text": text}}},
			"sender":  map[string]any{"user_id": userID, "nickname": "图库测试员"},
		}
		if groupID > 0 {
			payload["message_type"] = "group"
			payload["group_id"] = groupID
			payload["sender"] = map[string]any{"user_id": userID, "nickname": "群友", "card": "群名片"}
		}
		return payload
	}
	poke := func(userID, groupID, targetID int64) map[string]any {
		payload := map[string]any{
			"post_type": "notice", "notice_type": "notify", "sub_type": "poke",
			"self_id": 10, "user_id": userID, "target_id": targetID,
		}
		if groupID > 0 {
			payload["group_id"] = groupID
		}
		return payload
	}
	imageBytes := func(action actionEnvelope) []byte {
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
	assertText := func(action actionEnvelope, want string) {
		t.Helper()
		if len(action.Params.Message) != 1 || action.Params.Message[0].Type != "text" {
			t.Fatalf("reply = %+v, want one text segment", action.Params.Message)
		}
		text, _ := action.Params.Message[0].Data["text"].(string)
		if !strings.Contains(text, want) {
			t.Fatalf("reply text = %q, want %q", text, want)
		}
	}

	// 1. Explicit category: only 阿夸 material can be returned.
	send(setText(20, 100, "#阿夸"))
	aquaReply := expectSend(10 * time.Second)
	if aquaReply.Params.MessageType != "group" || aquaReply.Params.GroupID != 100 {
		t.Fatalf("aqua target = %+v", aquaReply.Params)
	}
	if got := imageBytes(aquaReply); !equalBytes(got, aquaA) && !equalBytes(got, aquaB) {
		t.Fatalf("aqua reply is not one of the two library files: %d bytes", len(got))
	}

	// 2. General repository: the sparse snapshot has only 阿夸 among the 21
	// known categories, so it must pick 阿夸 (default is not mixed in).
	send(setText(21, 100, "#表情包"))
	repositoryReply := expectSend(10 * time.Second)
	if got := imageBytes(repositoryReply); !equalBytes(got, aquaA) && !equalBytes(got, aquaB) {
		t.Fatalf("repository reply is not 阿夸 material: %d bytes", len(got))
	}

	// 3. Animated GIF: the custom category must preserve the exact library
	// bytes, including the animation frames, instead of re-encoding or truncating.
	send(setText(24, 100, "#自定义表情包"))
	customReply := expectSend(10 * time.Second)
	if got := imageBytes(customReply); !equalBytes(got, customGIF) {
		t.Fatalf("custom GIF reply changed bytes: got %d, want %d", len(got), len(customGIF))
	}

	// 4. A known category missing from the library and a blacklisted category
	// both get accurate text and never send a placeholder image.
	send(setText(25, 100, "#阿尼亚"))
	assertText(expectSend(10*time.Second), "该表情分类暂无本地素材。")
	send(setText(26, 100, "#白圣女"))
	assertText(expectSend(10*time.Second), "该表情分类已被禁用。")

	// 5. Poke aimed at another member stays silent; only a target aimed at the
	// bot uses the library image. This proves the target filter is unchanged.
	send(poke(22, 100, 30))
	select {
	case action := <-actions:
		t.Fatalf("poke aimed at another member produced %q", action.Action)
	case <-time.After(500 * time.Millisecond):
	}

	// 6. Poke: the same snapshot's default category is used, and the bytes are
	// the exact library file rather than the built-in placeholder.
	send(poke(22, 100, 10))
	pokeReply := expectSend(10 * time.Second)
	if pokeReply.Params.MessageType != "group" || pokeReply.Params.GroupID != 100 {
		t.Fatalf("poke target = %+v", pokeReply.Params)
	}
	if got := imageBytes(pokeReply); !equalBytes(got, pokeImage) {
		t.Fatalf("poke reply did not use the library default image")
	}

	// 7. Help: the copy reflects the loaded library instead of claiming that the
	// build has no material.
	send(setText(23, 0, "#logier帮助"))
	helpReply := expectSend(15 * time.Second)
	if helpReply.Params.MessageType != "private" || helpReply.Params.UserID != 23 {
		t.Fatalf("help target = %+v", helpReply.Params)
	}
	_ = imageBytes(helpReply)
	bodyMu.Lock()
	helpHTML := ""
	if len(renderBodies) > 0 {
		helpHTML = renderBodies[len(renderBodies)-1]
	}
	bodyMu.Unlock()
	for _, want := range []string{
		"随机发送本地图库分类；缺素材时明确说明",
		"从本地图库取表情；缺素材时回退文字",
		"表情素材仅来自本地图库只读快照",
	} {
		if !strings.Contains(helpHTML, want) {
			t.Fatalf("help HTML missing %q", want)
		}
	}
	if strings.Contains(helpHTML, "默认构建不含真实表情素材") {
		t.Fatal("help HTML still claims the build has no emoji material")
	}

	select {
	case action := <-actions:
		t.Fatalf("unexpected extra action %q", action.Action)
	case <-time.After(500 * time.Millisecond):
	}

	cancel()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("application.Run() error = %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("application did not stop")
	}
}

func TestEmojiLibraryInvalidConfigFailsBeforeProtocolTraffic(t *testing.T) {
	root := t.TempDir()
	writeEmojiLibraryTestFile(t, root, "manifest.json", []byte(`{"version":1,"categories":{"a":["images/missing.png"]}}`))
	cfg := config.Default()
	cfg.OneBot.AccessToken = "emoji-library-invalid"
	cfg.Storage.Path = filepath.Join(tempStoreDir(t), "invalid.sqlite")
	cfg.Plugins.EmojiLibraryRoot = root
	withOfflineMemes(t, &cfg)
	application, err := app.New(cfg)
	if err == nil {
		application.Close()
		t.Fatal("app.New() accepted a library with a missing image")
	}
	if !strings.Contains(err.Error(), "plugins.emoji_library_root") || !strings.Contains(err.Error(), "missing.png") {
		t.Fatalf("error = %v, want a diagnosable emoji library error", err)
	}
}

func TestEmojiLibrarySkippedWhenBuiltinPluginsDisabled(t *testing.T) {
	cfg := config.Default()
	cfg.OneBot.AccessToken = "emoji-library-bench"
	cfg.Storage.Path = filepath.Join(tempStoreDir(t), "bench.sqlite")
	cfg.Plugins.EmojiLibraryRoot = filepath.Join(t.TempDir(), "does-not-exist")
	application, err := app.NewWith(cfg, app.Options{DisableBuiltinPlugins: true})
	if err != nil {
		t.Fatalf("bench assembly tried to open the library: %v", err)
	}
	application.Close()
}

func emojiLibraryE2EPNG(t *testing.T, red, green, blue uint8) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			picture.Set(x, y, color.RGBA{R: red, G: green, B: blue, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func emojiLibraryE2EGIF(t *testing.T) []byte {
	t.Helper()
	palette := color.Palette{
		color.RGBA{R: 210, G: 20, B: 20, A: 255},
		color.RGBA{R: 20, G: 20, B: 210, A: 255},
	}
	first := image.NewPaletted(image.Rect(0, 0, 2, 2), palette)
	second := image.NewPaletted(image.Rect(0, 0, 2, 2), palette)
	for index := range first.Pix {
		first.Pix[index] = 0
		second.Pix[index] = 1
	}
	var buffer bytes.Buffer
	animation := &gif.GIF{Image: []*image.Paletted{first, second}, Delay: []int{10, 10}, LoopCount: 0}
	if err := gif.EncodeAll(&buffer, animation); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func writeEmojiLibraryTestFile(t *testing.T, root, relative string, data []byte) {
	t.Helper()
	absolute := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(absolute), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absolute, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func readEmojiLibraryTestFile(t *testing.T, root, relative string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(relative)))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func equalBytes(left, right []byte) bool { return bytes.Equal(left, right) }
