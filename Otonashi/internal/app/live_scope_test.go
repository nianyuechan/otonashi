package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	liveScopeToken   = "live-scope-offline-token"
	liveScopeAccount = int64(2081344177)
	liveScopeUser    = int64(1486632609)
	liveScopeGroup   = int64(975187093)
)

// TestLiveScopeAdmission runs the ordinary default product assembly behind the
// live-integration gate. Every event is settled by the dispatcher drain barrier
// in assemblyHarness.step, so a "no action" expectation is evidence that the
// event finished without a reply, not that the test stopped looking.
func TestLiveScopeAdmission(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	harness := newAssemblyHarness(t, ctx, liveScopeToken, assemblyRenderPNG(t))
	configPath := writeLiveScopeConfig(t, harness, filepath.Join(t.TempDir(), "live-scope.sqlite"))
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("config.Load() error = %v", err)
	}
	// No global allow lists: only the live scope can reject the out-of-scope
	// events below, so this test does not pass because policy already blocked
	// them.
	if len(cfg.Plugins.AllowUsers) != 0 || len(cfg.Plugins.AllowGroups) != 0 {
		t.Fatalf("test config unexpectedly carries global allow lists: users=%v groups=%v",
			cfg.Plugins.AllowUsers, cfg.Plugins.AllowGroups)
	}

	application, err := NewWith(cfg, Options{LiveScope: &LiveScope{
		AccountID: liveScopeAccount, UserID: liveScopeUser, GroupID: liveScopeGroup,
	}})
	if err != nil {
		t.Fatalf("NewWith(LiveScope) error = %v", err)
	}
	t.Cleanup(func() { _ = application.Close() })
	harness.start(t, application)

	// The check-in renderer is forced to fail so the allowed private event
	// produces the complete text fallback and exactly one render request.
	harness.setRenderFailure(true)

	var want []expectedSend

	// 1. Allowed private event: one check-in reply to the authorised user.
	want = append(want, expectedSend{
		MessageType: "private", UserID: liveScopeUser,
		TextContains: []string{"【每日签到】", "签到成功", "图片暂时不可用"},
		TextForbid:   []string{"base64://"},
	})
	harness.step(t, application, assemblyPrivateEvent(liveScopeAccount, liveScopeUser, "#签到"), want)

	// 2. Allowed group event: the authorised user's greeting in the authorised
	// group produces one At + text reply.
	want = append(want, expectedGroupAnyText(liveScopeGroup, liveScopeUser))
	harness.step(t, application, assemblyGroupEvent(liveScopeAccount, liveScopeGroup, liveScopeUser, "早上好"), want)

	renderAfterAllowed := harness.renderCalls.Load()

	// 3. The same authorised user in another group is rejected before business
	// handling. If the check-in handler had run, it would have sent a reply and
	// written a group board.
	harness.step(t, application, assemblyGroupEvent(liveScopeAccount, liveScopeGroup+1, liveScopeUser, "#签到"), want)

	// 4. Another user in the authorised group is rejected. A group check-in
	for otherUser := range map[int64]struct{}{2447761484: {}, 1000000001: {}} {
		harness.step(t, application, assemblyGroupEvent(liveScopeAccount, liveScopeGroup, otherUser, "#签到"), want)
	}

	// 5. Another user's private command is rejected.
	harness.step(t, application, assemblyPrivateEvent(liveScopeAccount, 2447761484, "#签到"), want)

	// 6. Events from the wrong bot account are rejected in both contexts.
	harness.step(t, application, assemblyPrivateEvent(liveScopeAccount+1, liveScopeUser, "#签到"), want)
	harness.step(t, application, assemblyGroupEvent(liveScopeAccount+1, liveScopeGroup, liveScopeUser, "早上好"), want)

	// 7. A rejected help command must not reach the renderer either: no reply
	// and no render request proves the provider layer was never called.
	harness.step(t, application, assemblyGroupEvent(liveScopeAccount, liveScopeGroup, 2447761484, "#鸢尾花帮助"), want)
	if got := harness.renderCalls.Load(); got != renderAfterAllowed {
		t.Fatalf("render calls after rejected help = %d, want unchanged at %d", got, renderAfterAllowed)
	}

	// 8. Non-message events are outside the message-command scope. A welcome
	// notice in the authorised group from the authorised user would otherwise
	// write welcome state and reply; the gate must stop it before both.
	harness.step(t, application, assemblyNoticeEvent(liveScopeAccount, liveScopeGroup, liveScopeUser), want)

	// 9. Storage proves the rejected events left no plugin state. The allowed
	// private check-in is the only sign write; all group boards, other-user
	// records and wrong-account records must be absent.
	checkKeyExists(t, application, "logier.sign", "sign:user:2081344177:1486632609")
	checkKeyExists(t, application, "logier.sign", "sign:user:9999:1486632609", false)
	for _, key := range []string{
		"sign:group:2081344177:975187094",
		"sign:group:2081344177:975187093",
		"sign:group:9999:975187093",
		"sign:user:2081344177:2447761484",
		"sign:user:2081344177:1000000001",
	} {
		checkKeyExists(t, application, "logier.sign", key, false)
	}
	checkKeyExists(t, application, "logier.welcome", "welcome:2081344177:975187093", false)

	if calls, failures := harness.renderCalls.Load(), harness.renderFailures.Load(); calls != 1 || failures != 1 {
		t.Fatalf("render attempts = %d (failures %d), want exactly the one allowed check-in render", calls, failures)
	}

	harness.stop(t, cancel)
	if err := application.Close(); err != nil {
		t.Fatalf("application.Close() error = %v", err)
	}
}

func checkKeyExists(t *testing.T, application *App, pluginID, key string, wantExists ...bool) {
	t.Helper()
	expect := true
	if len(wantExists) > 0 {
		expect = wantExists[0]
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := application.store.Scope(pluginID).Get(ctx, key)
	if expect && err != nil {
		t.Fatalf("expected %s key %q, got error %v", pluginID, key, err)
	}
	if !expect && !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("rejected event wrote %s key %q (error %v)", pluginID, key, err)
	}
}

func writeLiveScopeConfig(t *testing.T, harness *assemblyHarness, storagePath string) string {
	t.Helper()
	quoted := func(value string) string {
		return fmt.Sprintf("%q", filepath.ToSlash(value))
	}
	var document strings.Builder
	document.WriteString("onebot:\n")
	fmt.Fprintf(&document, "  url: %s\n", quoted(harness.onebotURL()))
	fmt.Fprintf(&document, "  access_token: %q\n", liveScopeToken)
	document.WriteString("  request_timeout: 10s\n")
	document.WriteString("render:\n")
	fmt.Fprintf(&document, "  url: %s\n", quoted(harness.renderURL()))
	document.WriteString("  timeout: 1s\n")
	document.WriteString("  max_retries: 0\n")
	document.WriteString("  retry_backoff: 10ms\n")
	document.WriteString("  max_concurrent: 2\n")
	document.WriteString("  fallback_text: \"图片暂时不可用\"\n")
	document.WriteString("log:\n  level: error\n")
	document.WriteString("debug:\n  enabled: false\n")
	document.WriteString("  reply: \"[Otonashi] M1 调试回复\"\n")
	document.WriteString("dispatch:\n  max_concurrent: 1\n  queue_size: 64\n")
	document.WriteString("storage:\n  backend: sqlite\n")
	fmt.Fprintf(&document, "  path: %s\n", quoted(storagePath))
	document.WriteString("plugins:\n")
	document.WriteString("  settings:\n")
	document.WriteString("    logier.sign:\n")
	document.WriteString("      defaults:\n        enabled: true\n")

	directory := t.TempDir()
	path := filepath.Join(directory, "live-scope.yaml")
	if err := os.WriteFile(path, []byte(document.String()), 0o600); err != nil {
		t.Fatalf("write live-scope config: %v", err)
	}
	return path
}

func assemblyPrivateEvent(selfID, userID int64, text string) map[string]any {
	return map[string]any{
		"post_type": "message", "message_type": "private", "sub_type": "friend", "self_id": selfID,
		"user_id": userID, "message_id": 3200 + userID,
		"message": []map[string]any{{"type": "text", "data": map[string]any{"text": text}}},
		"sender":  map[string]any{"user_id": userID, "nickname": "联调私聊"},
	}
}

func assemblyNoticeEvent(selfID, groupID, userID int64) map[string]any {
	return map[string]any{
		"post_type": "notice", "notice_type": "group_increase", "sub_type": "approve",
		"self_id": selfID, "group_id": groupID, "user_id": userID, "operator_id": userID,
	}
}
