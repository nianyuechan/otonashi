package logier_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nianyuechan/otonashi/Otonashi/internal/app"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
)

// TestTarotRoundTripThroughFakeOneBotAndRenderService covers the three public
// commands end to end through the real OneBot adapter and the real HTTP render
// client. It also feeds the default help menu through the same app: the tarot
// group must be active in both private and group menus, proving the real
// availability map, not a test-injected catalogue. A valid >8 MiB render is
// downgraded by the SDK to one complete text result.
func TestTarotRoundTripThroughFakeOneBotAndRenderService(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	var renderPayload atomic.Value
	renderPayload.Store(e2ePNG(t))
	var renderCalls atomic.Int32
	var bodyMu sync.Mutex
	var bodies []string
	renderServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/render" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		renderCalls.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read body", http.StatusBadRequest)
			return
		}
		bodyMu.Lock()
		var request struct {
			HTML string `json:"html"`
		}
		html := string(body)
		if err := json.Unmarshal(body, &request); err == nil && request.HTML != "" {
			html = request.HTML
		}
		bodies = append(bodies, html)
		bodyMu.Unlock()
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(renderPayload.Load().([]byte))
	}))
	defer renderServer.Close()

	incoming := make(chan []byte, 8)
	actions := make(chan actionEnvelope, 24)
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
	cfg.Storage.Path = filepath.Join(tempStoreDir(t), "tarot.sqlite")
	cfg.OneBot.URL = "ws" + strings.TrimPrefix(onebot.URL, "http")
	cfg.OneBot.AccessToken = "logier-tarot-e2e"
	cfg.Render.URL = renderServer.URL
	cfg.Render.MaxRetries = 0
	cfg.Render.Timeout = 8 * time.Second
	cfg.Dispatch.MaxConcurrent = 1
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

	sends := 0
	expectSend := func(timeout time.Duration) actionEnvelope {
		t.Helper()
		for {
			select {
			case action := <-actions:
				if action.Action != "send_msg" {
					continue
				}
				sends++
				return action
			case <-time.After(timeout):
				t.Fatal("no send_msg within the timeout")
			case <-ctx.Done():
				t.Fatal("test context ended while waiting for send_msg")
			}
		}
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
	groupMessage := func(userID, groupID int64, text string) map[string]any {
		return map[string]any{
			"post_type": "message", "message_type": "group", "self_id": 10,
			"user_id": userID, "group_id": groupID, "message_id": 970 + userID,
			"message": []map[string]any{{"type": "text", "data": map[string]any{"text": text}}},
			"sender":  map[string]any{"user_id": userID, "nickname": "群友", "card": "群友名片"},
		}
	}
	privateMessage := func(userID int64, text string) map[string]any {
		return map[string]any{
			"post_type": "message", "message_type": "private", "self_id": 10,
			"user_id": userID, "message_id": 980 + userID,
			"message": []map[string]any{{"type": "text", "data": map[string]any{"text": text}}},
			"sender":  map[string]any{"user_id": userID, "nickname": "私聊测试员"},
		}
	}
	lastBody := func() string {
		bodyMu.Lock()
		defer bodyMu.Unlock()
		if len(bodies) == 0 {
			return ""
		}
		return bodies[len(bodies)-1]
	}
	isImage := func(reply actionEnvelope) bool {
		return len(reply.Params.Message) >= 1 && reply.Params.Message[len(reply.Params.Message)-1].Type == "image"
	}

	// 1. Single card in a group: At + image, offline single-card page.
	send(groupMessage(20, 100, "#塔罗牌 今天"))
	single := expectSend(15 * time.Second)
	if single.Params.MessageType != "group" || single.Params.GroupID != 100 {
		t.Fatalf("single target = %+v", single.Params)
	}
	if len(single.Params.Message) != 2 || single.Params.Message[0].Type != "at" || single.Params.Message[1].Type != "image" {
		t.Fatalf("single segments = %+v", single.Params.Message)
	}
	if at, _ := single.Params.Message[0].Data["qq"].(string); at != "20" {
		t.Fatalf("single at = %q", at)
	}
	singleHTML := lastBody()
	for _, want := range []string{"离线塔罗", "OFFLINE TAROT", "单牌", "牌义", "解读", "离线静态牌义"} {
		if !strings.Contains(singleHTML, want) {
			t.Fatalf("single HTML missing %q", want)
		}
	}

	// 2. Three cards in private: three separate image messages, no At on any
	// page, three distinct ids and page labels 1/3..3/3.
	send(privateMessage(30, "占卜 工作"))
	three := make([]actionEnvelope, 0, 3)
	for index := 0; index < 3; index++ {
		reply := expectSend(20 * time.Second)
		if reply.Params.MessageType != "private" || reply.Params.UserID != 30 || reply.Params.GroupID != 0 {
			t.Fatalf("three page %d target = %+v", index+1, reply.Params)
		}
		if len(reply.Params.Message) != 1 || reply.Params.Message[0].Type != "image" {
			t.Fatalf("three page %d segments = %+v", index+1, reply.Params.Message)
		}
		three = append(three, reply)
	}
	bodyMu.Lock()
	threeBodies := append([]string(nil), bodies[len(bodies)-3:]...)
	bodyMu.Unlock()
	if len(threeBodies) != 3 {
		t.Fatalf("three-card render bodies = %d", len(threeBodies))
	}
	idPattern := regexp.MustCompile(`watermark">(\d+)<`)
	seenIDs := map[string]bool{}
	for index, body := range threeBodies {
		if !strings.Contains(body, "THREE CARD · "+string(rune('1'+index))+"/3") ||
			!strings.Contains(body, "第 "+string(rune('1'+index))+"/3 张") ||
			!strings.Contains(body, "本次抽取三张不同的牌") {
			t.Fatalf("three page %d body lacks its label or reading note", index+1)
		}
		match := idPattern.FindStringSubmatch(body)
		if len(match) != 2 {
			t.Fatalf("three page %d has no numeric watermark", index+1)
		}
		if seenIDs[match[1]] {
			t.Fatalf("duplicate card id %s in three-card reading", match[1])
		}
		seenIDs[match[1]] = true
	}
	if !strings.Contains(threeBodies[0], "问题摘要") || !strings.Contains(threeBodies[0], "工作") {
		t.Fatalf("first three-card page lost the question")
	}

	// 3. Rainbow in a group: At + image, major-arcana rainbow page.
	send(groupMessage(21, 100, "#彩虹塔罗牌"))
	rainbow := expectSend(15 * time.Second)
	if len(rainbow.Params.Message) != 2 || rainbow.Params.Message[0].Type != "at" || rainbow.Params.Message[1].Type != "image" {
		t.Fatalf("rainbow segments = %+v", rainbow.Params.Message)
	}
	rainbowHTML := lastBody()
	for _, want := range []string{"彩虹塔罗", "RAINBOW · 0–21", "大阿尔卡那", "card rainbow", "--hue:"} {
		if !strings.Contains(rainbowHTML, want) {
			t.Fatalf("rainbow HTML missing %q", want)
		}
	}

	// 4. A valid >8 MiB PNG passes the real download and decode, then the SDK
	// facade downgrades the single card to the complete text result.
	renderPayload.Store(e2eOversizePNG(t))
	send(privateMessage(31, "塔罗"))
	oversize := expectSend(25 * time.Second)
	if oversize.Params.MessageType != "private" || len(oversize.Params.Message) != 1 ||
		oversize.Params.Message[0].Type != "text" {
		t.Fatalf("oversize segments = %+v", oversize.Params.Message)
	}
	text, _ := oversize.Params.Message[0].Data["text"].(string)
	for _, want := range []string{"【塔罗牌】离线单牌", "朝向：", "牌义：", "描述：", "渲染图片超过 8 MiB，已改为文字结果。"} {
		if !strings.Contains(text, want) {
			t.Fatalf("oversize tarot fallback missing %q:\n%s", want, text)
		}
	}

	// 5. The default help menu, through the same running app: the tarot group
	// is active in both scenes. Private must still hide the group-only entries.
	renderPayload.Store(e2ePNG(t))
	send(privateMessage(32, "#logier帮助"))
	privateHelp := expectSend(20 * time.Second)
	if !isImage(privateHelp) {
		t.Fatalf("private help segments = %+v", privateHelp.Params.Message)
	}
	privateHTML := lastBody()
	for _, want := range []string{"#塔罗牌 / #塔罗", "#占卜", "#彩虹塔罗牌"} {
		if !strings.Contains(privateHTML, want) {
			t.Fatalf("private help lost tarot entry %q", want)
		}
	}
	for _, banned := range []string{"鹿榜", "今日CP", "今日老婆", "新成员入群", "成员退群"} {
		if strings.Contains(privateHTML, banned) {
			t.Fatalf("private help advertised group-only %q", banned)
		}
	}

	send(groupMessage(22, 100, "#logier帮助"))
	groupHelp := expectSend(20 * time.Second)
	if !isImage(groupHelp) {
		t.Fatalf("group help segments = %+v", groupHelp.Params.Message)
	}
	groupHTML := lastBody()
	for _, want := range []string{"#塔罗牌 / #塔罗", "#占卜", "#彩虹塔罗牌", "今日CP"} {
		if !strings.Contains(groupHTML, want) {
			t.Fatalf("group help lost %q", want)
		}
	}

	// 6 sends for tarot (1 single + 3 three + 1 rainbow + 1 oversize text)
	// plus two help cards.
	if sends != 8 {
		t.Fatalf("send_msg count = %d, want 8", sends)
	}
	if got := renderCalls.Load(); got != 8 {
		t.Fatalf("render service calls = %d, want 8", got)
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
