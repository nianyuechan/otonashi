package app

// speech_sqlite_e2e_test.go drives the speech statistics plugin through the real
// manager, dispatcher and SQLite backend. The identifiers are synthetic
// fixtures, and no message body is ever read back: the assertions only inspect
// aggregate counters, achievement ids and the master override record.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/speech"
)

const (
	speechE2EAccount int64 = 10001
	speechE2EMaster  int64 = 900
	speechE2EGroup   int64 = 700
	speechE2EMember  int64 = 4242
)

func speechTextEvent(text string, userID int64) *event.Event {
	return &event.Event{
		SelfID: speechE2EAccount, PostType: "message", MessageType: "group",
		GroupID: speechE2EGroup, UserID: userID,
		Message: []message.Segment{message.Text(text)},
		Sender:  event.Sender{UserID: userID, Nickname: "测试成员", Card: "测试名片"},
	}
}

func speechReadStats(t *testing.T, store sdk.KVStore, key string) (map[string]any, bool) {
	t.Helper()
	raw, err := store.Get(context.Background(), key)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return nil, false
	}
	if err != nil {
		t.Fatalf("read %s: %v", key, err)
	}
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("%s is not JSON: %v", key, err)
	}
	return value, true
}

// TestSpeechSQLiteCountsRankAndOverridesPersist is the end-to-end regression for
// the counting hot path: every message must survive as a compare-and-swap on a
// real SQLite backend, and a master override must land in cfg:<account>.
func TestSpeechSQLiteCountsRankAndOverridesPersist(t *testing.T) {
	cfg := statsE2EConfig(t)
	cfg.Plugins.Masters = map[int64][]int64{speechE2EAccount: {speechE2EMaster}}
	cfg.Plugins.Cooldown = 0
	fake := newYenaiFakeOneBot(t, "speech-e2e-token")
	cfg.OneBot.URL = fake.wsURL()
	cfg.OneBot.AccessToken = "speech-e2e-token"
	cfg.OneBot.Accounts = []config.OneBotAccount{{
		SelfID: speechE2EAccount, URL: fake.wsURL(), AccessToken: "speech-e2e-token",
	}}

	application, err := NewWith(cfg, Options{ExtraPlugins: []sdk.Plugin{speech.New(speech.Options{})}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- application.Run(ctx) }()
	waitForRunningPlugin(t, application, speech.PluginID)
	waitForOneBotConnects(t, application)

	scoped := application.store.Scope(speech.PluginID)
	userKey := "u:10001:700:4242"
	achievementKey := "ach:10001:700:4242"

	// 1. Two ordinary group messages are counted through the accept hook.
	dispatchAndWait(application, speechTextEvent("大家好", speechE2EMember))
	first, ok := speechReadStats(t, scoped, userKey)
	if !ok {
		t.Fatal("the first message was not recorded")
	}
	if first["t"] != float64(1) {
		t.Fatalf("total after one message = %v, want 1", first["t"])
	}
	dispatchAndWait(application, speechTextEvent("再来一句", speechE2EMember))
	second, ok := speechReadStats(t, scoped, userKey)
	if !ok || second["t"] != float64(2) {
		t.Fatalf("total after two messages = %v, want 2", second["t"])
	}
	if second["n"] != "测试名片" {
		t.Fatalf("nickname snapshot = %v", second["n"])
	}

	// 2. The first-message achievement really unlocked and persisted.
	profile, ok := speechReadStats(t, scoped, achievementKey)
	if !ok {
		t.Fatal("no achievement profile was written")
	}
	unlocked, _ := profile["unlocked"].(map[string]any)
	if _, done := unlocked["speech.first_word"]; !done {
		t.Fatalf("profile = %v, want speech.first_word", profile)
	}

	// 3. The group index exists, so the board can find the member.
	if _, ok := speechReadStats(t, scoped, "g:10001:700"); !ok {
		t.Fatal("the group member index was not written")
	}
	if _, ok := speechReadStats(t, scoped, "idx:10001"); !ok {
		t.Fatal("the account group index was not written")
	}

	// 4. The board answers with text because no render backend is reachable.
	dispatchAndWait(application, speechTextEvent("#水群排行", speechE2EMember))
	boardReply := ""
	for _, text := range fake.sentTexts() {
		if strings.Contains(text, "群发言排行") {
			boardReply = text
		}
	}
	if !strings.Contains(boardReply, "测试名片") {
		t.Fatalf("board reply = %q", boardReply)
	}

	// 5. A master override lands in cfg:<account> and is read back.
	dispatchAndWait(application, speechTextEvent("#水群设置 显示人数 5", speechE2EMaster))
	override, ok := speechReadStats(t, scoped, "cfg:10001")
	if !ok {
		t.Fatal("the master override was not stored")
	}
	if override["display_count"] != float64(5) {
		t.Fatalf("override = %v", override)
	}
	dispatchAndWait(application, speechTextEvent("#水群设置", speechE2EMaster))
	settingsReply := ""
	for _, text := range fake.sentTexts() {
		if strings.Contains(text, "当前账号水群统计设置") {
			settingsReply = text
		}
	}
	if !strings.Contains(settingsReply, "排行显示人数：5") {
		t.Fatalf("settings reply = %q", settingsReply)
	}
	// The wording must state the real scope: one override covers every group of
	// this account, so an operator cannot mistake it for a per-group switch.
	if !strings.Contains(settingsReply, "本账号全部群") {
		t.Fatalf("settings reply hides the account scope: %q", settingsReply)
	}

	// 6. A group owner who is not a master cannot change anything.
	dispatchAndWait(application, speechTextEvent("#水群设置 显示人数 9", speechE2EMember))
	if override, _ := speechReadStats(t, scoped, "cfg:10001"); override["display_count"] != float64(5) {
		t.Fatalf("a non-master changed the override: %v", override)
	}

	// 7. An unknown setting key is rejected without touching the stored record.
	dispatchAndWait(application, speechTextEvent("#水群设置 不存在的项 1", speechE2EMaster))
	if override, _ := speechReadStats(t, scoped, "cfg:10001"); override["display_count"] != float64(5) {
		t.Fatalf("an unknown key changed the override: %v", override)
	}

	// 8. Every command is also a group message, so the live total is captured
	// here and used as the persistence expectation below.
	live, ok := speechReadStats(t, scoped, userKey)
	if !ok {
		t.Fatal("the live record disappeared")
	}
	liveTotal := live["t"]
	if total, _ := liveTotal.(float64); total < 2 {
		t.Fatalf("live total = %v, want at least 2", liveTotal)
	}

	// 9. No handler failed anywhere in this run.
	if stats := application.statusSnapshot().TriggerStats; stats.FailedTotal != 0 {
		t.Fatalf("failed triggers = %d, want 0", stats.FailedTotal)
	}

	cancel()
	select {
	case runErr := <-done:
		if runErr != nil {
			t.Fatalf("Run() error = %v", runErr)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if err := application.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	// 10. The counters survive the process lifetime on the same SQLite file.
	sideCtx, sideCancel := context.WithTimeout(context.Background(), 10*time.Second)
	backend, err := storage.Open(sideCtx, cfg.Storage.Path)
	sideCancel()
	if err != nil {
		t.Fatalf("reopen storage: %v", err)
	}
	t.Cleanup(func() { _ = backend.Close() })
	persisted := backend.Scope(speech.PluginID)
	stored, ok := speechReadStats(t, persisted, userKey)
	if !ok || stored["t"] != liveTotal {
		t.Fatalf("persisted total = %v, want %v", stored["t"], liveTotal)
	}
	if override, ok := speechReadStats(t, persisted, "cfg:10001"); !ok || override["display_count"] != float64(5) {
		t.Fatalf("persisted override = %v", override)
	}
	if err := backend.Close(); err != nil {
		t.Fatalf("close side reader: %v", err)
	}
}
