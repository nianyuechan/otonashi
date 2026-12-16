package deer_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nianyuechan/otonashi/Otonashi/internal/app"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/memes"
)

type deerE2EAction struct {
	Action string `json:"action"`
	Echo   string `json:"echo"`
	Params struct {
		MessageType string `json:"message_type"`
		MessageID   int64  `json:"message_id"`
		UserID      int64  `json:"user_id"`
		GroupID     int64  `json:"group_id"`
		Message     []struct {
			Type string         `json:"type"`
			Data map[string]any `json:"data"`
		} `json:"message"`
	} `json:"params"`
}

func deerE2EPNG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 2, 2))
	picture.Set(0, 0, color.RGBA{R: 0x2a, G: 0x1e, B: 0x44, A: 0xff})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func deerE2EOversizePNG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 2048, 2048))
	picture.Set(0, 0, color.RGBA{R: 0x2a, G: 0x1e, B: 0x44, A: 0xff})
	var buffer bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.NoCompression}
	if err := encoder.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	data := buffer.Bytes()
	if len(data) <= sdk.MaxRenderImageBytes {
		t.Fatalf("oversize fixture length = %d, want > %d", len(data), sdk.MaxRenderImageBytes)
	}
	if _, err := png.DecodeConfig(bytes.NewReader(data)); err != nil {
		t.Fatalf("oversize fixture is not a decodable PNG: %v", err)
	}
	return data
}

// withOfflineMemes keeps this assembly test off the public meme generator.
// app.New always mounts memes.core, which falls back to
// memes.DefaultMemeBaseURL when no plugin settings exist; its one-shot
// memes.availability task would then spend a 3s budget on
// GET https://h.winterqkl.cn/memes/keys. The loopback endpoint answers 503
// immediately, and a failed lookup deliberately keeps the full bundled corpus
// (an empty key list would filter the accept index to zero templates).
// enabled=false stops the generator from claiming a bare keyword before the
// deer handler under test, while base_url still has to be overridden because
// the availability probe runs regardless of enabled.
func withOfflineMemes(t *testing.T, cfg *config.Config) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "offline", http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	if cfg.Plugins.Settings == nil {
		cfg.Plugins.Settings = make(map[string]pluginconfig.Layers, 1)
	}
	cfg.Plugins.Settings[memes.PluginID] = pluginconfig.Layers{
		Defaults: map[string]any{
			"enabled":  false,
			"base_url": server.URL + "/memes/",
		},
	}
}

func TestDeerDefaultBuildThroughFakeOneBot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	var renderCalls atomic.Int32
	var renderStatus atomic.Int32
	var renderPayload atomic.Value
	renderPayload.Store(deerE2EPNG(t))
	var renderMu sync.Mutex
	var renderHTMLs []string
	renderServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/render" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		renderCalls.Add(1)
		if renderStatus.Load() == http.StatusInternalServerError {
			http.Error(w, "render failed", http.StatusInternalServerError)
			return
		}
		var payload struct {
			HTML string `json:"html"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		renderMu.Lock()
		renderHTMLs = append(renderHTMLs, payload.HTML)
		renderMu.Unlock()
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(renderPayload.Load().([]byte))
	}))
	defer renderServer.Close()

	lastHTML := func() string {
		renderMu.Lock()
		defer renderMu.Unlock()
		if len(renderHTMLs) == 0 {
			return ""
		}
		return renderHTMLs[len(renderHTMLs)-1]
	}

	var memberFail atomic.Bool
	members := []map[string]any{
		{"group_id": int64(100), "user_id": int64(20), "nickname": "群友20", "card": "名片20", "role": "member"},
		{"group_id": int64(100), "user_id": int64(21), "nickname": "群友21", "card": "名片21", "role": "member"},
		{"group_id": int64(100), "user_id": int64(22), "nickname": "群友22", "card": "名片22", "role": "member"},
		{"group_id": int64(100), "user_id": int64(23), "nickname": "群友23", "card": "名片23", "role": "member"},
		{"group_id": int64(100), "user_id": int64(1234), "nickname": "群友1234", "card": "名片1234", "role": "member"},
	}

	incoming := make(chan []byte, 16)
	actions := make(chan deerE2EAction, 16)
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
				var action deerE2EAction
				if err := json.Unmarshal(data, &action); err != nil {
					return
				}
				actions <- action

				response := map[string]any{"status": "ok", "retcode": 0, "echo": action.Echo}
				switch action.Action {
				case "get_group_member_list":
					if memberFail.Load() {
						response["status"] = "failed"
						response["retcode"] = 100
						response["data"] = nil
					} else {
						response["data"] = members
					}
				case "get_group_member_info":
					found := false
					for _, member := range members {
						if member["user_id"] == action.Params.UserID {
							response["data"] = member
							found = true
							break
						}
					}
					if !found {
						response["status"] = "failed"
						response["retcode"] = 100
						response["data"] = nil
					}
				case "get_login_info":
					response["data"] = map[string]any{"user_id": 10, "nickname": "bot"}
				case "get_msg":
					// OneBot v11 standard shape: sender identity only, no
					// top-level user_id/group_id. 501 belongs to 1234 and 502
					// belongs to 20; both are deliberately group_id-less.
					sender := int64(0)
					switch action.Params.MessageID {
					case 501:
						sender = 1234
					case 502:
						sender = 20
					}
					response["data"] = map[string]any{
						"message_id": action.Params.MessageID, "message_type": "group",
						"time":   1794750000,
						"sender": map[string]any{"user_id": sender, "nickname": "标准发送者"},
						"message": []map[string]any{
							{"type": "text", "data": map[string]any{"text": "quoted"}},
						},
					}
				default:
					response["data"] = map[string]any{"message_id": 9300}
				}
				encoded, _ := json.Marshal(response)
				writeMu.Lock()
				err = conn.Write(context.Background(), websocket.MessageText, encoded)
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
	cfg.Storage.Path = filepath.Join(t.TempDir(), "deer.sqlite")
	cfg.OneBot.URL = "ws" + strings.TrimPrefix(onebot.URL, "http")
	cfg.OneBot.AccessToken = "deer-e2e-token"
	cfg.Render.URL = renderServer.URL
	cfg.Render.MaxRetries = 0
	cfg.Render.Timeout = 5 * time.Second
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

	send := func(userID int64, text string, at ...int64) {
		t.Helper()
		segments := []map[string]any{{"type": "text", "data": map[string]any{"text": text}}}
		for _, target := range at {
			segments = append(segments, map[string]any{"type": "at", "data": map[string]any{"qq": target}})
		}
		payload := map[string]any{
			"post_type": "message", "message_type": "group", "self_id": 10,
			"user_id": userID, "group_id": 100, "message_id": 800 + userID,
			"message": segments,
			"sender":  map[string]any{"user_id": userID, "nickname": "群友" + fmt.Sprint(userID), "card": "名片" + fmt.Sprint(userID)},
		}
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
	sendReply := func(userID int64, text string, replyTo int64) {
		t.Helper()
		payload := map[string]any{
			"post_type": "message", "message_type": "group", "self_id": 10,
			"user_id": userID, "group_id": 100, "message_id": 900 + userID,
			"message": []map[string]any{
				{"type": "text", "data": map[string]any{"text": text}},
				{"type": "reply", "data": map[string]any{"id": fmt.Sprint(replyTo)}},
			},
			"sender": map[string]any{"user_id": userID, "nickname": "群友" + fmt.Sprint(userID), "card": "名片" + fmt.Sprint(userID)},
		}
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
	expectSend := func(timeout time.Duration) deerE2EAction {
		t.Helper()
		deadline := time.After(timeout)
		for {
			select {
			case action := <-actions:
				if action.Action == "send_msg" {
					return action
				}
			case <-deadline:
				t.Fatal("no send_msg within the timeout")
			case <-ctx.Done():
				t.Fatal("test context ended while waiting for send_msg")
			}
		}
	}
	expectImage := func() deerE2EAction {
		t.Helper()
		card := expectSend(10 * time.Second)
		if card.Params.MessageType != "group" || card.Params.GroupID != 100 ||
			len(card.Params.Message) != 2 || card.Params.Message[0].Type != "at" || card.Params.Message[1].Type != "image" {
			t.Fatalf("card reply = %+v", card.Params)
		}
		file, _ := card.Params.Message[1].Data["file"].(string)
		encoded, ok := strings.CutPrefix(file, "base64://")
		if !ok {
			t.Fatalf("image file = %q", file)
		}
		if _, err := base64.StdEncoding.DecodeString(encoded); err != nil {
			t.Fatalf("image payload is not base64: %v", err)
		}
		return card
	}
	expectText := func() string {
		t.Helper()
		reply := expectSend(10 * time.Second)
		for _, segment := range reply.Params.Message {
			if segment.Type == "image" {
				t.Fatalf("expected a text fallback, got an image: %+v", reply.Params.Message)
			}
		}
		return deerOutgoingTextFromAction(reply)
	}

	// The card title and the accepted backfill range follow the wall clock: the
	// default assembly has no clock injection, so a frozen month or day here rots
	// as soon as the calendar rolls over (a fixed day 3 is rejected on the 1st).
	now := time.Now()
	month := now.Format("2006-01")
	today := now.Day()

	// A plain default build must answer 鹿 with the real render HTTP client.
	send(20, "鹿")
	expectImage()
	if !strings.Contains(lastHTML(), month+" 鹿月历") || !strings.Contains(lastHTML(), "今天第 1 次") {
		t.Fatalf("first card html = %s", lastHTML())
	}
	send(20, "🦌")
	expectImage()

	// Accumulation and view.
	send(21, "鹿")
	expectImage()
	send(24, "鹿") // not in the member snapshot
	expectImage()
	send(23, fmt.Sprintf("戒鹿%d", today)) // creates a zero-total month record
	expectImage()
	send(20, "看鹿")
	expectImage()
	if got := deerMatch(deerSummaryPattern, lastHTML()); got != "本月合计 2 次 · 有记录 1 天" {
		t.Fatalf("view summary = %q", got)
	}
	send(20, "看鹿", 21)
	expectImage()
	if got := deerMatch(deerNamePattern, lastHTML()); got != "名片21" {
		t.Fatalf("at-target name = %q", got)
	}

	// Current-group filtering and both ranking directions.
	send(20, "鹿榜")
	expectImage()
	rows := deerBoardRows(lastHTML())
	if len(rows) != 3 || rows[0].Name != "名片20" || rows[0].Total != "2" || rows[1].Name != "名片21" || rows[2].Name != "名片23" {
		t.Fatalf("normal board rows = %+v", rows)
	}
	send(20, "戒鹿榜")
	expectImage()
	rows = deerBoardRows(lastHTML())
	if len(rows) != 3 || rows[0].Name != "名片23" || rows[0].Total != "0" || rows[2].Name != "名片20" {
		t.Fatalf("reverse board rows = %+v", rows)
	}

	// A failing member backend is a query failure, not an empty group.
	memberFail.Store(true)
	send(20, "鹿榜")
	if text := expectText(); !strings.Contains(text, "群成员列表查询失败") {
		t.Fatalf("member failure reply = %q", text)
	}
	memberFail.Store(false)

	// Real render failure falls back to complete text without extra writes.
	renderStatus.Store(http.StatusInternalServerError)
	send(20, "鹿")
	text := expectText()
	for _, want := range []string{"【鹿月历】" + month + " · 名片20", "状态：今天第 3 次", "本月合计：3 次", "图片暂时不可用"} {
		if !strings.Contains(text, want) {
			t.Fatalf("render failure text missing %q:\n%s", want, text)
		}
	}
	renderStatus.Store(0)

	// A decodable PNG above the 8 MiB send limit must also fall back to text.
	renderPayload.Store(deerE2EOversizePNG(t))
	send(20, "鹿")
	text = expectText()
	for _, want := range []string{"【鹿月历】", "本月合计：4 次", "渲染图片超过 8 MiB，已改为文字结果。"} {
		if !strings.Contains(text, want) {
			t.Fatalf("oversize text missing %q:\n%s", want, text)
		}
	}

	// Batch 3: authorization, help, view/board, revocation and refusal through
	// the actual OneBot send_msg path.
	renderPayload.Store(deerE2EPNG(t))
	send(20, "添加鹿友21")
	if text := expectText(); !strings.Contains(text, "已添加鹿友") {
		t.Fatalf("friend add reply = %q", text)
	}
	// A quoted standard get_msg response carries only sender.user_id and no
	// original group_id; adding that sender as a friend must still work.
	sendReply(20, "添加鹿友", 501)
	if text := expectText(); !strings.Contains(text, "已添加鹿友") {
		t.Fatalf("quoted friend add reply = %q", text)
	}
	send(20, "我的鹿友")
	expectImage()
	friendRows := deerFriendRows(lastHTML())
	if len(friendRows) != 2 || friendRows[0].Name != "名片21" || friendRows[0].ID != "21" || friendRows[1].Name != "名片1234" || friendRows[1].ID != "1234" {
		t.Fatalf("friend list rows = %+v", friendRows)
	}

	// The direction is one-way: 20 adding 21 does not authorize 20 to help 21.
	send(20, "帮鹿21")
	if text := expectText(); !strings.Contains(text, "还没有授权你帮鹿") {
		t.Fatalf("reverse help reply = %q", text)
	}
	// 1234 is trusted, but 23 is not authorized by a substring of 1234.
	send(23, "帮鹿20")
	if text := expectText(); !strings.Contains(text, "还没有授权你帮鹿") {
		t.Fatalf("substring help reply = %q", text)
	}

	send(21, "帮鹿20")
	expectImage()
	if got := deerMatch(deerStatusPattern, lastHTML()); !strings.Contains(got, "帮助成功") {
		t.Fatalf("help status = %q", got)
	}
	if got := deerMatch(deerSummaryPattern, lastHTML()); !strings.Contains(got, "本月合计 5 次") {
		t.Fatalf("help summary = %q", got)
	}
	send(20, "看鹿")
	expectImage()
	if got := deerMatch(deerSummaryPattern, lastHTML()); got != "本月合计 5 次 · 有记录 1 天" {
		t.Fatalf("view after help summary = %q", got)
	}
	send(20, "鹿榜")
	expectImage()
	board := deerBoardRows(lastHTML())
	if len(board) != 3 || board[0].Name != "名片20" || board[0].Total != "5" || board[1].Name != "名片21" || board[2].Name != "名片23" {
		t.Fatalf("board after help rows = %+v", board)
	}

	send(20, "绝交鹿友21")
	if text := expectText(); !strings.Contains(text, "已绝交鹿友") {
		t.Fatalf("friend remove reply = %q", text)
	}
	send(21, "帮鹿20")
	if text := expectText(); !strings.Contains(text, "还没有授权你帮鹿") {
		t.Fatalf("help after remove reply = %q", text)
	}

	// Help is saved before rendering; a 500 and an oversize PNG both fall back
	// to complete text and still report the increment.
	renderStatus.Store(http.StatusInternalServerError)
	// Quoted help with a group_id-less standard record: membership is still
	// confirmed against the current group before the increment.
	sendReply(1234, "帮鹿", 502)
	text = expectText()
	for _, want := range []string{"【鹿月历】" + month + " · 名片20", "状态：帮助成功", "本月合计：6 次", "图片暂时不可用"} {
		if !strings.Contains(text, want) {
			t.Fatalf("help render failure text missing %q:\n%s", want, text)
		}
	}
	renderStatus.Store(0)
	renderPayload.Store(deerE2EOversizePNG(t))
	send(1234, "帮鹿20")
	text = expectText()
	for _, want := range []string{"【鹿月历】", "状态：帮助成功", "本月合计：7 次", "渲染图片超过 8 MiB"} {
		if !strings.Contains(text, want) {
			t.Fatalf("help oversize text missing %q:\n%s", want, text)
		}
	}

	if calls := renderCalls.Load(); calls < 9 {
		t.Fatalf("render service calls = %d, want at least 9", calls)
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

func deerOutgoingTextFromAction(action deerE2EAction) string {
	var builder strings.Builder
	for _, segment := range action.Params.Message {
		if segment.Type != "text" {
			continue
		}
		if value, ok := segment.Data["text"].(string); ok {
			builder.WriteString(value)
		}
	}
	return builder.String()
}
