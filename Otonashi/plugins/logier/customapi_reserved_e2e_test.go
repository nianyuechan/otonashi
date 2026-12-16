package logier_test

// This file is the Batch 2 seam: the reservation check must be wired by the
// ordinary application assembly (config.Load -> app.New), not injected by a
// test. Everything below goes through the real plugin manager and a fake OneBot
// connection, and the help document is read from the actual render request.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/app"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
)

// Contract texts mirrored from logier.customapi. They are unexported on
// purpose, and this external test package pins them the same way the existing
// e2e test pins the other directory states.
const (
	customAPIConflictText    = "已配置的图片指令与现有消息命令重名，未启用。"
	customAPINoMaterialText  = "已配置的图片指令暂无可发送素材。"
	customAPIEmptyText       = "当前没有可用的图片指令。"
	customAPIMissingImageTxt = "该图片指令的素材分类暂无可用图片。"
)

// TestCustomAPIReservationThroughOrdinaryAssembly proves the deployed wiring:
// a literal configured for an existing built-in message command never produces
// a second reply, while unique literals still send their exact library bytes.
func TestCustomAPIReservationThroughOrdinaryAssembly(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	root := t.TempDir()
	writeEmojiLibraryTestFile(t, root, "images/cat.png", emojiLibraryE2EPNG(t, 240, 60, 60))
	writeEmojiLibraryTestFile(t, root, "manifest.json", []byte(`{
	  "version": 1,
	  "categories": {"猫图": ["images/cat.png"]}
	}`))
	cat := readEmojiLibraryTestFile(t, root, "images/cat.png")

	harness := newFakeOneBotHarness(t, ctx)
	storagePath := filepath.ToSlash(filepath.Join(tempStoreDir(t), "customapi-reserved.sqlite"))
	configPath := filepath.Join(t.TempDir(), "customapi-reserved.yaml")
	document := fmt.Sprintf(`onebot:
  url: %q
  access_token: "customapi-reserved"
storage:
  path: %q
render:
  url: %q
  timeout: 2s
  max_retries: 0
plugins:
  emoji_library_root: %q
  masters:
    10: [20]
  settings:
    logier.customapi:
      defaults:
        enabled: true
        commands:
          - command: '早上好'
            category: '猫图'
          - command: '#状态'
            category: '猫图'
          - command: '#今日猫图'
            category: '猫图'
      groups:
        # Only conflicting entries: the directory must say so and help must hide.
        "500":
          commands:
            - command: '早上好'
              category: '猫图'
        # Mixed: one conflict and one usable sibling.
        "501":
          commands:
            - command: '早上好'
              category: '猫图'
            - command: '#群猫图'
              category: '猫图'
        # Explicit clear keeps working.
        "502":
          commands: []
        # Disabled layer stays silent.
        "503":
          enabled: false
        # Missing category keeps the missing-material state.
        "504":
          commands:
            - command: '#缺图'
              category: '空分类'
        # account:group override replaces the plain group layer.
        "11:500":
          commands:
            - command: '#账号猫图'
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
		t.Fatalf("app.New() rejected the reserved-command config: %v", err)
	}
	defer application.Close()
	harness.start(t, application)
	defer harness.stop(t, cancel)

	// A. Base defaults: the built-in greeting and status keep their single reply
	// and the unique literal keeps sending the exact library bytes.
	harness.sendText(t, 10, 400, 20, "早上好")
	greeting := harness.expectSend(t, 10*time.Second)
	if greeting.Params.MessageType != "group" || greeting.Params.GroupID != 400 {
		t.Fatalf("greeting target = %+v", greeting.Params)
	}
	assertNoImage(t, greeting)
	if len(greeting.Params.Message) != 2 || greeting.Params.Message[0].Type != "at" {
		t.Fatalf("group greeting segments = %+v", greeting.Params.Message)
	}
	harness.expectNoSend(t, 300*time.Millisecond)

	harness.sendText(t, 10, 400, 20, "#状态")
	status := harness.expectSend(t, 10*time.Second)
	assertNoImage(t, status)
	if !strings.Contains(textOf(status), "Otonashi Status") {
		t.Fatalf("status reply = %q, want the system report", textOf(status))
	}
	harness.expectNoSend(t, 300*time.Millisecond)

	harness.sendText(t, 10, 400, 20, "#今日猫图")
	image := harness.expectSend(t, 10*time.Second)
	if got := harness.imageBytes(t, image); !bytes.Equal(got, cat) {
		t.Fatalf("unique literal bytes = %d, want the cat fixture", len(got))
	}
	harness.expectNoSend(t, 300*time.Millisecond)

	// B. A layer whose only command is owned by the greeting: the directory
	// reports the conflict (not missing material), the greeting stays single,
	// and the help document does not advertise #图片指令.
	harness.sendText(t, 10, 500, 20, "#图片指令")
	conflictText, _ := expectDirectoryReply(t, harness)
	if conflictText != customAPIConflictText {
		t.Fatalf("conflict-only directory = %q, want %q", conflictText, customAPIConflictText)
	}
	harness.expectNoSend(t, 300*time.Millisecond)

	harness.sendText(t, 10, 500, 20, "早上好")
	assertNoImage(t, harness.expectSend(t, 10*time.Second))
	harness.expectNoSend(t, 300*time.Millisecond)

	harness.sendText(t, 10, 500, 20, "logier帮助")
	hiddenHTML := harness.expectRenderHTML(t, 10*time.Second)
	if strings.Contains(hiddenHTML, "#图片指令") {
		t.Fatalf("help advertised the reserved directory for a conflict-only layer")
	}
	if !strings.Contains(hiddenHTML, "#签到") {
		t.Fatalf("help lost the other business entries")
	}
	harness.expectSend(t, 10*time.Second)
	harness.expectNoSend(t, 300*time.Millisecond)

	// C. Mixed layer: the directory lists only the usable sibling, help shows the
	// entry again, and the sibling still sends its exact bytes.
	harness.sendText(t, 10, 501, 20, "#图片指令")
	mixedText, _ := expectDirectoryReply(t, harness)
	if !strings.Contains(mixedText, "· #群猫图") || strings.Contains(mixedText, "早上好") {
		t.Fatalf("mixed directory = %q", mixedText)
	}
	if !strings.Contains(mixedText, "共 1 条") {
		t.Fatalf("mixed directory count = %q", mixedText)
	}
	harness.expectNoSend(t, 300*time.Millisecond)

	harness.sendText(t, 10, 501, 20, "logier帮助")
	visibleHTML := harness.expectRenderHTML(t, 10*time.Second)
	if !strings.Contains(visibleHTML, "#图片指令") {
		t.Fatalf("help hid the directory although one usable command remains")
	}
	// The scoped logier directory has twelve rows and fits one page; no deer or
	// notice commands may produce a second render or reply.
	harness.expectSend(t, 10*time.Second)
	harness.expectNoSend(t, 300*time.Millisecond)

	harness.sendText(t, 10, 501, 20, "#群猫图")
	groupImage := harness.expectSend(t, 10*time.Second)
	if got := harness.imageBytes(t, groupImage); !bytes.Equal(got, cat) {
		t.Fatalf("mixed sibling bytes = %d", len(got))
	}
	harness.expectNoSend(t, 300*time.Millisecond)

	// D. Explicit [] clears the layer; the greeting is still the only reply.
	harness.sendText(t, 10, 502, 20, "#图片指令")
	emptyText, _ := expectDirectoryReply(t, harness)
	if emptyText != customAPIEmptyText {
		t.Fatalf("cleared directory = %q", emptyText)
	}
	harness.sendText(t, 10, 502, 20, "#今日猫图")
	harness.expectNoSend(t, 300*time.Millisecond)
	harness.sendText(t, 10, 502, 20, "早上好")
	assertNoImage(t, harness.expectSend(t, 10*time.Second))
	harness.expectNoSend(t, 300*time.Millisecond)

	// E. A disabled layer answers nothing, including the fixed directory.
	harness.sendText(t, 10, 503, 20, "#图片指令")
	harness.expectNoSend(t, 300*time.Millisecond)

	// F. Missing material keeps its own state, distinct from the conflict state.
	harness.sendText(t, 10, 504, 20, "#缺图")
	assertTextReply(t, harness.expectSend(t, 10*time.Second), customAPIMissingImageTxt)
	harness.sendText(t, 10, 504, 20, "#图片指令")
	noMaterialText, _ := expectDirectoryReply(t, harness)
	if noMaterialText != customAPINoMaterialText {
		t.Fatalf("missing-material directory = %q", noMaterialText)
	}
	harness.expectNoSend(t, 300*time.Millisecond)

	// G. Private chat uses defaults + user only and keeps the same collision rule.
	harness.sendText(t, 10, 0, 24, "早上好")
	privateGreeting := harness.expectSend(t, 10*time.Second)
	assertNoImage(t, privateGreeting)
	if privateGreeting.Params.MessageType != "private" || privateGreeting.Params.UserID != 24 {
		t.Fatalf("private greeting target = %+v", privateGreeting.Params)
	}
	if len(privateGreeting.Params.Message) != 1 || privateGreeting.Params.Message[0].Type != "text" {
		t.Fatalf("private greeting segments = %+v", privateGreeting.Params.Message)
	}
	harness.expectNoSend(t, 300*time.Millisecond)

	harness.sendText(t, 10, 0, 24, "#今日猫图")
	if got := harness.imageBytes(t, harness.expectSend(t, 10*time.Second)); !bytes.Equal(got, cat) {
		t.Fatalf("private literal bytes = %d", len(got))
	}
	harness.expectNoSend(t, 300*time.Millisecond)

	// H. The account:group layer replaces the plain group layer for account 11.
	harness.sendText(t, 11, 500, 20, "#图片指令")
	overrideText, _ := expectDirectoryReply(t, harness)
	if !strings.Contains(overrideText, "· #账号猫图") || strings.Contains(overrideText, "早上好") {
		t.Fatalf("account override directory = %q", overrideText)
	}
	harness.sendText(t, 11, 500, 20, "#群猫图")
	harness.expectNoSend(t, 300*time.Millisecond)
	harness.sendText(t, 11, 500, 20, "早上好")
	assertNoImage(t, harness.expectSend(t, 10*time.Second))
	harness.expectNoSend(t, 300*time.Millisecond)

	harness.expectNoSend(t, 300*time.Millisecond)
}

// assertNoImage fails when a reply carries an image segment: every reserved
// literal must be answered by the built-in slice only.
func assertNoImage(t *testing.T, action actionEnvelope) {
	t.Helper()
	for _, segment := range action.Params.Message {
		if segment.Type == "image" {
			t.Fatalf("reply carries an image segment: %+v", action.Params.Message)
		}
	}
}

func textOf(action actionEnvelope) string {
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
