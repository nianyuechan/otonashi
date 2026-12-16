package logier_test

// illustration_e2e_test.go proves that an ordinary YAML configuration actually
// injects the illustration provider into the assembled application: the test
// loads the file through config.Load, builds the app, and checks the HTML sent
// to a fake render service for the configured picture. A provider that only
// worked in unit tests would fail here.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	htmlpkg "html"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nianyuechan/otonashi/Otonashi/internal/app"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
)

func illustrationE2EPNG(t *testing.T, width, height int, fill color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, fill)
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func cardJPEGURI(t *testing.T, html, kind string) string {
	t.Helper()
	marker := `--poster:url("data:image/jpeg;base64,`
	start := strings.Index(html, marker)
	if start < 0 {
		t.Fatalf("%s card has no inline JPEG poster", kind)
	}
	start += len(`--poster:url("`)
	end := strings.Index(html[start:], `"`)
	if end < 0 {
		t.Fatalf("%s card has an unterminated poster data URI", kind)
	}
	uri := html[start : start+end]
	header, payload, ok := strings.Cut(uri, ",")
	if !ok || header != "data:image/jpeg;base64" {
		t.Fatalf("%s poster is not a JPEG data URI", kind)
	}
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatalf("decode %s poster: %v", kind, err)
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode %s poster config: %v", kind, err)
	}
	if config.Width != 64 || config.Height != 32 {
		t.Fatalf("%s poster = %dx%d, want the configured 64x32 picture", kind, config.Width, config.Height)
	}
	return uri
}

func TestIllustrationConfigFromYAMLReachesSignAndFortuneCards(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	remotePNG := illustrationE2EPNG(t, 64, 32, color.RGBA{R: 230, G: 120, B: 40, A: 255})
	avatarPNG := illustrationE2EPNG(t, 32, 32, color.RGBA{R: 40, G: 120, B: 230, A: 255})
	avatarURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(avatarPNG)
	imageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var content []byte
		switch r.URL.Path {
		case "/cards/card.png":
			content = remotePNG
		case "/avatars/501.png":
			content = avatarPNG
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(content)
	}))
	defer imageServer.Close()

	var renderedMu sync.Mutex
	var renderedHTML []string
	renderPNG := e2ePNG(t)
	renderServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/render" {
			http.NotFound(w, r)
			return
		}
		var request struct {
			HTML string `json:"html"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		renderedMu.Lock()
		renderedHTML = append(renderedHTML, request.HTML)
		renderedMu.Unlock()
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(renderPNG)
	}))
	defer renderServer.Close()

	incoming := make(chan []byte, 4)
	actions := make(chan actionEnvelope, 4)
	connected := make(chan struct{}, 1)
	var writeMu sync.Mutex
	onebot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		conn, err := websocket.Accept(w, req, nil)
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
					"data": map[string]any{"message_id": 7100},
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

	configPath := filepath.Join(t.TempDir(), "otonashi.yaml")
	yaml := fmt.Sprintf(`onebot:
  url: %q
  access_token: "logier-illustration-e2e"
  request_timeout: 10s
storage:
  backend: sqlite
  path: %q
render:
  url: %q
  timeout: 5s
  max_retries: 0
plugins:
  settings:
    logier.illustration:
      defaults:
        remote_enabled: true
        allow_private_hosts: true
        sources:
          - %q
        avatar_enabled: true
        avatar_source: %q
`,
		"ws"+strings.TrimPrefix(onebot.URL, "http"),
		filepath.ToSlash(filepath.Join(tempStoreDir(t), "state.sqlite")),
		renderServer.URL,
		imageServer.URL+"/cards/card.png",
		imageServer.URL+"/avatars/{user_id}.png",
	)
	if err := os.WriteFile(configPath, []byte(yaml), 0o644); err != nil {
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

	finished := make(chan error, 1)
	go func() { finished <- application.Run(ctx) }()
	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		t.Fatal("fake OneBot never accepted the application")
	}

	send := func(userID int64, text string) {
		t.Helper()
		payload := map[string]any{
			"post_type": "message", "message_type": "group", "self_id": 10,
			"user_id": userID, "group_id": 100, "message_id": 8100 + userID,
			"message": []map[string]any{{"type": "text", "data": map[string]any{"text": text}}},
			"sender":  map[string]any{"user_id": userID, "nickname": "配图验证"},
		}
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case incoming <- data:
		case <-ctx.Done():
			t.Fatal("context ended while sending an event")
		}
	}
	expectSend := func() {
		t.Helper()
		select {
		case action := <-actions:
			if action.Action != "send_msg" {
				t.Fatalf("action = %q", action.Action)
			}
			if len(action.Params.Message) == 0 || action.Params.Message[len(action.Params.Message)-1].Type != "image" {
				t.Fatalf("reply did not contain a rendered image: %+v", action.Params.Message)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("no send_msg within the timeout")
		case <-ctx.Done():
			t.Fatal("context ended while waiting for send_msg")
		}
	}
	waitForHTML := func(kind string) string {
		t.Helper()
		for attempt := 0; attempt < 50; attempt++ {
			renderedMu.Lock()
			for _, html := range renderedHTML {
				// html/template escapes '+' in the attribute value as &#43;;
				// the browser decodes it back to the same data URI.
				decoded := htmlpkg.UnescapeString(html)
				if kind == "sign" && strings.Contains(decoded, "每日签到 · LOGIER") {
					renderedMu.Unlock()
					return decoded
				}
				if kind == "fortune" && strings.Contains(decoded, "今日运势 · LOGIER") {
					renderedMu.Unlock()
					return decoded
				}
			}
			renderedMu.Unlock()
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("no %s card HTML reached the fake renderer", kind)
		return ""
	}

	send(501, "#签到")
	expectSend()
	signHTML := waitForHTML("sign")
	signHero := cardJPEGURI(t, signHTML, "sign")
	if !strings.Contains(signHTML, avatarURI) {
		t.Fatal("sign card did not embed the QQ avatar configured through YAML")
	}
	if strings.Contains(signHTML, imageServer.URL) {
		t.Fatal("sign card leaked a remote resource URL to the renderer")
	}

	send(502, "#运势")
	expectSend()
	fortuneHTML := waitForHTML("fortune")
	fortuneHero := cardJPEGURI(t, fortuneHTML, "fortune")
	if signHero != fortuneHero {
		t.Fatal("fortune card did not use the same configured picture as the sign hero")
	}
	if strings.Contains(fortuneHTML, imageServer.URL) {
		t.Fatal("fortune card leaked a remote resource URL to the renderer")
	}

	if err := application.Close(); err != nil {
		t.Fatalf("application.Close() error = %v", err)
	}
	select {
	case err := <-finished:
		if err != nil && ctx.Err() == nil {
			t.Fatalf("Run() error = %v", err)
		}
	case <-time.After(5 * time.Second):
	}
}
