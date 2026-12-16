package logier_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nianyuechan/otonashi/Otonashi/internal/app"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

type emojiHubE2EProvider struct {
	mu       sync.Mutex
	calls    []string
	image    []byte
	segments map[string]sdk.Segment
}

func (p *emojiHubE2EProvider) Emoji(_ context.Context, category string) (sdk.Segment, error) {
	p.mu.Lock()
	p.calls = append(p.calls, category)
	p.mu.Unlock()
	if segment, ok := p.segments[category]; ok {
		return segment, nil
	}
	return sdk.ImagePNG(p.image), nil
}

func (p *emojiHubE2EProvider) categories() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.calls...)
}

func TestEmojiHubDefaultBuildRepliesUnavailableInsteadOfPlaceholder(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	incoming := make(chan []byte, 8)
	actions := make(chan actionEnvelope, 8)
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
					"data": map[string]any{"message_id": 9300},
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

	cfg := config.Default()
	cfg.Storage.Path = filepath.Join(tempStoreDir(t), "emojihub-default.sqlite")
	cfg.OneBot.URL = "ws" + strings.TrimPrefix(onebot.URL, "http")
	cfg.OneBot.AccessToken = "logier-emojihub-default-e2e"
	withOfflineMemes(t, &cfg)
	application, err := app.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()

	finished := make(chan error, 1)
	go func() { finished <- application.Run(ctx) }()
	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		t.Fatal("fake OneBot never accepted the application")
	}

	payload := map[string]any{
		"post_type": "message", "message_type": "group", "self_id": 10,
		"user_id": 20, "group_id": 100, "message_id": 901,
		"message": []map[string]any{{"type": "text", "data": map[string]any{"text": "表情包"}}},
		"sender":  map[string]any{"user_id": 20, "nickname": "群友", "card": "群友名片"},
	}
	data, _ := json.Marshal(payload)
	select {
	case incoming <- data:
	case <-ctx.Done():
		t.Fatal("test context ended while sending an event")
	}

	select {
	case action := <-actions:
		if action.Action != "send_msg" {
			t.Fatalf("action = %q", action.Action)
		}
		if len(action.Params.Message) != 1 || action.Params.Message[0].Type != "text" {
			t.Fatalf("default build reply = %+v, want one text segment", action.Params.Message)
		}
		text, _ := action.Params.Message[0].Data["text"].(string)
		if text != logier.EmojiHubUnavailableText {
			t.Fatalf("default build text = %q, want %q", text, logier.EmojiHubUnavailableText)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no reply within the timeout")
	case <-ctx.Done():
		t.Fatal("test context ended while waiting for a reply")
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

func TestEmojiHubInjectedProviderRoundTripThroughFakeOneBot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	pngBytes := e2ePNG(t)
	provider := &emojiHubE2EProvider{
		image: pngBytes,
		segments: map[string]sdk.Segment{
			"柴郡":  {Type: "image", Data: map[string]any{"file": "https://example.invalid/image.png"}},
			"白圣女": {Type: "image", Data: map[string]any{"file": "file:///C:/synthetic/image.png"}},
			"亚托莉": {Type: "image", Data: map[string]any{"file": "base64://%%%"}},
			"心海":  {Type: "image", Data: map[string]any{"file": "base64://" + base64.StdEncoding.EncodeToString(pngBytes[:len(pngBytes)-12])}},
		},
	}
	incoming := make(chan []byte, 8)
	actions := make(chan actionEnvelope, 12)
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
					"data": map[string]any{"message_id": 9400},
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

	cfg := config.Default()
	cfg.Storage.Path = filepath.Join(tempStoreDir(t), "emojihub-provider.sqlite")
	cfg.OneBot.URL = "ws" + strings.TrimPrefix(onebot.URL, "http")
	cfg.OneBot.AccessToken = "logier-emojihub-provider-e2e"
	cfg.Plugins.Settings = map[string]pluginconfig.Layers{
		logier.EmojiHubPluginID: {Defaults: map[string]any{
			"blacklist": []map[string]any{{"group": "default", "categories": []string{"龙图"}}},
		}},
	}
	application, err := app.NewWith(cfg, app.Options{
		DisableBuiltinPlugins: true,
		ExtraPlugins: []sdk.Plugin{
			logier.NewEmojiHub(logier.EmojiHubOptions{Rand: func(int) int { return 0 }, Emoji: provider}),
		},
	})
	if err != nil {
		t.Fatal(err)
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
			"user_id": userID, "group_id": 100, "message_id": 950 + userID,
			"message": []map[string]any{{"type": "text", "data": map[string]any{"text": text}}},
			"sender":  map[string]any{"user_id": userID, "nickname": "群友", "card": "群友名片"},
		}
		data, _ := json.Marshal(payload)
		select {
		case incoming <- data:
		case <-ctx.Done():
			t.Fatal("test context ended while sending an event")
		}
	}
	expectSend := func(timeout time.Duration) actionEnvelope {
		t.Helper()
		select {
		case action := <-actions:
			if action.Action != "send_msg" {
				t.Fatalf("action = %q", action.Action)
			}
			return action
		case <-time.After(timeout):
			t.Fatal("no send_msg within the timeout")
		case <-ctx.Done():
			t.Fatal("test context ended while waiting for send_msg")
		}
		return actionEnvelope{}
	}

	send(20, "阿夸")
	specific := expectSend(10 * time.Second)
	if len(specific.Params.Message) != 1 || specific.Params.Message[0].Type != "image" {
		t.Fatalf("specific category reply = %+v", specific.Params.Message)
	}

	send(21, "表情包")
	repository := expectSend(10 * time.Second)
	if len(repository.Params.Message) != 1 || repository.Params.Message[0].Type != "image" {
		t.Fatalf("repository reply = %+v", repository.Params.Message)
	}

	send(22, "龙图")
	disabled := expectSend(10 * time.Second)
	if len(disabled.Params.Message) != 1 || disabled.Params.Message[0].Type != "text" {
		t.Fatalf("blacklisted reply = %+v", disabled.Params.Message)
	}
	if text, _ := disabled.Params.Message[0].Data["text"].(string); text != "该表情分类已被禁用。" {
		t.Fatalf("blacklisted text = %q", text)
	}

	send(23, "我的表情包")
	custom := expectSend(10 * time.Second)
	if len(custom.Params.Message) != 1 || custom.Params.Message[0].Type != "image" {
		t.Fatalf("custom reply = %+v", custom.Params.Message)
	}

	rejected := []actionEnvelope{disabled}
	expectFailure := func(timeout time.Duration) {
		t.Helper()
		action := expectSend(timeout)
		if len(action.Params.Message) != 1 || action.Params.Message[0].Type != "text" {
			t.Fatalf("rejected source reply = %+v, want one text segment", action.Params.Message)
		}
		text, _ := action.Params.Message[0].Data["text"].(string)
		if text != "表情包获取失败，请稍后重试。" {
			t.Fatalf("rejected source text = %q", text)
		}
		rejected = append(rejected, action)
	}

	send(24, "柴郡")
	expectFailure(10 * time.Second)
	send(25, "白圣女")
	expectFailure(10 * time.Second)
	send(26, "亚托莉")
	expectFailure(10 * time.Second)
	send(27, "心海")
	expectFailure(10 * time.Second)

	if calls := provider.categories(); strings.Join(calls, "|") != "阿夸|3bk|自定义|柴郡|白圣女|亚托莉|心海" {
		t.Fatalf("provider calls = %v", calls)
	}
	for _, action := range rejected {
		encoded, err := json.Marshal(action.Params)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{"example.invalid", "file:///", "C:/synthetic", "base64://%%%"} {
			if strings.Contains(string(encoded), forbidden) {
				t.Fatalf("rejected source %q reached send_msg: %s", forbidden, encoded)
			}
		}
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
